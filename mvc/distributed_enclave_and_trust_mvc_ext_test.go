// Domain MVC Verification Suite: Distributed Consensus, Confidential Enclaves, Zero-Knowledge Proofs, Erasure Coding & Formal Safety Gates.
package mvc_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/auction"
	"github.com/ericsonweah/rawgo/primitives/buchi"
	"github.com/ericsonweah/rawgo/primitives/causal"
	"github.com/ericsonweah/rawgo/primitives/cdc"
	"github.com/ericsonweah/rawgo/primitives/config"
	pidcontrol "github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/crdt"
	"github.com/ericsonweah/rawgo/primitives/crypto"
	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/erasure"
	"github.com/ericsonweah/rawgo/primitives/fhe"
	"github.com/ericsonweah/rawgo/primitives/merkle"
	"github.com/ericsonweah/rawgo/primitives/mpc"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/olap"
	"github.com/ericsonweah/rawgo/primitives/oram"
	"github.com/ericsonweah/rawgo/primitives/petri"
	"github.com/ericsonweah/rawgo/primitives/policy"
	"github.com/ericsonweah/rawgo/primitives/pqc"
	"github.com/ericsonweah/rawgo/primitives/privacy"
	"github.com/ericsonweah/rawgo/primitives/raft"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/sim"
	"github.com/ericsonweah/rawgo/primitives/sinkhorn"
	"github.com/ericsonweah/rawgo/primitives/smt"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	"github.com/ericsonweah/rawgo/primitives/wasm"
	"github.com/ericsonweah/rawgo/primitives/workflow"
	"github.com/ericsonweah/rawgo/primitives/zkp"
)

