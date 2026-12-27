package merge

import (
	"encoding/json"
	"github.com/chinng-inta/flooding-web-search/internal/index"
	"testing"
)

func TestNormalize(t *testing.T) {
	for _, c := range [][2]string{{"HTTPS://EXAMPLE.com:443/post/?b=2&utm_source=x&a=1#foo", "https://example.com/post?a=1&b=2"}, {"http://[::1]:80/", "http://[::1]/"}, {"https://e.test/a%2Fb/", "https://e.test/a%2Fb"}} {
		got, e := Normalize(c[0])
		if e != nil || got != c[1] {
			t.Fatalf("%s => %s %v", c[0], got, e)
		}
	}
	if _, e := Normalize("javascript:alert(1)"); e == nil {
		t.Fatal("無効なURLを受理")
	}
}

func TestRRFDeterministicAcrossArrivalOrders(t *testing.T) {
	var batches []Batch
	for i := 0; i < 8; i++ {
		peer := string(rune('A' + i))
		batches = append(batches, Batch{From: peer, Hits: []index.Hit{{URL: "https://e.test/item?utm_source=" + peer, Title: peer, Rank: i + 1}}})
	}
	want, _ := json.Marshal(RRF(batches, 20, trusting("A", "B")))
	for shift := 0; shift < len(batches); shift++ {
		reordered := append(append([]Batch{}, batches[shift:]...), batches[:shift]...)
		for left, right := 0, len(reordered)-1; left < right; left, right = left+1, right-1 {
			reordered[left], reordered[right] = reordered[right], reordered[left]
		}
		got, _ := json.Marshal(RRF(reordered, 20, trusting("A", "B")))
		if string(got) != string(want) {
			t.Fatalf("arrival-order dependent: %s / %s", got, want)
		}
	}
}
func TestRRF(t *testing.T) {
	a := Batch{From: "A", Hits: []index.Hit{{URL: "https://e.test/a?utm_source=a", Title: "a", Rank: 1}, {URL: "https://e.test/b", Rank: 2}}}
	b := Batch{From: "B", ViaHops: 1, Hits: []index.Hit{{URL: "https://e.test/a", Rank: 1}}}
	hits := RRF([]Batch{a, a, b}, 20, trusting("A", "B"))
	if len(hits) != 2 || len(hits[0].Sources) != 2 || hits[0].Score != 2.0/61 {
		t.Fatalf("RRF: %+v", hits)
	}
}
