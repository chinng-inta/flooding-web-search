package crawler

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/classifier"
	"github.com/chinng-inta/flooding-web-search/internal/record"
)

// webはホスト名ごとのページを持つ偽のWeb。すべての接続を1つの試験用サーバーへ向ける。
type web struct {
	mu     sync.Mutex
	pages  map[string]reply
	hits   []string
	active map[string]int
	server *httptest.Server
}

func newWeb(t *testing.T, pages map[string]reply) *web {
	w := &web{pages: pages, active: map[string]int{}}
	w.server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		key := r.Host + r.RequestURI
		w.mu.Lock()
		w.hits = append(w.hits, key)
		if w.active[r.Host]++; w.active[r.Host] > 1 {
			t.Errorf("同じホストへ同時に接続しました: %s", r.Host)
		}
		p, ok := w.pages[key]
		w.mu.Unlock()
		time.Sleep(time.Millisecond)
		w.mu.Lock()
		w.active[r.Host]--
		w.mu.Unlock()
		if !ok {
			p.status = 404
		}
		for k, v := range p.header {
			rw.Header().Set(k, v)
		}
		rw.WriteHeader(p.status)
		rw.Write([]byte(p.body))
	}))
	t.Cleanup(w.server.Close)
	return w
}

func (w *web) run(t *testing.T, c Web, cl classifier.Classifier) ([]string, WebReport, error) {
	t.Helper()
	config := Config{Agent: agent, Web: &c, Classifier: classifier.Config{Provider: "jev"}}
	if e := config.prepare(); e != nil {
		t.Fatal(e)
	}
	cr := New(config, cl)
	cr.client.Transport = &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, w.server.Listener.Addr().String())
	}}
	cr.wait = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	w.mu.Lock()
	w.hits = nil
	w.mu.Unlock()
	var urls []string
	report, e := cr.RunWeb(context.Background(), func(r record.Record) error { urls = append(urls, r.URL); return nil })
	slices.Sort(urls)
	return urls, report, e
}

func links(urls ...string) string {
	out := ""
	for _, u := range urls {
		out += `<a href="` + u + `">x</a>`
	}
	return out
}

func TestWebSpreadsAndResumes(t *testing.T) {
	w := newWeb(t, map[string]reply{
		"seed.test/":           page1("S", "", links("/1", "/2", "/3", "http://a.test/", "http://b.test/x.pdf", "http://10.0.0.1/", "http://localhost/", "http://bad.test/", "http://sub.bad.test/")),
		"seed.test/1":          page1("S1", "", links("http://b.test/")),
		"seed.test/2":          page1("S2", "", ""),
		"seed.test/3":          page1("S3", "", ""),
		"a.test/":              page1("A", "", links("http://seed.test/", "http://c.test/", "/ng")),
		"a.test/robots.txt":    {200, nil, "User-agent: *\nDisallow: /ng"},
		"b.test/":              page1("B", "", ""),
		"c.test/robots.txt":    {503, nil, ""},
		"seed.test/robots.txt": {404, nil, ""},
	})
	c := Web{Seeds: []string{"http://seed.test/"}, PerHost: 2, State: filepath.Join(t.TempDir(), "x", "web.db"), Exclude: []string{"bad.test"}}
	urls, report, e := w.run(t, c, classifier.Noop{})
	if want := []string{"http://a.test/", "http://b.test/", "http://seed.test/", "http://seed.test/1"}; e != nil || !reflect.DeepEqual(urls, want) {
		t.Fatal(urls, report, e)
	}
	if report.Hosts != 4 || report.Failed != 1 || report.Skipped["robots"] != 1 || report.Records != 4 {
		t.Error(report)
	}
	for _, h := range w.hits {
		if strings.Contains(h, "bad.test") || strings.HasPrefix(h, "10.") || strings.HasPrefix(h, "localhost") || h == "a.test/ng" || h == "b.test/x.pdf" {
			t.Errorf("取得してはいけません: %s", h)
		}
	}
	// 2回目は続きから始め、取得したページは取得しない。
	if urls, _, e = w.run(t, c, classifier.Noop{}); e != nil || !reflect.DeepEqual(urls, []string{"http://seed.test/2", "http://seed.test/3"}) {
		t.Fatal(urls, e)
	}
	if urls, _, e = w.run(t, c, classifier.Noop{}); e != nil || len(urls) != 0 {
		t.Fatal(urls, e)
	}
}

