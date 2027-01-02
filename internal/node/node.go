package node

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/chinng-inta/flooding-web-search/internal/admission"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/exclusion"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/merge"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/oklog/ulid/v2"
	"github.com/prometheus/client_golang/prometheus"
	"log/slog"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type Node struct {
	Config             config.Config
	PeerID             string
	id                 *identity.Identity
	Index              index.Index
	Metrics            *Metrics
	mu                 sync.Mutex
	conns              map[string]transport.Conn
	jobs               map[string]*job
	seen               map[string]time.Time
	expiries           expiryHeap
	rates              map[string]*bucket
	outRates           map[string]*bucket
	peerJobs           map[string]int
	nextRateSweep      time.Time
	nextRejectLog      time.Time
	slots, remoteSlots chan struct{}
	// 自索引の検索の枠。上限はslotsとremoteSlotsにそろえる。
	indexSlots, remoteIndexSlots chan struct{}
	ctx                          context.Context
	cancel                       context.CancelFunc
	wg                           sync.WaitGroup
	replySlots                   chan struct{}
	// Admissionは運用者が明示した鍵の判定に使う。起動前にだけ差し替えられる。
	Admission       *admission.List
	standings       map[string]*standing
	standingsDirty  bool
	addressRates    map[string]*bucket
	fallbackAddress *bucket
	// drainingは新しい検索を断っている状態。drainedは残りの処理がなくなると閉じる。
	draining bool
	drained  chan struct{}
	// writesは実行中と順番待ちの索引の変更。writeSlotで1件ずつ行う。
	writes    int
	writeSlot chan struct{}
	// sinceは接続ごとの確立時刻。connsと同時に増減させる。
	since map[string]time.Time
	// 除外リスト。設定しなければnilで、何も外さない。
	exclusion *exclusion.List
	excluded  *prometheus.CounterVec
	// Guardは、自分の検索語を送る前に調べる（ADR-0020）。起動前にだけ設定する。nilなら何もしない。
	Guard QueryGuard
	// serveは、設定ファイルの値を画面から変えたときの値。
	serve atomic.Pointer[bool]
}

// Servingは、自分の索引を他のピアの検索に使わせているかを返す。
func (n *Node) Serving() bool {
	if v := n.serve.Load(); v != nil {
		return *v
	}
	return n.Config.Serve
}

// SetServeは、再起動せずに提供を始めるか止める。相手に示す役割は、つなぎ直すまで変わらない。
func (n *Node) SetServe(serve bool) { n.serve.Store(&serve) }

// QueryGuardは、検索語を送る前に、止めるか置き換える。
type QueryGuard interface {
	Protect(text string, fixed ...string) (sent string, replaced bool, err error)
}
type bucket struct {
	violations int
	nextWarn   time.Time
	tokens     float64
	last       time.Time
}
type event struct {
	connID   string
	message  protocol.Message
	local    bool
	err      error
	rejected bool
	received time.Time // doneまたはdupが届いた時刻
}
type child struct {
	conn transport.Conn
	hops int
}
type job struct {
	statsMu                                 sync.Mutex
	stats                                   protocol.Stats
	q                                       protocol.Message
	ctx                                     context.Context
	cancel                                  context.CancelCauseFunc
	cleanup                                 context.CancelFunc
	wake                                    chan struct{}
	paths                                   map[string]*pathState
	pathOrder                               []string
	pathCursor                              int
	parent                                  transport.Conn
	output                                  chan event
	origin, localOnly                       bool
	finished                                chan struct{}
	finishOnce                              sync.Once
	replyDeadline                           time.Time
	mu                                      sync.Mutex
	expected                                map[string]transport.Info
	ranks                                   map[string]map[int]bool
	manifests                               map[string]*protocol.VerifiedManifest
	resultMessages, resultBytes, resultHits int
}
type Options struct {
	TopK, Hops int
	Timeout    time.Duration
	Filters    index.Filters
	// LocalOnlyは、つながっている相手がいても、自分の索引だけを調べる。
	LocalOnly bool
}
type Response struct {
	QueryID string `json:"query_id"`
	// SentQueryは、守る語を置き換えたときに、実際に送った検索語。
	SentQuery string      `json:"sent_query,omitempty"`
	Hits      []merge.Hit `json:"hits"`
	Partial   bool        `json:"partial"`
	Complete  bool        `json:"complete"`
	Coverage  string      `json:"coverage"`
	// MissingHitsは、出所ピアの署名した目録にあるのに届かなかった結果の件数。
	MissingHits int            `json:"missing_hits"`
	ElapsedMS   int64          `json:"elapsed_ms"`
	Stats       protocol.Stats `json:"stats"`
}

