package monitor

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"sort"
	"strings"
	"sync"
	"time"
)

// =============================================================================
// 1. Facebook Gorilla Time-Series Bitstream Compression & Ring Buffers
//    (Pelkonen et al., "Gorilla: A Fast, Scalable, In-Memory Time Series Database")
// =============================================================================

// TSPoint represents a single (Timestamp, Value) observation in a time series.
// Timestamp is stored as Unix milliseconds (or caller-defined monotonic integer ticks).
type TSPoint struct {
	Timestamp int64   `json:"timestamp"`
	Value     float64 `json:"value"`
}

// GorillaStats reports compression efficiency metrics for a Gorilla-encoded chunk or series.
type GorillaStats struct {
	Series            string  `json:"series,omitempty"`
	PointCount        int     `json:"point_count"`
	ChunkCount        int     `json:"chunk_count"`
	UncompressedBytes int     `json:"uncompressed_bytes"`
	CompressedBytes   int     `json:"compressed_bytes"`
	BitsPerPoint      float64 `json:"bits_per_point"`
	CompressionRatio  float64 `json:"compression_ratio"`
}

// TSWindowSummary reports summary statistics and rate over a queried time window.
type TSWindowSummary struct {
	Series      string            `json:"series"`
	Labels      map[string]string `json:"labels,omitempty"`
	Count       int               `json:"count"`
	Min         float64           `json:"min"`
	Max         float64           `json:"max"`
	Mean        float64           `json:"mean"`
	StdDev      float64           `json:"std_dev"`
	Sum         float64           `json:"sum"`
	RatePerSec  float64           `json:"rate_per_sec"`
	First       TSPoint           `json:"first"`
	Last        TSPoint           `json:"last"`
	Compression GorillaStats      `json:"compression"`
}

// bitWriter packs variable-length bit sequences MSB-first into a byte slice.
type bitWriter struct {
	buf      []byte
	currByte byte
	bitsUsed uint8 // 0..7 bits used in currByte
}

func newBitWriter(capacityBytes int) *bitWriter {
	if capacityBytes <= 0 {
		capacityBytes = 64
	}
	return &bitWriter{
		buf: make([]byte, 0, capacityBytes),
	}
}

func (bw *bitWriter) writeBit(bit uint8) {
	if bit != 0 {
		bw.currByte |= 1 << (7 - bw.bitsUsed)
	}
	bw.bitsUsed++
	if bw.bitsUsed == 8 {
		bw.buf = append(bw.buf, bw.currByte)
		bw.currByte = 0
		bw.bitsUsed = 0
	}
}

func (bw *bitWriter) writeBits(val uint64, numBits int) {
	for i := numBits - 1; i >= 0; i-- {
		bit := uint8((val >> uint(i)) & 1)
		bw.writeBit(bit)
	}
}

func (bw *bitWriter) writeSignedBits(val int64, numBits int) {
	var mask uint64
	if numBits >= 64 {
		mask = ^uint64(0)
	} else {
		mask = (uint64(1) << uint(numBits)) - 1
	}
	bw.writeBits(uint64(val)&mask, numBits)
}

func (bw *bitWriter) bytes() []byte {
	out := make([]byte, len(bw.buf), len(bw.buf)+1)
	copy(out, bw.buf)
	if bw.bitsUsed > 0 {
		out = append(out, bw.currByte)
	}
	return out
}

func (bw *bitWriter) bitLength() int {
	return len(bw.buf)*8 + int(bw.bitsUsed)
}

// bitReader reads MSB-first variable-length bit sequences from a byte slice.
type bitReader struct {
	data    []byte
	byteIdx int
	bitIdx  uint8 // 0..7 within data[byteIdx]
}

func newBitReader(data []byte) *bitReader {
	return &bitReader{data: data}
}

func (br *bitReader) readBit() (uint8, error) {
	if br.byteIdx >= len(br.data) {
		return 0, errors.New("monitor: gorilla bitstream unexpected EOF")
	}
	b := (br.data[br.byteIdx] >> (7 - br.bitIdx)) & 1
	br.bitIdx++
	if br.bitIdx == 8 {
		br.bitIdx = 0
		br.byteIdx++
	}
	return b, nil
}

func (br *bitReader) readBits(numBits int) (uint64, error) {
	var val uint64
	for i := 0; i < numBits; i++ {
		b, err := br.readBit()
		if err != nil {
			return 0, err
		}
		val = (val << 1) | uint64(b)
	}
	return val, nil
}

func (br *bitReader) readSignedBits(numBits int) (int64, error) {
	u, err := br.readBits(numBits)
	if err != nil {
		return 0, err
	}
	if numBits >= 64 {
		return int64(u), nil
	}
	signBit := uint64(1) << uint(numBits-1)
	if (u & signBit) != 0 {
		// Sign-extend negative two's-complement integer
		u |= ^((uint64(1) << uint(numBits)) - 1)
	}
	return int64(u), nil
}

// GorillaChunk compresses a sequence of TSPoints using delta-of-delta timestamps
// and XOR leading/trailing zero float64 encoding.
type GorillaChunk struct {
	bw           *bitWriter
	count        int
	firstTS      int64
	lastTS       int64
	prevTS       int64
	prevDelta    int64
	prevValBits  uint64
	prevLeading  uint8
	prevTrailing uint8
}

// NewGorillaChunk creates an empty GorillaChunk ready to compress points.
func NewGorillaChunk() *GorillaChunk {
	return &GorillaChunk{
		bw:          newBitWriter(128),
		prevLeading: 0xff,
	}
}

// Append encodes a (ts, value) point into the Gorilla bitstream.
func (c *GorillaChunk) Append(ts int64, value float64) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return
	}
	valBits := math.Float64bits(value)

	if c.count == 0 {
		c.firstTS = ts
		c.lastTS = ts
		c.prevTS = ts
		c.prevValBits = valBits
		c.bw.writeSignedBits(ts, 64)
		c.bw.writeBits(valBits, 64)
		c.count = 1
		return
	}

	if c.count == 1 {
		delta := ts - c.prevTS
		c.prevDelta = delta
		c.prevTS = ts
		if ts > c.lastTS {
			c.lastTS = ts
		}
		if delta >= -8191 && delta <= 8192 {
			c.bw.writeBit(0)
			c.bw.writeSignedBits(delta, 14)
		} else {
			c.bw.writeBit(1)
			c.bw.writeSignedBits(delta, 64)
		}
	} else {
		delta := ts - c.prevTS
		dod := delta - c.prevDelta
		c.prevDelta = delta
		c.prevTS = ts
		if ts > c.lastTS {
			c.lastTS = ts
		}
		switch {
		case dod == 0:
			// '0' -> 1 bit
			c.bw.writeBit(0)
		case dod >= -63 && dod <= 64:
			// '10' + 7 bits -> 9 bits
			c.bw.writeBits(0b10, 2)
			c.bw.writeSignedBits(dod, 7)
		case dod >= -255 && dod <= 256:
			// '110' + 9 bits -> 12 bits
			c.bw.writeBits(0b110, 3)
			c.bw.writeSignedBits(dod, 9)
		case dod >= -2047 && dod <= 2048:
			// '1110' + 12 bits -> 16 bits
			c.bw.writeBits(0b1110, 4)
			c.bw.writeSignedBits(dod, 12)
		default:
			// '1111' + 64 bits -> 68 bits
			c.bw.writeBits(0b1111, 4)
			c.bw.writeSignedBits(dod, 64)
		}
	}

	// Compress IEEE-754 float64 via XOR with previous value
	xor := valBits ^ c.prevValBits
	c.prevValBits = valBits
	if xor == 0 {
		c.bw.writeBit(0)
	} else {
		c.bw.writeBit(1)
		leading := uint8(bits.LeadingZeros64(xor))
		if leading > 31 {
			leading = 31
		}
		trailing := uint8(bits.TrailingZeros64(xor))
		sigBits := 64 - leading - trailing
		if c.prevLeading != 0xff && leading >= c.prevLeading && trailing >= c.prevTrailing {
			// Reuse previous [prevLeading, 64-prevTrailing) window: control bit '0'
			c.bw.writeBit(0)
			prevSig := 64 - c.prevLeading - c.prevTrailing
			c.bw.writeBits(xor>>uint(c.prevTrailing), int(prevSig))
		} else {
			// New window: control bit '1' + 5-bit leading + 6-bit (sigBits-1) + sigBits payload
			c.bw.writeBit(1)
			c.bw.writeBits(uint64(leading), 5)
			c.bw.writeBits(uint64(sigBits-1), 6)
			c.bw.writeBits(xor>>uint(trailing), int(sigBits))
			c.prevLeading = leading
			c.prevTrailing = trailing
		}
	}

	c.count++
}

