package transport

import (
	"context"
	"errors"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
)

type Info struct {
	PeerID   string
	Role     protocol.Role
	Outbound bool
	// Featuresは双方が対応する任意機能。
	Features []string
	// 受信接続だけに設定する。AddressはIPv4アドレスまたはIPv6の/64、AddressRangeは/24または/48。
	Address, AddressRange string
}

var ErrQueueFull = errors.New("接続の送信キューが満杯です")
var ErrMessageTooLarge = errors.New("送信メッセージ上限を超えました")
var ErrConnectionClosed = errors.New("接続は終了しています")

type Conn interface {
	ID() string
	Info() Info
	// Send succeeds only after writing and must retire its write on ctx cancellation.
	Send(context.Context, protocol.Message) error
	Close() error
}

// PolicyCloserはHandler内から理由付き切断を要求する任意拡張。
type PolicyCloser interface{ ClosePolicy(string) error }

type Handler interface {
	OnConnect(Conn)
	OnMessage(Conn, protocol.Message)
	OnDisconnect(Conn, error)
}
type Transport interface {
	Listen(context.Context, string, Handler) error
	Dial(context.Context, string, string, Handler) error
	Close() error
}
