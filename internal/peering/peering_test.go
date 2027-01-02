package peering

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
)

// fakeは、URLにdownが付く相手にはつながらない接続を作り、順番を記録する。
type fake struct {
	mu     sync.Mutex
	serve  bool
	open   map[string]int
	events []string
	gate   chan struct{} // あれば、URLにslowが付く相手の接続を待たせる
}

func (f *fake) SetServe(v bool) { f.mu.Lock(); f.serve = v; f.mu.Unlock() }
func (f *fake) DialPeer(ctx context.Context, p config.Peer, _ transport.Handler, report func(transport.DialStatus)) error {
	if strings.Contains(p.URL, "down") {
		report(transport.DialStatus{State: transport.DialRetrying, Reason: transport.DialUnreachable})
		<-ctx.Done()
		return ctx.Err()
	}
	if strings.Contains(p.URL, "slow") {
		select {
		case <-f.gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.mu.Lock()
	f.open[p.URL]++
	if f.open[p.URL] > 1 {
		f.events = append(f.events, "重複 "+p.URL)
	}
	f.events = append(f.events, fmt.Sprintf("+%s serve=%v", p.URL, f.serve))
	f.mu.Unlock()
	report(transport.DialStatus{State: transport.DialConnected})
	<-ctx.Done()
	f.mu.Lock()
	f.open[p.URL]--
	f.events = append(f.events, "-"+p.URL)
	f.mu.Unlock()
	return ctx.Err()
}
func (f *fake) log() []string { f.mu.Lock(); defer f.mu.Unlock(); return slices.Clone(f.events) }

func peers(urls ...string) []config.Peer {
	out := []config.Peer{}
	for _, u := range urls {
		out = append(out, config.Peer{URL: u})
	}
	return out
}
func start(t *testing.T) (*Manager, *fake) {
	f := &fake{open: map[string]int{}, gate: make(chan struct{})}
	m := New(f, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); m.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return m, f
}
func eventually(t *testing.T, f *fake, want ...string) {
	t.Helper()
	for range 400 {
		if got := f.log(); slices.Equal(got, want) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("順番が違う\n得た: %v\n期待: %v", f.log(), want)
}

func TestChangesOnlyWhatDiffers(t *testing.T) {
	m, f := start(t)
	m.Set(peers("a"))
	eventually(t, f, "+a serve=false")
	m.Set(peers("a", "b"))
	eventually(t, f, "+a serve=false", "+b serve=false")
	m.Set(peers("b"))
	eventually(t, f, "+a serve=false", "+b serve=false", "-a")
	m.Set(nil)
	eventually(t, f, "+a serve=false", "+b serve=false", "-a", "-b")
}

func TestReplacingAllConnectsFirst(t *testing.T) {
	m, f := start(t)
	m.Set(peers("a"))
	eventually(t, f, "+a serve=false")
	m.Set(peers("slow"))
	time.Sleep(50 * time.Millisecond)
	eventually(t, f, "+a serve=false")
	close(f.gate)
	eventually(t, f, "+a serve=false", "+slow serve=false", "-a")
}

// 新しい接続先がつながらないと分かれば、外した相手とすぐに切る。
func TestReplacingWithDeadPeerDropsOld(t *testing.T) {
	m, f := start(t)
	m.Set(peers("a"))
	eventually(t, f, "+a serve=false")
	m.Set(peers("down"))
	eventually(t, f, "+a serve=false", "-a")
	if l := m.Links(); len(l) != 1 || l[0].Status.Reason != transport.DialUnreachable {
		t.Fatalf("%+v", l)
	}
}

func TestReplacingWaitIsBounded(t *testing.T) {
	m, f := start(t)
	m.swap = 50 * time.Millisecond
	m.Set(peers("a"))
	eventually(t, f, "+a serve=false")
	m.Set(peers("slow"))
	eventually(t, f, "+a serve=false", "-a")
}

func TestServeIsAnnouncedOneByOne(t *testing.T) {
	m, f := start(t)
	m.Set(peers("a"))
	eventually(t, f, "+a serve=false")
	m.Set(peers("a", "b", "down"))
	eventually(t, f, "+a serve=false", "+b serve=false")
	m.SetServe(true)
	eventually(t, f, "+a serve=false", "+b serve=false", "-a", "+a serve=true", "-b", "+b serve=true")
	for _, l := range m.Links() {
		for range 200 {
			if !l.Updating {
				break
			}
			time.Sleep(5 * time.Millisecond)
			l = m.Links()[2]
		}
		if l.Updating {
			t.Fatalf("つなぎ直しが残る: %+v", l)
		}
	}
}

func TestRapidChangesNeverOverlap(t *testing.T) {
	m, f := start(t)
	for i := range 200 {
		m.Set(peers([]string{"a", "b", "c"}[:i%4]...))
		if i%7 == 0 {
			m.SetServe(i%2 == 0)
		}
	}
	m.Set(peers("a"))
	for range 400 {
		f.mu.Lock()
		ok := f.open["a"] == 1 && f.open["b"] == 0 && f.open["c"] == 0
		f.mu.Unlock()
		if ok {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	for _, e := range f.log() {
		if strings.HasPrefix(e, "重複") {
			t.Fatal(e)
		}
	}
}
