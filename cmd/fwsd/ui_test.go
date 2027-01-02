package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// screenは、ブラウザーの代わりに画面の窓口を使う。
type screen struct {
	t    *testing.T
	base string
	key  string
}

func (s *screen) do(method, path string, body any, change func(*http.Request)) (int, map[string]any) {
	s.t.Helper()
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	r, e := http.NewRequest(method, s.base+path, bytes.NewReader(raw))
	if e != nil {
		s.t.Fatal(e)
	}
	if s.key != "" {
		r.Header.Set("Authorization", "Bearer "+s.key)
	}
	if change != nil {
		change(r)
	}
	res, e := http.DefaultClient.Do(r)
	if e != nil {
		s.t.Fatal(e)
	}
	defer res.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}
func (s *screen) ok(method, path string, body any) map[string]any {
	s.t.Helper()
	code, out := s.do(method, path, body, nil)
	if code != 200 {
		s.t.Fatal(method, path, code, out)
	}
	return out
}
func (s *screen) fails(method, path string, body any, status int, code string) {
	s.t.Helper()
	if got, out := s.do(method, path, body, nil); got != status || out["code"] != code {
		s.t.Fatal(method, path, got, out)
	}
}

func adminPost(t *testing.T, d *daemon, path string) (int, map[string]any) {
	t.Helper()
	token, e := os.ReadFile(filepath.Join(d.dir, "admin.token"))
	if e != nil {
		t.Fatal(e)
	}
	r, _ := http.NewRequest("POST", "http://"+d.api+path, nil)
	r.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	res, e := http.DefaultClient.Do(r)
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

// openScreenは、fws uiと同じ手順で画面を開く。使った符号も返す。
func openScreen(t *testing.T, d *daemon) (*screen, string) {
	t.Helper()
	code, out := adminPost(t, d, "/v1/admin/ui-link")
	if code != 200 {
		t.Fatal(code, out)
	}
	u, e := url.Parse(out["url"].(string))
	if e != nil {
		t.Fatal(e)
	}
	s := &screen{t: t, base: "http://" + u.Host}
	s.key = s.ok("POST", "/api/session", map[string]string{"code": u.Fragment})["key"].(string)
	return s, u.Fragment
}

func peerOf(t *testing.T, state map[string]any, url string) map[string]any {
	t.Helper()
	for _, p := range state["peers"].([]any) {
		if p := p.(map[string]any); p["url"] == url {
			return p
		}
	}
	t.Fatal("一覧にない", url, state["peers"])
	return nil
}

func until(t *testing.T, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("待っても変わらない:", what)
		}
	}
}

func hits(d *daemon, q string) int {
	_, body := d.get("/v1/search?q=" + url.QueryEscape(q))
	var out struct{ Hits []any }
	_ = json.Unmarshal([]byte(body), &out)
	return len(out.Hits)
}

const seedLine = `{"url":"https://a.example.test/post/0","title":"bread recipe","lang":"en","categories":[{"path":"/Life","p":1}],"fetched_at":"2026-10-04T00:00:00Z","classifier":{"model":"none","taxonomy_version":""}}`

func TestScreenIsOptInAndNeedsLink(t *testing.T) {
	quiet := start(t, "")
	if code, _ := adminPost(t, quiet, "/v1/admin/ui-link"); code != 404 {
		t.Fatal("設定していないのに画面がある", code)
	}
	listen := freeAddress(t)
	d := startWith(t, t.TempDir(), func(*daemon) string { return fmt.Sprintf("ui: {listen: %q}\n", listen) })
	s, used := openScreen(t, d)
	s.ok("GET", "/api/state", nil)
	s.fails("POST", "/api/session", map[string]string{"code": used}, 401, "link_expired")
	s.fails("POST", "/api/session", map[string]string{"code": ""}, 401, "link_expired")

	visitor := &screen{t: t, base: s.base}
	for _, path := range []string{"/api/state", "/api/guard", "/api/crawler", "/api/nothing"} {
		visitor.fails("GET", path, nil, 401, "session_expired")
	}
	for name, change := range map[string]func(*http.Request){
		"別の名前":     func(r *http.Request) { r.Host = "evil.example:80" },
		"他サイト":     func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"別のポート":    func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") },
		"他のOrigin": func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") },
	} {
		if code, out := s.do("PUT", "/api/language", map[string]string{"language": "ja"}, change); code != 403 {
			t.Error(name, code, out)
		}
	}
	res, e := http.Get(s.base + "/")
	if e != nil {
		t.Fatal(e)
	}
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(string(page), "app.js") || !strings.Contains(res.Header.Get("Content-Security-Policy"), "default-src 'none'") || len(res.Cookies()) != 0 {
		t.Fatal(res.StatusCode, res.Header)
	}
	// 検索や管理のAPIは、画面の待ち受け口には出さない。
	for _, path := range []string{"/v1/status", "/v1/admin/status", "/metrics"} {
		if code, _ := s.do("GET", path, nil, nil); code != 404 {
			t.Error(path, code)
		}
	}
	s.ok("DELETE", "/api/session", nil)
	s.fails("GET", "/api/state", nil, 401, "session_expired")
	d.stop()
	d.wait(t)
}

