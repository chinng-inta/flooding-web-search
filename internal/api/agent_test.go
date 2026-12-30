package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/merge"
	"github.com/chinng-inta/flooding-web-search/internal/node"
	"github.com/chinng-inta/flooding-web-search/taxonomy"
)

func TestSearchErrorCodes(t *testing.T) {
	id, _ := identity.Generate()
	n := node.New(context.Background(), config.Defaults(), id, nil)
	h := Handler(n, Options{})
	check := func(path string, status int, code string) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1"+path, nil))
		var got map[string]string
		if e := json.Unmarshal(w.Body.Bytes(), &got); e != nil || w.Code != status || got["code"] != code || got["error"] == "" {
			t.Fatalf("%s => %d %s", path, w.Code, w.Body)
		}
	}
	for _, q := range []string{"", "?q=x&top_k=0", "?q=x&top_k=51", "?q=x&timeout=x", "?q=x&hops_remaining=x"} {
		check("/v1/search"+q, 400, "invalid_request")
	}
	n.Close()
	check("/v1/search?q=x", 503, "shutting_down")
}

// 定義が実際の窓口と応答の項目から離れないようにする。
func TestOpenAPIMatchesHandlerAndTypes(t *testing.T) {
	id, _ := identity.Generate()
	n := node.New(context.Background(), config.Defaults(), id, nil)
	defer n.Close()
	h := Handler(n, Options{})
	get := func(path string) []byte {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1"+path, nil))
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("%s => %d %s", path, w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	type object struct {
		Properties map[string]any `json:"properties"`
	}
	var spec struct {
		Paths      map[string]any `json:"paths"`
		Components struct {
			Schemas map[string]object `json:"schemas"`
		} `json:"components"`
	}
	if e := json.Unmarshal(get("/v1/openapi.json"), &spec); e != nil {
		t.Fatal(e)
	}
	for path := range spec.Paths {
		if path == "/v1/search" {
			path += "?q=x&hops_remaining=0"
		}
		get(path)
	}
	for name, v := range map[string]any{"SearchResponse": node.Response{}, "Hit": merge.Hit{}} {
		want, got := fields(reflect.TypeOf(v)), []string{}
		for k := range spec.Components.Schemas[name].Properties {
			got = append(got, k)
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(want, got) {
			t.Fatalf("%s: 応答 %v 定義 %v", name, want, got)
		}
	}
	var c taxonomy.Taxonomy
	if e := json.Unmarshal(get("/v1/categories"), &c); e != nil || c.Categories["/Technology/AI"] == "" || c.Version == "" {
		t.Fatal(c, e)
	}
}

func fields(t reflect.Type) []string {
	var out []string
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous {
			out = append(out, fields(f.Type)...)
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		out = append(out, name)
	}
	return out
}
