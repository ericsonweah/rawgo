package acme

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
)

// DistributedChallengeSolver propagates active HTTP-01 and TLS-ALPN-01 validation
// material to remote or clustered edge listeners before the ACME CA is notified
// to begin validation probes.
type DistributedChallengeSolver interface {
	PresentHTTP01(ctx context.Context, domain, token, keyAuth string) error
	CleanUpHTTP01(ctx context.Context, domain, token string) error
	PresentTLSALPN01(ctx context.Context, domain, keyAuth string, certPEM, keyPEM []byte) error
	CleanUpTLSALPN01(ctx context.Context, domain string) error
}

// SetDistributedSolver attaches an optional cluster/edge challenge propagator to r.
func (r *ChallengeRegistry) SetDistributedSolver(solver DistributedChallengeSolver) {
	r.mu.Lock()
	r.distributed = solver
	r.mu.Unlock()
}

// LookupHTTP01 returns the active keyAuthorization for token if registered.
func (r *ChallengeRegistry) LookupHTTP01(token string) (string, bool) {
	r.mu.RLock()
	val, ok := r.httpToks[strings.TrimSpace(token)]
	r.mu.RUnlock()
	return val, ok
}

// SetTLSALPN01CertPEM validates and registers a pre-built RFC 8737 TLS-ALPN-01
// validation certificate PEM pair for domain on an edge responder.
func (r *ChallengeRegistry) SetTLSALPN01CertPEM(domain, expectedKeyAuth string, certPEM, keyPEM []byte) error {
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return fmt.Errorf("acme: invalid TLS-ALPN-01 PEM keypair: %w", err)
	}
	if len(pair.Certificate) == 0 {
		return errors.New("acme: empty TLS-ALPN-01 certificate chain")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return fmt.Errorf("acme: parse TLS-ALPN-01 leaf: %w", err)
	}
	if strings.TrimSpace(expectedKeyAuth) != "" {
		if err := VerifyTLSALPN01Cert(leaf, domain, expectedKeyAuth); err != nil {
			return err
		}
	}
	pair.Leaf = leaf
	r.mu.Lock()
	r.alpnCert[normalizeDomainKey(domain)] = &pair
	r.mu.Unlock()
	return nil
}

// EncodeTLSALPN01CertPEM constructs an RFC 8737 TLS-ALPN-01 certificate and returns
// its parsed tls.Certificate alongside PEM-encoded certificate and private key bytes.
func EncodeTLSALPN01CertPEM(domain, keyAuth string) (*tls.Certificate, []byte, []byte, error) {
	cert, err := BuildTLSALPN01Certificate(domain, keyAuth)
	if err != nil {
		return nil, nil, nil, err
	}
	var certBuf bytes.Buffer
	for _, der := range cert.Certificate {
		if err := pem.Encode(&certBuf, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
			return nil, nil, nil, err
		}
	}
	var keyBytes []byte
	if ecKey, ok := cert.PrivateKey.(*ecdsa.PrivateKey); ok {
		keyBytes, err = EncodeECPrivateKeyPEM(ecKey)
		if err != nil {
			return nil, nil, nil, err
		}
	} else {
		pkcs8, mErr := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
		if mErr != nil {
			return nil, nil, nil, mErr
		}
		keyBytes = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})
	}
	return cert, certBuf.Bytes(), keyBytes, nil
}

func (r *ChallengeRegistry) presentHTTP01WithSolver(ctx context.Context, domain, token, keyAuth string) error {
	r.PresentHTTP01(token, keyAuth)
	r.mu.RLock()
	solver := r.distributed
	r.mu.RUnlock()
	if solver != nil {
		if err := solver.PresentHTTP01(ctx, domain, strings.TrimSpace(token), keyAuth); err != nil {
			r.CleanUpHTTP01(token)
			return err
		}
	}
	return nil
}

func (r *ChallengeRegistry) cleanUpHTTP01WithSolver(ctx context.Context, domain, token string) {
	r.CleanUpHTTP01(token)
	r.mu.RLock()
	solver := r.distributed
	r.mu.RUnlock()
	if solver != nil {
		_ = solver.CleanUpHTTP01(ctx, domain, strings.TrimSpace(token))
	}
}

func (r *ChallengeRegistry) presentTLSALPN01WithSolver(ctx context.Context, domain, keyAuth string) error {
	cert, certPEM, keyPEM, err := EncodeTLSALPN01CertPEM(domain, keyAuth)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.alpnCert[normalizeDomainKey(domain)] = cert
	solver := r.distributed
	r.mu.Unlock()
	if solver != nil {
		if err := solver.PresentTLSALPN01(ctx, domain, keyAuth, certPEM, keyPEM); err != nil {
			r.CleanUpTLSALPN01(domain)
			return err
		}
	}
	return nil
}

func (r *ChallengeRegistry) cleanUpTLSALPN01WithSolver(ctx context.Context, domain string) {
	r.CleanUpTLSALPN01(domain)
	r.mu.RLock()
	solver := r.distributed
	r.mu.RUnlock()
	if solver != nil {
		_ = solver.CleanUpTLSALPN01(ctx, domain)
	}
}