func New(ctx context.Context, c config.Config, id *identity.Identity, idx index.Index) *Node {
	ctx, cancel := context.WithCancel(ctx)
	return &Node{Admission: admission.Configured(c), standings: map[string]*standing{}, addressRates: map[string]*bucket{}, drained: make(chan struct{}), writeSlot: make(chan struct{}, 1), since: map[string]time.Time{}, Config: c, id: id, PeerID: id.PeerID(), Index: idx, Metrics: NewMetrics(), conns: map[string]transport.Conn{}, jobs: map[string]*job{}, seen: map[string]time.Time{}, rates: map[string]*bucket{}, outRates: map[string]*bucket{}, peerJobs: map[string]int{}, slots: make(chan struct{}, c.Limits.Concurrent), remoteSlots: make(chan struct{}, max(1, c.Limits.Concurrent-c.Limits.ReservedLocal)), indexSlots: make(chan struct{}, c.Limits.Concurrent), remoteIndexSlots: make(chan struct{}, max(1, c.Limits.Concurrent-c.Limits.ReservedLocal)), replySlots: make(chan struct{}, config.ControlQueue), ctx: ctx, cancel: cancel}
}
func (n *Node) OnConnect(c transport.Conn) {
	n.mu.Lock()
	n.conns[c.ID()] = c
	n.since[c.ID()] = time.Now()
	if n.tracked(c.Info()) {
		n.standingFor(c.Info().PeerID, time.Now())
	}
	n.mu.Unlock()
	slog.Info("ピア接続", "peer_id", c.Info().PeerID, "query_id", "", "hops_remaining", 0)
}
func (n *Node) OnDisconnect(c transport.Conn, err error) {
	slog.Info("ピア切断", "peer_id", c.Info().PeerID, "query_id", "", "hops_remaining", 0, "error", err)
	n.mu.Lock()
	delete(n.conns, c.ID())
	delete(n.since, c.ID())
	jobs := make([]*job, 0, len(n.jobs))
	for _, j := range n.jobs {
		jobs = append(jobs, j)
	}
	n.mu.Unlock()
	for _, j := range jobs {
		if j.parent != nil && j.parent.ID() == c.ID() {
			j.cancel(errParentDisconnected)
		}
		if j.hasChild(c.ID()) {
			n.deliver(j, event{connID: c.ID(), err: fmt.Errorf("接続切断: %v", err)})
		}
	}
}
func (n *Node) Connections() int { n.mu.Lock(); defer n.mu.Unlock(); return len(n.conns) }
func (n *Node) OnMessage(c transport.Conn, m protocol.Message) {
	if m.Type == "query" {
		n.Metrics.Received.Inc()
		n.accept(c, m)
		return
	}
	n.mu.Lock()
	j := n.jobs[m.QueryID]
	n.mu.Unlock()
	if j == nil {
		n.frameDrop(c, m, "unknown_query")
		return
	}
	if !j.hasChild(c.ID()) {
		n.frameDrop(c, m, "wrong_connection")
		return
	}
	e := event{connID: c.ID(), message: m}
	if m.Type == "result" {
		var err error
		e.message, e.rejected, err = n.filterResult(j, c, m)
		if err != nil {
			reason := "invalid_result"
			if errors.Is(err, errInvalidSignature) {
				reason = "invalid_signature"
			} else if errors.Is(err, errResultBudget) {
				reason = "result_budget"
			} else if errors.Is(err, context.Canceled) {
				reason = "path_closed"
			}
			n.frameDrop(c, m, reason)
			// 中継ピアの予算超過は配下の件数にもよるため、中継ピアの不正には数えない。
			if reason != "path_closed" && !(reason == "result_budget" && c.Info().Role.Public) {
				n.recordOutcome(c.Info(), false, time.Now())
			}
		} else if e.rejected {
			n.frameDrop(c, m, "result_filtered")
		}
		if errors.Is(err, errResultBudget) || errors.Is(err, errSignatureStrikes) {
			n.deliver(j, event{connID: c.ID(), err: err, rejected: true})
			return
		}
		if errors.Is(err, errInvalidSignature) {
			// 上限までは、その結果だけを捨てて経路を続ける。
			e.message.Hits, e.message.Manifest = nil, nil
			e.rejected, err = true, nil
		}
		if err != nil {
			e.err = err
		}
	}
	n.deliver(j, e)
}

func (n *Node) frameDrop(c transport.Conn, m protocol.Message, reason string) {
	transport.Observe(n, transport.FrameEvent{Direction: "receive", Stage: "dropped", Type: m.Type, QueryID: m.QueryID, PeerID: c.Info().PeerID, HopsRemaining: m.HopsRemaining, Deadline: m.Deadline, Reason: reason, Bytes: m.WireBytes})
}

