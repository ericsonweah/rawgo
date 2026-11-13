package acme

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// OIDACMEIdentifier is RFC 8737 id-pe-acmeIdentifier (1.3.6.1.5.5.7.1.31).
var OIDACMEIdentifier = asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 1, 31}

const (
	ChallengeHTTP01    = "http-01"
	ChallengeTLSALPN01 = "tls-alpn-01"
	ChallengeDNS01     = "dns-01"

	// LetsEncryptStagingDirectoryURL is the official Let's Encrypt ACME v2 Staging directory endpoint.
	LetsEncryptStagingDirectoryURL = "https://acme-staging-v02.api.letsencrypt.org/directory"
	// LetsEncryptProductionDirectoryURL is the official Let's Encrypt ACME v2 Production directory endpoint.
	LetsEncryptProductionDirectoryURL = "https://acme-v02.api.letsencrypt.org/directory"

	maxACMEResponseBytes = 2 << 20 // 2 MiB bounded ACME payload read
)

// Account represents an RFC 8555 ACME v2 account resource.
type Account struct {
	Status  string   `json:"status"`
	Contact []string `json:"contact,omitempty"`
}

// Directory holds the RFC 8555 ACME v2 endpoint URLs discovered from the directory URL.
type Directory struct {
	NewNonce   string `json:"newNonce"`
	NewAccount string `json:"newAccount"`
	NewOrder   string `json:"newOrder"`
	RevokeCert string `json:"revokeCert"`
	KeyChange  string `json:"keyChange,omitempty"`
}

// Identifier represents an RFC 8555 order/authorization identifier ("dns" or "ip").
type Identifier struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// Challenge represents one RFC 8555 authorization challenge object.
type Challenge struct {
	Type      string          `json:"type"`
	URL       string          `json:"url"`
	Token     string          `json:"token"`
	Status    string          `json:"status"`
	Validated string          `json:"validated,omitempty"`
	Error     *ProblemDetails `json:"error,omitempty"`
}

// Authorization represents an RFC 8555 authorization resource.
type Authorization struct {
	Identifier Identifier  `json:"identifier"`
	Status     string      `json:"status"`
	Expires    string      `json:"expires,omitempty"`
	Challenges []Challenge `json:"challenges"`
	Wildcard   bool        `json:"wildcard,omitempty"`
}

// Order represents an RFC 8555 certificate order resource.
type Order struct {
	Status         string          `json:"status"`
	Expires        string          `json:"expires,omitempty"`
	Identifiers    []Identifier    `json:"identifiers"`
	Authorizations []string        `json:"authorizations"`
	Finalize       string          `json:"finalize"`
	Certificate    string          `json:"certificate,omitempty"`
	Error          *ProblemDetails `json:"error,omitempty"`
}

// DNS01Provider provisions and cleans up _acme-challenge.<domain> TXT records for DNS-01 challenges.
type DNS01Provider interface {
	Present(ctx context.Context, fqdn, txtValue string) error
	CleanUp(ctx context.Context, fqdn, txtValue string) error
}

// ChallengeRegistry stores active in-flight HTTP-01 and TLS-ALPN-01 challenge tokens and certificates.
type ChallengeRegistry struct {
	mu       sync.RWMutex
	httpToks map[string]string           // token -> keyAuthorization
	alpnCert map[string]*tls.Certificate // normalized domain -> ephemeral TLS-ALPN-01 cert
}

// NewChallengeRegistry creates an empty concurrency-safe ChallengeRegistry.
func NewChallengeRegistry() *ChallengeRegistry {
	return &ChallengeRegistry{
		httpToks: make(map[string]string),
		alpnCert: make(map[string]*tls.Certificate),
	}
}

// PresentHTTP01 registers an active HTTP-01 token -> keyAuthorization mapping.
func (r *ChallengeRegistry) PresentHTTP01(token, keyAuth string) {
	r.mu.Lock()
	r.httpToks[strings.TrimSpace(token)] = keyAuth
	r.mu.Unlock()
}

// CleanUpHTTP01 removes an HTTP-01 token.
func (r *ChallengeRegistry) CleanUpHTTP01(token string) {
	r.mu.Lock()
	delete(r.httpToks, strings.TrimSpace(token))
	r.mu.Unlock()
}

