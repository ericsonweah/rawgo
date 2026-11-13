package logger_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/logger"
)

func ExampleNew_protectedJSONAndSlogInterop() {
	var buf bytes.Buffer

	policy := logger.DefaultRedactPolicy()
	policy.AllowKeys = []string{"token_count"}
	policy.Rules = []logger.RedactRule{
		{
			PathPattern: "payment.card_last4",
			Action:      logger.RedactMaskPartial,
			PrefixKeep:  2,
			SuffixKeep:  2,
		},
	}

	log, err := logger.New(logger.Config{
		Writer:         &buf,
		Format:         logger.FormatJSON,
		Level:          logger.LevelInfo,
		ExtractContext: true,
		Redact:         &policy,
	})
	if err != nil {
		panic(err)
	}
	defer func() { _ = log.Close(context.Background()) }()

	// Use directly or as a standard *slog.Logger.
	ctx := logger.WithCorrelationID(context.Background(), "corr-example-001")
	child := log.WithGroup("payment").With(
		slog.String("api_key", "sk_live_999999999"),
		slog.String("card_last4", "411122224444"),
	)
	child.InfoContext(ctx, "charge authorized",
		slog.Int("token_count", 3),
		slog.Int("amount_cents", 2500),
	)

	var rec map[string]any
	_ = json.Unmarshal(buf.Bytes(), &rec)
	payment := rec["payment"].(map[string]any)
	fmt.Printf("msg=%s corr=%s api_key=%s card=%s tokens=%v\n",
		rec["msg"], rec["correlation_id"], payment["api_key"], payment["card_last4"], payment["token_count"])
	// Output:
	// msg=charge authorized corr=corr-example-001 api_key=[REDACTED] card=41***44 tokens=3
}

func ExampleOpenRotatingFile_rotationAndGracefulCleanup() {
	tmpDir, err := os.MkdirTemp("", "rawgo-logger-example-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(tmpDir)

	logPath := filepath.Join(tmpDir, "service.log")
	log, err := logger.New(logger.Config{
		Format: logger.FormatJSON,
		Level:  logger.LevelInfo,
		File: &logger.RotationConfig{
			Path:       logPath,
			FileMode:   0o600,
			MaxBytes:   180,
			MaxBackups: 2,
			Compress:   true,
		},
		Async: logger.AsyncConfig{
			Enabled:          true,
			MaxQueuedRecords: 128,
			MaxQueuedBytes:   64 * 1024,
			Overflow:         logger.OverflowBlock,
		},
	})
	if err != nil {
		panic(err)
	}

	for i := 1; i <= 4; i++ {
		log.Info("audit event", slog.Int("step", i), slog.String("password", "hidden"))
	}

	// Flush and gracefully close, draining all queued records and syncing the file.
	if err := log.Close(context.Background()); err != nil {
		panic(err)
	}

	st := log.Stats()
	fmt.Printf("accepted=%d written=%d synced=%d rotations>=1:%v health=%s\n",
		st.AcceptedRecords, st.WrittenRecords, st.SyncedRecords, st.Rotations >= 1, st.Health)
	// Output:
	// accepted=4 written=4 synced=4 rotations>=1:true health=closed
}
