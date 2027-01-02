package ws

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/chinng-inta/flooding-web-search/internal/admission"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/coder/websocket"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Transport struct {
	ID                *identity.Identity
	Role              protocol.Role
	Config            config.Config
	mu                sync.Mutex
	conns             map[*conn]struct{}
	peers             map[string]*conn
	ips               map[string]int
	pending           int
	fallbackHandshake *ipBucket
	nextIPSweep       time.Time
	active            int
	outbound          int
	untrusted         int
	admittedIPs       map[string]int
	handshakeIPs      map[string]*ipBucket
	server            *http.Server
	certificates      *certificateFiles
	counter           atomic.Uint64
	closed            bool
	listening         atomic.Bool
	// drainが終わると、新しい接続を受けず、再接続もしない。既存の接続は続ける。
	drain         context.Context
	stopAccepting context.CancelFunc
	// Admissionは起動前にだけ差し替えられる。
	Admission *admission.List
	// Featuresは接続時に相手へ示す任意機能。起動前にだけ差し替えられる。
	Features []string
	refusals refusalLog
}
type ipBucket struct {
	tokens float64
	last   time.Time
}

type policyError struct {
	reason string
	// remoteは相手が示した通信仕様の版。版が違うときだけ設定する。
	remote string
}

func (e *policyError) Error() string { return e.reason }
func New(id *identity.Identity, c config.Config) *Transport {
	drain, stopAccepting := context.WithCancel(context.Background())
	return &Transport{drain: drain, stopAccepting: stopAccepting, Admission: admission.Configured(c), Features: protocol.Features, ID: id, Role: protocol.Role{Public: c.Public, Serve: c.Serve, Crawl: c.Crawl, URL: c.PublicURL}, Config: c, conns: map[*conn]struct{}{}, peers: map[string]*conn{}, ips: map[string]int{}, admittedIPs: map[string]int{}, handshakeIPs: map[string]*ipBucket{}}
}
func read(ctx context.Context, c *websocket.Conn) (protocol.Message, error) {
	var m protocol.Message
	kind, b, e := c.Read(ctx)
	if e != nil {
		return m, e
	}
	m.WireBytes = len(b)
	if kind != websocket.MessageText {
		return m, &policyError{reason: "text_frame_required"}
	}
	e = json.Unmarshal(b, &m)
	m.WireBytes = len(b)
	return m, e
}
func write(ctx context.Context, c *websocket.Conn, m protocol.Message) error {
	b, e := json.Marshal(m)
	if e != nil {
		return e
	}
	return c.Write(ctx, websocket.MessageText, b)
}

