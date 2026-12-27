package node

import (
	"context"
	"errors"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/oklog/ulid/v2"
	"sync/atomic"
	"testing"
	"time"
)

func TestOneHopChainAndPublicOrigin(t *testing.T) {
	a, _ := makeNode(t, "A", false, true, 0)
	p, _ := makeNode(t, "P", true, true, 0)
	q, qi := makeNode(t, "Q", true, true, 0)
	r, ri := makeNode(t, "R", true, true, 0)
	connect(a, p)
	connect(p, q)
	connect(q, r)
	got, e := a.Search(context.Background(), "search", Options{Hops: 1})
	if e != nil || !got.Complete || got.Partial || len(got.Hits) != 3 || names(got)["Q"] != 1 || ri.calls.Load() != 0 {
		t.Fatalf("one hop: %+v %v", got, e)
	}
	calls := qi.calls.Load()
	got, e = p.Search(context.Background(), "search", Options{Hops: 0})
	if e != nil || len(got.Hits) != 2 || qi.calls.Load() != calls {
		t.Fatalf("public origin zero: %+v %v", got, e)
	}
	got, e = p.Search(context.Background(), "search", Options{Hops: 1})
	if e != nil || len(got.Hits) != 3 || names(got)["Q"] != 1 || ri.calls.Load() != 0 {
		t.Fatalf("public origin one: %+v %v", got, e)
	}
}

func TestPrivateMultihomingDoesNotRelay(t *testing.T) {
	b, _ := makeNode(t, "B", false, true, 0)
	p, _ := makeNode(t, "P", true, true, 0)
	a, _ := makeNode(t, "A", false, true, 0)
	q, qi := makeNode(t, "Q", true, true, 0)
	connect(b, p)
	connect(p, a)
	connect(a, q)
	got, e := b.Search(context.Background(), "search", Options{Hops: 3})
	if e != nil || len(got.Hits) != 3 || qi.calls.Load() != 0 {
		t.Fatalf("private relay: %+v %v", got, e)
	}
}

func TestSelectionRotatesAndHonorsCaps(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	p.Config.Limits.Forward = 1
	p.Config.Limits.PushDown = 1
	for i := 0; i < 5; i++ {
		q, _ := makeNode(t, string(rune('Q'+i)), true, true, 0)
		connect(p, q)
	}
	for i := 0; i < 5; i++ {
		b, _ := makeNode(t, string(rune('a'+i)), false, true, 0)
		connect(p, b)
	}
	reached := map[string]bool{}
	for i := 0; i < 50; i++ {
		j := &job{q: protocol.Message{QueryID: ulid.Make().String(), HopsRemaining: 1}, origin: true}
		targets := p.targets(j)
		if len(targets) != 2 {
			t.Fatal(len(targets))
		}
		for _, ch := range targets {
			reached[ch.conn.Info().PeerID] = true
		}
	}
	if len(reached) <= 2 {
		t.Fatalf("fixed selection: %v", reached)
	}
}

type testConn struct {
	closed       atomic.Int32
	policyReason atomic.Value
	id           string
	info         transport.Info
	messages     chan protocol.Message
}

