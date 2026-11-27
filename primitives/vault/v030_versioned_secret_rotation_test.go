package vault_test

import (
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/vault"
)

func TestRotateTenantSecretWithGraceAndDualVersionExpiry(t *testing.T) {
	v, err := vault.Open(t.TempDir())
	if err != nil {
		t.Fatalf("vault.Open: %v", err)
	}
	if _, err := v.Initialize(2, 3); err != nil {
		t.Fatalf("Initialize: %v", err)
	}

	if err := v.PutTenantSecret("org_alpha", "org_alpha", "envs/env_1/DB_PASS", map[string]string{
		"value": "initial-secret-v1",
	}); err != nil {
		t.Fatalf("PutTenantSecret: %v", err)
	}

	t0 := time.Date(2026, time.November, 19, 12, 0, 0, 0, time.UTC)
	meta, newVal, err := v.RotateTenantSecretWithGrace("org_alpha", "org_alpha", "envs/env_1/DB_PASS", "value", vault.SecretRotationSpec{
		Prefix:      "rfsec_",
		LengthBytes: 16,
		GraceTTL:    30 * time.Minute,
	}, t0)
	if err != nil {
		t.Fatalf("RotateTenantSecretWithGrace: %v", err)
	}
	if meta.Version != 2 || !meta.DualActive || newVal == "initial-secret-v1" {
		t.Fatalf("unexpected rotation result: meta=%+v", meta)
	}

	// Within 30m grace window -> both current and previous are active!
	cur, prev, ver, dual, err := v.ResolveActiveTenantSecretVersions("org_alpha", "org_alpha", "envs/env_1/DB_PASS", "value", t0.Add(15*time.Minute))
	if err != nil || !dual || ver != 2 || cur != newVal || prev != "initial-secret-v1" {
		t.Fatalf("expected dual-active secret during grace window, got cur=%q prev=%q ver=%d dual=%v err=%v", cur, prev, ver, dual, err)
	}

	// After 30m grace window expires -> previous secret is automatically retired!
	cur2, prev2, _, dual2, err := v.ResolveActiveTenantSecretVersions("org_alpha", "org_alpha", "envs/env_1/DB_PASS", "value", t0.Add(31*time.Minute))
	if err != nil || dual2 || prev2 != "" || cur2 != newVal {
		t.Fatalf("expected previous secret expired after GraceTTL, got cur=%q prev=%q dual=%v err=%v", cur2, prev2, dual2, err)
	}

	// Cross-tenant rotation MUST be denied and audited
	if _, _, err := v.RotateTenantSecretWithGrace("org_intruder", "org_alpha", "envs/env_1/DB_PASS", "value", vault.SecretRotationSpec{}, t0); err == nil {
		t.Fatalf("expected cross-tenant rotation denial")
	}
}
