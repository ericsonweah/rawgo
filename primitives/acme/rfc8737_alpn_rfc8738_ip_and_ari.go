package acme

import (
	"context"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// IdentifierTypeDNS is the RFC 8555 DNS identifier type ("dns").
	IdentifierTypeDNS = "dns"
	// IdentifierTypeIP is the RFC 8738 IP-address identifier type ("ip").
	IdentifierTypeIP = "ip"
)

var (
	// ErrNonCriticalACMEExtension indicates an RFC 8737 id-pe-acmeIdentifier extension lacked Critical=true.
	ErrNonCriticalACMEExtension = errors.New("acme: id-pe-acmeIdentifier extension MUST be critical per RFC 8737 §3")
	// ErrInvalidIPIdentifier indicates a malformed or non-canonical RFC 8738 IP identifier.
	ErrInvalidIPIdentifier = errors.New("acme: invalid or non-canonical RFC 8738 IP identifier")
	// ErrInvalidARICertID indicates a malformed RFC 9773 ACME Renewal Information certificate identifier.
	ErrInvalidARICertID = errors.New("acme: invalid RFC 9773 ARI certificate identifier")
	// ErrEABVerificationFailed indicates an invalid RFC 8555 §7.3.4 External Account Binding JWS.
	ErrEABVerificationFailed = errors.New("acme: externalAccountBinding JWS verification failed")
)

// DirectoryMeta represents optional RFC 8555 Section 9.7.6 directory metadata.
type DirectoryMeta struct {
	TermsOfService          string   `json:"termsOfService,omitempty"`
	Website                 string   `json:"website,omitempty"`
	CAAIdentities           []string `json:"caaIdentities,omitempty"`
	ExternalAccountRequired bool     `json:"externalAccountRequired,omitempty"`
}

// =============================================================================
// 1. RFC 8737 tls-alpn-01 Validation & Self-Signed "acme-tls/1" Responder
// =============================================================================

