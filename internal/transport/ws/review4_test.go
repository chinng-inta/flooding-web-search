package ws

import (
	"context"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/coder/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type retirementHandler struct {
	*captureHandler
	t       *Transport
	retired chan int
}

func (h retirementHandler) OnDisconnect(_ transport.Conn, _ error) {
	h.t.mu.Lock()
	active := h.t.active
	h.t.mu.Unlock()
	h.retired <- active
}
func TestPolicyRetirementReleasesAdmissionBeforeSilentCloseWait(t *testing.T) {
	sid, _ := identity.Generate()
	cid, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.Public = true
	cfg.AllowInsecureWS = true
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	tr := New(sid, cfg)
	defer tr.Close()
	h := retirementHandler{capture(), tr, make(chan int, 1)}
	finished := make(chan struct{}, 1)
	handler := tr.handler(ctx, h)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r); finished <- struct{}{} }))
	defer s.Close()
	c, _, e := websocket.Dial(ctx, "ws"+strings.TrimPrefix(s.URL, "http")+"/ws", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer c.CloseNow()
	clientConfig := cfg
	clientConfig.Public = false
	if _, e = New(cid, clientConfig).handshake(ctx, c, false, sid.PeerID(), "plaintext-development"); e != nil {
		t.Fatal(e)
	}
	select {
	case <-h.connected:
	case <-ctx.Done():
		t.Fatal("no session", ctx.Err())
	}
	tr.mu.Lock()
	before := tr.active
	tr.mu.Unlock()
	if before != 1 {
		t.Fatal(before)
	}
	start := time.Now()
	if e = c.Write(ctx, websocket.MessageText, []byte(`{"type":"unknown"}`)); e != nil {
		t.Fatal(e)
	}
	// 客先ではreadしないので、closeフレームへの応答も返らない。
	select {
	case active := <-h.retired:
		if active != 0 {
			t.Fatal("slot retained during close", active)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("retirement waited for remote close")
	}
	select {
	case <-finished:
		if time.Since(start) > 2*config.PolicyCloseTimeout {
			t.Fatal("close wait exceeded deadline")
		}
	case <-time.After(2 * config.PolicyCloseTimeout):
		t.Fatal("silent peer held handler")
	}
}
