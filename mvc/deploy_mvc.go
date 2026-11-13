package mvc

import (
	"context"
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
// sandbox rootfs assembler, and Blue-Green / progressive Canary rollout controller) with primitives/pm,
// app.Proxy (canary traffic weight shifting), and app.Monitor (automatic SLO rollback).
type DeployManager struct {
	app         *App
	Layers      *deploy.LayerStore
	Rollouts    *deploy.RolloutController
	SlotTracker *pm.RolloutSlotTracker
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

	dm := &DeployManager{
		app:         app,
		Layers:      store,
		SlotTracker: slotTracker,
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

	for _, prefix := range []string{"/_rawgo/deploy", "/api/deploy"} {
		app.Router.Post(prefix+"/start", startHandler)
		app.Router.Post(prefix+"/advance", advanceHandler)
		app.Router.Get(prefix+"/status", statusHandler)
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
