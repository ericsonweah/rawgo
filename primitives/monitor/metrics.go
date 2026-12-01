package monitor

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// RedactedMask replaces any sensitive label, attribute, header, or diagnostic value.
const RedactedMask = "[REDACTED]"

// Default cardinality and histogram bounds.
const (
	DefaultMaxSeriesPerMetric = 1024
	DefaultMaxTotalSeries     = 8192
)

// DefaultLatencyBucketsMs provides default histogram upper bounds in milliseconds.
var DefaultLatencyBucketsMs = []float64{1, 2.5, 5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000}

var defaultSensitiveKeyFragments = []string{
	"password",
	"passwd",
	"secret",
	"token",
	"authorization",
	"cookie",
	"set-cookie",
	"api_key",
	"apikey",
	"private_key",
	"credential",
	"dsn",
	"session_id",
	"sessionid",
	"csrf",
	"signing_key",
	"ssn",
	"credit_card",
}

func isPureASCIIMon(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func containsASCIIFoldMon(haystack, needleLower string) bool {
	n := len(needleLower)
	if n == 0 {
		return true
	}
	if len(haystack) < n {
		return false
	}
	first := needleLower[0]
	limit := len(haystack) - n
	for i := 0; i <= limit; i++ {
		c := haystack[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != first {
			continue
		}
		match := true
		for j := 1; j < n; j++ {
			hc := haystack[i+j]
			if hc >= 'A' && hc <= 'Z' {
				hc += 'a' - 'A'
			}
			if hc != needleLower[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func hasPrefixASCIIFoldMon(s, prefixLower string) bool {
	if len(s) < len(prefixLower) {
		return false
	}
	for i := 0; i < len(prefixLower); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != prefixLower[i] {
			return false
		}
	}
	return true
}

// IsSensitiveKey reports whether key matches a known credential, token, or secret identifier.
func IsSensitiveKey(key string, extraFragments ...string) bool {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return false
	}
	if len(extraFragments) == 0 && isPureASCIIMon(trimmed) {
		if len(trimmed) < 3 {
			return false
		}
		for _, frag := range defaultSensitiveKeyFragments {
			if containsASCIIFoldMon(trimmed, frag) {
				return true
			}
		}
		return false
	}
	lower := strings.ToLower(trimmed)
	for _, frag := range defaultSensitiveKeyFragments {
		if strings.Contains(lower, frag) {
			return true
		}
	}
	for _, frag := range extraFragments {
		f := strings.ToLower(strings.TrimSpace(frag))
		if f != "" && strings.Contains(lower, f) {
			return true
		}
	}
	return false
}

// RedactMap returns a sanitized copy of attrs with sensitive keys masked as RedactedMask.
func RedactMap(attrs map[string]string, extraFragments ...string) map[string]string {
	if len(attrs) == 0 {
		return nil
	}
	out := make(map[string]string, len(attrs))
	for k, v := range attrs {
		cleanKey := sanitizeIdentifier(k)
		if cleanKey == "" {
			continue
		}
		if IsSensitiveKey(k, extraFragments...) || looksLikeSecretValue(v) {
			out[cleanKey] = RedactedMask
		} else {
			if len(v) > 256 {
				v = v[:256]
			}
			out[cleanKey] = v
		}
	}
	return out
}

func looksLikeSecretValue(v string) bool {
	trimmed := strings.TrimSpace(v)
	if len(trimmed) < 6 {
		return false
	}
	if hasPrefixASCIIFoldMon(trimmed, "bearer ") || hasPrefixASCIIFoldMon(trimmed, "basic ") {
		return true
	}
	if strings.HasPrefix(trimmed, "eyJ") && strings.Count(trimmed, ".") == 2 {
		return true
	}
	return false
}

// Labels represents dimensional key-value pairs attached to a metric series.
type Labels map[string]string

// Counter is a concurrency-safe monotonically increasing counter supporting integer and float64 increments.
type Counter struct {
	intVal  atomic.Int64
	bitsVal atomic.Uint64
	labels  map[string]string
}

// Inc increments the counter by 1.
func (c *Counter) Inc() {
	c.intVal.Add(1)
}

// Add adds delta to the counter (ignored if delta <= 0).
func (c *Counter) Add(delta int64) {
	if delta > 0 {
		c.intVal.Add(delta)
	}
}

// AddFloat64 adds a positive float64 delta to the counter using lock-free CAS.
func (c *Counter) AddFloat64(delta float64) {
	if delta <= 0 || math.IsNaN(delta) || math.IsInf(delta, 0) {
		return
	}
	for {
		oldBits := c.bitsVal.Load()
		newBits := math.Float64bits(math.Float64frombits(oldBits) + delta)
		if c.bitsVal.CompareAndSwap(oldBits, newBits) {
			return
		}
	}
}

// Value returns the integer counter total (including truncated float increments).
func (c *Counter) Value() int64 {
	f := math.Float64frombits(c.bitsVal.Load())
	return c.intVal.Load() + int64(f)
}

// FloatValue returns the exact float64 counter total.
func (c *Counter) FloatValue() float64 {
	return float64(c.intVal.Load()) + math.Float64frombits(c.bitsVal.Load())
}

// Labels returns a copy of the series labels.
func (c *Counter) Labels() map[string]string {
	return cloneStringMap(c.labels)
}

// Gauge is a concurrency-safe numerical value that can move up and down.
type Gauge struct {
	intVal  atomic.Int64
	bitsVal atomic.Uint64
	useBits atomic.Bool
	labels  map[string]string
}

// Set sets the gauge to an integer value.
func (g *Gauge) Set(v int64) {
	g.useBits.Store(false)
	g.intVal.Store(v)
}

// SetFloat64 sets the gauge to a float64 value.
func (g *Gauge) SetFloat64(v float64) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return
	}
	g.bitsVal.Store(math.Float64bits(v))
	g.useBits.Store(true)
	g.intVal.Store(int64(v))
}

// Inc increments the gauge by 1.
func (g *Gauge) Inc() {
	g.intVal.Add(1)
}

// Dec decrements the gauge by 1.
func (g *Gauge) Dec() {
	g.intVal.Add(-1)
}

// Add adds delta to the gauge.
func (g *Gauge) Add(delta int64) {
	g.intVal.Add(delta)
}

// Value returns the integer gauge value.
func (g *Gauge) Value() int64 {
	if g.useBits.Load() {
		return int64(math.Float64frombits(g.bitsVal.Load()))
	}
	return g.intVal.Load()
}

// FloatValue returns the float64 gauge value.
func (g *Gauge) FloatValue() float64 {
	if g.useBits.Load() {
		return math.Float64frombits(g.bitsVal.Load())
	}
	return float64(g.intVal.Load())
}

// Labels returns a copy of the gauge's dimensional labels.
func (g *Gauge) Labels() map[string]string {
	return cloneStringMap(g.labels)
}

// Histogram records distribution statistics (count, sum, min, max, buckets, and percentiles).
type Histogram struct {
	mu      sync.Mutex
	bounds  []float64
	buckets []int64
	count   int64
	sum     float64
	min     float64
	max     float64
	labels  map[string]string
}

// HistogramSnapshot is a point-in-time read of a Histogram series including estimated percentiles.
type HistogramSnapshot struct {
	Labels  map[string]string `json:"labels,omitempty"`
	Count   int64             `json:"count"`
	Sum     float64           `json:"sum"`
	Min     float64           `json:"min"`
	Max     float64           `json:"max"`
	Mean    float64           `json:"mean"`
	P50     float64           `json:"p50"`
	P90     float64           `json:"p90"`
	P95     float64           `json:"p95"`
	P99     float64           `json:"p99"`
	Buckets map[string]int64  `json:"buckets"`
}

func newHistogram(bounds []float64, labels map[string]string) *Histogram {
	if len(bounds) == 0 {
		bounds = DefaultLatencyBucketsMs
	}
	sorted := make([]float64, len(bounds))
	copy(sorted, bounds)
	sort.Float64s(sorted)
	return &Histogram{
		bounds:  sorted,
		buckets: make([]int64, len(sorted)+1),
		labels:  labels,
	}
}

// Observe records a float64 observation into the histogram.
func (h *Histogram) Observe(v float64) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return
	}
	h.mu.Lock()
	if h.count == 0 || v < h.min {
		h.min = v
	}
	if h.count == 0 || v > h.max {
		h.max = v
	}
	h.count++
	h.sum += v
	placed := false
	for i, b := range h.bounds {
		if v <= b {
			h.buckets[i]++
			placed = true
			break
		}
	}
	if !placed {
		h.buckets[len(h.bounds)]++
	}
	h.mu.Unlock()
}

