package node

import (
	"context"
	"errors"
	"fmt"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/oklog/ulid/v2"
	"strings"
	"testing"
	"time"
)

func probeJob(t *testing.T, n *Node, children map[string]child, top int) *job {
	t.Helper()
	ctx, cancel := context.WithCancelCause(context.Background())
	t.Cleanup(func() { cancel(nil) })
	j := &job{q: protocol.Message{QueryID: ulid.Make().String(), TopK: top, HopsRemaining: 2}, ctx: ctx, cancel: cancel}
	j.setChildren(children)
	n.allocateBudgets(j, children)
	n.mu.Lock()
	n.jobs[j.q.QueryID] = j
	n.mu.Unlock()
	t.Cleanup(func() { n.mu.Lock(); delete(n.jobs, j.q.QueryID); n.mu.Unlock() })
	return j
}
func TestLegalSplitHitsWithFullDefaultFanout(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	children := map[string]child{}
	for i := 0; i < 3; i++ {
		id, _ := testIdentity()
		c := newTestConn(fmt.Sprint("relay", i), id.PeerID(), true)
		children[c.ID()] = child{c, 1}
	}
	var leaf *testConn
	for i := 0; i < 20; i++ {
		id, _ := testIdentity()
		c := newTestConn(fmt.Sprint("leaf", i), id.PeerID(), false)
		children[c.ID()] = child{c, 0}
		leaf = c
	}
	j := probeJob(t, p, children, 20)
	// 1件ずつ送ると目録が毎回付く。説明文の上限65536では、2経路分の合計が全体8MiBの枠をわずかに超える。
	all := protocol.Message{Type: "result", QueryID: j.q.QueryID, From: leaf.Info().PeerID}
	for i := 1; i <= 20; i++ {
		all.Hits = append(all.Hits, protocol.Hit{URL: fmt.Sprintf("https://leaf.test/%d", i), Rank: i, Description: strings.Repeat("x", 64000)})
	}
	remote, own := signed(t, j.q, all), all
	own.From = p.PeerID
	own = signed(t, j.q, own)
	for i := 1; i <= 20; i++ {
		m := remote
		m.Hits = all.Hits[i-1 : i]
		p.OnMessage(leaf, m)
		local := own
		local.Hits = m.Hits
		filtered, rejected, e := p.filterResult(j, nil, local)
		if e != nil || rejected || len(filtered.Hits) != 1 {
			t.Fatalf("local %d rejected: %v", i, e)
		}
	}
	// result枠を使い切ってもdoneは独立枠。全20件を先に処理する。
	p.OnMessage(leaf, protocol.Message{Type: "done", QueryID: j.q.QueryID, From: leaf.Info().PeerID})
	count := 0
	for {
		e, ok := j.nextEvent()
		if !ok {
			break
		}
		if e.err != nil || e.rejected {
			t.Fatalf("legal result rejected: %+v", e)
		}
		if e.message.Type == "result" {
			count++
		}
		if e.message.Type == "done" && count != 20 {
			t.Fatal("done overtook results")
		}
	}
	if count != 20 || leaf.closed.Load() != 0 {
		t.Fatalf("hits=%d closed=%d", count, leaf.closed.Load())
	}
}
func TestRelayBurstTwentyFourMessagesAndDone(t *testing.T) {
	p, _ := makeNode(t, "P", false, false, 0)
	id, _ := testIdentity()
	c := newTestConn("relay", id.PeerID(), true)
	j := probeJob(t, p, map[string]child{c.ID(): {c, 0}}, 20)
	for i := 0; i < 24; i++ {
		source, _ := testIdentity()
		p.OnMessage(c, signed(t, j.q, protocol.Message{Type: "result", QueryID: j.q.QueryID, From: source.PeerID(), Hits: []protocol.Hit{{URL: fmt.Sprintf("https://e.test/%d", i), Rank: 1}}}))
	}
	p.OnMessage(c, protocol.Message{Type: "done", QueryID: j.q.QueryID, From: c.Info().PeerID})
	count := 0
	for {
		e, ok := j.nextEvent()
		if !ok {
			break
		}
		if e.err != nil {
			t.Fatal(e.err)
		}
		if e.message.Type == "result" {
			count++
		}
		if e.message.Type == "done" && count != 24 {
			t.Fatal("done order")
		}
	}
	if count != 24 || j.ctx.Err() != nil || c.closed.Load() != 0 {
		t.Fatalf("count=%d", count)
	}
}
func TestBudget513IsolatedFromQueueDoesNotCloseSiblingLink(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	id, _ := testIdentity()
	c := newTestConn("leaf", id.PeerID(), false)
	j := probeJob(t, p, map[string]child{c.ID(): {c, 0}}, 20)
	j.paths[c.ID()].maxMessages = 512
	j.paths[c.ID()].maxBytes = p.Config.Limits.QueryResultBytes
	for i := 0; i < 513; i++ {
		p.OnMessage(c, protocol.Message{Type: "result", QueryID: j.q.QueryID, From: c.Info().PeerID})
		e, ok := j.nextEvent()
		if !ok {
			t.Fatal("missing event")
		}
		if i < 512 && e.err != nil {
			t.Fatalf("premature fault %d %v", i, e.err)
		}
		if i == 512 && (!errors.Is(e.err, errResultBudget) || !e.rejected) {
			t.Fatalf("budget not reached: %+v", e)
		}
	}
	if c.closed.Load() != 0 || j.ctx.Err() != nil {
		t.Fatal("single query budget closed/cancelled link")
	}
	p.deliver(j, event{local: true, message: protocol.Message{Type: "result"}})
	if e, ok := j.nextEvent(); !ok || !e.local || e.err != nil {
		t.Fatal("local path lost")
	}
}
func TestSingleQueryRateRejectionAndPersistentPolicyClose(t *testing.T) {
	p, _ := makeNode(t, "P", true, false, 0)
	id, _ := testIdentity()
	c := newTestConn("caller", id.PeerID(), false)
	p.Config.Limits.Rate = 0.000001
	p.Config.Limits.Burst = 1
	p.rates[id.PeerID()] = &bucket{last: time.Now()}
	q := protocol.Message{Type: "query", QueryID: ulid.Make().String(), Q: "search", TopK: 1, Deadline: time.Now().Add(time.Second)}
	p.OnMessage(c, q)
	m := <-c.messages
	if m.Stats.Rejected != 1 || c.closed.Load() != 0 {
		t.Fatal("single rejection closed link", m)
	}
	for i := 1; i < config.RateViolationLimit; i++ {
		p.OnMessage(c, q)
	}
	if c.closed.Load() != 1 || c.policyReason.Load() != "rate_limit" {
		t.Fatal("persistent violation not explained", c.closed.Load())
	}
	// 表の満杯は違反カウントに含めず、別の鍵へdone(rejected)を返す。
	p.Config.Limits.RateCapacity = 1
	other, _ := testIdentity()
	fresh := newTestConn("fresh", other.PeerID(), false)
	for i := 0; i < 12; i++ {
		p.OnMessage(fresh, q)
		if (<-fresh.messages).Stats.Rejected != 1 {
			t.Fatal("capacity not recorded")
		}
	}
	if fresh.closed.Load() != 0 {
		t.Fatal("rate capacity treated as abuse")
	}
}
func TestOutboundRateTruncatesQueryKeepsConnection(t *testing.T) {
	p, _ := makeNode(t, "P", false, true, 0)
	relay, _ := makeNode(t, "relay", true, true, 0)
	connect(p, relay)
	p.Config.Limits.Burst = 1
	p.Config.Limits.Rate = 0.000001
	first, e := p.Search(context.Background(), "search", Options{})
	if e != nil || !first.Complete {
		t.Fatal(first, e)
	}
	second, e := p.Search(context.Background(), "search", Options{})
	if e != nil || second.Stats.Rejected != 1 || !second.Partial || p.Connections() != 1 || len(second.Hits) != 1 {
		t.Fatal(second, e)
	}
}
