package logger

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func FuzzRedactorAndJSONFraming(f *testing.F) {
	f.Add("user login\nforged=true", "auth", "password", "SuperSecret123!", "username", "alice\r\n\x1b[31m")
	f.Add("Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTYifQ.abc1234567", "headers", "Authorization", "Bearer mySecretToken999", "path", "/api/v1/login")
	f.Add("normal message", "", "api_key", "key-987654321", "note", "invalid\xff\xfesequence\x00null")

	f.Fuzz(func(t *testing.T, msg, groupName, secretKey, secretVal, safeKey, safeVal string) {
		var buf bytes.Buffer
		l, err := New(Config{
			Writer:               &buf,
			Format:               FormatJSON,
			Level:                LevelDebug,
			DedupeAttributes:     true,
			PreventKeyCollisions: true,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		// Ensure secretKey contains a sensitive keyword so we can assert non-leakage.
		effectiveSecretKey := "password_" + secretKey
		target := l
		if groupName != "" {
			target = l.WithGroup(groupName)
		}
		target.Info(msg,
			slog.String(effectiveSecretKey, secretVal),
			slog.String(safeKey, safeVal),
		)
		_ = l.Close(context.Background())

		raw := buf.Bytes()
		lines := bytes.Split(bytes.TrimSuffix(raw, []byte{'\n'}), []byte{'\n'})
		if len(lines) != 1 {
			t.Fatalf("expected exactly 1 JSON line, got %d: %q", len(lines), string(raw))
		}
		var parsed map[string]any
		if err := json.Unmarshal(lines[0], &parsed); err != nil {
			t.Fatalf("invalid JSON emitted: %v\nline: %s", err, string(lines[0]))
		}
		// If secretVal is at least 6 chars and not contained in safe inputs or standard JSON keys,
		// verify it never appears in the output.
		if len(secretVal) >= 6 &&
			!strings.Contains(DefaultRedactedMask, secretVal) &&
			!strings.Contains(msg, secretVal) &&
			!strings.Contains(safeKey, secretVal) &&
			!strings.Contains(safeVal, secretVal) &&
			!strings.Contains(groupName, secretVal) &&
			!strings.Contains(effectiveSecretKey, secretVal) {
			if bytes.Contains(lines[0], []byte(secretVal)) {
				t.Fatalf("secretVal %q leaked in JSON output: %s", secretVal, string(lines[0]))
			}
		}
	})
}

func FuzzBackupFilenameOwnershipParser(f *testing.F) {
	f.Add("app-20261105T120000.000000Z-0001.log")
	f.Add("app-20261105T120000.000000Z-0002.log.gz")
	f.Add("app-notes.log")
	f.Add("other-20261105T120000.000000Z-0001.log")
	f.Add("app.log.lock")

	sink := &RotatingFileSink{
		stem: "app",
		ext:  ".log",
	}
	f.Fuzz(func(t *testing.T, filename string) {
		ts, seq, ok := sink.parseOwnedBackupName(filename)
		if ok {
			if !strings.HasPrefix(filename, "app-") {
				t.Fatalf("matched non-owned prefix: %q", filename)
			}
			if !(strings.HasSuffix(filename, ".log") || strings.HasSuffix(filename, ".log.gz")) {
				t.Fatalf("matched non-owned suffix: %q", filename)
			}
			if ts.IsZero() || seq == 0 {
				t.Fatalf("expected valid timestamp and non-zero seq for %q: ts=%v seq=%d", filename, ts, seq)
			}
		}
	})
}

// ============================================================================
// Comparative Benchmarks: Native log/slog vs. rawgo-logger
// ============================================================================

func BenchmarkCompare_DisabledCall_NativeJSON(b *testing.B) {
	sl := slog.New(slog.NewJSONHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sl.DebugContext(ctx, "disabled debug call", slog.Int("i", i), slog.String("user", "alice"))
	}
}

func BenchmarkCompare_DisabledCall_RawGoLogger(b *testing.B) {
	l, _ := New(Config{
		Writer: io.Discard,
		Format: FormatJSON,
		Level:  LevelInfo,
	})
	defer func() { _ = l.Close(context.Background()) }()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.DebugContext(ctx, "disabled debug call", slog.Int("i", i), slog.String("user", "alice"))
	}
}

func BenchmarkCompare_TypedAttrs_NativeJSON(b *testing.B) {
	sl := slog.New(slog.NewJSONHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sl.LogAttrs(ctx, slog.LevelInfo, "request completed",
			slog.String("method", "POST"),
			slog.String("path", "/api/v1/orders"),
			slog.Int("status", 201),
			slog.Duration("latency", 1250*time.Microsecond),
		)
	}
}

func BenchmarkCompare_TypedAttrs_RawGoLogger_NoRedact(b *testing.B) {
	l, _ := New(Config{
		Writer:           io.Discard,
		Format:           FormatJSON,
		Level:            LevelInfo,
		DisableRedaction: true,
	})
	defer func() { _ = l.Close(context.Background()) }()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.LogAttrs(ctx, LevelInfo, "request completed",
			slog.String("method", "POST"),
			slog.String("path", "/api/v1/orders"),
			slog.Int("status", 201),
			slog.Duration("latency", 1250*time.Microsecond),
		)
	}
}

