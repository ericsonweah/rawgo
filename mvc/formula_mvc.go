package mvc

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/formula"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/live"
)

// FormulaManager integrates the standalone Reactive Dataflow Spreadsheet & Financial
// Formula DAG Engine (`primitives/formula`) with `app.Live` (`primitives/live`).
type FormulaManager struct {
	app    *App
	mu     sync.RWMutex
	sheets map[string]*formula.Sheet
	bridge *live.FormulaLiveBridge
}

func (a *App) configureFormulaIntegration() error {
	mgr := &FormulaManager{
		app:    a,
		sheets: make(map[string]*formula.Sheet),
		bridge: live.NewFormulaLiveBridge(),
	}
	a.Formula = mgr
	mgr.registerRoutes()
	return nil
}

// Sheet returns or creates a named reactive spreadsheet and wires its incremental DAG deltas to Live.
func (m *FormulaManager) Sheet(id string) *formula.Sheet {
	id = strings.TrimSpace(id)
	if id == "" {
		id = "default"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sheets[id]; ok {
		return s
	}
	s := formula.NewSheet()
	sheetID := id
	s.Subscribe(func(deltas []formula.CellDelta) {
		liveDeltas := make([]live.LiveFormulaCellDelta, len(deltas))
		for i, d := range deltas {
			liveDeltas[i] = live.LiveFormulaCellDelta{
				SheetID:   sheetID,
				Cell:      d.Cell,
				Formula:   d.Formula,
				Value:     d.Value,
				Formatted: d.Formatted,
			}
		}
		m.bridge.PublishDeltas(sheetID, liveDeltas)
	})
	m.sheets[id] = s
	return s
}

// LiveBridge returns the companion Live DOM morph formula bridge.
func (m *FormulaManager) LiveBridge() *live.FormulaLiveBridge {
	return m.bridge
}

func (m *FormulaManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/formula/set", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			SheetID string  `json:"sheet_id"`
			Cell    string  `json:"cell"`
			Formula string  `json:"formula"`
			Value   float64 `json:"value"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		sh := m.Sheet(req.SheetID)
		var (
			deltas []formula.CellDelta
			err    error
		)
		if strings.TrimSpace(req.Formula) != "" {
			deltas, err = sh.SetFormula(req.Cell, req.Formula)
		} else {
			deltas, err = sh.SetValue(req.Cell, req.Value)
		}
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"sheet_id": req.SheetID,
			"deltas":   deltas,
		})
	})

	m.app.Router.Get("/_rawgo/formula/status", func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		count := len(m.sheets)
		m.mu.RUnlock()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine": "rawgo-reactive-formula-dag",
			"sheets": count,
		})
	})
}
