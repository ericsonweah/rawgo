package tsdb

import (
	"errors"
	"fmt"
	"math"
	"math/bits"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidMetricName = errors.New("tsdb: invalid metric name")
	ErrPromQLSyntax      = errors.New("tsdb: invalid PromQL expression")
	ErrCorruptChunk      = errors.New("tsdb: corrupt Gorilla compressed chunk")
)

// Sample represents a single (timestampMillis, value) data point.
type Sample struct {
	TimestampMs int64   `json:"timestamp_ms"`
	Value       float64 `json:"value"`
}

// ============================================================================
// 1. Facebook Gorilla-Style Delta-of-Delta Timestamp & XOR Float64 Bit-Packer
// ============================================================================

type bitWriter struct {
	buf      []byte
	bitCount uint8 // bits used in last byte (0..8)
}

func newBitWriter() *bitWriter {
	return &bitWriter{bitCount: 8}
}

func (w *bitWriter) writeBit(bit uint8) {
	if w.bitCount == 8 {
		w.buf = append(w.buf, 0)
		w.bitCount = 0
	}
	if bit != 0 {
		w.buf[len(w.buf)-1] |= 1 << (7 - w.bitCount)
	}
	w.bitCount++
}

func (w *bitWriter) writeBits(val uint64, numBits int) {
	for i := numBits - 1; i >= 0; i-- {
		w.writeBit(uint8((val >> uint(i)) & 1))
	}
}

func (w *bitWriter) bytes() []byte {
	out := make([]byte, len(w.buf))
	copy(out, w.buf)
	return out
}

type bitReader struct {
	buf     []byte
	bytePos int
	bitPos  uint8
}

func newBitReader(data []byte) *bitReader {
	return &bitReader{buf: data}
}

func (r *bitReader) readBit() (uint8, error) {
	if r.bytePos >= len(r.buf) {
		return 0, ErrCorruptChunk
	}
	bit := (r.buf[r.bytePos] >> (7 - r.bitPos)) & 1
	r.bitPos++
	if r.bitPos == 8 {
		r.bitPos = 0
		r.bytePos++
	}
	return bit, nil
}

