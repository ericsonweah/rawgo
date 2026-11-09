package entropy

import (
	"bytes"
	"strings"
	"testing"
)

func TestRANSEntropyCoderCanonicalHuffmanAndLZ77Pipeline(t *testing.T) {
	raw := []byte(strings.Repeat("rawgo-zero-dependency-asymmetric-numeral-systems-and-canonical-huffman-entropy-engine|", 32))

	h := ComputeShannonEntropy(raw)
	if h <= 2.0 || h >= 6.0 {
		t.Fatalf("expected empirical Shannon entropy in (2, 6) bits/byte, got %.4f", h)
	}

	// 1. rANS round-trip and compression check
	ransEncoded := RANSEncode(raw)
	if len(ransEncoded) >= len(raw) {
		t.Fatalf("expected rANS to compress payload (%d >= %d)", len(ransEncoded), len(raw))
	}
	ransDecoded, err := RANSDecode(ransEncoded)
	if err != nil {
		t.Fatalf("RANSDecode failed: %v", err)
	}
	if !bytes.Equal(ransDecoded, raw) {
		t.Fatalf("rANS decoded payload mismatch")
	}

	// 2. Canonical Huffman round-trip and compression check
	huffEncoded := CanonicalHuffmanEncode(raw)
	if len(huffEncoded) >= len(raw) {
		t.Fatalf("expected Canonical Huffman to compress payload (%d >= %d)", len(huffEncoded), len(raw))
	}
	huffDecoded, err := CanonicalHuffmanDecode(huffEncoded)
	if err != nil {
		t.Fatalf("CanonicalHuffmanDecode failed: %v", err)
	}
	if !bytes.Equal(huffDecoded, raw) {
		t.Fatalf("Canonical Huffman decoded payload mismatch")
	}

	// 3. LZ77 + rANS cascaded compression
	lzCompressed := LZ77Compress(raw)
	cascaded := RANSEncode(lzCompressed)
	if len(cascaded) >= len(raw)/4 {
		t.Fatalf("expected LZ77+rANS to achieve >4x compression on repetitive telemetry, got %d vs %d", len(cascaded), len(raw))
	}
	lzRestored, err := RANSDecode(cascaded)
	if err != nil {
		t.Fatalf("RANSDecode cascaded failed: %v", err)
	}
	finalDecoded, err := LZ77Decompress(lzRestored)
	if err != nil {
		t.Fatalf("LZ77Decompress failed: %v", err)
	}
	if !bytes.Equal(finalDecoded, raw) {
		t.Fatalf("LZ77+rANS decoded payload mismatch")
	}
}
