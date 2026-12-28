package api

import (
	"context"
	_ "github.com/chinng-inta/flooding-web-search/internal/dictionary/testdict"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/exclusion"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	idx "github.com/chinng-inta/flooding-web-search/internal/index/bleve"
	"github.com/chinng-inta/flooding-web-search/internal/node"
)

const live = `{"url":"https://live.test/a","title":"alpha live"}` + "\n" + `{"url":"https://live.test/b","title":"beta live"}` + "\n"

func adminNode(t *testing.T) *node.Node {
	t.Helper()
	id, _ := identity.Generate()
	s, e := idx.Open(filepath.Join(t.TempDir(), "index"), id.PeerID())
	if e != nil {
		t.Fatal(e)
	}
	n := node.New(context.Background(), config.Defaults(), id, s)
	t.Cleanup(func() { n.Close(); s.Close() })
	return n
}
func call(h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://127.0.0.1:8080"+path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func documents(t *testing.T, n *node.Node) uint64 {
	t.Helper()
	s, e := n.Index.Stats(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	return s.Documents
}

func TestLiveUpsertAndDeleteAreSearchable(t *testing.T) {
	n := adminNode(t)
	h := Handler(n, Options{Token: "right"})
	expect := func(w *httptest.ResponseRecorder, code int, parts ...string) {
		t.Helper()
		for _, p := range parts {
			if !strings.Contains(w.Body.String(), p) {
				t.Fatalf("%q がない: %d %s", p, w.Code, w.Body)
			}
		}
		if w.Code != code {
			t.Fatal(w.Code, w.Body)
		}
	}
	expect(call(h, "POST", "/v1/admin/records", "right", live), 200, `"records":2`, `"documents":2`)
	expect(call(h, "GET", "/v1/search?q=alpha", "", ""), 200, "https://live.test/a")
	expect(call(h, "POST", "/v1/admin/records/delete", "right", `{"urls":["https://live.test/a","https://live.test/none"]}`), 200, `"removed":1`, `"documents":1`)
	expect(call(h, "GET", "/v1/search?q=alpha", "", ""), 200, `"hits":[]`)
	// 1行でも不正なら全体を取り消す。
	expect(call(h, "POST", "/v1/admin/records", "right", live+`{"url":"https://live.test/%zz","title":"x"}`), 400, "3行")
	expect(call(h, "POST", "/v1/admin/records/delete", "right", `{"urls":[]}`), 400)
	expect(call(h, "POST", "/v1/admin/records/delete", "right", `{"urls":["not a url"]}`), 400)
	expect(call(h, "POST", "/v1/admin/records", "right", strings.Repeat("\n", config.MaxAdminBodyBytes+1)), 413)
	if documents(t, n) != 1 {
		t.Fatal("失敗した操作で索引が変わった")
	}
	n.StopAccepting()
	expect(call(h, "POST", "/v1/admin/records", "right", live), 503)
}

// 稼働中の投入にも除外が効き、件数は停止中の投入と同じ意味で返る。削除は除外中の文書にも行える。
func TestLiveUpsertReportsExcluded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "list.yaml")
	write := func(text string) {
		if e := os.WriteFile(path, []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write("urls: []\n")
	list, e := exclusion.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	n := adminNode(t)
	n.UseExclusion(list)
	h := Handler(n, Options{Token: "right"})
	bad := `{"url":"https://bad.test/1","title":"alpha"}` + "\n"
	expect := func(path, body, want string) {
		t.Helper()
		w := call(h, "POST", path, "right", body)
		if w.Code != 200 || !strings.HasPrefix(strings.TrimSpace(w.Body.String()), want) {
			t.Fatalf("%d %s、期待は%s", w.Code, w.Body, want)
		}
	}
	const add, remove = "/v1/admin/records", "/v1/admin/records/delete"
	expect(add, bad, `{"documents":1,"excluded":0,`)
	write("domains: [{domain: bad.test}]\n")
	if changed, e := list.Reload(); e != nil || !changed {
		t.Fatal(changed, e)
	}
	w := call(h, "POST", add, "right", bad+live)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"records":2`) || !strings.Contains(w.Body.String(), `"excluded":1`) || !strings.Contains(w.Body.String(), `"documents":3`) {
		t.Fatal(w.Code, w.Body)
	}
	if w = call(h, "GET", "/v1/search?q=alpha", "", ""); w.Code != 200 || strings.Contains(w.Body.String(), "bad.test") || !strings.Contains(w.Body.String(), "live.test/a") {
		t.Fatal(w.Code, w.Body)
	}
	expect(remove, `{"urls":["https://bad.test/1"]}`, `{"documents":2,`)
	expect(add, bad, `{"documents":2,"excluded":1,`) // 全件が除外でも成功する

	plain := Handler(adminNode(t), Options{Token: "right"})
	if w = call(plain, "POST", add, "right", bad); w.Code != 200 || strings.Contains(w.Body.String(), "excluded") {
		t.Fatal("一覧の設定なしの応答が変わった", w.Code, w.Body)
	}
}

func TestIndexCannotBeChangedWithoutToken(t *testing.T) {
	n := adminNode(t)
	deletion := `{"urls":["https://live.test/a"]}`
	refuse := func(h http.Handler, token string, code int) {
		t.Helper()
		for path, body := range map[string]string{"/v1/admin/records": live, "/v1/admin/records/delete": deletion} {
			if w := call(h, "POST", path, token, body); w.Code != code {
				t.Fatalf("%s token=%q => %d", path, token, w.Code)
			}
		}
		if documents(t, n) != 0 {
			t.Fatal("索引が変わった")
		}
	}
	h := Handler(n, Options{Token: "right"})
	refuse(h, "", 401)
	refuse(h, "wrong", 401)
	refuse(Handler(n, Options{}), "", 503) // 合言葉を作れなかった場合
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		if w := call(h, method, "/v1/admin/records", "right", live); w.Code != 405 {
			t.Fatal(method, w.Code)
		}
	}
	// 合言葉があっても、外部のHostやブラウザの別サイトからは通さない。
	for name, change := range map[string]func(*http.Request){
		"host":   func(r *http.Request) { r.Host = "relay.example.com" },
		"origin": func(r *http.Request) { r.Header.Set("Origin", "https://attacker.test") },
		"site":   func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
	} {
		r := httptest.NewRequest("POST", "http://127.0.0.1:8080/v1/admin/records", strings.NewReader(live))
		r.Header.Set("Authorization", "Bearer right")
		change(r)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal(name, w.Code)
		}
	}
	// 同じホストのプロキシがHostを書き換えてAPIへ転送しても通らない。
	backend := httptest.NewServer(h)
	defer backend.Close()
	target, _ := url.Parse(backend.URL)
	proxy := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.SetXForwarded()
	}})
	defer proxy.Close()
	for _, path := range []string{"/v1/admin/records", "/v1/admin/records/delete"} {
		res, e := http.Post(proxy.URL+path, "application/json", strings.NewReader(live))
		if e != nil {
			t.Fatal(e)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatal("プロキシ経由で通った", path, res.StatusCode)
		}
	}
	if documents(t, n) != 0 {
		t.Fatal("プロキシ経由で索引が変わった")
	}
}

func TestTokenFileIsPrivateAndRotates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "admin.token")
	first, e := CreateToken(path)
	if e != nil {
		t.Fatal(e)
	}
	second, e := CreateToken(path)
	if e != nil || first == second || len(second) < 40 {
		t.Fatal("作り直していない", e)
	}
	if got, e := ReadToken(path); e != nil || got != second {
		t.Fatal(e)
	}
	if info, _ := os.Stat(path); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode())
	}
	if _, e := CreateToken(filepath.Join(path, "none", "x")); e == nil {
		t.Fatal("保存できないのに成功した")
	}
}

// 状態一覧は合言葉を求め、検索語・合言葉・秘密鍵を含まない。
func TestDetailedStatusNeedsTokenAndHidesSecrets(t *testing.T) {
	n := adminNode(t)
	h := Handler(n, Options{Token: "right-token", Certificate: func() *Certificate { return &Certificate{State: "certificate_expiring"} }})
	call(h, "GET", "/v1/search?q=himitsu-no-kensakugo", "", "")
	for _, token := range []string{"", "wrong"} {
		if w := call(h, "GET", "/v1/admin/status", token, ""); w.Code != 401 || strings.Contains(w.Body.String(), "ed25519") {
			t.Fatal(w.Code, w.Body)
		}
	}
	w := call(h, "GET", "/v1/admin/status", "right-token", "")
	body := w.Body.String()
	for _, want := range []string{`"documents":0`, `"protocol":"3.0"`, `"software":`, `"peers":[]`, `"queries":{}`, `"ready":true`, `"certificate_expiring"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("%s がない: %s", want, body)
		}
	}
	for _, secret := range []string{"himitsu", "right-token"} {
		if strings.Contains(body, secret) {
			t.Fatal("秘密が含まれる", body)
		}
	}
}
