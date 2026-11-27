package mvc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/monitor"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// DeployManager integrates primitives/deploy (content-addressable OCI tar+gzip layer & manifest builder,
// sandbox rootfs assembler, Blue-Green / progressive Canary rollout controller, health-gated RollingCanarySupervisor,
// zero-downtime DynamicCertRotator, online database snapshot retention pruner, and containerless production ops
// bundle synthesizer) with primitives/pm, app.Proxy (canary traffic weight shifting), and app.Monitor (automatic SLO rollback).
type DeployManager struct {
	app         *App
	Layers      *deploy.LayerStore
	Rollouts    *deploy.RolloutController
	SlotTracker *pm.RolloutSlotTracker
	CertRotator *deploy.DynamicCertRotator

	canaryMu          sync.RWMutex
	canarySupervisors map[string]*deploy.RollingCanarySupervisor
	quorumReports     map[string]*deploy.QuorumRolloutReport

	fencingMu           sync.RWMutex
	fencingCoordinators map[string]*deploy.FencingLeaseCoordinator
	fencingGuards       map[string]*deploy.FencedResourceGuard

	trafficCanaryMu sync.RWMutex
	trafficCanaries map[string]*deploy.TrafficSplitCanaryController
}

func (app *App) configureDeployIntegration() error {
	dir := ""
	if strings.TrimSpace(app.DataDir) != "" {
		dir = filepath.Join(app.DataDir, "oci-store")
	} else {
		tmp, err := os.MkdirTemp("", "rawgo-oci-store-*")
		if err != nil {
			return err
		}
		dir = tmp
	}

	store, err := deploy.NewLayerStore(dir)
	if err != nil {
		return err
	}
	slotTracker := pm.NewRolloutSlotTracker()
	rotator := deploy.NewDynamicCertRotator()
	if app.Config != nil {
		certFile := strings.TrimSpace(app.Config.String("TLS_CERT_FILE", ""))
		keyFile := strings.TrimSpace(app.Config.String("TLS_KEY_FILE", ""))
		clientCAFile := strings.TrimSpace(app.Config.String("TLS_CLIENT_CA_FILE", ""))
		if certFile != "" && keyFile != "" {
			if _, err := rotator.ReloadFromFiles(certFile, keyFile, clientCAFile); err != nil {
				return err
			}
		}
	}

	dm := &DeployManager{
		app:         app,
		Layers:      store,
		SlotTracker: slotTracker,
		CertRotator: rotator,
	}

	if strings.TrimSpace(app.DataDir) != "" {
		rc, err := deploy.NewDurableRolloutController(
			filepath.Join(app.DataDir, "deploy", "rollouts.json"),
			func(st deploy.RolloutStatus) { dm.onTrafficShift(st) },
		)
		if err != nil {
			return err
		}
		dm.Rollouts = rc
	} else {
		dm.Rollouts = deploy.NewRolloutController(func(st deploy.RolloutStatus) {
			dm.onTrafficShift(st)
		})
	}

	app.Deploy = dm
	app.registerDeployRoutes()
	return nil
}

// OpenReleaseLayout opens a crash-safe immutable release directory layout (releases/, current, shared/) under rootDir.
func (dm *DeployManager) OpenReleaseLayout(rootDir string) (*deploy.ReleaseLayout, error) {
	return deploy.OpenReleaseLayout(rootDir)
}

// NewCertRotator creates an independent lock-free DynamicCertRotator instance.
func (dm *DeployManager) NewCertRotator() *deploy.DynamicCertRotator {
	return deploy.NewDynamicCertRotator()
}

// ReloadCertFromPEM atomically swaps the default DeployManager DynamicCertRotator certificate and optional mTLS client CAs.
func (dm *DeployManager) ReloadCertFromPEM(certPEM, keyPEM, clientCAPEM []byte) (deploy.CertRotationSnapshot, error) {
	if dm.CertRotator == nil {
		dm.CertRotator = deploy.NewDynamicCertRotator()
	}
	snap, err := dm.CertRotator.ReloadFromPEM(certPEM, keyPEM, clientCAPEM)
	if err == nil && dm.app != nil && dm.app.Events != nil {
		_ = dm.app.Events.Publish(context.Background(), event.Event{
			Name:    "deploy.cert_rotated",
			Payload: snap,
		})
	}
	return snap, err
}

