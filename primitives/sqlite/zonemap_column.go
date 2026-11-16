package sqlite

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math/bits"
	"sort"
)

// DefaultZoneMapBlockSize is the default number of rows per compressed Zone-Map block.
const DefaultZoneMapBlockSize = 128

var zoneMapCRC32CTable = crc32.MakeTable(crc32.Castagnoli)

var (
	// ErrCorruptZoneMapBlob indicates an invalid, truncated, or checksum-mismatched serialized Zone-Map column.
	ErrCorruptZoneMapBlob = errors.New("sqlite: corrupt or invalid zone-map column binary payload")
)

// ZoneMapColumnKind identifies the physical encoding family of a CompressedZoneMapColumn.
type ZoneMapColumnKind uint8

const (
	ZoneMapKindInt64      ZoneMapColumnKind = 1
	ZoneMapKindStringDict ZoneMapColumnKind = 2
)

// ZoneMapOp enumerates predicate operators supported by Zone-Map block pruning and bit-packed scan.
type ZoneMapOp uint8

const (
	ZoneMapEq ZoneMapOp = iota + 1
	ZoneMapNeq
	ZoneMapLt
	ZoneMapLte
	ZoneMapGt
	ZoneMapGte
	ZoneMapBetween
	ZoneMapInInt64
	ZoneMapInString
	ZoneMapIsNull
	ZoneMapIsNotNull
)

// ZoneMapConfig configures block granularity and metadata when building a CompressedZoneMapColumn.
type ZoneMapConfig struct {
	BlockSize  int    `json:"block_size"`
	ColumnName string `json:"column_name,omitempty"`
}

// ZoneMapPredicate specifies a typed filter evaluated via Zone-Map min/max + MiniBloom64 pruning.
type ZoneMapPredicate struct {
	Op         ZoneMapOp
	Int64Val   int64
	Int64High  int64
	Int64Set   []int64
	StringVal  string
	StringHigh string
	StringSet  []string
}

// Convenience constructors for ZoneMapPredicate.
func ZoneMapEqInt64(v int64) ZoneMapPredicate {
	return ZoneMapPredicate{Op: ZoneMapEq, Int64Val: v}
}

func ZoneMapRangeInt64(low, high int64) ZoneMapPredicate {
	return ZoneMapPredicate{Op: ZoneMapBetween, Int64Val: low, Int64High: high}
}

func ZoneMapInInt64s(vals ...int64) ZoneMapPredicate {
	return ZoneMapPredicate{Op: ZoneMapInInt64, Int64Set: vals}
}

func ZoneMapEqString(s string) ZoneMapPredicate {
	return ZoneMapPredicate{Op: ZoneMapEq, StringVal: s}
}

func ZoneMapRangeString(low, high string) ZoneMapPredicate {
	return ZoneMapPredicate{Op: ZoneMapBetween, StringVal: low, StringHigh: high}
}

func ZoneMapInStrings(vals ...string) ZoneMapPredicate {
	return ZoneMapPredicate{Op: ZoneMapInString, StringSet: vals}
}

// ZoneMapScanStats reports block-pruning selectivity, decoded row counts, and compression metrics.
type ZoneMapScanStats struct {
	TotalRows            int `json:"total_rows"`
	TotalBlocks          int `json:"total_blocks"`
	BlocksSkipped        int `json:"blocks_skipped"`
	BlocksSkippedMinMax  int `json:"blocks_skipped_minmax"`
	BlocksSkippedBloom   int `json:"blocks_skipped_bloom"`
	BlocksScanned        int `json:"blocks_scanned"`
	RowsDecoded          int `json:"rows_decoded"`
	RowsMatched          int `json:"rows_matched"`
	CompressedBytes      int `json:"compressed_bytes"`
	UncompressedBytesEst int `json:"uncompressed_bytes_est"`
}

// SkipRatio returns the fraction of blocks skipped without decoding any rows in [0.0, 1.0].
func (s ZoneMapScanStats) SkipRatio() float64 {
	if s.TotalBlocks == 0 {
		return 0
	}
	return float64(s.BlocksSkipped) / float64(s.TotalBlocks)
}

type packedRowIDSegment struct {
	Base          int64
	MonotonicStep bool // true when rowIDs[i] == Base + int64(i)
	BitWidth      uint8
	PackedDeltas  []byte // FOR deltas over RowIDMin when non-step1 but >= RowIDMin
	RawFallback   []int64
}

// Int64ZoneMapBlock stores a fixed-size Frame-of-Reference (FOR) bit-packed int64 block
// with Min/Max zone bounds, null count/bitmap, and a 64-bit Mini-Bloom signature.
type Int64ZoneMapBlock struct {
	RowCount        uint16
	NullCount       uint16
	ValidBitmap     []uint64 // nil when NullCount == 0 (all valid) or NullCount == RowCount (all null)
	MinInt64        int64
	MaxInt64        int64
	BitWidth        uint8
	BaseValue       int64
	BitPackedDeltas []byte
	MiniBloom64     uint64
	rowIDs          packedRowIDSegment
}

// StringDictZoneMapBlock stores a fixed-size order-preserving dictionary-encoded string block
// with global MinCode/MaxCode bounds, block-local SortedDict, bit-packed local codes, and MiniBloom64.
type StringDictZoneMapBlock struct {
	RowCount       uint16
	NullCount      uint16
	ValidBitmap    []uint64
	MinCode        uint32
	MaxCode        uint32
	SortedDict     []string
	globalCodes    []uint32 // maps block-local code -> column-global SortedDict code
	CodeBitWidth   uint8
	BitPackedCodes []byte
	MiniBloom64    uint64
	rowIDs         packedRowIDSegment
}

// CompressedZoneMapColumn is an analytical compressed column segment supporting O(1) per-block
// Zone-Map + MiniBloom64 pruning and zero-external-dependency binary persistence.
type CompressedZoneMapColumn struct {
	Kind                ZoneMapColumnKind
	ColumnName          string
	BlockSize           int
	TotalRows           int
	SortedDict          []string // global order-preserving dictionary for ZoneMapKindStringDict
	Int64Blocks         []Int64ZoneMapBlock
	StringBlocks        []StringDictZoneMapBlock
	compressedByteEst   int
	uncompressedByteEst int
}

// ============================================================================
// SplitMix64 Mini-Bloom64 & Bit-Packing Primitives
// ============================================================================

func miniBloomMaskInt64(v int64) uint64 {
	x := uint64(v) + 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	x ^= x >> 31
	b1 := x & 63
	b2 := (x >> 6) & 63
	return (uint64(1) << b1) | (uint64(1) << b2)
}

func miniBloomMaskString(s string) uint64 {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	h = (h ^ (h >> 30)) * 0xbf58476d1ce4e5b9
	h ^= h >> 31
	b1 := h & 63
	b2 := (h >> 6) & 63
	return (uint64(1) << b1) | (uint64(1) << b2)
}

