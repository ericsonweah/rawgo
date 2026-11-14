package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type testPKIBundle struct {
	caCert     *x509.Certificate
	caKey      *ecdsa.PrivateKey
	caPool     *x509.CertPool
	serverCert tls.Certificate
}

type testClientCert struct {
	cert       *x509.Certificate
	key        *ecdsa.PrivateKey
	tlsCert    tls.Certificate
	pemString  string
	thumbprint string
}

func newTestPKIBundle(tb testing.TB, now time.Time) *testPKIBundle {
	tb.Helper()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		tb.Fatalf("generate CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "RawGo Test Client Root CA", Organization: []string{"RawGo"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		tb.Fatalf("create CA cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		tb.Fatalf("parse CA cert: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)

	srvKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		tb.Fatalf("generate server key: %v", err)
	}
	srvTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		DNSNames:     []string{"localhost", "auth.mtls.example"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvKey.PublicKey, caKey)
	if err != nil {
		tb.Fatalf("create server cert: %v", err)
	}

	return &testPKIBundle{
		caCert: caCert,
		caKey:  caKey,
		caPool: pool,
		serverCert: tls.Certificate{
			Certificate: [][]byte{srvDER},
			PrivateKey:  srvKey,
		},
	}
}

func (b *testPKIBundle) issueClientCert(
	tb testing.TB,
	serial int64,
	subject pkix.Name,
	dnsNames []string,
	uris []*url.URL,
	ips []net.IP,
	emails []string,
	notBefore, notAfter time.Time,
) testClientCert {
	tb.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		tb.Fatalf("generate client key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:   big.NewInt(serial),
		Subject:        subject,
		DNSNames:       dnsNames,
		URIs:           uris,
		IPAddresses:    ips,
		EmailAddresses: emails,
		NotBefore:      notBefore,
		NotAfter:       notAfter,
		KeyUsage:       x509.KeyUsageDigitalSignature,
		ExtKeyUsage:    []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, b.caCert, &key.PublicKey, b.caKey)
	if err != nil {
		tb.Fatalf("create client cert: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		tb.Fatalf("parse client cert: %v", err)
	}
	thumb, err := ComputeCertThumbprintSHA256(cert)
	if err != nil {
		tb.Fatalf("ComputeCertThumbprintSHA256: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return testClientCert{
		cert:    cert,
		key:     key,
		tlsCert: tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert},
		pemString: string(pemBytes),
		thumbprint: thumb,
	}
}

func newSelfSignedClientCert(tb testing.TB, cn string, notBefore, notAfter time.Time) testClientCert {
	tb.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		tb.Fatalf("generate self-signed key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(9001),
		Subject:      pkix.Name{CommonName: cn, Organization: []string{"SelfSigned"}},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		tb.Fatalf("create self-signed cert: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		tb.Fatalf("parse self-signed cert: %v", err)
	}
	thumb, err := ComputeCertThumbprintSHA256(cert)
	if err != nil {
		tb.Fatalf("ComputeCertThumbprintSHA256: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return testClientCert{
		cert:       cert,
		key:        key,
		tlsCert:    tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert},
		pemString:  string(pemBytes),
		thumbprint: thumb,
	}
}

func ecdsaPublicJWK(pub ecdsa.PublicKey) map[string]any {
	var xBuf, yBuf [32]byte
	pub.X.FillBytes(xBuf[:])
	pub.Y.FillBytes(yBuf[:])
	return map[string]any{
		"kty": "EC",
		"crv": "P-256",
		"x":   base64.RawURLEncoding.EncodeToString(xBuf[:]),
		"y":   base64.RawURLEncoding.EncodeToString(yBuf[:]),
	}
}

func signClientAssertionES256(tb testing.TB, key *ecdsa.PrivateKey, clientID, audience, jti string, now time.Time) string {
	tb.Helper()
	hdrJSON, _ := json.Marshal(map[string]any{"alg": "ES256", "typ": "JWT"})
	claimsJSON, _ := json.Marshal(map[string]any{
		"iss": clientID,
		"sub": clientID,
		"aud": audience,
		"jti": jti,
		"iat": now.Unix(),
		"exp": now.Add(2 * time.Minute).Unix(),
	})
	hEnc := base64.RawURLEncoding.EncodeToString(hdrJSON)
	pEnc := base64.RawURLEncoding.EncodeToString(claimsJSON)
	signingInput := hEnc + "." + pEnc
	digest := sha256.Sum256([]byte(signingInput))
	rInt, sInt, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		tb.Fatalf("ecdsa.Sign assertion: %v", err)
	}
	var sig [64]byte
	rInt.FillBytes(sig[:32])
	sInt.FillBytes(sig[32:])
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig[:])
}

func TestComputeCertThumbprintAndExtractClientCertificate(t *testing.T) {
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	if _, err := ComputeCertThumbprintSHA256(nil); !errors.Is(err, ErrInvalidClientCertificate) {
		t.Fatalf("expected ErrInvalidClientCertificate for nil cert, got %v", err)
	}
	if _, err := ComputeCertThumbprintSHA256(&x509.Certificate{}); !errors.Is(err, ErrInvalidClientCertificate) {
		t.Fatalf("expected ErrInvalidClientCertificate for empty cert.Raw, got %v", err)
	}

	leaf := newSelfSignedClientCert(t, "thumb-check.example", now.Add(-time.Minute), now.Add(time.Hour))
	sum := sha256.Sum256(leaf.cert.Raw)
	wantThumb := base64.RawURLEncoding.EncodeToString(sum[:])
	if leaf.thumbprint != wantThumb {
		t.Fatalf("expected thumbprint %q, got %q", wantThumb, leaf.thumbprint)
	}

	// 1. Direct TLS PeerCertificates[0] extraction
	reqTLS := httptest.NewRequest(http.MethodGet, "https://api.example/resource", nil)
	reqTLS.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf.cert}}
	gotTLS, err := ExtractClientCertificate(reqTLS, MTLSExtractOptions{})
	if err != nil || !gotTLS.Equal(leaf.cert) {
		t.Fatalf("ExtractClientCertificate from TLS failed: cert=%v err=%v", gotTLS, err)
	}

	// 2. Secure-by-default: spoofed Client-Cert header MUST be completely ignored when TrustClientCertHeader == false!
	rfc9440Val := ":" + base64.StdEncoding.EncodeToString(leaf.cert.Raw) + ":"
	reqSpoof := httptest.NewRequest(http.MethodGet, "https://api.example/resource", nil)
	reqSpoof.Header.Set("Client-Cert", rfc9440Val)
	if cert, err := ExtractClientCertificate(reqSpoof, MTLSExtractOptions{TrustClientCertHeader: false}); cert != nil || !errors.Is(err, ErrMTLSRequired) {
		t.Fatalf("expected spoofed Client-Cert header ignored (ErrMTLSRequired), got cert=%v err=%v", cert, err)
	}

	// 3. Reverse-proxy RFC 9440 `:<base64-der>:` with TrustClientCertHeader == true
	got9440, err := ExtractClientCertificate(reqSpoof, MTLSExtractOptions{TrustClientCertHeader: true})
	if err != nil || !got9440.Equal(leaf.cert) {
		t.Fatalf("ExtractClientCertificate RFC 9440 failed: cert=%v err=%v", got9440, err)
	}

	// 4. Reverse-proxy URL-escaped PEM on custom header
	reqPEM := httptest.NewRequest(http.MethodGet, "https://api.example/resource", nil)
	reqPEM.Header.Set("X-SSL-Client-Cert", url.PathEscape(leaf.pemString))
	gotPEM, err := ExtractClientCertificate(reqPEM, MTLSExtractOptions{
		TrustClientCertHeader: true,
		ClientCertHeader:      "X-SSL-Client-Cert",
	})
	if err != nil || !gotPEM.Equal(leaf.cert) {
		t.Fatalf("ExtractClientCertificate URL-escaped PEM failed: cert=%v err=%v", gotPEM, err)
	}
}

