package hash

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestPasswordManagerAlgorithmsAndUpgrade(t *testing.T) {
	// Fast test parameters for Argon2id so unit tests run quickly while exercising all lanes/passes.
	fastArgonCfg := PasswordConfig{
		Algorithm: PasswordArgon2id,
		Argon2: Argon2Params{
			MemoryKiB: 64,
			TimeCost:  2,
			Threads:   2,
			KeyLength: 32,
		},
		SaltLength: 16,
		KeyLength:  32,
	}

	pmArgon, err := NewPasswordManager(fastArgonCfg)
	if err != nil {
		t.Fatalf("NewPasswordManager(Argon2id) error: %v", err)
	}

	encoded, err := pmArgon.Hash("correct-horse-battery-staple")
	if err != nil {
		t.Fatalf("Hash error: %v", err)
	}
	if !strings.HasPrefix(encoded, "$argon2id$v=19$m=64,t=2,p=2$") {
		t.Fatalf("unexpected PHC prefix: %s", encoded)
	}

	info, err := InspectPasswordHash(encoded)
	if err != nil {
		t.Fatalf("InspectPasswordHash error: %v", err)
	}
	if info.Algorithm != PasswordArgon2id || info.MemoryKiB != 64 || info.Time != 2 || info.Parallelism != 2 || info.SaltBytes != 16 || info.KeyBytes != 32 {
		t.Fatalf("unexpected PasswordInfo: %+v", info)
	}

	ok, err := pmArgon.Verify(encoded, "correct-horse-battery-staple")
	if err != nil || !ok {
		t.Fatalf("Verify valid password failed: ok=%v, err=%v", ok, err)
	}

	ok, err = pmArgon.Verify(encoded, "wrong-password")
	if err != nil || ok {
		t.Fatalf("Verify wrong password should return (false, nil), got (%v, %v)", ok, err)
	}

	rehash, err := pmArgon.NeedsRehash(encoded)
	if err != nil || rehash {
		t.Fatalf("NeedsRehash on current policy should be false, got (%v, %v)", rehash, err)
	}

	// Test PBKDF2-SHA256 & PBKDF2-SHA512
	for _, alg := range []PasswordAlgorithm{PasswordPBKDF2SHA256, PasswordPBKDF2SHA512} {
		pmPBKDF, err := NewPasswordManager(PasswordConfig{
			Algorithm:        alg,
			PBKDF2Iterations: 12_000,
			SaltLength:       16,
			KeyLength:        32,
		})
		if err != nil {
			t.Fatalf("NewPasswordManager(%s) error: %v", alg, err)
		}
		h, err := pmPBKDF.Hash("my-secret-pw")
		if err != nil {
			t.Fatalf("Hash(%s) error: %v", alg, err)
		}
		matched, err := pmPBKDF.Verify(h, "my-secret-pw")
		if err != nil || !matched {
			t.Fatalf("Verify(%s) failed: matched=%v, err=%v", alg, matched, err)
		}

		// Now verify and upgrade from PBKDF2 to Argon2id using pmArgon!
		needs, err := pmArgon.NeedsRehash(h)
		if err != nil || !needs {
			t.Fatalf("expected NeedsRehash=true when migrating from %s to Argon2id", alg)
		}
		matched, upgraded, err := pmArgon.VerifyAndUpgrade(h, "my-secret-pw")
		if err != nil || !matched || !strings.HasPrefix(upgraded, "$argon2id$v=19$") {
			t.Fatalf("VerifyAndUpgrade failed: matched=%v, upgraded=%q, err=%v", matched, upgraded, err)
		}
	}
}

func TestLegacySecurityPrimitivePBKDF2FormatCompatibility(t *testing.T) {
	// Simulate the 5-part format produced by primitives/security.PasswordHasher:
	// "$pbkdf2-sha256$i=<iter>$<raw_url_base64_salt>$<raw_url_base64_dk>"
	salt := []byte("0123456789abcdef")
	dk, err := PBKDF2Key(SHA256, []byte("legacy-user-pass"), salt, 15_000, 32)
	if err != nil {
		t.Fatalf("PBKDF2Key error: %v", err)
	}
	legacyHash := fmt.Sprintf(
		"$pbkdf2-sha256$i=15000$%s$%s",
		base64.RawURLEncoding.EncodeToString(salt),
		base64.RawURLEncoding.EncodeToString(dk),
	)

	info, err := InspectPasswordHash(legacyHash)
	if err != nil {
		t.Fatalf("InspectPasswordHash(legacyHash) error: %v", err)
	}
	if !info.LegacyFormat || info.Algorithm != PasswordPBKDF2SHA256 || info.Iterations != 15000 {
		t.Fatalf("unexpected info for legacy hash: %+v", info)
	}

	pm, err := NewPasswordManager(PasswordConfig{
		Algorithm: PasswordArgon2id,
		Argon2: Argon2Params{
			MemoryKiB: 64,
			TimeCost:  2,
			Threads:   1,
			KeyLength: 32,
		},
	})
	if err != nil {
		t.Fatalf("NewPasswordManager error: %v", err)
	}

	matched, upgraded, err := pm.VerifyAndUpgrade(legacyHash, "legacy-user-pass")
	if err != nil || !matched || !strings.HasPrefix(upgraded, "$argon2id$v=19$") {
		t.Fatalf("VerifyAndUpgrade on legacy security hash failed: matched=%v, upgraded=%q, err=%v", matched, upgraded, err)
	}
}

