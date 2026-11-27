package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/planarity"
)

// PlanarityManager exposes Fraysseix-Ossona de Mendez / Brandes Left-Right & DMP Planarity Testing,
// Genus-0 Euler V-E+F=2 Rotation Embeddings, and Kuratowski K_5 / K_{3,3} Subdivision Extraction to RawGo MVC.
type PlanarityManager struct {
	solves    atomic.Uint64
	lastFaces atomic.Int64
}

func (a *App) configurePlanarityIntegration() error {
	m := &PlanarityManager{}
	a.Planarity = m

	a.Router.Post("/api/planarity/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req planarity.Request
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if req.NumVertices == 0 {
			req = planarity.BuildPlanarIcosahedronBenchmark()
		}
		res, err := planarity.Solve(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		m.solves.Add(1)
		m.lastFaces.Store(int64(res.NumFaces))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	}))

	a.Router.Get("/_rawgo/planarity/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		ico, err1 := planarity.Solve(planarity.BuildPlanarIcosahedronBenchmark())
		pet, err2 := planarity.Solve(planarity.BuildPetersenNonPlanarK33Benchmark())
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":                       "github.com/ericsonweah/rawgo/primitives/planarity",
			"solves_served":                   m.solves.Load(),
			"last_faces":                      m.lastFaces.Load(),
			"euler_genus_zero_verified":       err1 == nil && ico.EulerFormulaVerified && ico.GenusZeroVerified,
			"kuratowski_certificate_verified": err2 == nil && pet.KuratowskiCertificateVerified,
		})
	}))
	return nil
}
