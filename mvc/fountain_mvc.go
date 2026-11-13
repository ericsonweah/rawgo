package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/fountain"
)

// FountainManager integrates the standalone github.com/ericsonweah/rawgo/primitives/fountain Luby Transform
// rateless erasure coding & algebraic syndrome subsystem into the RawGo MVC container.
type FountainManager struct {
	app            *App
	decodedStreams atomic.Uint64
}

func (a *App) configureFountainIntegration() error {
	a.Fountain = newFountainManager(a)
	return nil
}

func newFountainManager(app *App) *FountainManager {
	m := &FountainManager{app: app}
	m.registerRoutes()
	return m
}

// SimulateLossyTransfer encodes data into LT droplets, drops every dropStride-th droplet,
// and reconstructs the original payload via the LTDecoder.
func (m *FountainManager) SimulateLossyTransfer(data []byte, blockSize, dropStride int) ([]byte, int, error) {
	enc, err := fountain.NewLTEncoder(data, blockSize, 0.1, 0.05)
	if err != nil {
		return nil, 0, err
	}
	dec, err := fountain.NewLTDecoder(enc.K, enc.BlockSize, enc.OrigLen)
	if err != nil {
		return nil, 0, err
	}
	used := 0
	for step := 1; step <= enc.K*5+20; step++ {
		drop := enc.NextDroplet(uint64(step) * 7919)
		if dropStride > 1 && step%dropStride == 0 {
			continue
		}
		used++
		if dec.Absorb(drop) {
			break
		}
	}
	out, err := dec.Reconstruct()
	if err == nil {
		m.decodedStreams.Add(1)
	}
	return out, used, err
}

func (m *FountainManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Get("/_rawgo/fountain/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sample := []byte("RawGo-LT-Fountain-Status-Verification-Payload")
		out, used, err := m.SimulateLossyTransfer(sample, 8, 3)
		cw := fountain.Hamming74Encode(0b1011)
		nib, syn, _ := fountain.Hamming74DecodeWithSyndrome(cw ^ (1 << 2))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":          "github.com/ericsonweah/rawgo/primitives/fountain",
			"status":             "ready",
			"decoded_streams":    m.decodedStreams.Load(),
			"sample_recovered":   err == nil && string(out) == string(sample),
			"droplets_used":      used,
			"hamming_syndrome":   syn,
			"hamming_recovered":  nib == 0b1011,
		})
	}))

	m.app.Router.Post("/api/fountain/simulate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Payload    string `json:"payload"`
			BlockSize  int    `json:"block_size"`
			DropStride int    `json:"drop_stride"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.BlockSize <= 0 {
			req.BlockSize = 8
		}
		if req.DropStride <= 1 {
			req.DropStride = 3
		}
		out, used, err := m.SimulateLossyTransfer([]byte(req.Payload), req.BlockSize, req.DropStride)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"recovered":     string(out),
			"droplets_used": used,
			"exact_match":   string(out) == req.Payload,
		})
	}))
}
