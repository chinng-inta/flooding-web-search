package admission

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
)

func peer(t *testing.T) string {
	t.Helper()
	id, e := identity.Generate()
	if e != nil {
		t.Fatal(e)
	}
	return id.PeerID()
}
func put(t *testing.T, path, text string) {
	t.Helper()
	if e := os.WriteFile(path, []byte(text), 0o600); e != nil {
		t.Fatal(e)
	}
}

func TestOpenAndAllowlistModes(t *testing.T) {
	stranger, allowed, blocked, relay := peer(t), peer(t), peer(t), peer(t)
	path := filepath.Join(t.TempDir(), "peers.yaml")
	put(t, path, "allowed: [\""+allowed+"\"]\nblocked: [\""+blocked+"\", \""+relay+"\"]\n")
	c := config.Defaults()
	c.Admission.ListFile = path
	c.TrustedRelays = []string{relay}
	open, e := Open(c)
	if e != nil {
		t.Fatal(e)
	}
	if !open.Admits(stranger, false) || !open.Admits(allowed, false) || open.Admits(blocked, false) || open.Admits(blocked, true) || open.Admits(relay, false) {
		t.Fatal("openの判定が不正")
	}
	if open.Vetted(stranger) || !open.Vetted(allowed) || open.Vetted(relay) {
		t.Fatal("明示した鍵の判定が不正")
	}
	c.Admission.Mode = config.AdmissionAllowlist
	closed, e := Open(c)
	if e != nil {
		t.Fatal(e)
	}
	if closed.Admits(stranger, false) || !closed.Admits(stranger, true) || !closed.Admits(allowed, false) || closed.Admits(blocked, false) {
		t.Fatal("allowlistの判定が不正")
	}
	if Configured(c).Admits(allowed, false) {
		t.Fatal("一覧を読む前に未設定の鍵を受理")
	}
}

func TestReloadKeepsLastGoodList(t *testing.T) {
	blocked := peer(t)
	path := filepath.Join(t.TempDir(), "peers.yaml")
	c := config.Defaults()
	c.Admission.ListFile = path
	if _, e := Open(c); e == nil {
		t.Fatal("指定した一覧がないのに起動")
	}
	put(t, path, "blocked: []\n")
	l, e := Open(c)
	if e != nil {
		t.Fatal(e)
	}
	put(t, path, "blocked: [\""+blocked+"\"]\n")
	if changed, e := l.Reload(); e != nil || !changed || l.Admits(blocked, false) {
		t.Fatalf("更新を反映しない: %v %v", changed, e)
	}
	for _, broken := range []string{"", "blocked: [bad]\n", "blokced: []\n", "blocked: []\n---\nblocked: []\n"} {
		put(t, path, broken)
		if _, e := l.Reload(); e == nil || l.Admits(blocked, false) {
			t.Fatalf("壊れた一覧で拒否が外れた: %q %v", broken, e)
		}
	}
}

func TestWatchReportsChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "peers.yaml")
	put(t, path, "blocked: []\n")
	c := config.Defaults()
	c.Admission.ListFile = path
	l, e := Open(c)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	changed := make(chan struct{}, 1)
	go l.Watch(ctx, 5*time.Millisecond, func() { changed <- struct{}{} })
	put(t, path, "blocked: [\""+peer(t)+"\"]\n")
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("変更を通知しない")
	}
}