// 接続先と提供の切り替えは、起動し直さずに効き、起動し直しても残る。
func TestScreenSwitchesPeersAndServe(t *testing.T) {
	relay := start(t, "")
	const word = "bread"
	dir, listen := t.TempDir(), freeAddress(t)
	seed := filepath.Join(dir, "seed.jsonl")
	if e := os.WriteFile(seed, []byte(seedLine+"\n"), 0o600); e != nil {
		t.Fatal(e)
	}
	target := "ws://" + relay.listen + "/ws"
	settings := func(*daemon) string {
		return fmt.Sprintf("allow_insecure_ws: true\nserve: false\nseed_file: %q\nui: {listen: %q}\npeers:\n  - url: %q\n", seed, listen, target)
	}
	d := startWith(t, dir, settings)
	s, _ := openScreen(t, d)
	connected := func() bool { return peerOf(t, s.ok("GET", "/api/state", nil), target)["state"] == "connected" }
	until(t, "接続", connected)
	state := s.ok("GET", "/api/state", nil)
	if peerOf(t, state, target)["key"] != "missing" || state["language"] != "en" || state["changed"] != false || state["documents"] != float64(1) {
		t.Fatal(state)
	}
	if got := hits(relay, word); got != 0 {
		t.Fatal("提供していないのに見つかる", got)
	}

	// 画面が「自分の索引だけ」と見せた検索は、その間につながっていても、外へ送らない。
	for _, local := range []bool{true, false} {
		got := s.ok("POST", "/api/search", map[string]any{"query": word, "local": local})
		if sent := got["stats"].(map[string]any)["sent"]; (sent == float64(0)) != local || len(got["hits"].([]any)) != 1 {
			t.Fatal(local, got)
		}
	}

	s.fails("PUT", "/api/serve", map[string]any{"serve": true}, 409, "confirm_serve")
	s.ok("PUT", "/api/serve", map[string]any{"serve": true, "confirm": true})
	until(t, "提供の開始", func() bool { return hits(relay, word) == 1 })
	s.ok("PUT", "/api/serve", map[string]any{"serve": false})
	if got := hits(relay, word); got != 0 {
		t.Fatal("止めた直後に見つかる", got)
	}

	s.ok("PUT", "/api/peers", map[string]any{"changes": map[string]bool{target: false}})
	until(t, "切断", func() bool { return s.ok("GET", "/api/state", nil)["connections"] == float64(0) })
	s.fails("PUT", "/api/peers", map[string]any{"changes": map[string]bool{"wss://unknown.example/ws": true}}, 400, "peer_invalid")
	s.fails("POST", "/api/peers", map[string]any{"url": "https://x.example/ws", "peer_id": "ed25519:x", "auth_mode": "tls_exporter"}, 400, "peer_invalid")
	for _, port := range []string{"0", "65536"} {
		for _, path := range []string{"/api/peers", "/api/peers/probe"} {
			s.fails("POST", path, map[string]any{"url": "wss://x.example:" + port + "/ws", "peer_id": state["peer_id"], "auth_mode": "tls_exporter"}, 400, "peer_invalid")
		}
	}
	official := s.ok("GET", "/api/state", nil)["peers"].([]any)[0].(map[string]any)
	s.fails("POST", "/api/peers", map[string]any{"url": "wss://copy.example/ws", "peer_id": official["peer_id"], "auth_mode": "tls_exporter"}, 400, "peer_duplicate")
	s.ok("PUT", "/api/language", map[string]string{"language": "ja"})
	s.fails("PUT", "/api/language", map[string]string{"language": "xx"}, 400, "invalid_request")
	// 別の接続先だけを変えても、外した接続先にはつながない。
	other := official["url"].(string)
	for _, on := range []bool{true, false} {
		got := s.ok("PUT", "/api/peers", map[string]any{"changes": map[string]bool{other: on}})
		if peerOf(t, got, target)["selected"] != false || peerOf(t, got, other)["selected"] != on {
			t.Fatal("変えていない接続先が変わった", got)
		}
	}
	d.stop()
	d.wait(t)

	d = startWith(t, dir, settings)
	s2, _ := openScreen(t, d)
	s.fails("GET", "/api/state", nil, 401, "session_expired") // 前の画面は使えない
	s = s2
	state = s.ok("GET", "/api/state", nil)
	if state["language"] != "ja" || state["changed"] != true || peerOf(t, state, target)["selected"] != false {
		t.Fatal(state)
	}
	s.ok("POST", "/api/settings/reset", map[string]any{"confirm": false}) // 提供しない設定なら、確認は要らない
	until(t, "設定ファイルの状態に戻した後の接続", connected)
	d.stop()
	d.wait(t)
}

