package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/dsp"
	"github.com/ericsonweah/rawgo/primitives/waveeq"
)

// WaveEqManager exposes 1D/2D hyperbolic wave equation FDTD simulations in MVC.
type WaveEqManager struct {
	mu          sync.RWMutex
	simsRun     int
	lastOutcome waveeq.WaveSimulationResult
}

var cachedInitialWaveEqOutcome = sync.OnceValues(func() (waveeq.WaveSimulationResult, error) {
	return waveeq.SimulateHyperbolicWaveFDTD(waveeq.WaveSimulationRequest{
		Nx:        41,
		Ny:        41,
		WaveSpeed: 1.0,
		Steps:     50,
		Boundary:  "dirichlet",
		StandingMode: &waveeq.StandingMode{
			ModeX:     1,
			ModeY:     1,
			Amplitude: 1.0,
		},
	})
})

func (a *App) configureWaveEqIntegration() error {
	mgr := &WaveEqManager{}
	res, err := cachedInitialWaveEqOutcome()
	if err != nil {
		return err
	}
	mgr.simsRun = 1
	mgr.lastOutcome = res
	a.WaveEq = mgr

	a.Router.Post("/api/waveeq/simulate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req waveeq.WaveSimulationRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := waveeq.SimulateHyperbolicWaveFDTD(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		mgr.mu.Lock()
		mgr.simsRun++
		mgr.lastOutcome = out
		mgr.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))

	a.Router.Get("/_rawgo/waveeq/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		runs := mgr.simsRun
		last := mgr.lastOutcome
		mgr.mu.RUnlock()

		dspRep, _ := dsp.SimulateAcousticWaveguideFDTD(65, 80, 0.5)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":       "waveeq",
			"simulations_run": runs,
			"last_simulation": last,
			"dsp_bridge":      dspRep,
		})
	}))

	return nil
}
