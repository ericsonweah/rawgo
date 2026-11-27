package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/eikonal"
	"github.com/ericsonweah/rawgo/primitives/spatial"
)

// EikonalManager coordinates James Sethian Fast Marching Method (FMM) 2D Eikonal PDE solving in MVC applications.
type EikonalManager struct {
	mu          sync.RWMutex
	solvesRun   int
	lastResult  *eikonal.EikonalResult
	lastSpatial spatial.SpatialEikonalFrontReport
}

func newEikonalManager() *EikonalManager {
	return &EikonalManager{}
}

// Solve runs the 2D Fast Marching Eikonal PDE solver and records telemetry.
func (m *EikonalManager) Solve(req eikonal.EikonalRequest) (eikonal.EikonalResult, error) {
	res, err := eikonal.SolveEikonalFMM2D(req)
	if err != nil {
		return eikonal.EikonalResult{}, err
	}
	m.mu.Lock()
	m.solvesRun++
	cp := res
	m.lastResult = &cp
	m.mu.Unlock()
	return res, nil
}

// Status returns current Eikonal manager telemetry.
func (m *EikonalManager) Status() map[string]any {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return map[string]any{
		"primitive":       "eikonal",
		"algorithm":       "sethian_fast_marching_upwind_godunov_eikonal_2d",
		"solves_run":      m.solvesRun,
		"last_result":     m.lastResult,
		"spatial_summary": m.lastSpatial,
	}
}

func (a *App) configureEikonalIntegration() error {
	if a.Eikonal == nil {
		a.Eikonal = newEikonalManager()
	}
	speed := make([][]float64, 9)
	for y := 0; y < 9; y++ {
		speed[y] = make([]float64, 9)
		for x := 0; x < 9; x++ {
			speed[y][x] = 1.0 + 0.1*float64(x+y)
		}
	}
	if sRep, err := spatial.SolveSpatialEikonalFastMarching2D(speed, 0.2, 1, 1, 7, 7); err == nil {
		a.Eikonal.lastSpatial = sRep
	}
	a.Router.Post("/api/eikonal/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req eikonal.EikonalRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := a.Eikonal.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))
	a.Router.Get("/_rawgo/eikonal/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(a.Eikonal.Status())
	}))
	return nil
}
