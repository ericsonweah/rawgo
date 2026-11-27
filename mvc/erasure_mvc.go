package mvc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/erasure"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/storage"
)

// ErasureManager integrates the standalone Reed-Solomon GF(2^8) Erasure Coding &
// Bitrot-Self-Healing Engine (`primitives/erasure`) with `app.Storage` (`primitives/storage`).
type ErasureManager struct {
	mu      sync.RWMutex
	app     *App
	codec   *erasure.Codec
	stripes map[string]*erasure.Stripe
}

func (a *App) configureErasureIntegration() error {
	codec, err := erasure.NewCodec(4, 2)
	if err != nil {
		return err
	}
	mgr := &ErasureManager{
		app:     a,
		codec:   codec,
		stripes: make(map[string]*erasure.Stripe),
	}
	a.Erasure = mgr
	mgr.registerRoutes()
	return nil
}

// Codec returns the default RS(4, 2) GF(2^8) Cauchy erasure codec.
func (m *ErasureManager) Codec() *erasure.Codec { return m.codec }

// PutAndHealRAIDObject stores an erasure-coded object via `app.Storage` and verifies
// self-healing recovery.
func (m *ErasureManager) PutAndHealRAIDObject(ctx context.Context, ownerID, name string, payload []byte, k, parity int) (*storage.ErasureManifest, error) {
	if m.app == nil || m.app.Storage == nil {
		return nil, erasure.ErrInvalidShardConfig
	}
	return m.app.Storage.PutErasureObject(ctx, ownerID, name, payload, k, parity)
}

func (m *ErasureManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/erasure/encode", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Key           string `json:"key"`
			PayloadBase64 string `json:"payload_base64"`
			DataShards    int    `json:"data_shards"`
			ParityShards  int    `json:"parity_shards"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		raw, err := base64.StdEncoding.DecodeString(req.PayloadBase64)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		k, p := req.DataShards, req.ParityShards
		if k <= 0 {
			k = 4
		}
		if p <= 0 {
			p = 2
		}
		codec, err := erasure.NewCodec(k, p)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		stripe, err := codec.Encode(raw)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		m.mu.Lock()
		m.stripes[req.Key] = stripe
		m.mu.Unlock()

		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"key":             req.Key,
			"data_shards":     stripe.DataShards,
			"parity_shards":   stripe.ParityShards,
			"total_shards":    stripe.TotalShards,
			"shard_size":      stripe.ShardSize,
			"original_size":   stripe.OriginalSize,
			"original_sha256": stripe.OriginalSHA256,
		})
	})

	m.app.Router.Post("/api/erasure/heal", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Key                string `json:"key"`
			CorruptShardIndex  []int  `json:"corrupt_shard_indices"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		m.mu.Lock()
		stripe, exists := m.stripes[req.Key]
		if !exists {
			m.mu.Unlock()
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "stripe key not found"})
			return
		}
		for _, idx := range req.CorruptShardIndex {
			if idx >= 0 && idx < len(stripe.Shards) && stripe.Shards[idx] != nil {
				stripe.Shards[idx].Corrupted = true
			}
		}
		codec, err := erasure.NewCodec(stripe.DataShards, stripe.ParityShards)
		if err != nil {
			m.mu.Unlock()
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rebuilt, report, err := codec.Reconstruct(stripe)
		m.mu.Unlock()
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"key":            req.Key,
			"payload_base64": base64.StdEncoding.EncodeToString(rebuilt),
			"heal_report":    report,
		})
	})

	m.app.Router.Get("/_rawgo/erasure/status", func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		count := len(m.stripes)
		m.mu.RUnlock()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine":         "rawgo-reed-solomon-gf256-erasure",
			"stored_stripes": count,
		})
	})
}