func TestWave10ObservabilityWasmDriftAndPQCRuntimeComposition(t *testing.T) {
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave10MVC",
		"APP_SECRET": "wave10-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	traceReg := telemetry.NewHostTraceRegistry()
	traceReg.SetPolicy(telemetry.HostTracePolicy{
		Host:               "mvc10.rawgo.test",
		Enabled:            true,
		SampleRatePct:      100,
		AlwaysSampleErrors: true,
		SlowThresholdMS:    50,
	})
	wasmReg := wasm.NewHostEdgeWasmRegistry()
	if _, err := wasmReg.DeployHostPlugin(wasm.HostWasmPluginPolicy{
		Host:            "mvc10.rawgo.test",
		Enabled:         true,
		PluginName:      "mvc-stamp",
		Preset:          "header_stamp",
		MaxFuel:         20_000,
		ResponseHeaders: map[string]string{"X-MVC-Wasm": "ok"},
	}); err != nil {
		t.Fatalf("DeployHostPlugin: %v", err)
	}

	app.RegisterWave10ObservabilityWasmDriftAndPQCRuntime(traceReg, wasmReg)

	stack := traceReg.Middleware(wasmReg.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	req := httptest.NewRequest(http.MethodGet, "http://mvc10.rawgo.test/ping", nil)
	rec := httptest.NewRecorder()
	stack.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("X-MVC-Wasm") != "ok" || rec.Header().Get("X-RawGo-Trace-Id") == "" {
		t.Fatalf("unexpected Wasm/Trace response: status=%d hdr=%v", rec.Code, rec.Header())
	}

	ctx := context.Background()
	trOut, err := app.ExecuteOperation(ctx, "w3c_traces.metrics", map[string]any{"host": "mvc10.rawgo.test"})
	if err != nil || trOut.(telemetry.HostTraceMetrics).SampledTraces != 1 {
		t.Fatalf("unexpected trace metrics via MVC: %+v err=%v", trOut, err)
	}

	wmOut, err := app.ExecuteOperation(ctx, "edge_wasm.metrics", map[string]any{"host": "mvc10.rawgo.test"})
	if err != nil || wmOut.(wasm.HostWasmPluginMetrics).AllowedCount != 1 {
		t.Fatalf("unexpected wasm metrics via MVC: %+v err=%v", wmOut, err)
	}

	now := time.Date(2026, 11, 19, 18, 45, 0, 0, time.UTC)
	drOut, err := app.ExecuteOperation(ctx, "reconcile.evaluate_drift", map[string]any{
		"specs": []reconcile.ResourceSpec{
			{Kind: "release", ResourceID: "env-1", DesiredHash: "rel-2", ObservedHash: "rel-1", Healthy: true},
		},
		"now": now,
	})
	if err != nil || drOut.(reconcile.DriftEvaluationReport).DriftedCount != 1 {
		t.Fatalf("unexpected drift report via MVC: %+v err=%v", drOut, err)
	}

	key, err := pqc.GenerateHybridPQCSigningKey("mvc-pqc-1", pqc.MLDSA65, now)
	if err != nil {
		t.Fatalf("GenerateHybridPQCSigningKey: %v", err)
	}
	sum := sha256.Sum256([]byte("mvc-wave10-artifact"))
	pqcOut, err := app.ExecuteOperation(ctx, "pqc.sign_and_verify", map[string]any{
		"key":             key,
		"subject":         "release:mvc-10",
		"artifact_sha256": hex.EncodeToString(sum[:]),
		"now":             now,
	})
	if err != nil || pqcOut.(pqc.HybridPQCAttestation).MLDSASigBase64 == "" {
		t.Fatalf("unexpected PQC attestation via MVC: %+v err=%v", pqcOut, err)
	}
}

func TestWave11ConsensusChaosEgressAndProfilerRuntimeComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave11MVC",
		"APP_SECRET": "wave11-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer app.DB.Close()

	quorum, err := raft.OpenControlPlaneQuorumCoordinator("mvc-ha", t.TempDir(), []string{"n1", "n2", "n3"}, nil)
	if err != nil {
		t.Fatalf("OpenControlPlaneQuorumCoordinator: %v", err)
	}
	defer quorum.Close()

	bundle := app.RegisterWave11ConsensusChaosEgressAndProfilerRuntime(quorum, nil, nil)
	app.Router.Get("/ping", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	rawSum, err := app.ExecuteOperation(ctx, "wave11.raft.summary", nil)
	if err != nil {
		t.Fatalf("wave11.raft.summary: %v", err)
	}
	if sum := rawSum.(raft.QuorumClusterSummary); !sum.QuorumHealthy || sum.LeaderID == "" {
		t.Fatalf("expected healthy Raft quorum via MVC operation, got %+v", sum)
	}

	bundle.Chaos.StartGameDay(resilience.HostChaosGameDayPolicy{
		Host:              "mvc11.rawgo.test",
		GameDayID:         "gd_mvc",
		Enabled:           true,
		Seed:              7,
		FaultType:         resilience.FaultHTTPStatus,
		Probability:       1.0,
		HTTPStatus:        http.StatusServiceUnavailable,
		DurationSeconds:   60,
		MaxInjectedFaults: 1,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://mvc11.rawgo.test/ping", nil)
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("X-RawGo-Chaos-GameDay") != "gd_mvc" {
		t.Fatalf("expected 503 chaos fault on MVC route, got code=%d hdr=%q", rec.Code, rec.Header().Get("X-RawGo-Chaos-GameDay"))
	}

	if _, err := bundle.Egress.SetPolicy(security.HostEgressFirewallPolicy{
		ScopeID:              "env_mvc",
		Enabled:              true,
		Mode:                 "enforce",
		AllowedDomains:       []string{"api.firstprinciple.dev"},
		BlockPrivateMetadata: true,
	}); err != nil {
		t.Fatalf("Egress.SetPolicy: %v", err)
	}
	egRec := httptest.NewRecorder()
	egReq := httptest.NewRequest(http.MethodGet, "http://mvc11.rawgo.test/_rawgo/egress/check?scope=env_mvc&target=http://169.254.169.254/latest/meta-data", nil)
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, egRec, egReq)
	if egRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 metadata egress block on /_rawgo/egress/check, got %d", egRec.Code)
	}

	rawProf, err := app.ExecuteOperation(ctx, "wave11.profile.capture", map[string]any{"focus": "goroutine"})
	if err != nil {
		t.Fatalf("wave11.profile.capture: %v", err)
	}
	if snap := rawProf.(observe.LiveRuntimeProfileSnapshot); len(snap.Frames) == 0 || snap.NumGoroutine < 1 {
		t.Fatalf("expected populated flamegraph snapshot from MVC operation, got %+v", snap)
	}
}

func TestWave12GeoDNSEnclaveCDCAndAutoscalerRuntimeComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave12MVC",
		"APP_SECRET": "wave12-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer app.DB.Close()

	bundle := app.RegisterWave12GeoDNSEnclaveCDCAndAutoscalerRuntime(nil, nil, nil)

	bundle.GeoDNS.UpsertPolicy(discovery.GeoRoutingPolicy{
		PolicyID:       "geo_mvc",
		Domain:         "mvc12.rawgo.test",
		Enabled:        true,
		LatencyBiasPct: 85,
		Endpoints: []discovery.GeoEndpoint{
			{EndpointID: "iad", Region: "us-east", TargetHost: "iad.mvc12.test", Weight: 100, ObservedLatencyMS: 10, Healthy: true},
			{EndpointID: "fra", Region: "eu-central", TargetHost: "fra.mvc12.test", Weight: 100, ObservedLatencyMS: 12, Healthy: true},
		},
	})
	geoRec := httptest.NewRecorder()
	geoReq := httptest.NewRequest(http.MethodGet, "http://mvc12.rawgo.test/_rawgo/geodns/resolve?policy_id=geo_mvc&client_region=eu-central", nil)
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, geoRec, geoReq)
	if geoRec.Code != http.StatusOK || !strings.Contains(geoRec.Body.String(), `"selected_region":"eu-central"`) {
		t.Fatalf("expected eu-central Geo-DNS resolution on MVC route, got code=%d body=%s", geoRec.Code, geoRec.Body.String())
	}

	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Now().UTC()
	regs := crypto.HostMeasurementRegisters{
		EnclaveProfile: "tpm2-quote",
		PCR0Hex:        strings.Repeat("a", 64),
		PCR4Hex:        strings.Repeat("b", 64),
		PCR7Hex:        strings.Repeat("c", 64),
	}
	q, err := crypto.GenerateHostAttestationQuote("srv_mvc_1", "nonce123", regs, priv, now)
	if err != nil {
		t.Fatalf("GenerateHostAttestationQuote: %v", err)
	}
	if err := bundle.VerifyQuote(q, "nonce123", crypto.AttestationBaselinePolicy{AllowedPCR4: []string{regs.PCR4Hex}}, now); err != nil {
		t.Fatalf("VerifyQuote failed: %v", err)
	}

	bundle.CDCStream.AppendMutation("org_mvc", "service", "svc_1", cdc.CDCOpInsert, "op@fpl.test", map[string]any{"replicas": 2}, now)
	rawRep, err := app.ExecuteOperation(ctx, "wave12.cdc.replay", map[string]any{"tenant_id": "org_mvc", "entity_type": "service"})
	if err != nil {
		t.Fatalf("wave12.cdc.replay: %v", err)
	}
	if rep := rawRep.(cdc.ReplayProjectionResult); rep.ActiveEntityCount != 1 || !rep.ChainVerified {
		t.Fatalf("unexpected CDC replay result: %+v", rep)
	}

	bundle.Autoscaler.ConfigurePolicy(pidcontrol.AutoscalerPolicy{
		ScopeID:            "env_mvc",
		Enabled:            true,
		MinReplicas:        1,
		MaxReplicas:        5,
		TargetP95LatencyMS: 80,
	})
	rawScale, err := app.ExecuteOperation(ctx, "wave12.autoscaler.evaluate", map[string]any{
		"scope_id":         "env_mvc",
		"p95_latency_ms":   240.0,
		"active_in_flight": int64(32),
		"queue_lag":        int64(60),
	})
	if err != nil {
		t.Fatalf("wave12.autoscaler.evaluate: %v", err)
	}
	if dec := rawScale.(pidcontrol.AutoscaleDecision); dec.Action != "scale_out" || dec.DesiredReplicas <= 1 {
		t.Fatalf("expected PID scale_out via MVC operation, got %+v", dec)
	}
}

