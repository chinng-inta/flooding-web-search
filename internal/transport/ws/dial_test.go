package ws

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
)

func dialer(t *testing.T) *Transport {
	t.Helper()
	id, _ := identity.Generate()
	c := config.Defaults()
	c.AllowInsecureWS, c.Serve = true, false
	d := New(id, c)
	t.Cleanup(func() { d.Close() })
	return d
}

// つながらない理由を、利用者が直せるものと待てばよいものに分けて示す。
func TestProbeReasons(t *testing.T) {
	f := serve(t, config.AdmissionOpen, capture(), nil)
	d := dialer(t)
	other, _ := identity.Generate()
	check := func(p config.Peer, reason string) transport.DialStatus {
		t.Helper()
		s := d.Probe(f.ctx, p)
		if s.Reason != reason || (reason == "") != (s.State == transport.DialConnected) {
			t.Errorf("%s: %+v、期待は%q", p.URL, s, reason)
		}
		return s
	}
	if s := check(config.Peer{URL: f.endpoint, PeerID: f.server.ID.PeerID()}, ""); s.PeerID != f.server.ID.PeerID() {
		t.Error("相手の鍵を返さない")
	}
	check(config.Peer{URL: f.endpoint, PeerID: other.PeerID()}, transport.DialPeerID)
	check(config.Peer{URL: "http://127.0.0.1/"}, transport.DialInvalid)

	l, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := l.Addr().String()
	l.Close()
	check(config.Peer{URL: "ws://" + closed + "/ws"}, transport.DialUnreachable)

	tls := httptest.NewTLSServer(http.NotFoundHandler())
	defer tls.Close()
	check(config.Peer{URL: "wss" + strings.TrimPrefix(tls.URL, "https")}, transport.DialCertificate)

	for version, want := range map[string]string{"9.0": "9.0", "<img src=x>": ""} {
		old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, e := websocket.Accept(w, r, nil)
			if e != nil {
				return
			}
			b, _ := json.Marshal(protocol.Message{Type: "challenge", ProtocolVersion: version})
			_ = c.Write(r.Context(), websocket.MessageText, b)
			_, _, _ = c.Read(r.Context())
		}))
		if s := check(config.Peer{URL: "ws" + strings.TrimPrefix(old.URL, "http")}, transport.DialVersion); s.RemoteVersion != want {
			t.Errorf("相手の版: %q", s.RemoteVersion)
		}
		old.Close()
	}
}

// 確かめるだけのときは、自分の鍵も役割も相手に送らない。
func TestProbeSendsNothing(t *testing.T) {
	sent := make(chan int, 1)
	id, _ := identity.Generate()
	c := config.Defaults()
	c.Public, c.AllowInsecureWS = true, true
	s := New(id, c)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket, e := websocket.Accept(w, r, nil)
		if e != nil {
			return
		}
		nonce, _ := identity.Nonce()
		m := protocol.Message{Type: "challenge", ProtocolVersion: protocol.Version, AuthMode: config.AuthDevelopment, PeerID: id.PeerID(), Role: s.Role, Features: s.Features, Nonce: nonce}
		m.Sig = id.SignHandshake(m.Type, m.ProtocolVersion, nonce, "", "", m.Role, m.Features, "plaintext-development")
		_ = write(r.Context(), socket, m)
		_, b, _ := socket.Read(r.Context())
		sent <- len(b)
	}))
	defer server.Close()
	if r := dialer(t).Probe(context.Background(), config.Peer{URL: "ws" + strings.TrimPrefix(server.URL, "http"), PeerID: id.PeerID()}); r.State != transport.DialConnected {
		t.Fatalf("%+v", r)
	}
	if n := <-sent; n != 0 {
		t.Fatalf("%dバイト送った", n)
	}
}

func TestDialPeerReportsAndReconnectsWithNewRole(t *testing.T) {
	h := capture()
	f := serve(t, config.AdmissionOpen, h, nil)
	d := dialer(t)
	p := config.Peer{URL: f.endpoint, PeerID: f.server.ID.PeerID()}
	for _, serve := range []bool{false, true} {
		d.SetServe(serve)
		ctx, cancel := context.WithCancel(f.ctx)
		states := make(chan transport.DialStatus, 8)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = d.DialPeer(ctx, p, capture(), func(s transport.DialStatus) { states <- s })
		}()
		select {
		case s := <-states:
			if s.State != transport.DialConnected {
				t.Fatalf("%+v", s)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("つながらない")
		}
		if c := <-h.connected; c.Info().Role.Serve != serve {
			t.Fatalf("役割が伝わらない: %v", serve)
		}
		cancel()
		<-done
		f.waitCount(t, 0)
	}
	// 断られた理由を伝える。
	f.update(t, "blocked: ["+d.ID.PeerID()+"]\n")
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	states := make(chan transport.DialStatus, 8)
	go d.DialPeer(ctx, p, capture(), func(s transport.DialStatus) { states <- s })
	for s := range states {
		if s.State == transport.DialRetrying {
			if s.Reason != transport.DialRefused || s.Detail != "not_admitted" || s.Retry.IsZero() {
				t.Fatalf("%+v", s)
			}
			break
		}
	}
}
