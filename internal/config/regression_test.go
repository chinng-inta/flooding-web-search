package config

import (
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"math"
	"testing"
)

func TestFiniteRateAndPeerURLs(t *testing.T) {
	for _, rate := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		c := Defaults()
		c.Limits.Rate = rate
		if c.Validate() == nil {
			t.Fatal("nonfinite rate")
		}
	}
	c := Defaults()
	c.Peers = []Peer{{URL: "wss://user:secret@e.test/ws"}}
	if c.Validate() == nil {
		t.Fatal("userinfo accepted")
	}
	c = Defaults()
	c.PublicURL = "https://e.test/ws"
	if c.Validate() == nil {
		t.Fatal("invalid public URL")
	}
	id, _ := identity.Generate()
	c = Defaults()
	c.Peers = []Peer{{URL: "wss://e.test/ws", PeerID: id.PeerID() + "\n"}}
	if c.Validate() == nil {
		t.Fatal("peer alias accepted")
	}
	c = Defaults()
	c.AllowUnlistedRelays = true
	if c.Validate() == nil {
		t.Fatal("unlisted production relay")
	}
}
