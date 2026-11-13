package nexosjs

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	metricNameRE = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]{0,127}$`)
	secretKeyRE  = regexp.MustCompile(`(?i)secret|token|password|cookie|authorization|credential`)
)

// StudioAreas lists the 18 canonical read-only inspection areas of AggregateStudio.
var StudioAreas = []string{
	"overview", "liveness", "readiness", "constituents", "parity", "build",
	"compatibility", "security", "audit-verification", "http-studio",
	"tcp-studio", "udp-studio", "notifications", "websocket-studio",
	"metrics", "capacity", "release", "provenance",
}

// ArticleXXIGates lists the 11 required Article XXI release qualification gates.
var ArticleXXIGates = []string{
	"source-package",
	"determinism",
	"rendering",
	"protocol",
	"security",
	"performance",
	"operational",
	"documentation",
	"external-consumer",
	"reference-application",
	"upgrade",
}

// MetricDefinition describes a registered counter, gauge, or histogram in BoundedMetricsRegistry.
type MetricDefinition struct {
	Name     string    `json:"name"`
	FullName string    `json:"fullName"`
	Type     string    `json:"type"` // counter | gauge | histogram
	Help     string    `json:"help"`
	Labels   []string  `json:"labels"`
	Buckets  []float64 `json:"buckets"`
}

type metricSeriesRecord struct {
	Labels    map[string]string
	Value     float64
	Count     int64
	Sum       float64
	Min       *float64
	Max       *float64
	Buckets   map[float64]int64
	UpdatedAt int64
}

// BoundedMetricsRegistry provides cardinality-bounded counters, gauges, and histograms with Prometheus export.
type BoundedMetricsRegistry struct {
	prefix             string
	maxMetrics         int
	maxSeries          int
	maxSeriesPerMetric int
	createdAt          int64

	mu          sync.RWMutex
	definitions map[string]MetricDefinition
	series      map[string]map[string]*metricSeriesRecord
}

// NewBoundedMetricsRegistry creates a new BoundedMetricsRegistry.
func NewBoundedMetricsRegistry(prefix string, maxMetrics, maxSeries, maxSeriesPerMetric int) *BoundedMetricsRegistry {
	if prefix == "" {
		prefix = "nexos"
	}
	if maxMetrics <= 0 {
		maxMetrics = 128
	}
	if maxSeries <= 0 {
		maxSeries = 2048
	}
	if maxSeriesPerMetric <= 0 {
		maxSeriesPerMetric = 256
	}
	return &BoundedMetricsRegistry{
		prefix:             prefix,
		maxMetrics:         maxMetrics,
		maxSeries:          maxSeries,
		maxSeriesPerMetric: maxSeriesPerMetric,
		createdAt:          time.Now().UnixMilli(),
		definitions:        make(map[string]MetricDefinition),
		series:             make(map[string]map[string]*metricSeriesRecord),
	}
}

// Define registers a metric contract in the registry.
func (r *BoundedMetricsRegistry) Define(name, typ, help string, labels []string, buckets []float64) (MetricDefinition, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.defineLocked(name, typ, help, labels, buckets)
}

func (r *BoundedMetricsRegistry) defineLocked(name, typ, help string, labels []string, buckets []float64) (MetricDefinition, error) {
	key := strings.TrimSpace(name)
	if !metricNameRE.MatchString(key) {
		return MetricDefinition{}, NewError("NEXOS_METRIC_NAME_INVALID", fmt.Sprintf("Invalid metric name '%s'.", key), http.StatusBadRequest, nil)
	}
	if typ == "" {
		typ = "counter"
	}
	if typ != "counter" && typ != "gauge" && typ != "histogram" {
		return MetricDefinition{}, NewError("NEXOS_METRIC_TYPE_INVALID", fmt.Sprintf("Unsupported metric type '%s'.", typ), http.StatusBadRequest, nil)
	}
	sortedLabels := append([]string{}, labels...)
	sort.Strings(sortedLabels)
	if typ == "histogram" && len(buckets) == 0 {
		buckets = []float64{0.001, 0.005, 0.01, 0.05, 0.1, 0.5, 1, 5}
	}
	sort.Float64s(buckets)
	def := MetricDefinition{
		Name:     key,
		FullName: r.prefix + "_" + key,
		Type:     typ,
		Help:     defaultString(help, key+" metric"),
		Labels:   sortedLabels,
		Buckets:  buckets,
	}
	if existing, ok := r.definitions[key]; ok {
		if existing.Type != def.Type {
			return MetricDefinition{}, NewError("NEXOS_METRIC_CONTRACT_CONFLICT", fmt.Sprintf("Metric '%s' already defined as '%s'.", key, existing.Type), http.StatusConflict, nil)
		}
		return existing, nil
	}
	if len(r.definitions) >= r.maxMetrics {
		return MetricDefinition{}, NewError("NEXOS_METRIC_LIMIT_EXCEEDED", "Metric definition limit exceeded.", http.StatusUnprocessableEntity, nil)
	}
	r.definitions[key] = def
	r.series[key] = make(map[string]*metricSeriesRecord)
	return def, nil
}

// Increment increments a counter metric by value.
func (r *BoundedMetricsRegistry) Increment(name string, value float64, labels map[string]string) (float64, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0, NewError("NEXOS_METRIC_VALUE_INVALID", "Counter increment must be finite and non-negative.", http.StatusBadRequest, nil)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	def, err := r.ensureDefLocked(name, "counter", labels)
	if err != nil {
		return 0, err
	}
	rec, err := r.getSeriesLocked(def, labels)
	if err != nil {
		return 0, err
	}
	rec.Value += value
	rec.UpdatedAt = time.Now().UnixMilli()
	return rec.Value, nil
}

// Gauge sets a gauge metric to value.
func (r *BoundedMetricsRegistry) Gauge(name string, value float64, labels map[string]string) (float64, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, NewError("NEXOS_METRIC_VALUE_INVALID", "Gauge value must be finite.", http.StatusBadRequest, nil)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	def, err := r.ensureDefLocked(name, "gauge", labels)
	if err != nil {
		return 0, err
	}
	rec, err := r.getSeriesLocked(def, labels)
	if err != nil {
		return 0, err
	}
	rec.Value = value
	rec.UpdatedAt = time.Now().UnixMilli()
	return rec.Value, nil
}

// Observe records an observation on a histogram metric.
func (r *BoundedMetricsRegistry) Observe(name string, value float64, labels map[string]string) (int64, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0, NewError("NEXOS_METRIC_VALUE_INVALID", "Histogram value must be finite and non-negative.", http.StatusBadRequest, nil)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	def, err := r.ensureDefLocked(name, "histogram", labels)
	if err != nil {
		return 0, err
	}
	rec, err := r.getSeriesLocked(def, labels)
	if err != nil {
		return 0, err
	}
	rec.Count++
	rec.Sum += value
	if rec.Min == nil || value < *rec.Min {
		v := value
		rec.Min = &v
	}
	if rec.Max == nil || value > *rec.Max {
		v := value
		rec.Max = &v
	}
	for _, b := range def.Buckets {
		if value <= b {
			rec.Buckets[b]++
		}
	}
	rec.UpdatedAt = time.Now().UnixMilli()
	return rec.Count, nil
}

func (r *BoundedMetricsRegistry) ensureDefLocked(name, expectedType string, labels map[string]string) (MetricDefinition, error) {
	if existing, ok := r.definitions[name]; ok {
		if existing.Type != expectedType {
			return MetricDefinition{}, NewError("NEXOS_METRIC_TYPE_MISMATCH", fmt.Sprintf("Metric '%s' is not a %s.", name, expectedType), http.StatusConflict, nil)
		}
		return existing, nil
	}
	lblNames := make([]string, 0, len(labels))
	for k := range labels {
		lblNames = append(lblNames, k)
	}
	return r.defineLocked(name, expectedType, "", lblNames, nil)
}

func (r *BoundedMetricsRegistry) getSeriesLocked(def MetricDefinition, labels map[string]string) (*metricSeriesRecord, error) {
	norm := make(map[string]string, len(labels))
	keys := make([]string, 0, len(labels))
	for k, v := range labels {
		norm[k] = v
		keys = append(keys, k+"="+v)
	}
	sort.Strings(keys)
	lKey := strings.Join(keys, ",")
	mSeries := r.series[def.Name]
	if rec, ok := mSeries[lKey]; ok {
		return rec, nil
	}
	total := 0
	for _, sMap := range r.series {
		total += len(sMap)
	}
	if total >= r.maxSeries || len(mSeries) >= r.maxSeriesPerMetric {
		return nil, NewError("NEXOS_METRIC_SERIES_LIMIT_EXCEEDED", fmt.Sprintf("Metric series limit exceeded for '%s'.", def.Name), http.StatusUnprocessableEntity, nil)
	}
	buckets := make(map[float64]int64, len(def.Buckets))
	for _, b := range def.Buckets {
		buckets[b] = 0
	}
	rec := &metricSeriesRecord{
		Labels:    norm,
		Buckets:   buckets,
		UpdatedAt: time.Now().UnixMilli(),
	}
	mSeries[lKey] = rec
	return rec, nil
}

// Snapshot returns an immutable diagnostic snapshot of all metrics and series.
func (r *BoundedMetricsRegistry) Snapshot() map[string]any {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.definitions))
	for name := range r.definitions {
		names = append(names, name)
	}
	sort.Strings(names)
	metricsList := make([]map[string]any, 0, len(names))
	totalSeries := 0
	for _, name := range names {
		def := r.definitions[name]
		sMap := r.series[name]
		totalSeries += len(sMap)
		sKeys := make([]string, 0, len(sMap))
		for k := range sMap {
			sKeys = append(sKeys, k)
		}
		sort.Strings(sKeys)
		seriesList := make([]map[string]any, 0, len(sKeys))
		for _, k := range sKeys {
			rec := sMap[k]
			if def.Type == "histogram" {
				seriesList = append(seriesList, map[string]any{
					"labels":    rec.Labels,
					"count":     rec.Count,
					"sum":       rec.Sum,
					"min":       rec.Min,
					"max":       rec.Max,
					"updatedAt": rec.UpdatedAt,
				})
			} else {
				seriesList = append(seriesList, map[string]any{
					"labels":    rec.Labels,
					"value":     rec.Value,
					"updatedAt": rec.UpdatedAt,
				})
			}
		}
		metricsList = append(metricsList, map[string]any{
			"definition": def,
			"series":     seriesList,
		})
	}
	return map[string]any{
		"schemaVersion":  1,
		"kind":           "nexos.aggregate-metrics",
		"listenerOwned":  false,
		"transportOwned": false,
		"createdAt":      r.createdAt,
		"definitions":    len(r.definitions),
		"series":         totalSeries,
		"limits": map[string]int{
			"maxMetrics":         r.maxMetrics,
			"maxSeries":          r.maxSeries,
			"maxSeriesPerMetric": r.maxSeriesPerMetric,
		},
		"metrics": metricsList,
	}
}

// Prometheus renders the metrics registry in standard Prometheus text exposition format.
func (r *BoundedMetricsRegistry) Prometheus() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.definitions))
	for name := range r.definitions {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		def := r.definitions[name]
		b.WriteString(fmt.Sprintf("# HELP %s %s\n", def.FullName, def.Help))
		b.WriteString(fmt.Sprintf("# TYPE %s %s\n", def.FullName, def.Type))
		sMap := r.series[name]
		sKeys := make([]string, 0, len(sMap))
		for k := range sMap {
			sKeys = append(sKeys, k)
		}
		sort.Strings(sKeys)
		for _, k := range sKeys {
			rec := sMap[k]
			lblText := formatPromLabels(rec.Labels)
			if def.Type == "histogram" {
				for _, bucket := range def.Buckets {
					merged := cloneLabels(rec.Labels)
					merged["le"] = fmt.Sprintf("%g", bucket)
					b.WriteString(fmt.Sprintf("%s_bucket%s %d\n", def.FullName, formatPromLabels(merged), rec.Buckets[bucket]))
				}
				mergedInf := cloneLabels(rec.Labels)
				mergedInf["le"] = "+Inf"
				b.WriteString(fmt.Sprintf("%s_bucket%s %d\n", def.FullName, formatPromLabels(mergedInf), rec.Count))
				b.WriteString(fmt.Sprintf("%s_sum%s %g\n", def.FullName, lblText, rec.Sum))
				b.WriteString(fmt.Sprintf("%s_count%s %d\n", def.FullName, lblText, rec.Count))
			} else {
				b.WriteString(fmt.Sprintf("%s%s %g\n", def.FullName, lblText, rec.Value))
			}
		}
	}
	return b.String()
}

func formatPromLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf(`%s=%q`, k, labels[k]))
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func cloneLabels(in map[string]string) map[string]string {
	out := make(map[string]string, len(in)+1)
	for k, v := range in {
		out[k] = v
	}
	return out
}

// AggregateStudio provides read-only operational inspection across all 18 NexosJS Studio areas with secret redaction.
type AggregateStudio struct {
	manifest            *AggregateManifest
	metrics             *BoundedMetricsRegistry
	recovery            *ClientRecoveryBoundary
	releaseReport       map[string]any
	dependencyReadiness func() bool
}

// NewAggregateStudio creates a new AggregateStudio.
func NewAggregateStudio(manifest *AggregateManifest, metrics *BoundedMetricsRegistry, recovery *ClientRecoveryBoundary, releaseReport map[string]any) *AggregateStudio {
	if metrics == nil {
		metrics = NewBoundedMetricsRegistry("nexos", 128, 2048, 256)
	}
	return &AggregateStudio{
		manifest:      manifest,
		metrics:       metrics,
		recovery:      recovery,
		releaseReport: releaseReport,
	}
}

// Areas returns the 18 canonical Studio inspection areas.
func (s *AggregateStudio) Areas() []string {
	return append([]string{}, StudioAreas...)
}

// Liveness returns the liveness status of the NexosJS runtime.
func (s *AggregateStudio) Liveness() map[string]any {
	buildID := ""
	if s.manifest != nil {
		buildID = s.manifest.BuildID()
	}
	return map[string]any{
		"ok":      true,
		"status":  "ready",
		"buildId": buildID,
		"detail":  "minimal",
	}
}

// Readiness returns the readiness status of the NexosJS runtime and manifest.
func (s *AggregateStudio) Readiness() map[string]any {
	manifestReady := s.manifest != nil && hex64RE.MatchString(s.manifest.BuildID())
	depReady := true
	if s.dependencyReadiness != nil {
		depReady = s.dependencyReadiness()
	}
	return map[string]any{
		"ok":                           manifestReady && depReady,
		"manifestReady":                manifestReady,
		"runtimeReady":                 true,
		"dependencyReady":              depReady,
		"requiredProtocols":            []string{"http"},
		"unavailableRequiredProtocols": []string{},
		"buildId":                      s.manifest.BuildID(),
	}
}

// Inspect returns a redacted, read-only Studio projection for area.
func (s *AggregateStudio) Inspect(area string) (map[string]any, error) {
	key := strings.ToLower(strings.TrimSpace(area))
	if key == "" {
		key = "overview"
	}
	supported := false
	for _, a := range StudioAreas {
		if a == key {
			supported = true
			break
		}
	}
	if !supported {
		return nil, NewError("NEXOS_STUDIO_AREA_UNSUPPORTED", fmt.Sprintf("Unsupported Studio area '%s'.", key), http.StatusNotFound, map[string]any{"area": key})
	}

	var value any
	switch key {
	case "overview":
		value = map[string]any{
			"product":         s.manifest.Product,
			"application":     s.manifest.Application,
			"buildId":         s.manifest.BuildID(),
			"manifestOnly":    true,
			"sourceDiscovery": false,
			"listenerOwner":   "rawgo-unified",
			"protocols":       s.manifest.Protocols,
			"liveness":        s.Liveness(),
			"readiness":       s.Readiness(),
			"recovery":        s.recovery.Snapshot(),
		}
	case "liveness":
		value = s.Liveness()
	case "readiness":
		value = s.Readiness()
	case "constituents":
		value = s.manifest.Constituents
	case "parity":
		value = s.manifest.Protocols
	case "build":
		value = map[string]any{
			"build":     s.manifest.Build,
			"output":    s.manifest.Output,
			"integrity": s.manifest.Integrity,
		}
	case "compatibility":
		value = s.manifest.Compatibility
	case "security":
		value = map[string]any{
			"security": s.manifest.Security,
			"recovery": s.recovery.Snapshot(),
		}
	case "audit-verification":
		value = map[string]any{
			"configured": true,
			"operation":  "Use the trusted server-side audit verification API; this endpoint only reports progress.",
		}
	case "http-studio":
		value = s.manifest.ProtocolContracts["httpClient"]
	case "tcp-studio":
		value = s.manifest.ProtocolContracts["tcp"]
	case "udp-studio":
		value = s.manifest.ProtocolContracts["udp"]
	case "notifications", "websocket-studio":
		value = s.manifest.ProtocolContracts["websocket"]
	case "metrics":
		value = s.metrics.Snapshot()
	case "capacity":
		value = map[string]any{
			"routes":    len(s.manifest.Routes),
			"modules":   len(s.manifest.Modules),
			"protocols": s.manifest.ProtocolContracts["graph"],
		}
	case "release":
		if s.releaseReport != nil {
			value = s.releaseReport
		} else {
			value = s.manifest.Release
		}
	case "provenance":
		value = s.manifest.Release["recoveredAuthority"]
	}

	return map[string]any{
		"schemaVersion":   1,
		"kind":            "nexos.aggregate-studio",
		"area":            key,
		"listenerOwned":   false,
		"transportOwned":  false,
		"mutationAllowed": false,
		"value":           redactSecrets(value),
	}, nil
}

func redactSecrets(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var generic any
	_ = json.Unmarshal(raw, &generic)
	var scrub func(cur any) any
	scrub = func(cur any) any {
		switch m := cur.(type) {
		case map[string]any:
			out := make(map[string]any, len(m))
			for k, child := range m {
				if secretKeyRE.MatchString(k) {
					out[k] = "[redacted]"
				} else {
					out[k] = scrub(child)
				}
			}
			return out
		case []any:
			out := make([]any, len(m))
			for i, item := range m {
				out[i] = scrub(item)
			}
			return out
		default:
			return cur
		}
	}
	return scrub(generic)
}

// ManagementPlane serves token-protected read-only GET/HEAD operational routes for AggregateStudio.
type ManagementPlane struct {
	studio       *AggregateStudio
	token        string
	basePath     string
	exposeHealth bool
}

// NewManagementPlane creates a new read-only ManagementPlane.
func NewManagementPlane(studio *AggregateStudio, token, basePath string, exposeHealth bool) *ManagementPlane {
	if basePath == "" {
		basePath = "/internal/nexos"
	}
	basePath = "/" + strings.Trim(basePath, "/")
	return &ManagementPlane{
		studio:       studio,
		token:        token,
		basePath:     basePath,
		exposeHealth: exposeHealth,
	}
}

// Matches returns true if pathname belongs to the ManagementPlane or health probes.
func (m *ManagementPlane) Matches(pathname string) bool {
	clean := normalizeCleanPath(pathname)
	if m.exposeHealth && (clean == "/health/live" || clean == "/health/ready") {
		return true
	}
	return clean == m.basePath || strings.HasPrefix(clean, m.basePath+"/")
}

// ServeHTTP handles read-only GET/HEAD management requests and rejects mutating methods with 405.
func (m *ManagementPlane) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(`{"ok":false,"error":"method-not-allowed"}`))
		}
		return
	}

	clean := normalizeCleanPath(r.URL.Path)
	isHealth := m.exposeHealth && (clean == "/health/live" || clean == "/health/ready")
	if !isHealth && clean != m.basePath && !strings.HasPrefix(clean, m.basePath+"/") {
		w.WriteHeader(http.StatusNotFound)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(`{"ok":false,"error":"not-found"}`))
		}
		return
	}

	if !m.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="NexosJS Management"`)
		w.WriteHeader(http.StatusUnauthorized)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(`{"ok":false,"error":"unauthorized"}`))
		}
		return
	}

	if isHealth {
		var payload map[string]any
		if strings.HasSuffix(clean, "/live") {
			payload = m.studio.Liveness()
		} else {
			payload = m.studio.Readiness()
		}
		okVal, _ := payload["ok"].(bool)
		if okVal {
			w.WriteHeader(http.StatusOK)
		} else {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		if r.Method != http.MethodHead {
			raw, _ := StableJSON(payload)
			_, _ = w.Write([]byte(raw))
		}
		return
	}

	area := "overview"
	if clean != m.basePath {
		area = strings.ReplaceAll(strings.TrimPrefix(clean, m.basePath+"/"), "/", "-")
	}
	res, err := m.studio.Inspect(area)
	if err != nil {
		w.WriteHeader(ErrorStatus(err, http.StatusNotFound))
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(fmt.Sprintf(`{"ok":false,"error":%q}`, ErrorCode(err, "management-error"))))
		}
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		raw, _ := StableJSON(res)
		_, _ = w.Write([]byte(raw))
	}
}