func TestOAuth2MTLSClientRegistrationInvariant(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	selfCert := newSelfSignedClientCert(t, "dcr-self.example", now.Add(-time.Minute), now.Add(time.Hour))

	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:                          "https://auth.mtls.example",
		EnableDynamicClientRegistration: true,
		Clock:                           func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}

	// RFC 8705 §2.1.2: 0 SAN/SubjectDN attributes on tls_client_auth MUST fail in RegisterClient and DCR!
	errZero := srv.RegisterClient(OAuthClientConfig{
		ClientID:                "bad-zero-san",
		TokenEndpointAuthMethod: ClientAuthTLSClientAuth,
		AllowedGrantTypes:       []string{GrantTypeClientCredentials},
		AllowedScopes:           []string{"payments:write"},
	})
	if !errors.Is(errZero, ErrInvalidClientMetadata) {
		t.Fatalf("expected ErrInvalidClientMetadata for 0 SAN/SubjectDN fields, got %v", errZero)
	}

	// RFC 8705 §2.1.2: >=2 SAN/SubjectDN attributes on tls_client_auth MUST fail in RegisterClient and DCR!
	errMulti := srv.RegisterClient(OAuthClientConfig{
		ClientID:                "bad-multi-san",
		TokenEndpointAuthMethod: ClientAuthTLSClientAuth,
		TLSClientAuthSubjectDN:  "CN=payments.example,O=Bank",
		TLSClientAuthSANDNS:     "payments.example",
		AllowedGrantTypes:       []string{GrantTypeClientCredentials},
		AllowedScopes:           []string{"payments:write"},
	})
	if !errors.Is(errMulti, ErrInvalidClientMetadata) {
		t.Fatalf("expected ErrInvalidClientMetadata for >=2 SAN/SubjectDN fields, got %v", errMulti)
	}

	mux := srv.Handler()
	postDCR := func(req DynamicClientRegistrationRequest) (*httptest.ResponseRecorder, DynamicClientRegistrationResponse) {
		raw, _ := json.Marshal(req)
		r := httptest.NewRequest(http.MethodPost, "https://auth.mtls.example/oauth/register", strings.NewReader(string(raw)))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		var out DynamicClientRegistrationResponse
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w, out
	}

	if w, _ := postDCR(DynamicClientRegistrationRequest{
		ClientName:              "DCR Zero SAN",
		GrantTypes:              []string{GrantTypeClientCredentials},
		TokenEndpointAuthMethod: ClientAuthTLSClientAuth,
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid_client_metadata for DCR 0-SAN tls_client_auth, got %d (%s)", w.Code, w.Body.String())
	}

	if w, _ := postDCR(DynamicClientRegistrationRequest{
		ClientName:              "DCR Two SANs",
		GrantTypes:              []string{GrantTypeClientCredentials},
		TokenEndpointAuthMethod: ClientAuthTLSClientAuth,
		TLSClientAuthSANDNS:     "a.example",
		TLSClientAuthSANURI:     "spiffe://example.org/svc/a",
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid_client_metadata for DCR 2-SAN tls_client_auth, got %d (%s)", w.Code, w.Body.String())
	}

	// Valid single-SAN tls_client_auth DCR succeeds and issues NO client_secret
	wOK, dcrOK := postDCR(DynamicClientRegistrationRequest{
		ClientName:                            "DCR Single SAN",
		GrantTypes:                            []string{GrantTypeClientCredentials},
		TokenEndpointAuthMethod:               ClientAuthTLSClientAuth,
		TLSClientAuthSANDNS:                   "client1.bank.example",
		TLSClientCertificateBoundAccessTokens: true,
		Scope:                                 "openid payments:read",
	})
	if wOK.Code != http.StatusCreated || dcrOK.ClientID == "" || dcrOK.ClientSecret != "" {
		t.Fatalf("expected 201 Created without client_secret for tls_client_auth DCR, got %d %+v (%s)", wOK.Code, dcrOK, wOK.Body.String())
	}

	// Valid self_signed_tls_client_auth DCR with JWKS x5c[0] leaf pinning
	pubJWK := ecdsaPublicJWK(selfCert.key.PublicKey)
	pubJWK["x5c"] = []string{base64.StdEncoding.EncodeToString(selfCert.cert.Raw)}
	dcrSelf, err := srv.RegisterDynamicClient(ctx, DynamicClientRegistrationRequest{
		ClientName:              "DCR Self-Signed",
		GrantTypes:              []string{GrantTypeClientCredentials},
		TokenEndpointAuthMethod: ClientAuthSelfSignedTLS,
		JWKS:                    &JWKSet{Keys: []map[string]any{pubJWK}},
		Scope:                   "payments:read",
	})
	if err != nil || dcrSelf.ClientSecret != "" {
		t.Fatalf("expected RegisterDynamicClient self_signed_tls_client_auth success, got %+v err=%v", dcrSelf, err)
	}
}

func TestOAuth2MTLSTLS13LiveServerAndCertificateBoundTokens(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	var clockMu sync.Mutex
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	pki := newTestPKIBundle(t, now)
	sanDNSClient := pki.issueClientCert(
		t,
		101,
		pkix.Name{CommonName: "san-dns-client"},
		[]string{"mtls-client.bank.example"},
		nil,
		nil,
		nil,
		now.Add(-5*time.Minute),
		now.Add(2*time.Hour),
	)
	subjectDNClient := pki.issueClientCert(
		t,
		102,
		pkix.Name{CommonName: "dn-client.bank.example", Organization: []string{"RawGoBank"}},
		nil,
		nil,
		nil,
		nil,
		now.Add(-5*time.Minute),
		now.Add(2*time.Hour),
	)
	attackerClient := pki.issueClientCert(
		t,
		103,
		pkix.Name{CommonName: "attacker.bank.example"},
		[]string{"attacker.bank.example"},
		nil,
		nil,
		nil,
		now.Add(-5*time.Minute),
		now.Add(2*time.Hour),
	)
	selfSignedClient := newSelfSignedClientCert(t, "self-signed-fapi.example", now.Add(-5*time.Minute), now.Add(2*time.Hour))

	authCfg := DefaultConfig()
	authCfg.Clock = clock
	authn, err := NewAuthenticator(authCfg)
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	regUser, err := authn.Register(ctx, RegisterInput{
		Email:       "alice@bank.example",
		Username:    "alice",
		DisplayName: "Alice Banker",
		Password:    "TLS13-CertBound-Pass-2026!",
		Permissions: []string{"accounts:read", "payments:transfer"},
		AutoVerify:  true,
	})
	if err != nil {
		t.Fatalf("Register user: %v", err)
	}
	loginRes, err := authn.AuthenticatePassword(ctx, LoginInput{
		Identifier: "alice@bank.example",
		Password:   "TLS13-CertBound-Pass-2026!",
		ClientIP:   "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("AuthenticatePassword: %v", err)
	}

	var srv *OAuth2Server
	topMux := http.NewServeMux()

	// Spin up a real TLS 1.3 httptest.Server requesting optional client certificates so both PKI,
	// self-signed, and unauthenticated callers complete TLS 1.3 handshakes and hit HTTP handlers!
	ts := httptest.NewUnstartedServer(topMux)
	ts.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		MaxVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{pki.serverCert},
		ClientAuth:   tls.RequestClientCert,
	}
	ts.StartTLS()
	defer ts.Close()

	srv, err = NewOAuth2Server(OAuth2ServerConfig{
		Issuer:           ts.URL,
		DefaultAudience:  "https://api.bank.example",
		Store:            authn.Store(),
		Hasher:           authn.Hasher(),
		TrustedClientCAs: pki.caPool,
		Clock:            clock,
		Clients: []OAuthClientConfig{
			{
				ClientID:                              "fapi-pki-san-client",
				TokenEndpointAuthMethod:               ClientAuthTLSClientAuth,
				TLSClientAuthSANDNS:                   "mtls-client.bank.example",
				TLSClientCertificateBoundAccessTokens: true,
				RedirectURIs:                          []string{"https://app.bank.example/cb"},
				AllowedGrantTypes: []string{
					GrantTypeAuthorizationCode,
					GrantTypeRefreshToken,
					GrantTypeClientCredentials,
					GrantTypeDeviceCode,
				},
				AllowedScopes: []string{"openid", "profile", "email", "offline_access", "accounts:read", "payments:transfer"},
				Audiences:     []string{"https://api.bank.example"},
				RequirePAR:    true,
			},
			{
				ClientID:                              "fapi-pki-dn-client",
				TokenEndpointAuthMethod:               ClientAuthTLSClientAuth,
				TLSClientAuthSubjectDN:                subjectDNClient.cert.Subject.String(),
				TLSClientCertificateBoundAccessTokens: true,
				AllowedGrantTypes:                     []string{GrantTypeClientCredentials},
				AllowedScopes:                         []string{"accounts:read"},
				Audiences:                             []string{"https://api.bank.example"},
			},
			{
				ClientID:                              "fapi-self-signed-client",
				TokenEndpointAuthMethod:               ClientAuthSelfSignedTLS,
				ClientCertThumbprintSHA256:            selfSignedClient.thumbprint,
				TLSClientCertificateBoundAccessTokens: true,
				AllowedGrantTypes:                     []string{GrantTypeClientCredentials},
				AllowedScopes:                         []string{"accounts:read"},
				Audiences:                             []string{"https://api.bank.example"},
			},
			{
				ClientID:                "plain-secret-client",
				ClientSecretHash:        HashClientSecretSHA256("plain-secret-val"),
				TokenEndpointAuthMethod: "client_secret_basic",
				AllowedGrantTypes:       []string{GrantTypeClientCredentials},
				AllowedScopes:           []string{"accounts:read"},
				Audiences:               []string{"https://api.bank.example"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}

	topMux.Handle("/", srv.Handler())
	topMux.Handle("/api/accounts", MTLSResourceMiddleware(MTLSResourceOptions{
		OAuth2Server:     srv,
		RequiredIssuer:   ts.URL,
		RequiredAudience: "https://api.bank.example",
		RequiredScopes:   []string{"accounts:read"},
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := MustPrincipalFromContext(r.Context())
		claims, _ := AccessTokenClaimsFromContext(r.Context())
		writeOAuthJSON(w, http.StatusOK, map[string]any{
			"account_id": p.AccountID,
			"method":     string(p.Method),
			"x5t#S256":   claims.Confirmation.X5TS256,
		})
	})))

	newTLS13Client := func(clientCert *tls.Certificate) *http.Client {
		tlsCfg := &tls.Config{
			MinVersion: tls.VersionTLS13,
			MaxVersion: tls.VersionTLS13,
			RootCAs:    pki.caPool,
		}
		if clientCert != nil {
			tlsCfg.Certificates = []tls.Certificate{*clientCert}
		}
		return &http.Client{
			Timeout:   5 * time.Second,
			Transport: &http.Transport{TLSClientConfig: tlsCfg},
		}
	}

	sanHTTP := newTLS13Client(&sanDNSClient.tlsCert)
	dnHTTP := newTLS13Client(&subjectDNClient.tlsCert)
	selfHTTP := newTLS13Client(&selfSignedClient.tlsCert)
	attackerHTTP := newTLS13Client(&attackerClient.tlsCert)
	noCertHTTP := newTLS13Client(nil)

	// 1. PAR + PKCE + Authorization Code + Refresh Token over TLS 1.3 using tls_client_auth (SAN DNS)
	pkceVerifier := "mtls_tls13_pkce_verifier_0123456789_abcdefghijklmnopqrstuvwxyz"
	parForm := url.Values{
		"client_id":             {"fapi-pki-san-client"},
		"response_type":         {"code"},
		"redirect_uri":          {"https://app.bank.example/cb"},
		"scope":                 {"openid profile email offline_access accounts:read"},
		"state":                 {"state-mtls-1"},
		"nonce":                 {"nonce-mtls-1"},
		"code_challenge":        {ComputePKCES256Challenge(pkceVerifier)},
		"code_challenge_method": {"S256"},
	}
	// Wrong cert at /oauth/par MUST fail with 401 invalid_client
	badPARResp, err := attackerHTTP.PostForm(ts.URL+"/oauth/par", parForm)
	if err != nil {
		t.Fatalf("attacker PAR POST: %v", err)
	}
	_ = badPARResp.Body.Close()
	if badPARResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized for mismatched SAN cert on /oauth/par, got %d", badPARResp.StatusCode)
	}

	parResp, err := sanHTTP.PostForm(ts.URL+"/oauth/par", parForm)
	if err != nil {
		t.Fatalf("valid PAR POST: %v", err)
	}
	var parData PushedAuthorizationResponse
	_ = json.NewDecoder(parResp.Body).Decode(&parData)
	_ = parResp.Body.Close()
	if parResp.StatusCode != http.StatusCreated || parData.RequestURI == "" {
		t.Fatalf("expected 201 Created from /oauth/par with tls_client_auth, got %d %+v", parResp.StatusCode, parData)
	}

	authzRes, err := srv.Authorize(ctx, AuthorizeCodeRequest{
		ClientID:   "fapi-pki-san-client",
		AccountID:  regUser.Account.ID,
		RequestURI: parData.RequestURI,
	})
	if err != nil {
		t.Fatalf("Authorize from PAR: %v", err)
	}

	tokForm := url.Values{
		"grant_type":    {GrantTypeAuthorizationCode},
		"client_id":     {"fapi-pki-san-client"},
		"code":          {authzRes.Code},
		"redirect_uri":  {"https://app.bank.example/cb"},
		"code_verifier": {pkceVerifier},
	}
	tokHTTPResp, err := sanHTTP.PostForm(ts.URL+"/oauth/token", tokForm)
	if err != nil {
		t.Fatalf("POST /oauth/token: %v", err)
	}
	if tokHTTPResp.TLS == nil || tokHTTPResp.TLS.Version != tls.VersionTLS13 {
		t.Fatalf("expected negotiated TLS 1.3 connection")
	}
	var tokOut TokenResponse
	_ = json.NewDecoder(tokHTTPResp.Body).Decode(&tokOut)
	_ = tokHTTPResp.Body.Close()
	if tokHTTPResp.StatusCode != http.StatusOK || tokOut.AccessToken == "" || tokOut.RefreshToken == "" || tokOut.IDToken == "" {
		t.Fatalf("expected 200 OK with access+refresh+id_token, got %d %+v", tokHTTPResp.StatusCode, tokOut)
	}

	// Verify cnf["x5t#S256"] on JWT access token AND /oauth/introspect
	atClaims, err := srv.VerifyAccessToken(ctx, tokOut.AccessToken, ts.URL, "https://api.bank.example", []string{"accounts:read"})
	if err != nil {
		t.Fatalf("VerifyAccessToken: %v", err)
	}
	if atClaims.Confirmation == nil || atClaims.Confirmation.X5TS256 != sanDNSClient.thumbprint {
		t.Fatalf("expected cnf.x5t#S256=%q, got %+v", sanDNSClient.thumbprint, atClaims.Confirmation)
	}

	introResp, err := sanHTTP.PostForm(ts.URL+"/oauth/introspect", url.Values{
		"client_id": {"fapi-pki-san-client"},
		"token":     {tokOut.AccessToken},
	})
	if err != nil {
		t.Fatalf("POST /oauth/introspect: %v", err)
	}
	var introDoc IntrospectionResponse
	_ = json.NewDecoder(introResp.Body).Decode(&introDoc)
	_ = introResp.Body.Close()
	if !introDoc.Active || introDoc.Confirmation == nil || introDoc.Confirmation.X5TS256 != sanDNSClient.thumbprint {
		t.Fatalf("expected active introspection with cnf.x5t#S256, got %+v", introDoc)
	}

	// 2. Subject-DN tls_client_auth and self_signed_tls_client_auth at /oauth/token
	for _, tc := range []struct {
		name     string
		client   *http.Client
		clientID string
		wantX5T  string
	}{
		{"tls_client_auth SubjectDN", dnHTTP, "fapi-pki-dn-client", subjectDNClient.thumbprint},
		{"self_signed_tls_client_auth", selfHTTP, "fapi-self-signed-client", selfSignedClient.thumbprint},
	} {
		resp, err := tc.client.PostForm(ts.URL+"/oauth/token", url.Values{
			"grant_type": {GrantTypeClientCredentials},
			"client_id":  {tc.clientID},
			"scope":      {"accounts:read"},
		})
		if err != nil {
			t.Fatalf("%s POST /oauth/token: %v", tc.name, err)
		}
		var ccTok TokenResponse
		_ = json.NewDecoder(resp.Body).Decode(&ccTok)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s expected 200 OK, got %d", tc.name, resp.StatusCode)
		}
		ccClaims, err := srv.VerifyAccessToken(ctx, ccTok.AccessToken, ts.URL, "https://api.bank.example", []string{"accounts:read"})
		if err != nil || ccClaims.Confirmation == nil || ccClaims.Confirmation.X5TS256 != tc.wantX5T {
			t.Fatalf("%s expected cnf.x5t#S256=%q, got claims=%+v err=%v", tc.name, tc.wantX5T, ccClaims, err)
		}
	}

	// 3. MTLSResourceMiddleware & UserInfoHandler PoP enforcement
	callResource := func(hc *http.Client, targetURL, bearer string, extraHdr map[string]string) (*http.Response, map[string]any) {
		req, err := http.NewRequest(http.MethodGet, targetURL, nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		for k, v := range extraHdr {
			req.Header.Set(k, v)
		}
		res, err := hc.Do(req)
		if err != nil {
			t.Fatalf("Do(%s): %v", targetURL, err)
		}
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		var parsed map[string]any
		_ = json.Unmarshal(body, &parsed)
		return res, parsed
	}

	// 3a. Matching client certificate -> 200 OK on both /api/accounts and /oauth/userinfo!
	resOK, bodyOK := callResource(sanHTTP, ts.URL+"/api/accounts", tokOut.AccessToken, nil)
	if resOK.StatusCode != http.StatusOK || bodyOK["method"] != string(MethodMTLS) || bodyOK["x5t#S256"] != sanDNSClient.thumbprint {
		t.Fatalf("expected 200 OK MethodMTLS on /api/accounts, got %d %+v", resOK.StatusCode, bodyOK)
	}
	uiOK, uiBody := callResource(sanHTTP, ts.URL+"/oauth/userinfo", tokOut.AccessToken, nil)
	if uiOK.StatusCode != http.StatusOK || uiBody["email"] != "alice@bank.example" {
		t.Fatalf("expected 200 OK on /oauth/userinfo with matching mTLS cert, got %d %+v", uiOK.StatusCode, uiBody)
	}

	// 3b. Stolen token replayed with attacker's TLS certificate -> 401 Unauthorized!
	resAttacker, _ := callResource(attackerHTTP, ts.URL+"/api/accounts", tokOut.AccessToken, nil)
	if resAttacker.StatusCode != http.StatusUnauthorized || !strings.Contains(resAttacker.Header.Get("WWW-Authenticate"), `error="invalid_token"`) {
		t.Fatalf("expected 401 invalid_token with attacker cert, got %d (%q)", resAttacker.StatusCode, resAttacker.Header.Get("WWW-Authenticate"))
	}
	uiAttacker, _ := callResource(attackerHTTP, ts.URL+"/oauth/userinfo", tokOut.AccessToken, nil)
	if uiAttacker.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /oauth/userinfo with attacker cert, got %d", uiAttacker.StatusCode)
	}

	// 3c. Stolen token replayed WITHOUT any TLS client certificate -> 401 Unauthorized!
	resNoCert, _ := callResource(noCertHTTP, ts.URL+"/api/accounts", tokOut.AccessToken, nil)
	if resNoCert.StatusCode != http.StatusUnauthorized || !strings.Contains(resNoCert.Header.Get("WWW-Authenticate"), `Bearer error="invalid_token"`) {
		t.Fatalf("expected 401 invalid_token without TLS cert, got %d (%q)", resNoCert.StatusCode, resNoCert.Header.Get("WWW-Authenticate"))
	}

	// 3d. Spoofed RFC 9440 Client-Cert header without TLS client cert when TrustClientCertHeader == false -> 401 Unauthorized!
	spoofedHdr := ":" + base64.StdEncoding.EncodeToString(sanDNSClient.cert.Raw) + ":"
	resSpoof, _ := callResource(noCertHTTP, ts.URL+"/api/accounts", tokOut.AccessToken, map[string]string{
		"Client-Cert": spoofedHdr,
	})
	if resSpoof.StatusCode != http.StatusUnauthorized {
		t.Fatalf("SECURITY FAILURE: spoofed Client-Cert header bypassed mTLS when TrustClientCertHeader=false (status=%d)", resSpoof.StatusCode)
	}

	// 3e. Unbound Bearer token downgrade against MTLSResourceMiddleware -> 401 Unauthorized!
	unboundTok, err := srv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:    GrantTypeClientCredentials,
		ClientID:     "plain-secret-client",
		ClientSecret: "plain-secret-val",
		Scopes:       []string{"accounts:read"},
	})
	if err != nil {
		t.Fatalf("issue unbound token: %v", err)
	}
	resDowngrade, _ := callResource(sanHTTP, ts.URL+"/api/accounts", unboundTok.AccessToken, nil)
	if resDowngrade.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized for unbound Bearer token against MTLSResourceMiddleware, got %d", resDowngrade.StatusCode)
	}

	// 4. Device Authorization with mTLS client authentication
	devResp, err := sanHTTP.PostForm(ts.URL+"/oauth/device_authorization", url.Values{
		"client_id": {"fapi-pki-san-client"},
		"scope":     {"openid accounts:read"},
	})
	if err != nil {
		t.Fatalf("POST /oauth/device_authorization: %v", err)
	}
	var devData DeviceAuthorizationResponse
	_ = json.NewDecoder(devResp.Body).Decode(&devData)
	_ = devResp.Body.Close()
	if devResp.StatusCode != http.StatusOK || devData.DeviceCode == "" {
		t.Fatalf("expected 200 OK from /oauth/device_authorization with mTLS, got %d", devResp.StatusCode)
	}
	if err := srv.ApproveDeviceAuthorization(ctx, devData.UserCode, loginRes.Principal, nil); err != nil {
		t.Fatalf("ApproveDeviceAuthorization: %v", err)
	}
	devTokResp, err := sanHTTP.PostForm(ts.URL+"/oauth/token", url.Values{
		"grant_type":  {GrantTypeDeviceCode},
		"client_id":   {"fapi-pki-san-client"},
		"device_code": {devData.DeviceCode},
	})
	if err != nil {
		t.Fatalf("device token exchange: %v", err)
	}
	var devTok TokenResponse
	_ = json.NewDecoder(devTokResp.Body).Decode(&devTok)
	_ = devTokResp.Body.Close()
	if devTokResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on mTLS device token exchange, got %d", devTokResp.StatusCode)
	}
	devClaims, err := srv.VerifyAccessToken(ctx, devTok.AccessToken, ts.URL, "https://api.bank.example", []string{"accounts:read"})
	if err != nil || devClaims.Confirmation == nil || devClaims.Confirmation.X5TS256 != sanDNSClient.thumbprint {
		t.Fatalf("expected device access token bound to client cert thumbprint, got %+v err=%v", devClaims, err)
	}

	// 5. Certificate-bound Refresh Token rotation & mismatch rejection + /oauth/revoke
	// Attempt refresh with a DIFFERENT valid client cert (even if client were allowed) or missing cert -> rejected!
	if _, err := srv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:         GrantTypeRefreshToken,
		ClientID:          "fapi-pki-san-client",
		ClientCertificate: attackerClient.cert,
		RefreshToken:      tokOut.RefreshToken,
	}); err == nil {
		t.Fatalf("expected refresh grant with mismatched client certificate to fail")
	}

	// Refresh with matching TLS 1.3 client cert -> 200 OK with rotated cert-bound tokens!
	refResp, err := sanHTTP.PostForm(ts.URL+"/oauth/token", url.Values{
		"grant_type":    {GrantTypeRefreshToken},
		"client_id":     {"fapi-pki-san-client"},
		"refresh_token": {tokOut.RefreshToken},
	})
	if err != nil {
		t.Fatalf("refresh POST: %v", err)
	}
	var rotatedTok TokenResponse
	_ = json.NewDecoder(refResp.Body).Decode(&rotatedTok)
	_ = refResp.Body.Close()
	if refResp.StatusCode != http.StatusOK || rotatedTok.AccessToken == "" || rotatedTok.RefreshToken == "" {
		t.Fatalf("expected 200 OK on matching mTLS refresh, got %d %+v", refResp.StatusCode, rotatedTok)
	}

	// Revoke rotated token via mTLS /oauth/revoke
	revResp, err := sanHTTP.PostForm(ts.URL+"/oauth/revoke", url.Values{
		"client_id": {"fapi-pki-san-client"},
		"token":     {rotatedTok.AccessToken},
	})
	if err != nil {
		t.Fatalf("revoke POST: %v", err)
	}
	_ = revResp.Body.Close()
	if revResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on mTLS /oauth/revoke, got %d", revResp.StatusCode)
	}
	resRevoked, _ := callResource(sanHTTP, ts.URL+"/api/accounts", rotatedTok.AccessToken, nil)
	if resRevoked.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after revoking cert-bound access token, got %d", resRevoked.StatusCode)
	}
}