func BenchmarkCompare_TypedAttrs_RawGoLogger_WithRedact(b *testing.B) {
	l, _ := New(Config{
		Writer: io.Discard,
		Format: FormatJSON,
		Level:  LevelInfo,
	})
	defer func() { _ = l.Close(context.Background()) }()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.LogAttrs(ctx, LevelInfo, "request completed",
			slog.String("method", "POST"),
			slog.String("path", "/api/v1/orders"),
			slog.String("password", "super-secret-value"),
			slog.Int("status", 201),
			slog.Duration("latency", 1250*time.Microsecond),
		)
	}
}

func BenchmarkCompare_TypedAttrs_NativeText(b *testing.B) {
	sl := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sl.LogAttrs(ctx, slog.LevelInfo, "request completed",
			slog.String("method", "GET"),
			slog.Int("status", 200),
		)
	}
}

func BenchmarkCompare_TypedAttrs_RawGoLogger_Text(b *testing.B) {
	l, _ := New(Config{
		Writer: io.Discard,
		Format: FormatText,
		Level:  LevelInfo,
	})
	defer func() { _ = l.Close(context.Background()) }()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.LogAttrs(ctx, LevelInfo, "request completed",
			slog.String("method", "GET"),
			slog.Int("status", 200),
		)
	}
}

func BenchmarkCompare_PreboundAndGroups_NativeJSON(b *testing.B) {
	sl := slog.New(slog.NewJSONHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelInfo})).
		WithGroup("http").
		With(slog.String("service", "checkout"), slog.String("env", "prod"))
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sl.LogAttrs(ctx, slog.LevelInfo, "handled", slog.Int("req_id", i))
	}
}

func BenchmarkCompare_PreboundAndGroups_RawGoLogger(b *testing.B) {
	l, _ := New(Config{
		Writer: io.Discard,
		Format: FormatJSON,
		Level:  LevelInfo,
	})
	defer func() { _ = l.Close(context.Background()) }()
	child := l.WithGroup("http").WithAttrs(
		slog.String("service", "checkout"),
		slog.String("env", "prod"),
		slog.String("api_key", "bound-secret-scrubbed-once"),
	)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		child.LogAttrs(ctx, LevelInfo, "handled", slog.Int("req_id", i))
	}
}

func BenchmarkCompare_FanoutTwoSinks(b *testing.B) {
	h1, _ := NewHandler(Config{Writer: io.Discard, Format: FormatJSON, Level: LevelInfo})
	h2, _ := NewHandler(Config{Writer: io.Discard, Format: FormatText, Level: LevelWarn})
	fanout := NewMultiHandler(h1, h2)
	sl := slog.New(fanout)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sl.LogAttrs(ctx, slog.LevelWarn, "fanout warning", slog.Int("code", 429))
	}
}

func BenchmarkCompare_ConcurrentProducers_Sync(b *testing.B) {
	l, _ := New(Config{
		Writer: io.Discard,
		Format: FormatJSON,
		Level:  LevelInfo,
	})
	defer func() { _ = l.Close(context.Background()) }()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			l.LogAttrs(ctx, LevelInfo, "concurrent sync log", slog.String("worker", "p1"))
		}
	})
}

func BenchmarkCompare_ConcurrentProducers_AsyncBuffered(b *testing.B) {
	l, _ := New(Config{
		Writer: io.Discard,
		Format: FormatJSON,
		Level:  LevelInfo,
		Async: AsyncConfig{
			Enabled:          true,
			MaxQueuedRecords: 16384,
			MaxQueuedBytes:   32 * 1024 * 1024,
			BatchBufferBytes: 16 * 1024,
			Overflow:         OverflowDropNewest,
		},
	})
	defer func() { _ = l.Close(context.Background()) }()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			l.LogAttrs(ctx, LevelInfo, "concurrent async log", slog.String("worker", "p1"))
		}
	})
	b.StopTimer()
	_ = l.Flush(ctx)
}

