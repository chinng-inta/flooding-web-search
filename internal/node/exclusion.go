package node

import (
	"github.com/chinng-inta/flooding-web-search/internal/exclusion"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/record"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/prometheus/client_golang/prometheus"
)

// UseExclusionは除外リストを索引・中継・統合に適用する（ADR-0010）。起動前にだけ呼ぶ。
func (n *Node) UseExclusion(l *exclusion.List) {
	if l == nil {
		return
	}
	n.exclusion = l
	n.excluded = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "fws_excluded_hits_total", Help: "除外リストにより外した検索結果の延べ数"}, []string{"stage"})
	n.Metrics.Registry.MustRegister(n.excluded)
	if n.Index != nil {
		n.Index = exclusion.Guard(n.Index, l, func(count int) { n.excluded.WithLabelValues("index").Add(float64(count)) })
	}
}

// FilterExcludedは投入してよいレコードと、除外した件数を返す。一覧を設定していなければenabledはfalse。
// 索引側でも同じ判定をするので、ここを通らない投入にも除外は効く。
func (n *Node) FilterExcluded(recs []record.Record) (kept []record.Record, skipped int, enabled bool) {
	kept, skipped = n.exclusion.Filter(recs)
	return kept, skipped, n.exclusion != nil
}

// excludeは検証と順位の記録が済んだ結果から外す。相手の不正にも、届かなかった結果にも数えない。
func (n *Node) exclude(j *job, c transport.Conn, hits []protocol.Hit) []protocol.Hit {
	if n.exclusion == nil {
		return hits
	}
	kept := make([]protocol.Hit, 0, len(hits))
	for _, h := range hits {
		if !n.exclusion.Excludes(h.URL, h.CanonicalURL) {
			kept = append(kept, h)
		}
	}
	if count := len(hits) - len(kept); count > 0 {
		stage := "relay"
		if c == nil {
			stage = "index" // 署名した直後に一覧が更新された場合
		} else if j.origin {
			stage = "merge"
		}
		n.excluded.WithLabelValues(stage).Add(float64(count))
	}
	return kept
}
