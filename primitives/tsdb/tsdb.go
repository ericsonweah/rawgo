package tsdb

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	ErrInvalidMetricName   = errors.New("tsdb: invalid metric name")
	ErrPromQLSyntax        = errors.New("tsdb: invalid PromQL expression")
	ErrCorruptChunk        = errors.New("tsdb: corrupt Gorilla compressed chunk")
	ErrMaxSeriesExceeded   = errors.New("tsdb: maximum series cardinality exceeded")
	ErrQueryBudgetExceeded = errors.New("tsdb: query exceeded MaxSamplesPerQuery budget")
	ErrEngineClosed        = errors.New("tsdb: engine is closed")
	ErrWALDirLocked        = errors.New("tsdb: WAL directory is already locked by another writer")
	ErrCorruptWAL          = errors.New("tsdb: corrupt RWTSWAL1 write-ahead log")
	ErrCorruptSnapshot     = errors.New("tsdb: corrupt RWTSSNP1 checkpoint snapshot")
)

// Sample represents a single (timestampMillis, value) data point.
type Sample struct {
	TimestampMs int64   `json:"timestamp_ms"`
	Value       float64 `json:"value"`
}

// BatchSample represents one metric point in a batch ingest call.
type BatchSample struct {
	Metric      string            `json:"metric"`
	Labels      map[string]string `json:"labels,omitempty"`
	TimestampMs int64             `json:"timestamp_ms"`
	Value       float64           `json:"value"`
}

// SyncPolicy controls disk fsync durability when Options.WALDir is configured.
type SyncPolicy string

const (
	SyncBatch  SyncPolicy = "batch"
	SyncAlways SyncPolicy = "always"
	SyncNone   SyncPolicy = "none"
)

// Options configures cardinality bounds, query budgets, Gorilla chunk sizing, and WAL durability.
type Options struct {
	ChunkSize          int
	MaxSeries          int
	MaxSamplesPerQuery int
	WALDir             string
	SyncPolicy         SyncPolicy
	SyncBatchInterval  time.Duration
}

// EngineStats provides typed operational metrics for a TSDB Engine.
type EngineStats struct {
	SeriesCount         int    `json:"series_count"`
	MetricCount         int    `json:"metric_count"`
	ChunkCount          int    `json:"chunk_count"`
	LabelKeys           int    `json:"label_keys"`
	MaxSeries           int    `json:"max_series"`
	MaxSamplesPerQuery  int    `json:"max_samples_per_query"`
	SamplesIngested     uint64 `json:"samples_ingested"`
	SeriesRejected      uint64 `json:"series_rejected"`
	QueriesRejected     uint64 `json:"queries_rejected"`
	WALEnabled          bool   `json:"wal_enabled"`
	WALRecordsWritten   uint64 `json:"wal_records_written"`
	WALBytesWritten     uint64 `json:"wal_bytes_written"`
	WALCheckpoints      uint64 `json:"wal_checkpoints"`
	WALTornBytesTrimmed int64  `json:"wal_torn_bytes_trimmed"`
}

// ============================================================================
// 1. Word-Batched Facebook Gorilla Delta-of-Delta Timestamp & XOR Float64 Packer
// ============================================================================

type bitWriter struct {
	buf   []byte
	acc   uint64
	nbits int // 0..63 bits currently stored in the low nbits of acc
}

func newBitWriter(approxCap int) *bitWriter {
	if approxCap < 32 {
		approxCap = 32
	}
	return &bitWriter{buf: make([]byte, 0, approxCap)}
}

func (w *bitWriter) writeBit(bit uint8) {
	w.acc = (w.acc << 1) | uint64(bit&1)
	w.nbits++
	if w.nbits == 64 {
		w.buf = binary.BigEndian.AppendUint64(w.buf, w.acc)
		w.acc = 0
		w.nbits = 0
	}
}

func (w *bitWriter) writeBits(val uint64, numBits int) {
	if numBits <= 0 {
		return
	}
	if numBits < 64 {
		val &= (uint64(1) << uint(numBits)) - 1
	}
	if w.nbits+numBits < 64 {
		w.acc = (w.acc << uint(numBits)) | val
		w.nbits += numBits
		return
	}
	fill := 64 - w.nbits // 1..64
	rem := numBits - fill
	hi := val >> uint(rem)
	var word uint64
	if w.nbits == 0 {
		word = hi
	} else {
		word = (w.acc << uint(fill)) | hi
	}
	w.buf = binary.BigEndian.AppendUint64(w.buf, word)
	if rem > 0 {
		w.acc = val & ((uint64(1) << uint(rem)) - 1)
	} else {
		w.acc = 0
	}
	w.nbits = rem
}

func (w *bitWriter) bytes() []byte {
	extra := (w.nbits + 7) >> 3
	out := make([]byte, len(w.buf), len(w.buf)+extra)
	copy(out, w.buf)
	rem := w.nbits
	acc := w.acc
	for rem >= 8 {
		out = append(out, byte(acc>>uint(rem-8)))
		rem -= 8
	}
	if rem > 0 {
		mask := (uint64(1) << uint(rem)) - 1
		out = append(out, byte((acc&mask)<<uint(8-rem)))
	}
	return out
}

type bitReader struct {
	buf     []byte
	bytePos int
	acc     uint64
	nbits   int // unread bits in low nbits of acc
}

func newBitReader(data []byte) *bitReader {
	return &bitReader{buf: data}
}

func (r *bitReader) refill(need int) bool {
	if r.nbits == 0 && len(r.buf)-r.bytePos >= 8 {
		r.acc = binary.BigEndian.Uint64(r.buf[r.bytePos:])
		r.bytePos += 8
		r.nbits = 64
		return true
	}
	for r.nbits < need && r.bytePos < len(r.buf) {
		r.acc = (r.acc << 8) | uint64(r.buf[r.bytePos])
		r.bytePos++
		r.nbits += 8
	}
	return r.nbits >= need
}

func (r *bitReader) readBit() (uint8, error) {
	if r.nbits == 0 && !r.refill(1) {
		return 0, ErrCorruptChunk
	}
	r.nbits--
	return uint8((r.acc >> uint(r.nbits)) & 1), nil
}

func (r *bitReader) readBits(numBits int) (uint64, error) {
	if numBits <= 0 {
		return 0, nil
	}
	if numBits > 56 {
		hi, err := r.readBits(32)
		if err != nil {
			return 0, err
		}
		lo, err := r.readBits(numBits - 32)
		if err != nil {
			return 0, err
		}
		return (hi << uint(numBits-32)) | lo, nil
	}
	if r.nbits < numBits && !r.refill(numBits) {
		return 0, ErrCorruptChunk
	}
	shift := r.nbits - numBits
	mask := (uint64(1) << uint(numBits)) - 1
	val := (r.acc >> uint(shift)) & mask
	r.nbits = shift
	return val, nil
}

func encodeZigZag64(v int64) uint64 {
	return uint64((v << 1) ^ (v >> 63))
}

func decodeZigZag64(u uint64) int64 {
	return int64((u >> 1) ^ uint64(-(int64(u & 1))))
}

// GorillaChunk stores a compressed block of time-series samples using Gorilla delta-of-delta + XOR encoding.
type GorillaChunk struct {
	Count        int    `json:"count"`
	MinTimestamp int64  `json:"min_timestamp"`
	MaxTimestamp int64  `json:"max_timestamp"`
	Data         []byte `json:"data"`
}

