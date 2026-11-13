package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/queueing"
)

// QueueingManager exposes Erlang-B/C M/M/c analysis, Open Jackson product-form networks,
// and Closed MVA + Buzen convolution endpoints in MVC.
type QueueingManager struct {
	app            *App
	mu             sync.RWMutex
	mmcEvaluations int
	jacksonSolves  int
	mvaSolves      int
	lastThroughput float64
}

func (a *App) configureQueueingIntegration() error {
	a.Queueing = NewQueueingManager(a)
	a.Queueing.MountQueueing()
	return nil
}

// NewQueueingManager creates a new QueueingManager attached to the MVC application.
func NewQueueingManager(app *App) *QueueingManager {
	return &QueueingManager{app: app}
}

// MountQueueing registers the MVC routes for queueing network analysis.
func (m *QueueingManager) MountQueueing() {
	if m == nil || m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/queueing/mmc", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ArrivalRate float64 `json:"arrival_rate"`
			ServiceRate float64 `json:"service_rate"`
			Servers     int     `json:"servers"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := queueing.EvaluateMMcQueue(req.ArrivalRate, req.ServiceRate, req.Servers)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.mmcEvaluations++
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))

	m.app.Router.Post("/api/queueing/jackson", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Nodes   []queueing.JacksonNodeSpec `json:"nodes"`
			Routing [][]float64                `json:"routing"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := queueing.SolveOpenJacksonNetwork(req.Nodes, req.Routing)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.jacksonSolves++
		m.lastThroughput = res.ExternalThroughput
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))

	m.app.Router.Post("/api/queueing/mva", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Demands    []float64 `json:"demands"`
			Population int       `json:"population"`
			ThinkTime  float64   `json:"think_time"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := queueing.SolveClosedMVA(req.Demands, req.Population, req.ThinkTime)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.mvaSolves++
		m.lastThroughput = res.Throughput
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	}))

	m.app.Router.Get("/_rawgo/queueing/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		defer m.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsystem":       "queueing",
			"status":          "ready",
			"mmc_evaluations": m.mmcEvaluations,
			"jackson_solves":  m.jacksonSolves,
			"mva_solves":      m.mvaSolves,
			"last_throughput": m.lastThroughput,
		})
	}))
}
