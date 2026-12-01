package reconcile

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ResourceSpec compares control-plane desired state against live observed host state for a single resource.
type ResourceSpec struct {
	Kind            string `json:"kind"` // "release", "waf_policy", "resilience_policy", "tls_cert", "worker"
	ResourceID      string `json:"resource_id"`
	EnvID           string `json:"env_id,omitempty"`
	DesiredHash     string `json:"desired_hash"`
	DesiredSummary  string `json:"desired_summary"`
	ObservedHash    string `json:"observed_hash"`
	ObservedSummary string `json:"observed_summary"`
	Healthy         bool   `json:"healthy"`
}

// DriftFinding describes a detected divergence between desired state and observed host state.
type DriftFinding struct {
	DriftID         string `json:"drift_id"`
	Kind            string `json:"kind"`
	ResourceID      string `json:"resource_id"`
	EnvID           string `json:"env_id,omitempty"`
	Severity        string `json:"severity"`   // "critical" or "warning"
	DriftType       string `json:"drift_type"` // "missing_on_host", "digest_mismatch", "unhealthy_runtime"
	DesiredSummary  string `json:"desired_summary"`
	ObservedSummary string `json:"observed_summary"`
	HealAction      string `json:"heal_action"`
}

// DriftEvaluationReport summarizes desired-vs-observed reconciliation status across a set of resources.
type DriftEvaluationReport struct {
	CheckedResources int            `json:"checked_resources"`
	InSyncCount      int            `json:"in_sync_count"`
	DriftedCount     int            `json:"drifted_count"`
	Status           string         `json:"status"` // "in_sync" or "drifted"
	Findings         []DriftFinding `json:"findings,omitempty"`
	EvaluatedAt      time.Time      `json:"evaluated_at"`
}

// SelfHealExecutionReport captures the auditable outcome and EffectLedger records of ExecuteSelfHealWithLedger.
type SelfHealExecutionReport struct {
	HealedCount    int            `json:"healed_count"`
	FailedCount    int            `json:"failed_count"`
	UncertainCount int            `json:"uncertain_count,omitempty"`
	BlockedCount   int            `json:"blocked_count,omitempty"`
	Errors         []string       `json:"errors,omitempty"`
	EffectRecords  []EffectRecord `json:"effect_records,omitempty"`
	ExecutedAt     time.Time      `json:"executed_at"`
}

// EvaluateDesiredStateDrift deterministically diffs desired resource specifications against live host observations.
func EvaluateDesiredStateDrift(specs []ResourceSpec, now time.Time) DriftEvaluationReport {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	rep := DriftEvaluationReport{
		CheckedResources: len(specs),
		Status:           "in_sync",
		EvaluatedAt:      now.UTC(),
	}

	sorted := make([]ResourceSpec, len(specs))
	copy(sorted, specs)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Kind != sorted[j].Kind {
			return sorted[i].Kind < sorted[j].Kind
		}
		return sorted[i].ResourceID < sorted[j].ResourceID
	})

	for idx, sp := range sorted {
		des := strings.TrimSpace(sp.DesiredHash)
		obs := strings.TrimSpace(sp.ObservedHash)
		if des != "" && obs == "" {
			rep.Findings = append(rep.Findings, DriftFinding{
				DriftID:         fmt.Sprintf("drift-%d-%s", idx+1, sp.Kind),
				Kind:            sp.Kind,
				ResourceID:      sp.ResourceID,
				EnvID:           sp.EnvID,
				Severity:        "critical",
				DriftType:       "missing_on_host",
				DesiredSummary:  sp.DesiredSummary,
				ObservedSummary: defaultSummary(sp.ObservedSummary, "absent on host"),
				HealAction:      healVerbForKind(sp.Kind),
			})
			continue
		}
		if des != "" && !strings.EqualFold(des, obs) {
			rep.Findings = append(rep.Findings, DriftFinding{
				DriftID:         fmt.Sprintf("drift-%d-%s", idx+1, sp.Kind),
				Kind:            sp.Kind,
				ResourceID:      sp.ResourceID,
				EnvID:           sp.EnvID,
				Severity:        "warning",
				DriftType:       "digest_mismatch",
				DesiredSummary:  sp.DesiredSummary,
				ObservedSummary: defaultSummary(sp.ObservedSummary, obs),
				HealAction:      healVerbForKind(sp.Kind),
			})
			continue
		}
		if !sp.Healthy {
			rep.Findings = append(rep.Findings, DriftFinding{
				DriftID:         fmt.Sprintf("drift-%d-%s", idx+1, sp.Kind),
				Kind:            sp.Kind,
				ResourceID:      sp.ResourceID,
				EnvID:           sp.EnvID,
				Severity:        "critical",
				DriftType:       "unhealthy_runtime",
				DesiredSummary:  sp.DesiredSummary,
				ObservedSummary: defaultSummary(sp.ObservedSummary, "runtime process unhealthy"),
				HealAction:      healVerbForKind(sp.Kind),
			})
			continue
		}
		rep.InSyncCount++
	}

	rep.DriftedCount = len(rep.Findings)
	if rep.DriftedCount > 0 {
		rep.Status = "drifted"
	}
	return rep
}

