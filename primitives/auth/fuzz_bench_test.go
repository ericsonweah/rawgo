package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func FuzzParsePasswordHash(f *testing.F) {
	f.Add("$argon2id$v=19$m=4096,t=1,p=1$c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNo")
	f.Add("$pbkdf2-sha256$v=1$i=15000$c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNo")
	f.Add("$pbkdf2-sha256$i=120000$c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNo")
	f.Add("$argon2id$v=19$m=999999999,t=999,p=255$bad$bad")
	f.Add("")

	ph := TestPasswordHasher()
	f.Fuzz(func(t *testing.T, encoded string) {
		_, _ = parsePHCHash(encoded)
		// Only run full KDF if parameters are small so fuzzing stays fast.
		if p, err := parsePHCHash(encoded); err == nil && p.memoryKiB <= 4096 && p.iterations <= 2 {
			_, _, _ = ph.Verify("FuzzCandidatePass!123", encoded)
		}
	})
}

func FuzzVerifyAPIKey(f *testing.F) {
	f.Add("rgo_live_0123456789abcdef_secretvalue0123456789abcdef")
	f.Add("rgo_live__")
	f.Add("Bearer xyz")
	f.Add("")

	ctx := context.Background()
	authn, _ := NewAuthenticator(Config{
		Store:  NewMemoryStore(),
		Hasher: TestPasswordHasher(),
	})
	f.Fuzz(func(t *testing.T, raw string) {
		_, _, _ = ParseRawAPIKey(raw)
		_, _, _ = authn.VerifyAPIKey(ctx, raw, "read")
	})
}

func FuzzValidateReturnURL(f *testing.F) {
	f.Add("/dashboard?tab=security")
	f.Add("//evil.example.com/phish")
	f.Add(`/\evil.example.com`)
	f.Add("javascript:alert(1)")
	f.Add("https://app.rawgo.local/ok")

	f.Fuzz(func(t *testing.T, input string) {
		out, err := ValidateReturnURL(input, "app.rawgo.local")
		if err == nil {
			if strings.HasPrefix(out, "//") || strings.Contains(out, `\`) {
				t.Fatalf("ValidateReturnURL accepted unsafe path %q from input %q", out, input)
			}
		}
	})
}

func BenchmarkPasswordHashAndVerify_Argon2id_Default19MiB(b *testing.B) {
	ph := DefaultPasswordHasher()
	pw := "ProductionArgon2idBenchmark!2026"
	encoded, err := ph.Hash(pw)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ok, _, err := ph.Verify(pw, encoded)
		if err != nil || !ok {
			b.Fatal("verify failed")
		}
	}
}

func BenchmarkPasswordHashAndVerify_PBKDF2SHA256(b *testing.B) {
	cfg := DefaultPasswordConfig()
	cfg.Algorithm = AlgorithmPBKDF2SHA256
	cfg.PBKDF2Iterations = 210000
	ph, err := NewPasswordHasher(cfg)
	if err != nil {
		b.Fatal(err)
	}
	pw := "ProductionPBKDF2Benchmark!2026"
	encoded, err := ph.Hash(pw)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ok, _, err := ph.Verify(pw, encoded)
		if err != nil || !ok {
			b.Fatal("verify failed")
		}
	}
}

func BenchmarkAlreadyAuthenticatedRequest(b *testing.B) {
	bridge := NewSignedCookieSessionBridge([]byte("bench-cookie-secret-key-32-bytes!"), time.Hour, false)
	wInit := httptest.NewRecorder()
	_ = bridge.EstablishSession(wInit, nil, &Principal{
		AccountID:     "usr_bench_1",
		TenantID:      "acme",
		Email:         "bench@acme.example",
		Roles:         []string{"admin"},
		Method:        MethodPassword,
		Assurance:     AssuranceAAL2,
		SecurityEpoch: 1,
	})
	cookie := wInit.Result().Cookies()[0]

	handler := AuthenticateMiddleware(MiddlewareOptions{
		SessionBridge: bridge,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := PrincipalFromContext(r.Context()); !ok {
			b.Fatal("missing principal")
		}
	}))

	req := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	req.AddCookie(cookie)
	w := httptest.NewRecorder()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		handler.ServeHTTP(w, req)
	}
}

func BenchmarkVerifyAPIKey_Opaque(b *testing.B) {
	ctx := context.Background()
	authn, _ := NewAuthenticator(Config{
		Store:  NewMemoryStore(),
		Hasher: TestPasswordHasher(),
	})
	reg, _ := authn.Register(ctx, RegisterInput{
		Email:      "api-bench@example.com",
		Password:   "BenchPassword!2026",
		AutoVerify: true,
	})
	issued, _ := authn.IssueAPIKey(ctx, reg.Account.ID, "bench", []string{"metrics:read", "metrics:write"}, time.Hour)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p, _, err := authn.VerifyAPIKey(ctx, issued.RawKey, "metrics:read")
		if err != nil || p == nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkGateAuthorize_RBACAndTenant(b *testing.B) {
	ctx := context.Background()
	gate := NewGate()
	gate.GrantRolePermissions("operator", "clusters.read", "clusters.deploy", "logs.*")
	p := &Principal{
		AccountID: "usr_op_1",
		TenantID:  "acme",
		Roles:     []string{"operator"},
		Method:    MethodPassword,
		Assurance: AssuranceAAL2,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := gate.Authorize(ctx, p, "logs.tail", "acme"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkInvalidAndRevokedCredentials(b *testing.B) {
	ctx := context.Background()
	authn, _ := NewAuthenticator(Config{
		Store:  NewMemoryStore(),
		Hasher: TestPasswordHasher(),
	})
	reg, _ := authn.Register(ctx, RegisterInput{
		Email:      "revoked-bench@example.com",
		Password:   "BenchPassword!2026",
		AutoVerify: true,
	})
	issued, _ := authn.IssueAPIKey(ctx, reg.Account.ID, "revoked", []string{"read"}, time.Hour)
	_ = authn.RevokeAPIKey(ctx, issued.Record.ID)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, err := authn.VerifyAPIKey(ctx, issued.RawKey)
		if err != ErrTokenRevoked {
			b.Fatal("expected ErrTokenRevoked")
		}
	}
}

func BenchmarkConcurrentTokenVerification(b *testing.B) {
	ctx := context.Background()
	authn, _ := NewAuthenticator(Config{
		Store:  NewMemoryStore(),
		Hasher: TestPasswordHasher(),
	})
	reg, _ := authn.Register(ctx, RegisterInput{
		Email:      "parallel-bench@example.com",
		Password:   "BenchPassword!2026",
		AutoVerify: true,
	})
	issued, _ := authn.IssueAPIKey(ctx, reg.Account.ID, "parallel", []string{"events:ingest"}, time.Hour)

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			p, _, err := authn.VerifyAPIKey(ctx, issued.RawKey, "events:ingest")
			if err != nil || p == nil {
				b.Fatal(err)
			}
		}
	})
}
