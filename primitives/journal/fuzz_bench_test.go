package journal

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync/atomic"
	"testing"
	"time"
)

func FuzzFrameDecoderAndRecovery(f *testing.F) {
	hdr := encodeSegmentHeader(1, 1)
	validFrame, _ := encodeRecordFrame(frameSpec{
		seq:        1,
		timestamp:  time.Unix(1700000000, 0).UTC(),
		kind:       "fuzz.event",
		key:        []byte("k1"),
		headersRaw: []byte{0, 1, 0, 3, 'e', 'n', 'v', 0, 4, 'p', 'r', 'o', 'd'},
		payload:    []byte("hello-durable-journal"),
		batchID:    0,
		batchIndex: 0,
		batchCount: 1,
	})
	seedSeg := append([]byte{}, hdr[:]...)
	seedSeg = append(seedSeg, validFrame...)

	f.Add(seedSeg)
	f.Add(seedSeg[:len(seedSeg)-5])
	f.Add(hdr[:])
	f.Add([]byte("RGOJNL01corrupt"))
	f.Add([]byte("RGRC\x01\x00\x00\x04"))

	limits := frameLimits{
		maxRecordBytes:  4096,
		maxKeyBytes:     256,
		maxKindBytes:    64,
		maxHeadersBytes: 512,
		maxHeaderCount:  16,
	}

	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 32768 {
			raw = raw[:32768]
		}
		// 1. Direct frame header parser fuzzing (must never panic or allocate body buffers).
		_, _, _ = parseAndValidateFrameHeader(raw, 1, SegmentHeaderSize, limits)

		// 2. Full segment scanner fuzzing on a bounded temporary file.
		tmpDir := t.TempDir()
		segPath := filepath.Join(tmpDir, "seg-00000000000000000001.jnl")
		if err := os.WriteFile(segPath, raw, 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		_, _ = scanSegmentFile(segPath, 1, 1, 0, true, limits)
		_, _ = scanSegmentFile(segPath, 1, 1, 1, false, limits)
	})
}

func FuzzHeadersCodec(f *testing.F) {
	seed, _ := encodeHeaders(map[string]string{"tenant": "acme", "trace": "123"}, 16, 1024)
	f.Add(seed)
	f.Add([]byte{0, 0})
	f.Add([]byte{0, 2, 0, 1, 'a', 0, 1, 'b'})

	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 4096 {
			raw = raw[:4096]
		}
		decoded, err := decodeHeaders(raw, 16)
		if err != nil {
			return
		}
		reencoded, err := encodeHeaders(decoded, 16, 4096)
		if err != nil {
			return
		}
		roundTrip, err := decodeHeaders(reencoded, 16)
		if err != nil {
			t.Fatalf("round-trip decodeHeaders failed: %v", err)
		}
		if len(roundTrip) != len(decoded) {
			t.Fatalf("round-trip header count mismatch: %d != %d", len(roundTrip), len(decoded))
		}
		for k, v := range decoded {
			if roundTrip[k] != v {
				t.Fatalf("round-trip header %q value mismatch: %q != %q", k, roundTrip[k], v)
			}
		}
	})
}

func reportLatencyPercentiles(b *testing.B, samples []int64) {
	if len(samples) == 0 {
		return
	}
	cp := make([]int64, len(samples))
	copy(cp, samples)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	p50 := cp[len(cp)*50/100]
	p95 := cp[len(cp)*95/100]
	p99 := cp[len(cp)*99/100]
	b.ReportMetric(float64(p50)/1000.0, "p50_us")
	b.ReportMetric(float64(p95)/1000.0, "p95_us")
	b.ReportMetric(float64(p99)/1000.0, "p99_us")
}

func benchmarkAppendSingle(b *testing.B, payloadBytes int, policy DurabilityPolicy) {
	dir := b.TempDir()
	ctx := context.Background()
	j, err := Open(dir, Options{
		DurabilityPolicy: policy,
		MaxSegmentBytes:  64 * 1024 * 1024,
	})
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer j.Close()

	payload := make([]byte, payloadBytes)
	for i := range payload {
		payload[i] = byte('a' + (i % 26))
	}
	entry := Entry{
		Kind:    "bench.record",
		Key:     []byte("bench-key-01"),
		Payload: payload,
	}

	b.ReportAllocs()
	b.SetBytes(int64(payloadBytes))
	samples := make([]int64, 0, b.N)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		t0 := time.Now()
		if _, err := j.Append(ctx, entry); err != nil {
			b.Fatalf("Append: %v", err)
		}
		samples = append(samples, time.Since(t0).Nanoseconds())
	}
	b.StopTimer()
	reportLatencyPercentiles(b, samples)
}

func BenchmarkAppend_128B_SyncEveryAppend(b *testing.B) {
	benchmarkAppendSingle(b, 128, DurabilitySyncEveryAppend)
}

