package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/gentzen"
)

// GentzenManager exposes Gerhard Gentzen Classical (LK) & Intuitionistic (LJ) Sequent Calculus,
// Cut-Elimination (Hauptsatz), Kripke Countermodels, and Maehara-Craig Interpolation to RawGo MVC.
type GentzenManager struct {
	proofsServed    atomic.Uint64
	lastCutFreeNode atomic.Int64
}

func (a *App) configureGentzenIntegration() error {
	m := &GentzenManager{}
	a.Gentzen = m

	a.Router.Post("/api/gentzen/prove", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Calculus gentzen.Calculus `json:"calculus"`
			Sequent  *gentzen.Sequent `json:"sequent"`
		}
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.Sequent == nil {
			haupt, err := gentzen.BuildCutEliminationHauptsatzBenchmark()
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			m.proofsServed.Add(1)
			m.lastCutFreeNode.Store(int64(haupt.CutFreeNodeCount))
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(haupt)
			return
		}
		calc := req.Calculus
		if calc == "" {
			calc = gentzen.CalculusLK
		}
		res, err := gentzen.ProveSequent(*req.Sequent, calc)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.proofsServed.Add(1)
		if res.Proof != nil {
			m.lastCutFreeNode.Store(int64(res.Proof.NodeCount()))
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/gentzen/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		haupt, errH := gentzen.BuildCutEliminationHauptsatzBenchmark()
		peirce, errP := gentzen.BuildPeirceClassicalVsIntuitionisticBenchmark()
		interp, errI := gentzen.BuildMaeharaCraigInterpolationBenchmark()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                             "github.com/ericsonweah/rawgo/primitives/gentzen",
			"proofs_served":                         m.proofsServed.Load(),
			"last_cut_free_nodes":                   m.lastCutFreeNode.Load(),
			"cut_free_hauptsatz_verified":           errH == nil && haupt.CutFreeHauptsatzVerified,
			"subformula_property_verified":          errH == nil && haupt.SubformulaPropertyVerified,
			"peirce_lk_lj_kripke_separation":        errP == nil && peirce.LKProvable && !peirce.LJProvable && peirce.KripkeCountermodelVerified,
			"craig_interpolant_vocabulary_verified": errI == nil && interp.CraigInterpolantVocabularyVerified,
		})
	}))
	return nil
}