// PresentTLSALPN01 generates and registers a critical RFC 8737 TLS-ALPN-01 validation certificate for domain.
func (r *ChallengeRegistry) PresentTLSALPN01(domain, keyAuth string) error {
	cert, err := BuildTLSALPN01Certificate(domain, keyAuth)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.alpnCert[normalizeDomainKey(domain)] = cert
	r.mu.Unlock()
	return nil
}

// CleanUpTLSALPN01 removes an active TLS-ALPN-01 validation certificate.
func (r *ChallengeRegistry) CleanUpTLSALPN01(domain string) {
	r.mu.Lock()
	delete(r.alpnCert, normalizeDomainKey(domain))
	r.mu.Unlock()
}

// LookupTLSALPN01 returns the active TLS-ALPN-01 certificate for domain, if present.
func (r *ChallengeRegistry) LookupTLSALPN01(domain string) (*tls.Certificate, bool) {
	r.mu.RLock()
	cert, ok := r.alpnCert[normalizeDomainKey(domain)]
	r.mu.RUnlock()
	return cert, ok
}

// HTTP01Handler serves GET/HEAD /.well-known/acme-challenge/{token} from r and delegates
// all other requests to fallback (or 404 when fallback is nil).
func (r *ChallengeRegistry) HTTP01Handler(fallback http.Handler) http.Handler {
	const prefix = "/.well-known/acme-challenge/"
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if (req.Method == http.MethodGet || req.Method == http.MethodHead) && strings.HasPrefix(req.URL.Path, prefix) {
			tok := strings.TrimPrefix(req.URL.Path, prefix)
			if isValidACMEToken(tok) {
				r.mu.RLock()
				keyAuth, ok := r.httpToks[tok]
				r.mu.RUnlock()
				if ok {
					w.Header().Set("Content-Type", "application/octet-stream")
					w.Header().Set("Cache-Control", "no-store")
					w.WriteHeader(http.StatusOK)
					if req.Method == http.MethodGet {
						_, _ = io.WriteString(w, keyAuth)
					}
					return
				}
			}
			http.Error(w, "acme challenge token not found", http.StatusNotFound)
			return
		}
		if fallback != nil {
			fallback.ServeHTTP(w, req)
			return
		}
		http.NotFound(w, req)
	})
}

// BuildTLSALPN01Certificate constructs a self-signed X.509 certificate for domain carrying
// the critical RFC 8737 id-pe-acmeIdentifier extension containing DER OCTET STRING SHA-256(keyAuth).
func BuildTLSALPN01Certificate(domain, keyAuth string) (*tls.Certificate, error) {
	cleanDom := normalizeDomainKey(domain)
	if !isValidACMEDomainOrIP(cleanDom) {
		return nil, fmt.Errorf("acme: invalid domain or IP %q", domain)
	}
	priv, err := GenerateP256Key()
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(keyAuth))
	extValue, err := asn1.Marshal(digest[:])
	if err != nil {
		return nil, err
	}
	serialMax := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialMax)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: cleanDom},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		ExtraExtensions: []pkix.Extension{
			{
				Id:       OIDACMEIdentifier,
				Critical: true,
				Value:    extValue,
			},
		},
	}
	if ip := net.ParseIP(cleanDom); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{cleanDom}
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
		Leaf:        leaf,
	}, nil
}

