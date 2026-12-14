package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
	"github.com/cert-manager/cert-manager/pkg/acme/webhook/cmd"
	cmmeta "github.com/cert-manager/cert-manager/pkg/apis/meta/v1"
	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

const (
	defaultAPIBase = "https://my.parspack.com/cdnapi"

	// ParsPack's WAF answers Go's default "Go-http-client/1.1" with a 403
	// "IP Blocked" page from the cluster's egress IP; curl's UA passes.
	userAgent = "curl/8.0"

	// Per-request cap so one wedged API call cannot eat the whole budget.
	requestTimeout = 8 * time.Second
	dnsTimeout     = 5 * time.Second

	// Zone UUIDs are stable. The TTL only bounds how long a zone recreated in
	// ParsPack behind our back stays wrong; a 404 invalidates immediately.
	zoneCacheTTL = time.Hour

	deleteAttempts = 4
)

// Overridden in tests.
var (
	// The webhook is an extension apiserver, and its generic server aborts any
	// handler that outlives the request timeout with "http: Handler timeout".
	// The call is torn down mid-flight — that is how CleanUp's DELETE was lost
	// and TXT records were orphaned. Every handler stays inside this budget and
	// returns an error instead; cert-manager retries the challenge.
	handlerBudget    = 20 * time.Second
	deleteBackoffMin = 250 * time.Millisecond
)

func main() {
	groupName := os.Getenv("GROUP_NAME")
	if groupName == "" {
		panic("GROUP_NAME must be set")
	}
	cmd.RunWebhookServer(groupName, &parspackSolver{})
}

type parspackSolver struct {
	http  *http.Client
	zones zoneCache

	// Injectable for tests; Initialize installs the real implementations.
	getSecret func(ctx context.Context, namespace, name string) (map[string][]byte, error)
	lookupNS  func(ctx context.Context, zone string) ([]string, error)
	lookupTXT func(ctx context.Context, ns, fqdn string) ([]string, error)
}

type parspackConfig struct {
	APIBase           string                   `json:"apiBase"`
	TTL               int                      `json:"ttl"`
	APITokenSecretRef cmmeta.SecretKeySelector `json:"apiTokenSecretRef"`
}

func (s *parspackSolver) Name() string { return "parspack" }

func (s *parspackSolver) Initialize(cfg *rest.Config, _ <-chan struct{}) error {
	cl, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return err
	}
	s.http = &http.Client{Timeout: requestTimeout}
	s.getSecret = func(ctx context.Context, namespace, name string) (map[string][]byte, error) {
		sec, err := cl.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		return sec.Data, nil
	}
	s.lookupNS = defaultLookupNS
	s.lookupTXT = defaultLookupTXT
	return nil
}

func (s *parspackSolver) Present(ch *v1alpha1.ChallengeRequest) error {
	ctx, cancel := context.WithTimeout(context.Background(), handlerBudget)
	defer cancel()

	cfg, token, err := s.configAndToken(ctx, ch)
	if err != nil {
		return err
	}
	host := hostOf(ch.ResolvedFQDN, ch.ResolvedZone)

	err = s.withZone(ctx, cfg, token, ch.ResolvedZone, func(zoneUUID string) error {
		// ParsPack appends when host+type already exists, so a repeated Present
		// would pile up duplicate TXT values. Check first.
		present, err := s.hasTXT(ctx, cfg, token, zoneUUID, host, ch.Key)
		if err != nil || present {
			return err
		}
		_, err = s.call(ctx, http.MethodPost, s.recordsURL(cfg, zoneUUID), token, map[string]any{
			"host":   host,
			"type":   "TXT",
			"ttl":    cfg.TTL,
			"proxy":  "direct",
			"record": map[string]string{"content": ch.Key},
		})
		return err
	})
	if err != nil {
		return err
	}

	// ParsPack's two authoritative nameservers sync with a lag of up to a few
	// minutes, and Let's Encrypt validates from multiple vantage points, so a
	// challenge accepted while one NS is stale fails secondary validation.
	// Hold the challenge back (cert-manager retries Present) until every
	// authoritative NS serves the record.
	return s.checkPropagated(ctx, ch)
}

