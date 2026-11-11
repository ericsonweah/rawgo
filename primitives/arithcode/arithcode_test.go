package arithcode

import (
	"bytes"
	"testing"
)

func TestArithmeticCodingSubBitSkewedAndShannonBounds(t *testing.T) {
	req := BuildSkewedSourceArithmeticBenchmark()
	res, err := Compress(req)
	if err != nil {
		t.Fatalf("Compress failed: %v", err)
	}
	if !res.FenwickPrefixInvariantVerified || !res.LosslessRoundtripVerified || !res.ShannonBoundVerified || !res.SubBitPerSymbolVerified {
		t.Fatalf("expected all arithmetic/rANS certificates verified, got %+v", res)
	}
	if res.StaticPayloadBitsPerByte >= 0.45 || res.AdaptiveBitsPerByte >= 1.0 {
		t.Fatalf("expected sub-1-bit-per-byte compression on H0=%.3f skewed source, got static=%.3f adaptive=%.3f",
			res.ShannonEntropyBitsPerByte, res.StaticPayloadBitsPerByte, res.AdaptiveBitsPerByte)
	}
}

func TestArithmeticAllByteValuesAndRescaling(t *testing.T) {
	// 20,000 bytes spanning all 256 byte values to exercise Fenwick frequency halving rescale at acMaxTotal=16384
	payload := make([]byte, 20000)
	for i := range payload {
		if i%5 == 0 {
			payload[i] = byte((i * 131) & 0xFF)
		} else {
			payload[i] = byte(i & 0x07)
		}
	}
	enc := EncodeAdaptiveArithmetic(payload)
	dec, err := DecodeAdaptiveArithmetic(enc)
	if err != nil {
		t.Fatalf("DecodeAdaptiveArithmetic after rescaling failed: %v", err)
	}
	if !bytes.Equal(dec, payload) {
		t.Fatalf("roundtrip mismatch after Fenwick frequency rescaling")
	}
}
