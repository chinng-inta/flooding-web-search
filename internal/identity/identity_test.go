package identity

import (
	"path/filepath"
	"testing"
)

func TestIdentityAndSignatures(t *testing.T) {
	p := filepath.Join(t.TempDir(), "identity.key")
	a, e := LoadOrCreate(p)
	if e != nil {
		t.Fatal(e)
	}
	b, e := LoadOrCreate(p)
	if e != nil || a.PeerID() != b.PeerID() {
		t.Fatal("鍵が永続化されない")
	}
	role := struct {
		Serve bool `json:"serve"`
	}{true}
	sig := a.SignHandshake("hello", "1.0", "nonce", "client", b.PeerID(), role, nil, "binding")
	if !VerifyHandshake(a.PeerID(), "hello", "1.0", "nonce", "client", b.PeerID(), role, nil, "binding", sig) {
		t.Fatal("署名検証失敗")
	}
	role.Serve = false
	if VerifyHandshake(a.PeerID(), "hello", "1.0", "nonce", "client", b.PeerID(), role, nil, "binding", sig) || VerifyHandshake(a.PeerID(), "hello", "1.0", "replay", "client", b.PeerID(), role, nil, "binding", sig) {
		t.Fatal("改ざんを受理")
	}
}
