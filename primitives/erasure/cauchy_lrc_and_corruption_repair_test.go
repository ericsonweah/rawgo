package erasure

import (
	"bytes"
	"testing"
)

func TestErasureVersionV020(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version == \"v0.2.0\", got %q", Version)
	}
}

func cloneShardMatrix(src [][]byte) [][]byte {
	out := make([][]byte, len(src))
	for i, s := range src {
		cp := make([]byte, len(s))
		copy(cp, s)
		out[i] = cp
	}
	return out
}

func makeDeterministicDataShards(k, total, shardSize int) [][]byte {
	shards := make([][]byte, total)
	for i := 0; i < total; i++ {
		shards[i] = make([]byte, shardSize)
	}
	for d := 0; d < k; d++ {
		for b := 0; b < shardSize; b++ {
			shards[d][b] = byte((d*37 + b*13 + 7) & 0xFF)
		}
	}
	return shards
}

func TestCauchyRSCodecMDSEncodeReconstructDataOnlyAndZeroAllocs(t *testing.T) {
	codec, err := NewCauchyRSCodec(8, 4)
	if err != nil {
		t.Fatalf("NewCauchyRSCodec(8, 4) failed: %v", err)
	}

	const shardSize = 4096
	orig := makeDeterministicDataShards(8, 12, shardSize)
	if err := codec.EncodeShards(orig); err != nil {
		t.Fatalf("EncodeShards failed: %v", err)
	}

	// 1. Verify 0 allocs/op on pre-allocated shards for EncodeShards, ReconstructDataOnly, and ReconstructMissingShards!
	work := cloneShardMatrix(orig)
	encAllocs := testing.AllocsPerRun(20, func() {
		if err := codec.EncodeShards(work); err != nil {
			t.Fatal(err)
		}
	})
	if encAllocs != 0 {
		t.Fatalf("expected 0 allocs/op for EncodeShards, got %.1f", encAllocs)
	}

	present := []bool{false, true, false, true, true, false, true, true, false, true, true, true}
	dataOnlyAllocs := testing.AllocsPerRun(20, func() {
		clear(work[0])
		clear(work[2])
		clear(work[5])
		fillSentinel(work[8], 0xAA)
		if err := codec.ReconstructDataOnly(work, present); err != nil {
			t.Fatal(err)
		}
	})
	if dataOnlyAllocs != 0 {
		t.Fatalf("expected 0 allocs/op for ReconstructDataOnly, got %.1f", dataOnlyAllocs)
	}
	// Verify data shards 0..7 match bit-for-bit AND missing parity shard 8 was NOT regenerated!
	for d := 0; d < 8; d++ {
		if !bytes.Equal(work[d], orig[d]) {
			t.Fatalf("ReconstructDataOnly mismatch on data shard %d", d)
		}
	}
	for _, b := range work[8] {
		if b != 0xAA {
			t.Fatalf("expected ReconstructDataOnly to skip parity regeneration on shard 8")
		}
	}

	fullRecAllocs := testing.AllocsPerRun(20, func() {
		clear(work[0])
		clear(work[2])
		clear(work[5])
		clear(work[8])
		if err := codec.ReconstructMissingShards(work, present); err != nil {
			t.Fatal(err)
		}
	})
	if fullRecAllocs != 0 {
		t.Fatalf("expected 0 allocs/op for ReconstructMissingShards, got %.1f", fullRecAllocs)
	}
	for i := 0; i < 12; i++ {
		if !bytes.Equal(work[i], orig[i]) {
			t.Fatalf("ReconstructMissingShards mismatch on shard %d", i)
		}
	}
}

func fillSentinel(buf []byte, v byte) {
	for i := range buf {
		buf[i] = v
	}
}