func TestOpenIDCIBAPollPingPushAndValidation(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 14, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	pki := newTestPKIBundle(t, now)
	cibaMTLSLeaf := pki.issueClientCert(
		t,
		201,
		pkix.Name{CommonName: "ciba-pos.retail.example"},
		[]string{"ciba-pos.retail.example"},
		nil,
		nil,
		nil,
		now.Add(-time.Hour),
		now.Add(12*time.Hour),
	)

	jwtClientKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate private_key_jwt key: %v", err)
	}
	jwtClientPubJWK := ecdsaPublicJWK(jwtClientKey.PublicKey)

	// Callback receiver for CIBA `ping` and `push` modes
	type capturedCallback struct {
		AuthHeader string
		Body       map[string]any
	}
	var cbMu sync.Mutex
	var pingCallbacks []capturedCallback
	var pushCallbacks []capturedCallback

	cbMux := http.NewServeMux()
	cbMux.HandleFunc("/cb/ping", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		cbMu.Lock()
		pingCallbacks = append(pingCallbacks, capturedCallback{
			AuthHeader: r.Header.Get("Authorization"),
			Body:       body,
		})
		cbMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	cbMux.HandleFunc("/cb/push", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		cbMu.Lock()
		pushCallbacks = append(pushCallbacks, capturedCallback{
			AuthHeader: r.Header.Get("Authorization"),
			Body:       body,
		})
		cbMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	cbSrv := httptest.NewServer(cbMux)
	defer cbSrv.Close()

	authCfg := DefaultConfig()
	authCfg.Clock = clock
	authn, err := NewAuthenticator(authCfg)
	if err != nil {
		t.Fatalf("NewAuthenticator: %v", err)
	}
	regAlice, err := authn.Register(ctx, RegisterInput{
		Email:       "alice.ciba@example.com",
		Username:    "aliceciba",
		DisplayName: "Alice CIBA",
		Password:    "CIBA-Strong-Pass-2026!",
		Permissions: []string{"payments:approve"},
		AutoVerify:  true,
	})
	if err != nil {
		t.Fatalf("Register Alice: %v", err)
	}
	aliceLogin, err := authn.AuthenticatePassword(ctx, LoginInput{
		Identifier: "alice.ciba@example.com",
		Password:   "CIBA-Strong-Pass-2026!",
		ClientIP:   "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("AuthenticatePassword Alice: %v", err)
	}

	regBob, err := authn.Register(ctx, RegisterInput{
		Email:      "bob.ciba@example.com",
		Username:   "bobciba",
		Password:   "CIBA-Bob-Strong-2026!",
		AutoVerify: true,
	})
	if err != nil {
		t.Fatalf("Register Bob: %v", err)
	}
	_ = regBob
	bobLogin, err := authn.AuthenticatePassword(ctx, LoginInput{
		Identifier: "bob.ciba@example.com",
		Password:   "CIBA-Bob-Strong-2026!",
		ClientIP:   "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("AuthenticatePassword Bob: %v", err)
	}

	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:                "https://auth.ciba.example",
		DefaultAudience:       "https://api.ciba.example",
		Store:                 authn.Store(),
		Hasher:                authn.Hasher(),
		TrustedClientCAs:      pki.caPool,
		AllowLoopbackRedirect: true,
		HTTPClient:            cbSrv.Client(),
		CIBAAuthReqTTL:        120 * time.Second,
		CIBAMaxExpiry:         180 * time.Second,
		CIBAPollInterval:      5 * time.Second,
		Clock:                 clock,
		Clients: []OAuthClientConfig{
			{
				ClientID:                              "ciba-poll-mtls",
				TokenEndpointAuthMethod:               ClientAuthTLSClientAuth,
				TLSClientAuthSANDNS:                   "ciba-pos.retail.example",
				TLSClientCertificateBoundAccessTokens: true,
				BackchannelTokenDeliveryMode:          CIBADeliveryPoll,
				BackchannelUserCodeParameter:          true,
				AllowedGrantTypes:                     []string{GrantTypeCIBA, GrantTypeRefreshToken},
				AllowedScopes:                         []string{"openid", "profile", "email", "offline_access", "payments:approve"},
			},
			{
				ClientID:                     "ciba-poll-jwt",
				TokenEndpointAuthMethod:      ClientAuthPrivateKeyJWT,
				JWKS:                         []map[string]any{jwtClientPubJWK},
				BackchannelTokenDeliveryMode: CIBADeliveryPoll,
				AllowedGrantTypes:            []string{GrantTypeCIBA},
				AllowedScopes:                []string{"openid", "payments:approve"},
			},
			{
				ClientID:                              "ciba-ping-client",
				ClientSecretHash:                      HashClientSecretSHA256("ping-client-secret-123"),
				TokenEndpointAuthMethod:               "client_secret_basic",
				BackchannelTokenDeliveryMode:          CIBADeliveryPing,
				BackchannelClientNotificationEndpoint: cbSrv.URL + "/cb/ping",
				AllowedGrantTypes:                     []string{GrantTypeCIBA, GrantTypeRefreshToken},
				AllowedScopes:                         []string{"openid", "profile", "offline_access", "payments:approve"},
			},
			{
				ClientID:                              "ciba-push-mtls",
				TokenEndpointAuthMethod:               ClientAuthTLSClientAuth,
				TLSClientAuthSANDNS:                   "ciba-pos.retail.example",
				TLSClientCertificateBoundAccessTokens: true,
				BackchannelTokenDeliveryMode:          CIBADeliveryPush,
				BackchannelClientNotificationEndpoint: cbSrv.URL + "/cb/push",
				AllowedGrantTypes:                     []string{GrantTypeCIBA, GrantTypeRefreshToken},
				AllowedScopes:                         []string{"openid", "email", "offline_access", "payments:approve"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewOAuth2Server: %v", err)
	}
	mux := srv.Handler()

	// 1. Discovery metadata verification
	disc := srv.DiscoveryMetadata()
	if !disc.TLSClientCertificateBoundAccessTokens ||
		!disc.BackchannelUserCodeParameterSupported ||
		disc.BackchannelAuthenticationEndpoint != "https://auth.ciba.example/oauth/bc-authorize" ||
		!slices.Equal(disc.BackchannelTokenDeliveryModesSupported, []string{"poll", "ping", "push"}) ||
		!slices.Contains(disc.GrantTypesSupported, GrantTypeCIBA) ||
		!slices.Contains(disc.TokenEndpointAuthMethodsSupported, ClientAuthTLSClientAuth) ||
		!slices.Contains(disc.TokenEndpointAuthMethodsSupported, ClientAuthSelfSignedTLS) {
		t.Fatalf("missing expected mTLS / CIBA discovery metadata: %+v", disc)
	}

	postBCAuth := func(form url.Values, basicID, basicSec string, cert *x509.Certificate) (int, map[string]any, http.Header) {
		r := httptest.NewRequest(http.MethodPost, "https://auth.ciba.example/oauth/bc-authorize", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if basicID != "" {
			r.SetBasicAuth(basicID, basicSec)
		}
		if cert != nil {
			r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}}
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out, w.Header()
	}

	// 2. Validation negative checks at POST /oauth/bc-authorize
	// 2a. 0 hints -> 400 invalid_request
	if code, body, _ := postBCAuth(url.Values{
		"client_id": {"ciba-poll-mtls"},
		"scope":     {"openid"},
		"user_code": {"4829"},
	}, "", "", cibaMTLSLeaf.cert); code != 400 || body["error"] != "invalid_request" {
		t.Fatalf("expected 400 invalid_request for 0 hints, got %d %v", code, body)
	}

	// 2b. 2 hints -> 400 invalid_request
	validHintTok, _ := srv.IssueLoginHintToken(regAlice.Account.ID, 5*time.Minute)
	if code, body, _ := postBCAuth(url.Values{
		"client_id":        {"ciba-poll-mtls"},
		"scope":            {"openid"},
		"login_hint":       {"alice.ciba@example.com"},
		"login_hint_token": {validHintTok},
		"user_code":        {"4829"},
	}, "", "", cibaMTLSLeaf.cert); code != 400 || body["error"] != "invalid_request" {
		t.Fatalf("expected 400 invalid_request for >=2 hints, got %d %v", code, body)
	}

	// 2c. Unknown user -> 400 unknown_user_id
	if code, body, _ := postBCAuth(url.Values{
		"client_id":  {"ciba-poll-mtls"},
		"scope":      {"openid"},
		"login_hint": {"nobody@example.com"},
		"user_code":  {"4829"},
	}, "", "", cibaMTLSLeaf.cert); code != 400 || body["error"] != "unknown_user_id" {
		t.Fatalf("expected 400 unknown_user_id, got %d %v", code, body)
	}

	// 2d. Missing user_code when BackchannelUserCodeParameter == true -> 400 missing_user_code
	if code, body, _ := postBCAuth(url.Values{
		"client_id":  {"ciba-poll-mtls"},
		"scope":      {"openid"},
		"login_hint": {"alice.ciba@example.com"},
	}, "", "", cibaMTLSLeaf.cert); code != 400 || body["error"] != "missing_user_code" {
		t.Fatalf("expected 400 missing_user_code, got %d %v", code, body)
	}

	// 2e. Control character or >128 runes in binding_message -> 400 invalid_binding_message
	if code, body, _ := postBCAuth(url.Values{
		"client_id":       {"ciba-poll-mtls"},
		"scope":           {"openid"},
		"login_hint":      {"alice.ciba@example.com"},
		"user_code":       {"4829"},
		"binding_message": {"Approve\nTransfer"},
	}, "", "", cibaMTLSLeaf.cert); code != 400 || body["error"] != "invalid_binding_message" {
		t.Fatalf("expected 400 invalid_binding_message for control char, got %d %v", code, body)
	}

	// 2f. Expired login_hint_token -> 400 expired_login_hint_token
	shortHintTok, _ := srv.IssueLoginHintToken(regAlice.Account.ID, 2*time.Second)
	advance(5 * time.Second)
	if code, body, _ := postBCAuth(url.Values{
		"client_id":        {"ciba-poll-mtls"},
		"scope":            {"openid"},
		"login_hint_token": {shortHintTok},
		"user_code":        {"4829"},
	}, "", "", cibaMTLSLeaf.cert); code != 400 || body["error"] != "expired_login_hint_token" {
		t.Fatalf("expected 400 expired_login_hint_token, got %d %v", code, body)
	}

	// 2g. Ping/Push missing or short (<20 chars) or whitespace client_notification_token -> 400 invalid_request
	for _, badTok := range []string{"", "too-short-12345", "has whitespace inside token 1234567890"} {
		if code, body, _ := postBCAuth(url.Values{
			"scope":                     {"openid"},
			"login_hint":                {"alice.ciba@example.com"},
			"client_notification_token": {badTok},
		}, "ciba-ping-client", "ping-client-secret-123", nil); code != 400 || body["error"] != "invalid_request" {
			t.Fatalf("expected 400 invalid_request for invalid client_notification_token %q, got %d %v", badTok, code, body)
		}
	}

	// =========================================================================
	// 3. CIBA `poll` Mode Full Lifecycle (with mTLS + requested_expiry clamping + slow_down + replay rejection)
	// =========================================================================
	statusBC, bcBody, bcHdr := postBCAuth(url.Values{
		"client_id":        {"ciba-poll-mtls"},
		"scope":            {"openid profile email offline_access payments:approve"},
		"login_hint":       {"aliceciba"},
		"binding_message":  {"POS Terminal #42: $125.00"},
		"user_code":        {"4829"},
		"requested_expiry": {"9999"}, // Clamped to CIBAMaxExpiry (180s)
	}, "", "", cibaMTLSLeaf.cert)
	if statusBC != http.StatusOK || bcHdr.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 200 OK with Cache-Control: no-store, got %d (%v)", statusBC, bcBody)
	}
	pollAuthReqID, _ := bcBody["auth_req_id"].(string)
	if pollAuthReqID == "" || int64(bcBody["expires_in"].(float64)) != 180 || int64(bcBody["interval"].(float64)) != 5 {
		t.Fatalf("unexpected CIBA poll response: %+v", bcBody)
	}

	pollTokenEndpoint := func(authReqID string) (int, map[string]any, TokenResponse) {
		f := url.Values{
			"grant_type":  {GrantTypeCIBA},
			"client_id":   {"ciba-poll-mtls"},
			"auth_req_id": {authReqID},
		}
		r := httptest.NewRequest(http.MethodPost, "https://auth.ciba.example/oauth/token", strings.NewReader(f.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cibaMTLSLeaf.cert}}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		var rawMap map[string]any
		var tok TokenResponse
		_ = json.Unmarshal(w.Body.Bytes(), &rawMap)
		_ = json.Unmarshal(w.Body.Bytes(), &tok)
		return w.Code, rawMap, tok
	}

	// Poll #1 -> 400 authorization_pending
	if st, m, _ := pollTokenEndpoint(pollAuthReqID); st != 400 || m["error"] != "authorization_pending" {
		t.Fatalf("expected 400 authorization_pending on poll #1, got %d %v", st, m)
	}
	// Premature Poll #2 (+2s < 5s) -> 400 slow_down (+5s interval escalation -> 10s!)
	advance(2 * time.Second)
	if st, m, _ := pollTokenEndpoint(pollAuthReqID); st != 400 || m["error"] != "slow_down" {
		t.Fatalf("expected 400 slow_down on premature poll #2, got %d %v", st, m)
	}
	// Poll #3 after +6s (< 10s escalated interval) -> 400 slow_down (+5s escalation -> 15s!)
	advance(6 * time.Second)
	if st, m, _ := pollTokenEndpoint(pollAuthReqID); st != 400 || m["error"] != "slow_down" {
		t.Fatalf("expected 400 slow_down on poll #3 (< 10s escalated interval), got %d %v", st, m)
	}

	// Cross-client theft attempt by ciba-ping-client -> 400 invalid_grant
	crossForm := url.Values{
		"grant_type":  {GrantTypeCIBA},
		"auth_req_id": {pollAuthReqID},
	}
	rCross := httptest.NewRequest(http.MethodPost, "https://auth.ciba.example/oauth/token", strings.NewReader(crossForm.Encode()))
	rCross.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rCross.SetBasicAuth("ciba-ping-client", "ping-client-secret-123")
	wCross := httptest.NewRecorder()
	mux.ServeHTTP(wCross, rCross)
	if wCross.Code != http.StatusBadRequest || !strings.Contains(wCross.Body.String(), `"invalid_grant"`) {
		t.Fatalf("expected 400 invalid_grant on cross-client auth_req_id theft, got %d %s", wCross.Code, wCross.Body.String())
	}

	// Wrong user (Bob) attempting to approve Alice's CIBA request via POST /oauth/ciba/verify -> 403 Forbidden!
	verifyPayload, _ := json.Marshal(map[string]string{"auth_req_id": pollAuthReqID, "action": "approve"})
	rWrongUser := httptest.NewRequest(http.MethodPost, "https://auth.ciba.example/oauth/ciba/verify", strings.NewReader(string(verifyPayload)))
	rWrongUser.Header.Set("Content-Type", "application/json")
	rWrongUser = rWrongUser.WithContext(WithPrincipal(rWrongUser.Context(), bobLogin.Principal))
	wWrongUser := httptest.NewRecorder()
	mux.ServeHTTP(wWrongUser, rWrongUser)
	if wWrongUser.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden when Bob attempts to approve Alice's CIBA request, got %d", wWrongUser.Code)
	}

	// Alice approves on consumption device via POST /oauth/ciba/verify
	rAliceVerify := httptest.NewRequest(http.MethodPost, "https://auth.ciba.example/oauth/ciba/verify", strings.NewReader(string(verifyPayload)))
	rAliceVerify.Header.Set("Content-Type", "application/json")
	rAliceVerify = rAliceVerify.WithContext(WithPrincipal(rAliceVerify.Context(), aliceLogin.Principal))
	wAliceVerify := httptest.NewRecorder()
	mux.ServeHTTP(wAliceVerify, rAliceVerify)
	if wAliceVerify.Code != http.StatusOK {
		t.Fatalf("expected 200 OK when Alice approves CIBA request, got %d (%s)", wAliceVerify.Code, wAliceVerify.Body.String())
	}

	// Advance 15s to respect escalated interval and redeem tokens
	advance(15 * time.Second)
	stOK, _, pollTok := pollTokenEndpoint(pollAuthReqID)
	if stOK != http.StatusOK || pollTok.AccessToken == "" || pollTok.IDToken == "" || pollTok.RefreshToken == "" {
		t.Fatalf("expected 200 OK with access+id+refresh tokens on CIBA poll redemption, got %d %+v", stOK, pollTok)
	}

	// Verify certificate-bound cnf["x5t#S256"] on CIBA access token AND auth_req_id claim in ID token!
	cibaATClaims, err := srv.VerifyAccessToken(ctx, pollTok.AccessToken, "https://auth.ciba.example", "https://api.ciba.example", []string{"payments:approve"})
	if err != nil || cibaATClaims.Confirmation == nil || cibaATClaims.Confirmation.X5TS256 != cibaMTLSLeaf.thumbprint {
		t.Fatalf("expected cert-bound CIBA access token, got %+v err=%v", cibaATClaims, err)
	}
	idClaims, err := srv.verifySignedServerJWT(pollTok.IDToken, "JWT")
	if err != nil || idClaims["auth_req_id"] != pollAuthReqID || idClaims["urn:openid:params:jwt:claim:auth_req_id"] != pollAuthReqID {
		t.Fatalf("expected auth_req_id claim in CIBA id_token, got %+v err=%v", idClaims, err)
	}

	// Replay of consumed auth_req_id MUST fail with 400 invalid_grant!
	advance(15 * time.Second)
	if stReplay, mReplay, _ := pollTokenEndpoint(pollAuthReqID); stReplay != 400 || mReplay["error"] != "invalid_grant" {
		t.Fatalf("expected 400 invalid_grant on consumed auth_req_id replay, got %d %v", stReplay, mReplay)
	}

	// Verify id_token_hint + private_key_jwt client auth + DenyBackchannelAuth (`access_denied`) + Expiry (`expired_token`)
	assertion1 := signClientAssertionES256(t, jwtClientKey, "ciba-poll-jwt", "https://auth.ciba.example", "jti-ciba-1", clock())
	stJWT, jwtBC, _ := postBCAuth(url.Values{
		"scope":                 {"openid payments:approve"},
		"id_token_hint":         {pollTok.IDToken},
		"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"},
		"client_assertion":      {assertion1},
	}, "", "", nil)
	if stJWT != http.StatusOK {
		t.Fatalf("expected 200 OK with id_token_hint + private_key_jwt, got %d %v", stJWT, jwtBC)
	}
	denyReqID := jwtBC["auth_req_id"].(string)
	if err := srv.DenyBackchannelAuth(ctx, denyReqID); err != nil {
		t.Fatalf("DenyBackchannelAuth: %v", err)
	}
	assertion2 := signClientAssertionES256(t, jwtClientKey, "ciba-poll-jwt", "https://auth.ciba.example/oauth/token", "jti-ciba-2", clock())
	denyForm := url.Values{
		"grant_type":            {GrantTypeCIBA},
		"auth_req_id":           {denyReqID},
		"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"},
		"client_assertion":      {assertion2},
	}
	rDenyTok := httptest.NewRequest(http.MethodPost, "https://auth.ciba.example/oauth/token", strings.NewReader(denyForm.Encode()))
	rDenyTok.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	wDenyTok := httptest.NewRecorder()
	mux.ServeHTTP(wDenyTok, rDenyTok)
	if wDenyTok.Code != 400 || !strings.Contains(wDenyTok.Body.String(), `"access_denied"`) {
		t.Fatalf("expected 400 access_denied after DenyBackchannelAuth, got %d %s", wDenyTok.Code, wDenyTok.Body.String())
	}

	// Expiry check with login_hint_token
	freshHintTok, _ := srv.IssueLoginHintToken(regAlice.Account.ID, 10*time.Minute)
	expRes, err := srv.StartBackchannelAuth(WithClientCertificate(ctx, cibaMTLSLeaf.cert), BackchannelAuthRequest{
		ClientID:        "ciba-poll-mtls",
		Scopes:          []string{"openid"},
		LoginHintToken:  freshHintTok,
		UserCode:        "9911",
		RequestedExpiry: 10,
	})
	if err != nil {
		t.Fatalf("StartBackchannelAuth expiry: %v", err)
	}
	advance(11 * time.Second)
	if stExp, mExp, _ := pollTokenEndpoint(expRes.AuthReqID); stExp != 400 || mExp["error"] != "expired_token" {
		t.Fatalf("expected 400 expired_token after requested_expiry, got %d %v", stExp, mExp)
	}

	// =========================================================================
	// 4. CIBA `ping` Mode Full Lifecycle
	// =========================================================================
	pingNotifToken := "ping_notif_tok_0123456789_abcdef"
	stPing, pingBC, _ := postBCAuth(url.Values{
		"scope":                     {"openid profile offline_access payments:approve"},
		"login_hint":                {"alice.ciba@example.com"},
		"client_notification_token": {pingNotifToken},
		"binding_message":           {"Confirm Wire #77"},
	}, "ciba-ping-client", "ping-client-secret-123", nil)
	if stPing != http.StatusOK {
		t.Fatalf("ping POST /oauth/bc-authorize failed: %d %v", stPing, pingBC)
	}
	pingAuthReqID := pingBC["auth_req_id"].(string)

	if err := srv.ApproveBackchannelAuth(ctx, pingAuthReqID, nil); err != nil {
		t.Fatalf("ApproveBackchannelAuth ping: %v", err)
	}

	cbMu.Lock()
	if len(pingCallbacks) != 1 ||
		pingCallbacks[0].AuthHeader != "Bearer "+pingNotifToken ||
		pingCallbacks[0].Body["auth_req_id"] != pingAuthReqID {
		cbMu.Unlock()
		t.Fatalf("unexpected ping callback: %+v", pingCallbacks)
	}
	cbMu.Unlock()

	// Client immediately exchanges auth_req_id at /oauth/token upon ping receipt
	pingTokForm := url.Values{
		"grant_type":  {GrantTypeCIBA},
		"auth_req_id": {pingAuthReqID},
	}
	rPingTok := httptest.NewRequest(http.MethodPost, "https://auth.ciba.example/oauth/token", strings.NewReader(pingTokForm.Encode()))
	rPingTok.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rPingTok.SetBasicAuth("ciba-ping-client", "ping-client-secret-123")
	wPingTok := httptest.NewRecorder()
	mux.ServeHTTP(wPingTok, rPingTok)
	if wPingTok.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on ping mode /oauth/token exchange, got %d %s", wPingTok.Code, wPingTok.Body.String())
	}
	var pingTok TokenResponse
	_ = json.Unmarshal(wPingTok.Body.Bytes(), &pingTok)
	if pingTok.AccessToken == "" || pingTok.IDToken == "" || pingTok.RefreshToken == "" {
		t.Fatalf("expected full tokens on ping mode exchange, got %+v", pingTok)
	}

	// =========================================================================
	// 5. CIBA `push` Mode Full Lifecycle (Approve push + /oauth/token rejection + Deny push)
	// =========================================================================
	pushNotifToken := "push_notif_tok_9876543210_fedcba"
	stPush, pushBC, _ := postBCAuth(url.Values{
		"client_id":                 {"ciba-push-mtls"},
		"scope":                     {"openid email offline_access payments:approve"},
		"login_hint":                {"alice.ciba@example.com"},
		"client_notification_token": {pushNotifToken},
	}, "", "", cibaMTLSLeaf.cert)
	if stPush != http.StatusOK {
		t.Fatalf("push POST /oauth/bc-authorize failed: %d %v", stPush, pushBC)
	}
	pushAuthReqID := pushBC["auth_req_id"].(string)

	// CIBA Core §10.1: /oauth/token MUST reject GrantTypeCIBA for `push`-mode clients with `unauthorized_client`!
	pushPollForm := url.Values{
		"grant_type":  {GrantTypeCIBA},
		"client_id":   {"ciba-push-mtls"},
		"auth_req_id": {pushAuthReqID},
	}
	rPushPoll := httptest.NewRequest(http.MethodPost, "https://auth.ciba.example/oauth/token", strings.NewReader(pushPollForm.Encode()))
	rPushPoll.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rPushPoll.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cibaMTLSLeaf.cert}}
	wPushPoll := httptest.NewRecorder()
	mux.ServeHTTP(wPushPoll, rPushPoll)
	if wPushPoll.Code != http.StatusBadRequest || !strings.Contains(wPushPoll.Body.String(), `"unauthorized_client"`) {
		t.Fatalf("expected 400 unauthorized_client when push-mode client calls /oauth/token, got %d %s", wPushPoll.Code, wPushPoll.Body.String())
	}

	// Approve push request -> tokens pushed directly to BackchannelClientNotificationEndpoint!
	if err := srv.ApproveBackchannelAuth(ctx, pushAuthReqID, nil); err != nil {
		t.Fatalf("ApproveBackchannelAuth push: %v", err)
	}
	cbMu.Lock()
	if len(pushCallbacks) != 1 || pushCallbacks[0].AuthHeader != "Bearer "+pushNotifToken {
		cbMu.Unlock()
		t.Fatalf("expected 1 push token callback, got %+v", pushCallbacks)
	}
	pushedBody := pushCallbacks[0].Body
	cbMu.Unlock()

	pushedAT, _ := pushedBody["access_token"].(string)
	pushedID, _ := pushedBody["id_token"].(string)
	pushedRT, _ := pushedBody["refresh_token"].(string)
	if pushedBody["auth_req_id"] != pushAuthReqID || pushedAT == "" || pushedID == "" || pushedRT == "" {
		t.Fatalf("expected full pushed token payload, got %+v", pushedBody)
	}
	pushedClaims, err := srv.VerifyAccessToken(ctx, pushedAT, "https://auth.ciba.example", "https://api.ciba.example", []string{"payments:approve"})
	if err != nil || pushedClaims.Confirmation == nil || pushedClaims.Confirmation.X5TS256 != cibaMTLSLeaf.thumbprint {
		t.Fatalf("expected pushed access token bound to client cert x5t#S256, got %+v err=%v", pushedClaims, err)
	}

	// Push denial -> pushes `{"auth_req_id":"...","error":"access_denied"}` to callback endpoint!
	_, pushDenyBC, _ := postBCAuth(url.Values{
		"client_id":                 {"ciba-push-mtls"},
		"scope":                     {"openid"},
		"login_hint":                {"alice.ciba@example.com"},
		"client_notification_token": {pushNotifToken},
	}, "", "", cibaMTLSLeaf.cert)
	pushDenyID := pushDenyBC["auth_req_id"].(string)
	if err := srv.DenyBackchannelAuth(ctx, pushDenyID); err != nil {
		t.Fatalf("DenyBackchannelAuth push: %v", err)
	}
	cbMu.Lock()
	if len(pushCallbacks) != 2 ||
		pushCallbacks[1].Body["auth_req_id"] != pushDenyID ||
		pushCallbacks[1].Body["error"] != "access_denied" {
		cbMu.Unlock()
		t.Fatalf("expected push denial callback with access_denied, got %+v", pushCallbacks)
	}
	cbMu.Unlock()
}