func TestWave13MVCComposition(t *testing.T) {
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave13MVC",
		"APP_SECRET": "wave13-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer app.DB.Close()

	b := app.RegisterWave13PrivacyGatekeeperCRDTAndSandboxRuntime(nil, nil, nil, nil)

	_, err = b.Privacy.SetPolicy(privacy.DefaultPIIRedactionPolicy("org_mvc"))
	if err != nil {
		t.Fatalf("Privacy.SetPolicy: %v", err)
	}
	resPriv, err := app.ExecuteOperation(context.Background(), "wave13.privacy.scrub", map[string]any{
		"scope_id":     "org_mvc",
		"payload":      "login email=ops@rawgo.dev token=Bearer sk_live_1234567890abcdef",
		"raw_metric":   50.0,
		"cohort_count": 10,
	})
	if err != nil {
		t.Fatalf("wave13.privacy.scrub: %v", err)
	}
	rcpt := resPriv.(privacy.RedactionReceipt)
	if rcpt.TotalRedactions < 2 || !b.Privacy.VerifyReceipt(rcpt) {
		t.Fatalf("unexpected MVC privacy receipt: %+v", rcpt)
	}

	_, err = b.Gatekeeper.InstallBundle("org_mvc", policy.Bundle{ID: "mvc_bndl", Version: "v1"})
	if err != nil {
		t.Fatalf("Gatekeeper.InstallBundle: %v", err)
	}
	resPol, err := app.ExecuteOperation(context.Background(), "wave13.policy.admit", map[string]any{
		"scope_id": "org_mvc",
		"spec": policy.AdmissionWorkloadSpec{
			Subject:            "admin@rawgo.dev",
			Action:             "deploy",
			Resource:           "env:production/core",
			ActorRole:          "admin",
			EnvironmentKind:    "production",
			HasPQCSignature:    true,
			EnclavePCRVerified: true,
		},
	})
	if err != nil {
		t.Fatalf("wave13.policy.admit: %v", err)
	}
	verdict := resPol.(policy.AdmissionVerdict)
	if !verdict.Allowed {
		t.Fatalf("expected admitted verdict, got %+v", verdict)
	}

	_, _ = b.CRDTMesh.ApplyMutation(crdt.EdgeMeshMutation{MeshID: "mesh_mvc", ReplicaID: "edge-1", Kind: "set_register", Key: "tls.min", Value: "1.3"})
	_, _ = b.CRDTMesh.EnsureReplica("mesh_mvc", "edge-2", "eu-west")
	_, _ = b.CRDTMesh.SyncAntiEntropy("mesh_mvc")

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/_rawgo/crdt/status?mesh_id=mesh_mvc", nil)
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"converged":true`) {
		t.Fatalf("unexpected /_rawgo/crdt/status response: %d %s", rec.Code, rec.Body.String())
	}

	_, err = b.Sandbox.SetProfile(security.DefaultBehavioralSandboxProfile("srv_mvc"))
	if err != nil {
		t.Fatalf("Sandbox.SetProfile: %v", err)
	}
	resSb, err := app.ExecuteOperation(context.Background(), "wave13.sandbox.audit", map[string]any{
		"scope_id": "srv_mvc",
		"event":    security.BehavioralEvent{WorkloadID: "worker-1", Category: "syscall", Syscall: "bpf"},
	})
	if err != nil {
		t.Fatalf("wave13.sandbox.audit: %v", err)
	}
	sbVerdict := resSb.(security.BehavioralVerdict)
	if sbVerdict.Allowed || !sbVerdict.Quarantined {
		t.Fatalf("expected bpf syscall blocked + quarantined, got %+v", sbVerdict)
	}
}

func TestWave14MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave14MVC",
		"APP_SECRET": "wave14-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer app.DB.Close()

	b := app.RegisterWave14ZKPBFTCeremonySagaAndOLAPLakehouseRuntime(nil, nil, nil, nil)

	resZKP, err := app.ExecuteOperation(ctx, "wave14.zkp.audit", map[string]any{
		"scope_id":          "org_mvc",
		"audit_id":          "zk_mvc_1",
		"quotas":            []zkp.QuotaMetricWitness{{MetricName: "servers", SecretUsed: 2, PublicCap: 5}},
		"assets_minor":      []int64{100_000},
		"liabilities_minor": []int64{40_000},
		"min_buffer_minor":  int64(10_000),
	})
	if err != nil {
		t.Fatalf("wave14.zkp.audit: %v", err)
	}
	if rep := resZKP.(zkp.SolvencyAndQuotaVerificationReport); !rep.Verified || !rep.SchnorrAnchorVerified {
		t.Fatalf("unexpected ZKP verification report: %+v", rep)
	}

	st, shares, err := b.ThresholdMPC.StartCeremony("cer_mvc", 2, []string{"c1", "c2", "c3"}, "mvc-epoch-1")
	if err != nil {
		t.Fatalf("StartCeremony: %v", err)
	}
	for _, idx := range []int{0, 1} {
		p, _ := mpc.ProducePartialEvaluation(shares[idx], st.ChallengeTag)
		st, _, err = b.ThresholdMPC.SubmitPartial(p)
		if err != nil {
			t.Fatalf("SubmitPartial: %v", err)
		}
	}
	seal, _, err := b.BFTLedger.FinalizeCeremonyTranscript("org_mvc", "cer_mvc", nil, nil, "", map[string]any{"fp": st.DerivedKeyFingerprint})
	if err != nil || !seal.Finalized || !st.QuorumReached {
		t.Fatalf("BFT+MPC ceremony failed: err=%v st=%+v seal=%+v", err, st, seal)
	}

	resSaga, err := app.ExecuteOperation(ctx, "wave14.saga.execute", map[string]any{
		"run_id":       "saga_mvc_1",
		"saga_name":    "mvc-cutover",
		"tenant_id":    "org_mvc",
		"fail_step_id": "warm_canary",
	})
	if err != nil {
		t.Fatalf("wave14.saga.execute: %v", err)
	}
	if sg := resSaga.(workflow.SagaExecutionSummary); sg.Outcome != "compensated" || sg.CompensatedSteps != 2 {
		t.Fatalf("expected compensated saga, got %+v", sg)
	}

	_, _ = b.Lakehouse.IngestBatch("org_mvc", olap.SyntheticTelemetryBatch("srv_mvc", 80))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/_rawgo/olap/rollup?scope_id=org_mvc&group_by=region", nil)
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"matched_rows":80`) {
		t.Fatalf("unexpected /_rawgo/olap/rollup response: %d %s", rec.Code, rec.Body.String())
	}
}

