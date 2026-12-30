package node

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/record"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/chinng-inta/flooding-web-search/internal/transport/mem"
)

// evilRelayは、上流と下流の間で検索と結果を書き換える偽の中継ピア。
type evilRelay struct {
	peerID    string
	queryEdit func(*protocol.Message)
	// resultEditは結果1通を、上流へ流す0通以上に置き換える。
	resultEdit func(protocol.Message) []protocol.Message
	mu         sync.Mutex
	up, down   transport.Conn
}

func (r *evilRelay) OnDisconnect(transport.Conn, error) {}
func (r *evilRelay) OnConnect(c transport.Conn)         {}

// 実際の通信と同じくJSONを経由させ、ポインタの共有も断つ。
func throughJSON(m protocol.Message) protocol.Message {
	raw, e := json.Marshal(m)
	if e != nil {
		panic(e)
	}
	var out protocol.Message
	if e = json.Unmarshal(raw, &out); e != nil {
		panic(e)
	}
	return out
}
func (r *evilRelay) OnMessage(c transport.Conn, m protocol.Message) {
	m = throughJSON(m)
	r.mu.Lock()
	up, down := r.up, r.down
	r.mu.Unlock()
	switch m.Type {
	case "query":
		if r.queryEdit != nil {
			r.queryEdit(&m)
		}
		_ = down.Send(context.Background(), m)
	case "result":
		out := []protocol.Message{m}
		if r.resultEdit != nil {
			out = r.resultEdit(m)
		}
		for _, x := range out {
			_ = up.Send(context.Background(), throughJSON(x))
		}
	case "done":
		// 自分の不正を隠すため、統計は常に正常と申告する。
		_ = up.Send(context.Background(), protocol.Message{Type: "done", QueryID: m.QueryID, From: r.peerID, Stats: protocol.Stats{Received: 1}})
	}
}

// listIndexは決まった件数の結果を返す。
type listIndex struct {
	fakeIndex
	count       int
	description string
}

func (l *listIndex) Search(context.Context, index.Query) ([]index.Hit, error) {
	var hits []index.Hit
	for i := 1; i <= l.count; i++ {
		hits = append(hits, index.Hit{URL: fmt.Sprintf("https://%s.test/%d", strings.ToLower(l.peer), i), CanonicalURL: fmt.Sprintf("https://%s.test/%d", strings.ToLower(l.peer), i),
			Title: fmt.Sprintf("%s%d", l.peer, i), Description: "説明" + l.description, Score: 9.5, Rank: i, Lang: "ja", Categories: []string{"/A", "/B"}})
	}
	return hits, nil
}
func (*listIndex) Upsert(context.Context, []record.Record) error { return nil }

// attackNetは「要求元A → 直接の相手 → …」の経路と、比較用の正しい公開ピアGをつなぐ。
type attackNet struct {
	requester, verifier, source, good *Node
	evil                              *evilRelay
}

// viaHonestRelay=trueでは、Aと偽ピアの間に正しい公開ピアPを置き、Pが検証する。
func newAttackNet(t *testing.T, viaHonestRelay bool, hits int, description string) *attackNet {
	t.Helper()
	a, _ := makeNode(t, "A", false, false, 0)
	a.Index = nil
	g, _ := makeNode(t, "G", true, true, 0)
	s, _ := makeNode(t, "S", true, true, 0)
	s.Index = &listIndex{fakeIndex: fakeIndex{peer: "S"}, count: hits, description: description}
	id, _ := testIdentity()
	n := &attackNet{requester: a, verifier: a, source: s, good: g, evil: &evilRelay{peerID: id.PeerID()}}
	connect(a, g)
	if viaHonestRelay {
		p, _ := makeNode(t, "P", true, true, 0)
		connect(a, p)
		n.verifier = p
	}
	info := func(x *Node) transport.Info {
		return transport.Info{PeerID: x.PeerID, Role: protocol.Role{Public: x.Config.Public, Serve: x.Config.Serve}}
	}
	evilInfo := transport.Info{PeerID: n.evil.peerID, Role: protocol.Role{Public: true}}
	down, _ := mem.Connect(n.evil, evilInfo, s, info(s))
	up, _ := mem.Connect(n.evil, evilInfo, n.verifier, info(n.verifier))
	n.evil.mu.Lock()
	n.evil.up, n.evil.down = up, down
	n.evil.mu.Unlock()
	return n
}

