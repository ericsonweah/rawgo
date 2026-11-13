package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/fst"
)

// FSTManager exposes Daciuk-Mihov Minimal Acyclic Subsequential FSTs (MA-FST) and
// Mehryar Mohri 3-State Epsilon-Filtered Semiring WFSTs to RawGo MVC.
type FSTManager struct {
	builds     atomic.Uint64
	lastStates atomic.Int64
}

type fstBuildRequest struct {
	Entries   []fst.LexiconEntry `json:"entries,omitempty"`
	FuzzyWord string             `json:"fuzzy_word,omitempty"`
	MaxEdits  int                `json:"max_edits,omitempty"`
}

func (a *App) configureFSTIntegration() error {
	m := &FSTManager{}
	a.FST = m

	a.Router.Post("/api/fst/build", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req fstBuildRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		var (
			mfst *fst.MinimalFST
			err  error
		)
		if len(req.Entries) == 0 {
			mfst, err = fst.BuildLexiconMAFSTBenchmark()
		} else {
			mfst, err = fst.BuildMinimalLexiconFST(req.Entries)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		var hits []fst.FuzzyMatch
		if req.FuzzyWord != "" {
			edits := req.MaxEdits
			if edits <= 0 {
				edits = 1
			}
			hits = mfst.FuzzyLevenshteinSearch(req.FuzzyWord, edits)
		}
		m.builds.Add(1)
		m.lastStates.Store(int64(len(mfst.States)))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"minimal_fst": mfst,
			"fuzzy_hits":  hits,
		})
	}))

	a.Router.Get("/_rawgo/fst/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mfst, err1 := fst.BuildLexiconMAFSTBenchmark()
		comp, _, err2 := fst.BuildSpellCorrectionWFSTBenchmark(fst.LogSemiring)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                     "github.com/ericsonweah/rawgo/primitives/fst",
			"builds_served":                 m.builds.Load(),
			"last_minimal_states":           m.lastStates.Load(),
			"myhill_nerode_minimal_verified": err1 == nil && mfst.MyhillNerodeMinimalVerified,
			"mohri_wfst_composition_ok":     err2 == nil && comp.CompositionExactVerified,
		})
	}))
	return nil
}
