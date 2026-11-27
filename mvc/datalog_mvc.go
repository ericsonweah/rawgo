package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/datalog"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/policy"
)

// DatalogManager integrates the standalone Declarative Datalog Deductive Database &
// Stratified Semi-Naive Fixpoint Engine (`primitives/datalog`) with `primitives/policy`.
type DatalogManager struct {
	mu           sync.Mutex
	app          *App
	engine       *datalog.Engine
	rbacReasoner *policy.DatalogRBACReasoner
}

func (a *App) configureDatalogIntegration() error {
	mgr := &DatalogManager{
		app:          a,
		engine:       datalog.NewEngine(),
		rbacReasoner: policy.NewDatalogRBACReasoner(),
	}
	a.Datalog = mgr
	mgr.registerRoutes()
	return nil
}

// Engine returns the default Datalog deductive database engine.
func (m *DatalogManager) Engine() *datalog.Engine { return m.engine }

// RBACReasoner returns the companion semi-naive RBAC reasoner in `primitives/policy`.
func (m *DatalogManager) RBACReasoner() *policy.DatalogRBACReasoner { return m.rbacReasoner }

func (m *DatalogManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/datalog/query", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Program string `json:"program"`
			Query   string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		eng := datalog.NewEngine()
		if err := eng.LoadProgram(req.Program); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		bindings, err := eng.Query(req.Query)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"bindings": bindings,
			"count":    len(bindings),
		})
	})

	m.app.Router.Get("/_rawgo/datalog/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine": "rawgo-stratified-seminaive-datalog",
			"ready":  true,
		})
	})
}