// ReloadCertFromFiles atomically reloads the default DeployManager DynamicCertRotator from PEM files on disk.
func (dm *DeployManager) ReloadCertFromFiles(certPath, keyPath, clientCAPath string) (deploy.CertRotationSnapshot, error) {
	if dm.CertRotator == nil {
		dm.CertRotator = deploy.NewDynamicCertRotator()
	}
	snap, err := dm.CertRotator.ReloadFromFiles(certPath, keyPath, clientCAPath)
	if err == nil && dm.app != nil && dm.app.Events != nil {
		_ = dm.app.Events.Publish(context.Background(), event.Event{
			Name:    "deploy.cert_rotated",
			Payload: snap,
		})
	}
	return snap, err
}

// PruneBackups retains the newest keepLast snapshot files matching suffix in backupDir and removes older snapshots.
func (dm *DeployManager) PruneBackups(backupDir, suffix string, keepLast int) (deploy.SnapshotPruneResult, error) {
	return deploy.PruneSnapshotFiles(backupDir, suffix, keepLast)
}

// SynthesizeOpsBundle generates hardened containerless systemd, backup timer, launchd, .env.example, and BUNDLE_MANIFEST.json artifacts.
func (dm *DeployManager) SynthesizeOpsBundle(outDir string, spec deploy.ProductionBundleSpec) (*deploy.ProductionBundleResult, error) {
	return deploy.SynthesizeProductionBundle(outDir, spec)
}

// VerifyOpsBundle verifies SHA-256 digests, unlisted-file guards, and optional Ed25519 manifest signature on bundleDir.
func (dm *DeployManager) VerifyOpsBundle(bundleDir string, pubKey ed25519.PublicKey) error {
	return deploy.VerifyProductionBundle(bundleDir, pubKey)
}

func (dm *DeployManager) onTrafficShift(st deploy.RolloutStatus) {
	dm.SlotTracker.RecordSlotUpdate(pm.RolloutSlotStatus{
		ServiceName:      st.ServiceName,
		Phase:            string(st.Phase),
		ActiveStableSlot: st.ActiveStableSlot,
		CandidateSlot:    st.CandidateSlot,
		StableWeight:     st.StableWeight,
		CanaryWeight:     st.CanaryWeight,
		UpdatedAt:        st.UpdatedAt,
	})

	// Shift traffic weights in app.Proxy if backend URLs are provided
	if dm.app != nil && dm.app.Proxy != nil && st.StableBackendURL != "" && st.CanaryBackendURL != "" {
		var backends []proxy.BackendConfig
		if st.StableWeight > 0 {
			backends = append(backends, proxy.BackendConfig{
				ID:       st.ActiveStableSlot,
				URL:      st.StableBackendURL,
				Weight:   st.StableWeight,
				Draining: false,
				Metadata: map[string]string{"slot": st.ActiveStableSlot, "image": st.StableImage},
			})
		}
		if st.CanaryWeight > 0 {
			backends = append(backends, proxy.BackendConfig{
				ID:       st.CandidateSlot,
				URL:      st.CanaryBackendURL,
				Weight:   st.CanaryWeight,
				Draining: false,
				Metadata: map[string]string{"slot": st.CandidateSlot, "image": st.CanaryImage},
			})
		}
		if len(backends) > 0 {
			_ = dm.app.Proxy.UpdatePoolBackends("default", backends)
		}
	}

	if dm.app != nil {
		ctx := context.Background()
		if dm.app.Events != nil {
			_ = dm.app.Events.Publish(ctx, event.Event{
				Name:    "deploy.traffic_shifted",
				Payload: st,
			})
		}
		dm.app.PublishLiveEnvelope(ctx, "deploy", "deploy.traffic_shifted", "deploy", st)
	}
}

// StartRollout registers an SLO in app.Monitor for the service and initiates a Blue-Green / Canary rollout.
func (dm *DeployManager) StartRollout(spec deploy.RolloutSpec) (deploy.RolloutStatus, error) {
	if dm.app != nil && dm.app.Monitor != nil {
		targetRatio := 0.98
		if spec.SLO.MaxErrorRate > 0 && spec.SLO.MaxErrorRate < 1.0 {
			targetRatio = 1.0 - spec.SLO.MaxErrorRate
		}
		latMs := 250.0
		if spec.SLO.MaxP99Latency > 0 {
			latMs = float64(spec.SLO.MaxP99Latency.Milliseconds())
		}
		dm.app.Monitor.SLOs.Register(monitor.SLODefinition{
			Name:               "canary:" + spec.ServiceName,
			TargetRatio:        targetRatio,
			LatencyThresholdMs: latMs,
		})
	}
	return dm.Rollouts.StartRollout(spec)
}