// CompressionRatio returns the ratio of uncompressed bytes (16 bytes/sample) to compressed bytes.
func (c GorillaChunk) CompressionRatio() float64 {
	if len(c.Data) == 0 || c.Count == 0 {
		return 1.0
	}
	return float64(c.Count*16) / float64(len(c.Data))
}

// EncodeGorillaChunk compresses a slice of Samples into a bit-packed GorillaChunk.
func EncodeGorillaChunk(samples []Sample) GorillaChunk {
	if len(samples) == 0 {
		return GorillaChunk{}
	}
	bw := newBitWriter(24 + len(samples)*4)
	bw.writeBits(uint64(len(samples)), 32)

	t0 := samples[0].TimestampMs
	v0 := math.Float64bits(samples[0].Value)
	bw.writeBits(uint64(t0), 64)
	bw.writeBits(v0, 64)

	minTS, maxTS := t0, t0
	prevTS := t0
	var prevDelta int64
	prevVal := v0
	prevLeading := uint8(0xff)
	prevTrailing := uint8(0)

	for i := 1; i < len(samples); i++ {
		ts := samples[i].TimestampMs
		if ts < minTS {
			minTS = ts
		}
		if ts > maxTS {
			maxTS = ts
		}
		delta := ts - prevTS
		dod := delta - prevDelta
		prevTS = ts
		prevDelta = delta

		if dod == 0 {
			bw.writeBit(0)
		} else {
			zz := encodeZigZag64(dod)
			switch {
			case zz < (1 << 7):
				bw.writeBits((0b10<<7)|zz, 9)
			case zz < (1 << 14):
				bw.writeBits((0b110<<14)|zz, 17)
			case zz < (1 << 24):
				bw.writeBits((0b1110<<24)|zz, 28)
			default:
				bw.writeBits(0b1111, 4)
				bw.writeBits(zz, 64)
			}
		}

		curVal := math.Float64bits(samples[i].Value)
		xor := curVal ^ prevVal
		prevVal = curVal

		if xor == 0 {
			bw.writeBit(0)
			continue
		}
		leading := uint8(bits.LeadingZeros64(xor))
		if leading > 31 {
			leading = 31
		}
		trailing := uint8(bits.TrailingZeros64(xor))

		if prevLeading != 0xff && leading >= prevLeading && trailing >= prevTrailing {
			bw.writeBits(0b10, 2)
			sigBits := 64 - int(prevLeading) - int(prevTrailing)
			bw.writeBits(xor>>prevTrailing, sigBits)
		} else {
			sigBits := 64 - int(leading) - int(trailing)
			hdr := (uint64(0b11) << 11) | (uint64(leading) << 6) | uint64(sigBits-1)
			bw.writeBits(hdr, 13)
			bw.writeBits(xor>>trailing, sigBits)
			prevLeading = leading
			prevTrailing = trailing
		}
	}

	return GorillaChunk{
		Count:        len(samples),
		MinTimestamp: minTS,
		MaxTimestamp: maxTS,
		Data:         bw.bytes(),
	}
}

// DecodeGorillaChunk decompresses a GorillaChunk back into exact Samples.
func DecodeGorillaChunk(chunk GorillaChunk) ([]Sample, error) {
	if chunk.Count == 0 || len(chunk.Data) == 0 {
		return nil, nil
	}
	if len(chunk.Data) < 20 {
		return nil, ErrCorruptChunk
	}
	maxPossible := ((len(chunk.Data)*8 - 160) / 2) + 1
	countHeader := int(binary.BigEndian.Uint32(chunk.Data[0:4]))
	if countHeader <= 0 {
		if countHeader < 0 {
			return nil, ErrCorruptChunk
		}
		return nil, nil
	}
	if countHeader > maxPossible {
		return nil, ErrCorruptChunk
	}
	out := make([]Sample, 0, countHeader)
	return decodeGorillaChunkRangeAppend(out, chunk, math.MinInt64, math.MaxInt64)
}

// decodeGorillaChunkRangeAppend streams Gorilla-compressed samples from chunk and appends
// those with TimestampMs in [minMs, maxMs] directly onto dst without intermediate slice allocation.
func decodeGorillaChunkRangeAppend(dst []Sample, chunk GorillaChunk, minMs, maxMs int64) ([]Sample, error) {
	if chunk.Count == 0 || len(chunk.Data) == 0 {
		return dst, nil
	}
	if len(chunk.Data) < 20 {
		return dst, ErrCorruptChunk
	}
	origLen := len(dst)
	br := bitReader{buf: chunk.Data}
	countU64, err := (&br).readBits(32)
	if err != nil {
		return dst[:origLen], err
	}
	if countU64 == 0 {
		return dst, nil
	}
	maxPossible := uint64(((len(chunk.Data)*8 - 160) / 2) + 1)
	if countU64 > maxPossible {
		return dst[:origLen], ErrCorruptChunk
	}
	count := int(countU64)

	t0U64, err := (&br).readBits(64)
	if err != nil {
		return dst[:origLen], err
	}
	v0U64, err := (&br).readBits(64)
	if err != nil {
		return dst[:origLen], err
	}

	prevTS := int64(t0U64)
	var prevDelta int64
	prevVal := v0U64
	var prevLeading, prevTrailing uint8

	if prevTS >= minMs && prevTS <= maxMs {
		dst = append(dst, Sample{
			TimestampMs: prevTS,
			Value:       math.Float64frombits(prevVal),
		})
	}

	for i := 1; i < count; i++ {
		b0, err := (&br).readBit()
		if err != nil {
			return dst[:origLen], err
		}
		var dod int64
		if b0 == 1 {
			b1, err := (&br).readBit()
			if err != nil {
				return dst[:origLen], err
			}
			if b1 == 0 {
				zz, err := (&br).readBits(7)
				if err != nil {
					return dst[:origLen], err
				}
				dod = decodeZigZag64(zz)
			} else {
				b2, err := (&br).readBit()
				if err != nil {
					return dst[:origLen], err
				}
				if b2 == 0 {
					zz, err := (&br).readBits(14)
					if err != nil {
						return dst[:origLen], err
					}
					dod = decodeZigZag64(zz)
				} else {
					b3, err := (&br).readBit()
					if err != nil {
						return dst[:origLen], err
					}
					if b3 == 0 {
						zz, err := (&br).readBits(24)
						if err != nil {
							return dst[:origLen], err
						}
						dod = decodeZigZag64(zz)
					} else {
						zz, err := (&br).readBits(64)
						if err != nil {
							return dst[:origLen], err
						}
						dod = decodeZigZag64(zz)
					}
				}
			}
		}

		delta := prevDelta + dod
		ts := prevTS + delta
		prevDelta = delta
		prevTS = ts

		vb0, err := (&br).readBit()
		if err != nil {
			return dst[:origLen], err
		}
		if vb0 == 1 {
			ctrl, err := (&br).readBit()
			if err != nil {
				return dst[:origLen], err
			}
			if ctrl == 0 {
				sigBits := 64 - int(prevLeading) - int(prevTrailing)
				if sigBits <= 0 || sigBits > 64 {
					return dst[:origLen], ErrCorruptChunk
				}
				bitsVal, err := (&br).readBits(sigBits)
				if err != nil {
					return dst[:origLen], err
				}
				prevVal ^= bitsVal << prevTrailing
			} else {
				hdr, err := (&br).readBits(11)
				if err != nil {
					return dst[:origLen], err
				}
				leadU := (hdr >> 6) & 0x1F
				sigMinusOne := hdr & 0x3F
				sigBits := int(sigMinusOne) + 1
				if int(leadU)+sigBits > 64 {
					return dst[:origLen], ErrCorruptChunk
				}
				trailing := uint8(64 - int(leadU) - sigBits)
				bitsVal, err := (&br).readBits(sigBits)
				if err != nil {
					return dst[:origLen], err
				}
				prevLeading = uint8(leadU)
				prevTrailing = trailing
				prevVal ^= bitsVal << trailing
			}
		}

		if ts >= minMs && ts <= maxMs {
			dst = append(dst, Sample{
				TimestampMs: ts,
				Value:       math.Float64frombits(prevVal),
			})
		}
	}

	return dst, nil
}

