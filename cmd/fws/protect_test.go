package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"net/http"
	"net/http/httptest"
	"slices"

	"github.com/chinng-inta/flooding-web-search/internal/api"
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"github.com/chinng-inta/flooding-web-search/internal/node"
	"github.com/chinng-inta/flooding-web-search/internal/queryguard"
)

func TestProtectCommands(t *testing.T) {
	dir := t.TempDir()
	g, _ := queryguard.Open(filepath.Join(dir, "query-guard.json"))
	id, _ := identity.Generate()
	n := node.New(context.Background(), config.Defaults(), id, nil)
	defer n.Close()
	s := httptest.NewServer(api.Handler(n, api.Options{Token: "secret", Guard: g}))
	defer s.Close()
	cfg := filepath.Join(dir, "config.yaml")
	os.WriteFile(cfg, []byte("api_listen: "+strings.TrimPrefix(s.URL, "http://")+"\nkey_path: "+filepath.Join(dir, "identity.key")+"\nindex_path: "+filepath.Join(dir, "index")+"\n"), 0600)
	os.WriteFile(filepath.Join(dir, "admin.token"), []byte("secret\n"), 0600)
	do := func(args ...string) string {
		return stdout(t, append([]string{"protect", args[0], "-config", cfg}, args[1:]...)...)
	}
	do("add", "-word", "社外秘")
	do("add", "-word", "山田太郎", "-replace", "人名")
	// 変更の結果に、登録した語を出さない。
	for _, args := range [][]string{{"allow", "-kind", "phone"}, {"deny", "-kind", "phone"}, {"found", "-set", "stop"}, {"found", "-set", "remove"}, {"add", "-word", "別の語"}, {"remove", "-word", "別の語"}, {"allow", "-kind", "phone"}} {
		if out := do(args...); strings.Contains(out, "山田") || strings.Contains(out, "社外秘") || !strings.Contains(out, "saved") {
			t.Fatal(args, out)
		}
	}
	if out := do("check", "-q", "山田太郎 090-1234-5678"); !strings.Contains(out, `"人名 090-1234-5678"`) {
		t.Fatal(out)
	}
	if out := do("check", "-q", "社外秘"); !strings.Contains(out, `"blocked":true`) {
		t.Fatal(out)
	}
	do("remove", "-word", "社外秘")
	do("deny", "-kind", "phone")
	if out := do("list"); strings.Contains(out, "社外秘") || !strings.Contains(out, `"phone":true`) {
		t.Fatal(out)
	}
	for _, args := range [][]string{{"protect"}, {"protect", "x"}, {"protect", "add", "-config", cfg}, {"protect", "remove", "-config", cfg, "-word", "ない語"}, {"protect", "allow", "-config", cfg, "-kind", "x"}} {
		if run(args) == nil {
			t.Error("受け付けた", args)
		}
	}
}

// 読んでから保存するまでの間に、ほかで強めた登録を、消したり弱めたりしない。
func TestProtectKeepsRuleChangedElsewhere(t *testing.T) {
	dir := t.TempDir()
	g, _ := queryguard.Open(filepath.Join(dir, "query-guard.json"))
	id, _ := identity.Generate()
	n := node.New(context.Background(), config.Defaults(), id, nil)
	defer n.Close()
	inner := api.Handler(n, api.Options{Token: "secret", Guard: g})
	var between func()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && between != nil {
			f := between
			between = nil
			f()
		}
		inner.ServeHTTP(w, r)
	}))
	defer s.Close()
	cfg := filepath.Join(dir, "config.yaml")
	os.WriteFile(cfg, []byte("api_listen: "+strings.TrimPrefix(s.URL, "http://")+"\nkey_path: "+filepath.Join(dir, "identity.key")+"\nindex_path: "+filepath.Join(dir, "index")+"\n"), 0600)
	os.WriteFile(filepath.Join(dir, "admin.token"), []byte("secret\n"), 0600)
	set := func(words ...queryguard.Word) {
		if _, e := g.Replace(queryguard.Revised{Settings: queryguard.Settings{Words: words}, Revision: g.Current().Revision}); e != nil {
			t.Error(e)
		}
	}
	weak, strong, other := queryguard.Word{Word: "青空計画", Action: queryguard.ActionReplace, Replace: "計画"}, queryguard.Word{Word: "青空計画", Action: queryguard.ActionBlock}, queryguard.Word{Word: "別の語", Action: queryguard.ActionBlock}
	for _, args := range [][]string{{"remove", "-word", "青空計画"}, {"add", "-word", "青空計画", "-replace", "案"}} {
		command := append([]string{"protect", args[0], "-config", cfg}, args[1:]...)
		set(weak)
		between = func() { set(strong) }
		if e := run(command); e == nil || !slices.Contains(g.Current().Words, strong) {
			t.Error("ほかで強めた登録を変えた", args, e, g.Current().Words)
		}
		// 別の語が変わっただけなら、続けられる。
		set(weak)
		between = func() { set(weak, other) }
		if e := run(command); e != nil || slices.Contains(g.Current().Words, weak) || !slices.Contains(g.Current().Words, other) {
			t.Error("変更できない", args, e, g.Current().Words)
		}
	}
}