func TestAzureLRCCodecLocalReadAmplificationAndAllGPlus1Failures(t *testing.T) {
	// 1. Verify O(k/l) single-failure read amplification on LRC(12, 3, 2):
	//    k=12 data shards partitioned into l=3 local groups of size 4 + g=2 global parities (17 shards total).
	lrc12, err := NewLRCCodec(12, 3, 2)
	if err != nil {
		t.Fatalf("NewLRCCodec(12, 3, 2) failed: %v", err)
	}
	orig12 := makeDeterministicDataShards(12, lrc12.TotalShards(), 1024)
	if err := lrc12.EncodeShards(orig12); err != nil {
		t.Fatalf("LRC EncodeShards failed: %v", err)
	}

	// Test single-shard local repair across EVERY data shard (0..11) and EVERY local parity shard (12..14):
	// each repair MUST read ONLY k/l = 4 shards instead of 12!
	for idx := 0; idx < 12+3; idx++ {
		damaged := cloneShardMatrix(orig12)
		clear(damaged[idx])
		reads, err := lrc12.RepairSingleShardLocal(damaged, idx)
		if err != nil {
			t.Fatalf("RepairSingleShardLocal(%d) failed: %v", idx, err)
		}
		if len(reads) != 4 {
			t.Fatalf("expected O(k/l)=4 shards read for failed shard %d, got %d (%v)", idx, len(reads), reads)
		}
		if !bytes.Equal(damaged[idx], orig12[idx]) {
			t.Fatalf("single-shard local repair mismatch at shard %d", idx)
		}
	}

	// 2. Exhaustively verify ALL C(10, 3) = 120 arbitrary (g + 1 = 3)-failure combinations on LRC(6, 2, 2)!
	//    Includes worst-case where all 3 data shards in local group G_0={0,1,2} or G_1={3,4,5} fail simultaneously!
	lrc6, err := NewLRCCodec(6, 2, 2)
	if err != nil {
		t.Fatalf("NewLRCCodec(6, 2, 2) failed: %v", err)
	}
	orig6 := makeDeterministicDataShards(6, lrc6.TotalShards(), 512)
	if err := lrc6.EncodeShards(orig6); err != nil {
		t.Fatalf("LRC(6,2,2) EncodeShards failed: %v", err)
	}

	total := lrc6.TotalShards() // 10
	combos := 0
	for a := 0; a < total; a++ {
		for b := a + 1; b < total; b++ {
			for c := b + 1; c < total; c++ {
				damaged := cloneShardMatrix(orig6)
				present := make([]bool, total)
				for s := range present {
					present[s] = true
				}
				present[a], present[b], present[c] = false, false, false
				clear(damaged[a])
				clear(damaged[b])
				clear(damaged[c])

				if err := lrc6.ReconstructShards(damaged, present); err != nil {
					t.Fatalf("LRC(6,2,2) failed on 3-erasure pattern (%d,%d,%d): %v", a, b, c, err)
				}
				for s := 0; s < total; s++ {
					if !bytes.Equal(damaged[s], orig6[s]) {
						t.Fatalf("LRC(6,2,2) mismatch at shard %d for pattern (%d,%d,%d)", s, a, b, c)
					}
				}
				combos++
			}
		}
	}
	if combos != 120 {
		t.Fatalf("expected 120 3-failure combinations tested, got %d", combos)
	}
}

