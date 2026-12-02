package vault_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/vault"
)

func FuzzTransitCiphertextAndEnvelopeDecode(f *testing.F) {
	v := vault.New()
	if _, err := v.Initialize(2, 3); err != nil {
		f.Fatalf("Initialize: %v", err)
	}
	if _, err := v.CreateKey("fuzz-kek"); err != nil {
		f.Fatalf("CreateKey: %v", err)
	}
	te := vault.NewTransitEngine()
	if _, err := te.CreateTransitKey("fuzz-transit", true); err != nil {
		f.Fatalf("CreateTransitKey: %v", err)
	}
	validCT, err := te.EncryptConvergent("fuzz-transit", []byte("seed-secret"), []byte("ctx-1"))
	if err != nil {
		f.Fatalf("EncryptConvergent: %v", err)
	}
	validEnv, err := v.EncryptEnvelope("fuzz-kek", []byte("env-secret"), []byte("aad-1"))
	if err != nil {
		f.Fatalf("EncryptEnvelope: %v", err)
	}
	issuedTok, err := v.IssueScopedToken("tenant-fuzz", "bot", []string{"kv:read"}, time.Hour)
	if err != nil {
		f.Fatalf("IssueScopedToken: %v", err)
	}

	f.Add(validCT, validEnv.WrappedDEK, validEnv.CiphertextHex, issuedTok.RawToken, []byte("ctx-1"))
	f.Add("vault:v1:AAAA", "deadbeef", "cafebabe", "rxtok_bad_tok", []byte(""))
	f.Add("vault:v0::extra", "zz", "", "rxtok__", []byte("other"))
	f.Add("vault:v1:mldsa65+ed25519:AA:BB", "", "", "", []byte("sig"))

	f.Fuzz(func(t *testing.T, ct, wrappedDEK, ctHex, rawToken string, ctxBytes []byte) {
		_, _ = te.DecryptTransit("fuzz-transit", ct, ctxBytes)
		_, _ = te.RewrapCiphertext("fuzz-transit", ct, ctxBytes)
		_, _ = vault.ParseDualPQSignature(ct)
		_, _ = v.DecryptEnvelope(vault.EnvelopeCiphertext{
			KeyName:       "fuzz-kek",
			KeyVersion:    1,
			WrappedDEK:    wrappedDEK,
			CiphertextHex: ctHex,
		}, ctxBytes)
		_, _ = v.AuthenticateScopedToken(rawToken, "tenant-fuzz", "kv:read")

		// Round-trip check on short fuzzed plaintexts
		if len(ctxBytes) <= 64 {
			enc, err := te.EncryptConvergent("fuzz-transit", ctxBytes, []byte("fuzz-rt"))
			if err != nil {
				t.Fatalf("EncryptConvergent failed: %v", err)
			}
			dec, err := te.DecryptTransit("fuzz-transit", enc, []byte("fuzz-rt"))
			if err != nil || !bytes.Equal(dec, ctxBytes) {
				t.Fatalf("roundtrip mismatch: err=%v got=%x want=%x", err, dec, ctxBytes)
			}
		}
	})
}

func BenchmarkInMemoryVaultPutGetSecret(b *testing.B) {
	v := vault.New()
	if _, err := v.Initialize(2, 3); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 64; i++ {
		_ = v.PutSecret("kv/seed/"+string(rune('a'+(i%26))), map[string]string{"v": "seed-value-0123456789"})
	}
	secret := map[string]string{"api_key": "live_sk_test_0123456789abcdef"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := v.PutSecret("kv/hot/service", secret); err != nil {
			b.Fatal(err)
		}
		if _, err := v.GetSecret("kv/hot/service"); err != nil {
			b.Fatal(err)
		}
	}
}

func TestVaultCLISelfTestJSON(t *testing.T) {
	var out, errBuf strings.Builder
	code := vault.RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("RunCLI exit=%d stderr=%s stdout=%s", code, errBuf.String(), out.String())
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("expected ok:true in JSON output, got %s", out.String())
	}
}
