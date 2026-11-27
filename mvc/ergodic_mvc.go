package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/ergodic"
)

// ErgodicManager exposes Discrete-Time Markov Chain stationary distribution, Kemeny's constant,
// Mean First-Passage Time (MFPT), and Propp-Wilson Coupling-from-the-Past (CFTP) endpoints in MVC.
type ErgodicManager struct {
	app        *App
	mu         sync.RWMutex
	analyses   int
	lastKemeny float64
}

func (a *App) configureErgodicIntegration() error {
	a.Ergodic = NewErgodicManager(a)
	a.Ergodic.MountErgodic()
	return nil
}

// NewErgodicManager creates a new ErgodicManager attached to the MVC application.
func NewErgodicManager(app *App) *ErgodicManager {
	return &ErgodicManager{app: app}
}

// MountErgodic registers the MVC routes for Markov chain ergodicity and Propp-Wilson CFTP sampling.
func (m *ErgodicManager) MountErgodic() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/ergodic/analyze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TransitionMatrix [][]float64 `json:"transition_matrix"`
			TVEpsilon        float64     `json:"tv_epsilon"`
			CFTPSamples      int         `json:"cftp_samples,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		rep, err := ergodic.AnalyzeMarkovChainErgodicity(req.TransitionMatrix, req.TVEpsilon)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var cftp *ergodic.CFTPSampleResult
		if req.CFTPSamples > 0 {
			res, err := ergodic.SampleCouplingFromThePast(req.TransitionMatrix, req.CFTPSamples, 42)
			if err == nil {
				cftp = &res
			}
		}

		m.mu.Lock()
		m.analyses++
		m.lastKemeny = rep.KemenyConstant
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ergodic_report": rep,
			"cftp_sample":    cftp,
		})
	}))

	m.app.Router.Get("/_rawgo/ergodic/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":   "ergodic",
			"status":      "ready",
			"analyses":    m.analyses,
			"last_kemeny": m.lastKemeny,
		})
	}))
}
