package mvc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/lz77"
)

// LZ77Manager exposes primitives/lz77 through the MVC application layer.
type LZ77Manager struct {
	app           *App
	compressions  atomic.Uint64
	lastRatioBits atomic.Uint64
}

func (a *App) configureLZ77Integration() error {
	mgr := &LZ77Manager{app: a}
	a.LZ77 = mgr

	if a.Router != nil {
		a.Router.Post("/api/lz77/compress", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req lz77.CompressRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			res, err := lz77.Compress(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			mgr.compressions.Add(1)
			mgr.lastRatioBits.Store(math.Float64bits(res.LZSSCompressionRatio))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}))

		a.Router.Get("/_rawgo/lz77/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"primitive":              "github.com/ericsonweah/rawgo/primitives/lz77",
				"status":                 "ready",
				"compressions":           mgr.compressions.Load(),
				"last_lzss_ratio":        math.Float64frombits(mgr.lastRatioBits.Load()),
			})
		}))
	}
	return nil
}
