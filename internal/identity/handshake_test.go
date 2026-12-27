package identity

import (
	"strings"
	"testing"
)

func TestHandshakeTranscriptAndCanonicalPeerID(t *testing.T) {
	id, _ := Generate()
	other, _ := Generate()
	nonce, _ := Nonce()
	client, _ := Nonce()
	role := struct {
		Public bool `json:"public"`
	}{true}
	sig := id.SignHandshake("hello_ack", "1.0", nonce, client, other.PeerID(), role, nil, "tls-session")
	verify := func(peer, kind, cn, audience, binding string) bool {
		return VerifyHandshake(peer, kind, "1.0", nonce, cn, audience, role, nil, binding, sig)
	}
	if !verify(id.PeerID(), "hello_ack", client, other.PeerID(), "tls-session") {
		t.Fatal("valid transcript")
	}
	if verify(id.PeerID(), "hello", client, other.PeerID(), "tls-session") || verify(id.PeerID(), "hello_ack", "old", other.PeerID(), "tls-session") || verify(id.PeerID(), "hello_ack", client, id.PeerID(), "tls-session") || verify(id.PeerID(), "hello_ack", client, other.PeerID(), "other-tls-session") {
		t.Fatal("modified transcript accepted")
	}
	for _, peer := range []string{strings.Replace(id.PeerID(), "ed25519:", "ed25519:\n", 1), strings.TrimSuffix(id.PeerID(), "="), id.PeerID() + "\n"} {
		if _, e := ParsePeerID(peer); e == nil {
			t.Fatal("noncanonical peer accepted")
		}
	}
}
