package node

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chinng-inta/flooding-web-search/internal/exclusion"
	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
)

func exclude(t *testing.T, n *Node, text string) *exclusion.List {
	t.Helper()
	path := filepath.Join(t.TempDir(), "exclusion.yaml")
	if e := os.WriteFile(path, []byte(text), 0o600); e != nil {
		t.Fatal(e)
	}
	l, e := exclusion.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	n.UseExclusion(l)
	return l
}

func excludedCount(t *testing.T, n *Node, stage string) (total float64) {
	t.Helper()
	families, e := n.Metrics.Registry.Gather()
	if e != nil {
		t.Fatal(e)
	}
	for _, f := range families {
		if f.GetName() != "fws_excluded_hits_total" {
			continue
		}
		for _, m := range f.GetMetric() {
			if m.GetLabel()[0].GetValue() == stage {
				total += m.GetCounter().GetValue()
			}
		}
	}
	return total
}

// fixedIndexは決まった結果を返す。
type fixedIndex struct {
	fakeIndex
	hits []index.Hit
}

func (f *fixedIndex) Search(context.Context, index.Query) ([]index.Hit, error) {
	return append([]index.Hit(nil), f.hits...), nil
}

func hit(url, canonical string) index.Hit {
	return index.Hit{URL: url, CanonicalURL: canonical, Title: url}
}

// chainは「要求元A → 公開ピアP → 配下S」。結果を返すのはSだけ。
func chain(t *testing.T, hits ...index.Hit) (a, p, s *Node) {
	t.Helper()
	a, _ = makeNode(t, "A", false, false, 0)
	p, _ = makeNode(t, "P", true, false, 0)
	s, _ = makeNode(t, "S", false, true, 0)
	a.Index, p.Index = nil, nil
	s.Index = &fixedIndex{hits: hits}
	return a, p, s
}
func run(t *testing.T, a *Node, top int) Response {
	t.Helper()
	r, e := a.Search(context.Background(), "search", Options{Hops: 2, TopK: top})
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func urls(r Response) string {
	var out []string
	for _, h := range r.Hits {
		out = append(out, strings.TrimPrefix(h.URL, "https://"))
	}
	return strings.Join(out, " ")
}

const badDomain = "domains: [{domain: bad.test}]\n"

var mixed = []index.Hit{hit("https://bad.test/1", ""), hit("https://good.test/2", ""), hit("https://sub.bad.test/3", "https://good.test/3"), hit("https://good.test/4", "")}

func TestExclusionAtEachStage(t *testing.T) {
	bad := mixed[:1:1]
	bad = append(bad, mixed[2])
	for _, c := range []struct {
		name, stage string
		hits        []index.Hit
		want        string
		missing     int
	}{
		// 出所で外すと目録にも載らないため、欠落にならない。
		{"索引", "index", mixed, "good.test/2 good.test/4", 0},
		{"索引で全件", "index", bad, "", 0},
		// 中継で外すと、目録にあるのに届かない結果になる。
		{"中継", "relay", mixed, "good.test/2 good.test/4", 2},
		// 1件も流さなければ目録も届かない。
		{"中継で全件", "relay", bad, "", 0},
		// 届いた後に外すので、欠落ではない。
		{"統合", "merge", mixed, "good.test/2 good.test/4", 0},
		{"統合で全件", "merge", bad, "", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, p, s := chain(t, c.hits...)
			n := map[string]*Node{"index": s, "relay": p, "merge": a}[c.stage]
			exclude(t, n, badDomain)
			connect(a, p)
			connect(p, s)
			r := run(t, a, 20)
			if urls(r) != c.want || r.MissingHits != c.missing || r.Partial != (c.missing > 0) || r.Complete == r.Partial {
				t.Fatalf("%s %+v", urls(r), r)
			}
			if r.Stats.Rejected+r.Stats.Failed+r.Stats.TimedOut+r.Stats.Cancelled != 0 {
				t.Fatalf("異常として数えた: %+v", r.Stats)
			}
			// 直接つながる相手の記録は、除外の有無で変わらず成功になる。
			for _, x := range [][2]*Node{{a, p}, {p, s}} {
				if good, failed := standingOf(x[0], x[1].PeerID); good != 1 || failed != 0 {
					t.Fatalf("相手の記録: 成功%v 失敗%v", good, failed)
				}
			}
			if got := excludedCount(t, n, c.stage); got != 2 {
				t.Fatalf("計測値%v", got)
			}
		})
	}
}

