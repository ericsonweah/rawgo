package mvc

import (
	"encoding/json"
	"net/http"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/mpc"
	"github.com/ericsonweah/rawgo/primitives/vault"
)

// MPCManager integrates the standalone Multi-Party Computation (Beaver-Triple
// Secret-Shared Arithmetic & Point-and-Permute Yao Garbled Circuit) Engine
// (`primitives/mpc`) with `primitives/vault`.
type MPCManager struct {
	app *App
}

func (a *App) configureMPCIntegration() error {
	mgr := &MPCManager{app: a}
	a.MPC = mgr
	mgr.registerRoutes()
	return nil
}

// DealVaultBeaverTriple generates a correlated custodial Beaver triple via `primitives/vault`.
func (m *MPCManager) DealVaultBeaverTriple(parties int) (*vault.CustodialBeaverTriple, error) {
	return vault.DealCustodialBeaverTriple(parties)
}

func (m *MPCManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/mpc/multiply", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			X       uint64 `json:"x"`
			Y       uint64 `json:"y"`
			Parties int    `json:"parties"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if req.Parties < 2 {
			req.Parties = 3
		}
		xs, err := mpc.ShareSecret(req.X, req.Parties)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		ys, err := mpc.ShareSecret(req.Y, req.Parties)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		triple, err := mpc.GenerateBeaverTriple(req.Parties)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		zs, err := mpc.MultiplyWithBeaverTriple(xs, ys, triple)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"product_shares": zs,
			"reconstructed":  mpc.ReconstructSecret(zs),
		})
	})

	m.app.Router.Get("/_rawgo/mpc/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine": "rawgo-beaver-mpc-yao-garbled-circuits",
			"ready":  true,
		})
	})
}
