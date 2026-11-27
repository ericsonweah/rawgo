package crypto

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

// TestRFC8439OfficialVectors verifies ChaCha20, Poly1305, and ChaCha20-Poly1305 AEAD
// against the official test vectors in RFC 8439 Sections 2.4.2, 2.5.2, and 2.8.2.
func TestRFC8439OfficialVectors(t *testing.T) {
	// 1. RFC 8439 Section 2.4.2: ChaCha20 Encryption Vector
	keyHex := "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	nonceHex := "000000000000004a00000000"
	key, _ := hex.DecodeString(keyHex)
	nonce, _ := hex.DecodeString(nonceHex)
	plaintext := []byte("Ladies and Gentlemen of the class of '99: If I could offer you only one tip for the future, sunscreen would be it.")
	wantCipherHex := "6e2e359a2568f98041ba0728dd0d6981e97e7aec1d4360c20a27afccfd9fae0bf91b65c5524733ab8f593dabcd62b3571639d624e65152ab8f530c359f0861d807ca0dbf500d6a6156a38e088a22b65e52bc514d16ccf806818ce91ab77937365af90bbf74a35be6b40b8eedf2785e42874d"

	gotCipher := make([]byte, len(plaintext))
	ChaCha20XORKeyStream(gotCipher, plaintext, key, nonce, 1)
	if hex.EncodeToString(gotCipher) != wantCipherHex {
		t.Fatalf("RFC 8439 Section 2.4.2 ChaCha20 mismatch:\ngot:  %x\nwant: %s", gotCipher, wantCipherHex)
	}

	// 2. RFC 8439 Section 2.5.2: Poly1305 One-Time MAC Vector
	polyKeyHex := "85d6be7857556d337f4452fe42d506a80103808afb0db2fd4abff6af4149f51b"
	polyKeySlice, _ := hex.DecodeString(polyKeyHex)
	var polyKey [32]byte
	copy(polyKey[:], polyKeySlice)
	polyMsg := []byte("Cryptographic Forum Research Group")
	wantTagHex := "a8061dc1305136c6c22b8baf0c0127a9"
	gotTag := Poly1305Sum(polyMsg, &polyKey)
	if hex.EncodeToString(gotTag[:]) != wantTagHex {
		t.Fatalf("RFC 8439 Section 2.5.2 Poly1305 mismatch:\ngot:  %x\nwant: %s", gotTag[:], wantTagHex)
	}

	// 3. RFC 8439 Section 2.8.2: ChaCha20-Poly1305 AEAD Vector
	aeadKey, _ := hex.DecodeString("808182838485868788898a8b8c8d8e8f909192939495969798999a9b9c9d9e9f")
	aeadNonce, _ := hex.DecodeString("070000004041424344454647")
	aad, _ := hex.DecodeString("50515253c0c1c2c3c4c5c6c7")
	wantAEADTagHex := "1ae10b594f09e26a7e902ecbd0600691"

	aead, err := NewChaCha20Poly1305(aeadKey)
	if err != nil {
		t.Fatalf("NewChaCha20Poly1305 failed: %v", err)
	}
	sealed := aead.Seal(nil, aeadNonce, plaintext, aad)
	gotAEADTag := sealed[len(sealed)-TagSize:]
	if hex.EncodeToString(gotAEADTag) != wantAEADTagHex {
		t.Fatalf("RFC 8439 Section 2.8.2 ChaCha20-Poly1305 tag mismatch:\ngot:  %x\nwant: %s", gotAEADTag, wantAEADTagHex)
	}

	opened, err := aead.Open(nil, aeadNonce, sealed, aad)
	if err != nil || !bytes.Equal(opened, plaintext) {
		t.Fatalf("ChaCha20-Poly1305 Open failed: err=%v", err)
	}

	// Tamper check
	sealed[0] ^= 0xff
	if _, err := aead.Open(nil, aeadNonce, sealed, aad); err == nil {
		t.Fatalf("expected ChaCha20-Poly1305 Open to reject tampered ciphertext")
	}
}

