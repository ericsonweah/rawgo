// Domain MVC Verification Suite: Formal Methods, Dependent/Homotopy/Linear Type Kernels, Hybrid Control, Sheaf Cohomology & Stochastic Games.
package mvc_test

import (
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/absinterp"
	"github.com/ericsonweah/rawgo/primitives/cbf"
	"github.com/ericsonweah/rawgo/primitives/choreography"
	"github.com/ericsonweah/rawgo/primitives/cic"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/datalog"
	"github.com/ericsonweah/rawgo/primitives/ddl"
	"github.com/ericsonweah/rawgo/primitives/egraph"
	"github.com/ericsonweah/rawgo/primitives/garbled"
	"github.com/ericsonweah/rawgo/primitives/hinfinity"
	"github.com/ericsonweah/rawgo/primitives/hott"
	"github.com/ericsonweah/rawgo/primitives/hyperprop"
	"github.com/ericsonweah/rawgo/primitives/kat"
	"github.com/ericsonweah/rawgo/primitives/koopman"
	"github.com/ericsonweah/rawgo/primitives/linearlogic"
	"github.com/ericsonweah/rawgo/primitives/matrixprofile"
	"github.com/ericsonweah/rawgo/primitives/relyguarantee"
	"github.com/ericsonweah/rawgo/primitives/rhmpc"
	"github.com/ericsonweah/rawgo/primitives/seplogic"
	"github.com/ericsonweah/rawgo/primitives/sessiontype"
	"github.com/ericsonweah/rawgo/primitives/sheaf"
	"github.com/ericsonweah/rawgo/primitives/sketch"
	"github.com/ericsonweah/rawgo/primitives/tda"
	"github.com/ericsonweah/rawgo/primitives/timedauto"
	"github.com/ericsonweah/rawgo/primitives/waveletrg"
)

func TestWave19MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave19MVC",
		"APP_SECRET": "wave19-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer app.DB.Close()

	bundle := app.RegisterWave19AbsInterpGarbledSketchAndDatalogRuntime()
	_ = bundle

	absOut, err := app.ExecuteOperation(ctx, "wave19.absinterp.verify_guardrails", map[string]any{
		"spec": absinterp.GuardrailVerifierSpec{PolicyName: "mvc-pid", Preset: "clamped_hysteresis_autoscaler"},
	})
	if err != nil {
		t.Fatalf("wave19.absinterp.verify_guardrails: %v", err)
	}
	absRep := absOut.(*absinterp.GuardrailVerificationReport)
	if !absRep.GatePassed || absRep.SafetyScorePct != 100 {
		t.Fatalf("expected PROVEN_BOUNDED_STABLE 100%%, got %+v", absRep)
	}

	gcOut, err := app.ExecuteOperation(ctx, "wave19.garbled.sla_auction", map[string]any{
		"spec": garbled.SLAReserveAuctionSpec{AuctionLabel: "mvc-sla", Preset: "competitive_baremetal_reserve_clear"},
	})
	if err != nil {
		t.Fatalf("wave19.garbled.sla_auction: %v", err)
	}
	gcRep := gcOut.(*garbled.SLAReserveAuctionReport)
	if !gcRep.ReserveCleared || gcRep.Verdict != "CLEARED_PRIVATE_RESERVE" {
		t.Fatalf("expected CLEARED_PRIVATE_RESERVE, got %+v", gcRep)
	}

	skOut, err := app.ExecuteOperation(ctx, "wave19.sketch.ddos_window", map[string]any{
		"spec": sketch.DDoSSketchTelemetrySpec{WindowLabel: "mvc-ddos", Preset: "volumetric_syn_amplification_flood"},
	})
	if err != nil {
		t.Fatalf("wave19.sketch.ddos_window: %v", err)
	}
	skRep := skOut.(*sketch.DDoSSketchTelemetryReport)
	if !skRep.MitigationTriggered || skRep.Verdict != "MITIGATED_VOLUMETRIC_HEAVY_HITTER" {
		t.Fatalf("expected MITIGATED_VOLUMETRIC_HEAVY_HITTER, got %+v", skRep)
	}
	req := httptest.NewRequest(http.MethodGet, "/_rawgo/sketch/ddos-probe?preset=organic_multi_tenant_traffic", nil)
	rec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
	var httpRep sketch.DDoSSketchTelemetryReport
	if err := json.Unmarshal(rec.Body.Bytes(), &httpRep); err != nil || httpRep.Verdict != "NOMINAL_SUBLINEAR_CLEAN" {
		t.Fatalf("unexpected /_rawgo/sketch/ddos-probe response: %+v err=%v", httpRep, err)
	}

	dlOut, err := app.ExecuteOperation(ctx, "wave19.datalog.authz_provenance", map[string]any{
		"spec": datalog.DeductiveAuthzSpec{PolicyLabel: "mvc-authz", Preset: "transitive_jit_delegation_allow"},
	})
	if err != nil {
		t.Fatalf("wave19.datalog.authz_provenance: %v", err)
	}
	dlRep := dlOut.(*datalog.DeductiveAuthzReport)
	if !dlRep.Authorized || dlRep.Verdict != "ALLOW_PROVENANCE_CERTIFIED" || len(dlRep.MinimalRevocationCuts) == 0 {
		t.Fatalf("expected ALLOW_PROVENANCE_CERTIFIED with minimal revocation cuts, got %+v", dlRep)
	}
}

