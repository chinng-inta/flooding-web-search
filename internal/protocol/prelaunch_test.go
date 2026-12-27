package protocol

import (
	"testing"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/identity"
)

// 正規化を厳しくしても、古い3.0のピアが送る結果を通ごと拒否しない。拒否すると相手の不正に数えてしまう。
func TestResultsFromOlderPeersStayValid(t *testing.T) {
	id, _ := identity.Generate()
	for _, u := range []string{"https://e.test:0443/a", "https://e.test:99999/a", `https://e.test/a\b`, "https://e.test/a%5Cb", "https://wİki.test/", "https://xn--wiki-rwc.test/", "https://\u10a0.test/"} {
		m := Message{Type: "result", From: id.PeerID(), Hits: []Hit{{URL: u, CanonicalURL: u, Rank: 1}}}
		if e := m.ValidateResult(config.Defaults().Limits); e != nil {
			t.Errorf("%s: %v", u, e)
		}
	}
	for _, u := range []string{"ftp://e.test/", "https://user@e.test/", "https://a..b/"} {
		m := Message{Type: "result", From: id.PeerID(), Hits: []Hit{{URL: u, Rank: 1}}}
		if m.ValidateResult(config.Defaults().Limits) == nil {
			t.Error("不正なURLを受け入れた", u)
		}
	}
}
