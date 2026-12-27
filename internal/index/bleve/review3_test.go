package bleve

import (
	"context"
	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/record"
	"path/filepath"
	"testing"
)

func TestLanguageDescendantsAndRegionalKagomeNegative(t *testing.T) {
	s, e := Open(filepath.Join(t.TempDir(), "index"), "peer")
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if e = s.Upsert(context.Background(), []record.Record{
		{URL: "https://e.test/jp", Title: "東京都 language-check", Lang: "ja-JP"},
		{URL: "https://e.test/ja", Title: "東京都 language-check", Lang: "ja"},
		{URL: "https://e.test/en", Title: "language-check", Lang: "en"},
	}); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		lang  string
		count int
	}{{"ja", 2}, {"JA", 2}, {"ja-jp", 1}, {"ja-j", 0}, {"en", 1}} {
		hits, e := s.Search(context.Background(), index.Query{Text: "language-check", TopK: 20, Filters: index.Filters{Lang: []string{tc.lang}}})
		if e != nil || len(hits) != tc.count {
			t.Fatalf("%s: %+v %v", tc.lang, hits, e)
		}
	}
	hits, e := s.Search(context.Background(), index.Query{Text: "京都", TopK: 20})
	if e != nil || len(hits) != 0 {
		t.Fatalf("regional Japanese used character tokenizer: %+v %v", hits, e)
	}
}