func (s *parspackSolver) CleanUp(ch *v1alpha1.ChallengeRequest) error {
	ctx, cancel := context.WithTimeout(context.Background(), handlerBudget)
	defer cancel()

	cfg, token, err := s.configAndToken(ctx, ch)
	if err != nil {
		return err
	}
	// Deleting by exact content: a wildcard and its apex produce two live
	// challenges on the same host with different keys, and both records must
	// survive until their own CleanUp.
	body := map[string]any{
		"host":   hostOf(ch.ResolvedFQDN, ch.ResolvedZone),
		"type":   "TXT",
		"record": map[string]string{"content": ch.Key},
	}
	err = s.withZone(ctx, cfg, token, ch.ResolvedZone, func(zoneUUID string) error {
		return s.deleteRecord(ctx, s.recordsURL(cfg, zoneUUID), token, body)
	})
	if isRecordNotFound(err) {
		// cert-manager calls CleanUp again after a successful delete (challenge
		// turning valid, then the finalizer); ParsPack answers the second delete
		// with 400 "Records not found to update or delete!" rather than 404.
		return nil
	}
	return err
}

// deleteRecord retries the DELETE until it lands or the budget runs out. A
// delete that is dropped — a timeout, a 5xx — orphans the TXT record for good:
// cert-manager does not call CleanUp again once the challenge object is gone,
// and Let's Encrypt then rejects the authorization at renewal because the only
// record at the host holds an obsolete key.
func (s *parspackSolver) deleteRecord(ctx context.Context, url, token string, body any) error {
	var err error
	for attempt := 0; ; attempt++ {
		_, err = s.call(ctx, http.MethodDelete, url, token, body)
		if err == nil {
			return nil
		}
		// ParsPack answers a delete of an absent record with 400 "Records not
		// found to update or delete!" — the record is gone, which is the goal.
		// A 404 is a different thing: the zone UUID is stale, so let it out for
		// withZone to refresh instead of reporting a phantom success.
		if isRecordNotFound(err) && !isZoneGone(err) {
			return nil
		}
		if attempt >= deleteAttempts-1 || !isRetryable(err) {
			return err
		}
		if werr := sleepCtx(ctx, deleteBackoffMin<<attempt); werr != nil {
			return errors.Join(err, werr)
		}
	}
}

// isRetryable reports whether a second attempt could plausibly do better:
// transport failures, timeouts and server-side errors. Any other 4xx is the API
// rejecting the request itself and will be rejected identically next time.
func isRetryable(err error) bool {
	var ae *apiError
	if !errors.As(err, &ae) {
		return true // transport error: dial failure, timeout, EOF
	}
	return ae.status >= 500 ||
		ae.status == http.StatusTooManyRequests ||
		ae.status == http.StatusRequestTimeout
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (s *parspackSolver) checkPropagated(ctx context.Context, ch *v1alpha1.ChallengeRequest) error {
	zone := strings.TrimSuffix(ch.ResolvedZone, ".")
	fqdn := strings.TrimSuffix(ch.ResolvedFQDN, ".")
	nss, err := s.lookupNS(ctx, zone)
	if err != nil {
		return fmt.Errorf("finding authoritative nameservers for %s: %w", zone, err)
	}
	if len(nss) == 0 {
		return fmt.Errorf("no authoritative nameservers found for %s", zone)
	}

	// The queries are independent, and a lagging nameserver costs the full DNS
	// timeout — sequentially that was a multiple of it inside a handler that
	// must return quickly.
	errs := make([]error, len(nss))
	var wg sync.WaitGroup
	for i, ns := range nss {
		wg.Add(1)
		go func(i int, ns string) {
			defer wg.Done()
			vals, err := s.lookupTXT(ctx, ns, fqdn)
			switch {
			case err != nil:
				errs[i] = fmt.Errorf("querying %s for TXT %s: %w", ns, fqdn, err)
			case !contains(vals, ch.Key):
				errs[i] = fmt.Errorf("TXT %s not yet served by %s; will retry", fqdn, ns)
			}
		}(i, ns)
	}
	wg.Wait()

	// Report in nameserver order so the same lag produces the same message.
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func contains(vals []string, want string) bool {
	for _, v := range vals {
		if v == want {
			return true
		}
	}
	return false
}

func defaultLookupNS(ctx context.Context, zone string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, dnsTimeout)
	defer cancel()
	recs, err := net.DefaultResolver.LookupNS(ctx, zone)
	if err != nil {
		return nil, err
	}
	nss := make([]string, 0, len(recs))
	for _, r := range recs {
		nss = append(nss, strings.TrimSuffix(r.Host, "."))
	}
	return nss, nil
}

func defaultLookupTXT(ctx context.Context, ns, fqdn string) ([]string, error) {
	r := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: 4 * time.Second}
			return d.DialContext(ctx, network, net.JoinHostPort(ns, "53"))
		},
	}
	ctx, cancel := context.WithTimeout(ctx, dnsTimeout)
	defer cancel()
	vals, err := r.LookupTXT(ctx, fqdn)
	// The record legitimately does not exist yet on a lagging NS; that is a
	// "keep waiting" signal for checkPropagated, not a lookup failure.
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		return nil, nil
	}
	return vals, err
}

