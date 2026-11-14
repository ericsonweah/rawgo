package mvc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/monitor"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// DeployManager integrates primitives/deploy (content-addressable OCI tar+gzip layer & manifest builder,
// sandbox rootfs assembler, Blue-Green / progressive Canary rollout controller, zero-downtime DynamicCertRotator,
// online database snapshot retention pruner, and containerless production ops bundle synthesizer) with
// primitives/pm, app.Proxy (canary traffic weight shifting), and app.Monitor (automatic SLO rollback).
type DeployManager struct {
	app         *App
	Layers      *deploy.LayerStore
	Rollouts    *deploy.RolloutController
	SlotTracker *pm.RolloutSlotTracker
	CertRotator *deploy.DynamicCertRotator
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
			"version":  "v0.3.0",
			"snapshot": snap,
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

	for _, prefix := range []string{"/_rawgo/deploy", "/api/deploy"} {
		app.Router.Post(prefix+"/start", startHandler)
		app.Router.Post(prefix+"/advance", advanceHandler)
		app.Router.Get(prefix+"/status", statusHandler)
		app.Router.Get(prefix+"/cert-rotator", certRotatorHandler)
		app.Router.Post(prefix+"/ops-bundle", opsBundleHandler)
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
}
