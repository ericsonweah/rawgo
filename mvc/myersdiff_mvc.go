package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/myersdiff"
)

// MyersDiffManager exposes Eugene W. Myers O(ND) linear-space SES/LCS diffing, Patience anchoring,
// and unified patch roundtrip verification to RawGo MVC.
type MyersDiffManager struct {
	diffs        atomic.Uint64
	lastEditDist atomic.Int64
}

func (a *App) configureMyersDiffIntegration() error {
	m := &MyersDiffManager{}
	a.MyersDiff = m

	a.Router.Post("/api/myersdiff/diff", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req myersdiff.DiffRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.OldLines) == 0 && len(req.NewLines) == 0 && req.OldText == "" && req.NewText == "" {
			req = myersdiff.BuildSourceRefactoringDiffBenchmark()
		}
		res, err := myersdiff.Diff(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.diffs.Add(1)
		m.lastEditDist.Store(int64(res.EditDistance))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/myersdiff/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := myersdiff.Diff(myersdiff.BuildSourceRefactoringDiffBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":               "github.com/ericsonweah/rawgo/primitives/myersdiff",
			"diffs_served":            m.diffs.Load(),
			"last_edit_distance":      m.lastEditDist.Load(),
			"ses_identity_verified":   err == nil && bench.SESIdentity2LPlusDEqualsNMVerified,
			"unified_patch_verified":  err == nil && bench.UnifiedDiffRoundtripVerified,
		})
	}))
	return nil
}