func (r *bitReader) readBits(numBits int) (uint64, error) {
	var val uint64
	for i := 0; i < numBits; i++ {
		b, err := r.readBit()
		if err != nil {
			return 0, err
		}
		val = (val << 1) | uint64(b)
	}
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
	bw := newBitWriter()
	bw.writeBits(uint64(len(samples)), 32)

	// Sample 0: full 64-bit timestamp + full 64-bit IEEE-754 float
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

		// Gorilla delta-of-delta timestamp encoding (using ZigZag for signed compact buckets)
		if dod == 0 {
			bw.writeBit(0) // '0' -> dod == 0
		} else {
			zz := encodeZigZag64(dod)
			switch {
			case zz < (1 << 7):
				bw.writeBits(0b10, 2)
				bw.writeBits(zz, 7)
			case zz < (1 << 14):
				bw.writeBits(0b110, 3)
				bw.writeBits(zz, 14)
			case zz < (1 << 24):
				bw.writeBits(0b1110, 4)
				bw.writeBits(zz, 24)
			default:
				bw.writeBits(0b1111, 4)
				bw.writeBits(zz, 64)
			}
		}

		// Gorilla XOR IEEE-754 float64 value encoding
		curVal := math.Float64bits(samples[i].Value)
		xor := curVal ^ prevVal
		prevVal = curVal

		if xor == 0 {
			bw.writeBit(0) // identical value -> 1 bit!
			continue
		}
		bw.writeBit(1)
		leading := uint8(bits.LeadingZeros64(xor))
		if leading > 31 {
			leading = 31
		}
		trailing := uint8(bits.TrailingZeros64(xor))

		if prevLeading != 0xff && leading >= prevLeading && trailing >= prevTrailing {
			// Control bit '0': reuse previous [prevLeading, prevTrailing] window
			bw.writeBit(0)
			sigBits := 64 - int(prevLeading) - int(prevTrailing)
			bw.writeBits(xor>>prevTrailing, sigBits)
		} else {
			// Control bit '1': write 5-bit leading zeros, 6-bit (sigBits-1), then significant bits
			bw.writeBit(1)
			sigBits := 64 - int(leading) - int(trailing)
			bw.writeBits(uint64(leading), 5)
			bw.writeBits(uint64(sigBits-1), 6)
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
	br := newBitReader(chunk.Data)
	countU64, err := br.readBits(32)
	if err != nil {
		return nil, err
	}
	count := int(countU64)
	if count <= 0 {
		return nil, nil
	}

	t0U64, err := br.readBits(64)
	if err != nil {
		return nil, err
	}
	v0U64, err := br.readBits(64)
	if err != nil {
		return nil, err
	}

	out := make([]Sample, count)
	prevTS := int64(t0U64)
	var prevDelta int64
	prevVal := v0U64
	var prevLeading, prevTrailing uint8

	out[0] = Sample{
		TimestampMs: prevTS,
		Value:       math.Float64frombits(prevVal),
	}

	for i := 1; i < count; i++ {
		// Decode timestamp delta-of-delta
		b0, err := br.readBit()
		if err != nil {
			return nil, err
		}
		var dod int64
		if b0 == 1 {
			b1, err := br.readBit()
			if err != nil {
				return nil, err
			}
			if b1 == 0 {
				zz, err := br.readBits(7)
				if err != nil {
					return nil, err
				}
				dod = decodeZigZag64(zz)
			} else {
				b2, err := br.readBit()
				if err != nil {
					return nil, err
				}
				if b2 == 0 {
					zz, err := br.readBits(14)
					if err != nil {
						return nil, err
					}
					dod = decodeZigZag64(zz)
				} else {
					b3, err := br.readBit()
					if err != nil {
						return nil, err
					}
					if b3 == 0 {
						zz, err := br.readBits(24)
						if err != nil {
							return nil, err
						}
						dod = decodeZigZag64(zz)
					} else {
						zz, err := br.readBits(64)
						if err != nil {
							return nil, err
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

		// Decode XOR float64
		vb0, err := br.readBit()
		if err != nil {
			return nil, err
		}
		if vb0 == 1 {
			ctrl, err := br.readBit()
			if err != nil {
				return nil, err
			}
			if ctrl == 0 {
				sigBits := 64 - int(prevLeading) - int(prevTrailing)
				bitsVal, err := br.readBits(sigBits)
				if err != nil {
					return nil, err
				}
				prevVal ^= bitsVal << prevTrailing
			} else {
				leadU, err := br.readBits(5)
				if err != nil {
					return nil, err
				}
				sigMinusOne, err := br.readBits(6)
				if err != nil {
					return nil, err
				}
				sigBits := int(sigMinusOne) + 1
				trailing := uint8(64 - int(leadU) - sigBits)
				bitsVal, err := br.readBits(sigBits)
				if err != nil {
					return nil, err
				}
				prevLeading = uint8(leadU)
				prevTrailing = trailing
				prevVal ^= bitsVal << trailing
			}
		}

		out[i] = Sample{
			TimestampMs: ts,
			Value:       math.Float64frombits(prevVal),
		}
	}

	return out, nil
}

// ============================================================================
// 2. Inverted Tag/Label Postings Index & Time-Series Engine
// ============================================================================

// MatchOp defines a PromQL label matcher operator.
type MatchOp string

const (
	MatchEqual       MatchOp = "="
	MatchNotEqual    MatchOp = "!="
	MatchRegex       MatchOp = "=~"
	MatchNotRegex    MatchOp = "!~"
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
	SeriesKey  string
	MetricName string
	Labels     map[string]string
	Samples    []Sample
	Chunks     []GorillaChunk
}

// Engine is a concurrency-safe Time-Series Database with Gorilla chunk compression,
// inverted label postings index, downsampling compaction, and PromQL query execution.
type Engine struct {
	mu           sync.RWMutex
	chunkSize    int
	seriesByKey  map[string]*timeSeries
	postings     map[string]map[string]map[string]struct{} // labelName -> labelValue -> set of seriesKey
	metricSeries map[string]map[string]struct{}            // metricName -> set of seriesKey
}

// NewEngine creates a new TSDB Engine.
func NewEngine() *Engine {
	return &Engine{
		chunkSize:    64,
		seriesByKey:  make(map[string]*timeSeries),
		postings:     make(map[string]map[string]map[string]struct{}),
		metricSeries: make(map[string]map[string]struct{}),
	}
}

func canonicalSeriesKey(metric string, labels map[string]string) (string, map[string]string) {
	cleanLabels := make(map[string]string, len(labels)+1)
	keys := make([]string, 0, len(labels))
	for k, v := range labels {
		ck := strings.TrimSpace(k)
		if ck == "" || ck == "__name__" {
			continue
		}
		cleanLabels[ck] = strings.TrimSpace(v)
		keys = append(keys, ck)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(metric)
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(k)
		b.WriteString(`="`)
		b.WriteString(cleanLabels[k])
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String(), cleanLabels
}

// Ingest appends a sample (timestampMs, value) to the series identified by metric and labels.
func (e *Engine) Ingest(metric string, labels map[string]string, timestampMs int64, value float64) error {
	metric = strings.TrimSpace(metric)
	if metric == "" {
		return ErrInvalidMetricName
	}
	if timestampMs <= 0 {
		timestampMs = time.Now().UTC().UnixMilli()
	}

	sKey, normLabels := canonicalSeriesKey(metric, labels)

	e.mu.Lock()
	defer e.mu.Unlock()

	ts, exists := e.seriesByKey[sKey]
	if !exists {
		ts = &timeSeries{
			SeriesKey:  sKey,
			MetricName: metric,
			Labels:     normLabels,
		}
		e.seriesByKey[sKey] = ts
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
	}

	// Keep samples ordered by timestamp
	n := len(ts.Samples)
	if n == 0 || timestampMs >= ts.Samples[n-1].TimestampMs {
		ts.Samples = append(ts.Samples, Sample{TimestampMs: timestampMs, Value: value})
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

	if len(ts.Samples) >= e.chunkSize {
		chunk := EncodeGorillaChunk(ts.Samples)
		ts.Chunks = append(ts.Chunks, chunk)
		ts.Samples = nil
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

func (ts *timeSeries) allSamplesLocked(minMs, maxMs int64) []Sample {
	var out []Sample
	for _, ch := range ts.Chunks {
		if ch.MaxTimestamp < minMs || ch.MinTimestamp > maxMs {
			continue
		}
		decoded, err := DecodeGorillaChunk(ch)
		if err != nil {
			continue
		}
		for _, s := range decoded {
			if s.TimestampMs >= minMs && s.TimestampMs <= maxMs {
				out = append(out, s)
			}
		}
	}
	for _, s := range ts.Samples {
		if s.TimestampMs >= minMs && s.TimestampMs <= maxMs {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TimestampMs < out[j].TimestampMs })
	return out
}

// Downsample aggregates samples for matching series into fixed stepMs rollup buckets over [startMs, endMs].
func (e *Engine) Downsample(metric string, matchers []LabelMatcher, startMs, endMs, stepMs int64) map[string][]RollupPoint {
	if stepMs <= 0 {
		stepMs = 60_000
	}
	e.mu.RLock()
	defer e.mu.RUnlock()

	matched := e.selectSeriesLocked(metric, matchers)
	result := make(map[string][]RollupPoint, len(matched))
	for _, ts := range matched {
		samples := ts.allSamplesLocked(startMs, endMs)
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

// CompactRetention removes samples and chunks older than cutoffMs and returns the number of dropped samples.
func (e *Engine) CompactRetention(cutoffMs int64) int {
	e.mu.Lock()
	defer e.mu.Unlock()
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
	}
	return dropped
}

func (e *Engine) selectSeriesLocked(metric string, matchers []LabelMatcher) []*timeSeries {
	metric = strings.TrimSpace(metric)
	var candidateKeys []string
	if metric != "" {
		for k := range e.metricSeries[metric] {
			candidateKeys = append(candidateKeys, k)
		}
	} else {
		for k := range e.seriesByKey {
			candidateKeys = append(candidateKeys, k)
		}
	}
	sort.Strings(candidateKeys)

	// Compile regex matchers once
	compiledRegex := make(map[int]*regexp.Regexp)
	for i, m := range matchers {
		if m.Op == MatchRegex || m.Op == MatchNotRegex {
			if re, err := regexp.Compile("^(?:" + m.Value + ")$"); err == nil {
				compiledRegex[i] = re
			}
		}
	}

	var matched []*timeSeries
	for _, sKey := range candidateKeys {
		ts := e.seriesByKey[sKey]
		if ts == nil {
			continue
		}
		ok := true
		for i, m := range matchers {
			actual := ts.Labels[m.Name]
			switch m.Op {
			case MatchEqual:
				// Fast inverted index check + equality check
				if actual != m.Value {
					ok = false
				}
			case MatchNotEqual:
				if actual == m.Value {
					ok = false
				}
			case MatchRegex:
				re := compiledRegex[i]
				if re == nil || !re.MatchString(actual) {
					ok = false
				}
			case MatchNotRegex:
				re := compiledRegex[i]
				if re != nil && re.MatchString(actual) {
					ok = false
				}
			}
			if !ok {
				break
			}
		}
		if ok {
			matched = append(matched, ts)
		}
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
	OuterAgg    string   // sum, avg, min, max, count
	GroupBy     []string // by (label1, label2)
	RangeFunc   string   // rate, increase, avg_over_time, max_over_time, min_over_time, sum_over_time
	Metric      string
	Matchers    []LabelMatcher
	RangeWindow time.Duration
}

// ParsePromQL parses a PromQL-style query expression such as:
//   - `http_requests_total{env="prod",method=~"GET|POST"}`
//   - `rate(http_requests_total{env="prod"}[5m])`
//   - `sum(rate(http_requests_total{env="prod"}[5m])) by (service)`
func ParsePromQL(expr string) (parsedPromQL, error) {
	s := strings.TrimSpace(expr)
	if s == "" {
		return parsedPromQL{}, fmt.Errorf("%w: empty expression", ErrPromQLSyntax)
	}
	var out parsedPromQL

	// Check for trailing "by (...)" or leading outer aggregation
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

	for _, agg := range []string{"sum", "avg", "min", "max", "count"} {
		prefix := agg + "("
		if strings.HasPrefix(strings.ToLower(s), prefix) && strings.HasSuffix(s, ")") {
			out.OuterAgg = agg
			s = strings.TrimSpace(s[len(prefix) : len(s)-1])
			break
		}
	}

	for _, fn := range []string{"rate", "increase", "avg_over_time", "max_over_time", "min_over_time", "sum_over_time"} {
		prefix := fn + "("
		if strings.HasPrefix(strings.ToLower(s), prefix) && strings.HasSuffix(s, ")") {
			out.RangeFunc = fn
			s = strings.TrimSpace(s[len(prefix) : len(s)-1])
			break
		}
	}

	// Optional [5m] range window
	if openBr := strings.LastIndexByte(s, '['); openBr > 0 && strings.HasSuffix(s, "]") {
		durStr := strings.TrimSpace(s[openBr+1 : len(s)-1])
		s = strings.TrimSpace(s[:openBr])
		d, err := time.ParseDuration(durStr)
		if err != nil || d <= 0 {
			return parsedPromQL{}, fmt.Errorf("%w: invalid range window [%s]", ErrPromQLSyntax, durStr)
		}
		out.RangeWindow = d
	}

	// Metric and {k="v"} label matchers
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
	var out []LabelMatcher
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
	if evaluationTimestampMs <= 0 {
		evaluationTimestampMs = time.Now().UTC().UnixMilli()
	}
	parsed, err := ParsePromQL(expr)
	if err != nil {
		return nil, err
	}

	e.mu.RLock()
	matched := e.selectSeriesLocked(parsed.Metric, parsed.Matchers)

	lookbackMs := int64(5 * time.Minute / time.Millisecond)
	if parsed.RangeWindow > 0 {
		lookbackMs = parsed.RangeWindow.Milliseconds()
	}
	minMs := evaluationTimestampMs - lookbackMs

	var rawVec []PromQLVectorSample
	for _, ts := range matched {
		samples := ts.allSamplesLocked(minMs, evaluationTimestampMs)
		if len(samples) == 0 {
			continue
		}
		val, ok := evalRangeSamples(samples, parsed.RangeFunc, lookbackMs)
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

// QueryRange evaluates a PromQL expression across [startMs, endMs] at stepMs intervals.
func (e *Engine) QueryRange(expr string, startMs, endMs, stepMs int64) ([]PromQLMatrixSeries, error) {
	if stepMs <= 0 {
		stepMs = 15_000
	}
	byKey := make(map[string]*PromQLMatrixSeries)
	var order []string

	for ts := startMs; ts <= endMs; ts += stepMs {
		vec, err := e.QueryInstant(expr, ts)
		if err != nil {
			return nil, err
		}
		for _, pt := range vec {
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

func evalRangeSamples(samples []Sample, fn string, windowMs int64) (float64, bool) {
	if len(samples) == 0 {
		return 0, false
	}
	switch fn {
	case "":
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
				// Counter reset handling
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

// Stats returns diagnostic counts for the TSDB engine.
func (e *Engine) Stats() map[string]any {
	e.mu.RLock()
	defer e.mu.RUnlock()
	totalChunks := 0
	for _, ts := range e.seriesByKey {
		totalChunks += len(ts.Chunks)
	}
	return map[string]any{
		"series_count": len(e.seriesByKey),
		"metric_count": len(e.metricSeries),
		"chunk_count":  totalChunks,
		"label_keys":   len(e.postings),
	}
}

// FormatPrometheusExposition formats the latest value of all series in Prometheus text exposition format.
func (e *Engine) FormatPrometheusExposition() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	keys := make([]string, 0, len(e.seriesByKey))
	for k := range e.seriesByKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	for _, k := range keys {
		ts := e.seriesByKey[k]
		samples := ts.allSamplesLocked(0, math.MaxInt64)
		if len(samples) == 0 {
			continue
		}
		last := samples[len(samples)-1]
		b.WriteString(ts.SeriesKey)
		b.WriteByte(' ')
		b.WriteString(strconv.FormatFloat(last.Value, 'f', -1, 64))
		b.WriteByte(' ')
		b.WriteString(strconv.FormatInt(last.TimestampMs, 10))
		b.WriteByte('\n')
	}
	return b.String()
}
