package logger

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/slogtest"
	"time"
)

func TestSlogtestConformance_JSON(t *testing.T) {
	var buf bytes.Buffer
	h, err := NewHandler(Config{
		Writer:           &buf,
		Format:           FormatJSON,
		Level:            LevelTrace,
		DisableRedaction: true,
	})
	if err != nil {
		t.Fatalf("NewHandler failed: %v", err)
	}
	defer func() { _ = h.Close(context.Background()) }()

	results := func() []map[string]any {
		var ms []map[string]any
		for _, line := range bytes.Split(buf.Bytes(), []byte{'\n'}) {
			if len(line) == 0 {
				continue
			}
			var m map[string]any
			if err := json.Unmarshal(line, &m); err != nil {
				t.Fatalf("json.Unmarshal(%q): %v", line, err)
			}
			ms = append(ms, m)
		}
		return ms
	}

	if err := slogtest.TestHandler(h, results); err != nil {
		t.Fatalf("slogtest.TestHandler (JSON) failed:\n%v", err)
	}
}

func TestSlogtestConformance_Text(t *testing.T) {
	var buf bytes.Buffer
	h, err := NewHandler(Config{
		Writer:           &buf,
		Format:           FormatText,
		Level:            LevelTrace,
		DisableRedaction: true,
	})
	if err != nil {
		t.Fatalf("NewHandler failed: %v", err)
	}
	defer func() { _ = h.Close(context.Background()) }()

	results := func() []map[string]any {
		var ms []map[string]any
		for _, line := range bytes.Split(buf.Bytes(), []byte{'\n'}) {
			if len(line) == 0 {
				continue
			}
			ms = append(ms, parseLogfmtLine(t, string(line)))
		}
		return ms
	}

	if err := slogtest.TestHandler(h, results); err != nil {
		t.Fatalf("slogtest.TestHandler (Text) failed:\n%v", err)
	}
}

func parseLogfmtLine(t *testing.T, line string) map[string]any {
	t.Helper()
	root := make(map[string]any)
	tokens := strings.Fields(line)
	for _, tok := range tokens {
		eq := strings.IndexByte(tok, '=')
		if eq <= 0 {
			continue
		}
		k := tok[:eq]
		v := tok[eq+1:]
		if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
			v = v[1 : len(v)-1]
		}
		parts := strings.Split(k, ".")
		cur := root
		for i := 0; i < len(parts)-1; i++ {
			sub, ok := cur[parts[i]].(map[string]any)
			if !ok {
				sub = make(map[string]any)
				cur[parts[i]] = sub
			}
			cur = sub
		}
		cur[parts[len(parts)-1]] = v
	}
	return root
}

