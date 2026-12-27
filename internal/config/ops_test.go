package config

import (
	"strings"
	"testing"
	"time"
)

func TestAlertsValidation(t *testing.T) {
	for raw, ok := range map[string]bool{
		"": true, "https://alerts.example/x": true, "http://127.0.0.1:9000/x": true,
		"http://alerts.example/secret": false, "ftp://alerts.example/secret": false, "https:///secret": false, "://secret": false,
	} {
		c := Defaults()
		c.Alerts.WebhookURL = raw
		e := c.Validate()
		if (e == nil) != ok {
			t.Errorf("%q: %v", raw, e)
		}
		if e != nil && strings.Contains(e.Error(), "secret") {
			t.Errorf("エラーにURLが含まれる: %v", e)
		}
	}
	c := Defaults()
	c.Alerts.CertificateWarnBefore = -time.Second
	if c.Validate() == nil {
		t.Error("負の期間を受け付けた")
	}
}
