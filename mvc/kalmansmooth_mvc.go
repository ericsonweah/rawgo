package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/kalmansmooth"
)

// KalmanSmoothManager exposes Rauch-Tung-Striebel (RTS) fixed-interval optimal smoothing
// and Unscented Kalman Filter (UKF) sigma-point transform endpoints in MVC.
type KalmanSmoothManager struct {
	app            *App
	mu             sync.RWMutex
	smoothRuns     int
	lastVarReduct  float64
}

func (a *App) configureKalmanSmoothIntegration() error {
	a.KalmanSmooth = NewKalmanSmoothManager(a)
	a.KalmanSmooth.MountKalmanSmooth()
	return nil
}

// NewKalmanSmoothManager creates a new KalmanSmoothManager attached to the MVC application.
func NewKalmanSmoothManager(app *App) *KalmanSmoothManager {
	return &KalmanSmoothManager{app: app}
}

// MountKalmanSmooth registers the MVC routes for RTS fixed-interval smoothing and UKF updates.
func (m *KalmanSmoothManager) MountKalmanSmooth() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/kalmansmooth/rts", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Observations    []float64 `json:"observations"`
			DT              float64   `json:"dt"`
			ProcessAccelVar float64   `json:"process_accel_var"`
			MeasNoiseVar    float64   `json:"meas_noise_var"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		rts, err := kalmansmooth.RunRTSSmoother2D(req.Observations, req.DT, req.ProcessAccelVar, req.MeasNoiseVar)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ukf := kalmansmooth.UKFScalarNonlinearStep(1.0, 0.25, req.ProcessAccelVar, req.MeasNoiseVar, 0.2, 0.1, 1.45)

		m.mu.Lock()
		m.smoothRuns++
		m.lastVarReduct = rts.VarianceReductionPc
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"rts": rts,
			"ukf": ukf,
		})
	}))

	m.app.Router.Get("/_rawgo/kalmansmooth/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":       "kalmansmooth",
			"status":          "ready",
			"smooth_runs":     m.smoothRuns,
			"last_var_reduct": m.lastVarReduct,
		})
	}))
}
