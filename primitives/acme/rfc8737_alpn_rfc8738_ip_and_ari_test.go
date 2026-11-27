package acme

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRFC8737TLSALPN01CriticalityAndResponder(t *testing.T) {
	keyAuth := "tok_rfc8737_abc123.thumbprint_xyz789"
	cert, err := BuildTLSALPN01Cert("alpn-strict.rawgo.test", keyAuth)
	if err != nil {
		t.Fatalf("BuildTLSALPN01Cert: %v", err)
	}
	if err := VerifyTLSALPN01Cert(cert.Leaf, "alpn-strict.rawgo.test", keyAuth); err != nil {
		t.Fatalf("VerifyTLSALPN01Cert valid cert failed: %v", err)
	}

	// Construct a forged certificate with a NON-CRITICAL id-pe-acmeIdentifier extension:
	// RFC 8737 §3 mandates that non-critical extensions MUST be rejected.
	priv, err := GenerateP256Key()
	if err != nil {
		t.Fatalf("GenerateP256Key: %v", err)
	}
	sum := sha256.Sum256([]byte(keyAuth))
	extVal, _ := asn1.Marshal(sum[:])
	nonCritTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(77),
		DNSNames:              []string{"alpn-strict.rawgo.test"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		ExtraExtensions: []pkix.Extension{
			{
				Id:       OIDACMEIdentifier,
				Critical: false, // RFC 8737 §3 violation!
				Value:    extVal,
			},
		},
	}
	nonCritDER, err := x509.CreateCertificate(rand.Reader, nonCritTmpl, nonCritTmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	nonCritLeaf, err := x509.ParseCertificate(nonCritDER)
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	if err := VerifyTLSALPN01Cert(nonCritLeaf, "alpn-strict.rawgo.test", keyAuth); !errors.Is(err, ErrNonCriticalACMEExtension) {
		t.Fatalf("expected ErrNonCriticalACMEExtension for non-critical extension, got %v", err)
	}

	// Verify standalone NewTLSALPN01ResponderConfig over loopback TLS.
	reg := NewChallengeRegistry()
	if err := reg.PresentTLSALPN01("responder.rawgo.test", keyAuth); err != nil {
		t.Fatalf("PresentTLSALPN01: %v", err)
	}
	appSelfSigned, err := BuildTLSALPN01Cert("app-fallback.rawgo.test", "app.fallback")
	if err != nil {
		t.Fatalf("fallback cert: %v", err)
	}
	srvCfg := NewTLSALPN01ResponderConfig(reg, &tls.Config{
		Certificates: []tls.Certificate{*appSelfSigned},
		NextProtos:   []string{"http/1.1"},
	})
	ln, err := tls.Listen("tcp", "127.0.0.1:0", srvCfg)
	if err != nil {
		t.Fatalf("tls.Listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			_ = c.(*tls.Conn).Handshake()
			_ = c.Close()
		}
	}()

	conn, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{
		ServerName:         "responder.rawgo.test",
		NextProtos:         []string{ALPNProtocol},
		InsecureSkipVerify: true,
	})
	if err != nil {
		t.Fatalf("tls.Dial acme-tls/1: %v", err)
	}
	st := conn.ConnectionState()
	_ = conn.Close()
	if st.NegotiatedProtocol != ALPNProtocol || len(st.PeerCertificates) == 0 {
		t.Fatalf("unexpected TLS-ALPN-01 state: proto=%q certs=%d", st.NegotiatedProtocol, len(st.PeerCertificates))
	}
	if err := VerifyTLSALPN01Cert(st.PeerCertificates[0], "responder.rawgo.test", keyAuth); err != nil {
		t.Fatalf("peer cert failed RFC 8737 verification: %v", err)
	}
}

