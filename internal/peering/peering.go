// Package peeringは、自分からつなぐ接続先を、再起動せずに入れ替える（ADR-0021）。
package peering

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
)

// Dialerは、ctxが終わるまで1つの接続先につなぎ続ける。
type Dialer interface {
	DialPeer(context.Context, config.Peer, transport.Handler, func(transport.DialStatus)) error
	SetServe(bool)
}

// Linkは接続先1つの状態。
type Link struct {
	Peer   config.Peer
	Status transport.DialStatus
	Since  time.Time
	// Updatingは、提供の切り替えを相手に伝えるための、つなぎ直しが残っていること。
	Updating bool
}

type link struct {
	peer   config.Peer
	role   int
	cancel context.CancelFunc
	done   chan struct{}
	status transport.DialStatus
	since  time.Time
	tried  bool // 最初の試みの結果が出た
}

// Managerは接続先の一覧を保ち、変わった分だけつなぐか切る。
type Manager struct {
	dialer  Dialer
	handler transport.Handler
	swap    time.Duration
	wake    chan struct{}

	mu       sync.Mutex
	want     []config.Peer
	links    []*link
	retired  map[string]*link // URLごとの、切っている途中の接続
	role     int              // 提供を切り替えるたびに増やす
	deadline time.Time        // 古い接続を残して、新しい接続を待つ期限
	rolled   time.Time        // 直前のつなぎ直しを待つ期限
}

func New(d Dialer, h transport.Handler) *Manager {
	return &Manager{dialer: d, handler: h, swap: config.PeerSwapTimeout, wake: make(chan struct{}, 1), retired: map[string]*link{}}
}

func (m *Manager) notify() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// Setは接続先の一覧を入れ替える。変わらない接続先には触れない。すぐに戻り、反映はRunが行う。
func (m *Manager) Set(peers []config.Peer) {
	m.mu.Lock()
	m.want = append([]config.Peer(nil), peers...)
	m.deadline = time.Now().Add(m.swap)
	m.mu.Unlock()
	m.notify()
}

// SetServeは、相手に示す役割を変え、接続先へ1つずつつなぎ直して伝える。
func (m *Manager) SetServe(serve bool) {
	m.dialer.SetServe(serve)
	m.mu.Lock()
	m.role++
	m.mu.Unlock()
	m.notify()
}

// Linksは接続先の状態を、一覧の順に返す。
func (m *Manager) Links() []Link {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Link, 0, len(m.want))
	for _, p := range m.want {
		l := Link{Peer: p, Status: transport.DialStatus{State: transport.DialConnecting}}
		if x := m.find(p); x != nil {
			l.Status, l.Since, l.Updating = x.status, x.since, x.role != m.role
		}
		out = append(out, l)
	}
	return out
}

func (m *Manager) find(p config.Peer) *link {
	for _, l := range m.links {
		if l.peer == p {
			return l
		}
	}
	return nil
}

// Runはctxが終わるまで、一覧に合わせて接続を動かす。全部の接続を切り終えてから戻る。
func (m *Manager) Run(ctx context.Context) {
	for ctx.Err() == nil {
		var timer <-chan time.Time
		if wait := m.step(ctx); wait > 0 {
			timer = time.After(wait)
		}
		select {
		case <-ctx.Done():
		case <-m.wake:
		case <-timer:
		}
	}
	m.mu.Lock()
	all := append([]*link(nil), m.links...)
	for _, l := range m.retired {
		all = append(all, l)
	}
	m.mu.Unlock()
	for _, l := range all {
		l.cancel()
		<-l.done
	}
}

// stepは、今できる分だけ進める。時間がたつのを待つ必要があれば、その長さを返す。
func (m *Manager) step(ctx context.Context) time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	wanted := map[*link]bool{}
	connected, pending := false, false
	for _, p := range m.want {
		l := m.find(p)
		if l == nil {
			l = m.start(ctx, p)
		}
		wanted[l] = true
		connected = connected || l.status.State == transport.DialConnected
		pending = pending || !l.tried
	}
	// 全部を入れ替えるときは、新しい接続を待ってから古い接続を切る。
	if !connected && pending && now.Before(m.deadline) && len(wanted) < len(m.links) {
		return m.deadline.Sub(now)
	}
	for _, l := range append([]*link(nil), m.links...) {
		if !wanted[l] {
			m.stop(l)
		}
	}
	// 提供の切り替えは1つずつ伝え、検索できない時間を作らない。
	for _, l := range m.links {
		if l.role == m.role && !l.tried && now.Before(m.rolled) {
			return m.rolled.Sub(now)
		}
	}
	for _, l := range m.links {
		if l.role != m.role {
			m.stop(l)
			m.start(ctx, l.peer)
			m.rolled = now.Add(m.swap)
			return m.swap
		}
	}
	return 0
}

func (m *Manager) start(ctx context.Context, p config.Peer) *link {
	ctx, cancel := context.WithCancel(ctx)
	l := &link{peer: p, role: m.role, cancel: cancel, done: make(chan struct{}), status: transport.DialStatus{State: transport.DialConnecting}, since: time.Now()}
	old := m.retired[p.URL]
	m.links = append(m.links, l)
	go func() {
		defer close(l.done)
		defer cancel()
		if old != nil {
			<-old.done // 同じ相手への接続を重ねない
		}
		e := m.dialer.DialPeer(ctx, p, m.handler, func(s transport.DialStatus) { m.report(l, s) })
		if ctx.Err() == nil {
			if e != nil {
				slog.Error("接続先停止", "url", p.URL, "peer_id", p.PeerID, "error", e, "query_id", "", "hops_remaining", 0)
			}
			m.report(l, transport.DialStatus{State: transport.DialStopped, Reason: transport.DialInvalid})
		}
	}()
	return l
}

func (m *Manager) stop(l *link) {
	l.cancel()
	for i, x := range m.links {
		if x == l {
			m.links = append(m.links[:i:i], m.links[i+1:]...)
			break
		}
	}
	m.retired[l.peer.URL] = l
	go func() {
		<-l.done
		m.mu.Lock()
		if m.retired[l.peer.URL] == l {
			delete(m.retired, l.peer.URL)
		}
		m.mu.Unlock()
	}()
}

func (m *Manager) report(l *link, s transport.DialStatus) {
	m.mu.Lock()
	if s.State != l.status.State {
		l.since = time.Now()
	}
	l.status, l.tried = s, true
	m.mu.Unlock()
	m.notify()
}
