package protocol

import (
	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"testing"
)

func TestInvalidCanonicalRejectsWholeResult(t *testing.T) {
	id, _ := identity.Generate()
	m := Message{Type: "result", From: id.PeerID(), Hits: []Hit{{URL: "https://e.test/1", Rank: 1}, {URL: "https://e.test/2", CanonicalURL: "javascript:alert(1)", Rank: 2}}}
	if m.ValidateResult(config.Defaults().Limits) == nil {
		t.Fatal("invalid canonical silently accepted")
	}
	m.Hits[1].CanonicalURL = "https://other.test/2"
	if e := m.ValidateResult(config.Defaults().Limits); e != nil {
		t.Fatal("cross-host claim is valid wire data; merge applies trust policy", e)
	}
}
