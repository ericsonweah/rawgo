package deploy_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/deploy"
)

type testPKICA struct {
	cert    *x509.Certificate
	key     *ecdsa.PrivateKey
	certPEM []byte
}

func newTestCA(t testing.TB, cn string) testPKICA {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey CA: %v", err)
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             now.Add(-1 * time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("CreateCertificate CA: %v", err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("ParseCertificate CA: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return testPKICA{cert: parsed, key: priv, certPEM: certPEM}
}

func issueTestLeafCert(
	t testing.TB,
	ca testPKICA,
	cn string,
	isServer bool,
	notBefore, notAfter time.Time,
) (certPEM, keyPEM, derBytes []byte) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey leaf: %v", err)
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    notBefore.UTC(),
		NotAfter:     notAfter.UTC(),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	if isServer {
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		tmpl.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
		tmpl.DNSNames = []string{"localhost"}
	} else {
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &priv.PublicKey, ca.key)
	if err != nil {
		t.Fatalf("CreateCertificate leaf: %v", err)
	}
	pkcs8Key, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8Key})
	return certPEM, keyPEM, der
}

func newMTLSHTTPClient(t *testing.T, serverRootCA []byte, clientCertPEM, clientKeyPEM []byte) *http.Client {
	t.Helper()
	rootPool := x509.NewCertPool()
	if !rootPool.AppendCertsFromPEM(serverRootCA) {
		t.Fatalf("AppendCertsFromPEM serverRootCA failed")
	}
	clientCert, err := tls.X509KeyPair(clientCertPEM, clientKeyPEM)
	if err != nil {
		t.Fatalf("X509KeyPair client: %v", err)
	}
	tr := &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS13,
			RootCAs:    rootPool,
			GetClientCertificate: func(_ *tls.CertificateRequestInfo) (*tls.Certificate, error) {
				return &clientCert, nil
			},
		},
	}
	return &http.Client{
		Transport: tr,
		Timeout:   5 * time.Second,
	}
}

