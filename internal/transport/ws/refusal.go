package ws

import (
	"errors"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"log/slog"
	"net/netip"
	"sync"
	"time"
)

// 接続元の検査で断った理由。文字列はログのreasonになる。
var (
	errRemoteAddress    = errors.New("remote_address")
	errUntrustedProxy   = errors.New("untrusted_proxy")
	errClientIPMissing  = errors.New("client_ip_header_missing")
	errClientIPMultiple = errors.New("client_ip_header_multiple")
	errClientIPInvalid  = errors.New("client_ip_header_invalid")
)

// refusalLogは、403で断った理由と直接の接続元を量を抑えて記録する。
// 誰でも403を起こせるので、状態は理由ごとに1つだけ持ち、接続元ごとには持たない。
type refusalLog struct {
	mu      sync.Mutex
	windows map[error]*refusalWindow
}
type refusalWindow struct {
	start              time.Time
	logged, suppressed int
}

// reasonは上の固定の値に限る。ヘッダの値は相手が自由に書けるため、受け取らない。
func (l *refusalLog) record(reason error, remoteAddr string, now time.Time) {
	l.mu.Lock()
	w := l.windows[reason]
	if w == nil {
		if l.windows == nil {
			l.windows = map[error]*refusalWindow{}
		}
		w = &refusalWindow{start: now}
		l.windows[reason] = w
	}
	if now.Sub(w.start) >= config.RefusalLogInterval {
		w.start, w.logged = now, 0
	}
	if w.logged >= config.RefusalLogBurst {
		w.suppressed++
		l.mu.Unlock()
		return
	}
	w.logged++
	suppressed := w.suppressed
	w.suppressed = 0
	l.mu.Unlock()
	remote := ""
	if address, e := netip.ParseAddrPort(remoteAddr); e == nil {
		remote = address.Addr().Unmap().String()
	}
	slog.Warn("接続を拒否", "reason", reason.Error(), "remote_ip", remote, "suppressed", suppressed, "peer_id", "", "query_id", "", "hops_remaining", 0)
}