func TestWave15MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave15MVC",
		"APP_SECRET": "wave15-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer app.DB.Close()

	b := app.RegisterWave15FHEWasmCausalAndSudoQuorumRuntime(nil, nil, nil)

	pk, _, err := b.BlindBilling.EnsureTenantKey("org_mvc", 512, nil, false)
	if err != nil {
		t.Fatalf("EnsureTenantKey: %v", err)
	}
	env1, _ := fhe.EncryptHostUsageSample(pk, "org_mvc", fhe.BlindHostUsagePlaintext{
		HostID:          "srv_mvc_1",
		EpochID:         "ep1",
		ComputeMinutes:  150,
		EgressGB:        12,
		TenThousandReqs: 40,
	})
	if _, err := b.BlindBilling.SubmitEncryptedEnvelope(env1); err != nil {
		t.Fatalf("SubmitEncryptedEnvelope: %v", err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/_rawgo/fhe/aggregate?tenant_id=org_mvc", nil)
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"envelopes_aggregated":1`) {
		t.Fatalf("unexpected /_rawgo/fhe/aggregate response: %d %s", rec.Code, rec.Body.String())
	}
	unsealed, _, err := b.BlindBilling.UnsealAggregateSettlement("org_mvc")
	if err != nil || !unsealed.HomomorphicVerified || unsealed.TotalComputeMinutes != 150 {
		t.Fatalf("unexpected UnsealAggregateSettlement: err=%v %+v", err, unsealed)
	}

	if _, err := b.ComponentHost.DeploySandbox(wasm.WitCapabilitySpec{
		SandboxID:            "sbx_mvc",
		Preset:               "wit_header_guard",
		AllowedCapabilities:  []string{wasm.CapWitHTTPHeadersRW},
		DeterministicRestore: true,
	}); err != nil {
		t.Fatalf("DeploySandbox: %v", err)
	}
	wRes, err := app.ExecuteOperation(ctx, "wave15.wasm.invoke", map[string]any{
		"sandbox_id": "sbx_mvc",
		"input":      wasm.ComponentInvocationInput{RequestPath: "/mvc", HeaderToken: "ok"},
	})
	if err != nil {
		t.Fatalf("wave15.wasm.invoke: %v", err)
	}
	if rc := wRes.(wasm.ComponentInvocationReceipt); rc.Verdict != "allowed" || !rc.SnapshotRestored {
		t.Fatalf("expected allowed + snapshot_restored receipt, got %+v", rc)
	}

	cRes, err := app.ExecuteOperation(ctx, "wave15.causal.correlate", map[string]any{
		"policy": causal.SLOBurnPolicy{ServiceName: "mvc-api", TargetAvailability: 99.9},
		"observation": causal.SLOBurnWindowObservation{
			FastTotalRequests: 5000,
			FastErrorRequests: 120,
			SlowTotalRequests: 20000,
			SlowErrorRequests: 220,
			WindowTotalReqs:   50000,
			WindowErrorReqs:   25,
			ObservedP95MS:     290,
		},
		"events": []causal.IncidentChangeEvent{
			{
				EventID:             "ev_deploy",
				NodeID:              "deploy:mvc-api",
				Kind:                "deploy_release",
				Title:               "Release rel_mvc_88",
				TargetEdges:         []string{"symptom"},
				OccurredMinutesAgo:  4,
				PreChangeErrorRate:  0.001,
				PostChangeErrorRate: 0.024,
			},
		},
	})
	if err != nil {
		t.Fatalf("wave15.causal.correlate: %v", err)
	}
	if rep := cRes.(causal.IncidentCausalReport); rep.TopRootCauseID != "ev_deploy" || rep.SLOBurn.Severity != "page_critical" {
		t.Fatalf("unexpected causal report: %+v", rep)
	}

	aAuth, _, _ := b.SudoQuorum.ProvisionHardwareSecurityKey("u1", "a@mvc.test", "A Key")
	bAuth, _, _ := b.SudoQuorum.ProvisionHardwareSecurityKey("u2", "b@mvc.test", "B Key")
	o1, _ := b.SudoQuorum.BeginSudoReauth("u1", "org_mvc", "prod.delete")
	r1, _ := json.Marshal(o1)
	as1, _ := aAuth.GetAssertion(r1, "http://localhost:8080")
	tk1, err := b.SudoQuorum.VerifySudoReauth(o1.CeremonyID, "u1", "http://localhost:8080", as1)
	if err != nil {
		t.Fatalf("VerifySudoReauth u1: %v", err)
	}
	cer, _ := b.SudoQuorum.CreateDualControlRequest("org_mvc", "prod.delete", "env:prod", "cleanup", "u1", "a@mvc.test", 2, &tk1)
	o2, _ := b.SudoQuorum.BeginSudoReauth("u2", "org_mvc", "prod.delete")
	r2, _ := json.Marshal(o2)
	as2, _ := bAuth.GetAssertion(r2, "http://localhost:8080")
	tk2, _ := b.SudoQuorum.VerifySudoReauth(o2.CeremonyID, "u2", "http://localhost:8080", as2)
	sealed, err := b.SudoQuorum.ApproveDualControlRequest(cer.RequestID, "u2", "b@mvc.test", tk2)
	if err != nil || sealed.Status != "quorum_sealed" {
		t.Fatalf("expected quorum_sealed, err=%v %+v", err, sealed)
	}
}

func TestWave16MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave16MVC",
		"APP_SECRET": "wave16-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer app.DB.Close()

	bundle := app.RegisterWave16ErasureBuchiPIRAndSpotAuctionRuntime(nil, nil, nil)

	arch, err := bundle.ErasureVault.DisperseArchive(erasure.GeoVaultEncodeInput{
		ArchiveLabel: "mvc-wal-archive",
		DataShards:   4,
		ParityShards: 2,
		Payload:      []byte("rawgo-mvc-wave16-erasure-payload"),
	})
	if err != nil || arch.TotalShards != 6 {
		t.Fatalf("DisperseArchive failed: arch=%+v err=%v", arch, err)
	}
	req := httptest.NewRequest(http.MethodGet, "/_rawgo/erasure/archives", nil)
	rec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /_rawgo/erasure/archives, got %d", rec.Code)
	}
	var listed []erasure.GeoVaultArchiveSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil || len(listed) != 1 {
		t.Fatalf("expected 1 archive in JSON response, got len=%d err=%v", len(listed), err)
	}

	ltlOut, err := app.ExecuteOperation(ctx, "wave16.buchi.verify_cutover", map[string]any{
		"spec": buchi.ReleaseCutoverSpec{ReleaseName: "v20-canary", Preset: "safe_fenced_canary"},
	})
	if err != nil {
		t.Fatalf("wave16.buchi.verify_cutover failed: %v", err)
	}
	ltlRep := ltlOut.(buchi.DeploymentSafetyCheckReport)
	if !ltlRep.AllInvariantsHold || ltlRep.GateVerdict != "APPROVED" {
		t.Fatalf("expected APPROVED LTL verdict, got %+v", ltlRep)
	}

	pirOut, err := app.ExecuteOperation(ctx, "wave16.pir.screen_secret", map[string]any{
		"tenant_id":    "org_mvc",
		"label":        "compromised-demo",
		"subject_kind": "operator_credential",
		"secret":       "password123",
		"mode":         "xor_2server_it_pir",
	})
	if err != nil {
		t.Fatalf("wave16.pir.screen_secret failed: %v", err)
	}
	pirRec := pirOut.(crypto.PIRBreachScreenReceipt)
	if !pirRec.Compromised || !pirRec.ZeroKnowledgeVerified {
		t.Fatalf("expected compromised PIR receipt, got %+v", pirRec)
	}

	spotOut, err := app.ExecuteOperation(ctx, "wave16.auction.clear_spot", map[string]any{
		"round_label": "mvc-spot-round",
	})
	if err != nil {
		t.Fatalf("wave16.auction.clear_spot failed: %v", err)
	}
	spotRep := spotOut.(auction.SpotPlacementRoundReport)
	if !spotRep.IndividuallyRational || !spotRep.IncentiveCompatible || len(spotRep.Placements) == 0 {
		t.Fatalf("expected IR+DSIC spot auction report, got %+v", spotRep)
	}
}

func TestWave17MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave17MVC",
		"APP_SECRET": "wave17-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer app.DB.Close()

	bundle := app.RegisterWave17MerklePSISimAndReproRuntime(nil, nil)

	for i := 0; i < 3; i++ {
		if _, _, _, err := bundle.TransparencyLog.AppendRecord("mvc.release", "rel-v21", []byte("artifact-manifest")); err != nil {
			t.Fatalf("AppendRecord: %v", err)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/_rawgo/transparency/checkpoint", nil)
	rec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /_rawgo/transparency/checkpoint, got %d", rec.Code)
	}
	var sth merkle.SignedTreeHead
	if err := json.Unmarshal(rec.Body.Bytes(), &sth); err != nil || sth.TreeSize != 3 {
		t.Fatalf("expected tree_size=3 in STH, got %+v err=%v", sth, err)
	}

	gossipOut, err := app.ExecuteOperation(ctx, "wave17.merkle.audit_gossip", map[string]any{
		"inject_split_view": false,
		"min_quorum":        2,
	})
	if err != nil {
		t.Fatalf("wave17.merkle.audit_gossip: %v", err)
	}
	gossipRep := gossipOut.(merkle.GossipSplitViewAuditReport)
	if gossipRep.Verdict != "CONSISTENT_QUORUM" || !gossipRep.QuorumSatisfied {
		t.Fatalf("expected CONSISTENT_QUORUM, got %+v", gossipRep)
	}

	psiOut, err := app.ExecuteOperation(ctx, "wave17.mpc.cohort_sql", map[string]any{
		"query": mpc.ConfidentialCohortQuery{
			TenantCohortLabel:  "mvc_orgs",
			PartnerCohortLabel: "mvc_marketplace",
			MinKAnonymity:      3,
			TenantRecords: []mpc.CohortMemberRecord{
				{MemberID: "u1@example.com", MetricMinor: 5000, Converted: true},
				{MemberID: "u2@example.com", MetricMinor: 7000, Converted: true},
				{MemberID: "u3@example.com", MetricMinor: 9000, Converted: true},
			},
			PartnerRecords: []mpc.CohortMemberRecord{
				{MemberID: "u1@example.com", MetricMinor: 1000, Converted: true},
				{MemberID: "u2@example.com", MetricMinor: 2000, Converted: true},
				{MemberID: "u3@example.com", MetricMinor: 3000, Converted: false},
			},
		},
	})
	if err != nil {
		t.Fatalf("wave17.mpc.cohort_sql: %v", err)
	}
	psiRep := psiOut.(*mpc.ConfidentialCohortSQLReport)
	if psiRep.IntersectionCardinality != 3 || psiRep.ConfidentialTenantSumMinor != 21000 || !psiRep.SPDZMACVerified {
		t.Fatalf("unexpected PSI SQL report: %+v", psiRep)
	}

	twinOut, err := app.ExecuteOperation(ctx, "wave17.sim.cutover_twin", map[string]any{
		"scenario": sim.CutoverTwinScenario{
			ScenarioLabel:         "mvc-canary-twin",
			TargetRPS:             150,
			BaseServiceLatencyMS:  15,
			WorkerReplicas:        3,
			PerReplicaConcurrency: 4,
			DurationSec:           6,
			Seed:                  777,
		},
	})
	if err != nil {
		t.Fatalf("wave17.sim.cutover_twin: %v", err)
	}
	twinRep := twinOut.(*sim.CutoverTwinReport)
	if !twinRep.GatePassed || twinRep.Verdict != "SAFE_TO_ROLLOUT" {
		t.Fatalf("expected SAFE_TO_ROLLOUT, got %+v", twinRep)
	}

	stageDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(stageDir, "manifest.json"), []byte(`{"ok":true}`), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	reproOut, err := app.ExecuteOperation(ctx, "wave17.sbom.verify_repro", map[string]any{
		"options": sbom.CanonicalTarOptions{
			ArtifactLabel: "mvc-stage-v21",
			HostID:        "srv_mvc_01",
			SourcePath:    stageDir,
		},
	})
	if err != nil {
		t.Fatalf("wave17.sbom.verify_repro: %v", err)
	}
	reproRep := reproOut.(*sbom.ReproducibilityVerificationReport)
	if !reproRep.BitForBitIdentical || !reproRep.GateAllowed {
		t.Fatalf("expected bit-for-bit reproducible receipt, got %+v", reproRep)
	}
}

func TestWave18MVCComposition(t *testing.T) {
	ctx := context.Background()
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave18MVC",
		"APP_SECRET": "wave18-mvc-secret-0123456789abcdef012345678",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer app.DB.Close()

	bundle := app.RegisterWave18SMTORAMSinkhornAndPetriRuntime(nil)

	smtOut, err := app.ExecuteOperation(ctx, "wave18.smt.prove_policy", map[string]any{
		"spec": smt.PolicyReachabilitySpec{PolicyName: "mvc-fw-iam", Preset: "zero_trust_hardened"},
	})
	if err != nil {
		t.Fatalf("wave18.smt.prove_policy: %v", err)
	}
	smtRep := smtOut.(*smt.PolicyReachabilityReport)
	if !smtRep.GatePassed || smtRep.ProvenCount != 4 {
		t.Fatalf("expected 4/4 proven SMT theorems, got %+v", smtRep)
	}

	oramOut, err := app.ExecuteOperation(ctx, "wave18.oram.put_secret", map[string]any{
		"tenant_id": "org_mvc",
		"label":     "ROOT_HMAC_KEY",
		"secret":    []byte("super-secret-oram-value"),
	})
	if err != nil {
		t.Fatalf("wave18.oram.put_secret: %v", err)
	}
	oramRec := oramOut.(oram.ObliviousVaultAccessReceipt)
	if !oramRec.AccessPatternUniform || oramRec.BucketsReencryptedOnOp <= 0 {
		t.Fatalf("unexpected ORAM receipt: %+v", oramRec)
	}
	req := httptest.NewRequest(http.MethodGet, "/_rawgo/oram/labels?tenant_id=org_mvc", nil)
	rec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
	var labels []string
	if err := json.Unmarshal(rec.Body.Bytes(), &labels); err != nil || len(labels) != 1 || labels[0] != "ROOT_HMAC_KEY" {
		t.Fatalf("unexpected /_rawgo/oram/labels response: %v err=%v", labels, err)
	}
	_ = bundle

	otOut, err := app.ExecuteOperation(ctx, "wave18.sinkhorn.canary_drift", map[string]any{
		"spec": sinkhorn.CanaryLatencyDriftSpec{ReleaseLabel: "mvc-canary", Preset: "healthy_canary_shift"},
	})
	if err != nil {
		t.Fatalf("wave18.sinkhorn.canary_drift: %v", err)
	}
	otRep := otOut.(*sinkhorn.CanaryWassersteinReport)
	if !otRep.GatePassed || otRep.Verdict != "PROMOTE_CANARY" {
		t.Fatalf("expected PROMOTE_CANARY, got %+v", otRep)
	}

	ptOut, err := app.ExecuteOperation(ctx, "wave18.petri.verify_runbook", map[string]any{
		"spec": petri.RunbookTopologySpec{RunbookName: "mvc-cutover", Preset: "ordered_db_cache_app_cutover"},
	})
	if err != nil {
		t.Fatalf("wave18.petri.verify_runbook: %v", err)
	}
	ptRep := ptOut.(*petri.RunbookVerificationReport)
	if !ptRep.GateAllowed || ptRep.Verdict != "CERTIFIED_DEADLOCK_FREE" {
		t.Fatalf("expected CERTIFIED_DEADLOCK_FREE, got %+v", ptRep)
	}
}
