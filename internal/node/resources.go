package node

import (
	"container/heap"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"sort"
	"time"
)

var ErrBusy = errors.New("検索リソースの上限に達しました")
var ErrStopped = errors.New("ノードは停止しています")
var errBackpressure = errors.New("検索キューが満杯です")
var errParentDisconnected = errors.New("検索要求元が切断しました")
var errInvalidSignature = errors.New("出所の署名と一致しない結果です")
var errSignatureStrikes = fmt.Errorf("%w: 連続回数の上限", errInvalidSignature)
var errResultBudget = errors.New("検索結果の総量上限に達しました")

type expiry struct {
	id string
	at time.Time
}
type expiryHeap []expiry

func (h expiryHeap) Len() int           { return len(h) }
func (h expiryHeap) Less(i, j int) bool { return h[i].at.Before(h[j].at) }
func (h expiryHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *expiryHeap) Push(x any)        { *h = append(*h, x.(expiry)) }
func (h *expiryHeap) Pop() any          { a := *h; x := a[len(a)-1]; *h = a[:len(a)-1]; return x }
func (n *Node) remember(id string, until time.Time) {
	n.seen[id] = until
	heap.Push(&n.expiries, expiry{id, until})
}
func (n *Node) cleanup(now time.Time) {
	for len(n.expiries) > 0 && !n.expiries[0].at.After(now) {
		item := heap.Pop(&n.expiries).(expiry)
		if n.seen[item.id] == item.at {
			delete(n.seen, item.id)
		}
	}
	if !now.Before(n.nextRateSweep) {
		for peer, b := range n.outRates {
			if now.Sub(b.last) >= n.Config.Limits.RateTTL {
				delete(n.outRates, peer)
			}
		}
		for peer, b := range n.rates {
			if now.Sub(b.last) >= n.Config.Limits.RateTTL {
				delete(n.rates, peer)
			}
		}
		for address, b := range n.addressRates {
			if now.Sub(b.last) >= n.Config.Limits.RateTTL {
				delete(n.addressRates, address)
			}
		}
		n.nextRateSweep = now.Add(config.CacheSweepInterval)
	}
}
func (n *Node) consumeRate(peer string, now time.Time) bool {
	l := n.Config.Limits
	b := n.rates[peer]
	rate, burst := l.Rate, l.Burst
	if n.configuredPeer(peer) {
		rate *= config.TrustedRateMultiplier
		burst *= config.TrustedRateMultiplier
	}
	if b == nil {
		if len(n.rates) >= l.RateCapacity && !n.configuredPeer(peer) {
			return false
		}
		b = &bucket{tokens: float64(burst), last: now}
		n.rates[peer] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * rate
	if b.tokens > float64(burst) {
		b.tokens = float64(burst)
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	b.violations = 0
	return true
}

// キュー・受信予算を経路ごとに分離し、結果全体の上限も維持する。
type pathState struct {
	events                            []event
	fault                             *event
	terminal                          *event
	finished                          bool
	messages, bytes                   int
	acceptedBytes, reservedBytes      int
	maxMessages, maxBytes, maxSources int
	sources                           map[string]bool
	manifests                         map[string]*protocol.VerifiedManifest
	strikes                           int  // 署名と一致しない結果が続いた回数
	tainted                           bool // 1度でも一致しない結果が届いた
}

func (j *job) initPaths() {
	if j.wake == nil {
		j.wake = make(chan struct{}, 1)
	}
	if j.paths == nil {
		j.paths = map[string]*pathState{}
	}
}
func (j *job) setChildren(children map[string]child) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.initPaths()
	j.expected = map[string]transport.Info{}
	j.paths[""] = &pathState{}
	j.pathOrder = []string{""}
	for id, ch := range children {
		j.expected[id] = ch.conn.Info()
		j.paths[id] = &pathState{}
		j.pathOrder = append(j.pathOrder, id)
	}
	sort.Strings(j.pathOrder)
}
func (n *Node) allocateBudgets(j *job, children map[string]child) {
	j.mu.Lock()
	defer j.mu.Unlock()
	weights := map[string]int{"": 1}
	total := 1
	for id, ch := range children {
		weight := 1
		if ch.conn.Info().Role.Public {
			weight = 1 + n.Config.Limits.PushDown
			// 下流公開部分木の規模で按分。hops上限3なのでオーバーフローを避けて飽和。
			width := 1
			for h := 0; h < j.q.HopsRemaining-ch.hops; h++ {
				width = min(config.MaxStat, width*min(n.Config.Limits.Forward, config.MaxStat))
				weight = min(config.MaxStat, weight+width*(1+min(n.Config.Limits.PushDown, config.MaxStat)))
			}
		}
		weight = min(config.MaxStat, weight)
		weights[id] = weight
		total += weight
	}
	l := n.Config.Limits
	for id, weight := range weights {
		p := j.paths[id]
		// 生きている他経路には1フレーム分を目安に予約し、全体上限が小さい場合は均等割する。
		p.reservedBytes = min(max(1, l.ResultBytes-config.ResultRelayHeadroom), l.QueryResultBytes/len(weights))
		p.maxMessages = max(min(j.q.TopK, l.ResultMessages), max(1, l.ResultMessages*weight/total))
		p.maxBytes = max(min(l.QueryResultBytes, max(1, j.q.TopK)*l.ResultBytes), max(l.ResultBytes, l.QueryResultBytes*weight/total))
		p.maxSources = max(1, l.ResultSources*weight/total)
	}
}
func (j *job) nextEvent() (event, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for step := 0; step < len(j.pathOrder); step++ {
		pos := (j.pathCursor + step) % len(j.pathOrder)
		p := j.paths[j.pathOrder[pos]]
		var e event
		if len(p.events) > 0 {
			e = p.events[0]
			p.events = p.events[1:]
		} else if p.terminal != nil {
			e = *p.terminal
			p.terminal = nil
			p.finished = true
		} else if p.fault != nil {
			e = *p.fault
			p.fault = nil
			p.finished = true
		} else {
			continue
		}
		j.pathCursor = (pos + 1) % len(j.pathOrder)
		select {
		case j.wake <- struct{}{}:
		default:
		}
		return e, true
	}
	return event{}, false
}

// unreadは、届いたのにまだ処理していないdoneかdupを返す。経路の失敗が先に届いていれば、okだけを返す。
// 未検査の結果が残っていれば、成功に数えないように印を付ける。
func (j *job) unread(id string) (terminal *event, ok bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	p := j.paths[id]
	if p == nil || p.terminal == nil && p.fault == nil {
		return nil, false
	}
	p.tainted = p.tainted || len(p.events) > 0
	return p.terminal, true
}
func (j *job) finishChild(id string) {
	j.mu.Lock()
	delete(j.expected, id)
	if p := j.paths[id]; p != nil {
		p.finished = true
		p.events = nil
		p.fault = nil
		p.terminal = nil
	}
	j.mu.Unlock()
}
func (j *job) tainted(id string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.paths[id] != nil && j.paths[id].tainted
}

// missingHitsは、出所が目録に載せたのに受け取れなかった件数。
func (j *job) missingHits() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	missing := 0
	for from, v := range j.manifests {
		missing += v.Len() - len(j.ranks[from])
	}
	return missing
}