// apiError preserves the HTTP status of a failed ParsPack call so callers can
// react to the status code instead of substring-matching the message.
type apiError struct {
	status int
	msg    string
}

func (e *apiError) Error() string { return e.msg }

func isRecordNotFound(err error) bool {
	var ae *apiError
	if !errors.As(err, &ae) {
		return false
	}
	return ae.status == http.StatusNotFound ||
		(ae.status == http.StatusBadRequest && strings.Contains(strings.ToLower(ae.msg), "not found"))
}

// isZoneGone reports a 404 on a zone-scoped URL, i.e. the zone UUID we used is
// no longer valid. ParsPack signals a missing *record* with a 400 instead.
func isZoneGone(err error) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.status == http.StatusNotFound
}

// zoneCache holds zone UUIDs so the 200-entry zone listing is not fetched on
// every Present and CleanUp; that listing was the largest fixed cost in each
// handler.
type zoneCache struct {
	mu  sync.Mutex
	m   map[string]zoneEntry
	ttl time.Duration // zero means zoneCacheTTL
}

type zoneEntry struct {
	uuid    string
	expires time.Time
}

func (c *zoneCache) get(key string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok || time.Now().After(e.expires) {
		return "", false
	}
	return e.uuid, true
}

func (c *zoneCache) put(key, uuid string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ttl := c.ttl
	if ttl == 0 {
		ttl = zoneCacheTTL
	}
	if c.m == nil {
		c.m = make(map[string]zoneEntry)
	}
	c.m[key] = zoneEntry{uuid: uuid, expires: time.Now().Add(ttl)}
}

func (c *zoneCache) drop(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, key)
}

func zoneKey(apiBase, zone string) string {
	return strings.ToLower(apiBase + "|" + strings.TrimSuffix(zone, "."))
}

// withZone runs fn against the zone's UUID, taking it from the cache when
// possible. If a cached UUID draws a 404 it no longer names a zone, so the
// entry is dropped and fn runs once more against a freshly looked-up UUID.
func (s *parspackSolver) withZone(ctx context.Context, cfg parspackConfig, token, zone string, fn func(zoneUUID string) error) error {
	key := zoneKey(cfg.APIBase, zone)
	uuid, cached := s.zones.get(key)
	if !cached {
		var err error
		if uuid, err = s.fetchZoneUUID(ctx, cfg, token, zone); err != nil {
			return err
		}
		s.zones.put(key, uuid)
	}

	err := fn(uuid)
	if !cached || !isZoneGone(err) {
		return err
	}

	s.zones.drop(key)
	uuid, lerr := s.fetchZoneUUID(ctx, cfg, token, zone)
	if lerr != nil {
		return lerr
	}
	s.zones.put(key, uuid)
	return fn(uuid)
}

func (s *parspackSolver) configAndToken(ctx context.Context, ch *v1alpha1.ChallengeRequest) (parspackConfig, string, error) {
	cfg, err := loadConfig(ch.Config)
	if err != nil {
		return cfg, "", err
	}
	token, err := s.token(ctx, cfg, ch.ResourceNamespace)
	return cfg, token, err
}

