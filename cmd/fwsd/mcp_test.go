package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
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

func TestMCPOverHTTPIsOptInAndNeedsToken(t *testing.T) {
	quiet := start(t, "")
	if _, e := os.Stat(filepath.Join(quiet.dir, "mcp.token")); !os.IsNotExist(e) {
		t.Fatal("設定していないのに合言葉を作った", e)
	}
	listen := freeAddress(t)
	d := start(t, fmt.Sprintf("mcp:\n  listen: %q\n", listen))
	raw, e := os.ReadFile(filepath.Join(d.dir, "mcp.token"))
	if e != nil {
		t.Fatal(e)
	}
	endpoint := "http://" + listen + "/mcp"
	res, e := http.Post(endpoint, "application/json", strings.NewReader("{}"))
	if e != nil {
		t.Fatal(e)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatal(res.StatusCode)
	}
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, e := c.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: &http.Client{Transport: bearer(strings.TrimSpace(string(raw)))}}, nil)
	if e != nil {
		t.Fatal(e)
	}
	r, e := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "search", Arguments: map[string]any{"query": "検索"}})
	if e != nil || r.IsError {
		t.Fatalf("%+v %v", r, e)
	}
	cs.Close()
	d.stop()
	if e := <-d.done; e != nil {
		t.Fatal(e)
	}
	if again, _ := os.ReadFile(filepath.Join(d.dir, "mcp.token")); string(again) != string(raw) {
		t.Fatal("停止で合言葉が変わった")
	}
}
