package relays

import (
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/chinng-inta/flooding-web-search/internal/config"
)

// 一覧、見本の設定、導入手順の表がずれると、利用者が古い鍵でつなごうとする。
func TestMatchesQuickstartAndDocs(t *testing.T) {
	b, e := os.ReadFile("../../deploy/quickstart/config.example.yaml")
	if e != nil {
		t.Fatal(e)
	}
	var c struct {
		Peers []config.Peer `yaml:"peers"`
	}
	if e := yaml.Unmarshal(b, &c); e != nil {
		t.Fatal(e)
	}
	doc, e := os.ReadFile("../../docs/getting-started.md")
	if e != nil {
		t.Fatal(e)
	}
	if len(All()) != len(c.Peers) {
		t.Fatalf("台数が違う: %d %d", len(All()), len(c.Peers))
	}
	full := config.Defaults()
	for i, r := range All() {
		if r.Peer() != c.Peers[i] {
			t.Errorf("見本の設定と違う: %+v", r)
		}
		if !strings.Contains(string(doc), r.URL) {
			t.Errorf("導入手順にない: %s", r.URL)
		}
		full.Peers = append(full.Peers, r.Peer())
	}
	if e := full.Validate(); e != nil {
		t.Fatal(e)
	}
}
