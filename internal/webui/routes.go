package webui

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/node"
	"github.com/chinng-inta/flooding-web-search/internal/queryguard"
	"github.com/chinng-inta/flooding-web-search/internal/relays"
	"github.com/chinng-inta/flooding-web-search/internal/settings"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/chinng-inta/flooding-web-search/internal/version"
	"github.com/chinng-inta/flooding-web-search/taxonomy"
)

type peerView struct {
	// Officialは公式の一覧での名前。一覧になければ空。
	Official string `json:"official,omitempty"`
	Role     string `json:"role,omitempty"`
	// Sourceは、official、config、addedのどれか。
	Source   string `json:"source"`
	URL      string `json:"url"`
	PeerID   string `json:"peer_id"`
	AuthMode string `json:"auth_mode"`
	Selected bool   `json:"selected"`
	// Keyは、ok、mismatch（公式の一覧と違う）、missing（照合していない）のどれか。
	Key           string     `json:"key"`
	State         string     `json:"state,omitempty"`
	Reason        string     `json:"reason,omitempty"`
	Detail        string     `json:"detail,omitempty"`
	RemoteVersion string     `json:"remote_version,omitempty"`
	RetryAt       *time.Time `json:"retry_at,omitempty"`
	Updating      bool       `json:"updating,omitempty"`
}

