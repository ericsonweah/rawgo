package ops_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	"github.com/ericsonweah/rawgo/primitives/config"
)

func TestConsolidatedDomainPrimitivesBridge(t *testing.T) {
	p := opspack.New()
	rep, err := p.VerifyConsolidatedDomainPrimitives(context.Background())
	if err != nil {
		t.Fatalf("VerifyConsolidatedDomainPrimitives: %v", err)
	}
	if rep["all_certified"] != true {
		t.Fatalf("expected all_certified=true, got %+v", rep)
	}
}

func TestOpsPackWave7PQCORAMAndTimedAuto(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_SECRET", "ops-wave7-pack-secret-0123456789")
	pack := opspack.New()
	if got := len(pack.Primitives()); got != 41 {
		t.Fatalf("len(ops.Primitives()) = %d, want 41", got)
	}

	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "ops.wave7.pqc_oram_timedauto", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(ops.wave7.pqc_oram_timedauto): %v", err)
	}
	opRep, ok := opRes.(*opspack.PQCORAMTimedAutoReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/ops/pqc-oram-timedauto", nil)
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ops/pqc-oram-timedauto = %d: %s", rec.Code, rec.Body.String())
	}

	var rep opspack.PQCORAMTimedAutoReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.PQCVersion != "v0.2.0" ||
		rep.ORAMVersion != "v0.2.0" ||
		rep.TimedAutoVersion != "v0.2.0" ||
		rep.MLDSA65PublicKeyBytes != 1952 ||
		rep.MLDSA65SignatureBytes != 3309 ||
		rep.SLHDSA128fSignatureBytes != 17088 ||
		!rep.MLDSANTTDecomposeVerified ||
		!rep.ORAMReadWriteVerified ||
		!rep.ORAMIndistinguishable ||
		!rep.TimedAutoExtraLUPlusCoarser ||
		!rep.TimedAutoWitnessReplayVerified {
		t.Fatalf("unexpected Wave 7 ops report: %+v", rep)
	}
}

func TestOpsPackWave8VaultCedarBDDSBOMAndPetri(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cfg := config.New()
	cfg.Set("APP_SECRET", "ops-wave8-pack-secret-0123456789")
	pack := opspack.New()
	if got := len(pack.Primitives()); got != 41 {
		t.Fatalf("len(ops.Primitives()) = %d, want 41", got)
	}

	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "ops.wave8.vault_cedar_bdd_sbom_petri", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation(ops.wave8.vault_cedar_bdd_sbom_petri): %v", err)
	}
	opRep, ok := opRes.(*opspack.VaultCedarBDDSBOMPetriReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/ops/vault-cedar-bdd-sbom-petri", nil)
	requesttest.AddCSRF(t, app.CSRF, req)
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ops/vault-cedar-bdd-sbom-petri = %d: %s", rec.Code, rec.Body.String())
	}

	var rep opspack.VaultCedarBDDSBOMPetriReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !rep.AllCertified ||
		rep.VaultVersion != "v0.2.0" ||
		rep.PolicyVersion != "v0.2.0" ||
		rep.BDDVersion != "v0.2.0" ||
		rep.SBOMVersion != "v0.2.0" ||
		rep.PetriVersion != "v0.2.0" ||
		!rep.TransitConvergentDeterministic ||
		!rep.TransitRewrapVerified ||
		!rep.TransitDualPQVerified ||
		!rep.VaultRekeyCompleted ||
		rep.LeaseCascadeRevokedCount != 2 ||
		!rep.CedarForbidOverridesVerified ||
		rep.CedarSymbolicEscalationCount == 0 ||
		!rep.CedarSymbolicCrossVerified ||
		rep.ZDDMinimalHittingSetsCount != 3 ||
		!rep.CTLAGAFHolds ||
		rep.CTLSatisfyingStates != 4 ||
		rep.BDDSiftFinalNodes > rep.BDDSiftInitialNodes ||
		rep.TransparencyLogTreeSize != 3 ||
		!rep.TransparencyInclusionVerified ||
		!rep.TransparencyConsistencyVerified ||
		!rep.VEXGateAdmitted ||
		!rep.PetriAtomicSettlementCertified ||
		!rep.PetriOmegaCoverabilityVerified {
		t.Fatalf("unexpected Wave 8 ops report: %+v", rep)
	}
}

