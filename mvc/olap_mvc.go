package mvc

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/olap"
)

// OLAPManager integrates the standalone Columnar OLAP SQL Query Planner, Cost-Based Optimizer,
// and Vectorized Execution Engine (`primitives/olap`) with `app.Analytics` and `.rgcol` columnar tables.
type OLAPManager struct {
	app    *App
	mu     sync.RWMutex
	Engine *olap.Engine
}

func (a *App) configureOLAPIntegration() error {
	mgr := &OLAPManager{
		app:    a,
		Engine: olap.NewEngine(),
	}
	a.OLAP = mgr
	mgr.registerRoutes()
	return nil
}

// SyncFromAnalytics exports all active rows from `app.Analytics` tables into the vectorized OLAP engine
// and computes fresh HyperLogLog/histogram table statistics for Cost-Based Optimization.
func (m *OLAPManager) SyncFromAnalytics(tableNames ...string) map[string]olap.TableStats {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(tableNames) == 0 && m.app != nil && m.app.Analytics != nil {
		tableNames = m.app.Analytics.TableNames()
	}
	out := make(map[string]olap.TableStats, len(tableNames))
	for _, tbl := range tableNames {
		tbl = strings.TrimSpace(tbl)
		if tbl == "" || m.app == nil || m.app.Analytics == nil {
			continue
		}
		rawRows, err := m.app.Analytics.ExportActiveRows(tbl)
		if err != nil {
			continue
		}
		rows := make([]olap.Row, len(rawRows))
		for i, r := range rawRows {
			rows[i] = olap.Row(r)
		}
		out[tbl] = m.Engine.LoadTable(tbl, rows)
	}
	return out
}

// LoadTable loads a slice of rows directly into the OLAP engine and returns computed CBO TableStats.
func (m *OLAPManager) LoadTable(tableName string, rows []olap.Row) olap.TableStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Engine.LoadTable(tableName, rows)
}

// Execute runs the Cost-Based Optimizer (predicate pushdown + join reordering) and Vectorized Execution Engine.
func (m *OLAPManager) Execute(q olap.QuerySpec) ([]olap.Row, olap.PhysicalPlan, error) {
	return m.Engine.Execute(q)
}

func (m *OLAPManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/olap/sync", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tables []string `json:"tables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		stats := m.SyncFromAnalytics(req.Tables...)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"tables": stats,
		})
	})

	m.app.Router.Post("/api/olap/query", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			SyncAnalytics bool           `json:"sync_analytics"`
			Query         olap.QuerySpec `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if req.SyncAnalytics {
			m.SyncFromAnalytics()
		}
		rows, plan, err := m.Execute(req.Query)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":    true,
			"plan":  plan,
			"rows":  rows,
			"count": len(rows),
		})
	})

	m.app.Router.Get("/_rawgo/olap/status", func(w http.ResponseWriter, r *http.Request) {
		var tables []string
		if m.app != nil && m.app.Analytics != nil {
			tables = m.app.Analytics.TableNames()
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":               true,
			"engine":           "rawgo-columnar-olap-cbo-vectorized",
			"analytics_tables": tables,
		})
	})
}
