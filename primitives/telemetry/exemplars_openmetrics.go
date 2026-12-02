package telemetry

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// OpenMetricsContentType is the canonical MIME media type for OpenMetrics 1.0 text exposition.
const OpenMetricsContentType = "application/openmetrics-text; version=1.0.0; charset=utf-8"

var defaultLatencyBucketsSec = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0}

// TraceExemplar links a histogram latency bucket directly to a sampled/flight-recorded W3C TraceID + SpanID.
type TraceExemplar struct {
	TraceID      string  `json:"trace_id"`
	SpanID       string  `json:"span_id"`
	ValueSeconds float64 `json:"value_seconds"`
	TimestampSec float64 `json:"timestamp_sec"`
	IsError      bool    `json:"is_error,omitempty"`
}

type exemplarSeriesKey struct {
	service   string
	transport string
	operation string
}

type exemplarHistogramSeries struct {
	counts    []uint64        // non-cumulative per-bucket counts (len(bounds) + 1 for +Inf)
	exemplars []TraceExemplar // latest exemplar per bucket
	sumSec    float64
	totalCnt  uint64
}

// ExemplarHistogram maintains bounded-cardinality span duration histograms with W3C TraceID/SpanID
// exemplars formatted in RFC-compliant OpenMetrics 1.0 exposition syntax.
type ExemplarHistogram struct {
	metricName string
	bounds     []float64
	maxSeries  int

	mu     sync.RWMutex
	series map[exemplarSeriesKey]*exemplarHistogramSeries
}

// NewExemplarHistogram constructs an ExemplarHistogram with optional custom upper bounds (in seconds).
func NewExemplarHistogram(metricName string, maxSeries int, boundsSec ...float64) *ExemplarHistogram {
	metricName = strings.TrimSpace(metricName)
	if metricName == "" {
		metricName = "rawgo_span_duration_seconds"
	}
	if maxSeries <= 0 {
		maxSeries = 512
	}
	b := slices.Clone(boundsSec)
	if len(b) == 0 {
		b = slices.Clone(defaultLatencyBucketsSec)
	}
	slices.Sort(b)
	return &ExemplarHistogram{
		metricName: metricName,
		bounds:     b,
		maxSeries:  maxSeries,
		series:     make(map[exemplarSeriesKey]*exemplarHistogramSeries),
	}
}

// ObserveSpan records a completed SpanData into its latency bucket and attaches its W3C TraceExemplar.
func (h *ExemplarHistogram) ObserveSpan(sp SpanData) {
	if h == nil || sp.TraceID == "" || sp.SpanID == "" {
		return
	}
	durSec := float64(sp.DurationNano) / 1e9
	if durSec < 0 {
		durSec = 0
	}
	tsSec := float64(sp.EndUnixNano) / 1e9
	if tsSec <= 0 && !sp.EndTime.IsZero() {
		tsSec = float64(sp.EndTime.UnixNano()) / 1e9
	}

	transport := sp.Transport
	if transport == "" {
		transport = "internal"
	}
	op := sp.Operation
	if op == "" {
		op = sp.Name
	}
	if op == "" {
		op = "unknown"
	}
	key := exemplarSeriesKey{
		service:   sp.ServiceName,
		transport: transport,
		operation: op,
	}

	bucketIdx := len(h.bounds) // +Inf bucket by default
	for i, upper := range h.bounds {
		if durSec <= upper {
			bucketIdx = i
			break
		}
	}

	isErr := sp.Status == StatusError
	ex := TraceExemplar{
		TraceID:      sp.TraceID,
		SpanID:       sp.SpanID,
		ValueSeconds: durSec,
		TimestampSec: tsSec,
		IsError:      isErr,
	}

	h.mu.Lock()
	ser, ok := h.series[key]
	if !ok {
		if len(h.series) >= h.maxSeries {
			// Overflow into bounded "_other" operation bucket to prevent cardinality explosion
			key.operation = "_other"
			ser = h.series[key]
		}
		if ser == nil {
			ser = &exemplarHistogramSeries{
				counts:    make([]uint64, len(h.bounds)+1),
				exemplars: make([]TraceExemplar, len(h.bounds)+1),
			}
			h.series[key] = ser
		}
	}
	ser.counts[bucketIdx]++
	ser.sumSec += durSec
	ser.totalCnt++
	// Prefer retaining StatusError exemplars in a bucket unless replaced by a newer error exemplar
	prev := ser.exemplars[bucketIdx]
	if prev.TraceID == "" || isErr || !prev.IsError {
		ser.exemplars[bucketIdx] = ex
	}
	h.mu.Unlock()
}

// RenderOpenMetrics serializes all histogram series and W3C trace exemplars in OpenMetrics 1.0 text format.
func (h *ExemplarHistogram) RenderOpenMetrics() string {
	if h == nil {
		return "# EOF\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# TYPE %s histogram\n", h.metricName)
	fmt.Fprintf(&b, "# UNIT %s seconds\n", h.metricName)
	fmt.Fprintf(&b, "# HELP %s Distributed span latency distribution with W3C TraceID exemplars.\n", h.metricName)

	h.mu.RLock()
	keys := slices.Collect(maps.Keys(h.series))
	slices.SortFunc(keys, func(a, b exemplarSeriesKey) int {
		if a.service != b.service {
			return strings.Compare(a.service, b.service)
		}
		if a.transport != b.transport {
			return strings.Compare(a.transport, b.transport)
		}
		return strings.Compare(a.operation, b.operation)
	})

	for _, k := range keys {
		ser := h.series[k]
		baseLabels := fmt.Sprintf(`service=%q,transport=%q,operation=%q`,
			escapeOpenMetricsLabel(k.service),
			escapeOpenMetricsLabel(k.transport),
			escapeOpenMetricsLabel(k.operation),
		)
		var cumulative uint64
		for i := range ser.counts {
			cumulative += ser.counts[i]
			leStr := "+Inf"
			if i < len(h.bounds) {
				leStr = strconv.FormatFloat(h.bounds[i], 'f', -1, 64)
			}
			fmt.Fprintf(&b, "%s_bucket{%s,le=%q} %d", h.metricName, baseLabels, leStr, cumulative)
			if ex := ser.exemplars[i]; ex.TraceID != "" {
				fmt.Fprintf(&b, ` # {trace_id=%q,span_id=%q} %.6f %.3f`,
					ex.TraceID, ex.SpanID, ex.ValueSeconds, ex.TimestampSec)
			}
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%s_count{%s} %d\n", h.metricName, baseLabels, ser.totalCnt)
		fmt.Fprintf(&b, "%s_sum{%s} %.6f\n", h.metricName, baseLabels, ser.sumSec)
	}
	h.mu.RUnlock()

	b.WriteString("# EOF\n")
	return b.String()
}

func escapeOpenMetricsLabel(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	return r.Replace(s)
}
