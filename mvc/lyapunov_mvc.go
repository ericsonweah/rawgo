package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/lyapunov"
)

// LyapunovManager exposes continuous/discrete Lyapunov stability and H2 Gramian analysis in MVC.
type LyapunovManager struct {
	mu          sync.RWMutex
	solvesRun   int
	lastOutcome lyapunov.LyapunovResult
}

func (a *App) configureLyapunovIntegration() error {
	mgr := &LyapunovManager{}
	res, err := lyapunov.SolveLyapunovAndGramians(lyapunov.LyapunovRequest{
		Mode: "continuous",
		A: [][]float64{
			{0, 1},
			{-2, -3},
		},
		B: [][]float64{
			{0},
			{1},
		},
		C: [][]float64{
			{1, 0},
		},
	})
	if err != nil {
		return err
	}
	mgr.solvesRun = 1
	mgr.lastOutcome = res
	a.Lyapunov = mgr

	a.Router.Post("/api/lyapunov/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req lyapunov.LyapunovRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := lyapunov.SolveLyapunovAndGramians(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		mgr.mu.Lock()
		mgr.solvesRun++
		mgr.lastOutcome = out
		mgr.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))

	a.Router.Get("/_rawgo/lyapunov/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		runs := mgr.solvesRun
		last := mgr.lastOutcome
		mgr.mu.RUnlock()

		ctrlRep, _ := control.CertifyContinuousLyapunovStability([][]float64{
			{0, 1},
			{-2, -3},
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":      "lyapunov",
			"solves_run":     runs,
			"last_solve":     last,
			"control_bridge": ctrlRep,
		})
	}))

	return nil
}
