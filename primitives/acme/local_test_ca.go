package acme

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

// LocalTestCAConfig configures a deterministic in-process RFC 8555 ACME v2 CA for offline verification.
type LocalTestCAConfig struct {
	ListenAddr          string // defaults to "127.0.0.1:0"
	HTTP01TargetAddr    string // optional host:port override for HTTP-01 validation
	TLSALPN01TargetAddr string // optional host:port override for TLS-ALPN-01 validation
	DNS01Lookup         func(fqdn string) ([]string, error)
	CertificateTTL      time.Duration
	RequireEAB          bool
	EABKeys             map[string][]byte // EAB KID -> HMAC-SHA256 secret
}

type caAccount struct {
	id       string
	pub      *ecdsa.PublicKey
	contacts []string
	status   string
	eabKID   string
}

type caIssuedCert struct {
	accountID string
	cert      *x509.Certificate
	certID    string
	replaced  bool
}

type caChallenge struct {
	Challenge
	domain string
}

type caAuthz struct {
	id         string
	accountID  string
	identifier Identifier
	status     string
	challenges []*caChallenge
}

type caOrder struct {
	id          string
	accountID   string
	status      string
	replaces    string
	identifiers []Identifier
	authzIDs    []string
	certPEM     []byte
}

// LocalTestCA is a real RFC 8555 ACME v2 HTTP server backed by an ephemeral Root + Intermediate X.509 CA.
// It validates ES256 JWS signatures, Replay-Nonce single-use tokens, HTTP-01, TLS-ALPN-01, and DNS-01 challenges,
// RFC 8555 External Account Binding (EAB), RFC 8738 IP identifiers, and RFC 9773 ACME Renewal Information (ARI).
type LocalTestCA struct {
	cfg      LocalTestCAConfig
	ln       net.Listener
	srv      *http.Server
	baseURL  string
	rootCert *x509.Certificate
	rootKey  *ecdsa.PrivateKey
	interCrt *x509.Certificate
	interKey *ecdsa.PrivateKey

	mu             sync.Mutex
	nonces         map[string]bool
	accounts       map[string]*caAccount
	orders         map[string]*caOrder
	authzs         map[string]*caAuthz
	chals          map[string]*caChallenge
	revokedSerial  map[string]int
	issuedByCertID map[string]*caIssuedCert
	ariOverrides   map[string]RenewalInfoWindow
	http01Addr     string
	tlsAlpnAddr    string
	dnsLookup      func(fqdn string) ([]string, error)

	seq             atomic.Int64
	badNonceInjects atomic.Int64
	OrdersCreated   atomic.Int64
	CertsIssued     atomic.Int64
}

// StartLocalTestCA creates CA keys, binds a local TCP listener, and serves RFC 8555 ACME v2 endpoints.
func StartLocalTestCA(cfg LocalTestCAConfig) (*LocalTestCA, error) {
	if strings.TrimSpace(cfg.ListenAddr) == "" {
		cfg.ListenAddr = "127.0.0.1:0"
	}
	if cfg.CertificateTTL <= 0 {
		cfg.CertificateTTL = 90 * 24 * time.Hour
	}

	rootKey, err := GenerateP256Key()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	rootTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "RawGo ACME Test Root CA", Organization: []string{"RawGo"}},
		NotBefore:             now.Add(-1 * time.Hour),
		NotAfter:              now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            2,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	if err != nil {
		return nil, err
	}
	rootCert, err := x509.ParseCertificate(rootDER)
	if err != nil {
		return nil, err
	}

	interKey, err := GenerateP256Key()
	if err != nil {
		return nil, err
	}
	interPubDER, _ := x509.MarshalPKIXPublicKey(&interKey.PublicKey)
	interSKID := sha256.Sum256(interPubDER)
	interTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: "RawGo ACME Test Intermediate CA", Organization: []string{"RawGo"}},
		SubjectKeyId:          interSKID[:20],
		NotBefore:             now.Add(-1 * time.Hour),
		NotAfter:              now.Add(5 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
	}
	interDER, err := x509.CreateCertificate(rand.Reader, interTmpl, rootCert, &interKey.PublicKey, rootKey)
	if err != nil {
		return nil, err
	}
	interCert, err := x509.ParseCertificate(interDER)
	if err != nil {
		return nil, err
	}

	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return nil, err
	}

	ca := &LocalTestCA{
		cfg:            cfg,
		ln:             ln,
		baseURL:        "http://" + ln.Addr().String(),
		rootCert:       rootCert,
		rootKey:        rootKey,
		interCrt:       interCert,
		interKey:       interKey,
		nonces:         make(map[string]bool),
		accounts:       make(map[string]*caAccount),
		orders:         make(map[string]*caOrder),
		authzs:         make(map[string]*caAuthz),
		chals:          make(map[string]*caChallenge),
		revokedSerial:  make(map[string]int),
		issuedByCertID: make(map[string]*caIssuedCert),
		ariOverrides:   make(map[string]RenewalInfoWindow),
		http01Addr:     cfg.HTTP01TargetAddr,
		tlsAlpnAddr:    cfg.TLSALPN01TargetAddr,
		dnsLookup:      cfg.DNS01Lookup,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/acme/directory", ca.handleDirectory)
	mux.HandleFunc("/acme/new-nonce", ca.handleNewNonce)
	mux.HandleFunc("/acme/new-acct", ca.handleNewAccount)
	mux.HandleFunc("/acme/acct/", ca.handleAccount)
	mux.HandleFunc("/acme/new-order", ca.handleNewOrder)
	mux.HandleFunc("/acme/authz/", ca.handleAuthz)
	mux.HandleFunc("/acme/chal/", ca.handleChallenge)
	mux.HandleFunc("/acme/finalize/", ca.handleFinalize)
	mux.HandleFunc("/acme/order/", ca.handleOrder)
	mux.HandleFunc("/acme/cert/", ca.handleCert)
	mux.HandleFunc("/acme/revoke-cert", ca.handleRevoke)
	mux.Handle("/acme/renewal-info/", ServeARIHandler("/acme/renewal-info", ca.lookupARIWindow))

	ca.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = ca.srv.Serve(ln)
	}()
	return ca, nil
}

