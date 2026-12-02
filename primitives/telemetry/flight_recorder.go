package telemetry

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// RuntimeVitals captures low-overhead Go runtime scheduler, heap, and GC telemetry at snapshot time.
type RuntimeVitals struct {
	CapturedAt     time.Time `json:"captured_at"`
	Goroutines     int       `json:"goroutines"`
	GOMAXPROCS     int       `json:"gomaxprocs"`
	HeapAllocBytes uint64    `json:"heap_alloc_bytes"`
	HeapInuseBytes uint64    `json:"heap_inuse_bytes"`
	HeapObjects    uint64    `json:"heap_objects"`
	StackInuse     uint64    `json:"stack_inuse_bytes"`
	NumGC          uint32    `json:"num_gc"`
	LastGCPauseNs  uint64    `json:"last_gc_pause_ns"`
	TotalGCPauseNs uint64    `json:"total_gc_pause_ns"`
}

// CaptureRuntimeVitals reads point-in-time Go runtime memory, GC, and goroutine vitals.
func CaptureRuntimeVitals() RuntimeVitals {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	var lastPause uint64
	if ms.NumGC > 0 {
		lastPause = ms.PauseNs[(ms.NumGC+255)%256]
	}
	return RuntimeVitals{
		CapturedAt:     time.Now().UTC(),
		Goroutines:     runtime.NumGoroutine(),
		GOMAXPROCS:     runtime.GOMAXPROCS(0),
		HeapAllocBytes: ms.HeapAlloc,
		HeapInuseBytes: ms.HeapInuse,
		HeapObjects:    ms.HeapObjects,
		StackInuse:     ms.StackInuse,
		NumGC:          ms.NumGC,
		LastGCPauseNs:  lastPause,
		TotalGCPauseNs: ms.PauseTotalNs,
	}
}

// FlightNote represents an explicit breadcrumb or incident annotation in the FlightRecorder ring.
type FlightNote struct {
	Timestamp time.Time         `json:"timestamp"`
	TraceID   string            `json:"trace_id,omitempty"`
	SpanID    string            `json:"span_id,omitempty"`
	Category  string            `json:"category"`
	Message   string            `json:"message"`
	Fields    map[string]string `json:"fields,omitempty"`
}

// FlightSnapshot is an immutable black-box incident capture containing ALL spans (including
// normal spans discarded by tail sampling), notes, and Go runtime vitals from the preceding window.
type FlightSnapshot struct {
	Version       string        `json:"version"`
	ID            string        `json:"id"`
	Reason        string        `json:"reason"`
	TriggerSpanID string        `json:"trigger_span_id,omitempty"`
	TriggerTrace  string        `json:"trigger_trace_id,omitempty"`
	CapturedAt    time.Time     `json:"captured_at"`
	WindowStart   time.Time     `json:"window_start"`
	Vitals        RuntimeVitals `json:"vitals"`
	Spans         []SpanData    `json:"spans"`
	Notes         []FlightNote  `json:"notes,omitempty"`
}

// FlightRecorderConfig configures the 16-shard lock-striped retroactive black-box FlightRecorder.
type FlightRecorderConfig struct {
	WindowDuration        time.Duration // Retroactive time horizon included in snapshots (default 60s)
	MaxSpans              int           // Total ring capacity across 16 shards (default 16384)
	MaxNotes              int           // Breadcrumb note ring capacity (default 512)
	RetainedSnapshots     int           // Maximum frozen FlightSnapshots kept in memory (default 8)
	TriggerOnError        bool          // Automatically freeze snapshot when a Span ends with StatusError
	LatencySpikeThreshold time.Duration // Automatically freeze snapshot when Span duration >= threshold (0 = disabled)
	MinTriggerInterval    time.Duration // Cooldown between automatic triggers (default 5s)
	AutoDumpDir           string        // Optional directory where auto-triggered .rfrec.gz bundles are written
	NowFunc               func() time.Time
}

type flightSpanShard struct {
	mu    sync.Mutex
	ring  []SpanData
	head  int
	count int
}

// FlightRecorder continuously records 100% of spans (prior to tail-sampling eviction) into a
// fixed-size 16-shard circular ring with zero disk/network I/O during normal operation, freezing
// retroactive black-box FlightSnapshots when an error or latency spike occurs.
type FlightRecorder struct {
	cfg    FlightRecorderConfig
	shards [16]flightSpanShard

	notesMu   sync.Mutex
	notesRing []FlightNote
	notesHead int
	notesCnt  int

	snapMu       sync.Mutex
	snapshots    []FlightSnapshot
	lastAutoUnix int64
	seq          atomic.Uint64
	recorded     atomic.Uint64
}

