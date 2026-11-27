package tsdb

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTSDBDurableWALTornTailRecoveryCheckpointLockFencingAndMidLogBitrot(t *testing.T) {
	dir := t.TempDir()
	baseTS := int64(1700000000000)

	eng, err := OpenEngine(Options{
		ChunkSize:  16,
		WALDir:     dir,
		SyncPolicy: SyncAlways,
	})
	if err != nil {
		t.Fatalf("OpenEngine initial: %v", err)
	}

	// 1. Single-writer directory lock fencing must reject concurrent OpenEngine on same WALDir
	if _, lockErr := OpenEngine(Options{WALDir: dir}); !errors.Is(lockErr, ErrWALDirLocked) {
		_ = eng.Close()
		t.Fatalf("expected ErrWALDirLocked on second concurrent writer, got %v", lockErr)
	}

	for i := int64(0); i < 40; i++ {
		if err := eng.Ingest("cpu_usage_pct", map[string]string{"host": "srv-1", "zone": "us-east"}, baseTS+i*1000, 40.0+float64(i)); err != nil {
			t.Fatalf("Ingest(%d): %v", i, err)
		}
	}

	// 2. Atomic Gorilla block checkpoint + post-checkpoint delta sample + retention compaction
	if err := eng.Checkpoint(); err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}
	if err := eng.Ingest("cpu_usage_pct", map[string]string{"host": "srv-1", "zone": "us-east"}, baseTS+40_000, 99.5); err != nil {
		t.Fatalf("post-checkpoint Ingest: %v", err)
	}
	if dropped := eng.CompactRetention(baseTS + 10_000); dropped != 10 {
		t.Fatalf("expected 10 samples dropped by CompactRetention, got %d", dropped)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("eng.Close: %v", err)
	}

	// 3. Simulate torn crash tail at EOF of tsdb.wal (5 partial garbage bytes)
	walPath := filepath.Join(dir, "tsdb.wal")
	f, err := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatalf("open wal for torn tail: %v", err)
	}
	_, _ = f.Write([]byte{0x00, 0x00, 0x00, 0x15, 0xDE})
	_ = f.Close()

	inspBefore, err := InspectWALDir(dir)
	if err != nil {
		t.Fatalf("InspectWALDir with torn tail: %v", err)
	}
	if !inspBefore.SnapshotExists || !inspBefore.WALExists || inspBefore.WALTornTailBytes != 5 || !inspBefore.CRC32CValid {
		t.Fatalf("unexpected InspectWALDir report before recovery: %+v", inspBefore)
	}

	// 4. Reopen -> recovers checkpoint + post-checkpoint WAL + retention + truncates torn tail
	eng2, err := OpenEngine(Options{
		ChunkSize:  16,
		WALDir:     dir,
		SyncPolicy: SyncAlways,
	})
	if err != nil {
		t.Fatalf("OpenEngine recovery: %v", err)
	}
	st2 := eng2.DetailedStats()
	if st2.WALTornBytesTrimmed != 5 {
		_ = eng2.Close()
		t.Fatalf("expected WALTornBytesTrimmed=5, got %+v", st2)
	}
	vec, err := eng2.QueryInstant(`cpu_usage_pct{host="srv-1",zone="us-east"}`, baseTS+40_000)
	if err != nil || len(vec) != 1 || math.Abs(vec[0].Value-99.5) > 1e-9 {
		_ = eng2.Close()
		t.Fatalf("expected recovered latest value 99.5, got %+v err=%v", vec, err)
	}
	// Verify samples < baseTS+10_000 stayed compacted after WAL replay
	mat, err := eng2.QueryRange(`cpu_usage_pct{host="srv-1"}`, baseTS+5_000, baseTS+5_000, 1000)
	if err != nil || len(mat) != 0 {
		_ = eng2.Close()
		t.Fatalf("expected compacted early samples to remain absent after WAL replay, got %+v err=%v", mat, err)
	}
	_ = eng2.Close()

	// 5. Mid-file WAL corruption (followed by another frame) must NOT be masked as torn tail
	rawWAL, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatalf("ReadFile wal: %v", err)
	}
	if len(rawWAL) > 20 {
		rawWAL[16] ^= 0xFF // Corrupt first record while later records follow
		if err := os.WriteFile(walPath, rawWAL, 0o644); err != nil {
			t.Fatalf("WriteFile corrupted wal: %v", err)
		}
		if _, corruptErr := OpenEngine(Options{WALDir: dir}); !errors.Is(corruptErr, ErrCorruptWAL) {
			t.Fatalf("expected ErrCorruptWAL on mid-file bitrot, got %v", corruptErr)
		}
	}
}

