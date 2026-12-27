package ws

import (
	"context"
	"errors"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/coder/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReplayAckRejectedEvenWithPinnedPeer(t *testing.T) {
	serverID, _ := identity.Generate()
	clientID, _ := identity.Generate()
	cfg := config.Defaults()
	client := New(clientID, cfg)
	nonce, _ := identity.Nonce()
	role := protocol.Role{Public: true, Serve: true}
	challenge := protocol.Message{Type: "challenge", ProtocolVersion: protocol.Version, AuthMode: config.AuthDevelopment, PeerID: serverID.PeerID(), Role: role, Nonce: nonce}
	challenge.Sig = serverID.SignHandshake(challenge.Type, protocol.Version, nonce, "", "", role, nil, "plaintext-development")
	var saved protocol.Message
	attempts := make(chan error, 2)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := websocket.Accept(w, r, nil)
		if e != nil {
			attempts <- e
			return
		}
		defer c.CloseNow()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if e = write(ctx, c, challenge); e != nil {
			attempts <- e
			return
		}
		hello, e := read(ctx, c)
		if e != nil {
			attempts <- e
			return
		}
		if saved.Type == "" {
			saved = protocol.Message{Type: "hello_ack", ProtocolVersion: protocol.Version, AuthMode: config.AuthDevelopment, PeerID: serverID.PeerID(), Role: role, Nonce: nonce, ClientNonce: hello.ClientNonce, Audience: clientID.PeerID()}
			saved.Sig = serverID.SignHandshake(saved.Type, protocol.Version, nonce, saved.ClientNonce, saved.Audience, role, nil, "plaintext-development")
		}
		attempts <- write(ctx, c, saved)
	}))
	defer s.Close()
	dial := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		c, _, e := websocket.Dial(ctx, "ws"+strings.TrimPrefix(s.URL, "http"), nil)
		if e != nil {
			return e
		}
		defer c.CloseNow()
		_, e = client.handshake(ctx, c, false, serverID.PeerID(), "plaintext-development")
		return e
	}
	if e := dial(); e != nil {
		t.Fatal(e)
	}
	if e := <-attempts; e != nil {
		t.Fatal(e)
	}
	if e := dial(); e == nil {
		t.Fatal("captured ack accepted on a new client nonce")
	}
	<-attempts
}

func TestTLSChallengeCannotMoveToAnotherConnection(t *testing.T) {
	serverID, _ := identity.Generate()
	clientID, _ := identity.Generate()
	client := New(clientID, config.Defaults())
	nonce, _ := identity.Nonce()
	role := protocol.Role{Public: true}
	var saved protocol.Message
	attempts := make(chan error, 2)
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := websocket.Accept(w, r, nil)
		if e != nil {
			attempts <- e
			return
		}
		defer c.CloseNow()
		if saved.Type == "" {
			channel, e := binding(r.TLS)
			if e != nil {
				attempts <- e
				return
			}
			saved = protocol.Message{Type: "challenge", ProtocolVersion: protocol.Version, AuthMode: config.AuthTLS, PeerID: serverID.PeerID(), Role: role, Nonce: nonce}
			saved.Sig = serverID.SignHandshake(saved.Type, protocol.Version, nonce, "", "", role, nil, channel)
		}
		attempts <- write(context.Background(), c, saved)
		_, _ = read(context.Background(), c)
	}))
	defer s.Close()
	// 最初の接続から署名challengeを保存。2回目のTLS exporterは異なる。
	c, _, e := websocket.Dial(context.Background(), "wss"+strings.TrimPrefix(s.URL, "https"), &websocket.DialOptions{HTTPClient: s.Client()})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = read(context.Background(), c); e != nil {
		t.Fatal(e)
	}
	c.CloseNow()
	<-attempts
	c, res, e := websocket.Dial(context.Background(), "wss"+strings.TrimPrefix(s.URL, "https"), &websocket.DialOptions{HTTPClient: s.Client()})
	if e != nil {
		t.Fatal(e)
	}
	defer c.CloseNow()
	channel, e := binding(res.TLS)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = client.handshake(context.Background(), c, false, serverID.PeerID(), channel); e == nil {
		t.Fatal("TLS channel transplant accepted")
	}
	<-attempts
}

