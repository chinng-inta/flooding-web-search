// Package settingsは、画面で変えた設定を、config.yamlを書き換えずに差分として保存する（ADR-0021）。
package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"sync"

	"github.com/chinng-inta/flooding-web-search/internal/atomicfile"
	"github.com/chinng-inta/flooding-web-search/internal/config"
)

// Peerは画面で足した接続先。鍵は必須。
type Peer struct {
	URL      string `json:"url"`
	PeerID   string `json:"peer_id"`
	AuthMode string `json:"auth_mode"`
	// Offは、一覧に残したままつながないこと。
	Off bool `json:"off,omitempty"`
}

// Problemは、利用者が直せる誤り。画面はCodeで、表示言語の説明を選ぶ。
type Problem struct {
	Code string
	Err  error
}

func (p *Problem) Error() string { return p.Err.Error() }
func (p *Problem) Unwrap() error { return p.Err }

func problem(code, text string, args ...any) error { return &Problem{code, fmt.Errorf(text, args...)} }

// Settingsはconfig.yamlとの差分。空なら、config.yamlのまま動く。
type Settings struct {
	RemovedPeers []string `json:"removed_peers,omitempty"` // 外した接続先のURL
	AddedPeers   []Peer   `json:"added_peers,omitempty"`
	// Serveは提供の上書き。nilならconfig.yamlに従う。
	Serve *bool `json:"serve,omitempty"`
	// Languageは画面の表示言語。空なら英語。
	Language string  `json:"language,omitempty"`
	Crawler  Crawler `json:"crawler"`
}

func (s Settings) clone() Settings {
	s.RemovedPeers, s.AddedPeers = slices.Clone(s.RemovedPeers), slices.Clone(s.AddedPeers)
	if s.Serve != nil {
		v := *s.Serve
		s.Serve = &v
	}
	s.Crawler = s.Crawler.clone()
	return s
}

// Storeは複数の要求から同時に使える。
type Store struct {
	path string
	base config.Config
	save sync.Mutex
	mu   sync.RWMutex
	now  Settings
}

// Openは保存した差分を読む。baseはconfig.yamlの内容。
func Open(path string, base config.Config) (*Store, error) {
	s := &Store{path: path, base: base}
	f, e := os.Open(path)
	if errors.Is(e, fs.ErrNotExist) {
		return s, nil
	}
	if e != nil {
		return nil, fmt.Errorf("画面で変えた設定を読めません: %w", e)
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, config.MaxSettingsFileBytes+1))
	if e == nil && len(raw) > config.MaxSettingsFileBytes {
		e = errors.New("大きすぎます")
	}
	if e == nil {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		e = d.Decode(&s.now)
	}
	if e == nil {
		e = s.check(s.now)
	}
	if e != nil {
		// 差分を捨てて続けると、外した中継につないだり、止めた提供を始めたりする。
		return nil, fmt.Errorf("画面で変えた設定 %s を使えません。直すか、別の名前に変えると、設定ファイルの状態で起動します: %w", path, e)
	}
	return s, nil
}

// Getは今の差分の写しを返す。
func (s *Store) Get() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.now.clone()
}

// Baseはconfig.yamlの内容を返す。
func (s *Store) Base() config.Config { return s.base }

// Lockedは、公開ピアのため、接続先・提供・クローラーを画面から変えられないことを返す。
func (s *Store) Locked() bool { return s.base.Public }

// SaveErrorは、内容ではなく保存に失敗したことを表す。
type SaveError struct{ Err error }

func (e *SaveError) Error() string { return "設定を保存できません: " + e.Err.Error() }
func (e *SaveError) Unwrap() error { return e.Err }

// Updateは差分を書き換えて保存し、保存できたときだけ反映する。
// appliedは、ほかの変更と順番が入れ替わらないよう、保存の直後に呼ぶ。
func (s *Store) Update(change func(*Settings) error, applied func(Settings)) (Settings, error) {
	s.save.Lock()
	defer s.save.Unlock()
	next := s.Get()
	if e := change(&next); e != nil {
		return Settings{}, e
	}
	if e := s.check(next); e != nil {
		return Settings{}, e
	}
	raw, e := json.MarshalIndent(next, "", "  ")
	if e != nil {
		return Settings{}, e
	}
	if len(raw) >= config.MaxSettingsFileBytes {
		return Settings{}, errors.New("設定が大きすぎます")
	}
	if e = atomicfile.Write(s.path, append(raw, '\n')); e != nil {
		return Settings{}, &SaveError{e}
	}
	s.mu.Lock()
	s.now = next.clone()
	s.mu.Unlock()
	if applied != nil {
		applied(next.clone())
	}
	return next, nil
}

func (s *Store) check(v Settings) error {
	for i, p := range v.AddedPeers {
		if p.PeerID == "" || p.AuthMode != config.AuthTLS && p.AuthMode != config.AuthProxy {
			return problem("peer_invalid", "足した接続先の%d件目に、公開鍵か接続の方式がありません", i+1)
		}
	}
	c := s.base
	c.Peers = s.Peers(v)
	urls, keys := map[string]bool{}, map[string]bool{}
	for _, p := range v.AddedPeers {
		for _, q := range c.Peers {
			if (q.URL == p.URL) != (q.PeerID == p.PeerID) {
				return problem("peer_duplicate", "同じURLか同じ公開鍵の接続先が、すでにあります")
			}
		}
		if urls[p.URL] || keys[p.PeerID] {
			return problem("peer_duplicate", "同じURLか同じ公開鍵の接続先が、すでにあります")
		}
		urls[p.URL], keys[p.PeerID] = true, true
	}
	if !s.Locked() {
		if len(c.Peers) > c.Limits.OutboundConnections {
			return problem("peer_too_many", "つなげるのは%d件までです", c.Limits.OutboundConnections)
		}
		// つながない接続先も、書き方の誤りは保存する前に見つける。
		for _, p := range v.AddedPeers {
			one := s.base
			one.Peers = []config.Peer{{URL: p.URL, PeerID: p.PeerID, AuthMode: p.AuthMode}}
			if e := one.Validate(); e != nil {
				return &Problem{"peer_invalid", e}
			}
		}
		if e := c.Validate(); e != nil {
			return &Problem{"peer_invalid", e}
		}
	}
	return v.Crawler.check()
}

// Peersは実際につなぐ接続先。config.yamlから外したものを除き、足したものを加える。
func (s *Store) Peers(v Settings) []config.Peer {
	if s.Locked() {
		return slices.Clone(s.base.Peers)
	}
	out := []config.Peer{}
	for _, p := range s.base.Peers {
		if !slices.Contains(v.RemovedPeers, p.URL) {
			out = append(out, p)
		}
	}
	for _, p := range v.AddedPeers {
		if !p.Off && !slices.ContainsFunc(out, func(q config.Peer) bool { return q.URL == p.URL }) {
			out = append(out, config.Peer{URL: p.URL, PeerID: p.PeerID, AuthMode: p.AuthMode})
		}
	}
	return out
}

// Servingは、提供するかどうかの実際の値を返す。
func (s *Store) Serving(v Settings) bool {
	if s.Locked() || v.Serve == nil {
		return s.base.Serve
	}
	return *v.Serve
}
