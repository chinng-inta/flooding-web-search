// Package webuiは、fwsdが動くPCのブラウザーで開く画面を配る（ADR-0021）。
// 画面を開くには、fws uiが出す1回限りのリンクが要る。Cookieは使わない。
package webui

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"strings"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/crawljob"
	"github.com/chinng-inta/flooding-web-search/internal/node"
	"github.com/chinng-inta/flooding-web-search/internal/peering"
	"github.com/chinng-inta/flooding-web-search/internal/queryguard"
	"github.com/chinng-inta/flooding-web-search/internal/settings"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
)

//go:embed static
var static embed.FS

// Languagesは画面の表示言語。先頭が既定。
var Languages = []string{"en", "ja", "zh-Hans", "ko", "es", "fr", "de", "pt-BR"}

// Prober は接続先を、保存せずに1回だけ確かめる。
type Prober interface {
	Probe(context.Context, config.Peer) transport.DialStatus
}

// Serverは画面と、画面だけが使う窓口。
type Server struct {
	Node     *node.Node
	Settings *settings.Store
	Links    *peering.Manager
	Prober   Prober
	Guard    *queryguard.Guard
	Crawler  *crawljob.Runner
	// Contextは、画面から始めた巡回の寿命。
	Context context.Context

	sessions *sessions
}

// backgroundHeaderは、開いたままの画面が、数秒ごとの更新に付ける。
const backgroundHeader = "X-FWS-Background"

// Issueは、画面を1回だけ開ける符号を作る。
func (s *Server) Issue() string { return s.sessions.issue() }

// 画面は、同じ場所から配るファイルだけを読み込み、文字列をHTMLとして扱わない。
const contentPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; require-trusted-types-for 'script'; trusted-types 'none'"

// Handlerは画面の窓口を返す。先に1回だけ呼ぶ。
func (s *Server) Handler() http.Handler {
	s.sessions = newSessions()
	mux := http.NewServeMux()
	files, e := fs.Sub(static, "static")
	if e != nil {
		panic(e)
	}
	mux.Handle("/", http.FileServerFS(files))
	mux.HandleFunc("POST /api/session", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Code string `json:"code"`
		}
		if !read(w, r, &body) {
			return
		}
		key, ok := s.sessions.open(body.Code)
		if !ok {
			fail(w, http.StatusUnauthorized, "link_expired", nil)
			return
		}
		reply(w, map[string]string{"key": key})
	})
	api := http.NewServeMux()
	s.routes(api)
	mux.Handle("/api/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		// 画面が自分で行う更新は、利用者の操作とみなさない。
		if !ok || !s.sessions.valid(key, r.Header.Get(backgroundHeader) == "") {
			fail(w, http.StatusUnauthorized, "session_expired", nil)
			return
		}
		api.ServeHTTP(w, r)
	}))
	protected := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentPolicy)
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cache-Control", "no-store")
		// 別の名前でこのPCを指すサイト（DNSリバインディング）から使われないようにする。
		if !local(r.Host) {
			http.Error(w, "このPCの127.0.0.1かlocalhostで開いてください / Open this page on 127.0.0.1 or localhost", http.StatusForbidden)
			return
		}
		if site := r.Header.Get("Sec-Fetch-Site"); strings.HasPrefix(r.URL.Path, "/api/") && site != "" && site != "same-origin" {
			http.Error(w, "cross-site", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, config.MaxUIBodyBytes)
		protected.ServeHTTP(w, r)
	})
}

func local(host string) bool {
	if h, _, e := net.SplitHostPort(host); e == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
}

func reply(w http.ResponseWriter, v any) { send(w, http.StatusOK, v) }
func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// failは、画面が説明を選ぶためのcodeと、詳しい理由を返す。
func fail(w http.ResponseWriter, status int, code string, e error) {
	out := map[string]string{"code": code}
	if e != nil {
		out["detail"] = e.Error()
	}
	send(w, status, out)
}

func read(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if e := d.Decode(v); e != nil {
		var large *http.MaxBytesError
		if errors.As(e, &large) {
			fail(w, http.StatusRequestEntityTooLarge, "too_large", nil)
		} else {
			fail(w, http.StatusBadRequest, "invalid_request", nil)
		}
		return false
	}
	return true
}
