package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/infogeo"
)

// InfoGeoManager exposes Information Geometry (Fisher-Rao geodesics, Amari alpha-divergences, and Natural Gradient) in MVC.
type InfoGeoManager struct {
	app               *App
	mu                sync.RWMutex
	lastGaussianFR    float64
	lastSimplexFR     float64
	lastAlphaDiv      float64
	lastGeodesicMid   []float64
	evaluationsRun    int
}

func (a *App) configureInfoGeoIntegration() error {
	a.InfoGeo = newInfoGeoManager(a)
	return nil
}

func newInfoGeoManager(app *App) *InfoGeoManager {
	g0 := infogeo.GaussianManifoldPoint{Mu: 0.0, Sigma: 1.0}
	g1 := infogeo.GaussianManifoldPoint{Mu: 3.0, Sigma: 2.0}
	gFR, _ := infogeo.FisherRaoDistanceGaussian(g0, g1)
	p := []float64{0.7, 0.2, 0.1}
	q := []float64{0.1, 0.3, 0.6}
	sFR, _ := infogeo.FisherRaoDistanceSimplex(p, q)
	aDiv, _ := infogeo.AlphaDivergence(p, q, 0.5)
	mid, _ := infogeo.GeodesicInterpolateSimplex(p, q, 0.5)
	m := &InfoGeoManager{
		app:             app,
		lastGaussianFR:  gFR,
		lastSimplexFR:   sFR,
		lastAlphaDiv:    aDiv,
		lastGeodesicMid: mid,
		evaluationsRun:  1,
	}
	m.registerRoutes()
	return m
}

func (m *InfoGeoManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/infogeo/analyze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			P     []float64 `json:"p"`
			Q     []float64 `json:"q"`
			Alpha float64   `json:"alpha"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(req.P) == 0 {
			req.P = []float64{0.7, 0.2, 0.1}
		}
		if len(req.Q) == 0 {
			req.Q = []float64{0.1, 0.3, 0.6}
		}
		sFR, err := infogeo.FisherRaoDistanceSimplex(req.P, req.Q)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		aDiv, err := infogeo.AlphaDivergence(req.P, req.Q, req.Alpha)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mid, err := infogeo.GeodesicInterpolateSimplex(req.P, req.Q, 0.5)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gFR, _ := infogeo.FisherRaoDistanceGaussian(
			infogeo.GaussianManifoldPoint{Mu: 0.0, Sigma: 1.0},
			infogeo.GaussianManifoldPoint{Mu: 3.0, Sigma: 2.0},
		)

		m.mu.Lock()
		m.lastGaussianFR = gFR
		m.lastSimplexFR = sFR
		m.lastAlphaDiv = aDiv
		m.lastGeodesicMid = mid
		m.evaluationsRun++
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":              "ok",
			"gaussian_fisher_rao": gFR,
			"simplex_fisher_rao":  sFR,
			"alpha_divergence":    aDiv,
			"geodesic_midpoint":   mid,
		})
	}))

	m.app.Router.Get("/_rawgo/infogeo/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":            "infogeo.FisherRaoGeodesic+AmariNaturalGradient",
			"evaluations_run":   m.evaluationsRun,
			"last_gaussian_fr":  m.lastGaussianFR,
			"last_simplex_fr":   m.lastSimplexFR,
			"last_alpha_div":    m.lastAlphaDiv,
			"last_geodesic_mid": m.lastGeodesicMid,
		})
	}))
}