// ============================================================================
// 2. Smallest-First Inverted Postings Index & Bounded Time-Series Engine
// ============================================================================

// MatchOp defines a PromQL label matcher operator.
type MatchOp string

const (
	MatchEqual    MatchOp = "="
	MatchNotEqual MatchOp = "!="
	MatchRegex    MatchOp = "=~"
	MatchNotRegex MatchOp = "!~"
)

// LabelMatcher represents a single label filter in a PromQL selector.
type LabelMatcher struct {
	Name  string  `json:"name"`
	Op    MatchOp `json:"op"`
	Value string  `json:"value"`
}

// RollupPoint represents a downsampled aggregation bucket.
type RollupPoint struct {
	WindowStartMs int64   `json:"window_start_ms"`
	Min           float64 `json:"min"`
	Max           float64 `json:"max"`
	Sum           float64 `json:"sum"`
	Count         int     `json:"count"`
	Avg           float64 `json:"avg"`
}

type timeSeries struct {
	SeriesID   uint32
	SeriesKey  string
	MetricName string
	Labels     map[string]string
	Samples    []Sample
	Chunks     []GorillaChunk
	lastSample Sample
	hasLast    bool
}

// Engine is a concurrency-safe Time-Series Database with Gorilla chunk compression,
// smallest-first inverted label postings intersection, optional durable WAL/checkpointing, and PromQL evaluation.
type Engine struct {
	mu               sync.RWMutex
	opts             Options
	closed           atomic.Bool
	nextSeriesID     uint32
	seriesByKey      map[string]*timeSeries
	sortedSeriesKeys []string
	keysDirty        bool
	postings         map[string]map[string]map[string]struct{} // labelName -> labelValue -> set of seriesKey
	metricSeries     map[string]map[string]struct{}            // metricName -> set of seriesKey
	rollupRules      map[string]*rollupRuleState
	wal              *walStore

	samplesIngested atomic.Uint64
	seriesRejected  atomic.Uint64
	queriesRejected atomic.Uint64
}

// NewEngine creates an in-memory TSDB Engine with default settings (ChunkSize=64).
func NewEngine() *Engine {
	return NewEngineWithOptions(Options{ChunkSize: 64})
}

// NewEngineWithOptions creates an in-memory TSDB Engine with explicit cardinality and query budget bounds.
// If opts.WALDir is set, prefer OpenEngine so startup errors are returned explicitly.
func NewEngineWithOptions(opts Options) *Engine {
	if opts.ChunkSize <= 0 {
		opts.ChunkSize = 64
	}
	return &Engine{
		opts:         opts,
		seriesByKey:  make(map[string]*timeSeries),
		postings:     make(map[string]map[string]map[string]struct{}),
		metricSeries: make(map[string]map[string]struct{}),
		rollupRules:  make(map[string]*rollupRuleState),
	}
}

// OpenEngine opens a TSDB Engine, recovering from checkpoint.tssnap and tsdb.wal when opts.WALDir is non-empty.
func OpenEngine(opts Options) (*Engine, error) {
	if opts.ChunkSize <= 0 {
		opts.ChunkSize = 64
	}
	if opts.SyncPolicy == "" {
		opts.SyncPolicy = SyncBatch
	}
	if opts.SyncBatchInterval <= 0 {
		opts.SyncBatchInterval = 50 * time.Millisecond
	}
	e := NewEngineWithOptions(opts)
	if strings.TrimSpace(opts.WALDir) != "" {
		if err := e.openWAL(opts.WALDir); err != nil {
			return nil, err
		}
	}
	return e, nil
}

// Close flushes and closes any open WAL/lock resources and marks the Engine closed.
func (e *Engine) Close() error {
	if !e.closed.CompareAndSwap(false, true) {
		return nil
	}
	e.mu.Lock()
	w := e.wal
	e.wal = nil
	e.mu.Unlock()
	if w != nil {
		return w.close()
	}
	return nil
}

type labelKV struct {
	k string
	v string
}

// appendCanonicalSeriesKey formats the canonical series key into dst without heap allocations
// when len(labels) <= 16 and the formatted key fits in dst's capacity.
func appendCanonicalSeriesKey(dst []byte, metric string, labels map[string]string) []byte {
	if len(labels) == 0 {
		dst = append(dst, metric...)
		dst = append(dst, '{', '}')
		return dst
	}
	var stackPairs [16]labelKV
	pairs := stackPairs[:0]
	for k, v := range labels {
		ck := strings.TrimSpace(k)
		if ck == "" || ck == "__name__" {
			continue
		}
		pairs = append(pairs, labelKV{k: ck, v: strings.TrimSpace(v)})
	}
	if len(pairs) == 0 {
		dst = append(dst, metric...)
		dst = append(dst, '{', '}')
		return dst
	}
	// Insertion sort without closure capture so stackPairs stays 100% stack-allocated.
	for i := 1; i < len(pairs); i++ {
		cur := pairs[i]
		j := i - 1
		for j >= 0 && pairs[j].k > cur.k {
			pairs[j+1] = pairs[j]
			j--
		}
		pairs[j+1] = cur
	}

	// Deduplicate any whitespace-colliding keys deterministically.
	w := 0
	for i := 1; i < len(pairs); i++ {
		if pairs[i].k == pairs[w].k {
			pairs[w].v = pairs[i].v
		} else {
			w++
			pairs[w] = pairs[i]
		}
	}
	pairs = pairs[:w+1]

	dst = append(dst, metric...)
	dst = append(dst, '{')
	for i := range pairs {
		if i > 0 {
			dst = append(dst, ',')
		}
		dst = append(dst, pairs[i].k...)
		dst = append(dst, '=', '"')
		dst = append(dst, pairs[i].v...)
		dst = append(dst, '"')
	}
	dst = append(dst, '}')
	return dst
}

func buildCleanLabels(labels map[string]string) map[string]string {
	cleanLabels := make(map[string]string, len(labels))
	for k, v := range labels {
		ck := strings.TrimSpace(k)
		if ck == "" || ck == "__name__" {
			continue
		}
		cleanLabels[ck] = strings.TrimSpace(v)
	}
	return cleanLabels
}

