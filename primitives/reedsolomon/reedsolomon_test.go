package reedsolomon

import (
	"bytes"
	"reflect"
	"testing"
)

func TestReedSolomonBerlekampMasseyChienSearchAndForneyCorrection(t *testing.T) {
	codec, err := NewReedSolomonCodec(10) // 2t = 10 parity bytes -> corrects up to t = 5 arbitrary byte corruptions!
	if err != nil {
		t.Fatalf("NewReedSolomonCodec failed: %v", err)
	}

	msg := []byte("RawGo-Zero-Dep-Reed-Solomon-GF256-Payload!")
	codeword, err := codec.EncodeSystematic(msg)
	if err != nil {
		t.Fatalf("EncodeSystematic failed: %v", err)
	}
	if !AllZeroSyndromes(codec.ComputeSyndromes(codeword)) {
		t.Fatalf("expected valid encoded codeword to have all-zero syndromes")
	}

	// Inject 5 arbitrary symbol corruptions across message and parity bytes
	corrupted := append([]byte(nil), codeword...)
	injectedPositions := []int{2, 9, 17, 28, 44}
	corrupted[2] ^= 0xA5
	corrupted[9] ^= 0x3C
	corrupted[17] ^= 0xFF
	corrupted[28] ^= 0x71
	corrupted[44] ^= 0x19

	repairedCW, recoveredMsg, pos, err := codec.DecodeAndCorrect(corrupted)
	if err != nil {
		t.Fatalf("DecodeAndCorrect failed: %v", err)
	}
	if !bytes.Equal(repairedCW, codeword) {
		t.Fatalf("expected repaired codeword to match original codeword")
	}
	if !bytes.Equal(recoveredMsg, msg) {
		t.Fatalf("expected recovered message %q, got %q", string(msg), string(recoveredMsg))
	}
	if !reflect.DeepEqual(pos, injectedPositions) {
		t.Fatalf("expected Chien search error positions %v, got %v", injectedPositions, pos)
	}
}
