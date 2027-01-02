package settings

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
)

func key(t *testing.T) string {
	id, e := identity.Generate()
	if e != nil {
		t.Fatal(e)
	}
	return id.PeerID()
}

func TestPeersAndReopen(t *testing.T) {
	c := config.Defaults()
	c.Serve = false
	c.Peers = []config.Peer{{URL: "wss://a.test/ws", PeerID: key(t)}, {URL: "wss://b.test/ws", PeerID: key(t)}}
	path := filepath.Join(t.TempDir(), "settings.json")
	s, e := Open(path, c)
	if e != nil {
		t.Fatal(e)
	}
	if got := s.Peers(s.Get()); len(got) != 2 || s.Serving(s.Get()) {
		t.Fatal("差分がないのに変わる", got)
	}
	added, yes := Peer{URL: "wss://c.test/ws", PeerID: key(t), AuthMode: config.AuthTLS}, true
	if _, e = s.Update(func(v *Settings) error {
		v.RemovedPeers, v.AddedPeers, v.Serve = []string{"wss://a.test/ws"}, []Peer{added}, &yes
		return nil
	}, nil); e != nil {
		t.Fatal(e)
	}
	again, e := Open(path, c)
	if e != nil {
		t.Fatal(e)
	}
	got := again.Peers(again.Get())
	if len(got) != 2 || got[0].URL != "wss://b.test/ws" || got[1].URL != "wss://c.test/ws" || !again.Serving(again.Get()) {
		t.Fatalf("再起動で戻る: %+v", got)
	}
	// 公開ピアでは、画面の差分を使わない。
	c.Public, c.TLSCert, c.TLSKey = true, "x", "y"
	public, e := Open(path, c)
	if e != nil {
		t.Fatal(e)
	}
	if got := public.Peers(public.Get()); len(got) != 2 || got[0].URL != "wss://a.test/ws" || public.Serving(public.Get()) {
		t.Fatalf("公開ピアの接続先が変わる: %+v", got)
	}
	for _, bad := range [][]Peer{
		{{URL: "wss://d.test/ws", PeerID: "", AuthMode: config.AuthTLS}}, {{URL: "http://d.test/", PeerID: key(t), AuthMode: config.AuthTLS}}, {{URL: "ws://d.test/", PeerID: key(t), AuthMode: config.AuthTLS}}, {{URL: "wss://d.test/", PeerID: key(t), AuthMode: ""}},
		{{URL: "wss://b.test/ws", PeerID: key(t), AuthMode: config.AuthTLS}}, {{URL: "wss://d.test/ws", PeerID: c.Peers[1].PeerID, AuthMode: config.AuthTLS}}, {added, added},
	} {
		if _, e := s.Update(func(v *Settings) error { v.AddedPeers = bad; return nil }, nil); e == nil {
			t.Errorf("受け付けた: %+v", bad)
		}
	}
	if len(s.Get().AddedPeers) != 1 {
		t.Error("失敗した変更が残る")
	}
	os.WriteFile(path, []byte(`{"removed_peers":[`), 0o600)
	if _, e := Open(path, config.Defaults()); e == nil {
		t.Error("壊れた設定で起動する")
	}
}

// 壊れた差分を、変更なしとして使わない。外した中継への接続や、止めた提供が戻ってしまう。
func TestOpenRejectsDamagedFile(t *testing.T) {
	for raw, ok := range map[string]bool{`{}`: true, `{"serve":false,"crawler":{}}`: true, ``: false, `null`: false, `{"serve":false}{}`: false, `{"serve":false} x`: false} {
		path := filepath.Join(t.TempDir(), "settings.json")
		if e := os.WriteFile(path, []byte(raw), 0o600); e != nil {
			t.Fatal(e)
		}
		if _, e := Open(path, config.Defaults()); (e == nil) != ok {
			t.Errorf("%q: %v", raw, e)
		}
	}
}

func TestCrawlerCheckAndNext(t *testing.T) {
	ok := Crawler{Mode: CrawlWeb, Agent: "my-crawler/1.0 (+https://www.example.net/bot)", Wikipedia: []string{"ja"}, Limit: 100, Provider: "jev", Scheduled: true, DailyAt: "04:00", TimeZone: "Asia/Tokyo"}
	if e := ok.check(); e != nil {
		t.Fatal(e)
	}
	for name, change := range map[string]func(*Crawler){
		"webに分類なし": func(c *Crawler) { c.Provider = "" }, "名乗りなし": func(c *Crawler) { c.Agent = "" }, "時刻": func(c *Crawler) { c.DailyAt = "25:00" },
		"時間帯": func(c *Crawler) { c.TimeZone = "Mars/Base" }, "時間帯なし": func(c *Crawler) { c.TimeZone = "" }, "件数": func(c *Crawler) { c.Limit = 0 },
		"入口なし": func(c *Crawler) { c.Wikipedia = nil }, "分類サービス": func(c *Crawler) { c.Provider = "x" }, "モデル名": func(c *Crawler) { c.Model = "a\nb" },
	} {
		c := ok.clone()
		change(&c)
		if c.check() == nil {
			t.Errorf("受け付けた: %s", name)
		}
	}
	now := time.Date(2027, 1, 2, 19, 0, 0, 0, time.UTC) // 東京では1月3日の4:00ちょうど
	next, e := ok.Next(now)
	if e != nil || !next.Equal(now.Add(24*time.Hour)) {
		t.Fatal(next, e)
	}
	if next, _ = ok.Next(now.Add(-time.Minute)); !next.Equal(now) {
		t.Fatal(next)
	}
}