// Count returns the number of points encoded in the chunk.
func (c *GorillaChunk) Count() int {
	return c.count
}

// Bytes serializes the GorillaChunk with an 8-byte header ("GRLA" + uint32 count) followed by the bitstream.
func (c *GorillaChunk) Bytes() []byte {
	stream := c.bw.bytes()
	out := make([]byte, 8+len(stream))
	copy(out[0:4], "GRLA")
	binary.BigEndian.PutUint32(out[4:8], uint32(c.count))
	copy(out[8:], stream)
	return out
}

// Stats returns the GorillaStats for this chunk.
func (c *GorillaChunk) Stats() GorillaStats {
	uncomp := c.count * 16
	comp := 8 + len(c.bw.bytes())
	var bpp, ratio float64
	if c.count > 0 {
		bpp = float64(c.bw.bitLength()) / float64(c.count)
	}
	if comp > 0 && uncomp > 0 {
		ratio = float64(uncomp) / float64(comp)
	}
	return GorillaStats{
		PointCount:        c.count,
		ChunkCount:        1,
		UncompressedBytes: uncomp,
		CompressedBytes:   comp,
		BitsPerPoint:      bpp,
		CompressionRatio:  ratio,
	}
}

// Decode decodes all TSPoints stored in the GorillaChunk.
func (c *GorillaChunk) Decode() ([]TSPoint, error) {
	if c.count == 0 {
		return nil, nil
	}
	return DecompressPoints(c.Bytes())
}

// CompressPoints compresses a slice of TSPoints using the Gorilla bitstream format.
func CompressPoints(points []TSPoint) ([]byte, GorillaStats) {
	chunk := NewGorillaChunk()
	for _, pt := range points {
		chunk.Append(pt.Timestamp, pt.Value)
	}
	return chunk.Bytes(), chunk.Stats()
}

// DecompressPoints decodes a Gorilla-compressed byte slice produced by GorillaChunk.Bytes() or CompressPoints.
func DecompressPoints(raw []byte) ([]TSPoint, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) < 8 || string(raw[0:4]) != "GRLA" {
		return nil, errors.New("monitor: invalid gorilla chunk header")
	}
	count := int(binary.BigEndian.Uint32(raw[4:8]))
	if count == 0 {
		return nil, nil
	}
	br := newBitReader(raw[8:])
	out := make([]TSPoint, 0, count)

	firstTS, err := br.readSignedBits(64)
	if err != nil {
		return nil, err
	}
	firstValBits, err := br.readBits(64)
	if err != nil {
		return nil, err
	}
	out = append(out, TSPoint{
		Timestamp: firstTS,
		Value:     math.Float64frombits(firstValBits),
	})

	prevTS := firstTS
	var prevDelta int64
	prevValBits := firstValBits
	var prevLeading uint8 = 0xff
	var prevTrailing uint8

	for i := 1; i < count; i++ {
		var ts int64
		if i == 1 {
			hdr, err := br.readBit()
			if err != nil {
				return nil, err
			}
			var delta int64
			if hdr == 0 {
				delta, err = br.readSignedBits(14)
			} else {
				delta, err = br.readSignedBits(64)
			}
			if err != nil {
				return nil, err
			}
			prevDelta = delta
			ts = prevTS + delta
			prevTS = ts
		} else {
			b0, err := br.readBit()
			if err != nil {
				return nil, err
			}
			var dod int64
			if b0 == 0 {
				dod = 0
			} else {
				b1, err := br.readBit()
				if err != nil {
					return nil, err
				}
				if b1 == 0 {
					dod, err = br.readSignedBits(7)
				} else {
					b2, err := br.readBit()
					if err != nil {
						return nil, err
					}
					if b2 == 0 {
						dod, err = br.readSignedBits(9)
					} else {
						b3, err := br.readBit()
						if err != nil {
							return nil, err
						}
						if b3 == 0 {
							dod, err = br.readSignedBits(12)
						} else {
							dod, err = br.readSignedBits(64)
						}
					}
				}
				if err != nil {
					return nil, err
				}
			}
			delta := prevDelta + dod
			prevDelta = delta
			ts = prevTS + delta
			prevTS = ts
		}

		// Decode XOR float64 value
		vb0, err := br.readBit()
		if err != nil {
			return nil, err
		}
		if vb0 != 0 {
			vb1, err := br.readBit()
			if err != nil {
				return nil, err
			}
			if vb1 == 0 {
				if prevLeading == 0xff {
					return nil, errors.New("monitor: invalid gorilla value window state")
				}
				sigBits := int(64 - prevLeading - prevTrailing)
				meaningful, err := br.readBits(sigBits)
				if err != nil {
					return nil, err
				}
				xor := meaningful << uint(prevTrailing)
				prevValBits ^= xor
			} else {
				leadU, err := br.readBits(5)
				if err != nil {
					return nil, err
				}
				sigMinusOne, err := br.readBits(6)
				if err != nil {
					return nil, err
				}
				leading := uint8(leadU)
				sigBits := uint8(sigMinusOne) + 1
				if int(leading)+int(sigBits) > 64 {
					return nil, errors.New("monitor: corrupted gorilla value bit window")
				}
				trailing := 64 - leading - sigBits
				meaningful, err := br.readBits(int(sigBits))
				if err != nil {
					return nil, err
				}
				xor := meaningful << uint(trailing)
				prevValBits ^= xor
				prevLeading = leading
				prevTrailing = trailing
			}
		}

		out = append(out, TSPoint{
			Timestamp: ts,
			Value:     math.Float64frombits(prevValBits),
		})
	}

	return out, nil
}

// GorillaRingBuffer is a bounded ring buffer of Gorilla-compressed chunks for a single time series.
type GorillaRingBuffer struct {
	mu            sync.RWMutex
	name          string
	labels        map[string]string
	maxChunks     int
	chunkCapacity int
	sealed        []*GorillaChunk
	head          *GorillaChunk
	latest        TSPoint
	hasLatest     bool
}

