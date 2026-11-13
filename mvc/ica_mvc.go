package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/dsp"
	"github.com/ericsonweah/rawgo/primitives/ica"
)

// ICAManager exposes FastICA blind source separation in MVC.
type ICAManager struct {
	mu          sync.RWMutex
	runsCount   int
	lastOutcome ica.ICAResult
}

func (a *App) configureICAIntegration() error {
	mgr := &ICAManager{}
	T := 200
	s0 := make([]float64, T)
	s1 := make([]float64, T)
	A := [][]float64{{0.8, 0.5}, {-0.4, 0.9}}
	mix0 := make([]float64, T)
	mix1 := make([]float64, T)
	for i := 0; i < T; i++ {
		tm := float64(i) / float64(T)
		s0[i] = math.Sin(2.0 * math.Pi * 5.0 * tm)
		ph := 11.0 * tm
		s1[i] = 2.0 * (ph - math.Floor(ph+0.5))
		mix0[i] = A[0][0]*s0[i] + A[0][1]*s1[i]
		mix1[i] = A[1][0]*s0[i] + A[1][1]*s1[i]
	}
	res, err := ica.RunFastICA(ica.ICARequest{
		MixedSignals: [][]float64{mix0, mix1},
		TrueSources:  [][]float64{s0, s1},
		MixingMatrix: A,
		Contrast:     "cube",
	})
	if err != nil {
		return err
	}
	mgr.runsCount = 1
	mgr.lastOutcome = res
	a.ICA = mgr

	a.Router.Post("/api/ica/separate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ica.ICARequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := ica.RunFastICA(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		mgr.mu.Lock()
		mgr.runsCount++
		mgr.lastOutcome = out
		mgr.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))

	a.Router.Get("/_rawgo/ica/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		runs := mgr.runsCount
		last := mgr.lastOutcome
		mgr.mu.RUnlock()

		dspRep, _ := dsp.SeparateDualChannelFastICA(mix0, mix1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":  "ica",
			"runs_count": runs,
			"last_run":   last,
			"dsp_bridge": dspRep,
		})
	}))

	return nil
}
