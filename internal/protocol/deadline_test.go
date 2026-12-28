package protocol

import (
	"math"
	"testing"
	"time"
)

func TestLocalizeDeadline(t *testing.T) {
	now := time.Now()
	for name, c := range map[string]struct {
		deadline  time.Duration // 受信側の時計で見た、書かれた期限までの時間
		remaining int64
		want      time.Duration
	}{
		"時計が合う":        {2900 * time.Millisecond, 3000, 2900 * time.Millisecond},
		"受信側が2秒進む":     {900 * time.Millisecond, 3000, 2500 * time.Millisecond},
		"受信側が1日進む":     {-24 * time.Hour, 3000, 2500 * time.Millisecond},
		"受信側が2秒遅れる":    {4900 * time.Millisecond, 3000, 3000 * time.Millisecond},
		"受信側が1日遅れる":    {24 * time.Hour, 3000, 3000 * time.Millisecond},
		"残りが短いときの遅れ":   {-time.Second, 400, 300 * time.Millisecond},
		"旧版は期限のまま":     {-time.Second, 0, -time.Second},
		"負の残り時間は使わない":  {time.Second, -5, time.Second},
		"大きすぎる値で桁あふれ無": {2 * time.Hour, math.MaxInt64, time.Hour},
	} {
		// 送られてくる時刻には単調時計が付かない。
		m := Message{Type: "query", Deadline: now.Add(c.deadline).Round(0), RemainingMS: c.remaining}
		m.LocalizeDeadline(now)
		if got := m.Deadline.Sub(now); (got-c.want).Abs() > time.Millisecond || m.RemainingMS != 0 {
			t.Errorf("%s: %v 期待 %v（remaining_ms %d）", name, got, c.want, m.RemainingMS)
		}
	}
	m := Message{Type: "query", RemainingMS: 3000}
	if m.LocalizeDeadline(now); !m.Deadline.IsZero() {
		t.Error("期限のない検索を有効にした")
	}
}