func (c *testConn) ID() string                      { return c.id }
func (c *testConn) Info() transport.Info            { return c.info }
func (c *testConn) Close() error                    { c.closed.Add(1); return nil }
func (c *testConn) ClosePolicy(reason string) error { c.policyReason.Store(reason); return c.Close() }
func (c *testConn) Send(ctx context.Context, m protocol.Message) error {
	select {
	case c.messages <- m:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func newTestConn(id, peer string, public bool) *testConn {
	return &testConn{id: id, info: transport.Info{PeerID: peer, Role: protocol.Role{Public: public, Serve: true}}, messages: make(chan protocol.Message, 100)}
}

func TestResultSourceRanksAndAggregateBudgets(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	b, _ := makeNode(t, "B", false, true, 0)
	c := newTestConn("b", b.PeerID, false)
	j := &job{q: protocol.Message{TopK: 2}, expected: map[string]transport.Info{c.ID(): c.Info()}}
	m := protocol.Message{Type: "result", From: p.PeerID, Hits: []protocol.Hit{{URL: "https://e.test/a", Rank: 1}}}
	if _, _, e := p.filterResult(j, c, m); e == nil {
		t.Fatal("source spoof accepted")
	}
	m.From = b.PeerID
	m = signed(t, j.q, m)
	got, rejected, e := p.filterResult(j, c, m)
	if e != nil || rejected || len(got.Hits) != 1 {
		t.Fatalf("ranks: %+v %v %v", got, rejected, e)
	}
	// 目録にない順位の結果は、件数の枠に数える前に捨てる。
	extra := m
	extra.Hits = append(append([]protocol.Hit{}, m.Hits...), protocol.Hit{URL: "https://e.test/b", Rank: 1}, protocol.Hit{URL: "https://e.test/c", Rank: 3})
	if _, _, e = p.filterResult(j, c, extra); !errors.Is(e, errInvalidSignature) || j.resultHits != 1 {
		t.Fatalf("目録にない結果: %v hits=%d", e, j.resultHits)
	}
	got, rejected, e = p.filterResult(j, c, m)
	if e != nil || !rejected || len(got.Hits) != 0 {
		t.Fatal("cross-message duplicate rank")
	}
	p.Config.Limits.ResultMessages = 4
	if _, _, e = p.filterResult(j, c, m); !errors.Is(e, errResultBudget) {
		t.Fatalf("invalid and duplicate messages must count: %v", e)
	}
	// JSONの未知フィールドも実フレームサイズとして総量に数える。
	j = &job{q: protocol.Message{TopK: 2}, expected: map[string]transport.Info{c.ID(): c.Info()}}
	p.Config.Limits.QueryResultBytes = p.Config.Limits.ResultBytes
	m.WireBytes = p.Config.Limits.ResultBytes
	if _, _, e = p.filterResult(j, c, m); e != nil {
		t.Fatal(e)
	}
	if _, _, e = p.filterResult(j, c, m); !errors.Is(e, errResultBudget) {
		t.Fatalf("wire size ignored: %v", e)
	}
}

func TestRateSurvivesDisconnectAndExpiredCache(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	b, _ := makeNode(t, "B", false, true, 0)
	now := time.Now()
	p.Config.Limits.Burst = 1
	if !p.consumeRate(b.PeerID, now) {
		t.Fatal("first rate")
	}
	p.OnDisconnect(newTestConn("old", b.PeerID, false), nil)
	if p.consumeRate(b.PeerID, now) {
		t.Fatal("reconnect reset rate")
	}
	p.remember("expired", now.Add(-time.Second))
	p.remember("live", now.Add(time.Second))
	p.cleanup(now)
	if _, ok := p.seen["expired"]; ok || len(p.seen) != 1 {
		t.Fatal(p.seen)
	}
}

func TestIncomingMinimumDeadlineAndParentCancellation(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, time.Second)
	b, _ := makeNode(t, "B", false, true, 0)
	c := newTestConn("b", b.PeerID, false)
	q := protocol.Message{Type: "query", QueryID: ulid.Make().String(), Q: "search", TopK: 2, Deadline: time.Now().Add(config.MinRemaining / 2)}
	p.OnMessage(c, q)
	if m := <-c.messages; m.Stats.Rejected != 1 {
		t.Fatal(m)
	}
	q.QueryID = ulid.Make().String()
	q.Deadline = time.Now().Add(time.Second)
	p.OnMessage(c, q)
	p.OnDisconnect(c, context.Canceled)
	select {
	case m := <-c.messages:
		if m.Type != "done" || m.Stats.Cancelled != 1 || m.Stats.TimedOut != 0 {
			t.Fatal(m)
		}
	case <-time.After(time.Second):
		t.Fatal("no cancellation done")
	}
}

func TestEventBackpressureIsNonBlocking(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	j := &job{ctx: ctx, cancel: cancel}
	for i := 0; i < config.ChildEventQueue+1; i++ {
		p.deliver(j, event{connID: "bad"})
	}
	p.deliver(j, event{connID: "good", message: protocol.Message{Type: "done"}})
	if ctx.Err() != nil {
		t.Fatal("child overflow cancelled whole query")
	}
	good, bad := false, false
	for {
		e, ok := j.nextEvent()
		if !ok {
			break
		}
		good = good || e.connID == "good"
		bad = bad || errors.Is(e.err, errBackpressure)
	}
	if !good || !bad {
		t.Fatalf("good=%v bad=%v", good, bad)
	}
}

func TestDefaultForwardAndPushDownCaps(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	for i := 0; i < config.MaxForward+2; i++ {
		q, _ := makeNode(t, "Q", true, true, 0)
		connect(p, q)
	}
	for i := 0; i < config.MaxPushDown+2; i++ {
		b, _ := makeNode(t, "B", false, true, 0)
		connect(p, b)
		promote(p, b.PeerID)
	}
	targets := p.targets(&job{q: protocol.Message{QueryID: ulid.Make().String(), HopsRemaining: 1}, origin: true})
	forward, push := 0, 0
	for _, ch := range targets {
		if ch.hops == 1 {
			forward++
		} else {
			push++
		}
	}
	if forward != config.MaxForward || push != config.MaxPushDown {
		t.Fatalf("forward=%d push=%d", forward, push)
	}
}

func TestRemoteLoadLeavesLocalCapacity(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, time.Second)
	b, _ := makeNode(t, "B", false, true, 0)
	c := newTestConn("b", b.PeerID, false)
	p.Config.Limits.Burst = 100
	p.Config.Limits.PeerConcurrent = p.Config.Limits.Concurrent
	remoteCapacity := p.Config.Limits.Concurrent - p.Config.Limits.ReservedLocal
	for i := 0; i < remoteCapacity+1; i++ {
		p.OnMessage(c, protocol.Message{Type: "query", QueryID: ulid.Make().String(), Q: "search", TopK: 2, Deadline: time.Now().Add(2 * time.Second)})
	}
	select {
	case m := <-c.messages:
		if m.Stats.Rejected != 1 {
			t.Fatal(m)
		}
	case <-time.After(time.Second):
		t.Fatal("remote cap not enforced")
	}
	got, e := p.Search(context.Background(), "search", Options{Timeout: 100 * time.Millisecond})
	if e != nil || !got.Partial {
		t.Fatalf("reserved local slot: %+v %v", got, e)
	}
}
