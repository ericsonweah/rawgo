package storage

import (
	"bytes"
	"testing"
)

func TestReedSolomonBlockScrubberInStorage(t *testing.T) {
	scrubber, err := NewReedSolomonBlockScrubber(8)
	if err != nil {
		t.Fatalf("NewReedSolomonBlockScrubber failed: %v", err)
	}
	payload := []byte("RawGo-Storage-BitRot-Self-Healing-Sector-v1")
	sealed, err := scrubber.SealBlock(payload)
	if err != nil {
		t.Fatalf("SealBlock failed: %v", err)
	}
	// Corrupt 4 bytes (<= ParityBytes/2 = 4)
	sealed[1] ^= 0x55
	sealed[8] ^= 0xAA
	sealed[19] ^= 0xF0
	sealed[33] ^= 0x0F

	healed, pos, err := scrubber.ScrubAndHeal(sealed)
	if err != nil {
		t.Fatalf("ScrubAndHeal failed: %v", err)
	}
	if !bytes.Equal(healed, payload) || len(pos) != 4 {
		t.Fatalf("expected healed payload %q with 4 repaired positions, got %q pos=%v",
			string(payload), string(healed), pos)
	}
}
