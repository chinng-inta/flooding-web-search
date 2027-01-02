package ws

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/coder/websocket"
)

type queued struct {
	raw               []byte
	control           bool
	message           protocol.Message
	query             *protocol.Message // 検索だけ。書き込む直前の残り時間で作り直す
	ctx               context.Context
	done              chan struct{}
	started, finished bool // protected by conn.mu
	err               error
	writeCancel       context.CancelFunc
}

type conn struct {
	id                                    string
	info                                  transport.Info
	socket                                *websocket.Conn
	forceClose                            func() // 登録前にだけ設定する。発信側ではnil
	limits                                config.Limits
	guard                                 *frameGuard
	ctx                                   context.Context
	cancel                                context.CancelFunc
	queue                                 chan *queued
	mu                                    sync.Mutex
	closing                               bool
	policyReason                          string
	bytes                                 int
	dataCount, controlCount, controlBytes int
	observe                               func(transport.FrameEvent)
	reject                                func(string)
	writeMessage                          func(context.Context, []byte) error
}

func newConn(ctx context.Context, id string, socket *websocket.Conn, info transport.Info, l config.Limits) *conn {
	ctx, cancel := context.WithCancel(ctx)
	c := &conn{id: id, info: info, socket: socket, limits: l, guard: newFrameGuard(time.Now()), ctx: ctx, cancel: cancel, queue: make(chan *queued, l.WriterQueue+config.ControlQueue)}
	c.writeMessage = func(ctx context.Context, raw []byte) error {
		if socket == nil {
			return transport.ErrConnectionClosed
		}
		return socket.Write(ctx, websocket.MessageText, raw)
	}
	return c
}
func (c *conn) ID() string           { return c.id }
func (c *conn) Info() transport.Info { return c.info }
func (c *conn) Close() error {
	c.cancel()
	c.mu.Lock()
	c.closing = true
	c.mu.Unlock()
	if c.socket != nil {
		return c.socket.CloseNow()
	}
	return nil
}

func (c *conn) report(direction, stage string, m protocol.Message, reason string, size int, err error) {
	event := transport.FrameEvent{Direction: direction, Stage: stage, Type: m.Type, QueryID: m.QueryID, PeerID: c.info.PeerID, HopsRemaining: m.HopsRemaining, Deadline: m.Deadline, Reason: reason, Bytes: size, Err: err}
	if c.observe != nil {
		c.observe(event)
	} else {
		transport.Observe(nil, event)
	}
}

func (c *conn) ClosePolicy(reason string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.policyReason = reason
	c.closing = true
	return nil
}

// evictは受信待ちの接続にも理由付きのcloseを送り、応答がなければ期限で切る。
func (c *conn) evict(reason string) {
	_ = c.ClosePolicy(reason)
	c.closeWithin(websocket.StatusPolicyViolation, reason)
}

// goAwayは停止を1001で知らせて閉じる。相手は規則違反ではなく通常の切断として再接続する。
func (c *conn) goAway() {
	c.mu.Lock()
	c.closing = true
	c.mu.Unlock()
	c.closeWithin(websocket.StatusGoingAway, "shutting_down")
}

// closeWithinは相手のcloseをPolicyCloseTimeoutまで待つ。
// 受信処理が読み取り中でないとsocket.Close自身が最大5秒読み続け、CloseNowでは中断できない。
// そのため期限で実TCPを閉じ、発信側のように閉じる手段がない接続も待たずに戻る。
func (c *conn) closeWithin(code websocket.StatusCode, reason string) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = c.socket.Close(code, reason)
		c.Close()
	}()
	timer := time.NewTimer(config.PolicyCloseTimeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		c.cancel()
		if c.forceClose != nil {
			c.forceClose()
		}
	}
}
func (c *conn) policy() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.policyReason != "" {
		return &policyError{reason: c.policyReason}
	}
	return nil
}

// Send waits for a write receipt. Canceling a queued frame preserves the shared socket.
func (c *conn) Send(ctx context.Context, m protocol.Message) error {
	q, err := c.enqueue(ctx, m)
	if err != nil {
		c.report("send", "rejected", m, transport.FailureReason(err), 0, err)
		return err
	}
	select {
	case <-q.done:
	case <-ctx.Done():
		c.cancelWrite(q, ctx.Err())
	case <-c.ctx.Done():
		c.cancelWrite(q, transport.ErrConnectionClosed)
	}
	<-q.done
	return q.err
}

