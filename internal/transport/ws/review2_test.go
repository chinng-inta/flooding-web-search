package ws

import (
	"context"
	"errors"
	"fmt"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	_ "github.com/chinng-inta/flooding-web-search/internal/dictionary/testdict"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	idx "github.com/chinng-inta/flooding-web-search/internal/index/bleve"
	"github.com/chinng-inta/flooding-web-search/internal/node"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/record"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/coder/websocket"
	"github.com/oklog/ulid/v2"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type captureHandler struct {
	connected chan transport.Conn
	messages  chan protocol.Message
}

func (h *captureHandler) OnConnect(c transport.Conn)                     { h.connected <- c }
func (h *captureHandler) OnMessage(_ transport.Conn, m protocol.Message) { h.messages <- m }
func (*captureHandler) OnDisconnect(transport.Conn, error)               {}
func capture() *captureHandler {
	return &captureHandler{make(chan transport.Conn, 20), make(chan protocol.Message, 20)}
}

func TestTLSReverseProxySearchPinAndNoDowngrade(t *testing.T) {
	serverID, _ := identity.Generate()
	clientID, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.Public = true
	cfg.AuthMode = config.AuthProxy
	cfg.Listen = "127.0.0.1:8443"
	cfg.PublicURL = "wss://relay.test/ws"
	cfg.TrustedProxies = []string{"127.0.0.1/32"}
	store, e := idx.Open(filepath.Join(t.TempDir(), "index"), serverID.PeerID())
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	e = store.Upsert(context.Background(), []record.Record{{URL: "https://m.e.test/", CanonicalURL: "https://e.test/", Title: "proxy-search", Lang: "en"}})
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	n := node.New(ctx, cfg, serverID, store)
	defer n.Close()
	server := New(serverID, cfg)
	defer server.Close()
	backend := httptest.NewServer(server.handler(ctx, n))
	defer backend.Close()
	target, _ := url.Parse(backend.URL)
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Director = nil
	proxy.Rewrite = func(r *httputil.ProxyRequest) { r.SetURL(target); r.Out.Header.Set("X-Forwarded-For", "192.0.2.10") }
	edge := httptest.NewTLSServer(proxy)
	defer edge.Close()
	client := New(clientID, config.Defaults())
	endpoint := "wss" + strings.TrimPrefix(edge.URL, "https") + "/ws"
	dial := func(pin, channel string) (*websocket.Conn, error) {
		c, resp, e := websocket.Dial(ctx, endpoint, &websocket.DialOptions{HTTPClient: edge.Client()})
		if e != nil {
			return nil, e
		}
		if channel == "" {
			channel, e = binding(resp.TLS)
		}
		if e == nil {
			_, e = client.handshake(ctx, c, false, pin, channel)
		}
		if e != nil {
			c.CloseNow()
			return nil, e
		}
		return c, nil
	}
	c, e := dial(serverID.PeerID(), "trusted-proxy-v1")
	if e != nil {
		t.Fatal(e)
	}
	defer c.CloseNow()
	q := protocol.Message{Type: "query", QueryID: ulid.Make().String(), Q: "proxy-search", TopK: 20, Deadline: time.Now().Add(time.Second)}
	if e = write(ctx, c, q); e != nil {
		t.Fatal(e)
	}
	found := false
	for {
		m, e := read(ctx, c)
		if e != nil {
			t.Fatal(e)
		}
		if m.Type == "result" {
			found = len(m.Hits) == 1 && m.Hits[0].CanonicalURL == "https://e.test/"
		}
		if m.Type == "done" {
			if !found || m.Stats.Failed != 0 {
				t.Fatalf("%+v found=%v", m, found)
			}
			break
		}
	}
	if _, e = dial(clientID.PeerID(), "trusted-proxy-v1"); e == nil {
		t.Fatal("proxy pin mismatch accepted")
	}
	if _, e = dial("", "trusted-proxy-v1"); e == nil {
		t.Fatal("proxy without pin accepted")
	}
	if _, e = dial(serverID.PeerID(), ""); e == nil {
		t.Fatal("TLS exporter automatically downgraded")
	}
	// プロキシを経由しないoriginへの接続は偽装ヘッダでも許可しない。
	isolatedCfg := cfg
	isolatedCfg.TrustedProxies = []string{"192.0.2.1/32"}
	isolated := New(serverID, isolatedCfg)
	req := httptest.NewRequest("GET", "http://origin/ws", nil)
	req.RemoteAddr = "127.0.0.1:1000"
	req.Header.Set("X-Forwarded-For", "192.0.2.10")
	if _, e = isolated.requestIP(req); e == nil {
		t.Fatal("untrusted proxy header accepted")
	}
}

func TestWriterDoneReservationKeepsFIFO(t *testing.T) {
	l := config.Defaults().Limits
	l.WriterQueue = 1
	c := newConn(context.Background(), "test", nil, transport.Info{}, l)
	defer c.cancel()
	result := protocol.Message{Type: "result", QueryID: "q"}
	if _, e := c.enqueue(context.Background(), result); e != nil {
		t.Fatal(e)
	}
	if _, e := c.enqueue(context.Background(), result); !errors.Is(e, transport.ErrQueueFull) {
		t.Fatal(e)
	}
	if _, e := c.enqueue(context.Background(), protocol.Message{Type: "done", QueryID: "q"}); e != nil {
		t.Fatal("done not reserved", e)
	}
	first := <-c.queue
	second := <-c.queue
	if first.control || !second.control || !strings.Contains(string(first.raw), "result") {
		t.Fatal("done overtook queued result")
	}
}

func TestSameDirectionReconnectReplacesAuthenticatedConnection(t *testing.T) {
	sid, _ := identity.Generate()
	cid, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.Public = true
	cfg.AllowInsecureWS = true
	server := New(sid, cfg)
	defer server.Close()
	h := capture()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	s := httptest.NewServer(server.handler(ctx, h))
	defer s.Close()
	client := New(cid, config.Defaults())
	dial := func() *websocket.Conn {
		c, _, e := websocket.Dial(ctx, "ws"+strings.TrimPrefix(s.URL, "http")+"/ws", nil)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = client.handshake(ctx, c, false, sid.PeerID(), "plaintext-development"); e != nil {
			t.Fatal(e)
		}
		return c
	}
	a := dial()
	defer a.CloseNow()
	old := <-h.connected
	b := dial()
	defer b.CloseNow()
	select {
	case fresh := <-h.connected:
		if old.ID() == fresh.ID() {
			t.Fatal("old session reused")
		}
	case <-ctx.Done():
		t.Fatal("reconnection refused")
	}
	select {
	case <-old.(*conn).ctx.Done():
	case <-ctx.Done():
		t.Fatal("old connection not replaced")
	}
	if e := write(ctx, b, protocol.Message{Type: "dup", QueryID: "still-live"}); e != nil {
		t.Fatal(e)
	}
	select {
	case m := <-h.messages:
		if m.QueryID != "still-live" {
			t.Fatal(m)
		}
	case <-ctx.Done():
		t.Fatal("replacement unusable")
	}
}

func TestInboundSaturationDoesNotConsumeOutboundAndTrustedCapacity(t *testing.T) {
	id, _ := identity.Generate()
	trusted, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.Limits.Connections = 3
	cfg.Limits.ReservedTrusted = 1
	cfg.TrustedRelays = []string{trusted.PeerID()}
	tr := New(id, cfg)
	for i := 0; i < 3; i++ {
		if !tr.reserve("192.0.2.10") {
			t.Fatal("inbound reserve")
		}
	}
	if !tr.reserve("") {
		t.Fatal("inbound stole outbound capacity")
	}
	tr.release("")
	if !tr.admit(transport.Info{PeerID: "a"}, "192.0.2.10") || !tr.admit(transport.Info{PeerID: "b"}, "192.0.2.10") {
		t.Fatal("untrusted admissions")
	}
	if tr.admit(transport.Info{PeerID: "c"}, "192.0.2.10") {
		t.Fatal("trusted reservation consumed")
	}
	if !tr.admit(transport.Info{PeerID: trusted.PeerID()}, "192.0.2.10") {
		t.Fatal("trusted rejected")
	}
	cfg.Limits.HandshakeBurst = 1
	tr = New(id, cfg)
	if !tr.allowHandshake("192.0.2.10") || tr.allowHandshake("192.0.2.10") || !tr.allowHandshake("192.0.2.11") {
		t.Fatal("IP handshake rate")
	}
}

func TestMutualDialConvergesAndWaits(t *testing.T) {
	for _, pin := range []bool{true, false} {
		t.Run(fmt.Sprint(pin), func(t *testing.T) { testMutualDial(t, pin) })
	}
}
func testMutualDial(t *testing.T, pin bool) {
	aID, _ := identity.Generate()
	bID, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.Public = true
	cfg.AllowInsecureWS = true
	cfg.AllowUnlistedRelays = true
	cfg.Limits.ReconnectMin = 5 * time.Millisecond
	cfg.Limits.ReconnectMax = 20 * time.Millisecond
	a := New(aID, cfg)
	b := New(bID, cfg)
	defer a.Close()
	defer b.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ah, bh := capture(), capture()
	// 片方のDialが先に完了すると、もう片方は既存接続を待つだけで競合しない。
	// 双方の最初の要求が届くまで応答を止め、必ず同時接続にする。
	var arrived sync.WaitGroup
	arrived.Add(2)
	meet := func(next http.Handler) http.Handler {
		var first sync.Once
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			first.Do(arrived.Done)
			arrived.Wait()
			next.ServeHTTP(w, r)
		})
	}
	as := httptest.NewServer(meet(a.handler(ctx, ah)))
	defer as.Close()
	bs := httptest.NewServer(meet(b.handler(ctx, bh)))
	defer bs.Close()
	finished := make(chan error, 2)
	aPin, bPin := bID.PeerID(), aID.PeerID()
	if !pin {
		aPin = ""
		bPin = ""
	}
	go func() { finished <- a.Dial(ctx, "ws"+strings.TrimPrefix(bs.URL, "http")+"/ws", aPin, ah) }()
	go func() { finished <- b.Dial(ctx, "ws"+strings.TrimPrefix(as.URL, "http")+"/ws", bPin, bh) }()
	deadline := time.Now().Add(time.Second)
	for {
		a.mu.Lock()
		ac := a.peers[bID.PeerID()]
		a.mu.Unlock()
		b.mu.Lock()
		bc := b.peers[aID.PeerID()]
		b.mu.Unlock()
		if ac != nil && bc != nil && ac.Info().Outbound == (aID.PeerID() < bID.PeerID()) && bc.Info().Outbound == (bID.PeerID() < aID.PeerID()) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("mutual Dial did not converge")
		}
		time.Sleep(time.Millisecond)
	}

	// 握手/敗者セッションの終了を条件で待ち、sleepで収束を推測しない。
	for {
		a.mu.Lock()
		aReady := a.pending == 0 && a.outbound == boolCount(aID.PeerID() < bID.PeerID())
		a.mu.Unlock()
		b.mu.Lock()
		bReady := b.pending == 0 && b.outbound == boolCount(bID.PeerID() < aID.PeerID())
		b.mu.Unlock()
		if aReady && bReady {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("losing handshake remains active")
		}
		time.Sleep(time.Millisecond)
	}
	beforeA, beforeB := a.counter.Load(), b.counter.Load()
	waitCtx, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	if err := a.waitExisting(waitCtx, bID.PeerID()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("existing session did not hold Dial: %v", err)
	}
	stop()
	if a.counter.Load() != beforeA || b.counter.Load() != beforeB {
		t.Fatal("losing Dial keeps reauthenticating")
	}
	cancel()
	<-finished
	<-finished
}