// NewGorillaRingBuffer creates a GorillaRingBuffer retaining up to maxChunks * chunkCapacity points.
func NewGorillaRingBuffer(name string, labels map[string]string, maxChunks, chunkCapacity int) *GorillaRingBuffer {
	if maxChunks <= 0 {
		maxChunks = 16
	}
	if chunkCapacity <= 0 {
		chunkCapacity = 128
	}
	return &GorillaRingBuffer{
		name:          name,
		labels:        cloneStringMap(labels),
		maxChunks:     maxChunks,
		chunkCapacity: chunkCapacity,
		sealed:        make([]*GorillaChunk, 0, maxChunks),
		head:          NewGorillaChunk(),
	}
}

// Append records a (ts, value) observation into the ring buffer.
func (rb *GorillaRingBuffer) Append(ts int64, value float64) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return
	}
	rb.mu.Lock()
	defer rb.mu.Unlock()

	if rb.head.Count() >= rb.chunkCapacity {
		if len(rb.sealed) >= rb.maxChunks-1 {
			if rb.maxChunks <= 1 {
				rb.sealed = rb.sealed[:0]
			} else {
				copy(rb.sealed, rb.sealed[1:])
				rb.sealed = rb.sealed[:rb.maxChunks-2]
			}
		}
		if rb.maxChunks > 1 {
			rb.sealed = append(rb.sealed, rb.head)
		}
		rb.head = NewGorillaChunk()
	}
	rb.head.Append(ts, value)
	rb.latest = TSPoint{Timestamp: ts, Value: value}
	rb.hasLatest = true
}

// AppendNow records value at time.Now().UTC().UnixMilli().
func (rb *GorillaRingBuffer) AppendNow(value float64) {
	rb.Append(time.Now().UTC().UnixMilli(), value)
}

// Latest returns the most recently appended TSPoint.
func (rb *GorillaRingBuffer) Latest() (TSPoint, bool) {
	rb.mu.RLock()
	defer rb.mu.RUnlock()
	return rb.latest, rb.hasLatest
}

// AllPoints decodes and returns all points across sealed and active chunks in chronological order.
func (rb *GorillaRingBuffer) AllPoints() []TSPoint {
	return rb.Points(math.MinInt64, math.MaxInt64)
}

// Points decodes and returns all points with Timestamp in [startTS, endTS].
func (rb *GorillaRingBuffer) Points(startTS, endTS int64) []TSPoint {
	rb.mu.RLock()
	defer rb.mu.RUnlock()

	var out []TSPoint
	for _, ch := range rb.sealed {
		if ch.count == 0 || ch.lastTS < startTS || ch.firstTS > endTS {
			continue
		}
		pts, err := ch.Decode()
		if err != nil {
			continue
		}
		for _, pt := range pts {
			if pt.Timestamp >= startTS && pt.Timestamp <= endTS {
				out = append(out, pt)
			}
		}
	}
	if rb.head != nil && rb.head.count > 0 && rb.head.lastTS >= startTS && rb.head.firstTS <= endTS {
		pts, err := rb.head.Decode()
		if err == nil {
			for _, pt := range pts {
				if pt.Timestamp >= startTS && pt.Timestamp <= endTS {
					out = append(out, pt)
				}
			}
		}
	}
	return out
}

// Stats returns aggregate Gorilla compression statistics across all chunks in the ring buffer.
func (rb *GorillaRingBuffer) Stats() GorillaStats {
	rb.mu.RLock()
	defer rb.mu.RUnlock()

	var totalPts, totalChunks, uncomp, comp, totalBits int
	for _, ch := range rb.sealed {
		if ch.count > 0 {
			totalPts += ch.count
			totalChunks++
			uncomp += ch.count * 16
			comp += 8 + len(ch.bw.bytes())
			totalBits += ch.bw.bitLength()
		}
	}
	if rb.head != nil && rb.head.count > 0 {
		totalPts += rb.head.count
		totalChunks++
		uncomp += rb.head.count * 16
		comp += 8 + len(rb.head.bw.bytes())
		totalBits += rb.head.bw.bitLength()
	}
	var bpp, ratio float64
	if totalPts > 0 {
		bpp = float64(totalBits) / float64(totalPts)
	}
	if comp > 0 && uncomp > 0 {
		ratio = float64(uncomp) / float64(comp)
	}
	return GorillaStats{
		Series:            rb.name,
		PointCount:        totalPts,
		ChunkCount:        totalChunks,
		UncompressedBytes: uncomp,
		CompressedBytes:   comp,
		BitsPerPoint:      bpp,
		CompressionRatio:  ratio,
	}
}

// TimeSeriesDB manages named and dimensionally labeled GorillaRingBuffers.
type TimeSeriesDB struct {
	mu            sync.RWMutex
	maxChunks     int
	chunkCapacity int
	maxSeries     int
	series        map[string]*GorillaRingBuffer
}

// NewTimeSeriesDB creates a Gorilla-compressed TimeSeriesDB.
func NewTimeSeriesDB(maxChunks, chunkCapacity int) *TimeSeriesDB {
	if maxChunks <= 0 {
		maxChunks = 16
	}
	if chunkCapacity <= 0 {
		chunkCapacity = 128
	}
	return &TimeSeriesDB{
		maxChunks:     maxChunks,
		chunkCapacity: chunkCapacity,
		maxSeries:     DefaultMaxTotalSeries,
		series:        make(map[string]*GorillaRingBuffer),
	}
}

func formatSeriesIdentity(name string, labels Labels) (string, map[string]string) {
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "unnamed_series"
	}
	redacted := RedactMap(labels)
	if len(redacted) == 0 {
		return cleanName, nil
	}
	keys := make([]string, 0, len(redacted))
	for k := range redacted {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	sb.WriteString(cleanName)
	sb.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(k)
		sb.WriteString(`="`)
		sb.WriteString(escapePromLabelValue(redacted[k]))
		sb.WriteByte('"')
	}
	sb.WriteByte('}')
	return sb.String(), redacted
}

func appendSeriesIdentityBytes(dst []byte, cleanName string, pairs []sanitizedLabelPair) []byte {
	dst = append(dst, cleanName...)
	if len(pairs) == 0 {
		return dst
	}
	dst = append(dst, '{')
	dst = appendCanonicalLabelKey(dst, pairs)
	dst = append(dst, '}')
	return dst
}

// GetOrCreateSeries returns the GorillaRingBuffer for (name, labels).
func (db *TimeSeriesDB) GetOrCreateSeries(name string, labels ...Labels) *GorillaRingBuffer {
	var raw Labels
	if len(labels) > 0 {
		raw = labels[0]
	}
	if len(raw) <= 8 {
		cleanName := strings.TrimSpace(name)
		if cleanName == "" {
			cleanName = "unnamed_series"
		}
		if len(raw) == 0 {
			return db.getOrCreateFromBytes([]byte(cleanName), nil)
		}
		var pairStack [8]sanitizedLabelPair
		pairs := extractSortedPairsDefault(pairStack[:0], raw)
		var idStack [256]byte
		idBytes := appendSeriesIdentityBytes(idStack[:0], cleanName, pairs)
		return db.getOrCreateFromBytes(idBytes, pairs)
	}
	key, cleanLabels := formatSeriesIdentity(name, raw)

	db.mu.RLock()
	if rb, ok := db.series[key]; ok {
		db.mu.RUnlock()
		return rb
	}
	db.mu.RUnlock()

	db.mu.Lock()
	defer db.mu.Unlock()
	if rb, ok := db.series[key]; ok {
		return rb
	}
	if len(db.series) >= db.maxSeries {
		overflowKey := "__overflow__"
		if rb, ok := db.series[overflowKey]; ok {
			return rb
		}
		rb := NewGorillaRingBuffer(overflowKey, nil, db.maxChunks, db.chunkCapacity)
		db.series[overflowKey] = rb
		return rb
	}
	rb := NewGorillaRingBuffer(key, cleanLabels, db.maxChunks, db.chunkCapacity)
	db.series[key] = rb
	return rb
}

