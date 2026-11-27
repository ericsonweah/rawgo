package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/image"
	"github.com/ericsonweah/rawgo/primitives/wavelet"
)

// WaveletManager integrates primitives/wavelet (Haar/Daubechies-D4 DWT, DCT2D, 64-bit pHash) and primitives/image into MVC.
type WaveletManager struct {
	mu              sync.RWMutex
	TransformsTotal int
}

func (app *App) configureWaveletIntegration() error {
	mgr := &WaveletManager{}
	app.Wavelet = mgr

	app.Router.Post("/api/wavelet/transform", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Signal []float64   `json:"signal"`
			GridA  [][]float64 `json:"grid_a"`
			GridB  [][]float64 `json:"grid_b"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		d4Coeffs, err := wavelet.DaubechiesD4DWT(req.Signal)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		d4Rec, err := wavelet.DaubechiesD4IDWT(d4Coeffs)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		hashA, err := wavelet.ComputePerceptualHash64(req.GridA)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		hashB, err := wavelet.ComputePerceptualHash64(req.GridB)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var patchA, patchB [8][8]float64
		for rIdx := 0; rIdx < 8; rIdx++ {
			for cIdx := 0; cIdx < 8; cIdx++ {
				patchA[rIdx][cIdx] = req.GridA[rIdx][cIdx]
				patchB[rIdx][cIdx] = req.GridB[rIdx][cIdx]
			}
		}
		imgSim := image.CompareLuminancePatchesPHash(patchA, patchB, 4)

		mgr.mu.Lock()
		mgr.TransformsTotal++
		mgr.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"d4_coeffs":        d4Coeffs,
			"d4_reconstructed": d4Rec,
			"phash_a":          hashA,
			"phash_b":          hashB,
			"hamming_distance": wavelet.PHashHammingDistance(hashA, hashB),
			"image_similarity": imgSim,
		})
	}))

	app.Router.Get("/_rawgo/wavelet/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		total := mgr.TransformsTotal
		mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":           "rawgo-wavelet",
			"transforms_total": total,
		})
	}))

	return nil
}
