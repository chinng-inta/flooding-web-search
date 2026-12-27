package merge

import (
	"github.com/chinng-inta/flooding-web-search/internal/index"
	"testing"
)

func TestDifferentDisplayURLsShareCanonical(t *testing.T) {
	hits := RRF([]Batch{
		{From: "a", Hits: []index.Hit{{URL: "https://e.test/amp", CanonicalURL: "https://e.test/post", Rank: 1}}},
		{From: "b", Hits: []index.Hit{{URL: "https://e.test/mobile", CanonicalURL: "https://e.test/post/", Rank: 1}}},
	}, 20, trusting("A", "B"))
	if len(hits) != 1 || len(hits[0].Sources) != 2 || hits[0].URL != "https://e.test/amp" {
		t.Fatalf("%+v", hits)
	}
}