// NewFlightRecorder allocates a zero-goroutine 16-shard circular FlightRecorder.
func NewFlightRecorder(cfg FlightRecorderConfig) *FlightRecorder {
	if cfg.WindowDuration <= 0 {
		cfg.WindowDuration = 60 * time.Second
	}
	if cfg.MaxSpans <= 0 {
		cfg.MaxSpans = 16384
	}
	perShard := (cfg.MaxSpans + 15) / 16
	if perShard < 16 {
		perShard = 16
	}
	if cfg.MaxNotes <= 0 {
		cfg.MaxNotes = 512
	}
	if cfg.RetainedSnapshots <= 0 {
		cfg.RetainedSnapshots = 8
	}
	if cfg.MinTriggerInterval <= 0 {
		cfg.MinTriggerInterval = 5 * time.Second
	}
	if cfg.NowFunc == nil {
		cfg.NowFunc = func() time.Time { return time.Now().UTC() }
	}

	fr := &FlightRecorder{
		cfg:       cfg,
		notesRing: make([]FlightNote, cfg.MaxNotes),
	}
	for i := range fr.shards {
		fr.shards[i].ring = make([]SpanData, perShard)
	}
	return fr
}

func (fr *FlightRecorder) shardIndex(spanID string) int {
	if len(spanID) == 0 {
		return 0
	}
	var h uint32 = 2166136261
	for i := 0; i < len(spanID); i++ {
		h ^= uint32(spanID[i])
		h *= 16777619
	}
	return int(h & 15)
}

// RecordSpan writes a completed SpanData into the lock-striped ring buffer in O(1) time
// and evaluates cooldown-gated automatic incident triggers.
func (fr *FlightRecorder) RecordSpan(sp SpanData) {
	if fr == nil {
		return
	}
	sh := &fr.shards[fr.shardIndex(sp.SpanID)]
	cp := sp.Clone()

	sh.mu.Lock()
	sh.ring[sh.head] = cp
	sh.head = (sh.head + 1) % len(sh.ring)
	if sh.count < len(sh.ring) {
		sh.count++
	}
	sh.mu.Unlock()

	fr.recorded.Add(1)

	// Evaluate automatic trigger conditions outside shard lock
	var triggerReason string
	if fr.cfg.TriggerOnError && cp.Status == StatusError {
		triggerReason = fmt.Sprintf("auto:error_span:%s", cp.Name)
	} else if fr.cfg.LatencySpikeThreshold > 0 && cp.DurationNano >= int64(fr.cfg.LatencySpikeThreshold) {
		triggerReason = fmt.Sprintf("auto:latency_spike:%s:%.2fms", cp.Name, cp.DurationMs)
	}
	if triggerReason != "" {
		fr.maybeAutoTrigger(triggerReason, cp.TraceID, cp.SpanID)
	}
}

func (fr *FlightRecorder) maybeAutoTrigger(reason, traceID, spanID string) {
	now := fr.cfg.NowFunc()
	nowNano := now.UnixNano()

	fr.snapMu.Lock()
	if fr.lastAutoUnix > 0 && time.Duration(nowNano-fr.lastAutoUnix) < fr.cfg.MinTriggerInterval {
		fr.snapMu.Unlock()
		return
	}
	fr.lastAutoUnix = nowNano
	fr.snapMu.Unlock()

	snap := fr.captureInternal(reason, traceID, spanID, now)
	if dir := strings.TrimSpace(fr.cfg.AutoDumpDir); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		outPath := filepath.Join(dir, snap.ID+".rfrec.gz")
		_ = WriteFlightSnapshotGzip(outPath, snap)
	}
}

// RecordNote appends a structured breadcrumb note into the FlightRecorder ring.
func (fr *FlightRecorder) RecordNote(ctx context.Context, category, message string, fields map[string]string) {
	if fr == nil {
		return
	}
	note := FlightNote{
		Timestamp: fr.cfg.NowFunc(),
		Category:  strings.TrimSpace(category),
		Message:   message,
	}
	if len(fields) > 0 {
		note.Fields = make(map[string]string, len(fields))
		for k, v := range fields {
			note.Fields[k] = v
		}
	}
	if sc, ok := SpanContextFromContext(ctx); ok && sc.IsValid() {
		note.TraceID = sc.TraceID
		note.SpanID = sc.SpanID
	}

	fr.notesMu.Lock()
	fr.notesRing[fr.notesHead] = note
	fr.notesHead = (fr.notesHead + 1) % len(fr.notesRing)
	if fr.notesCnt < len(fr.notesRing) {
		fr.notesCnt++
	}
	fr.notesMu.Unlock()
}

