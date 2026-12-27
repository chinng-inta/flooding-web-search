package exclusion

import (
	"context"
	"log/slog"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/record"
)

// guardedは、投入と検索に除外リストを適用する索引。
type guarded struct {
	index.Index
	list     *List
	excluded func(int)
}

// Guardは索引を包む。excludedには、検索のたびに除外した件数を渡す。
func Guard(x index.Index, l *List, excluded func(int)) index.Index {
	return &guarded{x, l, excluded}
}

func (g *guarded) Upsert(ctx context.Context, recs []record.Record) error {
	kept, excluded := g.list.Filter(recs)
	if excluded > 0 {
		slog.Info("除外リストにより投入を省略", "excluded", excluded, "records", len(kept), "peer_id", "", "query_id", "", "hops_remaining", 0)
	}
	return g.Index.Upsert(ctx, kept)
}

// Searchは除外した分を次の候補で補う。候補を広げて探し直すので、通常は1回で終わる。
func (g *guarded) Search(ctx context.Context, q index.Query) ([]index.Hit, error) {
	want := q.TopK
	for {
		hits, e := g.Index.Search(ctx, q)
		if e != nil || g.list.rules() == nil {
			return hits[:min(len(hits), want)], e
		}
		kept := make([]index.Hit, 0, min(len(hits), want))
		excluded := 0
		for _, h := range hits {
			if len(kept) == want {
				break
			}
			if g.list.Excludes(h.URL, h.CanonicalURL) {
				excluded++
				continue
			}
			h.Rank = len(kept) + 1
			kept = append(kept, h)
		}
		if len(kept) == want || len(hits) < q.TopK || q.TopK >= config.ExclusionSearchLimit {
			if excluded > 0 {
				g.excluded(excluded)
			}
			return kept, nil
		}
		q.TopK = min(q.TopK*config.ExclusionSearchGrowth, config.ExclusionSearchLimit)
	}
}