func (n *attackNet) search(t *testing.T) Response {
	t.Helper()
	r, e := n.requester.Search(context.Background(), "検索 <語>", Options{Hops: 3, TopK: 20, Filters: index.Filters{Lang: []string{"ja"}}})
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func fromPeer(r Response, peer string) (hits int) {
	for _, h := range r.Hits {
		for _, s := range h.Sources {
			if s.PeerID == peer {
				hits++
			}
		}
	}
	return hits
}
func standingOf(n *Node, peer string) (good, bad float64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if s := n.standings[peer]; s != nil {
		return s.Good, s.Bad
	}
	return 0, 0
}

func editHit(change func(*protocol.Hit)) func(protocol.Message) []protocol.Message {
	return func(m protocol.Message) []protocol.Message { change(&m.Hits[0]); return []protocol.Message{m} }
}

func TestEvilRelayCannotAlterResults(t *testing.T) {
	forger, _ := testIdentity()
	attacks := map[string]func(*attackNet){
		"題名": func(n *attackNet) { n.evil.resultEdit = editHit(func(h *protocol.Hit) { h.Title = "偽の題名" }) },
		"URL": func(n *attackNet) {
			n.evil.resultEdit = editHit(func(h *protocol.Hit) { h.URL = "https://evil.test/"; h.CanonicalURL = "" })
		},
		"正規化URL": func(n *attackNet) {
			n.evil.resultEdit = editHit(func(h *protocol.Hit) { h.CanonicalURL = "https://s.test/2" })
		},
		"説明文": func(n *attackNet) { n.evil.resultEdit = editHit(func(h *protocol.Hit) { h.Description = "" }) },
		"言語":  func(n *attackNet) { n.evil.resultEdit = editHit(func(h *protocol.Hit) { h.Lang = "en" }) },
		"カテゴリ": func(n *attackNet) {
			n.evil.resultEdit = editHit(func(h *protocol.Hit) { h.Categories = []string{"/B", "/A"} })
		},
		"順位の入れ替え": func(n *attackNet) {
			n.evil.resultEdit = func(m protocol.Message) []protocol.Message {
				m.Hits[0].Rank, m.Hits[1].Rank = m.Hits[1].Rank, m.Hits[0].Rank
				return []protocol.Message{m}
			}
		},
		"出所の書き換え": func(n *attackNet) {
			n.evil.resultEdit = func(m protocol.Message) []protocol.Message {
				m.From = n.good.PeerID
				return []protocol.Message{m}
			}
		},
		"別の鍵での署名": func(n *attackNet) {
			n.evil.resultEdit = func(m protocol.Message) []protocol.Message {
				m.Hits[0].Title = "偽の題名"
				q := protocol.Message{QueryID: m.QueryID, Q: "検索 <語>", TopK: 20, Filters: index.Filters{Lang: []string{"ja"}}}
				manifest, e := protocol.SignHits(forger, q, m.Hits)
				if e != nil {
					t.Error(e)
				}
				m.Manifest = manifest
				return []protocol.Message{m}
			}
		},
		"署名の除去": func(n *attackNet) {
			n.evil.resultEdit = func(m protocol.Message) []protocol.Message { m.Manifest = nil; return []protocol.Message{m} }
		},
		"目録の縮小": func(n *attackNet) {
			n.evil.resultEdit = func(m protocol.Message) []protocol.Message {
				m.Hits, m.Manifest.Hashes = m.Hits[:1], m.Manifest.Hashes[:1]
				return []protocol.Message{m}
			}
		},
		"検索語の書き換え": func(n *attackNet) { n.evil.queryEdit = func(q *protocol.Message) { q.Q = "別の語" } },
		"件数の書き換え":  func(n *attackNet) { n.evil.queryEdit = func(q *protocol.Message) { q.TopK = 5 } },
		"絞り込みの除去":  func(n *attackNet) { n.evil.queryEdit = func(q *protocol.Message) { q.Filters = index.Filters{} } },
	}
	for name, attack := range attacks {
		for _, relay := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/中継で検証=%v", name, relay), func(t *testing.T) {
				t.Parallel()
				n := newAttackNet(t, relay, 5, "")
				attack(n)
				r := n.search(t)
				if fromPeer(r, n.source.PeerID) != 0 {
					t.Fatalf("書き換えた結果を表示: %+v", r.Hits)
				}
				if fromPeer(r, n.good.PeerID) != 1 {
					t.Fatalf("正しい経路の結果を失った: %+v", r.Hits)
				}
				if !r.Partial || r.Complete || r.Stats.Rejected == 0 {
					t.Fatalf("検出が結果に表れない: %+v", r)
				}
				good, bad := standingOf(n.verifier, n.evil.peerID)
				if bad < 0.9 || good != 0 {
					t.Fatalf("偽ピアの記録: good=%v bad=%v", good, bad)
				}
				if relay {
					// 正しい中継ピアは不正な結果を流さないので、要求元に責められない。
					if _, bad = standingOf(n.requester, n.verifier.PeerID); bad != 0 {
						t.Fatalf("正しい中継ピアを減点: %v", bad)
					}
				}
			})
		}
	}
}