// ObserveDuration records a time.Duration observation in milliseconds.
func (h *Histogram) ObserveDuration(d time.Duration) {
	h.Observe(float64(d.Microseconds()) / 1000.0)
}

// Snapshot returns a point-in-time HistogramSnapshot with interpolated percentiles.
func (h *Histogram) Snapshot() HistogramSnapshot {
	h.mu.Lock()
	defer h.mu.Unlock()

	bmap := make(map[string]int64, len(h.bounds)+1)
	for i, b := range h.bounds {
		bmap["le_"+strconv.FormatFloat(b, 'f', -1, 64)] = h.buckets[i]
	}
	bmap["le_inf"] = h.buckets[len(h.bounds)]

	var mean float64
	if h.count > 0 {
		mean = h.sum / float64(h.count)
	}

	return HistogramSnapshot{
		Labels:  cloneStringMap(h.labels),
		Count:   h.count,
		Sum:     h.sum,
		Min:     h.min,
		Max:     h.max,
		Mean:    mean,
		P50:     estimateQuantileLocked(0.50, h.bounds, h.buckets, h.count, h.min, h.max),
		P90:     estimateQuantileLocked(0.90, h.bounds, h.buckets, h.count, h.min, h.max),
		P95:     estimateQuantileLocked(0.95, h.bounds, h.buckets, h.count, h.min, h.max),
		P99:     estimateQuantileLocked(0.99, h.bounds, h.buckets, h.count, h.min, h.max),
		Buckets: bmap,
	}
}

