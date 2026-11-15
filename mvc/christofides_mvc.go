package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/christofides"
	"github.com/ericsonweah/rawgo/primitives/geo"
)

// ChristofidesManager coordinates Nicos Christofides 3/2-approximation Metric TSP solving and Held-Karp lower bounds in MVC.
type ChristofidesManager struct {
	mu          sync.RWMutex
	solves      int
	lastResult  christofides.TSPResult
	lastGeoTour geo.GeoChristofidesTourReport
}

type initialChristofidesSeed struct {
	res    christofides.TSPResult
	geoRep geo.GeoChristofidesTourReport
	hasGeo bool
}

var cachedInitialChristofidesSeed = sync.OnceValues(func() (initialChristofidesSeed, error) {
	res, err := christofides.SolveMetricTSP(christofides.TSPRequest{
		Points: []christofides.Point2D{
			{X: 0, Y: 0},
			{X: 2, Y: 0},
			{X: 4, Y: 0},
			{X: 4, Y: 2},
			{X: 4, Y: 4},
			{X: 2, Y: 4},
			{X: 0, Y: 4},
			{X: 0, Y: 2},
		},
		HeldKarpSteps: 60,
	})
	if err != nil {
		return initialChristofidesSeed{}, err
	}
	out := initialChristofidesSeed{res: res}
	if gRep, gErr := geo.OptimizeWaypointTourChristofides([]geo.GeoWaypoint2D{
		{ID: "wp-0", X: 0, Y: 0},
		{ID: "wp-1", X: 2, Y: 0},
		{ID: "wp-2", X: 4, Y: 0},
		{ID: "wp-3", X: 4, Y: 2},
		{ID: "wp-4", X: 4, Y: 4},
		{ID: "wp-5", X: 2, Y: 4},
		{ID: "wp-6", X: 0, Y: 4},
		{ID: "wp-7", X: 0, Y: 2},
	}); gErr == nil {
		out.geoRep = gRep
		out.hasGeo = true
	}
	return out, nil
})

func (a *App) configureChristofidesIntegration() error {
	mgr := &ChristofidesManager{}
	seed, err := cachedInitialChristofidesSeed()
	if err != nil {
		return err
	}
	mgr.lastResult = seed.res
	mgr.solves = 1
	if seed.hasGeo {
		mgr.lastGeoTour = seed.geoRep
	}
	a.Christofides = mgr

	a.Router.Post("/api/christofides/solve", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req christofides.TSPRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := christofides.SolveMetricTSP(req)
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

	a.Router.Get("/_rawgo/christofides/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		defer mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":   "christofides",
			"solves":      mgr.solves,
			"last_result": mgr.lastResult,
			"geo_summary": mgr.lastGeoTour,
		})
	}))

	return nil
}
