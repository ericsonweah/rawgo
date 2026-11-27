package push_test

import (
	"bytes"
	"encoding/base64"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/push"
)

func mustB64URL(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("base64url decode %q failed: %v", s, err)
	}
	return b
}

// TestRFC8291Section5AndAppendixAVectors verifies byte-for-byte conformance with
// the official published Web Push encryption test vector and all intermediate values
// from RFC 8291 Section 5 and Appendix A ("When I grow up, I want to be a watermelon").
func TestRFC8291Section5AndAppendixAVectors(t *testing.T) {
	const (
		plaintextStr  = "When I grow up, I want to be a watermelon"
		 plaintextB64 = "V2hlbiBJIGdyb3cgdXAsIEkgd2FudCB0byBiZSBhIHdhdGVybWVsb24"
		uaPrivateB64  = "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"
		uaPublicB64   = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
		authSecretB64 = "BTBZMqHH6r4Tts7J_aSIgg"
		asPrivateB64  = "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"
		asPublicB64   = "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8"
		saltB64       = "DGv6ra1nlYgDCS1FRnbzlw"

		// RFC 8291 Appendix A expected intermediate values
		wantECDHSecretB64 = "kyrL1jIIOHEzg3sM2ZWRHDRB62YACZhhSlknJ672kSs"
		wantPRKKeyB64     = "Snr3JMxaHVDXHWJn5wdC52WjpCtd2EIEGBykDcZW32k"
		wantIKMB64        = "S4lYMb_L0FxCeq0WhDx813KgSYqU26kOyzWUdsXYyrg"
		wantPRKB64        = "09_eUZGrsvxChDCGRCdkLiDXrReGOEVeSCdCcPBSJSc"
		wantCEKB64        = "oIhVW04MRdy2XN9CiKLxTg"
		wantNonceB64      = "4h_95klXJ5E_qnoN"

		// RFC 8291 Section 5 complete 144-octet aes128gcm HTTP request body
		wantBodyB64 = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27ml" +
			"mlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPT" +
			"pK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	)

	plaintext := mustB64URL(t, plaintextB64)
	if string(plaintext) != plaintextStr {
		t.Fatalf("plaintext mismatch: got %q, want %q", string(plaintext), plaintextStr)
	}

	// Verify ua_private derives ua_public and as_private derives as_public
	uaKey, err := push.ParseVAPIDKeys(uaPrivateB64, uaPublicB64, "ua")
	if err != nil {
		t.Fatalf("validate ua key pair: %v", err)
	}
	if uaKey.PublicKeyBase64URL() != uaPublicB64 {
		t.Fatalf("ua_public mismatch: got %s, want %s", uaKey.PublicKeyBase64URL(), uaPublicB64)
	}

	asKey, err := push.ParseVAPIDKeys(asPrivateB64, asPublicB64, "as")
	if err != nil {
		t.Fatalf("validate as key pair: %v", err)
	}
	if asKey.PublicKeyBase64URL() != asPublicB64 {
		t.Fatalf("as_public mismatch: got %s, want %s", asKey.PublicKeyBase64URL(), asPublicB64)
	}

	uaPublic := mustB64URL(t, uaPublicB64)
	uaPrivate := mustB64URL(t, uaPrivateB64)
	authSecret := mustB64URL(t, authSecretB64)
	asPrivate := mustB64URL(t, asPrivateB64)
	salt := mustB64URL(t, saltB64)

	enc, inter, err := push.EncryptWebPushDeterministic(
		plaintext,
		uaPublic,
		authSecret,
		asPrivate,
		salt,
		4096,
		0,
	)
	if err != nil {
		t.Fatalf("EncryptWebPushDeterministic failed: %v", err)
	}

	checkB64 := func(name string, got []byte, wantB64 string) {
		t.Helper()
		gotB64 := base64.RawURLEncoding.EncodeToString(got)
		if gotB64 != wantB64 {
			t.Fatalf("RFC 8291 Appendix A %s mismatch:\n got: %s\nwant: %s", name, gotB64, wantB64)
		}
	}

	checkB64("ecdh_secret", inter.ECDHSecret, wantECDHSecretB64)
	checkB64("PRK_key", inter.PRKKey, wantPRKKeyB64)
	checkB64("IKM", inter.IKM, wantIKMB64)
	checkB64("PRK", inter.PRK, wantPRKB64)
	checkB64("CEK", inter.CEK, wantCEKB64)
	checkB64("NONCE", inter.Nonce, wantNonceB64)
	checkB64("Encrypted Body (Section 5)", enc.Body, wantBodyB64)

	if len(enc.Body) != 144 {
		t.Fatalf("expected 144-byte encrypted body per RFC 8291 Section 5, got %d", len(enc.Body))
	}

	// Verify DecryptWebPush recovers the exact plaintext from the RFC 8291 Section 5 body
	decrypted, err := push.DecryptWebPush(enc.Body, uaPrivate, authSecret)
	if err != nil {
		t.Fatalf("DecryptWebPush failed: %v", err)
	}
	if !bytes.Equal(decrypted, plaintext) {
		t.Fatalf("DecryptWebPush mismatch: got %q, want %q", string(decrypted), string(plaintext))
	}
}

// TestRFC8188Section3Vectors verifies byte-for-byte conformance with RFC 8188 Section 3.1
// (Single-Record Encryption) and Section 3.2 (Multi-Record Encryption with Padding).
func TestRFC8188Section3Vectors(t *testing.T) {
	// 1. RFC 8188 Section 3.1: Single-record encryption of "I am the walrus"
	const (
		plaintext   = "I am the walrus"
		salt31B64   = "I1BsxtFttlv3u_Oo94xnmw"
		ikm31B64    = "yqdlZ-tYemfogSmv7Ws5PQ"
		wantCEK31   = "_wniytB-ofscZDh4tbSjHw"
		wantNonce31 = "Bcs8gkIRKLI8GeI8"
		wantBody31  = "I1BsxtFttlv3u_Oo94xnmwAAEAAA-NAVub2qFgBEuQKRapoZu-IxkIva3MEB1PD-ly8Thjg"
	)

	salt31 := mustB64URL(t, salt31B64)
	ikm31 := mustB64URL(t, ikm31B64)

	body31, inter31, err := push.EncryptRFC8188([]byte(plaintext), ikm31, salt31, nil, 4096, 0)
	if err != nil {
		t.Fatalf("EncryptRFC8188 Section 3.1 failed: %v", err)
	}
	if got := base64.RawURLEncoding.EncodeToString(inter31.CEK); got != wantCEK31 {
		t.Fatalf("RFC 8188 §3.1 CEK mismatch: got %s, want %s", got, wantCEK31)
	}
	if got := base64.RawURLEncoding.EncodeToString(inter31.Nonce); got != wantNonce31 {
		t.Fatalf("RFC 8188 §3.1 NONCE mismatch: got %s, want %s", got, wantNonce31)
	}
	if got := base64.RawURLEncoding.EncodeToString(body31); got != wantBody31 {
		t.Fatalf("RFC 8188 §3.1 body mismatch:\n got: %s\nwant: %s", got, wantBody31)
	}
	// Note: 16B salt + 4B rs + 1B idlen(0) + 15B ("I am the walrus") + 1B delimiter(0x02) + 16B GCM tag = 53 octets
	// (RFC 8188 §3.1 prose printed Content-Length: 54, which is a known erratum for the 53-octet base64url vector).
	if len(body31) != 53 {
		t.Fatalf("RFC 8188 §3.1 expected 53 octets, got %d", len(body31))
	}

	dec31, hdr31, err := push.DecryptRFC8188(body31, ikm31)
	if err != nil {
		t.Fatalf("DecryptRFC8188 §3.1 failed: %v", err)
	}
	if string(dec31) != plaintext || hdr31.RecordSize != 4096 || len(hdr31.KeyID) != 0 {
		t.Fatalf("DecryptRFC8188 §3.1 unexpected output: %q hdr=%+v", string(dec31), hdr31)
	}

	// 2. RFC 8188 Section 3.2: Multi-record padded ciphertext ("I am the walrus", rs=25, keyid="a1")
	const (
		ikm32B64  = "BO3ZVPxUlnLORbVGMpbT1Q"
		body32B64 = "uNCkWiNYzKTnBN9ji3-qWAAAABkCYTHOG8chz_gnvgOqdGYovxyjuqRyJFjEDyoF1Fvkj6hQPdPHI51OEUKEpgz3SsLWIqS_uA"
	)
	ikm32 := mustB64URL(t, ikm32B64)
	body32 := mustB64URL(t, body32B64)
	if len(body32) != 73 {
		t.Fatalf("RFC 8188 §3.2 expected Content-Length 73, got %d", len(body32))
	}

	dec32, hdr32, err := push.DecryptRFC8188(body32, ikm32)
	if err != nil {
		t.Fatalf("DecryptRFC8188 §3.2 failed: %v", err)
	}
	if string(dec32) != plaintext {
		t.Fatalf("DecryptRFC8188 §3.2 plaintext mismatch: got %q, want %q", string(dec32), plaintext)
	}
	if hdr32.RecordSize != 25 || string(hdr32.KeyID) != "a1" {
		t.Fatalf("DecryptRFC8188 §3.2 header mismatch: rs=%d keyid=%q", hdr32.RecordSize, string(hdr32.KeyID))
	}
}

// TestRFC8292Section2_4VAPIDAuthorizationVector verifies the published VAPID
// Authorization header and ES256 JWS signature from RFC 8292 Section 2.4.
func TestRFC8292Section2_4VAPIDAuthorizationVector(t *testing.T) {
	const rfc8292AuthHeader = "vapid t=eyJ0eXAiOiJKV1QiLCJhbGciOiJFUzI1NiJ9." +
		"eyJhdWQiOiJodHRwczovL3B1c2guZXhhbXBsZS5uZXQiLCJleHAiOjE0NTM1MjM3NjgsInN1YiI6Im1haWx0bzpwdXNoQGV4YW1wbGUuY29tIn0." +
		"i3CYb7t4xfxCDquptFOepC9GAu_HLGkMlMuCGSK2rpiUfnK9ojFwDXb1JrErtmysazNjjvW2L9OkSSHzvoD1oA, " +
		"k=BA1Hxzyi1RUM1b5wjxsn7nGxAszw2u61m164i3MrAIxHF6YK5h4SDYic-dRuU_RCPCfA5aq9ojSwk5Y2EmClBPs"

	token, pubKeyB64, err := push.ParseVAPIDAuthorizationHeader(rfc8292AuthHeader)
	if err != nil {
		t.Fatalf("ParseVAPIDAuthorizationHeader failed: %v", err)
	}

	// Verify at a timestamp 1 hour before exp (1453523768)
	verifyNow := time.Unix(1453523768-3600, 0).UTC()
	claims, err := push.VerifyVAPIDToken(token, pubKeyB64, "https://push.example.net", verifyNow)
	if err != nil {
		t.Fatalf("VerifyVAPIDToken RFC 8292 §2.4 failed: %v", err)
	}
	if claims.Audience != "https://push.example.net" {
		t.Fatalf("Audience mismatch: got %q", claims.Audience)
	}
	if claims.Expiration != 1453523768 {
		t.Fatalf("Expiration mismatch: got %d", claims.Expiration)
	}
	if claims.Subject != "mailto:push@example.com" {
		t.Fatalf("Subject mismatch: got %q", claims.Subject)
	}

	// Verify audience mismatch is rejected
	if _, err := push.VerifyVAPIDToken(token, pubKeyB64, "https://other.example.net", verifyNow); err == nil {
		t.Fatal("expected VerifyVAPIDToken to fail on wrong expectedAudience")
	}

	// Verify expired token is rejected
	expiredNow := time.Unix(1453523768+1, 0).UTC()
	if _, err := push.VerifyVAPIDToken(token, pubKeyB64, "https://push.example.net", expiredNow); err == nil {
		t.Fatal("expected VerifyVAPIDToken to fail when now > exp")
	}
}
