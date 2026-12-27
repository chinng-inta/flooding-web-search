package config

import "testing"

func TestProxyWildcardNeedsExplicitProtectedNetworkConsent(t *testing.T) {
	c := Defaults()
	c.Public = true
	c.AuthMode = AuthProxy
	c.PublicURL = "wss://e.test/ws"
	c.TrustedProxies = []string{"127.0.0.1/32"}
	for _, listen := range []string{":8443", "0.0.0.0:8443", "[::]:8443"} {
		c.Listen = listen
		if c.Validate() == nil {
			t.Fatal("implicit wildcard accepted", listen)
		}
	}
	c.Listen = "0.0.0.0:8443"
	c.ProxyAllowWildcard = true
	if e := c.Validate(); e != nil {
		t.Fatal(e)
	}
	c.Listen = ":8443"
	if c.Validate() == nil {
		t.Fatal("empty host is not explicit wildcard")
	}
}
func TestExplicitTLSCannotBecomeDevelopment(t *testing.T) {
	c := Defaults()
	c.AllowInsecureWS = true
	c.Peers = []Peer{{URL: "ws://e.test/ws", AuthMode: AuthTLS}}
	if c.Validate() == nil {
		t.Fatal("explicit TLS downgraded")
	}
	c.Peers[0].AuthMode = ""
	if e := c.Validate(); e != nil {
		t.Fatal("implicit development unavailable", e)
	}
}