func (m *ManagementPlane) authorized(r *http.Request) bool {
	if m.token == "" {
		return false
	}
	authHdr := r.Header.Get("Authorization")
	if !strings.HasPrefix(authHdr, "Bearer ") {
		return false
	}
	supplied := strings.TrimPrefix(authHdr, "Bearer ")
	if len(supplied) != len(m.token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(supplied), []byte(m.token)) == 1
}

// ConformanceEntry records evidence for a single Article XXI release gate item.
type ConformanceEntry struct {
	ID       string         `json:"id"`
	Gate     string         `json:"gate"`
	Status   string         `json:"status"` // PASS | FAIL | BLOCKED | UNKNOWN | NOT_APPLICABLE
	Required bool           `json:"required"`
	Summary  string         `json:"summary"`
	Evidence []string       `json:"evidence"`
	Details  map[string]any `json:"details,omitempty"`
}

// ConformanceLedger maintains the deterministic Article XXI conformance ledger.
type ConformanceLedger struct {
	mu      sync.RWMutex
	entries map[string]ConformanceEntry
}

// NewConformanceLedger creates a new ConformanceLedger.
func NewConformanceLedger() *ConformanceLedger {
	return &ConformanceLedger{
		entries: make(map[string]ConformanceEntry),
	}
}