// 1通ずつに分かれた結果でも、外した後の残りを次のピアが検証できる。
func TestExclusionAcrossSplitMessagesAndRelays(t *testing.T) {
	a, p, s := chain(t, mixed...)
	q, _ := makeNode(t, "Q", true, false, 0)
	q.Index = nil
	for _, n := range []*Node{a, p, q, s} {
		n.Config.Limits.ResultHits = 1
	}
	exclude(t, q, badDomain)
	connect(a, p)
	connect(p, q)
	connect(q, s)
	r := run(t, a, 20)
	if urls(r) != "good.test/2 good.test/4" || r.MissingHits != 2 || r.Stats.Rejected+r.Stats.Failed != 0 {
		t.Fatalf("%s %+v", urls(r), r)
	}
}

// 別の公開ピアが同じ出所の結果を流せば、一方の除外は欠落にならない。
func TestExclusionByOneOfTwoRelays(t *testing.T) {
	a, p, s := chain(t, mixed...)
	q, _ := makeNode(t, "Q", true, false, 0)
	q.Index = nil
	exclude(t, p, badDomain)
	connect(a, p)
	connect(a, q)
	connect(p, s)
	connect(q, s)
	r := run(t, a, 20)
	// Sは先に届いた検索にだけ答える。どちらが先でも、除外は欠落以外の異常にしない。
	if r.Stats.Rejected+r.Stats.Failed != 0 || r.MissingHits != 0 && r.MissingHits != 2 || !strings.Contains(urls(r), "good.test/2") {
		t.Fatalf("%s %+v", urls(r), r)
	}
}

// 除外対象に書き換えられた結果も、先に検証して不正として数える。
func TestVerificationPrecedesExclusion(t *testing.T) {
	n := newAttackNet(t, false, 3, "")
	exclude(t, n.requester, badDomain)
	n.evil.resultEdit = editHit(func(h *protocol.Hit) { h.URL, h.CanonicalURL = "https://bad.test/", "" })
	r := n.search(t)
	if fromPeer(r, n.source.PeerID) != 0 || r.Stats.Rejected != 1 {
		t.Fatalf("%+v", r)
	}
	if _, bad := standingOf(n.requester, n.evil.peerID); bad == 0 {
		t.Fatal("不正な結果を記録しない")
	}
	if excludedCount(t, n.requester, "merge") != 0 {
		t.Fatal("検証前に除外した")
	}
}

func TestExclusionReloadAppliesToNextSearch(t *testing.T) {
	a, p, s := chain(t, mixed...)
	path := filepath.Join(t.TempDir(), "exclusion.yaml")
	write := func(text string) {
		if e := os.WriteFile(path, []byte(text), 0o600); e != nil {
			t.Fatal(e)
		}
	}
	write("urls: []\n")
	l, e := exclusion.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	p.UseExclusion(l)
	connect(a, p)
	connect(p, s)
	if r := run(t, a, 20); len(r.Hits) != 4 || r.Partial {
		t.Fatalf("%+v", r)
	}
	write(badDomain)
	if _, e = l.Reload(); e != nil {
		t.Fatal(e)
	}
	if r := run(t, a, 20); len(r.Hits) != 2 {
		t.Fatalf("%+v", r)
	}
}

func TestNoExclusionKeepsIndexAsIs(t *testing.T) {
	n, f := makeNode(t, "A", false, true, 0)
	n.UseExclusion(nil)
	if n.Index != index.Index(f) || n.exclusion != nil {
		t.Fatal("設定なしで索引を包んだ")
	}
}
