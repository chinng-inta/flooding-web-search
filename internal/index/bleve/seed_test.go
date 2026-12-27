package bleve

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/chinng-inta/flooding-web-search/internal/record"
)

func TestSeedAppliesOncePerNewIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index")
	ctx := context.Background()
	recs := []record.Record{{URL: "https://seed.test/a", Title: "seed"}}
	open := func() *Store {
		t.Helper()
		s, e := Open(path, "peer")
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	check := func(s *Store, applied bool, want uint64) {
		t.Helper()
		got, e := s.Seed(ctx, recs)
		n, _ := s.Stats(ctx)
		if e != nil || got != applied || n.Documents != want {
			t.Fatal(got, n.Documents, e)
		}
	}
	// 投入する前に止まった索引には、次の起動で投入する。
	s := open()
	s.Close()
	s = open()
	check(s, true, 1)
	if e := s.Delete(ctx, []string{"https://seed.test/a"}); e != nil {
		t.Fatal(e)
	}
	check(s, false, 0)
	s.Close()
	s = open()
	check(s, false, 0)
	// 以前の版が作った索引には印がない。
	if e := s.db.DeleteInternal(seedKey); e != nil {
		t.Fatal(e)
	}
	s.Close()
	s = open()
	defer s.Close()
	check(s, false, 0)
}
