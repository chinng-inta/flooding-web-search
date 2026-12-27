package ws

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/coder/websocket"
)

func TestSignedTLSHandshakeAndPin(t *testing.T) {
	serverID, _ := identity.Generate()
	clientID, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.Public = true
	server := New(serverID, cfg)
	cfg.Public = false
	client := New(clientID, cfg)
	results := make(chan error, 3)
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := websocket.Accept(w, r, nil)
		if e != nil {
			results <- e
			return
		}
		defer c.CloseNow()
		channel, err := binding(r.TLS)
		if err != nil {
			results <- err
			return
		}
		_, e = server.handshake(context.Background(), c, true, "", channel)
		results <- e
	}))
	defer s.Close()
	dial := func(pin string) error {
		c, resp, e := websocket.Dial(context.Background(), "wss"+strings.TrimPrefix(s.URL, "https"), &websocket.DialOptions{HTTPClient: s.Client()})
		if e != nil {
			return e
		}
		defer c.CloseNow()
		channel, err := binding(resp.TLS)
		if err != nil {
			return err
		}
		_, e = client.handshake(context.Background(), c, false, pin, channel)
		return e
	}
	if e := dial(serverID.PeerID()); e != nil {
		t.Fatal(e)
	}
	if e := <-results; e != nil {
		t.Fatal(e)
	}
	if e := dial(clientID.PeerID()); e == nil {
		t.Fatal("異なる接続先鍵を受理")
	}
	<-results
	c, _, e := websocket.Dial(context.Background(), "wss"+strings.TrimPrefix(s.URL, "https"), &websocket.DialOptions{HTTPClient: s.Client()})
	if e != nil {
		t.Fatal(e)
	}
	defer c.CloseNow()
	challenge, e := read(context.Background(), c)
	if e != nil {
		t.Fatal(e)
	}
	hello := protocol.Message{Type: "hello", PeerID: clientID.PeerID(), ProtocolVersion: protocol.Version, Nonce: challenge.Nonce, Role: client.Role}
	hello.Sig = clientID.SignHandshake("hello", protocol.Version, "古いnonce", "client", serverID.PeerID(), hello.Role, nil, "binding")
	if e = write(context.Background(), c, hello); e != nil {
		t.Fatal(e)
	}
	if e = <-results; e == nil {
		t.Fatal("replay署名を受理")
	}
}