// VerifyTLSALPN01Certificate validates an RFC 8737 TLS-ALPN-01 certificate presented during
// an "acme-tls/1" handshake against domain and expectedKeyAuth.
func VerifyTLSALPN01Certificate(leaf *x509.Certificate, domain, expectedKeyAuth string) error {
	if leaf == nil {
		return errors.New("acme: nil peer leaf certificate")
	}
	cleanDom := normalizeDomainKey(domain)
	if ip := net.ParseIP(cleanDom); ip != nil {
		matched := false
		for _, cand := range leaf.IPAddresses {
			if cand.Equal(ip) {
				matched = true
				break
			}
		}
		if !matched || len(leaf.IPAddresses) != 1 || len(leaf.DNSNames) != 0 {
			return fmt.Errorf("acme: TLS-ALPN-01 cert SAN IP mismatch for %s", cleanDom)
		}
	} else {
		if len(leaf.DNSNames) != 1 || normalizeDomainKey(leaf.DNSNames[0]) != cleanDom || len(leaf.IPAddresses) != 0 {
			return fmt.Errorf("acme: TLS-ALPN-01 cert must have exact single DNS SAN %q, got %v", cleanDom, leaf.DNSNames)
		}
	}

	expectedDigest := sha256.Sum256([]byte(expectedKeyAuth))
	found := false
	for _, ext := range leaf.Extensions {
		if ext.Id.Equal(OIDACMEIdentifier) {
			if !ext.Critical {
				return errors.New("acme: id-pe-acmeIdentifier extension MUST be critical per RFC 8737")
			}
			var got []byte
			rest, err := asn1.Unmarshal(ext.Value, &got)
			if err != nil || len(rest) != 0 || len(got) != sha256.Size {
				return errors.New("acme: invalid ASN.1 OCTET STRING in id-pe-acmeIdentifier")
			}
			if !bytes.Equal(got, expectedDigest[:]) {
				return errors.New("acme: TLS-ALPN-01 keyAuthorization SHA-256 digest mismatch")
			}
			found = true
			break
		}
	}
	if !found {
		return errors.New("acme: missing id-pe-acmeIdentifier extension")
	}
	return nil
}

// =============================================================================
// RFC 8555 ACME v2 Protocol Client
// =============================================================================

// ClientConfig configures an RFC 8555 ACME v2 Client.
type ClientConfig struct {
	DirectoryURL  string
	HTTPClient    *http.Client
	AccountKey    *ecdsa.PrivateKey
	AccountKID    string
	ContactEmails []string
	PollInterval  time.Duration
	PollTimeout   time.Duration
}

// Client speaks RFC 8555 ACME v2 over HTTPS/HTTP.
type Client struct {
	cfg        ClientConfig
	httpCli    *http.Client
	dirMu      sync.RWMutex
	dir        *Directory
	nonceMu    sync.Mutex
	nonces     []string
	BadRetries atomic.Int64
}

// NewClient constructs a new RFC 8555 Client.
func NewClient(cfg ClientConfig) (*Client, error) {
	if strings.TrimSpace(cfg.DirectoryURL) == "" {
		return nil, errors.New("acme: DirectoryURL is required")
	}
	if cfg.AccountKey == nil {
		k, err := GenerateP256Key()
		if err != nil {
			return nil, err
		}
		cfg.AccountKey = k
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 50 * time.Millisecond
	}
	if cfg.PollTimeout <= 0 {
		cfg.PollTimeout = 15 * time.Second
	}
	return &Client{cfg: cfg, httpCli: hc}, nil
}

// AccountKey returns the Client's ECDSA P-256 account key.
func (c *Client) AccountKey() *ecdsa.PrivateKey { return c.cfg.AccountKey }

// AccountKID returns the registered account URL (KID), if registered.
func (c *Client) AccountKID() string {
	c.dirMu.RLock()
	defer c.dirMu.RUnlock()
	return c.cfg.AccountKID
}

// DiscoverDirectory fetches and caches the ACME directory metadata.
func (c *Client) DiscoverDirectory(ctx context.Context) (*Directory, error) {
	c.dirMu.RLock()
	if c.dir != nil {
		cp := *c.dir
		c.dirMu.RUnlock()
		return &cp, nil
	}
	c.dirMu.RUnlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.DirectoryURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpCli.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxACMEResponseBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("acme: directory discovery failed (%d): %s", resp.StatusCode, string(body))
	}
	var dir Directory
	if err := json.Unmarshal(body, &dir); err != nil {
		return nil, err
	}
	if dir.NewNonce == "" || dir.NewAccount == "" || dir.NewOrder == "" {
		return nil, errors.New("acme: incomplete directory response")
	}
	c.dirMu.Lock()
	c.dir = &dir
	c.dirMu.Unlock()
	return &dir, nil
}