func (db *TimeSeriesDB) getOrCreateFromBytes(idBytes []byte, pairs []sanitizedLabelPair) *GorillaRingBuffer {
	db.mu.RLock()
	if rb, ok := db.series[string(idBytes)]; ok {
		db.mu.RUnlock()
		return rb
	}
	db.mu.RUnlock()

	db.mu.Lock()
	defer db.mu.Unlock()
	if rb, ok := db.series[string(idBytes)]; ok {
		return rb
	}
	if len(db.series) >= db.maxSeries {
		overflowKey := "__overflow__"
		if rb, ok := db.series[overflowKey]; ok {
			return rb
		}
		rb := NewGorillaRingBuffer(overflowKey, nil, db.maxChunks, db.chunkCapacity)
		db.series[overflowKey] = rb
		return rb
	}
	key := string(idBytes)
	rb := NewGorillaRingBuffer(key, pairsToLabelMap(pairs), db.maxChunks, db.chunkCapacity)
	db.series[key] = rb
	return rb
}

// Record0 appends (ts, value) into an unlabeled GorillaRingBuffer without variadic slice allocations.
func (db *TimeSeriesDB) Record0(name string, ts int64, value float64) {
	if ts <= 0 {
		ts = time.Now().UTC().UnixMilli()
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "unnamed_series"
	}
	db.getOrCreateFromBytes([]byte(cleanName), nil).Append(ts, value)
}

// Record1 appends (ts, value) into a 1-label GorillaRingBuffer without allocating a Labels map on warm hits.
func (db *TimeSeriesDB) Record1(name string, ts int64, value float64, k1, v1 string) {
	if ts <= 0 {
		ts = time.Now().UTC().UnixMilli()
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "unnamed_series"
	}
	var pairStack [1]sanitizedLabelPair
	pairs := appendSanitizedPairDefault(pairStack[:0], k1, v1)
	var idStack [256]byte
	idBytes := appendSeriesIdentityBytes(idStack[:0], cleanName, pairs)
	db.getOrCreateFromBytes(idBytes, pairs).Append(ts, value)
}

// Record2 appends (ts, value) into a 2-label GorillaRingBuffer without allocating a Labels map on warm hits.
func (db *TimeSeriesDB) Record2(name string, ts int64, value float64, k1, v1, k2, v2 string) {
	if ts <= 0 {
		ts = time.Now().UTC().UnixMilli()
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "unnamed_series"
	}
	var pairStack [2]sanitizedLabelPair
	pairs := pairStack[:0]
	pairs = appendSanitizedPairDefault(pairs, k1, v1)
	pairs = appendSanitizedPairDefault(pairs, k2, v2)
	pairs = sortAndDedupPairs(pairs)
	var idStack [256]byte
	idBytes := appendSeriesIdentityBytes(idStack[:0], cleanName, pairs)
	db.getOrCreateFromBytes(idBytes, pairs).Append(ts, value)
}

// Record3 appends (ts, value) into a 3-label GorillaRingBuffer without allocating a Labels map on warm hits.
func (db *TimeSeriesDB) Record3(name string, ts int64, value float64, k1, v1, k2, v2, k3, v3 string) {
	if ts <= 0 {
		ts = time.Now().UTC().UnixMilli()
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "unnamed_series"
	}
	var pairStack [3]sanitizedLabelPair
	pairs := pairStack[:0]
	pairs = appendSanitizedPairDefault(pairs, k1, v1)
	pairs = appendSanitizedPairDefault(pairs, k2, v2)
	pairs = appendSanitizedPairDefault(pairs, k3, v3)
	pairs = sortAndDedupPairs(pairs)
	var idStack [256]byte
	idBytes := appendSeriesIdentityBytes(idStack[:0], cleanName, pairs)
	db.getOrCreateFromBytes(idBytes, pairs).Append(ts, value)
}

// Record appends (ts, value) into the GorillaRingBuffer for (name, labels).
func (db *TimeSeriesDB) Record(name string, ts int64, value float64, labels ...Labels) {
	if ts <= 0 {
		ts = time.Now().UTC().UnixMilli()
	}
	db.GetOrCreateSeries(name, labels...).Append(ts, value)
}

// RecordNow appends value at the current UTC millisecond timestamp.
func (db *TimeSeriesDB) RecordNow(name string, value float64, labels ...Labels) {
	db.Record(name, time.Now().UTC().UnixMilli(), value, labels...)
}

// RecordBatch appends multiple TSPoints into the GorillaRingBuffer for (name, labels).
func (db *TimeSeriesDB) RecordBatch(name string, points []TSPoint, labels ...Labels) {
	rb := db.GetOrCreateSeries(name, labels...)
	for _, pt := range points {
		ts := pt.Timestamp
		if ts <= 0 {
			ts = time.Now().UTC().UnixMilli()
		}
		rb.Append(ts, pt.Value)
	}
}

// Points returns all points in [startTS, endTS] for (name, labels).
func (db *TimeSeriesDB) Points(name string, startTS, endTS int64, labels ...Labels) []TSPoint {
	var raw Labels
	if len(labels) > 0 {
		raw = labels[0]
	}
	key, _ := formatSeriesIdentity(name, raw)
	db.mu.RLock()
	rb, ok := db.series[key]
	db.mu.RUnlock()
	if !ok {
		return nil
	}
	if startTS == 0 && endTS == 0 {
		return rb.AllPoints()
	}
	if endTS == 0 {
		endTS = math.MaxInt64
	}
	return rb.Points(startTS, endTS)
}

// Latest returns the latest TSPoint for (name, labels).
func (db *TimeSeriesDB) Latest(name string, labels ...Labels) (TSPoint, bool) {
	var raw Labels
	if len(labels) > 0 {
		raw = labels[0]
	}
	key, _ := formatSeriesIdentity(name, raw)
	db.mu.RLock()
	rb, ok := db.series[key]
	db.mu.RUnlock()
	if !ok {
		return TSPoint{}, false
	}
	return rb.Latest()
}

// Stats returns the GorillaStats for (name, labels).
func (db *TimeSeriesDB) Stats(name string, labels ...Labels) (GorillaStats, bool) {
	var raw Labels
	if len(labels) > 0 {
		raw = labels[0]
	}
	key, _ := formatSeriesIdentity(name, raw)
	db.mu.RLock()
	rb, ok := db.series[key]
	db.mu.RUnlock()
	if !ok {
		return GorillaStats{}, false
	}
	return rb.Stats(), true
}

