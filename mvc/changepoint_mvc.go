package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/changepoint"
)

// ChangepointManager exposes PELT exact penalized segmentation, BOCPD, and CUSUM endpoints in MVC.
type ChangepointManager struct {
	app            *App
	mu             sync.RWMutex
	detections     int
	lastNumRegimes int
}

func (a *App) configureChangepointIntegration() error {
	a.Changepoint = NewChangepointManager(a)
	a.Changepoint.MountChangepoint()
	return nil
}

// NewChangepointManager creates a new ChangepointManager attached to the MVC application.
func NewChangepointManager(app *App) *ChangepointManager {
	return &ChangepointManager{app: app}
}

// MountChangepoint registers the MVC routes for PELT, BOCPD, and CUSUM changepoint detection.
func (m *ChangepointManager) MountChangepoint() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/changepoint/detect", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var cfg changepoint.Config
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := changepoint.DetectChangepoints(cfg)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.detections++
		m.lastNumRegimes = len(res.Segments)
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))

	m.app.Router.Get("/_rawgo/changepoint/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":        "changepoint",
			"status":           "ready",
			"detections":       m.detections,
			"last_num_regimes": m.lastNumRegimes,
		})
	}))
}