func canonicalSeriesKey(metric string, labels map[string]string) (string, map[string]string) {
	var stackKey [256]byte
	keyBuf := appendCanonicalSeriesKey(stackKey[:0], metric, labels)
	return string(keyBuf), buildCleanLabels(labels)
}

func (e *Engine) lookupOrCreateSeriesLocked(keyBuf []byte, metric string, labels map[string]string) (*timeSeries, bool, error) {
	if ts, exists := e.seriesByKey[string(keyBuf)]; exists {
		return ts, false, nil
	}
	if e.opts.MaxSeries > 0 && len(e.seriesByKey) >= e.opts.MaxSeries {
		e.seriesRejected.Add(1)
		return nil, false, ErrMaxSeriesExceeded
	}
	return e.registerSeriesLocked(string(keyBuf), metric, buildCleanLabels(labels), 0)
}

func (e *Engine) registerSeriesLocked(sKey, metric string, normLabels map[string]string, fixedID uint32) (*timeSeries, bool, error) {
	if ts, exists := e.seriesByKey[sKey]; exists {
		return ts, false, nil
	}
	if e.opts.MaxSeries > 0 && len(e.seriesByKey) >= e.opts.MaxSeries {
		e.seriesRejected.Add(1)
		return nil, false, ErrMaxSeriesExceeded
	}
	var sid uint32
	if fixedID > 0 {
		sid = fixedID
		if sid > e.nextSeriesID {
			e.nextSeriesID = sid
		}
	} else {
		e.nextSeriesID++
		sid = e.nextSeriesID
	}
	ts := &timeSeries{
		SeriesID:   sid,
		SeriesKey:  sKey,
		MetricName: metric,
		Labels:     normLabels,
	}
	e.seriesByKey[sKey] = ts
	e.sortedSeriesKeys = append(e.sortedSeriesKeys, sKey)
	e.keysDirty = true

	if e.metricSeries[metric] == nil {
		e.metricSeries[metric] = make(map[string]struct{})
	}
	e.metricSeries[metric][sKey] = struct{}{}

	for lk, lv := range normLabels {
		if e.postings[lk] == nil {
			e.postings[lk] = make(map[string]map[string]struct{})
		}
		if e.postings[lk][lv] == nil {
			e.postings[lk][lv] = make(map[string]struct{})
		}
		e.postings[lk][lv][sKey] = struct{}{}
	}
	return ts, true, nil
}

func (e *Engine) appendSampleToSeriesLocked(ts *timeSeries, timestampMs int64, value float64) {
	if !ts.hasLast || timestampMs >= ts.lastSample.TimestampMs {
		ts.lastSample = Sample{TimestampMs: timestampMs, Value: value}
		ts.hasLast = true
	}

	n := len(ts.Samples)
	if n == 0 || timestampMs > ts.Samples[n-1].TimestampMs {
		ts.Samples = append(ts.Samples, Sample{TimestampMs: timestampMs, Value: value})
	} else if timestampMs == ts.Samples[n-1].TimestampMs {
		ts.Samples[n-1].Value = value
	} else {
		idx := sort.Search(n, func(i int) bool { return ts.Samples[i].TimestampMs >= timestampMs })
		if idx < n && ts.Samples[idx].TimestampMs == timestampMs {
			ts.Samples[idx].Value = value
		} else {
			ts.Samples = append(ts.Samples, Sample{})
			copy(ts.Samples[idx+1:], ts.Samples[idx:])
			ts.Samples[idx] = Sample{TimestampMs: timestampMs, Value: value}
		}
	}

	if len(ts.Samples) >= e.opts.ChunkSize {
		chunk := EncodeGorillaChunk(ts.Samples)
		ts.Chunks = append(ts.Chunks, chunk)
		ts.Samples = ts.Samples[:0]
	}
}

// Ingest appends a sample (timestampMs, value) to the series identified by metric and labels.
func (e *Engine) Ingest(metric string, labels map[string]string, timestampMs int64, value float64) error {
	if e.closed.Load() {
		return ErrEngineClosed
	}
	metric = strings.TrimSpace(metric)
	if metric == "" {
		return ErrInvalidMetricName
	}
	if timestampMs <= 0 {
		timestampMs = time.Now().UTC().UnixMilli()
	}

	var stackKey [256]byte
	keyBuf := appendCanonicalSeriesKey(stackKey[:0], metric, labels)

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed.Load() {
		return ErrEngineClosed
	}

	ts, created, err := e.lookupOrCreateSeriesLocked(keyBuf, metric, labels)
	if err != nil {
		return err
	}
	if e.wal != nil {
		if created {
			if wErr := e.wal.appendSeriesDef(ts.SeriesID, ts.MetricName, ts.Labels); wErr != nil {
				return wErr
			}
		}
		if wErr := e.wal.appendSample(ts.SeriesID, timestampMs, value); wErr != nil {
			return wErr
		}
	}

	e.appendSampleToSeriesLocked(ts, timestampMs, value)
	e.samplesIngested.Add(1)
	return nil
}

// IngestBatch appends multiple samples atomically under a single engine lock acquisition and WAL sync pass.
func (e *Engine) IngestBatch(batch []BatchSample) error {
	if e.closed.Load() {
		return ErrEngineClosed
	}
	if len(batch) == 0 {
		return nil
	}
	nowMs := time.Now().UTC().UnixMilli()
	for i := range batch {
		if strings.TrimSpace(batch[i].Metric) == "" {
			return ErrInvalidMetricName
		}
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed.Load() {
		return ErrEngineClosed
	}

	var stackKey [256]byte
	for i := range batch {
		item := &batch[i]
		metric := strings.TrimSpace(item.Metric)
		tsMs := item.TimestampMs
		if tsMs <= 0 {
			tsMs = nowMs
		}
		keyBuf := appendCanonicalSeriesKey(stackKey[:0], metric, item.Labels)
		ts, created, err := e.lookupOrCreateSeriesLocked(keyBuf, metric, item.Labels)
		if err != nil {
			return err
		}
		if e.wal != nil {
			if created {
				if wErr := e.wal.appendSeriesDefNoSync(ts.SeriesID, ts.MetricName, ts.Labels); wErr != nil {
					return wErr
				}
			}
			if wErr := e.wal.appendSampleNoSync(ts.SeriesID, tsMs, item.Value); wErr != nil {
				return wErr
			}
		}
		e.appendSampleToSeriesLocked(ts, tsMs, item.Value)
		e.samplesIngested.Add(1)
	}
	if e.wal != nil {
		return e.wal.flushAfterWrite()
	}
	return nil
}

// FlushChunks seals all active in-memory sample buffers into compressed GorillaChunks.
func (e *Engine) FlushChunks() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	flushed := 0
	for _, ts := range e.seriesByKey {
		if len(ts.Samples) > 0 {
			ts.Chunks = append(ts.Chunks, EncodeGorillaChunk(ts.Samples))
			ts.Samples = nil
			flushed++
		}
	}
	return flushed
}

