package feature

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"
)

func TestSignedFlagBundleApplyAndBatchEvaluation(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	now := time.Date(2026, 11, 19, 15, 0, 0, 0, time.UTC)

	flags := []Flag{
		{
			Key:                "checkout_v2",
			Enabled:            true,
			RolloutBasisPoints: 10000,
			Rules: []TargetingRule{
				{
					ID:           "vip-segment",
					ServeEnabled: true,
					ServeVariant: "instant-pay",
					Conditions: []Condition{
						{Attribute: "tier", Operator: OpEquals, Values: []string{"enterprise"}},
					},
				},
			},
			DefaultVariant: "standard",
		},
		{
			Key:                "experimental_ai",
			Enabled:            true,
			KillSwitch:         true,
			RolloutBasisPoints: 5000,
		},
	}

	bundle, err := SignFlagBundleEd25519("env_prod_01", 1, flags, priv, now)
	if err != nil {
		t.Fatalf("SignFlagBundleEd25519: %v", err)
	}
	if err := VerifyFlagBundleEd25519(bundle, pub); err != nil {
		t.Fatalf("VerifyFlagBundleEd25519: %v", err)
	}

	// Tampered bundle must fail signature check
	tampered := bundle
	tampered.Flags = []Flag{{Key: "checkout_v2", Enabled: false, RolloutBasisPoints: 0}}
	if err := VerifyFlagBundleEd25519(tampered, pub); !errors.Is(err, ErrInvalidFlagBundleSignature) {
		t.Fatalf("expected ErrInvalidFlagBundleSignature on tampered bundle, got %v", err)
	}

	eng := NewMemory()
	if err := eng.ApplySignedBundle(bundle, pub, 1); err != nil {
		t.Fatalf("ApplySignedBundle: %v", err)
	}
	if err := eng.ApplySignedBundle(bundle, pub, 2); !errors.Is(err, ErrStaleFlagBundleRevision) {
		t.Fatalf("expected ErrStaleFlagBundleRevision, got %v", err)
	}

	res := eng.EvaluateBatch(nil, EvalContext{
		SubjectKey: "usr_ada",
		Attributes: map[string]string{"tier": "enterprise"},
		Now:        now,
	})
	if len(res) != 2 {
		t.Fatalf("expected 2 batch evaluation results, got %d", len(res))
	}
	if !res[0].Enabled || res[0].Variant != "instant-pay" || res[0].Reason != ReasonRuleMatch {
		t.Fatalf("unexpected checkout_v2 evaluation: %+v", res[0])
	}
	if res[1].Enabled || res[1].Reason != ReasonKillSwitch {
		t.Fatalf("expected experimental_ai blocked by kill_switch, got %+v", res[1])
	}
}