// BuildTLSALPN01Cert constructs a self-signed X.509 v3 certificate for a DNS or RFC 8738 IP
// identifier carrying the critical RFC 8737 id-pe-acmeIdentifier (1.3.6.1.5.5.7.1.31) extension
// whose value is the ASN.1 DER OCTET STRING of SHA-256(keyAuth).
//
// For IP identifiers, Subject.CommonName is left empty and only canonical IPv4/IPv6 iPAddress
// SubjectAltName entries are emitted per RFC 8738 §3 & §6.
func BuildTLSALPN01Cert(identifier, keyAuth string) (*tls.Certificate, error) {
	cleanID := normalizeDomainKey(identifier)
	if cleanID == "" || strings.HasPrefix(cleanID, "*.") {
		return nil, fmt.Errorf("acme: invalid tls-alpn-01 identifier %q", identifier)
	}
	if strings.TrimSpace(keyAuth) == "" {
		return nil, errors.New("acme: keyAuthorization must not be empty")
	}

	var ipSAN net.IP
	isIP := false
	if _, parsedIP, ipErr := CanonicalizeIPIdentifier(cleanID); ipErr == nil {
		ipSAN = parsedIP
		isIP = true
	} else if net.ParseIP(cleanID) != nil {
		return nil, fmt.Errorf("%w: %q", ErrInvalidIPIdentifier, identifier)
	} else if !isValidACMEDomainOrIP(cleanID) {
		return nil, fmt.Errorf("acme: invalid domain or IP %q", identifier)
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
	if serial.Sign() <= 0 {
		serial = big.NewInt(1)
	}

	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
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
	if isIP {
		tmpl.IPAddresses = []net.IP{ipSAN}
	} else {
		tmpl.Subject = pkix.Name{CommonName: cleanID}
		tmpl.DNSNames = []string{cleanID}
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

// VerifyTLSALPN01Cert strictly validates a peer leaf X.509 certificate presented during an
// RFC 8737 "acme-tls/1" handshake against identifier (DNS or IPv4/IPv6) and expectedKeyAuth.
// Non-critical id-pe-acmeIdentifier extensions are unconditionally rejected per RFC 8737 §3.
func VerifyTLSALPN01Cert(leaf *x509.Certificate, identifier, expectedKeyAuth string) error {
	if leaf == nil {
		return errors.New("acme: nil peer leaf certificate")
	}
	if leaf.IsCA {
		return errors.New("acme: TLS-ALPN-01 validation certificate must not be a CA")
	}
	cleanID := normalizeDomainKey(identifier)
	if cleanID == "" || strings.HasPrefix(cleanID, "*.") {
		return fmt.Errorf("acme: invalid tls-alpn-01 identifier %q", identifier)
	}

	if _, expectedIP, ipErr := CanonicalizeIPIdentifier(cleanID); ipErr == nil {
		if leaf.Subject.CommonName != "" {
			return errors.New("acme: RFC 8738 TLS-ALPN-01 IP certificate must not populate Subject CommonName")
		}
		if len(leaf.IPAddresses) != 1 || !leaf.IPAddresses[0].Equal(expectedIP) ||
			len(leaf.DNSNames) != 0 || len(leaf.URIs) != 0 || len(leaf.EmailAddresses) != 0 {
			return fmt.Errorf("acme: TLS-ALPN-01 cert SAN IP mismatch for %s", cleanID)
		}
	} else if net.ParseIP(cleanID) != nil {
		return fmt.Errorf("%w: %q", ErrInvalidIPIdentifier, identifier)
	} else {
		if len(leaf.DNSNames) != 1 || normalizeDomainKey(leaf.DNSNames[0]) != cleanID ||
			len(leaf.IPAddresses) != 0 || len(leaf.URIs) != 0 || len(leaf.EmailAddresses) != 0 {
			return fmt.Errorf("acme: TLS-ALPN-01 cert must have exact single DNS SAN %q, got %v", cleanID, leaf.DNSNames)
		}
	}

	expectedDigest := sha256.Sum256([]byte(expectedKeyAuth))
	acmeExtCount := 0
	for _, ext := range leaf.Extensions {
		if ext.Id.Equal(OIDACMEIdentifier) {
			acmeExtCount++
			if !ext.Critical {
				return ErrNonCriticalACMEExtension
			}
			// Strict DER check: tag 0x04 (OCTET STRING), length 0x20 (32 bytes), followed by 32 digest octets.
			if len(ext.Value) != 2+sha256.Size || ext.Value[0] != 0x04 || ext.Value[1] != sha256.Size {
				return errors.New("acme: id-pe-acmeIdentifier must be strict 32-byte DER OCTET STRING")
			}
			var got []byte
			rest, err := asn1.Unmarshal(ext.Value, &got)
			if err != nil || len(rest) != 0 || len(got) != sha256.Size {
				return errors.New("acme: invalid ASN.1 OCTET STRING in id-pe-acmeIdentifier")
			}
			if subtle.ConstantTimeCompare(got, expectedDigest[:]) != 1 {
				return errors.New("acme: TLS-ALPN-01 keyAuthorization SHA-256 digest mismatch")
			}
		}
	}
	if acmeExtCount == 0 {
		return errors.New("acme: missing id-pe-acmeIdentifier extension")
	}
	if acmeExtCount > 1 {
		return errors.New("acme: duplicate id-pe-acmeIdentifier extensions")
	}
	return nil
}

// NewTLSALPN01ResponderConfig builds a *tls.Config that responds to RFC 8737 / RFC 8738 "acme-tls/1"
// validation handshakes from registry while delegating application TLS handshakes to fallback.
func NewTLSALPN01ResponderConfig(registry *ChallengeRegistry, fallback *tls.Config) *tls.Config {
	var out *tls.Config
	if fallback != nil {
		out = fallback.Clone()
	} else {
		out = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if out.MinVersion < tls.VersionTLS12 {
		out.MinVersion = tls.VersionTLS12
	}
	if !slices.Contains(out.NextProtos, ALPNProtocol) {
		out.NextProtos = append(out.NextProtos, ALPNProtocol)
	}
	origGetCert := out.GetCertificate
	out.GetCertificate = func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		if hello == nil {
			return nil, errors.New("acme: nil ClientHelloInfo")
		}
		target := resolveClientHelloTarget(hello)
		if registry != nil && slices.Contains(hello.SupportedProtos, ALPNProtocol) && target != "" {
			if cert, ok := registry.LookupTLSALPN01(target); ok {
				return cert, nil
			}
			if len(hello.SupportedProtos) == 1 && hello.SupportedProtos[0] == ALPNProtocol {
				return nil, ErrChallengeNotFound
			}
		}
		if origGetCert != nil {
			return origGetCert(hello)
		}
		if len(out.Certificates) > 0 {
			return &out.Certificates[0], nil
		}
		return nil, ErrChallengeNotFound
	}
	return out
}

func resolveClientHelloTarget(hello *tls.ClientHelloInfo) string {
	if hello == nil {
		return ""
	}
	sni := normalizeDomainKey(hello.ServerName)
	if sni != "" {
		if ip, ok := ParseRFC8738TLSALPNSNI(sni); ok {
			if canon, _, err := CanonicalizeIPIdentifier(ip.String()); err == nil {
				return canon
			}
		}
		return sni
	}
	if hello.Conn != nil && hello.Conn.LocalAddr() != nil {
		host, _, err := net.SplitHostPort(hello.Conn.LocalAddr().String())
		if err == nil {
			if canon, _, ipErr := CanonicalizeIPIdentifier(host); ipErr == nil {
				return canon
			}
		}
	}
	return ""
}

// =============================================================================
// 2. RFC 8738 IP-Address Identifier Validation & X.509 SAN Issuance
// =============================================================================

// CanonicalizeIPIdentifier parses raw as an IPv4 or IPv6 address (rejecting zones, ports,
// brackets, and IPv4-mapped IPv6 forms) and returns its RFC 8738 canonical text form alongside
// a canonical 4-byte (IPv4) or 16-byte (IPv6) net.IP slice.
func CanonicalizeIPIdentifier(raw string) (string, net.IP, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "%[]/") {
		return "", nil, fmt.Errorf("%w: %q", ErrInvalidIPIdentifier, raw)
	}
	addr, err := netip.ParseAddr(trimmed)
	if err != nil || !addr.IsValid() || addr.Zone() != "" || addr.Is4In6() {
		return "", nil, fmt.Errorf("%w: %q", ErrInvalidIPIdentifier, raw)
	}
	rawSlice := addr.AsSlice() // 4 bytes for IPv4, 16 bytes for IPv6
	ipCopy := make([]byte, len(rawSlice))
	copy(ipCopy, rawSlice)
	return addr.String(), net.IP(ipCopy), nil
}

// FormatRFC8738TLSALPNSNI converts an IPv4 or IPv6 address into its RFC 8738 §6 reverse-mapping
// ARPA domain name ("in-addr.arpa" or "ip6.arpa") for TLS-ALPN-01 SNI negotiation.
func FormatRFC8738TLSALPNSNI(ip net.IP) (string, error) {
	if ip == nil {
		return "", ErrInvalidIPIdentifier
	}
	if ip4 := ip.To4(); ip4 != nil && len(ip) != net.IPv6len || (ip.To4() != nil && isStandardV4(ip)) {
		v4 := ip.To4()
		return fmt.Sprintf("%d.%d.%d.%d.in-addr.arpa", v4[3], v4[2], v4[1], v4[0]), nil
	}
	v6 := ip.To16()
	if v6 == nil {
		return "", ErrInvalidIPIdentifier
	}
	const hexDigits = "0123456789abcdef"
	var b strings.Builder
	b.Grow(72)
	for i := len(v6) - 1; i >= 0; i-- {
		b.WriteByte(hexDigits[v6[i]&0x0f])
		b.WriteByte('.')
		b.WriteByte(hexDigits[v6[i]>>4])
		b.WriteByte('.')
	}
	b.WriteString("ip6.arpa")
	return b.String(), nil
}

func isStandardV4(ip net.IP) bool {
	if len(ip) == net.IPv4len {
		return true
	}
	// Go's net.ParseIP("192.0.2.1") returns 16-byte ::ffff:c000:0201 slice; treat pure v4 as IPv4.
	return ip.To4() != nil
}

// ParseRFC8738TLSALPNSNI parses an RFC 8738 §6 reverse-mapping SNI host ("*.in-addr.arpa" or "*.ip6.arpa")
// back into its canonical net.IP.
func ParseRFC8738TLSALPNSNI(sni string) (net.IP, bool) {
	clean := normalizeDomainKey(sni)
	if strings.HasSuffix(clean, ".in-addr.arpa") {
		prefix := strings.TrimSuffix(clean, ".in-addr.arpa")
		parts := strings.Split(prefix, ".")
		if len(parts) != 4 {
			return nil, false
		}
		var octets [4]byte
		for i := 0; i < 4; i++ {
			v, err := strconv.Atoi(parts[3-i])
			if err != nil || v < 0 || v > 255 || strconv.Itoa(v) != parts[3-i] {
				return nil, false
			}
			octets[i] = byte(v)
		}
		return net.IPv4(octets[0], octets[1], octets[2], octets[3]).To4(), true
	}
	if strings.HasSuffix(clean, ".ip6.arpa") {
		prefix := strings.TrimSuffix(clean, ".ip6.arpa")
		parts := strings.Split(prefix, ".")
		if len(parts) != 32 {
			return nil, false
		}
		var out [16]byte
		for byteIdx := 0; byteIdx < 16; byteIdx++ {
			lowNib, ok1 := parseHexNibble(parts[31-(2*byteIdx+1)])
			highNib, ok2 := parseHexNibble(parts[31-(2*byteIdx)])
			if !ok1 || !ok2 {
				return nil, false
			}
			out[byteIdx] = (highNib << 4) | lowNib
		}
		ip := make(net.IP, 16)
		copy(ip, out[:])
		return ip, true
	}
	return nil, false
}

func parseHexNibble(s string) (byte, bool) {
	if len(s) != 1 {
		return 0, false
	}
	c := s[0]
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	default:
		return 0, false
	}
}

// BuildRFC8738CSR constructs a PKCS#10 CSR for mixed or pure DNS and RFC 8738 IP identifiers.
// Per RFC 8738 §3, IP addresses are placed exclusively in iPAddress SubjectAltName extensions
// and NEVER in Subject.CommonName.
func BuildRFC8738CSR(key *ecdsa.PrivateKey, identifiers []Identifier) ([]byte, error) {
	if key == nil {
		return nil, errors.New("acme: nil private key for CSR")
	}
	if len(identifiers) == 0 {
		return nil, errors.New("acme: at least one identifier is required for CSR")
	}
	tmpl := &x509.CertificateRequest{}
	firstDNS := ""
	for _, id := range identifiers {
		switch id.Type {
		case IdentifierTypeIP:
			_, ipBytes, err := CanonicalizeIPIdentifier(id.Value)
			if err != nil {
				return nil, err
			}
			tmpl.IPAddresses = append(tmpl.IPAddresses, ipBytes)
		case IdentifierTypeDNS, "":
			d := normalizeDomainKey(id.Value)
			if !isValidACMEDomainOrIP(d) || net.ParseIP(d) != nil {
				return nil, fmt.Errorf("acme: invalid DNS identifier %q", id.Value)
			}
			if firstDNS == "" {
				firstDNS = d
			}
			tmpl.DNSNames = append(tmpl.DNSNames, d)
		default:
			return nil, fmt.Errorf("acme: unsupported CSR identifier type %q", id.Type)
		}
	}
	if firstDNS != "" {
		tmpl.Subject = pkix.Name{CommonName: firstDNS}
	}
	return x509.CreateCertificateRequest(rand.Reader, tmpl, key)
}

func validateCSRMatchesOrderIdentifiers(csr *x509.CertificateRequest, idents []Identifier) error {
	if csr == nil {
		return errors.New("nil CSR")
	}
	var wantDNS []string
	var wantIPs []string
	for _, id := range idents {
		if id.Type == IdentifierTypeIP {
			canon, _, err := CanonicalizeIPIdentifier(id.Value)
			if err != nil {
				return err
			}
			wantIPs = append(wantIPs, canon)
		} else {
			wantDNS = append(wantDNS, normalizeDomainKey(id.Value))
		}
	}
	// RFC 8738 §3: CommonName MUST NOT contain an IP address; if order has no DNS names, CN must be empty.
	if cn := strings.TrimSpace(csr.Subject.CommonName); cn != "" {
		if net.ParseIP(cn) != nil {
			return errors.New("RFC 8738 forbids IP address in CSR Subject CommonName")
		}
		if len(wantDNS) == 0 {
			return errors.New("CSR for IP-only order must not set Subject CommonName")
		}
	}
	if len(csr.DNSNames) != len(wantDNS) || len(csr.IPAddresses) != len(wantIPs) {
		return errors.New("CSR SAN count does not match order identifiers")
	}
	for _, wd := range wantDNS {
		found := false
		for _, gd := range csr.DNSNames {
			if normalizeDomainKey(gd) == wd {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("CSR missing authorized DNS SAN %q", wd)
		}
	}
	for _, wip := range wantIPs {
		_, parsedWant, _ := CanonicalizeIPIdentifier(wip)
		found := false
		for _, gip := range csr.IPAddresses {
			if gip.Equal(parsedWant) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("CSR missing authorized IP SAN %q", wip)
		}
	}
	return nil
}

// IssueRFC8738LeafCertificate signs an X.509 v3 end-entity certificate from csrDER under issuerCert/issuerKey,
// enforcing RFC 8738 canonical IPv4/IPv6 SAN encoding without CommonName fallback and populating AuthorityKeyId.
func IssueRFC8738LeafCertificate(csrDER []byte, issuerCert *x509.Certificate, issuerKey *ecdsa.PrivateKey, ttl time.Duration) (*x509.Certificate, []byte, error) {
	if issuerCert == nil || issuerKey == nil {
		return nil, nil, errors.New("acme: issuerCert and issuerKey are required")
	}
	csr, err := x509.ParseCertificateRequest(csrDER)
	if err != nil {
		return nil, nil, err
	}
	if err := csr.CheckSignature(); err != nil {
		return nil, nil, err
	}
	if cn := strings.TrimSpace(csr.Subject.CommonName); cn != "" && net.ParseIP(cn) != nil {
		return nil, nil, errors.New("acme: RFC 8738 forbids IP address in Subject CommonName")
	}
	if len(csr.DNSNames) == 0 && len(csr.IPAddresses) == 0 {
		return nil, nil, errors.New("acme: CSR must contain at least one DNS or IP SAN")
	}
	if ttl <= 0 {
		ttl = 90 * 24 * time.Hour
	}

	canonIPs := make([]net.IP, 0, len(csr.IPAddresses))
	for _, ip := range csr.IPAddresses {
		_, cip, ipErr := CanonicalizeIPIdentifier(ip.String())
		if ipErr != nil {
			return nil, nil, ipErr
		}
		canonIPs = append(canonIPs, cip)
	}

	var subj pkix.Name
	if len(csr.DNSNames) > 0 && csr.Subject.CommonName != "" {
		subj = pkix.Name{CommonName: normalizeDomainKey(csr.Subject.CommonName)}
	}

	serialMax := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialMax)
	if err != nil {
		return nil, nil, err
	}
	if serial.Sign() <= 0 {
		serial = big.NewInt(1)
	}

	pubDER, err := x509.MarshalPKIXPublicKey(csr.PublicKey)
	if err != nil {
		return nil, nil, err
	}
	skid := sha256.Sum256(pubDER)
	akid := issuerCert.SubjectKeyId
	if len(akid) == 0 {
		issuerPubDER, _ := x509.MarshalPKIXPublicKey(issuerCert.PublicKey)
		sum := sha256.Sum256(issuerPubDER)
		akid = sum[:20]
	}

	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               subj,
		DNSNames:              slices.Clone(csr.DNSNames),
		IPAddresses:           canonIPs,
		SubjectKeyId:          skid[:20],
		AuthorityKeyId:        akid,
		NotBefore:             now.Add(-2 * time.Minute),
		NotAfter:              now.Add(ttl),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, issuerCert, csr.PublicKey, issuerKey)
	if err != nil {
		return nil, nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, err
	}
	return leaf, der, nil
}