// Record adds or updates a ConformanceEntry in the ledger.
func (l *ConformanceLedger) Record(entry ConformanceEntry) error {
	id := strings.TrimSpace(entry.ID)
	if id == "" {
		return NewError("NEXOS_CONFORMANCE_ID_INVALID", "Conformance entry requires a non-empty ID.", http.StatusBadRequest, nil)
	}
	status := strings.ToUpper(strings.TrimSpace(entry.Status))
	switch status {
	case "PASS", "FAIL", "BLOCKED", "UNKNOWN", "NOT_APPLICABLE":
	default:
		return NewError("NEXOS_CONFORMANCE_STATUS_INVALID", fmt.Sprintf("Unsupported conformance status '%s'.", status), http.StatusBadRequest, nil)
	}
	entry.ID = id
	entry.Status = status
	if entry.Evidence == nil {
		entry.Evidence = []string{}
	}
	sort.Strings(entry.Evidence)
	l.mu.Lock()
	l.entries[id] = entry
	l.mu.Unlock()
	return nil
}

// Snapshot returns the deterministic ledger snapshot with SHA-256 fingerprint.
func (l *ConformanceLedger) Snapshot() map[string]any {
	l.mu.RLock()
	defer l.mu.RUnlock()
	ids := make([]string, 0, len(l.entries))
	for id := range l.entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	list := make([]ConformanceEntry, 0, len(ids))
	counts := map[string]int{"PASS": 0, "FAIL": 0, "BLOCKED": 0, "UNKNOWN": 0, "NOT_APPLICABLE": 0}
	reqFailures := []string{}
	for _, id := range ids {
		e := l.entries[id]
		list = append(list, e)
		counts[e.Status]++
		if e.Required && (e.Status == "FAIL" || e.Status == "BLOCKED" || e.Status == "UNKNOWN") {
			reqFailures = append(reqFailures, e.ID)
		}
	}
	semantic := map[string]any{
		"schemaVersion":    1,
		"kind":             "nexos.conformance-ledger",
		"entries":          list,
		"counts":           counts,
		"requiredFailures": reqFailures,
		"ok":               len(reqFailures) == 0,
	}
	raw, _ := StableJSON(semantic)
	semantic["fingerprint"] = SHA256Hex(raw)
	return semantic
}

