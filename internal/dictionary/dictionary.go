// Package dictionaryは、日本語の単語分割に使う辞書を用意する。
// 辞書は配布物に含めず、ファイルがなければ配布元から取得する（ADR-0012）。
package dictionary

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ikawaha/kagome-dict/dict"
)

// 索引と検索で同じ分割になるよう、版と内容を固定する。変えるときは索引の版も見直す。
const (
	Version = "v1.2.6"
	// FileNameは、保存先を指定しないときのファイル名。
	FileName = "kagome-ipa-" + Version + ".dict"
	URL      = "https://raw.githubusercontent.com/ikawaha/kagome-dict/ipa/" + Version + "/ipa/ipa.dict"
	SHA256   = "19bacdfe1a33ba50054d77192f062f1696089a48a9d8e20863b716ff4af6adf3"
)

const (
	maxBytes       = 32 << 20
	attempts       = 3
	attemptTimeout = 2 * time.Minute
)

var (
	mu      sync.Mutex
	current *dict.Dict
)

// ErrNotLoadedは、辞書を読み込む前に索引を開いたことを示す。
var ErrNotLoaded = errors.New("日本語の辞書を読み込んでいません")

// Currentは読み込み済みの辞書を返す。
func Current() (*dict.Dict, error) {
	mu.Lock()
	defer mu.Unlock()
	if current == nil {
		return nil, ErrNotLoaded
	}
	return current, nil
}

// Useは辞書を直接指定する。試験用。
func Use(d *dict.Dict) {
	mu.Lock()
	defer mu.Unlock()
	current = d
}

// Loadはpathの辞書を読み込む。ファイルがないか内容が違えば、先に取得する。読み込み済みなら何もしない。
func Load(ctx context.Context, path string) error {
	mu.Lock()
	defer mu.Unlock()
	if current != nil {
		return nil
	}
	body, e := source{url: URL, sum: SHA256, wait: 2 * time.Second}.read(ctx, path)
	if e != nil {
		return e
	}
	z, e := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if e != nil {
		return fmt.Errorf("日本語の辞書 %q を読めません: %w", path, e)
	}
	d, e := dict.Load(z, true)
	if e != nil {
		return fmt.Errorf("日本語の辞書 %q を読めません: %w", path, e)
	}
	current = d
	return nil
}

type source struct {
	url, sum string
	wait     time.Duration
}

func (s source) valid(body []byte) bool {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]) == s.sum
}

// readは、内容を確かめた辞書を返す。
func (s source) read(ctx context.Context, path string) ([]byte, error) {
	body, e := os.ReadFile(path)
	if e == nil && s.valid(body) {
		return body, nil
	}
	if e != nil && !errors.Is(e, fs.ErrNotExist) {
		return nil, fmt.Errorf("日本語の辞書を読めません: %w", e)
	}
	if e == nil {
		slog.Warn("日本語の辞書の内容が想定と違うため、取得し直す", "path", path, "peer_id", "", "query_id", "", "hops_remaining", 0)
	}
	slog.Info("日本語の辞書を取得", "url", s.url, "path", path, "peer_id", "", "query_id", "", "hops_remaining", 0)
	for i := 1; ; i++ {
		if body, e = s.download(ctx); e == nil {
			break
		}
		if i == attempts || ctx.Err() != nil {
			return nil, fmt.Errorf("日本語の辞書を取得できません。通信を確認するか、%s を %q に置いてください: %w", s.url, path, e)
		}
		slog.Warn("日本語の辞書の取得に失敗。再試行する", "error", e, "attempt", i, "peer_id", "", "query_id", "", "hops_remaining", 0)
		select {
		case <-ctx.Done():
		case <-time.After(s.wait * time.Duration(i)):
		}
	}
	if e = save(path, body); e != nil {
		return nil, fmt.Errorf("日本語の辞書を保存できません: %w", e)
	}
	return body, nil
}

func (s source) download(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if e != nil {
		return nil, e
	}
	res, e := http.DefaultClient.Do(req)
	if e != nil {
		return nil, e
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("応答 %d", res.StatusCode)
	}
	body, e := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if e != nil {
		return nil, e
	}
	if !s.valid(body) {
		return nil, errors.New("内容が想定と違います（SHA-256の不一致）")
	}
	return body, nil
}

// saveは、途中で止まっても不完全なファイルを残さないよう、別名で書いてから置き換える。
func save(path string, body []byte) error {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(body)
	if e = errors.Join(e, f.Sync(), f.Close()); e != nil {
		return e
	}
	return os.Rename(f.Name(), path)
}
