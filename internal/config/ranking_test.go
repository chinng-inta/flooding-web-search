package config

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestRankingValidation(t *testing.T) {
	for name, change := range map[string]func(*Ranking){
		"key":             func(r *Ranking) { r.TrustedPeers = []string{"ed25519:bad"} },
		"weight zero":     func(r *Ranking) { r.UntrustedWeight = 0 },
		"weight one":      func(r *Ranking) { r.UntrustedWeight = 1 },
		"weight nan":      func(r *Ranking) { r.UntrustedWeight = math.NaN() },
		"share zero":      func(r *Ranking) { r.UntrustedShare = 0 },
		"share over":      func(r *Ranking) { r.UntrustedShare = 1.1 },
		"peer share nan":  func(r *Ranking) { r.UntrustedPeerShare = math.NaN() },
		"peer share zero": func(r *Ranking) { r.UntrustedPeerShare = 0 },
	} {
		c := Defaults()
		change(&c.Ranking)
		if c.Validate() == nil {
			t.Errorf("%sを受理", name)
		}
	}
}

func TestRankingPartialYAMLKeepsDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if e := os.WriteFile(path, []byte("ranking:\n  max_untrusted_share: 1\n"), 0o600); e != nil {
		t.Fatal(e)
	}
	c, e := Load(path)
	if e != nil {
		t.Fatal(e)
	}
	if c.Ranking.UntrustedShare != 1 || c.Ranking.UntrustedWeight != UntrustedWeight || c.Ranking.UntrustedPeerShare != UntrustedPeerShare {
		t.Fatalf("%+v", c.Ranking)
	}
}