// QueryWindow computes summary statistics (min, max, mean, stddev, sum, rate/sec, compression) over [startTS, endTS].
func (db *TimeSeriesDB) QueryWindow(name string, startTS, endTS int64, labels ...Labels) (TSWindowSummary, bool) {
	var raw Labels
	if len(labels) > 0 {
		raw = labels[0]
	}
	key, cleanLabels := formatSeriesIdentity(name, raw)
	db.mu.RLock()
	rb, ok := db.series[key]
	db.mu.RUnlock()
	if !ok {
		return TSWindowSummary{}, false
	}
	if startTS == 0 && endTS == 0 {
		startTS = math.MinInt64
		endTS = math.MaxInt64
	} else if endTS == 0 {
		endTS = math.MaxInt64
	}
	pts := rb.Points(startTS, endTS)
	stats := rb.Stats()
	if len(pts) == 0 {
		return TSWindowSummary{
			Series:      key,
			Labels:      cleanLabels,
			Compression: stats,
		}, true
	}
	minV := pts[0].Value
	maxV := pts[0].Value
	var sum float64
	for _, pt := range pts {
		if pt.Value < minV {
			minV = pt.Value
		}
		if pt.Value > maxV {
			maxV = pt.Value
		}
		sum += pt.Value
	}
	mean := sum / float64(len(pts))
	var variance float64
	if len(pts) > 1 {
		var sqDiff float64
		for _, pt := range pts {
			d := pt.Value - mean
			sqDiff += d * d
		}
		variance = sqDiff / float64(len(pts)-1)
	}
	var ratePerSec float64
	if len(pts) >= 2 {
		durMs := pts[len(pts)-1].Timestamp - pts[0].Timestamp
		if durMs > 0 {
			ratePerSec = (pts[len(pts)-1].Value - pts[0].Value) / (float64(durMs) / 1000.0)
		}
	}
	return TSWindowSummary{
		Series:      key,
		Labels:      cleanLabels,
		Count:       len(pts),
		Min:         minV,
		Max:         maxV,
		Mean:        mean,
		StdDev:      math.Sqrt(variance),
		Sum:         sum,
		RatePerSec:  ratePerSec,
		First:       pts[0],
		Last:        pts[len(pts)-1],
		Compression: stats,
	}, true
}

// AllSeriesStats returns GorillaStats for all registered time series sorted by name.
func (db *TimeSeriesDB) AllSeriesStats() []GorillaStats {
	db.mu.RLock()
	keys := sortedMapKeys(db.series)
	out := make([]GorillaStats, 0, len(keys))
	for _, k := range keys {
		out = append(out, db.series[k].Stats())
	}
	db.mu.RUnlock()
	return out
}

// =============================================================================
// 2. Anomaly Detection Engine: EWMA, Z-Score & Seasonal Holt-Winters
// =============================================================================

// AnomalyAlgorithm identifies the statistical anomaly detection method.
type AnomalyAlgorithm string

const (
	AnomalyEWMA        AnomalyAlgorithm = "ewma"
	AnomalyZScore      AnomalyAlgorithm = "zscore"
	AnomalyHoltWinters AnomalyAlgorithm = "holt_winters"
)

// AnomalyDetectorSpec configures an EWMA, Z-Score, or seasonal Holt-Winters detector.
type AnomalyDetectorSpec struct {
	Algorithm      AnomalyAlgorithm `json:"algorithm"`
	Alpha          float64          `json:"alpha,omitempty"`           // EWMA / Holt-Winters level smoothing (0 < alpha < 1)
	Beta           float64          `json:"beta,omitempty"`            // Holt-Winters trend smoothing (0 < beta < 1)
	Gamma          float64          `json:"gamma,omitempty"`           // Holt-Winters seasonal smoothing (0 < gamma < 1)
	SeasonLength   int              `json:"season_length,omitempty"`   // Holt-Winters seasonal period L (e.g. 12, 24, 60)
	WindowSize     int              `json:"window_size,omitempty"`     // Z-Score rolling window size
	ThresholdSigma float64          `json:"threshold_sigma,omitempty"` // Sigma multiplier threshold (default 3.0)
	WarmupPoints   int              `json:"warmup_points,omitempty"`   // Minimum points before emitting anomalies
}

// AnomalyResult reports the forecast, confidence bounds, and anomaly score for a TSPoint.
type AnomalyResult struct {
	Series            string           `json:"series,omitempty"`
	Algorithm         AnomalyAlgorithm `json:"algorithm"`
	Timestamp         int64            `json:"timestamp"`
	Observed          float64          `json:"observed"`
	Expected          float64          `json:"expected"`
	Deviation         float64          `json:"deviation"`
	StdDev            float64          `json:"std_dev"`
	Score             float64          `json:"score"`
	ThresholdSigma    float64          `json:"threshold_sigma"`
	UpperBound        float64          `json:"upper_bound"`
	LowerBound        float64          `json:"lower_bound"`
	LevelComponent    float64          `json:"level_component,omitempty"`
	TrendComponent    float64          `json:"trend_component,omitempty"`
	SeasonalComponent float64          `json:"seasonal_component,omitempty"`
	IsAnomaly         bool             `json:"is_anomaly"`
	Direction         string           `json:"direction"` // "spike", "drop", "normal"
}

// EWMADetector performs one-step-ahead Exponentially Weighted Moving Average and
// Exponentially Weighted Moving Variance anomaly detection.
type EWMADetector struct {
	Alpha          float64
	ThresholdSigma float64
	WarmupPoints   int

	count    int
	mean     float64
	variance float64
}

// NewEWMADetector constructs an EWMADetector with sensible defaults.
func NewEWMADetector(alpha, thresholdSigma float64, warmupPoints int) *EWMADetector {
	if alpha <= 0 || alpha >= 1 {
		alpha = 0.2
	}
	if thresholdSigma <= 0 {
		thresholdSigma = 3.0
	}
	if warmupPoints <= 0 {
		warmupPoints = 5
	}
	return &EWMADetector{
		Alpha:          alpha,
		ThresholdSigma: thresholdSigma,
		WarmupPoints:   warmupPoints,
	}
}

// Observe scores pt against the prior EWMA baseline and updates the state.
func (d *EWMADetector) Observe(pt TSPoint) AnomalyResult {
	d.count++
	if d.count == 1 {
		d.mean = pt.Value
		d.variance = 0
		return AnomalyResult{
			Algorithm:      AnomalyEWMA,
			Timestamp:      pt.Timestamp,
			Observed:       pt.Value,
			Expected:       pt.Value,
			ThresholdSigma: d.ThresholdSigma,
			UpperBound:     pt.Value,
			LowerBound:     pt.Value,
			Direction:      "normal",
		}
	}

	expected := d.mean
	stdDev := math.Sqrt(d.variance)
	diff := pt.Value - expected
	absDiff := math.Abs(diff)

	var score float64
	if stdDev > 1e-9 {
		score = absDiff / stdDev
	} else if absDiff > 1e-9 {
		score = absDiff / math.Max(math.Abs(expected)*0.01, 1e-6)
	}

	isAnomaly := d.count > d.WarmupPoints && score >= d.ThresholdSigma
	direction := "normal"
	if isAnomaly {
		if diff > 0 {
			direction = "spike"
		} else {
			direction = "drop"
		}
	}

	// Dampen baseline contamination when an extreme anomaly occurs so subsequent normal points don't false-trigger.
	effAlpha := d.Alpha
	if isAnomaly {
		effAlpha = d.Alpha * 0.1
	}
	d.mean = effAlpha*pt.Value + (1.0-effAlpha)*d.mean
	d.variance = (1.0 - effAlpha) * (d.variance + effAlpha*diff*diff)

	band := d.ThresholdSigma * stdDev
	return AnomalyResult{
		Algorithm:      AnomalyEWMA,
		Timestamp:      pt.Timestamp,
		Observed:       pt.Value,
		Expected:       expected,
		Deviation:      absDiff,
		StdDev:         stdDev,
		Score:          score,
		ThresholdSigma: d.ThresholdSigma,
		UpperBound:     expected + band,
		LowerBound:     expected - band,
		LevelComponent: d.mean,
		IsAnomaly:      isAnomaly,
		Direction:      direction,
	}
}

