package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/roaring"
)

// RoaringManager integrates the standalone Roaring Bitmap & Multi-Attribute Facet Index
// Engine (`primitives/roaring`) with `app.Search` (`primitives/search`).
type RoaringManager struct {
	app    *App
	mu     sync.RWMutex
	index  *roaring.FacetIndex
	terms  map[string]*roaring.Bitmap
	facets map[string]map[string]*roaring.Bitmap
}

func (a *App) configureRoaringIntegration() error {
	mgr := &RoaringManager{
		app:    a,
		index:  roaring.NewFacetIndex(),
		terms:  make(map[string]*roaring.Bitmap),
		facets: make(map[string]map[string]*roaring.Bitmap),
	}
	a.Roaring = mgr
	mgr.registerRoutes()
	return nil
}

// Index returns the underlying Roaring FacetIndex.
func (m *RoaringManager) Index() *roaring.FacetIndex {
	return m.index
}

// IndexDoc indexes a document ID, full-text tokens, and categorical facets into the Roaring bitmap index.
func (m *RoaringManager) IndexDoc(docID uint32, terms []string, facets map[string]string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.index.IndexDocument(docID, facets)
	for _, t := range terms {
		bm := m.terms[t]
		if bm == nil {
			bm = roaring.New()
			m.terms[t] = bm
		}
		bm.Add(docID)
	}
	for k, v := range facets {
		fm := m.facets[k]
		if fm == nil {
			fm = make(map[string]*roaring.Bitmap)
			m.facets[k] = fm
		}
		bm := fm[v]
		if bm == nil {
			bm = roaring.New()
			fm[v] = bm
		}
		bm.Add(docID)
	}
}

// Query executes a multi-attribute Roaring bitmap intersection/exclusion query.
func (m *RoaringManager) Query(mustTerms []string, mustFacets map[string][]string, notTerms []string) ([]uint32, map[string]map[string]uint64) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var current *roaring.Bitmap
	for i, t := range mustTerms {
		bm := m.terms[t]
		if bm == nil {
			return nil, nil
		}
		if i == 0 {
			current = roaring.Or(bm, roaring.New())
		} else {
			current = roaring.And(current, bm)
		}
	}

	for field, vals := range mustFacets {
		fm := m.facets[field]
		if fm == nil {
			return nil, nil
		}
		var union *roaring.Bitmap
		for _, v := range vals {
			if bm := fm[v]; bm != nil {
				if union == nil {
					union = roaring.Or(bm, roaring.New())
				} else {
					union = roaring.Or(union, bm)
				}
			}
		}
		if union == nil {
			return nil, nil
		}
		if current == nil {
			current = union
		} else {
			current = roaring.And(current, union)
		}
	}

	if current == nil {
		return nil, nil
	}

	for _, nt := range notTerms {
		if bm := m.terms[nt]; bm != nil {
			current = roaring.AndNot(current, bm)
		}
	}

	counts := make(map[string]map[string]uint64, len(m.facets))
	for field, fm := range m.facets {
		counts[field] = make(map[string]uint64)
		for val, bm := range fm {
			c := roaring.And(current, bm).Cardinality()
			if c > 0 {
				counts[field][val] = uint64(c)
			}
		}
	}
	return current.ToSlice(), counts
}

func (m *RoaringManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/roaring/index", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			DocID  uint32            `json:"doc_id"`
			Terms  []string          `json:"terms"`
			Facets map[string]string `json:"facets"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		m.IndexDoc(req.DocID, req.Terms, req.Facets)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"indexed": req.DocID})
	})

	m.app.Router.Post("/api/roaring/query", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			MustTerms  []string            `json:"must_terms"`
			MustFacets map[string][]string `json:"must_facets"`
			NotTerms   []string            `json:"not_terms"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		docs, facets := m.Query(req.MustTerms, req.MustFacets, req.NotTerms)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"doc_ids": docs,
			"count":   len(docs),
			"facets":  facets,
		})
	})

	m.app.Router.Get("/_rawgo/roaring/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine": "rawgo-roaring-simd-bitmap",
			"ready":  true,
		})
	})
}
