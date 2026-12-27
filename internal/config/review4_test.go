package config

import (
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"math"
	"testing"
)

func TestPeerExplicitQueryCapacityNeedsPinAndBothLimits(t *testing.T) {
	id, _ := identity.Generate()
	c := Defaults()
	c.Peers = []Peer{{URL: "wss://e.test/ws", PeerID: id.PeerID(), QueryRate: 20, QueryBurst: 40}}
	if e := c.Validate(); e != nil {
		t.Fatal(e)
	}
	for _, p := range []Peer{{URL: "wss://e.test", QueryRate: 20, QueryBurst: 40}, {URL: "wss://e.test", PeerID: id.PeerID(), QueryRate: 20}, {URL: "wss://e.test", PeerID: id.PeerID(), QueryBurst: 40}, {URL: "wss://e.test", PeerID: id.PeerID(), QueryRate: 21, QueryBurst: 40}, {URL: "wss://e.test", PeerID: id.PeerID(), QueryRate: math.NaN(), QueryBurst: 40}} {
		c.Peers = []Peer{p}
		if e := c.Validate(); e == nil {
			t.Fatal(p)
		}
	}
}
func TestTailnetProxyOriginRequiresExplicitOptIn(t *testing.T) {
	c := Defaults()
	c.Public = true
	c.AuthMode = AuthProxy
	c.PublicURL = "wss://e.test/ws"
	c.TrustedProxies = []string{"100.64.0.1/32"}
	c.Listen = "100.64.0.2:8443"
	if e := c.Validate(); e == nil {
		t.Fatal("implicit CGNAT acceptance")
	}
	c.ProxyAllowTailnet = true
	if e := c.Validate(); e != nil {
		t.Fatal(e)
	}
	for _, addr := range []string{"100.63.255.255:8443", "100.128.0.1:8443", "198.51.100.1:8443"} {
		c.Listen = addr
		if e := c.Validate(); e == nil {
			t.Fatal(addr)
		}
	}
}
