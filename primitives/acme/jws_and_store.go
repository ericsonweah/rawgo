package acme

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Version is the semantic version of github.com/ericsonweah/rawgo/primitives/acme.
const Version = "0.2.0"

// ALPNProtocol is the RFC 8737 TLS-ALPN-01 negotiation token.
const ALPNProtocol = "acme-tls/1"

var (
	// ErrHostNotAllowed indicates that HostPolicy rejected certificate issuance for a domain.
	ErrHostNotAllowed = errors.New("acme: host not allowed by HostPolicy")
	// ErrCertNotFound indicates no stored certificate exists for the requested domain.
	ErrCertNotFound = errors.New("acme: certificate not found in store")
	// ErrManagerClosed indicates Manager.Shutdown has already been called.
	ErrManagerClosed = errors.New("acme: manager is closed")
	// ErrInvalidEncryptionKey indicates FileCertStore encryption key is neither empty nor 32 bytes.
	ErrInvalidEncryptionKey = errors.New("acme: encryption key must be empty or 32 bytes for AES-256-GCM")
	// ErrChallengeNotFound indicates no active ACME challenge matches the token or domain.
	ErrChallengeNotFound = errors.New("acme: active challenge not found")
)

// ProblemDetails represents an RFC 7807 / RFC 8555 ACME server error response.
type ProblemDetails struct {
	Type        string           `json:"type"`
	Detail      string           `json:"detail"`
	Status      int              `json:"status,omitempty"`
	Instance    string           `json:"instance,omitempty"`
	Subproblems []ProblemDetails `json:"subproblems,omitempty"`
}

func (p *ProblemDetails) Error() string {
	if p == nil {
		return "acme: unknown problem"
	}
	return fmt.Sprintf("acme problem (%d %s): %s", p.Status, p.Type, p.Detail)
}

// IsBadNonce reports whether the server returned urn:ietf:params:acme:error:badNonce.
func (p *ProblemDetails) IsBadNonce() bool {
	return p != nil && strings.HasSuffix(strings.TrimSpace(p.Type), ":badNonce")
}

// GenerateP256Key generates a fresh ECDSA P-256 private key using crypto/rand.
func GenerateP256Key() (*ecdsa.PrivateKey, error) {
	return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
}

