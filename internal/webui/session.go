package webui

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"sync"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
)

// sessionsは、画面を開く1回限りの符号と、開いた画面の鍵を覚える。
// 再起動ですべて無効になる。値そのものではなくハッシュで引き、比べる時間の差から推測されないようにする。
type sessions struct {
	mu    sync.Mutex
	codes map[[32]byte]time.Time
	keys  map[[32]byte]time.Time
	now   func() time.Time
}

func newSessions() *sessions {
	return &sessions{codes: map[[32]byte]time.Time{}, keys: map[[32]byte]time.Time{}, now: time.Now}
}

func secret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // Go 1.24以降は失敗しない
	return base64.RawURLEncoding.EncodeToString(b)
}

// trimは期限が切れたものを消し、多すぎれば期限の近いものから消す。
func trim(m map[[32]byte]time.Time, now time.Time) {
	for k, until := range m {
		if !now.Before(until) {
			delete(m, k)
		}
	}
	for len(m) >= config.MaxUISessions {
		var oldest [32]byte
		var at time.Time
		for k, until := range m {
			if at.IsZero() || until.Before(at) {
				oldest, at = k, until
			}
		}
		delete(m, oldest)
	}
}

func (s *sessions) issue() string {
	code := secret()
	s.mu.Lock()
	defer s.mu.Unlock()
	trim(s.codes, s.now())
	s.codes[sha256.Sum256([]byte(code))] = s.now().Add(config.UILinkTimeout)
	return code
}

// openは符号を使い切り、画面の鍵を返す。
func (s *sessions) open(code string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := sha256.Sum256([]byte(code))
	until, ok := s.codes[h]
	delete(s.codes, h)
	if !ok || !s.now().Before(until) {
		return "", false
	}
	trim(s.keys, s.now())
	key := secret()
	s.keys[sha256.Sum256([]byte(key))] = s.now().Add(config.UISessionTimeout)
	return key, true
}

// validは鍵を確かめる。activeなら、使ったとみなして期限を延ばす。
func (s *sessions) valid(key string, active bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := sha256.Sum256([]byte(key))
	until, ok := s.keys[h]
	if !ok || !s.now().Before(until) {
		return false
	}
	if active {
		s.keys[h] = s.now().Add(config.UISessionTimeout)
	}
	return true
}

func (s *sessions) close(key string) {
	s.mu.Lock()
	delete(s.keys, sha256.Sum256([]byte(key)))
	s.mu.Unlock()
}