func stamp(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// peersは、公式の一覧、設定ファイル、画面で足した接続先を、重ねずに並べる。
func (s *Server) peers(v settings.Settings) []peerView {
	out := []peerView{}
	find := func(url string) *peerView {
		for i := range out {
			if out[i].URL == url {
				return &out[i]
			}
		}
		return nil
	}
	if !s.Settings.Locked() {
		for _, r := range relays.All() {
			out = append(out, peerView{Official: r.ID, Role: r.Role, Source: "official", URL: r.URL, PeerID: r.PeerID, AuthMode: r.AuthMode, Key: "ok"})
		}
	}
	for _, p := range s.Settings.Base().Peers {
		mode := p.AuthMode
		if mode == "" {
			mode = config.AuthTLS
		}
		x := find(p.URL)
		if x == nil {
			out = append(out, peerView{Source: "config", URL: p.URL, PeerID: p.PeerID, AuthMode: mode, Key: "ok"})
			x = &out[len(out)-1]
		} else if p.PeerID != x.PeerID && p.PeerID != "" {
			x.Key, x.PeerID = "mismatch", p.PeerID
		}
		x.AuthMode = mode
		if p.PeerID == "" {
			x.Key, x.PeerID = "missing", ""
		}
	}
	for _, p := range v.AddedPeers {
		if find(p.URL) == nil {
			out = append(out, peerView{Source: "added", URL: p.URL, PeerID: p.PeerID, AuthMode: p.AuthMode, Key: "ok"})
		}
	}
	for _, l := range s.Links.Links() {
		x := find(l.Peer.URL)
		if x == nil {
			continue
		}
		x.Selected, x.State, x.Reason, x.Detail = true, string(l.Status.State), l.Status.Reason, l.Status.Detail
		x.RemoteVersion, x.RetryAt, x.Updating = l.Status.RemoteVersion, stamp(l.Status.Retry), l.Updating
	}
	return out
}

func (s *Server) state(ctx context.Context) map[string]any {
	v := s.Settings.Get()
	language := v.Language
	if language == "" {
		language = Languages[0]
	}
	out := map[string]any{
		"peer_id": s.Node.PeerID, "version": version.String(), "source": version.Source(), "public": s.Settings.Locked(),
		"language": language, "connections": s.Node.Connections(), "peers": s.peers(v), "changed": len(v.RemovedPeers)+len(v.AddedPeers) > 0 || v.Serve != nil,
		"serve": s.Node.Serving(), "auto_ingest": v.Crawler.AutoIngest, "max_peers": s.Settings.Base().Limits.OutboundConnections,
	}
	if s.Node.Index != nil {
		if stats, e := s.Node.Index.Stats(ctx); e == nil {
			out["documents"] = stats.Documents
		}
	}
	return out
}

var (
	// 確認していないものが公開される前に、利用者の確認が要ることを表す。
	errConfirmServe = errors.New("提供を始める確認が要ります")
	errConfirmAuto  = errors.New("確認を省いて公開する確認が要ります")
	// errStaleは、画面が見ている間に、ほかで設定が変わったことを表す。
	errStale = errors.New("設定が、ほかで変わりました")
)

// updateは設定を変えて保存する。公開ピアでは、表示言語のほかは変えられない。
func (s *Server) update(w http.ResponseWriter, r *http.Request, change func(*settings.Settings) error, applied func(settings.Settings)) bool {
	if _, e := s.Settings.Update(change, applied); e != nil {
		var p *settings.Problem
		var save *settings.SaveError
		switch {
		case errors.Is(e, errConfirmServe):
			fail(w, http.StatusConflict, "confirm_serve", nil)
		case errors.Is(e, errConfirmAuto):
			fail(w, http.StatusConflict, "confirm_auto", nil)
		case errors.Is(e, errStale):
			fail(w, http.StatusConflict, "settings_changed", nil)
		case errors.As(e, &p):
			fail(w, http.StatusBadRequest, p.Code, e)
		case errors.As(e, &save):
			slog.Error("画面で変えた設定を保存できない", "error", e, "peer_id", s.Node.PeerID, "query_id", "", "hops_remaining", 0)
			fail(w, http.StatusInternalServerError, "save_failed", e)
		default:
			fail(w, http.StatusBadRequest, "invalid_request", e)
		}
		return false
	}
	return true
}

// confirmedは、提供を始める前に、画面が見せて確かめた内容。
type confirmed struct {
	Confirm bool `json:"confirm"`
	// AutoIngestは、集めたページが確認なしで公開されることも見せたか。
	AutoIngest bool `json:"auto_ingest"`
}

func (c confirmed) ok(v settings.Settings) bool {
	return c.Confirm && (c.AutoIngest || !v.Crawler.AutoIngest)
}

func (s *Server) applyPeers(v settings.Settings) { s.Links.Set(s.Settings.Peers(v)) }
func (s *Server) applyServe(v settings.Settings) {
	if serve := s.Settings.Serving(v); serve != s.Node.Serving() {
		// 先に自分の応答を切り替え、止めるときはその場で結果を出さなくする。
		s.Node.SetServe(serve)
		s.Links.SetServe(serve)
	}
}

func (s *Server) routes(mux *http.ServeMux) {
	// editは、公開ピアでは断る窓口。
	edit := func(pattern string, h http.HandlerFunc) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if s.Settings.Locked() {
				fail(w, http.StatusConflict, "public_peer", nil)
				return
			}
			h(w, r)
		})
	}
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) { reply(w, s.state(r.Context())) })
	mux.HandleFunc("DELETE /api/session", func(w http.ResponseWriter, r *http.Request) {
		s.sessions.close(r.Header.Get("Authorization")[len("Bearer "):])
		reply(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("PUT /api/language", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Language string `json:"language"`
		}
		if !read(w, r, &body) {
			return
		}
		if !slices.Contains(Languages, body.Language) {
			fail(w, http.StatusBadRequest, "invalid_request", nil)
			return
		}
		if s.update(w, r, func(v *settings.Settings) error { v.Language = body.Language; return nil }, nil) {
			reply(w, s.state(r.Context()))
		}
	})

	edit("PUT /api/peers", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Changes map[string]bool `json:"changes"` // URLごとの、つなぐかどうか。変えないものは書かない
		}
		if !read(w, r, &body) {
			return
		}
		ok := s.update(w, r, func(v *settings.Settings) error { return s.selectPeers(v, body.Changes) }, s.applyPeers)
		if ok {
			reply(w, s.state(r.Context()))
		}
	})
	edit("POST /api/peers", func(w http.ResponseWriter, r *http.Request) {
		var body settings.Peer
		if !read(w, r, &body) {
			return
		}
		if !portOK(body.URL) {
			fail(w, http.StatusBadRequest, "peer_invalid", nil)
			return
		}
		body.Off = false
		ok := s.update(w, r, func(v *settings.Settings) error {
			for _, p := range s.peers(*v) {
				if p.URL == body.URL || p.PeerID == body.PeerID {
					return &settings.Problem{Code: "peer_duplicate", Err: errors.New("すでに一覧にあります")}
				}
			}
			v.AddedPeers = append(v.AddedPeers, body)
			return nil
		}, s.applyPeers)
		if ok {
			reply(w, s.state(r.Context()))
		}
	})
	edit("DELETE /api/peers", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			URL string `json:"url"`
		}
		if !read(w, r, &body) {
			return
		}
		ok := s.update(w, r, func(v *settings.Settings) error {
			v.AddedPeers = slices.DeleteFunc(v.AddedPeers, func(p settings.Peer) bool { return p.URL == body.URL })
			return nil
		}, s.applyPeers)
		if ok {
			reply(w, s.state(r.Context()))
		}
	})
	edit("POST /api/peers/probe", func(w http.ResponseWriter, r *http.Request) {
		var body settings.Peer
		if !read(w, r, &body) {
			return
		}
		if body.PeerID == "" || !portOK(body.URL) {
			fail(w, http.StatusBadRequest, "peer_invalid", nil)
			return
		}
		got := s.Prober.Probe(r.Context(), config.Peer{URL: body.URL, PeerID: body.PeerID, AuthMode: body.AuthMode})
		reply(w, map[string]any{"ok": got.State == transport.DialConnected, "reason": got.Reason, "remote_version": got.RemoteVersion})
	})
	edit("POST /api/settings/reset", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			confirmed
		}
		if !read(w, r, &body) {
			return
		}
		ok := s.update(w, r, func(v *settings.Settings) error {
			before := s.Settings.Serving(*v)
			v.RemovedPeers, v.AddedPeers, v.Serve = nil, nil, nil
			// 止めている間に加えたページまで、気付かないうちに提供しない。
			if !before && s.Settings.Serving(*v) && !body.ok(*v) {
				return errConfirmServe
			}
			return nil
		}, func(v settings.Settings) { s.applyPeers(v); s.applyServe(v) })
		if ok {
			reply(w, s.state(r.Context()))
		}
	})
	edit("PUT /api/serve", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Serve bool `json:"serve"`
			confirmed
		}
		if !read(w, r, &body) {
			return
		}
		ok := s.update(w, r, func(v *settings.Settings) error {
			if body.Serve && !body.ok(*v) {
				return errConfirmServe
			}
			v.Serve = &body.Serve
			return nil
		}, s.applyServe)
		if ok {
			reply(w, s.state(r.Context()))
		}
	})

	mux.HandleFunc("GET /api/guard", func(w http.ResponseWriter, r *http.Request) { s.replyGuard(w) })
	mux.HandleFunc("PUT /api/guard", func(w http.ResponseWriter, r *http.Request) {
		var body queryguard.Revised
		if !read(w, r, &body) {
			return
		}
		if _, e := s.Guard.Replace(body); e != nil {
			if errors.Is(e, queryguard.ErrStale) {
				fail(w, http.StatusConflict, "settings_changed", nil)
				return
			}
			var save *queryguard.SaveError
			if errors.As(e, &save) {
				fail(w, http.StatusInternalServerError, "save_failed", e)
			} else {
				fail(w, http.StatusBadRequest, "guard_invalid", e)
			}
			return
		}
		s.replyGuard(w)
	})
	mux.HandleFunc("GET /api/categories", func(w http.ResponseWriter, r *http.Request) { reply(w, taxonomy.Load().Paths()) })
	mux.HandleFunc("POST /api/search", s.search)
	s.crawlerRoutes(mux, edit)
}

