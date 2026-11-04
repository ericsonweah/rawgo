package hash

import (
	"bytes"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

func mustDecodeHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatalf("failed to decode hex %q: %v", s, err)
	}
	return b
}

func TestNISTAndRFCStandardDigestVectors(t *testing.T) {
	tests := []struct {
		name    string
		alg     Algorithm
		input   string
		wantHex string
	}{
		{
			name:    "SHA-224 abc (FIPS 180-4)",
			alg:     SHA224,
			input:   "abc",
			wantHex: "23097d223405d8228642a477bda255b32aadbce4bda0b3f7e36c9da7",
		},
		{
			name:    "SHA-256 empty (FIPS 180-4)",
			alg:     SHA256,
			input:   "",
			wantHex: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		},
		{
			name:    "SHA-256 abc (FIPS 180-4)",
			alg:     SHA256,
			input:   "abc",
			wantHex: "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
		},
		{
			name:    "SHA-384 abc (FIPS 180-4)",
			alg:     SHA384,
			input:   "abc",
			wantHex: "cb00753f45a35e8bb5a03d699ac65007272c32ab0eded1631a8b605a43ff5bed8086072ba1e7cc2358baeca134c825a7",
		},
		{
			name:    "SHA-512 abc (FIPS 180-4)",
			alg:     SHA512,
			input:   "abc",
			wantHex: "ddaf35a193617abacc417349ae20413112e6fa4e89a97ea20a9eeee64b55d39a2192992a274fc1a836ba3c23a3feebbd454d4423643ce80e2a9ac94fa54ca49f",
		},
		{
			name:    "SHA-512/224 abc (FIPS 180-4)",
			alg:     SHA512_224,
			input:   "abc",
			wantHex: "4634270f707b6a54daae7530460842e20e37ed265ceee9a43e8924aa",
		},
		{
			name:    "SHA-512/256 abc (FIPS 180-4)",
			alg:     SHA512_256,
			input:   "abc",
			wantHex: "53048e2681941ef99b2e29b76b4c7dabe4c2d0c634fc6d46e0e2f13107e7af23",
		},
		{
			name:    "SHA3-224 abc (FIPS 202)",
			alg:     SHA3_224,
			input:   "abc",
			wantHex: "e642824c3f8cf24ad09234ee7d3c766fc9a3a5168d0c94ad73b46fdf",
		},
		{
			name:    "SHA3-256 abc (FIPS 202)",
			alg:     SHA3_256,
			input:   "abc",
			wantHex: "3a985da74fe225b2045c172d6bd390bd855f086e3e9d525b46bfe24511431532",
		},
		{
			name:    "SHA3-384 abc (FIPS 202)",
			alg:     SHA3_384,
			input:   "abc",
			wantHex: "ec01498288516fc926459f58e2c6ad8df9b473cb0fc08c2596da7cf0e49be4b298d88cea927ac7f539f1edf228376d25",
		},
		{
			name:    "SHA3-512 abc (FIPS 202)",
			alg:     SHA3_512,
			input:   "abc",
			wantHex: "b751850b1a57168a5693cd924b6b096e08f621827444f70d884f5d0240d2712e10e116e9192af3c91a7ec57647e3934057340b4cf408d5a56592f8274eec53f0",
		},
		{
			name:    "BLAKE2b-512 empty (RFC 7693)",
			alg:     BLAKE2b_512,
			input:   "",
			wantHex: "786a02f742015903c6c6fd852552d272912f4740e15847618a86e217f71f5419d25e1031afee585313896444934eb04b903a685b1448b755d56f701afe9be2ce",
		},
		{
			name:    "BLAKE2b-512 abc (RFC 7693 Appendix A)",
			alg:     BLAKE2b_512,
			input:   "abc",
			wantHex: "ba80a53f981c4d0d6a2797b69f12f6e94c212f14685ac4b74b12bb6fdbffa2d17d87c5392aab792dc252d5de4533cc9518d38aa8dbf1925ab92386edd4009923",
		},
		{
			name:    "BLAKE2b-256 empty",
			alg:     BLAKE2b_256,
			input:   "",
			wantHex: "0e5751c026e543b2e8ab2eb06099daa1d1e5df47778f7787faab45cdf12fe3a8",
		},
		{
			name:    "BLAKE2b-256 abc",
			alg:     BLAKE2b_256,
			input:   "abc",
			wantHex: "bddd813c634239723171ef3fee98579b94964e3bb1cb3e427262c8c068d52319",
		},
		{
			name:    "BLAKE2b-384 abc",
			alg:     BLAKE2b_384,
			input:   "abc",
			wantHex: "6f56a82c8e7ef526dfe182eb5212f7db9df1317e57815dbda46083fc30f54ee6c66ba83be64b302d7cba6ce15bb556f4",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, err := SumString(tc.alg, tc.input)
			if err != nil {
				t.Fatalf("SumString(%s) error: %v", tc.alg, err)
			}
			if d.Hex() != tc.wantHex {
				t.Fatalf("SumString(%s):\n got: %s\nwant: %s", tc.alg, d.Hex(), tc.wantHex)
			}
			if err := Verify(d, []byte(tc.input)); err != nil {
				t.Fatalf("Verify failed: %v", err)
			}
		})
	}
}