func TestPasswordPepperAndDummyVerification(t *testing.T) {
	pepper, err := GenerateSecretKey(32)
	if err != nil {
		t.Fatalf("GenerateSecretKey error: %v", err)
	}
	cfgWithPepper := PasswordConfig{
		Algorithm: PasswordArgon2id,
		Argon2: Argon2Params{
			MemoryKiB: 64,
			TimeCost:  1,
			Threads:   1,
			KeyLength: 32,
		},
		Pepper: pepper,
	}
	pmPeppered, err := NewPasswordManager(cfgWithPepper)
	if err != nil {
		t.Fatalf("NewPasswordManager error: %v", err)
	}

	h, err := pmPeppered.Hash("peppered-secret")
	if err != nil {
		t.Fatalf("Hash error: %v", err)
	}
	if ok, err := pmPeppered.Verify(h, "peppered-secret"); err != nil || !ok {
		t.Fatalf("Verify with matching pepper failed: ok=%v, err=%v", ok, err)
	}

	// Verification without the pepper must fail!
	cfgWithoutPepper := cfgWithPepper
	cfgWithoutPepper.Pepper = SecretKey{}
	pmUnpeppered, _ := NewPasswordManager(cfgWithoutPepper)
	if ok, err := pmUnpeppered.Verify(h, "peppered-secret"); err != nil || ok {
		t.Fatalf("Verify without pepper should return (false, nil), got (%v, %v)", ok, err)
	}

	// VerifyOrDummy with empty encodedHash (non-existent user)
	if ok, err := pmPeppered.VerifyOrDummy("", "any-password"); err != nil || ok {
		t.Fatalf("VerifyOrDummy with empty hash should return (false, nil), got (%v, %v)", ok, err)
	}
}

func TestPasswordAdversarialInputAndDoSProtection(t *testing.T) {
	pm, err := NewPasswordManager(PasswordConfig{
		Algorithm: PasswordArgon2id,
		Argon2: Argon2Params{
			MemoryKiB: 64,
			TimeCost:  1,
			Threads:   1,
			KeyLength: 32,
		},
		MaxPasswordBytes: 128,
	})
	if err != nil {
		t.Fatalf("NewPasswordManager error: %v", err)
	}

	// Empty password
	if _, err := pm.Hash(""); !errors.Is(err, ErrEmptyPassword) {
		t.Fatalf("expected ErrEmptyPassword, got %v", err)
	}

	// Overlong password (>128 bytes)
	longPw := strings.Repeat("A", 129)
	if _, err := pm.Hash(longPw); !errors.Is(err, ErrPasswordTooLong) {
		t.Fatalf("expected ErrPasswordTooLong, got %v", err)
	}

	// Malicious PHC string with excessive Argon2 memory (8 GiB)
	saltB64 := base64.RawStdEncoding.EncodeToString([]byte("0123456789abcdef"))
	tagB64 := base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	dosArgon := fmt.Sprintf("$argon2id$v=19$m=8388608,t=3,p=4$%s$%s", saltB64, tagB64)
	if _, err := pm.Verify(dosArgon, "password"); !errors.Is(err, ErrUnsafeWorkFactor) {
		t.Fatalf("expected ErrUnsafeWorkFactor for excessive Argon2 memory, got %v", err)
	}

	// Malicious PHC string with excessive PBKDF2 iterations (99,999,999)
	dosPBKDF2 := fmt.Sprintf("$pbkdf2-sha256$v=1$i=99999999$%s$%s", saltB64, tagB64)
	if _, err := pm.Verify(dosPBKDF2, "password"); !errors.Is(err, ErrUnsafeWorkFactor) {
		t.Fatalf("expected ErrUnsafeWorkFactor for excessive PBKDF2 iterations, got %v", err)
	}
}

