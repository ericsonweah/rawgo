package acme

import (
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// HostPolicyFunc decides whether Manager is authorized to obtain/renew a certificate for host.
type HostPolicyFunc func(ctx context.Context, host string) error

// AllowDomains returns a strict HostPolicyFunc permitting only the normalized domain names provided.
func AllowDomains(domains ...string) HostPolicyFunc {
	allowed := make(map[string]bool, len(domains))
	for _, d := range domains {
		nd := normalizeDomainKey(d)
		if nd != "" {
			allowed[nd] = true
		}
	}
	return func(_ context.Context, host string) error {
		if !allowed[normalizeDomainKey(host)] {
			return fmt.Errorf("%w: %q", ErrHostNotAllowed, host)
		}
		return nil
	}
}

// ManagerConfig configures an automated ACME TLS Manager.
type ManagerConfig struct {
	DirectoryURL           string
	ContactEmails          []string
	ExternalAccountBinding *ExternalAccountBinding
	Store                  CertStore
	HostPolicy             HostPolicyFunc
	HTTPClient             *http.Client
	DNS01Provider          DNS01Provider
	DistributedSolver      DistributedChallengeSolver
	PreferredChallenge     string
	RenewBefore            time.Duration
	RenewCheckInterval     time.Duration
	IssueTimeout           time.Duration
	NowFunc                func() time.Time
}

// ManagerMetricsSnapshot summarizes ACME Manager issuance, cache, renewal, and security counters.
type ManagerMetricsSnapshot struct {
	CacheHits            int64 `json:"cache_hits"`
	IssuedTotal          int64 `json:"issued_total"`
	RenewedTotal         int64 `json:"renewed_total"`
	HostPolicyRejections int64 `json:"host_policy_rejections"`
	IssuanceFailures     int64 `json:"issuance_failures"`
	TLSALPNHandshakes    int64 `json:"tls_alpn_handshakes"`
	BadNonceRetries      int64 `json:"bad_nonce_retries"`
}

type inflightIssuance struct {
	done chan struct{}
	cert *tls.Certificate
	err  error
}

// Manager coordinates on-demand and proactive ACME certificate issuance, caching, encrypted storage,
// HTTP-01 and TLS-ALPN-01 challenge responses, and background renewal.
type Manager struct {
	cfg        ManagerConfig
	store      CertStore
	client     *Client
	challenges *ChallengeRegistry
	nowFn      func() time.Time

	memMu    sync.RWMutex
	memCerts map[string]*tls.Certificate

	sfMu     sync.Mutex
	inflight map[string]*inflightIssuance

	started   atomic.Bool
	closed    atomic.Bool
	stopCh    chan struct{}
	wg        sync.WaitGroup

	cacheHits      atomic.Int64
	issuedTotal    atomic.Int64
	renewedTotal   atomic.Int64
	policyRejects  atomic.Int64
	issueFailures  atomic.Int64
	alpnHandshakes atomic.Int64
}

// NewManager validates cfg and constructs a ready-to-use ACME Manager without starting goroutines.
func NewManager(cfg ManagerConfig) (*Manager, error) {
	if strings.TrimSpace(cfg.DirectoryURL) == "" {
		return nil, errors.New("acme: ManagerConfig.DirectoryURL is required")
	}
	if cfg.HostPolicy == nil {
		return nil, errors.New("acme: ManagerConfig.HostPolicy is required (fail-closed by default)")
	}
	store := cfg.Store
	if store == nil {
		store = NewMemoryCertStore()
	}
	if cfg.RenewBefore <= 0 {
		cfg.RenewBefore = 30 * 24 * time.Hour
	}
	if cfg.RenewCheckInterval <= 0 {
		cfg.RenewCheckInterval = 6 * time.Hour
	}
	if cfg.IssueTimeout <= 0 {
		cfg.IssueTimeout = 30 * time.Second
	}
	nowFn := cfg.NowFunc
	if nowFn == nil {
		nowFn = time.Now
	}

	// Restore persisted ACME account credentials if present in store.
	var acctKeyPEM []byte
	var acctKID string
	if kid, kpem, err := store.GetAccount(cfg.DirectoryURL); err == nil {
		acctKID = kid
		acctKeyPEM = kpem
	}
	acctKey, err := restoreOrGenerateAccountKey(acctKeyPEM)
	if err != nil {
		return nil, err
	}

	cli, err := NewClient(ClientConfig{
		DirectoryURL:           cfg.DirectoryURL,
		HTTPClient:             cfg.HTTPClient,
		AccountKey:             acctKey,
		AccountKID:             acctKID,
		ContactEmails:          cfg.ContactEmails,
		ExternalAccountBinding: cfg.ExternalAccountBinding,
	})
	if err != nil {
		return nil, err
	}

	chalReg := NewChallengeRegistry()
	if cfg.DistributedSolver != nil {
		chalReg.SetDistributedSolver(cfg.DistributedSolver)
	}

	return &Manager{
		cfg:        cfg,
		store:      store,
		client:     cli,
		challenges: chalReg,
		nowFn:      nowFn,
		memCerts:   make(map[string]*tls.Certificate),
		inflight:   make(map[string]*inflightIssuance),
		stopCh:     make(chan struct{}),
	}, nil
}

func restoreOrGenerateAccountKey(keyPEM []byte) (*ecdsa.PrivateKey, error) {
	if len(keyPEM) > 0 {
		return ParseECPrivateKeyPEM(keyPEM)
	}
	return GenerateP256Key()
}

// Start launches the explicit background renewal loop.
func (m *Manager) Start(ctx context.Context) error {
	if m.closed.Load() {
		return ErrManagerClosed
	}
	if !m.started.CompareAndSwap(false, true) {
		return nil
	}
	m.wg.Add(1)
	go m.renewalLoop(ctx)
	return nil
}

// Shutdown stops the background renewal loop and waits for any renewal check in progress.
func (m *Manager) Shutdown(ctx context.Context) error {
	if !m.closed.CompareAndSwap(false, true) {
		return nil
	}
	close(m.stopCh)
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	if ctx == nil {
		<-done
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Challenges returns the Manager's ChallengeRegistry.
func (m *Manager) Challenges() *ChallengeRegistry { return m.challenges }

// HTTP01Handler wraps fallback so /.well-known/acme-challenge/{token} is served automatically.
func (m *Manager) HTTP01Handler(fallback http.Handler) http.Handler {
	return m.challenges.HTTP01Handler(fallback)
}

// TLSConfig clones base (or creates a hardened TLS 1.2+ config), wires m.GetCertificate,
// and ensures ALPN includes "acme-tls/1", "h2", and "http/1.1".
func (m *Manager) TLSConfig(base *tls.Config) *tls.Config {
	var out *tls.Config
	if base != nil {
		out = base.Clone()
	} else {
		out = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if out.MinVersion < tls.VersionTLS12 {
		out.MinVersion = tls.VersionTLS12
	}
	out.GetCertificate = m.GetCertificate
	for _, proto := range []string{"h2", "http/1.1", ALPNProtocol} {
		if !slices.Contains(out.NextProtos, proto) {
			out.NextProtos = append(out.NextProtos, proto)
		}
	}
	return out
}

// HandleTLSALPNConn serves an already-negotiated "acme-tls/1" connection by completing closure cleanly.
// Compatible directly with unified.Server.RegisterTLSALPNService("acme-tls/1", ...).
func (m *Manager) HandleTLSALPNConn(_ context.Context, conn net.Conn) error {
	m.alpnHandshakes.Add(1)
	return conn.Close()
}

// GetCertificate implements crypto/tls.Config.GetCertificate, transparently serving RFC 8737
// "acme-tls/1" validation handshakes as well as cached/stored/on-demand application certificates.
func (m *Manager) GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	if m.closed.Load() {
		return nil, ErrManagerClosed
	}
	if hello == nil {
		return nil, errors.New("acme: nil ClientHelloInfo")
	}
	domain := resolveClientHelloTarget(hello)
	if domain == "" {
		return nil, errors.New("acme: missing SNI server_name or local IP in ClientHello")
	}

	// RFC 8737: If client EXCLUSIVELY or explicitly negotiates "acme-tls/1" and an active challenge exists:
	if slices.Contains(hello.SupportedProtos, ALPNProtocol) {
		if alpnCert, ok := m.challenges.LookupTLSALPN01(domain); ok {
			m.alpnHandshakes.Add(1)
			return alpnCert, nil
		}
		if len(hello.SupportedProtos) == 1 && hello.SupportedProtos[0] == ALPNProtocol {
			return nil, ErrChallengeNotFound
		}
	}

	ctx := hello.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	// Fast path: check in-memory certificate cache BEFORE allocating a context.WithTimeout timer!
	cleanDom := normalizeDomainKey(domain)
	if err := m.cfg.HostPolicy(ctx, cleanDom); err != nil {
		m.policyRejects.Add(1)
		return nil, err
	}
	now := m.nowFn()
	m.memMu.RLock()
	cached := m.memCerts[cleanDom]
	m.memMu.RUnlock()
	if cached != nil && certUsableAt(cached, now, m.cfg.RenewBefore/4) {
		m.cacheHits.Add(1)
		return cached, nil
	}

	issueCtx, cancel := context.WithTimeout(ctx, m.cfg.IssueTimeout)
	defer cancel()

	return m.GetOrIssue(issueCtx, cleanDom)
}

// GetOrIssue returns a valid non-expired certificate for domain or issues a fresh one via singleflight.
func (m *Manager) GetOrIssue(ctx context.Context, domain string) (*tls.Certificate, error) {
	cleanDom := normalizeDomainKey(domain)
	if err := m.cfg.HostPolicy(ctx, cleanDom); err != nil {
		m.policyRejects.Add(1)
		return nil, err
	}

	now := m.nowFn()
	m.memMu.RLock()
	cached := m.memCerts[cleanDom]
	m.memMu.RUnlock()
	if cached != nil && certUsableAt(cached, now, m.cfg.RenewBefore/4) {
		m.cacheHits.Add(1)
		return cached, nil
	}

	if bundle, err := m.store.GetCert(cleanDom); err == nil {
		if parsed, pErr := bundle.TLSCertificate(); pErr == nil && certUsableAt(parsed, now, 0) {
			m.memMu.Lock()
			m.memCerts[cleanDom] = parsed
			m.memMu.Unlock()
			m.cacheHits.Add(1)
			return parsed, nil
		}
	}

	return m.issueSingleflight(ctx, cleanDom, false)
}

// EnsureCertificates proactively obtains or loads certificates for all listed domains.
func (m *Manager) EnsureCertificates(ctx context.Context, domains ...string) error {
	for _, d := range domains {
		if _, err := m.GetOrIssue(ctx, d); err != nil {
			return err
		}
	}
	return nil
}

// ForceRenew unconditionally issues a fresh certificate for domain and updates memory + store.
func (m *Manager) ForceRenew(ctx context.Context, domain string) (*tls.Certificate, error) {
	cleanDom := normalizeDomainKey(domain)
	if err := m.cfg.HostPolicy(ctx, cleanDom); err != nil {
		m.policyRejects.Add(1)
		return nil, err
	}
	return m.issueSingleflight(ctx, cleanDom, true)
}

// RevokeDomain revokes the stored leaf certificate for domain at the ACME CA and deletes it locally.
func (m *Manager) RevokeDomain(ctx context.Context, domain string, reason int) error {
	cleanDom := normalizeDomainKey(domain)
	bundle, err := m.store.GetCert(cleanDom)
	if err != nil {
		return err
	}
	tlsCert, err := bundle.TLSCertificate()
	if err != nil || len(tlsCert.Certificate) == 0 {
		return errors.New("acme: invalid stored certificate for revocation")
	}
	if err := m.client.RevokeCertificate(ctx, tlsCert.Certificate[0], reason); err != nil {
		return err
	}
	m.memMu.Lock()
	delete(m.memCerts, cleanDom)
	m.memMu.Unlock()
	return m.store.DeleteCert(cleanDom)
}

// MetricsSnapshot returns current atomic counters for observability.
func (m *Manager) MetricsSnapshot() ManagerMetricsSnapshot {
	return ManagerMetricsSnapshot{
		CacheHits:            m.cacheHits.Load(),
		IssuedTotal:          m.issuedTotal.Load(),
		RenewedTotal:         m.renewedTotal.Load(),
		HostPolicyRejections: m.policyRejects.Load(),
		IssuanceFailures:     m.issueFailures.Load(),
		TLSALPNHandshakes:    m.alpnHandshakes.Load(),
		BadNonceRetries:      m.client.BadRetries.Load(),
	}
}

func (m *Manager) issueSingleflight(ctx context.Context, domain string, isRenew bool) (*tls.Certificate, error) {
	m.sfMu.Lock()
	if call, ok := m.inflight[domain]; ok {
		m.sfMu.Unlock()
		select {
		case <-call.done:
			return call.cert, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &inflightIssuance{done: make(chan struct{})}
	m.inflight[domain] = call
	m.sfMu.Unlock()

	defer func() {
		m.sfMu.Lock()
		delete(m.inflight, domain)
		close(call.done)
		m.sfMu.Unlock()
	}()

	// Detach singleflight leader from the first caller's ClientHello cancellation so one dropped
	// browser connection does not abort ACME issuance for all coalesced TLS handshakes!
	leaderCtx, cancelLeader := context.WithTimeout(context.WithoutCancel(ctx), m.cfg.IssueTimeout)
	defer cancelLeader()

	bundle, err := m.client.ObtainCertificate(leaderCtx, []string{domain}, m.cfg.PreferredChallenge, m.challenges, m.cfg.DNS01Provider)
	if err != nil {
		m.issueFailures.Add(1)
		call.err = err
		return nil, err
	}

	// Persist account key + KID on first registration.
	if kid := m.client.AccountKID(); kid != "" {
		if kpem, kErr := EncodeECPrivateKeyPEM(m.client.AccountKey()); kErr == nil {
			_ = m.store.PutAccount(m.cfg.DirectoryURL, kid, kpem)
		}
	}

	if err := m.store.PutCert(bundle); err != nil {
		m.issueFailures.Add(1)
		call.err = err
		return nil, err
	}
	parsed, err := bundle.TLSCertificate()
	if err != nil {
		m.issueFailures.Add(1)
		call.err = err
		return nil, err
	}

	m.memMu.Lock()
	m.memCerts[domain] = parsed
	m.memMu.Unlock()

	if isRenew {
		m.renewedTotal.Add(1)
	} else {
		m.issuedTotal.Add(1)
	}
	call.cert = parsed
	return parsed, nil
}

func (m *Manager) renewalLoop(parentCtx context.Context) {
	defer m.wg.Done()
	ticker := time.NewTicker(m.cfg.RenewCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case <-parentCtx.Done():
			return
		case <-ticker.C:
			m.checkAndRenewDue(parentCtx)
		}
	}
}

// CheckAndRenewDue inspects all stored domains and renews any certificate within RenewBefore of expiry.
func (m *Manager) CheckAndRenewDue(ctx context.Context) int {
	return m.checkAndRenewDue(ctx)
}

func (m *Manager) checkAndRenewDue(ctx context.Context) int {
	domains, err := m.store.ListDomains()
	if err != nil {
		return 0
	}
	now := m.nowFn()
	renewed := 0
	for _, dom := range domains {
		bundle, err := m.store.GetCert(dom)
		if err != nil {
			continue
		}
		if now.Add(m.cfg.RenewBefore).After(bundle.NotAfter) {
			rCtx, cancel := context.WithTimeout(ctx, m.cfg.IssueTimeout)
			if _, err := m.ForceRenew(rCtx, dom); err == nil {
				renewed++
			}
			cancel()
		}
	}
	return renewed
}

func certUsableAt(cert *tls.Certificate, now time.Time, safetyWindow time.Duration) bool {
	if cert == nil || cert.Leaf == nil {
		return false
	}
	if now.Before(cert.Leaf.NotBefore.Add(-1 * time.Minute)) {
		return false
	}
	return now.Add(safetyWindow).Before(cert.Leaf.NotAfter)
}
