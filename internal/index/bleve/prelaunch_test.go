package bleve

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/record"
)

// 更新と重なった検索でも、題名と言語・分類は同じ版のものを返す。
func TestSearchDoesNotMixGenerations(t *testing.T) {
	s, e := Open(filepath.Join(t.TempDir(), "index"), "peer")
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ctx := context.Background()
	put := func(lang string) {
		var recs []record.Record
		for i := range 20 {
			recs = append(recs, record.Record{URL: fmt.Sprintf("https://x.test/%d", i), Title: "alpha version-" + lang, Lang: lang, Categories: []record.Category{{Path: "/" + lang, Probability: 1}}})
		}
		if e := s.Upsert(ctx, recs); e != nil {
			t.Error(e)
		}
	}
	put("de")
	var stop atomic.Bool
	var hits, mixed atomic.Int64
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				found, e := s.Search(ctx, index.Query{Text: "alpha", TopK: 20, Filters: index.Filters{Lang: []string{"de"}}})
				if e != nil {
					t.Error(e)
					return
				}
				for _, h := range found {
					hits.Add(1)
					if h.Lang != "de" || !strings.HasSuffix(h.Title, "-de") || len(h.Categories) != 1 || h.Categories[0] != "/de" {
						mixed.Add(1)
					}
				}
			}
		}()
	}
	for end := time.Now().Add(4 * time.Second); time.Now().Before(end); {
		put("en")
		put("de")
	}
	stop.Store(true)
	wg.Wait()
	if hits.Load() == 0 || mixed.Load() > 0 {
		t.Fatalf("%d件中%d件で版が混ざった", hits.Load(), mixed.Load())
	}
}
