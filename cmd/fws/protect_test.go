package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"net/http/httptest"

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
