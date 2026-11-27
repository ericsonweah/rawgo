package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/kolmogorov"
)

// KolmogorovManager exposes Lempel-Ziv (LZ76/LZ78) complexity, Cilibrasi-Vitányi Normalized
// Compression Distance (NCD), and Rissanen Minimum Description Length (MDL) endpoints in MVC.
type KolmogorovManager struct {
	app        *App
	mu         sync.RWMutex
	analyses   int
	lastNCD    float64
}

func (a *App) configureKolmogorovIntegration() error {
	a.Kolmogorov = NewKolmogorovManager(a)
	a.Kolmogorov.MountKolmogorov()
	return nil
}

// NewKolmogorovManager creates a new KolmogorovManager attached to the MVC application.
func NewKolmogorovManager(app *App) *KolmogorovManager {
	return &KolmogorovManager{app: app}
}

// MountKolmogorov registers the MVC routes for Lempel-Ziv complexity, NCD, and Rissanen MDL.
func (m *KolmogorovManager) MountKolmogorov() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/kolmogorov/analyze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TextX     string    `json:"text_x"`
			TextY     string    `json:"text_y"`
			SampleX   []float64 `json:"sample_x,omitempty"`
			SampleY   []float64 `json:"sample_y,omitempty"`
			MaxDegree int       `json:"max_degree,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		lz, err := kolmogorov.ComputeLZ76Complexity([]byte(req.TextX))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ncd, err := kolmogorov.ComputeNormalizedCompressionDistance([]byte(req.TextX), []byte(req.TextY))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var mdl *kolmogorov.MDLSelectionReport
		if len(req.SampleX) >= 3 && len(req.SampleY) == len(req.SampleX) {
			res, err := kolmogorov.SelectPolynomialOrderMDL(req.SampleX, req.SampleY, req.MaxDegree)
			if err == nil {
				mdl = &res
			}
		}

		m.mu.Lock()
		m.analyses++
		m.lastNCD = ncd.NCD
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"lz_complexity": lz,
			"ncd_report":    ncd,
			"mdl_report":    mdl,
		})
	}))

	m.app.Router.Get("/_rawgo/kolmogorov/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem": "kolmogorov",
			"status":    "ready",
			"analyses":  m.analyses,
			"last_ncd":  m.lastNCD,
		})
	}))
}
