package mvc

import (
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/absinterp"
	"github.com/ericsonweah/rawgo/primitives/analyzer"
)

// AbsInterpManager integrates `github.com/ericsonweah/rawgo/primitives/absinterp` and `analyzer.VerifyLoopSliceBoundsSafety` into MVC.
type AbsInterpManager struct {
	app *App
}

func (a *App) configureAbsInterpIntegration() error {
	m := &AbsInterpManager{app: a}
	a.AbsInterp = m
	m.registerRoutes()
	return nil
}

// AnalyzeLoop runs Cousot-Cousot widening/narrowing fixpoint analysis and relational DBM closure.
func (m *AbsInterpManager) AnalyzeLoop(spec absinterp.LoopAnalysisSpec) absinterp.LoopFixpointReport {
	return absinterp.AnalyzeLoopFixpoint(spec)
}

// VerifySliceBounds runs the companion analyzer slice bounds safety verifier.
func (m *AbsInterpManager) VerifySliceBounds(spec analyzer.LoopBoundsCheckSpec) analyzer.LoopBoundsVerificationResult {
	return analyzer.VerifyLoopSliceBoundsSafety(spec)
}

func (m *AbsInterpManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}
	m.app.Router.Get("/_rawgo/absinterp/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive": "github.com/ericsonweah/rawgo/primitives/absinterp",
			"status":    "ready",
		})
	}))
	m.app.Router.Post("/api/absinterp/verify", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			LoopSpec  absinterp.LoopAnalysisSpec   `json:"loop_spec"`
			SliceSpec analyzer.LoopBoundsCheckSpec `json:"slice_spec"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		report := m.AnalyzeLoop(req.LoopSpec)
		sliceRes := m.VerifySliceBounds(req.SliceSpec)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"fixpoint_report": report,
			"slice_bounds":    sliceRes,
		})
	}))
}
