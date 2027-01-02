package queryguard

import (
	"strings"
	"testing"
	"time"
)

// 上限いっぱいの検索語でも、検索の期限に響かない時間で終わる。
func TestWorstCaseTime(t *testing.T) {
	g, _ := Open("/nonexistent/g.json")
	for _, unit := range []string{"0(", "00-0-000 ", "+1 ", "a@a.", "01 1 1 ", "0123456789", "a:/", "ー1", "/home/user", "10.1.1.1 ", "a.", "+1 1 1 1 1 1 ", "a@b.co x ", "0120123456 x ", "host.docker.internal ", "1111 ", "10.1.1.23 x ", "password: a ", "token=a\"", "/home/user a@b.co ", "/home/山", "/home/", `c:\users\user `} {
		text := strings.Repeat(unit, 4096/len(unit))
		// 混んだPCで待たされた時間を含めないよう、3回までの最短で測る。
		d := time.Hour
		for i := 0; i < 3 && d > 500*time.Millisecond; i++ {
			start := time.Now()
			_, _ = g.Apply(text)
			d = min(d, time.Since(start))
		}
		if d > 500*time.Millisecond {
			t.Errorf("%q: %v", unit, d)
		} else {
			t.Log(unit, d)
		}
	}
}
