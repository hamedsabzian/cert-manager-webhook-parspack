package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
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

// ParsPack answers a delete of an absent record with 400, not 404. CleanUp is
// called repeatedly by cert-manager (challenge turning valid, then the
// finalizer), so that response must be treated as "already gone".
func TestIsRecordNotFound(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"parspack 400 not-found body", &apiError{status: 400, msg: `DELETE .../dns-records: 400 Bad Request: {"success":false,"message":"Records not found to update or delete!","errors":[]}`}, true},
		{"plain 404", &apiError{status: 404, msg: "404 Not Found"}, true},
		{"400 with unrelated message", &apiError{status: 400, msg: "400 Bad Request: invalid ttl"}, false},
		{"500", &apiError{status: 500, msg: "500 Internal Server Error: not found"}, false},
		{"non-api error", errors.New("dial tcp: timeout"), false},
		{"nil", nil, false},
	}
	for _, c := range cases {
		if got := isRecordNotFound(c.err); got != c.want {
			t.Errorf("%s: isRecordNotFound = %v, want %v", c.name, got, c.want)
		}
	}
}

// End-to-end through call(): the exact body ParsPack returned in production
// must come back as an *apiError that isRecordNotFound accepts, while an
// unrelated 400 must still surface as a real error.
func TestCallNotFoundRoundtrip(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		if r.Method == http.MethodDelete {
			w.Write([]byte(`{"success":false,"message":"Records not found to update or delete!","errors":[]}`))
			return
		}
		w.Write([]byte(`{"success":false,"message":"invalid ttl","errors":[]}`))
	}))
	defer srv.Close()

	s := &parspackSolver{http: &http.Client{Timeout: 5 * time.Second}}

	_, err := s.call(http.MethodDelete, srv.URL, "tok", map[string]string{"host": "_acme-challenge"})
	if err == nil {
		t.Fatal("expected error from 400 response")
	}
	if !isRecordNotFound(err) {
		t.Errorf("delete of absent record should be tolerated, got: %v", err)
	}

	_, err = s.call(http.MethodPost, srv.URL, "tok", map[string]string{"host": "_acme-challenge"})
	if err == nil {
		t.Fatal("expected error from 400 response")
	}
	if isRecordNotFound(err) {
		t.Errorf("unrelated 400 must not be swallowed, got: %v", err)
	}
}

// The challenge must not be handed to Let's Encrypt until every authoritative
// nameserver serves the TXT record — ParsPack's pair syncs with a lag, and LE
// validates from multiple vantage points.
func TestCheckPropagated(t *testing.T) {
	ch := &v1alpha1.ChallengeRequest{
		ResolvedFQDN: "_acme-challenge.acme-test.signaldev.ir.",
		ResolvedZone: "signaldev.ir.",
		Key:          "tok-123",
	}
	mk := func(serving map[string][]string, nsErr error) *parspackSolver {
		return &parspackSolver{
			lookupNS: func(zone string) ([]string, error) {
				if zone != "signaldev.ir" {
					return nil, fmt.Errorf("unexpected zone %q", zone)
				}
				if nsErr != nil {
					return nil, nsErr
				}
				return []string{"ns1.example", "ns2.example"}, nil
			},
			lookupTXT: func(ns, fqdn string) ([]string, error) {
				if fqdn != "_acme-challenge.acme-test.signaldev.ir" {
					return nil, fmt.Errorf("unexpected fqdn %q", fqdn)
				}
				return serving[ns], nil
			},
		}
	}

	if err := mk(map[string][]string{"ns1.example": {"tok-123"}, "ns2.example": {"other", "tok-123"}}, nil).checkPropagated(ch); err != nil {
		t.Errorf("both NS serving: want nil, got %v", err)
	}
	if err := mk(map[string][]string{"ns1.example": {"tok-123"}}, nil).checkPropagated(ch); err == nil {
		t.Error("lagging NS: want retry error, got nil")
	}
	if err := mk(map[string][]string{"ns1.example": {"stale"}, "ns2.example": {"stale"}}, nil).checkPropagated(ch); err == nil {
		t.Error("wrong value on both NS: want retry error, got nil")
	}
	if err := mk(nil, errors.New("SERVFAIL")).checkPropagated(ch); err == nil {
		t.Error("NS lookup failure: want error, got nil")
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