func bitPackUint64s(vals []uint64, bitWidth uint8) []byte {
	if len(vals) == 0 || bitWidth == 0 {
		return nil
	}
	if bitWidth == 64 {
		out := make([]byte, len(vals)*8)
		for i, v := range vals {
			binary.LittleEndian.PutUint64(out[i*8:], v)
		}
		return out
	}
	totalBits := len(vals) * int(bitWidth)
	out := make([]byte, (totalBits+7)/8)
	bitPos := 0
	valMask := (uint64(1) << bitWidth) - 1
	for _, raw := range vals {
		cur := raw & valMask
		rem := int(bitWidth)
		bIdx := bitPos >> 3
		bOff := uint(bitPos & 7)
		for rem > 0 {
			avail := 8 - int(bOff)
			take := rem
			if take > avail {
				take = avail
			}
			m := byte((uint16(1) << uint(take)) - 1)
			out[bIdx] |= byte(cur&uint64(m)) << bOff
			cur >>= uint(take)
			rem -= take
			bIdx++
			bOff = 0
		}
		bitPos += int(bitWidth)
	}
	return out
}

func bitUnpackUint64sInto(dst []uint64, packed []byte, count int, bitWidth uint8) {
	if count == 0 {
		return
	}
	if bitWidth == 0 {
		for i := 0; i < count; i++ {
			dst[i] = 0
		}
		return
	}
	if bitWidth == 64 {
		for i := 0; i < count; i++ {
			dst[i] = binary.LittleEndian.Uint64(packed[i*8:])
		}
		return
	}

	valMask := (uint64(1) << bitWidth) - 1
	bw := int(bitWidth)
	bitPos := 0
	pLen := len(packed)

	for i := 0; i < count; i++ {
		byteIdx := bitPos >> 3
		bitOff := uint(bitPos & 7)
		if byteIdx+9 <= pLen {
			lo := binary.LittleEndian.Uint64(packed[byteIdx:]) >> bitOff
			if int(bitOff)+bw > 64 {
				lo |= uint64(packed[byteIdx+8]) << (64 - bitOff)
			}
			dst[i] = lo & valMask
		} else {
			var tail [16]byte
			copy(tail[:], packed[byteIdx:])
			lo := binary.LittleEndian.Uint64(tail[:8]) >> bitOff
			if int(bitOff)+bw > 64 {
				lo |= uint64(tail[8]) << (64 - bitOff)
			}
			dst[i] = lo & valMask
		}
		bitPos += bw
	}
}

func encodeRowIDSegment(rids []int64) packedRowIDSegment {
	n := len(rids)
	if n == 0 {
		return packedRowIDSegment{}
	}
	step1 := true
	minID := rids[0]
	maxID := rids[0]
	for i := 1; i < n; i++ {
		if rids[i] != rids[0]+int64(i) {
			step1 = false
		}
		if rids[i] < minID {
			minID = rids[i]
		}
		if rids[i] > maxID {
			maxID = rids[i]
		}
	}
	if step1 {
		return packedRowIDSegment{
			Base:          rids[0],
			MonotonicStep: true,
		}
	}
	maxDelta := uint64(maxID) - uint64(minID)
	bw := uint8(bits.Len64(maxDelta))
	deltas := make([]uint64, n)
	for i, id := range rids {
		deltas[i] = uint64(id) - uint64(minID)
	}
	return packedRowIDSegment{
		Base:         minID,
		BitWidth:     bw,
		PackedDeltas: bitPackUint64s(deltas, bw),
	}
}

func decodeRowIDAtAll(seg packedRowIDSegment, count int, deltasScratch []uint64, out []int64) {
	if seg.MonotonicStep {
		for i := 0; i < count; i++ {
			out[i] = seg.Base + int64(i)
		}
		return
	}
	if len(seg.RawFallback) == count {
		copy(out, seg.RawFallback)
		return
	}
	bitUnpackUint64sInto(deltasScratch[:count], seg.PackedDeltas, count, seg.BitWidth)
	baseU := uint64(seg.Base)
	for i := 0; i < count; i++ {
		out[i] = int64(baseU + deltasScratch[i])
	}
}

func rowValidInBlock(nullCount uint16, rowCount uint16, validBitmap []uint64, idx int) bool {
	if nullCount == 0 {
		return true
	}
	if nullCount == rowCount {
		return false
	}
	return (validBitmap[idx>>6]>>(uint(idx)&63))&1 != 0
}

// ============================================================================
// Column Builders: FOR Int64 & Order-Preserving String Dictionary
// ============================================================================

func normalizeZoneMapBlockSize(cfg ZoneMapConfig) int {
	if cfg.BlockSize <= 0 {
		return DefaultZoneMapBlockSize
	}
	if cfg.BlockSize > 65535 {
		return 65535
	}
	return cfg.BlockSize
}

// BuildInt64ZoneMapColumn builds a Frame-of-Reference (FOR) bit-packed analytical column
// with per-block (MinInt64, MaxInt64, NullCount, BitWidth, BaseValue, BitPackedDeltas, MiniBloom64).
// If rowIDs is nil, 1-based rowids 1..len(values) are assigned. If valid is nil, all rows are non-NULL.
func BuildInt64ZoneMapColumn(rowIDs []int64, values []int64, valid []bool, cfg ZoneMapConfig) (*CompressedZoneMapColumn, error) {
	n := len(values)
	if rowIDs != nil && len(rowIDs) != n {
		return nil, fmt.Errorf("sqlite: BuildInt64ZoneMapColumn len(rowIDs)=%d != len(values)=%d", len(rowIDs), n)
	}
	if valid != nil && len(valid) != n {
		return nil, fmt.Errorf("sqlite: BuildInt64ZoneMapColumn len(valid)=%d != len(values)=%d", len(valid), n)
	}

	blkSize := normalizeZoneMapBlockSize(cfg)
	numBlocks := (n + blkSize - 1) / blkSize
	blocks := make([]Int64ZoneMapBlock, 0, numBlocks)

	deltas := make([]uint64, blkSize)
	ridsBuf := make([]int64, blkSize)
	compBytes := 32

	for start := 0; start < n; start += blkSize {
		end := start + blkSize
		if end > n {
			end = n
		}
		cnt := end - start

		if rowIDs != nil {
			copy(ridsBuf[:cnt], rowIDs[start:end])
		} else {
			for i := 0; i < cnt; i++ {
				ridsBuf[i] = int64(start + i + 1)
			}
		}
		ridSeg := encodeRowIDSegment(ridsBuf[:cnt])

		var nullCnt uint16
		var minV, maxV int64
		hasNonNull := false
		var bloom uint64

		for i := 0; i < cnt; i++ {
			isValid := valid == nil || valid[start+i]
			if !isValid {
				nullCnt++
				continue
			}
			v := values[start+i]
			if !hasNonNull {
				minV = v
				maxV = v
				hasNonNull = true
			} else {
				if v < minV {
					minV = v
				}
				if v > maxV {
					maxV = v
				}
			}
			bloom |= miniBloomMaskInt64(v)
		}

		var validBM []uint64
		if nullCnt > 0 && int(nullCnt) < cnt {
			validBM = make([]uint64, (cnt+63)/64)
			for i := 0; i < cnt; i++ {
				if valid == nil || valid[start+i] {
					validBM[i>>6] |= uint64(1) << (uint(i) & 63)
				}
			}
		}

		var bw uint8
		var packed []byte
		if hasNonNull && minV != maxV {
			maxDelta := uint64(maxV) - uint64(minV)
			bw = uint8(bits.Len64(maxDelta))
			baseU := uint64(minV)
			for i := 0; i < cnt; i++ {
				if valid == nil || valid[start+i] {
					deltas[i] = uint64(values[start+i]) - baseU
				} else {
					deltas[i] = 0
				}
			}
			packed = bitPackUint64s(deltas[:cnt], bw)
		}

		compBytes += 44 + len(packed) + len(validBM)*8 + len(ridSeg.PackedDeltas)
		blocks = append(blocks, Int64ZoneMapBlock{
			RowCount:        uint16(cnt),
			NullCount:       nullCnt,
			ValidBitmap:     validBM,
			MinInt64:        minV,
			MaxInt64:        maxV,
			BitWidth:        bw,
			BaseValue:       minV,
			BitPackedDeltas: packed,
			MiniBloom64:     bloom,
			rowIDs:          ridSeg,
		})
	}

	return &CompressedZoneMapColumn{
		Kind:                ZoneMapKindInt64,
		ColumnName:          cfg.ColumnName,
		BlockSize:           blkSize,
		TotalRows:           n,
		Int64Blocks:         blocks,
		compressedByteEst:   compBytes,
		uncompressedByteEst: n * 16, // 8B rowid + 8B int64
	}, nil
}

