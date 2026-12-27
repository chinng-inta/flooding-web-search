package bleve

import (
	"context"
	b "github.com/blevesearch/bleve/v2"
	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/record"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegionalLanguageAlphabetAndCanonical(t *testing.T) {
	s, e := Open(filepath.Join(t.TempDir(), "index"), "peer")
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	recs := []record.Record{
		{URL: "https://e.test/mobile", CanonicalURL: "https://e.test/canonical", Title: "分散型Web検索エンジン Ｃ言語 α β版", Lang: "ja-JP"},
		{URL: "https://e.test/plain", Title: "言語 版", Lang: "ja"},
		{URL: "https://e.test/en", Title: "Regional search", Lang: "en-US"},
	}
	if e = s.Upsert(context.Background(), recs); e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{"分散 Web 検索", "Ｃ言語", "α", "β版"} {
		hits, e := s.Search(context.Background(), index.Query{Text: q, TopK: 20})
		if e != nil || len(hits) != 1 || hits[0].CanonicalURL != recs[0].CanonicalURL || hits[0].URL != recs[0].URL {
			t.Fatalf("%s: %+v %v", q, hits, e)
		}
	}
	for _, lang := range []string{"en-US", "EN-us", "en-us"} {
		hits, e := s.Search(context.Background(), index.Query{Text: "search", TopK: 20, Filters: index.Filters{Lang: []string{lang}}})
		if e != nil || len(hits) != 1 {
			t.Fatalf("%s: %+v %v", lang, hits, e)
		}
	}
}

func TestLegacyIndexRefusedWithoutChangingRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy")
	m, e := Mapping()
	if e != nil {
		t.Fatal(e)
	}
	db, e := b.New(path, m)
	if e != nil {
		t.Fatal(e)
	}
	if e = db.Index("https://e.test/%7Eold", map[string]any{"title": "legacy"}); e != nil {
		t.Fatal(e)
	}
	db.Close()
	if s, e := Open(path, "peer"); e == nil {
		s.Close()
		t.Fatal("unversioned index accepted")
	} else if !strings.Contains(e.Error(), "別のindex_path") {
		t.Fatal(e)
	}
	db, e = b.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if count, e := db.DocCount(); e != nil || count != 1 {
		t.Fatalf("legacy data changed: %d %v", count, e)
	}
}