func estimateQuantileLocked(q float64, bounds []float64, buckets []int64, total int64, minVal, maxVal float64) float64 {
	if total == 0 || len(bounds) == 0 {
		return 0
	}
	target := q * float64(total)
	var cum int64
	prevBound := minVal
	if prevBound > bounds[0] {
		prevBound = 0
	}
	for i, b := range bounds {
		countInBucket := buckets[i]
		nextCum := cum + countInBucket
		if float64(nextCum) >= target {
			if countInBucket == 0 {
				return b
			}
			fraction := (target - float64(cum)) / float64(countInBucket)
			est := prevBound + (b-prevBound)*fraction
			if est < minVal {
				return minVal
			}
			if est > maxVal {
				return maxVal
			}
			return est
		}
		cum = nextCum
		prevBound = b
	}
	return maxVal
}

// SeriesValue represents a labeled Counter or Gauge point in a MetricsSnapshot.
type SeriesValue struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels,omitempty"`
	Value  float64           `json:"value"`
}

// MetricsSnapshot captures all registered counters, gauges, histograms, and cardinality statistics.
type MetricsSnapshot struct {
	Timestamp            time.Time                      `json:"timestamp"`
	Counters             map[string]float64             `json:"counters"`
	Gauges               map[string]float64             `json:"gauges"`
	Histograms           map[string]HistogramSnapshot   `json:"histograms"`
	CounterSeries        map[string][]SeriesValue       `json:"counter_series,omitempty"`
	GaugeSeries          map[string][]SeriesValue       `json:"gauge_series,omitempty"`
	HistogramSeries      map[string][]HistogramSnapshot `json:"histogram_series,omitempty"`
	TotalSeries          int                            `json:"total_series"`
	CardinalityOverflows int64                          `json:"cardinality_overflows"`
}

// MetricsConfig configures cardinality limits, sensitive label redaction, and default buckets.
type MetricsConfig struct {
	MaxSeriesPerMetric int
	MaxTotalSeries     int
	DefaultBuckets     []float64
	ExtraSensitiveKeys []string
}

// MetricsRegistry manages dimensional counters, gauges, and histograms with strict cardinality bounds.
type MetricsRegistry struct {
	mu                   sync.RWMutex
	cfg                  MetricsConfig
	help                 map[string]string
	counters             map[string]map[string]*Counter   // metricName -> seriesKey -> *Counter
	gauges               map[string]map[string]*Gauge     // metricName -> seriesKey -> *Gauge
	histograms           map[string]map[string]*Histogram // metricName -> seriesKey -> *Histogram
	totalSeries          int
	cardinalityOverflows atomic.Int64
}

// NewMetricsRegistry creates a MetricsRegistry with default cardinality limits.
func NewMetricsRegistry(cfg ...MetricsConfig) *MetricsRegistry {
	var c MetricsConfig
	if len(cfg) > 0 {
		c = cfg[0]
	}
	if c.MaxSeriesPerMetric <= 0 {
		c.MaxSeriesPerMetric = DefaultMaxSeriesPerMetric
	}
	if c.MaxTotalSeries <= 0 {
		c.MaxTotalSeries = DefaultMaxTotalSeries
	}
	if len(c.DefaultBuckets) == 0 {
		c.DefaultBuckets = DefaultLatencyBucketsMs
	}
	return &MetricsRegistry{
		cfg:        c,
		help:       make(map[string]string),
		counters:   make(map[string]map[string]*Counter),
		gauges:     make(map[string]map[string]*Gauge),
		histograms: make(map[string]map[string]*Histogram),
	}
}

// RegisterHelp associates a human-readable description with a metric name for Prometheus # HELP output.
func (r *MetricsRegistry) RegisterHelp(name, helpText string) {
	clean := sanitizeIdentifier(name)
	if clean == "" {
		return
	}
	r.mu.Lock()
	r.help[clean] = strings.TrimSpace(helpText)
	r.mu.Unlock()
}

// Counter retrieves or creates an unlabeled Counter, or a dimensional Counter when labels are provided.
func (r *MetricsRegistry) Counter(name string, labels ...Labels) *Counter {
	cleanName := sanitizeIdentifier(name)
	if cleanName == "" {
		cleanName = "unnamed_counter"
	}
	var rawLabels Labels
	if len(labels) > 0 {
		rawLabels = labels[0]
	}
	if len(rawLabels) <= 8 {
		var pairStack [8]sanitizedLabelPair
		pairs := r.extractSortedPairs(pairStack[:0], rawLabels)
		var keyStack [256]byte
		keyBytes := appendCanonicalLabelKey(keyStack[:0], pairs)
		return r.counterFromPairs(cleanName, keyBytes, pairs)
	}
	sKey, cleanLabels := r.canonicalizeLabels(rawLabels)
	return r.counterSlow(cleanName, sKey, cleanLabels)
}

