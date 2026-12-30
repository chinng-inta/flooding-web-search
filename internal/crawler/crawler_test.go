package crawler

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/classifier"
	"github.com/chinng-inta/flooding-web-search/internal/record"
)

const agent = "test-crawler/1.0 (+https://example.test/bot)"

type reply struct {
	status int
	header map[string]string
	body   string
}

func page1(title, head, body string) reply {
	return reply{200, map[string]string{"Content-Type": "text/html; charset=utf-8"},
		"<html lang=ja><head><title>" + title + "</title>" + head + "</head><body>" + body + "</body></html>"}
}

func serve(t *testing.T, pages map[string]reply) (string, *[]string) {
	t.Helper()
	hits := &[]string{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != agent {
			t.Errorf("User-Agent: %q", r.UserAgent())
		}
		*hits = append(*hits, r.RequestURI)
		p, ok := pages[r.RequestURI]
		if !ok {
			p.status = 404
		}
		for k, v := range p.header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(p.status)
		w.Write([]byte(p.body))
	}))
	t.Cleanup(s.Close)
	return s.URL, hits
}

type fake func(classifier.Input) (classifier.Result, error)

func (f fake) Classify(_ context.Context, in classifier.Input) (classifier.Result, error) {
	return f(in)
}

func crawl(t *testing.T, c Config, cl classifier.Classifier) ([]record.Record, []Report, []time.Duration, error) {
	t.Helper()
	c.Agent, c.AllowPrivate = agent, true
	if e := c.prepare(); e != nil {
		t.Fatal(e)
	}
	var recs []record.Record
	var waits []time.Duration
	cr := New(c, cl)
	cr.wait = func(ctx context.Context, d time.Duration) error { waits = append(waits, d); return ctx.Err() }
	reports, e := cr.Run(context.Background(), func(r record.Record) error { recs = append(recs, r); return nil })
	return recs, reports, waits, e
}

func TestRobots(t *testing.T) {
	r := parseRobots("User-agent: *\nDisallow: /\n\nUser-agent: other\nUser-agent: Test-Crawler # me\nCrawl-delay: 7\n"+
		"Disallow: /a\nAllow: /a/ok\nDisallow: /*.pdf$\nDisallow: /%e3%81%82\nDisallow:\nDisallow: /q?x=\nDisallow: /%7Eme\nSitemap: /s.xml\n", agent)
	if r.delay != 7 || !reflect.DeepEqual(r.sitemaps, []string{"/s.xml"}) {
		t.Error(r.delay, r.sitemaps)
	}
	for path, want := range map[string]bool{"/": true, "/a/x": false, "/a/ok/1": true, "/x.pdf": false, "/x.pdf?y": true,
		"/%E3%81%82": false, "/q?x=1": false, "/q": true, "/~me/": false} {
		if r.allowed(path) != want {
			t.Errorf("%s: %v", path, !want)
		}
	}
	split := "User-agent: test-crawler\nDisallow: /x\nUser-agent: b\nDisallow: /y\nUser-agent: test-crawler\nDisallow: /z"
	for _, c := range []struct {
		text, path string
		want       bool
	}{{"User-agent: *\nDisallow: /x", "/x", false}, {"User-agent: other\nDisallow: /", "/x", true},
		{split, "/x", false}, {split, "/y", true}, {split, "/z", false},
		{"User-agent: *\nDisallow: /p\nAllow: /p", "/p", true}, {"\ufeffUser-agent: *\r\nDisallow: /p\r\n", "/p", false}} {
		if parseRobots(c.text, agent).allowed(c.path) != c.want {
			t.Errorf("%q %s: %v", c.text, c.path, !c.want)
		}
	}
}

