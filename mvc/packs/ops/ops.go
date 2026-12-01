// Package ops provides an opt-in Infrastructure & Operations domain composition pack
// (OCI/Release Deployments, OS Process Supervisor, Shamir/Envelope Vault KMS, and RFC 8555 ACME TLS)
// for RawGo's lean Core MVC Kernel (github.com/ericsonweah/rawgo/mvc/core).
package ops

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/mtl"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/raft"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/vault"
	"github.com/ericsonweah/rawgo/primitives/workflow"
)

// Options configures the Infrastructure & Operations Extension pack.
type Options struct {
	DeployDir            string
	PMStateDir           string
	VaultDir             string
	RaftDataDir          string
	RaftNodeID           string
	DisableUnseal        bool
	GracefulDrainTimeout time.Duration
	ACMEConfig           *acme.ManagerConfig
}

// Pack attaches rawgo-deploy, rawgo-pm, rawgo-reconcile, rawgo-vault, rawgo-raft, and rawgo-acme onto a core.App instance.
type Pack struct {
	opts            Options
	app             *core.App
	Layers          *deploy.LayerStore
	Rollouts        *deploy.RolloutController
	Canaries        *CanaryRolloutRegistry
	SlotTracker     *pm.RolloutSlotTracker
	CertRotator     *deploy.DynamicCertRotator
	Supervisor      *pm.Supervisor
	DrainGate       *pm.DrainController
	EffectLedger    *reconcile.MemoryEffectLedger
	Vault           *vault.Vault
	BootstrapShares []vault.Share
	ACME            *acme.Manager
	RaftNode        *raft.Node
	Workflows       *workflow.Engine

	healMu  sync.RWMutex
	healers map[string]SelfHealHandler
}

// New creates an opt-in Operations Extension pack for core.App.
func New(opts ...Options) *Pack {
	var cfg Options
	if len(opts) > 0 {
		cfg = opts[0]
	}
	return &Pack{opts: cfg}
}

func (p *Pack) Name() string { return "ops" }