func TestOpsPackWave9ACMEProvenanceComplianceTwoPCAndProcessMineEndToEnd(t *testing.T) {
	ctx := context.Background()
	pack := opspack.New()
	if got := len(pack.Primitives()); got != 41 {
		t.Fatalf("len(ops.Primitives()) = %d, want 41", got)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "ops-wave9-pack-secret-0123456789abcdef")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "ops.wave9.acme_provenance_compliance_twopc_processmine", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(ops.wave9.acme_provenance_compliance_twopc_processmine): %v", err)
	}
	opRep, ok := opRes.(*opspack.ACMEProvenanceComplianceTwoPCProcessMineReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/ops/acme-provenance-compliance-twopc-processmine", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ops/acme-provenance-compliance-twopc-processmine status=%d body=%s", rec.Code, rec.Body.String())
	}

	var rep opspack.ACMEProvenanceComplianceTwoPCProcessMineReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !rep.AllCertified ||
		rep.ACMEVersion != "v0.2.0" ||
		rep.ProvenanceVersion != "v0.2.0" ||
		rep.ComplianceVersion != "v0.2.0" ||
		rep.TwoPCVersion != "v0.2.0" ||
		rep.ProcessMineVersion != "v0.2.0" ||
		!rep.TLSALPN01DNSAndIPVerified ||
		!rep.ARICertIDAndHandlerVerified ||
		!rep.EABJWSVerified ||
		rep.SLSAHermeticLevelAchieved < 3 ||
		!rep.AuditEvidenceBundleVerified ||
		!rep.PresumedAbortRecoveryVerified ||
		!rep.ThreePCCommitted ||
		!rep.WoundWaitDeadlockFreeVerified ||
		!rep.WorkflowNetSoundnessVerified {
		t.Fatalf("unexpected Wave 9 Ops report: %+v", rep)
	}
}

func TestOpsPackWave10MLSTreeKEMReconcileAndVASSEndToEnd(t *testing.T) {
	ctx := context.Background()
	pack := opspack.New()
	if got := len(pack.Primitives()); got != 41 {
		t.Fatalf("len(ops.Primitives()) = %d, want 41", got)
	}

	cfg := config.New()
	cfg.Set("APP_SECRET", "ops-wave10-pack-secret-0123456789abcdef")
	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    t.TempDir(),
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	opRes, err := app.ExecuteOperation(ctx, "ops.wave10.mls_reconcile_vass", nil)
	if err != nil {
		t.Fatalf("ExecuteOperation(ops.wave10.mls_reconcile_vass): %v", err)
	}
	opRep, ok := opRes.(*opspack.MLSTreeKEMReconcileVASSReport)
	if !ok || !opRep.AllCertified {
		t.Fatalf("unexpected operation report: %#v", opRes)
	}

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/ops/mls-reconcile-vass", nil)
	requesttest.AddCSRF(t, app.CSRF, httpReq)
	app.Handler().ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/ops/mls-reconcile-vass status=%d body=%s", rec.Code, rec.Body.String())
	}

	var rep opspack.MLSTreeKEMReconcileVASSReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !rep.AllCertified ||
		rep.CryptoVersion != "v0.3.0" ||
		rep.ReconcileVersion != "v0.3.0" ||
		rep.VASSVersion != "v0.2.0" ||
		rep.MLSLogNCiphertextCount != 3 ||
		!rep.MLSEpochSynchronizedOK ||
		!rep.MLSPostRemovalEvictionVerified ||
		rep.DoubleRatchetOutOfOrderDelivered != 4 ||
		!rep.DoubleRatchetReplayRejected ||
		!rep.ReconcileCASConflictRejected ||
		!rep.ReconcileOwnerGCCascadedOK ||
		!rep.WorkQueueDirtyProcessingSerializedOK ||
		!rep.VASSCoverableWitnessVerified ||
		!rep.VASSUnboundedOmegaWitnessVerified ||
		!rep.VASSBoundedMutexVerified {
		t.Fatalf("unexpected Wave 10 Ops report: %+v", rep)
	}
}