// Snapshot manually freezes and stores a retroactive FlightSnapshot covering WindowDuration.
func (fr *FlightRecorder) Snapshot(reason string) FlightSnapshot {
	if strings.TrimSpace(reason) == "" {
		reason = "manual"
	}
	return fr.captureInternal(reason, "", "", fr.cfg.NowFunc())
}

func (fr *FlightRecorder) captureInternal(reason, triggerTrace, triggerSpan string, now time.Time) FlightSnapshot {
	cutoff := now.Add(-fr.cfg.WindowDuration)
	cutoffNano := cutoff.UnixNano()

	var spans []SpanData
	for i := range fr.shards {
		sh := &fr.shards[i]
		sh.mu.Lock()
		n := sh.count
		start := 0
		if n == len(sh.ring) {
			start = sh.head
		}
		for k := 0; k < n; k++ {
			idx := (start + k) % len(sh.ring)
			sp := sh.ring[idx]
			endNano := sp.EndUnixNano
			if endNano == 0 && !sp.EndTime.IsZero() {
				endNano = sp.EndTime.UnixNano()
			}
			if endNano == 0 || endNano >= cutoffNano {
				spans = append(spans, sp.Clone())
			}
		}
		sh.mu.Unlock()
	}

	sort.Slice(spans, func(i, j int) bool {
		if spans[i].StartUnixNano != spans[j].StartUnixNano {
			return spans[i].StartUnixNano < spans[j].StartUnixNano
		}
		return spans[i].SpanID < spans[j].SpanID
	})

	var notes []FlightNote
	fr.notesMu.Lock()
	nNotes := fr.notesCnt
	nStart := 0
	if nNotes == len(fr.notesRing) {
		nStart = fr.notesHead
	}
	for k := 0; k < nNotes; k++ {
		idx := (nStart + k) % len(fr.notesRing)
		nt := fr.notesRing[idx]
		if !nt.Timestamp.Before(cutoff) {
			notes = append(notes, nt)
		}
	}
	fr.notesMu.Unlock()

	id := fmt.Sprintf("frec_%d_%d", now.UnixMilli(), fr.seq.Add(1))
	snap := FlightSnapshot{
		Version:       "rfrec/v1",
		ID:            id,
		Reason:        reason,
		TriggerTrace:  triggerTrace,
		TriggerSpanID: triggerSpan,
		CapturedAt:    now,
		WindowStart:   cutoff,
		Vitals:        CaptureRuntimeVitals(),
		Spans:         spans,
		Notes:         notes,
	}

	fr.snapMu.Lock()
	if len(fr.snapshots) >= fr.cfg.RetainedSnapshots {
		copy(fr.snapshots, fr.snapshots[1:])
		fr.snapshots = fr.snapshots[:len(fr.snapshots)-1]
	}
	fr.snapshots = append(fr.snapshots, snap)
	fr.snapMu.Unlock()

	return snap
}

// Snapshots returns all retained FlightSnapshots (newest last).
func (fr *FlightRecorder) Snapshots() []FlightSnapshot {
	if fr == nil {
		return nil
	}
	fr.snapMu.Lock()
	defer fr.snapMu.Unlock()
	return slices.Clone(fr.snapshots)
}

// TotalRecordedSpans returns total spans written into the FlightRecorder ring since startup.
func (fr *FlightRecorder) TotalRecordedSpans() uint64 {
	if fr == nil {
		return 0
	}
	return fr.recorded.Load()
}

// WriteFlightSnapshotGzip serializes snap as a gzip-compressed JSON bundle at path.
func WriteFlightSnapshotGzip(path string, snap FlightSnapshot) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	enc := json.NewEncoder(gz)
	if err := enc.Encode(snap); err != nil {
		_ = gz.Close()
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := gz.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// ReadFlightSnapshotGzip reads and decompresses a .rfrec.gz FlightSnapshot bundle from disk.
func ReadFlightSnapshotGzip(path string) (*FlightSnapshot, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer func() { _ = gz.Close() }()

	limited := io.LimitReader(gz, 128<<20) // 128 MiB safety cap against zip bombs
	var snap FlightSnapshot
	if err := json.NewDecoder(limited).Decode(&snap); err != nil {
		return nil, err
	}
	return &snap, nil
}
