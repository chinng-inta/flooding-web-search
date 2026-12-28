package bleve

import (
	"context"
	_ "github.com/chinng-inta/flooding-web-search/internal/dictionary/testdict"
	"path/filepath"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/record"
)

func TestJapanesePersistenceFiltersAndDelete(t *testing.T) {
	ctx := context.Background()
	p := filepath.Join(t.TempDir(), "index")
	s, e := Open(p, "peer")
	if e != nil {
		t.Fatal(e)
	}
	recs := []record.Record{{URL: "https://e.test/ja", Title: "分散型検索エンジン", Description: "公開ピアの検索技術", Lang: "ja", Categories: []record.Category{{Path: "/Computers/Internet", Probability: 1}}}, {URL: "https://e.test/en", Title: "Distributed search engine", Lang: "en"}}
	if e = s.Upsert(ctx, recs); e != nil {
		t.Fatal(e)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	s, e = Open(p, "peer")
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	hits, e := s.Search(ctx, index.Query{Text: "検索", TopK: 20, Filters: index.Filters{Lang: []string{"ja"}, Categories: []string{"/Computers"}}})
	if e != nil || len(hits) != 1 || hits[0].Title != recs[0].Title || hits[0].Lang != "ja" {
		t.Fatalf("日本語検索: %+v %v", hits, e)
	}
	hits, e = s.Search(ctx, index.Query{Text: "search", TopK: 20})
	if e != nil || len(hits) != 1 {
		t.Fatalf("英語検索: %+v %v", hits, e)
	}
	if e = s.Delete(ctx, []string{recs[0].URL}); e != nil {
		t.Fatal(e)
	}
	stats, e := s.Stats(ctx)
	if e != nil || stats.Documents != 1 {
		t.Fatalf("削除: %+v %v", stats, e)
	}
}

func TestSpacedJapaneseOriginalURLAndNeutralFilters(t *testing.T) {
	s, e := Open(filepath.Join(t.TempDir(), "index"), "peer")
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	original := "HTTPS://Example.test:443/post/?utm_source=x#fragment"
	recs := []record.Record{{URL: original, Title: "分散型検索エンジン", Lang: "ja", Categories: []record.Category{{Path: "/Computers/Search", Probability: 1}}}, {URL: "https://e.test/en", Title: "Distributed search", Lang: "en"}, {URL: "https://e.test/none", Title: "Unclassified search"}}
	if e = s.Upsert(context.Background(), recs); e != nil {
		t.Fatal(e)
	}
	for _, text := range []string{"分散 検索", "分散、検索"} {
		hits, e := s.Search(context.Background(), index.Query{Text: text, TopK: 20})
		if e != nil || len(hits) != 1 || hits[0].URL != original {
			t.Fatalf("%s: %+v %v", text, hits, e)
		}
	}
	base, e := s.Search(context.Background(), index.Query{Text: "検索", TopK: 20})
	if e != nil {
		t.Fatal(e)
	}
	filtered, e := s.Search(context.Background(), index.Query{Text: "検索", TopK: 20, Filters: index.Filters{Lang: []string{"ja"}, Categories: []string{"/Computers"}}})
	if e != nil || len(base) != 1 || len(filtered) != 1 || base[0].Score != filtered[0].Score {
		t.Fatalf("filter changes score: %+v %+v %v", base, filtered, e)
	}
	hits, e := s.Search(context.Background(), index.Query{Text: "search", TopK: 20})
	if e != nil || len(hits) != 2 {
		t.Fatalf("mixed/unclassified: %+v %v", hits, e)
	}
}

func TestSecondOpenHasFiniteLockTimeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index")
	s, e := Open(path, "peer")
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	done := make(chan error, 1)
	go func() {
		second, e := Open(path, "peer")
		if second != nil {
			second.Close()
		}
		done <- e
	}()
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("second writer accepted")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("index lock blocks indefinitely")
	}
}
