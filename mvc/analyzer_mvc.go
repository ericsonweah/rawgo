package mvc

import (
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/analyzer"
	"github.com/ericsonweah/rawgo/primitives/cicd"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
)

// AnalyzerManager integrates the standalone Static Program Analyzer, AST Security Taint Scanner,
// and Automated Refactoring Engine (`primitives/analyzer`) with `app.CICD` (`primitives/cicd`).
type AnalyzerManager struct {
	app         *App
	GateTracker *cicd.StaticAnalysisGateTracker
}

func (a *App) configureAnalyzerIntegration() error {
	mgr := &AnalyzerManager{
		app:         a,
		GateTracker: cicd.NewStaticAnalysisGateTracker(),
	}
	a.Analyzer = mgr
	mgr.registerRoutes()
	return nil
}

// ScanAndRecordGate runs `analyzer.AnalyzeGoSource` and records a quality gate entry in `cicd.StaticAnalysisGateTracker`.
func (m *AnalyzerManager) ScanAndRecordGate(pipelineName, src string, opts analyzer.AnalyzeOptions) (analyzer.AnalyzeReport, cicd.StaticAnalysisGateResult, error) {
	rep, err := analyzer.AnalyzeGoSource(src, opts)
	if err != nil {
		return analyzer.AnalyzeReport{}, cicd.StaticAnalysisGateResult{}, err
	}
	gate := m.GateTracker.RecordGate(pipelineName, rep.Filename, len(rep.Diagnostics))
	return rep, gate, nil
}

func (m *AnalyzerManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/analyzer/scan", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PipelineName     string   `json:"pipeline_name"`
			Filename         string   `json:"filename"`
			Source           string   `json:"source"`
			ForbiddenImports []string `json:"forbidden_imports"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rep, gate, err := m.ScanAndRecordGate(req.PipelineName, req.Source, analyzer.AnalyzeOptions{
			Filename:         req.Filename,
			ForbiddenImports: req.ForbiddenImports,
		})
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"report": rep,
			"gate":   gate,
		})
	})

	m.app.Router.Post("/api/analyzer/refactor", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Source string                         `json:"source"`
			Rules  []analyzer.SelectorRewriteRule `json:"rules"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		res, err := analyzer.RefactorGoSource(req.Source, req.Rules)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"result": res,
		})
	})

	m.app.Router.Get("/_rawgo/analyzer/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"engine":       "rawgo-ast-taint-refactor-analyzer",
			"gate_history": m.GateTracker.Results(),
		})
	})
}