func TestScrubAndLocateCorruptedShardBlindSyndromeAndIntegritySeals(t *testing.T) {
	// 1. CauchyRSCodec(6, 3): test UNANNOUNCED silent bit-rot in EVERY shard 0..8 with seals == nil
	//    (pure GF(2^8) Cauchy syndrome localization + exact error repair)!
	rs, err := NewCauchyRSCodec(6, 3)
	if err != nil {
		t.Fatalf("NewCauchyRSCodec failed: %v", err)
	}
	origRS := makeDeterministicDataShards(6, 9, 1024)
	if err := rs.EncodeShards(origRS); err != nil {
		t.Fatalf("EncodeShards failed: %v", err)
	}

	// Healthy scrub check
	healthyRep, err := ScrubAndLocateCorruptedShard(rs, origRS, nil)
	if err != nil || !healthyRep.Healthy || healthyRep.SilentCorruptionFound {
		t.Fatalf("expected healthy stripe report, got %+v (err=%v)", healthyRep, err)
	}

	for target := 0; target < 9; target++ {
		rotted := cloneShardMatrix(origRS)
		// Silently flip multiple bytes inside target shard without updating any metadata!
		rotted[target][0] ^= 0x5A
		rotted[target][317] ^= 0xC3
		rotted[target][1023] ^= 0x81

		rep, err := ScrubAndLocateCorruptedShard(rs, rotted, nil)
		if err != nil {
			t.Fatalf("blind syndrome scrub failed for shard %d: %v", target, err)
		}
		if !rep.SilentCorruptionFound || !rep.LocatedViaSyndrome || !rep.Repaired || !rep.PostRepairVerified {
			t.Fatalf("unexpected audit report for shard %d: %+v", target, rep)
		}
		if len(rep.CorruptedShardIndices) != 1 || rep.CorruptedShardIndices[0] != target {
			t.Fatalf("expected syndrome to pinpoint shard %d, got %v", target, rep.CorruptedShardIndices)
		}
		if !bytes.Equal(rotted[target], origRS[target]) {
			t.Fatalf("repaired shard %d does not match original!", target)
		}
	}

	// 2. Multi-shard silent bit-rot (3 simultaneous silently corrupted shards) repaired via CRC32C + SHA-256 seals!
	seals := ComputeStripeSeals(origRS)
	multiRotted := cloneShardMatrix(origRS)
	multiRotted[1][10] ^= 0xFF
	multiRotted[4][99] ^= 0x33
	multiRotted[7][512] ^= 0x7E

	multiRep, err := rs.ScrubAndLocateCorruptedShard(multiRotted, seals)
	if err != nil {
		t.Fatalf("seal+syndrome multi-shard scrub failed: %v", err)
	}
	if !multiRep.Repaired || !multiRep.PostRepairVerified || !multiRep.LocatedViaSeal || len(multiRep.CorruptedShardIndices) != 3 {
		t.Fatalf("unexpected multi-shard repair report: %+v", multiRep)
	}
	for i := 0; i < 9; i++ {
		if !bytes.Equal(multiRotted[i], origRS[i]) || !seals[i].Verify(multiRotted[i]) {
			t.Fatalf("post-repair verification failed on shard %d", i)
		}
	}

	// 3. LRCCodec(6, 2, 2): test pure blind syndrome localization across EVERY shard 0..9!
	lrc, _ := NewLRCCodec(6, 2, 2)
	origLRC := makeDeterministicDataShards(6, 10, 512)
	_ = lrc.EncodeShards(origLRC)
	for target := 0; target < 10; target++ {
		rotted := cloneShardMatrix(origLRC)
		rotted[target][17] ^= 0xA5
		rotted[target][255] ^= 0x1F

		rep, err := lrc.ScrubAndLocateCorruptedShard(rotted, nil)
		if err != nil {
			t.Fatalf("LRC blind syndrome scrub failed on shard %d: %v", target, err)
		}
		if !rep.Repaired || !rep.PostRepairVerified || len(rep.CorruptedShardIndices) != 1 || rep.CorruptedShardIndices[0] != target {
			t.Fatalf("expected LRC syndrome to locate and repair shard %d, got %+v", target, rep)
		}
		if !bytes.Equal(rotted[target], origLRC[target]) {
			t.Fatalf("LRC repaired shard %d mismatch", target)
		}
	}
}

func BenchmarkCauchyRSAndLRCCodecZeroAlloc(b *testing.B) {
	const shardSize = 16 * 1024 // 16 KiB per shard (128 KiB stripe for k=8)
	rs, _ := NewCauchyRSCodec(8, 4)
	shards := makeDeterministicDataShards(8, 12, shardSize)
	_ = rs.EncodeShards(shards)
	present := []bool{false, true, false, true, true, true, true, true, false, true, true, true}

	b.Run("CauchyRS_EncodeShards_8x4_16KiB", func(b *testing.B) {
		b.SetBytes(int64(8 * shardSize))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := rs.EncodeShards(shards); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("CauchyRS_ReconstructDataOnly_8x4_16KiB", func(b *testing.B) {
		b.SetBytes(int64(8 * shardSize))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := rs.ReconstructDataOnly(shards, present); err != nil {
				b.Fatal(err)
			}
		}
	})

	lrc, _ := NewLRCCodec(12, 3, 2)
	lrcShards := makeDeterministicDataShards(12, 17, shardSize)
	_ = lrc.EncodeShards(lrcShards)

	b.Run("AzureLRC_RepairSingleShardLocal_12_3_2_16KiB", func(b *testing.B) {
		b.SetBytes(int64(shardSize))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := lrc.RepairSingleShardLocal(lrcShards, 2); err != nil {
				b.Fatal(err)
			}
		}
	})
}
