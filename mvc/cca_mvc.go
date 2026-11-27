package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/analytics"
	"github.com/ericsonweah/rawgo/primitives/cca"
)

// CCAManager coordinates Hotelling Canonical Correlation Analysis (CCA) and Wilks' Lambda diagnostics in MVC.
type CCAManager struct {
	mu            sync.RWMutex
	analyses      int
	lastResult    cca.CCAResult
	lastAnalytics analytics.AnalyticsMultiViewCCAReport
}

func (a *App) configureCCAIntegration() error {
	mgr := &CCAManager{}
	n := 60
	X := make([][]float64, n)
	Y := make([][]float64, n)
	X2 := make([][2]float64, n)
	Y2 := make([][2]float64, n)
	for i := 0; i < n; i++ {
		tm := float64(i) / float64(n)
		z1 := math.Sin(2.0 * math.Pi * 3.0 * tm)
		z2 := math.Cos(2.0 * math.Pi * 7.0 * tm)
		n1 := 0.15 * math.Sin(2.0*math.Pi*13.0*tm)
		n2 := 0.45 * math.Cos(2.0*math.Pi*17.0*tm)
		X[i] = []float64{1.2*z1 + 0.3*z2, -0.4*z1 + 1.1*z2}
		Y[i] = []float64{0.9*z1 - 0.2*z2 + n1, 0.5*z1 + 0.8*z2 + n2}
		X2[i] = [2]float64{X[i][0], X[i][1]}
		Y2[i] = [2]float64{Y[i][0], Y[i][1]}
	}
	res, err := cca.ComputeCCA(cca.CCARequest{X: X, Y: Y})
	if err != nil {
		return err
	}
	mgr.lastResult = res
	mgr.analyses = 1
	if aRep, err := analytics.AnalyzeMultiViewCanonicalCorrelation(X2, Y2); err == nil {
		mgr.lastAnalytics = aRep
	}
	a.CCA = mgr

	a.Router.Post("/api/cca/analyze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req cca.CCARequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := cca.ComputeCCA(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		mgr.mu.Lock()
		mgr.analyses++
		mgr.lastResult = out
		mgr.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))

	a.Router.Get("/_rawgo/cca/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		defer mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":         "cca",
			"analyses":          mgr.analyses,
			"last_result":       mgr.lastResult,
			"analytics_summary": mgr.lastAnalytics,
		})
	}))

	return nil
}
