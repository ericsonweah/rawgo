package mvc

import (
	"encoding/json"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/dsp"
	"github.com/ericsonweah/rawgo/primitives/tsdb"
)

// DSPManager integrates primitives/dsp and primitives/tsdb FFT/Kalman spectral analysis into MVC.
type DSPManager struct {
	mu            sync.RWMutex
	AnalysesTotal int
}

func (app *App) configureDSPIntegration() error {
	mgr := &DSPManager{}
	app.DSP = mgr

	app.Router.Post("/api/dsp/analyze", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Signal       []float64 `json:"signal"`
			SampleRateHz float64   `json:"sample_rate_hz"`
			TopK         int       `json:"top_k"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.SampleRateHz <= 0 {
			req.SampleRateHz = 64.0
		}
		if req.TopK <= 0 {
			req.TopK = 2
		}
		psd, err := dsp.ComputePeriodogram(req.Signal, req.SampleRateHz, false, req.TopK)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		kf := dsp.NewKalmanFilter(req.Signal[0], 0.0, 0.01, 0.25)
		ests := kf.FilterSeries(req.Signal, 1.0/req.SampleRateHz)

		samples := make([]tsdb.Sample, len(req.Signal))
		for i, v := range req.Signal {
			samples[i] = tsdb.Sample{TimestampMs: int64(i * 10), Value: v}
		}
		tsdbRep := tsdb.AnalyzeSeriesSpectrumAndKalman(samples, req.SampleRateHz, req.TopK)

		mgr.mu.Lock()
		mgr.AnalysesTotal++
		mgr.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"periodogram":     psd,
			"kalman_final":    ests[len(ests)-1],
			"tsdb_spectrum":   tsdbRep,
		})
	}))

	app.Router.Get("/_rawgo/dsp/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		total := mgr.AnalysesTotal
		mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":         "rawgo-dsp",
			"analyses_total": total,
		})
	}))

	return nil
}
