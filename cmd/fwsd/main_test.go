package main

import (
	"context"
	"fmt"
	_ "github.com/chinng-inta/flooding-web-search/internal/dictionary/testdict"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/api"
	idx "github.com/chinng-inta/flooding-web-search/internal/index/bleve"
)

func freeAddress(t *testing.T) string {
	t.Helper()
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	return l.Addr().String()
}

type daemon struct {
	dir, api, listen, config string
	stop                     context.CancelFunc
	done                     chan error
}

// startは、運用の設定を1つも書かない従来の設定ファイルで起動する。
func start(t *testing.T, extra string) *daemon {
	t.Helper()
	return startWith(t, t.TempDir(), func(d *daemon) string {
		return fmt.Sprintf("public: true\nserve: true\nallow_insecure_ws: true\nlisten: %q\n%s", d.listen, extra)
	})
}

// startWithは、場所と待ち受け口のほかを、呼び出し側の設定で起動する。
func startWith(t *testing.T, dir string, extra func(*daemon) string) *daemon {
	t.Helper()
	d := &daemon{dir: dir, api: freeAddress(t), listen: freeAddress(t), config: filepath.Join(dir, "config.yaml"), done: make(chan error, 1)}
	text := fmt.Sprintf("api_listen: %q\nkey_path: %q\nindex_path: %q\n%s", d.api, filepath.Join(dir, "identity.key"), filepath.Join(dir, "index"), extra(d))
	if e := os.WriteFile(d.config, []byte(text), 0o600); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.stop = cancel
	ended := make(chan struct{})
	go func() { defer close(ended); d.done <- run(ctx, d.config) }()
	t.Cleanup(func() { cancel(); <-ended }) // 一時ディレクトリを消す前に、書き込みを終える
	for end := time.Now().Add(time.Minute); ; time.Sleep(10 * time.Millisecond) {
		if code, _ := d.get("/readyz"); code == 200 {
			return d
		}
		select {
		case e := <-d.done:
			t.Fatal("起動しない", e)
		default:
		}
		if time.Now().After(end) {
			t.Fatal("準備完了にならない")
		}
	}
}
func (d *daemon) get(path string) (int, string) {
	r, e := http.Get("http://" + d.api + path)
	if e != nil {
		return 0, e.Error()
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return r.StatusCode, string(b)
}
func (d *daemon) wait(t *testing.T) {
	t.Helper()
	select {
	case e := <-d.done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(9 * time.Second):
		t.Fatal("docker stopの猶予10秒以内に終わらない")
	}
}

func TestStopsCleanlyAndReleasesIndex(t *testing.T) {
	d := start(t, "")
	started := time.Now()
	d.stop()
	d.wait(t)
	if took := time.Since(started); took > 2*time.Second {
		t.Fatal("何もしていないのに停止が遅い", took)
	}
	s, e := idx.Open(filepath.Join(d.dir, "index"), "x")
	if e != nil {
		t.Fatal("索引を閉じていない", e)
	}
	s.Close()
}

// 公開側の待ち受けには、状態や死活の窓口を出さない。
func TestPublicListenerServesOnlyWebSocket(t *testing.T) {
	d := start(t, "")
	for _, path := range []string{"/healthz", "/readyz", "/metrics", "/v1/status", "/v1/search?q=x", "/"} {
		r, e := http.Get("http://" + d.listen + path)
		if e != nil {
			t.Fatal(e)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != 404 || strings.Contains(string(b), "ed25519") {
			t.Fatalf("%s => %d %s", path, r.StatusCode, b)
		}
	}
	d.stop()
	d.wait(t)
}

// 実際の公開側の待ち受けでは、正しい合言葉を付けても索引を書き換えられない。
func TestPublicListenerCannotChangeIndex(t *testing.T) {
	d := start(t, "")
	token, e := api.ReadToken(filepath.Join(d.dir, "admin.token"))
	if e != nil {
		t.Fatal(e)
	}
	post := func(address string) int {
		r, _ := http.NewRequest("POST", "http://"+address+"/v1/admin/records", strings.NewReader(`{"url":"https://live.test/a","title":"live"}`))
		r.Header.Set("Authorization", "Bearer "+token)
		res, e := http.DefaultClient.Do(r)
		if e != nil {
			t.Fatal(e)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if code := post(d.listen); code != 404 {
		t.Fatal("公開側で受けた", code)
	}
	if _, body := d.get("/v1/search?q=live"); !strings.Contains(body, `"hits":[]`) {
		t.Fatal(body)
	}
	if code := post(d.api); code != 200 {
		t.Fatal(code)
	}
	if _, body := d.get("/v1/search?q=live"); !strings.Contains(body, "https://live.test/a") {
		t.Fatal(body)
	}
	d.stop()
	d.wait(t)
	if _, e := os.Stat(filepath.Join(d.dir, "admin.token")); !os.IsNotExist(e) {
		t.Fatal("停止後も合言葉が残る", e)
	}
}

// 合言葉を保存できない構成でも、従来どおり起動して検索できる。
func TestStartsWithoutWritableTokenPath(t *testing.T) {
	d := start(t, "admin:\n  token_file: /nonexistent/dir/admin.token\n")
	if code, _ := d.get("/v1/search?q=x"); code != 200 {
		t.Fatal(code)
	}
	d.stop()
	d.wait(t)
}
