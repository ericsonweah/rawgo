package feature

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestFeatureEvaluation_Rollout_Targeting_KillSwitch_AndPrerequisites(t *testing.T) {
	eng := NewMemory()

	_ = eng.Upsert(Flag{
		Key:                "base-platform",
		Enabled:            true,
		RolloutBasisPoints: 10000,
	})
	_ = eng.Upsert(Flag{
		Key:                "ai-copilot-v2",
		Enabled:            true,
		Salt:               "exp-2026",
		RolloutBasisPoints: 5000, // 50%
		Prerequisites:      []string{"base-platform"},
		Rules: []TargetingRule{
			{
				ID:           "beta-tenants-and-cidr",
				ServeEnabled: true,
				ServeVariant: "pro-beta",
				Conditions: []Condition{
					{Attribute: "plan", Operator: OpIn, Values: []string{"enterprise", "pro"}},
					{Attribute: "app_version", Operator: OpSemVerGTE, Values: []string{"2.1.0"}},
					{Attribute: "ip", Operator: OpCIDR, Values: []string{"10.20.0.0/16"}},
				},
			},
		},
		Variants: []Variant{
			{Name: "control", Weight: 5000, Payload: map[string]any{"model": "gemini-3.8-flash"}},
			{Name: "treatment", Weight: 5000, Payload: map[string]any{"model": "gemini-3.8-pro"}},
		},
	})

	// 1. Targeting rule match (Enterprise + SemVer >= 2.1.0 + CIDR 10.20.0.0/16)
	resRule := eng.Evaluate("ai-copilot-v2", EvalContext{
		SubjectKey: "user-enterprise-1",
		Attributes: map[string]string{
			"plan":        "enterprise",
			"app_version": "2.4.1",
			"ip":          "10.20.5.99",
		},
	})
	if !resRule.Enabled || resRule.Reason != ReasonRuleMatch || resRule.Variant != "pro-beta" {
		t.Fatalf("expected rule match pro-beta, got %+v", resRule)
	}

	// 2. Verify 50% rollout distribution across 1,000 subjects
	included := 0
	for i := 0; i < 1000; i++ {
		sub := fmt.Sprintf("user-%d", i)
		r := eng.Evaluate("ai-copilot-v2", EvalContext{SubjectKey: sub})
		if r.Enabled {
			included++
			if r.Variant != "control" && r.Variant != "treatment" {
				t.Fatalf("expected variant assigned on enabled rollout, got %+v", r)
			}
		}
	}
	if included < 430 || included > 570 {
		t.Fatalf("expected ~500/1000 included in 50%% rollout, got %d", included)
	}

	// 3. KillSwitch overrides everything
	fl, _ := eng.Get("ai-copilot-v2")
	fl.KillSwitch = true
	_ = eng.Upsert(fl)
	resKill := eng.Evaluate("ai-copilot-v2", EvalContext{
		SubjectKey: "user-enterprise-1",
		Attributes: map[string]string{"plan": "enterprise", "app_version": "2.4.1", "ip": "10.20.5.99"},
	})
	if resKill.Enabled || resKill.Reason != ReasonKillSwitch {
		t.Fatalf("expected KILL_SWITCH to disable flag immediately, got %+v", resKill)
	}
}

func TestDurableWAL_TornTailRecovery_AndCompaction(t *testing.T) {
	dir := t.TempDir()
	eng, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if err := eng.Upsert(Flag{Key: "checkout-v3", Enabled: true, RolloutBasisPoints: 10000}); err != nil {
		t.Fatalf("Upsert failed: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Append torn tail bytes to flags.wal and verify recovery
	walPath := filepath.Join(dir, "flags.wal")
	f, err := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatalf("open wal failed: %v", err)
	}
	_, _ = f.Write([]byte{0x00, 0x00, 0x00, 0x50, 0xde, 0xad})
	_ = f.Close()

	eng2, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen after torn tail failed: %v", err)
	}
	defer eng2.Close()

	res := eng2.Evaluate("checkout-v3", EvalContext{SubjectKey: "u-1"})
	if !res.Enabled {
		t.Fatalf("expected checkout-v3 preserved after torn-tail recovery, got %+v", res)
	}
	if err := eng2.Compact(); err != nil {
		t.Fatalf("Compact failed: %v", err)
	}
}
