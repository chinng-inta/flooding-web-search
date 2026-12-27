package node

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/record"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/oklog/ulid/v2"
)

// stuckParentは結果を受け取らない要求元。
type stuckParent struct{ id string }

func (*stuckParent) ID() string             { return "parent" }
func (p *stuckParent) Info() transport.Info { return transport.Info{PeerID: p.id} }
func (*stuckParent) Close() error           { return nil }
func (*stuckParent) Send(ctx context.Context, m protocol.Message) error {
	if m.Type != "result" {
		return nil
	}
	<-ctx.Done()
	return ctx.Err()
}

// 要求元が結果を受け取らず、期限までに処理できなくても、答え終えた相手の失敗にしない。
func TestDoneBeforeDeadlineIsNotTimeout(t *testing.T) {
	var wg sync.WaitGroup
	var bad atomic.Int64
	for range 24 { // 期限切れとの競合なので、1回では再現しないことがある。
		p, _ := makeNode(t, "P", true, false, 0)
		p.Index = nil
		b, _ := makeNode(t, "B", false, true, 0)
		connect(p, b)
		parent := &stuckParent{newPeerID(t)}
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.OnMessage(parent, protocol.Message{Type: "query", QueryID: ulid.Make().String(), Q: "x", TopK: 5, Deadline: time.Now().Add(1300 * time.Millisecond)})
			for p.active() > 0 {
				time.Sleep(10 * time.Millisecond)
			}
			p.mu.Lock()
			defer p.mu.Unlock()
			if s := p.standings[b.PeerID]; s != nil && s.Bad > 0 {
				bad.Add(1)
			}
		}()
	}
	wg.Wait()
	if n := bad.Load(); n > 0 {
		t.Fatalf("応答済みの相手を失敗に数えた: %d/24", n)
	}
}

func TestUnreadTerminalKeepsItsMeaning(t *testing.T) {
	a, _ := makeNode(t, "A", true, false, 0)
	id := newPeerID(t)
	info := transport.Info{PeerID: id, Role: protocol.Role{Serve: true}}
	start := time.Now().Add(-2 * time.Second)
	record := func(events ...event) (good, bad float64) {
		a.standings = map[string]*standing{}
		j := &job{ctx: context.Background(), wake: make(chan struct{}, 1), expected: map[string]transport.Info{"c": info}}
		for _, e := range events {
			e.connID = "c"
			a.deliver(j, e)
		}
		done, ok := j.unread("c")
		if !ok {
			t.Fatal("届いた応答がない")
		}
		if done != nil {
			a.recordDone(j, info, *done, start)
		}
		if s := a.standings[id]; s != nil {
			return s.Good, s.Bad
		}
		return 0, 0
	}
	done := protocol.Message{Type: "done", From: id}
	timedOut, forged := done, done
	timedOut.Stats.TimedOut = 1
	forged.From = newPeerID(t)
	for name, c := range map[string]struct {
		events    []event
		good, bad float64
	}{
		"正常":       {[]event{{message: done}}, 1, 0},
		"時間切れの申告":  {[]event{{message: timedOut}}, 0, 1},
		"別の鍵":      {[]event{{message: forged}}, 0, 1},
		"重複":       {[]event{{message: protocol.Message{Type: "dup"}}}, 0, 0},
		"未検査の結果あり": {[]event{{message: protocol.Message{Type: "result"}}, {message: done}}, 0, 0},
		"切断":       {[]event{{err: errors.New("closed")}}, 0, 0},
	} {
		if good, bad := record(c.events...); good != c.good || bad != c.bad {
			t.Errorf("%s: good=%v bad=%v", name, good, bad)
		}
	}
}

// lateIndexは、期限を過ぎてもreleaseが閉じるまで戻らない索引。
type lateIndex struct {
	fakeIndex
	running, most atomic.Int64
	release       chan struct{}
}