func (c *conn) enqueue(ctx context.Context, m protocol.Message) (*queued, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.StampRemaining(time.Now())
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > c.limits.FrameBytes {
		return nil, transport.ErrMessageTooLarge
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.closing || c.ctx.Err() != nil {
		return nil, transport.ErrConnectionClosed
	}
	control := m.Type == "done" || m.Type == "dup"
	if control {
		if c.controlCount >= config.ControlQueue || c.controlBytes+len(raw) > config.ControlQueueBytes {
			return nil, transport.ErrQueueFull
		}
	} else if c.dataCount >= c.limits.WriterQueue || c.bytes+len(raw) > c.limits.WriterQueueBytes {
		return nil, transport.ErrQueueFull
	}
	q := &queued{raw: raw, message: protocol.Message{Type: m.Type, QueryID: m.QueryID, HopsRemaining: m.HopsRemaining, Deadline: m.Deadline}, control: control, ctx: ctx, done: make(chan struct{})}
	if m.Type == "query" {
		q.query = &m
	}
	select {
	case c.queue <- q:
		if control {
			c.controlCount++
			c.controlBytes += len(raw)
		} else {
			c.dataCount++
			c.bytes += len(raw)
		}
		return q, nil
	default:
		return nil, transport.ErrQueueFull
	}
}

// frameは送信待ちの間に減った残り時間を反映する。枠の計算にはrawの大きさを使い続ける。
func (q *queued) frame() []byte {
	if q.query == nil {
		return q.raw
	}
	m := *q.query
	m.StampRemaining(time.Now())
	raw, err := json.Marshal(m)
	if err != nil {
		return q.raw
	}
	return raw
}

func (c *conn) completeLocked(q *queued, err error) bool {
	if q.finished {
		return false
	}
	q.finished, q.err = true, err
	if q.control {
		c.controlCount--
		c.controlBytes -= len(q.raw)
	} else {
		c.dataCount--
		c.bytes -= len(q.raw)
	}
	return true
}

func (c *conn) complete(q *queued, err error) {
	c.mu.Lock()
	first := c.completeLocked(q, err)
	c.mu.Unlock()
	if first {
		if err != nil {
			c.report("send", "failed", q.message, transport.FailureReason(err), len(q.raw), err)
		} else {
			c.report("send", "written", q.message, "ok", len(q.raw), nil)
		}
		close(q.done)
	}
}

func (c *conn) cancelWrite(q *queued, err error) {
	c.mu.Lock()
	if q.finished {
		c.mu.Unlock()
		return
	}
	if !q.started {
		c.completeLocked(q, err)
		c.mu.Unlock()
		c.report("send", "failed", q.message, transport.FailureReason(err), len(q.raw), err)
		close(q.done)
		return
	}
	cancel := q.writeCancel
	c.mu.Unlock()
	cancel()
	// Retire an in-progress write before returning to the caller.
	<-q.done
}

func (c *conn) writer() {
	defer func() {
		c.Close()
		for {
			select {
			case q := <-c.queue:
				c.complete(q, transport.ErrConnectionClosed)
			default:
				return
			}
		}
	}()
	for {
		select {
		case <-c.ctx.Done():
			return
		case q := <-c.queue:
			c.mu.Lock()
			if q.finished {
				c.mu.Unlock()
				continue
			}
			if c.closing || c.ctx.Err() != nil {
				c.mu.Unlock()
				c.complete(q, transport.ErrConnectionClosed)
				continue
			}
			if err := q.ctx.Err(); err != nil {
				c.mu.Unlock()
				c.complete(q, err)
				continue
			}
			ctx, cancel := context.WithTimeout(q.ctx, c.limits.WriteTimeout)
			stop := context.AfterFunc(c.ctx, cancel)
			q.started, q.writeCancel = true, cancel
			c.mu.Unlock()
			err := c.writeMessage(ctx, q.frame())
			if err != nil && ctx.Err() != nil {
				err = ctx.Err()
			}
			stop()
			cancel()
			c.complete(q, err)
			if err != nil {
				return
			}
		}
	}
}

func (c *conn) heartbeat() {
	timer := time.NewTicker(c.limits.PingInterval)
	defer timer.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-timer.C:
			ctx, cancel := context.WithTimeout(c.ctx, c.limits.PingTimeout)
			err := c.socket.Ping(ctx)
			cancel()
			if err != nil {
				c.report("send", "failed", protocol.Message{Type: "ping"}, transport.FailureReason(err), 0, err)
				c.Close()
				return
			}
		}
	}
}