// EncodeECPrivateKeyPEM encodes an ECDSA private key as PKCS#8 PEM.
func EncodeECPrivateKeyPEM(key *ecdsa.PrivateKey) ([]byte, error) {
	if key == nil {
		return nil, errors.New("acme: nil private key")
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// ParseECPrivateKeyPEM parses a PKCS#8 or SEC1 EC PRIVATE KEY PEM block.
func ParseECPrivateKeyPEM(pemBytes []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("acme: invalid PEM private key")
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		ec, ok := k.(*ecdsa.PrivateKey)
		if !ok {
			return nil, errors.New("acme: PKCS#8 key is not ECDSA")
		}
		return ec, nil
	}
	return x509.ParseECPrivateKey(block.Bytes)
}

// ecJWK matches RFC 7638 lexicographical field order ("crv", "kty", "x", "y")
// so json.Marshal produces the exact canonical JWK representation required for thumbprints.
type ecJWK struct {
	Crv string `json:"crv"`
	Kty string `json:"kty"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

func publicJWK(pub *ecdsa.PublicKey) (ecJWK, error) {
	if pub == nil || pub.Curve != elliptic.P256() {
		return ecJWK{}, errors.New("acme: public key must be ECDSA P-256")
	}
	byteLen := (pub.Curve.Params().BitSize + 7) / 8 // 32 bytes for P-256
	xBytes := pub.X.FillBytes(make([]byte, byteLen))
	yBytes := pub.Y.FillBytes(make([]byte, byteLen))
	return ecJWK{
		Crv: "P-256",
		Kty: "EC",
		X:   base64.RawURLEncoding.EncodeToString(xBytes),
		Y:   base64.RawURLEncoding.EncodeToString(yBytes),
	}, nil
}

// ComputeJWKThumbprint computes the RFC 7638 SHA-256 base64url thumbprint of an ECDSA P-256 public key.
func ComputeJWKThumbprint(pub *ecdsa.PublicKey) (string, error) {
	jwk, err := publicJWK(pub)
	if err != nil {
		return "", err
	}
	canonicalJSON, err := json.Marshal(jwk)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonicalJSON)
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// KeyAuthorization returns "<token>.<jwkThumbprint>" per RFC 8555 Section 8.1.
func KeyAuthorization(token string, accountKey *ecdsa.PrivateKey) (string, error) {
	if accountKey == nil {
		return "", errors.New("acme: accountKey is nil")
	}
	cleanTok := strings.TrimSpace(token)
	if cleanTok == "" || !isValidACMEToken(cleanTok) {
		return "", errors.New("acme: invalid challenge token characters")
	}
	thumb, err := ComputeJWKThumbprint(&accountKey.PublicKey)
	if err != nil {
		return "", err
	}
	return cleanTok + "." + thumb, nil
}

// DNS01TXTValue computes base64url(SHA-256(keyAuthorization)) for _acme-challenge.<domain> TXT records.
func DNS01TXTValue(keyAuthorization string) string {
	sum := sha256.Sum256([]byte(keyAuthorization))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func isValidACMEToken(tok string) bool {
	if len(tok) == 0 || len(tok) > 256 {
		return false
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}

type jwsProtectedHeader struct {
	Alg   string `json:"alg"`
	Nonce string `json:"nonce"`
	URL   string `json:"url"`
	JWK   *ecJWK `json:"jwk,omitempty"`
	KID   string `json:"kid,omitempty"`
}

type flattenedJWS struct {
	Protected string `json:"protected"`
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

// signFlattenedJWS signs an RFC 8555 flattened JSON Web Signature using ES256 (fixed 64-byte R || S).
// Pass nil payload for POST-as-GET requests (empty base64url payload "").
func signFlattenedJWS(key *ecdsa.PrivateKey, kid, nonce, reqURL string, payload []byte) ([]byte, error) {
	if key == nil || key.Curve != elliptic.P256() {
		return nil, errors.New("acme: ES256 requires a P-256 private key")
	}
	hdr := jwsProtectedHeader{
		Alg:   "ES256",
		Nonce: nonce,
		URL:   reqURL,
	}
	if kid != "" {
		hdr.KID = kid
	} else {
		jwk, err := publicJWK(&key.PublicKey)
		if err != nil {
			return nil, err
		}
		hdr.JWK = &jwk
	}

	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		return nil, err
	}
	protB64 := base64.RawURLEncoding.EncodeToString(hdrJSON)

	payB64 := ""
	if payload != nil {
		payB64 = base64.RawURLEncoding.EncodeToString(payload)
	}

	signingInput := protB64 + "." + payB64
	digest := sha256.Sum256([]byte(signingInput))

	rInt, sInt, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return nil, err
	}
	var rawSig [64]byte
	rInt.FillBytes(rawSig[0:32])
	sInt.FillBytes(rawSig[32:64])

	return json.Marshal(flattenedJWS{
		Protected: protB64,
		Payload:   payB64,
		Signature: base64.RawURLEncoding.EncodeToString(rawSig[:]),
	})
}

// =============================================================================
// Certificate Bundle & Encrypted / Atomic Stores
// =============================================================================

// CertBundle stores a PEM-encoded X.509 certificate chain, its private key, and metadata.
type CertBundle struct {
	Domain     string    `json:"domain"`
	CertPEM    []byte    `json:"cert_pem"`
	KeyPEM     []byte    `json:"key_pem"`
	OCSPStaple []byte    `json:"ocsp_staple,omitempty"`
	NotBefore  time.Time `json:"not_before"`
	NotAfter   time.Time `json:"not_after"`
	IssuedAt   time.Time `json:"issued_at"`
}

// TLSCertificate parses CertBundle into a *tls.Certificate with Leaf populated.
func (b CertBundle) TLSCertificate() (*tls.Certificate, error) {
	cert, err := tls.X509KeyPair(b.CertPEM, b.KeyPEM)
	if err != nil {
		return nil, err
	}
	if len(cert.Certificate) > 0 && cert.Leaf == nil {
		if leaf, pErr := x509.ParseCertificate(cert.Certificate[0]); pErr == nil {
			cert.Leaf = leaf
		}
	}
	if len(b.OCSPStaple) > 0 {
		cert.OCSPStaple = append([]byte(nil), b.OCSPStaple...)
	}
	return &cert, nil
}

// CertStore persists issued ACME certificates and account credentials.
type CertStore interface {
	GetCert(domain string) (CertBundle, error)
	PutCert(bundle CertBundle) error
	DeleteCert(domain string) error
	ListDomains() ([]string, error)
	GetAccount(directoryURL string) (kid string, keyPEM []byte, err error)
	PutAccount(directoryURL, kid string, keyPEM []byte) error
}

// MemoryCertStore is a concurrency-safe in-memory CertStore.
type MemoryCertStore struct {
	mu       sync.RWMutex
	certs    map[string]CertBundle
	accounts map[string]struct {
		kid    string
		keyPEM []byte
	}
}

// NewMemoryCertStore creates an empty MemoryCertStore.
func NewMemoryCertStore() *MemoryCertStore {
	return &MemoryCertStore{
		certs: make(map[string]CertBundle),
		accounts: make(map[string]struct {
			kid    string
			keyPEM []byte
		}),
	}
}

func normalizeDomainKey(d string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(d), "."))
}

func isValidACMEDomainOrIP(cleanDom string) bool {
	if cleanDom == "" || len(cleanDom) > 253 {
		return false
	}
	if net.ParseIP(cleanDom) != nil {
		return true
	}
	d := strings.TrimPrefix(cleanDom, "*.")
	if d == "" || strings.HasPrefix(d, ".") || strings.Contains(d, "..") {
		return false
	}
	labels := strings.Split(d, ".")
	for _, lbl := range labels {
		if len(lbl) == 0 || len(lbl) > 63 || lbl[0] == '-' || lbl[len(lbl)-1] == '-' {
			return false
		}
		for i := 0; i < len(lbl); i++ {
			c := lbl[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return false
			}
		}
	}
	return true
}

func (m *MemoryCertStore) GetCert(domain string) (CertBundle, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.certs[normalizeDomainKey(domain)]
	if !ok {
		return CertBundle{}, ErrCertNotFound
	}
	b.CertPEM = append([]byte(nil), b.CertPEM...)
	b.KeyPEM = append([]byte(nil), b.KeyPEM...)
	b.OCSPStaple = append([]byte(nil), b.OCSPStaple...)
	return b, nil
}

func (m *MemoryCertStore) PutCert(b CertBundle) error {
	key := normalizeDomainKey(b.Domain)
	if key == "" {
		return errors.New("acme: CertBundle.Domain must not be empty")
	}
	b.Domain = key
	b.CertPEM = append([]byte(nil), b.CertPEM...)
	b.KeyPEM = append([]byte(nil), b.KeyPEM...)
	b.OCSPStaple = append([]byte(nil), b.OCSPStaple...)
	m.mu.Lock()
	m.certs[key] = b
	m.mu.Unlock()
	return nil
}

func (m *MemoryCertStore) DeleteCert(domain string) error {
	m.mu.Lock()
	delete(m.certs, normalizeDomainKey(domain))
	m.mu.Unlock()
	return nil
}

func (m *MemoryCertStore) ListDomains() ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.certs))
	for k := range m.certs {
		out = append(out, k)
	}
	return out, nil
}

func (m *MemoryCertStore) GetAccount(directoryURL string) (string, []byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	acc, ok := m.accounts[strings.TrimSpace(directoryURL)]
	if !ok {
		return "", nil, ErrCertNotFound
	}
	return acc.kid, append([]byte(nil), acc.keyPEM...), nil
}

func (m *MemoryCertStore) PutAccount(directoryURL, kid string, keyPEM []byte) error {
	m.mu.Lock()
	m.accounts[strings.TrimSpace(directoryURL)] = struct {
		kid    string
		keyPEM []byte
	}{kid: kid, keyPEM: append([]byte(nil), keyPEM...)}
	m.mu.Unlock()
	return nil
}

// FileCertStore persists certificates and account keys atomically inside a 0700 directory,
// optionally encrypting all stored bundles with AES-256-GCM bound to each entry's AAD.
type FileCertStore struct {
	dir    string
	aead   cipher.AEAD
	fileMu sync.RWMutex
}

// OpenFileCertStore opens or creates a 0700 certificate directory. If encryptionKey is non-empty,
// it must be 32 bytes and enables authenticated AES-256-GCM encryption at rest.
func OpenFileCertStore(dir string, encryptionKey []byte) (*FileCertStore, error) {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		return nil, errors.New("acme: FileCertStore dir must not be empty")
	}
	var aead cipher.AEAD
	if len(encryptionKey) > 0 {
		if len(encryptionKey) != 32 {
			return nil, ErrInvalidEncryptionKey
		}
		blk, err := aes.NewCipher(encryptionKey)
		if err != nil {
			return nil, err
		}
		aead, err = cipher.NewGCM(blk)
		if err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(filepath.Join(cleanDir, "certs"), 0o700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(cleanDir, "accounts"), 0o700); err != nil {
		return nil, err
	}
	return &FileCertStore{dir: cleanDir, aead: aead}, nil
}

func safeStoreFilename(key string) string {
	sum := sha256.Sum256([]byte(key))
	return fmt.Sprintf("%x.json", sum[:16])
}

func (s *FileCertStore) writeSealed(subDir, logicalKey string, plain []byte) error {
	data := plain
	if s.aead != nil {
		nonce := make([]byte, s.aead.NonceSize())
		if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
			return err
		}
		ct := s.aead.Seal(nil, nonce, plain, []byte(logicalKey))
		env, err := json.Marshal(map[string]string{
			"alg":   "AES-256-GCM",
			"nonce": base64.RawStdEncoding.EncodeToString(nonce),
			"ct":    base64.RawStdEncoding.EncodeToString(ct),
		})
		if err != nil {
			return err
		}
		data = env
	}

	target := filepath.Join(s.dir, subDir, safeStoreFilename(logicalKey))
	tmp := fmt.Sprintf("%s.tmp.%d", target, time.Now().UnixNano())
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, target)
}

func (s *FileCertStore) readSealed(subDir, logicalKey string) ([]byte, error) {
	target := filepath.Join(s.dir, subDir, safeStoreFilename(logicalKey))
	raw, err := os.ReadFile(target)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrCertNotFound
		}
		return nil, err
	}
	if s.aead == nil {
		return raw, nil
	}
	var env struct {
		Alg   string `json:"alg"`
		Nonce string `json:"nonce"`
		CT    string `json:"ct"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.Alg != "AES-256-GCM" {
		return nil, errors.New("acme: invalid encrypted store envelope")
	}
	nonce, err := base64.RawStdEncoding.DecodeString(env.Nonce)
	if err != nil || len(nonce) != s.aead.NonceSize() {
		return nil, errors.New("acme: invalid store nonce")
	}
	ct, err := base64.RawStdEncoding.DecodeString(env.CT)
	if err != nil {
		return nil, err
	}
	return s.aead.Open(nil, nonce, ct, []byte(logicalKey))
}

func (s *FileCertStore) GetCert(domain string) (CertBundle, error) {
	key := normalizeDomainKey(domain)
	s.fileMu.RLock()
	defer s.fileMu.RUnlock()
	plain, err := s.readSealed("certs", "cert:"+key)
	if err != nil {
		return CertBundle{}, err
	}
	var b CertBundle
	if err := json.Unmarshal(plain, &b); err != nil {
		return CertBundle{}, err
	}
	return b, nil
}

func (s *FileCertStore) PutCert(b CertBundle) error {
	key := normalizeDomainKey(b.Domain)
	if key == "" {
		return errors.New("acme: CertBundle.Domain must not be empty")
	}
	b.Domain = key
	plain, err := json.Marshal(b)
	if err != nil {
		return err
	}
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	if err := s.writeSealed("certs", "cert:"+key, plain); err != nil {
		return err
	}
	return s.recordDomainIndexLocked(key, false)
}

func (s *FileCertStore) DeleteCert(domain string) error {
	key := normalizeDomainKey(domain)
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	_ = os.Remove(filepath.Join(s.dir, "certs", safeStoreFilename("cert:"+key)))
	return s.recordDomainIndexLocked(key, true)
}

func (s *FileCertStore) ListDomains() ([]string, error) {
	s.fileMu.RLock()
	defer s.fileMu.RUnlock()
	plain, err := s.readSealed("certs", "index:domains")
	if errors.Is(err, ErrCertNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []string
	if err := json.Unmarshal(plain, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func (s *FileCertStore) recordDomainIndexLocked(domain string, remove bool) error {
	var list []string
	if plain, err := s.readSealed("certs", "index:domains"); err == nil {
		_ = json.Unmarshal(plain, &list)
	}
	seen := make(map[string]bool, len(list)+1)
	out := make([]string, 0, len(list)+1)
	for _, d := range list {
		if remove && d == domain {
			continue
		}
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	if !remove && !seen[domain] {
		out = append(out, domain)
	}
	plain, err := json.Marshal(out)
	if err != nil {
		return err
	}
	return s.writeSealed("certs", "index:domains", plain)
}

func (s *FileCertStore) GetAccount(directoryURL string) (string, []byte, error) {
	key := "acct:" + strings.TrimSpace(directoryURL)
	s.fileMu.RLock()
	defer s.fileMu.RUnlock()
	plain, err := s.readSealed("accounts", key)
	if err != nil {
		return "", nil, err
	}
	var rec struct {
		KID    string `json:"kid"`
		KeyPEM []byte `json:"key_pem"`
	}
	if err := json.Unmarshal(plain, &rec); err != nil {
		return "", nil, err
	}
	return rec.KID, rec.KeyPEM, nil
}

func (s *FileCertStore) PutAccount(directoryURL, kid string, keyPEM []byte) error {
	key := "acct:" + strings.TrimSpace(directoryURL)
	plain, err := json.Marshal(map[string]any{"kid": kid, "key_pem": keyPEM})
	if err != nil {
		return err
	}
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	return s.writeSealed("accounts", key, plain)
}