func BenchmarkCompare_SyncFile(b *testing.B) {
	tmpDir := b.TempDir()
	l, err := New(Config{
		Format: FormatJSON,
		Level:  LevelInfo,
		File: &RotationConfig{
			Path:                filepath.Join(tmpDir, "bench-sync.log"),
			MaxBytes:            64 * 1024 * 1024,
			DisableSyncOnRotate: true,
		},
	})
	if err != nil {
		b.Fatalf("New: %v", err)
	}
	defer func() { _ = l.Close(context.Background()) }()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.LogAttrs(ctx, LevelInfo, "file write", slog.Int("seq", i))
	}
}

func BenchmarkCompare_AsyncBufferedFile(b *testing.B) {
	tmpDir := b.TempDir()
	l, err := New(Config{
		Format: FormatJSON,
		Level:  LevelInfo,
		File: &RotationConfig{
			Path:                filepath.Join(tmpDir, "bench-async.log"),
			MaxBytes:            64 * 1024 * 1024,
			DisableSyncOnRotate: true,
		},
		Async: AsyncConfig{
			Enabled:          true,
			MaxQueuedRecords: 16384,
			MaxQueuedBytes:   32 * 1024 * 1024,
			BatchBufferBytes: 32 * 1024,
			Overflow:         OverflowBlock,
			BlockTimeout:     time.Second,
		},
	})
	if err != nil {
		b.Fatalf("New: %v", err)
	}
	defer func() { _ = l.Close(context.Background()) }()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.LogAttrs(ctx, LevelInfo, "async file write", slog.Int("seq", i))
	}
	b.StopTimer()
	_ = l.Flush(ctx)
}

type slowBenchWriter struct {
	delay time.Duration
}

func (s slowBenchWriter) Write(p []byte) (int, error) {
	time.Sleep(s.delay)
	return len(p), nil
}

func BenchmarkCompare_SlowWriterSaturation_DropNewest(b *testing.B) {
	l, _ := New(Config{
		Writer: slowBenchWriter{delay: 50 * time.Microsecond},
		Format: FormatJSON,
		Level:  LevelInfo,
		Async: AsyncConfig{
			Enabled:          true,
			MaxQueuedRecords: 256,
			MaxQueuedBytes:   256 * 1024,
			Overflow:         OverflowDropNewest,
		},
	})
	defer func() { _ = l.Close(context.Background()) }()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.LogAttrs(ctx, LevelInfo, "saturated write", slog.Int("i", i))
	}
}

func TestPerformanceLatencyDistributionAndCompletionTiming(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "latency.log")

	l, err := New(Config{
		Format: FormatJSON,
		Level:  LevelInfo,
		File: &RotationConfig{
			Path:     logPath,
			MaxBytes: 32 * 1024 * 1024,
		},
		Async: AsyncConfig{
			Enabled:          true,
			MaxQueuedRecords: 4096,
			MaxQueuedBytes:   16 * 1024 * 1024,
			BatchBufferBytes: 16 * 1024,
			Overflow:         OverflowBlock,
			BlockTimeout:     time.Second,
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	const count = 1000
	latencies := make([]time.Duration, count)
	ctx := context.Background()

	batchStart := time.Now()
	for i := 0; i < count; i++ {
		t0 := time.Now()
		l.LogAttrs(ctx, LevelInfo, "latency probe",
			slog.Int("seq", i),
			slog.String("password", "secret-val"),
		)
		latencies[i] = time.Since(t0)
	}
	enqueueTotal := time.Since(batchStart)

	flushStart := time.Now()
	if err := l.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	flushDrainDur := time.Since(flushStart)
	totalCompletionDur := time.Since(batchStart)

	if err := l.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}

	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	p50 := latencies[count*50/100]
	p95 := latencies[count*95/100]
	p99 := latencies[count*99/100]

	st := l.Stats()
	if st.AcceptedRecords != count || st.WrittenRecords != count || st.FlushedRecords != count || st.SyncedRecords != count {
		t.Fatalf("expected all %d records accepted, written, flushed, and synced; got %+v", count, st)
	}

	info, err := os.Stat(logPath)
	if err != nil || info.Size() == 0 {
		t.Fatalf("stat log file: info=%v err=%v", info, err)
	}

	t.Logf("1000 redacted records -> caller enqueue total=%v (p50=%v, p95=%v, p99=%v), drain+fsync=%v, end-to-end durable completion=%v, bytes=%d",
		enqueueTotal, p50, p95, p99, flushDrainDur, totalCompletionDur, info.Size())
}
