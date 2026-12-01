package servicemesh

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"strings"
	"time"
)

var (
	// ErrInvalidMeshTrustDomain indicates an empty or malformed SPIFFE trust domain.
	ErrInvalidMeshTrustDomain = errors.New("servicemesh: invalid SPIFFE trust domain")
	// ErrUntrustedWorkloadSVID indicates a peer certificate failed X.509 chain or SPIFFE URI verification.
	ErrUntrustedWorkloadSVID = errors.New("servicemesh: untrusted or mismatched SPIFFE workload SVID")
)

// MeshTrustCA holds a PEM-encoded ECDSA P-256 Root Mesh Certificate Authority for an isolated trust domain.
type MeshTrustCA struct {
	TrustDomain       string    `json:"trust_domain"`
	CertPEM           string    `json:"cert_pem"`
	PrivateKeyPEM     string    `json:"private_key_pem"`
	FingerprintSHA256 string    `json:"fingerprint_sha256"`
	SerialHex         string    `json:"serial_hex"`
	NotBefore         time.Time `json:"not_before"`
	NotAfter          time.Time `json:"not_after"`
}

// WorkloadSVID holds a short-lived X.509v3 SPIFFE Verifiable Identity Document for east-west mTLS.
type WorkloadSVID struct {
	SPIFFEID              string    `json:"spiffe_id"`
	TrustDomain           string    `json:"trust_domain"`
	EnvID                 string    `json:"env_id"`
	ServiceSlug           string    `json:"service_slug"`
	SerialHex             string    `json:"serial_hex"`
	LeafFingerprintSHA256 string    `json:"leaf_fingerprint_sha256"`
	CAFingerprintSHA256   string    `json:"ca_fingerprint_sha256"`
	NotBefore             time.Time `json:"not_before"`
	NotAfter              time.Time `json:"not_after"`
	LeafCertPEM           string    `json:"leaf_cert_pem"`
	PrivateKeyPEM         string    `json:"private_key_pem"`
	RootCAPEM             string    `json:"root_ca_pem"`
}

func randomSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	return rand.Int(rand.Reader, limit)
}

func sanitizeMeshToken(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-.")
}

// NewMeshTrustCA generates a self-signed ECDSA P-256 Root CA bound to trustDomain.
func NewMeshTrustCA(trustDomain string, validity time.Duration, now time.Time) (MeshTrustCA, error) {
	td := sanitizeMeshToken(trustDomain)
	if td == "" {
		return MeshTrustCA{}, ErrInvalidMeshTrustDomain
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if validity <= 0 {
		validity = 365 * 24 * time.Hour
	}

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return MeshTrustCA{}, err
	}
	serial, err := randomSerial()
	if err != nil {
		return MeshTrustCA{}, err
	}
	rootURI, err := url.Parse("spiffe://" + td)
	if err != nil {
		return MeshTrustCA{}, ErrInvalidMeshTrustDomain
	}

	notBefore := now.Add(-1 * time.Minute)
	notAfter := now.Add(validity)
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "RawGo Zero-Trust Mesh CA (" + td + ")",
			Organization: []string{"RawGo ServiceMesh"},
		},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
		URIs:                  []*url.URL{rootURI},
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return MeshTrustCA{}, err
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return MeshTrustCA{}, err
	}
	sum := sha256.Sum256(der)
	return MeshTrustCA{
		TrustDomain:       td,
		CertPEM:           string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		PrivateKeyPEM:     string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})),
		FingerprintSHA256: hex.EncodeToString(sum[:]),
		SerialHex:         hex.EncodeToString(serial.Bytes()),
		NotBefore:         notBefore,
		NotAfter:          notAfter,
	}, nil
}

// IssueWorkloadSVID signs a short-lived X.509v3 leaf SVID carrying spiffe://<trustDomain>/env/<envID>/svc/<serviceSlug>.
func IssueWorkloadSVID(ca MeshTrustCA, envID, serviceSlug string, ttl time.Duration, now time.Time) (WorkloadSVID, error) {
	td := sanitizeMeshToken(ca.TrustDomain)
	cleanEnv := sanitizeMeshToken(envID)
	cleanSvc := sanitizeMeshToken(serviceSlug)
	if td == "" || cleanEnv == "" || cleanSvc == "" {
		return WorkloadSVID{}, fmt.Errorf("%w: trustDomain, envID, and serviceSlug are required", ErrInvalidMeshTrustDomain)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}

	caCertBlock, _ := pem.Decode([]byte(ca.CertPEM))
	caKeyBlock, _ := pem.Decode([]byte(ca.PrivateKeyPEM))
	if caCertBlock == nil || caKeyBlock == nil {
		return WorkloadSVID{}, fmt.Errorf("%w: malformed CA PEM", ErrUntrustedWorkloadSVID)
	}
	caCert, err := x509.ParseCertificate(caCertBlock.Bytes)
	if err != nil {
		return WorkloadSVID{}, err
	}
	caKey, err := x509.ParseECPrivateKey(caKeyBlock.Bytes)
	if err != nil {
		return WorkloadSVID{}, err
	}

	leafPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return WorkloadSVID{}, err
	}
	serial, err := randomSerial()
	if err != nil {
		return WorkloadSVID{}, err
	}
	spiffeStr := fmt.Sprintf("spiffe://%s/env/%s/svc/%s", td, cleanEnv, cleanSvc)
	spiffeURI, err := url.Parse(spiffeStr)
	if err != nil {
		return WorkloadSVID{}, err
	}

	notBefore := now.Add(-1 * time.Minute)
	notAfter := now.Add(ttl)
	leafTmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   fmt.Sprintf("%s.%s.%s", cleanSvc, cleanEnv, td),
			Organization: []string{"RawGo Mesh Workload"},
		},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost", fmt.Sprintf("%s.%s.mesh.internal", cleanSvc, cleanEnv)},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		URIs:                  []*url.URL{spiffeURI},
	}

	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafPriv.PublicKey, caKey)
	if err != nil {
		return WorkloadSVID{}, err
	}
	leafKeyDER, err := x509.MarshalECPrivateKey(leafPriv)
	if err != nil {
		return WorkloadSVID{}, err
	}
	leafSum := sha256.Sum256(leafDER)
	caSum := sha256.Sum256(caCert.Raw)

	return WorkloadSVID{
		SPIFFEID:              spiffeStr,
		TrustDomain:           td,
		EnvID:                 cleanEnv,
		ServiceSlug:           cleanSvc,
		SerialHex:             hex.EncodeToString(serial.Bytes()),
		LeafFingerprintSHA256: hex.EncodeToString(leafSum[:]),
		CAFingerprintSHA256:   hex.EncodeToString(caSum[:]),
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		LeafCertPEM:           string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})),
		PrivateKeyPEM:         string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: leafKeyDER})),
		RootCAPEM:             ca.CertPEM,
	}, nil
}

