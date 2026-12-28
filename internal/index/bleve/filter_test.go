package bleve

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/record"
)

func TestFilterSpellings(t *testing.T) {
	s, e := Open(filepath.Join(t.TempDir(), "index"), "peer")
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	category := func(path string) []record.Category { return []record.Category{{Path: path}} }
	if e = s.Upsert(context.Background(), []record.Record{
		{URL: "https://a.test/1", Title: "alpha", Lang: "en", Categories: category("/Computers/Web")},
		{URL: "https://a.test/2", Title: "alpha", Lang: "fr", Categories: category("/Arts")},
		{URL: "https://a.test/3", Title: "alpha"},
	}); e != nil {
		t.Fatal(e)
	}
	for name, c := range map[string]struct {
		filters index.Filters
		want    int
	}{
		"指定なし":      {index.Filters{}, 3},
		"正しい書き方":    {index.Filters{Categories: []string{"/Computers"}}, 1},
		"末尾の斜線":     {index.Filters{Categories: []string{"/Computers/"}}, 1},
		"先頭の斜線なし":   {index.Filters{Categories: []string{"Computers"}}, 1},
		"空の分類":      {index.Filters{Categories: []string{""}}, 3},
		"根だけの分類":    {index.Filters{Categories: []string{"/", "//", " "}}, 3},
		"空と正しい分類":   {index.Filters{Categories: []string{"", "/Arts"}}, 1},
		"別の分類の先頭部分": {index.Filters{Categories: []string{"/Comp"}}, 0},
		"空の言語":      {index.Filters{Lang: []string{"", " "}}, 3},
		"空と正しい言語":   {index.Filters{Lang: []string{"", " FR "}}, 1},
	} {
		hits, e := s.Search(context.Background(), index.Query{Text: "alpha", TopK: 20, Filters: c.filters})
		if e != nil || len(hits) != c.want {
			t.Errorf("%s: %d件 %v", name, len(hits), e)
		}
	}
}