// ZScoreDetector performs sliding-window Z-score anomaly detection over trailing observations.
type ZScoreDetector struct {
	WindowSize     int
	ThresholdSigma float64
	WarmupPoints   int

	window []float64
	count  int
}

// NewZScoreDetector constructs a sliding-window ZScoreDetector.
func NewZScoreDetector(windowSize int, thresholdSigma float64, warmupPoints int) *ZScoreDetector {
	if windowSize < 3 {
		windowSize = 30
	}
	if thresholdSigma <= 0 {
		thresholdSigma = 3.0
	}
	if warmupPoints < 3 {
		warmupPoints = 5
	}
	return &ZScoreDetector{
		WindowSize:     windowSize,
		ThresholdSigma: thresholdSigma,
		WarmupPoints:   warmupPoints,
		window:         make([]float64, 0, windowSize),
	}
}

// Observe scores pt against the trailing sliding window and appends pt to the window.
func (d *ZScoreDetector) Observe(pt TSPoint) AnomalyResult {
	d.count++
	n := len(d.window)
	if n == 0 {
		d.window = append(d.window, pt.Value)
		return AnomalyResult{
			Algorithm:      AnomalyZScore,
			Timestamp:      pt.Timestamp,
			Observed:       pt.Value,
			Expected:       pt.Value,
			ThresholdSigma: d.ThresholdSigma,
			UpperBound:     pt.Value,
			LowerBound:     pt.Value,
			Direction:      "normal",
		}
	}

	var sum float64
	for _, v := range d.window {
		sum += v
	}
	mean := sum / float64(n)
	var sqDiff float64
	for _, v := range d.window {
		diff := v - mean
		sqDiff += diff * diff
	}
	var stdDev float64
	if n > 1 {
		stdDev = math.Sqrt(sqDiff / float64(n-1))
	}

	diff := pt.Value - mean
	absDiff := math.Abs(diff)
	var score float64
	if stdDev > 1e-9 {
		score = absDiff / stdDev
	} else if absDiff > 1e-9 {
		score = absDiff / math.Max(math.Abs(mean)*0.01, 1e-6)
	}

	isAnomaly := d.count > d.WarmupPoints && score >= d.ThresholdSigma
	direction := "normal"
	if isAnomaly {
		if diff > 0 {
			direction = "spike"
		} else {
			direction = "drop"
		}
	}

	// Only push non-anomalous (or Winsorized) values into the baseline window so a single massive outlier
	// does not inflate the window's standard deviation for the next WindowSize points.
	pushVal := pt.Value
	if isAnomaly && stdDev > 0 {
		if diff > 0 {
			pushVal = mean + d.ThresholdSigma*stdDev
		} else {
			pushVal = mean - d.ThresholdSigma*stdDev
		}
	}
	if len(d.window) >= d.WindowSize {
		copy(d.window, d.window[1:])
		d.window[len(d.window)-1] = pushVal
	} else {
		d.window = append(d.window, pushVal)
	}

	band := d.ThresholdSigma * stdDev
	return AnomalyResult{
		Algorithm:      AnomalyZScore,
		Timestamp:      pt.Timestamp,
		Observed:       pt.Value,
		Expected:       mean,
		Deviation:      absDiff,
		StdDev:         stdDev,
		Score:          score,
		ThresholdSigma: d.ThresholdSigma,
		UpperBound:     mean + band,
		LowerBound:     mean - band,
		LevelComponent: mean,
		IsAnomaly:      isAnomaly,
		Direction:      direction,
	}
}

// HoltWintersDetector implements Additive Seasonal Holt-Winters Triple Exponential Smoothing
// with Brutlag seasonal confidence bands.
type HoltWintersDetector struct {
	Alpha          float64
	Beta           float64
	Gamma          float64
	SeasonLength   int
	ThresholdSigma float64
	WarmupPoints   int

	count      int
	level      float64
	trend      float64
	seasonals  []float64
	deviations []float64
	initValues []float64
}

// NewHoltWintersDetector constructs a seasonal HoltWintersDetector with period seasonLength.
func NewHoltWintersDetector(alpha, beta, gamma float64, seasonLength int, thresholdSigma float64) *HoltWintersDetector {
	if alpha <= 0 || alpha >= 1 {
		alpha = 0.25
	}
	if beta <= 0 || beta >= 1 {
		beta = 0.05
	}
	if gamma <= 0 || gamma >= 1 {
		gamma = 0.25
	}
	if seasonLength < 2 {
		seasonLength = 12
	}
	if thresholdSigma <= 0 {
		thresholdSigma = 3.0
	}
	return &HoltWintersDetector{
		Alpha:          alpha,
		Beta:           beta,
		Gamma:          gamma,
		SeasonLength:   seasonLength,
		ThresholdSigma: thresholdSigma,
		WarmupPoints:   seasonLength * 2,
		seasonals:      make([]float64, seasonLength),
		deviations:     make([]float64, seasonLength),
		initValues:     make([]float64, 0, seasonLength),
	}
}

// Observe updates the seasonal triple exponential smoothing model and scores pt.
func (d *HoltWintersDetector) Observe(pt TSPoint) AnomalyResult {
	L := d.SeasonLength
	idx := d.count % L
	d.count++

	// Bootstrap the first full season [0..L-1]
	if d.count <= L {
		d.initValues = append(d.initValues, pt.Value)
		if d.count == L {
			var sum float64
			for _, v := range d.initValues {
				sum += v
			}
			mean := sum / float64(L)
			d.level = mean
			d.trend = (d.initValues[L-1] - d.initValues[0]) / float64(L)
			var absDevSum float64
			for i, v := range d.initValues {
				d.seasonals[i] = v - mean
				absDevSum += math.Abs(v - mean)
			}
			baseDev := math.Max(absDevSum/float64(L)*0.15, 1e-3)
			for i := 0; i < L; i++ {
				d.deviations[i] = baseDev
			}
		}
		return AnomalyResult{
			Algorithm:         AnomalyHoltWinters,
			Timestamp:         pt.Timestamp,
			Observed:          pt.Value,
			Expected:          pt.Value,
			ThresholdSigma:    d.ThresholdSigma,
			UpperBound:        pt.Value,
			LowerBound:        pt.Value,
			LevelComponent:    d.level,
			TrendComponent:    d.trend,
			SeasonalComponent: d.seasonals[idx],
			Direction:         "normal",
		}
	}

	prevLevel := d.level
	prevTrend := d.trend
	prevSeasonal := d.seasonals[idx]
	prevDev := d.deviations[idx]

	expected := prevLevel + prevTrend + prevSeasonal
	errVal := pt.Value - expected
	absErr := math.Abs(errVal)

	stdDev := prevDev
	if stdDev < 1e-6 {
		stdDev = math.Max(math.Abs(expected)*0.01, 1e-3)
	}
	score := absErr / stdDev

	isAnomaly := d.count > d.WarmupPoints && score >= d.ThresholdSigma
	direction := "normal"
	if isAnomaly {
		if errVal > 0 {
			direction = "spike"
		} else {
			direction = "drop"
		}
	}

	// Update level, trend, seasonal, and seasonal deviation (dampened on anomaly spikes)
	updateVal := pt.Value
	if isAnomaly {
		if errVal > 0 {
			updateVal = expected + d.ThresholdSigma*stdDev
		} else {
			updateVal = expected - d.ThresholdSigma*stdDev
		}
	}

	newLevel := d.Alpha*(updateVal-prevSeasonal) + (1.0-d.Alpha)*(prevLevel+prevTrend)
	newTrend := d.Beta*(newLevel-prevLevel) + (1.0-d.Beta)*prevTrend
	newSeasonal := d.Gamma*(updateVal-newLevel) + (1.0-d.Gamma)*prevSeasonal
	newDev := d.Gamma*math.Abs(updateVal-expected) + (1.0-d.Gamma)*prevDev
	if newDev < 1e-4 {
		newDev = 1e-4
	}

	d.level = newLevel
	d.trend = newTrend
	d.seasonals[idx] = newSeasonal
	d.deviations[idx] = newDev

	band := d.ThresholdSigma * stdDev
	return AnomalyResult{
		Algorithm:         AnomalyHoltWinters,
		Timestamp:         pt.Timestamp,
		Observed:          pt.Value,
		Expected:          expected,
		Deviation:         absErr,
		StdDev:            stdDev,
		Score:             score,
		ThresholdSigma:    d.ThresholdSigma,
		UpperBound:        expected + band,
		LowerBound:        expected - band,
		LevelComponent:    newLevel,
		TrendComponent:    newTrend,
		SeasonalComponent: prevSeasonal,
		IsAnomaly:         isAnomaly,
		Direction:         direction,
	}
}

