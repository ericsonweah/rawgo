package mvc

import (
	"encoding/base64"
	"encoding/json"
	"net/http"

	rawassets "github.com/ericsonweah/rawgo/primitives/assets"
	"github.com/ericsonweah/rawgo/primitives/cdc"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
)

// CDCDedupManager integrates the standalone FastCDC Gear Rolling-Hash Content-Defined
// Chunking & Delta-Compression Engine (`primitives/cdc`) with `primitives/assets`.
type CDCDedupManager struct {
	app        *App
	store      *cdc.DedupStore
	assetStore *rawassets.AssetCDCStore
	cfg        cdc.Config
}

func (a *App) configureCDCDedupIntegration() error {
	cfg := cdc.Config{
		MinSize: 128,
		AvgSize: 512,
		MaxSize: 2048,
	}
	st, err := cdc.NewDedupStore(cfg)
	if err != nil {
		return err
	}
	ast, err := rawassets.NewAssetCDCStore(128, 512, 2048)
	if err != nil {
		return err
	}
	mgr := &CDCDedupManager{
		app:        a,
		store:      st,
		assetStore: ast,
		cfg:        cfg,
	}
	a.CDCDedup = mgr
	mgr.registerRoutes()
	return nil
}

// Store returns the standalone FastCDC content-addressable deduplication store.
func (m *CDCDedupManager) Store() *cdc.DedupStore { return m.store }

// AssetStore returns the companion FastCDC static asset bundle store in `primitives/assets`.
func (m *CDCDedupManager) AssetStore() *rawassets.AssetCDCStore { return m.assetStore }

func (m *CDCDedupManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/cdcdedup/ingest", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name          string `json:"name"`
			PayloadBase64 string `json:"payload_base64"`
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
		manifest, stats := m.store.Ingest(req.Name, raw)
		_ = m.assetStore.PutBundle(req.Name, raw)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"manifest": manifest,
			"stats":    stats,
		})
	})

	m.app.Router.Post("/api/cdcdedup/delta", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			BaseBase64   string `json:"base_base64"`
			TargetBase64 string `json:"target_base64"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		baseBytes, err := base64.StdEncoding.DecodeString(req.BaseBase64)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		targetBytes, err := base64.StdEncoding.DecodeString(req.TargetBase64)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		patch, err := cdc.BuildDeltaPatch(baseBytes, targetBytes, m.cfg)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rebuilt, err := cdc.ApplyDeltaPatch(baseBytes, patch)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"patch":          patch,
			"rebuilt_base64": base64.StdEncoding.EncodeToString(rebuilt),
		})
	})

	m.app.Router.Get("/_rawgo/cdcdedup/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, m.store.Stats())
	})
}
