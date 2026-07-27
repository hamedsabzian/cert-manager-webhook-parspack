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
	"time"

	"github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
	"github.com/cert-manager/cert-manager/pkg/acme/webhook/cmd"
	cmmeta "github.com/cert-manager/cert-manager/pkg/apis/meta/v1"
	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

const defaultAPIBase = "https://my.parspack.com/cdnapi"

func main() {
	groupName := os.Getenv("GROUP_NAME")
	if groupName == "" {
		panic("GROUP_NAME must be set")
	}
	cmd.RunWebhookServer(groupName, &parspackSolver{})
}

type parspackSolver struct {
	k8s  *kubernetes.Clientset
	http *http.Client
	// Injectable for tests; Initialize installs the real implementations.
	lookupNS  func(zone string) ([]string, error)
	lookupTXT func(ns, fqdn string) ([]string, error)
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
	s.k8s = cl
	s.http = &http.Client{Timeout: 30 * time.Second}
	s.lookupNS = defaultLookupNS
	s.lookupTXT = defaultLookupTXT
	return nil
}

func (s *parspackSolver) Present(ch *v1alpha1.ChallengeRequest) error {
	cfg, token, zoneUUID, err := s.resolve(ch)
	if err != nil {
		return err
	}
	host := hostOf(ch.ResolvedFQDN, ch.ResolvedZone)

	// ParsPack appends when host+type already exists, so a repeated Present would
	// pile up duplicate TXT values. Check first.
	present, err := s.hasTXT(cfg, token, zoneUUID, host, ch.Key)
	if err != nil {
		return err
	}
	if !present {
		_, err = s.call(http.MethodPost, s.recordsURL(cfg, zoneUUID), token, map[string]any{
			"host":   host,
			"type":   "TXT",
			"ttl":    cfg.TTL,
			"proxy":  "direct",
			"record": map[string]string{"content": ch.Key},
		})
		if err != nil {
			return err
		}
	}

	// ParsPack's two authoritative nameservers sync with a lag of up to a few
	// minutes, and Let's Encrypt validates from multiple vantage points, so a
	// challenge accepted while one NS is stale fails secondary validation.
	// Hold the challenge back (cert-manager retries Present) until every
	// authoritative NS serves the record.
	return s.checkPropagated(ch)
}

func (s *parspackSolver) checkPropagated(ch *v1alpha1.ChallengeRequest) error {
	zone := strings.TrimSuffix(ch.ResolvedZone, ".")
	fqdn := strings.TrimSuffix(ch.ResolvedFQDN, ".")
	nss, err := s.lookupNS(zone)
	if err != nil {
		return fmt.Errorf("finding authoritative nameservers for %s: %w", zone, err)
	}
	if len(nss) == 0 {
		return fmt.Errorf("no authoritative nameservers found for %s", zone)
	}
	for _, ns := range nss {
		vals, err := s.lookupTXT(ns, fqdn)
		if err != nil {
			return fmt.Errorf("querying %s for TXT %s: %w", ns, fqdn, err)
		}
		found := false
		for _, v := range vals {
			if v == ch.Key {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("TXT %s not yet served by %s; will retry", fqdn, ns)
		}
	}
	return nil
}

func defaultLookupNS(zone string) ([]string, error) {
	recs, err := net.LookupNS(zone)
	if err != nil {
		return nil, err
	}
	nss := make([]string, 0, len(recs))
	for _, r := range recs {
		nss = append(nss, strings.TrimSuffix(r.Host, "."))
	}
	return nss, nil
}

func defaultLookupTXT(ns, fqdn string) ([]string, error) {
	r := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: 4 * time.Second}
			return d.DialContext(ctx, network, net.JoinHostPort(ns, "53"))
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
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

func (s *parspackSolver) CleanUp(ch *v1alpha1.ChallengeRequest) error {
	cfg, token, zoneUUID, err := s.resolve(ch)
	if err != nil {
		return err
	}
	_, err = s.call(http.MethodDelete, s.recordsURL(cfg, zoneUUID), token, map[string]any{
		"host":   hostOf(ch.ResolvedFQDN, ch.ResolvedZone),
		"type":   "TXT",
		"record": map[string]string{"content": ch.Key},
	})
	if isRecordNotFound(err) {
		// cert-manager calls CleanUp again after a successful delete (challenge
		// turning valid, then the finalizer); ParsPack answers the second delete
		// with 400 "Records not found to update or delete!" rather than 404.
		return nil
	}
	return err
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

func (s *parspackSolver) resolve(ch *v1alpha1.ChallengeRequest) (parspackConfig, string, string, error) {
	cfg, err := loadConfig(ch.Config)
	if err != nil {
		return cfg, "", "", err
	}
	token, err := s.token(cfg, ch.ResourceNamespace)
	if err != nil {
		return cfg, "", "", err
	}
	zoneUUID, err := s.zoneUUID(cfg, token, ch.ResolvedZone)
	return cfg, token, zoneUUID, err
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

func (s *parspackSolver) token(cfg parspackConfig, ns string) (string, error) {
	ref := cfg.APITokenSecretRef
	if ref.Name == "" {
		return "", fmt.Errorf("apiTokenSecretRef.name is required")
	}
	sec, err := s.k8s.CoreV1().Secrets(ns).Get(context.TODO(), ref.Name, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("getting secret %s/%s: %w", ns, ref.Name, err)
	}
	key := ref.Key
	if key == "" {
		key = "apiToken"
	}
	v, ok := sec.Data[key]
	if !ok {
		return "", fmt.Errorf("key %q not found in secret %s/%s", key, ns, ref.Name)
	}
	return strings.TrimSpace(string(v)), nil
}

func (s *parspackSolver) recordsURL(cfg parspackConfig, zoneUUID string) string {
	return fmt.Sprintf("%s/external/api/v2/zones/%s/dns-records", cfg.APIBase, zoneUUID)
}

func (s *parspackSolver) zoneUUID(cfg parspackConfig, token, zone string) (string, error) {
	want := strings.TrimSuffix(zone, ".")
	// ponytail: one unpaginated page of zones; add a ?page= loop if the account ever exceeds 200
	raw, err := s.call(http.MethodGet, cfg.APIBase+"/external/api/v1/zones?per_page=200", token, nil)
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

func (s *parspackSolver) hasTXT(cfg parspackConfig, token, zoneUUID, host, value string) (bool, error) {
	raw, err := s.call(http.MethodGet, s.recordsURL(cfg, zoneUUID), token, nil)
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

func (s *parspackSolver) call(method, url, token string, body any) ([]byte, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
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
