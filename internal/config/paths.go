package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// CheckPathsは、fwsdが書き込む場所と、他のファイルの重なりを拒否する。
// 例えば合言葉と秘密鍵が同じ場所だと、起動時に鍵を上書きし、停止時に消してしまう。
// logsは、fwsdを起動する側が書くログの場所。
func (c Config) CheckPaths(configPath string, logs ...string) error {
	type entry struct {
		name, path string
		written    bool
		dir        bool // 中のファイルも、fwsdが作ったり消したりする
	}
	index := entry{"index_path", locate(c.IndexPath), true, true}
	entries := []entry{index}
	files := []entry{
		{"key_path", c.KeyPath, true, false},
		{"admin.token_file", c.AdminTokenPath(), true, false},
		{"mcp.token_file", c.MCPTokenPath(), true, false},
		{"admission.state_file", c.StandingPath(), true, false},
		{"画面の巡回の作業場所", c.CrawlerDir(), true, true},
		{"APIキーの保存先", c.ClassifierKeyDir(), true, true},
		{"画面で変えた設定", c.SettingsPath(), true, false},
		{"守る語の一覧", c.QueryGuardPath(), true, false},
		{"dictionary_file", c.DictionaryPath(), true, false},
		{"設定ファイル", configPath, false, false},
		{"admission.list_file", c.Admission.ListFile, false, false},
		{"exclusion.list_file", c.Exclusion.ListFile, false, false},
		{"seed_file", c.SeedFile, false, false},
		{"tls_cert", c.TLSCert, false, false},
		{"tls_key", c.TLSKey, false, false},
	}
	for _, path := range logs {
		files = append(files, entry{"起動のログ", path, true, false})
	}
	for _, e := range files {
		if e.path == "" {
			continue
		}
		e.path = locate(e.path)
		if within(index.path, e.path) {
			return fmt.Errorf("%sとindex_pathが重なっています。別の場所を指定してください", e.name)
		}
		for _, other := range entries {
			if (e.written || other.written) && samePath(e.path, other.path) {
				return fmt.Errorf("%sと%sが同じ場所を指しています。別の場所を指定してください", other.name, e.name)
			}
			if other.dir && within(e.path, other.path) || e.dir && within(other.path, e.path) {
				return fmt.Errorf("%sと%sが重なっています。別の場所を指定してください", other.name, e.name)
			}
		}
		entries = append(entries, e)
	}
	return nil
}

// locateは絶対パスにし、途中のシンボリックリンクをたどる。まだないファイルにも使える。
func locate(path string) string {
	if abs, e := filepath.Abs(path); e == nil {
		path = abs
	}
	return follow(path, 40)
}
func follow(path string, links int) string {
	if resolved, e := filepath.EvalSymlinks(path); e == nil {
		return resolved
	}
	// リンク先がまだない場合も、リンク先の場所で比べる。
	if target, e := os.Readlink(path); e == nil && links > 0 {
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		return follow(target, links-1)
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(follow(parent, links), filepath.Base(path))
}

// samePathは大文字小文字だけの違いも同じとみなす。区別しないファイルシステムがあり、
// コンテナの中からは見分けられないため。
func samePath(a, b string) bool {
	if strings.EqualFold(a, b) || sameFile(a, b) {
		return true
	}
	// 同じディレクトリを2か所にマウントした場合。
	return strings.EqualFold(filepath.Base(a), filepath.Base(b)) && sameFile(filepath.Dir(a), filepath.Dir(b))
}
func sameFile(a, b string) bool {
	x, e := os.Stat(a)
	if e != nil {
		return false
	}
	y, e := os.Stat(b)
	return e == nil && os.SameFile(x, y)
}

// withinはpathがdirの中にあるかを返す。
func within(path, dir string) bool {
	for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
		if samePath(parent, dir) {
			return true
		}
		if parent == filepath.Dir(parent) {
			return false
		}
	}
}