func TestWebLimits(t *testing.T) {
	pages, seeds := map[string]reply{}, []string{}
	for i := range 20 {
		h := fmt.Sprintf("h%d.test", i)
		seeds = append(seeds, "http://"+h+"/")
		var more []string
		for j := range 10 {
			more = append(more, fmt.Sprintf("/%d", j))
			pages[fmt.Sprintf("%s/%d", h, j)] = page1("T", "", "")
		}
		pages[h+"/"] = page1("T", "", links(more...))
	}
	// 同じドメインのサブドメインは、1回の実行で1つだけ回る。
	for i := range 5 {
		seeds = append(seeds, fmt.Sprintf("http://s%d.trap.test/", i))
		pages[fmt.Sprintf("s%d.trap.test/", i)] = page1("T", "", "")
	}
	w := newWeb(t, pages)
	c := Web{Seeds: seeds, Limit: 23, PerHost: 3, MaxHost: 4, Workers: 8, State: filepath.Join(t.TempDir(), "web.db")}
	if urls, report, e := w.run(t, c, classifier.Noop{}); e != nil || len(urls) != 23 || report.Fetched != 23 {
		t.Fatal(len(urls), report, e)
	}
	c.Limit = 1000
	all, trap := 0, 0
	for range 6 {
		urls, _, e := w.run(t, c, classifier.Noop{})
		if e != nil {
			t.Fatal(e)
		}
		n := 0
		for _, u := range urls {
			if strings.Contains(u, "trap") {
				n++
			}
		}
		if n > 1 {
			t.Error("サブドメインを同じ実行で複数回りました", urls)
		}
		all, trap = all+len(urls), trap+n
	}
	if trap > 5 || all+23 != 20*4+5 {
		t.Error(all+23, trap)
	}
}

// 前の巡回で見つけて待っているサイトも、転送先のサイトも、除外に足したら訪ねない。除外をやめれば、続きから回る。
func TestWebExcludesQueuedAndMovedHosts(t *testing.T) {
	w := newWeb(t, map[string]reply{
		"a.test/":     page1("A", "", `<a href="http://b.test/">b</a><a href="http://old.c.test/">c</a>`),
		"b.test/":     page1("B", "", ""),
		"old.c.test/": {301, map[string]string{"Location": "http://new.c.test/"}, ""},
		"new.c.test/": page1("C", "", ""),
	})
	c := Web{Seeds: []string{"http://a.test/"}, Limit: 1, State: filepath.Join(t.TempDir(), "web.db")}
	if urls, _, e := w.run(t, c, classifier.Noop{}); e != nil || len(urls) != 1 {
		t.Fatal(urls, e)
	}
	c.Limit, c.Exclude = 10, []string{"*.B.test", "new.c.test"}
	if urls, _, e := w.run(t, c, classifier.Noop{}); e != nil || len(urls) != 0 || slices.ContainsFunc(w.hits, func(h string) bool { return strings.HasPrefix(h, "b.test") || strings.HasPrefix(h, "new.c.test") }) {
		t.Fatal(urls, w.hits, e)
	}
	c.Exclude = nil
	if urls, _, e := w.run(t, c, classifier.Noop{}); e != nil || !slices.Contains(urls, "http://b.test/") {
		t.Fatal(urls, e)
	}
	c.Exclude = []string{"例え.test"}
	if e := c.prepare(); e != nil || c.Exclude[0] != "xn--r8jz45g.test" {
		t.Fatal(c.Exclude, e)
	}
}

func TestWebFollowsMovedHost(t *testing.T) {
	w := newWeb(t, map[string]reply{
		"a.test/":      {301, map[string]string{"Location": "http://www.a.test/"}, ""},
		"www.a.test/":  page1("A", "", links("/1", "/2", "/3")),
		"www.a.test/1": page1("A1", "", ""), "www.a.test/2": page1("A2", "", ""), "www.a.test/3": page1("A3", "", ""),
		"b.test/": {301, map[string]string{"Location": "http://c.test/"}, ""},
		"c.test/": page1("C", "", ""),
	})
	c := Web{Seeds: []string{"http://a.test/", "http://b.test/"}, PerHost: 3, State: filepath.Join(t.TempDir(), "web.db")}
	urls, report, e := w.run(t, c, classifier.Noop{})
	if want := []string{"http://c.test/", "http://www.a.test/", "http://www.a.test/1"}; e != nil || !reflect.DeepEqual(urls, want) || report.Fetched != 5 {
		t.Fatal(urls, report, e)
	}
}

