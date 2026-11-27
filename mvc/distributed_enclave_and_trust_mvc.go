// Domain MVC Composition: Distributed Consensus, Confidential Enclaves, Zero-Knowledge Proofs, Erasure Coding & Formal Safety Gates.
package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auction"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/bft"
	"github.com/ericsonweah/rawgo/primitives/buchi"
	"github.com/ericsonweah/rawgo/primitives/causal"
	"github.com/ericsonweah/rawgo/primitives/cdc"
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

// RegisterWave10ObservabilityWasmDriftAndPQCRuntime composes standalone RawGo primitives/telemetry (W3C traces & waterfalls),
// primitives/wasm (fuel-metered edge WebAssembly plugins), primitives/reconcile (desired-state drift & self-healing),
// and primitives/pqc (hybrid Ed25519 + NIST FIPS 204 ML-DSA artifact attestations) onto an MVC App.
func (a *App) RegisterWave10ObservabilityWasmDriftAndPQCRuntime(
	traceReg *telemetry.HostTraceRegistry,
	wasmReg *wasm.HostEdgeWasmRegistry,
) {
	if a == nil {
		return
	}
	if traceReg != nil {
		a.RegisterOperation("w3c_traces.metrics", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			host, _ := input["host"].(string)
			return traceReg.HostMetrics(host), nil
		})
	}
	if wasmReg != nil {
		a.RegisterOperation("edge_wasm.metrics", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			host, _ := input["host"].(string)
			return wasmReg.HostMetrics(host), nil
		})
	}
	a.RegisterOperation("reconcile.evaluate_drift", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		specs, _ := input["specs"].([]reconcile.ResourceSpec)
		now, _ := input["now"].(time.Time)
		return reconcile.EvaluateDesiredStateDrift(specs, now), nil
	})
	a.RegisterOperation("pqc.sign_and_verify", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		key, _ := input["key"].(pqc.HybridPQCSigningKey)
		subject, _ := input["subject"].(string)
		shaHex, _ := input["artifact_sha256"].(string)
		now, _ := input["now"].(time.Time)
		att, err := pqc.SignHybridPQCArtifact(key, subject, shaHex, now)
		if err != nil {
			return nil, err
		}
		if err := pqc.VerifyHybridPQCArtifact(att, key.Ed25519PubHex, key.MLDSAPubBase64); err != nil {
			return nil, err
		}
		return att, nil
	})
}

// Wave11RuntimeBundle composes standalone Raft HA consensus, deterministic Chaos GameDays,
// Zero-Trust Outbound Egress Firewalling, and Live Flamegraph/Goroutine Profiling on mvc.App.
type Wave11RuntimeBundle struct {
	Quorum  *raft.ControlPlaneQuorumCoordinator
	Chaos   *resilience.HostChaosGameDayRegistry
	Egress  *security.ZeroTrustEgressRegistry
	Capture func(focus string, cpuWindow time.Duration, maxDepth int) observe.LiveRuntimeProfileSnapshot
}

// RegisterWave11ConsensusChaosEgressAndProfilerRuntime mounts the Wave 11 Chaos GameDay HTTP middleware,
// Zero-Trust Egress verification route, and reusable consensus/profiling operations onto mvc.App.
func (a *App) RegisterWave11ConsensusChaosEgressAndProfilerRuntime(
	quorum *raft.ControlPlaneQuorumCoordinator,
	chaos *resilience.HostChaosGameDayRegistry,
	egress *security.ZeroTrustEgressRegistry,
) Wave11RuntimeBundle {
	if chaos == nil {
		chaos = resilience.NewHostChaosGameDayRegistry()
	}
	if egress == nil {
		egress = security.NewZeroTrustEgressRegistry()
	}
	bundle := Wave11RuntimeBundle{
		Quorum:  quorum,
		Chaos:   chaos,
		Egress:  egress,
		Capture: observe.CaptureLiveRuntimeProfile,
	}
	if a == nil {
		return bundle
	}

	a.Router.Use(func(next http.Handler) http.Handler {
		return chaos.Middleware(next)
	})
	a.Router.Get("/_rawgo/egress/check", func(w http.ResponseWriter, r *http.Request) {
		egress.ForwardCheckHandler().ServeHTTP(w, r)
	})

	a.RegisterOperation("wave11.raft.summary", func(ctx context.Context, _ *App, _ map[string]any) (any, error) {
		if bundle.Quorum == nil {
			return raft.QuorumClusterSummary{}, nil
		}
		return bundle.Quorum.Summary(ctx), nil
	})
	a.RegisterOperation("wave11.profile.capture", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		focus, _ := input["focus"].(string)
		return bundle.Capture(focus, 10*time.Millisecond, 6), nil
	})

	return bundle
}

