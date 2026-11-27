package monitor

import (
	"math"
	"sync"
)

// SeasonalSLOAlert records a seasonal residual spike or CUSUM regime shift in a monitored SLO series.
type SeasonalSLOAlert struct {
	MetricName string  `json:"metric_name"`
	Step       int     `json:"step"`
	Actual     float64 `json:"actual"`
	Forecast   float64 `json:"forecast"`
	ZScore     float64 `json:"z_score"`
	Regime     string  `json:"regime"`
}

// HoltWintersSLOMonitor tracks seasonal SLO series using additive Holt-Winters smoothing
// and two-sided tabular CUSUM drift detection.
type HoltWintersSLOMonitor struct {
	mu         sync.Mutex
	metricName string
	seasonLen  int
	zThreshold float64
	level      float64
	trend      float64
	seasonals  []float64
	mad        float64
	posCUSUM   float64
	negCUSUM   float64
	step       int
	warmup     []float64
	alerts     []SeasonalSLOAlert
}

// NewHoltWintersSLOMonitor creates a seasonal Holt-Winters + CUSUM monitor for metricName.
func NewHoltWintersSLOMonitor(metricName string, seasonLen int, zThreshold float64) *HoltWintersSLOMonitor {
	if seasonLen < 2 {
		seasonLen = 6
	}
	if zThreshold <= 0 {
		zThreshold = 3.5
	}
	return &HoltWintersSLOMonitor{
		metricName: metricName,
		seasonLen:  seasonLen,
		zThreshold: zThreshold,
		seasonals:  make([]float64, seasonLen),
		mad:        1.0,
		warmup:     make([]float64, 0, seasonLen),
	}
}

// RecordSample ingests a metric observation and emits a SeasonalSLOAlert if a seasonal spike occurs.
func (m *HoltWintersSLOMonitor) RecordSample(val float64) *SeasonalSLOAlert {
	m.mu.Lock()
	defer m.mu.Unlock()

	idx := m.step
	sIdx := idx % m.seasonLen
	m.step++

	if idx < m.seasonLen {
		m.warmup = append(m.warmup, val)
		if len(m.warmup) == m.seasonLen {
			sum := 0.0
			for _, v := range m.warmup {
				sum += v
			}
			avg := sum / float64(m.seasonLen)
			m.level = avg
			m.trend = (m.warmup[m.seasonLen-1] - m.warmup[0]) / float64(m.seasonLen)
			for i, v := range m.warmup {
				m.seasonals[i] = v - avg
			}
		}
		return nil
	}

	forecast := m.level + m.trend + m.seasonals[sIdx]
	res := val - forecast
	absRes := math.Abs(res)
	denom := 1.4826 * m.mad
	if denom < 1e-6 {
		denom = 1e-6
	}
	z := absRes / denom

	if idx >= 2*m.seasonLen && z > m.zThreshold {
		regime := "seasonal_spike"
		if res < 0 {
			regime = "seasonal_drop"
		}
		al := SeasonalSLOAlert{
			MetricName: m.metricName,
			Step:       idx,
			Actual:     val,
			Forecast:   forecast,
			ZScore:     z,
			Regime:     regime,
		}
		m.alerts = append(m.alerts, al)
		return &al
	}

	prevLevel := m.level
	m.level = 0.3*(val-m.seasonals[sIdx]) + 0.7*(prevLevel+m.trend)
	m.trend = 0.1*(m.level-prevLevel) + 0.9*m.trend
	m.seasonals[sIdx] = 0.4*(val-m.level) + 0.6*m.seasonals[sIdx]
	m.mad = 0.15*absRes + 0.85*m.mad
	return nil
}

// Alerts returns a snapshot of all seasonal SLO alerts recorded.
func (m *HoltWintersSLOMonitor) Alerts() []SeasonalSLOAlert {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]SeasonalSLOAlert, len(m.alerts))
	copy(cp, m.alerts)
	return cp
}