// 通信読み取りループをクエリのキュー待ちで停止させない。
func (n *Node) deliver(j *job, e event) {
	j.mu.Lock()
	defer j.mu.Unlock()
	drop := func(reason string) {
		if !e.local && e.message.Type != "" {
			transport.Observe(n, transport.FrameEvent{Direction: "receive", Stage: "dropped", Type: e.message.Type, QueryID: j.q.QueryID, PeerID: j.expected[e.connID].PeerID, Reason: reason, Bytes: e.message.WireBytes})
		}
	}
	if j.ctx.Err() != nil {
		drop("job_closed")
		return
	}
	j.initPaths()
	id := e.connID
	if e.local {
		id = ""
	}
	path := j.paths[id]
	if path == nil {
		path = &pathState{}
		j.paths[id] = path
		j.pathOrder = append(j.pathOrder, id)
	}
	if path.fault != nil || path.finished || path.terminal != nil {
		drop("path_closed")
		return
	}
	if e.err != nil {
		copy := e
		path.fault = &copy

	} else if e.message.Type == "done" || e.message.Type == "dup" || e.local && e.message.Type == "" {
		if e.message.WireBytes > config.ControlQueueBytes {
			drop("message_too_large")
			copy := event{connID: e.connID, local: e.local, err: transport.ErrMessageTooLarge}
			path.fault = &copy
		} else {
			copy := e
			copy.received = time.Now()
			path.terminal = &copy
		}
	} else if len(path.events) >= min(config.ChildEventQueue, max(1, path.maxMessages)) && path.maxMessages > 0 || len(path.events) >= config.ChildEventQueue {
		drop("path_backpressure")
		failure := event{connID: e.connID, local: e.local, err: errBackpressure}
		path.fault = &failure
	} else {
		path.events = append(path.events, e)
	}
	select {
	case j.wake <- struct{}{}:
	default:
	}
}