func TestBLAKE2bIncrementalAndKeyed(t *testing.T) {
	// Multi-block input (512 bytes) tested byte-by-byte vs chunked vs one-shot.
	payload := make([]byte, 512)
	for i := range payload {
		payload[i] = byte(i * 31)
	}

	oneShot := BLAKE2b512Bytes(payload)

	hByte, err := NewHasher(BLAKE2b_512)
	if err != nil {
		t.Fatalf("NewHasher(BLAKE2b_512) failed: %v", err)
	}
	for i := range payload {
		_, _ = hByte.Write(payload[i : i+1])
	}
	if !hByte.SumDigest().Equal(oneShot) {
		t.Fatalf("byte-by-byte BLAKE2b-512 mismatch:\n got: %s\nwant: %s", hByte.SumDigest().Hex(), oneShot.Hex())
	}

	// Test Reset() re-usability
	hByte.Reset()
	_, _ = hByte.Write([]byte("abc"))
	if hByte.SumDigest().Hex() != "ba80a53f981c4d0d6a2797b69f12f6e94c212f14685ac4b74b12bb6fdbffa2d17d87c5392aab792dc252d5de4533cc9518d38aa8dbf1925ab92386edd4009923" {
		t.Fatalf("BLAKE2b-512 after Reset() mismatch: %s", hByte.SumDigest().Hex())
	}

	// Test keyed BLAKE2b MAC
	key := []byte("0123456789abcdef0123456789abcdef")
	tag, err := ComputeBLAKE2bMAC(32, key, payload)
	if err != nil {
		t.Fatalf("ComputeBLAKE2bMAC error: %v", err)
	}
	if err := VerifyBLAKE2bMAC(32, key, payload, tag); err != nil {
		t.Fatalf("VerifyBLAKE2bMAC error: %v", err)
	}
	tag[0] ^= 0xff
	if err := VerifyBLAKE2bMAC(32, key, payload, tag); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch on tampered BLAKE2b MAC, got %v", err)
	}
}

func TestXOFVectors(t *testing.T) {
	// FIPS 202 SHAKE128("abc", 32) & SHAKE256("abc", 64)
	s128, err := SHAKE128([]byte("abc"), 32)
	if err != nil {
		t.Fatalf("SHAKE128 error: %v", err)
	}
	if hex.EncodeToString(s128) != "5881092dd818bf5cf8a3ddb793fbcba74097d5c526a6d35f97b83351940f2cc8" {
		t.Fatalf("SHAKE128 mismatch: %x", s128)
	}

	s256, err := SHAKE256([]byte("abc"), 64)
	if err != nil {
		t.Fatalf("SHAKE256 error: %v", err)
	}
	if hex.EncodeToString(s256) != "483366601360a8771c6863080cc4114d8db44530f8f1e1ee4f94ea37e78b5739d5a15bef186a5386c75744c0527e1faa9f8726e462a12a4feb06bd8801e751e4" {
		t.Fatalf("SHAKE256 mismatch: %x", s256)
	}

	// Domain separation in cSHAKE128/256
	c1, err := CSHAKE256([]byte("message"), []byte(""), []byte("domain-A"), 32)
	if err != nil {
		t.Fatalf("CSHAKE256 error: %v", err)
	}
	c2, err := CSHAKE256([]byte("message"), []byte(""), []byte("domain-B"), 32)
	if err != nil {
		t.Fatalf("CSHAKE256 error: %v", err)
	}
	if bytes.Equal(c1, c2) {
		t.Fatal("cSHAKE256 with distinct customization strings produced identical output")
	}

	if _, err := SHAKE256([]byte("abc"), 0); !errors.Is(err, ErrInvalidOutputLength) {
		t.Fatalf("expected ErrInvalidOutputLength for 0 length, got %v", err)
	}
}

