package exclusion

import (
	"os"
	"path/filepath"
	"testing"
)

func TestURLSpellingsCannotBypassList(t *testing.T) {
	path := filepath.Join(t.TempDir(), "list.yaml")
	if e := os.WriteFile(path, []byte("urls:\n  - url: https://e.test/a/b\n"), 0600); e != nil {
		t.Fatal(e)
	}
	l, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	for _, u := range []string{"https://e.test:0443/a/b", "http://e.test:080/a/b", `https://e.test/a\b`, "https://e.test:99999/a/b"} {
		if !l.Excludes(u, "") {
			t.Error("除外されない", u)
		}
	}
	for _, u := range []string{"https://e.test:8443/a/b", "https://e.test/a%5Cb"} {
		if l.Excludes(u, "") {
			t.Error("別のURLを除外した", u)
		}
	}
}