func (c *Client) pushNonce(n string) {
	n = strings.TrimSpace(n)
	if n == "" {
		return
	}
	c.nonceMu.Lock()
	if len(c.nonces) < 32 {
		c.nonces = append(c.nonces, n)
	}
	c.nonceMu.Unlock()
}

func (c *Client) popOrFetchNonce(ctx context.Context) (string, error) {
	c.nonceMu.Lock()
	if n := len(c.nonces); n > 0 {
		out := c.nonces[n-1]
		c.nonces = c.nonces[:n-1]
		c.nonceMu.Unlock()
		return out, nil
	}
	c.nonceMu.Unlock()

	dir, err := c.DiscoverDirectory(ctx)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, dir.NewNonce, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.httpCli.Do(req)
	if err != nil {
		return "", err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	nonce := strings.TrimSpace(resp.Header.Get("Replay-Nonce"))
	if nonce == "" {
		return "", errors.New("acme: empty Replay-Nonce header from newNonce")
	}
	return nonce, nil
}

func (c *Client) postJWS(ctx context.Context, reqURL string, useJWK bool, payloadObj any) ([]byte, http.Header, int, error) {
	var payloadBytes []byte
	if payloadObj != nil {
		var err error
		payloadBytes, err = json.Marshal(payloadObj)
		if err != nil {
			return nil, nil, 0, err
		}
	}

	const maxAttempts = 4
	for attempt := 0; attempt < maxAttempts; attempt++ {
		nonce, err := c.popOrFetchNonce(ctx)
		if err != nil {
			return nil, nil, 0, err
		}
		kid := ""
		if !useJWK {
			kid = c.AccountKID()
		}
		jwsBody, err := signFlattenedJWS(c.cfg.AccountKey, kid, nonce, reqURL, payloadBytes)
		if err != nil {
			return nil, nil, 0, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(jwsBody))
		if err != nil {
			return nil, nil, 0, err
		}
		req.Header.Set("Content-Type", "application/jose+json")

		resp, err := c.httpCli.Do(req)
		if err != nil {
			return nil, nil, 0, err
		}
		c.pushNonce(resp.Header.Get("Replay-Nonce"))
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxACMEResponseBytes))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, nil, 0, readErr
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return body, resp.Header, resp.StatusCode, nil
		}

		var prob ProblemDetails
		if json.Unmarshal(body, &prob) == nil && prob.Type != "" {
			if prob.Status == 0 {
				prob.Status = resp.StatusCode
			}
			if prob.IsBadNonce() && attempt+1 < maxAttempts {
				c.BadRetries.Add(1)
				continue
			}
			return nil, resp.Header, resp.StatusCode, &prob
		}
		return nil, resp.Header, resp.StatusCode, fmt.Errorf("acme: HTTP %d from %s: %s", resp.StatusCode, reqURL, string(body))
	}
	return nil, nil, 0, errors.New("acme: exhausted badNonce retries")
}

// RegisterAccount creates or retrieves the ACME account and stores its Location URL (KID).
func (c *Client) RegisterAccount(ctx context.Context) (string, error) {
	if kid := c.AccountKID(); kid != "" {
		return kid, nil
	}
	dir, err := c.DiscoverDirectory(ctx)
	if err != nil {
		return "", err
	}
	contacts := make([]string, 0, len(c.cfg.ContactEmails))
	for _, em := range c.cfg.ContactEmails {
		em = strings.TrimSpace(em)
		if em != "" {
			if !strings.HasPrefix(strings.ToLower(em), "mailto:") {
				em = "mailto:" + em
			}
			contacts = append(contacts, em)
		}
	}
	reqBody := map[string]any{
		"termsOfServiceAgreed": true,
	}
	if len(contacts) > 0 {
		reqBody["contact"] = contacts
	}
	_, hdr, _, err := c.postJWS(ctx, dir.NewAccount, true, reqBody)
	if err != nil {
		return "", err
	}
	kid := strings.TrimSpace(hdr.Get("Location"))
	if kid == "" {
		return "", errors.New("acme: newAccount response missing Location KID header")
	}
	c.dirMu.Lock()
	c.cfg.AccountKID = kid
	c.dirMu.Unlock()
	return kid, nil
}

