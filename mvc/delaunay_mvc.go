package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/delaunay"
)

// DelaunayManager exposes 2D Bowyer-Watson Delaunay triangulation, dual Voronoi diagram extraction,
// Monotone Chain convex hull, and point-in-polygon endpoints in MVC.
type DelaunayManager struct {
	app               *App
	mu                sync.RWMutex
	triangulationsRun int
	pipQueriesRun     int
	lastTriangles     int
}

func (a *App) configureDelaunayIntegration() error {
	a.Delaunay = NewDelaunayManager(a)
	a.Delaunay.MountDelaunay()
	return nil
}

// NewDelaunayManager creates a new DelaunayManager attached to the MVC application.
func NewDelaunayManager(app *App) *DelaunayManager {
	return &DelaunayManager{app: app}
}

// MountDelaunay registers the MVC routes for Delaunay triangulation, Voronoi diagram, and point-in-polygon queries.
func (m *DelaunayManager) MountDelaunay() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/delaunay/triangulate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Points []delaunay.Point2D  `json:"points"`
			Query  *delaunay.Point2D   `json:"query,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := delaunay.TriangulateBowyerWatson(req.Points)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		inHull := false
		if req.Query != nil {
			inHull = delaunay.PointInPolygon(*req.Query, res.ConvexHull.Vertices)
		}
		m.mu.Lock()
		m.triangulationsRun++
		if req.Query != nil {
			m.pipQueriesRun++
		}
		m.lastTriangles = len(res.Triangles)
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"triangulation": res,
			"query_in_hull": inHull,
		})
	}))

	m.app.Router.Get("/_rawgo/delaunay/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":          "delaunay",
			"status":             "ready",
			"triangulations_run": m.triangulationsRun,
			"pip_queries_run":    m.pipQueriesRun,
			"last_triangles":     m.lastTriangles,
		})
	}))
}