// ValidateRFC8738IPCertificate verifies that cert conforms to RFC 8738: no IP or fallback value
// in Subject.CommonName, and exact canonical IPv4/IPv6 iPAddress SAN coverage for expectedIPs.
func ValidateRFC8738IPCertificate(cert *x509.Certificate, expectedIPs ...string) error {
	if cert == nil {
		return errors.New("acme: nil certificate")
	}
	if len(cert.DNSNames) == 0 && cert.Subject.CommonName != "" {
		return fmt.Errorf("acme: RFC 8738 IP-only certificate must have empty CommonName, got %q", cert.Subject.CommonName)
	}
	if cert.Subject.CommonName != "" && net.ParseIP(cert.Subject.CommonName) != nil {
		return fmt.Errorf("acme: RFC 8738 forbids IP in CommonName (%q)", cert.Subject.CommonName)
	}
	if len(expectedIPs) > 0 && len(cert.IPAddresses) != len(expectedIPs) {
		return fmt.Errorf("acme: expected %d IP SANs, got %d", len(expectedIPs), len(cert.IPAddresses))
	}
	for _, raw := range expectedIPs {
		_, wantIP, err := CanonicalizeIPIdentifier(raw)
		if err != nil {
			return err
		}
		found := false
		for _, got := range cert.IPAddresses {
			if got.Equal(wantIP) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("acme: certificate missing expected IP SAN %s", wantIP.String())
		}
	}
	return nil
}

