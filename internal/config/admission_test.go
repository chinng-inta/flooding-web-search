package config

import (
	"path/filepath"
	"testing"
)

func TestAdmissionValidation(t *testing.T) {
	if e := Defaults().Validate(); e != nil {
		t.Fatal(e)
	}
	for name, change := range map[string]func(*Config){
		"mode":        func(c *Config) { c.Admission.Mode = "closed" },
		"empty mode":  func(c *Config) { c.Admission.Mode = "" },
		"period":      func(c *Config) { c.Admission.NewcomerPeriod = -1 },
		"successes":   func(c *Config) { c.Admission.NewcomerSuccesses = -1 },
		"newcomers":   func(c *Config) { c.Limits.NewcomerPushDown = -1 },
		"range":       func(c *Config) { c.Limits.PushDownPerRange = 0 },
		"rate only":   func(c *Config) { c.Limits.AddressRate = 1 },
		"burst only":  func(c *Config) { c.Limits.AddressBurst = 1 },
		"rate negate": func(c *Config) { c.Limits.AddressRate, c.Limits.AddressBurst = -1, 1 },
	} {
		c := Defaults()
		change(&c)
		if c.Validate() == nil {
			t.Errorf("%sを受理", name)
		}
	}
	c := Defaults()
	c.KeyPath = filepath.Join("x", "identity.key")
	if got := c.StandingPath(); got != filepath.Join("x", "peer-standings.json") {
		t.Fatal(got)
	}
}