func TestWave20MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave20MVC",
		"APP_SECRET": "wave20-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer app.DB.Close()

	_ = app.RegisterWave20EGraphTimedAutoTDAAndSessionTypeRuntime()

	egOut, err := app.ExecuteOperation(ctx, "wave20.egraph.optimize_routing", map[string]any{
		"spec": egraph.EdgeRoutingOptimizerSpec{PlanName: "mvc-waf", Preset: "redundant_waf_regex_and_route_chain"},
	})
	if err != nil {
		t.Fatalf("wave20.egraph.optimize_routing: %v", err)
	}
	egRep := egOut.(*egraph.EdgeRoutingOptimizationReport)
	if !egRep.EquivalenceVerified || egRep.LatencyReductionPct < 45.0 {
		t.Fatalf("expected >=45%% E-Graph latency reduction, got %+v", egRep)
	}
	req := httptest.NewRequest(http.MethodGet, "/_rawgo/egraph/optimize?preset=multi_region_header_canary_router", nil)
	rec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
	var httpRep egraph.EdgeRoutingOptimizationReport
	if err := json.Unmarshal(rec.Body.Bytes(), &httpRep); err != nil || !httpRep.EquivalenceVerified {
		t.Fatalf("unexpected /_rawgo/egraph/optimize response: %+v err=%v", httpRep, err)
	}

	taOut, err := app.ExecuteOperation(ctx, "wave20.timedauto.verify_lease", map[string]any{
		"spec": timedauto.LeaseFencingProtocolSpec{ProtocolName: "mvc-lease", Preset: "fenced_grace_disjoint_lease"},
	})
	if err != nil {
		t.Fatalf("wave20.timedauto.verify_lease: %v", err)
	}
	taRep := taOut.(*timedauto.LeaseFencingVerificationReport)
	if !taRep.GateAllowed || taRep.Verdict != "CERTIFIED_SPLIT_BRAIN_FREE" {
		t.Fatalf("expected CERTIFIED_SPLIT_BRAIN_FREE, got %+v", taRep)
	}

	tdaOut, err := app.ExecuteOperation(ctx, "wave20.tda.detect_phase_shift", map[string]any{
		"spec": tda.TopologicalAnomalySpec{WindowLabel: "mvc-3d", Preset: "phase_coupled_limit_cycle_oscillation"},
	})
	if err != nil {
		t.Fatalf("wave20.tda.detect_phase_shift: %v", err)
	}
	tdaRep := tdaOut.(*tda.TopologicalAnomalyReport)
	if !tdaRep.AnomalyDetected || tdaRep.Verdict != "ANOMALY_H1_LIMIT_CYCLE_DETECTED" {
		t.Fatalf("expected ANOMALY_H1_LIMIT_CYCLE_DETECTED, got %+v", tdaRep)
	}

	stOut, err := app.ExecuteOperation(ctx, "wave20.sessiontype.verify_cutover", map[string]any{
		"spec": sessiontype.CutoverProtocolSpec{ProtocolName: "mvc-cutover", Preset: "well_typed_three_party_cutover"},
	})
	if err != nil {
		t.Fatalf("wave20.sessiontype.verify_cutover: %v", err)
	}
	stRep := stOut.(*sessiontype.CutoverProtocolFidelityReport)
	if !stRep.GatePassed || stRep.Verdict != "CERTIFIED_PROTOCOL_FIDELITY" {
		t.Fatalf("expected CERTIFIED_PROTOCOL_FIDELITY, got %+v", stRep)
	}
}

