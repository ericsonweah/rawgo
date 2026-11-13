package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/bwt"
)

// BWTManager exposes primitives/bwt through the MVC application layer.
type BWTManager struct {
	app           *App
	transforms    atomic.Uint64
	lastRatioBits atomic.Uint64
}

func (a *App) configureBWTIntegration() error {
	mgr := &BWTManager{app: a}
	a.BWT = mgr

	if a.Router != nil {
		a.Router.Post("/api/bwt/transform", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req bwt.TransformRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := bwt.Transform(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.transforms.Add(1)
			mgr.lastRatioBits.Store(math.Float64bits(res.CompressionRatio))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/bwt/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":              "github.com/ericsonweah/rawgo/primitives/bwt",
				"status":                 "ready",
				"transforms":             mgr.transforms.Load(),
				"last_compression_ratio": math.Float64frombits(mgr.lastRatioBits.Load()),
			})
		}))
	}
	return nil
}