func (r *MetricsRegistry) counterSlow(cleanName, sKey string, cleanLabels map[string]string) *Counter {
	r.mu.RLock()
	if bySeries, ok := r.counters[cleanName]; ok {
		if c, exists := bySeries[sKey]; exists {
			r.mu.RUnlock()
			return c
		}
	}
	r.mu.RUnlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	bySeries, ok := r.counters[cleanName]
	if !ok {
		bySeries = make(map[string]*Counter)
		r.counters[cleanName] = bySeries
	}
	if c, exists := bySeries[sKey]; exists {
		return c
	}

	if len(bySeries) >= r.cfg.MaxSeriesPerMetric || r.totalSeries >= r.cfg.MaxTotalSeries {
		r.cardinalityOverflows.Add(1)
		overflowKey := `__overflow__="true"`
		if c, exists := bySeries[overflowKey]; exists {
			return c
		}
		c := &Counter{labels: map[string]string{"__overflow__": "true"}}
		bySeries[overflowKey] = c
		r.totalSeries++
		return c
	}

	c := &Counter{labels: cleanLabels}
	bySeries[sKey] = c
	r.totalSeries++
	return c
}

func (r *MetricsRegistry) counterFromPairs(cleanName string, keyBytes []byte, pairs []sanitizedLabelPair) *Counter {
	r.mu.RLock()
	if bySeries, ok := r.counters[cleanName]; ok {
		if c, exists := bySeries[string(keyBytes)]; exists {
			r.mu.RUnlock()
			return c
		}
	}
	r.mu.RUnlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	bySeries, ok := r.counters[cleanName]
	if !ok {
		bySeries = make(map[string]*Counter)
		r.counters[cleanName] = bySeries
	}
	if c, exists := bySeries[string(keyBytes)]; exists {
		return c
	}

	if len(bySeries) >= r.cfg.MaxSeriesPerMetric || r.totalSeries >= r.cfg.MaxTotalSeries {
		r.cardinalityOverflows.Add(1)
		overflowKey := `__overflow__="true"`
		if c, exists := bySeries[overflowKey]; exists {
			return c
		}
		c := &Counter{labels: map[string]string{"__overflow__": "true"}}
		bySeries[overflowKey] = c
		r.totalSeries++
		return c
	}

	sKey := string(keyBytes)
	c := &Counter{labels: pairsToLabelMap(pairs)}
	bySeries[sKey] = c
	r.totalSeries++
	return c
}

// Counter2 retrieves or creates a 2-label dimensional Counter without allocating a Labels map on warm hits.
func (r *MetricsRegistry) Counter2(name, k1, v1, k2, v2 string) *Counter {
	cleanName := sanitizeIdentifier(name)
	if cleanName == "" {
		cleanName = "unnamed_counter"
	}
	var pairStack [2]sanitizedLabelPair
	pairs := pairStack[:0]
	pairs = r.appendSanitizedPair(pairs, k1, v1)
	pairs = r.appendSanitizedPair(pairs, k2, v2)
	pairs = sortAndDedupPairs(pairs)
	var keyStack [256]byte
	keyBytes := appendCanonicalLabelKey(keyStack[:0], pairs)
	return r.counterFromPairs(cleanName, keyBytes, pairs)
}

// Counter3 retrieves or creates a 3-label dimensional Counter without allocating a Labels map on warm hits.
func (r *MetricsRegistry) Counter3(name, k1, v1, k2, v2, k3, v3 string) *Counter {
	cleanName := sanitizeIdentifier(name)
	if cleanName == "" {
		cleanName = "unnamed_counter"
	}
	var pairStack [3]sanitizedLabelPair
	pairs := pairStack[:0]
	pairs = r.appendSanitizedPair(pairs, k1, v1)
	pairs = r.appendSanitizedPair(pairs, k2, v2)
	pairs = r.appendSanitizedPair(pairs, k3, v3)
	pairs = sortAndDedupPairs(pairs)
	var keyStack [256]byte
	keyBytes := appendCanonicalLabelKey(keyStack[:0], pairs)
	return r.counterFromPairs(cleanName, keyBytes, pairs)
}

// Gauge retrieves or creates an unlabeled Gauge, or a dimensional Gauge when labels are provided.
func (r *MetricsRegistry) Gauge(name string, labels ...Labels) *Gauge {
	cleanName := sanitizeIdentifier(name)
	if cleanName == "" {
		cleanName = "unnamed_gauge"
	}
	var rawLabels Labels
	if len(labels) > 0 {
		rawLabels = labels[0]
	}
	if len(rawLabels) <= 8 {
		var pairStack [8]sanitizedLabelPair
		pairs := r.extractSortedPairs(pairStack[:0], rawLabels)
		var keyStack [256]byte
		keyBytes := appendCanonicalLabelKey(keyStack[:0], pairs)
		return r.gaugeFromPairs(cleanName, keyBytes, pairs)
	}
	sKey, cleanLabels := r.canonicalizeLabels(rawLabels)
	return r.gaugeSlow(cleanName, sKey, cleanLabels)
}

