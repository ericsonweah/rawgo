package compliance

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"
)

func samplePassingProbes(now time.Time) []TechnicalEvidenceProbeResult {
	return []TechnicalEvidenceProbeResult{
		{
			EvidenceID: "ev-enc-01",
			Probe:      ProbeEncryptionAtRest,
			Component:  "storage.postgres_primary",
			Passed:     true,
			ObservedAt: now.Add(-30 * time.Minute),
			Parameters: map[string]string{"cipher": "AES-256-GCM", "kms_envelope": "true"},
			Detail:     "All regulated tables encrypted with AES-256-GCM per-tenant DEKs",
		},
		{
			EvidenceID: "ev-mfa-01",
			Probe:      ProbeMFAPRFEnforcement,
			Component:  "auth.webauthn_gateway",
			Passed:     true,
			ObservedAt: now.Add(-15 * time.Minute),
			Parameters: map[string]string{"mfa_mode": "webauthn-fido2-prf"},
			Detail:     "Hardware-bound WebAuthn PRF enforced on 100% of administrative & CDE sessions",
		},
		{
			EvidenceID: "ev-acme-01",
			Probe:      ProbeTLSACMERotation,
			Component:  "edge.acme_ari_manager",
			Passed:     true,
			ObservedAt: now.Add(-10 * time.Minute),
			Parameters: map[string]string{"tls_min": "1.3", "min_days_remaining": "61"},
			Detail:     "RFC 9773 ARI renewal active; all leaf certs > 60d validity remaining",
		},
		{
			EvidenceID: "ev-quorum-01",
			Probe:      ProbeKeyCeremonyQuorum,
			Component:  "kms.root_hsm_ceremony",
			Passed:     true,
			ObservedAt: now.Add(-2 * time.Hour),
			Parameters: map[string]string{"quorum": "3-of-5"},
			Detail:     "Shamir 3-of-5 split-custody root key ceremony verified",
		},
		{
			EvidenceID: "ev-audit-01",
			Probe:      ProbeImmutableAuditRetention,
			Component:  "audit.merkle_wal",
			Passed:     true,
			ObservedAt: now.Add(-5 * time.Minute),
			Parameters: map[string]string{"retention_days": "400", "hash_chain": "valid"},
			Detail:     "400-day WORM retention and unbroken SHA-256 chain verified",
		},
	}
}