func (n *Node) reply(c transport.Conn, m protocol.Message) {
	// The reader must keep draining the shared socket while a write is blocked.
	n.mu.Lock()
	if n.ctx.Err() != nil {
		n.mu.Unlock()
		transport.Observe(n, transport.FrameEvent{Direction: "send", Stage: "failed", Type: m.Type, QueryID: m.QueryID, PeerID: c.Info().PeerID, Reason: "node_stopped", Err: n.ctx.Err()})
		return
	}
	select {
	case n.replySlots <- struct{}{}:
		n.wg.Add(1)
		n.mu.Unlock()
	default:
		n.mu.Unlock()
		n.Metrics.Failures.Inc()
		transport.Observe(n, transport.FrameEvent{Direction: "send", Stage: "rejected", Type: m.Type, QueryID: m.QueryID, PeerID: c.Info().PeerID, Reason: "reply_backpressure", Err: transport.ErrQueueFull})
		if closer, ok := c.(transport.PolicyCloser); ok {
			_ = closer.ClosePolicy("reply_backpressure")
		} else {
			_ = c.Close()
		}
		return
	}
	go func() {
		defer n.wg.Done()
		defer func() { <-n.replySlots }()
		ctx, cancel := context.WithTimeout(n.ctx, n.Config.Limits.WriteTimeout)
		defer cancel()
		if err := c.Send(ctx, m); err != nil {
			n.Metrics.Failures.Inc()
			slog.Warn("検索制御応答失敗", "query_id", m.QueryID, "peer_id", c.Info().PeerID, "hops_remaining", 0, "message_type", m.Type, "reason", transport.FailureReason(err), "error", err)
		}
	}()
}
func (n *Node) accept(c transport.Conn, q protocol.Message) {
	l := n.Config.Limits
	now := time.Now()
	reject := func(reason string) {
		if n.allowRejectLog(c.Info().PeerID, now) {
			slog.Warn("検索要求拒否", "peer_id", c.Info().PeerID, "query_id", q.QueryID, "hops_remaining", q.HopsRemaining, "reason", reason)
		}
		n.Metrics.Rejected.Inc()
		n.Metrics.QueryRejections.WithLabelValues(reason).Inc()
		n.reply(c, protocol.Message{Type: "done", QueryID: q.QueryID, From: n.PeerID, Stats: protocol.Stats{Rejected: 1, Received: 1}})
	}
	// 停止と期限切れはレート違反にしない。フレーム単位の制限はtransportで継続する。
	if n.stopping() {
		reject("node_stopped")
		return
	}
	if !q.Deadline.IsZero() && !q.Deadline.After(now) {
		if err := q.ValidateQuery(); err != nil {
			reject("invalid_query")
			return
		}
		n.Metrics.Timeouts.Inc()
		n.frameDrop(c, q, "deadline_expired")
		n.reply(c, protocol.Message{Type: "done", QueryID: q.QueryID, From: n.PeerID, Stats: protocol.Stats{TimedOut: 1, Received: 1}})
		return
	}
	n.mu.Lock()
	n.cleanup(now)
	if n.stoppingLocked() {
		n.mu.Unlock()
		reject("node_stopped")
		return
	}
	allowed := n.consumeRate(c.Info().PeerID, now)
	reason, repeated := "rate_capacity", false
	if !allowed {
		if b := n.rates[c.Info().PeerID]; b != nil {
			reason = "rate_limit"
			b.violations++
			repeated = b.violations >= config.RateViolationLimit
		}
	} else if !n.consumeAddressRate(c.Info(), now) {
		// 同じアドレスの別の利用者の分もあるため、鍵の違反には数えない。
		allowed, reason = false, "address_rate_limit"
	}
	n.mu.Unlock()
	if !allowed {
		if repeated {
			n.Metrics.Rejected.Inc()
			n.Metrics.QueryRejections.WithLabelValues("rate_limit").Inc()
			slog.Warn("反復レート違反で切断", "peer_id", c.Info().PeerID, "query_id", q.QueryID, "hops_remaining", q.HopsRemaining, "reason", "rate_limit")
			if closer, ok := c.(transport.PolicyCloser); ok {
				_ = closer.ClosePolicy("rate_limit")
			} else {
				_ = c.Close()
			}
		} else {
			reject(reason)
		}
		return
	}
	if e := q.ValidateQuery(); e != nil {
		reject("invalid_query")
		return
	}
	if !q.Deadline.After(now) {
		n.Metrics.Timeouts.Inc()
		n.frameDrop(c, q, "deadline_expired")
		n.reply(c, protocol.Message{Type: "done", QueryID: q.QueryID, From: n.PeerID, Stats: protocol.Stats{TimedOut: 1, Received: 1}})
		return
	}
	if q.Deadline.Sub(now) < l.MinRemaining {
		reject("deadline_too_short")
		return
	}
	if maxDeadline := now.Add(l.Timeout); q.Deadline.After(maxDeadline) {
		q.Deadline = maxDeadline
	}
	n.mu.Lock()
	n.cleanup(now)
	if n.stoppingLocked() {
		n.mu.Unlock()
		reject("node_stopped")
		return
	}
	if _, ok := n.seen[q.QueryID]; ok {
		n.mu.Unlock()
		n.Metrics.Duplicates.Inc()
		n.reply(c, protocol.Message{Type: "dup", QueryID: q.QueryID})
		return
	}
	if n.peerJobs[c.Info().PeerID] >= l.PeerConcurrent {
		n.mu.Unlock()
		reject("peer_concurrency")
		return
	}
	if len(n.seen) >= l.CacheCapacity {
		n.mu.Unlock()
		reject("cache_capacity")
		return
	}
	select {
	case n.remoteSlots <- struct{}{}:
	default:
		n.mu.Unlock()
		reject("remote_slots")
		return
	}
	select {
	case n.slots <- struct{}{}:
	default:
		<-n.remoteSlots
		n.mu.Unlock()
		reject("concurrency_limit")
		return
	}
	cacheDeadline := q.Deadline
	// 上流に集計済みdoneを返すため、受信経路だけ少し早く締め切る。
	q.Deadline = q.Deadline.Add(-min(config.EarlyFinishMax, time.Until(q.Deadline)/config.EarlyFinishFraction))
	deadlineCtx, cleanup := context.WithDeadline(n.ctx, q.Deadline)
	ctx, cancel := context.WithCancelCause(deadlineCtx)
	j := &job{q: q, ctx: ctx, cancel: cancel, cleanup: cleanup, parent: c, finished: make(chan struct{}), replyDeadline: cacheDeadline}
	n.jobs[q.QueryID] = j
	n.peerJobs[c.Info().PeerID]++
	n.remember(q.QueryID, cacheDeadline.Add(l.CacheGrace))
	n.wg.Add(1)
	n.mu.Unlock()
	go n.run(j)
}
func (n *Node) targets(j *job) map[string]child {
	if j.localOnly {
		return map[string]child{}
	}
	n.mu.Lock()
	cs := make([]transport.Conn, 0, len(n.conns))
	for _, c := range n.conns {
		cs = append(cs, c)
	}
	n.mu.Unlock()
	sort.Slice(cs, func(i, k int) bool {
		a := sha256.Sum256([]byte(j.q.QueryID + "\x00" + cs[i].Info().PeerID))
		b := sha256.Sum256([]byte(j.q.QueryID + "\x00" + cs[k].Info().PeerID))
		if cmp := bytes.Compare(a[:], b[:]); cmp != 0 {
			return cmp < 0
		}
		return cs[i].ID() < cs[k].ID()
	})
	out := map[string]child{}
	peers := map[string]bool{}
	forward := 0
	var candidates []transport.Conn
	for _, c := range cs {
		info := c.Info()
		if peers[info.PeerID] || (j.parent != nil && info.PeerID == j.parent.Info().PeerID) {
			continue
		}
		peers[info.PeerID] = true
		if j.origin && !n.Config.Public {
			if info.Role.Public {
				out[c.ID()] = child{c, 0}
			}
			continue
		}
		if !n.Config.Public {
			continue
		}
		if info.Role.Public {
			if j.q.HopsRemaining > 0 && forward < n.Config.Limits.Forward {
				out[c.ID()] = child{c, 1}
				forward++
			}
		} else if info.Role.Serve {
			candidates = append(candidates, c)
		}
	}
	if len(candidates) > 0 {
		for _, c := range n.pushTargets(candidates, time.Now()) {
			out[c.ID()] = child{c, 0}
		}
	}
	return out
}
func (n *Node) local(j *job) {
	if n.Index == nil || (!j.origin && !n.Serving()) {
		n.deliver(j, event{local: true})
		return
	}
	release, e := n.acquireIndex(j)
	if e != nil {
		n.deliver(j, event{local: true, err: e})
		return
	}
	defer release()
	hits, e := n.Index.Search(j.ctx, index.Query{Text: j.q.Q, TopK: j.q.TopK, Filters: j.q.Filters})
	if e != nil {
		n.deliver(j, event{local: true, err: e})
		return
	}
	// 調べている間に提供を止めた場合も、結果を返さない。
	if len(hits) == 0 || !j.origin && !n.Serving() {
		n.deliver(j, event{local: true})
		return
	}
	signed := protocol.HitsFromIndex(hits[:min(len(hits), j.q.TopK)])
	manifest, e := protocol.SignHits(n.id, j.q, signed)
	if e != nil {
		n.deliver(j, event{local: true, err: e})
		return
	}
	var chunk []protocol.Hit
	send := func() bool {
		if len(chunk) == 0 {
			return true
		}
		m := protocol.Message{Type: "result", QueryID: j.q.QueryID, From: n.PeerID, Hits: chunk, Manifest: manifest}
		filtered, rejected, e := n.filterResult(j, nil, m)
		if e != nil {
			n.deliver(j, event{local: true, err: e, rejected: rejected || errors.Is(e, errResultBudget)})
			return false
		}
		n.deliver(j, event{local: true, message: filtered, rejected: rejected})
		chunk = nil
		return true
	}
	// 1件足すたびに全体をJSONにし直さず、結果ごとの長さを足して1通の長さを求める。
	limit := n.Config.Limits.ResultBytes - config.ResultRelayHeadroom
	overhead, size := 0, 0
	for _, h := range signed {
		raw, e := json.Marshal(h)
		if e == nil && overhead == 0 {
			var one []byte
			one, e = json.Marshal(protocol.Message{Type: "result", QueryID: j.q.QueryID, From: n.PeerID, Hits: []protocol.Hit{h}, Manifest: manifest})
			overhead = len(one) - len(raw)
		}
		if e != nil {
			n.deliver(j, event{local: true, err: e})
			return
		}
		if len(chunk) > 0 && (len(chunk) >= n.Config.Limits.ResultHits || size+1+len(raw) > limit) {
			if !send() {
				return
			}
		}
		if len(chunk) == 0 {
			size = overhead + len(raw)
		} else {
			size += 1 + len(raw) // 区切りのカンマ
		}
		if size > limit {
			n.deliver(j, event{local: true, err: transport.ErrMessageTooLarge})
			return
		}
		chunk = append(chunk, h)
	}
	if send() {
		n.deliver(j, event{local: true})
	}
}