// DirectoryURL returns the ACME v2 directory URL of the running LocalTestCA.
func (ca *LocalTestCA) DirectoryURL() string { return ca.baseURL + "/acme/directory" }

// RootPool returns an *x509.CertPool trusting the LocalTestCA's root certificate.
func (ca *LocalTestCA) RootPool() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(ca.rootCert)
	return pool
}

// RootCertificate returns a copy of the LocalTestCA's X.509 root CA certificate.
func (ca *LocalTestCA) RootCertificate() *x509.Certificate {
	if ca == nil || ca.rootCert == nil {
		return nil
	}
	cp, err := x509.ParseCertificate(ca.rootCert.Raw)
	if err != nil {
		return ca.rootCert
	}
	return cp
}

// IntermediateCertificate returns a copy of the LocalTestCA's X.509 intermediate CA certificate.
func (ca *LocalTestCA) IntermediateCertificate() *x509.Certificate {
	if ca == nil || ca.interCrt == nil {
		return nil
	}
	cp, err := x509.ParseCertificate(ca.interCrt.Raw)
	if err != nil {
		return ca.interCrt
	}
	return cp
}

// SetChallengeTargets updates HTTP-01, TLS-ALPN-01, and DNS-01 validation endpoints dynamically.
func (ca *LocalTestCA) SetChallengeTargets(http01Addr, tlsALPN01Addr string, dnsLookup func(string) ([]string, error)) {
	ca.mu.Lock()
	ca.http01Addr = http01Addr
	ca.tlsAlpnAddr = tlsALPN01Addr
	if dnsLookup != nil {
		ca.dnsLookup = dnsLookup
	}
	ca.mu.Unlock()
}

// InjectBadNonces forces the next n JWS requests to fail with urn:ietf:params:acme:error:badNonce.
func (ca *LocalTestCA) InjectBadNonces(n int64) {
	ca.badNonceInjects.Store(n)
}

// IsRevoked reports whether the certificate with serialNumber has been revoked.
func (ca *LocalTestCA) IsRevoked(serial *big.Int) bool {
	if serial == nil {
		return false
	}
	ca.mu.Lock()
	defer ca.mu.Unlock()
	_, ok := ca.revokedSerial[serial.Text(16)]
	return ok
}

// Close shuts down the LocalTestCA HTTP server.
func (ca *LocalTestCA) Close() error {
	return ca.srv.Close()
}

func (ca *LocalTestCA) issueNonce() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	n := base64.RawURLEncoding.EncodeToString(raw[:])
	ca.mu.Lock()
	ca.nonces[n] = true
	ca.mu.Unlock()
	return n
}

func (ca *LocalTestCA) writeNonceHeader(w http.ResponseWriter) {
	w.Header().Set("Replay-Nonce", ca.issueNonce())
	w.Header().Set("Cache-Control", "no-store")
}

