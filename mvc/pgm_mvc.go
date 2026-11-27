package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/pgm"
)

// PGMManager integrates primitives/pgm (Bayesian Network Variable Elimination & HMM Viterbi/Forward-Backward) and primitives/ai into MVC.
type PGMManager struct {
	mu              sync.RWMutex
	InferencesTotal int
}

func (app *App) configurePGMIntegration() error {
	mgr := &PGMManager{}
	app.PGM = mgr

	app.Router.Post("/api/pgm/infer", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			EvidenceWetGrass string `json:"evidence_wet_grass"`
			Observations     []int  `json:"observations"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.EvidenceWetGrass == "" {
			req.EvidenceWetGrass = "T"
		}
		if len(req.Observations) == 0 {
			req.Observations = []int{0, 0, 2, 2}
		}

		bn := pgm.NewBayesianNetwork()
		bn.AddVariable("Rain", []string{"F", "T"})
		bn.AddVariable("Sprinkler", []string{"F", "T"})
		bn.AddVariable("WetGrass", []string{"F", "T"})
		_ = bn.AddFactor([]string{"Rain"}, []float64{0.8, 0.2})
		_ = bn.AddFactor([]string{"Rain", "Sprinkler"}, []float64{0.6, 0.4, 0.99, 0.01})
		_ = bn.AddFactor([]string{"Sprinkler", "Rain", "WetGrass"}, []float64{1.0, 0.0, 0.2, 0.8, 0.1, 0.9, 0.01, 0.99})

		posterior, err := bn.QueryVariableElimination("Rain", map[string]string{"WetGrass": req.EvidenceWetGrass})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		pi := []float64{0.6, 0.4}
		transA := [][]float64{{0.7, 0.3}, {0.4, 0.6}}
		emitB := [][]float64{{0.6, 0.3, 0.1}, {0.1, 0.4, 0.5}}
		hmm := &pgm.HMM{NumStates: 2, NumObs: 3, Pi: pi, A: transA, B: emitB}
		viterbiPath, logProb, err := hmm.ViterbiDecode(req.Observations)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		aiDecoded := ai.DecodeSequenceHMM(pi, transA, emitB, req.Observations)

		mgr.mu.Lock()
		mgr.InferencesTotal++
		mgr.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"rain_posterior": posterior,
			"viterbi_path":   viterbiPath,
			"viterbi_log_p":  logProb,
			"ai_hmm_report":  aiDecoded,
		})
	}))

	app.Router.Get("/_rawgo/pgm/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		total := mgr.InferencesTotal
		mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":           "rawgo-pgm",
			"inferences_total": total,
		})
	}))

	return nil
}
