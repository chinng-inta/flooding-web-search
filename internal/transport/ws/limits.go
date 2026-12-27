package ws

import (
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"math/rand/v2"
	"time"
)

// query_idの有無に関係なく、接続で受けた全アプリケーションフレームを数える。
type frameGuard struct {
	messages, bytes float64
	last            time.Time
}

func newFrameGuard(now time.Time) *frameGuard {
	return &frameGuard{config.InboundFrameBurst, config.InboundByteBurst, now}
}
func (g *frameGuard) allow(size int, now time.Time) bool {
	elapsed := max(0, now.Sub(g.last).Seconds())
	g.messages = min(float64(config.InboundFrameBurst), g.messages+elapsed*config.InboundFrameRate)
	g.bytes = min(float64(config.InboundByteBurst), g.bytes+elapsed*config.InboundByteRate)
	g.last = now
	if g.messages < 1 || g.bytes < float64(size) {
		return false
	}
	g.messages--
	g.bytes -= float64(size)
	return true
}

// 最大backoffでも分散を保つequal jitter。待ち時間はbackoffの50〜100%。
func retryDelay(backoff time.Duration) time.Duration {
	return backoff/2 + time.Duration(rand.Float64()*float64(backoff-backoff/2))
}