func (ts *timeSeries) allSamplesBoundedLocked(minMs, maxMs int64, budgetRem *int) ([]Sample, error) {
	capHint := len(ts.Samples)
	for _, ch := range ts.Chunks {
		if ch.MaxTimestamp < minMs || ch.MinTimestamp > maxMs {
			continue
		}
		capHint += ch.Count
	}
	if capHint > 4096 {
		capHint = 4096
	}
	var out []Sample
	if capHint > 0 {
		out = make([]Sample, 0, capHint)
	}
	needSort := false
	var lastAppendedTS int64 = math.MinInt64

	for _, ch := range ts.Chunks {
		if ch.MaxTimestamp < minMs || ch.MinTimestamp > maxMs {
			continue
		}
		if budgetRem != nil {
			*budgetRem -= ch.Count
			if *budgetRem < 0 {
				return nil, ErrQueryBudgetExceeded
			}
		}
		prevLen := len(out)
		var err error
		out, err = decodeGorillaChunkRangeAppend(out, ch, minMs, maxMs)
		if err != nil {
			out = out[:prevLen]
			continue
		}
		for i := prevLen; i < len(out); i++ {
			t := out[i].TimestampMs
			if t < lastAppendedTS {
				needSort = true
			}
			lastAppendedTS = t
		}
	}
	if budgetRem != nil && len(ts.Samples) > 0 {
		*budgetRem -= len(ts.Samples)
		if *budgetRem < 0 {
			return nil, ErrQueryBudgetExceeded
		}
	}
	for _, s := range ts.Samples {
		if s.TimestampMs >= minMs && s.TimestampMs <= maxMs {
			if s.TimestampMs < lastAppendedTS {
				needSort = true
			}
			lastAppendedTS = s.TimestampMs
			out = append(out, s)
		}
	}
	if needSort {
		sort.Slice(out, func(i, j int) bool { return out[i].TimestampMs < out[j].TimestampMs })
	}
	return out, nil
}

// Downsample aggregates samples for matching series into fixed stepMs rollup buckets over [startMs, endMs].
func (e *Engine) Downsample(metric string, matchers []LabelMatcher, startMs, endMs, stepMs int64) map[string][]RollupPoint {
	if stepMs <= 0 {
		stepMs = 60_000
	}
	e.mu.RLock()
	defer e.mu.RUnlock()

	var budgetPtr *int
	if e.opts.MaxSamplesPerQuery > 0 {
		b := e.opts.MaxSamplesPerQuery
		budgetPtr = &b
	}

	matched := e.selectSeriesLocked(metric, matchers)
	result := make(map[string][]RollupPoint, len(matched))
	for _, ts := range matched {
		samples, err := ts.allSamplesBoundedLocked(startMs, endMs, budgetPtr)
		if err != nil {
			e.queriesRejected.Add(1)
			break
		}
		if len(samples) == 0 {
			continue
		}
		buckets := make(map[int64]*RollupPoint)
		var bucketKeys []int64
		for _, s := range samples {
			bStart := (s.TimestampMs / stepMs) * stepMs
			rp, exists := buckets[bStart]
			if !exists {
				rp = &RollupPoint{
					WindowStartMs: bStart,
					Min:           s.Value,
					Max:           s.Value,
				}
				buckets[bStart] = rp
				bucketKeys = append(bucketKeys, bStart)
			}
			if s.Value < rp.Min {
				rp.Min = s.Value
			}
			if s.Value > rp.Max {
				rp.Max = s.Value
			}
			rp.Sum += s.Value
			rp.Count++
			rp.Avg = rp.Sum / float64(rp.Count)
		}
		sort.Slice(bucketKeys, func(i, j int) bool { return bucketKeys[i] < bucketKeys[j] })
		points := make([]RollupPoint, len(bucketKeys))
		for i, k := range bucketKeys {
			points[i] = *buckets[k]
		}
		result[ts.SeriesKey] = points
	}
	return result
}

// CompactRetention removes samples and chunks older than cutoffMs, logs the compaction to WAL if enabled, and returns dropped count.
func (e *Engine) CompactRetention(cutoffMs int64) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.wal != nil {
		_ = e.wal.appendRetention(cutoffMs)
	}
	return e.applyRetentionLocked(cutoffMs)
}

func (e *Engine) applyRetentionLocked(cutoffMs int64) int {
	dropped := 0
	for _, ts := range e.seriesByKey {
		var keptChunks []GorillaChunk
		for _, ch := range ts.Chunks {
			if ch.MaxTimestamp < cutoffMs {
				dropped += ch.Count
				continue
			}
			if ch.MinTimestamp < cutoffMs {
				decoded, _ := DecodeGorillaChunk(ch)
				var filtered []Sample
				for _, s := range decoded {
					if s.TimestampMs >= cutoffMs {
						filtered = append(filtered, s)
					} else {
						dropped++
					}
				}
				if len(filtered) > 0 {
					keptChunks = append(keptChunks, EncodeGorillaChunk(filtered))
				}
			} else {
				keptChunks = append(keptChunks, ch)
			}
		}
		ts.Chunks = keptChunks

		var keptSamples []Sample
		for _, s := range ts.Samples {
			if s.TimestampMs >= cutoffMs {
				keptSamples = append(keptSamples, s)
			} else {
				dropped++
			}
		}
		ts.Samples = keptSamples

		if ts.hasLast && ts.lastSample.TimestampMs < cutoffMs {
			ts.hasLast = false
			ts.lastSample = Sample{}
		}
	}
	return dropped
}

// selectSeriesLocked intersects metricSeries and MatchEqual label postings smallest-set-first
// before evaluating non-equal or regex matchers on the surviving candidates.
func (e *Engine) selectSeriesLocked(metric string, matchers []LabelMatcher) []*timeSeries {
	metric = strings.TrimSpace(metric)

	var stackSets [8]map[string]struct{}
	sets := stackSets[:0]

	if metric != "" {
		ms := e.metricSeries[metric]
		if len(ms) == 0 {
			return nil
		}
		sets = append(sets, ms)
	}

	hasResidualMatchers := false
	for _, m := range matchers {
		if m.Op == MatchEqual && m.Value != "" {
			byVal := e.postings[m.Name]
			if byVal == nil {
				return nil
			}
			ps := byVal[m.Value]
			if len(ps) == 0 {
				return nil
			}
			sets = append(sets, ps)
		} else {
			hasResidualMatchers = true
		}
	}

	// Pick smallest posting set first so selective label filters avoid full-metric scans
	var smallestIdx = -1
	for i, s := range sets {
		if smallestIdx < 0 || len(s) < len(sets[smallestIdx]) {
			smallestIdx = i
		}
	}

	var compiledRegex []*regexp.Regexp
	if hasResidualMatchers {
		for i, m := range matchers {
			if m.Op == MatchRegex || m.Op == MatchNotRegex {
				if compiledRegex == nil {
					compiledRegex = make([]*regexp.Regexp, len(matchers))
				}
				if re, err := regexp.Compile("^(?:" + m.Value + ")$"); err == nil {
					compiledRegex[i] = re
				}
			}
		}
	}

	matchesResiduals := func(ts *timeSeries) bool {
		if !hasResidualMatchers {
			return true
		}
		for i, m := range matchers {
			if m.Op == MatchEqual && m.Value != "" {
				continue // Already verified via exact posting-set intersection
			}
			actual := ts.Labels[m.Name]
			switch m.Op {
			case MatchEqual:
				if actual != m.Value {
					return false
				}
			case MatchNotEqual:
				if actual == m.Value {
					return false
				}
			case MatchRegex:
				if compiledRegex == nil || compiledRegex[i] == nil || !compiledRegex[i].MatchString(actual) {
					return false
				}
			case MatchNotRegex:
				if compiledRegex != nil && compiledRegex[i] != nil && compiledRegex[i].MatchString(actual) {
					return false
				}
			}
		}
		return true
	}

	var matched []*timeSeries
	if smallestIdx >= 0 {
		smallest := sets[smallestIdx]
		matched = make([]*timeSeries, 0, len(smallest))
		for sKey := range smallest {
			inAll := true
			for idx, other := range sets {
				if idx == smallestIdx {
					continue
				}
				if _, ok := other[sKey]; !ok {
					inAll = false
					break
				}
			}
			if !inAll {
				continue
			}
			ts := e.seriesByKey[sKey]
			if ts != nil && matchesResiduals(ts) {
				matched = append(matched, ts)
			}
		}
	} else {
		matched = make([]*timeSeries, 0, len(e.seriesByKey))
		for _, ts := range e.seriesByKey {
			if ts != nil && matchesResiduals(ts) {
				matched = append(matched, ts)
			}
		}
	}

	if len(matched) > 1 {
		sort.Slice(matched, func(i, j int) bool {
			return matched[i].SeriesKey < matched[j].SeriesKey
		})
	}
	return matched
}