func TestWebDropsHarmfulAndStopsOnClassifier(t *testing.T) {
	w := newWeb(t, map[string]reply{"a.test/": page1("A", "", links("/bad", "/login", "/ok")), "a.test/bad": page1("BAD", "", ""), "a.test/login": page1("LOGIN", "", ""), "a.test/ok": page1("OK", "", ""), "b.test/": page1("B", "", "")})
	c := Web{Seeds: []string{"http://a.test/"}, State: filepath.Join(t.TempDir(), "web.db")}
	urls, report, e := w.run(t, c, fake(func(in classifier.Input) (classifier.Result, error) {
		return classifier.Result{Harmful: in.Title == "BAD", Useless: in.Title == "LOGIN"}, nil
	}))
	if e != nil || !reflect.DeepEqual(urls, []string{"http://a.test/", "http://a.test/ok"}) || report.Skipped["harmful"] != 1 || report.Skipped["useless"] != 1 {
		t.Fatal(urls, report, e)
	}
	c.Seeds, c.State = []string{"http://a.test/", "http://b.test/"}, filepath.Join(t.TempDir(), "web.db")
	var fatal classifier.FatalError
	if _, _, e := w.run(t, c, fake(func(classifier.Input) (classifier.Result, error) {
		return classifier.Result{}, classifier.FatalError{Reason: "鍵の誤り"}
	})); !errors.As(e, &fatal) {
		t.Fatal(e)
	}
}

func TestWebWikipedia(t *testing.T) {
	old := wikipediaAPI
	wikipediaAPI = "http://%s.wiki.test/api"
	defer func() { wikipediaAPI = old }()
	q := "/api?action=query&ellimit=max&format=json&formatversion=2&generator=random&grnlimit=20&grnnamespace=0&maxlag=5&prop=extlinks"
	w := newWeb(t, map[string]reply{
		"ja.wiki.test" + q: {200, nil, `{"query":{"pages":[{"title":"x"},{"extlinks":[{"url":"http://a.test/"},{"url":"//b.test/"},{"url":"mailto:x@example.com"}]}]}}`},
		"en.wiki.test" + q: {200, nil, `{"error":{"code":"maxlag"}}`},
		"a.test/":          page1("A", "", ""),
	})
	c := Web{Wikipedia: []string{"en", "ja"}, State: filepath.Join(t.TempDir(), "web.db")}
	urls, report, e := w.run(t, c, classifier.Noop{})
	if e != nil || !reflect.DeepEqual(urls, []string{"http://a.test/"}) || !strings.Contains(report.Wikipedia, "maxlag") {
		t.Error(urls, report, e, w.hits)
	}
	// Wikipediaを使えなくても、終わりまで進む。
	c.Wikipedia = []string{"fr"}
	if _, report, e := w.run(t, c, classifier.Noop{}); e != nil || !strings.Contains(report.Wikipedia, "404") {
		t.Error(report, e)
	}
}

func TestSiteNameOnly(t *testing.T) {
	for _, c := range []struct {
		url, title string
		want       bool
	}{
		{"https://trove.nla.gov.au/people/1", "Trove", true},
		{"https://www.youtube.com/watch?v=x", " - YouTube", true},
		{"http://www.indiavarta.com/a.asp?ID=1", "indiavarta.com", true},
		{"https://e.test/a", "…", true},
		{"https://www.youtube.com/", "YouTube", false},
		{"https://e.co.jp/ja/index.html", "E", false},
		{"https://www.youtube.com/watch?v=x", "猫 - YouTube", false},
	} {
		if siteNameOnly(c.url, c.title) != c.want {
			t.Error(c)
		}
	}
}

func TestWebConfig(t *testing.T) {
	jev := classifier.Config{Provider: "jev"}
	ok := Web{Seeds: []string{"https://e.test"}, State: "x"}
	for name, c := range map[string]Config{
		"分類なし":    {Agent: "a", Web: &ok},
		"両方":      {Agent: "a", Web: &ok, Classifier: jev, Sites: []Site{{Start: "https://e.test/"}}},
		"入口なし":    {Agent: "a", Web: &Web{State: "x"}, Classifier: jev},
		"記録なし":    {Agent: "a", Web: &Web{Seeds: ok.Seeds}, Classifier: jev},
		"短い間隔":    {Agent: "a", Web: &Web{Seeds: ok.Seeds, State: "x", Delay: time.Millisecond}, Classifier: jev},
		"言語版がURL": {Agent: "a", Web: &Web{Wikipedia: []string{"ja.wikipedia.org/x?"}, State: "x"}, Classifier: jev},
		"除外がURL":  {Agent: "a", Web: &Web{Seeds: ok.Seeds, State: "x", Exclude: []string{"https://e.test"}}, Classifier: jev},
	} {
		if c.prepare() == nil {
			t.Errorf("%s: 受け入れました", name)
		}
	}
	c := Config{Agent: "a", Web: &Web{Wikipedia: []string{"ja", "zh-yue"}, State: "x"}, Classifier: jev}
	if e := c.prepare(); e != nil || c.Web.Limit != 200 {
		t.Error(e, c.Web)
	}
}