// EvaluateCanaryFromMonitor reads the live SLO status from app.Monitor for "canary:<serviceName>"
// and triggers an automatic zero-downtime rollback if the error budget / error-rate threshold is breached.
func (dm *DeployManager) EvaluateCanaryFromMonitor(serviceName string) (deploy.RolloutStatus, bool, error) {
	sloName := "canary:" + strings.TrimSpace(serviceName)
	var snap deploy.SLOMetricsSnapshot
	if dm.app != nil && dm.app.Monitor != nil {
		if st, ok := dm.app.Monitor.SLOs.Status(sloName); ok && st.TotalEvents > 0 {
			snap = deploy.SLOMetricsSnapshot{
				SampleCount: int(st.TotalEvents),
				ErrorRate:   float64(st.BadEvents) / float64(st.TotalEvents),
			}
		}
	}
	return dm.Rollouts.EvaluateSLO(serviceName, snap)
}

// NewRollingCanarySupervisor constructs and registers a health-gated *deploy.RollingCanarySupervisor
// for serviceName using the exact public rawgo-deploy implementation.
func (dm *DeployManager) NewRollingCanarySupervisor(serviceName string, initialGeneration uint64, driver deploy.CanaryDriver) *deploy.RollingCanarySupervisor {
	sup := deploy.NewRollingCanarySupervisor(initialGeneration, driver)
	if dm == nil {
		return sup
	}
	clean := strings.TrimSpace(serviceName)
	if clean == "" {
		clean = "default"
	}
	dm.canaryMu.Lock()
	if dm.canarySupervisors == nil {
		dm.canarySupervisors = make(map[string]*deploy.RollingCanarySupervisor)
	}
	dm.canarySupervisors[clean] = sup
	dm.canaryMu.Unlock()
	return sup
}

// RollingCanarySupervisor looks up a registered *deploy.RollingCanarySupervisor by serviceName.
func (dm *DeployManager) RollingCanarySupervisor(serviceName string) (*deploy.RollingCanarySupervisor, bool) {
	if dm == nil {
		return nil, false
	}
	clean := strings.TrimSpace(serviceName)
	if clean == "" {
		clean = "default"
	}
	dm.canaryMu.RLock()
	sup, ok := dm.canarySupervisors[clean]
	dm.canaryMu.RUnlock()
	return sup, ok && sup != nil
}

// RollingCanarySnapshots returns point-in-time snapshots of all registered RollingCanarySupervisor instances.
func (dm *DeployManager) RollingCanarySnapshots() map[string]deploy.CanarySupervisorSnapshot {
	out := make(map[string]deploy.CanarySupervisorSnapshot)
	if dm == nil {
		return out
	}
	dm.canaryMu.RLock()
	defer dm.canaryMu.RUnlock()
	for name, sup := range dm.canarySupervisors {
		if sup != nil {
			out[name] = sup.Snapshot()
		}
	}
	return out
}

// EvaluateCanaryWindow evaluates request telemetry samples against a CanarySLOPolicy (error-rate bps + p95/p99 latency).
func (dm *DeployManager) EvaluateCanaryWindow(samples []deploy.CanaryRequestSample, policy deploy.CanarySLOPolicy) deploy.CanarySLOVerdict {
	return deploy.EvaluateCanaryWindow(samples, policy)
}

// NewQuorumRolloutCoordinator constructs a multi-shard wave-based *deploy.QuorumRolloutCoordinator
// enforcing MinAvailableQuorum, MaxUnavailable, and fleet-wide rollback on canary SLO breach.
func (dm *DeployManager) NewQuorumRolloutCoordinator(shards []deploy.ShardTarget, policy deploy.QuorumRolloutPolicy) (*deploy.QuorumRolloutCoordinator, error) {
	return deploy.NewQuorumRolloutCoordinator(shards, policy)
}