// acquireIndexは自索引の検索の枠を取る。検索の枠とは別にし、実際の処理が終わるまで返さない。
// 期限後も続く検索が新しい検索と重なって上限を超えることと、中継まで止めることの両方を防ぐ。
// 他のピアの検索は予約分を使えないので、自分の検索は待たされ続けない。
func (n *Node) acquireIndex(j *job) (release func(), err error) {
	slots := []chan struct{}{n.indexSlots}
	if !j.origin {
		slots = []chan struct{}{n.remoteIndexSlots, n.indexSlots}
	}
	release = func() {
		for _, s := range slots {
			<-s
		}
	}
	for i, s := range slots {
		select {
		case s <- struct{}{}:
		case <-j.ctx.Done():
			slots = slots[:i]
			release()
			return nil, j.ctx.Err()
		}
	}
	return release, nil
}
func (n *Node) emit(j *job, m protocol.Message) (err error) {
	defer func() {
		if err != nil {
			peer := n.PeerID
			if j.parent != nil {
				peer = j.parent.Info().PeerID
			}
			slog.Warn("検索応答送信失敗", "query_id", j.q.QueryID, "peer_id", peer, "hops_remaining", j.q.HopsRemaining, "message_type", m.Type, "reason", transport.FailureReason(err), "error", err)
		}
	}()
	if j.origin {
		if m.Type != "done" && len(j.output) >= config.EventQueue {
			return errBackpressure
		}
		select {
		case j.output <- event{message: m}:
			return nil
		default:
			return errBackpressure
		}
	}
	if m.Type == "done" {
		deadline := j.replyDeadline
		if deadline.IsZero() {
			deadline = j.q.Deadline
		}
		ctx, cancel := context.WithDeadline(n.ctx, deadline)
		defer cancel()
		return j.parent.Send(ctx, m)
	}
	return j.parent.Send(j.ctx, m)
}
func (j *job) snapshot(s protocol.Stats) { j.statsMu.Lock(); j.stats = s; j.statsMu.Unlock() }
func (j *job) statsSnapshot() protocol.Stats {
	j.statsMu.Lock()
	defer j.statsMu.Unlock()
	return j.stats
}
func (j *job) signalFinished() {
	if j.finished != nil {
		j.finishOnce.Do(func() { close(j.finished) })
	}
}
func (n *Node) run(j *job) {
	defer j.signalFinished()
	start := time.Now()
	stats := protocol.Stats{}
	if !j.origin {
		stats.Received = 1
	}
	ownSent := 0
	defer func() {
		if !j.origin {
			j.cancel(context.Canceled)
			j.cleanup()
		}
		n.mu.Lock()
		delete(n.jobs, j.q.QueryID)
		if !j.origin {
			peer := j.parent.Info().PeerID
			n.peerJobs[peer]--
			if n.peerJobs[peer] == 0 {
				delete(n.peerJobs, peer)
			}
		}
		n.settleLocked()
		n.mu.Unlock()
		<-n.slots
		if !j.origin {
			<-n.remoteSlots
		}
		n.Metrics.Observe(start, stats, ownSent)
		n.wg.Done()
	}()
	slog.Info("検索開始", "query_id", j.q.QueryID, "peer_id", n.PeerID, "hops_remaining", j.q.HopsRemaining)
	pending := n.targets(j)
	j.setChildren(pending)
	n.allocateBudgets(j, pending)
	type sendResult struct {
		id    string
		child child
		err   error
	}
	sendResults := make(chan sendResult, len(pending))
	sending := 0
	written := make(map[string]bool)
	failedPaths := make(map[string]bool)
	failPath := func(id string) {
		if !failedPaths[id] {
			failedPaths[id] = true
			stats.Failed++
			n.Metrics.Failures.Inc()
		}
	}

	for id, ch := range pending {
		n.mu.Lock()
		allowed := n.consumeOutbound(ch.conn.Info().PeerID, time.Now())
		n.mu.Unlock()
		if !allowed {
			n.Metrics.OutboundRejected.Inc()
			slog.Debug("検索転送を送信制限で省略", "peer_id", ch.conn.Info().PeerID, "query_id", j.q.QueryID, "hops_remaining", j.q.HopsRemaining, "reason", "outbound_rate_limit")
			n.deliver(j, event{connID: id, message: protocol.Message{Type: "done", From: ch.conn.Info().PeerID}, rejected: true})
			continue
		}
		sending++
		q := j.q
		if ch.hops == 1 {
			q.HopsRemaining--
		}
		go func(id string, ch child, q protocol.Message) {
			sendResults <- sendResult{id: id, child: ch, err: ch.conn.Send(j.ctx, q)}
		}(id, ch, q)
	}
	n.wg.Add(1)
	go func() { defer n.wg.Done(); n.local(j) }()
	localDone := false
	jobDone := j.ctx.Done()
	cancellationRecorded := false
	for !localDone || len(pending) > 0 || sending > 0 {
		j.snapshot(stats)
		select {
		case <-jobDone:
			n.cancellation(&stats, context.Cause(j.ctx))
			cancellationRecorded = true
			for id, ch := range pending {
				// 結果の送り先が詰まって処理が遅れただけなら、期限までに届いた応答どおりに記録する。
				if done, ok := j.unread(id); ok {
					if done != nil {
						n.recordDone(j, ch.conn.Info(), *done, start)
					}
					slog.Warn("検索経路の応答を処理する前に終了", "query_id", j.q.QueryID, "peer_id", ch.conn.Info().PeerID, "hops_remaining", j.q.HopsRemaining, "reason", transport.FailureReason(context.Cause(j.ctx)))
					continue
				}
				phase := "send_receipt"
				if written[id] {
					phase = "response"
					// 要求元が短い期限を指定して、他人の評価を下げられないようにする。
					// 中継ピアの時間切れは、その先の配下が原因の場合があるので数えない。
					if !ch.conn.Info().Role.Public && errors.Is(context.Cause(j.ctx), context.DeadlineExceeded) && time.Since(start) >= config.StandingMinTimeout {
						n.recordOutcome(ch.conn.Info(), false, time.Now())
					}
				}
				slog.Warn("検索経路待機終了", "query_id", j.q.QueryID, "peer_id", ch.conn.Info().PeerID, "hops_remaining", j.q.HopsRemaining, "phase", phase, "reason", transport.FailureReason(context.Cause(j.ctx)), "error", context.Cause(j.ctx))
			}
			localDone = true
			pending = nil
			jobDone = nil
		case sent := <-sendResults:
			sending--
			if sent.err != nil {
				failPath(sent.id)
				delete(pending, sent.id)
				j.finishChild(sent.id)
				slog.Warn("検索要求送信失敗", "query_id", j.q.QueryID, "peer_id", sent.child.conn.Info().PeerID, "hops_remaining", j.q.HopsRemaining, "reason", transport.FailureReason(sent.err), "error", sent.err)
			} else {
				written[sent.id] = true
				ownSent++
				stats.Sent++
				n.Metrics.Sent.Inc()
				if n.Config.Public {
					if sent.child.hops == 1 {
						stats.Forwarded++
					} else {
						stats.PushedDown++
					}
				}
			}
		case <-j.wake:
			e, ok := j.nextEvent()
			if !ok {
				continue
			}
			if e.rejected {
				stats.Rejected++
				n.Metrics.Rejected.Inc()
			}
			if e.local {
				if e.err != nil {
					slog.Warn("自索引検索失敗", "query_id", j.q.QueryID, "peer_id", n.PeerID, "hops_remaining", j.q.HopsRemaining, "error", e.err)
					if errors.Is(e.err, context.DeadlineExceeded) || errors.Is(e.err, context.Canceled) {
						j.cancel(e.err)
					} else {
						stats.Failed++
						n.Metrics.Failures.Inc()
					}
					localDone = true
					continue
				}
				if e.message.Type == "result" {
					stats.LocalHits += len(e.message.Hits)
					if len(e.message.Hits) > 0 {
						if err := n.emit(j, e.message); err != nil {
							stats.Failed++
							n.Metrics.Failures.Inc()
						}
					}
				} else {
					localDone = true
				}
				continue
			}
			ch, ok := pending[e.connID]
			if !ok {
				continue
			}
			if e.err != nil {
				failPath(e.connID)
				delete(pending, e.connID)
				j.finishChild(e.connID)
				continue
			}
			switch e.message.Type {
			case "result":
				m := e.message
				m.ViaHops += ch.hops
				if m.ViaHops > config.MaxHops {
					n.frameDrop(ch.conn, m, "hops_exceeded")
					stats.Failed++
					n.Metrics.Failures.Inc()
					continue
				}
				if len(m.Hits) > 0 {
					if err := n.emit(j, m); err != nil {
						stats.Failed++
						n.Metrics.Failures.Inc()
					}
				}
			case "done":
				delete(pending, e.connID)
				j.finishChild(e.connID)
				n.recordDone(j, ch.conn.Info(), e, start)
				if validDone(ch.conn.Info(), e.message) {
					stats.Add(e.message.Stats)
					if remote := e.message.Stats; incomplete(remote) {
						slog.Warn("下流検索不完了", "query_id", j.q.QueryID, "peer_id", ch.conn.Info().PeerID, "hops_remaining", j.q.HopsRemaining, "reason", "remote_incomplete", "remote_stats", remote)
					}
				} else {
					n.frameDrop(ch.conn, e.message, "invalid_stats")
					stats.Failed++
					n.Metrics.Failures.Inc()
				}
			case "dup":
				delete(pending, e.connID)
				j.finishChild(e.connID)
				stats.Duplicates++
				stats.Received++
			}
		}
	}
	// local完了直後の取消しも失敗分類を失わない。
	if cause := context.Cause(j.ctx); cause != nil && !cancellationRecorded {
		n.cancellation(&stats, cause)
	}
	j.snapshot(stats)
	if e := n.emit(j, protocol.Message{Type: "done", QueryID: j.q.QueryID, From: n.PeerID, Stats: stats}); e != nil {
		slog.Warn("検索完了応答失敗", "error", e, "query_id", j.q.QueryID, "peer_id", n.PeerID, "hops_remaining", j.q.HopsRemaining)
	}
	slog.Info("検索完了", "query_id", j.q.QueryID, "peer_id", n.PeerID, "hops_remaining", j.q.HopsRemaining, "stats", stats, "elapsed_ms", time.Since(start).Milliseconds())
}
func validDone(info transport.Info, m protocol.Message) bool {
	return m.From == info.PeerID && validStats(m.Stats)
}
func incomplete(s protocol.Stats) bool { return s.TimedOut+s.Failed+s.Rejected+s.Cancelled > 0 }

