package crawljob

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/chinng-inta/flooding-web-search/internal/atomicfile"
	"github.com/chinng-inta/flooding-web-search/internal/classifier"
	"github.com/chinng-inta/flooding-web-search/internal/config"
)

// Keysは、画面で登録した分類サービスのAPIキー。中身は画面へ返さない。
type Keys struct{ Dir string }

const (
	KeyFile = "file"
	KeyEnv  = "env"
	KeyNone = "none"
)

var (
	ErrProvider = errors.New("分類サービスの指定が不正です")
	ErrKey      = errors.New("APIキーに使えない文字があるか、長すぎます")
)

func (k Keys) path(provider string) (string, error) {
	if classifier.KeyEnv(provider) == "" {
		return "", ErrProvider
	}
	return filepath.Join(k.Dir, provider+".key"), nil
}

// Pathは登録したキーのファイルを返す。登録がなければ空で、環境変数が使われる。
func (k Keys) Path(provider string) string {
	path, e := k.path(provider)
	if e != nil {
		return ""
	}
	if _, e := os.Stat(path); errors.Is(e, fs.ErrNotExist) {
		return ""
	}
	return path
}

// Sourceは、今使われるキーの出どころを返す。画面で登録したキーを、環境変数より優先する。
func (k Keys) Source(provider string) string {
	if k.Path(provider) != "" {
		return KeyFile
	}
	if k.HasEnv(provider) {
		return KeyEnv
	}
	return KeyNone
}

// HasEnvは、キーを消した後に環境変数のキーへ戻るかを返す。
func (k Keys) HasEnv(provider string) bool {
	env := classifier.KeyEnv(provider)
	return env != "" && strings.TrimSpace(os.Getenv(env)) != ""
}

func (k Keys) Set(provider, key string) error {
	path, e := k.path(provider)
	if e != nil {
		return e
	}
	key = strings.TrimSpace(key)
	if key == "" || len(key) > config.MaxAPIKeyBytes || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return ErrKey
	}
	return atomicfile.Write(path, []byte(key+"\n"))
}

func (k Keys) Delete(provider string) error {
	path, e := k.path(provider)
	if e != nil {
		return e
	}
	if e = os.Remove(path); errors.Is(e, fs.ErrNotExist) {
		return nil
	}
	return e
}