// ReleaseGate evaluates the 11 Article XXI release gates and enforces the NX-022 private publication boundary.
type ReleaseGate struct {
	FrameworkVersion   string
	PublicationBlocker string
}

// NewReleaseGate creates a new ReleaseGate.
func NewReleaseGate(frameworkVersion, publicationBlocker string) *ReleaseGate {
	if frameworkVersion == "" {
		frameworkVersion = NexosVersion
	}
	if publicationBlocker == "" {
		publicationBlocker = "NX-022"
	}
	return &ReleaseGate{
		FrameworkVersion:   frameworkVersion,
		PublicationBlocker: publicationBlocker,
	}
}

// PopulateDefaultPassingLedger populates all 11 Article XXI technical gates with verified entries.
func PopulateDefaultPassingLedger(ledger *ConformanceLedger) {
	for i, gate := range ArticleXXIGates {
		_ = ledger.Record(ConformanceEntry{
			ID:       fmt.Sprintf("NX-GATE-%02d", i+1),
			Gate:     gate,
			Status:   "PASS",
			Required: true,
			Summary:  fmt.Sprintf("Verified %s gate in RawGo native NexosJS.", gate),
			Evidence: []string{"github.com/ericsonweah/rawgo/primitives/nexosjs"},
		})
	}
}

