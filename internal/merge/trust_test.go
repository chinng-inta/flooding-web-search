package merge

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"testing"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/index"
)

// trustingは、selfの索引と指定した鍵を信頼する既定の設定。
func trusting(peers ...string) Policy {
	r := config.Defaults().Ranking
	r.TrustedPeers = peers
	return NewPolicy("self", r)
}

// listは、peerだけが持つcount件の結果を順位1から並べる。
func list(peer string, count int) Batch {
	b := Batch{From: peer}
	for i := 1; i <= count; i++ {
		b.Hits = append(b.Hits, index.Hit{URL: fmt.Sprintf("https://%s.test/%03d", peer, i), Rank: i})
	}
	return b
}
func one(peer, url string, rank int) Batch {
	return Batch{From: peer, Hits: []index.Hit{{URL: url, Title: peer, Rank: rank}}}
}
func urls(hits []Hit) (out []string) {
	for _, h := range hits {
		out = append(out, h.URL)
	}
	return out
}
func find(t *testing.T, hits []Hit, url string) Hit {
	t.Helper()
	for _, h := range hits {
		if h.URL == url {
			return h
		}
	}
	t.Fatalf("%sがない: %v", url, urls(hits))
	return Hit{}
}
func countFrom(hits []Hit, trusted bool) (n int) {
	for _, h := range hits {
		if h.Sources[0].Trusted == trusted {
			n++
		}
	}
	return n
}

// 設計3以前の計算。全ピアを同じ重みで1回ずつ数える。
func plainRRF(batches []Batch, topK int) []string {
	score := map[string]float64{}
	for _, b := range batches {
		for _, h := range b.Hits {
			score[h.URL] += 1 / float64(config.RRFConstant+h.Rank)
		}
	}
	var out []string
	for u := range score {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool {
		if score[out[i]] != score[out[j]] {
			return score[out[i]] > score[out[j]]
		}
		return out[i] < out[j]
	})
	return out[:min(len(out), topK)]
}

func TestManyUntrustedKeysCountOnce(t *testing.T) {
	const spam = "https://spam.test/"
	base := []Batch{list("self", 20), list("friend", 20), list("honest", 20)}
	run := func(keys int) ([]string, Hit) {
		batches := append([]Batch{}, base...)
		for i := 0; i < keys; i++ {
			// 最も良い順位は1件目の3位。後から増えた鍵は同じか悪い順位を付ける。
			batches = append(batches, one(fmt.Sprintf("sybil%03d", i), spam, 3+i%5))
		}
		hits := RRF(batches, 50, trusting("friend"))
		return urls(hits), find(t, hits, spam)
	}
	order, single := run(1)
	if want := config.UntrustedWeight / 63; single.Score != want {
		t.Fatalf("score=%v want=%v", single.Score, want)
	}
	for _, keys := range []int{2, 10, 100} {
		got, h := run(keys)
		if h.Score != single.Score || h.Rank != single.Rank || !reflect.DeepEqual(got, order) {
			t.Fatalf("鍵%d個で順位が変化: %+v / %+v", keys, h, single)
		}
		if len(h.Sources) != keys {
			t.Fatalf("出所の記録が欠落: %d", len(h.Sources))
		}
	}
}

func TestUntrustedVoteUsesBestRankOnce(t *testing.T) {
	const u = "https://e.test/x"
	hits := RRF([]Batch{one("a", u, 9), one("b", u, 2), one("b", u, 5), one("c", u, 4), one("friend", u, 7)}, 20, trusting("friend"))
	if want := 1.0/67 + config.UntrustedWeight/62; len(hits) != 1 || hits[0].Score != want || len(hits[0].Sources) != 4 {
		t.Fatalf("%+v want=%v", hits, want)
	}
}

func TestTrustedPeersKeepPlainRRF(t *testing.T) {
	batches := []Batch{list("self", 20), list("a", 20), list("b", 20)}
	// aとbが共通に持つURLは、これまでどおり両方の点が入る。
	batches[1].Hits[9].URL, batches[2].Hits[11].URL = "https://shared.test/", "https://shared.test/"
	hits := RRF(batches, 20, trusting("a", "b"))
	if got, want := urls(hits), plainRRF(batches, 20); !reflect.DeepEqual(got, want) {
		t.Fatalf("got=%v\nwant=%v", got, want)
	}
	want := 0.0
	for _, rank := range []int{10, 12} {
		want += 1 / float64(config.RRFConstant+rank)
	}
	if h := find(t, hits, "https://shared.test/"); h.Score != want || h.Rank != 1 {
		t.Fatalf("%+v", h)
	}
}

// 信頼するピアを1つも指定しなくても、正直なピアの結果は減らず、順序も以前と同じ。
func TestHonestOrderIsKeptWithoutTrustSettings(t *testing.T) {
	for name, batches := range map[string][]Batch{
		"1台":      {list("a", 24)},
		"件数に差":    {list("a", 24), list("b", 3)},
		"4台が同じ件数": {list("a", 20), list("b", 20), list("c", 20), list("d", 20)},
	} {
		for _, topK := range []int{1, 5, 20, 50} {
			got := urls(RRF(batches, topK, trusting()))
			if want := plainRRF(batches, topK); !reflect.DeepEqual(got, want) {
				t.Errorf("%s top_k=%d\n got=%v\nwant=%v", name, topK, got, want)
			}
		}
	}
}