// =============================================================================
// 3. RFC 9773 ACME Renewal Information (ARI) & Order "replaces"
// =============================================================================

// ComputeARICertID computes the RFC 9773 §4.1 unique certificate identifier:
//
//	base64url(AuthorityKeyIdentifier.keyIdentifier) + "." + base64url(DER_INTEGER_Body(SerialNumber))
//
// Both base64url components omit '=' padding. The serial component encodes the exact
// minimal signed two's-complement DER INTEGER value bytes (including leading 0x00 when MSB is set).
func ComputeARICertID(cert *x509.Certificate) (string, error) {
	if cert == nil {
		return "", errors.New("acme: nil certificate for ARI certID")
	}
	if len(cert.AuthorityKeyId) == 0 {
		return "", fmt.Errorf("%w: certificate missing AuthorityKeyIdentifier extension", ErrInvalidARICertID)
	}
	if cert.SerialNumber == nil || cert.SerialNumber.Sign() <= 0 {
		return "", fmt.Errorf("%w: certificate serial number must be positive", ErrInvalidARICertID)
	}
	derInt, err := asn1.Marshal(cert.SerialNumber)
	if err != nil || len(derInt) < 3 || derInt[0] != 0x02 {
		return "", fmt.Errorf("%w: failed encoding serial DER INTEGER", ErrInvalidARICertID)
	}
	serialBody, err := extractDERIntegerBody(derInt)
	if err != nil {
		return "", err
	}
	akiB64 := base64.RawURLEncoding.EncodeToString(cert.AuthorityKeyId)
	serB64 := base64.RawURLEncoding.EncodeToString(serialBody)
	return akiB64 + "." + serB64, nil
}

