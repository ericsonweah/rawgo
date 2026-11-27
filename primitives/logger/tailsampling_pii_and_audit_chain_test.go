package logger

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestTailSamplingHandlerPromotesErrorAndSlowTracesWhileDroppingHealthy(t *testing.T) {
	var buf bytes.Buffer
	base, err := NewHandler(Config{
		Writer:           &buf,
		Format:           FormatJSON,
		DisableRedaction: true,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	tsHandler := NewTailSamplingHandler(base, TailSamplerConfig{
		BaseSampleBps:      0, // 0% base rate: ONLY error or slow traces should ever be emitted!
		SlowThreshold:      50 * time.Millisecond,
		MaxTrackedTraces:   128,
		MaxRecordsPerTrace: 32,
	})
	sl := slog.New(tsHandler)
	ctx := context.Background()

	// 1. Healthy fast trace -> buffered then dropped on CompleteTrace
	sl.InfoContext(ctx, "db query ok", slog.String("trace_id", "tr-healthy-1"), slog.Duration("duration", 4*time.Millisecond))
	sl.InfoContext(ctx, "render ok", slog.String("trace_id", "tr-healthy-1"))
	if err := tsHandler.CompleteTrace(ctx, "tr-healthy-1"); err != nil {
		t.Fatalf("CompleteTrace healthy: %v", err)
	}
	if strings.Contains(buf.String(), "tr-healthy-1") {
		t.Fatalf("expected tr-healthy-1 to be sampled out at 0 bps, got: %s", buf.String())
	}

	// 2. Error trace -> early INFO spans MUST be retroactively flushed when ERROR arrives!
	sl.InfoContext(ctx, "step 1 started", slog.String("trace_id", "tr-err-2"))
	sl.InfoContext(ctx, "step 2 cache miss", slog.String("trace_id", "tr-err-2"))
	sl.ErrorContext(ctx, "payment gateway 502", slog.String("trace_id", "tr-err-2"))
	_ = tsHandler.CompleteTrace(ctx, "tr-err-2")

	out := buf.String()
	if !strings.Contains(out, "step 1 started") || !strings.Contains(out, "step 2 cache miss") || !strings.Contains(out, "payment gateway 502") {
		t.Fatalf("expected all 3 spans of promoted error trace, got:\n%s", out)
	}

	// 3. Slow trace -> promoted by SlowThreshold
	sl.InfoContext(ctx, "auth check", slog.String("trace_id", "tr-slow-3"))
	sl.InfoContext(ctx, "slow upstream", slog.String("trace_id", "tr-slow-3"), slog.Duration("duration", 120*time.Millisecond))
	_ = tsHandler.CompleteTrace(ctx, "tr-slow-3")
	if !strings.Contains(buf.String(), "auth check") || !strings.Contains(buf.String(), "slow upstream") {
		t.Fatalf("expected slow trace promotion, got:\n%s", buf.String())
	}

	st := tsHandler.Stats()
	if st.PromotedTraces != 2 || st.SampledOutTraces != 1 {
		t.Fatalf("unexpected TailSamplingStats: %+v", st)
	}
}

func TestStructuralPIIRedactorAndTamperEvidentAuditLog(t *testing.T) {
	red := NewStructuralPIIRedactor(PIIRedactorConfig{
		PreserveCardLast4:   true,
		PreserveEmailDomain: true,
	})

	msg := "User alice.smith@corp.example paid with 4532-0151-1283-0366 using Bearer sk_live_1234567890abcdef and jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTYifQ.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c."
	got := red.RedactString(msg)
	if strings.Contains(got, "alice.smith") || !strings.Contains(got, "a***@corp.example") {
		t.Fatalf("email redaction failed: %q", got)
	}
	if strings.Contains(got, "4532-0151") || !strings.Contains(got, "****-****-****-0366") {
		t.Fatalf("Luhn PAN redaction failed: %q", got)
	}
	if strings.Contains(got, "sk_live_") || strings.Contains(got, "eyJhbGci") {
		t.Fatalf("token/JWT redaction failed: %q", got)
	}

	// Tamper-evident HMAC-SHA256 audit chain wired as Logger Writer
	var auditBuf bytes.Buffer
	auditKey := []byte("audit-hmac-secret-key-0123456789")
	auditWriter, err := NewTamperEvidentAuditLog(&auditBuf, auditKey)
	if err != nil {
		t.Fatalf("NewTamperEvidentAuditLog: %v", err)
	}
	lgHandler, err := NewHandler(Config{
		Writer: auditWriter,
		Format: FormatJSON,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	sl := slog.New(lgHandler)
	sl.Info("admin.login", slog.String("actor", "root"))
	sl.Info("vault.unseal", slog.Int("shares", 3))
	sl.Info("policy.updated", slog.String("rev", "v4"))

	verifiedCount, err := VerifyAuditLogChain(bytes.NewReader(auditBuf.Bytes()), auditKey)
	if err != nil || verifiedCount != 3 {
		t.Fatalf("VerifyAuditLogChain valid: count=%d err=%v", verifiedCount, err)
	}

	// Deleting middle line must fail verification due to sequence + prev_hash break!
	lines := strings.Split(strings.TrimSpace(auditBuf.String()), "\n")
	spliced := lines[0] + "\n" + lines[2] + "\n"
	if _, err := VerifyAuditLogChain(strings.NewReader(spliced), auditKey); !errors.Is(err, ErrAuditChainTampered) {
		t.Fatalf("expected ErrAuditChainTampered on line deletion, got %v", err)
	}
}

func BenchmarkStructuralPIIRedactor(b *testing.B) {
	red := NewStructuralPIIRedactor(PIIRedactorConfig{PreserveCardLast4: true, PreserveEmailDomain: true})
	sample := "req from bob@acme.io card 4532-0151-1283-0366 token sk_live_abcdefgh1234567890 ok"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = red.RedactString(sample)
	}
}

func BenchmarkTailSamplingHandlerHealthyDrop(b *testing.B) {
	var sink bytes.Buffer
	base := slog.NewJSONHandler(&sink, nil)
	ts := NewTailSamplingHandler(base, TailSamplerConfig{BaseSampleBps: 0})
	sl := slog.New(ts)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sl.InfoContext(ctx, "fast ok")
	}
}