// 自分の索引と正直なピアが競う場合も、正直なピアどうしの順序と、各ピアの上位の結果は残る。
func TestHonestPeersStayVisibleBesideOwnIndex(t *testing.T) {
	hits := RRF([]Batch{list("self", 20), list("a", 20), list("b", 20), list("c", 20), list("d", 20)}, 20, trusting())
	if len(hits) != 20 || countFrom(hits, false) != 10 {
		t.Fatalf("%v", urls(hits))
	}
	for _, peer := range []string{"a", "b", "c", "d"} {
		find(t, hits, "https://"+peer+".test/001")
		find(t, hits, "https://"+peer+".test/002")
	}
}

func TestUntrustedResultsCannotFillThePage(t *testing.T) {
	own := list("self", 20)
	// 1つの鍵が多数の結果を返す。
	hits := RRF([]Batch{own, list("evil", 50)}, 20, trusting())
	if len(hits) != 20 || countFrom(hits, false) != 5 {
		t.Fatalf("1ピアの上限: %v", urls(hits))
	}
	// 鍵を増やして別々のURLを1位として返す。
	batches := []Batch{own}
	for i := 0; i < 100; i++ {
		batches = append(batches, list(fmt.Sprintf("evil%03d", i), 1))
	}
	hits = RRF(batches, 20, trusting())
	if len(hits) != 20 || countFrom(hits, false) != 10 || hits[0].URL != "https://self.test/001" {
		t.Fatalf("全体の上限: %v", urls(hits))
	}
	// 上限は順位を下げるだけで、空いた枠は埋める。
	hits = RRF(append(batches[1:], list("self", 3)), 20, trusting())
	if len(hits) != 20 || countFrom(hits, true) != 3 {
		t.Fatalf("空き枠: %v", urls(hits))
	}
}

// 枠を使い切った偽ピアが正直なピアと同じURLを返しても、そのURLは後ろへ回らない。
func TestExhaustedPeerDoesNotDemoteHonestURL(t *testing.T) {
	const shared = "https://shared.test/"
	policy := trusting()
	policy.UntrustedShare, policy.UntrustedPeerShare = 1, 0.05 // top_k=20で1ピア1件
	evil := Batch{From: "evil", Hits: []index.Hit{{URL: "https://evil.test/1", Rank: 1}, {URL: shared, Rank: 2}, {URL: "https://evil.test/3", Rank: 3}}}
	hits := RRF([]Batch{list("self", 20), evil, one("honest", shared, 3)}, 20, policy)
	find(t, hits, "https://evil.test/1")
	find(t, hits, shared)
	if countFrom(hits, false) != 2 {
		t.Fatalf("evilの2件目を認めた: %v", urls(hits))
	}
}

func TestTrustedRecordIsDisplayedOverUntrustedCopy(t *testing.T) {
	const u = "https://e.test/x"
	hits := RRF([]Batch{one("evil", u, 1), one("friend", u, 8)}, 20, trusting("friend"))
	if len(hits) != 1 || hits[0].Title != "friend" || hits[0].PeerID != "friend" {
		t.Fatalf("%+v", hits)
	}
}

func TestOnlyExplicitKeysAndSelfAreTrusted(t *testing.T) {
	hits := RRF([]Batch{one("self", "https://a.test/", 1), one("friend", "https://b.test/", 1), one("relay", "https://c.test/", 1)}, 20, trusting("friend"))
	for url, want := range map[string]bool{"https://a.test/": true, "https://b.test/": true, "https://c.test/": false} {
		if h := find(t, hits, url); h.Sources[0].Trusted != want {
			t.Errorf("%s: %+v", url, h)
		}
	}
}

func TestTrustedMergeIgnoresArrivalOrder(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for round := 0; round < 50; round++ {
		var batches []Batch
		for p := 0; p < 12; p++ {
			from := fmt.Sprintf("p%02d", p)
			// 分割された結果を別々に届ける。少ないURLを取り合わせ、同点と上限超過を起こす。
			for rank, u := range rng.Perm(30)[:15] {
				h := index.Hit{URL: fmt.Sprintf("https://e.test/%d", u), Title: from, Rank: rank + 1}
				if u%3 == 0 {
					h.CanonicalURL = fmt.Sprintf("https://e.test/c%d", rng.Intn(3))
				}
				batches = append(batches, Batch{From: from, Hits: []index.Hit{h}})
			}
		}
		policy := trusting("p00", "p01")
		want, _ := json.Marshal(RRF(batches, 20, policy))
		for i := 0; i < 10; i++ {
			rng.Shuffle(len(batches), func(i, j int) { batches[i], batches[j] = batches[j], batches[i] })
			if got, _ := json.Marshal(RRF(batches, 20, policy)); string(got) != string(want) {
				t.Fatalf("受信順で変化\n%s\n%s", got, want)
			}
		}
	}
}