func extractDERIntegerBody(derInt []byte) ([]byte, error) {
	if len(derInt) < 3 || derInt[0] != 0x02 {
		return nil, ErrInvalidARICertID
	}
	b1 := derInt[1]
	if b1 < 0x80 {
		length := int(b1)
		if 2+length != len(derInt) || length == 0 {
			return nil, ErrInvalidARICertID
		}
		return derInt[2:], nil
	}
	numLenBytes := int(b1 & 0x7f)
	if numLenBytes == 0 || numLenBytes > 4 || 2+numLenBytes >= len(derInt) {
		return nil, ErrInvalidARICertID
	}
	length := 0
	for i := 0; i < numLenBytes; i++ {
		length = (length << 8) | int(derInt[2+i])
	}
	offset := 2 + numLenBytes
	if offset+length != len(derInt) || length == 0 {
		return nil, ErrInvalidARICertID
	}
	return derInt[offset:], nil
}

// ParseARICertID validates and decodes an RFC 9773 "<base64url(AKI)>.<base64url(Serial)>" identifier.
func ParseARICertID(certID string) ([]byte, *big.Int, error) {
	if strings.Contains(certID, "=") || strings.Count(certID, ".") != 1 {
		return nil, nil, fmt.Errorf("%w: %q", ErrInvalidARICertID, certID)
	}
	akiPart, serPart, ok := strings.Cut(certID, ".")
	if !ok || akiPart == "" || serPart == "" {
		return nil, nil, fmt.Errorf("%w: %q", ErrInvalidARICertID, certID)
	}
	aki, err := base64.RawURLEncoding.DecodeString(akiPart)
	if err != nil || len(aki) == 0 {
		return nil, nil, fmt.Errorf("%w: invalid AKI base64url", ErrInvalidARICertID)
	}
	serBody, err := base64.RawURLEncoding.DecodeString(serPart)
	if err != nil || len(serBody) == 0 {
		return nil, nil, fmt.Errorf("%w: invalid serial base64url", ErrInvalidARICertID)
	}
	// Enforce minimal positive DER INTEGER two's-complement encoding per RFC 9773 §4.1:
	// - Negative numbers (MSB set without leading 0x00) are invalid.
	// - Redundant leading 0x00 (when next byte does not have MSB 0x80 set) is invalid.
	if serBody[0]&0x80 != 0 {
		return nil, nil, fmt.Errorf("%w: negative DER serial integer", ErrInvalidARICertID)
	}
	if len(serBody) > 1 && serBody[0] == 0x00 && (serBody[1]&0x80) == 0 {
		return nil, nil, fmt.Errorf("%w: non-minimal leading zero in DER serial", ErrInvalidARICertID)
	}
	serial := new(big.Int).SetBytes(serBody)
	if serial.Sign() <= 0 {
		return nil, nil, fmt.Errorf("%w: zero serial integer", ErrInvalidARICertID)
	}
	return aki, serial, nil
}

// RenewalInfoSuggestedWindow holds the RFC 9773 §4.2 [Start, End] UTC renewal window.
type RenewalInfoSuggestedWindow struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// RenewalInfoWindow represents an RFC 9773 ACME Renewal Information response payload and Retry-After hint.
type RenewalInfoWindow struct {
	SuggestedWindow RenewalInfoSuggestedWindow `json:"suggestedWindow"`
	ExplanationURL  string                     `json:"explanationURL,omitempty"`
	RetryAfter      time.Duration              `json:"-"`
}

// SelectUniformRenewalTime picks a uniform random instant inside [SuggestedWindow.Start, SuggestedWindow.End]
// per the client algorithm in RFC 9773 §4.2.
func (w RenewalInfoWindow) SelectUniformRenewalTime() time.Time {
	start := w.SuggestedWindow.Start.UTC()
	end := w.SuggestedWindow.End.UTC()
	if !end.After(start) {
		return start
	}
	span := end.Sub(start)
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	offset := time.Duration(binary.LittleEndian.Uint64(rnd[:]) % uint64(span))
	return start.Add(offset)
}