// BuildStringDictZoneMapColumn builds an order-preserving dictionary-encoded analytical column
// with per-block (MinCode, MaxCode, SortedDict, CodeBitWidth, BitPackedCodes, MiniBloom64).
// If rowIDs is nil, 1-based rowids 1..len(values) are assigned. If valid is nil, all rows are non-NULL.
func BuildStringDictZoneMapColumn(rowIDs []int64, values []string, valid []bool, cfg ZoneMapConfig) (*CompressedZoneMapColumn, error) {
	n := len(values)
	if rowIDs != nil && len(rowIDs) != n {
		return nil, fmt.Errorf("sqlite: BuildStringDictZoneMapColumn len(rowIDs)=%d != len(values)=%d", len(rowIDs), n)
	}
	if valid != nil && len(valid) != n {
		return nil, fmt.Errorf("sqlite: BuildStringDictZoneMapColumn len(valid)=%d != len(values)=%d", len(valid), n)
	}

	blkSize := normalizeZoneMapBlockSize(cfg)

	// Build global deduplicated order-preserving SortedDict.
	uniqSet := make(map[string]struct{}, minInt(n, 4096))
	rawBytesTotal := n * 8
	for i, s := range values {
		if valid == nil || valid[i] {
			uniqSet[s] = struct{}{}
			rawBytesTotal += 16 + len(s)
		} else {
			rawBytesTotal += 16
		}
	}

	sortedDict := make([]string, 0, len(uniqSet))
	for s := range uniqSet {
		sortedDict = append(sortedDict, s)
	}
	sort.Strings(sortedDict)

	globalCodeOf := make(map[string]uint32, len(sortedDict))
	compBytes := 32
	for idx, s := range sortedDict {
		globalCodeOf[s] = uint32(idx)
		compBytes += 4 + len(s)
	}

	numBlocks := (n + blkSize - 1) / blkSize
	blocks := make([]StringDictZoneMapBlock, 0, numBlocks)
	localCodeBuf := make([]uint64, blkSize)
	rowGlobalCodes := make([]uint32, blkSize)
	ridsBuf := make([]int64, blkSize)

	for start := 0; start < n; start += blkSize {
		end := start + blkSize
		if end > n {
			end = n
		}
		cnt := end - start

		if rowIDs != nil {
			copy(ridsBuf[:cnt], rowIDs[start:end])
		} else {
			for i := 0; i < cnt; i++ {
				ridsBuf[i] = int64(start + i + 1)
			}
		}
		ridSeg := encodeRowIDSegment(ridsBuf[:cnt])

		var nullCnt uint16
		var minCode, maxCode uint32
		hasNonNull := false
		var bloom uint64
		var localDistinct []uint32

		for i := 0; i < cnt; i++ {
			isValid := valid == nil || valid[start+i]
			if !isValid {
				nullCnt++
				rowGlobalCodes[i] = 0
				continue
			}
			s := values[start+i]
			gc := globalCodeOf[s]
			rowGlobalCodes[i] = gc
			localDistinct = append(localDistinct, gc)
			if !hasNonNull {
				minCode = gc
				maxCode = gc
				hasNonNull = true
			} else {
				if gc < minCode {
					minCode = gc
				}
				if gc > maxCode {
					maxCode = gc
				}
			}
			bloom |= miniBloomMaskString(s)
		}

		var validBM []uint64
		if nullCnt > 0 && int(nullCnt) < cnt {
			validBM = make([]uint64, (cnt+63)/64)
			for i := 0; i < cnt; i++ {
				if valid == nil || valid[start+i] {
					validBM[i>>6] |= uint64(1) << (uint(i) & 63)
				}
			}
		}

		var blockDict []string
		var blockGlobalCodes []uint32
		var codeBW uint8
		var packedCodes []byte

		if hasNonNull {
			sort.Slice(localDistinct, func(i, j int) bool { return localDistinct[i] < localDistinct[j] })
			// Deduplicate sorted global codes in this block.
			uLen := 0
			for _, gc := range localDistinct {
				if uLen == 0 || localDistinct[uLen-1] != gc {
					localDistinct[uLen] = gc
					uLen++
				}
			}
			blockGlobalCodes = make([]uint32, uLen)
			copy(blockGlobalCodes, localDistinct[:uLen])

			blockDict = make([]string, uLen)
			for i, gc := range blockGlobalCodes {
				blockDict[i] = sortedDict[gc]
			}

			if uLen > 1 {
				codeBW = uint8(bits.Len(uint(uLen - 1)))
				for i := 0; i < cnt; i++ {
					if valid == nil || valid[start+i] {
						gc := rowGlobalCodes[i]
						// Binary search in blockGlobalCodes (tiny, typically <= 128).
						lo, hi := 0, uLen
						for lo < hi {
							mid := int(uint(lo+hi) >> 1)
							if blockGlobalCodes[mid] < gc {
								lo = mid + 1
							} else {
								hi = mid
							}
						}
						localCodeBuf[i] = uint64(lo)
					} else {
						localCodeBuf[i] = 0
					}
				}
				packedCodes = bitPackUint64s(localCodeBuf[:cnt], codeBW)
			}
		}

		compBytes += 32 + len(blockGlobalCodes)*4 + len(packedCodes) + len(validBM)*8 + len(ridSeg.PackedDeltas)
		blocks = append(blocks, StringDictZoneMapBlock{
			RowCount:       uint16(cnt),
			NullCount:      nullCnt,
			ValidBitmap:    validBM,
			MinCode:        minCode,
			MaxCode:        maxCode,
			SortedDict:     blockDict,
			globalCodes:    blockGlobalCodes,
			CodeBitWidth:   codeBW,
			BitPackedCodes: packedCodes,
			MiniBloom64:    bloom,
			rowIDs:         ridSeg,
		})
	}

	return &CompressedZoneMapColumn{
		Kind:                ZoneMapKindStringDict,
		ColumnName:          cfg.ColumnName,
		BlockSize:           blkSize,
		TotalRows:           n,
		SortedDict:          sortedDict,
		StringBlocks:        blocks,
		compressedByteEst:   compBytes,
		uncompressedByteEst: rawBytesTotal,
	}, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ============================================================================
// Block-Pruned Predicate Evaluation: FilterRowIDs
// ============================================================================

// FilterRowIDs evaluates pred over the compressed Zone-Map column, pruning cold blocks
// via Min/Max zone bounds, NullCount metadata, and 64-bit MiniBloom64 signatures with
// strictly 0 row decodes in skipped blocks.
func (c *CompressedZoneMapColumn) FilterRowIDs(pred ZoneMapPredicate) ([]int64, ZoneMapScanStats) {
	if c == nil {
		return nil, ZoneMapScanStats{}
	}
	switch c.Kind {
	case ZoneMapKindInt64:
		return c.filterInt64RowIDs(pred)
	case ZoneMapKindStringDict:
		return c.filterStringDictRowIDs(pred)
	default:
		return nil, ZoneMapScanStats{}
	}
}

func (c *CompressedZoneMapColumn) filterInt64RowIDs(pred ZoneMapPredicate) ([]int64, ZoneMapScanStats) {
	stats := ZoneMapScanStats{
		TotalRows:            c.TotalRows,
		TotalBlocks:          len(c.Int64Blocks),
		CompressedBytes:      c.compressedByteEst,
		UncompressedBytesEst: c.uncompressedByteEst,
	}
	if len(c.Int64Blocks) == 0 {
		return nil, stats
	}

	// Precompute IN set / Between feasibility once before touching blocks.
	var inSet map[int64]struct{}
	var inMin, inMax int64
	var eqMask uint64
	if pred.Op == ZoneMapBetween && pred.Int64Val > pred.Int64High {
		stats.BlocksSkipped = stats.TotalBlocks
		stats.BlocksSkippedMinMax = stats.TotalBlocks
		return nil, stats
	}
	if pred.Op == ZoneMapEq {
		eqMask = miniBloomMaskInt64(pred.Int64Val)
	}
	if pred.Op == ZoneMapInInt64 {
		if len(pred.Int64Set) == 0 {
			stats.BlocksSkipped = stats.TotalBlocks
			stats.BlocksSkippedMinMax = stats.TotalBlocks
			return nil, stats
		}
		inSet = make(map[int64]struct{}, len(pred.Int64Set))
		inMin = pred.Int64Set[0]
		inMax = pred.Int64Set[0]
		for _, v := range pred.Int64Set {
			inSet[v] = struct{}{}
			if v < inMin {
				inMin = v
			}
			if v > inMax {
				inMax = v
			}
		}
	}

	var matched []int64
	deltasBuf := make([]uint64, c.BlockSize)
	ridDeltasBuf := make([]uint64, c.BlockSize)
	ridsBuf := make([]int64, c.BlockSize)

	for bi := range c.Int64Blocks {
		blk := &c.Int64Blocks[bi]
		cnt := int(blk.RowCount)
		allNull := blk.NullCount == blk.RowCount

		if pred.Op == ZoneMapIsNull {
			if blk.NullCount == 0 {
				stats.BlocksSkipped++
				stats.BlocksSkippedMinMax++
				continue
			}
			stats.BlocksScanned++
			stats.RowsDecoded += cnt
			decodeRowIDAtAll(blk.rowIDs, cnt, ridDeltasBuf, ridsBuf)
			if allNull {
				matched = append(matched, ridsBuf[:cnt]...)
			} else {
				for i := 0; i < cnt; i++ {
					if !rowValidInBlock(blk.NullCount, blk.RowCount, blk.ValidBitmap, i) {
						matched = append(matched, ridsBuf[i])
					}
				}
			}
			continue
		}

		if allNull {
			stats.BlocksSkipped++
			stats.BlocksSkippedMinMax++
			continue
		}

		if pred.Op == ZoneMapIsNotNull {
			stats.BlocksScanned++
			stats.RowsDecoded += cnt
			decodeRowIDAtAll(blk.rowIDs, cnt, ridDeltasBuf, ridsBuf)
			if blk.NullCount == 0 {
				matched = append(matched, ridsBuf[:cnt]...)
			} else {
				for i := 0; i < cnt; i++ {
					if rowValidInBlock(blk.NullCount, blk.RowCount, blk.ValidBitmap, i) {
						matched = append(matched, ridsBuf[i])
					}
				}
			}
			continue
		}

		// 1. Zone-Map [MinInt64, MaxInt64] pruning (0 row decodes!)
		skipMinMax := false
		switch pred.Op {
		case ZoneMapEq:
			skipMinMax = pred.Int64Val < blk.MinInt64 || pred.Int64Val > blk.MaxInt64
		case ZoneMapNeq:
			skipMinMax = blk.MinInt64 == pred.Int64Val && blk.MaxInt64 == pred.Int64Val
		case ZoneMapLt:
			skipMinMax = blk.MinInt64 >= pred.Int64Val
		case ZoneMapLte:
			skipMinMax = blk.MinInt64 > pred.Int64Val
		case ZoneMapGt:
			skipMinMax = blk.MaxInt64 <= pred.Int64Val
		case ZoneMapGte:
			skipMinMax = blk.MaxInt64 < pred.Int64Val
		case ZoneMapBetween:
			skipMinMax = blk.MaxInt64 < pred.Int64Val || blk.MinInt64 > pred.Int64High
		case ZoneMapInInt64:
			skipMinMax = blk.MaxInt64 < inMin || blk.MinInt64 > inMax
		}
		if skipMinMax {
			stats.BlocksSkipped++
			stats.BlocksSkippedMinMax++
			continue
		}

		// 2. 64-bit MiniBloom64 pruning for equality / IN predicates (0 row decodes!)
		if pred.Op == ZoneMapEq {
			if (blk.MiniBloom64 & eqMask) != eqMask {
				stats.BlocksSkipped++
				stats.BlocksSkippedBloom++
				continue
			}
		} else if pred.Op == ZoneMapInInt64 {
			anyMayExist := false
			for _, v := range pred.Int64Set {
				if v >= blk.MinInt64 && v <= blk.MaxInt64 {
					m := miniBloomMaskInt64(v)
					if (blk.MiniBloom64 & m) == m {
						anyMayExist = true
						break
					}
				}
			}
			if !anyMayExist {
				stats.BlocksSkipped++
				stats.BlocksSkippedBloom++
				continue
			}
		}

		// 3. Whole-block tautology fast path (when every non-null value in block is guaranteed to satisfy pred):
		fullNonNullMatch := false
		switch pred.Op {
		case ZoneMapEq:
			fullNonNullMatch = blk.MinInt64 == pred.Int64Val && blk.MaxInt64 == pred.Int64Val
		case ZoneMapNeq:
			fullNonNullMatch = pred.Int64Val < blk.MinInt64 || pred.Int64Val > blk.MaxInt64
		case ZoneMapLt:
			fullNonNullMatch = blk.MaxInt64 < pred.Int64Val
		case ZoneMapLte:
			fullNonNullMatch = blk.MaxInt64 <= pred.Int64Val
		case ZoneMapGt:
			fullNonNullMatch = blk.MinInt64 > pred.Int64Val
		case ZoneMapGte:
			fullNonNullMatch = blk.MinInt64 >= pred.Int64Val
		case ZoneMapBetween:
			fullNonNullMatch = blk.MinInt64 >= pred.Int64Val && blk.MaxInt64 <= pred.Int64High
		}

		stats.BlocksScanned++
		stats.RowsDecoded += cnt
		decodeRowIDAtAll(blk.rowIDs, cnt, ridDeltasBuf, ridsBuf)

		if fullNonNullMatch {
			if blk.NullCount == 0 {
				matched = append(matched, ridsBuf[:cnt]...)
			} else {
				for i := 0; i < cnt; i++ {
					if rowValidInBlock(blk.NullCount, blk.RowCount, blk.ValidBitmap, i) {
						matched = append(matched, ridsBuf[i])
					}
				}
			}
			continue
		}

		// 4. Unpack FOR deltas and evaluate predicate directly!
		bitUnpackUint64sInto(deltasBuf[:cnt], blk.BitPackedDeltas, cnt, blk.BitWidth)
		baseU := uint64(blk.BaseValue)
		hasNulls := blk.NullCount > 0

		for i := 0; i < cnt; i++ {
			if hasNulls && !rowValidInBlock(blk.NullCount, blk.RowCount, blk.ValidBitmap, i) {
				continue
			}
			v := int64(baseU + deltasBuf[i])
			var ok bool
			switch pred.Op {
			case ZoneMapEq:
				ok = v == pred.Int64Val
			case ZoneMapNeq:
				ok = v != pred.Int64Val
			case ZoneMapLt:
				ok = v < pred.Int64Val
			case ZoneMapLte:
				ok = v <= pred.Int64Val
			case ZoneMapGt:
				ok = v > pred.Int64Val
			case ZoneMapGte:
				ok = v >= pred.Int64Val
			case ZoneMapBetween:
				ok = v >= pred.Int64Val && v <= pred.Int64High
			case ZoneMapInInt64:
				_, ok = inSet[v]
			}
			if ok {
				matched = append(matched, ridsBuf[i])
			}
		}
	}

	stats.RowsMatched = len(matched)
	return matched, stats
}

func (c *CompressedZoneMapColumn) filterStringDictRowIDs(pred ZoneMapPredicate) ([]int64, ZoneMapScanStats) {
	stats := ZoneMapScanStats{
		TotalRows:            c.TotalRows,
		TotalBlocks:          len(c.StringBlocks),
		CompressedBytes:      c.compressedByteEst,
		UncompressedBytesEst: c.uncompressedByteEst,
	}
	if len(c.StringBlocks) == 0 {
		return nil, stats
	}

	dictLen := len(c.SortedDict)

	// Map string predicate into global integer dictionary code interval [loCode, hiCode] ONCE!
	var loCode, hiCode int // inclusive global dictionary range
	var neqCode int = -1
	var inGlobalCodes map[uint32]struct{}
	var inCodesSlice []uint32
	var eqBloom uint64
	impossible := false

	switch pred.Op {
	case ZoneMapEq:
		if dictLen == 0 {
			impossible = true
		} else {
			idx := sort.SearchStrings(c.SortedDict, pred.StringVal)
			if idx >= dictLen || c.SortedDict[idx] != pred.StringVal {
				impossible = true
			} else {
				loCode, hiCode = idx, idx
				eqBloom = miniBloomMaskString(pred.StringVal)
			}
		}

	case ZoneMapNeq:
		loCode, hiCode = 0, dictLen-1
		if dictLen > 0 {
			idx := sort.SearchStrings(c.SortedDict, pred.StringVal)
			if idx < dictLen && c.SortedDict[idx] == pred.StringVal {
				neqCode = idx
			}
		}

	case ZoneMapLt:
		idx := sort.SearchStrings(c.SortedDict, pred.StringVal)
		loCode, hiCode = 0, idx-1
		if loCode > hiCode {
			impossible = true
		}

	case ZoneMapLte:
		idx := sort.SearchStrings(c.SortedDict, pred.StringVal)
		if idx < dictLen && c.SortedDict[idx] == pred.StringVal {
			hiCode = idx
		} else {
			hiCode = idx - 1
		}
		loCode = 0
		if loCode > hiCode {
			impossible = true
		}

	case ZoneMapGt:
		idx := sort.SearchStrings(c.SortedDict, pred.StringVal)
		if idx < dictLen && c.SortedDict[idx] == pred.StringVal {
			loCode = idx + 1
		} else {
			loCode = idx
		}
		hiCode = dictLen - 1
		if loCode > hiCode {
			impossible = true
		}

	case ZoneMapGte:
		loCode = sort.SearchStrings(c.SortedDict, pred.StringVal)
		hiCode = dictLen - 1
		if loCode > hiCode {
			impossible = true
		}

	case ZoneMapBetween:
		if pred.StringVal > pred.StringHigh || dictLen == 0 {
			impossible = true
		} else {
			loCode = sort.SearchStrings(c.SortedDict, pred.StringVal)
			hiIdx := sort.SearchStrings(c.SortedDict, pred.StringHigh)
			if hiIdx < dictLen && c.SortedDict[hiIdx] == pred.StringHigh {
				hiCode = hiIdx
			} else {
				hiCode = hiIdx - 1
			}
			if loCode > hiCode {
				impossible = true
			}
		}

	case ZoneMapInString:
		if dictLen == 0 || len(pred.StringSet) == 0 {
			impossible = true
		} else {
			inGlobalCodes = make(map[uint32]struct{}, len(pred.StringSet))
			loCode = dictLen
			hiCode = -1
			for _, s := range pred.StringSet {
				idx := sort.SearchStrings(c.SortedDict, s)
				if idx < dictLen && c.SortedDict[idx] == s {
					gc := uint32(idx)
					if _, dup := inGlobalCodes[gc]; !dup {
						inGlobalCodes[gc] = struct{}{}
						inCodesSlice = append(inCodesSlice, gc)
					}
					if idx < loCode {
						loCode = idx
					}
					if idx > hiCode {
						hiCode = idx
					}
				}
			}
			if len(inGlobalCodes) == 0 {
				impossible = true
			}
		}
	}

	if impossible && pred.Op != ZoneMapIsNull && pred.Op != ZoneMapIsNotNull {
		stats.BlocksSkipped = stats.TotalBlocks
		stats.BlocksSkippedMinMax = stats.TotalBlocks
		return nil, stats
	}

	var matched []int64
	codesBuf := make([]uint64, c.BlockSize)
	ridDeltasBuf := make([]uint64, c.BlockSize)
	ridsBuf := make([]int64, c.BlockSize)

	for bi := range c.StringBlocks {
		blk := &c.StringBlocks[bi]
		cnt := int(blk.RowCount)
		allNull := blk.NullCount == blk.RowCount

		if pred.Op == ZoneMapIsNull {
			if blk.NullCount == 0 {
				stats.BlocksSkipped++
				stats.BlocksSkippedMinMax++
				continue
			}
			stats.BlocksScanned++
			stats.RowsDecoded += cnt
			decodeRowIDAtAll(blk.rowIDs, cnt, ridDeltasBuf, ridsBuf)
			if allNull {
				matched = append(matched, ridsBuf[:cnt]...)
			} else {
				for i := 0; i < cnt; i++ {
					if !rowValidInBlock(blk.NullCount, blk.RowCount, blk.ValidBitmap, i) {
						matched = append(matched, ridsBuf[i])
					}
				}
			}
			continue
		}

		if allNull {
			stats.BlocksSkipped++
			stats.BlocksSkippedMinMax++
			continue
		}

		if pred.Op == ZoneMapIsNotNull {
			stats.BlocksScanned++
			stats.RowsDecoded += cnt
			decodeRowIDAtAll(blk.rowIDs, cnt, ridDeltasBuf, ridsBuf)
			if blk.NullCount == 0 {
				matched = append(matched, ridsBuf[:cnt]...)
			} else {
				for i := 0; i < cnt; i++ {
					if rowValidInBlock(blk.NullCount, blk.RowCount, blk.ValidBitmap, i) {
						matched = append(matched, ridsBuf[i])
					}
				}
			}
			continue
		}

		// 1. Order-preserving [MinCode, MaxCode] Zone-Map pruning (0 row decodes!)
		minC := int(blk.MinCode)
		maxC := int(blk.MaxCode)
		if pred.Op == ZoneMapNeq {
			if neqCode >= 0 && minC == neqCode && maxC == neqCode {
				stats.BlocksSkipped++
				stats.BlocksSkippedMinMax++
				continue
			}
		} else {
			if maxC < loCode || minC > hiCode {
				stats.BlocksSkipped++
				stats.BlocksSkippedMinMax++
				continue
			}
		}

		// 2. 64-bit MiniBloom64 pruning for equality / IN string predicates (0 row decodes!)
		if pred.Op == ZoneMapEq {
			if (blk.MiniBloom64 & eqBloom) != eqBloom {
				stats.BlocksSkipped++
				stats.BlocksSkippedBloom++
				continue
			}
		} else if pred.Op == ZoneMapInString {
			anyMayExist := false
			for _, gc := range inCodesSlice {
				if int(gc) >= minC && int(gc) <= maxC {
					m := miniBloomMaskString(c.SortedDict[gc])
					if (blk.MiniBloom64 & m) == m {
						anyMayExist = true
						break
					}
				}
			}
			if !anyMayExist {
				stats.BlocksSkipped++
				stats.BlocksSkippedBloom++
				continue
			}
		}

		// 3. Whole-block tautology fast path!
		fullNonNullMatch := false
		if pred.Op == ZoneMapNeq {
			fullNonNullMatch = neqCode < 0 || neqCode < minC || neqCode > maxC
		} else if pred.Op != ZoneMapInString {
			fullNonNullMatch = minC >= loCode && maxC <= hiCode
		}

		stats.BlocksScanned++
		stats.RowsDecoded += cnt
		decodeRowIDAtAll(blk.rowIDs, cnt, ridDeltasBuf, ridsBuf)

		if fullNonNullMatch {
			if blk.NullCount == 0 {
				matched = append(matched, ridsBuf[:cnt]...)
			} else {
				for i := 0; i < cnt; i++ {
					if rowValidInBlock(blk.NullCount, blk.RowCount, blk.ValidBitmap, i) {
						matched = append(matched, ridsBuf[i])
					}
				}
			}
			continue
		}

		// 4. Unpack bit-packed local dictionary codes and test in integer code space!
		bitUnpackUint64sInto(codesBuf[:cnt], blk.BitPackedCodes, cnt, blk.CodeBitWidth)
		hasNulls := blk.NullCount > 0
		gCodes := blk.globalCodes

		for i := 0; i < cnt; i++ {
			if hasNulls && !rowValidInBlock(blk.NullCount, blk.RowCount, blk.ValidBitmap, i) {
				continue
			}
			gc := gCodes[codesBuf[i]]
			var ok bool
			if pred.Op == ZoneMapNeq {
				ok = int(gc) != neqCode
			} else if pred.Op == ZoneMapInString {
				_, ok = inGlobalCodes[gc]
			} else {
				ok = int(gc) >= loCode && int(gc) <= hiCode
			}
			if ok {
				matched = append(matched, ridsBuf[i])
			}
		}
	}

	stats.RowsMatched = len(matched)
	return matched, stats
}

// ============================================================================
// Binary Serialization (MarshalBinary / UnmarshalZoneMapColumn) & Shadow Persistence
// ============================================================================

const zoneMapBinaryMagic = "RGZM01\x00\x01"

func appendUvarintBuf(b []byte, v uint64) []byte {
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], v)
	return append(b, tmp[:n]...)
}

