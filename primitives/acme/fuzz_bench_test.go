package acme

import (
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func FuzzHTTP01TokenAndTLSALPNVerifier(f *testing.F) {
	f.Add("validToken_123-ABC", "app.rawgo.test", "validToken_123-ABC.thumbprint")
	f.Add("../etc/passwd", "evil.example", "bad")
	f.Add("", "", "")

	reg := NewChallengeRegistry()
	reg.PresentHTTP01("known_tok_01", "known_tok_01.thumb")
	h := reg.HTTP01Handler(nil)

	f.Fuzz(func(t *testing.T, tok, dom, keyAuth string) {
		req := &http.Request{
			Method: http.MethodGet,
			URL:    &url.URL{Path: "/.well-known/acme-challenge/" + tok},
			Header: make(http.Header),
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if tok == "known_tok_01" && rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for known token, got %d", rec.Code)
		}

		cert, err := BuildTLSALPN01Certificate(dom, keyAuth)
		if err == nil && cert != nil && cert.Leaf != nil {
			if vErr := VerifyTLSALPN01Certificate(cert.Leaf, dom, keyAuth); vErr != nil {
				t.Fatalf("roundtrip BuildTLSALPN01Certificate -> VerifyTLSALPN01Certificate failed for %q: %v", dom, vErr)
			}
			// Mutated keyAuth must fail verification.
			if vErr := VerifyTLSALPN01Certificate(cert.Leaf, dom, keyAuth+"x"); vErr == nil {
				t.Fatalf("expected mutated keyAuth to fail verification")
			}
		}
		_ = VerifyTLSALPN01Certificate(&x509.Certificate{}, dom, keyAuth)
	})
}

func BenchmarkSignFlattenedJWSES256(b *testing.B) {
	key, err := GenerateP256Key()
	if err != nil {
		b.Fatal(err)
	}
	payload := []byte(`{"identifiers":[{"type":"dns","value":"edge.rawgo.local"}]}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := signFlattenedJWS(key, "https://ca.local/acct/1", "nonce-1234567890", "https://ca.local/new-order", payload); err != nil {
			b.Fatal(err)
		}
	}
}
