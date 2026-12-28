package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigSizeLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	for size, ok := range map[int]bool{MaxConfigFileBytes: true, MaxConfigFileBytes + 1: false} {
		if e := os.WriteFile(path, []byte("#"+strings.Repeat("x", size-2)+"\n"), 0600); e != nil {
			t.Fatal(e)
		}
		_, e := Load(path)
		// コメントだけのファイルは、大きさが範囲内なら空の設定としてEOFになる。
		if tooBig := e != nil && strings.Contains(e.Error(), "超えています"); tooBig == ok {
			t.Errorf("%d bytes: %v", size, e)
		}
	}
}
