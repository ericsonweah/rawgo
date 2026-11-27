package mvc

import (
	"encoding/json"
	"net/http"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/wasi"
	"github.com/ericsonweah/rawgo/primitives/wasm"
)

// WASIManager integrates the standalone WebAssembly System Interface (WASI Preview1)
// Virtual Filesystem & Capability Sandbox (`primitives/wasi`) with `primitives/wasm`.
type WASIManager struct {
	app       *App
	hostTable *wasm.WASICapabilityTable
}

func (a *App) configureWASIIntegration() error {
	mgr := &WASIManager{
		app:       a,
		hostTable: wasm.NewWASICapabilityTable("/sandbox", false),
	}
	a.WASI = mgr
	mgr.registerRoutes()
	return nil
}

// HostTable returns the companion WASI capability descriptor table in `primitives/wasm`.
func (m *WASIManager) HostTable() *wasm.WASICapabilityTable { return m.hostTable }

func (m *WASIManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/wasi/exec-vfs", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RelPath  string `json:"rel_path"`
			Content  string `json:"content"`
			ReadOnly bool   `json:"read_only"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rights := wasi.RightAll
		if req.ReadOnly {
			rights = wasi.RightReadOnly
		}
		sb := wasi.NewSandbox(wasi.Config{
			Mounts: []wasi.PreopenMount{
				{
					GuestPath: "/sandbox",
					Rights:    rights,
				},
			},
		})
		fd, errno := sb.PathOpen(3, req.RelPath, wasi.RightFDRead|wasi.RightFDWrite|wasi.RightFDSeek, true)
		if errno != wasi.ErrnoSuccess {
			_ = rawhttp.JSON(w, http.StatusForbidden, map[string]any{
				"errno":          errno,
				"escape_blocked": errno == wasi.ErrnoNotcapable,
			})
			return
		}
		_, _ = sb.FDWrite(fd, []byte(req.Content))
		_ = sb.FDSeek(fd, 0)
		readBack, _ := sb.FDRead(fd, len(req.Content)+16)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"errno":         wasi.ErrnoSuccess,
			"read_back":     string(readBack),
			"virtual_clock": sb.ClockTimeGet(),
		})
	})

	m.app.Router.Get("/_rawgo/wasi/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine": "rawgo-wasi-preview1-capability-sandbox",
			"ready":  true,
		})
	})
}