// ============================================================================
// 3. PromQL-Style Instant & Range Query Evaluator
// ============================================================================

// PromQLVectorSample represents an evaluated instant vector element.
type PromQLVectorSample struct {
	SeriesKey   string            `json:"series_key"`
	Metric      string            `json:"metric"`
	Labels      map[string]string `json:"labels"`
	TimestampMs int64             `json:"timestamp_ms"`
	Value       float64           `json:"value"`
}

// PromQLMatrixSeries represents an evaluated range vector over [startMs, endMs].
type PromQLMatrixSeries struct {
	SeriesKey string            `json:"series_key"`
	Metric    string            `json:"metric"`
	Labels    map[string]string `json:"labels"`
	Samples   []Sample          `json:"samples"`
}

type parsedPromQL struct {
	OuterAgg    string // sum, avg, min, max, count
	GroupBy     []string
	RangeFunc   string  // rate, increase, avg_over_time, max_over_time, min_over_time, sum_over_time, stddev_over_time, last_over_time, quantile_over_time
	Quantile    float64 // 0..1 when RangeFunc == "quantile_over_time"
	Metric      string
	Matchers    []LabelMatcher
	RangeWindow time.Duration
}

// ParsePromQL parses a PromQL-style query expression such as:
//   - `http_requests_total{env="prod",method=~"GET|POST"}`
//   - `rate(http_requests_total{env="prod"}[5m])`
//   - `quantile_over_time(0.95, http_latency_ms{env="prod"}[5m])`
//   - `sum(rate(http_requests_total{env="prod"}[5m])) by (service)`
func ParsePromQL(expr string) (parsedPromQL, error) {
	s := strings.TrimSpace(expr)
	if s == "" {
		return parsedPromQL{}, fmt.Errorf("%w: empty expression", ErrPromQLSyntax)
	}
	var out parsedPromQL

	upper := strings.ToUpper(s)
	if byIdx := strings.LastIndex(upper, " BY "); byIdx > 0 {
		byTail := strings.TrimSpace(s[byIdx+4:])
		s = strings.TrimSpace(s[:byIdx])
		byTail = strings.TrimPrefix(strings.TrimSuffix(byTail, ")"), "(")
		for _, part := range strings.Split(byTail, ",") {
			if clean := strings.TrimSpace(part); clean != "" {
				out.GroupBy = append(out.GroupBy, clean)
			}
		}
	}

	lowerS := strings.ToLower(s)
	for _, agg := range []string{"sum", "avg", "min", "max", "count"} {
		prefix := agg + "("
		if strings.HasPrefix(lowerS, prefix) && strings.HasSuffix(s, ")") {
			out.OuterAgg = agg
			s = strings.TrimSpace(s[len(prefix) : len(s)-1])
			lowerS = strings.ToLower(s)
			break
		}
	}

	if strings.HasPrefix(lowerS, "quantile_over_time(") && strings.HasSuffix(s, ")") {
		inner := strings.TrimSpace(s[len("quantile_over_time(") : len(s)-1])
		comma := strings.IndexByte(inner, ',')
		if comma <= 0 {
			return parsedPromQL{}, fmt.Errorf("%w: quantile_over_time requires (phi, selector[window])", ErrPromQLSyntax)
		}
		qVal, err := strconv.ParseFloat(strings.TrimSpace(inner[:comma]), 64)
		if err != nil || math.IsNaN(qVal) || qVal < 0 || qVal > 1 {
			return parsedPromQL{}, fmt.Errorf("%w: invalid quantile %q", ErrPromQLSyntax, inner[:comma])
		}
		out.RangeFunc = "quantile_over_time"
		out.Quantile = qVal
		s = strings.TrimSpace(inner[comma+1:])
	} else {
		shorthandQuantiles := map[string]float64{
			"p50_over_time": 0.50,
			"p90_over_time": 0.90,
			"p95_over_time": 0.95,
			"p99_over_time": 0.99,
		}
		matchedShorthand := false
		for fn, q := range shorthandQuantiles {
			prefix := fn + "("
			if strings.HasPrefix(lowerS, prefix) && strings.HasSuffix(s, ")") {
				out.RangeFunc = "quantile_over_time"
				out.Quantile = q
				s = strings.TrimSpace(s[len(prefix) : len(s)-1])
				matchedShorthand = true
				break
			}
		}
		if !matchedShorthand {
			for _, fn := range []string{
				"rate", "increase",
				"avg_over_time", "max_over_time", "min_over_time", "sum_over_time",
				"stddev_over_time", "last_over_time",
			} {
				prefix := fn + "("
				if strings.HasPrefix(lowerS, prefix) && strings.HasSuffix(s, ")") {
					out.RangeFunc = fn
					s = strings.TrimSpace(s[len(prefix) : len(s)-1])
					break
				}
			}
		}
	}

	if openBr := strings.LastIndexByte(s, '['); openBr > 0 && strings.HasSuffix(s, "]") {
		durStr := strings.TrimSpace(s[openBr+1 : len(s)-1])
		s = strings.TrimSpace(s[:openBr])
		d, err := time.ParseDuration(durStr)
		if err != nil || d <= 0 {
			return parsedPromQL{}, fmt.Errorf("%w: invalid range window [%s]", ErrPromQLSyntax, durStr)
		}
		out.RangeWindow = d
	}

	if openCurly := strings.IndexByte(s, '{'); openCurly >= 0 {
		if !strings.HasSuffix(s, "}") {
			return parsedPromQL{}, fmt.Errorf("%w: unclosed '{' in %q", ErrPromQLSyntax, s)
		}
		out.Metric = strings.TrimSpace(s[:openCurly])
		inner := strings.TrimSpace(s[openCurly+1 : len(s)-1])
		if inner != "" {
			matchers, err := parseLabelMatchers(inner)
			if err != nil {
				return parsedPromQL{}, err
			}
			out.Matchers = matchers
		}
	} else {
		out.Metric = strings.TrimSpace(s)
	}

	if out.Metric == "" {
		return parsedPromQL{}, fmt.Errorf("%w: missing metric name", ErrPromQLSyntax)
	}
	return out, nil
}