func TestKeyRingAES256GCMChaCha20Poly1305RotationAndBlindIndexing(t *testing.T) {
	kr, err := NewKeyRing("k1-2025", []byte("master-key-version-1-32-bytes!!!"), AlgAES256GCM)
	if err != nil {
		t.Fatalf("NewKeyRing failed: %v", err)
	}

	// 1. Encrypt under k1 with AES-256-GCM and ChaCha20-Poly1305
	encAES, err := kr.EncryptStringWithAlgorithm(AlgAES256GCM, "alice@example.com", "customers.email")
	if err != nil {
		t.Fatalf("EncryptStringWithAlgorithm(AES) failed: %v", err)
	}
	if !strings.HasPrefix(encAES, "enc:v1:k1-2025:aes-256-gcm:") {
		t.Fatalf("unexpected AES envelope header: %q", encAES)
	}

	encChaCha, err := kr.EncryptStringWithAlgorithm(AlgChaCha20Poly1305, "999-01-4242", "customers.ssn")
	if err != nil {
		t.Fatalf("EncryptStringWithAlgorithm(ChaCha20) failed: %v", err)
	}
	if !strings.HasPrefix(encChaCha, "enc:v1:k1-2025:chacha20-poly1305:") {
		t.Fatalf("unexpected ChaCha20 envelope header: %q", encChaCha)
	}

	bidxK1 := kr.ComputeBlindIndex("customers.email_bidx", "  ALICE@Example.COM ")
	if !strings.HasPrefix(bidxK1, "bidx:v1:k1-2025:") {
		t.Fatalf("unexpected blind index prefix: %q", bidxK1)
	}
	// Domain separation: same value on a different column index must produce a different blind index!
	bidxOtherCol := kr.ComputeBlindIndex("customers.backup_email_bidx", "alice@example.com")
	if bidxK1 == bidxOtherCol {
		t.Fatalf("expected domain-separated blind indexes for different columns to differ")
	}

	// 2. Rotate to k2-2026 using ChaCha20-Poly1305 as the new primary algorithm
	if err := kr.RotateKey("k2-2026", []byte("master-key-version-2-rotated!!!!"), AlgChaCha20Poly1305); err != nil {
		t.Fatalf("RotateKey failed: %v", err)
	}
	if kr.PrimaryKeyID() != "k2-2026" || kr.PrimaryAlgorithm() != AlgChaCha20Poly1305 {
		t.Fatalf("unexpected primary key after rotation: id=%s alg=%s", kr.PrimaryKeyID(), kr.PrimaryAlgorithm())
	}

	// 3. Old k1 envelopes must still decrypt cleanly AND report NeedsRotation == true
	decEmail, usedKey, err := kr.DecryptString(encAES, "customers.email")
	if err != nil || decEmail != "alice@example.com" || usedKey != "k1-2025" {
		t.Fatalf("DecryptString(encAES) after rotation failed: plain=%q key=%q err=%v", decEmail, usedKey, err)
	}
	if !kr.NeedsRotation(encAES) {
		t.Fatalf("expected encAES to report NeedsRotation=true after key rotation")
	}

	// 4. Historical k1 blind index must still verify and appear in ComputeBlindIndexCandidates
	candidates := kr.ComputeBlindIndexCandidates("customers.email_bidx", "alice@example.com")
	if len(candidates) != 2 {
		t.Fatalf("expected 2 blind index candidates (k2-2026 and k1-2025), got %v", candidates)
	}
	if !kr.VerifyBlindIndex(bidxK1, "customers.email_bidx", "Alice@Example.com") {
		t.Fatalf("expected VerifyBlindIndex to succeed for historical k1 blind index token")
	}

	// 5. Re-encrypt (RotateEnvelope) upgrades k1 AES-256-GCM envelope to k2 ChaCha20-Poly1305
	rotatedEnv, rotated, err := kr.RotateEnvelope(encAES, []byte("customers.email"))
	if err != nil || !rotated {
		t.Fatalf("RotateEnvelope failed: rotated=%v err=%v", rotated, err)
	}
	if !strings.HasPrefix(rotatedEnv, "enc:v1:k2-2026:chacha20-poly1305:") {
		t.Fatalf("expected rotated envelope to use k2-2026 and chacha20-poly1305, got %q", rotatedEnv)
	}
	if kr.NeedsRotation(rotatedEnv) {
		t.Fatalf("expected rotatedEnv to report NeedsRotation=false")
	}
}