func TestSessionPolicyCloseAndSignedWrongAudience(t *testing.T) {
	sid, _ := identity.Generate()
	cid, _ := identity.Generate()
	other, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.Public = true
	cfg.AllowInsecureWS = true
	server := New(sid, cfg)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s := httptest.NewServer(server.handler(ctx, capture()))
	defer s.Close()
	endpoint := "ws" + strings.TrimPrefix(s.URL, "http") + "/ws"
	c, _, e := websocket.Dial(ctx, endpoint, nil)
	if e != nil {
		t.Fatal(e)
	}
	client := New(cid, config.Defaults())
	if _, e = client.handshake(ctx, c, false, sid.PeerID(), "plaintext-development"); e != nil {
		t.Fatal(e)
	}
	if e = write(ctx, c, protocol.Message{Type: "unknown"}); e != nil {
		t.Fatal(e)
	}
	_, e = read(ctx, c)
	var closeErr websocket.CloseError
	if !errors.As(e, &closeErr) || closeErr.Code != 1008 || closeErr.Reason != "message_type" {
		t.Fatalf("policy close lost: %v", e)
	}
	c.CloseNow()
	c, _, e = websocket.Dial(ctx, endpoint, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer c.CloseNow()
	challenge, e := read(ctx, c)
	if e != nil {
		t.Fatal(e)
	}
	nonce, _ := identity.Nonce()
	hello := protocol.Message{Type: "hello", ProtocolVersion: protocol.Version, AuthMode: config.AuthDevelopment, PeerID: cid.PeerID(), Role: client.Role, Nonce: challenge.Nonce, ClientNonce: nonce, Audience: other.PeerID()}
	hello.Sig = cid.SignHandshake(hello.Type, hello.ProtocolVersion, hello.Nonce, nonce, hello.Audience, hello.Role, nil, "plaintext-development")
	if e = write(ctx, c, hello); e != nil {
		t.Fatal(e)
	}
	_, e = read(ctx, c)
	if !errors.As(e, &closeErr) || closeErr.Code != 1008 || closeErr.Reason != "hello_authentication" {
		t.Fatalf("valid signature with wrong audience accepted: %v", e)
	}
}

func TestHeartbeatKeepsResponsivePeer(t *testing.T) {
	sockets := make(chan *websocket.Conn, 1)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := websocket.Accept(w, r, nil)
		if e != nil {
			return
		}
		sockets <- c
		<-r.Context().Done()
	}))
	defer s.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	peer, _, e := websocket.Dial(ctx, "ws"+strings.TrimPrefix(s.URL, "http"), nil)
	if e != nil {
		t.Fatal(e)
	}
	defer peer.CloseNow()
	l := config.Defaults().Limits
	l.PingInterval = 10 * time.Millisecond
	l.PingTimeout = 50 * time.Millisecond
	c := newConn(ctx, "test", <-sockets, transport.Info{}, l)
	defer c.Close()
	go func() { _, _, _ = peer.Read(ctx) }()
	go func() { _, _, _ = c.socket.Read(c.ctx) }()
	go c.heartbeat()
	time.Sleep(80 * time.Millisecond)
	if c.ctx.Err() != nil {
		t.Fatal("responsive peer killed by heartbeat")
	}
}