// checkManifestは自分が持つ検索条件で出所の署名を確かめる。j.muを保持して呼ぶ。
// 目録が正しくても、同じ出所の別の目録を先に採用していればconflict=trueを返す。
func (j *job) checkManifest(p *pathState, m protocol.Message) (conflict bool, err error) {
	known := p.manifests[m.From]
	v := known
	if !v.Covers(m.Manifest) {
		if v = j.manifests[m.From]; !v.Covers(m.Manifest) {
			if v, err = m.Manifest.Verify(j.q, m.From); err != nil {
				return false, err
			}
		}
	}
	// 正しい中継ピアは出所ごとに最初の目録だけを流すので、1つの経路で内容が変わるのは経路の不正。
	if known != nil && !known.SameContent(v) {
		return false, errors.New("同じ経路で目録の内容が変わりました")
	}
	if err = v.Match(m.Hits); err != nil {
		return false, err
	}
	if p.manifests == nil {
		p.manifests = map[string]*protocol.VerifiedManifest{}
	}
	p.manifests[m.From] = v
	if j.manifests == nil {
		j.manifests = map[string]*protocol.VerifiedManifest{}
	}
	first := j.manifests[m.From]
	if first == nil {
		j.manifests[m.From] = v
		return false, nil
	}
	// 出所自身が経路ごとに違う目録を出した場合。中継した相手の不正とは限らない。
	return !first.SameContent(v), nil
}
func (j *job) hasChild(id string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	_, ok := j.expected[id]
	return ok
}
func (n *Node) filterResult(j *job, c transport.Conn, m protocol.Message) (protocol.Message, bool, error) {
	if m.WireBytes == 0 {
		raw, e := json.Marshal(m)
		if e != nil {
			return m, false, e
		}
		m.WireBytes = len(raw)
	}
	// 未使用の既知JSONフィールドをeventに保持しない。空/拒否結果も小さいメタデータだけを残す。
	m = protocol.Message{Type: m.Type, QueryID: m.QueryID, From: m.From, ViaHops: m.ViaHops, Hits: m.Hits, Manifest: m.Manifest, WireBytes: m.WireBytes}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.initPaths()
	l := n.Config.Limits
	id := ""
	if c != nil {
		id = c.ID()
		_, ok := j.expected[id]
		if !ok {
			return m, false, context.Canceled
		}

	}
	p := j.paths[id]
	if p == nil {
		p = &pathState{}
		j.paths[id] = p
	}
	if j.ctx != nil && j.ctx.Err() != nil || p.finished || p.fault != nil || p.terminal != nil {
		return m, false, context.Canceled
	}
	maxMessages, maxBytes, maxSources := p.maxMessages, p.maxBytes, p.maxSources
	if maxMessages == 0 {
		maxMessages = l.ResultMessages
		maxBytes = l.QueryResultBytes
		maxSources = l.ResultSources
	}
	p.messages++
	p.bytes += m.WireBytes
	if p.messages > maxMessages || p.bytes > maxBytes {
		return m, false, errResultBudget
	}
	if e := m.ValidateResult(l); e != nil {
		return m, false, e
	}
	if c != nil && !c.Info().Role.Public && (m.From != c.Info().PeerID || m.ViaHops != 0) {
		return m, false, errors.New("配下ピアの出所またはホップ数が不正です")
	}
	if j.ranks == nil {
		j.ranks = map[string]map[int]bool{}
	}
	if p.sources == nil {
		p.sources = map[string]bool{}
	}
	drop := func() (protocol.Message, bool, error) { m.Hits, m.Manifest = nil, nil; return m, true, nil }
	if !p.sources[m.From] && len(p.sources) >= maxSources {
		return drop()
	}
	ranks := j.ranks[m.From]
	if ranks == nil {
		if len(j.ranks) >= l.ResultSources {
			return drop()
		}
		ranks = map[int]bool{}
	}
	if len(m.Hits) == 0 {
		return m, false, nil
	}
	// 順位・件数・出所の枠に数える前に検証し、偽の結果が本物の枠を使えないようにする。
	conflict, e := j.checkManifest(p, m)
	if e != nil {
		p.tainted = true
		p.strikes++
		if p.strikes >= config.InvalidResultLimit {
			return m, false, errSignatureStrikes
		}
		return m, false, fmt.Errorf("%w: %v", errInvalidSignature, e)
	}
	p.strikes = 0
	if conflict {
		return drop()
	}
	reserved := 0
	for otherID, other := range j.paths {
		if otherID != id && !other.finished && other.fault == nil && other.terminal == nil {
			reserved += max(0, other.reservedBytes-other.acceptedBytes)
		}
	}
	if j.resultMessages >= l.ResultMessages || j.resultBytes+m.WireBytes > l.QueryResultBytes-reserved {
		return drop()
	}
	rejected := false
	filtered := make([]protocol.Hit, 0, len(m.Hits))
	for _, h := range m.Hits {
		if h.Rank > j.q.TopK || ranks[h.Rank] || len(ranks) >= j.q.TopK || j.resultHits+len(filtered) >= l.QueryResultHits {
			rejected = true
			continue
		}
		ranks[h.Rank] = true
		filtered = append(filtered, h)
	}
	if len(filtered) > 0 {
		j.ranks[m.From] = ranks
		p.sources[m.From] = true
		j.resultMessages++
		j.resultBytes += m.WireBytes
		p.acceptedBytes += m.WireBytes
		j.resultHits += len(filtered)
	}
	// 枠と順位の記録の後に外す。届いた結果なのでmissing_hitsには数えない。
	m.Hits = n.exclude(j, c, filtered)
	return m, rejected, nil
}

func (n *Node) cancellation(stats *protocol.Stats, cause error) {
	switch {
	case errors.Is(cause, context.DeadlineExceeded):
		stats.TimedOut++
		n.Metrics.Timeouts.Inc()
	case errors.Is(cause, context.Canceled) || errors.Is(cause, errParentDisconnected):
		stats.Cancelled++
		n.Metrics.Cancelled.Inc()
	default:
		stats.Failed++
		n.Metrics.Failures.Inc()
	}
}

func (n *Node) configuredPeer(peer string) bool {
	for _, id := range n.Config.TrustedRelays {
		if id == peer {
			return true
		}
	}
	for _, p := range n.Config.Peers {
		if p.PeerID == peer {
			return true
		}
	}
	return false
}
