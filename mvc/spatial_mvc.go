package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/geo"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/spatial"
)

// SpatialManager integrates the standalone Hilbert R-Tree Spatial Index &
// Computational Geometry Engine (`primitives/spatial`) with `primitives/geo`.
type SpatialManager struct {
	mu    sync.RWMutex
	app   *App
	rtree *spatial.RTree
}

func (a *App) configureSpatialIntegration() error {
	mgr := &SpatialManager{
		app:   a,
		rtree: spatial.NewRTree(8),
	}
	a.Spatial = mgr
	mgr.registerRoutes()
	return nil
}

// RTree returns the managed 2D R-Tree index.
func (m *SpatialManager) RTree() *spatial.RTree { return m.rtree }

// SortByHilbertCurve orders geographic locations along the 2D Hilbert curve via `primitives/geo`.
func (m *SpatialManager) SortByHilbertCurve(locs []geo.HilbertIndexedLocation) []geo.HilbertIndexedLocation {
	return geo.SortLocationsByHilbertCurve(locs)
}

func (m *SpatialManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/spatial/clip-triangulate", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Polygon  []spatial.Point `json:"polygon"`
			ClipRect spatial.Rect    `json:"clip_rect"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		clipped := spatial.ClipPolygonSutherlandHodgman(req.Polygon, req.ClipRect)
		tris := spatial.TriangulateEarClipping(clipped)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"clipped_polygon": clipped,
			"clipped_area":    spatial.PolygonArea(clipped),
			"triangles":       tris,
			"triangle_count":  len(tris),
		})
	})

	m.app.Router.Get("/_rawgo/spatial/status", func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		sz := m.rtree.Size()
		m.mu.RUnlock()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine":        "rawgo-hilbert-rtree-computational-geometry",
			"indexed_items": sz,
		})
	})
}
