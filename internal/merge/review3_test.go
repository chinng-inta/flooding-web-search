package merge

import (
	"github.com/chinng-inta/flooding-web-search/internal/index"
	"testing"
)

func TestCanonicalCannotBorrowOtherHostsScore(t *testing.T) {
	batches := []Batch{
		{From: "honest", Hits: []index.Hit{{URL: "https://bank.example/login", Rank: 3}}},
		{From: "evil", Hits: []index.Hit{{URL: "https://evil.example/login", CanonicalURL: "https://bank.example/login", Rank: 1}}},
	}
	for _, order := range [][]Batch{batches, {batches[1], batches[0]}} {
		hits := RRF(order, 20, trusting("A", "B"))
		if len(hits) != 2 {
			t.Fatalf("cross-host canonical merged: %+v", hits)
		}
		for _, h := range hits {
			if len(h.Sources) != 1 || h.CanonicalURL != h.URL {
				t.Fatalf("borrowed provenance: %+v", h)
			}
		}
	}
}
func TestCanonicalDisplayWinsOverBetterRank(t *testing.T) {
	for _, samePeer := range []bool{false, true} {
		peer := "b"
		if samePeer {
			peer = "a"
		}
		batches := []Batch{
			{From: "a", Hits: []index.Hit{{URL: "https://e.test/amp", CanonicalURL: "https://e.test/post", Rank: 1}}},
			{From: peer, Hits: []index.Hit{{URL: "https://e.test/post/", Rank: 3}}},
		}
		for _, order := range [][]Batch{batches, {batches[1], batches[0]}} {
			hits := RRF(order, 20, trusting("A", "B"))
			if len(hits) != 1 || hits[0].URL != "https://e.test/post/" || hits[0].CanonicalURL != "https://e.test/post" {
				t.Fatalf("canonical display lost: %+v", hits)
			}
			if samePeer && (len(hits[0].Sources) != 1 || hits[0].Sources[0].Rank != 1) {
				t.Fatal("best source rank lost", hits)
			}
		}
	}
}
