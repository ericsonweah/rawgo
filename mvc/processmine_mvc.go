package mvc

import (
	"encoding/json"
	"net/http"
	"sync/atomic"

	"github.com/ericsonweah/rawgo/primitives/processmine"
)

// ProcessMineManager integrates the standalone github.com/ericsonweah/rawgo/primitives/processmine Alpha/Heuristic
// Miner, Token-Replay Conformance Checker, and Bottleneck Analyzer into RawGo MVC.
type ProcessMineManager struct {
	app        *App
	minedCount atomic.Uint64
}

func (a *App) configureProcessMineIntegration() error {
	a.ProcessMine = newProcessMineManager(a)
	return nil
}

func newProcessMineManager(app *App) *ProcessMineManager {
	m := &ProcessMineManager{app: app}
	m.registerRoutes()
	return m
}

// DiscoverAndCheck runs Alpha discovery, Token-Replay conformance checking, and Bottleneck analysis.
func (m *ProcessMineManager) DiscoverAndCheck(traces []processmine.Trace) (*processmine.WorkflowNet, processmine.ConformanceReport, []processmine.EdgeSojournStats, error) {
	net, err := processmine.DiscoverAlphaNet(traces)
	if err != nil {
		return nil, processmine.ConformanceReport{}, nil, err
	}
	conf := processmine.CheckTokenReplayConformance(net, traces)
	bn := processmine.AnalyzeBottlenecks(traces)
	m.minedCount.Add(1)
	return net, conf, bn, nil
}

func (m *ProcessMineManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Get("/_rawgo/processmine/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sample := []processmine.Trace{
			{
				CaseID: "c1",
				Events: []processmine.TraceEvent{
					{Activity: "Start", TimestampMs: 0},
					{Activity: "Approve", TimestampMs: 250},
					{Activity: "Close", TimestampMs: 400},
				},
			},
		}
		net, conf, bn, _ := m.DiscoverAndCheck(sample)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"primitive":     "github.com/ericsonweah/rawgo/primitives/processmine",
			"status":        "ready",
			"mined_count":   m.minedCount.Load(),
			"sample_places": len(net.Places),
			"fitness":       conf.Fitness,
			"bottlenecks":   len(bn),
		})
	}))

	m.app.Router.Post("/api/processmine/discover", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Traces []processmine.Trace `json:"traces"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		net, conf, bn, err := m.DiscoverAndCheck(req.Traces)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"workflow_net": net,
			"conformance":  conf,
			"bottlenecks":  bn,
		})
	}))
}
