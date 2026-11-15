package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/fvm"
	"github.com/ericsonweah/rawgo/primitives/sim"
)

// FVMManager coordinates 1D Finite Volume Method (Rusanov/Godunov + MUSCL Minmod TVD) conservation law simulations in MVC.
type FVMManager struct {
	mu          sync.RWMutex
	simulations int
	lastResult  fvm.SimulationResult
	lastSim     sim.FVMConservationReport
}

type initialFVMSeed struct {
	res    fvm.SimulationResult
	simRep sim.FVMConservationReport
	hasSim bool
}

var cachedInitialFVMSeed = sync.OnceValues(func() (initialFVMSeed, error) {
	n := 40
	initCells := make([]float64, n)
	for i := 0; i < n; i++ {
		x := (float64(i) + 0.5) / float64(n)
		initCells[i] = 1.0 + 0.4*math.Sin(2.0*math.Pi*x)
	}
	res, err := fvm.SimulateHyperbolicConservationFVM(fvm.SimulationRequest{
		Equation:     "burgers",
		FluxScheme:   "rusanov",
		Limiter:      "minmod",
		Boundary:     "periodic",
		DomainLength: 1.0,
		InitialCells: initCells,
		Steps:        30,
		DT:           0.004,
	})
	if err != nil {
		return initialFVMSeed{}, err
	}
	out := initialFVMSeed{res: res}
	if rep, sErr := sim.SimulateTrafficShockwaveFVM1D(initCells, 1.0, 30, 0.004); sErr == nil {
		out.simRep = rep
		out.hasSim = true
	}
	return out, nil
})

func (a *App) configureFVMIntegration() error {
	mgr := &FVMManager{}
	seed, err := cachedInitialFVMSeed()
	if err != nil {
		return err
	}
	mgr.lastResult = seed.res
	mgr.simulations = 1
	if seed.hasSim {
		mgr.lastSim = seed.simRep
	}
	a.FVM = mgr

	a.Router.Post("/api/fvm/simulate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req fvm.SimulationRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := fvm.SimulateHyperbolicConservationFVM(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		mgr.mu.Lock()
		mgr.simulations++
		mgr.lastResult = out
		mgr.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))

	a.Router.Get("/_rawgo/fvm/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		defer mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":   "fvm",
			"simulations": mgr.simulations,
			"last_result": mgr.lastResult,
			"sim_summary": mgr.lastSim,
		})
	}))

	return nil
}
