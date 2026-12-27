package config

import (
	"github.com/chinng-inta/flooding-web-search/internal/identity"
	"testing"
)

func TestProxyModeRequiresOriginProtectionAndPinnedWSS(t *testing.T) {
	c := Defaults()
	c.Public = true
	c.AuthMode = AuthProxy
	c.PublicURL = "wss://relay.test/ws"
	c.Listen = "127.0.0.1:8443"
	c.TrustedProxies = []string{"127.0.0.1/32"}
	if e := c.Validate(); e != nil {
		t.Fatal(e)
	}
	for _, mutate := range []func(*Config){
		func(c *Config) { c.TrustedProxies = nil }, func(c *Config) { c.PublicURL = "ws://relay.test/ws" },
		func(c *Config) { c.AllowInsecureWS = true }, func(c *Config) { c.ProxyClientIPHeader = "Forwarded" },
		func(c *Config) { c.Listen = "203.0.113.1:8443" }, func(c *Config) { c.TLSCert = "cert"; c.TLSKey = "key" },
	} {
		bad := c
		mutate(&bad)
		if bad.Validate() == nil {
			t.Fatalf("unsafe proxy config: %+v", bad)
		}
	}
	c = Defaults()
	c.Peers = []Peer{{URL: "wss://relay.test/ws", AuthMode: AuthProxy}}
	if c.Validate() == nil {
		t.Fatal("proxy peer without pin accepted")
	}
	id, _ := identity.Generate()
	c.Peers[0].PeerID = id.PeerID()
	if e := c.Validate(); e != nil {
		t.Fatal(e)
	}
	c.Peers[0].URL = "ws://relay.test/ws"
	c.AllowInsecureWS = true
	if c.Validate() == nil {
		t.Fatal("proxy peer downgraded to development WS")
	}
}
