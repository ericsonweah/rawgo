package mvc

import (
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/fmindex"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/search"
)

// FMIndexManager integrates the standalone Burrows-Wheeler Transform (BWT),
// Ferragina-Manzini (FM-Index) Substring Index & Myers Bit-Parallel Edit-Distance
// Engine (`primitives/fmindex`) with `primitives/search`.
type FMIndexManager struct {
	app *App
}

func (a *App) configureFMIndexIntegration() error {
	mgr := &FMIndexManager{app: a}
	a.FMIndex = mgr
	mgr.registerRoutes()
	return nil
}

// MyersDistance computes the bit-parallel Levenshtein distance via `primitives/search`.
func (m *FMIndexManager) MyersDistance(pattern, text string) int {
	return search.MyersBitParallelDistance(pattern, text)
}

func (m *FMIndexManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/fmindex/search", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Corpus      string `json:"corpus"`
			Pattern     string `json:"pattern"`
			MaxEditDist int    `json:"max_edit_dist"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		fm := fmindex.BuildFMIndex([]byte(req.Corpus))
		exactOffsets := fm.Locate([]byte(req.Pattern))
		fuzzy := fmindex.FuzzySearchMyers([]byte(req.Corpus), []byte(req.Pattern), req.MaxEditDist)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"exact_count":   len(exactOffsets),
			"exact_offsets": exactOffsets,
			"fuzzy_matches": fuzzy,
		})
	})

	m.app.Router.Get("/_rawgo/fmindex/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine": "rawgo-bwt-fmindex-myers-bitparallel",
			"ready":  true,
		})
	})
}