// Wave12RuntimeBundle composes standalone Multi-Region Geo-DNS, Confidential Enclave PCR Attestation,
// Immutable Hash-Chained CDC Streaming, and PID Replica Autoscaling onto mvc.App.
type Wave12RuntimeBundle struct {
	GeoDNS      *discovery.GeoPoolRegistry
	CDCStream   *cdc.ImmutableMutationStream
	Autoscaler  *pidcontrol.ReplicaAutoscalerRegistry
	VerifyQuote func(q crypto.SignedAttestationQuote, nonce string, pol crypto.AttestationBaselinePolicy, now time.Time) error
}

// RegisterWave12GeoDNSEnclaveCDCAndAutoscalerRuntime wires the 4 Wave 12 standalone primitives onto mvc.App.
func (a *App) RegisterWave12GeoDNSEnclaveCDCAndAutoscalerRuntime(
	geo *discovery.GeoPoolRegistry,
	stream *cdc.ImmutableMutationStream,
	autoscaler *pidcontrol.ReplicaAutoscalerRegistry,
) Wave12RuntimeBundle {
	if geo == nil {
		geo = discovery.NewGeoPoolRegistry()
	}
	if stream == nil {
		stream = cdc.NewImmutableMutationStream()
	}
	if autoscaler == nil {
		autoscaler = pidcontrol.NewReplicaAutoscalerRegistry()
	}
	bundle := Wave12RuntimeBundle{
		GeoDNS:      geo,
		CDCStream:   stream,
		Autoscaler:  autoscaler,
		VerifyQuote: crypto.VerifyHostAttestationQuote,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/geodns/resolve", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		dec := geo.EvaluateClientRoute(q.Get("policy_id"), q.Get("client_region"))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(dec)
	})

	a.Router.Get("/_rawgo/cdc/events", func(w http.ResponseWriter, r *http.Request) {
		tenant := r.URL.Query().Get("tenant_id")
		evs := stream.ReadTenantEvents(tenant, 0, 50)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{"events": evs})
	})

	a.RegisterOperation("wave12.cdc.replay", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		tenant, _ := input["tenant_id"].(string)
		entityType, _ := input["entity_type"].(string)
		var upTo uint64
		if v, ok := input["up_to_seq"].(uint64); ok {
			upTo = v
		}
		return stream.ReplayStateAt(tenant, entityType, upTo, nil), nil
	})

	a.RegisterOperation("wave12.autoscaler.evaluate", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		scope, _ := input["scope_id"].(string)
		p95, _ := input["p95_latency_ms"].(float64)
		inFlight, _ := input["active_in_flight"].(int64)
		lag, _ := input["queue_lag"].(int64)
		return autoscaler.EvaluateSample(scope, pidcontrol.WorkloadLoadSample{
			P95LatencyMS:   p95,
			ActiveInFlight: inFlight,
			QueueLag:       lag,
		}), nil
	})

	return bundle
}

// Wave13RuntimeBundle composes standalone Zero-Knowledge PII & DP Redaction, Datalog Admission Gatekeeper,
// CRDT Multi-Master Edge State Convergence, and eBPF-Style Behavioral Sandboxing onto mvc.App.
type Wave13RuntimeBundle struct {
	Privacy    *privacy.PrivacyPipelineRegistry
	Gatekeeper *policy.AdmissionGatekeeper
	CRDTMesh   *crdt.EdgeStateMeshCoordinator
	Sandbox    *security.BehavioralSandboxRegistry
}