func TestCrawl(t *testing.T) {
	base, hits := serve(t, map[string]reply{
		"/robots.txt": {200, nil, "User-agent: *\nDisallow: /secret"},
		"/": page1("  最初の\n ページ &amp; ", "", `<a href="/a#x">a</a><a href="/a">a</a><a href="/secret">s</a><a href="/noindex">n</a><a href="/header">h</a>`+
			`<a href="/moved">m</a><a href="/away">w</a><a href="/data.json">d</a><a href="/same">c</a><a href="/sjis">j</a><a href="/empty">e</a>`+
			`<a href="/skip" rel="nofollow">f</a><a href="mailto:x@example.test">m</a><a href="http://[bad">b</a><a href="https://other.test/">o</a><a href="/gone">g</a>`),
		"/a":            page1("T", `<meta name="description" content="説明 &amp; 1"><link rel="canonical" href="/canon">`, "<script>var x</script>本文"),
		"/same":         page1("T", `<link rel="canonical" href="/canon">`, ""),
		"/secret":       page1("secret", "", ""),
		"/noindex":      page1("T", `<meta name="robots" content="NOINDEX">`, `<a href="/from-noindex">x</a>`),
		"/from-noindex": page1("T", `<link rel="canonical" href="https://other.test/">`, ""),
		"/header":       {200, map[string]string{"Content-Type": "text/html", "X-Robots-Tag": "none"}, "<title>x</title><a href=/skip2>"},
		"/moved":        {302, map[string]string{"Location": "/secret"}, ""},
		"/away":         {301, map[string]string{"Location": "http://localhost:1/"}, ""},
		"/data.json":    {200, map[string]string{"Content-Type": "application/json"}, "{}"},
		"/sjis":         {200, map[string]string{"Content-Type": "text/html"}, "<meta charset=shift_jis><title>\x93\xfa\x96\x7b</title>"},
		"/empty":        page1(" ", "", ""),
	})
	inputs := map[string]classifier.Input{}
	recs, reports, waits, e := crawl(t, Config{Sites: []Site{{Start: base, Description: true, Categories: []string{"/Technology", "/Technology"}}}}, fake(func(in classifier.Input) (classifier.Result, error) {
		inputs[strings.TrimPrefix(in.URL, base)] = in
		return classifier.Result{Categories: []record.Category{{Path: "/Technology", Probability: 0.6}, {Path: "/News", Probability: 0.7}}, Classifier: record.Classification{Model: "x", TaxonomyVersion: "1"}}, nil
	}))
	if e != nil || reports[0].Error != "" {
		t.Fatal(e, reports)
	}
	got := map[string]record.Record{}
	for _, r := range recs {
		got[strings.TrimPrefix(r.URL, base)] = r
	}
	if len(got) != 4 || got["/"].Title != "最初の ページ &" || got["/a"].Description != "説明 & 1" || got["/a"].CanonicalURL != base+"/canon" ||
		got["/from-noindex"].CanonicalURL != "" || got["/a"].Lang != "ja" || got["/sjis"].Title != "日本" {
		t.Errorf("%+v", got)
	}
	if want := []record.Category{{Path: "/Technology", Probability: 1}, {Path: "/News", Probability: 0.7}}; !reflect.DeepEqual(got["/a"].Categories, want) || got["/a"].Classifier.Model != "x" {
		t.Errorf("%+v", got["/a"])
	}
	if text := inputs["/a"].Text; !strings.Contains(text, "本文") || strings.Contains(text, "var x") {
		t.Errorf("分類に渡す本文: %q", text)
	}
	if want := map[string]int{"robots": 1, "noindex": 2, "redirect": 1, "redirect_outside": 1, "not_html": 1, "duplicate": 1, "invalid": 1, "http_404": 1}; !reflect.DeepEqual(reports[0].Skipped, want) {
		t.Error(reports[0].Skipped)
	}
	if (*hits)[0] != "/robots.txt" || len(slices.Compact(slices.Sorted(slices.Values(*hits)))) != len(*hits) {
		t.Error(*hits)
	}
	for _, p := range []string{"/secret", "/skip", "/skip2"} {
		if slices.Contains(*hits, p) {
			t.Errorf("取得してはいけないページ: %s", p)
		}
	}
	// 最初の取得以外は、すべて5秒近く待つ。
	if len(waits) != len(*hits)-1 || slices.Min(waits) < 4*time.Second {
		t.Error(len(*hits), waits)
	}
}

