package reconcile

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// ReconcileSelfTestReport captures the structured output of `rawgo-reconcile self-test`.
type ReconcileSelfTestReport struct {
	OK                       bool   `json:"ok"`
	Version                  string `json:"version"`
	DriftedDetected          int    `json:"drifted_detected"`
	HealedCount              int    `json:"healed_count"`
	UncertainRetryBlocked    bool   `json:"uncertain_retry_blocked"`
	EffectLedgerEntriesCount int    `json:"effect_ledger_entries_count"`
}

// RunCLI executes the standalone rawgo-reconcile CLI (0=in_sync/ok, 1=drifted/failed, 2=usage error).
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-reconcile: context cancelled: %v\n", err)
		return 1
	}
	if len(args) == 0 {
		printReconcileCLIUsage(stderr)
		return 2
	}

	sub := strings.TrimSpace(args[0])
	rest := args[1:]
	switch sub {
	case "-h", "--help", "help":
		printReconcileCLIUsage(stdout)
		return 0
	case "version", "--version":
		_, _ = fmt.Fprintf(stdout, "rawgo-reconcile %s\n", Version)
		return 0
	case "self-test":
		return runReconcileSelfTestCLI(ctx, rest, stdout, stderr)
	case "drift-check":
		return runReconcileDriftCheckCLI(ctx, rest, stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-reconcile: unknown subcommand %q\n", sub)
		printReconcileCLIUsage(stderr)
		return 2
	}
}

func printReconcileCLIUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-reconcile <subcommand> [flags]")
	_, _ = fmt.Fprintln(w, "Subcommands:")
	_, _ = fmt.Fprintln(w, "  self-test    [--json]                     Verify desired-state drift diffing, EffectLedger self-heal & uncertainty barrier")
	_, _ = fmt.Fprintln(w, "  drift-check  --file <specs.json> [--json] Diff desired vs observed ResourceSpecs (exit 0=in_sync, 1=drifted)")
	_, _ = fmt.Fprintln(w, "  version                                   Print semantic version")
}

func runReconcileSelfTestCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := ctx.Err(); err != nil {
		return 1
	}

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	specs := []ResourceSpec{
		{Kind: "release", ResourceID: "api-prod", EnvID: "prod", DesiredHash: "sha256:v2", ObservedHash: "sha256:v2", Healthy: true},
		{Kind: "waf_policy", ResourceID: "edge-waf", EnvID: "prod", DesiredHash: "enforce:40", ObservedHash: "", Healthy: false},
		{Kind: "tls_cert", ResourceID: "sni-wildcard", EnvID: "prod", DesiredHash: "cert-dec26", ObservedHash: "cert-nov26", Healthy: true},
	}
	drift := EvaluateDesiredStateDrift(specs, now)
	ledger := NewMemoryEffectLedger(64)
	defer func() { _ = ledger.Close() }()

	healRep, err := ExecuteSelfHealWithLedger(ctx, ledger, drift.Findings, func(_ context.Context, _ DriftFinding) error {
		return nil
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-reconcile self-test: heal error: %v\n", err)
		return 1
	}

	// Verify uncertain external effect blocks blind retry on the same resource key.
	uncertainFinding := []DriftFinding{{
		DriftID:    "drift-uncertain",
		Kind:       "release",
		ResourceID: "db-primary",
		EnvID:      "prod",
		HealAction: "promote standby",
	}}
	_, _ = ExecuteSelfHealWithLedger(ctx, ledger, uncertainFinding, func(_ context.Context, _ DriftFinding) error {
		return context.DeadlineExceeded
	})
	retryRep, _ := ExecuteSelfHealWithLedger(ctx, ledger, uncertainFinding, func(_ context.Context, _ DriftFinding) error {
		return nil
	})

	blocked := retryRep != nil && retryRep.BlockedCount == 1 && retryRep.HealedCount == 0
	ok := drift.DriftedCount == 2 && healRep.HealedCount == 2 && blocked

	rep := ReconcileSelfTestReport{
		OK:                       ok,
		Version:                  Version,
		DriftedDetected:          drift.DriftedCount,
		HealedCount:              healRep.HealedCount,
		UncertainRetryBlocked:    blocked,
		EffectLedgerEntriesCount: len(healRep.EffectRecords),
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	} else {
		_, _ = fmt.Fprintf(stdout, "rawgo-reconcile self-test: ok=%v drifted=%d healed=%d uncertain_blocked=%v\n",
			rep.OK, rep.DriftedDetected, rep.HealedCount, rep.UncertainRetryBlocked)
	}
	if !ok {
		return 1
	}
	return 0
}

func runReconcileDriftCheckCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("drift-check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	filePath := fs.String("file", "", "Path to JSON array of ResourceSpec entries")
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*filePath) == "" {
		_, _ = fmt.Fprintln(stderr, "rawgo-reconcile drift-check: --file is required")
		return 2
	}
	if err := ctx.Err(); err != nil {
		return 1
	}

	raw, err := os.ReadFile(*filePath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-reconcile drift-check: read %s: %v\n", *filePath, err)
		return 2
	}
	var specs []ResourceSpec
	if err := json.Unmarshal(raw, &specs); err != nil {
		_, _ = fmt.Fprintf(stderr, "rawgo-reconcile drift-check: invalid JSON in %s: %v\n", *filePath, err)
		return 2
	}

	rep := EvaluateDesiredStateDrift(specs, time.Now().UTC())
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	} else {
		_, _ = fmt.Fprintf(stdout, "rawgo-reconcile drift-check: status=%s checked=%d in_sync=%d drifted=%d\n",
			rep.Status, rep.CheckedResources, rep.InSyncCount, rep.DriftedCount)
	}
	if rep.DriftedCount > 0 {
		return 1
	}
	return 0
}