// RegisterWave13PrivacyGatekeeperCRDTAndSandboxRuntime wires the 4 Wave 13 standalone primitives onto mvc.App.
func (a *App) RegisterWave13PrivacyGatekeeperCRDTAndSandboxRuntime(
	priv *privacy.PrivacyPipelineRegistry,
	gk *policy.AdmissionGatekeeper,
	mesh *crdt.EdgeStateMeshCoordinator,
	sandbox *security.BehavioralSandboxRegistry,
) Wave13RuntimeBundle {
	if priv == nil {
		priv = privacy.NewPrivacyPipelineRegistry(nil)
	}
	if gk == nil {
		gk = policy.NewAdmissionGatekeeper(nil)
	}
	if mesh == nil {
		mesh = crdt.NewEdgeStateMeshCoordinator()
	}
	if sandbox == nil {
		sandbox = security.NewBehavioralSandboxRegistry(nil)
	}
	bundle := Wave13RuntimeBundle{
		Privacy:    priv,
		Gatekeeper: gk,
		CRDTMesh:   mesh,
		Sandbox:    sandbox,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/crdt/status", func(w http.ResponseWriter, r *http.Request) {
		meshID := r.URL.Query().Get("mesh_id")
		rep, err := mesh.Status(meshID)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(rep)
	})

	a.RegisterOperation("wave13.privacy.scrub", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		scope, _ := input["scope_id"].(string)
		payload, _ := input["payload"].(string)
		metric, _ := input["raw_metric"].(float64)
		cohort, _ := input["cohort_count"].(int)
		return priv.ScrubAndAggregate(scope, payload, metric, cohort)
	})

	a.RegisterOperation("wave13.policy.admit", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		scope, _ := input["scope_id"].(string)
		spec, _ := input["spec"].(policy.AdmissionWorkloadSpec)
		return gk.EvaluateAdmission(scope, spec)
	})

	a.RegisterOperation("wave13.sandbox.audit", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		scope, _ := input["scope_id"].(string)
		ev, _ := input["event"].(security.BehavioralEvent)
		return sandbox.EvaluateEvent(scope, ev), nil
	})

	return bundle
}

// Wave14RuntimeBundle composes standalone Zero-Knowledge Quota/Solvency Proofs, BFT + MPC Threshold Key Ceremonies,
// Deterministic Temporal Workflow Sagas, and Columnar OLAP Telemetry Lakehouse rollups onto mvc.App.
type Wave14RuntimeBundle struct {
	ThresholdMPC *mpc.ThresholdCeremonyCoordinator
	BFTLedger    *bft.BFTCeremonyLedger
	Saga         *workflow.SagaOrchestrator
	Lakehouse    *olap.TelemetryLakehouse
	ProveZKP     func(scopeID, auditID string, quotas []zkp.QuotaMetricWitness, assets, liabilities []int64, minBuf int64, bits int) (*zkp.SolvencyAndQuotaAuditBundle, []zkp.LiabilityInclusionOpening, error)
	VerifyZKP    func(b *zkp.SolvencyAndQuotaAuditBundle) (zkp.SolvencyAndQuotaVerificationReport, error)
}

