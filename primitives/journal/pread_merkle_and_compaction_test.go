package journal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

func findFirstSegFile(t testing.TB, dir string) string {
	t.Helper()
	segDir := filepath.Join(dir, "segments")
	entries, err := os.ReadDir(segDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	var segs []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".jnl") {
			segs = append(segs, filepath.Join(segDir, e.Name()))
		}
	}
	sort.Strings(segs)
	if len(segs) == 0 {
		t.Fatalf("no .jnl files found in %s", segDir)
	}
	return segs[0]
}

func TestIndexedSegmentReaderConcurrentPreadAndMerkleChain(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "j")
	j, err := Open(dir, Options{
		DurabilityPolicy: DurabilitySyncOnDemand,
		MaxSegmentBytes:  4 << 20,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	const total = 240
	for i := 1; i <= total; i++ {
		_, err := j.Append(ctx, Entry{
			Kind:    "order.event",
			Key:     []byte(fmt.Sprintf("ord-%d", i%25)),
			Payload: []byte(fmt.Sprintf(`{"seq_idx":%d}`, i)),
		})
		if err != nil {
			t.Fatalf("Append(%d): %v", i, err)
		}
	}
	if _, err := j.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	_ = j.Close()

	segPath := findFirstSegFile(t, dir)
	ir, err := OpenIndexedSegmentReader(segPath, 8)
	if err != nil {
		t.Fatalf("OpenIndexedSegmentReader: %v", err)
	}
	defer func() { _ = ir.Close() }()

	if ir.RecordCount() != total {
		t.Fatalf("RecordCount = %d, want %d", ir.RecordCount(), total)
	}

	// 16 concurrent goroutines hammering ReadRecordAtSeq over pread
	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for g := 0; g < 16; g++ {
		gid := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := 0; k < 50; k++ {
				target := uint64(((gid*50 + k) % total) + 1)
				rec, rErr := ir.ReadRecordAtSeq(target)
				if rErr != nil {
					errCh <- rErr
					return
				}
				want := []byte(fmt.Sprintf(`{"seq_idx":%d}`, target))
				if rec.Seq != target || !bytes.Equal(rec.Payload, want) {
					errCh <- fmt.Errorf("mismatch at seq %d: got %q", target, rec.Payload)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}

	// Merkle sealing, inclusion proof, tampering detection & chain verification
	allRecs, err := ir.ReadRange(1, total)
	if err != nil || len(allRecs) != total {
		t.Fatalf("ReadRange: len=%d err=%v", len(allRecs), err)
	}
	seal1 := SealSegmentMerkle(1, allRecs[:120], [32]byte{})
	seal2 := SealSegmentMerkle(2, allRecs[120:], seal1.ChainHash)

	if err := VerifySegmentMerkleChain([]SegmentMerkleSeal{seal1, seal2}); err != nil {
		t.Fatalf("VerifySegmentMerkleChain valid: %v", err)
	}
	proof, err := seal1.InclusionProof(73)
	if err != nil {
		t.Fatalf("InclusionProof: %v", err)
	}
	if err := VerifyRecordInclusionProof(allRecs[73], proof, seal1.MerkleRoot); err != nil {
		t.Fatalf("VerifyRecordInclusionProof valid: %v", err)
	}

	// Mutating 1 byte of payload must fail inclusion proof!
	tampered := allRecs[73].Clone()
	tampered.Payload[0] ^= 0xFF
	if err := VerifyRecordInclusionProof(tampered, proof, seal1.MerkleRoot); !errors.Is(err, ErrMerkleVerificationFailed) {
		t.Fatalf("expected ErrMerkleVerificationFailed on payload tamper, got %v", err)
	}

	// Dropping or reordering a segment breaks the hash chain!
	if err := VerifySegmentMerkleChain([]SegmentMerkleSeal{seal2}); !errors.Is(err, ErrMerkleVerificationFailed) {
		t.Fatalf("expected ErrMerkleVerificationFailed when segment 1 omitted, got %v", err)
	}

	// Keyed compaction: 240 events across 25 keys -> exactly 25 latest records!
	compacted, stats := CompactKeyedRecords(allRecs, CompactionOptions{PreserveUnkeyed: true})
	if len(compacted) != 25 || stats.SupersededDropped != total-25 {
		t.Fatalf("CompactKeyedRecords: len=%d stats=%+v", len(compacted), stats)
	}
}

func BenchmarkIndexedSegmentReaderConcurrentPread(b *testing.B) {
	ctx := context.Background()
	dir := filepath.Join(b.TempDir(), "jbench")
	j, _ := Open(dir, Options{DurabilityPolicy: DurabilitySyncOnDemand, MaxSegmentBytes: 16 << 20})
	const total = 2000
	for i := 1; i <= total; i++ {
		_, _ = j.Append(ctx, Entry{
			Kind:    "evt",
			Key:     []byte(fmt.Sprintf("k-%d", i%100)),
			Payload: []byte("benchmark-payload-0123456789abcdef"),
		})
	}
	_, _ = j.Sync(ctx)
	_ = j.Close()

	segPath := findFirstSegFile(b, dir)
	ir, err := OpenIndexedSegmentReader(segPath, 16)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = ir.Close() }()

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		seq := uint64(1)
		for pb.Next() {
			target := (seq % total) + 1
			seq++
			if _, err := ir.ReadRecordAtSeq(target); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkSealSegmentMerkle1000Records(b *testing.B) {
	recs := make([]Record, 1000)
	for i := range recs {
		recs[i] = Record{
			Seq:     uint64(i + 1),
			Kind:    "acct.tx",
			Key:     []byte("acct-1"),
			Payload: []byte(`{"delta":100}`),
			CRC:     uint32(i + 1),
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = SealSegmentMerkle(1, recs, [32]byte{})
	}
}