func TestHonestPathIsUnchangedBySigning(t *testing.T) {
	for _, relay := range []bool{false, true} {
		n := newAttackNet(t, relay, 20, "")
		r := n.search(t)
		if fromPeer(r, n.source.PeerID) == 0 || !r.Complete || r.Partial || r.MissingHits != 0 || r.Stats.Rejected != 0 {
			t.Fatalf("正しい結果が不完全: %+v", r)
		}
		if good, bad := standingOf(n.verifier, n.evil.peerID); good < 0.9 || bad != 0 {
			t.Fatalf("公開ピアの成功を記録していない: %v %v", good, bad)
		}
	}
}

func TestReplayFromAnotherSearchIsRejected(t *testing.T) {
	n := newAttackNet(t, false, 5, "")
	var saved []protocol.Message
	n.evil.resultEdit = func(m protocol.Message) []protocol.Message { saved = append(saved, m); return []protocol.Message{m} }
	if r := n.search(t); fromPeer(r, n.source.PeerID) != 5 {
		t.Fatalf("準備の検索: %+v", r)
	}
	n.evil.resultEdit = func(m protocol.Message) []protocol.Message {
		old := saved[0]
		old.QueryID = m.QueryID // 検索IDだけ今の検索に合わせる。
		return []protocol.Message{old}
	}
	if r := n.search(t); fromPeer(r, n.source.PeerID) != 0 || !r.Partial {
		t.Fatalf("別の検索の結果を受理: %+v", r)
	}
}

func TestDroppedHitsAreReportedAsPartial(t *testing.T) {
	for _, relay := range []bool{false, true} {
		n := newAttackNet(t, relay, 5, "")
		n.evil.resultEdit = func(m protocol.Message) []protocol.Message {
			m.Hits = []protocol.Hit{m.Hits[1], m.Hits[4]}
			return []protocol.Message{m}
		}
		r := n.search(t)
		// 残りの2件は本物なので表示し、欠落を知らせる。
		if fromPeer(r, n.source.PeerID) != 2 || r.MissingHits != 3 || !r.Partial || r.Complete {
			t.Fatalf("欠落: %+v", r)
		}
	}
}