// TLSセッションを署名に結び付け、別の接続への生きた署名リレーを拒否する。
func binding(state *tls.ConnectionState) (string, error) {
	if state == nil {
		return "plaintext-development", nil
	}
	b, e := state.ExportKeyingMaterial("EXPORTER-fws-handshake-v1", nil, 32)
	if e != nil {
		return "", e
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// modeOfは、署名を結び付けた接続の種類から、相手と合わせる認証の方式を返す。
func modeOf(channel string) string {
	switch channel {
	case "plaintext-development":
		return config.AuthDevelopment
	case "trusted-proxy-v1":
		return config.AuthProxy
	}
	return config.AuthTLS
}
func (t *Transport) handshake(ctx context.Context, c *websocket.Conn, server bool, pinned, channel string) (transport.Info, error) {
	c.SetReadLimit(t.Config.Limits.FrameBytes)
	ctx, cancel := context.WithTimeout(ctx, config.HandshakeTimeout)
	defer cancel()
	mode := modeOf(channel)
	if !server && mode == config.AuthProxy && pinned == "" {
		return transport.Info{}, &policyError{reason: "peer_pin_required"}
	}
	bad := func(reason string) (transport.Info, error) { return transport.Info{}, &policyError{reason: reason} }
	var peer protocol.Message
	// 途中でserveが変わっても、1回の手順の中では同じ役割を示す。
	role := t.role()
	if server {
		nonce, e := identity.Nonce()
		if e != nil {
			return transport.Info{}, e
		}
		challenge := protocol.Message{Type: "challenge", ProtocolVersion: protocol.Version, AuthMode: mode, PeerID: t.ID.PeerID(), Role: role, Features: t.Features, Nonce: nonce}
		challenge.Sig = t.ID.SignHandshake(challenge.Type, challenge.ProtocolVersion, nonce, "", "", challenge.Role, challenge.Features, channel)
		if e = write(ctx, c, challenge); e != nil {
			return transport.Info{}, e
		}
		peer, e = read(ctx, c)
		if e != nil {
			return transport.Info{}, e
		}
		if !protocol.Compatible(peer.ProtocolVersion) {
			return bad("protocol_version")
		}
		if peer.AuthMode != mode || peer.Type != "hello" || peer.Nonce != nonce || !identity.ValidNonce(peer.ClientNonce) || !protocol.Compatible(peer.ProtocolVersion) || peer.Audience != t.ID.PeerID() || peer.Role.Crawl || !protocol.ValidFeatures(peer.Features) || !identity.VerifyHandshake(peer.PeerID, peer.Type, peer.ProtocolVersion, nonce, peer.ClientNonce, peer.Audience, peer.Role, peer.Features, channel, peer.Sig) {
			return bad("hello_authentication")
		}
		ack := protocol.Message{Type: "hello_ack", ProtocolVersion: protocol.Version, AuthMode: mode, PeerID: t.ID.PeerID(), Role: role, Features: t.Features, Nonce: nonce, ClientNonce: peer.ClientNonce, Audience: peer.PeerID}
		ack.Sig = t.ID.SignHandshake(ack.Type, ack.ProtocolVersion, nonce, ack.ClientNonce, ack.Audience, ack.Role, ack.Features, channel)
		if e = write(ctx, c, ack); e != nil {
			return transport.Info{}, e
		}
	} else {
		challenge, e := t.verifyChallenge(ctx, c, pinned, channel)
		if e != nil {
			return transport.Info{}, e
		}
		clientNonce, e := identity.Nonce()
		if e != nil {
			return transport.Info{}, e
		}
		hello := protocol.Message{Type: "hello", ProtocolVersion: protocol.Version, AuthMode: mode, PeerID: t.ID.PeerID(), Role: role, Features: t.Features, Nonce: challenge.Nonce, ClientNonce: clientNonce, Audience: challenge.PeerID}
		hello.Sig = t.ID.SignHandshake(hello.Type, hello.ProtocolVersion, hello.Nonce, clientNonce, hello.Audience, hello.Role, hello.Features, channel)
		if e = write(ctx, c, hello); e != nil {
			return transport.Info{}, e
		}
		peer, e = read(ctx, c)
		if e != nil {
			return transport.Info{}, e
		}
		if !protocol.Compatible(peer.ProtocolVersion) {
			return bad("protocol_version")
		}
		if peer.AuthMode != mode || peer.Type != "hello_ack" || peer.PeerID != challenge.PeerID || peer.Role != challenge.Role || !slices.Equal(peer.Features, challenge.Features) || peer.Nonce != challenge.Nonce || peer.ClientNonce != clientNonce || peer.Audience != t.ID.PeerID() || !protocol.Compatible(peer.ProtocolVersion) || !identity.VerifyHandshake(peer.PeerID, peer.Type, peer.ProtocolVersion, peer.Nonce, clientNonce, peer.Audience, peer.Role, peer.Features, channel, peer.Sig) {
			return bad("ack_authentication")
		}
	}
	if peer.PeerID == t.ID.PeerID() {
		return bad("self_connection")
	}
	return transport.Info{PeerID: peer.PeerID, Role: peer.Role, Features: protocol.CommonFeatures(t.Features, peer.Features), Outbound: !server}, nil
}

// roleは、今の設定で相手に示す役割を返す。
func (t *Transport) role() protocol.Role {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.Role
}

// SetServeは、次の接続から示す役割を変える。つながっている相手には伝わらない。
func (t *Transport) SetServe(serve bool) {
	t.mu.Lock()
	t.Role.Serve = serve
	t.mu.Unlock()
}

// verifyChallengeは、つないだ先が名乗る鍵・版・役割と署名を確かめる。自分の情報はまだ何も送らない。
func (t *Transport) verifyChallenge(ctx context.Context, c *websocket.Conn, pinned, channel string) (protocol.Message, error) {
	challenge, e := read(ctx, c)
	if e != nil {
		return protocol.Message{}, e
	}
	bad := func(reason string) (protocol.Message, error) {
		return protocol.Message{}, &policyError{reason: reason}
	}
	if challenge.Type != "challenge" {
		return bad("protocol_version")
	}
	if !protocol.Compatible(challenge.ProtocolVersion) {
		return protocol.Message{}, &policyError{reason: "protocol_version", remote: challenge.ProtocolVersion}
	}
	if challenge.AuthMode != modeOf(channel) {
		return bad("auth_mode")
	}
	if pinned != "" && pinned != challenge.PeerID {
		return bad("peer_id_mismatch")
	}
	if !identity.ValidNonce(challenge.Nonce) || !challenge.Role.Public || challenge.Role.Crawl || !protocol.ValidFeatures(challenge.Features) || !identity.VerifyHandshake(challenge.PeerID, challenge.Type, challenge.ProtocolVersion, challenge.Nonce, "", "", challenge.Role, challenge.Features, channel, challenge.Sig) {
		return bad("challenge_authentication")
	}
	return challenge, nil
}
func (t *Transport) trusted(info transport.Info) bool {
	if !info.Role.Public || info.Outbound {
		return true
	}
	if t.Config.AllowInsecureWS && t.Config.AllowUnlistedRelays {
		return true
	}
	for _, id := range t.Config.TrustedRelays {
		if id == info.PeerID {
			return true
		}
	}
	for _, p := range t.Config.Peers {
		if p.PeerID == info.PeerID {
			return true
		}
	}
	return false
}

// 設定済み接続先の枠は受信枠と独立。受信の信頼枠は認証後に判定する。
func (t *Transport) reserve(ip string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	if ip == "" {
		if t.outbound >= t.Config.Limits.OutboundConnections {
			return false
		}
		t.outbound++
		return true
	}
	if t.pending >= config.MaxPendingHandshakes || t.ips[ip] >= config.MaxPendingPerIP {
		return false
	}
	t.pending++
	t.ips[ip]++
	return true
}
func (t *Transport) release(ip string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if ip == "" {
		t.outbound--
		return
	}
	t.pending--
	t.ips[ip]--
	if t.ips[ip] == 0 {
		delete(t.ips, ip)
	}
}
func (t *Transport) listed(peer string) bool {
	for _, id := range t.Config.TrustedRelays {
		if id == peer {
			return true
		}
	}
	for _, p := range t.Config.Peers {
		if p.PeerID == peer {
			return true
		}
	}
	return false
}
func (t *Transport) admit(info transport.Info, ip string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	l := t.Config.Limits
	if t.closed || t.active >= l.Connections {
		return false
	}
	if t.listed(info.PeerID) {
		if t.admittedIPs[ip] >= l.ConnectionsPerIP+l.ReservedTrusted {
			return false
		}
	} else {
		if t.untrusted >= l.Connections-l.ReservedTrusted || t.admittedIPs[ip] >= l.ConnectionsPerIP {
			return false
		}
		t.untrusted++
	}
	t.active++
	t.admittedIPs[ip]++
	return true
}
func (t *Transport) unadmit(info transport.Info, ip string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.active--
	if !t.listed(info.PeerID) {
		t.untrusted--
	}
	t.admittedIPs[ip]--
	if t.admittedIPs[ip] == 0 {
		delete(t.admittedIPs, ip)
	}
}
func (t *Transport) allowHandshake(ip string) bool {
	ip = ipGroup(ip)
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	l := t.Config.Limits
	b := t.handshakeIPs[ip]
	if b == nil {
		if len(t.handshakeIPs) >= l.RateCapacity && !now.Before(t.nextIPSweep) {
			t.nextIPSweep = now.Add(config.CacheSweepInterval)
			for key, v := range t.handshakeIPs {
				if now.Sub(v.last) >= l.RateTTL {
					delete(t.handshakeIPs, key)
				}
			}

		}
		if len(t.handshakeIPs) >= l.RateCapacity {
			b = t.fallbackHandshake
			if b == nil {
				b = &ipBucket{tokens: float64(l.HandshakeBurst), last: now}
				t.fallbackHandshake = b
			}
		} else {
			b = &ipBucket{tokens: float64(l.HandshakeBurst), last: now}
			t.handshakeIPs[ip] = b
		}
	}
	b.tokens = min(float64(l.HandshakeBurst), b.tokens+now.Sub(b.last).Seconds()*l.HandshakeRate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
func (t *Transport) requestIP(r *http.Request) (string, error) {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return "", errRemoteAddress
	}
	if t.Config.AuthMode != config.AuthProxy {
		return ip, nil
	}
	trusted := false
	for _, cidr := range t.Config.TrustedProxies {
		_, block, e := net.ParseCIDR(cidr)
		if e == nil && block.Contains(net.ParseIP(ip)) {
			trusted = true
			break
		}
	}
	if !trusted {
		return "", errUntrustedProxy
	}
	// 信頼済みプロキシが必ず上書きする単一IPのみ受理。XFFリストの先頭を信用しない。
	values := r.Header.Values(t.Config.ProxyClientIPHeader)
	if len(values) == 0 {
		return "", errClientIPMissing
	}
	if len(values) > 1 || strings.Contains(values[0], ",") {
		return "", errClientIPMultiple
	}
	client := net.ParseIP(values[0])
	if client == nil {
		return "", errClientIPInvalid
	}
	return client.String(), nil
}
func (t *Transport) waitExisting(ctx context.Context, pinned string) error {
	if pinned == "" {
		return nil
	}
	for {
		if t.drain.Err() != nil {
			return context.Canceled
		}
		t.mu.Lock()
		c := t.peers[pinned]
		closed := t.closed
		t.mu.Unlock()
		if closed {
			return context.Canceled
		}
		if c == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.ctx.Done():
		}
		// 終了したセッションのmapからの除去を待つ。
		timer := time.NewTimer(t.Config.Limits.ReconnectMin)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-t.drain.Done():
			timer.Stop()
			return context.Canceled
		case <-timer.C:
		}
	}
}

var errDuplicateConnection = errors.New("duplicate_connection")

func (t *Transport) session(ctx context.Context, socket *websocket.Conn, info transport.Info, h transport.Handler, options ...sessionOptions) error {
	if !t.trusted(info) {
		return &policyError{reason: "untrusted_public_peer"}
	}
	c := newConn(ctx, fmt.Sprint(t.counter.Add(1)), socket, info, t.Config.Limits)
	c.observe = func(event transport.FrameEvent) { transport.Observe(h, event) }
	c.reject = func(reason string) { transport.Reject(h, reason) }
	for _, option := range options {
		if option.forceClose != nil {
			c.forceClose = option.forceClose
		}
	}
	defer c.cancel()
	t.mu.Lock()
	if t.closed || t.drain.Err() != nil {
		t.mu.Unlock()
		return context.Canceled
	}
	// 登録と同じロック内で判定し、EnforceAdmissionの確認から漏れる接続を作らない。
	if !t.Admission.Admits(info.PeerID, info.Outbound) {
		t.mu.Unlock()
		return &policyError{reason: "not_admitted"}
	}
	// 双方向Dialの競合は小さいpeer_idが開始した接続に収束させる。
	old := t.peers[info.PeerID]
	preferred := info.Outbound == (t.ID.PeerID() < info.PeerID)
	if old != nil {
		oldPreferred := old.info.Outbound == (t.ID.PeerID() < info.PeerID)
		if old.info.Outbound != info.Outbound && (oldPreferred || !preferred) {
			t.mu.Unlock()
			return errDuplicateConnection
		}
	}
	t.peers[info.PeerID] = c
	t.conns[c] = struct{}{}
	t.mu.Unlock()
	if old != nil {
		slog.Warn("同一鍵の接続を置換", "peer_id", info.PeerID, "query_id", "", "hops_remaining", 0, "reason", "duplicate_identity_or_reconnect")
		old.Close()
	}
	h.OnConnect(c)
	for _, option := range options {
		if option.opened != nil {
			option.opened()
		}
	}
	writerDone := make(chan struct{})
	go func() { defer close(writerDone); c.writer() }()
	pingDone := make(chan struct{})
	go func() { defer close(pingDone); c.heartbeat() }()
	var end error
	defer func() {

		// ルーティングから先に退役させ、close応答を待つ間に新しい検索を送らない。
		c.mu.Lock()
		c.closing = true
		c.mu.Unlock()
		t.mu.Lock()
		delete(t.conns, c)
		if t.peers[info.PeerID] == c {
			delete(t.peers, info.PeerID)
		}
		t.mu.Unlock()
		for _, option := range options {
			if option.retire != nil {
				option.retire()
			}
		}
		h.OnDisconnect(c, end)
		// CloseNowより先にpolicyのcloseフレームを送る。
		var p *policyError
		if errors.As(end, &p) {
			if len(options) > 0 {
				closeReason(socket, end, options[0].forceClose)
			} else {
				closeReason(socket, end)
			}
		}
		c.Close()
		<-writerDone
		<-pingDone
	}()
	for {
		m, e := read(c.ctx, socket)
		if e != nil {
			reason := transport.FailureReason(e)
			var policy *policyError
			var syntax *json.SyntaxError
			var mismatch *json.UnmarshalTypeError
			if errors.As(e, &policy) {
				reason = policy.reason
			}
			if errors.As(e, &syntax) || errors.As(e, &mismatch) {
				reason = "invalid_json"
			}
			c.report("receive", "failed", m, reason, m.WireBytes, e)
			end = e
			return e
		}
		m.LocalizeDeadline(time.Now())
		c.report("receive", "read", m, "ok", m.WireBytes, nil)
		if !c.guard.allow(m.WireBytes, time.Now()) {
			c.report("receive", "dropped", m, "frame_rate_limit", m.WireBytes, nil)
			end = &policyError{reason: "frame_rate_limit"}
			return end
		}
		if m.Type != "query" && m.Type != "result" && m.Type != "done" && m.Type != "dup" {
			c.report("receive", "dropped", m, "message_type", m.WireBytes, nil)
			end = &policyError{reason: "message_type"}
			return end
		}
		if end = c.policy(); end != nil {
			return end
		}
		h.OnMessage(c, m)
		if end = c.policy(); end != nil {
			var policy *policyError
			if errors.As(end, &policy) {
				c.report("receive", "rejected", m, policy.reason, m.WireBytes, end)
			}
			return end
		}
	}
}

// sessionOptionsは受信枠の退役と、close待ちを打ち切るTCP closeを渡す。
type sessionOptions struct {
	retire     func()
	forceClose func()
	// openedは、相手を使える状態にしたときに1回呼ぶ。
	opened func()
}

// websocket.AcceptのHijack先を保持し、Closeの待機中もTCPを閉じられるようにする。
type socketWriter struct {
	http.ResponseWriter
	socket net.Conn
}

func (w *socketWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil {
		w.socket = c
	}
	return c, rw, err
}
func (w *socketWriter) forceClose() {
	if w.socket != nil {
		_ = w.socket.Close()
	}
}
func closeReason(c *websocket.Conn, e error, forceClose ...func()) {
	// CloseNowは進行中Closeを中断しないので、受信側は実TCPを期限で閉じる。
	if len(forceClose) > 0 && forceClose[0] != nil {
		timer := time.AfterFunc(config.PolicyCloseTimeout, forceClose[0])
		defer timer.Stop()
	}

	var p *policyError
	if errors.As(e, &p) {
		_ = c.Close(websocket.StatusPolicyViolation, p.reason)
	} else if errors.Is(e, errDuplicateConnection) {
		_ = c.Close(websocket.StatusTryAgainLater, "duplicate_connection")
	} else {
		_ = c.CloseNow()
	}
}
func (t *Transport) handler(ctx context.Context, h transport.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		refuse := func(reason string, code int) {
			transport.Reject(h, reason)
			http.Error(w, reason, code)
		}
		if t.drain.Err() != nil {
			refuse("shutting_down", 503)
			return
		}
		ip, e := t.requestIP(r)
		if e != nil {
			// 相手には詳しい理由を見せず、手元のログにだけ残す。
			t.refusals.record(e, r.RemoteAddr, time.Now())
			refuse("remote_address_or_proxy", 403)
			return
		}
		addressRange := ipRange(ip)
		ip = ipGroup(ip)
		if !t.allowHandshake(ip) {
			refuse("handshake_rate", 429)
			return
		}
		if !t.reserve(ip) {
			refuse("connection_limit", 429)
			return
		}
		pending := true
		defer func() {
			if pending {
				t.release(ip)
			}
		}()
		channel, e := binding(r.TLS)
		if t.Config.AuthMode == config.AuthProxy {
			channel = "trusted-proxy-v1"
			e = nil
		}
		if e != nil {
			refuse("tls_binding", 400)
			return
		}
		if r.TLS == nil && !t.Config.AllowInsecureWS && t.Config.AuthMode != config.AuthProxy {
			refuse("tls_required", 400)
			return
		}
		origin := &socketWriter{ResponseWriter: w}
		c, e := websocket.Accept(origin, r, nil)
		if e != nil {
			return
		}
		defer c.CloseNow()
		info, e := t.handshake(ctx, c, true, "", channel)
		t.release(ip)
		pending = false
		info.Address, info.AddressRange = ip, addressRange
		if e == nil {
			if !t.admit(info, ip) {
				e = &policyError{reason: "untrusted_connection_limit"}
			} else {
				releaseAdmission := sync.OnceFunc(func() { t.unadmit(info, ip) })
				defer releaseAdmission()
				e = t.session(ctx, c, info, h, sessionOptions{retire: releaseAdmission, forceClose: origin.forceClose})
				releaseAdmission()
			}
		}
		if e != nil {
			var policy *policyError
			if errors.As(e, &policy) {
				transport.Reject(h, policy.reason)
			}
			closeReason(c, e, origin.forceClose)
			slog.Warn("ピア接続終了", "error", e, "peer_id", info.PeerID, "query_id", "", "hops_remaining", 0)
		}
	})
	return mux
}
func (t *Transport) Listen(ctx context.Context, addr string, h transport.Handler) error {
	var files *certificateFiles
	if t.Config.TLSCert != "" {
		var e error
		if files, e = newCertificateFiles(t.Config.TLSCert, t.Config.TLSKey); e != nil {
			return e
		}
	}
	server := &http.Server{Addr: addr, Handler: t.handler(ctx, h), ReadHeaderTimeout: config.HTTPHeaderTimeout, IdleTimeout: config.HTTPIdleTimeout, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
	t.mu.Lock()
	t.server = server
	t.certificates = files
	t.mu.Unlock()
	listener, e := net.Listen("tcp", addr)
	if e != nil {
		return e
	}
	defer listener.Close()
	t.listening.Store(true)
	defer t.listening.Store(false)
	go func() {
		select {
		case <-ctx.Done():
		case <-t.drain.Done():
		}
		shutdown, cancel := context.WithTimeout(context.Background(), config.ShutdownTimeout)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	if files != nil {
		server.TLSConfig.GetCertificate = files.get
		e = server.ServeTLS(listener, "", "")
	} else {
		e = server.Serve(listener)
	}
	if errors.Is(e, http.ErrServerClosed) {
		return nil
	}
	return e
}

// Listeningは受信接続を待ち受けているかを返す。
func (t *Transport) Listening() bool { return t.listening.Load() }
func (t *Transport) Dial(ctx context.Context, endpoint, pinned string, h transport.Handler) error {
	p := config.Peer{URL: endpoint, PeerID: pinned}
	for _, known := range t.Config.Peers {
		if known.URL == endpoint && known.AuthMode != "" {
			p.AuthMode = known.AuthMode
			break
		}
	}
	return t.DialPeer(ctx, p, h, nil)
}

// endpointは接続先の書き方を確かめ、URLと認証の方式を返す。
func (t *Transport) endpoint(p config.Peer) (*url.URL, string, error) {
	parsed, e := url.Parse(p.URL)
	if e != nil || parsed.Hostname() == "" || parsed.User != nil || (parsed.Scheme != "wss" && parsed.Scheme != "ws") {
		return nil, "", &policyError{reason: "invalid_peer_url"}
	}
	if parsed.Scheme == "ws" && (!t.Config.AllowInsecureWS || p.AuthMode == config.AuthTLS) {
		return nil, "", &policyError{reason: "tls_required"}
	}
	if p.PeerID != "" {
		if _, e = identity.ParsePeerID(p.PeerID); e != nil {
			return nil, "", e
		}
	}
	mode := p.AuthMode
	if mode == "" {
		mode = config.AuthTLS
	}
	if mode == config.AuthProxy && (parsed.Scheme != "wss" || p.PeerID == "") {
		return nil, "", &policyError{reason: "proxy_wss_and_pin_required"}
	}
	return parsed, mode, nil
}

// connectは接続し、署名を接続に結び付ける値まで用意する。
func (t *Transport) connect(ctx context.Context, endpoint, mode string) (*websocket.Conn, string, error) {
	attempt, cancel := context.WithTimeout(ctx, config.HandshakeTimeout)
	defer cancel()
	defer context.AfterFunc(t.drain, cancel)()
	c, resp, e := websocket.Dial(attempt, endpoint, nil)
	if resp != nil && resp.Body != nil {
		defer resp.Body.Close()
	}
	if e != nil {
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			e = &httpError{resp.StatusCode, e}
		} else {
			e = fmt.Errorf("%w: %w", errUnreachable, e)
		}
		return nil, "", e
	}
	if mode == config.AuthProxy {
		return c, "trusted-proxy-v1", nil
	}
	channel, e := binding(resp.TLS)
	if e != nil {
		_ = c.CloseNow()
		return nil, "", e
	}
	return c, channel, nil
}

// DialPeerは、ctxが終わるまで1つの接続先につなぎ続ける。状態が変わるたびにreportを呼ぶ。
func (t *Transport) DialPeer(ctx context.Context, p config.Peer, h transport.Handler, report func(transport.DialStatus)) error {
	if report == nil {
		report = func(transport.DialStatus) {}
	}
	parsed, mode, e := t.endpoint(p)
	if e != nil {
		return e
	}
	pinned := p.PeerID
	backoff := t.Config.Limits.ReconnectMin
	knownPeer := pinned
	for ctx.Err() == nil && t.drain.Err() == nil {
		if err := t.waitExisting(ctx, knownPeer); err != nil {
			if t.drain.Err() != nil {
				return nil
			}
			return err
		}
		var attemptErr error
		started := time.Now()
		if t.reserve("") {
			c, channel, e := t.connect(ctx, p.URL, mode)
			if e == nil {
				var info transport.Info
				info, e = t.handshake(ctx, c, false, pinned, channel)
				if e == nil {
					knownPeer = info.PeerID
					e = t.session(ctx, c, info, h, sessionOptions{opened: func() {
						report(transport.DialStatus{State: transport.DialConnected, PeerID: info.PeerID})
					}})
				}
				closeReason(c, e)
			}
			t.release("")
			attemptErr = e
		} else {
			attemptErr = fmt.Errorf("connection_limit")
		}
		if ctx.Err() != nil || t.drain.Err() != nil {
			break
		}
		var closed websocket.CloseError
		if errors.As(attemptErr, &closed) && closed.Code == websocket.StatusPolicyViolation {
			attemptErr = &refusedError{&policyError{reason: closed.Reason}}
		}
		var policy *policyError
		if errors.As(attemptErr, &policy) {
			backoff = t.Config.Limits.ReconnectMax
		}
		if time.Since(started) >= config.StableConnection {
			backoff = t.Config.Limits.ReconnectMin
		}
		slog.Warn("公開ピアへ再接続", "url", parsed.Redacted(), "error", attemptErr, "peer_id", pinned, "query_id", "", "hops_remaining", 0)
		delay := retryDelay(backoff)
		status := classify(attemptErr)
		status.State, status.Retry = transport.DialRetrying, time.Now().Add(delay)
		report(status)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-t.drain.Done():
			timer.Stop()
		case <-timer.C:
		}
		backoff *= 2
		if backoff > t.Config.Limits.ReconnectMax {
			backoff = t.Config.Limits.ReconnectMax
		}
	}
	return ctx.Err()
}

