package fountain

import (
	"bytes"
	"testing"
)

func TestLubyTransformFountainPeelingRecoveryAndHammingSyndrome(t *testing.T) {
	payload := bytes.Repeat([]byte("RawGo-Rateless-Luby-Transform-Fountain-Code-2026!"), 16)
	enc, err := NewLTEncoder(payload, 32, 0.1, 0.05)
	if err != nil {
		t.Fatalf("NewLTEncoder failed: %v", err)
	}

	dec, err := NewLTDecoder(enc.K, enc.BlockSize, enc.OrigLen)
	if err != nil {
		t.Fatalf("NewLTDecoder failed: %v", err)
	}

	// Simulate a 40% packet erasure channel: drop every 5th and 3rd droplet
	received := 0
	for step := 1; step <= enc.K*4; step++ {
		drop := enc.NextDroplet(uint64(step) * 1337)
		if step%3 == 0 || step%5 == 0 {
			continue // Simulated packet loss
		}
		received++
		if dec.Absorb(drop) {
			break
		}
	}

	recovered, err := dec.Reconstruct()
	if err != nil {
		t.Fatalf("LTDecoder failed to recover after %d droplets (K=%d): %v", received, enc.K, err)
	}
	if !bytes.Equal(recovered, payload) {
		t.Fatalf("recovered payload mismatch")
	}

	// Verify Hamming(7,4) single-bit error correction across all 16 nibbles and all 7 bit error positions
	for nib := uint8(0); nib < 16; nib++ {
		cw := Hamming74Encode(nib)
		decNib, syn, _ := Hamming74DecodeWithSyndrome(cw)
		if syn != 0 || decNib != nib {
			t.Fatalf("noise-free Hamming(7,4) failed for nibble %d: syn=%d, dec=%d", nib, syn, decNib)
		}
		for bit := uint8(0); bit < 7; bit++ {
			corrupted := cw ^ (1 << bit)
			decCorr, synCorr, fixedCw := Hamming74DecodeWithSyndrome(corrupted)
			if synCorr != bit+1 || decCorr != nib || fixedCw != cw {
				t.Fatalf("Hamming(7,4) failed to correct bit %d for nibble %d: syn=%d, dec=%d", bit, nib, synCorr, decCorr)
			}
		}
	}

	// Verify GF(2)[x] polynomial division: (x^3 + x + 1) * (x^2 + 1) + x
	p := uint64(0b1011) // x^3 + x + 1
	q := uint64(0b101)  // x^2 + 1
	// In GF(2)[x]: (x^3 + x + 1)(x^2 + 1) = x^5 + x^3 + x^3 + x + x^2 + 1 = x^5 + x^2 + x + 1 (0b100111)
	dividend := uint64(0b100111) ^ uint64(0b10) // add remainder x (0b10)
	quot, rem, err := GF2PolyDivMod(dividend, p)
	if err != nil {
		t.Fatalf("GF2PolyDivMod failed: %v", err)
	}
	if quot != q || rem != 0b10 {
		t.Fatalf("expected quot=0b%b rem=0b10, got quot=0b%b rem=0b%b", q, quot, rem)
	}
}
