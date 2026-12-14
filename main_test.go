package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

// A missing record and a stale zone UUID must stay distinguishable: the first
// is a success for CleanUp, the second has to invalidate the cache and retry.
func TestIsZoneGone(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"404", &apiError{status: 404, msg: "404 Not Found"}, true},
		{"parspack 400 not-found body", &apiError{status: 400, msg: `400 Bad Request: {"message":"Records not found to update or delete!"}`}, false},
		{"non-api error", errors.New("dial tcp: timeout"), false},
		{"nil", nil, false},
	}
	for _, c := range cases {
		if got := isZoneGone(c.err); got != c.want {
			t.Errorf("%s: isZoneGone = %v, want %v", c.name, got, c.want)
		}
	}
}

// Only failures a second attempt could survive are worth the budget: a 400 for
// a malformed request will be a 400 again.
func TestIsRetryable(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"transport error", errors.New("dial tcp: i/o timeout"), true},
		{"500", &apiError{status: 500}, true},
		{"502", &apiError{status: 502}, true},
		{"429", &apiError{status: 429}, true},
		{"408", &apiError{status: 408}, true},
		{"400", &apiError{status: 400}, false},
		{"401", &apiError{status: 401}, false},
		{"404", &apiError{status: 404}, false},
	}
	for _, c := range cases {
		if got := isRetryable(c.err); got != c.want {
			t.Errorf("%s: isRetryable = %v, want %v", c.name, got, c.want)
		}
	}
}

// ParsPack's WAF blocks Go's default User-Agent; every API call must override it.
func TestCallSetsUserAgent(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.UserAgent()
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	s := &parspackSolver{http: &http.Client{Timeout: 5 * time.Second}}
	if _, err := s.call(context.Background(), http.MethodGet, srv.URL, "tok", nil); err != nil {
		t.Fatal(err)
	}
	if got != userAgent {
		t.Errorf("User-Agent = %q, want %q", got, userAgent)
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

	_, err := s.call(context.Background(), http.MethodDelete, srv.URL, "tok", map[string]string{"host": "_acme-challenge"})
	if err == nil {
		t.Fatal("expected error from 400 response")
	}
	if !isRecordNotFound(err) {
		t.Errorf("delete of absent record should be tolerated, got: %v", err)
	}

	_, err = s.call(context.Background(), http.MethodPost, srv.URL, "tok", map[string]string{"host": "_acme-challenge"})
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
			lookupNS: func(_ context.Context, zone string) ([]string, error) {
				if zone != "signaldev.ir" {
					return nil, fmt.Errorf("unexpected zone %q", zone)
				}
				if nsErr != nil {
					return nil, nsErr
				}
				return []string{"ns1.example", "ns2.example"}, nil
			},
			lookupTXT: func(_ context.Context, ns, fqdn string) ([]string, error) {
				if fqdn != "_acme-challenge.acme-test.signaldev.ir" {
					return nil, fmt.Errorf("unexpected fqdn %q", fqdn)
				}
				return serving[ns], nil
			},
		}
	}

	ctx := context.Background()
	if err := mk(map[string][]string{"ns1.example": {"tok-123"}, "ns2.example": {"other", "tok-123"}}, nil).checkPropagated(ctx, ch); err != nil {
		t.Errorf("both NS serving: want nil, got %v", err)
	}
	if err := mk(map[string][]string{"ns1.example": {"tok-123"}}, nil).checkPropagated(ctx, ch); err == nil {
		t.Error("lagging NS: want retry error, got nil")
	}
	if err := mk(map[string][]string{"ns1.example": {"stale"}, "ns2.example": {"stale"}}, nil).checkPropagated(ctx, ch); err == nil {
		t.Error("wrong value on both NS: want retry error, got nil")
	}
	if err := mk(nil, errors.New("SERVFAIL")).checkPropagated(ctx, ch); err == nil {
		t.Error("NS lookup failure: want error, got nil")
	}
}