func TestRFC8738IPv4AndIPv6ValidationAndIssuanceWithoutCNFallback(t *testing.T) {
	// Verify RFC 8738 §6 reverse-ARPA SNI formatting & parsing for both IPv4 and IPv6.
	_, v4, err := CanonicalizeIPIdentifier("192.0.2.44")
	if err != nil {
		t.Fatalf("CanonicalizeIPIdentifier v4: %v", err)
	}
	sni4, err := FormatRFC8738TLSALPNSNI(v4)
	if err != nil || sni4 != "44.2.0.192.in-addr.arpa" {
		t.Fatalf("unexpected IPv4 reverse SNI: %q (%v)", sni4, err)
	}
	if parsed4, ok := ParseRFC8738TLSALPNSNI(sni4); !ok || !parsed4.Equal(v4) {
		t.Fatalf("ParseRFC8738TLSALPNSNI v4 mismatch: %v", parsed4)
	}

	_, v6, err := CanonicalizeIPIdentifier("2001:db8::abcd:1")
	if err != nil {
		t.Fatalf("CanonicalizeIPIdentifier v6: %v", err)
	}
	sni6, err := FormatRFC8738TLSALPNSNI(v6)
	if err != nil || !strings.HasSuffix(sni6, ".ip6.arpa") {
		t.Fatalf("unexpected IPv6 reverse SNI: %q (%v)", sni6, err)
	}
	if parsed6, ok := ParseRFC8738TLSALPNSNI(sni6); !ok || !parsed6.Equal(v6) {
		t.Fatalf("ParseRFC8738TLSALPNSNI v6 mismatch: got %v want %v", parsed6, v6)
	}

	// End-to-end loopback RFC 8738 issuance for 127.0.0.1 + ::1 without CN fallback!
	ca, err := StartLocalTestCA(LocalTestCAConfig{
		CertificateTTL: 12 * time.Hour,
	})
	if err != nil {
		t.Fatalf("StartLocalTestCA: %v", err)
	}
	defer ca.Close()

	reg := NewChallengeRegistry()
	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer rawLn.Close()
	ca.SetChallengeTargets("", rawLn.Addr().String(), nil)

	var activeAppCert *tls.Certificate
	tlsCfg := NewTLSALPN01ResponderConfig(reg, &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"h2", "http/1.1"},
		GetCertificate: func(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if activeAppCert != nil {
				return activeAppCert, nil
			}
			return nil, ErrCertNotFound
		},
	})
	httpsSrv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "rfc8738-ip-ok")
		}),
	}
	go func() { _ = httpsSrv.Serve(tls.NewListener(rawLn, tlsCfg)) }()
	defer httpsSrv.Close()

	cli, err := NewClient(ClientConfig{DirectoryURL: ca.DirectoryURL()})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	ctx := context.Background()

	// Verify LocalTestCA does NOT offer dns-01 for IdentifierTypeIP per RFC 8738 §4.
	_, _, authzs, err := cli.CreateOrderWithOptions(ctx, OrderOptions{
		Identifiers: []Identifier{{Type: IdentifierTypeIP, Value: "127.0.0.1"}},
	})
	if err != nil || len(authzs) != 1 {
		t.Fatalf("CreateOrderWithOptions IP: %v", err)
	}
	for _, ch := range authzs[0].Challenges {
		if ch.Type == ChallengeDNS01 {
			t.Fatalf("RFC 8738 §4 violation: dns-01 must not be offered for IP identifier")
		}
	}

	// Obtain multi-IP SAN certificate (127.0.0.1 + 2001:db8::1) via tls-alpn-01!
	bundle, err := cli.ObtainCertificateWithOptions(ctx, ObtainOptions{
		DomainsOrIPs:       []string{"127.0.0.1", "2001:db8::1"},
		PreferredChallenge: ChallengeTLSALPN01,
		Registry:           reg,
	})
	if err != nil {
		t.Fatalf("ObtainCertificateWithOptions IPv4+IPv6 failed: %v", err)
	}
	issuedCert, err := bundle.TLSCertificate()
	if err != nil {
		t.Fatalf("TLSCertificate: %v", err)
	}
	if err := ValidateRFC8738IPCertificate(issuedCert.Leaf, "127.0.0.1", "2001:db8::1"); err != nil {
		t.Fatalf("ValidateRFC8738IPCertificate failed: %v", err)
	}
	if issuedCert.Leaf.Subject.CommonName != "" {
		t.Fatalf("expected empty Subject.CommonName on IP certificate, got %q", issuedCert.Leaf.Subject.CommonName)
	}

	// Perform live HTTPS request directly to https://127.0.0.1:<port> verified by crypto/x509 RootPool!
	activeAppCert = issuedCert
	httpsCli := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    ca.RootPool(),
				MinVersion: tls.VersionTLS12,
			},
		},
	}
	resp, err := httpsCli.Get("https://" + rawLn.Addr().String() + "/ip-check")
	if err != nil {
		t.Fatalf("HTTPS GET to IP SAN endpoint failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "rfc8738-ip-ok" {
		t.Fatalf("unexpected HTTPS IP response body: %q", string(body))
	}
}

