package exclusion

import (
	"bytes"
	"context"
	"fmt"
	_ "github.com/chinng-inta/flooding-web-search/internal/dictionary/testdict"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/index/bleve"
	"github.com/chinng-inta/flooding-web-search/internal/record"
)

func put(t testing.TB, path, text string) {
	t.Helper()
	if e := os.WriteFile(path, []byte(text), 0o600); e != nil {
		t.Fatal(e)
	}
}
func open(t testing.TB, text string) (*List, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "exclusion.yaml")
	put(t, path, text)
	l, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	return l, path
}

func TestDomainMatching(t *testing.T) {
	l, _ := open(t, "domains:\n  - domain: Example.COM.\n  - domain: 例え.テスト\n  - domain: 192.0.2.1\n  - domain: 2001:db8::1\n  - domain: only.sub.test\n")
	for raw, want := range map[string]bool{
		"https://example.com/":                   true,
		"http://example.com/a":                   true,
		"https://EXAMPLE.com:8443/a?b=c#d":       true,
		"https://example.com./a":                 true,
		"https://www.example.com/":               true,
		"https://a.b.example.com/":               true,
		"https://example。com/":                   true, // 全角の句点もドットとして扱う
		"https://ｅｘａｍｐｌｅ.com/":                   true,
		"https://notexample.com/":                false,
		"https://example.com.evil.test/":         false,
		"https://example.org/example.com":        false,
		"https://example.org/?u=example.com":     false,
		"https://com/":                           false,
		"https://例え.テスト/":                        true,
		"https://xn--r8jz45g.xn--zckzah/":        true,
		"https://XN--R8JZ45G.xn--zckzah/":        true,
		"https://sub.例え.テスト/":                    true,
		"http://192.0.2.1:8080/x":                true,
		"http://192.0.2.10/x":                    false,
		"http://[::ffff:192.0.2.1]/":             true,
		"http://[2001:0db8:0::1]/":               true,
		"http://[2001:db8::2]/":                  false,
		"https://sub.test/":                      false,
		"https://x.only.sub.test/":               true,
		"https://user@example.com/":              true, // 判定できない形は通さない
		"https://example.org@example.com/":       true,
		"https://example.com@example.org/":       true,
		"ftp://example.org/":                     true,
		"https://example.org/%zz":                true,
		"https://other.test:443/a%2Fb?x=1&y=%20": false,
	} {
		if got := l.Excludes(raw, ""); got != want {
			t.Errorf("%s: %v", raw, got)
		}
	}
}

func TestURLMatching(t *testing.T) {
	l, _ := open(t, "urls:\n  - url: https://Example.com/a%7Eb/%e3%81%82?y=2&x=1&utm_source=z#top\n  - url: http://port.test:8080/p\n  - url: https://root.test\n")
	for raw, want := range map[string]bool{
		"https://example.com/a~b/あ?x=1&y=2":              true,
		"http://example.com/a~b/%E3%81%82/?x=1&y=2":      true,
		"http://example.com:80/a~b/あ?x=1&y=2":            true,
		"http://example.com:443/a~b/あ?x=1&y=2":           true,
		"https://example.com./c/../a~b/あ?x=1&y=2&gclid=": true,
		"https://example.com:8443/a~b/あ?x=1&y=2":         false,
		"https://example.com/A~b/あ?x=1&y=2":              false, // パスの大文字小文字は区別する
		"https://example.com/a~b/あ?x=1":                  false,
		"https://example.com/a~b/あ/c?x=1&y=2":            false,
		"https://www.example.com/a~b/あ?x=1&y=2":          false,
		"https://port.test:8080/p":                       true,
		"https://port.test/p":                            false,
		"http://root.test/":                              true,
		"http://root.test/x":                             false,
	} {
		if got := l.Excludes(raw, ""); got != want {
			t.Errorf("%s: %v", raw, got)
		}
	}
}

// 正規化URLの申告を偽っても、実際のURLで判定する。逆向きの申告も外す。
func TestClaimedCanonicalCannotHideURL(t *testing.T) {
	l, _ := open(t, "domains: [{domain: bad.test}]\n")
	if !l.Excludes("https://bad.test/x", "https://good.test/x") || !l.Excludes("https://good.test/x", "https://bad.test/x") || l.Excludes("https://good.test/x", "https://good.test/y") {
		t.Fatal("申告された正規化URLの扱いが不正")
	}
}

func TestNotesAreAccepted(t *testing.T) {
	l, _ := open(t, "urls:\n  - url: https://a.test/x\n    reason: 本人からの依頼\n    received_at: 2026-12-27\n    reference: R-001\ndomains:\n  - {domain: b.test, received_at: \"2026-01-31\"}\n")
	if !l.Excludes("https://a.test/x", "") || !l.Excludes("https://b.test/", "") {
		t.Fatal("任意欄のある項目が効かない")
	}
}

