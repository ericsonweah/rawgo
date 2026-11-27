package oram

import (
	"bytes"
	"fmt"
	"testing"
)

func TestORAMVersionV020(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version v0.2.0, got %q", Version)
	}
}

func TestRecursivePathORAMHierarchyMetricsAndGCMAuthentication(t *testing.T) {
	masterKey := []byte("0123456789abcdef0123456789abcdef")
	// 256 blocks, 48-byte payloads, bucketZ=4, radix=4, maxClientEntries=4 -> levels [4, 16, 64, 256], depth=4, client map = 16 bytes!
	roram, err := NewRecursivePathORAM(256, 48, 4, 4, 4, masterKey)
	if err != nil {
		t.Fatalf("NewRecursivePathORAM failed: %v", err)
	}

	if roram.RecursionDepth() != 4 {
		t.Fatalf("expected RecursionDepth=4 for 256 blocks (radix 4, client<=4), got %d", roram.RecursionDepth())
	}
	if roram.ClientPositionMapBytes() != 16 {
		t.Fatalf("expected O(1) ClientPositionMapBytes=16, got %d", roram.ClientPositionMapBytes())
	}

	// Write and overwrite scattered and adjacent blocks across position-map boundaries
	expected := make(map[int][]byte)
	testIDs := []int{0, 1, 2, 3, 4, 15, 16, 63, 64, 127, 128, 254, 255}
	for round := 0; round < 2; round++ {
		for _, id := range testIDs {
			payload := make([]byte, 48)
			copy(payload, []byte(fmt.Sprintf("block-%03d-round-%d-confidential-payload", id, round)))
			if _, err := roram.Write(id, payload); err != nil {
				t.Fatalf("Write(%d) round %d failed: %v", id, round, err)
			}
			expected[id] = payload
		}
	}

	// Verify oblivious reads and leaf re-randomization across repeated reads of the same block
	for _, id := range testIDs {
		got1, tr1, err := roram.Read(id)
		if err != nil {
			t.Fatalf("Read(%d) #1 failed: %v", id, err)
		}
		if !bytes.Equal(got1, expected[id]) {
			t.Fatalf("Read(%d) #1 mismatch: got %q want %q", id, got1, expected[id])
		}
		if len(tr1.LevelLeaves) != 4 {
			t.Fatalf("expected 4 recursive level traces, got %d", len(tr1.LevelLeaves))
		}
		got2, _, err := roram.Read(id)
		if err != nil {
			t.Fatalf("Read(%d) #2 failed: %v", id, err)
		}
		if !bytes.Equal(got2, expected[id]) {
			t.Fatalf("Read(%d) #2 mismatch", id)
		}
	}

	stats := roram.Stats()
	if stats.TotalBucketEvictions == 0 || stats.StashHighWatermark <= 0 {
		t.Fatalf("expected positive TotalBucketEvictions and StashHighWatermark, got %+v", stats)
	}

	// Verify root bucket ciphertext changes on every access (fresh 96-bit GCM nonce)
	rootBefore, err := roram.ServerBucketCiphertext(3, 1)
	if err != nil {
		t.Fatalf("ServerBucketCiphertext: %v", err)
	}
	if _, _, err := roram.Read(0); err != nil {
		t.Fatalf("Read(0): %v", err)
	}
	rootAfter, err := roram.ServerBucketCiphertext(3, 1)
	if err != nil {
		t.Fatalf("ServerBucketCiphertext after: %v", err)
	}
	if bytes.Equal(rootBefore, rootAfter) {
		t.Fatalf("expected root bucket ciphertext and nonce to refresh on eviction")
	}

	// Active adversary Test 1: Swapping two valid server bucket ciphertexts must fail AAD check!
	roramSwap, err := NewRecursivePathORAM(16, 32, 4, 4, 4, masterKey)
	if err != nil {
		t.Fatalf("NewRecursivePathORAM swap: %v", err)
	}
	// Node 1 (root) is guaranteed to be read on every path access; swap node 1 with node 2 or 3.
	if err := roramSwap.SwapServerBuckets(roramSwap.RecursionDepth()-1, 1, 2); err != nil {
		t.Fatalf("SwapServerBuckets: %v", err)
	}
	if _, _, err := roramSwap.Read(0); err != ErrBucketAuthenticationFailed {
		t.Fatalf("expected ErrBucketAuthenticationFailed on swapped server buckets, got %v", err)
	}

	// Active adversary Test 2: Flipping 1 bit in root server bucket ciphertext must fail AES-256-GCM tag!
	if err := roram.TamperServerBucketByte(3, 1, 20); err != nil {
		t.Fatalf("TamperServerBucketByte: %v", err)
	}
	if _, _, err := roram.Read(0); err != ErrBucketAuthenticationFailed {
		t.Fatalf("expected ErrBucketAuthenticationFailed on bit-flipped bucket ciphertext, got %v", err)
	}
}

func TestAuditORAMIndistinguishabilityHotKeyVsSequentialScan(t *testing.T) {
	rep, err := AuditORAMIndistinguishability(32, 1000, 0.22)
	if err != nil {
		t.Fatalf("AuditORAMIndistinguishability failed: %v", err)
	}
	if !rep.Indistinguishable {
		t.Fatalf("expected RecursivePathORAM transcripts to be statistically indistinguishable: %+v", rep)
	}
	if rep.TotalVariationDistance >= rep.TVDThreshold {
		t.Fatalf("TVD %.4f exceeded threshold %.4f", rep.TotalVariationDistance, rep.TVDThreshold)
	}
	if rep.TotalVariationDistance >= rep.UnprotectedBaselineTVD*0.3 {
		t.Fatalf("expected dramatic TVD reduction vs unprotected baseline (%.4f vs %.4f)", rep.TotalVariationDistance, rep.UnprotectedBaselineTVD)
	}
	if rep.PlaintextLeakMatches != 0 || rep.NonceCollisions != 0 {
		t.Fatalf("expected zero plaintext leakage and zero nonce collisions, got leaks=%d collisions=%d", rep.PlaintextLeakMatches, rep.NonceCollisions)
	}
}

func BenchmarkRecursivePathORAMAccess256(b *testing.B) {
	roram, err := NewRecursivePathORAM(256, 64, 4, 4, 4, nil)
	if err != nil {
		b.Fatal(err)
	}
	payload := make([]byte, 64)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := roram.Access(i&1 == 0, i&255, payload); err != nil {
			b.Fatal(err)
		}
	}
}