func (r *MetricsRegistry) gaugeSlow(cleanName, sKey string, cleanLabels map[string]string) *Gauge {
	r.mu.RLock()
	if bySeries, ok := r.gauges[cleanName]; ok {
		if g, exists := bySeries[sKey]; exists {
			r.mu.RUnlock()
			return g
		}
	}
	r.mu.RUnlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	bySeries, ok := r.gauges[cleanName]
	if !ok {
		bySeries = make(map[string]*Gauge)
		r.gauges[cleanName] = bySeries
	}
	if g, exists := bySeries[sKey]; exists {
		return g
	}

	if len(bySeries) >= r.cfg.MaxSeriesPerMetric || r.totalSeries >= r.cfg.MaxTotalSeries {
		r.cardinalityOverflows.Add(1)
		overflowKey := `__overflow__="true"`
		if g, exists := bySeries[overflowKey]; exists {
			return g
		}
		g := &Gauge{labels: map[string]string{"__overflow__": "true"}}
		bySeries[overflowKey] = g
		r.totalSeries++
		return g
	}

	g := &Gauge{labels: cleanLabels}
	bySeries[sKey] = g
	r.totalSeries++
	return g
}

func (r *MetricsRegistry) gaugeFromPairs(cleanName string, keyBytes []byte, pairs []sanitizedLabelPair) *Gauge {
	r.mu.RLock()
	if bySeries, ok := r.gauges[cleanName]; ok {
		if g, exists := bySeries[string(keyBytes)]; exists {
			r.mu.RUnlock()
			return g
		}
	}
	r.mu.RUnlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	bySeries, ok := r.gauges[cleanName]
	if !ok {
		bySeries = make(map[string]*Gauge)
		r.gauges[cleanName] = bySeries
	}
	if g, exists := bySeries[string(keyBytes)]; exists {
		return g
	}

	if len(bySeries) >= r.cfg.MaxSeriesPerMetric || r.totalSeries >= r.cfg.MaxTotalSeries {
		r.cardinalityOverflows.Add(1)
		overflowKey := `__overflow__="true"`
		if g, exists := bySeries[overflowKey]; exists {
			return g
		}
		g := &Gauge{labels: map[string]string{"__overflow__": "true"}}
		bySeries[overflowKey] = g
		r.totalSeries++
		return g
	}

	sKey := string(keyBytes)
	g := &Gauge{labels: pairsToLabelMap(pairs)}
	bySeries[sKey] = g
	r.totalSeries++
	return g
}

// Gauge1 retrieves or creates a 1-label dimensional Gauge without allocating a Labels map on warm hits.
func (r *MetricsRegistry) Gauge1(name, k1, v1 string) *Gauge {
	cleanName := sanitizeIdentifier(name)
	if cleanName == "" {
		cleanName = "unnamed_gauge"
	}
	var pairStack [1]sanitizedLabelPair
	pairs := r.appendSanitizedPair(pairStack[:0], k1, v1)
	var keyStack [256]byte
	keyBytes := appendCanonicalLabelKey(keyStack[:0], pairs)
	return r.gaugeFromPairs(cleanName, keyBytes, pairs)
}

// Histogram retrieves or creates an unlabeled or dimensional Histogram.
func (r *MetricsRegistry) Histogram(name string, labels Labels, bounds ...float64) *Histogram {
	cleanName := sanitizeIdentifier(name)
	if cleanName == "" {
		cleanName = "unnamed_histogram"
	}
	if len(labels) <= 8 {
		var pairStack [8]sanitizedLabelPair
		pairs := r.extractSortedPairs(pairStack[:0], labels)
		var keyStack [256]byte
		keyBytes := appendCanonicalLabelKey(keyStack[:0], pairs)
		return r.histogramFromPairs(cleanName, keyBytes, pairs, bounds)
	}
	sKey, cleanLabels := r.canonicalizeLabels(labels)
	return r.histogramSlow(cleanName, sKey, cleanLabels, bounds)
}

func (r *MetricsRegistry) histogramSlow(cleanName, sKey string, cleanLabels map[string]string, bounds []float64) *Histogram {
	r.mu.RLock()
	if bySeries, ok := r.histograms[cleanName]; ok {
		if h, exists := bySeries[sKey]; exists {
			r.mu.RUnlock()
			return h
		}
	}
	r.mu.RUnlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	bySeries, ok := r.histograms[cleanName]
	if !ok {
		bySeries = make(map[string]*Histogram)
		r.histograms[cleanName] = bySeries
	}
	if h, exists := bySeries[sKey]; exists {
		return h
	}

	useBounds := bounds
	if len(useBounds) == 0 {
		useBounds = r.cfg.DefaultBuckets
	}

	if len(bySeries) >= r.cfg.MaxSeriesPerMetric || r.totalSeries >= r.cfg.MaxTotalSeries {
		r.cardinalityOverflows.Add(1)
		overflowKey := `__overflow__="true"`
		if h, exists := bySeries[overflowKey]; exists {
			return h
		}
		h := newHistogram(useBounds, map[string]string{"__overflow__": "true"})
		bySeries[overflowKey] = h
		r.totalSeries++
		return h
	}

	h := newHistogram(useBounds, cleanLabels)
	bySeries[sKey] = h
	r.totalSeries++
	return h
}