func parseLabelMatchers(inner string) ([]LabelMatcher, error) {
	parts := strings.Split(inner, ",")
	out := make([]LabelMatcher, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		var foundOp MatchOp
		var opIdx int
		for _, op := range []MatchOp{MatchRegex, MatchNotRegex, MatchNotEqual, MatchEqual} {
			if idx := strings.Index(p, string(op)); idx > 0 {
				foundOp = op
				opIdx = idx
				break
			}
		}
		if foundOp == "" {
			return nil, fmt.Errorf("%w: invalid label matcher %q", ErrPromQLSyntax, p)
		}
		name := strings.TrimSpace(p[:opIdx])
		val := strings.TrimSpace(p[opIdx+len(foundOp):])
		val = strings.Trim(val, `"'`)
		out = append(out, LabelMatcher{Name: name, Op: foundOp, Value: val})
	}
	return out, nil
}

// QueryInstant evaluates a PromQL expression at evaluationTimestampMs.
func (e *Engine) QueryInstant(expr string, evaluationTimestampMs int64) ([]PromQLVectorSample, error) {
	if e.closed.Load() {
		return nil, ErrEngineClosed
	}
	if evaluationTimestampMs <= 0 {
		evaluationTimestampMs = time.Now().UTC().UnixMilli()
	}
	parsed, err := ParsePromQL(expr)
	if err != nil {
		return nil, err
	}

	lookbackMs := int64(5 * time.Minute / time.Millisecond)
	if parsed.RangeWindow > 0 {
		lookbackMs = parsed.RangeWindow.Milliseconds()
	}
	minMs := evaluationTimestampMs - lookbackMs

	var budgetPtr *int
	if e.opts.MaxSamplesPerQuery > 0 {
		b := e.opts.MaxSamplesPerQuery
		budgetPtr = &b
	}

	e.mu.RLock()
	matched := e.selectSeriesLocked(parsed.Metric, parsed.Matchers)
	rawVec := make([]PromQLVectorSample, 0, len(matched))
	for _, ts := range matched {
		samples, bErr := ts.allSamplesBoundedLocked(minMs, evaluationTimestampMs, budgetPtr)
		if bErr != nil {
			e.mu.RUnlock()
			e.queriesRejected.Add(1)
			return nil, bErr
		}
		if len(samples) == 0 {
			continue
		}
		val, ok := evalRangeSamples(samples, parsed.RangeFunc, parsed.Quantile, lookbackMs)
		if !ok {
			continue
		}
		lblCopy := make(map[string]string, len(ts.Labels))
		for k, v := range ts.Labels {
			lblCopy[k] = v
		}
		rawVec = append(rawVec, PromQLVectorSample{
			SeriesKey:   ts.SeriesKey,
			Metric:      ts.MetricName,
			Labels:      lblCopy,
			TimestampMs: evaluationTimestampMs,
			Value:       val,
		})
	}
	e.mu.RUnlock()

	if parsed.OuterAgg == "" {
		return rawVec, nil
	}
	return aggregateVector(rawVec, parsed.OuterAgg, parsed.GroupBy, evaluationTimestampMs), nil
}

