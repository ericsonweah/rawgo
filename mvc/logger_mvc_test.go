package mvc_test

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	rawlogger "github.com/ericsonweah/rawgo/primitives/logger"
	"github.com/ericsonweah/rawgo/primitives/observe"
)

func newTestConfig() *config.Config {
	cfg, _ := config.Load(config.WithDefaults(map[string]string{
		"APP_NAME":   "LoggerTest",
		"APP_ENV":    "testing",
		"APP_SECRET": "logger-test-secret-0123456789abcdef",
	}))
	return cfg
}

func TestMVCLoggerIntegration_PublicAPIRedactionRotationAndOperations(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	var logBuf bytes.Buffer

	app, err := mvc.New(mvc.Options{
		Config:    newTestConfig(),
		DataDir:   dataDir,
		LogWriter: &logBuf,
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	if app.StructuredLogger == nil {
		t.Fatal("expected non-nil app.StructuredLogger")
	}
	if app.RotatingLogPath == "" {
		t.Fatal("expected non-empty app.RotatingLogPath when DataDir is set")
	}

	// Verify observe.WithCorrelationID bridges automatically into app.StructuredLogger.
	reqCtx := observe.WithCorrelationID(ctx, "mvc-corr-7788")
	app.StructuredLogger.InfoContext(reqCtx, "mvc order created",
		slog.String("order_id", "ord-501"),
		slog.String("password", "mvc-secret-pass"),
		slog.String("api_key", "mvc-secret-key"),
	)

	// Verify dynamic level change via reusable MVC operation "logger.set_level".
	if _, err := app.ExecuteOperation(ctx, "logger.set_level", map[string]any{"level": "DEBUG"}); err != nil {
		t.Fatalf("logger.set_level failed: %v", err)
	}
	app.StructuredLogger.DebugContext(reqCtx, "debug detail after level update", slog.String("step", "validated"))

	// Trigger rotation via "logger.rotate" operation and reopen via "logger.reopen".
	if _, err := app.ExecuteOperation(ctx, "logger.rotate", nil); err != nil {
		t.Fatalf("logger.rotate failed: %v", err)
	}
	if _, err := app.ExecuteOperation(ctx, "logger.reopen", nil); err != nil {
		t.Fatalf("logger.reopen failed: %v", err)
	}
	app.StructuredLogger.InfoContext(reqCtx, "post-rotate record")

	if _, err := app.ExecuteOperation(ctx, "logger.flush", nil); err != nil {
		t.Fatalf("logger.flush failed: %v", err)
	}

	statusRaw, err := app.ExecuteOperation(ctx, "logger.status", nil)
	if err != nil {
		t.Fatalf("logger.status failed: %v", err)
	}
	statusMap := statusRaw.(map[string]any)
	st := statusMap["stats"].(rawlogger.StatsSnapshot)
	if st.AcceptedRecords < 3 || st.Rotations < 1 {
		t.Fatalf("unexpected logger.status stats: %+v", st)
	}

	recentRaw, err := app.ExecuteOperation(ctx, "logger.recent", map[string]any{"limit": 10})
	if err != nil {
		t.Fatalf("logger.recent failed: %v", err)
	}
	recent := recentRaw.([]rawlogger.CapturedEntry)
	if len(recent) < 3 {
		t.Fatalf("expected >= 3 recent entries, got %d", len(recent))
	}

	out := logBuf.String()
	if strings.Contains(out, "mvc-secret-pass") || strings.Contains(out, "mvc-secret-key") {
		t.Fatalf("MVC StructuredLogger leaked secret:\n%s", out)
	}
	if !strings.Contains(out, "mvc-corr-7788") || !strings.Contains(out, "debug detail after level update") {
		t.Fatalf("MVC StructuredLogger missing expected correlation ID or debug record:\n%s", out)
	}

	if _, err := os.Stat(app.RotatingLogPath); err != nil {
		t.Fatalf("expected active rotating log file at %q: %v", app.RotatingLogPath, err)
	}
}
