package mvc

import (
	"encoding/json"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/anomaly"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/monitor"
)

// AnomalyManager integrates the standalone Holt-Winters, Seasonal Hybrid ESD &
// Tabular CUSUM Time-Series Anomaly Engine (`primitives/anomaly`) with `primitives/monitor`.
type AnomalyManager struct {
	app        *App
	sloMonitor *monitor.HoltWintersSLOMonitor
}

func (a *App) configureAnomalyIntegration() error {
	mgr := &AnomalyManager{
		app:        a,
		sloMonitor: monitor.NewHoltWintersSLOMonitor("mvc_http_latency_ms", 6, 3.5),
	}
	a.Anomaly = mgr
	mgr.registerRoutes()
	return nil
}

// SLOMonitor returns the companion Holt-Winters SLO monitor in `primitives/monitor`.
func (m *AnomalyManager) SLOMonitor() *monitor.HoltWintersSLOMonitor { return m.sloMonitor }

func (m *AnomalyManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/anomaly/detect", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Series       []float64 `json:"series"`
			SeasonLength int       `json:"season_length"`
			MaxAnomalies int       `json:"max_anomalies"`
			ZThreshold   float64   `json:"z_threshold"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if req.SeasonLength < 2 {
			req.SeasonLength = 6
		}
		if req.ZThreshold <= 0 {
			req.ZThreshold = 3.5
		}
		hw, err := anomaly.NewHoltWinters(0.3, 0.1, 0.4, req.SeasonLength, req.ZThreshold)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var hwFlagged []anomaly.ObservationResult
		for _, v := range req.Series {
			obs := hw.Observe(v)
			if obs.IsAnomaly {
				hwFlagged = append(hwFlagged, obs)
			}
		}
		esdOutliers := anomaly.DetectSeasonalESD(req.Series, req.SeasonLength, req.MaxAnomalies, req.ZThreshold)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"holt_winters_anomalies": hwFlagged,
			"seasonal_esd_outliers":  esdOutliers,
			"forecasts":              hw.Forecast(4),
		})
	})

	m.app.Router.Get("/_rawgo/anomaly/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine":     "rawgo-holt-winters-seasonal-esd-cusum",
			"slo_alerts": len(m.sloMonitor.Alerts()),
		})
	})
}
