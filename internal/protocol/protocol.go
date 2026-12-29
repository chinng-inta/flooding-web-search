package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/urlnorm"
	"github.com/oklog/ulid/v2"
)

const Version = "3.0"

type Role struct {
	Public bool   `json:"public"`
	Serve  bool   `json:"serve"`
	Crawl  bool   `json:"crawl"`
	URL    string `json:"url,omitempty"`
}
type Stats struct {
	LocalHits  int `json:"local_hits"`
	Forwarded  int `json:"forwarded"`
	PushedDown int `json:"pushed_down"`
	Sent       int `json:"sent"`
	Received   int `json:"received"`
	Duplicates int `json:"duplicates"`
	TimedOut   int `json:"timed_out"`
	Failed     int `json:"failed"`
	Rejected   int `json:"rejected"`
	Cancelled  int `json:"cancelled"`
}

func (s *Stats) Add(t Stats) {
	s.LocalHits += t.LocalHits
	s.Forwarded += t.Forwarded
	s.PushedDown += t.PushedDown
	s.Sent += t.Sent
	s.Received += t.Received
	s.Duplicates += t.Duplicates
	s.TimedOut += t.TimedOut
	s.Failed += t.Failed
	s.Rejected += t.Rejected
	s.Cancelled += t.Cancelled
}

type Message struct {
	WireBytes       int           `json:"-"` // 受信フレームの実サイズ。未知フィールドも予算に含める。
	Type            string        `json:"type"`
	ProtocolVersion string        `json:"protocol_version,omitempty"`
	AuthMode        string        `json:"auth_mode,omitempty"`
	PeerID          string        `json:"peer_id,omitempty"`
	Role            Role          `json:"role,omitzero"`
	Nonce           string        `json:"nonce,omitempty"`
	ClientNonce     string        `json:"client_nonce,omitempty"`
	Audience        string        `json:"audience,omitempty"`
	Features        []string      `json:"features,omitempty"`
	Sig             string        `json:"sig,omitempty"`
	QueryID         string        `json:"query_id,omitempty"`
	Q               string        `json:"q,omitempty"`
	TopK            int           `json:"top_k,omitempty"`
	Deadline        time.Time     `json:"deadline,omitzero"`
	RemainingMS     int64         `json:"remaining_ms,omitempty"`
	HopsRemaining   int           `json:"hops_remaining,omitempty"`
	Filters         index.Filters `json:"filters,omitzero"`
	From            string        `json:"from,omitempty"`
	ViaHops         int           `json:"via_hops,omitempty"`
	Hits            []Hit         `json:"hits,omitempty"`
	Manifest        *Manifest     `json:"manifest,omitempty"`
	Stats           Stats         `json:"stats,omitzero"`
}

func Compatible(v string) bool { return v == Version } // MVP は未知のminorも受理しない。
// StampRemainingは送信の直前に、期限までの残り時間を書き込む。
func (m *Message) StampRemaining(now time.Time) {
	if m.Type == "query" && !m.Deadline.IsZero() {
		m.RemainingMS = max(1, m.Deadline.Sub(now).Milliseconds())
	}
}

// LocalizeDeadlineは受信した検索の期限を、自分の時計での時刻に直す（ADR-0013）。
// 送信元の時計で書かれた期限は、通信の遅れとして説明できる範囲でだけ使う。
// 残り時間を送らない旧版の検索では、期限をそのまま使う。
func (m *Message) LocalizeDeadline(now time.Time) {
	if m.Type == "query" && m.RemainingMS > 0 && !m.Deadline.IsZero() {
		latest := time.Duration(min(m.RemainingMS, config.MaxQueryRemaining.Milliseconds())) * time.Millisecond
		earliest := latest - min(config.MaxQueryTransit, latest/4)
		m.Deadline = now.Add(min(max(m.Deadline.Sub(now), earliest), latest))
	}
	m.RemainingMS = 0
}

func (m Message) ValidateQuery() error {
	if m.Type != "query" {
		return fmt.Errorf("queryではありません")
	}
	if _, e := ulid.ParseStrict(m.QueryID); e != nil {
		return fmt.Errorf("query_idはULID必須です")
	}
	if strings.TrimSpace(m.Q) == "" || len(m.Q) > config.MaxQueryTextBytes || m.TopK < 1 || m.TopK > config.MaxTopK || m.HopsRemaining < 0 || m.HopsRemaining > config.MaxHops || m.Deadline.IsZero() {
		return fmt.Errorf("検索要求が不正です")
	}
	// JSONで別の文字に置き換わると、出所ピアが署名する検索条件と食い違う。
	if !validText(m.Q) || !validText(m.Filters.Lang...) || !validText(m.Filters.Categories...) {
		return fmt.Errorf("検索条件に不正なUTF-8があります")
	}
	if len(m.Filters.Lang) > config.MaxFilterItems || len(m.Filters.Categories) > config.MaxFilterItems {
		return fmt.Errorf("フィルタ数上限超過")
	}
	for _, s := range append(append([]string{}, m.Filters.Lang...), m.Filters.Categories...) {
		if len(s) > config.MaxFilterBytes {
			return fmt.Errorf("フィルタ文字数上限超過")
		}
	}
	return nil
}
func (m Message) ValidateResult(l config.Limits) error {
	if m.Type != "result" || m.From == "" || m.ViaHops < 0 || m.ViaHops > config.MaxHops || len(m.Hits) > l.ResultHits {
		return fmt.Errorf("結果が不正です")
	}
	if _, e := identity.ParsePeerID(m.From); e != nil {
		return e
	}
	size := m.WireBytes
	if size == 0 {
		b, e := json.Marshal(m)
		if e != nil {
			return e
		}
		size = len(b)
	}
	if size > l.ResultBytes {
		return fmt.Errorf("結果バイト数上限超過")
	}
	for _, h := range m.Hits {
		if len(h.URL) > config.MaxURLBytes || len(h.CanonicalURL) > config.MaxCanonicalURLBytes || len(h.Title) > config.MaxTitleBytes || len(h.Description) > config.MaxDescriptionBytes || len(h.Lang) > config.MaxLanguageBytes || len(h.Categories) > config.MaxFilterItems {
			return fmt.Errorf("ヒットのメタデータ上限超過")
		}
		for _, category := range h.Categories {
			if len(category) > config.MaxFilterBytes || !strings.HasPrefix(category, "/") {
				return fmt.Errorf("ヒットのカテゴリが不正です")
			}
		}
		if h.Rank < 1 || h.Rank > config.MaxTopK || urlnorm.CheckWire(h.URL) != nil {
			return fmt.Errorf("ヒットが不正です")
		}
		if h.CanonicalURL != "" && urlnorm.CheckWire(h.CanonicalURL) != nil {
			return fmt.Errorf("canonical_urlが不正です")
		}
	}
	return nil
}
