package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/bem"
	"github.com/ericsonweah/rawgo/primitives/spatial"
)

// BEMManager coordinates 2D Boundary Element Method (BEM) Green's function integral equation solving in MVC.
type BEMManager struct {
	mu          sync.RWMutex
	solves      int
	lastResult  bem.BEMResult
	lastSpatial spatial.SpatialBEMLaplaceReport
}

type initialBEMSeed struct {
	res     bem.BEMResult
	spatial spatial.SpatialBEMLaplaceReport
	hasSpat bool
}

var cachedInitialBEMSeed = sync.OnceValues(func() (initialBEMSeed, error) {
	res, err := bem.SolveLaplaceBEM2D(bem.BEMRequest{
		CirclePanels:       36,
		Radius:             1.0,
		VerifyManufactured: true,
	})
	if err != nil {
		return initialBEMSeed{}, err
	}
	out := initialBEMSeed{res: res}
	if sRep, sErr := spatial.SolveSpatialLaplaceBEM2D(36, 1.0); sErr == nil {
		out.spatial = sRep
		out.hasSpat = true
	}
	return out, nil
})

func (a *App) configureBEMIntegration() error {
	mgr := &BEMManager{}
	seed, err := cachedInitialBEMSeed()
	if err != nil {
		return err
	}
	mgr.lastResult = seed.res
	mgr.solves = 1
	if seed.hasSpat {
		mgr.lastSpatial = seed.spatial
	}
	a.BEM = mgr

	a.Router.Post("/api/bem/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req bem.BEMRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := bem.SolveLaplaceBEM2D(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		mgr.mu.Lock()
		mgr.solves++
		mgr.lastResult = out
		mgr.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))

	a.Router.Get("/_rawgo/bem/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		defer mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":       "bem",
			"solves":          mgr.solves,
			"last_result":     mgr.lastResult,
			"spatial_summary": mgr.lastSpatial,
		})
	}))

	return nil
}