// StopAcceptingは待ち受けと再接続をやめる。つながっている相手との通信は続ける。
func (t *Transport) StopAccepting() { t.stopAccepting() }

// Shutdownは全接続へ停止を知らせて閉じる。応答しない相手は期限で切る。
func (t *Transport) Shutdown() {
	t.stopAccepting()
	t.mu.Lock()
	cs := make([]*conn, 0, len(t.conns))
	for c := range t.conns {
		cs = append(cs, c)
	}
	t.mu.Unlock()
	var wg sync.WaitGroup
	for _, c := range cs {
		wg.Add(1)
		go func() { defer wg.Done(); c.goAway() }()
	}
	wg.Wait()
}
func (t *Transport) Close() error {
	t.stopAccepting()
	t.mu.Lock()
	t.closed = true
	cs := make([]*conn, 0, len(t.conns))
	for c := range t.conns {
		cs = append(cs, c)
	}
	server := t.server
	t.mu.Unlock()
	for _, c := range cs {
		_ = c.Close()
	}
	if server != nil {
		return server.Close()
	}
	return nil
}

// IPv6は/64を接続確立・保留・採用のIP別制限の単位とする。
func ipGroup(raw string) string {
	address, err := netip.ParseAddr(raw)
	if err != nil {
		return raw
	}
	address = address.Unmap()
	if address.Is6() {
		return netip.PrefixFrom(address, 64).Masked().String()
	}
	return address.String()
}

// ipRangeは押し下げ先の集中を数える単位。1人が確保しやすい範囲としてIPv4の/24、IPv6の/48を使う。
func ipRange(raw string) string {
	address, err := netip.ParseAddr(raw)
	if err != nil {
		return raw
	}
	address = address.Unmap().WithZone("")
	bits := 24
	if address.Is6() {
		bits = 48
	}
	return netip.PrefixFrom(address, bits).Masked().String()
}

// EnforceAdmissionは、一覧の変更で受け入れられなくなった接続を切断する。
func (t *Transport) EnforceAdmission() {
	t.mu.Lock()
	var denied []*conn
	for c := range t.conns {
		if !t.Admission.Admits(c.info.PeerID, c.info.Outbound) {
			denied = append(denied, c)
		}
	}
	t.mu.Unlock()
	for _, c := range denied {
		slog.Warn("参加者一覧により切断", "peer_id", c.info.PeerID, "query_id", "", "hops_remaining", 0, "reason", "not_admitted")
		c.reject("not_admitted")
		go c.evict("not_admitted")
	}
}
