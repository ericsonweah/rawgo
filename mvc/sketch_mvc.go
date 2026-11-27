package mvc

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/sketch"
)

// SketchManager integrates the standalone Probabilistic Data Structures & Sketching
// Engine (`primitives/sketch`) with `app.Analytics` (`primitives/analytics`).
type SketchManager struct {
	app     *App
	mu      sync.RWMutex
	hlls    map[string]*sketch.HyperLogLog
	cms     *sketch.CountMinSketch
	cuckoo  *sketch.CuckooFilter
	digests map[string]*sketch.TDigest
}

func (a *App) configureSketchIntegration() error {
	mgr := &SketchManager{
		app:     a,
		hlls:    make(map[string]*sketch.HyperLogLog),
		cms:     sketch.NewCountMinSketch(4, 1024),
		cuckoo:  sketch.NewCuckooFilter(2048),
		digests: make(map[string]*sketch.TDigest),
	}
	a.Sketch = mgr
	mgr.registerRoutes()
	return nil
}

// HLL returns or creates a named HyperLogLog++ sketch.
func (m *SketchManager) HLL(name string) *sketch.HyperLogLog {
	name = strings.TrimSpace(name)
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.hlls[name]
	if !ok {
		h = sketch.NewHyperLogLog(12)
		m.hlls[name] = h
	}
	return h
}

// Digest returns or creates a named streaming TDigest.
func (m *SketchManager) Digest(name string) *sketch.TDigest {
	name = strings.TrimSpace(name)
	m.mu.Lock()
	defer m.mu.Unlock()
	td, ok := m.digests[name]
	if !ok {
		td = sketch.NewTDigest(100)
		m.digests[name] = td
	}
	return td
}

// Cuckoo returns the shared CuckooFilter.
func (m *SketchManager) Cuckoo() *sketch.CuckooFilter {
	return m.cuckoo
}

// CountMin returns the shared CountMinSketch.
func (m *SketchManager) CountMin() *sketch.CountMinSketch {
	return m.cms
}

func (m *SketchManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/sketch/observe", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Metric string    `json:"metric"`
			Keys   []string  `json:"keys"`
			Values []float64 `json:"values"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		hll := m.HLL(req.Metric)
		for _, k := range req.Keys {
			hll.Add(k)
			m.cms.Add(k, 1)
			m.cuckoo.Insert(k)
		}
		td := m.Digest(req.Metric)
		for _, v := range req.Values {
			td.Add(v, 1.0)
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"metric":          req.Metric,
			"approx_distinct": hll.Count(),
			"p50":             td.Quantile(0.50),
			"p99":             td.Quantile(0.99),
		})
	})

	m.app.Router.Get("/_rawgo/sketch/status", func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		hllCount := len(m.hlls)
		m.mu.RUnlock()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine": "rawgo-sketch-hll-cms-cuckoo-tdigest",
			"hlls":   hllCount,
		})
	})
}
