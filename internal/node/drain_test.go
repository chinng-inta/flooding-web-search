package node

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/record"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/oklog/ulid/v2"
)

// 停止の合図の前に始めた検索は、配下の結果も含めて最後まで返す。
func TestDrainFinishesRunningSearchAndRefusesNew(t *testing.T) {
	a, _ := makeNode(t, "A", false, true, 0)
	p, _ := makeNode(t, "P", true, true, 0)
	b, _ := makeNode(t, "B", false, true, 300*time.Millisecond)
	connect(a, p)
	connect(p, b)
	type result struct {
		r Response
		e error
	}
	done := make(chan result, 1)
	go func() {
		r, e := a.Search(context.Background(), "search", Options{Hops: 0})
		done <- result{r, e}
	}()
	for end := time.Now().Add(2 * time.Second); ; time.Sleep(time.Millisecond) {
		p.mu.Lock()
		running := len(p.jobs)
		p.mu.Unlock()
		if running == 1 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("検索が始まらない")
		}
	}
	p.StopAccepting()
	if !p.Stopping() {
		t.Fatal("停止中にならない")
	}
	if _, e := p.Search(context.Background(), "search", Options{}); !errors.Is(e, ErrStopped) {
		t.Fatal("停止中に新しい検索を受けた", e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if left := p.Drain(ctx); left != 0 || ctx.Err() != nil {
		t.Fatal("進行中の検索を待たない", left, ctx.Err())
	}
	got := <-done
	if got.e != nil || !got.r.Complete || len(got.r.Hits) != 3 {
		t.Fatalf("%+v %v", got.r, got.e)
	}
}

func TestDrainStopsAtDeadlineAndReturnsImmediatelyWhenIdle(t *testing.T) {
	idle, _ := makeNode(t, "I", false, true, 0)
	idle.StopAccepting()
	if left := idle.Drain(context.Background()); left != 0 {
		t.Fatal(left)
	}
	slow, _ := makeNode(t, "S", false, true, time.Minute)
	go slow.Search(context.Background(), "search", Options{})
	for slow.active() == 0 {
		time.Sleep(time.Millisecond)
	}
	slow.StopAccepting()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if left := slow.Drain(ctx); left != 1 || time.Since(start) > time.Second {
		t.Fatal(left, time.Since(start))
	}
}

func (n *Node) active() int { n.mu.Lock(); defer n.mu.Unlock(); return len(n.jobs) }

// 停止中に届いた要求には、既存の3.0のピアが読めるdone(rejected)を返す。
func TestQueryDuringDrainGetsRejectedDone(t *testing.T) {
	n, _ := makeNode(t, "P", true, true, 0)
	n.StopAccepting()
	c := &replyConn{sent: make(chan protocol.Message, 1)}
	n.OnMessage(c, protocol.Message{Type: "query", QueryID: ulid.Make().String(), Q: "x", TopK: 1, Deadline: time.Now().Add(time.Second)})
	select {
	case m := <-c.sent:
		if m.Type != "done" || m.Stats.Rejected != 1 {
			t.Fatal(m)
		}
	case <-time.After(time.Second):
		t.Fatal("応答がない")
	}
}

type replyConn struct{ sent chan protocol.Message }

func (*replyConn) ID() string           { return "reply" }
func (*replyConn) Info() transport.Info { return transport.Info{PeerID: "peer"} }
func (c *replyConn) Send(_ context.Context, m protocol.Message) error {
	c.sent <- m
	return nil
}
func (*replyConn) Close() error { return nil }

type slowWrites struct {
	fakeIndex
	started, release chan struct{}
}

func (s *slowWrites) Upsert(context.Context, []record.Record) error {
	s.started <- struct{}{}
	<-s.release
	return nil
}

// 停止処理は、始まっている索引の変更も待つ。
func TestDrainWaitsForIndexWrite(t *testing.T) {
	n, _ := makeNode(t, "W", false, true, 0)
	s := &slowWrites{started: make(chan struct{}), release: make(chan struct{})}
	n.Index = s
	done := make(chan error, 1)
	go func() { _, e := n.Upsert(context.Background(), nil); done <- e }()
	<-s.started
	n.StopAccepting()
	short, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if left := n.Drain(short); left != 1 {
		t.Fatal(left)
	}
	if _, e := n.Upsert(context.Background(), nil); !errors.Is(e, ErrStopped) {
		t.Fatal(e)
	}
	close(s.release)
	if left := n.Drain(context.Background()); left != 0 {
		t.Fatal(left)
	}
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}
