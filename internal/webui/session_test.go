package webui

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
)

// 開いたままの画面が自分で行う更新では期限を延ばさず、利用者の操作では延ばす。
func TestBackgroundRefreshDoesNotExtendSession(t *testing.T) {
	s := &Server{}
	h := s.Handler()
	now := time.Now()
	s.sessions.now = func() time.Time { return now }
	use := func(key string, background bool) bool {
		r := httptest.NewRequest("GET", "http://127.0.0.1/api/none", nil)
		r.Header.Set("Authorization", "Bearer "+key)
		if background {
			r.Header.Set(backgroundHeader, "1")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code != http.StatusUnauthorized
	}
	for _, active := range []bool{false, true} {
		key, _ := s.sessions.open(s.Issue())
		now = now.Add(config.UISessionTimeout - time.Minute)
		if !use(key, true) || active && !use(key, false) {
			t.Fatal("期限の前に切れた")
		}
		now = now.Add(2 * time.Minute)
		if use(key, true) != active {
			t.Fatal("操作の有無と期限が合わない", active)
		}
	}
}

func TestLinkFollowsListenAddress(t *testing.T) {
	s := &Server{}
	s.Handler()
	for listen, want := range map[string]string{
		"127.0.0.1:8081": "http://127.0.0.1:8081/#", "[::1]:8081": "http://[::1]:8081/#",
		"0.0.0.0:8081": "http://127.0.0.1:8081/#", "[::]:8081": "http://127.0.0.1:8081/#", "172.18.0.2:8081": "http://127.0.0.1:8081/#",
	} {
		a, e := net.ResolveTCPAddr("tcp", listen)
		if e != nil {
			t.Fatal(e)
		}
		if got := s.Link(a); !strings.HasPrefix(got, want) {
			t.Error(listen, got)
		}
	}
}