// RegisterWave14ZKPBFTCeremonySagaAndOLAPLakehouseRuntime wires the Wave 14 standalone primitives onto mvc.App.
func (a *App) RegisterWave14ZKPBFTCeremonySagaAndOLAPLakehouseRuntime(
	mpcCoord *mpc.ThresholdCeremonyCoordinator,
	bftLedger *bft.BFTCeremonyLedger,
	saga *workflow.SagaOrchestrator,
	lakehouse *olap.TelemetryLakehouse,
) Wave14RuntimeBundle {
	if mpcCoord == nil {
		mpcCoord = mpc.NewThresholdCeremonyCoordinator()
	}
	if bftLedger == nil {
		bftLedger = bft.NewBFTCeremonyLedger("")
	}
	if saga == nil {
		saga = workflow.NewSagaOrchestrator(nil, nil)
	}
	if lakehouse == nil {
		lakehouse = olap.NewTelemetryLakehouse()
	}
	bundle := Wave14RuntimeBundle{
		ThresholdMPC: mpcCoord,
		BFTLedger:    bftLedger,
		Saga:         saga,
		Lakehouse:    lakehouse,
		ProveZKP:     zkp.ProveSolvencyAndQuotaCompliance,
		VerifyZKP:    zkp.VerifySolvencyAndQuotaCompliance,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/olap/rollup", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		res, err := lakehouse.QueryRollup(q.Get("scope_id"), olap.LakehouseRollupQuery{
			GroupByDimension: q.Get("group_by"),
			FilterService:    q.Get("service"),
			FilterRegion:     q.Get("region"),
		})
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(res)
	})

	a.RegisterOperation("wave14.zkp.audit", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		scope, _ := input["scope_id"].(string)
		auditID, _ := input["audit_id"].(string)
		quotas, _ := input["quotas"].([]zkp.QuotaMetricWitness)
		assets, _ := input["assets_minor"].([]int64)
		liabs, _ := input["liabilities_minor"].([]int64)
		minBuf, _ := input["min_buffer_minor"].(int64)
		bundleProof, _, err := zkp.ProveSolvencyAndQuotaCompliance(scope, auditID, quotas, assets, liabs, minBuf, 20)
		if err != nil {
			return nil, err
		}
		return zkp.VerifySolvencyAndQuotaCompliance(bundleProof)
	})

	a.RegisterOperation("wave14.saga.execute", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
		runID, _ := input["run_id"].(string)
		name, _ := input["saga_name"].(string)
		tenant, _ := input["tenant_id"].(string)
		failStep, _ := input["fail_step_id"].(string)
		return saga.ExecuteSaga(ctx, runID, name, tenant, workflow.DefaultDeploymentSagaSteps(failStep))
	})

	return bundle
}

// Wave15RuntimeBundle composes standalone Paillier Homomorphic Blind Billing Metering,
// Capability-Attenuated WebAssembly Component Sandboxes, Causal Graph + Multi-Window SLO Burn Correlation,
// and Hardware-Backed FIDO2 Sudo + Dual-Control Quorum Approvals onto mvc.App.
type Wave15RuntimeBundle struct {
	BlindBilling  *fhe.BlindBillingEngine
	ComponentHost *wasm.ComponentCapabilityHost
	SudoQuorum    *auth.FIDO2SudoQuorumEngine
	CorrelateRCA  func(pol causal.SLOBurnPolicy, obs causal.SLOBurnWindowObservation, events []causal.IncidentChangeEvent) causal.IncidentCausalReport
}

// RegisterWave15FHEWasmCausalAndSudoQuorumRuntime wires the Wave 15 standalone primitives onto mvc.App.
func (a *App) RegisterWave15FHEWasmCausalAndSudoQuorumRuntime(
	blindBilling *fhe.BlindBillingEngine,
	compHost *wasm.ComponentCapabilityHost,
	sudoQuorum *auth.FIDO2SudoQuorumEngine,
) Wave15RuntimeBundle {
	if blindBilling == nil {
		blindBilling = fhe.NewBlindBillingEngine(512)
	}
	if compHost == nil {
		compHost = wasm.NewComponentCapabilityHost()
	}
	if sudoQuorum == nil {
		sudoQuorum = auth.NewFIDO2SudoQuorumEngine("localhost", "http://localhost:8080", nil)
	}
	bundle := Wave15RuntimeBundle{
		BlindBilling:  blindBilling,
		ComponentHost: compHost,
		SudoQuorum:    sudoQuorum,
		CorrelateRCA:  causal.CorrelateIncidentRootCauses,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/fhe/aggregate", func(w http.ResponseWriter, r *http.Request) {
		tenantID := r.URL.Query().Get("tenant_id")
		agg, err := blindBilling.ComputeBlindAggregate(tenantID)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(agg)
	})

	a.RegisterOperation("wave15.causal.correlate", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		pol, _ := input["policy"].(causal.SLOBurnPolicy)
		obs, _ := input["observation"].(causal.SLOBurnWindowObservation)
		events, _ := input["events"].([]causal.IncidentChangeEvent)
		return causal.CorrelateIncidentRootCauses(pol, obs, events), nil
	})

	a.RegisterOperation("wave15.wasm.invoke", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
		sandboxID, _ := input["sandbox_id"].(string)
		callIn, _ := input["input"].(wasm.ComponentInvocationInput)
		rc, _, err := compHost.InvokeComponent(ctx, sandboxID, callIn)
		return rc, err
	})

	return bundle
}