// selectPeersは、選んだ接続先だけにつなぐ差分を作る。
// portOKは、番号を書いた接続先なら、つなげる範囲かを返す。起動時には調べない。保存済みの誤りで起動できなくなるより、画面から消せる方がよい。
func portOK(raw string) bool {
	u, e := url.Parse(raw)
	if e != nil || u.Port() == "" {
		return e == nil
	}
	n, e := strconv.Atoi(u.Port())
	return e == nil && n >= 1 && n <= 65535
}

// selectPeersは、changesにある接続先だけを変える。
// 画面の選択をまとめて受け取ると、ほかの画面で外した接続先に、もう一度つないでしまう。
func (s *Server) selectPeers(v *settings.Settings, changes map[string]bool) error {
	known, current := s.peers(*v), s.Settings.Peers(*v)
	for url := range changes {
		if !slices.ContainsFunc(known, func(p peerView) bool { return p.URL == url }) {
			return &settings.Problem{Code: "peer_invalid", Err: errors.New("一覧にない接続先です")}
		}
	}
	next, removed := []settings.Peer{}, []string{}
	for _, p := range known {
		on, changed := changes[p.URL]
		if !changed {
			on = slices.ContainsFunc(current, func(q config.Peer) bool { return q.URL == p.URL })
		}
		inConfig := slices.ContainsFunc(s.Settings.Base().Peers, func(q config.Peer) bool { return q.URL == p.URL })
		switch {
		case inConfig && !on:
			removed = append(removed, p.URL)
		case !inConfig && (on || p.Source == "added"):
			next = append(next, settings.Peer{URL: p.URL, PeerID: p.PeerID, AuthMode: p.AuthMode, Off: !on})
		}
	}
	v.AddedPeers, v.RemovedPeers = next, removed
	return nil
}

func (s *Server) replyGuard(w http.ResponseWriter) {
	v := s.Guard.Current()
	kinds := []string{}
	for _, p := range queryguard.Patterns {
		kinds = append(kinds, p.Kind)
	}
	reply(w, map[string]any{"words": v.Words, "allow": v.Allow, "stop": v.Stop, "revision": v.Revision, "kinds": kinds})
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Query    string `json:"query"`
		Lang     string `json:"lang"`
		Category string `json:"category"`
		// Localは、画面が「自分の索引だけを検索する」と見せていたときに付く。
		Local bool `json:"local"`
	}
	if !read(w, r, &body) {
		return
	}
	o := node.Options{Hops: s.Node.Config.Limits.Hops, LocalOnly: body.Local}
	if body.Lang != "" {
		o.Filters.Lang = []string{body.Lang}
	}
	if body.Category != "" {
		o.Filters.Categories = []string{body.Category}
	}
	resp, e := s.Node.Search(r.Context(), body.Query, o)
	var blocked *queryguard.Blocked
	switch {
	case e == nil:
		reply(w, resp)
	case errors.As(e, &blocked):
		send(w, http.StatusUnprocessableEntity, map[string]any{"code": "query_blocked", "kinds": blocked.Kinds})
	case errors.Is(e, node.ErrBusy):
		fail(w, http.StatusTooManyRequests, "busy", nil)
	case errors.Is(e, node.ErrStopped):
		fail(w, http.StatusServiceUnavailable, "shutting_down", nil)
	default:
		fail(w, http.StatusBadRequest, "invalid_query", nil)
	}
}