// 止めていた提供が、変更の取り消しで、確認なしに始まらない。
func TestResetAsksBeforeServing(t *testing.T) {
	listen := freeAddress(t)
	d := startWith(t, t.TempDir(), func(*daemon) string { return fmt.Sprintf("serve: true\nui: {listen: %q}\n", listen) })
	s, _ := openScreen(t, d)
	s.ok("POST", "/api/settings/reset", map[string]any{"confirm": false}) // 提供したままなら、確認は要らない
	s.ok("PUT", "/api/serve", map[string]any{"serve": false})
	s.fails("POST", "/api/settings/reset", map[string]any{"confirm": false}, 409, "confirm_serve")
	if state := s.ok("GET", "/api/state", nil); state["serve"] != false || state["changed"] != true {
		t.Fatal("確認の前に変わった", state)
	}
	if state := s.ok("POST", "/api/settings/reset", map[string]any{"confirm": true}); state["serve"] != true || state["changed"] != false {
		t.Fatal(state)
	}
	d.stop()
	d.wait(t)
}

// 集めたページが公開されることを見せていない画面からは、公開を始めない。
func TestSharingNeedsWhatWasShown(t *testing.T) {
	dir, listen := t.TempDir(), freeAddress(t)
	crawler := filepath.Join(dir, "crawler")
	if e := os.MkdirAll(crawler, 0o700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(crawler, ".fwsd-crawler"), nil, 0o600); e != nil { // 前の起動で作った場所として扱わせる
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(crawler, "pending.jsonl"), []byte(seedLine+"\n"), 0o600); e != nil {
		t.Fatal(e)
	}
	d := startWith(t, dir, func(*daemon) string { return fmt.Sprintf("serve: true\nui: {listen: %q}\n", listen) })
	s, _ := openScreen(t, d)
	keys := []any{s.ok("GET", "/api/crawler/pending", nil)["items"].([]any)[0].(map[string]any)["key"]}
	s.fails("POST", "/api/crawler/pending", map[string]any{"approve": keys, "public": false}, 409, "crawl_public")

	s.ok("PUT", "/api/serve", map[string]any{"serve": false})
	crawl := map[string]any{"mode": "sites", "agent": "test/1.0 (+https://www.example.net/bot)", "seeds": []string{"https://www.example.com/"}, "limit": 5, "auto_ingest": true}
	s.ok("PUT", "/api/crawler", map[string]any{"settings": crawl, "revision": s.ok("GET", "/api/crawler", nil)["revision"]})
	s.fails("PUT", "/api/serve", map[string]any{"serve": true, "confirm": true}, 409, "confirm_serve")
	s.fails("POST", "/api/settings/reset", map[string]any{"confirm": true}, 409, "confirm_serve")
	s.ok("PUT", "/api/serve", map[string]any{"serve": true, "confirm": true, "auto_ingest": true})
	if got := s.ok("POST", "/api/crawler/pending", map[string]any{"approve": keys, "public": true}); got["added"] != float64(1) {
		t.Fatal(got)
	}
	d.stop()
	d.wait(t)
}

// 取り込みでは、どのサイトでも、書かれた上限を超えない。
func TestImportNeverRaisesLimit(t *testing.T) {
	listen := freeAddress(t)
	d := startWith(t, t.TempDir(), func(*daemon) string { return fmt.Sprintf("ui: {listen: %q}\n", listen) })
	s, _ := openScreen(t, d)
	const agent = "agent: test/1.0 (+https://www.example.net/bot)\n"
	for yaml, want := range map[string][2]any{
		"sites:\n  - {start: 'https://a.example/', limit: 10}\n  - {start: 'https://b.example/', limit: 200}\n": {float64(10), true},
		"sites:\n  - {start: 'https://a.example/', limit: 70}\n  - {start: 'https://b.example/'}\n":             {float64(50), true},
		"sites:\n  - {start: 'https://a.example/x,y', limit: 10}\n":                                             {float64(10), false},
	} {
		got := s.ok("POST", "/api/crawler/import", map[string]string{"yaml": agent + yaml})
		if limit := got["settings"].(map[string]any)["limit"]; limit != want[0] || got["limit_lowered"] != want[1] {
			t.Error(yaml, got)
		}
	}
	d.stop()
	d.wait(t)
}

