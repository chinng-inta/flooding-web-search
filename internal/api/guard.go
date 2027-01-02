package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/chinng-inta/flooding-web-search/internal/queryguard"
)

// guardは、検索語の保護の設定と、送らずに試す窓口を加える。
func guard(mux *http.ServeMux, g *queryguard.Guard, protect func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("GET /v1/admin/query-guard", protect(func(w http.ResponseWriter, _ *http.Request) {
		jsonResponse(w, 200, g.Current())
	}))
	mux.HandleFunc("PUT /v1/admin/query-guard", protect(func(w http.ResponseWriter, r *http.Request) {
		var s queryguard.Revised
		if e := decode(r, &s); e != nil {
			adminError(w, 400, e)
			return
		}
		saved, e := g.Replace(s)
		if e != nil {
			guardError(w, e)
			return
		}
		jsonResponse(w, 200, saved)
	}))
	mux.HandleFunc("POST /v1/admin/query-guard/check", protect(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query string `json:"query"`
		}
		if e := decode(r, &body); e != nil {
			adminError(w, 400, e)
			return
		}
		jsonResponse(w, 200, CheckQuery(g, body.Query))
	}))
}

// QueryCheckは、検索語を送らずに調べた結果。
type QueryCheck struct {
	Sent     string   `json:"sent_query,omitempty"`
	Replaced bool     `json:"replaced"`
	Blocked  bool     `json:"blocked"`
	Kinds    []string `json:"kinds"`
}

func CheckQuery(g *queryguard.Guard, text string) QueryCheck {
	r, e := g.Apply(text)
	var b *queryguard.Blocked
	if errors.As(e, &b) {
		return QueryCheck{Blocked: true, Kinds: b.Kinds}
	}
	return QueryCheck{Sent: r.Text, Replaced: r.Replaced, Kinds: []string{}}
}

func guardError(w http.ResponseWriter, e error) {
	var save *queryguard.SaveError
	status := 400
	if errors.As(e, &save) {
		status = 500
	} else if errors.Is(e, queryguard.ErrStale) {
		status = 409
	}
	adminError(w, status, e)
}

func decode(r *http.Request, v any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	return d.Decode(v)
}
