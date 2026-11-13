package mvc

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"sync"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/wire"
)

// WireManager integrates the standalone Zero-Copy Binary Wire Codec & Schema Evolution
// Verifier (`primitives/wire`) with `app.RPCServer` (`primitives/rpc`).
type WireManager struct {
	app     *App
	mu      sync.RWMutex
	schemas map[string]wire.Schema
}

func (a *App) configureWireIntegration() error {
	mgr := &WireManager{
		app:     a,
		schemas: make(map[string]wire.Schema),
	}
	a.Wire = mgr
	mgr.registerRoutes()
	return nil
}

// RegisterSchema registers or evolves a binary wire schema after verifying forward/backward compatibility.
func (m *WireManager) RegisterSchema(s wire.Schema) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if prev, exists := m.schemas[s.Name]; exists {
		issues := wire.CheckCompatibility(prev, s)
		if len(issues) > 0 {
			return issues
		}
	}
	m.schemas[s.Name] = s
	return nil
}

func (m *WireManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/wire/schema", func(w http.ResponseWriter, r *http.Request) {
		var s wire.Schema
		if err := json.NewDecoder(r.Body).Decode(&s); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		issues := m.RegisterSchema(s)
		if len(issues) > 0 {
			_ = rawhttp.JSON(w, http.StatusConflict, map[string]any{"compatible": false, "violations": issues})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"compatible": true, "version": s.Version})
	})

	m.app.Router.Post("/api/wire/encode", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			SchemaVersion uint16            `json:"schema_version"`
			Fields        []wire.FieldValue `json:"fields"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		raw := wire.EncodeRecord(req.SchemaVersion, req.Fields)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"frame_base64": base64.StdEncoding.EncodeToString(raw),
			"bytes":        len(raw),
		})
	})

	m.app.Router.Get("/_rawgo/wire/status", func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		count := len(m.schemas)
		m.mu.RUnlock()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine":  "rawgo-rgwr-zero-copy-wire",
			"schemas": count,
		})
	})
}