// FetchAccount performs an RFC 8555 Section 7.3.2 POST-as-GET against the registered Account KID URL.
func (c *Client) FetchAccount(ctx context.Context) (Account, error) {
	kid, err := c.RegisterAccount(ctx)
	if err != nil {
		return Account{}, err
	}
	raw, _, _, err := c.postJWS(ctx, kid, false, nil)
	if err != nil {
		return Account{}, err
	}
	var acct Account
	if err := json.Unmarshal(raw, &acct); err != nil {
		return Account{}, err
	}
	return acct, nil
}

// DeactivateAccount performs an RFC 8555 Section 7.3.6 account deactivation (`{"status":"deactivated"}`).
func (c *Client) DeactivateAccount(ctx context.Context) (Account, error) {
	kid := c.AccountKID()
	if kid == "" {
		return Account{}, errors.New("acme: cannot deactivate unregistered account")
	}
	raw, _, _, err := c.postJWS(ctx, kid, false, map[string]string{"status": "deactivated"})
	if err != nil {
		return Account{}, err
	}
	var acct Account
	if err := json.Unmarshal(raw, &acct); err != nil {
		return Account{}, err
	}
	return acct, nil
}

// CreateOrder submits an RFC 8555 Section 7.4 newOrder request and fetches its initial Authorization objects.
func (c *Client) CreateOrder(ctx context.Context, domains []string) (Order, string, []Authorization, error) {
	if len(domains) == 0 {
		return Order{}, "", nil, errors.New("acme: at least one domain is required")
	}
	if _, err := c.RegisterAccount(ctx); err != nil {
		return Order{}, "", nil, err
	}
	dir, err := c.DiscoverDirectory(ctx)
	if err != nil {
		return Order{}, "", nil, err
	}
	idents := make([]Identifier, len(domains))
	for i, d := range domains {
		nd := normalizeDomainKey(d)
		if net.ParseIP(nd) != nil {
			idents[i] = Identifier{Type: "ip", Value: nd}
		} else {
			idents[i] = Identifier{Type: "dns", Value: nd}
		}
	}
	orderRaw, hdr, _, err := c.postJWS(ctx, dir.NewOrder, false, map[string]any{"identifiers": idents})
	if err != nil {
		return Order{}, "", nil, err
	}
	orderURL := strings.TrimSpace(hdr.Get("Location"))
	var ord Order
	if err := json.Unmarshal(orderRaw, &ord); err != nil {
		return Order{}, "", nil, err
	}
	authzs := make([]Authorization, 0, len(ord.Authorizations))
	for _, authzURL := range ord.Authorizations {
		authRaw, _, _, err := c.postJWS(ctx, authzURL, false, nil)
		if err != nil {
			return Order{}, "", nil, err
		}
		var authz Authorization
		if err := json.Unmarshal(authRaw, &authz); err != nil {
			return Order{}, "", nil, err
		}
		authzs = append(authzs, authz)
	}
	return ord, orderURL, authzs, nil
}

