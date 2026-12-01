package reconcile

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEvaluateDesiredStateDriftSelfHealLedgerAndCLI(t *testing.T) {
	now := time.Date(2026, 11, 19, 18, 30, 0, 0, time.UTC)
	specs := []ResourceSpec{
		{
			Kind:            "release",
			ResourceID:      "env-prod",
			EnvID:           "env-prod",
			DesiredHash:     "rel-v2",
			DesiredSummary:  "rel-v2",
			ObservedHash:    "rel-v2",
			ObservedSummary: "rel-v2",
			Healthy:         true,
		},
		{
			Kind:            "waf_policy",
			ResourceID:      "wafpol-prod",
			EnvID:           "env-prod",
			DesiredHash:     "enforce:40",
			DesiredSummary:  "enforce (score 40)",
			ObservedHash:    "",
			ObservedSummary: "",
			Healthy:         false,
		},
		{
			Kind:            "resilience_policy",
			ResourceID:      "respol-prod",
			EnvID:           "env-prod",
			DesiredHash:     "bh:64:cb:5",
			DesiredSummary:  "bulkhead 64 / trip 5",
			ObservedHash:    "bh:16:cb:5",
			ObservedSummary: "bulkhead 16 / trip 5",
			Healthy:         true,
		},
	}

	rep := EvaluateDesiredStateDrift(specs, now)
	if rep.Status != "drifted" || rep.InSyncCount != 1 || rep.DriftedCount != 2 {
		t.Fatalf("expected 1 in_sync and 2 drifted resources, got %+v", rep)
	}

	// 1. Backwards-compatible ExecuteSelfHealPlan check
	var healedKinds []string
	healed, failed, errs := ExecuteSelfHealPlan(context.Background(), rep.Findings, func(_ context.Context, f DriftFinding) error {
		healedKinds = append(healedKinds, f.Kind)
		return nil
	})
	if healed != 2 || failed != 0 || len(errs) != 0 || len(healedKinds) != 2 {
		t.Fatalf("unexpected self-heal execution: healed=%d failed=%d errs=%v", healed, failed, errs)
	}

	// 2. Auditable ExecuteSelfHealWithLedger + uncertainty barrier check
	ledger := NewMemoryEffectLedger(64)
	defer func() { _ = ledger.Close() }()

	healRep, err := ExecuteSelfHealWithLedger(context.Background(), ledger, rep.Findings, func(_ context.Context, f DriftFinding) error {
		if f.Kind == "waf_policy" {
			return context.DeadlineExceeded
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ExecuteSelfHealWithLedger: %v", err)
	}
	if healRep.HealedCount != 1 || healRep.UncertainCount != 1 || len(healRep.EffectRecords) != 2 {
		t.Fatalf("expected 1 committed and 1 uncertain effect record, got %+v", healRep)
	}

	// Blind retry on waf_policy must be blocked by UncertainEffectError until resolved
	retryCalled := false
	retryRep, err := ExecuteSelfHealWithLedger(context.Background(), ledger, rep.Findings[:2], func(_ context.Context, f DriftFinding) error {
		if f.Kind == "waf_policy" {
			retryCalled = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("retry ExecuteSelfHealWithLedger: %v", err)
	}
	if retryCalled || retryRep.BlockedCount != 1 {
		t.Fatalf("expected uncertain effect barrier to block blind waf_policy retry, got called=%v rep=%+v", retryCalled, retryRep)
	}

	// 3. Standalone CLI self-test & drift-check
	var out, errOut bytes.Buffer
	if code := RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("RunCLI self-test failed code=%d stderr=%s", code, errOut.String())
	}
	var stRep ReconcileSelfTestReport
	if err := json.Unmarshal(out.Bytes(), &stRep); err != nil || !stRep.OK || !stRep.UncertainRetryBlocked {
		t.Fatalf("unexpected self-test report: %+v err=%v", stRep, err)
	}

	specsFile := filepath.Join(t.TempDir(), "specs.json")
	rawSpecs, _ := json.Marshal(specs)
	if err := os.WriteFile(specsFile, rawSpecs, 0o600); err != nil {
		t.Fatalf("write specs: %v", err)
	}
	out.Reset()
	errOut.Reset()
	// Drifted specs exit with code 1 and valid JSON report
	if code := RunCLI(context.Background(), []string{"drift-check", "--file", specsFile, "--json"}, &out, &errOut); code != 1 {
		t.Fatalf("expected exit code 1 for drifted specs, got %d stderr=%s", code, errOut.String())
	}
	var dcRep DriftEvaluationReport
	if err := json.Unmarshal(out.Bytes(), &dcRep); err != nil || dcRep.DriftedCount != 2 {
		t.Fatalf("unexpected drift-check report: %+v err=%v", dcRep, err)
	}
}
