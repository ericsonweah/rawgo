package mvc

import (
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/sim"
)

// ODEManager integrates `github.com/ericsonweah/rawgo/primitives/ode` and `sim.SimulateFluidQueueTransientODE` into MVC.
type ODEManager struct {
	app *App
}

func (a *App) configureODEIntegration() error {
	m := &ODEManager{app: a}
	a.ODE = m
	m.registerRoutes()
	return nil
}

// IntegrateHarmonicSymplectic integrates a 1D harmonic oscillator with Velocity-Verlet.
func (m *ODEManager) IntegrateHarmonicSymplectic(mass, k, q0, p0, dt float64, steps int) ode.SymplecticPhaseResult {
	sys := ode.HarmonicOscillatorSystem(mass, k)
	return ode.IntegrateSymplecticVerlet(sys, []float64{q0}, []float64{p0}, dt, steps)
}

// SimulateFluidQueue runs the companion PSFA transient fluid queue ODE solver.
func (m *ODEManager) SimulateFluidQueue(p sim.FluidQueueODEParams) sim.FluidQueueODEResult {
	return sim.SimulateFluidQueueTransientODE(p)
}

func (m *ODEManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}
	m.app.Router.Get("/_rawgo/ode/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive": "github.com/ericsonweah/rawgo/primitives/ode",
			"status":    "ready",
		})
	}))
	m.app.Router.Post("/api/ode/integrate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Mass       float64                 `json:"mass"`
			Stiffness  float64                 `json:"stiffness"`
			Q0         float64                 `json:"q0"`
			P0         float64                 `json:"p0"`
			DT         float64                 `json:"dt"`
			Steps      int                     `json:"steps"`
			FluidQueue sim.FluidQueueODEParams `json:"fluid_queue"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		symp := m.IntegrateHarmonicSymplectic(req.Mass, req.Stiffness, req.Q0, req.P0, req.DT, req.Steps)
		fluid := m.SimulateFluidQueue(req.FluidQueue)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"symplectic":  symp,
			"fluid_queue": fluid,
		})
	}))
}
