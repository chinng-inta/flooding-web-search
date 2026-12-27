package merge

import (
	"testing"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/index"
)

func TestLookalikeDomainDoesNotReplaceResult(t *testing.T) {
	policy := NewPolicy("self", config.Defaults().Ranking)
	out := RRF([]Batch{
		{From: "honest", Hits: []index.Hit{{URL: "https://wiki.test/", CanonicalURL: "https://wiki.test/", Title: "honest", Rank: 2}}},
		// 古い3.0のピアは、正規化したURLとしてwiki.testを申告する。
		{From: "other", Hits: []index.Hit{{URL: "https://wİki.test/", CanonicalURL: "https://wiki.test/", Title: "other", Rank: 1},
			{URL: "https://e.test:99999/", Title: "invalid", Rank: 2}}},
	}, 10, policy)
	if len(out) != 2 {
		t.Fatalf("%+v", out)
	}
	for _, h := range out {
		if len(h.Sources) != 1 || (h.CanonicalURL == "https://wiki.test/") != (h.Title == "honest") {
			t.Fatalf("別のドメインと統合した: %+v", h)
		}
	}
}