func TestRFC9773ARICertIDHandlerAndOrderReplacesPlusEABEndToEnd(t *testing.T) {
	// 1. Unit-verify ComputeARICertID & ParseARICertID with MSB-set serial requiring 0x00 DER prefix.
	serialBytes := make([]byte, 16)
	serialBytes[0] = 0x9a // MSB 0x80 set -> DER INTEGER requires leading 0x00 byte!
	serialBytes[15] = 0x55
	aki := []byte{0xde, 0xad, 0xbe, 0xef, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06}
	synthCert := &x509.Certificate{
		AuthorityKeyId: aki,
		SerialNumber:   new(big.Int).SetBytes(serialBytes),
	}
	certID, err := ComputeARICertID(synthCert)
	if err != nil {
		t.Fatalf("ComputeARICertID: %v", err)
	}
	expectedSerialDERBody := append([]byte{0x00}, serialBytes...)
	wantCertID := base64.RawURLEncoding.EncodeToString(aki) + "." + base64.RawURLEncoding.EncodeToString(expectedSerialDERBody)
	if certID != wantCertID {
		t.Fatalf("ComputeARICertID mismatch:\n got: %s\nwant: %s", certID, wantCertID)
	}
	parsedAKI, parsedSerial, err := ParseARICertID(certID)
	if err != nil || string(parsedAKI) != string(aki) || parsedSerial.Cmp(synthCert.SerialNumber) != 0 {
		t.Fatalf("ParseARICertID roundtrip failed: err=%v serial=%v", err, parsedSerial)
	}

	// Standalone ServeARIHandler over httptest.NewServer
	winStart := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	winEnd := winStart.Add(12 * time.Hour)
	ariSrv := httptest.NewServer(ServeARIHandler("/ari/v1", func(_ context.Context, id string, _ []byte, _ *big.Int) (RenewalInfoWindow, error) {
		if id != certID {
			return RenewalInfoWindow{}, ErrCertNotFound
		}
		return RenewalInfoWindow{
			SuggestedWindow: RenewalInfoSuggestedWindow{Start: winStart, End: winEnd},
			ExplanationURL:  "https://ca.rawgo.test/ari-policy",
			RetryAfter:      3600 * time.Second,
		}, nil
	}))
	defer ariSrv.Close()

	res, err := http.Get(ariSrv.URL + "/ari/v1/" + certID)
	if err != nil {
		t.Fatalf("httptest ARI GET: %v", err)
	}
	rawARI, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Header.Get("Retry-After") != "3600" {
		t.Fatalf("unexpected ARI response status=%d Retry-After=%q body=%s", res.StatusCode, res.Header.Get("Retry-After"), string(rawARI))
	}
	var gotWin RenewalInfoWindow
	if err := json.Unmarshal(rawARI, &gotWin); err != nil || !gotWin.SuggestedWindow.Start.Equal(winStart) {
		t.Fatalf("unexpected ARI JSON window: %+v (%v)", gotWin, err)
	}

	// Bad certID (padded '=') must return 400 Bad Request
	badRes, err := http.Get(ariSrv.URL + "/ari/v1/abc=.def=")
	if err != nil {
		t.Fatalf("httptest bad ARI GET: %v", err)
	}
	_ = badRes.Body.Close()
	if badRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request on padded ARI certID, got %d", badRes.StatusCode)
	}

	// 2. End-to-end EAB + ARI + Order "replaces" against LocalTestCA
	eabSecret := []byte("super-secret-eab-hmac-key-32byte")
	ca, err := StartLocalTestCA(LocalTestCAConfig{
		CertificateTTL: 48 * time.Hour,
		RequireEAB:     true,
		EABKeys: map[string][]byte{
			"eab-enterprise-01": eabSecret,
		},
	})
	if err != nil {
		t.Fatalf("StartLocalTestCA EAB: %v", err)
	}
	defer ca.Close()

	httpReg := NewChallengeRegistry()
	httpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer httpLn.Close()
	ca.SetChallengeTargets(httpLn.Addr().String(), "", nil)
	httpSrv := &http.Server{Handler: httpReg.HTTP01Handler(nil)}
	go func() { _ = httpSrv.Serve(httpLn) }()
	defer httpSrv.Close()

	ctx := context.Background()

	// Missing EAB must be rejected by CA.
	noEABCli, _ := NewClient(ClientConfig{DirectoryURL: ca.DirectoryURL()})
	if _, err := noEABCli.RegisterAccount(ctx); err == nil {
		t.Fatalf("expected account registration without EAB to fail when RequireEAB=true")
	}

	// Wrong EAB HMAC secret must be rejected by CA.
	badEABCli, _ := NewClient(ClientConfig{
		DirectoryURL: ca.DirectoryURL(),
		ExternalAccountBinding: &ExternalAccountBinding{
			KID:     "eab-enterprise-01",
			HMACKey: []byte("wrong-secret-key-000000000000000"),
		},
	})
	if _, err := badEABCli.RegisterAccount(ctx); err == nil {
		t.Fatalf("expected account registration with forged EAB HMAC to fail")
	}

	// Valid EAB succeeds and obtains initial certificate!
	validCli, err := NewClient(ClientConfig{
		DirectoryURL:  ca.DirectoryURL(),
		ContactEmails: []string{"secops@rawgo.test"},
		ExternalAccountBinding: &ExternalAccountBinding{
			KID:     "eab-enterprise-01",
			HMACKey: eabSecret,
		},
	})
	if err != nil {
		t.Fatalf("NewClient valid EAB: %v", err)
	}
	bundle1, err := validCli.ObtainCertificateWithOptions(ctx, ObtainOptions{
		DomainsOrIPs:       []string{"ari.rawgo.test"},
		PreferredChallenge: ChallengeHTTP01,
		Registry:           httpReg,
	})
	if err != nil {
		t.Fatalf("initial ObtainCertificateWithOptions failed: %v", err)
	}
	cert1, err := bundle1.TLSCertificate()
	if err != nil {
		t.Fatalf("TLSCertificate: %v", err)
	}
	cert1ID, err := ComputeARICertID(cert1.Leaf)
	if err != nil {
		t.Fatalf("ComputeARICertID(cert1): %v", err)
	}

	// Override ARI window to signal immediate renewal (incident / key compromise mass-revocation event)
	past := time.Now().UTC().Add(-2 * time.Hour)
	ca.SetARIWindow(cert1ID, RenewalInfoWindow{
		SuggestedWindow: RenewalInfoSuggestedWindow{
			Start: past.Add(-time.Hour),
			End:   past,
		},
		ExplanationURL: "https://ca.rawgo.test/incident-ari",
		RetryAfter:     60 * time.Second,
	})

	queriedWin, err := validCli.GetRenewalInfo(ctx, cert1.Leaf)
	if err != nil {
		t.Fatalf("Client.GetRenewalInfo failed: %v", err)
	}
	if !queriedWin.ShouldRenewAt(time.Now().UTC()) || queriedWin.RetryAfter != 60*time.Second {
		t.Fatalf("expected ShouldRenewAt=true and RetryAfter=60s, got %+v", queriedWin)
	}

	// Issue replacement certificate carrying RFC 9773 "replaces": cert1ID
	bundle2, err := validCli.ObtainCertificateWithOptions(ctx, ObtainOptions{
		DomainsOrIPs:       []string{"ari.rawgo.test"},
		ReplacesCert:       cert1.Leaf,
		PreferredChallenge: ChallengeHTTP01,
		Registry:           httpReg,
	})
	if err != nil {
		t.Fatalf("replacement ObtainCertificateWithOptions failed: %v", err)
	}
	cert2, err := bundle2.TLSCertificate()
	if err != nil || cert2.Leaf.SerialNumber.Cmp(cert1.Leaf.SerialNumber) == 0 {
		t.Fatalf("expected distinct replacement certificate")
	}
	if !ca.WasCertReplaced(cert1ID) {
		t.Fatalf("expected CA to record %s as replaced", cert1ID)
	}

	// Attempting to replace cert1ID a second time must fail with conflict/alreadyReplaced!
	if _, _, _, err := validCli.CreateOrderWithOptions(ctx, OrderOptions{
		Identifiers:    []Identifier{{Type: IdentifierTypeDNS, Value: "ari.rawgo.test"}},
		ReplacesCertID: cert1ID,
	}); err == nil {
		t.Fatalf("expected duplicate replaces=%s to be rejected", cert1ID)
	}
}

