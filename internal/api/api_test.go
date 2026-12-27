package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/index"
	"github.com/chinng-inta/flooding-web-search/internal/node"
)

func TestSearchParameterValidationAndEmptyLocalResponse(t *testing.T) {
	id, _ := identity.Generate()
	n := node.New(context.Background(), config.Defaults(), id, nil)
	defer n.Close()
	h := Handler(n, Options{})
	for _, path := range []string{"/v1/search?q=x&top_k=0", "/v1/search?q=x&hops_remaining=4", "/v1/search?q=x&timeout=0s", "/v1/search?q=x&timeout=4s", "/v1/search"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1"+path, nil))
		if w.Code != 400 {
			t.Fatalf("%s => %d", path, w.Code)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1/v1/search?q=x&hops_remaining=0", nil))
	var r node.Response
	if e := json.Unmarshal(w.Body.Bytes(), &r); e != nil {
		t.Fatal(e)
	}
	if w.Code != 200 || !r.Complete || r.Partial || r.Hits == nil {
		t.Fatalf("レスポンス: %s", w.Body.String())
	}
}

func TestHostOriginAndFetchSiteGuards(t *testing.T) {
	id, _ := identity.Generate()
	n := node.New(context.Background(), config.Defaults(), id, nil)
	defer n.Close()
	h := Handler(n, Options{})
	for _, tc := range []struct {
		host, origin, site string
		want               int
	}{
		{"attacker.test:8080", "", "", 403}, {"localhost:8080", "", "", 403},
		{"127.0.0.1:8080", "https://attacker.test", "", 403}, {"127.0.0.1:8080", "null", "", 403},
		{"127.0.0.1:8080", "", "cross-site", 403}, {"127.0.0.1:8080", "http://127.0.0.1:8080", "same-origin", 200},
		{"[::1]:8080", "", "", 200},
	} {
		r := httptest.NewRequest("GET", "http://127.0.0.1:8080/v1/status", nil)
		r.Host = tc.host
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Sec-Fetch-Site", tc.site)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("%+v => %d", tc, w.Code)
		}
	}
	n.Config.Limits.CacheCapacity = 1
	for i, want := range []int{200, 429} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1/v1/search?q=x", nil))
		if w.Code != want {
			t.Fatalf("request %d: %d", i, w.Code)
		}
	}
	n.Close()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1/v1/search?q=x", nil))
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
}

type brokenIndex struct{ index.Index }

func (brokenIndex) Stats(context.Context) (index.Stats, error) {
	return index.Stats{}, errors.New("closed")
}

func TestLivenessAndReadinessAreSeparate(t *testing.T) {
	id, _ := identity.Generate()
	n := node.New(context.Background(), config.Defaults(), id, nil)
	defer n.Close()
	var reasons []string
	h := Handler(n, Options{NotReady: func() []string { return reasons }})
	expect := func(path string, code int, text string) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1"+path, nil))
		if w.Code != code || !strings.Contains(w.Body.String(), text) {
			t.Fatalf("%s => %d %s", path, w.Code, w.Body)
		}
	}
	expect("/healthz", 200, "ok")
	expect("/readyz", 200, `"ready"`)
	reasons = []string{"not_listening"}
	expect("/readyz", 503, "not_listening")
	reasons = nil
	n.Index = brokenIndex{}
	expect("/readyz", 503, "index_unavailable")
	expect("/healthz", 200, "ok")
}
