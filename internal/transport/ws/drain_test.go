package ws

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/node"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/coder/websocket"
)

func TestShutdownSendsGoingAwayAndRefusesNewConnections(t *testing.T) {
	f := serve(t, config.AdmissionOpen, capture(), nil)
	id, _ := identity.Generate()
	c := f.join(t, id)
	f.waitCount(t, 1)
	f.server.StopAccepting()
	if f.count() != 1 {
		t.Fatal("受け付け停止で既存の接続を切った")
	}
	_, resp, e := websocket.Dial(f.ctx, f.endpoint, nil)
	if e == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatal("停止中に新しい接続を受けた", e)
	}
	closed := make(chan error, 1)
	go func() { _, _, e := c.Read(f.ctx); closed <- e }()
	f.server.Shutdown()
	if e := <-closed; websocket.CloseStatus(e) != websocket.StatusGoingAway || !strings.Contains(e.Error(), "shutting_down") {
		t.Fatal("正常に閉じない", e)
	}
	f.waitCount(t, 0)
}

func TestShutdownDoesNotWaitForSilentPeer(t *testing.T) {
	f := serve(t, config.AdmissionOpen, capture(), nil)
	for range 3 {
		id, _ := identity.Generate()
		f.join(t, id) // 読まないので、closeに応答しない
	}
	f.waitCount(t, 3)
	start := time.Now()
	f.server.Shutdown()
	if d := time.Since(start); d > config.PolicyCloseTimeout+time.Second {
		t.Fatal("応答しない相手を順に待った", d)
	}
}

// OnConnectで止まり、受信処理が読み取りを始める前の状態を保つ。
type stalledHandler struct {
	*captureHandler
	release chan struct{}
}

func (h *stalledHandler) OnConnect(transport.Conn) { <-h.release }

// 受信処理が読み取り中でないと、socket.Close自身が5秒待つ。受信側と発信側の両方で期限を守る。
func TestShutdownDeadlineHoldsWhileSessionIsNotReading(t *testing.T) {
	stalled := func(t *testing.T) *stalledHandler {
		h := &stalledHandler{capture(), make(chan struct{})}
		t.Cleanup(func() { close(h.release) })
		return h
	}
	check := func(t *testing.T, tr *Transport) {
		t.Helper()
		start := time.Now()
		tr.Shutdown()
		if d := time.Since(start); d > config.PolicyCloseTimeout+time.Second {
			t.Fatal("期限を過ぎても閉じ終わらない", d)
		}
	}
	t.Run("受信側", func(t *testing.T) {
		f := serve(t, config.AdmissionOpen, stalled(t), nil)
		id, _ := identity.Generate()
		f.join(t, id)
		f.waitCount(t, 1)
		check(t, f.server)
	})
	t.Run("発信側", func(t *testing.T) {
		f := serve(t, config.AdmissionOpen, stalled(t), nil)
		id, _ := identity.Generate()
		cfg := config.Defaults()
		cfg.AllowInsecureWS = true
		client := New(id, cfg)
		go func() { _ = client.Dial(f.ctx, f.endpoint, "", stalled(t)) }()
		(&fixture{server: client}).waitCount(t, 1)
		check(t, client)
	})
}

// 相手が停止したら、相手の再起動後に短い間隔でつなぎ直す。自分が停止したら再接続しない。
func TestDialReconnectsAfterGoingAwayAndStopsOnDrain(t *testing.T) {
	f := serve(t, config.AdmissionOpen, capture(), nil)
	id, _ := identity.Generate()
	cfg := config.Defaults()
	cfg.AllowInsecureWS = true
	cfg.Limits.ReconnectMin = 10 * time.Millisecond
	client := New(id, cfg)
	finished := make(chan error, 1)
	go func() { finished <- client.Dial(f.ctx, f.endpoint, "", capture()) }()
	f.waitCount(t, 1)
	first := f.only()
	first.goAway()
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(time.Millisecond) {
		if c := f.only(); c != nil && c != first {
			break
		}
		if time.Now().After(end) {
			t.Fatal("つなぎ直さない")
		}
	}
	client.Shutdown()
	select {
	case e := <-finished:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("停止後も再接続を続けている")
	}
	f.waitCount(t, 0)
	if e := client.Dial(context.Background(), f.endpoint, "", capture()); e != nil || f.count() != 0 {
		t.Fatal("停止後に接続した", e)
	}
}

func (f *fixture) only() *conn {
	f.server.mu.Lock()
	defer f.server.mu.Unlock()
	for c := range f.server.conns {
		return c
	}
	return nil
}

func TestRejectedConnectionsAreCountedByReason(t *testing.T) {
	id, _ := identity.Generate()
	n := node.New(context.Background(), config.Defaults(), id, nil)
	defer n.Close()
	f := serve(t, config.AdmissionOpen, n, func(c *config.Config) { c.Limits.HandshakeBurst, c.Limits.HandshakeRate = 3, 0.001 })
	peer, _ := identity.Generate()
	f.join(t, peer)
	f.waitCount(t, 1)
	f.update(t, "blocked: [\""+peer.PeerID()+"\"]\n") // 接続中の遮断
	f.waitCount(t, 0)
	expectDenied(t, f.ctx, f.join(t, peer)) // 接続し直しの拒否
	other, _ := identity.Generate()
	f.join(t, other)
	if _, _, e := websocket.Dial(f.ctx, f.endpoint, nil); e == nil {
		t.Fatal("頻度の上限を超えて接続した")
	}
	got := n.Rejections().Connections
	if got["not_admitted"] != 2 || got["handshake_rate"] != 1 {
		t.Fatal(got)
	}
}