func TestDescriptionIsOffByDefault(t *testing.T) {
	base, _ := serve(t, map[string]reply{"/": page1("T", `<meta name="description" content="説明">`, "")})
	recs, _, _, e := crawl(t, Config{Sites: []Site{{Start: base}}}, classifier.Noop{})
	if e != nil || len(recs) != 1 || recs[0].Description != "" || recs[0].Classifier.Model != "none" {
		t.Fatal(recs, e)
	}
}

func TestSitemaps(t *testing.T) {
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	fmt.Fprint(w, `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc> /deep </loc></url><url><loc>https://other.test/</loc></url></urlset>`)
	w.Close()
	pages := map[string]reply{
		"/robots.txt": {200, nil, "Sitemap: /index.xml\nSitemap: https://other.test/s.xml"},
		"/index.xml":  {200, nil, `<sitemapindex><sitemap><loc>/s.xml.gz</loc></sitemap><sitemap><loc>/index.xml</loc></sitemap></sitemapindex>`},
		"/s.xml.gz":   {200, nil, z.String()},
		"/":           page1("T", "", ""), "/deep": page1("D", "", ""),
	}
	base, hits := serve(t, pages)
	recs, _, _, e := crawl(t, Config{Sites: []Site{{Start: base}}}, classifier.Noop{})
	if e != nil || len(recs) != 2 || recs[1].Title != "D" {
		t.Error(recs, e)
	}
	if !reflect.DeepEqual(*hits, []string{"/robots.txt", "/index.xml", "/s.xml.gz", "/", "/deep"}) {
		t.Error(*hits)
	}
	// limitが1なら、サイトマップを読まない。
	*hits = nil
	if recs, _, _, e = crawl(t, Config{Sites: []Site{{Start: base, Limit: 1}}}, classifier.Noop{}); e != nil || len(recs) != 1 || len(*hits) != 2 {
		t.Error(recs, *hits, e)
	}
}

func TestSiteStopsButOthersContinue(t *testing.T) {
	good, _ := serve(t, map[string]reply{"/": page1("T", "", "")})
	for name, pages := range map[string]map[string]reply{
		"robots.txtの障害": {"/robots.txt": {503, nil, ""}, "/": page1("T", "", "")},
		"混雑":            {"/": {429, nil, ""}},
		"長すぎる間隔":        {"/robots.txt": {200, nil, "User-agent: *\nCrawl-delay: 99999"}},
	} {
		bad, hits := serve(t, pages)
		recs, reports, _, e := crawl(t, Config{Sites: []Site{{Start: bad}, {Start: good}}}, classifier.Noop{})
		if e != nil || len(recs) != 1 || reports[0].Error == "" || reports[1].Error != "" || len(*hits) > 3 {
			t.Errorf("%s: %v %v %v %v", name, recs, reports, *hits, e)
		}
	}
}

func TestCrawlDelay(t *testing.T) {
	base, _ := serve(t, map[string]reply{"/robots.txt": {200, nil, "User-agent: *\nCrawl-delay: 20"}, "/": page1("T", "", "")})
	_, _, waits, e := crawl(t, Config{Sites: []Site{{Start: base, Limit: 1}}}, classifier.Noop{})
	if e != nil || len(waits) != 1 || waits[0] < 19*time.Second {
		t.Fatal(waits, e)
	}
}

func TestClassifierFailures(t *testing.T) {
	links := ""
	pages := map[string]reply{}
	for i := range 9 {
		p := fmt.Sprintf("/%d", i)
		links += `<a href="` + p + `">x</a>`
		pages[p] = page1("T", "", "")
	}
	pages["/"] = page1("T", "", links)
	base, hits := serve(t, pages)
	c := Config{Sites: []Site{{Start: base}, {Start: "http://127.0.0.1:1/"}}}
	n := 0
	recs, reports, _, e := crawl(t, c, fake(func(classifier.Input) (classifier.Result, error) {
		if n++; n%2 == 0 {
			return classifier.Result{}, errors.New("一時的な失敗")
		}
		return classifier.Result{}, nil
	}))
	if e != nil || len(recs) != 5 || reports[0].Skipped["classify_error"] != 5 {
		t.Error(len(recs), reports, e)
	}
	for want, err := range map[int]error{maxClassifyFailures: errors.New("続く失敗"), 1: classifier.FatalError{}} {
		*hits, n = nil, 0
		if _, reports, _, e = crawl(t, c, fake(func(classifier.Input) (classifier.Result, error) { n++; return classifier.Result{}, err })); e == nil || n != want || len(reports) != 1 {
			t.Error(n, want, reports, e)
		}
	}
}