func TestWave21MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave21MVC",
		"APP_SECRET": "wave21-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer app.DB.Close()

	bundle := app.RegisterWave21KATDDLMatrixProfileAndSepLogicRuntime()

	katRep, err := bundle.VerifyNetKATPipeline(kat.NetKATPipelineSpec{
		PipelineName: "mvc-vlan-eq",
		Preset:       "equivalent_zero_trust_vlan_refactoring",
	})
	if err != nil || !katRep.GatePassed || !katRep.BisimilarEquivalent {
		t.Fatalf("VerifyNetKATPipeline failed: err=%v rep=%+v", err, katRep)
	}

	ddlRep, err := bundle.VerifyHybridSafetyDDL(ddl.HybridThermalSafetySpec{
		SystemName: "mvc-dvfs-node",
		Preset:     "certified_dvfs_thermal_envelope",
	})
	if err != nil || !ddlRep.GateAllowed || !ddlRep.DifferentialBarrierValid {
		t.Fatalf("VerifyHybridSafetyDDL failed: err=%v rep=%+v", err, ddlRep)
	}

	mpRep, err := bundle.DetectMatrixDiscord(matrixprofile.MatrixProfileAnomalySpec{
		StreamLabel: "mvc-gc-discord",
		Preset:      "amplitude_masked_gc_stall_discord",
	})
	if err != nil || !mpRep.DiscordDetected || !mpRep.ProfileExactVerified {
		t.Fatalf("DetectMatrixDiscord failed: err=%v rep=%+v", err, mpRep)
	}

	sepRep, err := bundle.VerifySeparationFrame(seplogic.WorkloadSeparationSpec{
		BundleName: "mvc-colocated",
		Preset:     "disjoint_co_located_tenant_frames",
	})
	if err != nil || !sepRep.GatePassed || !sepRep.FrameRulePreserved {
		t.Fatalf("VerifySeparationFrame failed: err=%v rep=%+v", err, sepRep)
	}

	if _, err := app.ExecuteOperation(ctx, "wave21.kat.verify_pipeline", map[string]any{
		"spec": kat.NetKATPipelineSpec{Preset: "equivalent_zero_trust_vlan_refactoring"},
	}); err != nil {
		t.Fatalf("ExecuteOperation wave21.kat.verify_pipeline: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/_rawgo/kat/verify?preset=equivalent_zero_trust_vlan_refactoring", nil)
	rec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /_rawgo/kat/verify, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestWave22MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave22MVC",
		"APP_SECRET": "wave22-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer app.DB.Close()

	bundle := app.RegisterWave22CICCBFKoopmanAndRelyGuaranteeRuntime()

	cicRep, err := bundle.VerifyDependentProofCIC(cic.DependentGovernanceSpec{
		CertificateLabel: "mvc-quorum-pcc",
		Preset:           "certified_dependent_quorum_witness",
	})
	if err != nil || !cicRep.GatePassed || !cicRep.BidirectionalTypeValid {
		t.Fatalf("VerifyDependentProofCIC failed: err=%v rep=%+v", err, cicRep)
	}

	cbfRep, err := bundle.FilterSafetyCBFQP(cbf.HostCBFSafetySpec{
		FilterName: "mvc-cbf-oom",
		Preset:     "boundary_oom_minimally_invasive_clamp",
	})
	if err != nil || !cbfRep.GateAllowed || !cbfRep.KKTOptimalVerified {
		t.Fatalf("FilterSafetyCBFQP failed: err=%v rep=%+v", err, cbfRep)
	}

	kpRep, err := bundle.ForecastKoopmanSpectrum(koopman.KoopmanSpectralSpec{
		ObservableWindow: "mvc-koopman-runaway",
		Preset:           "supercritical_hopf_queue_runaway",
	})
	if err != nil || !kpRep.InstabilityDetected || !kpRep.TraceConservationVerified {
		t.Fatalf("ForecastKoopmanSpectrum failed: err=%v rep=%+v", err, kpRep)
	}

	rgRep, err := bundle.VerifyRelyGuarantee(relyguarantee.RelyGuaranteeSpec{
		ChoreographyName: "mvc-expand-contract",
		Preset:           "expand_contract_fenced_non_interference",
	})
	if err != nil || !rgRep.GatePassed || !rgRep.AllPairsNonInterfering {
		t.Fatalf("VerifyRelyGuarantee failed: err=%v rep=%+v", err, rgRep)
	}

	if _, err := app.ExecuteOperation(ctx, "wave22.cic.verify_dependent_proof", map[string]any{
		"spec": cic.DependentGovernanceSpec{Preset: "certified_dependent_quorum_witness"},
	}); err != nil {
		t.Fatalf("ExecuteOperation wave22.cic.verify_dependent_proof: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/_rawgo/cic/verify?preset=certified_dependent_quorum_witness", nil)
	rec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /_rawgo/cic/verify, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestWave23MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave23MVC",
		"APP_SECRET": "wave23-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer app.DB.Close()

	bundle := app.RegisterWave23HoTTRHMPCWaveletRGAndChoreographyRuntime()

	hottRep, err := bundle.VerifyPushoutMergeHoTT(hott.HoTTPushoutMergeSpec{
		MergeName: "mvc-diamond-pushout",
		Preset:    "commuting_cubical_pushout_diamond",
	})
	if err != nil || !hottRep.GatePassed || !hottRep.KanSquareFillable {
		t.Fatalf("VerifyPushoutMergeHoTT failed: err=%v rep=%+v", err, hottRep)
	}

	mpcRep, err := bundle.OptimizeHorizonRHMPC(rhmpc.HostMPCSpec{
		ControllerName: "mvc-rhmpc-prewarm",
		Preset:         "anticipation_spike_smooth_prewarm",
		HorizonSteps:   8,
	})
	if err != nil || !mpcRep.GateAllowed || !mpcRep.ADMMConverged {
		t.Fatalf("OptimizeHorizonRHMPC failed: err=%v rep=%+v", err, mpcRep)
	}

	wrgRep, err := bundle.AnalyzeCascadeWaveletRG(waveletrg.WaveletRGSpec{
		StreamName: "mvc-cascade-stream",
		Preset:     "multifractal_binomial_microburst_cascade",
	})
	if err != nil || !wrgRep.CascadeAnomalyDetected || !wrgRep.ParsevalExactVerified {
		t.Fatalf("AnalyzeCascadeWaveletRG failed: err=%v rep=%+v", err, wrgRep)
	}

	mpstRep, err := bundle.CompileChoreographyMPST(choreography.ChoreographySpec{
		ProtocolName: "mvc-3party-cutover",
		Preset:       "realizable_three_party_canary_cutover",
	})
	if err != nil || !mpstRep.GatePassed || !mpstRep.KnowledgeOfChoiceValid || !mpstRep.OrphanMessageFree {
		t.Fatalf("CompileChoreographyMPST failed: err=%v rep=%+v", err, mpstRep)
	}

	if _, err := app.ExecuteOperation(ctx, "wave23.hott.verify_pushout_merge", map[string]any{
		"spec": hott.HoTTPushoutMergeSpec{Preset: "commuting_cubical_pushout_diamond"},
	}); err != nil {
		t.Fatalf("ExecuteOperation wave23.hott.verify_pushout_merge: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/_rawgo/hott/verify?preset=commuting_cubical_pushout_diamond", nil)
	rec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /_rawgo/hott/verify, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestWave24MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave24MVC",
		"APP_SECRET": "wave24-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer app.DB.Close()

	bundle := app.RegisterWave24LinearLogicHInfSheafAndHyperPropRuntime()

	llRep, err := bundle.VerifyProofNetLinearLogic(linearlogic.LinearLogicSpec{
		PolicyName:     "mvc-rotation-handoff",
		Preset:         "certified_linear_rotation_handoff",
		StrictLinear1X: true,
	})
	if err != nil || !llRep.GatePassed || !llRep.AllSwitchingsAcyclic {
		t.Fatalf("VerifyProofNetLinearLogic failed: err=%v rep=%+v", err, llRep)
	}

	hiRep, err := bundle.SynthesizeHInfinityGARE(hinfinity.HostHInfinitySpec{
		SynthesizerName: "mvc-hinf-shield",
		Preset:          "sub_gamma_minimax_burst_shield",
		GammaBudget:     1.35,
	})
	if err != nil || !hiRep.GateAllowed || !hiRep.GAREStabilizingVerified {
		t.Fatalf("SynthesizeHInfinityGARE failed: err=%v rep=%+v", err, hiRep)
	}

	shRep, err := bundle.VerifySheafCohomology(sheaf.SheafTopologySpec{
		MeshName: "mvc-anycast-sheaf",
		Preset:   "global_section_harmonic_consensus",
	})
	if err != nil || !shRep.GatePassed || !shRep.ZeroCoboundaryVerified {
		t.Fatalf("VerifySheafCohomology failed: err=%v rep=%+v", err, shRep)
	}

	hpRep, err := bundle.VerifyHyperLTLNonInterfere(hyperprop.HyperPropSpec{
		TargetHandlerName: "mvc-tenant-lookup",
		Preset:            "constant_time_blinded_tenant_isolation",
		EnforceConstTime:  true,
	})
	if err != nil || !hpRep.GatePassed || hpRep.MinEntropyLeakageBits != 0 {
		t.Fatalf("VerifyHyperLTLNonInterfere failed: err=%v rep=%+v", err, hpRep)
	}

	if _, err := app.ExecuteOperation(ctx, "wave24.linearlogic.verify_proof_net", map[string]any{
		"spec": linearlogic.LinearLogicSpec{Preset: "certified_linear_rotation_handoff"},
	}); err != nil {
		t.Fatalf("ExecuteOperation wave24.linearlogic.verify_proof_net: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/_rawgo/linearlogic/verify?preset=certified_linear_rotation_handoff", nil)
	rec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /_rawgo/linearlogic/verify, got %d: %s", rec.Code, rec.Body.String())
	}
}