func (r *MetricsRegistry) histogramFromPairs(cleanName string, keyBytes []byte, pairs []sanitizedLabelPair, bounds []float64) *Histogram {
	r.mu.RLock()
	if bySeries, ok := r.histograms[cleanName]; ok {
		if h, exists := bySeries[string(keyBytes)]; exists {
			r.mu.RUnlock()
			return h
		}
	}
	r.mu.RUnlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	bySeries, ok := r.histograms[cleanName]
	if !ok {
		bySeries = make(map[string]*Histogram)
		r.histograms[cleanName] = bySeries
	}
	if h, exists := bySeries[string(keyBytes)]; exists {
		return h
	}

	useBounds := bounds
	if len(useBounds) == 0 {
		useBounds = r.cfg.DefaultBuckets
	}

	if len(bySeries) >= r.cfg.MaxSeriesPerMetric || r.totalSeries >= r.cfg.MaxTotalSeries {
		r.cardinalityOverflows.Add(1)
		overflowKey := `__overflow__="true"`
		if h, exists := bySeries[overflowKey]; exists {
			return h
		}
		h := newHistogram(useBounds, map[string]string{"__overflow__": "true"})
		bySeries[overflowKey] = h
		r.totalSeries++
		return h
	}

	sKey := string(keyBytes)
	h := newHistogram(useBounds, pairsToLabelMap(pairs))
	bySeries[sKey] = h
	r.totalSeries++
	return h
}

// Histogram2 retrieves or creates a 2-label dimensional Histogram without allocating a Labels map on warm hits.
func (r *MetricsRegistry) Histogram2(name, k1, v1, k2, v2 string, bounds ...float64) *Histogram {
	cleanName := sanitizeIdentifier(name)
	if cleanName == "" {
		cleanName = "unnamed_histogram"
	}
	var pairStack [2]sanitizedLabelPair
	pairs := pairStack[:0]
	pairs = r.appendSanitizedPair(pairs, k1, v1)
	pairs = r.appendSanitizedPair(pairs, k2, v2)
	pairs = sortAndDedupPairs(pairs)
	var keyStack [256]byte
	keyBytes := appendCanonicalLabelKey(keyStack[:0], pairs)
	return r.histogramFromPairs(cleanName, keyBytes, pairs, bounds)
}

// CardinalityOverflowCount returns the total number of metric series acquisitions that were redirected
// to the overflow bucket due to MaxSeriesPerMetric or MaxTotalSeries limits.
func (r *MetricsRegistry) CardinalityOverflowCount() int64 {
	return r.cardinalityOverflows.Load()
}

// Snapshot returns a point-in-time MetricsSnapshot of all counters, gauges, and histograms.
func (r *MetricsRegistry) Snapshot() MetricsSnapshot {
	r.mu.RLock()
	defer r.mu.RUnlock()

	snap := MetricsSnapshot{
		Timestamp:            time.Now().UTC(),
		Counters:             make(map[string]float64, len(r.counters)),
		Gauges:               make(map[string]float64, len(r.gauges)),
		Histograms:           make(map[string]HistogramSnapshot, len(r.histograms)),
		CounterSeries:        make(map[string][]SeriesValue, len(r.counters)),
		GaugeSeries:          make(map[string][]SeriesValue, len(r.gauges)),
		HistogramSeries:      make(map[string][]HistogramSnapshot, len(r.histograms)),
		TotalSeries:          r.totalSeries,
		CardinalityOverflows: r.cardinalityOverflows.Load(),
	}

	for name, bySeries := range r.counters {
		var total float64
		keys := sortedMapKeys(bySeries)
		seriesList := make([]SeriesValue, 0, len(keys))
		for _, k := range keys {
			c := bySeries[k]
			v := c.FloatValue()
			total += v
			seriesList = append(seriesList, SeriesValue{
				Name:   name,
				Labels: c.Labels(),
				Value:  v,
			})
		}
		snap.Counters[name] = total
		snap.CounterSeries[name] = seriesList
	}

	for name, bySeries := range r.gauges {
		keys := sortedMapKeys(bySeries)
		seriesList := make([]SeriesValue, 0, len(keys))
		var primary float64
		for i, k := range keys {
			g := bySeries[k]
			v := g.FloatValue()
			if i == 0 || k == "" {
				primary = v
			}
			seriesList = append(seriesList, SeriesValue{
				Name:   name,
				Labels: g.Labels(),
				Value:  v,
			})
		}
		snap.Gauges[name] = primary
		snap.GaugeSeries[name] = seriesList
	}

	for name, bySeries := range r.histograms {
		keys := sortedMapKeys(bySeries)
		seriesList := make([]HistogramSnapshot, 0, len(keys))
		for i, k := range keys {
			hs := bySeries[k].Snapshot()
			if i == 0 || k == "" {
				snap.Histograms[name] = hs
			}
			seriesList = append(seriesList, hs)
		}
		snap.HistogramSeries[name] = seriesList
	}

	return snap
}

