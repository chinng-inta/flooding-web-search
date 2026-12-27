package merge

import (
	"math"
	"net/url"
	"sort"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/urlnorm"
)

func Normalize(raw string) (string, error) { return urlnorm.Normalize(raw) }

type Source struct {
	PeerID  string `json:"peer_id"`
	ViaHops int    `json:"via_hops"`
	Rank    int    `json:"rank"`
	// Trustedは、検索した側の手元の設定で信頼している出所か。出所の申告ではない。
	Trusted bool `json:"trusted"`
}
type Hit struct {
	index.Hit
	PeerID  string   `json:"peer_id"`
	ViaHops int      `json:"via_hops"`
	Sources []Source `json:"sources"`
}
type Batch struct {
	From    string
	ViaHops int
	Hits    []index.Hit
}

// Policyは、検索した側の手元の信頼設定（ADR-0009）。
type Policy struct {
	trusted map[string]bool
	config.Ranking
}

// NewPolicyは、指定された鍵と自分の索引だけを信頼する。接続先として設定した鍵は含めない。
func NewPolicy(self string, r config.Ranking) Policy {
	trusted := map[string]bool{self: true}
	for _, id := range r.TrustedPeers {
		trusted[id] = true
	}
	return Policy{trusted, r}
}

// RRF はピアごとの順位を統合する。同一ピアからの再送で加点しない。
// 信頼するピアはピアごとに、それ以外は最も良い順位の1件分だけを全員で1回加点する。
func RRF(batches []Batch, topK int, policy Policy) []Hit {
	items := map[string]*Hit{}
	seen := map[string]map[string]Source{}
	representatives := map[string]Source{}
	for _, b := range batches {
		for _, h := range b.Hits {

			display, e := Normalize(h.URL)
			if e != nil {
				continue
			}
			key := display
			if h.CanonicalURL != "" {
				canonical, err := Normalize(h.CanonicalURL)
				if err != nil {
					continue
				}
				a, displayErr := url.Parse(display)
				c, canonicalErr := url.Parse(canonical)
				// schemeと実効portも含む同一origin内の申告に限定する。
				if displayErr == nil && canonicalErr == nil && a.Scheme == c.Scheme && a.Host == c.Host {
					key = canonical
				}
			}
			h.CanonicalURL = key
			if h.Rank < 1 {
				continue
			}
			if seen[key] == nil {
				seen[key] = map[string]Source{}
			}
			s := Source{b.From, b.ViaHops, h.Rank, policy.trusted[b.From]}
			old, ok := seen[key][b.From]
			if !ok || s.Rank < old.Rank || s.Rank == old.Rank && s.ViaHops < old.ViaHops {
				seen[key][b.From] = s
			}
			rep := representatives[key]

			oldDisplay := ""
			if items[key] != nil {
				oldDisplay, _ = Normalize(items[key].URL)
			}
			matches, oldMatches := display == key, oldDisplay == key
			if items[key] == nil || matches && !oldMatches || matches == oldMatches && better(s, rep) {
				h.Score = 0
				items[key] = &Hit{Hit: h, PeerID: b.From, ViaHops: b.ViaHops}
				representatives[key] = s
			}
		}
	}
	out := make([]Hit, 0, len(items))
	for u, h := range items {
		for _, s := range seen[u] {
			h.Sources = append(h.Sources, s)
		}
		sort.Slice(h.Sources, func(i, j int) bool {
			a, b := h.Sources[i], h.Sources[j]
			if a.Rank != b.Rank {
				return a.Rank < b.Rank
			}
			return a.PeerID < b.PeerID
		})
		h.Score = score(h.Sources, policy.UntrustedWeight)
		out = append(out, *h)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.URL != b.URL {
			return a.URL < b.URL
		}
		// 表示URLが同じでも統合キーは異なり得る。
		return a.CanonicalURL < b.CanonicalURL
	})
	out = limitUntrusted(out, topK, policy)
	for i := range out {
		out[i].Rank = i + 1
	}
	return out
}

// betterは表示に使う出所の優先順。信頼する出所、順位、鍵、経路の順に比べる。
func better(a, b Source) bool {
	if a.Trusted != b.Trusted {
		return a.Trusted
	}
	if a.Rank != b.Rank {
		return a.Rank < b.Rank
	}
	if a.PeerID != b.PeerID {
		return a.PeerID < b.PeerID
	}
	return a.ViaHops < b.ViaHops
}

// scoreは順位の昇順に並んだ出所から点を求める。
func score(sources []Source, weight float64) (total float64) {
	untrusted := 0
	for _, s := range sources {
		if s.Trusted {
			total += 1 / float64(config.RRFConstant+s.Rank)
		} else if untrusted == 0 {
			untrusted = s.Rank
		}
	}
	if untrusted > 0 {
		total += weight / float64(config.RRFConstant+untrusted)
	}
	return total
}

// limitUntrustedは点の順に並んだ結果からtopK件を選ぶ。信頼する出所のない結果が上限を超えたら、
// 残りの結果の後ろへ回す。他に見せる結果がないときまで捨てると、正直な結果も減るため。
func limitUntrusted(hits []Hit, topK int, policy Policy) []Hit {
	limit := func(share float64) int { return int(math.Ceil(share * float64(topK))) }
	total, perPeer := limit(policy.UntrustedShare), limit(policy.UntrustedPeerShare)
	used := map[string]int{}
	out, rest := make([]Hit, 0, min(len(hits), topK)), []Hit{}
	for _, h := range hits {
		if len(out) == topK {
			break
		}
		charge, allowed := chargedPeer(h.Sources, used, perPeer)
		if !allowed || charge != "" && total == 0 {
			rest = append(rest, h)
			continue
		}
		if charge != "" {
			used[charge]++
			total--
		}
		out = append(out, h)
	}
	return append(out, rest[:min(len(rest), topK-len(out))]...)
}

// chargedPeerは結果を数える出所を選ぶ。信頼する出所があれば数えない。枠の残る出所が1つでもあれば
// 認めるので、枠を使い切ったピアが同じURLを返しても、他のピアの結果は下がらない。
func chargedPeer(sources []Source, used map[string]int, limit int) (string, bool) {
	for _, s := range sources {
		if s.Trusted {
			return "", true
		}
	}
	for _, s := range sources {
		if used[s.PeerID] < limit {
			return s.PeerID, true
		}
	}
	return "", false
}