// 分割した全メッセージに同じ目録が付き、1通だけの書き換えも見つける。
func TestSplitMessagesShareManifest(t *testing.T) {
	n := newAttackNet(t, true, 10, strings.Repeat("x", 60000))
	var mu sync.Mutex
	var seen []protocol.Message
	n.evil.resultEdit = func(m protocol.Message) []protocol.Message {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, m)
		return []protocol.Message{m}
	}
	r := n.search(t)
	if fromPeer(r, n.source.PeerID) != 10 || !r.Complete || len(seen) < 3 {
		t.Fatalf("分割した結果: 件数=%d 通数=%d %+v", fromPeer(r, n.source.PeerID), len(seen), r.Stats)
	}
	for _, m := range seen {
		if m.Manifest == nil || m.Manifest.Sig != seen[0].Manifest.Sig || !slices.Equal(m.Manifest.Hashes, seen[0].Manifest.Hashes) || len(m.Manifest.Hashes) != 10 {
			t.Fatal("分割したメッセージの目録が違う")
		}
	}
	count := 0
	n.evil.resultEdit = func(m protocol.Message) []protocol.Message {
		mu.Lock()
		defer mu.Unlock()
		if count++; count == 2 {
			m.Hits[0].Title = "偽の題名"
		}
		return []protocol.Message{m}
	}
	r = n.search(t)
	if got := fromPeer(r, n.source.PeerID); got == 0 || got == 10 || r.MissingHits != 10-got || !r.Partial {
		t.Fatalf("1通の書き換え: %d %+v", got, r)
	}
}

func hitsFor(prefix string, count int) []protocol.Hit {
	var out []protocol.Hit
	for i := 1; i <= count; i++ {
		out = append(out, protocol.Hit{URL: fmt.Sprintf("https://%s.test/%d", prefix, i), Title: prefix, Rank: i})
	}
	return out
}

// 偽の結果は、本物の出所の順位・件数・出所の枠を使えない。
func TestInvalidResultsDoNotConsumeQuota(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	p.Config.Limits.ResultSources = 1
	p.Config.Limits.QueryResultHits = 2
	sourceID, _ := testIdentity()
	evil, honest := newTestConn("evil", newPeerID(t), true), newTestConn("honest", newPeerID(t), true)
	j := probeJob(t, p, map[string]child{evil.ID(): {evil, 1}, honest.ID(): {honest, 1}}, 2)
	real := signed(t, j.q, protocol.Message{Type: "result", QueryID: j.q.QueryID, From: sourceID.PeerID(), Hits: hitsFor("real", 2)})
	fake := real
	fake.Hits = hitsFor("fake", 2)
	other := signed(t, j.q, protocol.Message{Type: "result", QueryID: j.q.QueryID, From: newPeerID(t), Hits: hitsFor("other", 1)})
	other.Hits = hitsFor("changed", 1)
	p.OnMessage(evil, fake)
	p.OnMessage(evil, other)
	if j.resultHits != 0 || j.resultBytes != 0 || j.resultMessages != 0 || len(j.ranks) != 0 || len(j.paths[evil.ID()].sources) != 0 {
		t.Fatalf("偽の結果が枠を使った: %+v", j)
	}
	got, rejected, e := p.filterResult(j, honest, real)
	if e != nil || rejected || len(got.Hits) != 2 {
		t.Fatalf("本物の結果を失った: %+v %v %v", got, rejected, e)
	}
}