func TestNilAndEmptyListsExcludeNothing(t *testing.T) {
	none, e := Open("")
	if e != nil || none != nil {
		t.Fatal(none, e)
	}
	empty, _ := open(t, "urls: []\n")
	for _, l := range []*List{none, empty} {
		recs, n := l.Filter([]record.Record{{URL: "https://a.test/"}})
		if l.Excludes("https://a.test/", "") || n != 0 || len(recs) != 1 {
			t.Fatal("除外なしで外れた")
		}
	}
	none.Watch(context.Background(), time.Millisecond) // すぐ戻る
}

func TestBrokenFilesAreRejectedWithoutLeakingValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exclusion.yaml")
	if _, e := Open(path); e == nil {
		t.Fatal("一覧がないのに起動")
	}
	put(t, path, "domains: [{domain: secret-name.test}]\n")
	l, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	for _, broken := range []string{
		"", "---\n", "urls:\ndomains:\n", "# だけ\n", "urls: [\n",
		"url: []\n", "urls: []\n---\nurls: []\n",
		"urls: [{url: https://secret-name.test/, reasn: x}]\n",
		"urls: [{url: \"\"}]\n", "urls: [{reason: x}]\n", "urls: [https://secret-name.test/]\n",
		"urls: [{url: secret-name.test/x}]\n",
		"urls: [{url: \"https://u:p@secret-name.test/\"}]\n",
		"urls: [{url: \"https://secret-name.test/%zz\"}]\n",
		"urls: [{url: \"https://secret-name.test:bad/\"}]\n",
		"urls: [{url: https://a.test/, received_at: 昨日}]\n",
		"domains: [{domain: \"*.secret-name.test\"}]\n",
		"domains: [{domain: https://secret-name.test}]\n",
		"domains: [{domain: secret-name.test/x}]\n",
		"domains: [{domain: \"secret-name.test:443\"}]\n",
		"domains: [{domain: .secret-name.test}]\n",
		"domains: [{domain: com}]\n", "domains: [{domain: \"\"}]\n",
		"domains: [{domain: \"secret name.test\"}]\n",
	} {
		put(t, path, broken)
		_, e := l.Reload()
		if e == nil {
			t.Errorf("受理した: %q", broken)
		} else if strings.Contains(e.Error(), "secret-name") {
			t.Errorf("エラーに除外対象が出る: %v", e)
		}
		if !l.Excludes("https://secret-name.test/", "") {
			t.Fatalf("壊れた一覧で除外が外れた: %q", broken)
		}
	}
	os.Remove(path)
	if _, e := l.Reload(); e == nil || !l.Excludes("https://secret-name.test/", "") {
		t.Fatal("ファイルの消失で除外が外れた")
	}
}

type buffer struct {
	sync.Mutex
	bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) { b.Lock(); defer b.Unlock(); return b.Buffer.Write(p) }
func (b *buffer) text() string                { b.Lock(); defer b.Unlock(); return b.String() }

func TestWatchAppliesChangesAndLogsFailuresOnce(t *testing.T) {
	var logs buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	l, path := open(t, "urls: []\n")
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { l.Watch(ctx, 2*time.Millisecond); close(stopped) }()
	defer func() { cancel(); <-stopped }()
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal(what, logs.text())
			}
		}
	}
	// 途中まで書いたファイルを読まないよう、別名で書いて置き換える。
	replace := func(text string) {
		put(t, path+".new", text)
		if e := os.Rename(path+".new", path); e != nil {
			t.Fatal(e)
		}
	}
	replace("domains: [{domain: secret-name.test}]\n")
	wait("変更を反映しない", func() bool { return l.Excludes("https://secret-name.test/", "") })
	replace("domains: [{domain: secret-name.test/}]\n")
	wait("失敗を記録しない", func() bool { return strings.Contains(logs.text(), "再読み込みに失敗") })
	time.Sleep(30 * time.Millisecond)
	if n := strings.Count(logs.text(), "再読み込みに失敗"); n != 1 || !l.Excludes("https://secret-name.test/", "") {
		t.Fatalf("失敗の記録%d回", n)
	}
	replace("urls: []\n")
	wait("解除を反映しない", func() bool { return !l.Excludes("https://secret-name.test/", "") })
	if strings.Contains(logs.text(), "secret-name") {
		t.Fatal("ログに除外対象が出る", logs.text())
	}
}

