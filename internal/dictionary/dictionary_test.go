package dictionary

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const content = "辞書の中身"

// serverは、最初のfailures回だけ失敗する配布元。
func server(t *testing.T, failures int32, body string) (source, *atomic.Int32) {
	t.Helper()
	calls := &atomic.Int32{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) <= failures {
			w.WriteHeader(503)
			return
		}
		w.Write([]byte(body))
	}))
	t.Cleanup(s.Close)
	sum := sha256.Sum256([]byte(content))
	return source{url: s.URL, sum: hex.EncodeToString(sum[:])}, calls
}

func TestDownloadsOnceAndReuses(t *testing.T) {
	s, calls := server(t, 2, content)
	path := filepath.Join(t.TempDir(), "new", FileName)
	for range 2 {
		body, e := s.read(context.Background(), path)
		if e != nil || string(body) != content {
			t.Fatalf("%q %v", body, e)
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("取得の回数 %d", calls.Load())
	}
	if files, _ := os.ReadDir(filepath.Dir(path)); len(files) != 1 {
		t.Fatalf("途中のファイルが残っている: %v", files)
	}
}

func TestReplacesBrokenFile(t *testing.T) {
	s, calls := server(t, 0, content)
	path := filepath.Join(t.TempDir(), FileName)
	if e := os.WriteFile(path, []byte("途中まで"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := s.read(context.Background(), path); e != nil || calls.Load() != 1 {
		t.Fatal(e, calls.Load())
	}
	if b, _ := os.ReadFile(path); string(b) != content {
		t.Fatalf("置き換えていない: %q", b)
	}
}

func TestRejectsUnexpectedContent(t *testing.T) {
	s, calls := server(t, 0, "別の中身")
	path := filepath.Join(t.TempDir(), FileName)
	_, e := s.read(context.Background(), path)
	if e == nil || !strings.Contains(e.Error(), path) || calls.Load() != attempts {
		t.Fatal(e, calls.Load())
	}
	if _, e = os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("内容が違うファイルを保存した", e)
	}
}

func TestStopsWhenCancelled(t *testing.T) {
	s, _ := server(t, 99, "")
	s.wait = 1 << 40
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := s.read(ctx, filepath.Join(t.TempDir(), FileName)); e == nil {
		t.Fatal("取り消しても成功した")
	}
}

// 辞書を埋め込んだパッケージが配布物に入ると、ダウンロード方式にした意味がなくなる。
func TestBinariesDoNotEmbedDictionary(t *testing.T) {
	out, e := exec.Command("go", "list", "-deps", "../../cmd/...").Output()
	if e != nil {
		t.Skip("goコマンドがない", e)
	}
	if strings.Contains(string(out), "kagome-dict/ipa") || strings.Contains(string(out), "testdict") {
		t.Fatal("配布物が辞書を含む")
	}
}