// Wave16RuntimeBundle composes standalone Geo-Dispersed Reed-Solomon Erasure Backup Vaults,
// Formal LTL / Büchi Deployment Safety Model Checking, Oblivious PIR Credential Breach Screening,
// and Truthful Combinatorial VCG Spot-Capacity Multi-Host Placement onto mvc.App.
type Wave16RuntimeBundle struct {
	ErasureVault     *erasure.GeoDispersedBackupVault
	PIRScreener      *crypto.ObliviousBreachScreener
	SpotPlacement    *auction.SpotCapacityPlacementEngine
	VerifyCutoverLTL func(spec buchi.ReleaseCutoverSpec) (buchi.DeploymentSafetyCheckReport, error)
}

// RegisterWave16ErasureBuchiPIRAndSpotAuctionRuntime wires the Wave 16 standalone primitives onto mvc.App.
func (a *App) RegisterWave16ErasureBuchiPIRAndSpotAuctionRuntime(
	erasureVault *erasure.GeoDispersedBackupVault,
	pirScreener *crypto.ObliviousBreachScreener,
	spotPlacement *auction.SpotCapacityPlacementEngine,
) Wave16RuntimeBundle {
	if erasureVault == nil {
		erasureVault = erasure.NewGeoDispersedBackupVault(nil)
	}
	if pirScreener == nil {
		pirScreener, _ = crypto.NewObliviousBreachScreener(16, true)
	}
	if spotPlacement == nil {
		spotPlacement = auction.NewSpotCapacityPlacementEngine()
	}
	bundle := Wave16RuntimeBundle{
		ErasureVault:     erasureVault,
		PIRScreener:      pirScreener,
		SpotPlacement:    spotPlacement,
		VerifyCutoverLTL: buchi.VerifyDeploymentCutoverSafety,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/erasure/archives", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(erasureVault.ListArchives())
	})

	a.RegisterOperation("wave16.buchi.verify_cutover", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(buchi.ReleaseCutoverSpec)
		return buchi.VerifyDeploymentCutoverSafety(spec)
	})

	a.RegisterOperation("wave16.pir.screen_secret", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		label, _ := input["label"].(string)
		kind, _ := input["subject_kind"].(string)
		secret, _ := input["secret"].(string)
		mode, _ := input["mode"].(string)
		return pirScreener.ScreenSecretOblivious(tenantID, label, kind, secret, mode)
	})

	a.RegisterOperation("wave16.auction.clear_spot", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		roundLabel, _ := input["round_label"].(string)
		slots, _ := input["slots"].([]auction.SpotHostSlot)
		bids, _ := input["bids"].([]auction.SpotWorkloadBid)
		return spotPlacement.ClearSpotPlacementRound(roundLabel, slots, bids)
	})

	return bundle
}

// Wave17RuntimeBundle composes standalone RFC 9162 Transparency Log & Gossip Split-View Detection,
// Confidential Multi-Party PSI + SPDZ Cohort SQL Analytics, Deterministic Discrete-Event Cutover
// Digital Twin Simulation, and Hardware/Host Supply-Chain Binary Reproducibility Verification onto mvc.App.
type Wave17RuntimeBundle struct {
	TransparencyLog  *merkle.TransparencyGossipEngine
	ReproVerifier    *sbom.ReproducibleArtifactVerifier
	ExecuteCohortSQL func(q mpc.ConfidentialCohortQuery) (*mpc.ConfidentialCohortSQLReport, error)
	SimulateTwin     func(cfg sim.CutoverTwinScenario) (*sim.CutoverTwinReport, error)
	CompareTwin      func(base, cand sim.CutoverTwinScenario) (*sim.CutoverTwinComparison, error)
}

