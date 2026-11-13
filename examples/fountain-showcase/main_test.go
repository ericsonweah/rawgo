package main

import (
	"bytes"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/fountain"
)

func TestFountainShowcase(t *testing.T) {
	msg := bytes.Repeat([]byte("Fountain-Erasure-Coding-"), 8)
	enc, err := fountain.NewLTEncoder(msg, 16, 0.1, 0.05)
	if err != nil {
		t.Fatalf("NewLTEncoder failed: %v", err)
	}
	dec, err := fountain.NewLTDecoder(enc.K, enc.BlockSize, enc.OrigLen)
	if err != nil {
		t.Fatalf("NewLTDecoder failed: %v", err)
	}
	for i := 1; i <= 60; i++ {
		if dec.Absorb(enc.NextDroplet(uint64(i))) {
			break
		}
	}
	out, err := dec.Reconstruct()
	if err != nil || !bytes.Equal(out, msg) {
		t.Fatalf("Reconstruct mismatch: err=%v", err)
	}
}
