package node

import "time"

// 既定は未登録鍵の受信レート。相手で自鍵が設定済みの場合だけ明示上限へ変更する。
// node.muを保持して呼ぶ。接続の置換でbucketを初期化しない。
func (n *Node) consumeOutbound(peer string, now time.Time) bool {
	l := n.Config.Limits
	rate, burst := l.Rate, l.Burst
	for _, p := range n.Config.Peers {
		if p.PeerID == peer && p.QueryRate > 0 && p.QueryBurst > 0 {
			rate, burst = p.QueryRate, p.QueryBurst
			break
		}
	}
	b := n.outRates[peer]
	if b == nil {
		if len(n.outRates) >= l.RateCapacity && !n.configuredPeer(peer) {
			return false
		}
		b = &bucket{tokens: float64(burst), last: now}
		n.outRates[peer] = b
	}
	b.tokens = min(float64(burst), b.tokens+now.Sub(b.last).Seconds()*rate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