// ExecuteQuorumRollout runs coord.ExecuteRollout(ctx, bundle), records the resulting *deploy.QuorumRolloutReport
// under serviceName for operational inspection on /api/deploy/quorum/status, and publishes an audit event on app.Events.
func (dm *DeployManager) ExecuteQuorumRollout(
	ctx context.Context,
	serviceName string,
	coord *deploy.QuorumRolloutCoordinator,
	bundle deploy.SignedReleaseBundle,
) (*deploy.QuorumRolloutReport, error) {
	if coord == nil {
		return nil, deploy.ErrInvalidQuorumPolicy
	}
	rep, err := coord.ExecuteRollout(ctx, bundle)
	if dm != nil && rep != nil {
		clean := strings.TrimSpace(serviceName)
		if clean == "" {
			clean = strings.TrimSpace(bundle.ServiceName)
		}
		if clean == "" {
			clean = "default"
		}
		dm.canaryMu.Lock()
		if dm.quorumReports == nil {
			dm.quorumReports = make(map[string]*deploy.QuorumRolloutReport)
		}
		dm.quorumReports[clean] = rep
		dm.canaryMu.Unlock()
		if dm.app != nil && dm.app.Events != nil {
			_ = dm.app.Events.Publish(ctx, event.Event{
				Name: "deploy.quorum_rollout.completed",
				Payload: map[string]any{
					"service_name":                  clean,
					"release_id":                    rep.ReleaseID,
					"candidate_generation":          rep.CandidateGeneration,
					"fleet_state":                   rep.FleetState,
					"promoted_shards":               rep.PromotedShards,
					"rolled_back_shards":            rep.RolledBackShards,
					"min_observed_available_shards": rep.MinObservedAvailableShards,
				},
			})
		}
	}
	return rep, err
}

// QuorumRolloutReports returns the latest QuorumRolloutReport per registered serviceName.
func (dm *DeployManager) QuorumRolloutReports() map[string]*deploy.QuorumRolloutReport {
	out := make(map[string]*deploy.QuorumRolloutReport)
	if dm == nil {
		return out
	}
	dm.canaryMu.RLock()
	defer dm.canaryMu.RUnlock()
	for k, rep := range dm.quorumReports {
		if rep != nil {
			out[k] = rep
		}
	}
	return out
}

// PlanFailureDomainPlacement computes a deterministic anti-affinity replica placement across Region -> Zone -> Rack -> NodeID.
func (dm *DeployManager) PlanFailureDomainPlacement(nodes []deploy.FailureDomainNode, policy deploy.PlacementPolicy) (*deploy.PlacementPlan, error) {
	return deploy.PlanFailureDomainPlacement(nodes, policy)
}

// RebalanceFailureDomainPlacement repairs anti-affinity or unhealthy/cordoned node assignments while minimizing migrations.
func (dm *DeployManager) RebalanceFailureDomainPlacement(current []deploy.ReplicaAssignment, nodes []deploy.FailureDomainNode, policy deploy.PlacementPolicy) (*deploy.PlacementRebalancePlan, error) {
	return deploy.RebalanceFailureDomainPlacement(current, nodes, policy)
}

// NewFencingLeaseCoordinator creates and registers a monotonic Ed25519 FencingLeaseCoordinator under name.
func (dm *DeployManager) NewFencingLeaseCoordinator(name string, signingKey ed25519.PrivateKey, defaultTTL time.Duration) (*deploy.FencingLeaseCoordinator, error) {
	coord, err := deploy.NewFencingLeaseCoordinator(signingKey, defaultTTL)
	if err != nil {
		return nil, err
	}
	if dm != nil {
		clean := strings.TrimSpace(name)
		if clean == "" {
			clean = "default"
		}
		dm.fencingMu.Lock()
		if dm.fencingCoordinators == nil {
			dm.fencingCoordinators = make(map[string]*deploy.FencingLeaseCoordinator)
		}
		dm.fencingCoordinators[clean] = coord
		dm.fencingMu.Unlock()
	}
	return coord, nil
}

// FencingLeaseCoordinator retrieves a registered *deploy.FencingLeaseCoordinator by name.
func (dm *DeployManager) FencingLeaseCoordinator(name string) (*deploy.FencingLeaseCoordinator, bool) {
	if dm == nil {
		return nil, false
	}
	clean := strings.TrimSpace(name)
	if clean == "" {
		clean = "default"
	}
	dm.fencingMu.RLock()
	c, ok := dm.fencingCoordinators[clean]
	dm.fencingMu.RUnlock()
	return c, ok && c != nil
}