func TestWriterSeparatesQueryContextAndBoundsQueue(t *testing.T) {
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
	peer, _, e := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(s.URL, "http"), nil)
	if e != nil {
		t.Fatal(e)
	}
	defer peer.CloseNow()
	socket := <-sockets
	limits := config.Defaults().Limits
	limits.WriterQueue = 1
	c := newConn(context.Background(), "test", socket, transport.Info{}, limits)
	defer c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	m := protocol.Message{Type: "result", QueryID: "first"}
	queuedFirst, e := c.enqueue(ctx, m)
	if e != nil {
		t.Fatal(e)
	}
	if e = c.Send(context.Background(), m); !errors.Is(e, transport.ErrQueueFull) {
		t.Fatalf("queue saturation: %v", e)
	}
	cancel()
	go c.writer()
	select {
	case <-queuedFirst.done:
		if !errors.Is(queuedFirst.err, context.Canceled) {
			t.Fatal(queuedFirst.err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled queue entry retained")
	}
	// 期限切れの未送信フレームは書かず、共有ソケットで次のメッセージを送る。
	if e = c.Send(ctx, m); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	m.QueryID = "second"
	if e = c.Send(context.Background(), m); e != nil {
		t.Fatal(e)
	}
	if got, e := read(context.Background(), peer); e != nil || got.QueryID != "second" {
		t.Fatalf("socket killed by query cancellation: %+v %v", got, e)
	}
}

func TestHeartbeatClosesSilentPeer(t *testing.T) {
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
	peer, _, e := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(s.URL, "http"), nil)
	if e != nil {
		t.Fatal(e)
	}
	defer peer.CloseNow()
	limits := config.Defaults().Limits
	limits.PingInterval = 10 * time.Millisecond
	limits.PingTimeout = 20 * time.Millisecond
	c := newConn(context.Background(), "test", <-sockets, transport.Info{}, limits)
	defer c.Close()
	go c.heartbeat()
	// peerはReadを呼ばずpongを返さない。
	select {
	case <-c.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("silent peer not detected")
	}
}

func TestConnectionCapsAndRelayPolicy(t *testing.T) {
	id, _ := identity.Generate()
	other, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.Limits.Connections = 2
	cfg.Limits.ReservedTrusted = 0
	cfg.Limits.ConnectionsPerIP = 1
	tr := New(id, cfg)
	if !tr.admit(transport.Info{PeerID: "a"}, "1") || tr.admit(transport.Info{PeerID: "b"}, "1") || !tr.admit(transport.Info{PeerID: "c"}, "2") || tr.admit(transport.Info{PeerID: "d"}, "3") {
		t.Fatal("connection caps")
	}
	tr.unadmit(transport.Info{PeerID: "a"}, "1")
	if !tr.admit(transport.Info{PeerID: "d"}, "3") {
		t.Fatal("slot not released")
	}
	info := transport.Info{PeerID: other.PeerID(), Role: protocol.Role{Public: true}}
	if tr.trusted(info) {
		t.Fatal("unlisted inbound public peer trusted")
	}
	tr.Config.TrustedRelays = []string{other.PeerID()}
	if !tr.trusted(info) {
		t.Fatal("listed relay rejected")
	}
}

func TestUnsupportedVersionCloseReason(t *testing.T) {
	id, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.Public = true
	server := New(id, cfg)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := websocket.Accept(w, r, nil)
		if e != nil {
			return
		}
		defer c.CloseNow()
		_, e = server.handshake(context.Background(), c, true, "", "plaintext-development")
		closeReason(c, e)
	}))
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c, _, e := websocket.Dial(ctx, "ws"+strings.TrimPrefix(s.URL, "http"), nil)
	if e != nil {
		t.Fatal(e)
	}
	defer c.CloseNow()
	if _, e = read(ctx, c); e != nil {
		t.Fatal(e)
	}
	if e = write(ctx, c, protocol.Message{Type: "hello", ProtocolVersion: "1.1"}); e != nil {
		t.Fatal(e)
	}
	_, e = read(ctx, c)
	var closeErr websocket.CloseError
	if !errors.As(e, &closeErr) || closeErr.Code != websocket.StatusPolicyViolation || closeErr.Reason != "protocol_version" {
		t.Fatalf("version rejection: %v", e)
	}
}

func TestPolicyCloseKeepsDialAlive(t *testing.T) {
	id, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.AllowInsecureWS = true
	cfg.Limits.ReconnectMin = 5 * time.Millisecond
	cfg.Limits.ReconnectMax = 20 * time.Millisecond
	tr := New(id, cfg)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := websocket.Accept(w, r, nil)
		if e == nil {
			defer c.CloseNow()
			c.Close(websocket.StatusPolicyViolation, "untrusted_public_peer")
		}
	}))
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	e := tr.Dial(ctx, "ws"+strings.TrimPrefix(s.URL, "http"), "", nil)
	if !errors.Is(e, context.DeadlineExceeded) {
		t.Fatalf("peer policy stopped daemon dial: %v", e)
	}
}