func TestDynamicCertRotatorZeroDowntimeTLS13AndMTLSRotation(t *testing.T) {
	now := time.Now().UTC()

	// Empty rotator checks before loading any keypair
	emptyRotator := deploy.NewDynamicCertRotator()
	if emptyRotator.Snapshot().Loaded {
		t.Fatalf("expected unloaded initial snapshot")
	}
	if !emptyRotator.NeedsRenewal(now, time.Hour) {
		t.Fatalf("expected unloaded rotator to report NeedsRenewal=true")
	}
	if _, err := emptyRotator.GetCertificate(&tls.ClientHelloInfo{}); !errors.Is(err, deploy.ErrNoCertificateLoaded) {
		t.Fatalf("expected ErrNoCertificateLoaded, got %v", err)
	}

	serverRootCA := newTestCA(t, "rawgo-server-root-ca")
	clientCA1 := newTestCA(t, "rawgo-client-ca-1")
	clientCA2 := newTestCA(t, "rawgo-client-ca-2")

	leaf1PEM, key1PEM, leaf1DER := issueTestLeafCert(t, serverRootCA, "server-leaf-1", true, now.Add(-1*time.Hour), now.Add(6*time.Hour))
	leaf2PEM, key2PEM, leaf2DER := issueTestLeafCert(t, serverRootCA, "server-leaf-2", true, now.Add(-1*time.Hour), now.Add(12*time.Hour))
	expiredPEM, expiredKeyPEM, _ := issueTestLeafCert(t, serverRootCA, "server-leaf-expired", true, now.Add(-48*time.Hour), now.Add(-1*time.Hour))

	client1PEM, client1KeyPEM, _ := issueTestLeafCert(t, clientCA1, "client-workload-1", false, now.Add(-1*time.Hour), now.Add(6*time.Hour))
	client2PEM, client2KeyPEM, _ := issueTestLeafCert(t, clientCA2, "client-workload-2", false, now.Add(-1*time.Hour), now.Add(6*time.Hour))

	// Write initial PEMs to disk to exercise NewDynamicCertRotatorFromFiles as well
	tmpDir := t.TempDir()
	cert1Path := filepath.Join(tmpDir, "server.crt")
	key1Path := filepath.Join(tmpDir, "server.key")
	ca1Path := filepath.Join(tmpDir, "client-ca.pem")
	if err := os.WriteFile(cert1Path, leaf1PEM, 0o600); err != nil {
		t.Fatalf("write cert1: %v", err)
	}
	if err := os.WriteFile(key1Path, key1PEM, 0o600); err != nil {
		t.Fatalf("write key1: %v", err)
	}
	if err := os.WriteFile(ca1Path, clientCA1.certPEM, 0o600); err != nil {
		t.Fatalf("write ca1: %v", err)
	}

	rotator, err := deploy.NewDynamicCertRotatorFromFiles(cert1Path, key1Path, ca1Path)
	if err != nil {
		t.Fatalf("NewDynamicCertRotatorFromFiles: %v", err)
	}

	wantThumb1Sum := sha256.Sum256(leaf1DER)
	wantThumb1 := base64.RawURLEncoding.EncodeToString(wantThumb1Sum[:])
	snap1 := rotator.Snapshot()
	if !snap1.Loaded || snap1.RotationCount != 1 || snap1.SubjectCN != "server-leaf-1" || snap1.ClientCACount != 1 {
		t.Fatalf("unexpected initial snapshot: %+v", snap1)
	}
	if snap1.LeafThumbprintSHA256 != wantThumb1 {
		t.Fatalf("RFC 8705 thumbprint mismatch: got %q, want %q", snap1.LeafThumbprintSHA256, wantThumb1)
	}
	if rotator.NeedsRenewal(now, 2*time.Hour) {
		t.Fatalf("expected NeedsRenewal=false with 4h remaining outside 2h window")
	}
	if !rotator.NeedsRenewal(now, 7*time.Hour) {
		t.Fatalf("expected NeedsRenewal=true when renewBefore=7h exceeds 6h validity")
	}

	// Start a single continuous TLS 1.3 net.Listener + http.Server
	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	tlsLn := tls.NewListener(rawLn, rotator.TLSConfig(&tls.Config{MinVersion: tls.VersionTLS13}))
	srv := &http.Server{
		ErrorLog: log.New(io.Discard, "", 0),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.TLS == nil || r.TLS.Version != tls.VersionTLS13 {
				http.Error(w, "expected TLS 1.3", http.StatusBadRequest)
				return
			}
			clientCN := "anonymous"
			if len(r.TLS.PeerCertificates) > 0 {
				clientCN = r.TLS.PeerCertificates[0].Subject.CommonName
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = fmt.Fprintf(w, "client=%s", clientCN)
		}),
	}
	defer func() {
		_ = srv.Close()
		_ = tlsLn.Close()
	}()
	go func() {
		_ = srv.Serve(tlsLn)
	}()

	endpoint := "https://" + rawLn.Addr().String() + "/whoami"
	httpClient1 := newMTLSHTTPClient(t, serverRootCA.certPEM, client1PEM, client1KeyPEM)
	httpClient2 := newMTLSHTTPClient(t, serverRootCA.certPEM, client2PEM, client2KeyPEM)

	// 1. Connect with Client Cert CA #1 -> 200 OK & Server Leaf #1
	resp1, err := httpClient1.Get(endpoint)
	if err != nil {
		t.Fatalf("GET with client1 under CA #1 failed: %v", err)
	}
	body1, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK || string(body1) != "client=client-workload-1" {
		t.Fatalf("unexpected response #1: status=%d body=%q", resp1.StatusCode, string(body1))
	}
	if resp1.TLS == nil || resp1.TLS.Version != tls.VersionTLS13 || resp1.TLS.PeerCertificates[0].Subject.CommonName != "server-leaf-1" {
		t.Fatalf("expected TLS 1.3 server-leaf-1, got %+v", resp1.TLS)
	}
	// Client Cert #2 must fail while CA #1 is active
	if badResp, err := httpClient2.Get(endpoint); err == nil {
		_ = badResp.Body.Close()
		t.Fatalf("expected Client Cert #2 to be rejected before CA #2 rotation")
	}

	// 2. Atomically rotate to Server Leaf #2 + Client CA #2 with ZERO listener restart!
	snap2, err := rotator.ReloadFromPEM(leaf2PEM, key2PEM, clientCA2.certPEM)
	if err != nil {
		t.Fatalf("ReloadFromPEM gen 2: %v", err)
	}
	wantThumb2Sum := sha256.Sum256(leaf2DER)
	wantThumb2 := base64.RawURLEncoding.EncodeToString(wantThumb2Sum[:])
	if snap2.RotationCount != 2 || snap2.SubjectCN != "server-leaf-2" || snap2.LeafThumbprintSHA256 != wantThumb2 {
		t.Fatalf("unexpected snapshot #2: %+v", snap2)
	}

	// Client Cert #1 must now be IMMEDIATELY rejected!
	if badResp, err := httpClient1.Get(endpoint); err == nil {
		_ = badResp.Body.Close()
		t.Fatalf("expected Client Cert #1 to be rejected immediately after rotating to CA #2")
	}

	// Client Cert #2 must now IMMEDIATELY succeed and observe Server Leaf #2!
	resp2, err := httpClient2.Get(endpoint)
	if err != nil {
		t.Fatalf("GET with client2 under CA #2 failed: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || string(body2) != "client=client-workload-2" {
		t.Fatalf("unexpected response #2: status=%d body=%q", resp2.StatusCode, string(body2))
	}
	if resp2.TLS == nil || resp2.TLS.PeerCertificates[0].Subject.CommonName != "server-leaf-2" {
		t.Fatalf("expected Server Leaf #2 on new handshake, got %+v", resp2.TLS)
	}

	// 3. Reloading an expired certificate is rejected while keeping Leaf #2 & CA #2 active!
	if _, err := rotator.ReloadFromPEM(expiredPEM, expiredKeyPEM, clientCA2.certPEM); !errors.Is(err, deploy.ErrExpiredCertificate) {
		t.Fatalf("expected ErrExpiredCertificate, got %v", err)
	}
	snapAfterReject := rotator.Snapshot()
	if snapAfterReject.RotationCount != 2 || snapAfterReject.SubjectCN != "server-leaf-2" {
		t.Fatalf("expected active snapshot to remain at server-leaf-2 (count=2), got %+v", snapAfterReject)
	}

	// Concurrent handshakes while ReloadFromPEM runs concurrently (verifies zero dropped handshakes & race safety)
	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 6; i++ {
				r, reqErr := httpClient2.Get(endpoint)
				if reqErr != nil {
					errCh <- reqErr
					return
				}
				_, _ = io.Copy(io.Discard, r.Body)
				_ = r.Body.Close()
				if r.StatusCode != http.StatusOK {
					errCh <- fmt.Errorf("unexpected status %d", r.StatusCode)
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 4; i++ {
			if _, reloadErr := rotator.ReloadFromPEM(leaf2PEM, key2PEM, clientCA2.certPEM); reloadErr != nil {
				errCh <- reloadErr
				return
			}
		}
	}()
	wg.Wait()
	close(errCh)
	for cErr := range errCh {
		t.Fatalf("concurrent handshake/reload error: %v", cErr)
	}
}

func TestPruneSnapshotFilesRetentionAndOrdering(t *testing.T) {
	backupDir := t.TempDir()
	baseTime := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)

	var allNames []string
	payload := bytes.Repeat([]byte("SQLite format 3\x00"), 64) // 1024 bytes per snapshot
	for i := 1; i <= 8; i++ {
		name := fmt.Sprintf("backup-20261114T%02d0000Z.sqlite", i)
		allNames = append(allNames, name)
		full := filepath.Join(backupDir, name)
		if err := os.WriteFile(full, payload, 0o600); err != nil {
			t.Fatalf("write snapshot %s: %v", name, err)
		}
		// Give snapshots 6 and 7 the exact same mtime to exercise lexicographical tie-breaking!
		mt := baseTime.Add(time.Duration(i) * time.Minute)
		if i == 7 {
			mt = baseTime.Add(6 * time.Minute)
		}
		if err := os.Chtimes(full, mt, mt); err != nil {
			t.Fatalf("chtimes %s: %v", name, err)
		}
	}

	// Create hidden, .tmp staging, non-matching, and symlink entries that must be ignored
	if err := os.WriteFile(filepath.Join(backupDir, ".hidden.sqlite"), payload, 0o600); err != nil {
		t.Fatalf("write hidden: %v", err)
	}
	if err := os.WriteFile(filepath.Join(backupDir, "staging.sqlite.tmp"), payload, 0o600); err != nil {
		t.Fatalf("write tmp: %v", err)
	}
	if err := os.WriteFile(filepath.Join(backupDir, "README.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatalf("write txt: %v", err)
	}
	_ = os.Symlink(filepath.Join(backupDir, allNames[7]), filepath.Join(backupDir, "latest.sqlite"))

	if _, err := deploy.PruneSnapshotFiles(backupDir, ".sqlite", 0); !errors.Is(err, deploy.ErrInvalidPruneConfig) {
		t.Fatalf("expected ErrInvalidPruneConfig for keepLast=0, got %v", err)
	}

	res, err := deploy.PruneSnapshotFiles(backupDir, "", 3)
	if err != nil {
		t.Fatalf("PruneSnapshotFiles: %v", err)
	}

	wantRetained := allNames[5:] // 06, 07, 08
	wantRemoved := allNames[:5]  // 01, 02, 03, 04, 05
	if strings.Join(res.Retained, ",") != strings.Join(wantRetained, ",") {
		t.Fatalf("retained mismatch: got %v, want %v", res.Retained, wantRetained)
	}
	if strings.Join(res.Removed, ",") != strings.Join(wantRemoved, ",") {
		t.Fatalf("removed mismatch: got %v, want %v", res.Removed, wantRemoved)
	}
	if wantBytes := int64(5 * len(payload)); res.BytesReclaimed != wantBytes {
		t.Fatalf("BytesReclaimed mismatch: got %d, want %d", res.BytesReclaimed, wantBytes)
	}

	for _, kept := range wantRetained {
		if _, err := os.Stat(filepath.Join(backupDir, kept)); err != nil {
			t.Fatalf("expected kept snapshot %s to remain on disk: %v", kept, err)
		}
	}
	for _, gone := range wantRemoved {
		if _, err := os.Stat(filepath.Join(backupDir, gone)); !os.IsNotExist(err) {
			t.Fatalf("expected pruned snapshot %s to be deleted, stat err=%v", gone, err)
		}
	}
	for _, untouched := range []string{".hidden.sqlite", "staging.sqlite.tmp", "README.txt", "latest.sqlite"} {
		if _, err := os.Lstat(filepath.Join(backupDir, untouched)); err != nil {
			t.Fatalf("expected non-target entry %s to remain untouched: %v", untouched, err)
		}
	}
}

func TestSynthesizeAndVerifyProductionBundle(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	wrongPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey wrong: %v", err)
	}

	// Verify strict ServiceName validation against header/newline/unit injection
	badNames := []string{
		"",
		"a",
		"UpperCase",
		"-leading-dash",
		"credit desk",
		"credit-desk\nExecStart=/bin/sh",
		"credit-desk\r\nUser=root",
		"../escape",
		"slash/name",
	}
	for _, bad := range badNames {
		if _, err := deploy.SynthesizeProductionBundle(t.TempDir(), deploy.ProductionBundleSpec{
			ServiceName: bad,
		}); !errors.Is(err, deploy.ErrInvalidBundleSpec) {
			t.Fatalf("expected ErrInvalidBundleSpec for ServiceName=%q, got %v", bad, err)
		}
	}

	spec := deploy.ProductionBundleSpec{
		ServiceName:       "enterprise-credit-desk",
		Description:       "RawGo Enterprise Credit Desk Service",
		BinaryPath:        "/opt/rawgo/bin/enterprise-credit-desk",
		Args:              []string{"serve", "--strict"},
		WorkingDir:        "/var/lib/rawgo/enterprise-credit-desk",
		DataDir:           "/var/lib/rawgo/enterprise-credit-desk/data",
		BackupDir:         "/var/backups/rawgo/enterprise-credit-desk",
		ListenAddr:        ":8443",
		ServiceUser:       "rawgo",
		ServiceGroup:      "rawgo",
		MemoryMaxMB:       512,
		CPUQuotaPercent:   200,
		MaxOpenFiles:      65536,
		EnableMTLS:        true,
		OTLPEndpoint:      "https://otel.internal:4318",
		SigningPrivateKey: priv,
	}

	outDir1 := filepath.Join(t.TempDir(), "bundle-1")
	outDir2 := filepath.Join(t.TempDir(), "bundle-2")

	res1, err := deploy.SynthesizeProductionBundle(outDir1, spec)
	if err != nil {
		t.Fatalf("SynthesizeProductionBundle #1: %v", err)
	}
	res2, err := deploy.SynthesizeProductionBundle(outDir2, spec)
	if err != nil {
		t.Fatalf("SynthesizeProductionBundle #2: %v", err)
	}
	if res1.ManifestSignatureHex == "" || res1.ManifestSignatureHex != res2.ManifestSignatureHex {
		t.Fatalf("expected deterministic Ed25519 signature across identical specs: %q vs %q", res1.ManifestSignatureHex, res2.ManifestSignatureHex)
	}

	// Verify deterministic canonical BUNDLE_MANIFEST.json
	manifest1Bytes, err := os.ReadFile(res1.ManifestPath)
	if err != nil {
		t.Fatalf("read BUNDLE_MANIFEST.json: %v", err)
	}
	manifest2Bytes, err := os.ReadFile(res2.ManifestPath)
	if err != nil {
		t.Fatalf("read BUNDLE_MANIFEST.json #2: %v", err)
	}
	if !bytes.Equal(manifest1Bytes, manifest2Bytes) {
		t.Fatalf("expected byte-for-byte deterministic BUNDLE_MANIFEST.json")
	}

	var parsedManifest deploy.ProductionBundleManifest
	if err := json.Unmarshal(manifest1Bytes, &parsedManifest); err != nil {
		t.Fatalf("unmarshal BUNDLE_MANIFEST.json: %v", err)
	}
	if parsedManifest.SchemaVersion != deploy.OpsBundleSchemaV1 || parsedManifest.ServiceName != "enterprise-credit-desk" {
		t.Fatalf("unexpected manifest header: %+v", parsedManifest)
	}
	if len(parsedManifest.Files) != 5 {
		t.Fatalf("expected 5 files in BUNDLE_MANIFEST.json, got %d: %v", len(parsedManifest.Files), parsedManifest.Files)
	}

	// Verify systemd hardening directives
	unitRaw, err := os.ReadFile(res1.SystemdUnitPath)
	if err != nil {
		t.Fatalf("read systemd unit: %v", err)
	}
	unitStr := string(unitRaw)
	for _, mustContain := range []string{
		"NoNewPrivileges=yes",
		"ProtectSystem=strict",
		"ProtectHome=yes",
		"PrivateTmp=yes",
		"PrivateDevices=yes",
		"ProtectKernelTunables=yes",
		"ProtectControlGroups=yes",
		"ReadWritePaths=/var/lib/rawgo/enterprise-credit-desk/data /var/backups/rawgo/enterprise-credit-desk",
		"LimitNOFILE=65536",
		"MemoryMax=512M",
		"CPUQuota=200%",
		"KillMode=control-group",
		"Restart=on-failure",
		"EnvironmentFile=/etc/rawgo/enterprise-credit-desk.env",
	} {
		if !strings.Contains(unitStr, mustContain) {
			t.Fatalf("systemd unit missing required directive %q:\n%s", mustContain, unitStr)
		}
	}

	// Verify backup timer OnCalendar
	timerRaw, err := os.ReadFile(res1.SystemdBackupTimerPath)
	if err != nil {
		t.Fatalf("read backup timer: %v", err)
	}
	if !strings.Contains(string(timerRaw), "OnCalendar=*-*-* 00/6:00:00") {
		t.Fatalf("backup timer missing OnCalendar schedule:\n%s", string(timerRaw))
	}

	// Verify launchd plist is valid XML and includes supervision keys
	plistRaw, err := os.ReadFile(res1.LaunchdPlistPath)
	if err != nil {
		t.Fatalf("read launchd plist: %v", err)
	}
	dec := xml.NewDecoder(bytes.NewReader(plistRaw))
	for {
		if _, xmlErr := dec.Token(); xmlErr != nil {
			if errors.Is(xmlErr, io.EOF) {
				break
			}
			t.Fatalf("launchd plist invalid XML: %v\n%s", xmlErr, string(plistRaw))
		}
	}
	for _, plistKey := range []string{"KeepAlive", "RunAtLoad", "SoftResourceLimits", "StandardOutPath", "WorkingDirectory"} {
		if !strings.Contains(string(plistRaw), "<key>"+plistKey+"</key>") {
			t.Fatalf("launchd plist missing key %q", plistKey)
		}
	}

	// Verify env template permissions (0600), sorted keys, mTLS/OTLP/WAL settings, and zero hardcoded secrets
	envInfo, err := os.Stat(res1.EnvTemplatePath)
	if err != nil {
		t.Fatalf("stat env template: %v", err)
	}
	if runtime.GOOS != "windows" && envInfo.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions on env.example, got %04o", envInfo.Mode().Perm())
	}
	envRaw, err := os.ReadFile(res1.EnvTemplatePath)
	if err != nil {
		t.Fatalf("read env template: %v", err)
	}
	envStr := string(envRaw)
	for _, reqEnv := range []string{
		"APP_SECRET=CHANGE_ME_GENERATE_WITH_OPENSSL_RAND_HEX_32",
		"OAUTH_TLS_BOUND_ACCESS_TOKENS=true",
		"OAUTH_TRUSTED_CLIENT_CA_FILE=/etc/rawgo/enterprise-credit-desk/tls/client-ca.pem",
		"OTLP_ENDPOINT=https://otel.internal:4318",
		"SQLITE_JOURNAL_MODE=WAL",
	} {
		if !strings.Contains(envStr, reqEnv) {
			t.Fatalf("env template missing %q:\n%s", reqEnv, envStr)
		}
	}
	var envKeys []string
	for _, line := range strings.Split(strings.TrimSpace(envStr), "\n") {
		if strings.HasPrefix(line, "#") || line == "" {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq > 0 {
			envKeys = append(envKeys, line[:eq])
		}
	}
	if !sort.StringsAreSorted(envKeys) {
		t.Fatalf("expected env template keys to be deterministically sorted, got %v", envKeys)
	}

	// Verify intact bundle passes both with Ed25519 pubKey and nil pubKey
	if err := deploy.VerifyProductionBundle(outDir1, pub); err != nil {
		t.Fatalf("VerifyProductionBundle valid: %v", err)
	}
	if err := deploy.VerifyProductionBundle(outDir1, nil); err != nil {
		t.Fatalf("VerifyProductionBundle digest-only: %v", err)
	}
	if err := deploy.VerifyProductionBundle(outDir1, wrongPub); !errors.Is(err, deploy.ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature with wrong public key, got %v", err)
	}

	// Tamper with a single directive in the .service file -> must fail digest verification!
	tamperedUnit := strings.Replace(unitStr, "NoNewPrivileges=yes", "NoNewPrivileges=no", 1)
	if err := os.WriteFile(res1.SystemdUnitPath, []byte(tamperedUnit), 0o644); err != nil {
		t.Fatalf("write tampered unit: %v", err)
	}
	if err := deploy.VerifyProductionBundle(outDir1, pub); !errors.Is(err, deploy.ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch on tampered systemd unit, got %v", err)
	}
}

func BenchmarkDynamicCertRotatorGetCertificate(b *testing.B) {
	now := time.Now().UTC()
	ca := newTestCA(b, "bench-ca")
	certPEM, keyPEM, _ := issueTestLeafCert(b, ca, "bench-leaf", true, now.Add(-time.Hour), now.Add(24*time.Hour))
	rotator, err := deploy.NewDynamicCertRotatorFromPEM(certPEM, keyPEM, ca.certPEM)
	if err != nil {
		b.Fatalf("NewDynamicCertRotatorFromPEM: %v", err)
	}
	hello := &tls.ClientHelloInfo{ServerName: "localhost"}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cert, err := rotator.GetCertificate(hello)
		if err != nil || cert == nil {
			b.Fatalf("GetCertificate failed: cert=%v err=%v", cert, err)
		}
	}
}