// QueryRange evaluates a PromQL expression across [startMs, endMs] at stepMs intervals,
// decoding each matched series's sample span once instead of re-decompressing chunks on every step.
func (e *Engine) QueryRange(expr string, startMs, endMs, stepMs int64) ([]PromQLMatrixSeries, error) {
	if e.closed.Load() {
		return nil, ErrEngineClosed
	}
	if stepMs <= 0 {
		stepMs = 15_000
	}
	parsed, err := ParsePromQL(expr)
	if err != nil {
		return nil, err
	}
	if endMs < startMs {
		return nil, nil
	}

	lookbackMs := int64(5 * time.Minute / time.Millisecond)
	if parsed.RangeWindow > 0 {
		lookbackMs = parsed.RangeWindow.Milliseconds()
	}

	var budgetPtr *int
	if e.opts.MaxSamplesPerQuery > 0 {
		b := e.opts.MaxSamplesPerQuery
		budgetPtr = &b
	}

	type seriesWindow struct {
		key     string
		metric  string
		labels  map[string]string
		samples []Sample
	}

	e.mu.RLock()
	matched := e.selectSeriesLocked(parsed.Metric, parsed.Matchers)
	windows := make([]seriesWindow, 0, len(matched))
	for _, ts := range matched {
		samps, bErr := ts.allSamplesBoundedLocked(startMs-lookbackMs, endMs, budgetPtr)
		if bErr != nil {
			e.mu.RUnlock()
			e.queriesRejected.Add(1)
			return nil, bErr
		}
		if len(samps) == 0 {
			continue
		}
		lblCopy := make(map[string]string, len(ts.Labels))
		for k, v := range ts.Labels {
			lblCopy[k] = v
		}
		windows = append(windows, seriesWindow{
			key:     ts.SeriesKey,
			metric:  ts.MetricName,
			labels:  lblCopy,
			samples: samps,
		})
	}
	e.mu.RUnlock()

	byKey := make(map[string]*PromQLMatrixSeries)
	var order []string

	for ts := startMs; ts <= endMs; ts += stepMs {
		minStepMs := ts - lookbackMs
		rawVec := make([]PromQLVectorSample, 0, len(windows))
		for i := range windows {
			w := &windows[i]
			lo := sort.Search(len(w.samples), func(idx int) bool { return w.samples[idx].TimestampMs >= minStepMs })
			hi := sort.Search(len(w.samples), func(idx int) bool { return w.samples[idx].TimestampMs > ts })
			if lo >= hi {
				continue
			}
			val, ok := evalRangeSamples(w.samples[lo:hi], parsed.RangeFunc, parsed.Quantile, lookbackMs)
			if !ok {
				continue
			}
			rawVec = append(rawVec, PromQLVectorSample{
				SeriesKey:   w.key,
				Metric:      w.metric,
				Labels:      w.labels,
				TimestampMs: ts,
				Value:       val,
			})
		}
		stepVec := rawVec
		if parsed.OuterAgg != "" {
			stepVec = aggregateVector(rawVec, parsed.OuterAgg, parsed.GroupBy, ts)
		}
		for _, pt := range stepVec {
			ms, exists := byKey[pt.SeriesKey]
			if !exists {
				ms = &PromQLMatrixSeries{
					SeriesKey: pt.SeriesKey,
					Metric:    pt.Metric,
					Labels:    pt.Labels,
				}
				byKey[pt.SeriesKey] = ms
				order = append(order, pt.SeriesKey)
			}
			ms.Samples = append(ms.Samples, Sample{TimestampMs: ts, Value: pt.Value})
		}
	}

	out := make([]PromQLMatrixSeries, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	return out, nil
}

func evalRangeSamples(samples []Sample, fn string, quantile float64, windowMs int64) (float64, bool) {
	if len(samples) == 0 {
		return 0, false
	}
	switch fn {
	case "", "last_over_time":
		return samples[len(samples)-1].Value, true
	case "rate", "increase":
		if len(samples) < 2 {
			return 0, false
		}
		var totalIncrease float64
		for i := 1; i < len(samples); i++ {
			diff := samples[i].Value - samples[i-1].Value
			if diff >= 0 {
				totalIncrease += diff
			} else {
				totalIncrease += samples[i].Value
			}
		}
		spanSec := float64(samples[len(samples)-1].TimestampMs-samples[0].TimestampMs) / 1000.0
		if spanSec <= 0 {
			return 0, false
		}
		if fn == "increase" {
			windowSec := float64(windowMs) / 1000.0
			if windowSec <= 0 {
				windowSec = spanSec
			}
			return (totalIncrease / spanSec) * windowSec, true
		}
		return totalIncrease / spanSec, true
	case "avg_over_time":
		sum := 0.0
		for _, s := range samples {
			sum += s.Value
		}
		return sum / float64(len(samples)), true
	case "sum_over_time":
		sum := 0.0
		for _, s := range samples {
			sum += s.Value
		}
		return sum, true
	case "min_over_time":
		m := samples[0].Value
		for _, s := range samples[1:] {
			if s.Value < m {
				m = s.Value
			}
		}
		return m, true
	case "max_over_time":
		m := samples[0].Value
		for _, s := range samples[1:] {
			if s.Value > m {
				m = s.Value
			}
		}
		return m, true
	case "stddev_over_time":
		mean := 0.0
		for _, s := range samples {
			mean += s.Value
		}
		mean /= float64(len(samples))
		variance := 0.0
		for _, s := range samples {
			d := s.Value - mean
			variance += d * d
		}
		return math.Sqrt(variance / float64(len(samples))), true
	case "quantile_over_time":
		vals := make([]float64, len(samples))
		for i, s := range samples {
			vals[i] = s.Value
		}
		sort.Float64s(vals)
		if len(vals) == 1 {
			return vals[0], true
		}
		pos := quantile * float64(len(vals)-1)
		lo := int(math.Floor(pos))
		hi := int(math.Ceil(pos))
		if lo == hi {
			return vals[lo], true
		}
		frac := pos - float64(lo)
		return vals[lo]*(1.0-frac) + vals[hi]*frac, true
	default:
		return samples[len(samples)-1].Value, true
	}
}

func aggregateVector(vec []PromQLVectorSample, agg string, groupBy []string, tsMs int64) []PromQLVectorSample {
	if len(vec) == 0 {
		return nil
	}
	type bucket struct {
		labels map[string]string
		vals   []float64
	}
	buckets := make(map[string]*bucket)
	var keys []string

	for _, item := range vec {
		grpLabels := make(map[string]string, len(groupBy))
		for _, gk := range groupBy {
			grpLabels[gk] = item.Labels[gk]
		}
		gKey, _ := canonicalSeriesKey(agg, grpLabels)
		b, exists := buckets[gKey]
		if !exists {
			b = &bucket{labels: grpLabels}
			buckets[gKey] = b
			keys = append(keys, gKey)
		}
		b.vals = append(b.vals, item.Value)
	}
	sort.Strings(keys)

	out := make([]PromQLVectorSample, 0, len(keys))
	for _, k := range keys {
		b := buckets[k]
		var res float64
		switch agg {
		case "sum":
			for _, v := range b.vals {
				res += v
			}
		case "avg":
			for _, v := range b.vals {
				res += v
			}
			res /= float64(len(b.vals))
		case "min":
			res = b.vals[0]
			for _, v := range b.vals[1:] {
				if v < res {
					res = v
				}
			}
		case "max":
			res = b.vals[0]
			for _, v := range b.vals[1:] {
				if v > res {
					res = v
				}
			}
		case "count":
			res = float64(len(b.vals))
		}
		out = append(out, PromQLVectorSample{
			SeriesKey:   k,
			Metric:      agg,
			Labels:      b.labels,
			TimestampMs: tsMs,
			Value:       res,
		})
	}
	return out
}

// DetailedStats returns typed diagnostic and WAL durability metrics for the TSDB engine.
func (e *Engine) DetailedStats() EngineStats {
	e.mu.RLock()
	totalChunks := 0
	for _, ts := range e.seriesByKey {
		totalChunks += len(ts.Chunks)
	}
	st := EngineStats{
		SeriesCount:        len(e.seriesByKey),
		MetricCount:        len(e.metricSeries),
		ChunkCount:         totalChunks,
		LabelKeys:          len(e.postings),
		MaxSeries:          e.opts.MaxSeries,
		MaxSamplesPerQuery: e.opts.MaxSamplesPerQuery,
		SamplesIngested:    e.samplesIngested.Load(),
		SeriesRejected:     e.seriesRejected.Load(),
		QueriesRejected:    e.queriesRejected.Load(),
	}
	if e.wal != nil {
		st.WALEnabled = true
		st.WALRecordsWritten = e.wal.recordsWritten.Load()
		st.WALBytesWritten = e.wal.bytesWritten.Load()
		st.WALCheckpoints = e.wal.checkpoints.Load()
		st.WALTornBytesTrimmed = e.wal.tornBytesTrimmed.Load()
	}
	e.mu.RUnlock()
	return st
}

// Stats returns diagnostic counts for the TSDB engine.
func (e *Engine) Stats() map[string]any {
	st := e.DetailedStats()
	return map[string]any{
		"series_count":          st.SeriesCount,
		"metric_count":          st.MetricCount,
		"chunk_count":           st.ChunkCount,
		"label_keys":            st.LabelKeys,
		"samples_ingested":      st.SamplesIngested,
		"series_rejected":       st.SeriesRejected,
		"queries_rejected":      st.QueriesRejected,
		"wal_enabled":           st.WALEnabled,
		"wal_records_written":   st.WALRecordsWritten,
		"wal_bytes_written":     st.WALBytesWritten,
		"wal_checkpoints":       st.WALCheckpoints,
		"wal_torn_bytes_trimmed": st.WALTornBytesTrimmed,
	}
}

// FormatPrometheusExposition formats the latest value of all series in Prometheus text exposition format
// in O(series) using tracked per-series lastSample without decompressing historical Gorilla chunks.
func (e *Engine) FormatPrometheusExposition() string {
	e.mu.RLock()
	var keys []string
	if !e.keysDirty {
		keys = e.sortedSeriesKeys
	}
	e.mu.RUnlock()

	if keys == nil {
		e.mu.Lock()
		if e.keysDirty {
			sort.Strings(e.sortedSeriesKeys)
			e.keysDirty = false
		}
		keys = e.sortedSeriesKeys
		e.mu.Unlock()
	}

	e.mu.RLock()
	defer e.mu.RUnlock()
	if len(keys) == 0 {
		return ""
	}

	var b strings.Builder
	b.Grow(len(keys) * 64)
	var numBuf [64]byte

	for _, k := range keys {
		ts := e.seriesByKey[k]
		if ts == nil || !ts.hasLast {
			continue
		}
		last := ts.lastSample
		b.WriteString(ts.SeriesKey)
		b.WriteByte(' ')
		fb := strconv.AppendFloat(numBuf[:0], last.Value, 'f', -1, 64)
		b.Write(fb)
		b.WriteByte(' ')
		ib := strconv.AppendInt(numBuf[:0], last.TimestampMs, 10)
		b.Write(ib)
		b.WriteByte('\n')
	}
	return b.String()
}
