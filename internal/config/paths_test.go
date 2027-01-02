package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOverlappingPathsAreRejected(t *testing.T) {
	dir := t.TempDir()
	real, linked := filepath.Join(dir, "real"), filepath.Join(dir, "linked")
	if e := os.Mkdir(real, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(real, linked); e != nil {
		t.Skip("シンボリックリンクを作れない", e)
	}
	os.WriteFile(filepath.Join(real, "existing"), []byte("x"), 0600)
	os.Link(filepath.Join(real, "existing"), filepath.Join(real, "hard"))
	os.Symlink(filepath.Join(real, "later"), filepath.Join(real, "dangling"))
	key := filepath.Join(real, "identity.key")
	load := func(key, index, extra string) error {
		path := filepath.Join(real, "config.yaml")
		text := fmt.Sprintf("key_path: %q\nindex_path: %q\n%s", key, index, extra)
		if e := os.WriteFile(path, []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
		_, e := Load(path)
		return e
	}
	index := filepath.Join(real, "index")
	line := func(format string, path ...string) string { return fmt.Sprintf(format, filepath.Join(path...)) }
	for name, c := range map[string][3]string{
		"合言葉と鍵":       {key, index, line("admin:\n  token_file: %q\n", key)},
		"MCPの合言葉と鍵":   {key, index, line("mcp:\n  listen: 127.0.0.1:0\n  token_file: %q\n", key)},
		"別表記":         {key, index, fmt.Sprintf("admin:\n  token_file: %q\n", real+"/./x/../identity.key")},
		"大文字小文字":      {key, index, line("admin:\n  token_file: %q\n", real, "IDENTITY.key")},
		"リンク経由":       {key, index, line("admin:\n  token_file: %q\n", linked, "identity.key")},
		"ハードリンク":      {filepath.Join(real, "existing"), index, line("admission:\n  state_file: %q\n", real, "hard")},
		"リンク先がない":     {filepath.Join(real, "later"), index, line("admin:\n  token_file: %q\n", real, "dangling")},
		"記録と鍵":        {key, index, line("admission:\n  state_file: %q\n", key)},
		"既定の合言葉と鍵":    {filepath.Join(real, "admin.token"), index, ""},
		"既定の記録と鍵":     {filepath.Join(real, "peer-standings.json"), index, ""},
		"記録と合言葉":      {key, index, line("admission:\n  state_file: %q\n", real, "admin.token")},
		"証明書の鍵と合言葉":   {key, index, line("tls_key: %q\nadmin:\n  token_file: %[1]q\n", real, "server.key")},
		"初期データと記録":    {key, index, line("seed_file: %q\nadmission:\n  state_file: %[1]q\n", real, "seed")},
		"設定と合言葉":      {key, index, line("admin:\n  token_file: %q\n", real, "config.yaml")},
		"一覧と合言葉":      {key, index, line("exclusion:\n  list_file: %q\nadmin:\n  token_file: %[1]q\n", real, "list")},
		"辞書と鍵":        {key, index, line("dictionary_file: %q\n", key)},
		"索引と鍵":        {key, key, ""},
		"索引の中の合言葉":    {key, index, line("admin:\n  token_file: %q\n", index, "admin.token")},
		"巡回の作業場所の中":   {key, index, line("seed_file: %q\n", linked, "Crawler", "output.jsonl")},
		"APIキーの保存先の中": {key, index, line("tls_key: %q\n", real, "classifier-keys", "openai.key")},
		"巡回の作業場所の索引":  {key, filepath.Join(real, "crawler", "index"), ""},
		"鍵の下の索引":      {key, filepath.Join(key, "index"), ""},
	} {
		if e := load(c[0], c[1], c[2]); e == nil || !strings.Contains(e.Error(), "別の場所") {
			t.Errorf("%s: %v", name, e)
		}
	}
	for name, c := range map[string][3]string{
		"既定":       {key, index, ""},
		"似た名前":     {key, index, line("admin:\n  token_file: %q\n", real, "index-token")},
		"証明書と鍵が同じ": {key, index, line("tls_cert: %q\ntls_key: %[1]q\n", real, "server.pem")},
		"親がない":     {key, index, "admin:\n  token_file: /nonexistent/dir/admin.token\n"},
	} {
		if e := load(c[0], c[1], c[2]); e != nil {
			t.Errorf("%s: %v", name, e)
		}
	}
}