// ShouldRenewAt reports whether a uniform random sample from SuggestedWindow falls at or before now
// (per RFC 9773 §4.2 step 4: if selectedTime <= now, renew immediately).
func (w RenewalInfoWindow) ShouldRenewAt(now time.Time) bool {
	if now.After(w.SuggestedWindow.End) || now.Equal(w.SuggestedWindow.End) {
		return true
	}
	if now.Before(w.SuggestedWindow.Start) {
		return false
	}
	return !w.SelectUniformRenewalTime().After(now)
}

// ARIWindowProvider computes or looks up the RenewalInfoWindow for a validated RFC 9773 certID.
// Return ErrCertNotFound when certID is unknown.
type ARIWindowProvider func(ctx context.Context, certID string, aki []byte, serial *big.Int) (RenewalInfoWindow, error)

// ServeARIHandler returns an http.Handler serving RFC 9773 GET/HEAD "{prefix}/{certID}" responses
// with Retry-After headers and RFC 7807 problem+json diagnostics on malformed or unknown certIDs.
func ServeARIHandler(prefix string, provider ARIWindowProvider) http.Handler {
	cleanPrefix := "/" + strings.Trim(strings.TrimSpace(prefix), "/")
	if cleanPrefix == "/" {
		cleanPrefix = "/acme/renewal-info"
	}
	slashPrefix := cleanPrefix + "/"

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeARIProblem(w, http.StatusMethodNotAllowed, "urn:ietf:params:acme:error:malformed", "GET or HEAD required for ARI")
			return
		}
		if !strings.HasPrefix(r.URL.Path, slashPrefix) {
			writeARIProblem(w, http.StatusNotFound, "urn:ietf:params:acme:error:malformed", "ARI path not found")
			return
		}
		certID := strings.TrimPrefix(r.URL.Path, slashPrefix)
		if certID == "" || strings.Contains(certID, "/") {
			writeARIProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:malformed", "missing or invalid ARI certID segment")
			return
		}
		aki, serial, err := ParseARICertID(certID)
		if err != nil {
			writeARIProblem(w, http.StatusBadRequest, "urn:ietf:params:acme:error:malformed", err.Error())
			return
		}
		if provider == nil {
			writeARIProblem(w, http.StatusNotFound, "urn:ietf:params:acme:error:malformed", "ARI provider not configured")
			return
		}
		win, err := provider(r.Context(), certID, aki, serial)
		if err != nil {
			if errors.Is(err, ErrCertNotFound) {
				writeARIProblem(w, http.StatusNotFound, "urn:ietf:params:acme:error:malformed", "certificate not found")
				return
			}
			writeARIProblem(w, http.StatusInternalServerError, "urn:ietf:params:acme:error:serverInternal", err.Error())
			return
		}
		retrySec := int(win.RetryAfter.Seconds())
		if retrySec <= 0 {
			retrySec = 21600 // 6 hours default Retry-After
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(struct {
				SuggestedWindow RenewalInfoSuggestedWindow `json:"suggestedWindow"`
				ExplanationURL  string                     `json:"explanationURL,omitempty"`
			}{
				SuggestedWindow: RenewalInfoSuggestedWindow{
					Start: win.SuggestedWindow.Start.UTC(),
					End:   win.SuggestedWindow.End.UTC(),
				},
				ExplanationURL: win.ExplanationURL,
			})
		}
	})
}

func writeARIProblem(w http.ResponseWriter, status int, probType, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(ProblemDetails{
		Type:   probType,
		Detail: detail,
		Status: status,
	})
}

// GetRenewalInfo queries the ACME server's RFC 9773 renewalInfo endpoint for cert.
func (c *Client) GetRenewalInfo(ctx context.Context, cert *x509.Certificate) (RenewalInfoWindow, error) {
	certID, err := ComputeARICertID(cert)
	if err != nil {
		return RenewalInfoWindow{}, err
	}
	dir, err := c.DiscoverDirectory(ctx)
	if err != nil {
		return RenewalInfoWindow{}, err
	}
	if strings.TrimSpace(dir.RenewalInfo) == "" {
		return RenewalInfoWindow{}, errors.New("acme: directory does not advertise renewalInfo")
	}
	ariURL := strings.TrimRight(dir.RenewalInfo, "/") + "/" + certID
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ariURL, nil)
	if err != nil {
		return RenewalInfoWindow{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpCli.Do(req)
	if err != nil {
		return RenewalInfoWindow{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxACMEResponseBytes))
	if err != nil {
		return RenewalInfoWindow{}, err
	}
	if resp.StatusCode != http.StatusOK {
		var prob ProblemDetails
		if json.Unmarshal(body, &prob) == nil && prob.Type != "" {
			if prob.Status == 0 {
				prob.Status = resp.StatusCode
			}
			return RenewalInfoWindow{}, &prob
		}
		return RenewalInfoWindow{}, fmt.Errorf("acme: ARI GET %s failed (%d): %s", ariURL, resp.StatusCode, string(body))
	}
	var win RenewalInfoWindow
	if err := json.Unmarshal(body, &win); err != nil {
		return RenewalInfoWindow{}, err
	}
	if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
		if secs, sErr := strconv.Atoi(ra); sErr == nil && secs > 0 {
			win.RetryAfter = time.Duration(secs) * time.Second
		} else if t, tErr := http.ParseTime(ra); tErr == nil {
			if d := time.Until(t); d > 0 {
				win.RetryAfter = d
			}
		}
	}
	return win, nil
}

// OrderOptions configures RFC 8555 / RFC 8738 / RFC 9773 order creation.
type OrderOptions struct {
	Identifiers    []Identifier
	ReplacesCertID string
}