func loadConfig(raw *extapi.JSON) (parspackConfig, error) {
	cfg := parspackConfig{APIBase: defaultAPIBase, TTL: 60}
	if raw == nil {
		return cfg, fmt.Errorf("no solver config provided")
	}
	if err := json.Unmarshal(raw.Raw, &cfg); err != nil {
		return cfg, fmt.Errorf("decoding solver config: %w", err)
	}
	if cfg.APIBase == "" {
		cfg.APIBase = defaultAPIBase
	}
	if cfg.TTL == 0 {
		cfg.TTL = 60
	}
	return cfg, nil
}

func (s *parspackSolver) token(ctx context.Context, cfg parspackConfig, ns string) (string, error) {
	ref := cfg.APITokenSecretRef
	if ref.Name == "" {
		return "", fmt.Errorf("apiTokenSecretRef.name is required")
	}
	data, err := s.getSecret(ctx, ns, ref.Name)
	if err != nil {
		return "", fmt.Errorf("getting secret %s/%s: %w", ns, ref.Name, err)
	}
	key := ref.Key
	if key == "" {
		key = "apiToken"
	}
	v, ok := data[key]
	if !ok {
		return "", fmt.Errorf("key %q not found in secret %s/%s", key, ns, ref.Name)
	}
	return strings.TrimSpace(string(v)), nil
}

func (s *parspackSolver) recordsURL(cfg parspackConfig, zoneUUID string) string {
	return fmt.Sprintf("%s/external/api/v2/zones/%s/dns-records", cfg.APIBase, zoneUUID)
}

func (s *parspackSolver) fetchZoneUUID(ctx context.Context, cfg parspackConfig, token, zone string) (string, error) {
	want := strings.TrimSuffix(zone, ".")
	// ponytail: one unpaginated page of zones; add a ?page= loop if the account ever exceeds 200
	raw, err := s.call(ctx, http.MethodGet, cfg.APIBase+"/external/api/v1/zones?per_page=200", token, nil)
	if err != nil {
		return "", err
	}
	var out struct {
		Data []struct {
			UUID         string `json:"uuid"`
			TargetDomain string `json:"target_domain"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("decoding zone list: %w", err)
	}
	for _, z := range out.Data {
		if strings.EqualFold(strings.TrimSuffix(z.TargetDomain, "."), want) {
			return z.UUID, nil
		}
	}
	return "", fmt.Errorf("zone %q not found in ParsPack account", want)
}

func (s *parspackSolver) hasTXT(ctx context.Context, cfg parspackConfig, token, zoneUUID, host, value string) (bool, error) {
	raw, err := s.call(ctx, http.MethodGet, s.recordsURL(cfg, zoneUUID), token, nil)
	if err != nil {
		return false, err
	}
	var out struct {
		Data []struct {
			Type    string `json:"type"`
			Host    string `json:"host"`
			Records []struct {
				Content string `json:"content"`
			} `json:"records"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return false, fmt.Errorf("decoding record list: %w", err)
	}
	for _, rec := range out.Data {
		if !strings.EqualFold(rec.Type, "TXT") || !strings.EqualFold(rec.Host, host) {
			continue
		}
		for _, r := range rec.Records {
			// ParsPack echoes TXT content wrapped in quotes
			if strings.Trim(r.Content, `"`) == value {
				return true, nil
			}
		}
	}
	return false, nil
}

func (s *parspackSolver) call(ctx context.Context, method, url, token string, body any) ([]byte, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &apiError{
			status: resp.StatusCode,
			msg:    fmt.Sprintf("%s %s: %s: %s", method, url, resp.Status, strings.TrimSpace(string(out))),
		}
	}
	return out, nil
}

// hostOf turns an ACME FQDN into the record host ParsPack expects,
// e.g. ("_acme-challenge.bots.drserita.com.", "drserita.com.") -> "_acme-challenge.bots"
func hostOf(fqdn, zone string) string {
	f := strings.TrimSuffix(fqdn, ".")
	z := strings.TrimSuffix(zone, ".")
	if strings.EqualFold(f, z) {
		return "@"
	}
	return strings.TrimSuffix(f, "."+z)
}