// ObtainCertificate executes the complete RFC 8555 order -> challenge -> CSR finalize -> cert download flow.
func (c *Client) ObtainCertificate(
	ctx context.Context,
	domains []string,
	preferredChallenge string,
	registry *ChallengeRegistry,
	dnsProvider DNS01Provider,
) (CertBundle, error) {
	if len(domains) == 0 {
		return CertBundle{}, errors.New("acme: at least one domain is required")
	}
	if _, err := c.RegisterAccount(ctx); err != nil {
		return CertBundle{}, err
	}
	dir, err := c.DiscoverDirectory(ctx)
	if err != nil {
		return CertBundle{}, err
	}

	idents := make([]Identifier, len(domains))
	normDomains := make([]string, len(domains))
	for i, d := range domains {
		nd := normalizeDomainKey(d)
		normDomains[i] = nd
		if net.ParseIP(nd) != nil {
			idents[i] = Identifier{Type: "ip", Value: nd}
		} else {
			idents[i] = Identifier{Type: "dns", Value: nd}
		}
	}

	orderRaw, hdr, _, err := c.postJWS(ctx, dir.NewOrder, false, map[string]any{"identifiers": idents})
	if err != nil {
		return CertBundle{}, err
	}
	orderURL := strings.TrimSpace(hdr.Get("Location"))
	var ord Order
	if err := json.Unmarshal(orderRaw, &ord); err != nil {
		return CertBundle{}, err
	}

	var cleanups []func()
	defer func() {
		for _, fn := range cleanups {
			fn()
		}
	}()

	for _, authzURL := range ord.Authorizations {
		authRaw, _, _, err := c.postJWS(ctx, authzURL, false, nil)
		if err != nil {
			return CertBundle{}, err
		}
		var authz Authorization
		if err := json.Unmarshal(authRaw, &authz); err != nil {
			return CertBundle{}, err
		}
		if authz.Status == "valid" {
			continue
		}

		chal, err := selectChallenge(authz.Challenges, preferredChallenge, registry != nil, dnsProvider != nil)
		if err != nil {
			return CertBundle{}, err
		}
		keyAuth, err := KeyAuthorization(chal.Token, c.cfg.AccountKey)
		if err != nil {
			return CertBundle{}, err
		}

		dom := authz.Identifier.Value
		switch chal.Type {
		case ChallengeHTTP01:
			if registry == nil {
				return CertBundle{}, errors.New("acme: ChallengeRegistry required for http-01")
			}
			tok := chal.Token
			registry.PresentHTTP01(tok, keyAuth)
			cleanups = append(cleanups, func() { registry.CleanUpHTTP01(tok) })

		case ChallengeTLSALPN01:
			if registry == nil {
				return CertBundle{}, errors.New("acme: ChallengeRegistry required for tls-alpn-01")
			}
			if err := registry.PresentTLSALPN01(dom, keyAuth); err != nil {
				return CertBundle{}, err
			}
			cleanups = append(cleanups, func() { registry.CleanUpTLSALPN01(dom) })

		case ChallengeDNS01:
			if dnsProvider == nil {
				return CertBundle{}, errors.New("acme: DNS01Provider required for dns-01")
			}
			fqdn := "_acme-challenge." + strings.TrimPrefix(dom, "*.")
			txt := DNS01TXTValue(keyAuth)
			if err := dnsProvider.Present(ctx, fqdn, txt); err != nil {
				return CertBundle{}, err
			}
			cleanups = append(cleanups, func() { _ = dnsProvider.CleanUp(context.Background(), fqdn, txt) })
		}

		// Notify ACME server that challenge is ready ({}).
		if _, _, _, err := c.postJWS(ctx, chal.URL, false, map[string]any{}); err != nil {
			return CertBundle{}, err
		}

		// Poll authorization until valid or invalid.
		if err := c.pollAuthorization(ctx, authzURL); err != nil {
			return CertBundle{}, err
		}
	}

	// Generate leaf private key and PKCS#10 CSR.
	certKey, err := GenerateP256Key()
	if err != nil {
		return CertBundle{}, err
	}
	csrDER, err := createCSR(certKey, normDomains)
	if err != nil {
		return CertBundle{}, err
	}

	finRaw, _, _, err := c.postJWS(ctx, ord.Finalize, false, map[string]string{
		"csr": encodeRawURL(csrDER),
	})
	if err != nil {
		return CertBundle{}, err
	}
	_ = json.Unmarshal(finRaw, &ord)

	if ord.Status != "valid" || ord.Certificate == "" {
		if orderURL == "" {
			return CertBundle{}, errors.New("acme: order not immediately valid and Location header missing")
		}
		ord, err = c.pollOrderValid(ctx, orderURL)
		if err != nil {
			return CertBundle{}, err
		}
	}

	certPEMBytes, _, _, err := c.postJWS(ctx, ord.Certificate, false, nil)
	if err != nil {
		return CertBundle{}, err
	}
	keyPEMBytes, err := EncodeECPrivateKeyPEM(certKey)
	if err != nil {
		return CertBundle{}, err
	}
	bundle := CertBundle{
		Domain:   normDomains[0],
		CertPEM:  certPEMBytes,
		KeyPEM:   keyPEMBytes,
		IssuedAt: time.Now().UTC(),
	}
	tlsCert, err := bundle.TLSCertificate()
	if err != nil {
		return CertBundle{}, fmt.Errorf("acme: failed validating downloaded certificate keypair: %w", err)
	}
	if tlsCert.Leaf != nil {
		bundle.NotBefore = tlsCert.Leaf.NotBefore.UTC()
		bundle.NotAfter = tlsCert.Leaf.NotAfter.UTC()
	}
	return bundle, nil
}

