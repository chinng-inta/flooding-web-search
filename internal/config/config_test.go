package config

import "testing"

func TestLocalAPIAndTLSRequired(t *testing.T) {
	c := Defaults()
	if e := c.Validate(); e != nil {
		t.Fatal(e)
	}
	c.APIListen = "0.0.0.0:8080"
	if e := c.Validate(); e == nil {
		t.Fatal("外部API公開を受理")
	}
	c.APIListen = "127.0.0.1:8080"
	c.Public = true
	if e := c.Validate(); e == nil {
		t.Fatal("平文公開ピアを受理")
	}
	c.AllowInsecureWS = true
	if e := c.Validate(); e != nil {
		t.Fatal(e)
	}
	c.Crawl = true
	if e := c.Validate(); e == nil {
		t.Fatal("MVPクロールを受理")
	}
}
