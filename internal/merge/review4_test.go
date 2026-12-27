package merge

import (
	"github.com/chinng-inta/flooding-web-search/internal/index"
	"testing"
)

func TestCanonicalCannotCrossSchemeOrEffectivePort(t *testing.T) {
	for _, other := range []string{"http://bank.example/login", "https://bank.example:444/login"} {
		b := []Batch{{From: "honest", Hits: []index.Hit{{URL: "https://bank.example/mobile", CanonicalURL: "https://bank.example/login", Rank: 3}}}, {From: "other", Hits: []index.Hit{{URL: other, CanonicalURL: "https://bank.example/login", Rank: 1}}}}
		for _, order := range [][]Batch{b, {b[1], b[0]}} {
			hits := RRF(order, 20, trusting("A", "B"))
			if len(hits) != 2 {
				t.Fatal(other, hits)
			}
			for _, h := range hits {
				if len(h.Sources) != 1 {
					t.Fatal("cross-origin contribution", h)
				}
			}
		}
	}
	b := []Batch{{From: "A", Hits: []index.Hit{{URL: "https://bank.example:443/mobile", CanonicalURL: "https://bank.example/login", Rank: 2}}}, {From: "B", Hits: []index.Hit{{URL: "https://bank.example/login", Rank: 1}}}}
	hits := RRF(b, 20, trusting("A", "B"))
	if len(hits) != 1 || len(hits[0].Sources) != 2 || hits[0].URL != "https://bank.example/login" {
		t.Fatal("same origin/default port no longer merges", hits)
	}
}