func (ca *LocalTestCA) writeProblem(w http.ResponseWriter, status int, probType, detail string) {
	ca.writeNonceHeader(w)
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(ProblemDetails{
		Type:   probType,
		Detail: detail,
		Status: status,
	})
}

func (ca *LocalTestCA) handleDirectory(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	dir := Directory{
		NewNonce:    ca.baseURL + "/acme/new-nonce",
		NewAccount:  ca.baseURL + "/acme/new-acct",
		NewOrder:    ca.baseURL + "/acme/new-order",
		RevokeCert:  ca.baseURL + "/acme/revoke-cert",
		RenewalInfo: ca.baseURL + "/acme/renewal-info",
	}
	if ca.cfg.RequireEAB {
		dir.Meta = &DirectoryMeta{ExternalAccountRequired: true}
	}
	_ = json.NewEncoder(w).Encode(dir)
}

// SetARIWindow overrides the RFC 9773 RenewalInfoWindow served for certID on LocalTestCA.
func (ca *LocalTestCA) SetARIWindow(certID string, win RenewalInfoWindow) {
	ca.mu.Lock()
	ca.ariOverrides[certID] = win
	ca.mu.Unlock()
}

// WasCertReplaced reports whether an RFC 9773 newOrder with replaces=certID was submitted.
func (ca *LocalTestCA) WasCertReplaced(certID string) bool {
	ca.mu.Lock()
	defer ca.mu.Unlock()
	rec := ca.issuedByCertID[certID]
	return rec != nil && rec.replaced
}

func (ca *LocalTestCA) lookupARIWindow(_ context.Context, certID string, _ []byte, _ *big.Int) (RenewalInfoWindow, error) {
	ca.mu.Lock()
	defer ca.mu.Unlock()
	if win, ok := ca.ariOverrides[certID]; ok {
		return win, nil
	}
	rec := ca.issuedByCertID[certID]
	if rec == nil || rec.cert == nil {
		return RenewalInfoWindow{}, ErrCertNotFound
	}
	lifetime := rec.cert.NotAfter.Sub(rec.cert.NotBefore)
	start := rec.cert.NotBefore.Add(lifetime * 2 / 3).UTC()
	end := start.Add(24 * time.Hour).UTC()
	if end.After(rec.cert.NotAfter) {
		end = rec.cert.NotAfter.UTC()
	}
	return RenewalInfoWindow{
		SuggestedWindow: RenewalInfoSuggestedWindow{
			Start: start,
			End:   end,
		},
		ExplanationURL: ca.baseURL + "/docs/ari",
		RetryAfter:     6 * time.Hour,
	}, nil
}