func (p *Pack) Primitives() []core.PrimitiveRef {
	return []core.PrimitiveRef{
		{Name: "deploy", ModulePath: "github.com/ericsonweah/rawgo/primitives/deploy", Version: "v0.7.1"},
		{Name: "pm", ModulePath: "github.com/ericsonweah/rawgo/primitives/pm", Version: "v0.2.0"},
		{Name: "vault", ModulePath: "github.com/ericsonweah/rawgo/primitives/vault", Version: "v0.2.1"},
		{Name: "acme", ModulePath: "github.com/ericsonweah/rawgo/primitives/acme", Version: "v0.2.1"},
		{Name: "sessiontype", ModulePath: "github.com/ericsonweah/rawgo/primitives/sessiontype", Version: "v0.2.1"},
		{Name: "workflow", ModulePath: "github.com/ericsonweah/rawgo/primitives/workflow", Version: "v0.2.1"},
		{Name: "mtl", ModulePath: "github.com/ericsonweah/rawgo/primitives/mtl", Version: "v0.2.0"},
		{Name: "pdr", ModulePath: "github.com/ericsonweah/rawgo/primitives/pdr", Version: "v0.2.0"},
		{Name: "bft", ModulePath: "github.com/ericsonweah/rawgo/primitives/bft", Version: "v0.2.1"},
		{Name: "control", ModulePath: "github.com/ericsonweah/rawgo/primitives/control", Version: "v0.3.1"},
		{Name: "mehrotra", ModulePath: "github.com/ericsonweah/rawgo/primitives/mehrotra", Version: "v0.4.0"},
		{Name: "raft", ModulePath: "github.com/ericsonweah/rawgo/primitives/raft", Version: "v0.3.1"},
		{Name: "wasm", ModulePath: "github.com/ericsonweah/rawgo/primitives/wasm", Version: "v0.2.1"},
		{Name: "wasi", ModulePath: "github.com/ericsonweah/rawgo/primitives/wasi", Version: "v0.2.0"},
		{Name: "pqc", ModulePath: "github.com/ericsonweah/rawgo/primitives/pqc", Version: "v0.2.1"},
		{Name: "oram", ModulePath: "github.com/ericsonweah/rawgo/primitives/oram", Version: "v0.2.1"},
		{Name: "timedauto", ModulePath: "github.com/ericsonweah/rawgo/primitives/timedauto", Version: "v0.2.1"},
		{Name: "policy", ModulePath: "github.com/ericsonweah/rawgo/primitives/policy", Version: "v0.2.1"},
		{Name: "bdd", ModulePath: "github.com/ericsonweah/rawgo/primitives/bdd", Version: "v0.2.0"},
		{Name: "sbom", ModulePath: "github.com/ericsonweah/rawgo/primitives/sbom", Version: "v0.2.1"},
		{Name: "petri", ModulePath: "github.com/ericsonweah/rawgo/primitives/petri", Version: "v0.2.1"},
		{Name: "provenance", ModulePath: "github.com/ericsonweah/rawgo/primitives/provenance", Version: "v0.2.0"},
		{Name: "compliance", ModulePath: "github.com/ericsonweah/rawgo/primitives/compliance", Version: "v0.2.0"},
		{Name: "twopc", ModulePath: "github.com/ericsonweah/rawgo/primitives/twopc", Version: "v0.2.0"},
		{Name: "processmine", ModulePath: "github.com/ericsonweah/rawgo/primitives/processmine", Version: "v0.2.0"},
		{Name: "crypto", ModulePath: "github.com/ericsonweah/rawgo/primitives/crypto", Version: "v0.3.1"},
		{Name: "reconcile", ModulePath: "github.com/ericsonweah/rawgo/primitives/reconcile", Version: "v0.3.2"},
		{Name: "vass", ModulePath: "github.com/ericsonweah/rawgo/primitives/vass", Version: "v0.2.0"},
		{Name: "byzquorum", ModulePath: "github.com/ericsonweah/rawgo/primitives/byzquorum", Version: "v0.1.0"},
		{Name: "cbf", ModulePath: "github.com/ericsonweah/rawgo/primitives/cbf", Version: "v0.1.0"},
		{Name: "cegar", ModulePath: "github.com/ericsonweah/rawgo/primitives/cegar", Version: "v0.1.0"},
		{Name: "ddl", ModulePath: "github.com/ericsonweah/rawgo/primitives/ddl", Version: "v0.1.0"},
		{Name: "dpor", ModulePath: "github.com/ericsonweah/rawgo/primitives/dpor", Version: "v0.1.0"},
		{Name: "garbled", ModulePath: "github.com/ericsonweah/rawgo/primitives/garbled", Version: "v0.1.0"},
		{Name: "hyperprop", ModulePath: "github.com/ericsonweah/rawgo/primitives/hyperprop", Version: "v0.1.0"},
		{Name: "linearlogic", ModulePath: "github.com/ericsonweah/rawgo/primitives/linearlogic", Version: "v0.1.0"},
		{Name: "merkle", ModulePath: "github.com/ericsonweah/rawgo/primitives/merkle", Version: "v0.1.1"},
		{Name: "ramadge", ModulePath: "github.com/ericsonweah/rawgo/primitives/ramadge", Version: "v0.1.0"},
		{Name: "relyguarantee", ModulePath: "github.com/ericsonweah/rawgo/primitives/relyguarantee", Version: "v0.1.0"},
		{Name: "seplogic", ModulePath: "github.com/ericsonweah/rawgo/primitives/seplogic", Version: "v0.1.0"},
		{Name: "stlrobust", ModulePath: "github.com/ericsonweah/rawgo/primitives/stlrobust", Version: "v0.1.0"},
	}
}