// DetectAnomalies runs the requested AnomalyDetectorSpec (EWMA, Z-Score, or seasonal Holt-Winters)
// across points and returns the point-by-point AnomalyResults.
func DetectAnomalies(points []TSPoint, spec AnomalyDetectorSpec) []AnomalyResult {
	if len(points) == 0 {
		return nil
	}
	alg := AnomalyAlgorithm(strings.ToLower(strings.TrimSpace(string(spec.Algorithm))))
	if alg == "" {
		alg = AnomalyEWMA
	}
	out := make([]AnomalyResult, 0, len(points))
	switch alg {
	case AnomalyZScore:
		det := NewZScoreDetector(spec.WindowSize, spec.ThresholdSigma, spec.WarmupPoints)
		for _, pt := range points {
			out = append(out, det.Observe(pt))
		}
	case AnomalyHoltWinters:
		det := NewHoltWintersDetector(spec.Alpha, spec.Beta, spec.Gamma, spec.SeasonLength, spec.ThresholdSigma)
		if spec.WarmupPoints > 0 {
			det.WarmupPoints = spec.WarmupPoints
		}
		for _, pt := range points {
			out = append(out, det.Observe(pt))
		}
	default:
		det := NewEWMADetector(spec.Alpha, spec.ThresholdSigma, spec.WarmupPoints)
		for _, pt := range points {
			out = append(out, det.Observe(pt))
		}
	}
	return out
}

// DetectSeriesAnomalies evaluates the series stored in TimeSeriesDB using spec.
func (db *TimeSeriesDB) DetectSeriesAnomalies(name string, spec AnomalyDetectorSpec, labels ...Labels) []AnomalyResult {
	var raw Labels
	if len(labels) > 0 {
		raw = labels[0]
	}
	key, _ := formatSeriesIdentity(name, raw)
	pts := db.Points(name, 0, 0, labels...)
	results := DetectAnomalies(pts, spec)
	for i := range results {
		results[i].Series = key
	}
	return results
}

// =============================================================================
// 3. Windowed SLO Burn-Rate & Declarative Alert Rule Specifications
// =============================================================================

type sloEventSample struct {
	timestampMs int64
	good        bool
}

// SLOBurnRateStatus reports windowed error-budget burn rate over short and long windows.
type SLOBurnRateStatus struct {
	Name                string        `json:"name"`
	TargetRatio         float64       `json:"target_ratio"`
	ShortWindow         time.Duration `json:"short_window,omitempty"`
	LongWindow          time.Duration `json:"long_window,omitempty"`
	ShortWindowEvents   int64         `json:"short_window_events"`
	ShortWindowBad      int64         `json:"short_window_bad"`
	ShortWindowBurnRate float64       `json:"short_window_burn_rate"`
	LongWindowEvents    int64         `json:"long_window_events"`
	LongWindowBad       int64         `json:"long_window_bad"`
	LongWindowBurnRate  float64       `json:"long_window_burn_rate"`
	CumulativeBurnRate  float64       `json:"cumulative_burn_rate"`
	ErrorBudgetRemRatio float64       `json:"error_budget_remaining_ratio"`
}

// AlertRuleSpec defines a declarative threshold, anomaly (EWMA / Z-Score / Holt-Winters),
// or SLO burn-rate alert rule with automatic routing metadata for app.Notifier and app.Outbox.
type AlertRuleSpec struct {
	Name                    string               `json:"name"`
	Description             string               `json:"description,omitempty"`
	Kind                    string               `json:"kind"` // "threshold", "slo_burn_rate", "anomaly", "ewma", "zscore", "holt_winters"
	Severity                AlertSeverity        `json:"severity"`
	Metric                  string               `json:"metric,omitempty"`
	Labels                  map[string]string    `json:"labels,omitempty"`
	Operator                string               `json:"operator,omitempty"` // ">", ">=", "<", "<=", "==", "!="
	Threshold               float64              `json:"threshold,omitempty"`
	SLOName                 string               `json:"slo_name,omitempty"`
	BurnRateThreshold       float64              `json:"burn_rate_threshold,omitempty"`
	ShortWindow             time.Duration        `json:"short_window,omitempty"`
	LongWindow              time.Duration        `json:"long_window,omitempty"`
	MaxErrorBudgetRemaining float64              `json:"max_error_budget_remaining,omitempty"`
	Anomaly                 *AnomalyDetectorSpec `json:"anomaly,omitempty"`
	ForDuration             time.Duration        `json:"for_duration,omitempty"`
	Cooldown                time.Duration        `json:"cooldown,omitempty"`
	RouteToNotifier         bool                 `json:"route_to_notifier"`
	NotifyChannels          []string             `json:"notify_channels,omitempty"`
	NotifyRecipients        []string             `json:"notify_recipients,omitempty"`
	RouteToOutbox           bool                 `json:"route_to_outbox"`
	OutboxTopic             string               `json:"outbox_topic,omitempty"`
	Annotations             map[string]string    `json:"annotations,omitempty"`
}

func compareThresholdValue(val float64, op string, threshold float64) bool {
	switch strings.TrimSpace(op) {
	case ">", "gt":
		return val > threshold
	case ">=", "gte", "":
		return val >= threshold
	case "<", "lt":
		return val < threshold
	case "<=", "lte":
		return val <= threshold
	case "==", "=", "eq":
		return math.Abs(val-threshold) <= 1e-9
	case "!=", "neq":
		return math.Abs(val-threshold) > 1e-9
	default:
		return val >= threshold
	}
}

func extractMetricValueFromSnapshot(snap MonitorSnapshot, tsDB *TimeSeriesDB, metric string, labels map[string]string) (float64, bool) {
	if tsDB != nil {
		if pt, ok := tsDB.Latest(metric, labels); ok {
			return pt.Value, true
		}
	}
	clean := sanitizeIdentifier(metric)
	if len(labels) > 0 {
		if series, ok := snap.Metrics.GaugeSeries[clean]; ok {
			for _, sv := range series {
				if labelsMatchSubset(sv.Labels, labels) {
					return sv.Value, true
				}
			}
		}
		if series, ok := snap.Metrics.CounterSeries[clean]; ok {
			for _, sv := range series {
				if labelsMatchSubset(sv.Labels, labels) {
					return sv.Value, true
				}
			}
		}
		if series, ok := snap.Metrics.HistogramSeries[clean]; ok {
			for _, hs := range series {
				if labelsMatchSubset(hs.Labels, labels) {
					return hs.P95, true
				}
			}
		}
	}
	if v, ok := snap.Metrics.Gauges[clean]; ok {
		return v, true
	}
	if v, ok := snap.Metrics.Gauges[metric]; ok {
		return v, true
	}
	if v, ok := snap.Metrics.Counters[clean]; ok {
		return v, true
	}
	if v, ok := snap.Metrics.Counters[metric]; ok {
		return v, true
	}
	if hs, ok := snap.Metrics.Histograms[clean]; ok {
		return hs.P95, true
	}
	if hs, ok := snap.Metrics.Histograms[metric]; ok {
		return hs.P95, true
	}
	return 0, false
}