func appendInt64LE(b []byte, v int64) []byte {
	var tmp [8]byte
	binary.LittleEndian.PutUint64(tmp[:], uint64(v))
	return append(b, tmp[:]...)
}

func appendUint64LE(b []byte, v uint64) []byte {
	var tmp [8]byte
	binary.LittleEndian.PutUint64(tmp[:], v)
	return append(b, tmp[:]...)
}

func appendBytesPrefixed(b []byte, p []byte) []byte {
	b = appendUvarintBuf(b, uint64(len(p)))
	return append(b, p...)
}

func appendRowIDSeg(b []byte, seg packedRowIDSegment) []byte {
	b = appendInt64LE(b, seg.Base)
	if seg.MonotonicStep {
		return append(b, 1)
	}
	b = append(b, 0, seg.BitWidth)
	return appendBytesPrefixed(b, seg.PackedDeltas)
}

func appendValidBitmap(b []byte, words []uint64) []byte {
	b = appendUvarintBuf(b, uint64(len(words)))
	for _, w := range words {
		b = appendUint64LE(b, w)
	}
	return b
}

// MarshalBinary serializes c into a self-verifying (Castagnoli CRC32C) binary segment
// suitable for durable storage inside SQLite BLOB shadow tables.
func (c *CompressedZoneMapColumn) MarshalBinary() ([]byte, error) {
	if c == nil {
		return nil, errors.New("sqlite: nil CompressedZoneMapColumn")
	}
	if c.Kind != ZoneMapKindInt64 && c.Kind != ZoneMapKindStringDict {
		return nil, fmt.Errorf("sqlite: unsupported ZoneMapColumnKind %d", c.Kind)
	}

	out := make([]byte, 0, c.compressedByteEst+64)
	out = append(out, zoneMapBinaryMagic...)
	out = append(out, byte(c.Kind))
	out = appendBytesPrefixed(out, []byte(c.ColumnName))
	out = appendUvarintBuf(out, uint64(c.BlockSize))
	out = appendUvarintBuf(out, uint64(c.TotalRows))

	if c.Kind == ZoneMapKindInt64 {
		out = appendUvarintBuf(out, uint64(len(c.Int64Blocks)))
		for i := range c.Int64Blocks {
			blk := &c.Int64Blocks[i]
			out = appendUvarintBuf(out, uint64(blk.RowCount))
			out = appendUvarintBuf(out, uint64(blk.NullCount))
			out = appendValidBitmap(out, blk.ValidBitmap)
			out = appendInt64LE(out, blk.MinInt64)
			out = appendInt64LE(out, blk.MaxInt64)
			out = append(out, blk.BitWidth)
			out = appendInt64LE(out, blk.BaseValue)
			out = appendUint64LE(out, blk.MiniBloom64)
			out = appendBytesPrefixed(out, blk.BitPackedDeltas)
			out = appendRowIDSeg(out, blk.rowIDs)
		}
	} else {
		out = appendUvarintBuf(out, uint64(len(c.SortedDict)))
		for _, s := range c.SortedDict {
			out = appendBytesPrefixed(out, []byte(s))
		}
		out = appendUvarintBuf(out, uint64(len(c.StringBlocks)))
		for i := range c.StringBlocks {
			blk := &c.StringBlocks[i]
			out = appendUvarintBuf(out, uint64(blk.RowCount))
			out = appendUvarintBuf(out, uint64(blk.NullCount))
			out = appendValidBitmap(out, blk.ValidBitmap)
			out = appendUvarintBuf(out, uint64(blk.MinCode))
			out = appendUvarintBuf(out, uint64(blk.MaxCode))
			out = append(out, blk.CodeBitWidth)
			out = appendUint64LE(out, blk.MiniBloom64)
			out = appendUvarintBuf(out, uint64(len(blk.globalCodes)))
			var prevGC uint32
			for k, gc := range blk.globalCodes {
				if k == 0 {
					out = appendUvarintBuf(out, uint64(gc))
				} else {
					out = appendUvarintBuf(out, uint64(gc-prevGC))
				}
				prevGC = gc
			}
			out = appendBytesPrefixed(out, blk.BitPackedCodes)
			out = appendRowIDSeg(out, blk.rowIDs)
		}
	}

	checksum := crc32.Checksum(out, zoneMapCRC32CTable)
	var crcBytes [4]byte
	binary.LittleEndian.PutUint32(crcBytes[:], checksum)
	out = append(out, crcBytes[:]...)
	return out, nil
}