func (p *Pack) Attach(app *core.App) error {
	p.app = app

	deployBase := strings.TrimSpace(p.opts.DeployDir)
	if deployBase == "" {
		deployBase = filepath.Join(app.DataDir, "ops", "deploy")
	}
	if err := os.MkdirAll(filepath.Join(deployBase, "layers"), 0o755); err != nil {
		return err
	}
	layers, err := deploy.NewLayerStore(filepath.Join(deployBase, "layers"))
	if err != nil {
		return err
	}
	p.Layers = layers
	p.SlotTracker = pm.NewRolloutSlotTracker()
	p.Canaries = NewCanaryRolloutRegistry(p.SlotTracker)
	p.CertRotator = deploy.NewDynamicCertRotator()
	p.EffectLedger = reconcile.NewMemoryEffectLedger(512)

	rc, err := deploy.NewDurableRolloutController(
		filepath.Join(deployBase, "rollouts.json"),
		func(st deploy.RolloutStatus) {
			p.SlotTracker.RecordSlotUpdate(pm.RolloutSlotStatus{
				ServiceName:      st.ServiceName,
				Phase:            string(st.Phase),
				ActiveStableSlot: st.ActiveStableSlot,
				CandidateSlot:    st.CandidateSlot,
				StableWeight:     st.StableWeight,
				CanaryWeight:     st.CanaryWeight,
				UpdatedAt:        st.UpdatedAt,
			})
		},
	)
	if err != nil {
		return err
	}
	p.Rollouts = rc

	pmDir := strings.TrimSpace(p.opts.PMStateDir)
	if pmDir == "" {
		pmDir = filepath.Join(app.DataDir, "ops", "pm")
	}
	sup, err := pm.NewSupervisor(pm.SupervisorConfig{
		StateDir: pmDir,
		Observer: func(_ pm.LifecycleEvent) {
			if app.Metrics != nil {
				app.Metrics.Counter("rawgo_core_ops_pm_events_total").Inc()
			}
		},
	})
	if err != nil {
		return err
	}
	p.Supervisor = sup
	p.DrainGate = pm.NewDrainController(sup)

	app.Health.Register("ops.pm", func(_ context.Context) error {
		for _, st := range p.Supervisor.List() {
			if st.State == pm.StateCrashLoop {
				return fmt.Errorf("process %s is in crash_loop", st.InstanceID)
			}
		}
		return nil
	})

	vaultDir := strings.TrimSpace(p.opts.VaultDir)
	if vaultDir == "" {
		vaultDir = filepath.Join(app.DataDir, "ops", "vault")
	}
	v, err := vault.Open(vaultDir)
	if err != nil {
		return err
	}
	st := v.Status()
	if !st.Initialized {
		shares, initErr := v.Initialize(3, 5)
		if initErr != nil {
			return initErr
		}
		p.BootstrapShares = shares
		if _, kErr := v.CreateKey("default-ops-kek"); kErr != nil {
			return kErr
		}
		if p.opts.DisableUnseal {
			v.Seal()
		}
	}
	p.Vault = v
	p.Workflows = workflow.NewEngine(nil)

	raftDir := strings.TrimSpace(p.opts.RaftDataDir)
	if raftDir == "" {
		raftDir = filepath.Join(app.DataDir, "ops", "raft")
	}
	raftNodeID := strings.TrimSpace(p.opts.RaftNodeID)
	if raftNodeID == "" {
		raftNodeID = "ops-raft-1"
	}
	rn, rErr := raft.OpenNode(raft.Config{
		NodeID:     raftNodeID,
		Peers:      []string{raftNodeID},
		DataDir:    raftDir,
		WALOptions: raft.WALOptions{SyncPolicy: raft.SyncGroupCommit},
		PreVote:    true,
	})
	if rErr != nil {
		return rErr
	}
	p.RaftNode = rn

	if p.opts.ACMEConfig != nil {
		mgr, aErr := acme.NewManager(*p.opts.ACMEConfig)
		if aErr != nil {
			return aErr
		}
		p.ACME = mgr
		app.Router.Mount("/.well-known/acme-challenge/", mgr.HTTP01Handler(http.NotFoundHandler()))
	}

	app.RegisterOperation("ops.pm.list", func(_ context.Context, _ *core.App, _ map[string]any) (any, error) {
		return p.Supervisor.List(), nil
	})
	app.RegisterOperation("ops.raft.propose_batch", func(opCtx context.Context, _ *core.App, input map[string]any) (any, error) {
		rawOps, ok := input["ops"].([]raft.CommandOp)
		if !ok {
			rawJSON, _ := json.Marshal(input["ops"])
			if len(rawJSON) > 0 && string(rawJSON) != "null" {
				_ = json.Unmarshal(rawJSON, &rawOps)
			}
		}
		return p.RaftNode.ProposeBatch(opCtx, rawOps)
	})
	app.RegisterOperation("ops.deploy.profiles", func(_ context.Context, _ *core.App, _ map[string]any) (any, error) {
		return deploy.BuiltinProfileCatalog(), nil
	})
	app.RegisterOperation("ops.deploy.cert_rotator", func(_ context.Context, _ *core.App, _ map[string]any) (any, error) {
		return p.CertRotator.Snapshot(), nil
	})

	app.Router.Handle(http.MethodGet, "/_packs/ops/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		vStatus := p.Vault.Status()
		profiles := deploy.BuiltinProfileCatalog()
		certSnap := p.CertRotator.Snapshot()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"pack":                "ops",
			"vault_initialized":   vStatus.Initialized,
			"vault_sealed":        vStatus.Sealed,
			"pm_processes":        len(p.Supervisor.List()),
			"deploy_profiles":     len(profiles),
			"acme_configured":     p.ACME != nil,
			"cert_rotator_loaded": certSnap.Loaded,
		})
	}))

	app.Router.Handle(http.MethodPost, "/_packs/ops/saga/reconcile", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RunID      string                        `json:"run_id"`
			TokenID    string                        `json:"token_id"`
			Resolution workflow.QuarantineResolution `json:"resolution"`
			Details    map[string]any                `json:"details,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		run, qErr := p.ReconcileQuarantinedSaga(r.Context(), req.RunID, req.TokenID, req.Resolution, req.Details)
		if qErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": qErr.Error(), "run": run})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, run)
	}))

	app.Router.Handle(http.MethodPost, "/_packs/ops/saga/sla", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Traces         []mtl.NamedSignalTrace `json:"traces"`
			Horizon        float64                `json:"horizon"`
			MaxLatencyMs   float64                `json:"max_latency_ms"`
			SettleDeadline float64                `json:"settle_deadline"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rep := EvaluateSagaFleetSLA(req.Traces, req.Horizon, req.MaxLatencyMs, req.SettleDeadline)
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}))

	app.Router.Handle(http.MethodPost, "/_packs/ops/consensus/verify", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ConsensusSafetyRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, cErr := VerifyDistributedConsensusInvariants(req)
		if cErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": cErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}))

	app.RegisterOperation("ops.control.hinf_game", func(_ context.Context, _ *core.App, _ map[string]any) (any, error) {
		return VerifyHInfinityDifferentialGameController(HInfinityGameControlRequest{})
	})
	app.Router.Handle(http.MethodPost, "/_packs/ops/control/hinf-game", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req HInfinityGameControlRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, cErr := VerifyHInfinityDifferentialGameController(req)
		if cErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": cErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}))

	app.RegisterOperation("ops.control.sos_lyapunov", func(_ context.Context, _ *core.App, _ map[string]any) (any, error) {
		return VerifyNonlinearSOSLyapunovGuard(SOSLyapunovGuardRequest{})
	})
	app.Router.Handle(http.MethodPost, "/_packs/ops/control/sos-lyapunov", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req SOSLyapunovGuardRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, sErr := VerifyNonlinearSOSLyapunovGuard(req)
		if sErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": sErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}))

	app.RegisterOperation("ops.control.koopman_lasserre", func(_ context.Context, _ *core.App, _ map[string]any) (any, error) {
		return VerifyKoopmanLQRAndLasserreGuard(KoopmanLasserreGuardRequest{})
	})
	app.Router.Handle(http.MethodPost, "/_packs/ops/control/koopman-lasserre", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req KoopmanLasserreGuardRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, kErr := VerifyKoopmanLQRAndLasserreGuard(req)
		if kErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": kErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}))

	app.RegisterOperation("ops.runtime.wasm_raft_guard", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var req WasmWASIRaftGuardRequest
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
		}
		return VerifyDeterministicWasmPluginAndRaftReadIndex(ctx, req)
	})
	wasmRaftHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req WasmWASIRaftGuardRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, gErr := VerifyDeterministicWasmPluginAndRaftReadIndex(r.Context(), req)
		if gErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": gErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
	app.Router.Handle(http.MethodPost, "/_packs/ops/wasm-raft-guard", wasmRaftHandler)
	app.Router.Handle(http.MethodPost, "/api/ops/wasm-raft-guard", wasmRaftHandler)

	app.RegisterOperation("ops.wave7.pqc_oram_timedauto", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var req PQCORAMTimedAutoRequest
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
		}
		return VerifyPQCORAMAndTimedAutoSLA(ctx, req)
	})
	wave7Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req PQCORAMTimedAutoRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, wErr := VerifyPQCORAMAndTimedAutoSLA(r.Context(), req)
		if wErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": wErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
	app.Router.Handle(http.MethodPost, "/_packs/ops/pqc-oram-timedauto", wave7Handler)
	app.Router.Handle(http.MethodPost, "/api/ops/pqc-oram-timedauto", wave7Handler)

	app.RegisterOperation("ops.wave8.vault_cedar_bdd_sbom_petri", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var req VaultCedarBDDSBOMPetriRequest
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
		}
		return VerifyVaultCedarBDDSBOMAndPetri(ctx, req)
	})
	wave8Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req VaultCedarBDDSBOMPetriRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		rep, w8Err := VerifyVaultCedarBDDSBOMAndPetri(r.Context(), req)
		if w8Err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": w8Err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
	app.Router.Handle(http.MethodPost, "/_packs/ops/vault-cedar-bdd-sbom-petri", wave8Handler)
	app.Router.Handle(http.MethodPost, "/api/ops/vault-cedar-bdd-sbom-petri", wave8Handler)

	app.RegisterOperation("ops.wave9.acme_provenance_compliance_twopc_processmine", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return VerifyACMEProvenanceComplianceTwoPCAndProcessMine(ctx)
	})
	wave9Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rep, w9Err := VerifyACMEProvenanceComplianceTwoPCAndProcessMine(r.Context())
		if w9Err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": w9Err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
	app.Router.Handle(http.MethodPost, "/_packs/ops/acme-provenance-compliance-twopc-processmine", wave9Handler)
	app.Router.Handle(http.MethodPost, "/api/ops/acme-provenance-compliance-twopc-processmine", wave9Handler)

	app.RegisterOperation("ops.wave10.mls_reconcile_vass", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return VerifyMLSTreeKEMReconcileAndVASS(ctx)
	})
	wave10Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rep, w10Err := VerifyMLSTreeKEMReconcileAndVASS(r.Context())
		if w10Err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": w10Err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	})
	app.Router.Handle(http.MethodPost, "/_packs/ops/mls-reconcile-vass", wave10Handler)
	app.Router.Handle(http.MethodPost, "/api/ops/mls-reconcile-vass", wave10Handler)
	p.attachControlPlaneCanaryAndDrift(app)
	return nil
}

