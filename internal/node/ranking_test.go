package node

import (
	"context"
	"fmt"
	"testing"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/index"
)

// sameURLIndexは、どのピアでも同じURLを1位で返す。
type sameURLIndex struct{ fakeIndex }

func (*sameURLIndex) Search(context.Context, index.Query) ([]index.Hit, error) {
	return []index.Hit{{URL: "https://pushed.test/", Title: "pushed", Rank: 1}}, nil
}

// 署名と中継を通る検索で、同じURLを推す鍵の数と、手元の信頼設定の効果を確かめる。
func TestSearchCountsUntrustedKeysOnce(t *testing.T) {
	const untrusted = config.UntrustedWeight / 61
	// 新しい参加者への押し下げは最大でも枠20の半分（ADR-0007）。
	for _, keys := range []int{1, 10} {
		t.Run(fmt.Sprint(keys), func(t *testing.T) {
			a, _ := makeNode(t, "A", false, true, 0)
			p, _ := makeNode(t, "P", true, true, 0)
			p.Config.Limits.NewcomerPushDown = keys
			p.Config.Limits.PushDownPerRange = keys
			connect(a, p)
			var last string
			for i := 0; i < keys; i++ {
				s, _ := makeNode(t, fmt.Sprintf("S%d", i), false, true, 0)
				s.Index = &sameURLIndex{}
				connect(p, s)
				last = s.PeerID
			}
			search := func() (hit float64) {
				t.Helper()
				r, e := a.Search(context.Background(), "search", Options{Hops: 2})
				if e != nil || !r.Complete || len(r.Hits) != 3 {
					t.Fatalf("%+v %v", r, e)
				}
				for _, h := range r.Hits {
					if h.Title == "pushed" {
						if len(h.Sources) != keys {
							t.Fatalf("出所%d件", len(h.Sources))
						}
						hit = h.Score
					}
					// 自分の索引は設定なしで信頼し、接続先の公開ピアは信頼しない。
					if h.Title == "A" && !h.Sources[0].Trusted || h.Title == "P" && h.Sources[0].Trusted {
						t.Fatalf("%+v", h)
					}
				}
				return hit
			}
			if got := search(); got != untrusted {
				t.Fatalf("score=%v want=%v", got, untrusted)
			}
			a.Config.Ranking.TrustedPeers = []string{last}
			want := 1.0 / 61
			if keys > 1 {
				want += untrusted
			}
			if got := search(); got != want {
				t.Fatalf("信頼後 score=%v want=%v", got, want)
			}
		})
	}
}
