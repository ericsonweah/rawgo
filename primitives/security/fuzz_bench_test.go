package security_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/security"
)

func FuzzValidateRedirectTarget(f *testing.F) {
	seeds := []string{
		"/dashboard",
		"/orders?id=10",
		"//evil.com/phish",
		"/\\evil.com",
		"https://trusted.rawgo.local/welcome",
		"https://evil.com/phish",
		"javascript:alert(1)",
		"/path\r\nInjected: 1",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, input string) {
		safe, err := security.ValidateRedirectTarget(input, "trusted.rawgo.local")
		if err == nil {
			if strings.ContainsAny(safe, "\r\n\\") {
				t.Fatalf("safe redirect %q still contains forbidden control/backslash chars", safe)
			}
			if strings.HasPrefix(safe, "//") {
				t.Fatalf("safe redirect %q is scheme-relative open redirect", safe)
			}
		}
	})
}

func FuzzValidateSafeRelativePath(f *testing.F) {
	seeds := []string{
		"tenant-a/2026/report.pdf",
		"../etc/passwd",
		"a/../../b",
		"/etc/shadow",
		"C:\\Windows\\System32",
		"dir\\file.txt",
		"uploads/%2e%2e/secret",
		"file\x00.png",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, input string) {
		clean, err := security.ValidateSafeRelativePath(input)
		if err == nil {
			if strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "..") || strings.Contains(clean, "\\") || strings.Contains(clean, "\x00") {
				t.Fatalf("ValidateSafeRelativePath accepted unsafe path %q -> %q", input, clean)
			}
		}
	})
}

func FuzzWebhookSignatureParse(f *testing.F) {
	seeds := []string{
		"t=1710000000,v1=deadbeef",
		"id=evt_1,t=1710000000,v1=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"malformed,=,t=abc,v1=zzz",
		"",
	}
	for _, s := range seeds {
		f.Add(s, []byte(`{"ok":true}`))
	}
	verifier, err := security.NewWebhookVerifier(security.WebhookVerifierOptions{
		Secrets:   [][]byte{[]byte("fuzz-webhook-secret-key-01234567")},
		Tolerance: 5 * time.Minute,
	})
	if err != nil {
		f.Fatalf("NewWebhookVerifier: %v", err)
	}
	f.Fuzz(func(t *testing.T, headerVal string, payload []byte) {
		_ = verifier.VerifyHeaderAndPayload(headerVal, payload)
	})
}

func FuzzCSRFMaskUnmask(f *testing.F) {
	f.Add("nonce123.signature456")
	f.Add("m1.invalid.mask")
	f.Fuzz(func(t *testing.T, raw string) {
		_ = security.UnmaskCSRFToken(raw)
		if len(raw) > 0 && len(raw) <= 256 && !strings.HasPrefix(raw, "m1.") {
			masked, err := security.MaskCSRFToken(raw)
			if err != nil {
				t.Fatalf("MaskCSRFToken: %v", err)
			}
			recovered := security.UnmaskCSRFToken(masked)
			if recovered != raw {
				t.Fatalf("roundtrip mismatch: got %q, want %q", recovered, raw)
			}
		}
	})
}

func BenchmarkRateLimiter_LegacyHighCardinality(b *testing.B) {
	rl := security.NewRateLimiter(100, time.Minute, 1024)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			i++
			rl.Allow(fmt.Sprintf("198.51.100.%d", i&8191))
		}
	})
}

func BenchmarkTokenBucketLimiter_ShardedHighCardinality(b *testing.B) {
	tbl := security.NewTokenBucketLimiter(security.TokenBucketOptions{
		RatePerSecond: 100,
		Burst:         100,
		MaxEntries:    1024,
	})
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			i++
			tbl.Allow(fmt.Sprintf("198.51.100.%d", i&8191))
		}
	})
}

func BenchmarkCSRFProtector_MaskedVerification(b *testing.B) {
	csrf, _ := security.NewCSRFProtector(security.CSRFOptions{
		Secret: []byte("benchmark-csrf-secret-key-32byte"),
	})
	var cookie *http.Cookie
	var masked string
	initH := csrf.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		masked = security.MaskedCSRFTokenFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	initH.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	cookie = rec.Result().Cookies()[0]

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !csrf.VerifyTokens(cookie.Value, masked) {
			b.Fatal("expected VerifyTokens to succeed")
		}
	}
}

func BenchmarkCORSPolicy_SimpleRequest(b *testing.B) {
	cors, _ := security.NewCORSPolicy(security.CORSOptions{
		AllowedOrigins:   []string{"https://*.rawgo.local", "https://app.example.com"},
		AllowCredentials: true,
	})
	h := cors.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/items", nil)
	req.Header.Set("Origin", "https://tenant1.rawgo.local")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
	}
}

func BenchmarkWebhookVerifier_HMACSHA256(b *testing.B) {
	sec := []byte("benchmark-webhook-secret-32bytes")
	signer, _ := security.NewWebhookSigner(sec)
	now := time.Now().UTC()
	payload := []byte(`{"id":"evt_bench","type":"payment_intent.succeeded","amount":12500}`)
	hdr := signer.SignPayload(now, payload)
	verifier, _ := security.NewWebhookVerifier(security.WebhookVerifierOptions{
		Secrets:   [][]byte{sec},
		Tolerance: 5 * time.Minute,
		Now:       func() time.Time { return now },
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := verifier.VerifyHeaderAndPayload(hdr, payload); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAESCipher_SealOpen(b *testing.B) {
	cipher, _ := security.NewAESCipher([]byte("benchmark-aes-256-gcm-secret-key"))
	plain := []byte("confidential-session-and-tenant-payload-bytes-0123456789")
	aad := []byte("tenant:acme")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ct, err := cipher.Seal(plain, aad)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := cipher.Open(ct, aad); err != nil {
			b.Fatal(err)
		}
	}
}
