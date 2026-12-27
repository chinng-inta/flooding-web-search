package bleve

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/record"
)

// 検索中に追加・削除しても検索は失敗せず、順位は1からの連番のまま。
func TestSearchWhileUpsertingAndDeleting(t *testing.T) {
	s, e := Open(filepath.Join(t.TempDir(), "index"), "peer")
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ctx := context.Background()
	var recs []record.Record
	var urls []string
	for i := range 20 {
		u := fmt.Sprintf("https://live.test/%d", i)
		urls = append(urls, u)
		recs = append(recs, record.Record{URL: u, Title: "live update"})
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				hits, e := s.Search(ctx, index.Query{Text: "live", TopK: 50})
				if e != nil {
					t.Error(e)
					return
				}
				for i, h := range hits {
					if h.Rank != i+1 {
						t.Error("順位が連番でない", h.Rank, i+1)
						return
					}
				}
			}
		}()
	}
	for range 60 {
		if e := s.Upsert(ctx, recs); e != nil {
			t.Error(e)
		}
		if e := s.Delete(ctx, urls[5:]); e != nil {
			t.Error(e)
		}
	}
	close(stop)
	wg.Wait()
	if st, _ := s.Stats(ctx); st.Documents != 5 {
		t.Fatal(st)
	}
}