// RegisterWave17MerklePSISimAndReproRuntime wires the Wave 17 standalone primitives onto mvc.App.
func (a *App) RegisterWave17MerklePSISimAndReproRuntime(
	tlog *merkle.TransparencyGossipEngine,
	repro *sbom.ReproducibleArtifactVerifier,
) Wave17RuntimeBundle {
	if tlog == nil {
		tlog, _ = merkle.NewTransparencyGossipEngine("rawgo.mvc.transparency/v1")
	}
	if repro == nil {
		repro, _ = sbom.NewReproducibleArtifactVerifier(nil)
	}
	bundle := Wave17RuntimeBundle{
		TransparencyLog:  tlog,
		ReproVerifier:    repro,
		ExecuteCohortSQL: mpc.ExecuteConfidentialCohortSQL,
		SimulateTwin:     sim.SimulateCutoverDigitalTwin,
		CompareTwin:      sim.CompareCutoverTwinScenarios,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/transparency/checkpoint", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(tlog.CurrentCheckpoint())
	})

	a.RegisterOperation("wave17.merkle.audit_gossip", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		injectSplit, _ := input["inject_split_view"].(bool)
		quorum, _ := input["min_quorum"].(int)
		views, err := tlog.BuildRegionalGossipViews(injectSplit, nil)
		if err != nil {
			return nil, err
		}
		return tlog.AuditWitnessGossip(views, quorum)
	})

	a.RegisterOperation("wave17.mpc.cohort_sql", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		q, _ := input["query"].(mpc.ConfidentialCohortQuery)
		return mpc.ExecuteConfidentialCohortSQL(q)
	})

	a.RegisterOperation("wave17.sim.cutover_twin", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		sc, _ := input["scenario"].(sim.CutoverTwinScenario)
		return sim.SimulateCutoverDigitalTwin(sc)
	})

	a.RegisterOperation("wave17.sbom.verify_repro", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		opts, _ := input["options"].(sbom.CanonicalTarOptions)
		return repro.VerifyArtifactReproducibility(opts)
	})

	return bundle
}

// Wave18RuntimeBundle composes standalone SMT/CDCL Firewall & IAM Reachability Prover,
// Path-ORAM Access-Pattern-Hidden Secret Store, Optimal Transport (Sinkhorn Wasserstein)
// Canary Latency Drift Gate, and Petri-Net Multi-Service Runbook Deadlock Verifier onto mvc.App.
type Wave18RuntimeBundle struct {
	ORAMVault          *oram.ObliviousSecretVault
	ProvePolicySMT     func(spec smt.PolicyReachabilitySpec) (*smt.PolicyReachabilityReport, error)
	EvaluateCanaryOT   func(spec sinkhorn.CanaryLatencyDriftSpec) (*sinkhorn.CanaryWassersteinReport, error)
	VerifyRunbookPetri func(spec petri.RunbookTopologySpec) (*petri.RunbookVerificationReport, error)
}

// RegisterWave18SMTORAMSinkhornAndPetriRuntime wires the Wave 18 standalone primitives onto mvc.App.
func (a *App) RegisterWave18SMTORAMSinkhornAndPetriRuntime(oramVault *oram.ObliviousSecretVault) Wave18RuntimeBundle {
	if oramVault == nil {
		oramVault, _ = oram.NewObliviousSecretVault(32, nil)
	}
	bundle := Wave18RuntimeBundle{
		ORAMVault:          oramVault,
		ProvePolicySMT:     smt.VerifyFirewallAndIAMReachability,
		EvaluateCanaryOT:   sinkhorn.EvaluateCanaryWassersteinDrift,
		VerifyRunbookPetri: petri.VerifyMultiServiceRunbookTopology,
	}
	if a == nil {
		return bundle
	}

	a.Router.Get("/_rawgo/oram/labels", func(w http.ResponseWriter, r *http.Request) {
		tenant := r.URL.Query().Get("tenant_id")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(oramVault.ListTenantLabels(tenant))
	})

	a.RegisterOperation("wave18.smt.prove_policy", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(smt.PolicyReachabilitySpec)
		return smt.VerifyFirewallAndIAMReachability(spec)
	})

	a.RegisterOperation("wave18.oram.put_secret", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		label, _ := input["label"].(string)
		secret, _ := input["secret"].([]byte)
		return oramVault.PutObliviousSecret(tenantID, label, secret)
	})

	a.RegisterOperation("wave18.sinkhorn.canary_drift", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(sinkhorn.CanaryLatencyDriftSpec)
		return sinkhorn.EvaluateCanaryWassersteinDrift(spec)
	})

	a.RegisterOperation("wave18.petri.verify_runbook", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(petri.RunbookTopologySpec)
		return petri.VerifyMultiServiceRunbookTopology(spec)
	})

	return bundle
}
