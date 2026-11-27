package tsdb

import (
	"math"
	"testing"
)

func TestTSDBGorillaCompressionInvertedPostingsDownsamplingAndPromQL(t *testing.T) {
	// 1. Verify lossless Facebook Gorilla delta-of-delta + XOR float64 chunk compression
	baseTS := int64(1700000000000)
	rawSamples := make([]Sample, 128)
	for i := 0; i < len(rawSamples); i++ {
		jitter := int64((i % 3) - 1) // -1, 0, +1 ms delta-of-delta
		rawSamples[i] = Sample{
			TimestampMs: baseTS + int64(i)*1000 + jitter,
			Value:       100.0 + float64(i%5)*0.25,
		}
	}
	chunk := EncodeGorillaChunk(rawSamples)
	if chunk.CompressionRatio() <= 2.5 {
		t.Fatalf("expected Gorilla compression ratio > 2.5x, got %.2fx", chunk.CompressionRatio())
	}
	decoded, err := DecodeGorillaChunk(chunk)
	if err != nil {
		t.Fatalf("DecodeGorillaChunk failed: %v", err)
	}
	if len(decoded) != len(rawSamples) {
		t.Fatalf("decoded count mismatch: got %d want %d", len(decoded), len(rawSamples))
	}
	for i := range rawSamples {
		if decoded[i].TimestampMs != rawSamples[i].TimestampMs || math.Abs(decoded[i].Value-rawSamples[i].Value) > 1e-12 {
			t.Fatalf("sample[%d] mismatch: got %+v want %+v", i, decoded[i], rawSamples[i])
		}
	}

	// 2. Verify TSDB ingestion, inverted tag postings index, and PromQL rate() + sum() by (service)
	eng := NewEngine()
	for step := int64(0); step <= 6; step++ {
		ts := baseTS + step*10_000 // every 10s over 60s
		_ = eng.Ingest("http_requests_total", map[string]string{"env": "prod", "service": "api", "method": "GET"}, ts, float64(step*100))
		_ = eng.Ingest("http_requests_total", map[string]string{"env": "prod", "service": "api", "method": "POST"}, ts, float64(step*50))
		_ = eng.Ingest("http_requests_total", map[string]string{"env": "prod", "service": "auth", "method": "POST"}, ts, float64(step*20))
	}
	eng.FlushChunks()

	evalTS := baseTS + 60_000
	vec, err := eng.QueryInstant(`sum(rate(http_requests_total{env="prod",method=~"GET|POST"}[1m])) by (service)`, evalTS)
	if err != nil {
		t.Fatalf("QueryInstant failed: %v", err)
	}
	if len(vec) != 2 {
		t.Fatalf("expected 2 grouped services (api, auth), got %+v", vec)
	}
	// api rate = 10 req/s (GET) + 5 req/s (POST) = 15 req/s; auth rate = 2 req/s
	if math.Abs(vec[0].Value-15.0) > 1e-6 || math.Abs(vec[1].Value-2.0) > 1e-6 {
		t.Fatalf("expected [15.0, 2.0] req/s, got [%.4f, %.4f]", vec[0].Value, vec[1].Value)
	}

	// 3. Verify Downsampling & Retention Compaction
	rollups := eng.Downsample("http_requests_total", []LabelMatcher{{Name: "service", Op: MatchEqual, Value: "api"}}, baseTS, evalTS, 30_000)
	if len(rollups) != 2 {
		t.Fatalf("expected 2 series in downsampled rollups, got %d", len(rollups))
	}
	dropped := eng.CompactRetention(baseTS + 30_000)
	if dropped == 0 {
		t.Fatalf("expected CompactRetention to drop old samples before cutoff")
	}
}
