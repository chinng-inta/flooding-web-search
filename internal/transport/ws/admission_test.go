package ws

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/admission"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/node"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/coder/websocket"
)

type fixture struct {
	server   *Transport
	endpoint string
	list     string
	ctx      context.Context
}

func serve(t *testing.T, mode string, h transport.Handler, change func(*config.Config)) *fixture {
	t.Helper()
	id, _ := identity.Generate()
	c := config.Defaults()
	c.Public, c.AllowInsecureWS = true, true
	c.Admission.Mode = mode
	c.Admission.ListFile = filepath.Join(t.TempDir(), "peers.yaml")
	if change != nil {
		change(&c)
	}
	if e := os.WriteFile(c.Admission.ListFile, []byte("blocked: []\n"), 0o600); e != nil {
		t.Fatal(e)
	}
	list, e := admission.Open(c)
	if e != nil {
		t.Fatal(e)
	}
	server := New(id, c)
	server.Admission = list
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	backend := httptest.NewServer(server.handler(ctx, h))
	t.Cleanup(func() { cancel(); server.Close(); backend.Close() })
	return &fixture{server, "ws" + strings.TrimPrefix(backend.URL, "http") + "/ws", c.Admission.ListFile, ctx}
}
func (f *fixture) update(t *testing.T, text string) {
	t.Helper()
	if e := os.WriteFile(f.list, []byte(text), 0o600); e != nil {
		t.Fatal(e)
	}
	if changed, e := f.server.Admission.Reload(); e != nil || !changed {
		t.Fatal(changed, e)
	}
	f.server.EnforceAdmission()
}
func (f *fixture) join(t *testing.T, id *identity.Identity) *websocket.Conn {
	t.Helper()
	c := config.Defaults()
	c.AllowInsecureWS = true
	socket, _, e := websocket.Dial(f.ctx, f.endpoint, nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { socket.CloseNow() })
	if _, e = New(id, c).handshake(f.ctx, socket, false, "", "plaintext-development"); e != nil {
		t.Fatal(e)
	}
	return socket
}
func expectDenied(t *testing.T, ctx context.Context, c *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, _, e := c.Read(ctx)
	if websocket.CloseStatus(e) != websocket.StatusPolicyViolation || !strings.Contains(e.Error(), "not_admitted") {
		t.Fatalf("拒否されない: %v", e)
	}
}
func (f *fixture) count() int {
	f.server.mu.Lock()
	defer f.server.mu.Unlock()
	return len(f.server.conns)
}
func (f *fixture) waitCount(t *testing.T, want int) {
	t.Helper()
	for end := time.Now().Add(4 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if f.count() == want {
			return
		}
	}
	t.Fatalf("接続数=%d 期待=%d", f.count(), want)
}

func TestBlockDisconnectsLivePeerAndRefusesReconnect(t *testing.T) {
	h := capture()
	f := serve(t, config.AdmissionOpen, h, nil)
	bad, _ := identity.Generate()
	good, _ := identity.Generate()
	badConn := f.join(t, bad)
	f.join(t, good)
	f.waitCount(t, 2)
	if info := (<-h.connected).Info(); info.Address != "127.0.0.1" || info.AddressRange != "127.0.0.0/24" {
		t.Fatalf("接続元: %+v", info)
	}
	f.update(t, "blocked: [\""+bad.PeerID()+"\"]\n")
	expectDenied(t, f.ctx, badConn)
	f.waitCount(t, 1)
	expectDenied(t, f.ctx, f.join(t, bad))
	f.update(t, "blocked: []\n")
	f.join(t, bad)
	f.waitCount(t, 2)
}

func TestBlockCutsPeerThatIgnoresClose(t *testing.T) {
	f := serve(t, config.AdmissionOpen, capture(), nil)
	bad, _ := identity.Generate()
	f.join(t, bad) // 読み取らないので、closeに応答しない。
	f.waitCount(t, 1)
	f.update(t, "blocked: [\""+bad.PeerID()+"\"]\n")
	f.waitCount(t, 0)
}

func TestAllowlistAcceptsOnlyListedKeys(t *testing.T) {
	f := serve(t, config.AdmissionAllowlist, capture(), nil)
	id, _ := identity.Generate()
	expectDenied(t, f.ctx, f.join(t, id))
	f.update(t, "allowed: [\""+id.PeerID()+"\"]\n")
	conn := f.join(t, id)
	f.waitCount(t, 1)
	f.update(t, "allowed: []\n")
	expectDenied(t, f.ctx, conn)
}

func TestIPRange(t *testing.T) {
	for raw, want := range map[string]string{"192.0.2.9": "192.0.2.0/24", "::ffff:192.0.2.9": "192.0.2.0/24", "2001:db8:1:2::3": "2001:db8:1::/48"} {
		if got := ipRange(raw); got != want {
			t.Errorf("%s: %s", raw, got)
		}
	}
}

// 実WebSocketで多数の鍵を接続し、検索語が届く相手の数を数える。
func TestMassFakePeersOverWebSocket(t *testing.T) {
	c := config.Defaults()
	c.Public = true
	owner, _ := identity.Generate()
	n := node.New(context.Background(), c, owner, nil)
	defer n.Close()
	f := serve(t, config.AdmissionOpen, n, func(c *config.Config) {
		c.Limits.ConnectionsPerIP = 100
		c.Limits.HandshakeRate, c.Limits.HandshakeBurst = 1000, 1000
	})
	n.Admission = f.server.Admission
	received := make(chan string, 1000)
	join := func() string {
		id, _ := identity.Generate()
		conn := f.join(t, id)
		go func() {
			for {
				q, e := read(f.ctx, conn)
				if e != nil {
					return
				}
				received <- id.PeerID()
				if write(f.ctx, conn, protocol.Message{Type: "done", QueryID: q.QueryID, From: id.PeerID()}) != nil {
					return
				}
			}
		}()
		return id.PeerID()
	}
	honest := join()
	for i := 0; i < 60; i++ {
		join()
	}
	f.waitCount(t, 61)
	f.update(t, "allowed: [\""+honest+"\"]\n")
	for i := 0; i < config.QueryBurst; i++ {
		resp, e := n.Search(f.ctx, "search", node.Options{})
		if e != nil || !resp.Complete {
			t.Fatalf("%+v %v", resp, e)
		}
		reached := 0
		sawHonest := false
		for len(received) > 0 {
			if <-received == honest {
				sawHonest = true
			} else {
				reached++
			}
		}
		if reached != config.PushDownPerRange || !sawHonest {
			t.Fatalf("偽ピアへの送信=%d 正規ピア=%v", reached, sawHonest)
		}
	}
}