func (ca *LocalTestCA) handleNewNonce(w http.ResponseWriter, r *http.Request) {
	ca.writeNonceHeader(w)
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (ca *LocalTestCA) verifyJWSRequest(w http.ResponseWriter, r *http.Request, allowJWK bool) (*caAccount, *ecdsa.PublicKey, []byte, bool) {
	if r.Method != http.MethodPost {
		ca.writeProblem(w, http.StatusMethodNotAllowed, "urn:ietf:params:acme:error:malformed", "POST required")
		return nil, nil, nil, false
	}

	if rem := ca.badNonceInjects.Load(); rem > 0 {
		if ca.badNonceInjects.CompareAndSwap(rem, rem-1) {
			ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:badNonce", "injected test badNonce")
			return nil, nil, nil, false
		}
	}

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:malformed", err.Error())
		return nil, nil, nil, false
	}
	var env flattenedJWS
	if err := json.Unmarshal(rawBody, &env); err != nil {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:malformed", "invalid JWS JSON")
		return nil, nil, nil, false
	}
	protBytes, err := base64.RawURLEncoding.DecodeString(env.Protected)
	if err != nil {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:malformed", "invalid protected header b64")
		return nil, nil, nil, false
	}
	var hdr jwsProtectedHeader
	if err := json.Unmarshal(protBytes, &hdr); err != nil {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:malformed", "invalid protected header json")
		return nil, nil, nil, false
	}
	if hdr.Alg != "ES256" {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:badSignatureAlgorithm", "ES256 required")
		return nil, nil, nil, false
	}
	expectedURL := ca.baseURL + r.URL.RequestURI()
	if hdr.URL != expectedURL {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:unauthorized", fmt.Sprintf("JWS url mismatch: got %q want %q", hdr.URL, expectedURL))
		return nil, nil, nil, false
	}

	ca.mu.Lock()
	validNonce := ca.nonces[hdr.Nonce]
	delete(ca.nonces, hdr.Nonce)
	ca.mu.Unlock()
	if !validNonce {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:badNonce", "unknown or replayed nonce")
		return nil, nil, nil, false
	}

	var pubKey *ecdsa.PublicKey
	var acct *caAccount
	if allowJWK && hdr.JWK != nil {
		pk, pErr := parseJWKPublicKey(*hdr.JWK)
		if pErr != nil {
			ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:badPublicKey", pErr.Error())
			return nil, nil, nil, false
		}
		pubKey = pk
	} else if hdr.KID != "" {
		ca.mu.Lock()
		acct = ca.accounts[hdr.KID]
		ca.mu.Unlock()
		if acct == nil {
			ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:accountDoesNotExist", "unknown account KID")
			return nil, nil, nil, false
		}
		pubKey = acct.pub
	} else {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:malformed", "missing kid/jwk")
		return nil, nil, nil, false
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(env.Signature)
	if err != nil || len(sigBytes) != 64 {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:malformed", "invalid ES256 signature length")
		return nil, nil, nil, false
	}
	rInt := new(big.Int).SetBytes(sigBytes[0:32])
	sInt := new(big.Int).SetBytes(sigBytes[32:64])
	digest := sha256.Sum256([]byte(env.Protected + "." + env.Payload))
	if !ecdsa.Verify(pubKey, digest[:], rInt, sInt) {
		ca.writeProblem(w, http.StatusUnauthorized, "urn:ietf:params:acme:error:unauthorized", "ES256 signature verification failed")
		return nil, nil, nil, false
	}

	var payload []byte
	if env.Payload != "" {
		payload, err = base64.RawURLEncoding.DecodeString(env.Payload)
		if err != nil {
			ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:malformed", "invalid payload b64")
			return nil, nil, nil, false
		}
	}
	return acct, pubKey, payload, true
}

func parseJWKPublicKey(j ecJWK) (*ecdsa.PublicKey, error) {
	if j.Kty != "EC" || j.Crv != "P-256" {
		return nil, errors.New("unsupported JWK curve")
	}
	xb, err := base64.RawURLEncoding.DecodeString(j.X)
	if err != nil || len(xb) != 32 {
		return nil, errors.New("invalid P-256 X coordinate")
	}
	yb, err := base64.RawURLEncoding.DecodeString(j.Y)
	if err != nil || len(yb) != 32 {
		return nil, errors.New("invalid P-256 Y coordinate")
	}
	x := new(big.Int).SetBytes(xb)
	y := new(big.Int).SetBytes(yb)
	if !elliptic.P256().IsOnCurve(x, y) {
		return nil, errors.New("point not on P-256 curve")
	}
	return &ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}, nil
}

func (ca *LocalTestCA) handleNewAccount(w http.ResponseWriter, r *http.Request) {
	_, pub, payload, ok := ca.verifyJWSRequest(w, r, true)
	if !ok {
		return
	}
	thumb, err := ComputeJWKThumbprint(pub)
	if err != nil {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:badPublicKey", err.Error())
		return
	}
	kid := ca.baseURL + "/acme/acct/" + thumb
	var req struct {
		Contact                []string        `json:"contact"`
		ExternalAccountBinding json.RawMessage `json:"externalAccountBinding"`
	}
	_ = json.Unmarshal(payload, &req)

	var verifiedEABKID string
	if ca.cfg.RequireEAB || len(req.ExternalAccountBinding) > 0 {
		if len(req.ExternalAccountBinding) == 0 {
			ca.writeProblem(w, http.StatusForbidden, "urn:ietf:params:acme:error:externalAccountRequired", "externalAccountBinding is required by CA policy")
			return
		}
		eabKID, vErr := VerifyExternalAccountBindingJWS(
			req.ExternalAccountBinding,
			pub,
			ca.baseURL+r.URL.RequestURI(),
			func(k string) ([]byte, bool) {
				secret, found := ca.cfg.EABKeys[k]
				return secret, found
			},
		)
		if vErr != nil {
			ca.writeProblem(w, http.StatusUnauthorized, "urn:ietf:params:acme:error:unauthorized", vErr.Error())
			return
		}
		verifiedEABKID = eabKID
	}

	ca.mu.Lock()
	existing := ca.accounts[kid]
	status := http.StatusCreated
	acctStatus := "valid"
	if existing != nil {
		status = http.StatusOK
		if existing.status != "" {
			acctStatus = existing.status
		}
	} else {
		ca.accounts[kid] = &caAccount{id: kid, pub: pub, contacts: req.Contact, status: "valid", eabKID: verifiedEABKID}
	}
	ca.mu.Unlock()

	ca.writeNonceHeader(w)
	w.Header().Set("Location", kid)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":  acctStatus,
		"contact": req.Contact,
	})
}

