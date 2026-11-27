package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/sim"
	"github.com/ericsonweah/rawgo/primitives/sph"
)

// SPHManager coordinates 2D Lagrangian Smoothed Particle Hydrodynamics (SPH) simulations in MVC applications.
type SPHManager struct {
	mu             sync.RWMutex
	simulationsRun int
	lastResult     *sph.SimulationResult
	lastSim        sim.SPHDamBreakReport
}

func newSPHManager() *SPHManager {
	return &SPHManager{}
}

// Simulate runs a 2D Lagrangian SPH fluid simulation and records telemetry.
func (m *SPHManager) Simulate(req sph.SimulationRequest) (sph.SimulationResult, error) {
	res, err := sph.SimulateSPH2D(req)
	if err != nil {
		return sph.SimulationResult{}, err
	}
	m.mu.Lock()
	m.simulationsRun++
	cp := res
	m.lastResult = &cp
	m.mu.Unlock()
	return res, nil
}

// Status returns current SPH manager telemetry.
func (m *SPHManager) Status() map[string]any {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return map[string]any{
		"primitive":       "sph",
		"algorithm":       "smoothed_particle_hydrodynamics_cubic_spline_tait_leapfrog",
		"simulations_run": m.simulationsRun,
		"last_result":     m.lastResult,
		"sim_summary":     m.lastSim,
	}
}

var cachedInitialSPHDamBreak = sync.OnceValues(func() (sim.SPHDamBreakReport, error) {
	return sim.SimulateDamBreakSPH2D(4, 4, 0.05, 1.0, 1.0, 0.0005, 25)
})

func (a *App) configureSPHIntegration() error {
	if a.SPH == nil {
		a.SPH = newSPHManager()
	}
	if sRep, err := cachedInitialSPHDamBreak(); err == nil {
		a.SPH.lastSim = sRep
	}
	a.Router.Post("/api/sph/simulate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req sph.SimulationRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := a.SPH.Simulate(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))
	a.Router.Get("/_rawgo/sph/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(a.SPH.Status())
	}))
	return nil
}
