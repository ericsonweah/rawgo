package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/provenance"
)

// ProvenanceManager exposes Datalog stratified negation, How/Why-provenance semiring evaluation,
// and counterfactual lineage deletion endpoints in MVC.
type ProvenanceManager struct {
	app               *App
	mu                sync.RWMutex
	evaluationsRun    int
	counterfactualRun int
	lastDerivedCount  int
}

func (a *App) configureProvenanceIntegration() error {
	a.Provenance = NewProvenanceManager(a)
	a.Provenance.MountProvenance()
	return nil
}

// NewProvenanceManager creates a new ProvenanceManager attached to the MVC application.
func NewProvenanceManager(app *App) *ProvenanceManager {
	return &ProvenanceManager{app: app}
}

// MountProvenance registers the MVC routes for Datalog provenance evaluation and counterfactual analysis.
func (m *ProvenanceManager) MountProvenance() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/provenance/evaluate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			BaseFacts     []provenance.BaseFact `json:"base_facts"`
			Rules         []provenance.Rule     `json:"rules"`
			DeletedTokens []string              `json:"deleted_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		evalRes, err := provenance.EvaluateStratifiedWithProvenance(req.BaseFacts, req.Rules)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var cfRes *provenance.CounterfactualReport
		if len(req.DeletedTokens) > 0 {
			cfRes = provenance.EvaluateCounterfactualDeletion(evalRes, req.DeletedTokens)
		}
		m.mu.Lock()
		m.evaluationsRun++
		if cfRes != nil {
			m.counterfactualRun++
		}
		m.lastDerivedCount = len(evalRes.Facts)
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"evaluation":     evalRes,
			"counterfactual": cfRes,
		})
	}))

	m.app.Router.Get("/_rawgo/provenance/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":          "provenance",
			"status":             "ready",
			"evaluations_run":    m.evaluationsRun,
			"counterfactual_run": m.counterfactualRun,
			"last_derived_count": m.lastDerivedCount,
		})
	}))
}
