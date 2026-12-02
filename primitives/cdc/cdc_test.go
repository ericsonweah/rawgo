package cdc

import (
	"bytes"
	"testing"
)

func makeDeterministicStream(length int, seed uint64) []byte {
	out := make([]byte, length)
	s := seed
	for i := 0; i < length; i++ {
		s = s*6364136223846793005 + 1442695040888963407
		out[i] = byte(s >> 32)
	}
	return out
}

func TestGearTableMatchesSplitMix64(t *testing.T) {
	state := uint64(0x9e3779b97f4a7c15)
	for i := 0; i < 256; i++ {
		state += 0x9e3779b97f4a7c15
		z := state
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		want := z ^ (z >> 31)
		if gearTable[i] != want {
			t.Fatalf("gearTable[%d] = %#016x, want %#016x", i, gearTable[i], want)
		}
	}
}

func TestFastCDCBoundaryShiftResistanceDedupAndDeltaPatch(t *testing.T) {
	cfg := Config{
		MinSize: 256,
		AvgSize: 1024,
		MaxSize: 4096,
	}
	store, err := NewDedupStore(cfg)
	if err != nil {
		t.Fatalf("NewDedupStore failed: %v", err)
	}

	base := makeDeterministicStream(64*1024, 0xCAFEBABE12345678)
	// Insert 137 bytes near offset 2048 to shift all subsequent byte offsets!
	insertion := []byte("INSERTED-HEADER-BYTES-THAT-WOULD-BREAK-FIXED-SIZE-CHUNKING-COMPLETELY-1234567890")
	var modifiedBuf bytes.Buffer
	modifiedBuf.Write(base[:2048])
	modifiedBuf.Write(insertion)
	modifiedBuf.Write(base[2048:])
	modified := modifiedBuf.Bytes()

	_, _ = store.Ingest("bundle-v1.bin", base)
	_, stats := store.Ingest("bundle-v2.bin", modified)

	if stats.ReusedChunks < 20 || stats.SavedBytes < 40*1024 {
		t.Fatalf("expected high FastCDC chunk reuse despite 80-byte mid-stream insertion, got stats=%+v", stats)
	}

	rebuiltV1, err := store.Assemble("bundle-v1.bin")
	if err != nil || !bytes.Equal(rebuiltV1, base) {
		t.Fatalf("Assemble(bundle-v1.bin) failed: %v", err)
	}
	rebuiltV2, err := store.Assemble("bundle-v2.bin")
	if err != nil || !bytes.Equal(rebuiltV2, modified) {
		t.Fatalf("Assemble(bundle-v2.bin) failed: %v", err)
	}

	patch, err := BuildDeltaPatch(base, modified, cfg)
	if err != nil {
		t.Fatalf("BuildDeltaPatch failed: %v", err)
	}
	if patch.SavedBytesRatio < 0.80 {
		t.Fatalf("expected >80%% delta savings ratio after mid-stream insertion, got %.4f", patch.SavedBytesRatio)
	}

	patched, err := ApplyDeltaPatch(base, patch)
	if err != nil {
		t.Fatalf("ApplyDeltaPatch failed: %v", err)
	}
	if !bytes.Equal(patched, modified) {
		t.Fatalf("patched payload mismatch")
	}
}
