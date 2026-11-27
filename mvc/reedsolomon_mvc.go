package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/reedsolomon"
)

// ReedSolomonManager exposes GF(2^8) Reed-Solomon Berlekamp-Massey syndrome decoding, Chien Search, and Forney error correction in MVC.
type ReedSolomonManager struct {
	app                *App
	mu                 sync.RWMutex
	lastRecovered      string
	lastCorrectedPos   []int
	repairsPerformed   int
}

func (a *App) configureReedSolomonIntegration() error {
	a.ReedSolomon = newReedSolomonManager(a)
	return nil
}

func newReedSolomonManager(app *App) *ReedSolomonManager {
	codec, _ := reedsolomon.NewReedSolomonCodec(10)
	msg := []byte("RawGo-ReedSolomon-GF256-Telemetry-Frame")
	cw, _ := codec.EncodeSystematic(msg)
	cw[2] ^= 0xA5
	cw[14] ^= 0x3C
	cw[27] ^= 0xFF
	_, rec, pos, _ := codec.DecodeAndCorrect(cw)
	m := &ReedSolomonManager{
		app:              app,
		lastRecovered:    string(rec),
		lastCorrectedPos: pos,
		repairsPerformed: 1,
	}
	m.registerRoutes()
	return m
}

func (m *ReedSolomonManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/reedsolomon/repair", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Message       string `json:"message"`
			ParitySymbols int    `json:"parity_symbols"`
			Corruptions   []struct {
				Index int  `json:"index"`
				Mask  byte `json:"mask"`
			} `json:"corruptions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Message == "" {
			req.Message = "RawGo-ReedSolomon-GF256-Telemetry-Frame"
		}
		if req.ParitySymbols <= 0 {
			req.ParitySymbols = 10
		}
		codec, err := reedsolomon.NewReedSolomonCodec(req.ParitySymbols)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		cw, err := codec.EncodeSystematic([]byte(req.Message))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(req.Corruptions) == 0 {
			cw[1] ^= 0x5A
			cw[7] ^= 0xC3
		} else {
			for _, c := range req.Corruptions {
				if c.Index >= 0 && c.Index < len(cw) {
					cw[c.Index] ^= c.Mask
				}
			}
		}

		_, recovered, positions, err := codec.DecodeAndCorrect(cw)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		m.mu.Lock()
		m.lastRecovered = string(recovered)
		m.lastCorrectedPos = positions
		m.repairsPerformed++
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":              "ok",
			"recovered_message":   string(recovered),
			"corrected_positions": positions,
			"parity_symbols":      codec.ParitySymbols,
		})
	}))

	m.app.Router.Get("/_rawgo/reedsolomon/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":             "reedsolomon.BerlekampMassey+ChienSearch+Forney",
			"repairs_performed":  m.repairsPerformed,
			"last_recovered":     m.lastRecovered,
			"last_corrected_pos": m.lastCorrectedPos,
		})
	}))
}
