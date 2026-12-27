package node

import (
	"context"
	"fmt"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/oklog/ulid/v2"
	"testing"
	"time"
)

func TestFloodingChildDoesNotCancelHealthySibling(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 5*time.Millisecond)
	good, _ := makeNode(t, "healthy", false, true, 20*time.Millisecond)
	connect(p, good)
	badID, _ := testIdentity()
	bad := newTestConn("bad", badID.PeerID(), false)
	p.OnConnect(bad)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		q := <-bad.messages
		for i := 0; i < 513; i++ {
			p.OnMessage(bad, protocol.Message{Type: "result", QueryID: q.QueryID, From: badID.PeerID()})
		}
	}()
	got, e := p.Search(context.Background(), "search", Options{Timeout: 500 * time.Millisecond})
	<-finished
	if e != nil || !got.Partial || got.Stats.Cancelled != 0 || got.Stats.TimedOut != 0 || got.Stats.Failed == 0 || len(got.Hits) != 2 || names(got)["healthy"] != 0 {
		t.Fatalf("sibling lost: %+v %v", got, e)
	}
}

func TestSourceCapTruncatesAndKeepsOtherPath(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	relayID, _ := testIdentity()
	relay := newTestConn("relay", relayID.PeerID(), true)
	healthyID, _ := testIdentity()
	healthy := newTestConn("healthy", healthyID.PeerID(), false)
	children := map[string]child{relay.ID(): {relay, 1}, healthy.ID(): {healthy, 0}}
	j := &job{q: protocol.Message{TopK: 20, HopsRemaining: 2}}
	j.setChildren(children)
	p.allocateBudgets(j, children)
	accepted, rejected := 0, 0
	for i := 0; i < 273; i++ {
		id, _ := testIdentity()
		m := protocol.Message{Type: "result", From: id.PeerID(), Hits: []protocol.Hit{{URL: fmt.Sprintf("https://e.test/%d", i), Rank: 1}}}
		got, drop, e := p.filterResult(j, relay, signed(t, j.q, m))
		if e != nil {
			t.Fatal(e)
		}
		accepted += len(got.Hits)
		if drop {
			rejected++
		}
	}
	m := protocol.Message{Type: "result", From: healthyID.PeerID(), Hits: []protocol.Hit{{URL: "https://healthy.test/", Rank: 1}}}
	got, drop, e := p.filterResult(j, healthy, signed(t, j.q, m))
	if e != nil || drop || len(got.Hits) != 1 || rejected == 0 || accepted >= 128 || len(j.ranks) > p.Config.Limits.ResultSources {
		t.Fatalf("accepted=%d rejected=%d healthy=%+v %v %v", accepted, rejected, got, drop, e)
	}
}

type saturatedParent struct{ *testConn }

func (c *saturatedParent) Send(ctx context.Context, m protocol.Message) error {
	if m.Type == "result" {
		return transport.ErrQueueFull
	}
	return c.testConn.Send(ctx, m)
}
func TestParentBackpressureReturnsDoneWithoutWaitingForDeadline(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	b, _ := makeNode(t, "B", false, true, 10*time.Millisecond)
	connect(p, b)
	parentID, _ := testIdentity()
	parent := &saturatedParent{newTestConn("parent", parentID.PeerID(), false)}
	q := protocol.Message{Type: "query", QueryID: ulid.Make().String(), Q: "search", TopK: 20, Deadline: time.Now().Add(time.Second)}
	p.OnMessage(parent, q)
	select {
	case done := <-parent.messages:
		if done.Type != "done" || done.Stats.Failed == 0 || done.Stats.Cancelled != 0 || done.Stats.TimedOut != 0 {
			t.Fatalf("%+v", done)
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("parent waited for deadline")
	}
}

func TestPeerConcurrentLimit(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, time.Second)
	id, _ := testIdentity()
	c := newTestConn("client", id.PeerID(), false)
	for i := 0; i < p.Config.Limits.PeerConcurrent+1; i++ {
		p.OnMessage(c, protocol.Message{Type: "query", QueryID: ulid.Make().String(), Q: "search", TopK: 20, Deadline: time.Now().Add(2 * time.Second)})
	}
	select {
	case done := <-c.messages:
		if done.Stats.Rejected != 1 {
			t.Fatal(done)
		}
	case <-time.After(time.Second):
		t.Fatal("peer concurrency not limited")
	}
	if _, e := p.Search(context.Background(), "search", Options{Timeout: 10 * time.Millisecond}); e != nil {
		t.Fatal("remote peer consumed local capacity", e)
	}
}
