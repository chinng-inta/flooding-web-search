package api

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/queryguard"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/chinng-inta/flooding-web-search/internal/transport/mem"
)

// watcherは、他のピアとして受け取った内容を記録する。
type watcher struct {
	mu  sync.Mutex
	got []protocol.Message
}

func (w *watcher) OnConnect(transport.Conn)           {}
func (w *watcher) OnDisconnect(transport.Conn, error) {}
func (w *watcher) OnMessage(c transport.Conn, m protocol.Message) {
	w.mu.Lock()
	w.got = append(w.got, m)
	w.mu.Unlock()
	if m.Type == "query" {
		go c.Send(context.Background(), protocol.Message{Type: "done", QueryID: m.QueryID})
	}
}

func TestProtectedWordsNeverReachPeers(t *testing.T) {
	g, e := queryguard.Open(filepath.Join(t.TempDir(), "query-guard.json"))
	if e != nil {
		t.Fatal(e)
	}
	n := adminNode(t)
	n.Guard = g
	peer := &watcher{}
	mem.Connect(n, transport.Info{PeerID: n.PeerID}, peer, transport.Info{PeerID: "ed25519:peer", Role: protocol.Role{Public: true, Serve: true}})
	h := Handler(n, Options{Token: "right", Guard: g})
	if w := call(h, "GET", "/v1/admin/query-guard", "", ""); w.Code != 401 {
		t.Fatal("合言葉なしで守る語を見せた", w.Code)
	}
	revised := func(body string) string {
		return strings.TrimSuffix(body, "}") + `,"revision":"` + g.Current().Revision + `"}`
	}
	words := `{"words":[{"word":"山田太郎","action":"replace","replace":"人名"},{"word":"極秘計画","action":"block"}],"allow":[]}`
	first := revised(words)
	if w := call(h, "PUT", "/v1/admin/query-guard", "right", first); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	for _, old := range []string{first, words} {
		if w := call(h, "PUT", "/v1/admin/query-guard", "right", old); w.Code != 409 {
			t.Fatal("古い内容での変更を受け付けた", w.Code, w.Body)
		}
	}
	if w := call(h, "PUT", "/v1/admin/query-guard", "right", revised(`{"words":[{"word":"x","action":"block"}]}`)); w.Code != 400 {
		t.Fatal(w.Code, w.Body)
	}
	if w := call(h, "POST", "/v1/admin/query-guard/check", "right", `{"query":"山田太郎"}`); !strings.Contains(w.Body.String(), `"sent_query":"人名"`) {
		t.Fatal(w.Body)
	}
	for _, q := range []string{"q=%E6%A5%B5%E7%A7%98%E8%A8%88%E7%94%BB", "q=a%40example.com", "q=x&lang=090-1234-5678", "q=x&category=/%E5%B1%B1%E7%94%B0%E5%A4%AA%E9%83%8E"} {
		if w := call(h, "GET", "/v1/search?"+q, "", ""); w.Code != 422 || !strings.Contains(w.Body.String(), `"code":"query_blocked"`) {
			t.Fatal(q, w.Code, w.Body)
		}
	}
	if len(peer.got) != 0 {
		t.Fatal("止めた検索語が届いた", peer.got)
	}
	if w := call(h, "GET", "/v1/search?q=%E5%B1%B1%E7%94%B0%E5%A4%AA%E9%83%8E+news&timeout=300ms", "", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"sent_query":"人名 news"`) {
		t.Fatal(w.Code, w.Body)
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if len(peer.got) == 0 || peer.got[0].Q != "人名 news" {
		t.Fatalf("送った検索語が違う: %+v", peer.got)
	}
}