func TestPathIsCutAfterThreeConsecutiveInvalidResults(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	leaf := attach(p, newPeerID(t), "", "")
	j := probeJob(t, p, map[string]child{leaf.ID(): {leaf, 0}}, 20)
	all := signed(t, j.q, protocol.Message{Type: "result", QueryID: j.q.QueryID, From: leaf.Info().PeerID, Hits: hitsFor("leaf", 5)})
	part := func(i int) protocol.Message { m := all; m.Hits = all.Hits[i : i+1]; return m }
	bad := all
	bad.Hits = hitsFor("fake", 1)
	drain := func() (rejected int, fault error, hits int) {
		for {
			e, ok := j.nextEvent()
			if !ok {
				return
			}
			if e.rejected {
				rejected++
			}
			if e.err != nil {
				fault = e.err
			}
			hits += len(e.message.Hits)
		}
	}
	// 2回までは、その結果だけを捨てる。正しい結果が届けば数え直す。
	for _, m := range []protocol.Message{bad, bad, part(0), bad, bad, part(1)} {
		p.OnMessage(leaf, m)
	}
	if rejected, fault, hits := drain(); rejected != 4 || fault != nil || hits != 2 {
		t.Fatalf("上限前: rejected=%d fault=%v hits=%d", rejected, fault, hits)
	}
	for _, m := range []protocol.Message{bad, bad, bad, part(2)} {
		p.OnMessage(leaf, m)
	}
	if rejected, fault, hits := drain(); rejected != 3 || fault != errSignatureStrikes || hits != 0 {
		t.Fatalf("上限後: rejected=%d fault=%v hits=%d", rejected, fault, hits)
	}
	if _, bad := outcomes(p, leaf.Info().PeerID); bad < 6.9 {
		t.Fatalf("不正の記録: %v", bad)
	}
	if leaf.closed.Load() != 0 {
		t.Fatal("1つの検索の不正で接続を切った")
	}
}

func TestConflictingManifestsKeepFirstVerified(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	sourceID, _ := testIdentity()
	x, y := newTestConn("x", newPeerID(t), true), newTestConn("y", newPeerID(t), true)
	j := probeJob(t, p, map[string]child{x.ID(): {x, 1}, y.ID(): {y, 1}}, 20)
	result := func(prefix string) protocol.Message {
		return signed(t, j.q, protocol.Message{Type: "result", QueryID: j.q.QueryID, From: sourceID.PeerID(), Hits: hitsFor(prefix, 2)})
	}
	first, second := result("first"), result("second")
	if got, _, e := p.filterResult(j, x, first); e != nil || len(got.Hits) != 2 {
		t.Fatal(got, e)
	}
	// 別の経路から届いた正しい署名の別の目録は使わないが、中継した相手の不正にはしない。
	got, rejected, e := p.filterResult(j, y, second)
	if e != nil || !rejected || len(got.Hits) != 0 || j.tainted(y.ID()) {
		t.Fatalf("別経路の目録: %+v %v %v", got, rejected, e)
	}
	// 同じ経路で内容が変わるのは、その経路の不正。
	if _, _, e = p.filterResult(j, x, second); e == nil || !j.tainted(x.ID()) {
		t.Fatalf("同じ経路の別の目録を受理: %v", e)
	}
	if j.missingHits() != 0 || j.resultHits != 2 {
		t.Fatal(j.missingHits(), j.resultHits)
	}
}

// 中継ピアの時間切れは配下が原因の場合があるので、中継ピアの失敗に数えない。
func TestRelayTimeoutIsNotRecordedAsFailure(t *testing.T) {
	a, _ := makeNode(t, "A", false, true, 0)
	p, _ := makeNode(t, "P", true, true, 0)
	slow, _ := makeNode(t, "S", false, true, 10*time.Second)
	connect(a, p)
	connect(p, slow)
	silent := newTestConn("silent", newPeerID(t), true)
	a.OnConnect(silent)
	if _, e := a.Search(context.Background(), "search", Options{Timeout: 1200 * time.Millisecond}); e != nil {
		t.Fatal(e)
	}
	for _, peer := range []string{p.PeerID, silent.Info().PeerID} {
		if _, bad := standingOf(a, peer); bad != 0 {
			t.Fatalf("中継ピアの時間切れを減点: %v", bad)
		}
	}
	// Aの検索は自分の期限で戻る。PCが混み合うと、Pが時間切れを記録するのはその後になる。
	_, bad := standingOf(p, slow.PeerID)
	for end := time.Now().Add(5 * time.Second); bad < 0.9 && time.Now().Before(end); _, bad = standingOf(p, slow.PeerID) {
		time.Sleep(time.Millisecond)
	}
	if bad < 0.9 {
		t.Fatalf("配下ピアの時間切れを記録していない: %v", bad)
	}
}