func BenchmarkBuildAndVerifyTLSALPN01Cert(b *testing.B) {
	keyAuth := "bench_token_1234567890.bench_thumbprint_abcdef"
	cert, err := BuildTLSALPN01Cert("192.0.2.99", keyAuth)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := VerifyTLSALPN01Cert(cert.Leaf, "192.0.2.99", keyAuth); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkComputeAndParseARICertID(b *testing.B) {
	serialBytes := []byte{0x8f, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	leaf := &x509.Certificate{
		AuthorityKeyId: []byte("0123456789abcdefghij"),
		SerialNumber:   new(big.Int).SetBytes(serialBytes),
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id, err := ComputeARICertID(leaf)
		if err != nil {
			b.Fatal(err)
		}
		if _, _, err := ParseARICertID(id); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkExternalAccountBindingJWS(b *testing.B) {
	acctKey, err := GenerateP256Key()
	if err != nil {
		b.Fatal(err)
	}
	eab := ExternalAccountBinding{
		KID:     "eab-bench-kid",
		HMACKey: []byte("0123456789abcdef0123456789abcdef"),
	}
	url := "https://acme.rawgo.local/acme/new-acct"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := BuildExternalAccountBindingJWS(eab, &acctKey.PublicKey, url)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := VerifyExternalAccountBindingJWS(raw, &acctKey.PublicKey, url, func(k string) ([]byte, bool) {
			return eab.HMACKey, k == eab.KID
		}); err != nil {
			b.Fatal(err)
		}
	}
}