// 実際の索引で、投入の省略・投入済みの除外・件数の補充・解除を確かめる。
func TestGuardWithRealIndex(t *testing.T) {
	ctx := context.Background()
	store, e := bleve.Open(filepath.Join(t.TempDir(), "index"), "")
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	var recs []record.Record
	for i := 0; i < 40; i++ {
		// 除外する側の題名を短くし、上位を占めさせる。
		recs = append(recs, record.Record{URL: fmt.Sprintf("https://bad.test/%d", i), Title: "word"})
	}
	for i := 0; i < 8; i++ {
		recs = append(recs, record.Record{URL: fmt.Sprintf("https://good.test/%d", i), Title: "word and some more text"})
	}
	recs = append(recs, record.Record{URL: "https://bad.test/hidden", CanonicalURL: "https://good.test/hidden", Title: "disguised"})
	if e = store.Upsert(ctx, recs); e != nil {
		t.Fatal(e)
	}
	l, path := open(t, "domains: [{domain: bad.test}]\n")
	excluded := 0
	g := Guard(store, l, func(n int) { excluded += n })
	hits, e := g.Search(ctx, index.Query{Text: "word", TopK: 5})
	if e != nil || len(hits) != 5 || excluded != 40 {
		t.Fatalf("%d件 除外%d %v", len(hits), excluded, e)
	}
	for i, h := range hits {
		if !strings.HasPrefix(h.URL, "https://good.test/") || h.Rank != i+1 {
			t.Fatalf("%+v", h)
		}
	}
	if hits, _ = g.Search(ctx, index.Query{Text: "word", TopK: 50}); len(hits) != 8 {
		t.Fatalf("候補が尽きた場合: %d件", len(hits))
	}
	if hits, _ = g.Search(ctx, index.Query{Text: "disguised", TopK: 5}); len(hits) != 0 {
		t.Fatal("正規化URLの申告で除外をすり抜けた")
	}
	if e = g.Upsert(ctx, []record.Record{{URL: "https://bad.test/new", Title: "fresh"}, {URL: "https://good.test/new", Title: "fresh"}}); e != nil {
		t.Fatal(e)
	}
	if s, _ := store.Stats(ctx); s.Documents != 50 {
		t.Fatalf("投入後%d件", s.Documents)
	}
	put(t, path, "urls: []\n")
	if _, e = l.Reload(); e != nil {
		t.Fatal(e)
	}
	if hits, _ = g.Search(ctx, index.Query{Text: "word", TopK: 5}); len(hits) != 5 || !strings.HasPrefix(hits[0].URL, "https://bad.test/") {
		t.Fatalf("解除後: %+v", hits)
	}
}

func large(n int) string {
	var b strings.Builder
	b.WriteString("urls:\n")
	for i := 0; i < n/2; i++ {
		fmt.Fprintf(&b, "  - {url: \"https://site%d.test/page/%d\", received_at: 2026-12-27}\n", i, i)
	}
	b.WriteString("domains:\n")
	for i := 0; i < n/2; i++ {
		fmt.Fprintf(&b, "  - {domain: d%d.test}\n", i)
	}
	return b.String()
}
func BenchmarkExcludes(b *testing.B) {
	for _, n := range []int{2, 50000} {
		l, _ := open(b, large(n))
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if l.Excludes("https://www.news.example.com/2026/12/article?id=1", "") {
					b.Fatal()
				}
			}
		})
	}
}
func BenchmarkParse50000(b *testing.B) {
	raw := []byte(large(50000))
	b.SetBytes(int64(len(raw)))
	for i := 0; i < b.N; i++ {
		if _, e := parse(raw); e != nil {
			b.Fatal(e)
		}
	}
}

// 除外したドメインの文書が検索語に大量に当たり、上限まで探し直す場合。
func BenchmarkSearchRefillWorstCase(b *testing.B) {
	ctx := context.Background()
	store, e := bleve.Open(filepath.Join(b.TempDir(), "index"), "")
	if e != nil {
		b.Fatal(e)
	}
	defer store.Close()
	var recs []record.Record
	for i := 0; i < 5000; i++ {
		recs = append(recs, record.Record{URL: fmt.Sprintf("https://bad.test/%d", i), Title: "word", Description: "short description"})
	}
	if e = store.Upsert(ctx, recs); e != nil {
		b.Fatal(e)
	}
	for name, text := range map[string]string{"none": "urls: []\n", "all": "domains: [{domain: bad.test}]\n"} {
		l, _ := open(b, text)
		g := Guard(store, l, func(int) {})
		b.Run(name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if _, e := g.Search(ctx, index.Query{Text: "word", TopK: 20}); e != nil {
					b.Fatal(e)
				}
			}
		})
	}
}
