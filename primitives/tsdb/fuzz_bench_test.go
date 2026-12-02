package tsdb

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// FuzzDecodeGorillaChunk verifies that Gorilla bit-stream decompression never panics
// or OOMs on arbitrary untrusted byte slices and header counts.
func FuzzDecodeGorillaChunk(f *testing.F) {
	validChunk := EncodeGorillaChunk([]Sample{
		{TimestampMs: 1700000000000, Value: 42.5},
		{TimestampMs: 1700000001000, Value: 42.5},
		{TimestampMs: 1700000002005, Value: 99.125},
		{TimestampMs: 1700000002995, Value: -0.0001},
	})
	f.Add(validChunk.Data)
	f.Add([]byte{})
	f.Add([]byte{0x7f, 0xff, 0xff, 0xff, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 2})

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64*1024 {
			return
		}
		ch := GorillaChunk{
			Count:        64,
			MinTimestamp: 0,
			MaxTimestamp: 1 << 60,
			Data:         data,
		}
		_, _ = DecodeGorillaChunk(ch)
		var scratch [8]Sample
		_, _ = decodeGorillaChunkRangeAppend(scratch[:0], ch, 1700000000500, 1700000002500)
	})
}

func BenchmarkTSDBIngestHotSeries(b *testing.B) {
	eng := NewEngineWithOptions(Options{ChunkSize: 4096})
	labels := map[string]string{
		"env":     "prod",
		"region":  "us-east-1",
		"service": "gateway",
		"method":  "GET",
	}
	baseTS := int64(1700000000000)
	if err := eng.Ingest("http_requests_total", labels, baseTS, 1.0); err != nil {
		b.Fatalf("warmup Ingest: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := eng.Ingest("http_requests_total", labels, baseTS+int64(i+1)*1000, float64(i)); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTSDBQueryRangeGorilla(b *testing.B) {
	eng := NewEngineWithOptions(Options{ChunkSize: 64})
	labels := map[string]string{"env": "prod", "service": "api"}
	baseTS := int64(1700000000000)
	for i := 0; i < 640; i++ {
		_ = eng.Ingest("http_requests_total", labels, baseTS+int64(i)*1000, float64(i*5))
	}
	eng.FlushChunks()

	startMs := baseTS + 120_000
	endMs := baseTS + 600_000

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		mat, err := eng.QueryRange(`rate(http_requests_total{env="prod",service="api"}[1m])`, startMs, endMs, 15_000)
		if err != nil || len(mat) != 1 {
			b.Fatalf("QueryRange err=%v len=%d", err, len(mat))
		}
	}
}

func TestTSDBCLISelfTestAndInspect(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("self-test --json exit=%d stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("expected ok:true, got %s", out.String())
	}
}