// VerifyWorkloadPeerCert verifies leafPEM against rootCAPEM at `now` and enforces expectedTrustDomain.
func VerifyWorkloadPeerCert(leafPEM, rootCAPEM []byte, expectedTrustDomain string, now time.Time) (string, string, time.Time, error) {
	block, _ := pem.Decode(leafPEM)
	if block == nil {
		return "", "", time.Time{}, fmt.Errorf("%w: invalid leaf PEM", ErrUntrustedWorkloadSVID)
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", "", time.Time{}, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(rootCAPEM) {
		return "", "", time.Time{}, fmt.Errorf("%w: empty or invalid root CA bundle", ErrUntrustedWorkloadSVID)
	}
	return verifyParsedLeafWithPool(leaf, pool, expectedTrustDomain, now)
}

func hasWorkloadExtKeyUsage(ekus []x509.ExtKeyUsage) bool {
	if len(ekus) == 0 {
		return false
	}
	for _, u := range ekus {
		if u == x509.ExtKeyUsageClientAuth || u == x509.ExtKeyUsageServerAuth || u == x509.ExtKeyUsageAny {
			return true
		}
	}
	return false
}

func verifyParsedLeafWithPool(leaf *x509.Certificate, pool *x509.CertPool, expectedTrustDomain string, now time.Time) (string, string, time.Time, error) {
	if pool == nil {
		return "", "", time.Time{}, fmt.Errorf("%w: nil root CA pool", ErrUntrustedWorkloadSVID)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if !hasWorkloadExtKeyUsage(leaf.ExtKeyUsage) {
		return "", "", time.Time{}, fmt.Errorf("%w: missing server/client workload ExtKeyUsage", ErrUntrustedWorkloadSVID)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:       pool,
		CurrentTime: now,
		KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
	}); err != nil {
		return "", "", time.Time{}, fmt.Errorf("%w: %v", ErrUntrustedWorkloadSVID, err)
	}

	td := sanitizeMeshToken(expectedTrustDomain)
	for _, u := range leaf.URIs {
		if u != nil && u.Scheme == "spiffe" && (td == "" || strings.EqualFold(u.Host, td)) && strings.HasPrefix(u.Path, "/env/") {
			return u.String(), hex.EncodeToString(leaf.SerialNumber.Bytes()), leaf.NotAfter.UTC(), nil
		}
	}
	return "", "", time.Time{}, fmt.Errorf("%w: missing spiffe://%s SAN URI", ErrUntrustedWorkloadSVID, td)
}

// BuildMutualTLSConfig constructs a strict TLS 1.3 mutual-TLS configuration enforcing SPIFFE trust-domain peer identity,
// reusing the pre-parsed X.509 Root CA CertPool across handshakes with zero per-connection PEM decoding.
func BuildMutualTLSConfig(svid WorkloadSVID, expectedTrustDomain string) (*tls.Config, error) {
	pair, err := tls.X509KeyPair([]byte(svid.LeafCertPEM), []byte(svid.PrivateKeyPEM))
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(svid.RootCAPEM)) {
		return nil, fmt.Errorf("%w: invalid RootCAPEM", ErrUntrustedWorkloadSVID)
	}
	td := sanitizeMeshToken(expectedTrustDomain)
	if td == "" {
		td = sanitizeMeshToken(svid.TrustDomain)
	}

	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{pair},
		RootCAs:      pool,
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ServerName:   "localhost",
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return ErrUntrustedWorkloadSVID
			}
			leaf, pErr := x509.ParseCertificate(rawCerts[0])
			if pErr != nil {
				return pErr
			}
			_, _, _, vErr := verifyParsedLeafWithPool(leaf, pool, td, time.Now().UTC())
			return vErr
		},
	}, nil
}