// PrometheusText renders all metrics in Prometheus / OpenMetrics 0.0.4 text exposition format.
func (r *MetricsRegistry) PrometheusText() string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var sb strings.Builder

	counterNames := sortedMapKeys(r.counters)
	for _, name := range counterNames {
		if h, ok := r.help[name]; ok && h != "" {
			fmt.Fprintf(&sb, "# HELP %s %s\n", name, escapePromHelp(h))
		}
		fmt.Fprintf(&sb, "# TYPE %s counter\n", name)
		bySeries := r.counters[name]
		for _, sKey := range sortedMapKeys(bySeries) {
			c := bySeries[sKey]
			if sKey == "" {
				fmt.Fprintf(&sb, "%s %s\n", name, formatPromFloat(c.FloatValue()))
			} else {
				fmt.Fprintf(&sb, "%s{%s} %s\n", name, sKey, formatPromFloat(c.FloatValue()))
			}
		}
	}

	gaugeNames := sortedMapKeys(r.gauges)
	for _, name := range gaugeNames {
		if h, ok := r.help[name]; ok && h != "" {
			fmt.Fprintf(&sb, "# HELP %s %s\n", name, escapePromHelp(h))
		}
		fmt.Fprintf(&sb, "# TYPE %s gauge\n", name)
		bySeries := r.gauges[name]
		for _, sKey := range sortedMapKeys(bySeries) {
			g := bySeries[sKey]
			if sKey == "" {
				fmt.Fprintf(&sb, "%s %s\n", name, formatPromFloat(g.FloatValue()))
			} else {
				fmt.Fprintf(&sb, "%s{%s} %s\n", name, sKey, formatPromFloat(g.FloatValue()))
			}
		}
	}

	histNames := sortedMapKeys(r.histograms)
	for _, name := range histNames {
		if h, ok := r.help[name]; ok && h != "" {
			fmt.Fprintf(&sb, "# HELP %s %s\n", name, escapePromHelp(h))
		}
		fmt.Fprintf(&sb, "# TYPE %s histogram\n", name)
		bySeries := r.histograms[name]
		for _, sKey := range sortedMapKeys(bySeries) {
			h := bySeries[sKey]
			h.mu.Lock()
			var cumulative int64
			for i, b := range h.bounds {
				cumulative += h.buckets[i]
				leStr := strconv.FormatFloat(b, 'f', -1, 64)
				if sKey == "" {
					fmt.Fprintf(&sb, "%s_bucket{le=%q} %d\n", name, leStr, cumulative)
				} else {
					fmt.Fprintf(&sb, "%s_bucket{%s,le=%q} %d\n", name, sKey, leStr, cumulative)
				}
			}
			cumulative += h.buckets[len(h.bounds)]
			if sKey == "" {
				fmt.Fprintf(&sb, "%s_bucket{le=\"+Inf\"} %d\n", name, cumulative)
				fmt.Fprintf(&sb, "%s_sum %s\n", name, formatPromFloat(h.sum))
				fmt.Fprintf(&sb, "%s_count %d\n", name, h.count)
			} else {
				fmt.Fprintf(&sb, "%s_bucket{%s,le=\"+Inf\"} %d\n", name, sKey, cumulative)
				fmt.Fprintf(&sb, "%s_sum{%s} %s\n", name, sKey, formatPromFloat(h.sum))
				fmt.Fprintf(&sb, "%s_count{%s} %d\n", name, sKey, h.count)
			}
			h.mu.Unlock()
		}
	}

	fmt.Fprintf(&sb, "# TYPE monitor_cardinality_overflow_total counter\nmonitor_cardinality_overflow_total %d\n", r.cardinalityOverflows.Load())
	return sb.String()
}

// Handler returns an http.Handler serving Prometheus text exposition when requested via
// `?format=prometheus` or `Accept: text/plain`, and JSON MetricsSnapshot otherwise.
func (r *MetricsRegistry) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		accept := req.Header.Get("Accept")
		if req.URL.Query().Get("format") == "prometheus" || strings.Contains(accept, "text/plain") || strings.Contains(accept, "application/openmetrics-text") {
			w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
			_, _ = io.WriteString(w, r.PrometheusText())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(r.Snapshot())
	})
}

type sanitizedLabelPair struct {
	cleanKey string
	val      string
}

