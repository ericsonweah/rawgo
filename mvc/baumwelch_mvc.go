package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/baumwelch"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
)

// BaumWelchManager exposes Baum-Welch Forward-Backward EM HMM training and Viterbi decoding in MVC.
type BaumWelchManager struct {
	mu          sync.RWMutex
	trainsRun   int
	lastOutcome baumwelch.HMMResult
}

var cachedInitialBaumWelchOutcome = sync.OnceValues(func() (baumwelch.HMMResult, error) {
	return baumwelch.TrainAndDecodeHMM(baumwelch.HMMRequest{
		NumStates:  2,
		NumSymbols: 2,
		Observations: []int{
			0, 0, 0, 0, 0, 1, 1, 1, 1, 1,
			0, 0, 0, 0, 0, 1, 1, 1, 1, 1,
		},
		MaxIterations: 30,
	})
})

func (a *App) configureBaumWelchIntegration() error {
	mgr := &BaumWelchManager{}
	res, err := cachedInitialBaumWelchOutcome()
	if err != nil {
		return err
	}
	mgr.trainsRun = 1
	mgr.lastOutcome = res
	a.BaumWelch = mgr

	a.Router.Post("/api/baumwelch/train", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req baumwelch.HMMRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := baumwelch.TrainAndDecodeHMM(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		mgr.mu.Lock()
		mgr.trainsRun++
		mgr.lastOutcome = out
		mgr.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))

	a.Router.Get("/_rawgo/baumwelch/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		runs := mgr.trainsRun
		last := mgr.lastOutcome
		mgr.mu.RUnlock()

		telRep, _ := telemetry.LearnTelemetryRegimeHMMBaumWelch(2, 2, []int{
			0, 0, 0, 0, 0, 1, 1, 1, 1, 1,
			0, 0, 0, 0, 0, 1, 1, 1, 1, 1,
		}, 25)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":        "baumwelch",
			"trains_run":       runs,
			"last_train":       last,
			"telemetry_bridge": telRep,
		})
	}))

	return nil
}