func (ca *LocalTestCA) handleAccount(w http.ResponseWriter, r *http.Request) {
	acct, _, payload, ok := ca.verifyJWSRequest(w, r, false)
	if !ok {
		return
	}
	if len(payload) > 0 {
		var upd struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(payload, &upd); err == nil && upd.Status == "deactivated" {
			ca.mu.Lock()
			acct.status = "deactivated"
			ca.mu.Unlock()
		}
	}
	ca.mu.Lock()
	st := acct.status
	if st == "" {
		st = "valid"
	}
	contacts := append([]string(nil), acct.contacts...)
	ca.mu.Unlock()

	ca.writeNonceHeader(w)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":  st,
		"contact": contacts,
	})
}

func (ca *LocalTestCA) nextID(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, ca.seq.Add(1))
}

func (ca *LocalTestCA) newToken() string {
	var b [24]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func (ca *LocalTestCA) handleNewOrder(w http.ResponseWriter, r *http.Request) {
	acct, _, payload, ok := ca.verifyJWSRequest(w, r, false)
	if !ok {
		return
	}
	var req struct {
		Identifiers []Identifier `json:"identifiers"`
		Replaces    string       `json:"replaces,omitempty"`
	}
	if err := json.Unmarshal(payload, &req); err != nil || len(req.Identifiers) == 0 {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:malformed", "missing identifiers")
		return
	}

	normIdents := make([]Identifier, len(req.Identifiers))
	for i, ident := range req.Identifiers {
		switch ident.Type {
		case IdentifierTypeIP:
			canonIP, _, ipErr := CanonicalizeIPIdentifier(ident.Value)
			if ipErr != nil || canonIP != ident.Value {
				ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:rejectedIdentifier", fmt.Sprintf("non-canonical or invalid IP identifier %q", ident.Value))
				return
			}
			normIdents[i] = Identifier{Type: IdentifierTypeIP, Value: canonIP}
		case IdentifierTypeDNS, "":
			normIdents[i] = Identifier{Type: IdentifierTypeDNS, Value: normalizeDomainKey(ident.Value)}
		default:
			ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:unsupportedIdentifier", fmt.Sprintf("unsupported identifier type %q", ident.Type))
			return
		}
	}

	if req.Replaces != "" {
		if _, _, pErr := ParseARICertID(req.Replaces); pErr != nil {
			ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:malformed", pErr.Error())
			return
		}
		ca.mu.Lock()
		rec := ca.issuedByCertID[req.Replaces]
		if rec == nil {
			ca.mu.Unlock()
			ca.writeProblem(w, http.StatusNotFound, "urn:ietf:params:acme:error:malformed", "replaces certID does not exist")
			return
		}
		if rec.accountID != acct.id {
			ca.mu.Unlock()
			ca.writeProblem(w, http.StatusUnauthorized, "urn:ietf:params:acme:error:unauthorized", "replaces certID belongs to a different account")
			return
		}
		if rec.replaced {
			ca.mu.Unlock()
			ca.writeProblem(w, http.StatusConflict, "urn:ietf:params:acme:error:alreadyReplaced", "certificate already replaced")
			return
		}
		rec.replaced = true
		ca.mu.Unlock()
	}

	ca.OrdersCreated.Add(1)
	ordID := ca.nextID("ord")
	var authzURLs []string
	var authzIDs []string

	ca.mu.Lock()
	for _, ident := range normIdents {
		azID := ca.nextID("az")
		authzIDs = append(authzIDs, azID)
		authzURLs = append(authzURLs, ca.baseURL+"/acme/authz/"+azID)

		offeredTypes := []string{ChallengeHTTP01, ChallengeTLSALPN01, ChallengeDNS01}
		if ident.Type == IdentifierTypeIP {
			// RFC 8738 §4: dns-01 is NOT valid for IP address identifiers.
			offeredTypes = []string{ChallengeHTTP01, ChallengeTLSALPN01}
		}
		var chals []*caChallenge
		for _, cType := range offeredTypes {
			chID := ca.nextID("ch")
			ch := &caChallenge{
				Challenge: Challenge{
					Type:   cType,
					URL:    ca.baseURL + "/acme/chal/" + chID,
					Token:  ca.newToken(),
					Status: "pending",
				},
				domain: ident.Value,
			}
			ca.chals[chID] = ch
			chals = append(chals, ch)
		}
		ca.authzs[azID] = &caAuthz{
			id:         azID,
			accountID:  acct.id,
			identifier: ident,
			status:     "pending",
			challenges: chals,
		}
	}
	ord := &caOrder{
		id:          ordID,
		accountID:   acct.id,
		status:      "pending",
		replaces:    req.Replaces,
		identifiers: normIdents,
		authzIDs:    authzIDs,
	}
	ca.orders[ordID] = ord
	ca.mu.Unlock()

	ca.writeNonceHeader(w)
	w.Header().Set("Location", ca.baseURL+"/acme/order/"+ordID)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(Order{
		Status:         ord.status,
		Replaces:       ord.replaces,
		Identifiers:    ord.identifiers,
		Authorizations: authzURLs,
		Finalize:       ca.baseURL + "/acme/finalize/" + ordID,
	})
}

func (ca *LocalTestCA) handleAuthz(w http.ResponseWriter, r *http.Request) {
	acct, _, _, ok := ca.verifyJWSRequest(w, r, false)
	if !ok {
		return
	}
	azID := strings.TrimPrefix(r.URL.Path, "/acme/authz/")
	ca.mu.Lock()
	az := ca.authzs[azID]
	if az == nil || az.accountID != acct.id {
		ca.mu.Unlock()
		ca.writeProblem(w, http.StatusNotFound, "urn:ietf:params:acme:error:malformed", "authz not found")
		return
	}
	outChals := make([]Challenge, len(az.challenges))
	for i, c := range az.challenges {
		outChals[i] = c.Challenge
	}
	out := Authorization{
		Identifier: az.identifier,
		Status:     az.status,
		Challenges: outChals,
	}
	ca.mu.Unlock()

	ca.writeNonceHeader(w)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func (ca *LocalTestCA) handleChallenge(w http.ResponseWriter, r *http.Request) {
	acct, _, _, ok := ca.verifyJWSRequest(w, r, false)
	if !ok {
		return
	}
	chID := strings.TrimPrefix(r.URL.Path, "/acme/chal/")

	ca.mu.Lock()
	var targetAz *caAuthz
	var targetCh *caChallenge
	for _, az := range ca.authzs {
		if az.accountID != acct.id {
			continue
		}
		for _, ch := range az.challenges {
			if strings.HasSuffix(ch.URL, "/"+chID) {
				targetAz = az
				targetCh = ch
				break
			}
		}
	}
	httpAddr := ca.http01Addr
	alpnAddr := ca.tlsAlpnAddr
	dnsLookup := ca.dnsLookup
	ca.mu.Unlock()

	if targetAz == nil || targetCh == nil {
		ca.writeProblem(w, http.StatusNotFound, "urn:ietf:params:acme:error:malformed", "challenge not found")
		return
	}

	thumb, err := ComputeJWKThumbprint(acct.pub)
	if err != nil {
		ca.writeProblem(w, http.StatusInternalServerError, "urn:ietf:params:acme:error:serverInternal", err.Error())
		return
	}
	expectedKeyAuth := targetCh.Token + "." + thumb

	valErr := ca.validateChallengeLive(targetCh.Type, targetCh.domain, targetCh.Token, expectedKeyAuth, httpAddr, alpnAddr, dnsLookup)

	ca.mu.Lock()
	if valErr != nil {
		targetCh.Status = "invalid"
		targetCh.Error = &ProblemDetails{
			Type:   "urn:ietf:params:acme:error:unauthorized",
			Detail: valErr.Error(),
			Status: http.StatusForbidden,
		}
		targetAz.status = "invalid"
	} else {
		targetCh.Status = "valid"
		targetCh.Validated = time.Now().UTC().Format(time.RFC3339)
		targetAz.status = "valid"
		for _, ord := range ca.orders {
			if ord.accountID == acct.id && ord.status == "pending" {
				allValid := true
				for _, id := range ord.authzIDs {
					if a := ca.authzs[id]; a == nil || a.status != "valid" {
						allValid = false
						break
					}
				}
				if allValid {
					ord.status = "ready"
				}
			}
		}
	}
	outCh := targetCh.Challenge
	ca.mu.Unlock()

	ca.writeNonceHeader(w)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(outCh)
}

func (ca *LocalTestCA) validateChallengeLive(
	cType, domain, token, expectedKeyAuth, httpAddr, alpnAddr string,
	dnsLookup func(string) ([]string, error),
) error {
	switch cType {
	case ChallengeHTTP01:
		addr := httpAddr
		if addr == "" {
			addr = net.JoinHostPort(domain, "80")
		}
		req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/.well-known/acme-challenge/"+token, nil)
		if err != nil {
			return err
		}
		req.Host = domain
		cli := &http.Client{Timeout: 3 * time.Second}
		resp, err := cli.Do(req)
		if err != nil {
			return fmt.Errorf("http-01 dial failed: %w", err)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("http-01 unexpected status %d", resp.StatusCode)
		}
		if strings.TrimSpace(string(body)) != expectedKeyAuth {
			return fmt.Errorf("http-01 keyAuthorization mismatch: got %q", string(body))
		}
		return nil

	case ChallengeTLSALPN01:
		addr := alpnAddr
		if addr == "" {
			addr = net.JoinHostPort(domain, "443")
		}
		sni := domain
		if _, parsedIP, ipErr := CanonicalizeIPIdentifier(domain); ipErr == nil {
			if arpaSNI, sErr := FormatRFC8738TLSALPNSNI(parsedIP); sErr == nil {
				sni = arpaSNI
			}
		}
		dialer := &net.Dialer{Timeout: 3 * time.Second}
		conn, err := tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{
			ServerName:         sni,
			NextProtos:         []string{ALPNProtocol},
			InsecureSkipVerify: true, // RFC 8737 validation uses self-signed acmeIdentifier cert
			MinVersion:         tls.VersionTLS12,
		})
		if err != nil {
			return fmt.Errorf("tls-alpn-01 handshake failed: %w", err)
		}
		state := conn.ConnectionState()
		_ = conn.Close()
		if state.NegotiatedProtocol != ALPNProtocol {
			return fmt.Errorf("tls-alpn-01 negotiated %q instead of %q", state.NegotiatedProtocol, ALPNProtocol)
		}
		if len(state.PeerCertificates) == 0 {
			return errors.New("tls-alpn-01 peer sent no certificates")
		}
		return VerifyTLSALPN01Cert(state.PeerCertificates[0], domain, expectedKeyAuth)

	case ChallengeDNS01:
		if dnsLookup == nil {
			return errors.New("dns-01 lookup not configured on LocalTestCA")
		}
		fqdn := "_acme-challenge." + strings.TrimPrefix(domain, "*.")
		txts, err := dnsLookup(fqdn)
		if err != nil {
			return err
		}
		want := DNS01TXTValue(expectedKeyAuth)
		for _, t := range txts {
			if strings.TrimSpace(t) == want {
				return nil
			}
		}
		return fmt.Errorf("dns-01 TXT mismatch on %s: wanted %q, got %v", fqdn, want, txts)

	default:
		return fmt.Errorf("unsupported challenge type %q", cType)
	}
}

func (ca *LocalTestCA) handleFinalize(w http.ResponseWriter, r *http.Request) {
	acct, _, payload, ok := ca.verifyJWSRequest(w, r, false)
	if !ok {
		return
	}
	ordID := strings.TrimPrefix(r.URL.Path, "/acme/finalize/")

	var req struct {
		CSR string `json:"csr"`
	}
	if err := json.Unmarshal(payload, &req); err != nil || req.CSR == "" {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:badCSR", "missing csr")
		return
	}
	csrDER, err := base64.RawURLEncoding.DecodeString(req.CSR)
	if err != nil {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:badCSR", err.Error())
		return
	}
	csr, err := x509.ParseCertificateRequest(csrDER)
	if err != nil {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:badCSR", err.Error())
		return
	}
	if err := csr.CheckSignature(); err != nil {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:badCSR", "CSR signature invalid")
		return
	}

	ca.mu.Lock()
	ord := ca.orders[ordID]
	if ord == nil || ord.accountID != acct.id {
		ca.mu.Unlock()
		ca.writeProblem(w, http.StatusNotFound, "urn:ietf:params:acme:error:malformed", "order not found")
		return
	}
	for _, azID := range ord.authzIDs {
		if az := ca.authzs[azID]; az == nil || az.status != "valid" {
			ca.mu.Unlock()
			ca.writeProblem(w, http.StatusForbidden, "urn:ietf:params:acme:error:orderNotReady", "authorizations not valid")
			return
		}
	}
	ca.mu.Unlock()

	if err := validateCSRMatchesOrderIdentifiers(csr, ord.identifiers); err != nil {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:badCSR", err.Error())
		return
	}

	leafCert, leafDER, err := IssueRFC8738LeafCertificate(csrDER, ca.interCrt, ca.interKey, ca.cfg.CertificateTTL)
	if err != nil {
		ca.writeProblem(w, http.StatusInternalServerError, "urn:ietf:params:acme:error:serverInternal", err.Error())
		return
	}
	ariCertID, _ := ComputeARICertID(leafCert)
	var chainBuf strings.Builder
	_ = pem.Encode(&chainBuf, &pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	_ = pem.Encode(&chainBuf, &pem.Block{Type: "CERTIFICATE", Bytes: ca.interCrt.Raw})

	ca.mu.Lock()
	ord.certPEM = []byte(chainBuf.String())
	ord.status = "valid"
	if ariCertID != "" {
		ca.issuedByCertID[ariCertID] = &caIssuedCert{
			accountID: acct.id,
			cert:      leafCert,
			certID:    ariCertID,
		}
	}
	authzURLs := make([]string, len(ord.authzIDs))
	for i, id := range ord.authzIDs {
		authzURLs[i] = ca.baseURL + "/acme/authz/" + id
	}
	replaces := ord.replaces
	ca.mu.Unlock()
	ca.CertsIssued.Add(1)

	ca.writeNonceHeader(w)
	w.Header().Set("Location", ca.baseURL+"/acme/order/"+ordID)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(Order{
		Status:         "valid",
		Replaces:       replaces,
		Identifiers:    ord.identifiers,
		Authorizations: authzURLs,
		Finalize:       ca.baseURL + "/acme/finalize/" + ordID,
		Certificate:    ca.baseURL + "/acme/cert/" + ordID,
	})
}

func (ca *LocalTestCA) handleOrder(w http.ResponseWriter, r *http.Request) {
	acct, _, _, ok := ca.verifyJWSRequest(w, r, false)
	if !ok {
		return
	}
	ordID := strings.TrimPrefix(r.URL.Path, "/acme/order/")
	ca.mu.Lock()
	ord := ca.orders[ordID]
	if ord == nil || ord.accountID != acct.id {
		ca.mu.Unlock()
		ca.writeProblem(w, http.StatusNotFound, "urn:ietf:params:acme:error:malformed", "order not found")
		return
	}
	certURL := ""
	if len(ord.certPEM) > 0 {
		certURL = ca.baseURL + "/acme/cert/" + ordID
	}
	authzURLs := make([]string, len(ord.authzIDs))
	for i, id := range ord.authzIDs {
		authzURLs[i] = ca.baseURL + "/acme/authz/" + id
	}
	out := Order{
		Status:         ord.status,
		Replaces:       ord.replaces,
		Identifiers:    ord.identifiers,
		Authorizations: authzURLs,
		Finalize:       ca.baseURL + "/acme/finalize/" + ordID,
		Certificate:    certURL,
	}
	ca.mu.Unlock()

	ca.writeNonceHeader(w)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func (ca *LocalTestCA) handleCert(w http.ResponseWriter, r *http.Request) {
	acct, _, _, ok := ca.verifyJWSRequest(w, r, false)
	if !ok {
		return
	}
	ordID := strings.TrimPrefix(r.URL.Path, "/acme/cert/")
	ca.mu.Lock()
	ord := ca.orders[ordID]
	var pemBytes []byte
	if ord != nil && ord.accountID == acct.id {
		pemBytes = append([]byte(nil), ord.certPEM...)
	}
	ca.mu.Unlock()
	if len(pemBytes) == 0 {
		ca.writeProblem(w, http.StatusNotFound, "urn:ietf:params:acme:error:malformed", "certificate not ready")
		return
	}
	ca.writeNonceHeader(w)
	w.Header().Set("Content-Type", "application/pem-certificate-chain")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pemBytes)
}

func (ca *LocalTestCA) handleRevoke(w http.ResponseWriter, r *http.Request) {
	_, _, payload, ok := ca.verifyJWSRequest(w, r, false)
	if !ok {
		return
	}
	var req struct {
		Certificate string `json:"certificate"`
		Reason      int    `json:"reason"`
	}
	if err := json.Unmarshal(payload, &req); err != nil || req.Certificate == "" {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:malformed", "missing certificate")
		return
	}
	der, err := base64.RawURLEncoding.DecodeString(req.Certificate)
	if err != nil {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:malformed", err.Error())
		return
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		ca.writeProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:malformed", err.Error())
		return
	}
	ca.mu.Lock()
	ca.revokedSerial[cert.SerialNumber.Text(16)] = req.Reason
	ca.mu.Unlock()

	ca.writeNonceHeader(w)
	w.WriteHeader(http.StatusOK)
}