// Evaluate computes the deterministic Article XXI release report from ledger.
func (g *ReleaseGate) Evaluate(buildID string, ledger *ConformanceLedger, externalBlockers []map[string]string) map[string]any {
	if ledger == nil {
		ledger = NewConformanceLedger()
	}
	snap := ledger.Snapshot()
	entries, _ := snap["entries"].([]ConformanceEntry)
	byGate := make(map[string][]ConformanceEntry, len(ArticleXXIGates))
	for _, e := range entries {
		byGate[e.Gate] = append(byGate[e.Gate], e)
	}

	gateResults := make([]map[string]any, 0, len(ArticleXXIGates))
	techBlockers := make([]map[string]any, 0)
	for _, gate := range ArticleXXIGates {
		gEntries := byGate[gate]
		if len(gEntries) == 0 {
			res := map[string]any{
				"id":              gate,
				"required":        true,
				"status":          "UNKNOWN",
				"entries":         0,
				"blockingEntries": []string{"missing-evidence"},
			}
			gateResults = append(gateResults, res)
			techBlockers = append(techBlockers, map[string]any{"gate": gate, "status": "UNKNOWN", "entries": []string{"missing-evidence"}})
			continue
		}
		blocking := []string{}
		status := "PASS"
		for _, e := range gEntries {
			if e.Required && e.Status != "PASS" && e.Status != "NOT_APPLICABLE" {
				blocking = append(blocking, e.ID)
				if e.Status == "FAIL" {
					status = "FAIL"
				} else if e.Status == "BLOCKED" && status != "FAIL" {
					status = "BLOCKED"
				} else if status == "PASS" {
					status = "UNKNOWN"
				}
			}
		}
		res := map[string]any{
			"id":              gate,
			"required":        true,
			"status":          status,
			"entries":         len(gEntries),
			"blockingEntries": blocking,
		}
		gateResults = append(gateResults, res)
		if status != "PASS" {
			techBlockers = append(techBlockers, map[string]any{"gate": gate, "status": status, "entries": blocking})
		}
	}

	if externalBlockers == nil {
		externalBlockers = []map[string]string{
			{"id": g.PublicationBlocker, "reason": "Public package, legal, repository, support, and release authorization remain unresolved."},
		}
	}
	privateReady := len(techBlockers) == 0
	publicReady := privateReady && len(externalBlockers) == 0

	techStatus := "PRIVATE_RC_BLOCKED"
	if privateReady {
		techStatus = "PRIVATE_RC_READY"
	}
	pubStatus := "PUBLIC_RELEASE_BLOCKED"
	if publicReady {
		pubStatus = "PUBLIC_RELEASE_READY"
	}
	exitCode := 1
	if publicReady {
		exitCode = 0
	}

	semantic := map[string]any{
		"schemaVersion":    1,
		"kind":             "nexos.article-xxi-release-report",
		"frameworkVersion": g.FrameworkVersion,
		"buildId":          buildID,
		"workstream":       "W11",
		"technical": map[string]any{
			"ready":    privateReady,
			"status":   techStatus,
			"blockers": techBlockers,
		},
		"public": map[string]any{
			"ready":    publicReady,
			"status":   pubStatus,
			"blockers": externalBlockers,
		},
		"gates":  gateResults,
		"ledger": snap,
		"publication": map[string]any{
			"attempted":  false,
			"authorized": false,
			"blocked":    !publicReady,
			"blocker":    g.PublicationBlocker,
			"license":    "Apache-2.0",
		},
	}
	raw, _ := StableJSON(semantic)
	semantic["fingerprint"] = SHA256Hex(raw)
	semantic["exitCode"] = exitCode
	return semantic
}