type zmReader struct {
	buf []byte
	pos int
}

func (r *zmReader) readByte() (byte, error) {
	if r.pos >= len(r.buf) {
		return 0, ErrCorruptZoneMapBlob
	}
	b := r.buf[r.pos]
	r.pos++
	return b, nil
}

func (r *zmReader) readUvarint() (uint64, error) {
	v, n := binary.Uvarint(r.buf[r.pos:])
	if n <= 0 {
		return 0, ErrCorruptZoneMapBlob
	}
	r.pos += n
	return v, nil
}

func (r *zmReader) readUint64LE() (uint64, error) {
	if r.pos+8 > len(r.buf) {
		return 0, ErrCorruptZoneMapBlob
	}
	v := binary.LittleEndian.Uint64(r.buf[r.pos : r.pos+8])
	r.pos += 8
	return v, nil
}

func (r *zmReader) readInt64LE() (int64, error) {
	u, err := r.readUint64LE()
	return int64(u), err
}

func (r *zmReader) readBytesPrefixed() ([]byte, error) {
	ln, err := r.readUvarint()
	if err != nil || ln > uint64(len(r.buf)-r.pos) {
		return nil, ErrCorruptZoneMapBlob
	}
	cp := make([]byte, int(ln))
	copy(cp, r.buf[r.pos:r.pos+int(ln)])
	r.pos += int(ln)
	return cp, nil
}