// ObtainOptions configures end-to-end certificate issuance including RFC 8738 IPs and RFC 9773 ARI replacement.
type ObtainOptions struct {
	DomainsOrIPs       []string
	ReplacesCert       *x509.Certificate
	ReplacesCertID     string
	PreferredChallenge string
	Registry           *ChallengeRegistry
	DNSProvider        DNS01Provider
}

// CreateOrderWithOptions submits an RFC 8555 / RFC 9773 newOrder request (including optional "replaces").
func (c *Client) CreateOrderWithOptions(ctx context.Context, opts OrderOptions) (Order, string, []Authorization, error) {
	if len(opts.Identifiers) == 0 {
		return Order{}, "", nil, errors.New("acme: at least one identifier is required")
	}
	if _, err := c.RegisterAccount(ctx); err != nil {
		return Order{}, "", nil, err
	}
	dir, err := c.DiscoverDirectory(ctx)
	if err != nil {
		return Order{}, "", nil, err
	}
	payload := map[string]any{
		"identifiers": opts.Identifiers,
	}
	if opts.ReplacesCertID != "" {
		if _, _, err := ParseARICertID(opts.ReplacesCertID); err != nil {
			return Order{}, "", nil, err
		}
		payload["replaces"] = opts.ReplacesCertID
	}
	orderRaw, hdr, _, err := c.postJWS(ctx, dir.NewOrder, false, payload)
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

// ObtainCertificateWithOptions executes the full order -> challenge -> CSR -> finalize -> download flow
// supporting DNS identifiers, RFC 8738 IPv4/IPv6 identifiers, and RFC 9773 ARI "replaces" lineage.
func (c *Client) ObtainCertificateWithOptions(ctx context.Context, opts ObtainOptions) (CertBundle, error) {
	if len(opts.DomainsOrIPs) == 0 {
		return CertBundle{}, errors.New("acme: at least one domain or IP is required")
	}
	replacesID := strings.TrimSpace(opts.ReplacesCertID)
	if replacesID == "" && opts.ReplacesCert != nil {
		cid, err := ComputeARICertID(opts.ReplacesCert)
		if err != nil {
			return CertBundle{}, err
		}
		replacesID = cid
	}

	idents := make([]Identifier, len(opts.DomainsOrIPs))
	normTargets := make([]string, len(opts.DomainsOrIPs))
	for i, raw := range opts.DomainsOrIPs {
		nd := normalizeDomainKey(raw)
		if canonIP, _, ipErr := CanonicalizeIPIdentifier(nd); ipErr == nil {
			idents[i] = Identifier{Type: IdentifierTypeIP, Value: canonIP}
			normTargets[i] = canonIP
		} else if net.ParseIP(nd) != nil {
			return CertBundle{}, fmt.Errorf("%w: %q", ErrInvalidIPIdentifier, raw)
		} else {
			idents[i] = Identifier{Type: IdentifierTypeDNS, Value: nd}
			normTargets[i] = nd
		}
	}

	ord, orderURL, authzs, err := c.CreateOrderWithOptions(ctx, OrderOptions{
		Identifiers:    idents,
		ReplacesCertID: replacesID,
	})
	if err != nil {
		return CertBundle{}, err
	}

	var cleanups []func()
	defer func() {
		for _, fn := range cleanups {
			fn()
		}
	}()

	for i, authz := range authzs {
		if authz.Status == "valid" {
			continue
		}
		chal, err := selectChallenge(authz.Challenges, opts.PreferredChallenge, opts.Registry != nil, opts.DNSProvider != nil)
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
			if opts.Registry == nil {
				return CertBundle{}, errors.New("acme: ChallengeRegistry required for http-01")
			}
			tok := chal.Token
			opts.Registry.PresentHTTP01(tok, keyAuth)
			cleanups = append(cleanups, func() { opts.Registry.CleanUpHTTP01(tok) })
		case ChallengeTLSALPN01:
			if opts.Registry == nil {
				return CertBundle{}, errors.New("acme: ChallengeRegistry required for tls-alpn-01")
			}
			if err := opts.Registry.PresentTLSALPN01(dom, keyAuth); err != nil {
				return CertBundle{}, err
			}
			cleanups = append(cleanups, func() { opts.Registry.CleanUpTLSALPN01(dom) })
		case ChallengeDNS01:
			if authz.Identifier.Type == IdentifierTypeIP {
				return CertBundle{}, errors.New("acme: RFC 8738 forbids dns-01 for IP identifiers")
			}
			if opts.DNSProvider == nil {
				return CertBundle{}, errors.New("acme: DNS01Provider required for dns-01")
			}
			fqdn := "_acme-challenge." + strings.TrimPrefix(dom, "*.")
			txt := DNS01TXTValue(keyAuth)
			if err := opts.DNSProvider.Present(ctx, fqdn, txt); err != nil {
				return CertBundle{}, err
			}
			cleanups = append(cleanups, func() { _ = opts.DNSProvider.CleanUp(context.Background(), fqdn, txt) })
		}

		if _, _, _, err := c.postJWS(ctx, chal.URL, false, map[string]any{}); err != nil {
			return CertBundle{}, err
		}
		if err := c.pollAuthorization(ctx, ord.Authorizations[i]); err != nil {
			return CertBundle{}, err
		}
	}

	certKey, err := GenerateP256Key()
	if err != nil {
		return CertBundle{}, err
	}
	csrDER, err := BuildRFC8738CSR(certKey, idents)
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
		Domain:   normTargets[0],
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

// =============================================================================
// 4. RFC 8555 §7.3.4 External Account Binding (EAB — HMAC-SHA256 JWS)
// =============================================================================

// ExternalAccountBinding holds credentials for RFC 8555 Section 7.3.4 External Account Binding.
type ExternalAccountBinding struct {
	KID     string
	HMACKey []byte
}

type eabProtectedHeader struct {
	Alg   string `json:"alg"`
	KID   string `json:"kid"`
	URL   string `json:"url"`
	Nonce string `json:"nonce,omitempty"`
}

// BuildExternalAccountBindingJWS constructs the inner flattened HS256 JWS binding an ACME
// ECDSA P-256 account public key to an external CA account key identifier per RFC 8555 §7.3.4.
func BuildExternalAccountBindingJWS(eab ExternalAccountBinding, accountPub *ecdsa.PublicKey, newAccountURL string) (json.RawMessage, error) {
	if strings.TrimSpace(eab.KID) == "" {
		return nil, errors.New("acme: EAB KID must not be empty")
	}
	if len(eab.HMACKey) == 0 {
		return nil, errors.New("acme: EAB HMACKey must not be empty")
	}
	if strings.TrimSpace(newAccountURL) == "" {
		return nil, errors.New("acme: EAB newAccountURL must not be empty")
	}
	jwk, err := publicJWK(accountPub)
	if err != nil {
		return nil, err
	}
	payloadJSON, err := json.Marshal(jwk)
	if err != nil {
		return nil, err
	}
	hdrJSON, err := json.Marshal(eabProtectedHeader{
		Alg: "HS256",
		KID: eab.KID,
		URL: newAccountURL,
	})
	if err != nil {
		return nil, err
	}
	protB64 := base64.RawURLEncoding.EncodeToString(hdrJSON)
	payB64 := base64.RawURLEncoding.EncodeToString(payloadJSON)

	mac := hmac.New(sha256.New, eab.HMACKey)
	_, _ = mac.Write([]byte(protB64 + "." + payB64))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))

	raw, err := json.Marshal(flattenedJWS{
		Protected: protB64,
		Payload:   payB64,
		Signature: sigB64,
	})
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// VerifyExternalAccountBindingJWS verifies an RFC 8555 §7.3.4 External Account Binding flattened JWS
// in constant time: checking alg="HS256", absence of replay nonce in inner header, exact URL match,
// HMAC-SHA256 MAC validity under lookupHMACKey(kid), and equality between the inner JWK and expectedAccountPub.
func VerifyExternalAccountBindingJWS(
	rawEAB json.RawMessage,
	expectedAccountPub *ecdsa.PublicKey,
	expectedURL string,
	lookupHMACKey func(kid string) ([]byte, bool),
) (string, error) {
	if len(rawEAB) == 0 || expectedAccountPub == nil || lookupHMACKey == nil {
		return "", ErrEABVerificationFailed
	}
	var env flattenedJWS
	if err := json.Unmarshal(rawEAB, &env); err != nil {
		return "", fmt.Errorf("%w: malformed JWS JSON", ErrEABVerificationFailed)
	}
	protBytes, err := base64.RawURLEncoding.DecodeString(env.Protected)
	if err != nil {
		return "", fmt.Errorf("%w: invalid protected header base64url", ErrEABVerificationFailed)
	}
	var hdr eabProtectedHeader
	if err := json.Unmarshal(protBytes, &hdr); err != nil {
		return "", fmt.Errorf("%w: invalid protected header JSON", ErrEABVerificationFailed)
	}
	if hdr.Alg != "HS256" {
		return "", fmt.Errorf("%w: unsupported EAB alg %q (want HS256)", ErrEABVerificationFailed, hdr.Alg)
	}
	if hdr.Nonce != "" {
		return "", fmt.Errorf("%w: RFC 8555 §7.3.4 forbids nonce in EAB protected header", ErrEABVerificationFailed)
	}
	if strings.TrimSpace(hdr.KID) == "" {
		return "", fmt.Errorf("%w: missing EAB kid", ErrEABVerificationFailed)
	}
	if hdr.URL != expectedURL {
		return "", fmt.Errorf("%w: EAB url mismatch (got %q, want %q)", ErrEABVerificationFailed, hdr.URL, expectedURL)
	}

	secret, ok := lookupHMACKey(hdr.KID)
	if !ok || len(secret) == 0 {
		return "", fmt.Errorf("%w: unknown EAB kid %q", ErrEABVerificationFailed, hdr.KID)
	}
	gotSig, err := base64.RawURLEncoding.DecodeString(env.Signature)
	if err != nil || len(gotSig) != sha256.Size {
		return "", fmt.Errorf("%w: invalid EAB HMAC-SHA256 signature encoding", ErrEABVerificationFailed)
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(env.Protected + "." + env.Payload))
	expectedMAC := mac.Sum(nil)
	if !hmac.Equal(gotSig, expectedMAC) {
		return "", fmt.Errorf("%w: HMAC-SHA256 mismatch", ErrEABVerificationFailed)
	}

	payBytes, err := base64.RawURLEncoding.DecodeString(env.Payload)
	if err != nil {
		return "", fmt.Errorf("%w: invalid EAB payload base64url", ErrEABVerificationFailed)
	}
	var innerJWK ecJWK
	if err := json.Unmarshal(payBytes, &innerJWK); err != nil {
		return "", fmt.Errorf("%w: invalid inner JWK JSON", ErrEABVerificationFailed)
	}
	innerPub, err := parseJWKPublicKey(innerJWK)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrEABVerificationFailed, err)
	}
	if !innerPub.Equal(expectedAccountPub) {
		return "", fmt.Errorf("%w: inner EAB JWK does not match outer ACME account public key", ErrEABVerificationFailed)
	}
	return hdr.KID, nil
}