func TestSecretKeyRedactionAndZeroing(t *testing.T) {
	rawSecret := "super-sensitive-hmac-signing-key-material"
	sk := NewSecretKeyFromString(rawSecret)

	formatted := fmt.Sprintf("%s | %v | %+v | %#v", sk, sk, sk, sk)
	if strings.Contains(formatted, rawSecret) {
		t.Fatalf("SecretKey leaked in fmt.Sprintf: %s", formatted)
	}
	jb, err := json.Marshal(struct {
		Key SecretKey `json:"key"`
	}{Key: sk})
	if err != nil {
		t.Fatalf("json.Marshal error: %v", err)
	}
	if strings.Contains(string(jb), rawSecret) || !strings.Contains(string(jb), "[REDACTED]") {
		t.Fatalf("SecretKey leaked or missing [REDACTED] in JSON: %s", string(jb))
	}

	exposed := sk.Expose()
	if string(exposed) != rawSecret {
		t.Fatalf("Expose mismatch: %q", string(exposed))
	}
	sk.Zero()
	if !sk.IsZero() || sk.Len() != 0 {
		t.Fatalf("SecretKey should be zero after Zero()")
	}
}

func TestMACRingWebhookSignerAndKeyHierarchy(t *testing.T) {
	k1 := []byte("primary-signing-key-0001-active!")
	k0 := []byte("rotated-fallback-key-0000-older!")

	ring, err := NewMACRing(SHA256, k1, k0)
	if err != nil {
		t.Fatalf("NewMACRing error: %v", err)
	}
	defer ring.Zero()

	payload := []byte(`{"event":"invoice.paid","id":"inv_123"}`)
	oldTag, err := ComputeHMAC(SHA256, k0, payload)
	if err != nil {
		t.Fatalf("ComputeHMAC error: %v", err)
	}
	idx, err := ring.Verify(payload, oldTag)
	if err != nil || idx != 1 {
		t.Fatalf("expected fallback key index 1 to verify oldTag, got idx=%d, err=%v", idx, err)
	}

	newTag, err := ring.Sign(payload)
	if err != nil {
		t.Fatalf("ring.Sign error: %v", err)
	}
	idx, err = ring.Verify(payload, newTag)
	if err != nil || idx != 0 {
		t.Fatalf("expected primary key index 0 to verify newTag, got idx=%d, err=%v", idx, err)
	}

	// WebhookSigner test
	signer, err := NewWebhookSigner(SHA256, 5*time.Minute, k1, k0)
	if err != nil {
		t.Fatalf("NewWebhookSigner error: %v", err)
	}
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	header, err := signer.Sign(payload, now)
	if err != nil {
		t.Fatalf("signer.Sign error: %v", err)
	}
	if err := signer.Verify(payload, header, now.Add(2*time.Minute)); err != nil {
		t.Fatalf("signer.Verify within tolerance failed: %v", err)
	}
	if err := signer.Verify(payload, header, now.Add(10*time.Minute)); !errors.Is(err, ErrWebhookExpired) {
		t.Fatalf("expected ErrWebhookExpired outside tolerance, got %v", err)
	}
	if err := signer.Verify([]byte(`{"tampered":true}`), header, now); !errors.Is(err, ErrWebhookSignatureInvalid) {
		t.Fatalf("expected ErrWebhookSignatureInvalid for tampered payload, got %v", err)
	}

	// KeyHierarchy & domain-separated subkey derivation
	kh, err := NewKeyHierarchy(SHA256, "rawgo-app", k1, []byte("deployment-salt"))
	if err != nil {
		t.Fatalf("NewKeyHierarchy error: %v", err)
	}
	defer kh.Zero()

	subA, err := kh.Derive("cookie-mac", 32)
	if err != nil {
		t.Fatalf("kh.Derive(cookie-mac) error: %v", err)
	}
	subB, err := kh.Derive("csrf-token", 32)
	if err != nil {
		t.Fatalf("kh.Derive(csrf-token) error: %v", err)
	}
	if subA.Equal(subB) {
		t.Fatal("distinct subkey purposes produced identical keys")
	}

	// Domain-separated cSHAKE256 MAC
	cTag, err := ComputeCSHAKEMAC(k1, payload, "payment-webhook-v1", 32)
	if err != nil {
		t.Fatalf("ComputeCSHAKEMAC error: %v", err)
	}
	if err := VerifyCSHAKEMAC(k1, payload, "payment-webhook-v1", cTag); err != nil {
		t.Fatalf("VerifyCSHAKEMAC error: %v", err)
	}
	if err := VerifyCSHAKEMAC(k1, payload, "wrong-domain", cTag); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch for wrong cSHAKE domain, got %v", err)
	}
}