func TestTenantKeyRingCryptographicIsolationAndPerTenantRotation(t *testing.T) {
	kr, err := NewKeyRing("k1-2025", []byte("root-master-key-version-1-32b!!!"), AlgAES256GCM)
	if err != nil {
		t.Fatalf("NewKeyRing failed: %v", err)
	}

	acmeRing := kr.MustTenantKeyRing("tenant-acme")
	globexRing := kr.MustTenantKeyRing("tenant-globex")
	if acmeRing.TenantID() != "tenant-acme" || globexRing.TenantID() != "tenant-globex" {
		t.Fatalf("unexpected TenantID: acme=%q globex=%q", acmeRing.TenantID(), globexRing.TenantID())
	}

	// 1. Encrypt for tenant-acme and verify tenant-globex or root ring cannot decrypt
	envAcme, err := kr.EncryptForTenant("tenant-acme", []byte("acme-secret-api-key"), []byte("tenants.api_key"))
	if err != nil {
		t.Fatalf("EncryptForTenant(tenant-acme) failed: %v", err)
	}
	decAcme, keyID, _, err := kr.DecryptForTenant("tenant-acme", envAcme, []byte("tenants.api_key"))
	if err != nil || string(decAcme) != "acme-secret-api-key" || keyID != "k1-2025" {
		t.Fatalf("DecryptForTenant(tenant-acme) failed: plain=%q keyID=%q err=%v", string(decAcme), keyID, err)
	}
	if _, _, _, err := kr.DecryptForTenant("tenant-globex", envAcme, []byte("tenants.api_key")); err == nil {
		t.Fatalf("SECURITY VIOLATION: expected DecryptForTenant(tenant-globex) to fail on tenant-acme ciphertext")
	}
	if _, _, _, err := kr.Decrypt(envAcme, []byte("tenants.api_key")); err == nil {
		t.Fatalf("SECURITY VIOLATION: expected root KeyRing.Decrypt to fail on tenant-acme ciphertext")
	}

	// 2. Blind index tokens for identical plaintext must differ across tenants
	bidxAcme := kr.ComputeTenantBlindIndex("tenant-acme", "customers.email_bidx", "alice@example.com")
	bidxGlobex := kr.ComputeTenantBlindIndex("tenant-globex", "customers.email_bidx", "alice@example.com")
	bidxRoot := kr.ComputeBlindIndex("customers.email_bidx", "alice@example.com")
	if bidxAcme == bidxGlobex || bidxAcme == bidxRoot || bidxGlobex == bidxRoot {
		t.Fatalf("expected cryptographically isolated blind indexes across tenants:\nacme=%s\nglobex=%s\nroot=%s", bidxAcme, bidxGlobex, bidxRoot)
	}

	// 3. Root KeyRing rotation cascades to derived TenantKeyRings
	if err := kr.RotateKey("k2-2026", []byte("root-master-key-version-2-32b!!!"), AlgChaCha20Poly1305); err != nil {
		t.Fatalf("RotateKey failed: %v", err)
	}
	if !kr.NeedsRotationForTenant("tenant-acme", envAcme) {
		t.Fatalf("expected envAcme to report NeedsRotationForTenant=true after root key rotation")
	}
	candidatesAcme := kr.ComputeTenantBlindIndexCandidates("tenant-acme", "customers.email_bidx", "alice@example.com")
	if len(candidatesAcme) != 2 {
		t.Fatalf("expected 2 blind index candidates for tenant-acme after root rotation, got %v", candidatesAcme)
	}

	// 4. Independent per-tenant BYOK rotation isolates key version to tenant-acme
	if err := kr.RotateTenantKey("tenant-acme", "k3-acme-byok", []byte("acme-byok-custom-secret-key-32b!"), AlgAES256GCM); err != nil {
		t.Fatalf("RotateTenantKey failed: %v", err)
	}
	if acmeRing.PrimaryKeyID() != "k3-acme-byok" {
		t.Fatalf("expected acmeRing primary key to be k3-acme-byok, got %q", acmeRing.PrimaryKeyID())
	}
	if globexRing.PrimaryKeyID() != "k2-2026" {
		t.Fatalf("expected globexRing primary key to remain k2-2026, got %q", globexRing.PrimaryKeyID())
	}
}

func TestNoiseHKDFAndCounterNonce(t *testing.T) {
	ck0, _ := NoiseHKDF2(make([]byte, 32), []byte("Noise_IK_25519_ChaChaPoly_SHA256"))
	ck1, k1, k2 := NoiseHKDF3(ck0[:], []byte("ephemeral-dh-shared-secret"))
	if ck1 == ck0 || k1 == k2 || k1 == ck1 {
		t.Fatalf("expected distinct HKDF outputs")
	}
	nonce := EncodeCounterNonce(42)
	aead, err := NewChaCha20Poly1305(k1[:])
	if err != nil {
		t.Fatalf("NewChaCha20Poly1305 failed: %v", err)
	}
	ct := aead.Seal(nil, nonce[:], []byte("mesh-frame"), []byte("hdr"))
	pt, err := aead.Open(nil, nonce[:], ct, []byte("hdr"))
	if err != nil || string(pt) != "mesh-frame" {
		t.Fatalf("ChaCha20-Poly1305 with counter nonce failed: %v", err)
	}
}