// ============================================================================
// Benchmarks
// ============================================================================

func BenchmarkComputeCertThumbprintSHA256(b *testing.B) {
	now := time.Now().UTC()
	leaf := newSelfSignedClientCert(b, "bench-thumb.example", now.Add(-time.Minute), now.Add(time.Hour))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		thumb, err := ComputeCertThumbprintSHA256(leaf.cert)
		if err != nil || thumb == "" {
			b.Fatalf("ComputeCertThumbprintSHA256: %v", err)
		}
	}
}

func BenchmarkVerifyMTLSCertBoundToken(b *testing.B) {
	ctx := context.Background()
	now := time.Now().UTC()
	leaf := newSelfSignedClientCert(b, "bench-mtls-client.example", now.Add(-time.Minute), now.Add(time.Hour))

	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:          "https://auth.bench.example",
		DefaultAudience: "https://api.bench.example",
		Clock:           func() time.Time { return now },
		Clients: []OAuthClientConfig{
			{
				ClientID:                              "bench-mtls",
				TokenEndpointAuthMethod:               ClientAuthSelfSignedTLS,
				ClientCertThumbprintSHA256:            leaf.thumbprint,
				TLSClientCertificateBoundAccessTokens: true,
				AllowedGrantTypes:                     []string{GrantTypeClientCredentials},
				AllowedScopes:                         []string{"bench:read"},
				Audiences:                             []string{"https://api.bench.example"},
			},
		},
	})
	if err != nil {
		b.Fatalf("NewOAuth2Server: %v", err)
	}
	tok, err := srv.ExchangeToken(ctx, TokenExchangeRequest{
		GrantType:         GrantTypeClientCredentials,
		ClientID:          "bench-mtls",
		ClientCertificate: leaf.cert,
		Scopes:            []string{"bench:read"},
	})
	if err != nil {
		b.Fatalf("ExchangeToken: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "https://api.bench.example/v1/items", nil)
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	req.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf.cert}}
	opts := MTLSResourceOptions{
		OAuth2Server:     srv,
		RequiredIssuer:   "https://auth.bench.example",
		RequiredAudience: "https://api.bench.example",
		RequiredScopes:   []string{"bench:read"},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p, claims, err := VerifyMTLSRequest(req, opts)
		if err != nil || p == nil || claims == nil {
			b.Fatalf("VerifyMTLSRequest: %v", err)
		}
	}
}