// APIキーは保存できるが、画面の応答には出ない。集めたページは、確認するまで検索に出ない。
func TestScreenKeepsKeysAndHoldsPages(t *testing.T) {
	dir, listen := t.TempDir(), freeAddress(t)
	crawler := filepath.Join(dir, "crawler")
	if e := os.MkdirAll(crawler, 0o700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(crawler, ".fwsd-crawler"), nil, 0o600); e != nil { // 前の起動で作った場所として扱わせる
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(crawler, "pending.jsonl"), []byte(seedLine+"\n"+strings.ReplaceAll(seedLine, "post/0", "post/1")+"\n"), 0o600); e != nil {
		t.Fatal(e)
	}
	d := startWith(t, dir, func(*daemon) string { return fmt.Sprintf("ui: {listen: %q}\n", listen) })
	s, _ := openScreen(t, d)
	const key = "sk-secret-value-0123456789"
	s.ok("PUT", "/api/keys/openai", map[string]string{"key": key})
	s.fails("PUT", "/api/keys/other", map[string]string{"key": key}, 400, "crawl_provider")
	out, _ := json.Marshal(s.ok("GET", "/api/crawler", nil))
	if strings.Contains(string(out), key) || !strings.Contains(string(out), `"key":"file"`) {
		t.Fatal(string(out))
	}
	s.fails("POST", "/api/crawler/run", nil, 409, "crawl_not_set")

	if hits(d, "bread") != 0 {
		t.Fatal("確認前に検索に出た")
	}
	items := s.ok("GET", "/api/crawler/pending", nil)["items"].([]any)
	keys := []string{}
	for _, v := range items {
		keys = append(keys, v.(map[string]any)["key"].(string))
	}
	if len(keys) != 2 || slices.Contains(keys, "") {
		t.Fatal(items)
	}
	if got := s.ok("POST", "/api/crawler/pending", map[string]any{"approve": keys[:1], "discard": keys[1:], "public": true}); got["added"] != float64(1) {
		t.Fatal(got)
	}
	if hits(d, "bread") != 1 || s.ok("GET", "/api/crawler/pending", nil)["total"] != float64(0) {
		t.Fatal("選んだ1件だけが入っていない")
	}
	// 開いたままの古い画面が、ほかで足した守る語や、変えた巡回の設定を戻さない。
	old := s.ok("GET", "/api/guard", nil)["revision"]
	s.ok("PUT", "/api/guard", map[string]any{"words": []map[string]string{{"word": "secretname", "action": "block"}}, "allow": []string{}, "revision": old})
	s.fails("PUT", "/api/guard", map[string]any{"words": []any{}, "allow": []string{"phone"}, "revision": old}, 409, "settings_changed")
	crawl := map[string]any{"mode": "sites", "agent": "test/1.0 (+https://www.example.net/bot)", "seeds": []string{"https://www.example.com/"}, "limit": 5}
	old = s.ok("GET", "/api/crawler", nil)["revision"]
	s.ok("PUT", "/api/crawler", map[string]any{"settings": crawl, "revision": old})
	s.fails("PUT", "/api/crawler", map[string]any{"settings": crawl, "revision": old}, 409, "settings_changed")
	s.fails("POST", "/api/search", map[string]string{"query": "secretname bread"}, 422, "query_blocked")
	if got := s.ok("POST", "/api/search", map[string]string{"query": "taro@gmail.com bread"}); got["sent_query"] != "bread" || len(got["hits"].([]any)) != 1 {
		t.Fatal(got)
	}
	if got := s.ok("POST", "/api/search", map[string]string{"query": "bread"}); len(got["hits"].([]any)) != 1 {
		t.Fatal(got)
	}
	d.stop()
	d.wait(t)
}

// 公開ピアの接続、提供、巡回は、画面からは変えられない。
func TestScreenCannotChangePublicPeer(t *testing.T) {
	d := start(t, fmt.Sprintf("ui: {listen: %q}\n", freeAddress(t)))
	s, _ := openScreen(t, d)
	if s.ok("GET", "/api/state", nil)["public"] != true {
		t.Fatal("公開ピアと分からない")
	}
	for _, c := range [][2]string{{"PUT", "/api/peers"}, {"POST", "/api/peers"}, {"DELETE", "/api/peers"}, {"POST", "/api/peers/probe"}, {"POST", "/api/settings/reset"}, {"PUT", "/api/serve"}, {"PUT", "/api/crawler"}, {"POST", "/api/crawler/run"}, {"PUT", "/api/keys/openai"}} {
		s.fails(c[0], c[1], map[string]any{}, 409, "public_peer")
	}
	s.ok("PUT", "/api/language", map[string]string{"language": "fr"})
}
