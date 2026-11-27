package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/voronoi"
)

// VoronoiManager exposes Bounded Voronoi Polygon Decomposition, Stuart Lloyd Centroidal Voronoi
// Tessellation (CVT), and Robin Sibson C^1 Natural-Neighbor Interpolation to RawGo MVC.
type VoronoiManager struct {
	runs           atomic.Uint64
	lastEnergyBits atomic.Uint64
}

func (a *App) configureVoronoiIntegration() error {
	m := &VoronoiManager{}
	a.Voronoi = m

	a.Router.Post("/api/voronoi/tessellate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req voronoi.TessellateRequest
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if len(req.Sites) == 0 {
			req = voronoi.BuildLloydCVTAndSibsonBenchmark()
		}
		res, err := voronoi.Tessellate(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.runs.Add(1)
		m.lastEnergyBits.Store(math.Float64bits(res.FinalGershoEnergy))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/voronoi/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bench, err := voronoi.Tessellate(voronoi.BuildLloydCVTAndSibsonBenchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                        "github.com/ericsonweah/rawgo/primitives/voronoi",
			"runs_served":                      m.runs.Load(),
			"last_final_gersho_energy":         math.Float64frombits(m.lastEnergyBits.Load()),
			"partition_area_conserved":         err == nil && bench.PartitionAreaConservationVerified,
			"lloyd_monotonic_descent_verified": err == nil && bench.LloydMonotonicEnergyDescentVerified,
		})
	}))
	return nil
}
