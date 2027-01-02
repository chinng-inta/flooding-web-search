package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/node"
	"github.com/chinng-inta/flooding-web-search/internal/protocol"
	"github.com/chinng-inta/flooding-web-search/internal/record"
	"github.com/chinng-inta/flooding-web-search/internal/version"
)

// adminは管理操作を加える。ループバック限定に加えて合言葉を求め、
// 同じホストのプロキシや、ネットワークを共有する別のプログラムからは使えないようにする。
func admin(mux *http.ServeMux, n *node.Node, o Options) {
	protect := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if o.Token == "" {
				jsonResponse(w, 503, map[string]string{"error": "管理操作は無効です。起動時のログを確認してください"})
				return
			}
			got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(o.Token)) != 1 {
				jsonResponse(w, 401, map[string]string{"error": "管理用の合言葉が必要です"})
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, config.MaxAdminBodyBytes)
			h(w, r)
		}
	}
	if o.Guard != nil {
		guard(mux, o.Guard, protect)
	}
	if o.UILink != nil {
		mux.HandleFunc("POST /v1/admin/ui-link", protect(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			jsonResponse(w, 200, map[string]string{"url": o.UILink()})
		}))
	}
	started := time.Now().UTC()
	mux.HandleFunc("GET /v1/admin/status", protect(func(w http.ResponseWriter, r *http.Request) {
		reasons := notReady(r.Context(), n, o)
		out := map[string]any{
			"peer_id": n.PeerID, "public": n.Config.Public, "serve": n.Serving(),
			"version":    map[string]string{"software": version.String(), "source": version.Source(), "protocol": protocol.Version, "go": runtime.Version()},
			"started_at": started, "ready": len(reasons) == 0, "not_ready_reasons": reasons,
			"peers": n.Peers(), "rejections": n.Rejections(),
		}
		if n.Index != nil {
			if s, e := n.Index.Stats(r.Context()); e == nil {
				out["documents"] = s.Documents
			}
		}
		if o.Certificate != nil {
			if c := o.Certificate(); c != nil {
				out["certificate"] = c
			}
		}
		jsonResponse(w, 200, out)
	}))
	mux.HandleFunc("POST /v1/admin/records", protect(func(w http.ResponseWriter, r *http.Request) {
		recs, e := record.ReadJSONL(r.Body)
		if e != nil {
			adminError(w, 400, e)
			return
		}
		recs, excluded, enabled := n.FilterExcluded(recs)
		change, e := n.Upsert(r.Context(), recs)
		if e != nil {
			adminError(w, 500, e)
			return
		}
		slog.Info("稼働中の索引に投入", "records", len(recs), "excluded", excluded, "documents", change.Documents, "counted", change.Counted, "peer_id", n.PeerID, "query_id", "", "hops_remaining", 0)
		out := map[string]any{"records": len(recs), "peer_id": n.PeerID}
		if change.Counted {
			out["documents"] = change.Documents
		}
		if enabled {
			out["excluded"] = excluded
		}
		jsonResponse(w, 200, out)
	}))
	mux.HandleFunc("POST /v1/admin/records/delete", protect(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			URLs []string `json:"urls"`
		}
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		e := d.Decode(&body)
		if e == nil && len(body.URLs) == 0 {
			e = errors.New("urlsは必須です")
		}
		for i := 0; e == nil && i < len(body.URLs); i++ {
			e = record.HTTPURL(body.URLs[i])
		}
		if e != nil {
			adminError(w, 400, e)
			return
		}
		change, e := n.Delete(r.Context(), body.URLs)
		if e != nil {
			adminError(w, 500, e)
			return
		}
		slog.Info("稼働中の索引から削除", "requested", len(body.URLs), "removed", change.Removed, "documents", change.Documents, "counted", change.Counted, "peer_id", n.PeerID, "query_id", "", "hops_remaining", 0)
		out := map[string]any{"records": len(body.URLs), "peer_id": n.PeerID}
		if change.Counted {
			out["removed"], out["documents"] = change.Removed, change.Documents
		}
		jsonResponse(w, 200, out)
	}))
}

func adminError(w http.ResponseWriter, status int, e error) {
	var large *http.MaxBytesError
	switch {
	case errors.As(e, &large):
		status = 413
	case errors.Is(e, node.ErrStopped) || errors.Is(e, context.Canceled):
		status = 503
	case errors.Is(e, node.ErrNoIndex):
		status = 409
	}
	jsonResponse(w, status, map[string]string{"error": e.Error()})
}
