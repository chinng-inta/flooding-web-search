// Package admission は、どの鍵の接続を受け入れるかを手元の設定だけで判定する。
package admission

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"gopkg.in/yaml.v3"
)

type file struct {
	Blocked []string `yaml:"blocked"`
	Allowed []string `yaml:"allowed"`
}

// Listは拒否・許可する鍵の一覧。拒否は許可・設定済みの鍵より優先する。
type List struct {
	allowlist  bool
	path       string
	configured map[string]bool

	mu               sync.RWMutex
	raw              []byte
	blocked, allowed map[string]bool
}

// Configuredは一覧ファイルを読まず、設定にある鍵だけで判定する。allowlistでは未設定の鍵を拒否する。
func Configured(c config.Config) *List {
	l := &List{allowlist: c.Admission.Mode == config.AdmissionAllowlist, path: c.Admission.ListFile, configured: map[string]bool{}}
	for _, id := range c.TrustedRelays {
		l.configured[id] = true
	}
	for _, p := range c.Peers {
		if p.PeerID != "" {
			l.configured[p.PeerID] = true
		}
	}
	return l
}

// Openは一覧ファイルも読む。指定したファイルを読めない場合は、拒否漏れを防ぐため失敗する。
func Open(c config.Config) (*List, error) {
	l := Configured(c)
	if _, e := l.Reload(); e != nil {
		return nil, fmt.Errorf("admission.list_file: %w", e)
	}
	return l, nil
}

// Admitsは接続を受け入れてよいかを返す。自分から始めた接続にはallowlistを適用しない。
func (l *List) Admits(peer string, outbound bool) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.blocked[peer] {
		return false
	}
	return !l.allowlist || outbound || l.configured[peer] || l.allowed[peer]
}

// Vettedは運用者が明示した鍵かを返す。新しい参加者の制限を適用しない。
func (l *List) Vetted(peer string) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return !l.blocked[peer] && (l.configured[peer] || l.allowed[peer])
}

// Reloadは内容が変わった場合だけ差し替える。失敗時は直前の一覧を維持する。
func (l *List) Reload() (bool, error) {
	if l.path == "" {
		return false, nil
	}
	f, e := os.Open(l.path)
	if e != nil {
		return false, e
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, config.MaxAdmissionFileBytes+1))
	if e != nil {
		return false, e
	}
	if len(raw) > config.MaxAdmissionFileBytes {
		return false, fmt.Errorf("ファイルが%d bytesを超えています", config.MaxAdmissionFileBytes)
	}
	l.mu.RLock()
	same := l.raw != nil && bytes.Equal(raw, l.raw)
	l.mu.RUnlock()
	if same {
		return false, nil
	}
	blocked, allowed, e := parse(raw)
	if e != nil {
		return false, e
	}
	l.mu.Lock()
	l.raw, l.blocked, l.allowed = raw, blocked, allowed
	l.mu.Unlock()
	return true, nil
}

func parse(raw []byte) (map[string]bool, map[string]bool, error) {
	var v file
	d := yaml.NewDecoder(bytes.NewReader(raw))
	d.KnownFields(true)
	if e := d.Decode(&v); e != nil {
		if errors.Is(e, io.EOF) {
			// 書き換え途中の空ファイルを「拒否なし」と解釈しない。
			return nil, nil, errors.New("空のファイルです。拒否する鍵がない場合はblocked: []と書いてください")
		}
		return nil, nil, e
	}
	var trailing any
	if e := d.Decode(&trailing); e != io.EOF {
		return nil, nil, errors.New("単一のYAML documentにしてください")
	}
	set := func(name string, ids []string) (map[string]bool, error) {
		out := make(map[string]bool, len(ids))
		for _, id := range ids {
			if _, e := identity.ParsePeerID(id); e != nil {
				return nil, fmt.Errorf("%s: %w", name, e)
			}
			out[id] = true
		}
		return out, nil
	}
	blocked, e := set("blocked", v.Blocked)
	if e != nil {
		return nil, nil, e
	}
	allowed, e := set("allowed", v.Allowed)
	return blocked, allowed, e
}

// Watchは一覧を定期的に確認し、変わったらchangedを呼ぶ。ctxの終了まで戻らない。
func (l *List) Watch(ctx context.Context, interval time.Duration, changed func()) {
	if l.path == "" {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	last := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		ok, e := l.Reload()
		if e != nil {
			if e.Error() != last {
				slog.Warn("参加者一覧の再読み込みに失敗。直前の一覧を継続", "error", e, "peer_id", "", "query_id", "", "hops_remaining", 0)
			}
			last = e.Error()
			continue
		}
		last = ""
		if ok {
			l.mu.RLock()
			blocked, allowed := len(l.blocked), len(l.allowed)
			l.mu.RUnlock()
			slog.Info("参加者一覧を再読み込み", "blocked", blocked, "allowed", allowed, "peer_id", "", "query_id", "", "hops_remaining", 0)
			changed()
		}
	}
}