func (x *lateIndex) Search(context.Context, index.Query) ([]index.Hit, error) {
	now := x.running.Add(1)
	defer x.running.Add(-1)
	for most := x.most.Load(); now > most && !x.most.CompareAndSwap(most, now); most = x.most.Load() {
	}
	<-x.release
	return nil, nil
}

func TestLateIndexSearchesStayWithinLimitWithoutBlockingRelay(t *testing.T) {
	a, _ := makeNode(t, "A", false, false, 0)
	a.Index = nil
	p, _ := makeNode(t, "P", true, true, 0)
	b, _ := makeNode(t, "B", false, true, 0)
	late := &lateIndex{release: make(chan struct{})}
	p.Index = late
	connect(a, p)
	limit := p.Config.Limits.Concurrent
	var wg sync.WaitGroup
	for range 3 {
		for range limit {
			wg.Add(1)
			go func() {
				defer wg.Done()
				p.Search(context.Background(), "x", Options{Timeout: 100 * time.Millisecond})
			}()
		}
		wg.Wait()
		for end := time.Now().Add(5 * time.Second); p.active() > 0 && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
		}
	}
	if most := late.most.Load(); most > int64(limit) {
		t.Errorf("上限%dに対して、%d件の検索が索引で動いた", limit, most)
	}
	// 索引の枠が埋まっていても、配下の結果は中継する。
	connect(p, b)
	r, e := a.Search(context.Background(), "x", Options{Timeout: time.Second})
	if e != nil || len(r.Hits) != 1 {
		t.Errorf("中継が止まった: %+v %v", r, e)
	}
	close(late.release)
}

func TestRemoteSearchesLeaveIndexSlotsForOwnSearches(t *testing.T) {
	n, _ := makeNode(t, "N", false, true, 0)
	for range cap(n.remoteIndexSlots) {
		if _, e := n.acquireIndex(&job{ctx: context.Background()}); e != nil {
			t.Fatal(e)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, e := n.acquireIndex(&job{ctx: ctx}); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("他のピアの検索が予約分を使った", e)
	}
	release, e := n.acquireIndex(&job{ctx: context.Background(), origin: true})
	if e != nil {
		t.Fatal(e)
	}
	release()
	if len(n.indexSlots) != cap(n.remoteIndexSlots) {
		t.Fatal("枠の数が合わない", len(n.indexSlots))
	}
}

// changingIndexは、変更を反映した直後に要求を取り消す。
type changingIndex struct {
	fakeIndex
	entered, proceed chan struct{}
	applied          atomic.Bool
	after            func()
}

func (x *changingIndex) Upsert(context.Context, []record.Record) error {
	if x.entered != nil {
		close(x.entered)
		<-x.proceed
	}
	x.applied.Store(true)
	if x.after != nil {
		x.after()
	}
	return nil
}
func (*changingIndex) Stats(ctx context.Context) (index.Stats, error) {
	return index.Stats{}, ctx.Err()
}

func TestAppliedChangeIsNotReportedAsCancelled(t *testing.T) {
	n, _ := makeNode(t, "N", false, true, 0)
	ctx, cancel := context.WithCancel(context.Background())
	x := &changingIndex{after: cancel}
	n.Index = x
	if _, e := n.Upsert(ctx, nil); e != nil || !x.applied.Load() {
		t.Fatal("適用した変更を失敗と返した", e)
	}
}

func TestCloseWaitsForRunningWrite(t *testing.T) {
	n, _ := makeNode(t, "N", false, true, 0)
	x := &changingIndex{entered: make(chan struct{}), proceed: make(chan struct{})}
	n.Index = x
	result := make(chan error, 1)
	go func() { _, e := n.Upsert(context.Background(), nil); result <- e }()
	<-x.entered
	n.StopAccepting()
	closed := make(chan struct{})
	go func() { n.Close(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("書き込みの途中で戻った")
	case <-time.After(100 * time.Millisecond):
	}
	close(x.proceed)
	<-closed
	if !x.applied.Load() {
		t.Fatal("書き込みが終わっていない")
	}
	if e := <-result; e != nil {
		t.Fatal("適用した変更を失敗と返した", e)
	}
}