func TestOSCALMultiFrameworkPostureStalenessDriftAndMerkleAuditBundle(t *testing.T) {
	catalog := NewDefaultOSCALCatalog()
	evalNow := time.Date(2026, 11, 16, 2, 0, 0, 0, time.UTC)

	// 1. All 5 technical probes passing & fresh -> 100% compliance across all 4 frameworks!
	probes := samplePassingProbes(evalNow)
	posture, err := EvaluateCompliancePosture(catalog, probes, PosturePolicy{
		TenantID:       "finhealth-global",
		EvaluationTime: evalNow,
		MaxEvidenceAge: 24 * time.Hour,
	})
	if err != nil {
		t.Fatalf("EvaluateCompliancePosture: %v", err)
	}
	if !posture.FullyCompliant || posture.OverallCoveragePercent != 100.0 || len(posture.ControlAssessments) != 20 {
		t.Fatalf("expected 100%% compliance across 20 controls, got %+v", posture)
	}
	for _, fw := range AllSupportedFrameworks() {
		sum, ok := posture.FrameworkSummaries[fw]
		if !ok || sum.TotalControls != 5 || sum.SatisfiedControls != 5 || sum.CoveragePercent != 100.0 {
			t.Fatalf("unexpected summary for %s: %+v", fw, sum)
		}
	}

	// 2. Stale TLS/ACME evidence (48h old) + failing Key Ceremony Quorum -> staleness & failing violations across all 4 frameworks!
	degraded := samplePassingProbes(evalNow)
	degraded[2].ObservedAt = evalNow.Add(-48 * time.Hour) // stale TLS/ACME rotation probe
	degraded[3].Passed = false                           // failing key-ceremony quorum
	degraded[3].Detail = "only 2-of-5 custodians attested"

	degPosture, err := EvaluateCompliancePosture(catalog, degraded, PosturePolicy{
		TenantID:       "finhealth-global",
		EvaluationTime: evalNow,
		MaxEvidenceAge: 24 * time.Hour,
	})
	if err != nil {
		t.Fatalf("EvaluateCompliancePosture degraded: %v", err)
	}
	if degPosture.FullyCompliant || len(degPosture.StalenessViolations) != 4 {
		t.Fatalf("expected 4 cross-framework staleness violations and FullyCompliant=false, got %+v", degPosture)
	}
	if degPosture.OverallCoveragePercent != 60.0 {
		t.Fatalf("expected 60.0%% coverage (3/5 probes healthy across 4 frameworks), got %.2f%%", degPosture.OverallCoveragePercent)
	}

	// 3. Configuration Drift Detection with cross-framework control impact mapping
	baseline := ConfigurationBaseline{
		BaselineID: "prod-baseline-2026-11",
		Components: []ComponentBaselineSpec{
			{
				Component: "auth.webauthn_gateway",
				Probe:     ProbeMFAPRFEnforcement,
				ExpectedSettings: map[string]string{
					"mfa_prf_required": "true",
					"allow_sms_otp":    "false",
				},
				ForbidExtraKeys: true,
			},
			{
				Component: "audit.merkle_wal",
				Probe:     ProbeImmutableAuditRetention,
				ExpectedSettings: map[string]string{
					"retention_days": "365",
					"worm_lock":      "enabled",
				},
			},
		},
	}

	// Clean live config -> zero drift
	cleanLive := []LiveComponentConfig{
		{
			Component: "auth.webauthn_gateway",
			Settings:  map[string]string{"mfa_prf_required": "true", "allow_sms_otp": "false"},
		},
		{
			Component: "audit.merkle_wal",
			Settings:  map[string]string{"retention_days": "365", "worm_lock": "enabled"},
		},
	}
	cleanDrift, err := DetectConfigurationDrift(catalog, baseline, cleanLive)
	if err != nil || cleanDrift.DriftDetected || len(cleanDrift.Violations) != 0 {
		t.Fatalf("expected zero drift on clean live state, got %+v (%v)", cleanDrift, err)
	}

	// Drifted live config: MFA PRF disabled + unapproved debug bypass + missing worm_lock
	driftedLive := []LiveComponentConfig{
		{
			Component: "auth.webauthn_gateway",
			Settings: map[string]string{
				"mfa_prf_required": "false",
				"allow_sms_otp":    "false",
				"debug_bypass":     "1",
			},
		},
		{
			Component: "audit.merkle_wal",
			Settings:  map[string]string{"retention_days": "365"},
		},
	}
	driftRep, err := DetectConfigurationDrift(catalog, baseline, driftedLive)
	if err != nil {
		t.Fatalf("DetectConfigurationDrift: %v", err)
	}
	if !driftRep.DriftDetected || len(driftRep.Violations) != 3 {
		t.Fatalf("expected 3 drift violations (modified, unapproved, missing), got %+v", driftRep)
	}
	for _, v := range driftRep.Violations {
		if len(v.ImpactedControls) != 4 {
			t.Fatalf("expected each probe drift to map across all 4 frameworks, got %+v", v.ImpactedControls)
		}
	}

	// 4. Seal & Verify Ed25519 + RFC 6962 SHA-256 Merkle Audit Evidence Bundle
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	bundle, err := SealAuditEvidenceBundle(posture, cleanDrift, probes, priv)
	if err != nil {
		t.Fatalf("SealAuditEvidenceBundle: %v", err)
	}
	if len(bundle.Leaves) != 26 { // 20 controls + 5 probes + 1 clean drift attestation
		t.Fatalf("expected 26 Merkle leaves, got %d", len(bundle.Leaves))
	}
	if err := VerifyAuditEvidenceBundle(bundle, pub); err != nil {
		t.Fatalf("VerifyAuditEvidenceBundle valid bundle failed: %v", err)
	}
	// Verify individual leaf Merkle inclusion proof directly
	if err := VerifyMerkleInclusionProof(bundle.Leaves[13], bundle.InclusionProofs[13], bundle.MerkleRootHex); err != nil {
		t.Fatalf("VerifyMerkleInclusionProof leaf 13 failed: %v", err)
	}

	// Tamper with a technical probe detail -> Merkle verification MUST fail closed!
	tampered := *bundle
	tamperedProbes := make([]TechnicalEvidenceProbeResult, len(bundle.EvidenceProbes))
	copy(tamperedProbes, bundle.EvidenceProbes)
	tamperedProbes[0].Detail = "forged detail after signing"
	tampered.EvidenceProbes = tamperedProbes
	if err := VerifyAuditEvidenceBundle(&tampered, pub); !errors.Is(err, ErrInvalidAuditBundle) {
		t.Fatalf("expected ErrInvalidAuditBundle on tampered probe leaf, got %v", err)
	}

	// Untrusted Ed25519 public key MUST fail closed!
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := VerifyAuditEvidenceBundle(bundle, otherPub); !errors.Is(err, ErrInvalidAuditBundle) {
		t.Fatalf("expected ErrInvalidAuditBundle with wrong trustedPub, got %v", err)
	}
}

func BenchmarkEvaluateCompliancePostureMultiFramework(b *testing.B) {
	cat := NewDefaultOSCALCatalog()
	now := time.Date(2026, 11, 16, 2, 0, 0, 0, time.UTC)
	probes := samplePassingProbes(now)
	pol := PosturePolicy{
		TenantID:       "bench-tenant",
		EvaluationTime: now,
		MaxEvidenceAge: 24 * time.Hour,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := EvaluateCompliancePosture(cat, probes, pol); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSealAndVerifyAuditEvidenceBundle(b *testing.B) {
	cat := NewDefaultOSCALCatalog()
	now := time.Date(2026, 11, 16, 2, 0, 0, 0, time.UTC)
	probes := samplePassingProbes(now)
	posture, err := EvaluateCompliancePosture(cat, probes, PosturePolicy{
		TenantID:       "bench-tenant",
		EvaluationTime: now,
	})
	if err != nil {
		b.Fatal(err)
	}
	drift := &ConfigurationDriftReport{BaselineID: "bench-base", CheckedAt: now}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bundle, err := SealAuditEvidenceBundle(posture, drift, probes, priv)
		if err != nil {
			b.Fatal(err)
		}
		if err := VerifyAuditEvidenceBundle(bundle, pub); err != nil {
			b.Fatal(err)
		}
	}
}