// recordDoneは、届いたdoneを相手の実績に反映する。時間は処理した時刻ではなく、届いた時刻で測る。
func (n *Node) recordDone(j *job, info transport.Info, e event, start time.Time) {
	switch {
	case e.message.Type != "done": // dupは成功にも失敗にも数えない。
	case !validDone(info, e.message):
		n.recordOutcome(info, false, time.Now())
	case incomplete(e.message.Stats):
		// 相手自身が時間切れを申告した場合も、応答がない場合と同じに扱う。
		if !info.Role.Public && e.message.Stats.TimedOut > 0 && e.received.Sub(start) >= config.StandingMinTimeout {
			n.recordOutcome(info, false, time.Now())
		}
	case !e.rejected && !j.tainted(e.connID):
		n.recordOutcome(info, true, time.Now())
	}
}
func validStats(s protocol.Stats) bool {
	for _, v := range []int{s.LocalHits, s.Forwarded, s.PushedDown, s.Sent, s.Received, s.Duplicates, s.TimedOut, s.Failed, s.Rejected, s.Cancelled} {
		if v < 0 || v > config.MaxStat {
			return false
		}
	}
	return true
}
func (n *Node) Search(ctx context.Context, text string, o Options) (Response, error) {
	l := n.Config.Limits
	if o.TopK == 0 {
		o.TopK = l.TopK
	}
	if o.Timeout == 0 {
		o.Timeout = l.Timeout
	}
	if o.Timeout <= 0 || o.Timeout > l.Timeout {
		return Response{}, fmt.Errorf("timeoutは0より大きく%v以下です", l.Timeout)
	}
	if e := ctx.Err(); e != nil {
		return Response{}, e
	}
	start := time.Now()
	deadline := start.Add(o.Timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	q := protocol.Message{Type: "query", QueryID: ulid.Make().String(), Q: text, TopK: o.TopK, HopsRemaining: o.Hops, Deadline: deadline, Filters: o.Filters}
	if e := q.ValidateQuery(); e != nil {
		return Response{}, e
	}
	sentQuery := ""
	if n.Guard != nil {
		sent, replaced, e := n.Guard.Protect(text, slices.Concat(o.Filters.Lang, o.Filters.Categories)...)
		if e != nil {
			return Response{}, e
		}
		if replaced {
			q.Q, sentQuery = sent, sent
			if e := q.ValidateQuery(); e != nil {
				return Response{}, e
			}
		}
	}
	n.mu.Lock()
	n.cleanup(start)
	if n.stoppingLocked() {
		n.mu.Unlock()
		return Response{}, ErrStopped
	}
	if len(n.seen) >= l.CacheCapacity {
		n.mu.Unlock()
		return Response{}, ErrBusy
	}
	select {
	case n.slots <- struct{}{}:
	default:
		n.mu.Unlock()
		return Response{}, ErrBusy
	}
	deadlineCtx, cleanup := context.WithDeadline(n.ctx, deadline)
	runCtx, cancel := context.WithCancelCause(deadlineCtx)
	stop := context.AfterFunc(ctx, func() { cancel(context.Cause(ctx)) })
	defer stop()
	defer cleanup()
	defer cancel(context.Canceled)
	j := &job{q: q, ctx: runCtx, cancel: cancel, cleanup: cleanup, output: make(chan event, config.EventQueue+1), origin: true, localOnly: o.LocalOnly, finished: make(chan struct{})}
	n.jobs[q.QueryID] = j
	n.remember(q.QueryID, deadline.Add(l.CacheGrace))
	n.wg.Add(1)
	n.mu.Unlock()
	go n.run(j)
	var batches []merge.Batch
	resp := Response{QueryID: q.QueryID, SentQuery: sentQuery, Coverage: "bounded"}
	consume := func(m protocol.Message) {
		if m.Type == "result" {
			hits := make([]index.Hit, len(m.Hits))
			for i, h := range m.Hits {
				hits[i] = h.IndexHit()
			}
			batches = append(batches, merge.Batch{From: m.From, ViaHops: m.ViaHops, Hits: hits})
		} else if m.Type == "done" {
			resp.Stats = m.Stats
		}
	}
	finish := func() Response {
		resp.Hits = merge.RRF(batches, o.TopK, merge.NewPolicy(n.PeerID, n.Config.Ranking))
		if resp.Hits == nil {
			resp.Hits = []merge.Hit{}
		}
		resp.MissingHits = j.missingHits()
		resp.Complete = resp.Complete && resp.MissingHits == 0
		resp.Partial = !resp.Complete
		resp.ElapsedMS = time.Since(start).Milliseconds()
		return resp
	}
	for {
		select {
		case <-runCtx.Done():
			// Send implementations retire canceled writes before returning. Wait for
			// their receipts so the final snapshot cannot hide a failed send.
			<-j.finished
			resp.Stats = j.statsSnapshot()
			for {
				select {
				case e := <-j.output:
					consume(e.message)
				default:
					cause := context.Cause(runCtx)
					switch {
					case errors.Is(cause, context.DeadlineExceeded):
						if resp.Stats.TimedOut == 0 {
							resp.Stats.TimedOut = 1
						}
					case errors.Is(cause, context.Canceled):
						if resp.Stats.Cancelled == 0 {
							resp.Stats.Cancelled = 1
						}
					default:
						if resp.Stats.Failed == 0 {
							resp.Stats.Failed = 1
						}
					}
					if ctx.Err() != nil {
						return finish(), ctx.Err()
					}
					return finish(), nil
				}
			}
		case e := <-j.output:
			consume(e.message)
			if e.message.Type == "done" {
				resp.Complete = resp.Stats.TimedOut+resp.Stats.Failed+resp.Stats.Rejected+resp.Stats.Cancelled == 0
				return finish(), nil
			}
		}
	}
}
func (n *Node) Close() { n.mu.Lock(); n.cancel(); n.mu.Unlock(); n.wg.Wait() }

// 成功によってログ間引きの期限はリセットしない。表満杯時は共有枠を使う。
func (n *Node) allowRejectLog(peer string, now time.Time) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	next := &n.nextRejectLog
	if b := n.rates[peer]; b != nil {
		next = &b.nextWarn
	}
	if now.Before(*next) {
		return false
	}
	*next = now.Add(config.RejectLogInterval)
	return true
}