func (r *MetricsRegistry) appendSanitizedPair(dst []sanitizedLabelPair, rawKey, rawVal string) []sanitizedLabelPair {
	cleanKey := sanitizeIdentifier(rawKey)
	if cleanKey == "" {
		return dst
	}
	val := rawVal
	if IsSensitiveKey(rawKey, r.cfg.ExtraSensitiveKeys...) || looksLikeSecretValue(val) {
		val = RedactedMask
	} else if len(val) > 256 {
		val = val[:256]
	}
	return append(dst, sanitizedLabelPair{cleanKey: cleanKey, val: val})
}

func appendSanitizedPairDefault(dst []sanitizedLabelPair, rawKey, rawVal string) []sanitizedLabelPair {
	cleanKey := sanitizeIdentifier(rawKey)
	if cleanKey == "" {
		return dst
	}
	val := rawVal
	if IsSensitiveKey(rawKey) || looksLikeSecretValue(val) {
		val = RedactedMask
	} else if len(val) > 256 {
		val = val[:256]
	}
	return append(dst, sanitizedLabelPair{cleanKey: cleanKey, val: val})
}

func sortAndDedupPairs(pairs []sanitizedLabelPair) []sanitizedLabelPair {
	n := len(pairs)
	if n <= 1 {
		return pairs
	}
	for i := 1; i < n; i++ {
		cur := pairs[i]
		j := i - 1
		for j >= 0 && pairs[j].cleanKey > cur.cleanKey {
			pairs[j+1] = pairs[j]
			j--
		}
		pairs[j+1] = cur
	}
	w := 0
	for i := 0; i < n; i++ {
		if w > 0 && pairs[w-1].cleanKey == pairs[i].cleanKey {
			pairs[w-1] = pairs[i]
		} else {
			pairs[w] = pairs[i]
			w++
		}
	}
	return pairs[:w]
}

func (r *MetricsRegistry) extractSortedPairs(dst []sanitizedLabelPair, raw Labels) []sanitizedLabelPair {
	for k, v := range raw {
		dst = r.appendSanitizedPair(dst, k, v)
	}
	return sortAndDedupPairs(dst)
}

func extractSortedPairsDefault(dst []sanitizedLabelPair, raw Labels) []sanitizedLabelPair {
	for k, v := range raw {
		dst = appendSanitizedPairDefault(dst, k, v)
	}
	return sortAndDedupPairs(dst)
}

func appendEscapedPromValue(dst []byte, v string) []byte {
	for i := 0; i < len(v); i++ {
		switch v[i] {
		case '\\':
			dst = append(dst, '\\', '\\')
		case '"':
			dst = append(dst, '\\', '"')
		case '\n':
			dst = append(dst, '\\', 'n')
		default:
			dst = append(dst, v[i])
		}
	}
	return dst
}

func appendCanonicalLabelKey(dst []byte, pairs []sanitizedLabelPair) []byte {
	for i := range pairs {
		if i > 0 {
			dst = append(dst, ',')
		}
		dst = append(dst, pairs[i].cleanKey...)
		dst = append(dst, '=', '"')
		dst = appendEscapedPromValue(dst, pairs[i].val)
		dst = append(dst, '"')
	}
	return dst
}

func pairsToLabelMap(pairs []sanitizedLabelPair) map[string]string {
	if len(pairs) == 0 {
		return nil
	}
	m := make(map[string]string, len(pairs))
	for i := range pairs {
		m[pairs[i].cleanKey] = pairs[i].val
	}
	return m
}

func (r *MetricsRegistry) canonicalizeLabels(raw Labels) (string, map[string]string) {
	if len(raw) == 0 {
		return "", nil
	}
	redacted := RedactMap(raw, r.cfg.ExtraSensitiveKeys...)
	if len(redacted) == 0 {
		return "", nil
	}
	keys := make([]string, 0, len(redacted))
	for k := range redacted {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var sb strings.Builder
	for i, k := range keys {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(k)
		sb.WriteString(`="`)
		sb.WriteString(escapePromLabelValue(redacted[k]))
		sb.WriteByte('"')
	}
	return sb.String(), redacted
}

func sanitizeIdentifier(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	clean := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || (i > 0 && c >= '0' && c <= '9') {
			continue
		}
		clean = false
		break
	}
	if clean {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_':
			b.WriteByte(c)
		case c >= '0' && c <= '9':
			if b.Len() == 0 {
				b.WriteByte('_')
			}
			b.WriteByte(c)
		case c == '.' || c == '-' || c == '/' || c == ':':
			b.WriteByte('_')
		}
	}
	return b.String()
}

var (
	promLabelReplacer = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	promHelpReplacer  = strings.NewReplacer(`\`, `\\`, "\n", `\n`)
)

func escapePromLabelValue(v string) string {
	if !strings.ContainsAny(v, "\\\"\n") {
		return v
	}
	return promLabelReplacer.Replace(v)
}

func escapePromHelp(v string) string {
	if !strings.ContainsAny(v, "\\\n") {
		return v
	}
	return promHelpReplacer.Replace(v)
}

func formatPromFloat(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func cloneStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
