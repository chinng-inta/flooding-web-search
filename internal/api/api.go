package api

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/node"
	"github.com/chinng-inta/flooding-web-search/internal/queryguard"
	"github.com/chinng-inta/flooding-web-search/internal/transport"
	"github.com/chinng-inta/flooding-web-search/taxonomy"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// openAPIは検索に使う窓口の定義。管理操作は載せない。
//
//go:embed openapi.json
var openAPI []byte

// Optionsは、nodeの外にある状態をAPIへ渡す。ゼロ値でも動く。
type Options struct {
	// NotReadyは、nodeと索引以外で検索を受けられない理由を返す。
	NotReady func() []string
	// Tokenは管理操作の合言葉。空なら管理操作を受け付けない。
	Token string
	// Certificateは自分で終端するTLS証明書の状態を返す。使わなければnilを返す。
	Certificate func() *Certificate
	// Guardは検索語の保護の設定。nilなら設定の窓口を出さない。
	Guard *queryguard.Guard
	// UILinkは画面を1回だけ開けるリンクを作る。画面が無効ならnil。
	UILink func() string
}

// Certificateは状態一覧に載せる証明書の状態。
type Certificate struct {
	State string `json:"state"`
	transport.CertificateStatus
}

// notReadyは検索を受けられない理由を返す。空なら使える状態。
func notReady(ctx context.Context, n *node.Node, o Options) []string {
	reasons := []string{}
	if n.Stopping() {
		reasons = append(reasons, "shutting_down")
	}
	if n.Index != nil {
		ctx, cancel := context.WithTimeout(ctx, config.ReadyCheckTimeout)
		defer cancel()
		if _, e := n.Index.Stats(ctx); e != nil {
			reasons = append(reasons, "index_unavailable")
		}
	}
	if o.NotReady != nil {
		reasons = append(reasons, o.NotReady()...)
	}
	return reasons
}

func Handler(n *node.Node, o Options) http.Handler {
	mux := http.NewServeMux()
	// livenessは、索引や接続に触れずに答える。
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 200, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		reasons := notReady(r.Context(), n, o)
		if len(reasons) > 0 {
			jsonResponse(w, 503, map[string]any{"status": "not_ready", "reasons": reasons})
			return
		}
		jsonResponse(w, 200, map[string]any{"status": "ready", "reasons": reasons})
	})
	admin(mux, n, o)
	mux.Handle("GET /metrics", promhttp.HandlerFor(n.Metrics.Registry, promhttp.HandlerOpts{}))
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 200, map[string]interface{}{"peer_id": n.PeerID, "public": n.Config.Public, "serve": n.Serving(), "connections": n.Connections()})
	})
	mux.HandleFunc("GET /v1/search", func(w http.ResponseWriter, r *http.Request) {
		v := r.URL.Query()
		o := node.Options{TopK: n.Config.Limits.TopK, Hops: n.Config.Limits.Hops, Timeout: n.Config.Limits.Timeout}
		var err error
		if v.Has("top_k") {
			o.TopK, err = strconv.Atoi(v.Get("top_k"))
			if err != nil || o.TopK < 1 {
				searchError(w, 400, errors.New("top_kが不正です"))
				return
			}
		}
		if v.Has("hops_remaining") {
			o.Hops, err = strconv.Atoi(v.Get("hops_remaining"))
			if err != nil {
				searchError(w, 400, errors.New("hops_remainingが不正です"))
				return
			}
		}
		if v.Has("timeout") {
			o.Timeout, err = time.ParseDuration(v.Get("timeout"))
			if err != nil || o.Timeout <= 0 {
				searchError(w, 400, errors.New("timeoutが不正です"))
				return
			}
		}
		o.Filters.Lang = v["lang"]
		o.Filters.Categories = v["category"]
		resp, err := n.Search(r.Context(), v.Get("q"), o)
		if err != nil {
			var blocked *queryguard.Blocked
			if errors.As(err, &blocked) {
				jsonResponse(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error(), "code": "query_blocked", "kinds": blocked.Kinds})
				return
			}
			status := 400
			if errors.Is(err, node.ErrBusy) {
				status = 429
			}
			if errors.Is(err, node.ErrStopped) {
				status = 503
			}
			searchError(w, status, err)
			return
		}
		jsonResponse(w, 200, resp)
	})
	mux.HandleFunc("GET /v1/categories", func(w http.ResponseWriter, r *http.Request) { jsonResponse(w, 200, taxonomy.Load()) })
	mux.HandleFunc("GET /v1/openapi.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(openAPI)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, e := net.SplitHostPort(host); e == nil {
			host = h
		}
		ip := net.ParseIP(strings.Trim(host, "[]"))
		if ip == nil || !ip.IsLoopback() {
			http.Error(w, "HostはループバックIP限定です", 403)
			return
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "none" && site != "same-origin" {
			http.Error(w, "クロスサイト要求は許可されていません", 403)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || u.Scheme != "http" || u.Host != r.Host || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
				http.Error(w, "Originが不正です", 403)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

// searchErrorは、プログラムが対応を決めるためのcodeを、人が読むerrorに添える。
func searchError(w http.ResponseWriter, status int, e error) {
	code := "invalid_request"
	switch status {
	case http.StatusTooManyRequests:
		code = "busy"
	case http.StatusServiceUnavailable:
		code = "shutting_down"
	}
	jsonResponse(w, status, map[string]string{"error": e.Error(), "code": code})
}
func jsonResponse(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Serveはctxが終わると、応答中の要求を書き終えてから戻る。
func Serve(ctx context.Context, addr string, n *node.Node, o Options) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("APIはループバックIP限定です")
	}
	s := &http.Server{Addr: addr, Handler: Handler(n, o), ReadHeaderTimeout: config.HTTPHeaderTimeout, IdleTimeout: config.HTTPIdleTimeout, MaxHeaderBytes: 16 << 10}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		<-ctx.Done()
		ctx, cancel := context.WithTimeout(context.Background(), config.ShutdownTimeout)
		defer cancel()
		s.Shutdown(ctx)
	}()
	err = s.ListenAndServe()
	if err == http.ErrServerClosed {
		// ListenAndServeはShutdownの開始時に戻る。応答を書き終えるまで待つ。
		<-finished
		return nil
	}
	return err
}
