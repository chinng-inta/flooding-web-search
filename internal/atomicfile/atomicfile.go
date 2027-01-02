// Package atomicfileは、所有者だけが読めるファイルを、途中の状態を見せずに置き換える。
package atomicfile

import (
	"errors"
	"os"
	"path/filepath"
)

// Writeは別名で書き終えてから置き換える。電源が切れても、前の内容か新しい内容のどちらかが残る。
func Write(path string, body []byte) error {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*") // 0600で作られる
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(body); e == nil {
		e = f.Sync()
	}
	if e = errors.Join(e, f.Close()); e != nil {
		return e
	}
	return os.Rename(f.Name(), path)
}