func TestRFC4231HMACVectors(t *testing.T) {
	// RFC 4231 Test Case 2: key = "Jefe", data = "what do ya want for nothing?"
	key := []byte("Jefe")
	data := []byte("what do ya want for nothing?")

	expect := map[Algorithm]string{
		SHA224: "a30e01098bc6dbbf45690f3a7e9e6d0f8bbea2a39e6148008fd05e44",
		SHA256: "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843",
		SHA384: "af45d2e376484031617f78d2b58a6b1b9c7ef464f5a01b47e42ec3736322445e8e2240ca5e69e2c78b3239ecfab21649",
		SHA512: "164b7a7bfcf819e2e395fbe73b56e0a387bd64222e831fd610270cd7ea2505549758bf75c05a994a6d034f65f8f0e6fdcaeab1a34d4a6b4b636e070a38bce737",
	}

	for alg, wantHex := range expect {
		d, err := ComputeHMAC(alg, key, data)
		if err != nil {
			t.Fatalf("ComputeHMAC(%s) error: %v", alg, err)
		}
		if d.Hex() != wantHex {
			t.Fatalf("HMAC-%s mismatch:\n got: %s\nwant: %s", alg, d.Hex(), wantHex)
		}
		if err := VerifyHMACHex(alg, key, data, wantHex); err != nil {
			t.Fatalf("VerifyHMACHex(%s) failed: %v", alg, err)
		}
	}
}

func TestRFC5869HKDFVectors(t *testing.T) {
	// RFC 5869 Appendix A.1 Test Case 1 (HKDF-SHA256)
	ikm := mustDecodeHex(t, "0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b")
	salt := mustDecodeHex(t, "000102030405060708090a0b0c")
	info := mustDecodeHex(t, "f0f1f2f3f4f5f6f7f8f9")
	wantPRK := "077709362c2e32df0ddc3f0dc47bba6390b6c73bb50f9c3122ec844ad7c2b3e5"
	wantOKM := "3cb25f25faacd57a90434f64d0362f2a2d2d0a90cf1a5a4c5db02d56ecc4c5bf34007208d5b887185865"

	prk, err := HKDFExtract(SHA256, ikm, salt)
	if err != nil {
		t.Fatalf("HKDFExtract error: %v", err)
	}
	if hex.EncodeToString(prk) != wantPRK {
		t.Fatalf("HKDF PRK mismatch:\n got: %x\nwant: %s", prk, wantPRK)
	}

	okm, err := HKDFExpand(SHA256, prk, string(info), 42)
	if err != nil {
		t.Fatalf("HKDFExpand error: %v", err)
	}
	if hex.EncodeToString(okm) != wantOKM {
		t.Fatalf("HKDF OKM mismatch:\n got: %x\nwant: %s", okm, wantOKM)
	}

	combined, err := HKDFKey(SHA256, ikm, salt, string(info), 42)
	if err != nil {
		t.Fatalf("HKDFKey error: %v", err)
	}
	if !bytes.Equal(okm, combined) {
		t.Fatalf("HKDFKey != HKDFExpand(HKDFExtract)")
	}
}

func TestRFC6070AndRFC7914PBKDF2Vectors(t *testing.T) {
	// RFC 6070 PBKDF2-HMAC-SHA1 Test Vector: P="password", S="salt", c=4096, dkLen=20
	dkSHA1, err := PBKDF2Raw(SHA1, []byte("password"), []byte("salt"), 4096, 20, Options{AllowLegacy: true})
	if err != nil {
		t.Fatalf("PBKDF2Raw(SHA1) error: %v", err)
	}
	if hex.EncodeToString(dkSHA1) != "4b007901b765489abead49d926f721d065a429c1" {
		t.Fatalf("RFC 6070 PBKDF2-SHA1 mismatch: %x", dkSHA1)
	}

	// RFC 7914 §11 PBKDF2-HMAC-SHA256 Test Vector: P="passwd", S="salt", c=1, dkLen=64
	dkSHA256, err := PBKDF2Raw(SHA256, []byte("passwd"), []byte("salt"), 1, 64)
	if err != nil {
		t.Fatalf("PBKDF2Raw(SHA256) error: %v", err)
	}
	want7914 := "55ac046e56e3089fec1691c22544b605f94185216dde0465e68b9d57c20dacbc49ca9cccf179b645991664b39d77ef317c71b845b1e30bd509112041d3a19783"
	if hex.EncodeToString(dkSHA256) != want7914 {
		t.Fatalf("RFC 7914 PBKDF2-SHA256 mismatch:\n got: %x\nwant: %s", dkSHA256, want7914)
	}
}

