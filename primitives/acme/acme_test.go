package acme

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

type memDNS01Provider struct {
	mu      sync.RWMutex
	records map[string][]string
}

func newMemDNS01Provider() *memDNS01Provider {
	return &memDNS01Provider{records: make(map[string][]string)}
}

func (p *memDNS01Provider) Present(_ context.Context, fqdn, txtValue string) error {
	p.mu.Lock()
	p.records[fqdn] = append(p.records[fqdn], txtValue)
	p.mu.Unlock()
	return nil
}

func (p *memDNS01Provider) CleanUp(_ context.Context, fqdn, txtValue string) error {
	p.mu.Lock()
	cur := p.records[fqdn]
	out := cur[:0]
	for _, v := range cur {
		if v != txtValue {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		delete(p.records, fqdn)
	} else {
		p.records[fqdn] = out
	}
	p.mu.Unlock()
	return nil
}

func (p *memDNS01Provider) Lookup(fqdn string) ([]string, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return append([]string(nil), p.records[fqdn]...), nil
}

func TestManagerNoGoroutinesBeforeStart(t *testing.T) {
	before := runtime.NumGoroutine()
	mgr, err := NewManager(ManagerConfig{
		DirectoryURL: "http://127.0.0.1:65530/acme/directory",
		HostPolicy:   AllowDomains("app.rawgo.test"),
	})
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	after := runtime.NumGoroutine()
	if after > before+1 {
		t.Fatalf("expected NewManager not to spawn background workers: before=%d after=%d", before, after)
	}
	if err := mgr.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}

func TestLiveTLSALPN01SingleflightAndBadNonceRetry(t *testing.T) {
	ca, err := StartLocalTestCA(LocalTestCAConfig{
		CertificateTTL: 24 * time.Hour,
	})
	if err != nil {
		t.Fatalf("StartLocalTestCA: %v", err)
	}
	defer ca.Close()

	mgr, err := NewManager(ManagerConfig{
		DirectoryURL:       ca.DirectoryURL(),
		ContactEmails:      []string{"ops@rawgo.test"},
		HostPolicy:         AllowDomains("alpn.rawgo.test"),
		PreferredChallenge: ChallengeTLSALPN01,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Shutdown(context.Background())

	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer rawLn.Close()

	ca.SetChallengeTargets("", rawLn.Addr().String(), nil)
	ca.InjectBadNonces(2) // Prove automatic RFC 8555 badNonce recovery!

	tlsLn := tls.NewListener(rawLn, mgr.TLSConfig(nil))
	appSrv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "tls-alpn-ok:"+r.TLS.ServerName)
		}),
	}
	go func() { _ = appSrv.Serve(tlsLn) }()
	defer appSrv.Close()

	// Launch 12 concurrent HTTPS clients for "alpn.rawgo.test" to prove singleflight deduplication.
	const concurrency = 12
	var wg sync.WaitGroup
	errs := make(chan error, concurrency)

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tr := &http.Transport{
				TLSClientConfig: &tls.Config{
					RootCAs:    ca.RootPool(),
					ServerName: "alpn.rawgo.test",
					MinVersion: tls.VersionTLS12,
				},
			}
			cli := &http.Client{Transport: tr, Timeout: 10 * time.Second}
			resp, err := cli.Get("https://" + rawLn.Addr().String() + "/health")
			if err != nil {
				errs <- err
				return
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if string(body) != "tls-alpn-ok:alpn.rawgo.test" {
				errs <- errors.New("unexpected body: " + string(body))
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent HTTPS request failed: %v", err)
	}

	if got := ca.OrdersCreated.Load(); got != 1 {
		t.Fatalf("expected singleflight to create exactly 1 ACME order across %d concurrent handshakes, got %d", concurrency, got)
	}
	snap := mgr.MetricsSnapshot()
	if snap.IssuedTotal != 1 || snap.BadNonceRetries < 2 || snap.TLSALPNHandshakes < 1 {
		t.Fatalf("unexpected metrics snapshot: %+v", snap)
	}

	// HostPolicy rejection must fail closed without hitting the ACME CA.
	trDisallowed := &http.Transport{
		TLSClientConfig: &tls.Config{
			RootCAs:    ca.RootPool(),
			ServerName: "evil.rawgo.test",
		},
	}
	if _, err := (&http.Client{Transport: trDisallowed, Timeout: 3 * time.Second}).Get("https://" + rawLn.Addr().String() + "/"); err == nil {
		t.Fatalf("expected HostPolicy rejection for evil.rawgo.test")
	}
	if mgr.MetricsSnapshot().HostPolicyRejections != 1 {
		t.Fatalf("expected 1 HostPolicyRejection, got %d", mgr.MetricsSnapshot().HostPolicyRejections)
	}
}

