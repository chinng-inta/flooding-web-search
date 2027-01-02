package main

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/relays"
)

func TestPrepareConfigIsSearchOnlyAndKeepsExisting(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "利用者 の 場所")
	mine := filepath.Join(dir, "config.yaml.tmp") // 前からあるファイルは消さない
	if e := errors.Join(os.Mkdir(dir, 0o700), os.WriteFile(mine, []byte("mine"), 0o600)); e != nil {
		t.Fatal(e)
	}
	path, created, e := prepareConfig(dir)
	if raw, _ := os.ReadFile(mine); string(raw) != "mine" {
		t.Error("前からあるファイルが変わった", string(raw))
	}
	if e != nil || !created {
		t.Fatal(created, e)
	}
	c, e := config.Load(path)
	if e != nil {
		t.Fatal(e)
	}
	if c.Public || c.Serve || c.UI.AllowNonLoopback || len(c.Peers) != len(relays.All()) || c.APIListen == c.UI.Listen {
		t.Fatalf("%+v", c)
	}
	if c.KeyPath != filepath.Join(dir, "data", "identity.key") || c.IndexPath != filepath.Join(dir, "data", "index-v3") {
		t.Fatal(c.KeyPath, c.IndexPath)
	}
	own := []byte("serve: true\n")
	if e = os.WriteFile(path, own, 0o600); e != nil {
		t.Fatal(e)
	}
	if _, created, e = prepareConfig(dir); e != nil || created {
		t.Fatal(created, e)
	}
	if got, _ := os.ReadFile(path); string(got) != string(own) {
		t.Fatalf("既存の設定が変わった: %s", got)
	}
}

func TestFreePortSkipsUsedAndExcepted(t *testing.T) {
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	used := l.Addr().(*net.TCPAddr).Port
	got, e := freePort(used, used+1)
	if e != nil || got <= used+1 {
		t.Fatal(used, got, e)
	}
}

func TestOpenBrowserRefusesOtherLinks(t *testing.T) {
	for _, link := range []string{"https://example.com/", "http://127.0.0.1.example.com/", "file:///etc/passwd", "http://localhost/"} {
		if openBrowser(link) == nil {
			t.Error(link)
		}
	}
}

// 設定の相対パスは、どこから起動しても、fwsdを動かす場所から数える。
func TestOpenDirReadsRelativePathsLikeDaemon(t *testing.T) {
	t.Chdir(t.TempDir())
	home := t.TempDir()
	if e := os.WriteFile(filepath.Join(home, "config.yaml"), []byte("key_path: data/identity.key\nindex_path: data/index\n"), 0o600); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(filepath.Join(home, "data"), 0o700); e != nil {
		t.Fatal(e)
	}
	_, created, c, e := openDir(home)
	if e != nil || created {
		t.Fatal(created, e)
	}
	if e := os.WriteFile(filepath.Join(home, "data", "admin.token"), []byte("x"), 0o600); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(c.AdminTokenPath()); e != nil {
		t.Fatal("fwsdが作る合言葉を見つけられない", e)
	}
}

// 番号が0だと、fwsdがどの番号で待っているか分からない。起動する前に断る。
func TestStartNeedsFixedPort(t *testing.T) {
	t.Chdir(t.TempDir()) // startは作業場所を変えるので、終わったら戻す
	home := t.TempDir()
	if e := os.WriteFile(filepath.Join(home, "config.yaml"), []byte("api_listen: 127.0.0.1:0\nui: {listen: 127.0.0.1:18099}\n"), 0o600); e != nil {
		t.Fatal(e)
	}
	if e := run([]string{"start", "-dir", home, "-no-browser"}); e == nil || !strings.Contains(e.Error(), "1-65535") {
		t.Error(e)
	}
}

// 起動のログの入れ替えで、設定に書いたファイルを上書きしない。
func TestStartLogNeverReplacesConfiguredFiles(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, line := range []string{"key_path: fws-start.log\nindex_path: index\n", "key_path: id.key\nindex_path: index\nseed_file: fws-start.log.old\n", "key_path: id.key\nindex_path: fws-start.log\n"} {
		home := t.TempDir()
		for name, body := range map[string]string{"config.yaml": line, "fws-start.log": "mine", "fws-start.log.old": "mine"} {
			if e := os.WriteFile(filepath.Join(home, name), []byte(body), 0o600); e != nil {
				t.Fatal(e)
			}
		}
		if e := run([]string{"start", "-dir", home, "-no-browser"}); e == nil || !strings.Contains(e.Error(), "別の場所") {
			t.Error(line, e)
		}
		for _, name := range []string{"fws-start.log", "fws-start.log.old"} {
			if raw, _ := os.ReadFile(filepath.Join(home, name)); string(raw) != "mine" {
				t.Error("上書きした", line, name)
			}
		}
	}
}