func BenchmarkCIBABackchannelPollLifecycle(b *testing.B) {
	ctx := context.Background()
	now := time.Now().UTC()

	authCfg := DefaultConfig()
	authCfg.Clock = func() time.Time { return now }
	authn, err := NewAuthenticator(authCfg)
	if err != nil {
		b.Fatalf("NewAuthenticator: %v", err)
	}
	_, err = authn.Register(ctx, RegisterInput{
		Email:      "bench.ciba@example.com",
		Username:   "benchciba",
		Password:   "Bench-CIBA-Strong-2026!",
		AutoVerify: true,
	})
	if err != nil {
		b.Fatalf("Register: %v", err)
	}

	leaf := newSelfSignedClientCert(b, "bench-ciba-pos.example", now.Add(-time.Minute), now.Add(time.Hour))
	srv, err := NewOAuth2Server(OAuth2ServerConfig{
		Issuer:          "https://auth.bench.example",
		DefaultAudience: "https://api.bench.example",
		Store:           authn.Store(),
		Hasher:          authn.Hasher(),
		Clock:           func() time.Time { return now },
		Clients: []OAuthClientConfig{
			{
				ClientID:                              "bench-ciba-client",
				TokenEndpointAuthMethod:               ClientAuthSelfSignedTLS,
				ClientCertThumbprintSHA256:            leaf.thumbprint,
				TLSClientCertificateBoundAccessTokens: true,
				BackchannelTokenDeliveryMode:          CIBADeliveryPoll,
				AllowedGrantTypes:                     []string{GrantTypeCIBA},
				AllowedScopes:                         []string{"openid"},
			},
		},
	})
	if err != nil {
		b.Fatalf("NewOAuth2Server: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bcResp, err := srv.StartBackchannelAuth(ctx, BackchannelAuthRequest{
			ClientID:          "bench-ciba-client",
			ClientCertificate: leaf.cert,
			Scopes:            []string{"openid"},
			LoginHint:         "benchciba",
			BindingMessage:    "Bench Approval",
		})
		if err != nil {
			b.Fatalf("StartBackchannelAuth: %v", err)
		}
		if err := srv.ApproveBackchannelAuth(ctx, bcResp.AuthReqID, nil); err != nil {
			b.Fatalf("ApproveBackchannelAuth: %v", err)
		}
		tok, err := srv.ExchangeToken(ctx, TokenExchangeRequest{
			GrantType:         GrantTypeCIBA,
			ClientID:          "bench-ciba-client",
			ClientCertificate: leaf.cert,
			AuthReqID:         bcResp.AuthReqID,
		})
		if err != nil || tok.AccessToken == "" || tok.IDToken == "" {
			b.Fatalf("ExchangeToken CIBA: %v", err)
		}
	}
}
