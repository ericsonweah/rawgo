package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/anomaly"
	"github.com/ericsonweah/rawgo/primitives/tda"
)

// TDAManager integrates primitives/tda (Vietoris-Rips Persistent Homology & Betti Curves) and primitives/anomaly into MVC.
type TDAManager struct {
	mu            sync.RWMutex
	AnalysesTotal int
}

func (app *App) configureTDAIntegration() error {
	mgr := &TDAManager{}
	app.TDA = mgr

	app.Router.Post("/api/tda/analyze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Points    [][]float64 `json:"points"`
			Series    []float64   `json:"series"`
			MaxRadius float64     `json:"max_radius"`
			Scale     float64     `json:"scale"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(req.Points) == 0 {
			req.Points = make([][]float64, 12)
			for i := 0; i < 12; i++ {
				theta := 2.0 * math.Pi * float64(i) / 12.0
				req.Points[i] = []float64{math.Cos(theta), math.Sin(theta)}
			}
		}
		if len(req.Series) == 0 {
			req.Series = make([]float64, 18)
			for i := range req.Series {
				req.Series[i] = math.Sin(2.0 * math.Pi * float64(i) / 10.0)
			}
		}
		if req.MaxRadius <= 0 {
			req.MaxRadius = 1.8
		}
		if req.Scale <= 0 {
			req.Scale = 0.75
		}

		summary, err := tda.ComputePersistentHomology(req.Points, 1, req.MaxRadius)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		betti := tda.BettiNumbersAtScale(summary.Intervals, req.Scale, 1)
		takensRep, err := anomaly.DetectTakensTopologicalRegime(req.Series, 2, req.MaxRadius)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		mgr.mu.Lock()
		mgr.AnalysesTotal++
		mgr.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"homology_summary": summary,
			"betti_at_scale":   betti,
			"takens_regime":    takensRep,
		})
	}))

	app.Router.Get("/_rawgo/tda/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		total := mgr.AnalysesTotal
		mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":         "rawgo-tda",
			"analyses_total": total,
		})
	}))

	return nil
}