// NewFencedResourceGuard creates and registers a monotonic high-water *deploy.FencedResourceGuard under name.
func (dm *DeployManager) NewFencedResourceGuard(name string, trustedPub ed25519.PublicKey) *deploy.FencedResourceGuard {
	guard := deploy.NewFencedResourceGuard(trustedPub)
	if dm != nil {
		clean := strings.TrimSpace(name)
		if clean == "" {
			clean = "default"
		}
		dm.fencingMu.Lock()
		if dm.fencingGuards == nil {
			dm.fencingGuards = make(map[string]*deploy.FencedResourceGuard)
		}
		dm.fencingGuards[clean] = guard
		dm.fencingMu.Unlock()
	}
	return guard
}

// FencedResourceGuard retrieves a registered *deploy.FencedResourceGuard by name.
func (dm *DeployManager) FencedResourceGuard(name string) (*deploy.FencedResourceGuard, bool) {
	if dm == nil {
		return nil, false
	}
	clean := strings.TrimSpace(name)
	if clean == "" {
		clean = "default"
	}
	dm.fencingMu.RLock()
	g, ok := dm.fencingGuards[clean]
	dm.fencingMu.RUnlock()
	return g, ok && g != nil
}

func (app *App) registerDeployRoutes() {
	if app == nil || app.Router == nil || app.Deploy == nil {
		return
	}
	startHandler := func(w http.ResponseWriter, r *http.Request) {
		var spec deploy.RolloutSpec
		if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		st, err := app.Deploy.StartRollout(spec)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "rollout": st})
	}
	advanceHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ServiceName string `json:"service_name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		st, err := app.Deploy.Rollouts.AdvanceCanary(req.ServiceName)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "rollout": st})
	}
	statusHandler := func(w http.ResponseWriter, r *http.Request) {
		svc := r.URL.Query().Get("service_name")
		st, ok := app.Deploy.Rollouts.GetRollout(svc)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":      ok,
			"rollout": st,
		})
	}

	certRotatorHandler := func(w http.ResponseWriter, _ *http.Request) {
		var snap deploy.CertRotationSnapshot
		if app.Deploy.CertRotator != nil {
			snap = app.Deploy.CertRotator.Snapshot()
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"version":  "v" + deploy.Version,
			"snapshot": snap,
		})
	}
	canaryEvaluateHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Policy  *deploy.CanarySLOPolicy      `json:"policy,omitempty"`
			Samples []deploy.CanaryRequestSample `json:"samples"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		policy := deploy.DefaultCanarySLOPolicy()
		if req.Policy != nil {
			policy = *req.Policy
		}
		verdict := app.Deploy.EvaluateCanaryWindow(req.Samples, policy)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"version": "v" + deploy.Version,
			"verdict": verdict,
		})
	}
	canarySupervisorHandler := func(w http.ResponseWriter, r *http.Request) {
		svc := strings.TrimSpace(r.URL.Query().Get("service_name"))
		if svc != "" {
			sup, ok := app.Deploy.RollingCanarySupervisor(svc)
			if !ok {
				_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "rolling canary supervisor not registered"})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"ok":       true,
				"version":  "v" + deploy.Version,
				"snapshot": sup.Snapshot(),
			})
			return
		}
		snaps := app.Deploy.RollingCanarySnapshots()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"version":     "v" + deploy.Version,
			"count":       len(snaps),
			"supervisors": snaps,
		})
	}
	opsBundleHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			OutputDir     string                      `json:"output_dir"`
			Spec          deploy.ProductionBundleSpec `json:"spec"`
			SignEphemeral bool                        `json:"sign_ephemeral"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		outDir := strings.TrimSpace(req.OutputDir)
		if outDir == "" {
			base := app.DataDir
			if strings.TrimSpace(base) == "" {
				base = os.TempDir()
			}
			svc := strings.TrimSpace(req.Spec.ServiceName)
			if svc == "" {
				svc = "rawgo-service"
			}
			outDir = filepath.Join(base, "ops-bundles", filepath.Base(svc))
		}
		var pubHex string
		if req.SignEphemeral && len(req.Spec.SigningPrivateKey) == 0 {
			pub, priv, kErr := ed25519.GenerateKey(rand.Reader)
			if kErr != nil {
				_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": kErr.Error()})
				return
			}
			req.Spec.SigningPrivateKey = priv
			pubHex = hex.EncodeToString(pub)
		}
		res, err := app.Deploy.SynthesizeOpsBundle(outDir, req.Spec)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":             true,
			"bundle":         res,
			"public_key_hex": pubHex,
		})
	}

	quorumStatusHandler := func(w http.ResponseWriter, r *http.Request) {
		svc := strings.TrimSpace(r.URL.Query().Get("service_name"))
		reports := app.Deploy.QuorumRolloutReports()
		if svc != "" {
			rep, ok := reports[svc]
			if !ok {
				_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "quorum rollout report not found"})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"ok":      true,
				"version": "v" + deploy.Version,
				"report":  rep,
			})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"version": "v" + deploy.Version,
			"count":   len(reports),
			"reports": reports,
		})
	}

	for _, prefix := range []string{"/_rawgo/deploy", "/api/deploy"} {
		app.Router.Post(prefix+"/start", startHandler)
		app.Router.Post(prefix+"/advance", advanceHandler)
		app.Router.Get(prefix+"/status", statusHandler)
		app.Router.Get(prefix+"/cert-rotator", certRotatorHandler)
		app.Router.Post(prefix+"/canary/evaluate", canaryEvaluateHandler)
		app.Router.Get(prefix+"/canary/supervisor", canarySupervisorHandler)
		app.Router.Get(prefix+"/quorum/status", quorumStatusHandler)
		app.Router.Post(prefix+"/ops-bundle", opsBundleHandler)
		app.Router.Post(prefix+"/placement/plan", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Nodes  []deploy.FailureDomainNode `json:"nodes"`
				Policy deploy.PlacementPolicy     `json:"policy"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			plan, err := app.Deploy.PlanFailureDomainPlacement(req.Nodes, req.Policy)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "version": "v" + deploy.Version, "plan": plan})
		})
		app.Router.Post(prefix+"/placement/rebalance", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Current []deploy.ReplicaAssignment `json:"current"`
				Nodes   []deploy.FailureDomainNode `json:"nodes"`
				Policy  deploy.PlacementPolicy     `json:"policy"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			plan, err := app.Deploy.RebalanceFailureDomainPlacement(req.Current, req.Nodes, req.Policy)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "version": "v" + deploy.Version, "rebalance": plan})
		})
		app.Router.Post(prefix+"/fencing/acquire", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Coordinator string `json:"coordinator,omitempty"`
				ResourceID  string `json:"resource_id"`
				HolderID    string `json:"holder_id"`
				TTLSeconds  int    `json:"ttl_seconds,omitempty"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			coord, ok := app.Deploy.FencingLeaseCoordinator(req.Coordinator)
			if !ok {
				_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "fencing lease coordinator not registered"})
				return
			}
			var ttl time.Duration
			if req.TTLSeconds > 0 {
				ttl = time.Duration(req.TTLSeconds) * time.Second
			}
			lease, err := coord.AcquireLease(req.ResourceID, req.HolderID, ttl)
			if err != nil {
				status := http.StatusUnprocessableEntity
				if errors.Is(err, deploy.ErrLeaseHeldByAnother) {
					status = http.StatusConflict
				}
				_ = rawhttp.JSON(w, status, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "lease": lease})
		})
		app.Router.Post(prefix+"/fencing/verify", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Guard string                    `json:"guard,omitempty"`
				Lease deploy.SignedFencingLease `json:"lease"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			guard, ok := app.Deploy.FencedResourceGuard(req.Guard)
			if !ok {
				_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "fenced resource guard not registered"})
				return
			}
			if err := guard.ValidateAndAdvance(req.Lease, time.Now().UTC()); err != nil {
				status := http.StatusConflict
				if errors.Is(err, deploy.ErrInvalidFencingSignature) || errors.Is(err, deploy.ErrFencingLeaseExpired) {
					status = http.StatusUnauthorized
				}
				_ = rawhttp.JSON(w, status, map[string]any{"ok": false, "error": err.Error(), "high_water_token": guard.HighWaterToken(req.Lease.ResourceID)})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"ok":               true,
				"high_water_token": guard.HighWaterToken(req.Lease.ResourceID),
			})
		})
	}

	if app.UnifiedServer != nil {
		app.UnifiedServer.WS().On("deploy.status", func(c *rawunified.WSContext) error {
			var req struct {
				ServiceName string `json:"service_name"`
			}
			_ = c.Bind(&req)
			st, ok := app.Deploy.Rollouts.GetRollout(req.ServiceName)
			return c.Reply(200, map[string]any{"ok": ok, "rollout": st})
		})
	}

	app.registerTrafficSplitCanaryRoutes()
}

// NewTrafficSplitCanary creates and registers a Multi-Window Multi-Burn-Rate TrafficSplitCanaryController under name.
func (dm *DeployManager) NewTrafficSplitCanary(name string, policy deploy.MultiWindowBurnRatePolicy, nowFn ...func() time.Time) (*deploy.TrafficSplitCanaryController, error) {
	ctrl, err := deploy.NewTrafficSplitCanaryController(policy, nowFn...)
	if err != nil {
		return nil, err
	}
	if dm != nil {
		clean := strings.TrimSpace(name)
		if clean == "" {
			clean = "default"
		}
		dm.trafficCanaryMu.Lock()
		if dm.trafficCanaries == nil {
			dm.trafficCanaries = make(map[string]*deploy.TrafficSplitCanaryController)
		}
		dm.trafficCanaries[clean] = ctrl
		dm.trafficCanaryMu.Unlock()
	}
	return ctrl, nil
}

// TrafficSplitCanary looks up a registered *deploy.TrafficSplitCanaryController by name.
func (dm *DeployManager) TrafficSplitCanary(name string) (*deploy.TrafficSplitCanaryController, bool) {
	if dm == nil {
		return nil, false
	}
	clean := strings.TrimSpace(name)
	if clean == "" {
		clean = "default"
	}
	dm.trafficCanaryMu.RLock()
	ctrl, ok := dm.trafficCanaries[clean]
	dm.trafficCanaryMu.RUnlock()
	return ctrl, ok && ctrl != nil
}

// NewCanaryTrafficRouter constructs a zero-allocation FNV-1a sticky basis-point L7 CanaryTrafficRouter.
func (dm *DeployManager) NewCanaryTrafficRouter(ctrl *deploy.TrafficSplitCanaryController, cfg ...deploy.CanaryRouterConfig) *deploy.CanaryTrafficRouter {
	return deploy.NewCanaryTrafficRouter(ctrl, cfg...)
}

// TrafficSplitCanarySnapshots returns point-in-time snapshots of all registered TrafficSplitCanaryController instances.
func (dm *DeployManager) TrafficSplitCanarySnapshots() map[string]deploy.TrafficSplitCanarySnapshot {
	out := make(map[string]deploy.TrafficSplitCanarySnapshot)
	if dm == nil {
		return out
	}
	dm.trafficCanaryMu.RLock()
	for name, ctrl := range dm.trafficCanaries {
		if ctrl != nil {
			out[name] = ctrl.Snapshot()
		}
	}
	dm.trafficCanaryMu.RUnlock()
	return out
}

func (app *App) registerTrafficSplitCanaryRoutes() {
	if app == nil || app.Router == nil || app.Deploy == nil {
		return
	}
	for _, prefix := range []string{"/_rawgo/deploy", "/api/deploy"} {
		app.Router.Post(prefix+"/traffic-canary/create", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Name   string                           `json:"name"`
				Policy deploy.MultiWindowBurnRatePolicy `json:"policy"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			ctrl, err := app.Deploy.NewTrafficSplitCanary(req.Name, req.Policy)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"ok":       true,
				"version":  "v" + deploy.Version,
				"snapshot": ctrl.Snapshot(),
			})
		})
		app.Router.Post(prefix+"/traffic-canary/evaluate", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			ctrl, ok := app.Deploy.TrafficSplitCanary(req.Name)
			if !ok {
				_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "traffic canary controller not found"})
				return
			}
			dec, err := ctrl.Evaluate()
			if err != nil {
				status := http.StatusUnprocessableEntity
				if errors.Is(err, deploy.ErrStaleFencingToken) {
					status = http.StatusConflict
				}
				_ = rawhttp.JSON(w, status, map[string]any{"ok": false, "error": err.Error(), "decision": dec, "snapshot": ctrl.Snapshot()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "decision": dec, "snapshot": ctrl.Snapshot()})
		})
		app.Router.Get(prefix+"/traffic-canary/status", func(w http.ResponseWriter, _ *http.Request) {
			snaps := app.Deploy.TrafficSplitCanarySnapshots()
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"ok":          true,
				"version":     "v" + deploy.Version,
				"count":       len(snaps),
				"controllers": snaps,
			})
		})
	}
}