func TestLiveHTTP01DNS01EncryptedStoreRenewalAndRevocation(t *testing.T) {
	dnsProv := newMemDNS01Provider()
	ca, err := StartLocalTestCA(LocalTestCAConfig{
		DNS01Lookup:    dnsProv.Lookup,
		CertificateTTL: 2 * time.Hour,
	})
	if err != nil {
		t.Fatalf("StartLocalTestCA: %v", err)
	}
	defer ca.Close()

	var encKey [32]byte
	if _, err := rand.Read(encKey[:]); err != nil {
		t.Fatalf("rand: %v", err)
	}
	storeDir := t.TempDir()
	store, err := OpenFileCertStore(storeDir, encKey[:])
	if err != nil {
		t.Fatalf("OpenFileCertStore: %v", err)
	}

	virtualNow := time.Now().UTC()
	var nowMu sync.RWMutex
	nowFn := func() time.Time {
		nowMu.RLock()
		defer nowMu.RUnlock()
		return virtualNow
	}

	mgr, err := NewManager(ManagerConfig{
		DirectoryURL:       ca.DirectoryURL(),
		Store:              store,
		HostPolicy:         AllowDomains("http.rawgo.test", "*.dns.rawgo.test"),
		DNS01Provider:      dnsProv,
		PreferredChallenge: ChallengeHTTP01,
		RenewBefore:        30 * time.Minute,
		RenewCheckInterval: 25 * time.Millisecond,
		NowFunc:            nowFn,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Shutdown(context.Background())

	// Bind HTTP-01 listener wrapping application handler.
	httpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer httpLn.Close()
	ca.SetChallengeTargets(httpLn.Addr().String(), "", dnsProv.Lookup)

	httpSrv := &http.Server{
		Handler: mgr.HTTP01Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "fallback-ok")
		})),
	}
	go func() { _ = httpSrv.Serve(httpLn) }()
	defer httpSrv.Close()

	ctx := context.Background()
	cert1, err := mgr.GetOrIssue(ctx, "http.rawgo.test")
	if err != nil {
		t.Fatalf("HTTP-01 GetOrIssue failed: %v", err)
	}
	origSerial := cert1.Leaf.SerialNumber

	// Verify encrypted store on disk contains NO plaintext PEM header.
	certFiles, err := filepath.Glob(filepath.Join(storeDir, "certs", "*.json"))
	if err != nil || len(certFiles) == 0 {
		t.Fatalf("expected encrypted cert files on disk, got %v (%v)", certFiles, err)
	}
	for _, cf := range certFiles {
		raw, rErr := os.ReadFile(cf)
		if rErr != nil {
			t.Fatalf("ReadFile: %v", rErr)
		}
		if bytes.Contains(raw, []byte("BEGIN CERTIFICATE")) || bytes.Contains(raw, []byte("PRIVATE KEY")) {
			t.Fatalf("expected AES-256-GCM ciphertext on disk, found plaintext PEM in %s", cf)
		}
	}

	// Wrong encryption key must fail decryption cleanly.
	var wrongKey [32]byte
	wrongKey[0] = ^encKey[0]
	wrongStore, err := OpenFileCertStore(storeDir, wrongKey[:])
	if err != nil {
		t.Fatalf("OpenFileCertStore wrong key: %v", err)
	}
	if _, err := wrongStore.GetCert("http.rawgo.test"); err == nil {
		t.Fatalf("expected AES-256-GCM authentication failure with wrong key")
	}

	// Issue wildcard cert via DNS-01 using Client directly on same store/account.
	dnsMgr, err := NewManager(ManagerConfig{
		DirectoryURL:       ca.DirectoryURL(),
		Store:              store,
		HostPolicy:         AllowDomains("*.dns.rawgo.test"),
		DNS01Provider:      dnsProv,
		PreferredChallenge: ChallengeDNS01,
	})
	if err != nil {
		t.Fatalf("NewManager DNS-01: %v", err)
	}
	wildcardCert, err := dnsMgr.GetOrIssue(ctx, "*.dns.rawgo.test")
	if err != nil {
		t.Fatalf("DNS-01 wildcard issuance failed: %v", err)
	}
	if len(wildcardCert.Leaf.DNSNames) != 1 || wildcardCert.Leaf.DNSNames[0] != "*.dns.rawgo.test" {
		t.Fatalf("unexpected wildcard SANs: %v", wildcardCert.Leaf.DNSNames)
	}
	// Verify TXT record cleaned up after issuance.
	if leftover, _ := dnsProv.Lookup("_acme-challenge.dns.rawgo.test"); len(leftover) != 0 {
		t.Fatalf("expected DNS-01 TXT cleanup, got %v", leftover)
	}

	// Advance virtual clock within RenewBefore window and start background renewal loop!
	nowMu.Lock()
	virtualNow = cert1.Leaf.NotAfter.Add(-15 * time.Minute)
	nowMu.Unlock()

	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.MetricsSnapshot().RenewedTotal >= 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if mgr.MetricsSnapshot().RenewedTotal < 1 {
		t.Fatalf("expected proactive background renewal to renew http.rawgo.test, snapshot=%+v", mgr.MetricsSnapshot())
	}

	renewedBundle, err := store.GetCert("http.rawgo.test")
	if err != nil {
		t.Fatalf("GetCert after renewal: %v", err)
	}
	renewedCert, err := renewedBundle.TLSCertificate()
	if err != nil {
		t.Fatalf("TLSCertificate: %v", err)
	}
	if renewedCert.Leaf.SerialNumber.Cmp(origSerial) == 0 {
		t.Fatalf("expected renewed certificate to have a fresh serial number")
	}

	// Revoke renewed certificate and verify CA marks it revoked & local store deletes it.
	if err := mgr.RevokeDomain(ctx, "http.rawgo.test", 4); err != nil {
		t.Fatalf("RevokeDomain: %v", err)
	}
	if !ca.IsRevoked(renewedCert.Leaf.SerialNumber) {
		t.Fatalf("expected CA to record certificate serial %s as revoked", renewedCert.Leaf.SerialNumber.Text(16))
	}
	if _, err := store.GetCert("http.rawgo.test"); !errors.Is(err, ErrCertNotFound) {
		t.Fatalf("expected local store deletion after RevokeDomain, got %v", err)
	}
}
