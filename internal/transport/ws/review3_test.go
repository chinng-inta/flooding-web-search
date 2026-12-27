package ws

import (
	"context"
	"errors"
	"fmt"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/node"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/coder/websocket"
	"github.com/oklog/ulid/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func boolCount(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestPendingHandshakesSeparateFromAuthenticatedReservation(t *testing.T) {
	id, _ := identity.Generate()
	trusted, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.TrustedRelays = []string{trusted.PeerID()}
	tr := New(id, cfg)
	for i := 0; i < 112; i++ {
		if !tr.admit(transport.Info{PeerID: fmt.Sprint(i)}, fmt.Sprint(i/16)) {
			t.Fatal("untrusted capacity")
		}
	}
	for i := 0; i < config.MaxPendingHandshakes; i++ {
		if !tr.reserve(fmt.Sprint("pending", i/4)) {
			t.Fatal("pending pool")
		}
	}
	if tr.reserve("new") || tr.active != 112 || tr.pending != 32 {
		t.Fatal("pools not independent")
	}
	if !tr.admit(transport.Info{PeerID: trusted.PeerID()}, "trusted") {
		t.Fatal("pending counted against authenticated reservation")
	}
	if tr.admit(transport.Info{PeerID: "unlisted"}, "new") {
		t.Fatal("reservation stolen")
	}
	for i := 0; i < 32; i++ {
		tr.release(fmt.Sprint("pending", i/4))
	}
	tr.unadmit(transport.Info{PeerID: trusted.PeerID()}, "trusted")
	if tr.pending != 0 || tr.active != 112 || tr.untrusted != 112 {
		t.Fatal("pool leaked")
	}
}
func TestStrictProxyHeaderAndHTTPRejection(t *testing.T) {
	id, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.AuthMode = config.AuthProxy
	cfg.TrustedProxies = []string{"127.0.0.1/32"}
	tr := New(id, cfg)
	for _, values := range [][]string{nil, {"192.0.2.1", "192.0.2.2"}, {"192.0.2.1, 192.0.2.2"}, {"garbage"}} {
		req := httptest.NewRequest("GET", "http://origin/ws", nil)
		req.RemoteAddr = "127.0.0.1:1000"
		for _, value := range values {
			req.Header.Add("X-Forwarded-For", value)
		}
		w := httptest.NewRecorder()
		tr.handler(context.Background(), capture()).ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatalf("unsafe header accepted: %v %d", values, w.Code)
		}
	}
	cfg.TrustedProxies = []string{"192.0.2.1/32"}
	tr = New(id, cfg)
	req := httptest.NewRequest("GET", "http://origin/ws", nil)
	req.RemoteAddr = "127.0.0.1:1000"
	req.Header.Set("X-Forwarded-For", "192.0.2.1")
	w := httptest.NewRecorder()
	tr.handler(context.Background(), capture()).ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal("spoofed origin accepted")
	}
}
func TestIPv6AggregationAndCapacityFallback(t *testing.T) {
	id, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.Limits.RateCapacity = 1
	cfg.Limits.HandshakeBurst = 1
	cfg.Limits.HandshakeRate = 0.000001
	tr := New(id, cfg)
	if !tr.allowHandshake("2001:db8::1") || tr.allowHandshake("2001:db8::2") {
		t.Fatal("same /64 has independent buckets")
	}
	if !tr.allowHandshake("2001:db8:1::1") || tr.allowHandshake("2001:db8:2::1") {
		t.Fatal("bounded shared fallback missing")
	}
	if len(tr.handshakeIPs) != 1 {
		t.Fatal("fallback grew map")
	}
}
func TestHandshake429OverHTTP(t *testing.T) {
	id, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.AllowInsecureWS = true
	cfg.Limits.HandshakeBurst = 1
	cfg.Limits.HandshakeRate = 0.000001
	tr := New(id, cfg)
	s := httptest.NewServer(tr.handler(context.Background(), capture()))
	defer s.Close()
	// Upgradeなしの最初の要求も確立レートに計上される。
	for i := 0; i < 2; i++ {
		r, e := http.Get(s.URL + "/ws")
		if e != nil {
			t.Fatal(e)
		}
		r.Body.Close()
		if i == 1 && r.StatusCode != 429 {
			t.Fatal("missing HTTP 429", r.StatusCode)
		}
	}
}
func TestServerRejectsValidSignatureForOtherAuthMode(t *testing.T) {
	sid, _ := identity.Generate()
	cid, _ := identity.Generate()
	server := New(sid, config.Defaults())
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s := httptest.NewTLSServer(server.handler(ctx, capture()))
	defer s.Close()
	c, _, e := websocket.Dial(ctx, "wss"+strings.TrimPrefix(s.URL, "https")+"/ws", &websocket.DialOptions{HTTPClient: s.Client()})
	if e != nil {
		t.Fatal(e)
	}
	defer c.CloseNow()
	challenge, e := read(ctx, c)
	if e != nil {
		t.Fatal(e)
	}
	nonce, _ := identity.Nonce()
	hello := protocol.Message{Type: "hello", ProtocolVersion: protocol.Version, AuthMode: config.AuthProxy, PeerID: cid.PeerID(), Nonce: challenge.Nonce, ClientNonce: nonce, Audience: sid.PeerID()}
	hello.Sig = cid.SignHandshake(hello.Type, hello.ProtocolVersion, hello.Nonce, nonce, hello.Audience, hello.Role, nil, "trusted-proxy-v1")
	if !identity.VerifyHandshake(cid.PeerID(), hello.Type, hello.ProtocolVersion, hello.Nonce, nonce, hello.Audience, hello.Role, nil, "trusted-proxy-v1", hello.Sig) {
		t.Fatal("probe signature invalid")
	}
	if e = write(ctx, c, hello); e != nil {
		t.Fatal(e)
	}
	_, e = read(ctx, c)
	var ce websocket.CloseError
	if !errors.As(e, &ce) || ce.Code != 1008 || ce.Reason != "hello_authentication" {
		t.Fatal("server accepted other-mode proof", e)
	}
}
func TestRelayRateRejectionKeepsWSAndRepeatsGet1008(t *testing.T) {
	sid, _ := identity.Generate()
	cid, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.Public = true
	cfg.Serve = false
	cfg.AllowInsecureWS = true
	cfg.TrustedRelays = []string{cid.PeerID()}
	cfg.Limits.Rate = 0.000001
	cfg.Limits.Burst = 1
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	n := node.New(ctx, cfg, sid, nil)
	defer n.Close()
	server := New(sid, cfg)
	defer server.Close()
	s := httptest.NewServer(server.handler(ctx, n))
	defer s.Close()
	c, _, e := websocket.Dial(ctx, "ws"+strings.TrimPrefix(s.URL, "http")+"/ws", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer c.CloseNow()
	client := New(cid, config.Defaults())
	client.Role.Public = true
	if _, e = client.handshake(ctx, c, false, sid.PeerID(), "plaintext-development"); e != nil {
		t.Fatal(e)
	}
	// 設定鍵には4倍のburst。次の1件はdoneで拒否し、同じ接続でdupを送れる。
	for i := 0; i < config.TrustedRateMultiplier+config.RateViolationLimit; i++ {
		q := protocol.Message{Type: "query", QueryID: ulid.Make().String(), Q: "search", TopK: 1, Deadline: time.Now().Add(time.Second)}
		if e = write(ctx, c, q); e != nil {
			t.Fatal(e)
		}
		m, err := read(ctx, c)
		if i == config.TrustedRateMultiplier+config.RateViolationLimit-1 {
			var ce websocket.CloseError
			if !errors.As(err, &ce) || ce.Code != 1008 || ce.Reason != "rate_limit" {
				t.Fatal("missing explained close", err)
			}
			break
		}
		if err != nil || m.Type != "done" {
			t.Fatal("relay lost on single excess", m, err)
		}
		if i >= config.TrustedRateMultiplier && m.Stats.Rejected != 1 {
			t.Fatal("rejection absent", m)
		}
	}
	if n.Connections() != 0 {
		t.Fatal("closing connection remains selectable")
	}
}
func TestFrameGuardCountsOffJobMessagesAndBytes(t *testing.T) {
	now := time.Now()
	g := newFrameGuard(now)
	for i := 0; i < config.InboundFrameBurst; i++ {
		if !g.allow(1, now) {
			t.Fatal(i)
		}
	}
	if g.allow(1, now) {
		t.Fatal("message burst unbounded")
	}
	g = newFrameGuard(now)
	if !g.allow(config.InboundByteBurst, now) || g.allow(1, now) {
		t.Fatal("byte burst unbounded")
	}
	if !g.allow(config.InboundByteRate, now.Add(time.Second)) {
		t.Fatal("no byte refill")
	}
}

type exhaustedByteHandler struct{ transport.Handler }

func (h exhaustedByteHandler) OnConnect(c transport.Conn) {
	// 同じsession goroutineのread開始前に枯渇状態を作る。負荷速度に依存しない。
	ws := c.(*conn)
	ws.guard.bytes = 0
	ws.guard.last = time.Now().Add(time.Hour)
	h.Handler.OnConnect(c)
}
func TestUnknownQueryFloodGetsPolicyClose(t *testing.T) {
	sid, _ := identity.Generate()
	cid, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.Public = true
	cfg.AllowInsecureWS = true
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	n := node.New(ctx, cfg, sid, nil)
	defer n.Close()
	server := New(sid, cfg)
	defer server.Close()
	s := httptest.NewServer(server.handler(ctx, exhaustedByteHandler{n}))
	defer s.Close()
	c, _, e := websocket.Dial(ctx, "ws"+strings.TrimPrefix(s.URL, "http")+"/ws", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer c.CloseNow()
	if _, e = New(cid, config.Defaults()).handshake(ctx, c, false, sid.PeerID(), "plaintext-development"); e != nil {
		t.Fatal(e)
	}
	raw := []byte(`{"type":"done","query_id":"finished","padding":"x"}`)
	if e = c.Write(ctx, websocket.MessageText, raw); e != nil {
		t.Fatal(e)
	}
	var ce websocket.CloseError
	_, e = read(ctx, c)
	if !errors.As(e, &ce) || ce.Code != 1008 || ce.Reason != "frame_rate_limit" {
		t.Fatal("off-job flood not bounded", e)
	}
}
func TestRetryJitterAtMaximumAndPolicyRecoverySameDial(t *testing.T) {
	backoff := 80 * time.Millisecond
	different := false
	first := retryDelay(backoff)
	for i := 0; i < 32; i++ {
		d := retryDelay(backoff)
		if d < backoff/2 || d > backoff {
			t.Fatal(d)
		}
		different = different || d != first
	}
	if !different {
		t.Fatal("jitter clipped")
	}
	sid, _ := identity.Generate()
	cid, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.AllowInsecureWS = true
	cfg.Limits.ReconnectMin = time.Millisecond
	cfg.Limits.ReconnectMax = backoff
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	attempts := make(chan time.Time, 10)
	sockets := make(chan *websocket.Conn, 1)
	server := New(sid, cfg)
	server.Role.Public = true
	var count atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := websocket.Accept(w, r, nil)
		if e != nil {
			return
		}
		defer c.CloseNow()
		attempts <- time.Now()
		if count.Add(1) <= 2 {
			_ = c.Close(websocket.StatusPolicyViolation, "untrusted_public_peer")
			return
		}
		if _, e = server.handshake(ctx, c, true, "", "plaintext-development"); e != nil {
			return
		}
		sockets <- c
		<-ctx.Done()
	}))
	defer s.Close()
	tr := New(cid, cfg)
	h := capture()
	finished := make(chan error, 1)
	go func() { finished <- tr.Dial(ctx, "ws"+strings.TrimPrefix(s.URL, "http")+"/ws", sid.PeerID(), h) }()
	times := []time.Time{}
	for i := 0; i < 3; i++ {
		select {
		case at := <-attempts:
			times = append(times, at)
		case <-ctx.Done():
			t.Fatal("Dial stopped after policy refusal")
		}
	}
	for i := 1; i < 3; i++ {
		if times[i].Sub(times[i-1]) < backoff/2 {
			t.Fatal("policy ignored maximum backoff", times)
		}
	}
	select {
	case <-h.connected:
	case <-ctx.Done():
		t.Fatal("same Dial did not recover")
	}
	cancel()
	<-finished
	(<-sockets).CloseNow()
}
