package api

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// CreateTokenは管理操作の合言葉を作り、所有者だけが読めるファイルに置く。
// 起動のたびに変えるので、過去の値は使えない。
func CreateToken(path string) (string, error) {
	raw := make([]byte, 32)
	if _, e := rand.Read(raw); e != nil {
		return "", e
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	f, e := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*") // 0600で作られる
	if e != nil {
		return "", e
	}
	defer os.Remove(f.Name())
	_, e = f.WriteString(token + "\n")
	if closed := f.Close(); e == nil {
		e = closed
	}
	if e == nil {
		e = os.Rename(f.Name(), path)
	}
	if e != nil {
		return "", e
	}
	return token, nil
}

// ReadTokenは稼働中のfwsdが置いた合言葉を読む。
func ReadToken(path string) (string, error) {
	raw, e := os.ReadFile(path)
	if e != nil {
		return "", e
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return "", errors.New("合言葉のファイルが空です")
	}
	return token, nil
}