func BenchmarkAppend_4KiB_SyncEveryAppend(b *testing.B) {
	benchmarkAppendSingle(b, 4096, DurabilitySyncEveryAppend)
}

func BenchmarkAppend_64KiB_SyncEveryAppend(b *testing.B) {
	benchmarkAppendSingle(b, 65536, DurabilitySyncEveryAppend)
}

func BenchmarkAppend_128B_SyncOnDemand(b *testing.B) {
	benchmarkAppendSingle(b, 128, DurabilitySyncOnDemand)
}

func BenchmarkAppend_4KiB_SyncOnDemand(b *testing.B) {
	benchmarkAppendSingle(b, 4096, DurabilitySyncOnDemand)
}

func BenchmarkAppend_128B_SyncBatch_Concurrent16(b *testing.B) {
	dir := b.TempDir()
	ctx := context.Background()
	j, err := Open(dir, Options{
		DurabilityPolicy:    DurabilitySyncBatch,
		BatchSyncMaxDelay:   500 * time.Microsecond,
		BatchSyncMaxRecords: 64,
		MaxSegmentBytes:     64 * 1024 * 1024,
	})
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer j.Close()

	payload := make([]byte, 128)
	entry := Entry{Kind: "bench.concurrent", Key: []byte("k"), Payload: payload}

	b.ReportAllocs()
	b.SetBytes(128)
	b.SetParallelism(16)
	var errCount atomic.Int64
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := j.Append(ctx, entry); err != nil {
				errCount.Add(1)
			}
		}
	})
	b.StopTimer()
	if errCount.Load() > 0 {
		b.Fatalf("encountered %d errors during parallel benchmark", errCount.Load())
	}
}

func BenchmarkAppendBatch_16x128B_SyncEveryAppend(b *testing.B) {
	dir := b.TempDir()
	ctx := context.Background()
	j, err := Open(dir, Options{
		DurabilityPolicy: DurabilitySyncEveryAppend,
		MaxSegmentBytes:  64 * 1024 * 1024,
	})
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer j.Close()

	batch := make([]Entry, 16)
	for i := range batch {
		batch[i] = Entry{
			Kind:    "bench.batch",
			Key:     []byte(fmt.Sprintf("k-%d", i)),
			Payload: make([]byte, 128),
		}
	}

	b.ReportAllocs()
	b.SetBytes(16 * 128)
	samples := make([]int64, 0, b.N)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		t0 := time.Now()
		if _, err := j.AppendBatch(ctx, batch); err != nil {
			b.Fatalf("AppendBatch: %v", err)
		}
		samples = append(samples, time.Since(t0).Nanoseconds())
	}
	b.StopTimer()
	reportLatencyPercentiles(b, samples)
}

func BenchmarkReplay_4KiB(b *testing.B) {
	dir := b.TempDir()
	ctx := context.Background()
	j, err := Open(dir, Options{
		DurabilityPolicy: DurabilitySyncOnDemand,
		MaxSegmentBytes:  64 * 1024 * 1024,
	})
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer j.Close()

	const recordCount = 500
	payload := make([]byte, 4096)
	for i := 0; i < recordCount; i++ {
		if _, err := j.AppendBytes(ctx, payload); err != nil {
			b.Fatalf("Append: %v", err)
		}
	}
	if _, err := j.Sync(ctx); err != nil {
		b.Fatalf("Sync: %v", err)
	}

	b.ReportAllocs()
	b.SetBytes(int64(recordCount * 4096))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := j.Replay(ctx, 1, func(r Record) error {
			return nil
		})
		if err != nil {
			b.Fatalf("Replay: %v", err)
		}
	}
}

func BenchmarkStartupRecovery_1000Records(b *testing.B) {
	dir := b.TempDir()
	ctx := context.Background()
	j, err := Open(dir, Options{
		DurabilityPolicy:  DurabilitySyncOnDemand,
		MaxSegmentRecords: 250,
	})
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	payload := make([]byte, 512)
	for i := 0; i < 1000; i++ {
		if _, err := j.AppendBytes(ctx, payload); err != nil {
			b.Fatalf("Append: %v", err)
		}
	}
	if err := j.Close(); err != nil {
		b.Fatalf("Close: %v", err)
	}

	b.ReportAllocs()
	samples := make([]int64, 0, b.N)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		t0 := time.Now()
		jr, err := Open(dir, Options{DurabilityPolicy: DurabilitySyncOnDemand})
		if err != nil {
			b.Fatalf("Open recovery: %v", err)
		}
		samples = append(samples, time.Since(t0).Nanoseconds())
		_ = jr.Close()
	}
	b.StopTimer()
	reportLatencyPercentiles(b, samples)
}