// ExecuteSelfHealWithLedger runs healer sequentially against each DriftFinding while persisting
// begin/outcome records into ledger (or a bounded in-memory EffectLedger when ledger is nil).
// Keys with an unresolved in-flight or uncertain effect in ledger fail closed without blind re-execution.
func ExecuteSelfHealWithLedger(
	ctx context.Context,
	ledger EffectLedger,
	findings []DriftFinding,
	healer func(context.Context, DriftFinding) error,
) (*SelfHealExecutionReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rep := &SelfHealExecutionReport{
		ExecutedAt: time.Now().UTC(),
	}
	if len(findings) == 0 || healer == nil {
		return rep, nil
	}
	ownsLedger := false
	if ledger == nil {
		capHint := len(findings) * 2
		if capHint < 256 {
			capHint = 256
		}
		ledger = NewMemoryEffectLedger(capHint)
		ownsLedger = true
	}
	if ownsLedger {
		defer func() { _ = ledger.Close() }()
	}

	for i, f := range findings {
		if err := ctx.Err(); err != nil {
			rep.FailedCount++
			rep.Errors = append(rep.Errors, err.Error())
			return rep, err
		}
		key := Key{Namespace: f.EnvID, Kind: f.Kind, Name: f.ResourceID}
		now := time.Now().UTC()
		opID := fmt.Sprintf("heal-%d-%s-%d", i+1, f.DriftID, now.UnixNano())
		rec := EffectRecord{
			Key:             key,
			OperationID:     opID,
			Step:            "self_heal",
			DesiredRevision: defaultSummary(f.DesiredSummary, "1"),
			Description:     f.HealAction,
			Status:          EffectStatusInFlight,
			StartedAt:       now,
			UpdatedAt:       now,
		}
		if beginErr := ledger.RecordBegin(ctx, rec); beginErr != nil {
			rep.FailedCount++
			if errors.Is(beginErr, ErrUncertainEffectPending) {
				rep.BlockedCount++
			}
			rep.Errors = append(rep.Errors, fmt.Sprintf("%s/%s: %v", f.Kind, f.ResourceID, beginErr))
			continue
		}

		if err := healer(ctx, f); err != nil {
			rep.FailedCount++
			rep.Errors = append(rep.Errors, fmt.Sprintf("%s/%s: %v", f.Kind, f.ResourceID, err))
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrUncertainEffectPending) {
				rec.Status = EffectStatusUncertain
				rep.UncertainCount++
			} else {
				rec.Status = EffectStatusAbortedAbsent
			}
			rec.ErrorText = err.Error()
			rec.UpdatedAt = time.Now().UTC()
			_ = ledger.RecordUpdate(ctx, rec)
			rep.EffectRecords = append(rep.EffectRecords, rec.Clone())
			continue
		}

		rep.HealedCount++
		rec.Status = EffectStatusCommitted
		rec.UpdatedAt = time.Now().UTC()
		_ = ledger.RecordUpdate(ctx, rec)
		rep.EffectRecords = append(rep.EffectRecords, rec.Clone())
	}
	return rep, nil
}

// ExecuteSelfHealPlan runs healer sequentially against each DriftFinding while recording begin/complete entries
// in an in-memory EffectLedger so interrupted or failed heal actions remain auditable.
func ExecuteSelfHealPlan(
	ctx context.Context,
	findings []DriftFinding,
	healer func(context.Context, DriftFinding) error,
) (healed int, failed int, errMessages []string) {
	rep, _ := ExecuteSelfHealWithLedger(ctx, nil, findings, healer)
	if rep == nil {
		return 0, 0, nil
	}
	return rep.HealedCount, rep.FailedCount, rep.Errors
}

func healVerbForKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "release":
		return "re-activate desired release & restart supervised process"
	case "waf_policy":
		return "re-push OWASP Edge WAF policy to HostAgent"
	case "resilience_policy":
		return "re-push bulkhead & circuit-breaker policy to HostAgent"
	case "wasm_plugin":
		return "re-deploy fuel-metered Wasm edge plugin to HostAgent"
	case "tls_cert":
		return "re-install SNI X.509 certificate pair on HostAgent"
	default:
		return "converge resource on HostAgent"
	}
}

func defaultSummary(val, fallback string) string {
	if strings.TrimSpace(val) != "" {
		return val
	}
	return fallback
}
