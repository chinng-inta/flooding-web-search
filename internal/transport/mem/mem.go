// Package mem はテスト用の双方向Transportを提供する。
package mem

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
)

var next atomic.Uint64

type Conn struct {
	id     string
	info   transport.Info
	target transport.Handler
	remote *Conn
	closed atomic.Bool
}

func (c *Conn) ID() string           { return c.id }
func (c *Conn) Info() transport.Info { return c.info }
func (c *Conn) Send(ctx context.Context, m protocol.Message) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if c.closed.Load() {
		return fmt.Errorf("切断")
	}
	c.target.OnMessage(c.remote, m)
	return nil
}
func (c *Conn) Close() error {
	if c.closed.CompareAndSwap(false, true) {
		c.remote.closed.Store(true)
		c.target.OnDisconnect(c.remote, fmt.Errorf("切断"))
		c.remote.target.OnDisconnect(c, fmt.Errorf("切断"))
	}
	return nil
}
func Connect(a transport.Handler, ai transport.Info, b transport.Handler, bi transport.Info) (*Conn, *Conn) {
	ac := &Conn{id: fmt.Sprint(next.Add(1)), info: bi, target: b}
	bc := &Conn{id: fmt.Sprint(next.Add(1)), info: ai, target: a}
	ac.remote = bc
	bc.remote = ac
	a.OnConnect(ac)
	b.OnConnect(bc)
	return ac, bc
}

type Network struct {
	mu        sync.Mutex
	listeners map[string]*Transport
}

func NewNetwork() *Network { return &Network{listeners: map[string]*Transport{}} }

type Transport struct {
	Network *Network
	Info    transport.Info
	Handler transport.Handler
	conns   []*Conn
}

func (t *Transport) Listen(ctx context.Context, addr string, h transport.Handler) error {
	t.Network.mu.Lock()
	t.Handler = h
	t.Network.listeners[addr] = t
	t.Network.mu.Unlock()
	<-ctx.Done()
	return nil
}
func (t *Transport) Dial(ctx context.Context, addr, _ string, h transport.Handler) error {
	t.Network.mu.Lock()
	remote := t.Network.listeners[addr]
	if remote == nil {
		t.Network.mu.Unlock()
		return fmt.Errorf("未接続")
	}
	a, b := Connect(h, t.Info, remote.Handler, remote.Info)
	t.conns = append(t.conns, a)
	remote.conns = append(remote.conns, b)
	t.Network.mu.Unlock()
	<-ctx.Done()
	return nil
}
func (t *Transport) Close() error {
	for _, c := range t.conns {
		c.Close()
	}
	return nil
}
