package mvc

import (
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/roaring"
	"github.com/ericsonweah/rawgo/primitives/succinct"
)

// SuccinctManager integrates `github.com/ericsonweah/rawgo/primitives/succinct` and `roaring.CompactToEliasFano` into MVC.
type SuccinctManager struct {
	app *App
}

func (a *App) configureSuccinctIntegration() error {
	m := &SuccinctManager{app: a}
	a.Succinct = m
	m.registerRoutes()
	return nil
}

// EncodeEliasFano builds a quasi-succinct Elias-Fano monotone bitvector.
func (m *SuccinctManager) EncodeEliasFano(sorted []uint64) *succinct.EliasFano {
	return succinct.EncodeEliasFano(sorted)
}

// BuildWaveletTree constructs a succinct WaveletTree over an integer slice.
func (m *SuccinctManager) BuildWaveletTree(seq []int) *succinct.WaveletTree {
	return succinct.BuildWaveletTree(seq)
}

// CompactRoaringBitmap compacts a Roaring Bitmap into an EliasFanoSnapshot.
func (m *SuccinctManager) CompactRoaringBitmap(values []uint32) roaring.EliasFanoSnapshot {
	bm := roaring.Of(values...)
	return bm.CompactToEliasFano()
}

func (m *SuccinctManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}
	m.app.Router.Get("/_rawgo/succinct/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive": "github.com/ericsonweah/rawgo/primitives/succinct",
			"status":    "ready",
		})
	}))
	m.app.Router.Post("/api/succinct/query", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			SortedMonotone []uint64 `json:"sorted_monotone"`
			TargetGEQ      uint64   `json:"target_geq"`
			Sequence       []int    `json:"sequence"`
			RangeL         int      `json:"range_l"`
			RangeR         int      `json:"range_r"`
			QuantileK      int      `json:"quantile_k"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ef := m.EncodeEliasFano(req.SortedMonotone)
		geqVal, geqIdx, geqOK := ef.NextGEQ(req.TargetGEQ)
		wt := m.BuildWaveletTree(req.Sequence)
		qVal := wt.RangeQuantile(req.RangeL, req.RangeR, req.QuantileK)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"bits_per_element": ef.BitsPerElement,
			"next_geq_val":     geqVal,
			"next_geq_idx":     geqIdx,
			"next_geq_found":   geqOK,
			"range_quantile":   qVal,
		})
	}))
}