// RevokeCertificate revokes a DER-encoded X.509 certificate via the ACME revokeCert endpoint.
func (c *Client) RevokeCertificate(ctx context.Context, certDER []byte, reason int) error {
	if _, err := c.RegisterAccount(ctx); err != nil {
		return err
	}
	dir, err := c.DiscoverDirectory(ctx)
	if err != nil {
		return err
	}
	if dir.RevokeCert == "" {
		return errors.New("acme: directory does not advertise revokeCert")
	}
	payload := map[string]any{
		"certificate": encodeRawURL(certDER),
	}
	if reason > 0 {
		payload["reason"] = reason
	}
	_, _, _, err = c.postJWS(ctx, dir.RevokeCert, false, payload)
	return err
}

func selectChallenge(chals []Challenge, preferred string, hasReg, hasDNS bool) (Challenge, error) {
	if preferred != "" {
		for _, ch := range chals {
			if ch.Type == preferred {
				return ch, nil
			}
		}
		return Challenge{}, fmt.Errorf("acme: server did not offer preferred challenge %q", preferred)
	}
	order := []string{ChallengeTLSALPN01, ChallengeHTTP01, ChallengeDNS01}
	for _, want := range order {
		if (want == ChallengeTLSALPN01 || want == ChallengeHTTP01) && !hasReg {
			continue
		}
		if want == ChallengeDNS01 && !hasDNS {
			continue
		}
		for _, ch := range chals {
			if ch.Type == want {
				return ch, nil
			}
		}
	}
	return Challenge{}, errors.New("acme: no compatible challenge offered by server")
}

func (c *Client) pollAuthorization(ctx context.Context, authzURL string) error {
	deadline := time.Now().Add(c.cfg.PollTimeout)
	for time.Now().Before(deadline) {
		raw, _, _, err := c.postJWS(ctx, authzURL, false, nil)
		if err != nil {
			return err
		}
		var a Authorization
		if err := json.Unmarshal(raw, &a); err != nil {
			return err
		}
		switch a.Status {
		case "valid":
			return nil
		case "invalid", "revoked", "deactivated", "expired":
			for _, ch := range a.Challenges {
				if ch.Error != nil {
					return ch.Error
				}
			}
			return fmt.Errorf("acme: authorization %s failed with status %q", authzURL, a.Status)
		}
		select {
		case <-time.After(c.cfg.PollInterval):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return errors.New("acme: timed out waiting for authorization to become valid")
}

func (c *Client) pollOrderValid(ctx context.Context, orderURL string) (Order, error) {
	deadline := time.Now().Add(c.cfg.PollTimeout)
	for time.Now().Before(deadline) {
		raw, _, _, err := c.postJWS(ctx, orderURL, false, nil)
		if err != nil {
			return Order{}, err
		}
		var ord Order
		if err := json.Unmarshal(raw, &ord); err != nil {
			return Order{}, err
		}
		if ord.Status == "valid" && ord.Certificate != "" {
			return ord, nil
		}
		if ord.Status == "invalid" {
			if ord.Error != nil {
				return Order{}, ord.Error
			}
			return Order{}, errors.New("acme: order became invalid")
		}
		select {
		case <-time.After(c.cfg.PollInterval):
		case <-ctx.Done():
			return Order{}, ctx.Err()
		}
	}
	return Order{}, errors.New("acme: timed out waiting for finalized order certificate")
}

func createCSR(key *ecdsa.PrivateKey, domains []string) ([]byte, error) {
	tmpl := &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: domains[0]},
	}
	for _, d := range domains {
		if ip := net.ParseIP(d); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, d)
		}
	}
	return x509.CreateCertificateRequest(rand.Reader, tmpl, key)
}

func encodeRawURL(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}