func (r *zmReader) readValidBitmap() ([]uint64, error) {
	wLen, err := r.readUvarint()
	if err != nil || wLen > uint64((len(r.buf)-r.pos)/8) {
		return nil, ErrCorruptZoneMapBlob
	}
	if wLen == 0 {
		return nil, nil
	}
	words := make([]uint64, int(wLen))
	for i := range words {
		w, err := r.readUint64LE()
		if err != nil {
			return nil, err
		}
		words[i] = w
	}
	return words, nil
}

func (r *zmReader) readRowIDSeg() (packedRowIDSegment, error) {
	base, err := r.readInt64LE()
	if err != nil {
		return packedRowIDSegment{}, err
	}
	stepFlag, err := r.readByte()
	if err != nil {
		return packedRowIDSegment{}, err
	}
	if stepFlag == 1 {
		return packedRowIDSegment{Base: base, MonotonicStep: true}, nil
	}
	bw, err := r.readByte()
	if err != nil || bw > 64 {
		return packedRowIDSegment{}, ErrCorruptZoneMapBlob
	}
	packed, err := r.readBytesPrefixed()
	if err != nil {
		return packedRowIDSegment{}, err
	}
	return packedRowIDSegment{
		Base:         base,
		BitWidth:     bw,
		PackedDeltas: packed,
	}, nil
}

