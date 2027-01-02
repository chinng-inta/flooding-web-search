package node

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/record"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/chinng-inta/flooding-web-search/internal/transport/mem"
)

type fakeIndex struct {
	peer  string
	calls atomic.Int64
	delay time.Duration
}

func (f *fakeIndex) Search(ctx context.Context, _ index.Query) ([]index.Hit, error) {
	f.calls.Add(1)
	timer := time.NewTimer(f.delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
	}
	return []index.Hit{{URL: "https://example.test/" + f.peer, Title: f.peer, Rank: 1}}, nil
}
func (*fakeIndex) Upsert(context.Context, []record.Record) error { return nil }
func (*fakeIndex) Delete(context.Context, []string) error        { return nil }
func (*fakeIndex) Stats(context.Context) (index.Stats, error)    { return index.Stats{}, nil }
func (*fakeIndex) Close() error                                  { return nil }
func makeNode(t *testing.T, name string, public, serve bool, delay time.Duration) (*Node, *fakeIndex) {
	t.Helper()
	c := config.Defaults()
	c.Public = public
	c.Serve = serve
	c.AllowInsecureWS = true
	f := &fakeIndex{peer: name, delay: delay}
	id, err := testIdentity()
	if err != nil {
		t.Fatal(err)
	}
	n := New(context.Background(), c, id, f)
	t.Cleanup(n.Close)
	return n, f
}
func connect(a, b *Node) {
	mem.Connect(a, transport.Info{PeerID: a.PeerID, Role: protocol.Role{Public: a.Config.Public, Serve: a.Config.Serve}}, b, transport.Info{PeerID: b.PeerID, Role: protocol.Role{Public: b.Config.Public, Serve: b.Config.Serve}})
}
func names(resp Response) map[string]int {
	out := map[string]int{}
	for _, h := range resp.Hits {
		out[h.Title] = h.ViaHops
	}
	return out
}
func TestTriangleDedupAndPushDown(t *testing.T) {
	a, _ := makeNode(t, "A", false, true, 0)
	p, pi := makeNode(t, "P", true, true, 0)
	q, qi := makeNode(t, "Q", true, true, 0)
	r, ri := makeNode(t, "R", true, true, 0)
	b, bi := makeNode(t, "B", false, true, 0)
	connect(a, p)
	connect(a, q)
	connect(p, q)
	connect(q, r)
	connect(r, p)
	connect(p, b)
	resp, e := a.Search(context.Background(), "search", Options{Hops: 2})
	if e != nil {
		t.Fatal(e)
	}
	if len(resp.Hits) != 5 || !resp.Complete || resp.Stats.Duplicates == 0 {
		t.Fatalf("結果: %+v", resp)
	}
	for _, idx := range []*fakeIndex{pi, qi, ri, bi} {
		if idx.calls.Load() != 1 {
			t.Fatalf("%s: calls=%d", idx.peer, idx.calls.Load())
		}
	}
	// Rへは、Pから直接届く道（1）とQを経由する道（2）があり、先に届いた方を使う。
	if hops := names(resp)["R"]; hops < 1 || hops > 2 {
		t.Fatalf("転送ホップ: %+v", resp.Hits)
	}
}
func TestTriangleForwardsOnce(t *testing.T) {
	a, _ := makeNode(t, "A", false, true, 0)
	p, _ := makeNode(t, "P", true, true, 0)
	q, _ := makeNode(t, "Q", true, true, 0)
	r, _ := makeNode(t, "R", true, true, 0)
	connect(a, p)
	connect(a, q)
	connect(p, q)
	connect(q, r)
	connect(r, p)
	// 転送を1回に限ると、どの道が先でもRは必ず1ホップになる。
	resp, e := a.Search(context.Background(), "search", Options{Hops: 1})
	if e != nil || len(resp.Hits) != 4 || names(resp)["R"] != 1 {
		t.Fatalf("転送ホップ: %+v %v", resp, e)
	}
}
func TestHopsZero(t *testing.T) {
	a, _ := makeNode(t, "A", false, true, 0)
	p, _ := makeNode(t, "P", true, true, 0)
	q, qi := makeNode(t, "Q", true, true, 0)
	b, _ := makeNode(t, "B", false, true, 0)
	connect(a, p)
	connect(p, q)
	connect(p, b)
	resp, e := a.Search(context.Background(), "search", Options{Hops: 0})
	if e != nil || len(resp.Hits) != 3 || qi.calls.Load() != 0 {
		t.Fatalf("ホップ0: %+v %v", resp, e)
	}
}
func TestServeFalseCanSearchOwnIndex(t *testing.T) {
	a, _ := makeNode(t, "A", false, true, 0)
	p, _ := makeNode(t, "P", true, false, 0)
	c, ci := makeNode(t, "C", false, false, 0)
	connect(a, p)
	connect(c, p)
	resp, e := a.Search(context.Background(), "search", Options{Hops: 2})
	if e != nil || len(resp.Hits) != 1 || ci.calls.Load() != 0 {
		t.Fatalf("serve=false除外: %+v %v", resp, e)
	}
	resp, e = c.Search(context.Background(), "search", Options{Hops: 2})
	if e != nil || len(resp.Hits) != 2 || ci.calls.Load() != 1 {
		t.Fatalf("private索引での検索送信: %+v %v", resp, e)
	}
}
func TestDeadlineReturnsPartial(t *testing.T) {
	a, _ := makeNode(t, "A", false, true, 0)
	p, _ := makeNode(t, "P", true, true, 0)
	b, _ := makeNode(t, "B", false, true, 10*time.Second)
	connect(a, p)
	connect(p, b)
	start := time.Now()
	resp, e := a.Search(context.Background(), "search", Options{Hops: 2, Timeout: 100 * time.Millisecond})
	if e != nil || !resp.Partial || resp.Complete || len(resp.Hits) != 2 || resp.Stats.Sent == 0 || resp.Stats.TimedOut == 0 || time.Since(start) > time.Second {
		t.Fatalf("期限: %+v %v", resp, e)
	}
}
func TestRejectAndCacheCapacity(t *testing.T) {
	a, _ := makeNode(t, "A", false, true, 0)
	a.Config.Limits.CacheCapacity = 1
	if _, e := a.Search(context.Background(), "search", Options{Hops: 2}); e != nil {
		t.Fatal(e)
	}
	if _, e := a.Search(context.Background(), "search", Options{Hops: 2}); e == nil {
		t.Fatal("キャッシュ容量を超過")
	}
	if _, e := a.Search(context.Background(), "", Options{}); e == nil {
		t.Fatal("空検索語を受理")
	}
}
func TestConcurrentOrigins(t *testing.T) {
	p, _ := makeNode(t, "P", true, true, 0)
	q, _ := makeNode(t, "Q", true, true, 0)
	q.Config.Limits.PeerConcurrent = 10 // この試験は同時検索の整合性。既定4枠は別の試験で検証する。
	connect(p, q)
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		go func() {
			r, e := p.Search(context.Background(), "search", Options{Hops: 2})
			if e == nil && len(r.Hits) != 2 {
				e = fmt.Errorf("hits=%d", len(r.Hits))
			}
			errs <- e
		}()
	}
	for i := 0; i < 10; i++ {
		if e := <-errs; e != nil {
			t.Fatal(e)
		}
	}
}