func labelsMatchSubset(have, want map[string]string) bool {
	for k, v := range want {
		if have[k] != v {
			return false
		}
	}
	return true
}

// CompileDeclarativeRule compiles an AlertRuleSpec into an executable AlertRule bound to m.TimeSeries and m.SLOs.
func (m *Monitor) CompileDeclarativeRule(spec AlertRuleSpec) (AlertRule, error) {
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		return AlertRule{}, errors.New("monitor: declarative alert rule name is required")
	}
	kind := strings.ToLower(strings.TrimSpace(spec.Kind))
	if kind == "" {
		switch {
		case spec.SLOName != "" || spec.BurnRateThreshold > 0:
			kind = "slo_burn_rate"
		case spec.Anomaly != nil:
			kind = "anomaly"
		default:
			kind = "threshold"
		}
	}
	spec.Name = name
	spec.Kind = kind
	if spec.Severity == "" {
		spec.Severity = SeverityWarning
	}

	rule := AlertRule{
		Name:             name,
		Description:      spec.Description,
		Kind:             kind,
		Severity:         spec.Severity,
		Metric:           spec.Metric,
		Labels:           cloneStringMap(spec.Labels),
		SLOName:          spec.SLOName,
		ForDuration:      spec.ForDuration,
		Cooldown:         spec.Cooldown,
		RouteToNotifier:  spec.RouteToNotifier,
		NotifyChannels:   append([]string(nil), spec.NotifyChannels...),
		NotifyRecipients: append([]string(nil), spec.NotifyRecipients...),
		RouteToOutbox:    spec.RouteToOutbox,
		OutboxTopic:      spec.OutboxTopic,
		Annotations:      cloneStringMap(spec.Annotations),
		Spec:             &spec,
	}

	switch kind {
	case "threshold":
		if strings.TrimSpace(spec.Metric) == "" {
			return AlertRule{}, errors.New("monitor: threshold alert rule requires metric name")
		}
		op := strings.TrimSpace(spec.Operator)
		if op == "" {
			op = ">"
		}
		rule.Condition = func(snap MonitorSnapshot) (bool, float64, string) {
			val, ok := extractMetricValueFromSnapshot(snap, m.TimeSeries, spec.Metric, spec.Labels)
			if !ok {
				return false, 0, fmt.Sprintf("metric %s has no observations", spec.Metric)
			}
			trig := compareThresholdValue(val, op, spec.Threshold)
			summary := fmt.Sprintf("metric %s value %.4f %s threshold %.4f", spec.Metric, val, op, spec.Threshold)
			return trig, val, summary
		}

	case "slo_burn_rate", "slo", "burn_rate":
		sloName := strings.TrimSpace(spec.SLOName)
		if sloName == "" {
			return AlertRule{}, errors.New("monitor: slo_burn_rate alert rule requires slo_name")
		}
		threshold := spec.BurnRateThreshold
		if threshold <= 0 {
			threshold = 2.0
		}
		rule.Condition = func(snap MonitorSnapshot) (bool, float64, string) {
			now := snap.Timestamp
			if now.IsZero() {
				now = time.Now().UTC()
			}
			brStatus, ok := m.SLOs.MultiWindowBurnRate(sloName, spec.ShortWindow, spec.LongWindow, now)
			if !ok {
				return false, 0, fmt.Sprintf("SLO %s is not registered", sloName)
			}
			var effectiveBurn float64
			var triggered bool
			switch {
			case spec.ShortWindow > 0 && spec.LongWindow > 0:
				effectiveBurn = math.Min(brStatus.ShortWindowBurnRate, brStatus.LongWindowBurnRate)
				triggered = brStatus.ShortWindowBurnRate >= threshold && brStatus.LongWindowBurnRate >= threshold
			case spec.ShortWindow > 0:
				effectiveBurn = brStatus.ShortWindowBurnRate
				triggered = brStatus.ShortWindowBurnRate >= threshold
			case spec.LongWindow > 0:
				effectiveBurn = brStatus.LongWindowBurnRate
				triggered = brStatus.LongWindowBurnRate >= threshold
			default:
				effectiveBurn = brStatus.CumulativeBurnRate
				triggered = brStatus.CumulativeBurnRate >= threshold
			}
			if triggered && spec.MaxErrorBudgetRemaining > 0 {
				if brStatus.ErrorBudgetRemRatio > spec.MaxErrorBudgetRemaining {
					triggered = false
				}
			}
			summary := fmt.Sprintf("SLO %s burn_rate=%.2fx (threshold=%.2fx, budget_remaining=%.2f%%)",
				sloName, effectiveBurn, threshold, brStatus.ErrorBudgetRemRatio*100.0)
			return triggered, effectiveBurn, summary
		}

	case "anomaly", "ewma", "zscore", "holt_winters":
		if strings.TrimSpace(spec.Metric) == "" {
			return AlertRule{}, errors.New("monitor: anomaly alert rule requires metric name")
		}
		anomSpec := AnomalyDetectorSpec{
			Algorithm:      AnomalyEWMA,
			ThresholdSigma: 3.0,
		}
		if spec.Anomaly != nil {
			anomSpec = *spec.Anomaly
		}
		switch kind {
		case "ewma":
			anomSpec.Algorithm = AnomalyEWMA
		case "zscore":
			anomSpec.Algorithm = AnomalyZScore
		case "holt_winters":
			anomSpec.Algorithm = AnomalyHoltWinters
		}
		if spec.Threshold > 0 && anomSpec.ThresholdSigma <= 0 {
			anomSpec.ThresholdSigma = spec.Threshold
		}
		rule.Condition = func(_ MonitorSnapshot) (bool, float64, string) {
			results := m.TimeSeries.DetectSeriesAnomalies(spec.Metric, anomSpec, spec.Labels)
			if len(results) == 0 {
				return false, 0, fmt.Sprintf("series %s has no points", spec.Metric)
			}
			last := results[len(results)-1]
			summary := fmt.Sprintf("series %s (%s) observed=%.4f expected=%.4f score=%.2fσ (threshold=%.2fσ, direction=%s)",
				spec.Metric, last.Algorithm, last.Observed, last.Expected, last.Score, last.ThresholdSigma, last.Direction)
			return last.IsAnomaly, last.Score, summary
		}

	default:
		return AlertRule{}, fmt.Errorf("monitor: unsupported declarative alert rule kind %q", kind)
	}

	return rule, nil
}

// RegisterDeclarativeRule compiles spec and registers it on m.Alerts.
func (m *Monitor) RegisterDeclarativeRule(spec AlertRuleSpec) error {
	rule, err := m.CompileDeclarativeRule(spec)
	if err != nil {
		return err
	}
	m.Alerts.RegisterRule(rule)
	return nil
}