// UnmarshalZoneMapColumn verifies the trailing CRC32C checksum and reconstructs a
// CompressedZoneMapColumn from a binary payload produced by MarshalBinary.
func UnmarshalZoneMapColumn(data []byte) (*CompressedZoneMapColumn, error) {
	if len(data) < len(zoneMapBinaryMagic)+4+5 {
		return nil, ErrCorruptZoneMapBlob
	}
	body := data[:len(data)-4]
	wantCRC := binary.LittleEndian.Uint32(data[len(data)-4:])
	if crc32.Checksum(body, zoneMapCRC32CTable) != wantCRC {
		return nil, ErrCorruptZoneMapBlob
	}
	if string(body[:len(zoneMapBinaryMagic)]) != zoneMapBinaryMagic {
		return nil, ErrCorruptZoneMapBlob
	}

	rd := &zmReader{buf: body, pos: len(zoneMapBinaryMagic)}
	kindByte, err := rd.readByte()
	if err != nil {
		return nil, err
	}
	kind := ZoneMapColumnKind(kindByte)
	if kind != ZoneMapKindInt64 && kind != ZoneMapKindStringDict {
		return nil, ErrCorruptZoneMapBlob
	}
	colNameBytes, err := rd.readBytesPrefixed()
	if err != nil {
		return nil, err
	}
	blkSizeU, err := rd.readUvarint()
	if err != nil || blkSizeU == 0 || blkSizeU > 65535 {
		return nil, ErrCorruptZoneMapBlob
	}
	totalRowsU, err := rd.readUvarint()
	if err != nil {
		return nil, err
	}

	col := &CompressedZoneMapColumn{
		Kind:                kind,
		ColumnName:          string(colNameBytes),
		BlockSize:           int(blkSizeU),
		TotalRows:           int(totalRowsU),
		compressedByteEst:   len(data),
		uncompressedByteEst: int(totalRowsU) * 16,
	}

	if kind == ZoneMapKindInt64 {
		nBlocks, err := rd.readUvarint()
		if err != nil || nBlocks > uint64(len(body)) {
			return nil, ErrCorruptZoneMapBlob
		}
		blocks := make([]Int64ZoneMapBlock, int(nBlocks))
		for i := range blocks {
			rc, err := rd.readUvarint()
			if err != nil || rc > blkSizeU {
				return nil, ErrCorruptZoneMapBlob
			}
			nc, err := rd.readUvarint()
			if err != nil || nc > rc {
				return nil, ErrCorruptZoneMapBlob
			}
			vbm, err := rd.readValidBitmap()
			if err != nil {
				return nil, err
			}
			minV, err := rd.readInt64LE()
			if err != nil {
				return nil, err
			}
			maxV, err := rd.readInt64LE()
			if err != nil {
				return nil, err
			}
			bw, err := rd.readByte()
			if err != nil || bw > 64 {
				return nil, ErrCorruptZoneMapBlob
			}
			baseV, err := rd.readInt64LE()
			if err != nil {
				return nil, err
			}
			bloom, err := rd.readUint64LE()
			if err != nil {
				return nil, err
			}
			packed, err := rd.readBytesPrefixed()
			if err != nil {
				return nil, err
			}
			ridSeg, err := rd.readRowIDSeg()
			if err != nil {
				return nil, err
			}
			blocks[i] = Int64ZoneMapBlock{
				RowCount:        uint16(rc),
				NullCount:       uint16(nc),
				ValidBitmap:     vbm,
				MinInt64:        minV,
				MaxInt64:        maxV,
				BitWidth:        bw,
				BaseValue:       baseV,
				BitPackedDeltas: packed,
				MiniBloom64:     bloom,
				rowIDs:          ridSeg,
			}
		}
		if rd.pos != len(body) {
			return nil, ErrCorruptZoneMapBlob
		}
		col.Int64Blocks = blocks
		return col, nil
	}

	dictLen, err := rd.readUvarint()
	if err != nil || dictLen > uint64(len(body)) {
		return nil, ErrCorruptZoneMapBlob
	}
	sortedDict := make([]string, int(dictLen))
	for i := range sortedDict {
		sb, err := rd.readBytesPrefixed()
		if err != nil {
			return nil, err
		}
		sortedDict[i] = string(sb)
	}
	col.SortedDict = sortedDict

	nBlocks, err := rd.readUvarint()
	if err != nil || nBlocks > uint64(len(body)) {
		return nil, ErrCorruptZoneMapBlob
	}
	blocks := make([]StringDictZoneMapBlock, int(nBlocks))
	for i := range blocks {
		rc, err := rd.readUvarint()
		if err != nil || rc > blkSizeU {
			return nil, ErrCorruptZoneMapBlob
		}
		nc, err := rd.readUvarint()
		if err != nil || nc > rc {
			return nil, ErrCorruptZoneMapBlob
		}
		vbm, err := rd.readValidBitmap()
		if err != nil {
			return nil, err
		}
		minC, err := rd.readUvarint()
		if err != nil {
			return nil, err
		}
		maxC, err := rd.readUvarint()
		if err != nil {
			return nil, err
		}
		bw, err := rd.readByte()
		if err != nil || bw > 64 {
			return nil, ErrCorruptZoneMapBlob
		}
		bloom, err := rd.readUint64LE()
		if err != nil {
			return nil, err
		}
		gcLen, err := rd.readUvarint()
		if err != nil || gcLen > dictLen {
			return nil, ErrCorruptZoneMapBlob
		}
		gCodes := make([]uint32, int(gcLen))
		bDict := make([]string, int(gcLen))
		var curGC uint64
		for k := 0; k < int(gcLen); k++ {
			delta, err := rd.readUvarint()
			if err != nil {
				return nil, err
			}
			curGC += delta
			if curGC >= dictLen {
				return nil, ErrCorruptZoneMapBlob
			}
			gCodes[k] = uint32(curGC)
			bDict[k] = sortedDict[curGC]
		}
		packed, err := rd.readBytesPrefixed()
		if err != nil {
			return nil, err
		}
		ridSeg, err := rd.readRowIDSeg()
		if err != nil {
			return nil, err
		}
		blocks[i] = StringDictZoneMapBlock{
			RowCount:       uint16(rc),
			NullCount:      uint16(nc),
			ValidBitmap:    vbm,
			MinCode:        uint32(minC),
			MaxCode:        uint32(maxC),
			SortedDict:     bDict,
			globalCodes:    gCodes,
			CodeBitWidth:   bw,
			BitPackedCodes: packed,
			MiniBloom64:    bloom,
			rowIDs:         ridSeg,
		}
	}
	if rd.pos != len(body) {
		return nil, ErrCorruptZoneMapBlob
	}
	col.StringBlocks = blocks
	return col, nil
}

