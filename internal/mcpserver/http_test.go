package mcpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func remote(t *testing.T, token string) *httptest.Server {
	t.Helper()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"hits":[{"url":"https://e.test/","title":"` + r.URL.Query().Get("q") + `","peer_id":"p"}]}`))
	}))
	t.Cleanup(api.Close)
	s, e := New(api.URL, http.DefaultClient)
	if e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(Handler(s, token))
	t.Cleanup(server.Close)
	return server
}

func TestHTTPClientSearches(t *testing.T) {
	token := strings.Repeat("a", 40)
	server := remote(t, token)
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, e := c.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: server.URL + Path, HTTPClient: &http.Client{Transport: bearer(token)}}, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer cs.Close()
	if r, text := call(t, cs, "search", map[string]any{"query": "分散検索"}); r.IsError || !strings.Contains(text, "分散検索") {
		t.Fatal(text)
	}
	if _, e = c.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: server.URL + Path, HTTPClient: &http.Client{Transport: bearer("wrong")}}, nil); e == nil {
		t.Fatal("違う合言葉で接続できた")
	}
}

func TestHTTPRefusals(t *testing.T) {
	token := strings.Repeat("a", 40)
	server := remote(t, token)
	const body = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	for name, tc := range map[string]struct {
		header map[string]string
		path   string
		body   string
		want   int
	}{
		"正しい":       {map[string]string{"Authorization": "Bearer " + token}, Path, body, 200},
		"公開名のHost":  {map[string]string{"Authorization": "Bearer " + token, "Host": "mcp.example.com"}, Path, body, 200},
		"合言葉なし":     {nil, Path, body, 401},
		"合言葉の一部":    {map[string]string{"Authorization": "Bearer " + token[:39]}, Path, body, 401},
		"方式なし":      {map[string]string{"Authorization": token}, Path, body, 401},
		"別サイトのページ":  {map[string]string{"Authorization": "Bearer " + token, "Origin": "https://evil.example"}, Path, body, 403},
		"大きすぎる":     {map[string]string{"Authorization": "Bearer " + token}, Path, body + strings.Repeat(" ", maxRequestBody), 413},
		"ほかのAPIはない": {map[string]string{"Authorization": "Bearer " + token}, "/v1/search?q=a", body, 404},
	} {
		req, _ := http.NewRequest(http.MethodPost, server.URL+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		for k, v := range tc.header {
			if k == "Host" {
				req.Host = v
			}
			req.Header.Set(k, v)
		}
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(name, e)
		}
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Errorf("%s: %d, 期待 %d", name, res.StatusCode, tc.want)
		}
	}
}

func TestTokenIsKeptAndWeakOnesRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "mcp.token")
	first, e := LoadToken(path)
	if e != nil || len(first) < minTokenLength {
		t.Fatal(first, e)
	}
	if again, e := LoadToken(path); e != nil || again != first {
		t.Fatal("再起動で合言葉が変わった", e)
	}
	for _, bad := range []string{"", "short", strings.Repeat("a ", 40)} {
		if e := os.WriteFile(path, []byte(bad), 0600); e != nil {
			t.Fatal(e)
		}
		if _, e := LoadToken(path); e == nil {
			t.Errorf("%qを受け付けた", bad)
		}
	}
}