// Sequential per-nameserver lookups cost the DNS timeout once per NS inside a
// handler that must return well before the apiserver's deadline.
func TestCheckPropagatedQueriesNameserversConcurrently(t *testing.T) {
	const perLookup = 150 * time.Millisecond
	ch := &v1alpha1.ChallengeRequest{
		ResolvedFQDN: "_acme-challenge.example.com.",
		ResolvedZone: "example.com.",
		Key:          "key-1",
	}
	s := &parspackSolver{
		lookupNS: func(context.Context, string) ([]string, error) {
			return []string{"ns1.example", "ns2.example", "ns3.example"}, nil
		},
		lookupTXT: func(context.Context, string, string) ([]string, error) {
			time.Sleep(perLookup)
			return []string{"key-1"}, nil
		},
	}

	start := time.Now()
	if err := s.checkPropagated(context.Background(), ch); err != nil {
		t.Fatalf("want nil, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*perLookup {
		t.Errorf("3 lookups of %v took %v; they are not running concurrently", perLookup, elapsed)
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

func TestZoneCacheExpires(t *testing.T) {
	c := &zoneCache{ttl: 20 * time.Millisecond}
	c.put("k", "uuid-1")
	if got, ok := c.get("k"); !ok || got != "uuid-1" {
		t.Fatalf("get = %q, %v; want uuid-1, true", got, ok)
	}
	time.Sleep(40 * time.Millisecond)
	if _, ok := c.get("k"); ok {
		t.Error("entry outlived its TTL")
	}
	c.put("k", "uuid-2")
	c.drop("k")
	if _, ok := c.get("k"); ok {
		t.Error("dropped entry still cached")
	}
}

// --- fake ParsPack API -------------------------------------------------------

type fakeContent struct {
	Content string `json:"content"`
}

type fakeRecord struct {
	Type    string        `json:"type"`
	Host    string        `json:"host"`
	Records []fakeContent `json:"records"`
}

// fakeAPI stands in for the ParsPack CDN API: a single zone, TXT contents held
// per host, and per-endpoint hit counters so tests can assert what was called.
type fakeAPI struct {
	mu   sync.Mutex
	uuid string
	txt  map[string][]string // host -> TXT contents

	zoneGET, recGET, post, del int

	// fail optionally forces a failure response. n is the number of calls of
	// that method so far, this one included.
	fail  func(method string, n int) (status int, body string, ok bool)
	delay time.Duration
}

func newFakeAPI(t *testing.T) (*fakeAPI, string) {
	f := &fakeAPI{uuid: "zone-uuid-1", txt: map[string][]string{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")

	if strings.Contains(r.URL.Path, "/v1/zones") {
		f.zoneGET++
		fmt.Fprintf(w, `{"data":[{"uuid":%q,"target_domain":"example.com"}]}`, f.uuid)
		return
	}

	// /external/api/v2/zones/{uuid}/dns-records
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 2 || parts[len(parts)-2] != f.uuid {
		reply(w, http.StatusNotFound, `{"success":false,"message":"Zone not found"}`)
		return
	}

	var body struct {
		Host   string            `json:"host"`
		Record map[string]string `json:"record"`
	}
	json.NewDecoder(r.Body).Decode(&body)

	switch r.Method {
	case http.MethodGet:
		f.recGET++
		if status, msg, ok := f.fails(r.Method, f.recGET); ok {
			reply(w, status, msg)
			return
		}
		recs := []fakeRecord{}
		for host, vals := range f.txt {
			rec := fakeRecord{Type: "TXT", Host: host}
			for _, v := range vals {
				// ParsPack echoes TXT content wrapped in quotes.
				rec.Records = append(rec.Records, fakeContent{Content: `"` + v + `"`})
			}
			recs = append(recs, rec)
		}
		json.NewEncoder(w).Encode(map[string]any{"data": recs})

	case http.MethodPost:
		f.post++
		if status, msg, ok := f.fails(r.Method, f.post); ok {
			reply(w, status, msg)
			return
		}
		f.txt[body.Host] = append(f.txt[body.Host], body.Record["content"])
		io.WriteString(w, `{"success":true}`)

	case http.MethodDelete:
		f.del++
		if status, msg, ok := f.fails(r.Method, f.del); ok {
			reply(w, status, msg)
			return
		}
		vals := f.txt[body.Host]
		for i, v := range vals {
			if v == body.Record["content"] {
				f.txt[body.Host] = append(vals[:i:i], vals[i+1:]...)
				io.WriteString(w, `{"success":true}`)
				return
			}
		}
		reply(w, http.StatusBadRequest, `{"success":false,"message":"Records not found to update or delete!","errors":[]}`)

	default:
		reply(w, http.StatusMethodNotAllowed, `{"success":false}`)
	}
}

func (f *fakeAPI) fails(method string, n int) (int, string, bool) {
	if f.fail == nil {
		return 0, "", false
	}
	return f.fail(method, n)
}

func (f *fakeAPI) contents(host string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.txt[host]...)
}

func (f *fakeAPI) counts() (zoneGET, recGET, post, del int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.zoneGET, f.recGET, f.post, f.del
}

func reply(w http.ResponseWriter, status int, body string) {
	w.WriteHeader(status)
	io.WriteString(w, body)
}

func testSolver() *parspackSolver {
	return &parspackSolver{
		http: &http.Client{Timeout: requestTimeout},
		getSecret: func(context.Context, string, string) (map[string][]byte, error) {
			return map[string][]byte{"apiToken": []byte("tok")}, nil
		},
		lookupNS: func(context.Context, string) ([]string, error) {
			return []string{"ns1.example"}, nil
		},
	}
}

// servingKeys makes the propagation gate pass for exactly the given keys.
func servingKeys(keys ...string) func(context.Context, string, string) ([]string, error) {
	return func(context.Context, string, string) ([]string, error) { return keys, nil }
}

func challengeFor(apiBase, key string) *v1alpha1.ChallengeRequest {
	return &v1alpha1.ChallengeRequest{
		ResolvedFQDN:      "_acme-challenge.example.com.",
		ResolvedZone:      "example.com.",
		ResourceNamespace: "cert-manager",
		Key:               key,
		Config:            jsonRaw(fmt.Sprintf(`{"apiBase":%q,"apiTokenSecretRef":{"name":"parspack-token"}}`, apiBase)),
	}
}

// --- handlers ----------------------------------------------------------------

// The zone listing is 200 entries and was fetched on every Present and CleanUp.
// It must be fetched once and then reused.
func TestZoneUUIDIsCachedAcrossCalls(t *testing.T) {
	api, base := newFakeAPI(t)
	s := testSolver()
	s.lookupTXT = servingKeys("key-1")

	for i := 0; i < 3; i++ {
		if err := s.Present(challengeFor(base, "key-1")); err != nil {
			t.Fatalf("Present #%d: %v", i, err)
		}
	}
	if err := s.CleanUp(challengeFor(base, "key-1")); err != nil {
		t.Fatalf("CleanUp: %v", err)
	}

	zoneGET, _, post, _ := api.counts()
	if zoneGET != 1 {
		t.Errorf("zone listing fetched %d times, want 1", zoneGET)
	}
	// hasTXT still guards against ParsPack appending duplicate values.
	if post != 1 {
		t.Errorf("POST issued %d times, want 1", post)
	}
}

// A cached UUID can go stale. A 404 from the record endpoint is the signal, and
// the call must then succeed against a freshly looked-up UUID.
func TestStaleZoneUUIDIsRefreshedOn404(t *testing.T) {
	api, base := newFakeAPI(t)
	s := testSolver()
	s.lookupTXT = servingKeys("key-1", "key-2")

	if err := s.Present(challengeFor(base, "key-1")); err != nil {
		t.Fatalf("first Present: %v", err)
	}

	api.mu.Lock()
	api.uuid = "zone-uuid-2" // the cached UUID now 404s
	api.mu.Unlock()

	if err := s.Present(challengeFor(base, "key-2")); err != nil {
		t.Fatalf("Present after zone UUID change: %v", err)
	}

	zoneGET, _, post, _ := api.counts()
	if zoneGET != 2 {
		t.Errorf("zone listing fetched %d times, want 2 (one refresh)", zoneGET)
	}
	if post != 2 {
		t.Errorf("POST issued %d times, want 2", post)
	}
	if got := api.contents("_acme-challenge"); len(got) != 2 {
		t.Errorf("TXT contents = %v, want both keys", got)
	}
}

// A wildcard and its apex are two live challenges on the same host. Present
// must add the second key without disturbing the first, and CleanUp must remove
// only its own.
func TestConcurrentChallengesOnSameHostCoexist(t *testing.T) {
	api, base := newFakeAPI(t)
	s := testSolver()
	s.lookupTXT = servingKeys("key-1", "key-2")

	if err := s.Present(challengeFor(base, "key-1")); err != nil {
		t.Fatalf("Present key-1: %v", err)
	}
	if err := s.Present(challengeFor(base, "key-2")); err != nil {
		t.Fatalf("Present key-2: %v", err)
	}
	if got := api.contents("_acme-challenge"); len(got) != 2 {
		t.Fatalf("TXT contents = %v, want both keys", got)
	}

	if err := s.CleanUp(challengeFor(base, "key-1")); err != nil {
		t.Fatalf("CleanUp key-1: %v", err)
	}
	if got := api.contents("_acme-challenge"); len(got) != 1 || got[0] != "key-2" {
		t.Errorf("TXT contents after CleanUp = %v, want [key-2]", got)
	}
}

// A dropped DELETE orphans the record for good — cert-manager does not call
// CleanUp again once the challenge object is gone.
func TestCleanUpRetriesFailedDelete(t *testing.T) {
	restore := deleteBackoffMin
	deleteBackoffMin = time.Millisecond
	t.Cleanup(func() { deleteBackoffMin = restore })

	api, base := newFakeAPI(t)
	api.fail = func(method string, n int) (int, string, bool) {
		if method == http.MethodDelete && n < 3 {
			return http.StatusBadGateway, `{"success":false,"message":"upstream"}`, true
		}
		return 0, "", false
	}
	s := testSolver()
	s.lookupTXT = servingKeys("key-1")

	if err := s.Present(challengeFor(base, "key-1")); err != nil {
		t.Fatalf("Present: %v", err)
	}
	if err := s.CleanUp(challengeFor(base, "key-1")); err != nil {
		t.Fatalf("CleanUp: %v", err)
	}
	if _, _, _, del := api.counts(); del != 3 {
		t.Errorf("DELETE attempted %d times, want 3", del)
	}
	if got := api.contents("_acme-challenge"); len(got) != 0 {
		t.Errorf("record survived CleanUp: %v", got)
	}
}

func TestCleanUpGivesUpAfterBoundedAttempts(t *testing.T) {
	restore := deleteBackoffMin
	deleteBackoffMin = time.Millisecond
	t.Cleanup(func() { deleteBackoffMin = restore })

	api, base := newFakeAPI(t)
	api.fail = func(method string, n int) (int, string, bool) {
		if method == http.MethodDelete {
			return http.StatusInternalServerError, `{"success":false}`, true
		}
		return 0, "", false
	}
	s := testSolver()

	if err := s.CleanUp(challengeFor(base, "key-1")); err == nil {
		t.Fatal("want error after exhausting attempts, got nil")
	}
	if _, _, _, del := api.counts(); del != deleteAttempts {
		t.Errorf("DELETE attempted %d times, want %d", del, deleteAttempts)
	}
}

// ParsPack answers a repeated delete with 400 "Records not found"; that is the
// steady state, not a failure, and must not burn retries.
func TestCleanUpToleratesAlreadyDeletedWithoutRetrying(t *testing.T) {
	api, base := newFakeAPI(t)
	s := testSolver()

	if err := s.CleanUp(challengeFor(base, "key-1")); err != nil {
		t.Fatalf("CleanUp of absent record: %v", err)
	}
	if _, _, _, del := api.counts(); del != 1 {
		t.Errorf("DELETE attempted %d times, want 1", del)
	}
}

// A request the API rejects on its merits will be rejected identically next
// time; retrying it only spends the handler's budget.
func TestCleanUpDoesNotRetryClientError(t *testing.T) {
	api, base := newFakeAPI(t)
	api.fail = func(method string, n int) (int, string, bool) {
		if method == http.MethodDelete {
			return http.StatusBadRequest, `{"success":false,"message":"invalid ttl"}`, true
		}
		return 0, "", false
	}
	s := testSolver()

	if err := s.CleanUp(challengeFor(base, "key-1")); err == nil {
		t.Fatal("want error, got nil")
	}
	if _, _, _, del := api.counts(); del != 1 {
		t.Errorf("DELETE attempted %d times, want 1", del)
	}
}

// The handler must return an error of its own rather than be torn down by the
// apiserver's request timeout mid-call.
func TestHandlersReturnWithinBudget(t *testing.T) {
	restore := handlerBudget
	handlerBudget = 150 * time.Millisecond
	t.Cleanup(func() { handlerBudget = restore })

	api, base := newFakeAPI(t)
	api.delay = 2 * time.Second
	s := testSolver()
	s.lookupTXT = servingKeys("key-1")

	for _, tc := range []struct {
		name string
		run  func() error
	}{
		{"Present", func() error { return s.Present(challengeFor(base, "key-1")) }},
		{"CleanUp", func() error { return s.CleanUp(challengeFor(base, "key-1")) }},
	} {
		start := time.Now()
		err := tc.run()
		elapsed := time.Since(start)
		if err == nil {
			t.Errorf("%s: want error from exceeded budget, got nil", tc.name)
		}
		if elapsed > time.Second {
			t.Errorf("%s took %v, want it bounded near the %v budget", tc.name, elapsed, handlerBudget)
		}
	}
}

// The propagation gate holds the challenge back by returning an error, so
// cert-manager retries Present later instead of the handler sleeping.
func TestPresentCreatesRecordThenWaitsForPropagation(t *testing.T) {
	api, base := newFakeAPI(t)
	s := testSolver()
	s.lookupTXT = servingKeys() // nothing served yet

	err := s.Present(challengeFor(base, "key-1"))
	if err == nil {
		t.Fatal("want retry error while the nameservers lag, got nil")
	}
	if !strings.Contains(err.Error(), "not yet served") {
		t.Errorf("unexpected error: %v", err)
	}
	if got := api.contents("_acme-challenge"); len(got) != 1 || got[0] != "key-1" {
		t.Errorf("record was not created: %v", got)
	}

	s.lookupTXT = servingKeys("key-1")
	if err := s.Present(challengeFor(base, "key-1")); err != nil {
		t.Fatalf("Present once propagated: %v", err)
	}
	if _, _, post, _ := api.counts(); post != 1 {
		t.Errorf("POST issued %d times, want 1 — the retry must not duplicate the record", post)
	}
}