func TestTSDBBoundsQuantilePromQLAndStandaloneHTTPHandler(t *testing.T) {
	eng := NewEngineWithOptions(Options{
		ChunkSize:          32,
		MaxSeries:          3,
		MaxSamplesPerQuery: 50,
	})
	defer eng.Close()

	srv := httptest.NewServer(eng.HTTPHandler())
	defer srv.Close()

	baseTS := int64(1700001000000)
	batch := make([]BatchSample, 0, 20)
	for i := 1; i <= 20; i++ {
		batch = append(batch, BatchSample{
			Metric:      "rpc_latency_ms",
			Labels:      map[string]string{"service": "checkout", "env": "prod"},
			TimestampMs: baseTS + int64(i)*1000,
			Value:       float64(i * 10), // 10..200 ms
		})
	}
	bodyBytes, _ := json.Marshal(map[string]any{"samples": batch})
	resp, err := http.Post(srv.URL+"/write", "application/json", bytes.NewReader(bodyBytes))
	if err != nil {
		t.Fatalf("POST /write batch: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on batch write, got %d", resp.StatusCode)
	}

	// Fill remaining 2 series slots (total MaxSeries = 3), then verify 4th distinct series returns 429 Too Many Requests
	for _, svc := range []string{"auth", "search"} {
		b, _ := json.Marshal(BatchSample{
			Metric:      "rpc_latency_ms",
			Labels:      map[string]string{"service": svc, "env": "prod"},
			TimestampMs: baseTS + 20_000,
			Value:       42,
		})
		r, pErr := http.Post(srv.URL+"/write", "application/json", bytes.NewReader(b))
		if pErr != nil || r.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK for %s, got err=%v", svc, pErr)
		}
		r.Body.Close()
	}
	overCap, _ := json.Marshal(BatchSample{
		Metric:      "rpc_latency_ms",
		Labels:      map[string]string{"service": "fourth-service", "env": "prod"},
		TimestampMs: baseTS + 20_000,
		Value:       99,
	})
	resp429, err := http.Post(srv.URL+"/write", "application/json", bytes.NewReader(overCap))
	if err != nil {
		t.Fatalf("POST /write over-cap: %v", err)
	}
	resp429.Body.Close()
	if resp429.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 Too Many Requests when MaxSeries=3 exceeded, got %d", resp429.StatusCode)
	}

	// Verify quantile_over_time(0.95, ...) and stddev_over_time(...)
	qVec, err := eng.QueryInstant(`quantile_over_time(0.95, rpc_latency_ms{service="checkout",env="prod"}[1m])`, baseTS+20_000)
	if err != nil || len(qVec) != 1 || qVec[0].Value < 190.0 {
		t.Fatalf("expected p95 latency >= 190ms, got %+v err=%v", qVec, err)
	}
	sdVec, err := eng.QueryInstant(`stddev_over_time(rpc_latency_ms{service="checkout",env="prod"}[1m])`, baseTS+20_000)
	if err != nil || len(sdVec) != 1 || sdVec[0].Value <= 0 {
		t.Fatalf("expected positive stddev_over_time, got %+v err=%v", sdVec, err)
	}

	// Verify Prometheus exposition endpoint (/metrics)
	mResp, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatalf("GET /metrics: %v", err)
	}
	var expBuf bytes.Buffer
	_, _ = expBuf.ReadFrom(mResp.Body)
	mResp.Body.Close()
	if !strings.Contains(expBuf.String(), `rpc_latency_ms{env="prod",service="checkout"} 200`) {
		t.Fatalf("expected latest sample 200 in /metrics output, got:\n%s", expBuf.String())
	}

	// Exceed MaxSamplesPerQuery (50) on checkout series -> verify 422 Unprocessable Entity on /api/v1/query
	for i := 21; i <= 70; i++ {
		if err := eng.Ingest("rpc_latency_ms", map[string]string{"service": "checkout", "env": "prod"}, baseTS+int64(i)*1000, float64(i)); err != nil {
			t.Fatalf("Ingest(%d): %v", i, err)
		}
	}
	qResp, err := http.Get(srv.URL + `/api/v1/query?query=avg_over_time(rpc_latency_ms{service="checkout"}[5m])&time_ms=1700001070000`)
	if err != nil {
		t.Fatalf("GET /api/v1/query over-budget: %v", err)
	}
	qResp.Body.Close()
	if qResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 Unprocessable Entity when MaxSamplesPerQuery exceeded, got %d", qResp.StatusCode)
	}
}
