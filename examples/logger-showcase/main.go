// Package main demonstrates standalone consumption of github.com/ericsonweah/rawgo/primitives/logger
// in an ordinary Go application without importing github.com/ericsonweah/rawgo/mvc.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/ericsonweah/rawgo/primitives/logger"
)

// ShowcaseReport summarizes the outcome of running the standalone logger workflow.
type ShowcaseReport struct {
	ConsoleOutput  string
	ActiveFilePath string
	Stats          logger.StatsSnapshot
	RecentEntries  []logger.CapturedEntry
}

// RunShowcase executes a complete standalone logging workflow exercising:
//  1. Native log/slog interoperability and context correlation extraction.
//  2. Path-based, exact-key, fragment, partial-mask, hash, and value-pattern redaction.
//  3. Dynamic runtime redaction policy updates affecting prebound child loggers.
//  4. Bounded asynchronous buffering with rotating file sink and graceful Close.
func RunShowcase(logDir string) (*ShowcaseReport, error) {
	var consoleBuf bytes.Buffer
	logFile := filepath.Join(logDir, "orders-service.log")

	policy := logger.DefaultRedactPolicy()
	policy.StructureErrors = true
	policy.AllowKeys = []string{"token_count"}
	policy.Rules = []logger.RedactRule{
		{
			PathPattern: "checkout.internal_debug",
			Action:      logger.RedactRemove,
		},
		{
			PathPattern: "checkout.card_pan",
			Action:      logger.RedactMaskPartial,
			PrefixKeep:  4,
			SuffixKeep:  4,
		},
		{
			ExactKey: "customer_email",
			Action:   logger.RedactHash,
		},
	}

	appLogger, err := logger.New(logger.Config{
		Writer:               &consoleBuf,
		OwnWriter:            false,
		Format:               logger.FormatJSON,
		Level:                logger.LevelDebug,
		AddSource:            true,
		ExtractContext:       true,
		DedupeAttributes:     true,
		PreventKeyCollisions: true,
		StaticAttrs:          []slog.Attr{slog.String("service", "orders-standalone")},
		Redact:               &policy,
		RingCapacity:         32,
		File: &logger.RotationConfig{
			Path:       logFile,
			FileMode:   0o600,
			MaxBytes:   450,
			MaxBackups: 3,
			Compress:   true,
		},
		Async: logger.AsyncConfig{
			Enabled:          true,
			MaxQueuedRecords: 256,
			MaxQueuedBytes:   128 * 1024,
			Overflow:         logger.OverflowBlock,
			BlockTimeout:     time.Second,
		},
	})
	if err != nil {
		return nil, err
	}

	ctx := logger.WithCorrelationID(context.Background(), "corr-standalone-9001")
	tc := logger.NewTraceContext()
	ctx = logger.WithTraceContext(ctx, tc)
	ctx = logger.WithTenantID(ctx, "tenant-acme")

	checkoutLog := appLogger.WithGroup("checkout").With(
		slog.String("internal_debug", "drop-this-field"),
		slog.String("card_pan", "4111222233334444"),
		slog.String("api_key", "sk_live_secret_key_value"),
		slog.String("promo_code", "LAUNCH2026"),
	)

	checkoutLog.InfoContext(ctx, "checkout authorized",
		slog.String("customer_email", "buyer@example.com"),
		slog.Int("token_count", 2),
		slog.Int("amount_cents", 19900),
	)

	// Dynamically tighten redaction policy to redact checkout.promo_code on existing child logger.
	policy.Rules = append(policy.Rules, logger.RedactRule{
		PathPattern: "checkout.promo_code",
		Action:      logger.RedactReplace,
		Replacement: "[PROMO_REDACTED]",
	})
	appLogger.Redactor().UpdatePolicy(policy)

	checkoutLog.WarnContext(ctx, "payment gateway retry",
		logger.ErrAttr(errors.New("dial https://merchant:gatewayPass123@pay.example.com/v1/charge timed out")),
	)

	// Demonstrate that closing a derived child logger does not close the parent sink.
	if err := checkoutLog.Close(ctx); err != nil {
		return nil, err
	}
	appLogger.InfoContext(ctx, "order pipeline completed after child logger close")

	if err := appLogger.Flush(ctx); err != nil {
		return nil, err
	}
	if err := appLogger.Close(ctx); err != nil {
		return nil, err
	}

	return &ShowcaseReport{
		ConsoleOutput:  consoleBuf.String(),
		ActiveFilePath: logFile,
		Stats:          appLogger.Stats(),
		RecentEntries:  appLogger.RecentEntries(10),
	}, nil
}

func main() {
	tmpDir, err := os.MkdirTemp("", "rawgo-logger-showcase-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create temp dir: %v\n", err)
		os.Exit(1)
	}
	defer os.RemoveAll(tmpDir)

	rep, err := RunShowcase(tmpDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "showcase failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Standalone Logger Showcase OK: accepted=%d written=%d synced=%d rotations=%d\n",
		rep.Stats.AcceptedRecords, rep.Stats.WrittenRecords, rep.Stats.SyncedRecords, rep.Stats.Rotations)
}