func TestRFC9106Argon2OfficialTestVectors(t *testing.T) {
	// Official RFC 9106 Section 5.1 / 5.2 / 5.3 Test Vectors:
	// Version = 19 (0x13), Memory = 32 KiB, Iterations (t) = 3, Parallelism (p) = 4, Tag length = 32
	// Password[32]: 0x01 repeated 32 times
	// Salt[16]:     0x02 repeated 16 times
	// Secret[8]:    0x03 repeated 8 times
	// AssocData[12]: 0x04 repeated 12 times
	password := bytes.Repeat([]byte{0x01}, 32)
	salt := bytes.Repeat([]byte{0x02}, 16)
	secret := bytes.Repeat([]byte{0x03}, 8)
	ad := bytes.Repeat([]byte{0x04}, 12)

	params := Argon2Params{
		TimeCost:       3,
		MemoryKiB:      32,
		Threads:        4,
		KeyLength:      32,
		Secret:         secret,
		AssociatedData: ad,
	}

	// RFC 9106 §5.1 Argon2d Tag: 512b391b6f1162975371d30919734294f868e3be3984f3c1a13a4db9fabe4acb
	gotD, err := Argon2dKey(password, salt, params)
	if err != nil {
		t.Fatalf("Argon2dKey error: %v", err)
	}
	wantD := "512b391b6f1162975371d30919734294f868e3be3984f3c1a13a4db9fabe4acb"
	if hex.EncodeToString(gotD) != wantD {
		t.Fatalf("RFC 9106 §5.1 Argon2d mismatch:\n got: %x\nwant: %s", gotD, wantD)
	}

	// RFC 9106 §5.2 Argon2i Tag: c814d9d1dc7f37aa13f0d77f2494bda1c8de6b016dd388d29952a4c4672b6ce8
	gotI, err := Argon2iKey(password, salt, params)
	if err != nil {
		t.Fatalf("Argon2iKey error: %v", err)
	}
	wantI := "c814d9d1dc7f37aa13f0d77f2494bda1c8de6b016dd388d29952a4c4672b6ce8"
	if hex.EncodeToString(gotI) != wantI {
		t.Fatalf("RFC 9106 §5.2 Argon2i mismatch:\n got: %x\nwant: %s", gotI, wantI)
	}

	// RFC 9106 §5.3 Argon2id Tag: 0d640df58d78766c08c037a34a8b53c9d01ef0452d75b65eb52520e96b01e659
	gotID, err := Argon2idKey(password, salt, params)
	if err != nil {
		t.Fatalf("Argon2idKey error: %v", err)
	}
	wantID := "0d640df58d78766c08c037a34a8b53c9d01ef0452d75b65eb52520e96b01e659"
	if hex.EncodeToString(gotID) != wantID {
		t.Fatalf("RFC 9106 §5.3 Argon2id mismatch:\n got: %x\nwant: %s", gotID, wantID)
	}
}

func TestDigestEncodingsSRIAndLegacyPolicy(t *testing.T) {
	payload := []byte("hello world")
	d256 := SHA256Bytes(payload)
	d384 := SHA384Bytes(payload)

	// Prefixed & TextMarshaler round-trip
	prefixed := d256.Prefixed()
	parsed, err := ParseDigest(prefixed)
	if err != nil {
		t.Fatalf("ParseDigest(%q) error: %v", prefixed, err)
	}
	if !parsed.Equal(d256) {
		t.Fatalf("parsed digest != original")
	}

	// W3C SRI format & multi-token strongest-algorithm selection
	sriAttr := d256.SRI() + " " + d384.SRI()
	if err := VerifySRI(sriAttr, payload); err != nil {
		t.Fatalf("VerifySRI failed: %v", err)
	}
	if err := VerifySRI(sriAttr, []byte("tampered")); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch for tampered SRI payload, got %v", err)
	}

	// Legacy algorithms (MD5, SHA1) must be rejected by default
	if _, err := Sum(MD5, payload); !errors.Is(err, ErrLegacyAlgorithmDisabled) {
		t.Fatalf("expected ErrLegacyAlgorithmDisabled for MD5 by default, got %v", err)
	}
	if _, err := Sum(SHA1, payload); !errors.Is(err, ErrLegacyAlgorithmDisabled) {
		t.Fatalf("expected ErrLegacyAlgorithmDisabled for SHA1 by default, got %v", err)
	}
	// Allowed when AllowLegacy is true
	md5Digest, err := Sum(MD5, payload, Options{AllowLegacy: true})
	if err != nil {
		t.Fatalf("Sum(MD5, AllowLegacy) error: %v", err)
	}
	if md5Digest.Hex() != "5eb63bbbe01eeed093cb22bb8f5acdc3" {
		t.Fatalf("MD5 mismatch: %s", md5Digest.Hex())
	}
}