// PersistZoneMapShadowSegment persists a serialized CompressedZoneMapColumn into a standard
// SQLite3 BLOB shadow table (`CREATE TABLE IF NOT EXISTS <shadowTable> (...)`), maintaining
// 100% /usr/bin/sqlite3 on-disk B-Tree compatibility.
func PersistZoneMapShadowSegment(ctx context.Context, eng *Engine, shadowTable string, segmentName string, col *CompressedZoneMapColumn) error {
	if eng == nil || col == nil {
		return errors.New("sqlite: nil engine or zone-map column")
	}
	blob, err := col.MarshalBinary()
	if err != nil {
		return err
	}
	ddl := fmt.Sprintf(
		"CREATE TABLE IF NOT EXISTS %s (segment_name TEXT PRIMARY KEY, column_name TEXT NOT NULL, kind INTEGER NOT NULL, total_rows INTEGER NOT NULL, payload BLOB NOT NULL)",
		formatSQLIdent(shadowTable),
	)
	if _, err := eng.Exec(ctx, ddl); err != nil {
		return err
	}
	upsertSQL := fmt.Sprintf(
		"INSERT OR REPLACE INTO %s (segment_name, column_name, kind, total_rows, payload) VALUES (?, ?, ?, ?, ?)",
		formatSQLIdent(shadowTable),
	)
	_, err = eng.Exec(ctx, upsertSQL, segmentName, col.ColumnName, int64(col.Kind), int64(col.TotalRows), blob)
	return err
}

// LoadZoneMapShadowSegment loads and verifies a CompressedZoneMapColumn from shadowTable.
func LoadZoneMapShadowSegment(ctx context.Context, eng *Engine, shadowTable string, segmentName string) (*CompressedZoneMapColumn, error) {
	if eng == nil {
		return nil, errors.New("sqlite: nil engine")
	}
	q := fmt.Sprintf("SELECT payload FROM %s WHERE segment_name = ?", formatSQLIdent(shadowTable))
	qr, err := eng.Query(ctx, q, segmentName)
	if err != nil {
		return nil, err
	}
	if len(qr.Rows) == 0 || len(qr.Rows[0]) == 0 || qr.Rows[0][0].IsNull() {
		return nil, fmt.Errorf("sqlite: zone-map shadow segment %q not found in %s", segmentName, shadowTable)
	}
	return UnmarshalZoneMapColumn(qr.Rows[0][0].Bytes())
}