func TestPrivateAddresses(t *testing.T) {
	for address, ok := range map[string]bool{"93.184.216.34:80": true, "[2606:4700::1]:443": true, "127.0.0.1:80": false, "10.1.2.3:80": false, "192.168.0.1:80": false,
		"169.254.169.254:80": false, "100.64.0.1:80": false, "[::1]:80": false, "[fd00::1]:80": false, "[fe80::1%eth0]:80": false, "[::ffff:127.0.0.1]:80": false, "0.0.0.0:80": false, "[64:ff9b::7f00:1]:80": false} {
		if e := publicAddress(address); (e == nil) != ok {
			t.Errorf("%s: %v", address, e)
		}
	}
	base, hits := serve(t, map[string]reply{"/": page1("T", "", "")})
	c := Config{Agent: agent, Sites: []Site{{Start: base}}}
	if e := c.prepare(); e != nil {
		t.Fatal(e)
	}
	reports, e := New(c, classifier.Noop{}).Run(context.Background(), func(record.Record) error { t.Error("書き出しました"); return nil })
	if e != nil || !strings.Contains(reports[0].Error, "allow_private") || len(*hits) != 0 {
		t.Error(reports, *hits, e)
	}
}

func TestAbsolute(t *testing.T) {
	if got := absolute("https://EXAMPLE.test/a/", "../b c?q=あ#f"); got != "https://example.test/b%20c?q=%E3%81%82" {
		t.Error(got)
	}
	for _, bad := range []string{"javascript:x", "https://user@example.test/", "http://e.test:x/"} {
		if got := absolute("https://e.test/", bad); got != "" {
			t.Error(bad, got)
		}
	}
}

func TestLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "crawl.yaml")
	load := func(s string) (Config, error) {
		if e := os.WriteFile(path, []byte(s), 0o600); e != nil {
			t.Fatal(e)
		}
		return Load(path)
	}
	c, e := load("agent: \"my-crawler/1.0 (+https://www.example.net/bot)\"\nsites:\n  - start: https://www.example.com\n    delay: 10s\nclassifier: {provider: jev}\n")
	if e != nil || !reflect.DeepEqual(c.Sites[0], Site{Start: "https://www.example.com/", Limit: 50, Delay: 10 * time.Second}) {
		t.Error(c, e)
	}
	t.Setenv("TYPESAFE_API_KEY", "")
	if _, e := c.NewClassifier(); e == nil || !strings.Contains(e.Error(), "TYPESAFE_API_KEY") {
		t.Error(e)
	}
	c.Classifier.APIKeyFile = filepath.Join(t.TempDir(), "key")
	os.WriteFile(c.Classifier.APIKeyFile, []byte("k\n"), 0o600)
	if _, e := c.NewClassifier(); e != nil {
		t.Error(e)
	}
	site := "sites: [{start: https://e.test/"
	for _, bad := range []string{"", "agent: a\n", site + "}]", "agent: 名前\n" + site + "}]", "agent: a\n" + site + ", delay: 100ms}]", "agent: a\n" + site + ", limit: -1}]",
		"agent: a\n" + site + ", categories: [x]}]", "agent: a\n" + site + ", unknown: 1}]", "agent: a\n" + site + "}, {start: https://e.test/b}]", "agent: a\nsites: [{start: ftp://e.test/}]"} {
		if _, e := load(bad); e == nil {
			t.Errorf("受け入れました: %q", bad)
		}
	}
}
