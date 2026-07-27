package main

import (
	"testing"

	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

func jsonRaw(s string) *extapi.JSON { return &extapi.JSON{Raw: []byte(s)} }

func TestHostOf(t *testing.T) {
	cases := []struct{ fqdn, zone, want string }{
		{"_acme-challenge.bots.drserita.com.", "drserita.com.", "_acme-challenge.bots"},
		{"_acme-challenge.drserita.com.", "drserita.com.", "_acme-challenge"},
		{"_acme-challenge.a.b.c.signaldev.ir.", "signaldev.ir.", "_acme-challenge.a.b.c"},
		{"drserita.com.", "drserita.com.", "@"},
		{"DrSerita.com.", "drserita.com.", "@"},
		{"_acme-challenge.bots.drserita.com", "drserita.com", "_acme-challenge.bots"},
	}
	for _, c := range cases {
		if got := hostOf(c.fqdn, c.zone); got != c.want {
			t.Errorf("hostOf(%q, %q) = %q, want %q", c.fqdn, c.zone, got, c.want)
		}
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := loadConfig(jsonRaw(`{"apiTokenSecretRef":{"name":"parspack-token","key":"apiToken"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.APIBase != defaultAPIBase {
		t.Errorf("apiBase = %q, want default", cfg.APIBase)
	}
	if cfg.TTL != 60 {
		t.Errorf("ttl = %d, want 60", cfg.TTL)
	}
	if cfg.APITokenSecretRef.Name != "parspack-token" {
		t.Errorf("secret name = %q", cfg.APITokenSecretRef.Name)
	}
}
