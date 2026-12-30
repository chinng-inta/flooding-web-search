package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// connectは、応答を差し替えられるfwsdの代わりにつないだMCPクライアントを返す。
func connect(t *testing.T, h http.HandlerFunc) *mcp.ClientSession {
	t.Helper()
	api := httptest.NewServer(h)
	t.Cleanup(api.Close)
	return connectTo(t, api.URL)
}

func connectTo(t *testing.T, endpoint string) *mcp.ClientSession {
	t.Helper()
	s, e := New(endpoint, http.DefaultClient)
	if e != nil {
		t.Fatal(e)
	}
	ct, st := mcp.NewInMemoryTransports()
	ss, e := s.Connect(context.Background(), st, nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { ss.Close() })
	cs, e := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(context.Background(), ct, nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args any) (*mcp.CallToolResult, string) {
	t.Helper()
	r, e := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if e != nil {
		t.Fatal(e)
	}
	if len(r.Content) != 1 {
		t.Fatalf("%+v", r)
	}
	return r, r.Content[0].(*mcp.TextContent).Text
}

func TestToolsDeclareReadOnlyAndLimits(t *testing.T) {
	cs := connect(t, func(http.ResponseWriter, *http.Request) {})
	r, e := cs.ListTools(context.Background(), nil)
	if e != nil || len(r.Tools) != 2 {
		t.Fatal(r, e)
	}
	for _, tool := range r.Tools {
		if !tool.Annotations.ReadOnlyHint || tool.OutputSchema == nil {
			t.Fatalf("%+v", tool)
		}
		if tool.Name == "search" {
			b, _ := json.Marshal(tool.InputSchema)
			for _, want := range []string{`"maximum":50`, `"minimum":1`, `"required":["query"]`} {
				if !strings.Contains(string(b), want) {
					t.Fatalf("%sがない: %s", want, b)
				}
			}
		}
	}
}

func TestSearchPassesConditionsAndTrimsHits(t *testing.T) {
	var got url.Values
	cs := connect(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		json.NewEncoder(w).Encode(map[string]any{"partial": true, "missing_hits": 2, "hits": []any{map[string]any{
			"url": "https://e.test/a", "title": "題名", "description": strings.Repeat("あ", 2000), "score": 1, "rank": 1, "peer_id": "ed25519:x",
			"sources": []any{map[string]any{"peer_id": "ed25519:x", "trusted": false}, map[string]any{"peer_id": "ed25519:y", "trusted": true}},
		}}})
	})
	r, text := call(t, cs, "search", map[string]any{"query": "分散 検索&x=1", "lang": []string{"ja", "en"}, "categories": []string{"/Technology"}})
	if r.IsError {
		t.Fatal(text)
	}
	if got.Get("q") != "分散 検索&x=1" || len(got["lang"]) != 2 || got.Get("category") != "/Technology" || got.Get("top_k") != "10" || got.Has("hops_remaining") {
		t.Fatal(got)
	}
	var out searchOutput
	if e := json.Unmarshal([]byte(text), &out); e != nil {
		t.Fatal(e)
	}
	if !out.Partial || out.MissingHits != 2 || len(out.Hits) != 1 || !out.Hits[0].Trusted || len([]rune(out.Hits[0].Description)) != maxDescriptionRunes+1 {
		t.Fatalf("%+v", out)
	}
	if strings.Contains(text, "score") {
		t.Fatal(text)
	}
}

func TestZeroHitsIsAnArray(t *testing.T) {
	cs := connect(t, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`{"hits":null}`)) })
	if r, text := call(t, cs, "search", map[string]any{"query": "x", "top_k": 50}); r.IsError || !strings.Contains(text, `"hits":[]`) {
		t.Fatal(text)
	}
}

func TestInvalidArgumentsNeverReachTheNetwork(t *testing.T) {
	calls := 0
	cs := connect(t, func(http.ResponseWriter, *http.Request) { calls++ })
	for _, args := range []map[string]any{{}, {"query": ""}, {"query": "x", "top_k": 51}, {"query": "x", "top_k": 0}, {"query": "x", "unknown": 1}, {"query": strings.Repeat("あ", 1366)}} {
		r, e := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "search", Arguments: args})
		if e == nil && !r.IsError {
			t.Fatalf("受け付けた: %v", args)
		}
	}
	if calls != 0 {
		t.Fatal(calls)
	}
}

func TestFailuresAreToolErrorsWithoutTheQuery(t *testing.T) {
	for _, tc := range []struct {
		status     int
		body, want string
	}{
		{429, `{"error":"x","code":"busy"}`, "混み合って"}, {503, `{}`, "停止処理中"},
		{400, `{"error":"検索条件に不正なUTF-8があります"}`, "不正なUTF-8"}, {403, "forbidden", "HTTP 403"}, {200, "<html>", "解釈できません"},
	} {
		cs := connect(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tc.status); w.Write([]byte(tc.body)) })
		if r, text := call(t, cs, "search", map[string]any{"query": "himitsu"}); !r.IsError || !strings.Contains(text, tc.want) {
			t.Fatalf("%d: %v %s", tc.status, r.IsError, text)
		}
	}
	gone := httptest.NewServer(nil)
	gone.Close()
	if r, text := call(t, connectTo(t, gone.URL), "search", map[string]any{"query": "himitsu"}); !r.IsError || strings.Contains(text, "himitsu") || !strings.Contains(text, "接続できません") {
		t.Fatal(text)
	}
}

func TestListCategories(t *testing.T) {
	cs := connect(t, func(http.ResponseWriter, *http.Request) { t.Error("通信した") })
	r, text := call(t, cs, "list_categories", nil)
	if r.IsError || !strings.Contains(text, `"/Technology/AI"`) || strings.Index(text, `"/Arts"`) > strings.Index(text, `"/World"`) {
		t.Fatal(text)
	}
}