// OpenReleaseLayout opens a crash-safe immutable release directory layout (releases/, current, shared/) under rootDir.
func (p *Pack) OpenReleaseLayout(rootDir string) (*deploy.ReleaseLayout, error) {
	return deploy.OpenReleaseLayout(rootDir)
}

// NewCertRotator constructs a standalone lock-free DynamicCertRotator.
func (p *Pack) NewCertRotator() *deploy.DynamicCertRotator {
	return deploy.NewDynamicCertRotator()
}

// PruneBackups retains the newest keepLast snapshot files matching suffix in backupDir.
func (p *Pack) PruneBackups(backupDir, suffix string, keepLast int) (deploy.SnapshotPruneResult, error) {
	return deploy.PruneSnapshotFiles(backupDir, suffix, keepLast)
}

// SynthesizeOpsBundle generates hardened containerless systemd, backup timer, launchd, .env.example, and BUNDLE_MANIFEST.json files.
func (p *Pack) SynthesizeOpsBundle(outDir string, spec deploy.ProductionBundleSpec) (*deploy.ProductionBundleResult, error) {
	return deploy.SynthesizeProductionBundle(outDir, spec)
}

// VerifyOpsBundle verifies SHA-256 digests and optional Ed25519 manifest signature on bundleDir.
func (p *Pack) VerifyOpsBundle(bundleDir string, pubKey ed25519.PublicKey) error {
	return deploy.VerifyProductionBundle(bundleDir, pubKey)
}

func (p *Pack) Start(ctx context.Context) error {
	if p.RaftNode != nil {
		if err := p.RaftNode.Campaign(ctx); err != nil {
			return err
		}
	}
	if p.ACME != nil {
		return p.ACME.Start(ctx)
	}
	return nil
}

func (p *Pack) Shutdown(ctx context.Context) error {
	var firstErr error
	if p.DrainGate != nil {
		p.DrainGate.BeginDrain("ops_pack_shutdown")
		drainCtx := ctx
		var cancel context.CancelFunc
		if p.opts.GracefulDrainTimeout > 0 {
			drainCtx, cancel = context.WithTimeout(ctx, p.opts.GracefulDrainTimeout)
		}
		if err := p.DrainGate.WaitForDrain(drainCtx); err != nil && firstErr == nil {
			firstErr = err
		}
		if cancel != nil {
			cancel()
		}
	}
	if p.ACME != nil {
		if err := p.ACME.Shutdown(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if p.Supervisor != nil {
		if err := p.Supervisor.Shutdown(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if p.RaftNode != nil {
		if err := p.RaftNode.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if p.EffectLedger != nil {
		if err := p.EffectLedger.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if p.Vault != nil {
		p.Vault.Seal()
	}
	return firstErr
}