func TestLevelsDynamicThresholdCallerSourceAndCanceledContext(t *testing.T) {
	var buf bytes.Buffer
	dyn := NewDynamicLevel(LevelInfo)

	l, err := New(Config{
		Writer:         &buf,
		Format:         FormatJSON,
		Level:          dyn,
		AddSource:      true,
		ExtractContext: true,
		StaticAttrs:    []slog.Attr{slog.String("service", "billing-api")},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer func() { _ = l.Close(context.Background()) }()

	// Debug and Trace should be filtered out initially.
	l.Trace("trace suppressed")
	l.Debug("debug suppressed")
	if buf.Len() != 0 {
		t.Fatalf("expected no output below LevelInfo, got: %s", buf.String())
	}

	// Lower dynamic level to LevelTrace.
	dyn.Set(LevelTrace)
	l.Trace("trace enabled")
	l.Notice("notice enabled")
	l.Critical("critical enabled without process exit")

	// Verify canceled context still logs and extracts correlation metadata.
	canceledCtx, cancel := context.WithCancel(context.Background())
	canceledCtx = WithCorrelationID(canceledCtx, "corr-abc-999")
	tc := TraceContext{TraceID: "4bf92f3577b34da6a3ce929d0e0e4736", SpanID: "00f067aa0ba902b7", Flags: "01"}
	canceledCtx = WithTraceContext(canceledCtx, tc)
	canceledCtx = WithRequestID(canceledCtx, "req-77")
	canceledCtx = WithTenantID(canceledCtx, "tenant-42")
	canceledCtx = WithContextAttrs(canceledCtx, slog.String("region", "us-west"))
	cancel() // Canceled before logging!

	l.InfoContext(canceledCtx, "logged with canceled context")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 log lines, got %d:\n%s", len(lines), buf.String())
	}

	var last map[string]any
	if err := json.Unmarshal([]byte(lines[3]), &last); err != nil {
		t.Fatalf("unmarshal last line: %v", err)
	}
	if last["correlation_id"] != "corr-abc-999" ||
		last["trace_id"] != tc.TraceID ||
		last["span_id"] != tc.SpanID ||
		last["request_id"] != "req-77" ||
		last["tenant_id"] != "tenant-42" ||
		last["region"] != "us-west" ||
		last["service"] != "billing-api" {
		t.Fatalf("unexpected context/static enrichment: %+v", last)
	}
	if _, hasSource := last["source"]; !hasSource {
		t.Fatalf("expected caller source in record: %+v", last)
	}

	// Verify ParseLevel and FormatLevel round-trip.
	for _, tcLvl := range []struct {
		in   string
		want slog.Level
		fmt  string
	}{
		{"trace", LevelTrace, "TRACE"},
		{"DEBUG", LevelDebug, "DEBUG"},
		{"info", LevelInfo, "INFO"},
		{"notice", LevelNotice, "NOTICE"},
		{"warning", LevelWarn, "WARN"},
		{"error", LevelError, "ERROR"},
		{"critical", LevelCritical, "CRITICAL"},
	} {
		got, err := ParseLevel(tcLvl.in)
		if err != nil || got != tcLvl.want {
			t.Fatalf("ParseLevel(%q) = (%v, %v), want %v", tcLvl.in, got, err, tcLvl.want)
		}
		if f := FormatLevel(got); f != tcLvl.fmt {
			t.Fatalf("FormatLevel(%v) = %q, want %q", got, f, tcLvl.fmt)
		}
	}
	if _, err := ParseLevel("not-a-level"); !errors.Is(err, ErrInvalidLevel) {
		t.Fatalf("expected ErrInvalidLevel, got %v", err)
	}
}

type panickingValuer struct{}

func (panickingValuer) LogValue() slog.Value {
	panic("boom inside LogValuer")
}

type recursiveValuer struct {
	depth int
}

func (rv recursiveValuer) LogValue() slog.Value {
	return slog.AnyValue(recursiveValuer{depth: rv.depth + 1})
}

func TestRedactionComprehensive_RulesPrecedenceGroupsLogValuerAndFailClosed(t *testing.T) {
	var buf bytes.Buffer
	var redactErrs atomic.Int32

	policy := DefaultRedactPolicy()
	policy.StructureErrors = true
	policy.AllowKeys = []string{"token_count"}
	policy.AllowPaths = []string{"public.api_key_id"}
	policy.Rules = []RedactRule{
		{
			PathPattern: "auth.drop_me",
			Action:      RedactRemove,
		},
		{
			PathPattern: "auth.card_number",
			Action:      RedactMaskPartial,
			PrefixKeep:  4,
			SuffixKeep:  4,
		},
		{
			PathPattern: "auth.short_pin",
			Action:      RedactMaskPartial,
			PrefixKeep:  2,
			SuffixKeep:  2,
		},
		{
			ExactKey: "email_hash",
			Action:   RedactHash,
		},
		{
			ExactKey: "custom_fail",
			Action:   RedactCustom,
			Custom: func(path string, val slog.Value) (slog.Value, error) {
				return slog.Value{}, errors.New("redactor failed")
			},
		},
		{
			ExactKey: "custom_panic",
			Action:   RedactCustom,
			Custom: func(path string, val slog.Value) (slog.Value, error) {
				panic("custom redactor panic")
			},
		},
	}

	l, err := New(Config{
		Writer:       &buf,
		Format:       FormatJSON,
		Level:        LevelDebug,
		Redact:       &policy,
		RingCapacity: 16,
		OnError: func(op string, err error) {
			if strings.HasPrefix(op, "redact:") {
				redactErrs.Add(1)
			}
		},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer func() { _ = l.Close(context.Background()) }()

	nestedPayload := map[string]any{
		"username":      "alice",
		"user_password": "map-secret-password-123",
		"safe_count":    42,
	}

	dbErr := fmt.Errorf("connect postgres://admin:dbSecret99@db.internal:5432/app failed")

	child := l.WithGroup("auth").With(
		slog.String("drop_me", "must-be-removed"),
		slog.String("card_number", "4111222233334444"),
		slog.String("short_pin", "1234"), // too short for 2+2+4 -> must fall back to [REDACTED]
		slog.String("password", "bound-secret-pass"),
	)

	child.Info("login Bearer secretBearerToken987654",
		slog.Int("token_count", 7),
		slog.String("email_hash", "alice@example.com"),
		slog.String("custom_fail", "raw-secret-1"),
		slog.String("custom_panic", "raw-secret-2"),
		slog.Any("panic_val", panickingValuer{}),
		slog.Any("infinite_val", recursiveValuer{}),
		slog.Any("payload", nestedPayload),
		ErrAttr(dbErr),
	)

	// Also log at root to verify AllowPaths ("public.api_key_id").
	l.Info("public check",
		slog.Group("public",
			slog.String("api_key_id", "pub-key-id-001"),
			slog.String("api_key_secret", "priv-secret-999"),
		),
	)

	out := buf.String()
	forbidden := []string{
		"must-be-removed",
		"4111222233334444",
		"1234",
		"bound-secret-pass",
		"map-secret-password-123",
		"dbSecret99",
		"secretBearerToken987654",
		"alice@example.com",
		"raw-secret-1",
		"raw-secret-2",
		"priv-secret-999",
	}
	for _, secret := range forbidden {
		if strings.Contains(out, secret) {
			t.Fatalf("SECURITY VIOLATION: output leaked secret %q:\n%s", secret, out)
		}
	}

	// Verify allowed / partially masked / hashed values ARE present as expected.
	required := []string{
		`"card_number":"4111***4444"`,
		`"short_pin":"[REDACTED]"`,
		`"token_count":7`,
		`"email_hash":"sha256:`,
		`"custom_fail":"[REDACTED:ERROR]"`,
		`"custom_panic":"[REDACTED:ERROR]"`,
		`"panic_val":"[REDACTED:PANIC]"`,
		`"infinite_val":"[REDACTED:ERROR]"`,
		`"api_key_id":"pub-key-id-001"`,
		`"api_key_secret":"[REDACTED]"`,
	}
	for _, req := range required {
		if !strings.Contains(out, req) {
			t.Fatalf("expected output to contain %s, got:\n%s", req, out)
		}
	}
	if strings.Contains(out, `"drop_me"`) {
		t.Fatalf("expected RedactRemove to drop 'drop_me', got:\n%s", out)
	}
	if redactErrs.Load() < 4 {
		t.Fatalf("expected at least 4 redaction error notifications, got %d", redactErrs.Load())
	}

	// Verify diagnostic RingBuffer also contains only redacted values.
	entries := l.RecentEntries(10)
	if len(entries) != 2 {
		t.Fatalf("expected 2 ring entries, got %d", len(entries))
	}
	rawRingJSON, _ := json.Marshal(entries)
	for _, secret := range forbidden {
		if strings.Contains(string(rawRingJSON), secret) {
			t.Fatalf("RingBuffer leaked secret %q: %s", secret, string(rawRingJSON))
		}
	}
}

func TestDynamicRedactionPolicyUpdateAffectsPreboundChildLoggers(t *testing.T) {
	var buf bytes.Buffer
	l, err := New(Config{
		Writer: &buf,
		Format: FormatJSON,
		Level:  LevelInfo,
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer func() { _ = l.Close(context.Background()) }()

	// Create a child logger with prebound attributes before policy update.
	child := l.WithGroup("billing").With(
		slog.String("plan_code", "enterprise-secret-tier"),
		slog.String("password", "already-scrubbed-at-bind"),
	)

	child.Info("before policy update")
	if !strings.Contains(buf.String(), "enterprise-secret-tier") {
		t.Fatalf("expected plan_code before policy update, got: %s", buf.String())
	}
	if strings.Contains(buf.String(), "already-scrubbed-at-bind") {
		t.Fatalf("password should be redacted from the start: %s", buf.String())
	}

	buf.Reset()

	// Dynamically update policy to redact "billing.plan_code" AND even if DisableDefaultFragments
	// is set, the already-scrubbed "password" bound earlier must never revert to plaintext!
	newPolicy := DefaultRedactPolicy()
	newPolicy.DisableDefaultFragments = true
	newPolicy.Rules = []RedactRule{
		{
			PathPattern: "billing.plan_code",
			Action:      RedactReplace,
			Replacement: "[PLAN_REDACTED]",
		},
	}
	l.Redactor().UpdatePolicy(newPolicy)

	child.Info("after policy update")
	afterOut := buf.String()
	if strings.Contains(afterOut, "enterprise-secret-tier") {
		t.Fatalf("dynamic policy update failed to redact prebound child attribute: %s", afterOut)
	}
	if !strings.Contains(afterOut, "[PLAN_REDACTED]") {
		t.Fatalf("expected [PLAN_REDACTED] in output: %s", afterOut)
	}
	if strings.Contains(afterOut, "already-scrubbed-at-bind") {
		t.Fatalf("already-scrubbed secret must never be retained or un-redacted: %s", afterOut)
	}
}

func TestUnusualValuesInjectionDuplicateKeysAndCollisions(t *testing.T) {
	var buf bytes.Buffer
	l, err := New(Config{
		Writer:               &buf,
		Format:               FormatJSON,
		Level:                LevelInfo,
		AddSource:            true,
		DedupeAttributes:     true,
		PreventKeyCollisions: true,
		MaxRecordBytes:       1024,
		TruncateOversize:     true,
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer func() { _ = l.Close(context.Background()) }()

	// Cyclic pointer structure
	type Node struct {
		Name string
		Next *Node
	}
	n1 := &Node{Name: "cycle-root"}
	n1.Next = n1

	l.Info("untrusted\nline\r\x1b[31minjection\x00attempt",
		slog.Float64("nan_val", math.NaN()),
		slog.Float64("pos_inf", math.Inf(1)),
		slog.Float64("neg_inf", math.Inf(-1)),
		slog.Any("cycle", n1),
		slog.Any("fn", func() {}),
		slog.String("dup", "first"),
		slog.String("dup", "second"),
		slog.String("msg", "colliding-msg-attr"),
		slog.String("level", "colliding-level-attr"),
	)

	// Emit an oversized record (> 512 bytes) to verify TruncateOversize keeps valid JSON.
	l.Info("oversize test", slog.String("big", strings.Repeat("X", 2000)))

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected exactly 2 single-line JSON records (no newline injection), got %d:\n%s", len(lines), buf.String())
	}

	var rec1 map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &rec1); err != nil {
		t.Fatalf("rec1 invalid JSON: %v\nline: %s", err, lines[0])
	}
	if rec1["nan_val"] != "NaN" || rec1["pos_inf"] != "+Inf" || rec1["neg_inf"] != "-Inf" {
		t.Fatalf("unexpected float sanitization: %+v", rec1)
	}
	if rec1["dup"] != "second" {
		t.Fatalf("expected DedupeAttributes last-wins ('second'), got %v", rec1["dup"])
	}
	if rec1["attr_msg"] != "colliding-msg-attr" || rec1["attr_level"] != "colliding-level-attr" {
		t.Fatalf("expected PreventKeyCollisions to rename colliding keys: %+v", rec1)
	}

	var rec2 map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &rec2); err != nil {
		t.Fatalf("rec2 (truncated oversize) invalid JSON: %v\nline: %s", err, lines[1])
	}
	if rec2["_truncated"] != true {
		t.Fatalf("expected _truncated=true on oversized record: %+v", rec2)
	}
}

type gatedBuffer struct {
	mu   sync.Mutex
	gate chan struct{}
	buf  bytes.Buffer
}

func (g *gatedBuffer) Write(p []byte) (int, error) {
	if g.gate != nil {
		<-g.gate
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.buf.Write(p)
}

func (g *gatedBuffer) String() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.buf.String()
}

func TestAsyncBufferingOverflowPoliciesAndMutableValueSafety(t *testing.T) {
	// 1. Verify DropOldest evicts oldest and preserves newest, plus mutable value safety.
	gate := make(chan struct{})
	dest := &gatedBuffer{gate: gate}

	var drops atomic.Int32
	l, err := New(Config{
		Writer: dest,
		Format: FormatJSON,
		Level:  LevelInfo,
		Async: AsyncConfig{
			Enabled:          true,
			MaxQueuedRecords: 3,
			MaxQueuedBytes:   64 * 1024,
			Overflow:         OverflowDropOldest,
		},
		OnDrop: func(evt DropEvent) {
			if evt.Reason == DropReasonEvictedOldest {
				drops.Add(1)
			}
		},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	// First record may be picked up by the worker and block on gate; next 5 records compete for 3 queue slots.
	for i := 1; i <= 6; i++ {
		mutableSlice := []byte("initial-value")
		mutableMap := map[string]any{"k": "v1"}
		l.Info(fmt.Sprintf("msg-%d", i),
			slog.Int("seq", i),
			slog.Any("slice", mutableSlice),
			slog.Any("map", mutableMap),
		)
		// Immediately mutate caller's slice and map after logging!
		mutableSlice[0] = 'X'
		mutableMap["k"] = "mutated-after-log"
	}

	// Release gate and flush.
	close(gate)
	if err := l.Flush(context.Background()); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}
	if err := l.Close(context.Background()); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	out := dest.String()
	// The newest record (msg-6) must be present!
	if !strings.Contains(out, `"msg":"msg-6"`) {
		t.Fatalf("expected newest record msg-6 to survive DropOldest:\n%s", out)
	}
	// First record (msg-1) logged before mutation must still have "initial-value" and "v1"!
	firstLine := strings.Split(strings.TrimSpace(out), "\n")[0]
	if !strings.Contains(firstLine, "initial-value") || !strings.Contains(firstLine, `"v1"`) {
		t.Fatalf("mutable caller data corrupted already-logged record: %s", firstLine)
	}
	st := l.Stats()
	if st.DroppedEvictedOldest == 0 || drops.Load() == 0 {
		t.Fatalf("expected DroppedEvictedOldest > 0, got stats=%+v", st)
	}
	if st.SupportsSync {
		t.Fatalf("generic io.Writer must report SupportsSync=false, got true")
	}

	// 2. Verify OverflowBlock with BlockTimeout falls back cleanly when writer is stalled.
	stallGate := make(chan struct{})
	stallDest := &gatedBuffer{gate: stallGate}
	lBlock, err := New(Config{
		Writer: stallDest,
		Format: FormatJSON,
		Async: AsyncConfig{
			Enabled:          true,
			MaxQueuedRecords: 1,
			MaxQueuedBytes:   4096,
			Overflow:         OverflowBlock,
			BlockTimeout:     25 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatalf("New lBlock: %v", err)
	}
	lBlock.Info("fill-1")
	lBlock.Info("fill-2")
	start := time.Now()
	lBlock.Info("overflow-after-timeout")
	elapsed := time.Since(start)
	if elapsed < 15*time.Millisecond {
		t.Fatalf("expected OverflowBlock to wait for BlockTimeout, elapsed=%v", elapsed)
	}
	close(stallGate)
	_ = lBlock.Close(context.Background())
	if lBlock.Stats().DroppedQueueFull == 0 {
		t.Fatalf("expected DroppedQueueFull > 0 after BlockTimeout, got %+v", lBlock.Stats())
	}
}

func TestRotatingFileSink_SizeTimeRetentionOwnershipCompressionAndReopen(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "app.log")

	// Create foreign files in the same directory that must NEVER be deleted by retention pruning.
	foreignFiles := []string{
		filepath.Join(tmpDir, "app-notes.log"),
		filepath.Join(tmpDir, "other-service.log"),
		filepath.Join(tmpDir, "app.conf"),
	}
	for _, ff := range foreignFiles {
		if err := os.WriteFile(ff, []byte("keep me"), 0o600); err != nil {
			t.Fatalf("write foreign file %q: %v", ff, err)
		}
	}
	// Also create a leftover orphaned .gz.tmp file that startup must clean up.
	orphanTmp := filepath.Join(tmpDir, "app-20260101T000000.000000Z-0001.log.gz.tmp")
	if err := os.WriteFile(orphanTmp, []byte("partial"), 0o600); err != nil {
		t.Fatalf("write orphan tmp: %v", err)
	}

	fakeNow := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	clockFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return fakeNow
	}
	advanceClock := func(d time.Duration) {
		clockMu.Lock()
		fakeNow = fakeNow.Add(d)
		clockMu.Unlock()
	}

	var faultStage atomic.Value
	faultStage.Store(RotationFaultStage(""))

	l, err := New(Config{
		Format: FormatJSON,
		Level:  LevelInfo,
		File: &RotationConfig{
			Path:       logPath,
			FileMode:   0o600,
			MaxBytes:   220, // small threshold so every ~2 records rotate
			Interval:   time.Hour,
			MaxBackups: 3,
			MaxAge:     24 * time.Hour,
			Compress:   true,
			Clock:      clockFn,
			FaultInjector: func(stage RotationFaultStage) error {
				if faultStage.Load().(RotationFaultStage) == stage {
					return fmt.Errorf("injected %s failure", stage)
				}
				return nil
			},
		},
	})
	if err != nil {
		t.Fatalf("New rotating logger failed: %v", err)
	}
	defer func() { _ = l.Close(context.Background()) }()

	// Verify orphaned .gz.tmp was cleaned on startup.
	if _, err := os.Stat(orphanTmp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected orphaned .gz.tmp to be removed on startup, stat err=%v", err)
	}

	// Verify single-writer lock rejects a second logger opening the same file.
	if _, errLock := OpenRotatingFile(RotationConfig{Path: logPath}); !errors.Is(errLock, ErrFileLocked) {
		t.Fatalf("expected ErrFileLocked on duplicate open, got %v", errLock)
	}

	// Verify file permissions are 0600.
	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("stat active log: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected file mode 0600, got %o", info.Mode().Perm())
	}

	// Trigger multiple size-based rotations at the exact same timestamp to prove collision-free naming.
	for i := 1; i <= 10; i++ {
		l.Info("size rotation event", slog.Int("iter", i), slog.String("pad", "0123456789abcdef"))
	}

	// Trigger time-based rotation by advancing clock by 2 hours.
	advanceClock(2 * time.Hour)
	l.Info("time rotation event", slog.Int("iter", 11))

	// Test backward clock jump (NTP adjustment): should not panic, loop, or delete recent backups.
	advanceClock(-30 * time.Minute)
	l.Info("after backward clock jump", slog.Int("iter", 12))
	advanceClock(30 * time.Minute)

	// Test fault injection during rename: active file must stay usable!
	faultStage.Store(FaultStageRename)
	for i := 0; i < 4; i++ {
		l.Info("logged during rename fault", slog.Int("i", i))
	}
	faultStage.Store(RotationFaultStage(""))

	// Test external logrotate / SIGHUP workflow via Reopen(ctx).
	externalMoved := filepath.Join(tmpDir, "app.log.external-moved")
	if err := os.Rename(logPath, externalMoved); err != nil {
		t.Fatalf("external rename failed: %v", err)
	}
	if err := l.Reopen(context.Background()); err != nil {
		t.Fatalf("Reopen failed: %v", err)
	}
	l.Info("after reopen", slog.String("status", "reopened"))

	if err := l.Close(context.Background()); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Verify foreign files are 100% intact.
	for _, ff := range foreignFiles {
		if _, err := os.Stat(ff); err != nil {
			t.Fatalf("foreign file %q was deleted or modified: %v", ff, err)
		}
	}

	// Verify MaxBackups=3 cap on owned .gz backups and verify gzip readability + valid JSON lines.
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	var gzBackups []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".log.gz") {
			gzBackups = append(gzBackups, filepath.Join(tmpDir, e.Name()))
		}
	}
	if len(gzBackups) > 3 || len(gzBackups) == 0 {
		t.Fatalf("expected between 1 and 3 compressed backups (MaxBackups=3), got %d: %v", len(gzBackups), gzBackups)
	}
	for _, gzPath := range gzBackups {
		f, err := os.Open(gzPath)
		if err != nil {
			t.Fatalf("open %q: %v", gzPath, err)
		}
		gr, err := gzip.NewReader(f)
		if err != nil {
			_ = f.Close()
			t.Fatalf("gzip reader %q: %v", gzPath, err)
		}
		raw, err := io.ReadAll(gr)
		_ = gr.Close()
		_ = f.Close()
		if err != nil || len(raw) == 0 {
			t.Fatalf("read compressed backup %q: len=%d err=%v", gzPath, len(raw), err)
		}
		for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte{'\n'}) {
			var m map[string]any
			if err := json.Unmarshal(line, &m); err != nil {
				t.Fatalf("corrupt or split JSON record in backup %q: %v\nline: %s", gzPath, err, line)
			}
		}
	}

	st := l.Stats()
	if st.Rotations == 0 || st.CompressedFiles == 0 || st.DeletedBackups == 0 || st.RotationErrors == 0 {
		t.Fatalf("expected non-zero Rotations, CompressedFiles, DeletedBackups, RotationErrors: %+v", st)
	}
}

type trackingWriteCloser struct {
	mu         sync.Mutex
	buf        bytes.Buffer
	closed     bool
	shortWrite bool
}

func (twc *trackingWriteCloser) Write(p []byte) (int, error) {
	twc.mu.Lock()
	defer twc.mu.Unlock()
	if twc.shortWrite && len(p) > 4 {
		// Write only 3 bytes on first call, forcing writeRawBytes to detect short write and retry.
		twc.shortWrite = false
		return twc.buf.Write(p[:3])
	}
	return twc.buf.Write(p)
}

func (twc *trackingWriteCloser) Close() error {
	twc.mu.Lock()
	defer twc.mu.Unlock()
	twc.closed = true
	return nil
}

type blockedForeverWriter struct {
	blockCh chan struct{}
	started chan struct{}
	once    sync.Once
}

func (b *blockedForeverWriter) Write(_ []byte) (int, error) {
	b.once.Do(func() { close(b.started) })
	<-b.blockCh
	return 0, errors.New("unblocked")
}

func TestLifecycleOwnershipDerivedCloseShortWritesBlockedWriterAndRecursionGuard(t *testing.T) {
	// 1. Caller-owned writer (OwnWriter: false) must NOT be closed on Logger.Close,
	// and closing a derived child logger must NOT invalidate the parent or sibling loggers.
	callerWC := &trackingWriteCloser{shortWrite: true}

	var rootLogger *Logger
	var errHookCalls atomic.Int32

	rootLogger, err := New(Config{
		Writer:    callerWC,
		OwnWriter: false,
		Format:    FormatJSON,
		Level:     LevelInfo,
		OnError: func(op string, err error) {
			errHookCalls.Add(1)
			// Attempt recursive self-logging inside OnError! Must be suppressed safely.
			if rootLogger != nil {
				rootLogger.Error("recursive self-log inside OnError", slog.String("op", op))
			}
		},
		OnDrop: func(evt DropEvent) {
			// Attempt recursive self-logging inside OnDrop! Must be suppressed safely.
			if rootLogger != nil {
				rootLogger.Warn("recursive self-log inside OnDrop")
			}
		},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	childA := rootLogger.With("component", "auth")
	childB := rootLogger.With("component", "billing")
	if rootLogger.IsOwner() != true || childA.IsOwner() != false {
		t.Fatalf("unexpected IsOwner values: root=%v childA=%v", rootLogger.IsOwner(), childA.IsOwner())
	}

	childA.Info("from childA before close")
	if err := childA.Close(context.Background()); err != nil {
		t.Fatalf("childA.Close failed: %v", err)
	}

	// childA is now deactivated, but rootLogger and childB must remain 100% operational!
	childA.Info("from childA after childA.Close (must be dropped)")
	childB.Info("from childB after childA.Close (must succeed)")
	rootLogger.Info("from rootLogger after childA.Close (must succeed)")

	// Trigger a redaction error to test recursive OnError self-logging guard.
	rootLogger.Info("trigger panic valuer", slog.Any("bad", panickingValuer{}))

	if err := rootLogger.Close(context.Background()); err != nil {
		t.Fatalf("rootLogger.Close failed: %v", err)
	}
	// Idempotent second Close.
	if err := rootLogger.Close(context.Background()); err != nil {
		t.Fatalf("second rootLogger.Close failed: %v", err)
	}
	// Post-close log call must not panic and must increment DroppedClosed.
	rootLogger.Info("post-close message")

	callerWC.mu.Lock()
	wasClosed := callerWC.closed
	out := callerWC.buf.String()
	callerWC.mu.Unlock()

	if wasClosed {
		t.Fatalf("OwnWriter=false writer must NOT be closed by Logger.Close")
	}
	if !strings.Contains(out, "from childB after childA.Close") || !strings.Contains(out, "from rootLogger after childA.Close") {
		t.Fatalf("closing childA unexpectedly broke parent or sibling logger:\n%s", out)
	}
	if strings.Contains(out, "from childA after childA.Close") {
		t.Fatalf("closed childA should not emit logs:\n%s", out)
	}

	st := rootLogger.Stats()
	if st.ShortWrites == 0 {
		t.Fatalf("expected ShortWrites > 0 from shortWrite test, got %+v", st)
	}
	if st.DroppedRecursive == 0 {
		t.Fatalf("expected DroppedRecursive > 0 from recursive hook guard, got %+v", st)
	}
	if st.DroppedClosed < 2 {
		t.Fatalf("expected DroppedClosed >= 2, got %+v", st)
	}

	// 2. Blocked generic io.Writer shutdown deadline contract:
	// Close(ctx) must respect ctx deadline and return ErrShutdownTimeout without spawning extra goroutines.
	bw := &blockedForeverWriter{
		blockCh: make(chan struct{}),
		started: make(chan struct{}),
	}
	blockedLogger, err := New(Config{
		Writer: bw,
		Format: FormatJSON,
		Async: AsyncConfig{
			Enabled:          true,
			MaxQueuedRecords: 16,
			MaxQueuedBytes:   16 * 1024,
			Overflow:         OverflowDropNewest,
		},
	})
	if err != nil {
		t.Fatalf("New blockedLogger: %v", err)
	}
	blockedLogger.Info("will block in writer")
	<-bw.started

	gBefore := runtime.NumGoroutine()
	closeCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	closeErr := blockedLogger.Close(closeCtx)
	if !errors.Is(closeErr, ErrShutdownTimeout) {
		t.Fatalf("expected ErrShutdownTimeout on blocked writer, got %v", closeErr)
	}
	gAfter := runtime.NumGoroutine()
	if gAfter > gBefore+2 {
		t.Fatalf("unexpected goroutine growth during blocked shutdown: before=%d after=%d", gBefore, gAfter)
	}
	close(bw.blockCh) // release the blocked test writer
}

type failingHandler struct {
	slog.Handler
}

func (f failingHandler) Enabled(context.Context, slog.Level) bool { return true }
func (f failingHandler) Handle(context.Context, slog.Record) error {
	return errors.New("sink failure")
}
func (f failingHandler) WithAttrs([]slog.Attr) slog.Handler { return f }
func (f failingHandler) WithGroup(string) slog.Handler      { return f }

func TestMultiHandlerFanoutFilterAndSamplingObservability(t *testing.T) {
	var infoBuf, errBuf bytes.Buffer
	infoH, _ := NewHandler(Config{Writer: &infoBuf, Format: FormatJSON, Level: LevelDebug})
	errH, _ := NewHandler(Config{Writer: &errBuf, Format: FormatJSON, Level: LevelError})

	// Filter infoH to strictly [LevelInfo, LevelWarn] so LevelError goes only to errH.
	infoOnlyFilter := NewFilterHandler(FilterConfig{
		Next:     infoH,
		MinLevel: LevelInfo,
		MaxLevel: LevelWarn,
	})

	// Add a failing handler in the middle to verify error isolation across fan-out destinations.
	fanout := NewMultiHandler(infoOnlyFilter, failingHandler{}, errH)
	slogger := slog.New(fanout).With("app", "router-test")

	slogger.Debug("debug ignored")
	slogger.Info("info routed to infoBuf")
	slogger.Error("error routed to errBuf")

	_ = fanout.Flush(context.Background())
	_ = fanout.Close(context.Background())

	if !strings.Contains(infoBuf.String(), "info routed to infoBuf") || strings.Contains(infoBuf.String(), "error routed to errBuf") {
		t.Fatalf("unexpected infoBuf content:\n%s", infoBuf.String())
	}
	if !strings.Contains(errBuf.String(), "error routed to errBuf") || strings.Contains(errBuf.String(), "info routed to infoBuf") {
		t.Fatalf("unexpected errBuf content:\n%s", errBuf.String())
	}
	dispatched, partial, destErrs := fanout.Stats()
	if dispatched != 3 || partial != 2 || destErrs != 3 {
		t.Fatalf("unexpected MultiHandler stats: dispatched=%d partial=%d destErrs=%d", dispatched, partial, destErrs)
	}

	// Verify Sampling with observable loss and _suppressed_count attribute.
	var sampBuf bytes.Buffer
	clockNow := time.Date(2026, 11, 5, 15, 0, 0, 0, time.UTC)
	sampLogger, err := New(Config{
		Writer: &sampBuf,
		Format: FormatJSON,
		Level:  LevelInfo,
		Sampling: &SamplingConfig{
			Window:             time.Second,
			Initial:            2,
			Thereafter:         3,
			EmitSuppressedAttr: true,
			Clock:              func() time.Time { return clockNow },
		},
	})
	if err != nil {
		t.Fatalf("New sampLogger: %v", err)
	}
	// Send 6 identical INFO messages in the same 1s window:
	// #1 (allowed), #2 (allowed), #3 (suppressed), #4 (suppressed), #5 (allowed, _suppressed_count=2), #6 (suppressed).
	for i := 1; i <= 6; i++ {
		sampLogger.Info("noisy event", slog.Int("n", i))
	}
	// Error logs bypass sampling by default!
	for i := 1; i <= 4; i++ {
		sampLogger.Error("critical alert", slog.Int("e", i))
	}
	_ = sampLogger.Close(context.Background())

	st := sampLogger.Stats()
	if st.DroppedSampled != 3 {
		t.Fatalf("expected DroppedSampled=3, got %d", st.DroppedSampled)
	}
	if !strings.Contains(sampBuf.String(), `"_suppressed_count":2`) {
		t.Fatalf("expected _suppressed_count:2 on 5th sampled message:\n%s", sampBuf.String())
	}
}

func TestStdLoggerBridgeAndSetDefaultRestore(t *testing.T) {
	var buf bytes.Buffer
	l := NewJSON(&buf, LevelInfo)
	defer func() { _ = l.Close(context.Background()) }()

	stdLog := NewStdLogger(l, LevelWarn)
	stdLog.Println("legacy stdlib log message password=topsecret")

	restore := SetDefault(l)
	slog.Info("via global slog default", "api_key", "secret-key-val")
	restore()

	out := buf.String()
	if !strings.Contains(out, "legacy stdlib log message") || !strings.Contains(out, "via global slog default") {
		t.Fatalf("expected bridged stdlib and default slog output:\n%s", out)
	}
	if strings.Contains(out, "topsecret") || strings.Contains(out, "secret-key-val") {
		t.Fatalf("bridged logger leaked secret:\n%s", out)
	}
}

func TestExternalOutOfTreeConsumer_StandaloneLogger(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping out-of-tree standalone consumer build in -short mode")
	}

	rootDir := t.TempDir()
	loggerCopyDir := filepath.Join(rootDir, "rawgo-logger")
	consumerDir := filepath.Join(rootDir, "external-consumer")
	if err := os.MkdirAll(loggerCopyDir, 0o755); err != nil {
		t.Fatalf("mkdir loggerCopyDir: %v", err)
	}
	if err := os.MkdirAll(consumerDir, 0o755); err != nil {
		t.Fatalf("mkdir consumerDir: %v", err)
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir(.): %v", err)
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasSuffix(name, ".go") && name != "go.mod" && name != "LICENSE" {
			continue
		}
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(loggerCopyDir, name), raw, 0o644); err != nil {
			t.Fatalf("WriteFile(%s): %v", name, err)
		}
	}

	consumerGoMod := `module example.com/external-logger-consumer

go 1.27

require github.com/ericsonweah/rawgo/primitives/logger v0.1.0

replace github.com/ericsonweah/rawgo/primitives/logger => ../rawgo-logger
`
	if err := os.WriteFile(filepath.Join(consumerDir, "go.mod"), []byte(consumerGoMod), 0o644); err != nil {
		t.Fatalf("write consumer go.mod: %v", err)
	}

	consumerMain := `package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/logger"
)

func main() {
	var buf bytes.Buffer
	l, err := logger.New(logger.Config{
		Writer: &buf,
		Format: logger.FormatJSON,
		Level:  logger.LevelInfo,
	})
	if err != nil {
		panic(err)
	}
	l.Info("standalone out-of-tree ok",
		slog.String("service", "billing-worker"),
		slog.String("password", "secret-999"),
	)
	_ = l.Close(context.Background())
	out := buf.String()
	if strings.Contains(out, "secret-999") || !strings.Contains(out, "[REDACTED]") {
		panic("redaction failed in out-of-tree consumer: " + out)
	}
	fmt.Println("OUT_OF_TREE_OK")
}
`
	if err := os.WriteFile(filepath.Join(consumerDir, "main.go"), []byte(consumerMain), 0o644); err != nil {
		t.Fatalf("write consumer main.go: %v", err)
	}

	cmd := exec.Command("go", "run", ".")
	cmd.Dir = consumerDir
	cmd.Env = append(os.Environ(),
		"GOWORK=off",
		"GOPROXY=off",
		"GOSUMDB=off",
		"CGO_ENABLED=0",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("out-of-tree go run failed: %v\noutput:\n%s", err, out)
	}
	if !strings.Contains(string(out), "OUT_OF_TREE_OK") {
		t.Fatalf("unexpected out-of-tree output:\n%s", out)
	}
}
