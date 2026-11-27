package sqlite

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"math/bits"
	"sort"
	"strconv"
	"strings"
)

// ============================================================================
// 1. Vectorized Columnar Batch Engine, Linear-Probing Hash Aggregate & Hash-Join
//    (v0.13.0)
// ============================================================================

// DefaultVectorBatchSize is the default row capacity per columnar VectorizedBatch.
const DefaultVectorBatchSize = 1024

// VectorColumnKind identifies the contiguous typed slice representation of a VectorColumn.
type VectorColumnKind uint8

const (
	VectorColInt64 VectorColumnKind = iota + 1
	VectorColFloat64
	VectorColString
)

// VectorColumn stores a contiguous typed columnar vector and a 64-bit word validity bitmap
// (bit = 1 means non-NULL / valid; bit = 0 means SQL NULL).
type VectorColumn struct {
	Name        string
	Kind        VectorColumnKind
	Int64s      []int64
	Float64s    []float64
	Strings     []string
	ValidBitmap []uint64
}

// IsValid reports whether row r is non-NULL in c.
func (c *VectorColumn) IsValid(r int) bool {
	w := r >> 6
	if w < 0 || w >= len(c.ValidBitmap) {
		return false
	}
	return (c.ValidBitmap[w] & (uint64(1) << (uint(r) & 63))) != 0
}

// SetValid marks row r as non-NULL in c.
func (c *VectorColumn) SetValid(r int) {
	c.ValidBitmap[r>>6] |= uint64(1) << (uint(r) & 63)
}

// SetNull marks row r as SQL NULL in c.
func (c *VectorColumn) SetNull(r int) {
	c.ValidBitmap[r>>6] &^= uint64(1) << (uint(r) & 63)
}

// ValidCount returns the exact count of non-NULL rows among [0, nRows) using hardware popcount.
func (c *VectorColumn) ValidCount(nRows int) int {
	if nRows <= 0 || len(c.ValidBitmap) == 0 {
		return 0
	}
	fullWords := nRows >> 6
	remBits := uint(nRows & 63)
	total := 0
	for i := 0; i < fullWords && i < len(c.ValidBitmap); i++ {
		total += bits.OnesCount64(c.ValidBitmap[i])
	}
	if remBits > 0 && fullWords < len(c.ValidBitmap) {
		mask := (uint64(1) << remBits) - 1
		total += bits.OnesCount64(c.ValidBitmap[fullWords] & mask)
	}
	return total
}

// VectorizedBatch holds a columnar batch of up to Capacity rows with contiguous typed slices
// and 64-bit validity bitmaps, eliminating per-row Value slice and interface{} boxing allocations.
type VectorizedBatch struct {
	RowCount int
	Capacity int
	Columns  []VectorColumn
}

// NewVectorizedBatch allocates a reusable columnar batch for the given column names and kinds.
func NewVectorizedBatch(capacity int, names []string, kinds []VectorColumnKind) *VectorizedBatch {
	if capacity <= 0 {
		capacity = DefaultVectorBatchSize
	}
	words := (capacity + 63) >> 6
	cols := make([]VectorColumn, len(kinds))
	for i, k := range kinds {
		var name string
		if i < len(names) {
			name = names[i]
		}
		vc := VectorColumn{
			Name:        name,
			Kind:        k,
			ValidBitmap: make([]uint64, words),
		}
		switch k {
		case VectorColInt64:
			vc.Int64s = make([]int64, capacity)
		case VectorColFloat64:
			vc.Float64s = make([]float64, capacity)
		case VectorColString:
			vc.Strings = make([]string, capacity)
		}
		cols[i] = vc
	}
	return &VectorizedBatch{
		RowCount: 0,
		Capacity: capacity,
		Columns:  cols,
	}
}

// Reset clears the validity bitmaps and resets RowCount to 0 so the batch buffers can be reused.
func (b *VectorizedBatch) Reset() {
	b.RowCount = 0
	for i := range b.Columns {
		clear(b.Columns[i].ValidBitmap)
	}
}

// ColumnIndex returns the 0-based column index matching name (case-insensitive), or -1 if absent.
func (b *VectorizedBatch) ColumnIndex(name string) int {
	for i := range b.Columns {
		if strings.EqualFold(b.Columns[i].Name, name) {
			return i
		}
	}
	return -1
}

// ToValues materializes the batch into standard SQLite Value rows (useful at top-level query boundaries).
func (b *VectorizedBatch) ToValues() [][]Value {
	if b == nil || b.RowCount == 0 {
		return nil
	}
	nCols := len(b.Columns)
	out := make([][]Value, b.RowCount)
	flat := make([]Value, b.RowCount*nCols)
	for r := 0; r < b.RowCount; r++ {
		row := flat[r*nCols : (r+1)*nCols]
		for c := 0; c < nCols; c++ {
			col := &b.Columns[c]
			if !col.IsValid(r) {
				row[c] = NullValue()
				continue
			}
			switch col.Kind {
			case VectorColInt64:
				row[c] = IntValue(col.Int64s[r])
			case VectorColFloat64:
				row[c] = FloatValue(col.Float64s[r])
			case VectorColString:
				row[c] = TextValue(col.Strings[r])
			default:
				row[c] = NullValue()
			}
		}
		out[r] = row
	}
	return out
}

// VectorizedExecutionEnabled reports whether planner-level vectorized columnar acceleration is active.
func (e *Engine) VectorizedExecutionEnabled() bool {
	if e == nil || e.shared == nil {
		return true
	}
	return !e.rootCoordinator().shared.disableVectorizedExec.Load()
}

// SetVectorizedExecutionEnabled toggles planner-level vectorized columnar execution on or off.
func (e *Engine) SetVectorizedExecutionEnabled(enabled bool) {
	if e == nil || e.shared == nil {
		return
	}
	root := e.rootCoordinator()
	root.shared.disableVectorizedExec.Store(!enabled)
	root.shared.attachMu.RLock()
	if root.shared.tempEngine != nil {
		root.shared.tempEngine.shared.disableVectorizedExec.Store(!enabled)
	}
	for _, att := range root.shared.attached {
		att.engine.shared.disableVectorizedExec.Store(!enabled)
	}
	root.shared.attachMu.RUnlock()
}

// VectorizedBatchesLastQuery returns the number of columnar VectorizedBatches processed by the
// most recent vectorized SELECT or ScanTableVectorized call on this Engine.
func (e *Engine) VectorizedBatchesLastQuery() int64 {
	if e == nil || e.shared == nil {
		return 0
	}
	return e.rootCoordinator().shared.lastQueryVectorizedBatches.Load()
}

func (e *Engine) sumManagedVectorizedBatches() int64 {
	if e == nil || e.shared == nil {
		return 0
	}
	root := e.rootCoordinator()
	total := root.shared.vectorizedBatchCounter.Load()
	root.shared.attachMu.RLock()
	if root.shared.tempEngine != nil && root.shared.tempEngine.shared != nil {
		total += root.shared.tempEngine.shared.vectorizedBatchCounter.Load()
	}
	for _, att := range root.shared.attached {
		if att.engine != nil && att.engine.shared != nil {
			total += att.engine.shared.vectorizedBatchCounter.Load()
		}
	}
	root.shared.attachMu.RUnlock()
	return total
}

func (e *Engine) addVectorizedBatchCount(n int64) {
	if n <= 0 || e == nil || e.shared == nil {
		return
	}
	e.shared.vectorizedBatchCounter.Add(n)
}

func (e *Engine) execPragmaVectorizedExecution(ec *evalContext, stmt *PragmaStmt) *QueryResult {
	if stmt.HasValue || stmt.Arg != "" {
		raw := strings.TrimSpace(stmt.Arg)
		if stmt.HasValue && stmt.Value != nil {
			if v, err := evalExpr(ec, stmt.Value); err == nil {
				raw = strings.TrimSpace(v.AsString())
			}
		}
		up := strings.ToUpper(raw)
		switch up {
		case "1", "ON", "TRUE", "YES":
			e.SetVectorizedExecutionEnabled(true)
		case "0", "OFF", "FALSE", "NO":
			e.SetVectorizedExecutionEnabled(false)
		}
		return &QueryResult{}
	}
	flag := int64(0)
	if e.VectorizedExecutionEnabled() {
		flag = 1
	}
	return &QueryResult{
		Columns: []string{strings.ToLower(stmt.Name)},
		Rows:    [][]Value{{IntValue(flag)}},
	}
}

func inferVectorColumnKind(aff ColumnAffinity) VectorColumnKind {
	switch aff {
	case AffinityInteger:
		return VectorColInt64
	case AffinityReal, AffinityNumeric:
		return VectorColFloat64
	default:
		return VectorColString
	}
}

// tableScanZeroCopy walks a SQLite Table B+Tree directly from page buffers without allocating
// per-cell byte copies for non-overflow leaf records.
func (p *pager) tableScanZeroCopy(rootPg uint32, fn func(rowid int64, payload []byte) (bool, error)) error {
	visited := make(map[uint32]bool)
	usable := p.usableSize()

	var walk func(pgno uint32) (bool, error)
	walk = func(pgno uint32) (bool, error) {
		if visited[pgno] {
			return false, fmt.Errorf("%w: cycle at page %d", ErrCorruptPage, pgno)
		}
		visited[pgno] = true
		if rootPg > 1 {
			p.tableLookups.Add(1)
		}
		buf, err := p.readPage(pgno)
		if err != nil {
			return false, err
		}
		if usable > len(buf) {
			return false, fmt.Errorf("%w: usable size %d exceeds page buffer %d", ErrCorruptPage, usable, len(buf))
		}
		hdrOff := pageHeaderOffset(pgno)
		pageType := buf[hdrOff]
		hdrLen, err := btreeHeaderLen(pageType)
		if err != nil {
			return false, fmt.Errorf("page %d: %w", pgno, err)
		}
		ncells := int(binary.BigEndian.Uint16(buf[hdrOff+3 : hdrOff+5]))
		cstart := int(binary.BigEndian.Uint16(buf[hdrOff+5 : hdrOff+7]))
		if cstart == 0 {
			cstart = 65536
		}
		ptrStart := hdrOff + hdrLen
		if ptrStart+ncells*2 > usable || ptrStart+ncells*2 > cstart {
			return false, fmt.Errorf("%w: page %d corrupt cell pointer region", ErrCorruptPage, pgno)
		}

		switch pageType {
		case PageTypeLeafTable:
			for i := 0; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				if off < cstart || off >= usable {
					return false, fmt.Errorf("%w: page %d cell %d offset out of bounds", ErrCorruptPage, pgno, i)
				}
				pLenU64, n1 := GetVarint(buf[off:usable])
				if n1 == 0 {
					return false, fmt.Errorf("%w: page %d cell %d bad payload varint", ErrCorruptPage, pgno, i)
				}
				rowidU64, n2 := GetVarint(buf[off+n1 : usable])
				if n2 == 0 {
					return false, fmt.Errorf("%w: page %d cell %d bad rowid varint", ErrCorruptPage, pgno, i)
				}
				pLen := int(pLenU64)
				localLen := localPayloadSize(pLen, usable, false)
				bodyOff := off + n1 + n2
				if pLen <= localLen {
					if bodyOff+localLen > usable {
						return false, fmt.Errorf("%w: page %d cell %d payload out of bounds", ErrCorruptPage, pgno, i)
					}
					cont, err := fn(int64(rowidU64), buf[bodyOff:bodyOff+localLen])
					if err != nil || !cont {
						return false, err
					}
				} else {
					if bodyOff+localLen+4 > usable {
						return false, fmt.Errorf("%w: page %d cell %d overflow out of bounds", ErrCorruptPage, pgno, i)
					}
					ovf := binary.BigEndian.Uint32(buf[bodyOff+localLen : bodyOff+localLen+4])
					full, err := p.readFullPayload(buf[bodyOff:bodyOff+localLen], pLen, ovf)
					if err != nil {
						return false, err
					}
					cont, err := fn(int64(rowidU64), full)
					if err != nil || !cont {
						return false, err
					}
				}
			}
			return true, nil

		case PageTypeInteriorTable:
			rightChild := binary.BigEndian.Uint32(buf[hdrOff+8 : hdrOff+12])
			for i := 0; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				if off < cstart || off+5 > usable {
					return false, fmt.Errorf("%w: page %d interior cell %d offset out of bounds", ErrCorruptPage, pgno, i)
				}
				left := binary.BigEndian.Uint32(buf[off : off+4])
				cont, err := walk(left)
				if err != nil || !cont {
					return false, err
				}
			}
			return walk(rightChild)

		default:
			return false, fmt.Errorf("%w: unexpected page type 0x%02x in table scan", ErrCorruptPage, pageType)
		}
	}

	_, err := walk(rootPg)
	return err
}

type vecProjectedColPlan struct {
	outIdx         int
	logicalIdx     int // -1 for explicit rowid/_rowid_/oid
	physSlot       int // -1 when rowid
	kind           VectorColumnKind
	hasDefault     bool
	defaultVal     Value
	requireExactTy bool
}

func appendValueIntoVectorCol(vc *VectorColumn, rowIdx int, v Value, strictLossless bool) bool {
	if v.IsNull() {
		vc.SetNull(rowIdx)
		return true
	}
	switch vc.Kind {
	case VectorColInt64:
		switch v.Kind() {
		case KindInt64:
			vc.Int64s[rowIdx] = v.Int64()
			vc.SetValid(rowIdx)
			return true
		case KindFloat64:
			f := v.Float64()
			i := int64(f)
			if float64(i) == f && !math.IsInf(f, 0) {
				vc.Int64s[rowIdx] = i
				vc.SetValid(rowIdx)
				return true
			}
			if strictLossless {
				return false
			}
			vc.Int64s[rowIdx] = i
			vc.SetValid(rowIdx)
			return true
		default:
			if strictLossless {
				return false
			}
			if i, err := strconv.ParseInt(strings.TrimSpace(v.AsString()), 10, 64); err == nil {
				vc.Int64s[rowIdx] = i
				vc.SetValid(rowIdx)
				return true
			}
			vc.SetNull(rowIdx)
			return true
		}

	case VectorColFloat64:
		switch v.Kind() {
		case KindFloat64:
			vc.Float64s[rowIdx] = v.Float64()
			vc.SetValid(rowIdx)
			return true
		case KindInt64:
			vc.Float64s[rowIdx] = float64(v.Int64())
			vc.SetValid(rowIdx)
			return true
		default:
			if strictLossless {
				return false
			}
			if f, err := strconv.ParseFloat(strings.TrimSpace(v.AsString()), 64); err == nil && !math.IsNaN(f) {
				vc.Float64s[rowIdx] = f
				vc.SetValid(rowIdx)
				return true
			}
			vc.SetNull(rowIdx)
			return true
		}

	case VectorColString:
		if strictLossless && v.Kind() != KindText {
			return false
		}
		vc.Strings[rowIdx] = v.AsString()
		vc.SetValid(rowIdx)
		return true
	}
	return false
}

// decodeRecordIntoVectorRow decodes selected physical slots of a SQLite v3 Serial Type Record
// directly into batch row `rowIdx` without allocating []Value or []uint64 on the heap.
func decodeRecordIntoVectorRow(
	batch *VectorizedBatch,
	rowIdx int,
	rowid int64,
	data []byte,
	plans []vecProjectedColPlan,
	physSlotToPlan []int, // indexed by pSlot -> index into plans (or -1)
	maxPhysSlot int,
	strictLossless bool,
) (losslessOK bool, err error) {
	if len(data) == 0 {
		return false, fmt.Errorf("%w: empty record", ErrCorruptRecord)
	}
	hdrLenU64, n := GetVarint(data)
	if n == 0 || hdrLenU64 > uint64(len(data)) || hdrLenU64 < uint64(n) {
		return false, fmt.Errorf("%w: invalid record header length", ErrCorruptRecord)
	}
	hdrLen := int(hdrLenU64)

	// Populate rowid-backed columns first.
	for i := range plans {
		if plans[i].physSlot < 0 {
			vc := &batch.Columns[plans[i].outIdx]
			switch vc.Kind {
			case VectorColInt64:
				vc.Int64s[rowIdx] = rowid
			case VectorColFloat64:
				vc.Float64s[rowIdx] = float64(rowid)
			case VectorColString:
				vc.Strings[rowIdx] = strconv.FormatInt(rowid, 10)
			}
			vc.SetValid(rowIdx)
		}
	}

	if maxPhysSlot < 0 {
		return true, nil
	}

	pos := n
	bodyPos := hdrLen
	pSlot := 0
	for pos < hdrLen && pSlot <= maxPhysSlot {
		st, m := GetVarint(data[pos:hdrLen])
		if m == 0 {
			return false, fmt.Errorf("%w: truncated serial type in record header", ErrCorruptRecord)
		}
		pos += m

		var cl int
		switch st {
		case 0, 8, 9:
			cl = 0
		case 1:
			cl = 1
		case 2:
			cl = 2
		case 3:
			cl = 3
		case 4:
			cl = 4
		case 5:
			cl = 6
		case 6, 7:
			cl = 8
		case 10, 11:
			return false, fmt.Errorf("%w: reserved serial type %d", ErrCorruptRecord, st)
		default:
			if st%2 == 0 {
				cl = int((st - 12) >> 1)
			} else {
				cl = int((st - 13) >> 1)
			}
		}
		if cl < 0 || bodyPos+cl > len(data) {
			return false, fmt.Errorf("%w: record body truncated for serial type %d", ErrCorruptRecord, st)
		}

		planIdx := -1
		if pSlot < len(physSlotToPlan) {
			planIdx = physSlotToPlan[pSlot]
		}
		if planIdx >= 0 {
			raw := data[bodyPos : bodyPos+cl]
			vc := &batch.Columns[plans[planIdx].outIdx]
			if st == 0 {
				vc.SetNull(rowIdx)
			} else {
				switch vc.Kind {
				case VectorColInt64:
					var iv int64
					okInt := true
					switch st {
					case 8:
						iv = 0
					case 9:
						iv = 1
					case 1:
						iv = int64(int8(raw[0]))
					case 2:
						iv = int64(int16(binary.BigEndian.Uint16(raw)))
					case 3:
						u := int32(raw[0])<<16 | int32(raw[1])<<8 | int32(raw[2])
						if u&0x800000 != 0 {
							u |= -0x1000000
						}
						iv = int64(u)
					case 4:
						iv = int64(int32(binary.BigEndian.Uint32(raw)))
					case 5:
						u := int64(raw[0])<<40 | int64(raw[1])<<32 | int64(raw[2])<<24 |
							int64(raw[3])<<16 | int64(raw[4])<<8 | int64(raw[5])
						if u&0x0000800000000000 != 0 {
							u |= ^int64(0x0000ffffffffffff)
						}
						iv = u
					case 6:
						iv = int64(binary.BigEndian.Uint64(raw))
					case 7:
						f := math.Float64frombits(binary.BigEndian.Uint64(raw))
						ii := int64(f)
						if strictLossless && (float64(ii) != f || math.IsInf(f, 0) || math.IsNaN(f)) {
							return false, nil
						}
						iv = ii
					default:
						if strictLossless {
							return false, nil
						}
						okInt = false
						if st%2 == 1 {
							if parsed, perr := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64); perr == nil {
								iv = parsed
								okInt = true
							}
						}
					}
					if okInt {
						vc.Int64s[rowIdx] = iv
						vc.SetValid(rowIdx)
					} else {
						vc.SetNull(rowIdx)
					}

				case VectorColFloat64:
					var fv float64
					okFlt := true
					switch st {
					case 8:
						fv = 0
					case 9:
						fv = 1
					case 1:
						fv = float64(int8(raw[0]))
					case 2:
						fv = float64(int16(binary.BigEndian.Uint16(raw)))
					case 3:
						u := int32(raw[0])<<16 | int32(raw[1])<<8 | int32(raw[2])
						if u&0x800000 != 0 {
							u |= -0x1000000
						}
						fv = float64(u)
					case 4:
						fv = float64(int32(binary.BigEndian.Uint32(raw)))
					case 5:
						u := int64(raw[0])<<40 | int64(raw[1])<<32 | int64(raw[2])<<24 |
							int64(raw[3])<<16 | int64(raw[4])<<8 | int64(raw[5])
						if u&0x0000800000000000 != 0 {
							u |= ^int64(0x0000ffffffffffff)
						}
						if strictLossless && (u > (1<<53) || u < -(1<<53)) {
							return false, nil
						}
						fv = float64(u)
					case 6:
						u := int64(binary.BigEndian.Uint64(raw))
						if strictLossless && (u > (1<<53) || u < -(1<<53)) {
							return false, nil
						}
						fv = float64(u)
					case 7:
						fv = math.Float64frombits(binary.BigEndian.Uint64(raw))
					default:
						if strictLossless {
							return false, nil
						}
						okFlt = false
						if st%2 == 1 {
							if parsed, perr := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64); perr == nil && !math.IsNaN(parsed) {
								fv = parsed
								okFlt = true
							}
						}
					}
					if okFlt {
						vc.Float64s[rowIdx] = fv
						vc.SetValid(rowIdx)
					} else {
						vc.SetNull(rowIdx)
					}

				case VectorColString:
					if st >= 13 && st%2 == 1 {
						vc.Strings[rowIdx] = string(raw)
						vc.SetValid(rowIdx)
					} else if strictLossless {
						return false, nil
					} else {
						switch st {
						case 8:
							vc.Strings[rowIdx] = "0"
						case 9:
							vc.Strings[rowIdx] = "1"
						case 1:
							vc.Strings[rowIdx] = strconv.FormatInt(int64(int8(raw[0])), 10)
						case 2:
							vc.Strings[rowIdx] = strconv.FormatInt(int64(int16(binary.BigEndian.Uint16(raw))), 10)
						case 3:
							u := int32(raw[0])<<16 | int32(raw[1])<<8 | int32(raw[2])
							if u&0x800000 != 0 {
								u |= -0x1000000
							}
							vc.Strings[rowIdx] = strconv.FormatInt(int64(u), 10)
						case 4:
							vc.Strings[rowIdx] = strconv.FormatInt(int64(int32(binary.BigEndian.Uint32(raw))), 10)
						case 5:
							u := int64(raw[0])<<40 | int64(raw[1])<<32 | int64(raw[2])<<24 |
								int64(raw[3])<<16 | int64(raw[4])<<8 | int64(raw[5])
							if u&0x0000800000000000 != 0 {
								u |= ^int64(0x0000ffffffffffff)
							}
							vc.Strings[rowIdx] = strconv.FormatInt(u, 10)
						case 6:
							vc.Strings[rowIdx] = strconv.FormatInt(int64(binary.BigEndian.Uint64(raw)), 10)
						case 7:
							vc.Strings[rowIdx] = FloatValue(math.Float64frombits(binary.BigEndian.Uint64(raw))).AsString()
						default:
							vc.Strings[rowIdx] = string(raw)
						}
						vc.SetValid(rowIdx)
					}
				}
			}
		}

		bodyPos += cl
		pSlot++
	}

	// Fill any trailing added columns (from ALTER TABLE ADD COLUMN ... DEFAULT ...) omitted in older records.
	if pSlot <= maxPhysSlot {
		for ps := pSlot; ps <= maxPhysSlot && ps < len(physSlotToPlan); ps++ {
			planIdx := physSlotToPlan[ps]
			if planIdx < 0 {
				continue
			}
			pl := &plans[planIdx]
			vc := &batch.Columns[pl.outIdx]
			if pl.hasDefault {
				if !appendValueIntoVectorCol(vc, rowIdx, pl.defaultVal, strictLossless) {
					return false, nil
				}
			} else {
				vc.SetNull(rowIdx)
			}
		}
	}

	return true, nil
}

func buildTableVectorProjectionPlan(ts *tableSchema, columns []string, overrideKinds []VectorColumnKind, strictLossless bool) (
	colNames []string,
	colKinds []VectorColumnKind,
	plans []vecProjectedColPlan,
	physSlotToPlan []int,
	maxPhysSlot int,
	err error,
) {
	if len(columns) == 0 {
		columns = make([]string, len(ts.Columns))
		for i, c := range ts.Columns {
			columns[i] = c.Name
		}
	}
	physCols := ts.physicalCols()
	logicalToPhys := make([]int, len(ts.Columns))
	for i := range logicalToPhys {
		logicalToPhys[i] = -1
	}
	for pSlot, lIdx := range physCols {
		if lIdx >= 0 && lIdx < len(logicalToPhys) {
			logicalToPhys[lIdx] = pSlot
		}
	}

	colNames = make([]string, len(columns))
	colKinds = make([]VectorColumnKind, len(columns))
	plans = make([]vecProjectedColPlan, len(columns))
	physSlotToPlan = make([]int, len(physCols))
	for i := range physSlotToPlan {
		physSlotToPlan[i] = -1
	}
	maxPhysSlot = -1

	for outIdx, rawName := range columns {
		low := strings.ToLower(strings.TrimSpace(rawName))
		if ci, exists := ts.ColIndex[low]; exists {
			col := ts.Columns[ci]
			k := inferVectorColumnKind(col.Affinity)
			if outIdx < len(overrideKinds) && overrideKinds[outIdx] != 0 {
				k = overrideKinds[outIdx]
			}
			colNames[outIdx] = col.Name
			colKinds[outIdx] = k
			pSlot := logicalToPhys[ci]
			if ci == ts.RowIDColIdx && !ts.WithoutRowID {
				pSlot = -1
			}
			plans[outIdx] = vecProjectedColPlan{
				outIdx:         outIdx,
				logicalIdx:     ci,
				physSlot:       pSlot,
				kind:           k,
				hasDefault:     col.HasLiteralDefault,
				defaultVal:     col.DefaultVal,
				requireExactTy: strictLossless,
			}
		} else if isRowIDPseudoCol(low) && !ts.WithoutRowID {
			k := VectorColInt64
			if outIdx < len(overrideKinds) && overrideKinds[outIdx] != 0 {
				k = overrideKinds[outIdx]
			}
			colNames[outIdx] = rawName
			colKinds[outIdx] = k
			plans[outIdx] = vecProjectedColPlan{
				outIdx:         outIdx,
				logicalIdx:     -1,
				physSlot:       -1,
				kind:           k,
				requireExactTy: strictLossless,
			}
		} else {
			return nil, nil, nil, nil, -1, fmt.Errorf("%w: %s.%s", ErrNoSuchColumn, ts.Name, rawName)
		}
	}

	// Note: multiple output slots might reference the same physical column (e.g., SUM(x), MIN(x)).
	// Map primary plan in physSlotToPlan; duplicate projections copy from primary slot after decode.
	for i := range plans {
		ps := plans[i].physSlot
		if ps >= 0 && ps < len(physSlotToPlan) {
			if physSlotToPlan[ps] < 0 {
				physSlotToPlan[ps] = i
			}
			if ps > maxPhysSlot {
				maxPhysSlot = ps
			}
		}
	}
	return colNames, colKinds, plans, physSlotToPlan, maxPhysSlot, nil
}

func copyDuplicateProjectedVectorSlots(batch *VectorizedBatch, rowIdx int, plans []vecProjectedColPlan, physSlotToPlan []int) {
	for i := range plans {
		ps := plans[i].physSlot
		if ps >= 0 && ps < len(physSlotToPlan) {
			primaryPlan := physSlotToPlan[ps]
			if primaryPlan >= 0 && primaryPlan != i {
				src := &batch.Columns[plans[primaryPlan].outIdx]
				dst := &batch.Columns[plans[i].outIdx]
				if !src.IsValid(rowIdx) {
					dst.SetNull(rowIdx)
					continue
				}
				dst.SetValid(rowIdx)
				switch dst.Kind {
				case VectorColInt64:
					if src.Kind == VectorColInt64 {
						dst.Int64s[rowIdx] = src.Int64s[rowIdx]
					} else if src.Kind == VectorColFloat64 {
						dst.Int64s[rowIdx] = int64(src.Float64s[rowIdx])
					}
				case VectorColFloat64:
					if src.Kind == VectorColFloat64 {
						dst.Float64s[rowIdx] = src.Float64s[rowIdx]
					} else if src.Kind == VectorColInt64 {
						dst.Float64s[rowIdx] = float64(src.Int64s[rowIdx])
					}
				case VectorColString:
					dst.Strings[rowIdx] = src.Strings[rowIdx]
				}
			}
		}
	}
}

// ScanTableVectorizedStream streams reusable columnar batches from `table` without per-row Value allocations.
// The callback `fn` may inspect `batch` during the call; `batch` buffers are reused across chunks.
func (e *Engine) ScanTableVectorizedStream(
	ctx context.Context,
	table string,
	columns []string,
	batchSize int,
	fn func(batch *VectorizedBatch) (bool, error),
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if batchSize <= 0 {
		batchSize = DefaultVectorBatchSize
	}

	runOn := func(target *Engine) error {
		beforeVec := target.sumManagedVectorizedBatches()
		err := target.scanTableVectorizedInternal(ctx, table, columns, nil, batchSize, true, false, fn)
		delta := target.sumManagedVectorizedBatches() - beforeVec
		if delta < 0 {
			delta = 0
		}
		e.rootCoordinator().shared.lastQueryVectorizedBatches.Store(delta)
		if e.shared != nil {
			e.shared.lastQueryVectorizedBatches.Store(delta)
		}
		return err
	}

	if e.pager != nil && e.pager.isSnapshot {
		return runOn(e)
	}
	if !e.hasAttachedOrTemp() && !e.explicitTx && len(e.savepoints) == 0 {
		if readEng, release, ok, err := e.tryAcquireWALReadSnapshot(); err == nil && ok {
			defer release()
			return runOn(readEng)
		}
	}
	alreadyOwned, err := e.acquireForCaller(ctx, directCallerID)
	if err != nil {
		return err
	}
	if !alreadyOwned {
		defer e.finishForCaller(directCallerID)
	}
	return runOn(e)
}

// ScanTableVectorized scans `table` into materialized columnar VectorizedBatches of up to `batchSize` rows each.
func (e *Engine) ScanTableVectorized(ctx context.Context, table string, columns []string, batchSize int) ([]*VectorizedBatch, error) {
	if batchSize <= 0 {
		batchSize = DefaultVectorBatchSize
	}
	var out []*VectorizedBatch
	err := e.ScanTableVectorizedStream(ctx, table, columns, batchSize, func(b *VectorizedBatch) (bool, error) {
		cloned := cloneVectorizedBatch(b)
		out = append(out, cloned)
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func cloneVectorizedBatch(src *VectorizedBatch) *VectorizedBatch {
	n := src.RowCount
	words := (n + 63) >> 6
	cols := make([]VectorColumn, len(src.Columns))
	for i := range src.Columns {
		sc := &src.Columns[i]
		dc := VectorColumn{
			Name:        sc.Name,
			Kind:        sc.Kind,
			ValidBitmap: make([]uint64, words),
		}
		copy(dc.ValidBitmap, sc.ValidBitmap[:words])
		switch sc.Kind {
		case VectorColInt64:
			dc.Int64s = make([]int64, n)
			copy(dc.Int64s, sc.Int64s[:n])
		case VectorColFloat64:
			dc.Float64s = make([]float64, n)
			copy(dc.Float64s, sc.Float64s[:n])
		case VectorColString:
			dc.Strings = make([]string, n)
			copy(dc.Strings, sc.Strings[:n])
		}
		cols[i] = dc
	}
	return &VectorizedBatch{
		RowCount: n,
		Capacity: n,
		Columns:  cols,
	}
}

func (e *Engine) scanTableVectorizedInternal(
	ctx context.Context,
	table string,
	columns []string,
	overrideKinds []VectorColumnKind,
	batchSize int,
	reuseBatch bool,
	strictLossless bool,
	fn func(batch *VectorizedBatch) (bool, error),
) error {
	ts := e.catalog.tables[strings.ToLower(strings.TrimSpace(table))]
	if ts == nil {
		return fmt.Errorf("%w: %s", ErrNoSuchTable, table)
	}
	colNames, colKinds, plans, physSlotToPlan, maxPhysSlot, err := buildTableVectorProjectionPlan(ts, columns, overrideKinds, strictLossless)
	if err != nil {
		return err
	}
	hasDupSlots := false
	for i := range plans {
		ps := plans[i].physSlot
		if ps >= 0 && ps < len(physSlotToPlan) && physSlotToPlan[ps] != i {
			hasDupSlots = true
			break
		}
	}

	batch := NewVectorizedBatch(batchSize, colNames, colKinds)
	flush := func() (bool, error) {
		if batch.RowCount == 0 {
			return true, nil
		}
		e.addVectorizedBatchCount(1)
		emit := batch
		if !reuseBatch {
			emit = cloneVectorizedBatch(batch)
		}
		cont, err := fn(emit)
		if err != nil || !cont {
			return false, err
		}
		batch.Reset()
		return true, nil
	}

	if ts.WithoutRowID || ts.HasVirtualGenerated {
		var scanErr error
		if ts.WithoutRowID {
			scanErr = e.pager.clusteredScan(ts.RootPage, ts, func(_ []Value, vals []Value) (bool, error) {
				if err := ctx.Err(); err != nil {
					return false, err
				}
				r := batch.RowCount
				for i := range plans {
					ci := plans[i].logicalIdx
					var v Value
					if ci >= 0 && ci < len(vals) {
						v = vals[ci]
					} else {
						v = NullValue()
					}
					if !appendValueIntoVectorCol(&batch.Columns[plans[i].outIdx], r, v, strictLossless) {
						return false, errVecNonLosslessFallback
					}
				}
				batch.RowCount++
				if batch.RowCount >= batchSize {
					return flush()
				}
				return true, nil
			})
		} else {
			scanErr = e.pager.tableScanZeroCopy(ts.RootPage, func(rowid int64, payload []byte) (bool, error) {
				if err := ctx.Err(); err != nil {
					return false, err
				}
				vals, derr := decodeTableRow(ts, rowid, payload)
				if derr != nil {
					return false, derr
				}
				r := batch.RowCount
				for i := range plans {
					ci := plans[i].logicalIdx
					var v Value
					if ci < 0 {
						v = IntValue(rowid)
					} else if ci < len(vals) {
						v = vals[ci]
					} else {
						v = NullValue()
					}
					if !appendValueIntoVectorCol(&batch.Columns[plans[i].outIdx], r, v, strictLossless) {
						return false, errVecNonLosslessFallback
					}
				}
				batch.RowCount++
				if batch.RowCount >= batchSize {
					return flush()
				}
				return true, nil
			})
		}
		if scanErr != nil {
			return scanErr
		}
		_, err = flush()
		return err
	}

	err = e.pager.tableScanZeroCopy(ts.RootPage, func(rowid int64, payload []byte) (bool, error) {
		if batch.RowCount&255 == 0 {
			if cerr := ctx.Err(); cerr != nil {
				return false, cerr
			}
		}
		r := batch.RowCount
		okLossless, derr := decodeRecordIntoVectorRow(batch, r, rowid, payload, plans, physSlotToPlan, maxPhysSlot, strictLossless)
		if derr != nil {
			return false, derr
		}
		if !okLossless {
			return false, errVecNonLosslessFallback
		}
		if hasDupSlots {
			copyDuplicateProjectedVectorSlots(batch, r, plans, physSlotToPlan)
		}
		batch.RowCount++
		if batch.RowCount >= batchSize {
			return flush()
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	_, err = flush()
	return err
}

var errVecNonLosslessFallback = fmt.Errorf("sqlite: internal non-lossless dynamic type fallback")

// VectorAggOp specifies a vectorized aggregate operation.
type VectorAggOp uint8

const (
	VectorAggCountStar VectorAggOp = iota + 1
	VectorAggCount
	VectorAggSum
	VectorAggMin
	VectorAggMax
	VectorAggAvg
	VectorAggTotal
)

// VectorAggSpec configures one aggregate expression over a VectorizedBatch column.
type VectorAggSpec struct {
	Op     VectorAggOp
	ColIdx int
	Alias  string
}

// ExecuteVectorizedAggregate evaluates ungrouped aggregates across columnar batches with zero per-row boxing.
func ExecuteVectorizedAggregate(batches []*VectorizedBatch, aggs []VectorAggSpec) ([]Value, error) {
	nAggs := len(aggs)
	counts := make([]int64, nAggs)
	intSums := make([]int64, nAggs)
	fltSums := make([]float64, nAggs)
	allInts := make([]bool, nAggs)
	intMin := make([]int64, nAggs)
	intMax := make([]int64, nAggs)
	fltMin := make([]float64, nAggs)
	fltMax := make([]float64, nAggs)
	strMin := make([]string, nAggs)
	strMax := make([]string, nAggs)
	colKinds := make([]VectorColumnKind, nAggs)

	for a := range aggs {
		allInts[a] = true
	}

	var totalRows int64
	for _, b := range batches {
		if b == nil || b.RowCount == 0 {
			continue
		}
		n := b.RowCount
		totalRows += int64(n)
		for a, spec := range aggs {
			if spec.Op == VectorAggCountStar {
				counts[a] += int64(n)
				continue
			}
			if spec.ColIdx < 0 || spec.ColIdx >= len(b.Columns) {
				return nil, fmt.Errorf("sqlite: invalid vectorized aggregate column index %d", spec.ColIdx)
			}
			col := &b.Columns[spec.ColIdx]
			colKinds[a] = col.Kind

			switch spec.Op {
			case VectorAggCount:
				counts[a] += int64(col.ValidCount(n))

			case VectorAggSum, VectorAggTotal, VectorAggAvg:
				switch col.Kind {
				case VectorColInt64:
					vals := col.Int64s[:n]
					bm := col.ValidBitmap
					var localSum int64
					var localCnt int64
					for r := 0; r < n; r++ {
						if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
							localSum += vals[r]
							localCnt++
						}
					}
					intSums[a] += localSum
					fltSums[a] += float64(localSum)
					counts[a] += localCnt
				case VectorColFloat64:
					allInts[a] = false
					vals := col.Float64s[:n]
					bm := col.ValidBitmap
					var localSum float64
					var localCnt int64
					for r := 0; r < n; r++ {
						if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
							localSum += vals[r]
							localCnt++
						}
					}
					fltSums[a] += localSum
					counts[a] += localCnt
				case VectorColString:
					allInts[a] = false
					vals := col.Strings[:n]
					bm := col.ValidBitmap
					for r := 0; r < n; r++ {
						if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
							nv := toNumericValue(TextValue(vals[r]))
							fltSums[a] += nv.Float64()
							counts[a]++
						}
					}
				}

			case VectorAggMin:
				bm := col.ValidBitmap
				switch col.Kind {
				case VectorColInt64:
					vals := col.Int64s[:n]
					for r := 0; r < n; r++ {
						if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
							if counts[a] == 0 || vals[r] < intMin[a] {
								intMin[a] = vals[r]
							}
							counts[a]++
						}
					}
				case VectorColFloat64:
					vals := col.Float64s[:n]
					for r := 0; r < n; r++ {
						if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
							if counts[a] == 0 || vals[r] < fltMin[a] {
								fltMin[a] = vals[r]
							}
							counts[a]++
						}
					}
				case VectorColString:
					vals := col.Strings[:n]
					for r := 0; r < n; r++ {
						if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
							if counts[a] == 0 || vals[r] < strMin[a] {
								strMin[a] = vals[r]
							}
							counts[a]++
						}
					}
				}

			case VectorAggMax:
				bm := col.ValidBitmap
				switch col.Kind {
				case VectorColInt64:
					vals := col.Int64s[:n]
					for r := 0; r < n; r++ {
						if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
							if counts[a] == 0 || vals[r] > intMax[a] {
								intMax[a] = vals[r]
							}
							counts[a]++
						}
					}
				case VectorColFloat64:
					vals := col.Float64s[:n]
					for r := 0; r < n; r++ {
						if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
							if counts[a] == 0 || vals[r] > fltMax[a] {
								fltMax[a] = vals[r]
							}
							counts[a]++
						}
					}
				case VectorColString:
					vals := col.Strings[:n]
					for r := 0; r < n; r++ {
						if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
							if counts[a] == 0 || vals[r] > strMax[a] {
								strMax[a] = vals[r]
							}
							counts[a]++
						}
					}
				}
			}
		}
	}

	out := make([]Value, nAggs)
	for a, spec := range aggs {
		switch spec.Op {
		case VectorAggCountStar:
			out[a] = IntValue(totalRows)
		case VectorAggCount:
			out[a] = IntValue(counts[a])
		case VectorAggSum:
			if counts[a] == 0 {
				out[a] = NullValue()
			} else if allInts[a] && colKinds[a] == VectorColInt64 {
				out[a] = IntValue(intSums[a])
			} else {
				out[a] = FloatValue(fltSums[a])
			}
		case VectorAggTotal:
			out[a] = FloatValue(fltSums[a])
		case VectorAggAvg:
			if counts[a] == 0 {
				out[a] = NullValue()
			} else {
				out[a] = FloatValue(fltSums[a] / float64(counts[a]))
			}
		case VectorAggMin:
			if counts[a] == 0 {
				out[a] = NullValue()
			} else {
				switch colKinds[a] {
				case VectorColInt64:
					out[a] = IntValue(intMin[a])
				case VectorColFloat64:
					out[a] = FloatValue(fltMin[a])
				case VectorColString:
					out[a] = TextValue(strMin[a])
				}
			}
		case VectorAggMax:
			if counts[a] == 0 {
				out[a] = NullValue()
			} else {
				switch colKinds[a] {
				case VectorColInt64:
					out[a] = IntValue(intMax[a])
				case VectorColFloat64:
					out[a] = FloatValue(fltMax[a])
				case VectorColString:
					out[a] = TextValue(strMax[a])
				}
			}
		}
	}
	return out, nil
}

// mixHashU64 applies SplitMix64 avalanche mixing to x, returning a non-zero 64-bit hash.
func mixHashU64(x uint64) uint64 {
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	x ^= x >> 31
	if x == 0 {
		return 1
	}
	return x
}

func hashStringFNV64(h uint64, s string) uint64 {
	h ^= 0xcbf29ce484222325
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 0x100000001b3
	}
	return mixHashU64(h)
}

func canonicalFloatBits(f float64) uint64 {
	if f == 0 {
		return 0 // +0.0 and -0.0 compare equal in SQL
	}
	return math.Float64bits(f)
}

type vecGroupHashSlot struct {
	hash    uint64 // 0 == empty slot
	groupID int32
}

type vecGroupAggBuffers struct {
	op       VectorAggOp
	colIdx   int
	valKind  VectorColumnKind
	counts   []int64
	intAcc   []int64
	fltAcc   []float64
	strAcc   []string
}

// VectorGroupByAggregator is a streaming columnar hash-table aggregator using open-addressing
// linear probing over uint64 hashes with zero per-row interface{} boxing in the inner loop.
type VectorGroupByAggregator struct {
	keyIndices []int
	keyNames   []string
	keyKinds   []VectorColumnKind

	keyNulls [][]bool  // [keyPos][groupID]
	keyI64   [][]int64 // [keyPos][groupID]
	keyF64   [][]float64
	keyStr   [][]string

	slots      []vecGroupHashSlot
	mask       uint64
	groupCount int

	aggSpecs []VectorAggSpec
	aggBufs  []vecGroupAggBuffers
	rowIDBuf []int32
	hashBuf  []uint64
}

func newVectorGroupByAggregator(sample *VectorizedBatch, keyColIndices []int, aggs []VectorAggSpec, initGroups int) (*VectorGroupByAggregator, error) {
	if len(keyColIndices) == 0 {
		return nil, fmt.Errorf("sqlite: ExecuteVectorizedGroupBy requires at least 1 key column")
	}
	if initGroups < 64 {
		initGroups = 64
	}
	tableCap := 128
	for tableCap < initGroups*2 {
		tableCap <<= 1
	}

	kLen := len(keyColIndices)
	keyNames := make([]string, kLen)
	keyKinds := make([]VectorColumnKind, kLen)
	keyNulls := make([][]bool, kLen)
	keyI64 := make([][]int64, kLen)
	keyF64 := make([][]float64, kLen)
	keyStr := make([][]string, kLen)

	for kPos, ci := range keyColIndices {
		if sample != nil {
			if ci < 0 || ci >= len(sample.Columns) {
				return nil, fmt.Errorf("sqlite: invalid group key column index %d", ci)
			}
			keyNames[kPos] = sample.Columns[ci].Name
			keyKinds[kPos] = sample.Columns[ci].Kind
		}
		keyNulls[kPos] = make([]bool, 0, initGroups)
		switch keyKinds[kPos] {
		case VectorColInt64:
			keyI64[kPos] = make([]int64, 0, initGroups)
		case VectorColFloat64:
			keyF64[kPos] = make([]float64, 0, initGroups)
		case VectorColString:
			keyStr[kPos] = make([]string, 0, initGroups)
		}
	}

	aggBufs := make([]vecGroupAggBuffers, len(aggs))
	for a, spec := range aggs {
		var vk VectorColumnKind
		if spec.Op != VectorAggCountStar && sample != nil {
			if spec.ColIdx < 0 || spec.ColIdx >= len(sample.Columns) {
				return nil, fmt.Errorf("sqlite: invalid aggregate column index %d", spec.ColIdx)
			}
			vk = sample.Columns[spec.ColIdx].Kind
		}
		ab := vecGroupAggBuffers{
			op:      spec.Op,
			colIdx:  spec.ColIdx,
			valKind: vk,
			counts:  make([]int64, 0, initGroups),
		}
		switch spec.Op {
		case VectorAggSum:
			if vk == VectorColInt64 {
				ab.intAcc = make([]int64, 0, initGroups)
			} else {
				ab.fltAcc = make([]float64, 0, initGroups)
			}
		case VectorAggTotal, VectorAggAvg:
			ab.fltAcc = make([]float64, 0, initGroups)
		case VectorAggMin, VectorAggMax:
			switch vk {
			case VectorColInt64:
				ab.intAcc = make([]int64, 0, initGroups)
			case VectorColFloat64:
				ab.fltAcc = make([]float64, 0, initGroups)
			case VectorColString:
				ab.strAcc = make([]string, 0, initGroups)
			}
		}
		aggBufs[a] = ab
	}

	return &VectorGroupByAggregator{
		keyIndices: keyColIndices,
		keyNames:   keyNames,
		keyKinds:   keyKinds,
		keyNulls:   keyNulls,
		keyI64:     keyI64,
		keyF64:     keyF64,
		keyStr:     keyStr,
		slots:      make([]vecGroupHashSlot, tableCap),
		mask:       uint64(tableCap - 1),
		aggSpecs:   aggs,
		aggBufs:    aggBufs,
		rowIDBuf:   make([]int32, DefaultVectorBatchSize),
		hashBuf:    make([]uint64, DefaultVectorBatchSize),
	}, nil
}

func (g *VectorGroupByAggregator) growHashTable() {
	newCap := len(g.slots) << 1
	newSlots := make([]vecGroupHashSlot, newCap)
	newMask := uint64(newCap - 1)
	for _, sl := range g.slots {
		if sl.hash == 0 {
			continue
		}
		idx := sl.hash & newMask
		for newSlots[idx].hash != 0 {
			idx = (idx + 1) & newMask
		}
		newSlots[idx] = sl
	}
	g.slots = newSlots
	g.mask = newMask
}

func (g *VectorGroupByAggregator) allocGroupSlotFromRow(b *VectorizedBatch, r int) int32 {
	gid := int32(g.groupCount)
	g.groupCount++
	for kPos, ci := range g.keyIndices {
		col := &b.Columns[ci]
		isNull := !col.IsValid(r)
		g.keyNulls[kPos] = append(g.keyNulls[kPos], isNull)
		switch g.keyKinds[kPos] {
		case VectorColInt64:
			v := int64(0)
			if !isNull {
				v = col.Int64s[r]
			}
			g.keyI64[kPos] = append(g.keyI64[kPos], v)
		case VectorColFloat64:
			v := float64(0)
			if !isNull {
				v = col.Float64s[r]
			}
			g.keyF64[kPos] = append(g.keyF64[kPos], v)
		case VectorColString:
			v := ""
			if !isNull {
				v = col.Strings[r]
			}
			g.keyStr[kPos] = append(g.keyStr[kPos], v)
		}
	}
	for a := range g.aggBufs {
		ab := &g.aggBufs[a]
		ab.counts = append(ab.counts, 0)
		if ab.intAcc != nil {
			ab.intAcc = append(ab.intAcc, 0)
		}
		if ab.fltAcc != nil {
			ab.fltAcc = append(ab.fltAcc, 0)
		}
		if ab.strAcc != nil {
			ab.strAcc = append(ab.strAcc, "")
		}
	}
	return gid
}

func (g *VectorGroupByAggregator) rowMatchesGroupMulti(b *VectorizedBatch, r int, gid int32) bool {
	for kPos, ci := range g.keyIndices {
		col := &b.Columns[ci]
		rNull := !col.IsValid(r)
		if rNull != g.keyNulls[kPos][gid] {
			return false
		}
		if rNull {
			continue
		}
		switch g.keyKinds[kPos] {
		case VectorColInt64:
			if col.Int64s[r] != g.keyI64[kPos][gid] {
				return false
			}
		case VectorColFloat64:
			if canonicalFloatBits(col.Float64s[r]) != canonicalFloatBits(g.keyF64[kPos][gid]) {
				return false
			}
		case VectorColString:
			if col.Strings[r] != g.keyStr[kPos][gid] {
				return false
			}
		}
	}
	return true
}

func (g *VectorGroupByAggregator) AddBatch(b *VectorizedBatch) error {
	if b == nil || b.RowCount == 0 {
		return nil
	}
	n := b.RowCount
	if cap(g.rowIDBuf) < n {
		g.rowIDBuf = make([]int32, n)
		g.hashBuf = make([]uint64, n)
	}
	gids := g.rowIDBuf[:n]
	hashes := g.hashBuf[:n]

	// Fast specialized single-column group key path (no slice indirection per row).
	if len(g.keyIndices) == 1 {
		keyCol := &b.Columns[g.keyIndices[0]]
		bm := keyCol.ValidBitmap
		switch g.keyKinds[0] {
		case VectorColInt64:
			vals := keyCol.Int64s[:n]
			for r := 0; r < n; r++ {
				if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) == 0 {
					hashes[r] = 0x9e3779b97f4a7c15
				} else {
					hashes[r] = mixHashU64(uint64(vals[r]) ^ 0x517cc1b727220a95)
				}
			}
			for r := 0; r < n; r++ {
				if (g.groupCount+1)*10 >= len(g.slots)*7 {
					g.growHashTable()
				}
				h := hashes[r]
				isNull := (bm[r>>6] & (uint64(1) << (uint(r) & 63))) == 0
				rv := vals[r]
				idx := h & g.mask
				for {
					sl := g.slots[idx]
					if sl.hash == 0 {
						gid := g.allocGroupSlotFromRow(b, r)
						g.slots[idx] = vecGroupHashSlot{hash: h, groupID: gid}
						gids[r] = gid
						break
					}
					if sl.hash == h {
						gid := sl.groupID
						if g.keyNulls[0][gid] == isNull && (isNull || g.keyI64[0][gid] == rv) {
							gids[r] = gid
							break
						}
					}
					idx = (idx + 1) & g.mask
				}
			}

		case VectorColString:
			vals := keyCol.Strings[:n]
			for r := 0; r < n; r++ {
				if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) == 0 {
					hashes[r] = 0x9e3779b97f4a7c15
				} else {
					hashes[r] = hashStringFNV64(0x517cc1b727220a95, vals[r])
				}
			}
			for r := 0; r < n; r++ {
				if (g.groupCount+1)*10 >= len(g.slots)*7 {
					g.growHashTable()
				}
				h := hashes[r]
				isNull := (bm[r>>6] & (uint64(1) << (uint(r) & 63))) == 0
				rv := vals[r]
				idx := h & g.mask
				for {
					sl := g.slots[idx]
					if sl.hash == 0 {
						gid := g.allocGroupSlotFromRow(b, r)
						g.slots[idx] = vecGroupHashSlot{hash: h, groupID: gid}
						gids[r] = gid
						break
					}
					if sl.hash == h {
						gid := sl.groupID
						if g.keyNulls[0][gid] == isNull && (isNull || g.keyStr[0][gid] == rv) {
							gids[r] = gid
							break
						}
					}
					idx = (idx + 1) & g.mask
				}
			}

		case VectorColFloat64:
			vals := keyCol.Float64s[:n]
			for r := 0; r < n; r++ {
				if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) == 0 {
					hashes[r] = 0x9e3779b97f4a7c15
				} else {
					hashes[r] = mixHashU64(canonicalFloatBits(vals[r]) ^ 0x517cc1b727220a95)
				}
			}
			for r := 0; r < n; r++ {
				if (g.groupCount+1)*10 >= len(g.slots)*7 {
					g.growHashTable()
				}
				h := hashes[r]
				isNull := (bm[r>>6] & (uint64(1) << (uint(r) & 63))) == 0
				rbits := canonicalFloatBits(vals[r])
				idx := h & g.mask
				for {
					sl := g.slots[idx]
					if sl.hash == 0 {
						gid := g.allocGroupSlotFromRow(b, r)
						g.slots[idx] = vecGroupHashSlot{hash: h, groupID: gid}
						gids[r] = gid
						break
					}
					if sl.hash == h {
						gid := sl.groupID
						if g.keyNulls[0][gid] == isNull && (isNull || canonicalFloatBits(g.keyF64[0][gid]) == rbits) {
							gids[r] = gid
							break
						}
					}
					idx = (idx + 1) & g.mask
				}
			}
		}
	} else {
		// Multi-column vectorized hash computation + linear probing.
		for r := 0; r < n; r++ {
			hashes[r] = 0x517cc1b727220a95
		}
		for kPos, ci := range g.keyIndices {
			col := &b.Columns[ci]
			bm := col.ValidBitmap
			salt := uint64(kPos+1) * 0x9e3779b97f4a7c15
			switch g.keyKinds[kPos] {
			case VectorColInt64:
				vals := col.Int64s[:n]
				for r := 0; r < n; r++ {
					if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) == 0 {
						hashes[r] = mixHashU64(hashes[r] ^ salt)
					} else {
						hashes[r] = mixHashU64(hashes[r] ^ uint64(vals[r]))
					}
				}
			case VectorColFloat64:
				vals := col.Float64s[:n]
				for r := 0; r < n; r++ {
					if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) == 0 {
						hashes[r] = mixHashU64(hashes[r] ^ salt)
					} else {
						hashes[r] = mixHashU64(hashes[r] ^ canonicalFloatBits(vals[r]))
					}
				}
			case VectorColString:
				vals := col.Strings[:n]
				for r := 0; r < n; r++ {
					if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) == 0 {
						hashes[r] = mixHashU64(hashes[r] ^ salt)
					} else {
						hashes[r] = hashStringFNV64(hashes[r], vals[r])
					}
				}
			}
		}
		for r := 0; r < n; r++ {
			if (g.groupCount+1)*10 >= len(g.slots)*7 {
				g.growHashTable()
			}
			h := hashes[r]
			idx := h & g.mask
			for {
				sl := g.slots[idx]
				if sl.hash == 0 {
					gid := g.allocGroupSlotFromRow(b, r)
					g.slots[idx] = vecGroupHashSlot{hash: h, groupID: gid}
					gids[r] = gid
					break
				}
				if sl.hash == h && g.rowMatchesGroupMulti(b, r, sl.groupID) {
					gids[r] = sl.groupID
					break
				}
				idx = (idx + 1) & g.mask
			}
		}
	}

	// Tight column-wise vectorized accumulator updates indexed by gids[r] — zero boxing!
	for a := range g.aggBufs {
		ab := &g.aggBufs[a]
		counts := ab.counts
		switch ab.op {
		case VectorAggCountStar:
			for r := 0; r < n; r++ {
				counts[gids[r]]++
			}

		case VectorAggCount:
			col := &b.Columns[ab.colIdx]
			bm := col.ValidBitmap
			for r := 0; r < n; r++ {
				if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
					counts[gids[r]]++
				}
			}

		case VectorAggSum:
			col := &b.Columns[ab.colIdx]
			bm := col.ValidBitmap
			switch ab.valKind {
			case VectorColInt64:
				vals := col.Int64s[:n]
				acc := ab.intAcc
				for r := 0; r < n; r++ {
					if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
						gid := gids[r]
						acc[gid] += vals[r]
						counts[gid]++
					}
				}
			case VectorColFloat64:
				vals := col.Float64s[:n]
				acc := ab.fltAcc
				for r := 0; r < n; r++ {
					if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
						gid := gids[r]
						acc[gid] += vals[r]
						counts[gid]++
					}
				}
			case VectorColString:
				vals := col.Strings[:n]
				acc := ab.fltAcc
				for r := 0; r < n; r++ {
					if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
						gid := gids[r]
						acc[gid] += toNumericValue(TextValue(vals[r])).Float64()
						counts[gid]++
					}
				}
			}

		case VectorAggTotal, VectorAggAvg:
			col := &b.Columns[ab.colIdx]
			bm := col.ValidBitmap
			acc := ab.fltAcc
			switch ab.valKind {
			case VectorColInt64:
				vals := col.Int64s[:n]
				for r := 0; r < n; r++ {
					if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
						gid := gids[r]
						acc[gid] += float64(vals[r])
						counts[gid]++
					}
				}
			case VectorColFloat64:
				vals := col.Float64s[:n]
				for r := 0; r < n; r++ {
					if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
						gid := gids[r]
						acc[gid] += vals[r]
						counts[gid]++
					}
				}
			case VectorColString:
				vals := col.Strings[:n]
				for r := 0; r < n; r++ {
					if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
						gid := gids[r]
						acc[gid] += toNumericValue(TextValue(vals[r])).Float64()
						counts[gid]++
					}
				}
			}

		case VectorAggMin:
			col := &b.Columns[ab.colIdx]
			bm := col.ValidBitmap
			switch ab.valKind {
			case VectorColInt64:
				vals := col.Int64s[:n]
				acc := ab.intAcc
				for r := 0; r < n; r++ {
					if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
						gid := gids[r]
						if counts[gid] == 0 || vals[r] < acc[gid] {
							acc[gid] = vals[r]
						}
						counts[gid]++
					}
				}
			case VectorColFloat64:
				vals := col.Float64s[:n]
				acc := ab.fltAcc
				for r := 0; r < n; r++ {
					if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
						gid := gids[r]
						if counts[gid] == 0 || vals[r] < acc[gid] {
							acc[gid] = vals[r]
						}
						counts[gid]++
					}
				}
			case VectorColString:
				vals := col.Strings[:n]
				acc := ab.strAcc
				for r := 0; r < n; r++ {
					if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
						gid := gids[r]
						if counts[gid] == 0 || vals[r] < acc[gid] {
							acc[gid] = vals[r]
						}
						counts[gid]++
					}
				}
			}

		case VectorAggMax:
			col := &b.Columns[ab.colIdx]
			bm := col.ValidBitmap
			switch ab.valKind {
			case VectorColInt64:
				vals := col.Int64s[:n]
				acc := ab.intAcc
				for r := 0; r < n; r++ {
					if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
						gid := gids[r]
						if counts[gid] == 0 || vals[r] > acc[gid] {
							acc[gid] = vals[r]
						}
						counts[gid]++
					}
				}
			case VectorColFloat64:
				vals := col.Float64s[:n]
				acc := ab.fltAcc
				for r := 0; r < n; r++ {
					if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
						gid := gids[r]
						if counts[gid] == 0 || vals[r] > acc[gid] {
							acc[gid] = vals[r]
						}
						counts[gid]++
					}
				}
			case VectorColString:
				vals := col.Strings[:n]
				acc := ab.strAcc
				for r := 0; r < n; r++ {
					if (bm[r>>6] & (uint64(1) << (uint(r) & 63))) != 0 {
						gid := gids[r]
						if counts[gid] == 0 || vals[r] > acc[gid] {
							acc[gid] = vals[r]
						}
						counts[gid]++
					}
				}
			}
		}
	}

	return nil
}

func (g *VectorGroupByAggregator) ResultBatch() *VectorizedBatch {
	kLen := len(g.keyIndices)
	aLen := len(g.aggBufs)
	totalCols := kLen + aLen
	names := make([]string, totalCols)
	kinds := make([]VectorColumnKind, totalCols)

	for i := 0; i < kLen; i++ {
		names[i] = g.keyNames[i]
		kinds[i] = g.keyKinds[i]
	}
	for a := 0; a < aLen; a++ {
		ab := &g.aggBufs[a]
		alias := g.aggSpecs[a].Alias
		if alias == "" {
			alias = fmt.Sprintf("agg_%d", a)
		}
		names[kLen+a] = alias
		switch ab.op {
		case VectorAggCountStar, VectorAggCount:
			kinds[kLen+a] = VectorColInt64
		case VectorAggTotal, VectorAggAvg:
			kinds[kLen+a] = VectorColFloat64
		case VectorAggSum:
			if ab.valKind == VectorColInt64 {
				kinds[kLen+a] = VectorColInt64
			} else {
				kinds[kLen+a] = VectorColFloat64
			}
		case VectorAggMin, VectorAggMax:
			if ab.valKind == 0 {
				kinds[kLen+a] = VectorColInt64
			} else {
				kinds[kLen+a] = ab.valKind
			}
		}
	}

	capN := g.groupCount
	if capN == 0 {
		capN = 1
	}
	out := NewVectorizedBatch(capN, names, kinds)
	out.RowCount = g.groupCount
	if g.groupCount == 0 {
		return out
	}

	for kPos := 0; kPos < kLen; kPos++ {
		vc := &out.Columns[kPos]
		nulls := g.keyNulls[kPos]
		switch g.keyKinds[kPos] {
		case VectorColInt64:
			copy(vc.Int64s, g.keyI64[kPos])
		case VectorColFloat64:
			copy(vc.Float64s, g.keyF64[kPos])
		case VectorColString:
			copy(vc.Strings, g.keyStr[kPos])
		}
		for gid := 0; gid < g.groupCount; gid++ {
			if !nulls[gid] {
				vc.SetValid(gid)
			}
		}
	}

	for a := 0; a < aLen; a++ {
		ab := &g.aggBufs[a]
		vc := &out.Columns[kLen+a]
		switch ab.op {
		case VectorAggCountStar, VectorAggCount:
			copy(vc.Int64s, ab.counts)
			for gid := 0; gid < g.groupCount; gid++ {
				vc.SetValid(gid)
			}
		case VectorAggTotal:
			copy(vc.Float64s, ab.fltAcc)
			for gid := 0; gid < g.groupCount; gid++ {
				vc.SetValid(gid)
			}
		case VectorAggAvg:
			for gid := 0; gid < g.groupCount; gid++ {
				if ab.counts[gid] > 0 {
					vc.Float64s[gid] = ab.fltAcc[gid] / float64(ab.counts[gid])
					vc.SetValid(gid)
				}
			}
		case VectorAggSum:
			if ab.valKind == VectorColInt64 {
				copy(vc.Int64s, ab.intAcc)
			} else {
				copy(vc.Float64s, ab.fltAcc)
			}
			for gid := 0; gid < g.groupCount; gid++ {
				if ab.counts[gid] > 0 {
					vc.SetValid(gid)
				}
			}
		case VectorAggMin, VectorAggMax:
			switch ab.valKind {
			case VectorColInt64:
				copy(vc.Int64s, ab.intAcc)
			case VectorColFloat64:
				copy(vc.Float64s, ab.fltAcc)
			case VectorColString:
				copy(vc.Strings, ab.strAcc)
			}
			for gid := 0; gid < g.groupCount; gid++ {
				if ab.counts[gid] > 0 {
					vc.SetValid(gid)
				}
			}
		}
	}

	return out
}

// ExecuteVectorizedGroupBy executes a columnar hash GROUP BY across `batches` using an open-addressing
// linear-probing uint64 hash table and typed flat accumulators with zero per-row interface{} boxing.
func ExecuteVectorizedGroupBy(
	batches []*VectorizedBatch,
	keyColIndices []int,
	aggs []VectorAggSpec,
) (*VectorizedBatch, error) {
	var sample *VectorizedBatch
	for _, b := range batches {
		if b != nil && len(b.Columns) > 0 {
			sample = b
			break
		}
	}
	if sample == nil {
		return &VectorizedBatch{}, nil
	}
	agg, err := newVectorGroupByAggregator(sample, keyColIndices, aggs, 128)
	if err != nil {
		return nil, err
	}
	for _, b := range batches {
		if err := agg.AddBatch(b); err != nil {
			return nil, err
		}
	}
	return agg.ResultBatch(), nil
}

type vecJoinHashSlot struct {
	hash    uint64 // 0 == empty
	headRow int32  // index into flattened build rows
	keyI64  int64
	keyF64  float64
	keyStr  string
}

// ExecuteVectorizedHashJoin performs an in-memory columnar equi-join between `buildBatches` and
// `probeBatches` using a linear-probing uint64 hash table + flat int32 collision chains for
// 1:1, 1:N, and M:N duplicate keys with zero per-row interface{} boxing in the inner loop.
func ExecuteVectorizedHashJoin(
	buildBatches []*VectorizedBatch,
	buildKeyCol int,
	probeBatches []*VectorizedBatch,
	probeKeyCol int,
	projectBuildCols []int,
	projectProbeCols []int,
	batchSize int,
) ([]*VectorizedBatch, error) {
	if batchSize <= 0 {
		batchSize = DefaultVectorBatchSize
	}
	var buildSample, probeSample *VectorizedBatch
	totalBuildRows := 0
	for _, b := range buildBatches {
		if b != nil {
			if buildSample == nil && len(b.Columns) > 0 {
				buildSample = b
			}
			totalBuildRows += b.RowCount
		}
	}
	for _, b := range probeBatches {
		if b != nil && len(b.Columns) > 0 {
			probeSample = b
			break
		}
	}
	if buildSample == nil || probeSample == nil || totalBuildRows == 0 {
		return nil, nil
	}
	if buildKeyCol < 0 || buildKeyCol >= len(buildSample.Columns) {
		return nil, fmt.Errorf("sqlite: invalid build key column %d", buildKeyCol)
	}
	if probeKeyCol < 0 || probeKeyCol >= len(probeSample.Columns) {
		return nil, fmt.Errorf("sqlite: invalid probe key column %d", probeKeyCol)
	}

	buildKeyKind := buildSample.Columns[buildKeyCol].Kind
	probeKeyKind := probeSample.Columns[probeKeyCol].Kind
	useFloatNumericCompare := (buildKeyKind == VectorColFloat64 && probeKeyKind == VectorColInt64) ||
		(buildKeyKind == VectorColInt64 && probeKeyKind == VectorColFloat64)
	if !useFloatNumericCompare && buildKeyKind != probeKeyKind {
		return nil, fmt.Errorf("sqlite: incompatible vectorized hash-join key kinds %v and %v", buildKeyKind, probeKeyKind)
	}

	// Materialize compact projected build columns + flat int32 collision next-pointers.
	nBuildProj := len(projectBuildCols)
	nProbeProj := len(projectProbeCols)
	totalOutCols := nBuildProj + nProbeProj
	outNames := make([]string, totalOutCols)
	outKinds := make([]VectorColumnKind, totalOutCols)

	for i, bc := range projectBuildCols {
		if bc < 0 || bc >= len(buildSample.Columns) {
			return nil, fmt.Errorf("sqlite: invalid projected build column %d", bc)
		}
		outNames[i] = buildSample.Columns[bc].Name
		outKinds[i] = buildSample.Columns[bc].Kind
	}
	for i, pc := range projectProbeCols {
		if pc < 0 || pc >= len(probeSample.Columns) {
			return nil, fmt.Errorf("sqlite: invalid projected probe column %d", pc)
		}
		outNames[nBuildProj+i] = probeSample.Columns[pc].Name
		outKinds[nBuildProj+i] = probeSample.Columns[pc].Kind
	}

	buildFlat := NewVectorizedBatch(totalBuildRows, outNames[:nBuildProj], outKinds[:nBuildProj])
	nextChain := make([]int32, totalBuildRows)
	for i := range nextChain {
		nextChain[i] = -1
	}

	tableCap := 128
	for tableCap < totalBuildRows*2 {
		tableCap <<= 1
	}
	slots := make([]vecJoinHashSlot, tableCap)
	mask := uint64(tableCap - 1)

	flatIdx := int32(0)
	for _, bb := range buildBatches {
		if bb == nil || bb.RowCount == 0 {
			continue
		}
		bn := bb.RowCount
		kCol := &bb.Columns[buildKeyCol]
		kBM := kCol.ValidBitmap

		// Copy projected build columns into flat columnar buffers for O(1) indexed gather on probe hits.
		base := int(flatIdx)
		for pIdx, bc := range projectBuildCols {
			src := &bb.Columns[bc]
			dst := &buildFlat.Columns[pIdx]
			switch src.Kind {
			case VectorColInt64:
				copy(dst.Int64s[base:base+bn], src.Int64s[:bn])
			case VectorColFloat64:
				copy(dst.Float64s[base:base+bn], src.Float64s[:bn])
			case VectorColString:
				copy(dst.Strings[base:base+bn], src.Strings[:bn])
			}
			for r := 0; r < bn; r++ {
				if src.IsValid(r) {
					dst.SetValid(base + r)
				}
			}
		}

		// Insert non-NULL build keys into the linear-probing uint64 hash table.
		if useFloatNumericCompare || buildKeyKind == VectorColFloat64 {
			for r := 0; r < bn; r++ {
				rowID := flatIdx + int32(r)
				if (kBM[r>>6] & (uint64(1) << (uint(r) & 63))) == 0 {
					continue
				}
				var kf float64
				if buildKeyKind == VectorColInt64 {
					kf = float64(kCol.Int64s[r])
				} else {
					kf = kCol.Float64s[r]
				}
				if math.IsNaN(kf) {
					continue
				}
				kbits := canonicalFloatBits(kf)
				h := mixHashU64(kbits ^ 0x517cc1b727220a95)
				idx := h & mask
				for {
					sl := &slots[idx]
					if sl.hash == 0 {
						sl.hash = h
						sl.headRow = rowID
						sl.keyF64 = kf
						break
					}
					if sl.hash == h && canonicalFloatBits(sl.keyF64) == kbits {
						nextChain[rowID] = sl.headRow
						sl.headRow = rowID
						break
					}
					idx = (idx + 1) & mask
				}
			}
		} else if buildKeyKind == VectorColInt64 {
			vals := kCol.Int64s[:bn]
			for r := 0; r < bn; r++ {
				rowID := flatIdx + int32(r)
				if (kBM[r>>6] & (uint64(1) << (uint(r) & 63))) == 0 {
					continue
				}
				kv := vals[r]
				h := mixHashU64(uint64(kv) ^ 0x517cc1b727220a95)
				idx := h & mask
				for {
					sl := &slots[idx]
					if sl.hash == 0 {
						sl.hash = h
						sl.headRow = rowID
						sl.keyI64 = kv
						break
					}
					if sl.hash == h && sl.keyI64 == kv {
						nextChain[rowID] = sl.headRow
						sl.headRow = rowID
						break
					}
					idx = (idx + 1) & mask
				}
			}
		} else {
			vals := kCol.Strings[:bn]
			for r := 0; r < bn; r++ {
				rowID := flatIdx + int32(r)
				if (kBM[r>>6] & (uint64(1) << (uint(r) & 63))) == 0 {
					continue
				}
				kv := vals[r]
				h := hashStringFNV64(0x517cc1b727220a95, kv)
				idx := h & mask
				for {
					sl := &slots[idx]
					if sl.hash == 0 {
						sl.hash = h
						sl.headRow = rowID
						sl.keyStr = kv
						break
					}
					if sl.hash == h && sl.keyStr == kv {
						nextChain[rowID] = sl.headRow
						sl.headRow = rowID
						break
					}
					idx = (idx + 1) & mask
				}
			}
		}
		flatIdx += int32(bn)
	}
	buildFlat.RowCount = int(flatIdx)

	// Probe phase: stream probe batches against the linear-probing hash table using a selection pair buffer
	// (matchedBuildIDs, matchedProbeIDs) to gather projected columns in tight contiguous loops!
	var outBatches []*VectorizedBatch
	curOut := NewVectorizedBatch(batchSize, outNames, outKinds)
	selBuild := make([]int32, 0, batchSize)
	selProbe := make([]int32, 0, batchSize)

	flushMatches := func(pb *VectorizedBatch) {
		m := len(selBuild)
		if m == 0 {
			return
		}
		pos := 0
		for pos < m {
			space := batchSize - curOut.RowCount
			take := m - pos
			if take > space {
				take = space
			}
			dstBase := curOut.RowCount
			sb := selBuild[pos : pos+take]
			sp := selProbe[pos : pos+take]

			for cIdx := 0; cIdx < nBuildProj; cIdx++ {
				src := &buildFlat.Columns[cIdx]
				dst := &curOut.Columns[cIdx]
				srcBM := src.ValidBitmap
				switch src.Kind {
				case VectorColInt64:
					for k := 0; k < take; k++ {
						br := int(sb[k])
						if (srcBM[br>>6] & (uint64(1) << (uint(br) & 63))) != 0 {
							dst.Int64s[dstBase+k] = src.Int64s[br]
							dst.SetValid(dstBase + k)
						}
					}
				case VectorColFloat64:
					for k := 0; k < take; k++ {
						br := int(sb[k])
						if (srcBM[br>>6] & (uint64(1) << (uint(br) & 63))) != 0 {
							dst.Float64s[dstBase+k] = src.Float64s[br]
							dst.SetValid(dstBase + k)
						}
					}
				case VectorColString:
					for k := 0; k < take; k++ {
						br := int(sb[k])
						if (srcBM[br>>6] & (uint64(1) << (uint(br) & 63))) != 0 {
							dst.Strings[dstBase+k] = src.Strings[br]
							dst.SetValid(dstBase + k)
						}
					}
				}
			}

			for cIdx, pc := range projectProbeCols {
				src := &pb.Columns[pc]
				dst := &curOut.Columns[nBuildProj+cIdx]
				srcBM := src.ValidBitmap
				switch src.Kind {
				case VectorColInt64:
					for k := 0; k < take; k++ {
						pr := int(sp[k])
						if (srcBM[pr>>6] & (uint64(1) << (uint(pr) & 63))) != 0 {
							dst.Int64s[dstBase+k] = src.Int64s[pr]
							dst.SetValid(dstBase + k)
						}
					}
				case VectorColFloat64:
					for k := 0; k < take; k++ {
						pr := int(sp[k])
						if (srcBM[pr>>6] & (uint64(1) << (uint(pr) & 63))) != 0 {
							dst.Float64s[dstBase+k] = src.Float64s[pr]
							dst.SetValid(dstBase + k)
						}
					}
				case VectorColString:
					for k := 0; k < take; k++ {
						pr := int(sp[k])
						if (srcBM[pr>>6] & (uint64(1) << (uint(pr) & 63))) != 0 {
							dst.Strings[dstBase+k] = src.Strings[pr]
							dst.SetValid(dstBase + k)
						}
					}
				}
			}

			curOut.RowCount += take
			if curOut.RowCount >= batchSize {
				outBatches = append(outBatches, curOut)
				curOut = NewVectorizedBatch(batchSize, outNames, outKinds)
			}
			pos += take
		}
		selBuild = selBuild[:0]
		selProbe = selProbe[:0]
	}

	for _, pb := range probeBatches {
		if pb == nil || pb.RowCount == 0 {
			continue
		}
		pn := pb.RowCount
		pCol := &pb.Columns[probeKeyCol]
		pBM := pCol.ValidBitmap

		if useFloatNumericCompare || probeKeyKind == VectorColFloat64 {
			for r := 0; r < pn; r++ {
				if (pBM[r>>6] & (uint64(1) << (uint(r) & 63))) == 0 {
					continue
				}
				var pf float64
				if probeKeyKind == VectorColInt64 {
					pf = float64(pCol.Int64s[r])
				} else {
					pf = pCol.Float64s[r]
				}
				if math.IsNaN(pf) {
					continue
				}
				pbits := canonicalFloatBits(pf)
				h := mixHashU64(pbits ^ 0x517cc1b727220a95)
				idx := h & mask
				for {
					sl := &slots[idx]
					if sl.hash == 0 {
						break
					}
					if sl.hash == h && canonicalFloatBits(sl.keyF64) == pbits {
						for br := sl.headRow; br >= 0; br = nextChain[br] {
							selBuild = append(selBuild, br)
							selProbe = append(selProbe, int32(r))
						}
						break
					}
					idx = (idx + 1) & mask
				}
				if len(selBuild) >= batchSize {
					flushMatches(pb)
				}
			}
		} else if probeKeyKind == VectorColInt64 {
			vals := pCol.Int64s[:pn]
			for r := 0; r < pn; r++ {
				if (pBM[r>>6] & (uint64(1) << (uint(r) & 63))) == 0 {
					continue
				}
				pv := vals[r]
				h := mixHashU64(uint64(pv) ^ 0x517cc1b727220a95)
				idx := h & mask
				for {
					sl := &slots[idx]
					if sl.hash == 0 {
						break
					}
					if sl.hash == h && sl.keyI64 == pv {
						for br := sl.headRow; br >= 0; br = nextChain[br] {
							selBuild = append(selBuild, br)
							selProbe = append(selProbe, int32(r))
						}
						break
					}
					idx = (idx + 1) & mask
				}
				if len(selBuild) >= batchSize {
					flushMatches(pb)
				}
			}
		} else {
			vals := pCol.Strings[:pn]
			for r := 0; r < pn; r++ {
				if (pBM[r>>6] & (uint64(1) << (uint(r) & 63))) == 0 {
					continue
				}
				pv := vals[r]
				h := hashStringFNV64(0x517cc1b727220a95, pv)
				idx := h & mask
				for {
					sl := &slots[idx]
					if sl.hash == 0 {
						break
					}
					if sl.hash == h && sl.keyStr == pv {
						for br := sl.headRow; br >= 0; br = nextChain[br] {
							selBuild = append(selBuild, br)
							selProbe = append(selProbe, int32(r))
						}
						break
					}
					idx = (idx + 1) & mask
				}
				if len(selBuild) >= batchSize {
					flushMatches(pb)
				}
			}
		}
		flushMatches(pb)
	}

	if curOut.RowCount > 0 {
		outBatches = append(outBatches, cloneVectorizedBatch(curOut))
	}
	return outBatches, nil
}

// ============================================================================
// 1B. Planner & Engine Automatic Vectorized SQL Acceleration
// ============================================================================

const minVectorizedHashJoinRows = 512

type vecSQLSelectItemMapping struct {
	label      string
	colType    string
	isGroupKey bool
	groupPos   int
	aggPos     int
}

func resolveSimpleTableColForVec(ts *tableSchema, alias string, ex Expr) (colName string, ci int, isRowID bool, ok bool) {
	id, isID := ex.(*IdentExpr)
	if !isID {
		return "", -1, false, false
	}
	if id.Table != "" {
		tMatch := strings.EqualFold(id.Table, ts.Name) || (alias != "" && strings.EqualFold(id.Table, alias))
		if !tMatch {
			return "", -1, false, false
		}
	}
	low := strings.ToLower(id.Name)
	if idx, exists := ts.ColIndex[low]; exists {
		col := ts.Columns[idx]
		if !isBinaryCollation(col.Collation) {
			return "", -1, false, false
		}
		if col.Affinity == AffinityBlob {
			return "", -1, false, false
		}
		if idx == ts.RowIDColIdx && !ts.WithoutRowID {
			return col.Name, idx, true, true
		}
		return col.Name, idx, false, true
	}
	if isRowIDPseudoCol(low) && !ts.WithoutRowID {
		return id.Name, -1, true, true
	}
	return "", -1, false, false
}

func parseSupportedVectorAggExpr(ts *tableSchema, alias string, ex Expr) (op VectorAggOp, colName string, ok bool) {
	fc, isFC := ex.(*FuncCallExpr)
	if !isFC || fc.Distinct || fc.Filter != nil || len(fc.WithinGroup) > 0 {
		return 0, "", false
	}
	up := strings.ToUpper(fc.Name)
	if up == "COUNT" && fc.Star {
		return VectorAggCountStar, "", true
	}
	if len(fc.Args) != 1 {
		return 0, "", false
	}
	cName, _, _, okCol := resolveSimpleTableColForVec(ts, alias, fc.Args[0])
	if !okCol {
		return 0, "", false
	}
	switch up {
	case "COUNT":
		return VectorAggCount, cName, true
	case "SUM":
		return VectorAggSum, cName, true
	case "TOTAL":
		return VectorAggTotal, cName, true
	case "AVG":
		return VectorAggAvg, cName, true
	case "MIN":
		return VectorAggMin, cName, true
	case "MAX":
		return VectorAggMax, cName, true
	default:
		return 0, "", false
	}
}

func (e *Engine) canExplainVectorizedGroupBy(ctx context.Context, stmt *SelectStmt, cteScope map[string]bool) bool {
	if !e.VectorizedExecutionEnabled() || stmt == nil || stmt.From == nil || stmt.HasGroupingSets || stmt.Having != nil || stmt.Qualify != nil || stmt.Distinct || len(stmt.NamedWindows) > 0 {
		return false
	}
	if len(stmt.GroupBy) == 0 {
		return false
	}
	for _, it := range stmt.Items {
		var wins []*WindowExpr
		collectWindowExprs(it.Expr, &wins)
		if len(wins) > 0 {
			return false
		}
	}
	if len(stmt.Joins) == 0 {
		if stmt.From.HasPivotOrUnpivot() || stmt.From.Subquery != nil || stmt.From.IsTableFunc || stmt.From.NotIndexed || stmt.From.IndexedBy != "" {
			return false
		}
		if stmt.From.Schema == "" && cteScope[strings.ToLower(stmt.From.Name)] {
			return false
		}
		relEng, _, err := e.resolveDatabase(stmt.From.Schema)
		if err != nil || relEng == nil {
			return false
		}
		ts := relEng.catalog.tables[strings.ToLower(stmt.From.Name)]
		if ts == nil || ts.WithoutRowID || ts.HasVirtualGenerated || ts.RootPage <= 1 || stmt.Where != nil {
			return false
		}
		_, _, _, _, okPlan := buildSingleTableVectorAggPlan(stmt, ts, stmt.From.Alias)
		return okPlan
	}
	if len(stmt.Joins) == 1 {
		_, okJoin := e.matchVectorizedJoinSQLPlan(ctx, stmt, nil, cteScope != nil)
		return okJoin
	}
	return false
}

func buildSingleTableVectorAggPlan(
	stmt *SelectStmt,
	ts *tableSchema,
	alias string,
) (
	scanCols []string,
	keySlots []int,
	aggSpecs []VectorAggSpec,
	itemMappings []vecSQLSelectItemMapping,
	ok bool,
) {
	if stmt == nil || len(stmt.Items) == 0 || stmt.Distinct || stmt.HasGroupingSets || stmt.Having != nil || stmt.Qualify != nil || len(stmt.NamedWindows) > 0 {
		return nil, nil, nil, nil, false
	}

	colToSlot := make(map[string]int)
	addCol := func(cName string) int {
		low := strings.ToLower(cName)
		if s, exists := colToSlot[low]; exists {
			return s
		}
		s := len(scanCols)
		scanCols = append(scanCols, cName)
		colToSlot[low] = s
		return s
	}

	groupColNames := make([]string, len(stmt.GroupBy))
	for i, gb := range stmt.GroupBy {
		cName, _, _, okCol := resolveSimpleTableColForVec(ts, alias, gb)
		if !okCol {
			return nil, nil, nil, nil, false
		}
		groupColNames[i] = cName
		keySlots = append(keySlots, addCol(cName))
	}

	hasAnyAgg := false
	itemMappings = make([]vecSQLSelectItemMapping, len(stmt.Items))
	for i, it := range stmt.Items {
		if it.Star || it.TableStar != "" || it.Expr == nil {
			return nil, nil, nil, nil, false
		}
		var wins []*WindowExpr
		collectWindowExprs(it.Expr, &wins)
		if len(wins) > 0 {
			return nil, nil, nil, nil, false
		}

		label := it.Alias
		if label == "" {
			label = it.RawLabel
		}
		if label == "" {
			label = formatExprSQL(it.Expr)
		}

		if cName, ci, _, okCol := resolveSimpleTableColForVec(ts, alias, it.Expr); okCol {
			matchedGroup := -1
			for gPos, gCol := range groupColNames {
				if strings.EqualFold(gCol, cName) {
					matchedGroup = gPos
					break
				}
			}
			if matchedGroup < 0 {
				return nil, nil, nil, nil, false
			}
			cType := "INTEGER"
			if ci >= 0 && ci < len(ts.Columns) {
				cType = ts.Columns[ci].TypeName
			}
			if it.Alias == "" && it.RawLabel == "" {
				label = cName
			}
			itemMappings[i] = vecSQLSelectItemMapping{
				label:      label,
				colType:    cType,
				isGroupKey: true,
				groupPos:   matchedGroup,
			}
			continue
		}

		op, aggColName, okAgg := parseSupportedVectorAggExpr(ts, alias, it.Expr)
		if !okAgg {
			return nil, nil, nil, nil, false
		}
		hasAnyAgg = true
		colSlot := -1
		if op != VectorAggCountStar {
			colSlot = addCol(aggColName)
		}
		aggPos := len(aggSpecs)
		aggSpecs = append(aggSpecs, VectorAggSpec{
			Op:     op,
			ColIdx: colSlot,
			Alias:  label,
		})
		cType := ""
		switch op {
		case VectorAggCountStar, VectorAggCount:
			cType = "INTEGER"
		case VectorAggAvg, VectorAggTotal:
			cType = "REAL"
		}
		itemMappings[i] = vecSQLSelectItemMapping{
			label:      label,
			colType:    cType,
			isGroupKey: false,
			aggPos:     aggPos,
		}
	}

	if len(stmt.GroupBy) == 0 && !hasAnyAgg {
		return nil, nil, nil, nil, false
	}
	return scanCols, keySlots, aggSpecs, itemMappings, true
}

func (e *Engine) scanCoveringIndexVectorizedInternal(
	ctx context.Context,
	ts *tableSchema,
	scanIdx *indexSchema,
	columns []string,
	batchSize int,
	fn func(batch *VectorizedBatch) (bool, error),
) error {
	colNames, colKinds, plans, _, _, err := buildTableVectorProjectionPlan(ts, columns, nil, true)
	if err != nil {
		return err
	}
	// Map logical column index -> index key slot (-1 for rowid).
	planToIdxKeySlot := make([]int, len(plans))
	for i, pl := range plans {
		if pl.logicalIdx < 0 || pl.logicalIdx == ts.RowIDColIdx {
			planToIdxKeySlot[i] = -1
			continue
		}
		foundSlot := -2
		for slot, idxCI := range scanIdx.ColIndices {
			if idxCI == pl.logicalIdx && (slot >= len(scanIdx.ColExprs) || scanIdx.ColExprs[slot] == nil) {
				foundSlot = slot
				break
			}
		}
		if foundSlot == -2 {
			return errVecNonLosslessFallback
		}
		planToIdxKeySlot[i] = foundSlot
	}

	batch := NewVectorizedBatch(batchSize, colNames, colKinds)
	flush := func() (bool, error) {
		if batch.RowCount == 0 {
			return true, nil
		}
		e.addVectorizedBatchCount(1)
		cont, ferr := fn(batch)
		if ferr != nil || !cont {
			return false, ferr
		}
		batch.Reset()
		return true, nil
	}

	err = e.pager.indexBTreeScan(scanIdx.RootPage, func(entryKeys []Value) (bool, error) {
		if batch.RowCount&255 == 0 {
			if cerr := ctx.Err(); cerr != nil {
				return false, cerr
			}
		}
		if len(entryKeys) == 0 {
			return true, nil
		}
		rowid := entryKeys[len(entryKeys)-1].Int64()
		r := batch.RowCount
		for i := range plans {
			ks := planToIdxKeySlot[i]
			var v Value
			if ks == -1 {
				v = IntValue(rowid)
			} else if ks >= 0 && ks < len(entryKeys) {
				v = ApplyAffinity(entryKeys[ks], ts.Columns[plans[i].logicalIdx].Affinity)
			} else {
				v = NullValue()
			}
			if !appendValueIntoVectorCol(&batch.Columns[plans[i].outIdx], r, v, true) {
				return false, errVecNonLosslessFallback
			}
		}
		batch.RowCount++
		if batch.RowCount >= batchSize {
			return flush()
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	_, err = flush()
	return err
}

func matchOrderByProjectedItem(obExpr Expr, colNames []string, items []SelectItem) int {
	if lit, isLit := obExpr.(*LiteralExpr); isLit && lit.Val.Kind() == KindInt64 {
		ord := int(lit.Val.Int64())
		if ord >= 1 && ord <= len(colNames) {
			return ord - 1
		}
		return -1
	}
	id, isID := obExpr.(*IdentExpr)
	if !isID {
		return -1
	}
	if id.Table == "" {
		for cIdx, cn := range colNames {
			if strings.EqualFold(cn, id.Name) {
				return cIdx
			}
		}
		for cIdx, it := range items {
			if itID, ok := it.Expr.(*IdentExpr); ok && strings.EqualFold(itID.Name, id.Name) {
				return cIdx
			}
		}
		return -1
	}
	for cIdx, it := range items {
		itID, ok := it.Expr.(*IdentExpr)
		if !ok || !strings.EqualFold(itID.Name, id.Name) {
			continue
		}
		if itID.Table == "" || strings.EqualFold(itID.Table, id.Table) {
			return cIdx
		}
	}
	return -1
}

func applySimplePostOrderLimitOffset(
	ctx context.Context,
	eng *Engine,
	stmt *SelectStmt,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
	colNames []string,
	colTypes []string,
	rows [][]Value,
) (*QueryResult, bool, error) {
	if len(stmt.OrderBy) > 0 {
		type ordSpec struct {
			colIdx     int
			desc       bool
			nullsFirst bool
		}
		specs := make([]ordSpec, len(stmt.OrderBy))
		for i, ob := range stmt.OrderBy {
			matched := matchOrderByProjectedItem(ob.Expr, colNames, stmt.Items)
			if matched < 0 {
				return nil, false, nil
			}
			nf := !ob.Desc
			if ob.NullsFirst != nil {
				nf = *ob.NullsFirst
			} else {
				// SQLite default: ASC -> NULLS FIRST (CompareValues puts Null first); DESC -> NULLS LAST
				nf = !ob.Desc
			}
			specs[i] = ordSpec{colIdx: matched, desc: ob.Desc, nullsFirst: nf}
		}

		sort.SliceStable(rows, func(i, j int) bool {
			ri, rj := rows[i], rows[j]
			for _, sp := range specs {
				vi, vj := ri[sp.colIdx], rj[sp.colIdx]
				iNull, jNull := vi.IsNull(), vj.IsNull()
				if iNull != jNull {
					if iNull {
						return sp.nullsFirst
					}
					return !sp.nullsFirst
				}
				if iNull {
					continue
				}
				cmp := CompareValues(vi, vj)
				if cmp != 0 {
					if sp.desc {
						return cmp > 0
					}
					return cmp < 0
				}
			}
			return false
		})
	}

	ec := &evalContext{ctx: ctx, engine: eng, params: params, cteScope: cteScope}
	if stmt.Offset != nil {
		ov, err := evalExpr(ec, stmt.Offset)
		if err != nil {
			return nil, true, err
		}
		off := int(toNumericValue(ov).Int64())
		if off < 0 {
			off = 0
		}
		if off >= len(rows) {
			rows = nil
		} else if off > 0 {
			rows = rows[off:]
		}
	}
	if stmt.Limit != nil {
		lv, err := evalExpr(ec, stmt.Limit)
		if err != nil {
			return nil, true, err
		}
		lim := int(toNumericValue(lv).Int64())
		if lim >= 0 && lim < len(rows) {
			rows = rows[:lim]
		}
	}

	return &QueryResult{
		Columns:  colNames,
		ColTypes: colTypes,
		Rows:     rows,
	}, true, nil
}

type vecJoinSQLPlan struct {
	leftEng       *Engine
	rightEng      *Engine
	leftTS        *tableSchema
	rightTS       *tableSchema
	leftAlias     string
	rightAlias    string
	leftKeyCol    string
	rightKeyCol   string
	buildIsRight  bool
	leftProjCols  []string
	rightProjCols []string

	hasAgg        bool
	groupKeySlots []int // indices into joined batch columns
	aggSpecs      []VectorAggSpec
	itemMappings  []vecSQLSelectItemMapping

	directCols []struct {
		label     string
		colType   string
		fromRight bool
		projSlot  int
	}
}

func hasExplicitSeekIndexOnCol(ts *tableSchema, ci int) bool {
	if !ts.WithoutRowID && ci == ts.RowIDColIdx {
		return true
	}
	if ts.WithoutRowID && len(ts.PKColIndices) > 0 && ts.PKColIndices[0] == ci {
		return true
	}
	for _, idx := range ts.Indexes {
		if !idx.IsPartial && len(idx.ColIndices) > 0 && idx.ColIndices[0] == ci && (len(idx.ColExprs) == 0 || idx.ColExprs[0] == nil) {
			return true
		}
	}
	return false
}

func (e *Engine) matchVectorizedJoinSQLPlan(
	ctx context.Context,
	stmt *SelectStmt,
	cteScope map[string]*materializedCTE,
	hasExplainCTEs bool,
) (*vecJoinSQLPlan, bool) {
	if !e.VectorizedExecutionEnabled() || stmt == nil || stmt.From == nil || len(stmt.Joins) != 1 {
		return nil, false
	}
	if stmt.Distinct || stmt.HasGroupingSets || stmt.Having != nil || stmt.Qualify != nil || len(stmt.NamedWindows) > 0 {
		return nil, false
	}
	jc := stmt.Joins[0]
	if jc.Type != JoinInner {
		return nil, false
	}
	rL := *stmt.From
	rR := jc.Right
	if rL.HasPivotOrUnpivot() || rL.Subquery != nil || rL.IsTableFunc || rL.IndexedBy != "" ||
		rR.HasPivotOrUnpivot() || rR.Subquery != nil || rR.IsTableFunc || rR.IndexedBy != "" {
		return nil, false
	}
	if len(cteScope) > 0 {
		if (rL.Schema == "" && cteScope[strings.ToLower(rL.Name)] != nil) ||
			(rR.Schema == "" && cteScope[strings.ToLower(rR.Name)] != nil) {
			return nil, false
		}
	}
	if hasExplainCTEs {
		// Checked by caller or resolved via catalog below.
	}

	engL, _, err := e.resolveDatabase(rL.Schema)
	if err != nil || engL == nil {
		return nil, false
	}
	engR, _, err := e.resolveDatabase(rR.Schema)
	if err != nil || engR == nil {
		return nil, false
	}
	tsL := engL.catalog.tables[strings.ToLower(rL.Name)]
	tsR := engR.catalog.tables[strings.ToLower(rR.Name)]
	if tsL == nil || tsR == nil || tsL.WithoutRowID || tsR.WithoutRowID || tsL.HasVirtualGenerated || tsR.HasVirtualGenerated || tsL.RootPage <= 1 || tsR.RootPage <= 1 {
		return nil, false
	}

	effAliasL := rL.Name
	if rL.Alias != "" {
		effAliasL = rL.Alias
	}
	effAliasR := rR.Name
	if rR.Alias != "" {
		effAliasR = rR.Alias
	}
	if strings.EqualFold(effAliasL, effAliasR) {
		return nil, false
	}

	// Only accept pure single-conjunct equi-join condition (`l.col = r.col`) across ON + WHERE.
	combined := combineAndExpr(jc.On, stmt.Where)
	conjs := splitConjuncts(combined)
	if len(conjs) != 1 {
		return nil, false
	}
	bin, okBin := conjs[0].(*BinaryExpr)
	if !okBin || bin.Op != OpEq {
		return nil, false
	}

	resolveJoinIdent := func(ex Expr) (fromRight bool, cName string, ci int, aff ColumnAffinity, ok bool) {
		id, isID := ex.(*IdentExpr)
		if !isID {
			return false, "", -1, 0, false
		}
		matchL := false
		matchR := false
		if id.Table != "" {
			matchL = strings.EqualFold(id.Table, effAliasL) || (rL.Alias == "" && strings.EqualFold(id.Table, tsL.Name))
			matchR = strings.EqualFold(id.Table, effAliasR) || (rR.Alias == "" && strings.EqualFold(id.Table, tsR.Name))
		} else {
			_, _, _, okL := resolveSimpleTableColForVec(tsL, rL.Alias, id)
			_, _, _, okR := resolveSimpleTableColForVec(tsR, rR.Alias, id)
			if okL && !okR {
				matchL = true
			} else if okR && !okL {
				matchR = true
			}
		}
		if matchL == matchR {
			return false, "", -1, 0, false
		}
		if matchL {
			cn, colIdx, isRID, okC := resolveSimpleTableColForVec(tsL, rL.Alias, &IdentExpr{Name: id.Name})
			if !okC {
				return false, "", -1, 0, false
			}
			a := AffinityInteger
			if !isRID && colIdx >= 0 {
				a = tsL.Columns[colIdx].Affinity
			}
			return false, cn, colIdx, a, true
		}
		cn, colIdx, isRID, okC := resolveSimpleTableColForVec(tsR, rR.Alias, &IdentExpr{Name: id.Name})
		if !okC {
			return false, "", -1, 0, false
		}
		a := AffinityInteger
		if !isRID && colIdx >= 0 {
			a = tsR.Columns[colIdx].Affinity
		}
		return true, cn, colIdx, a, true
	}

	r1, c1, ci1, aff1, ok1 := resolveJoinIdent(bin.Left)
	r2, c2, ci2, aff2, ok2 := resolveJoinIdent(bin.Right)
	if !ok1 || !ok2 || r1 == r2 {
		return nil, false
	}
	var leftKey, rightKey string
	var leftCI, rightCI int
	var leftAff, rightAff ColumnAffinity
	if !r1 {
		leftKey, leftCI, leftAff = c1, ci1, aff1
		rightKey, rightCI, rightAff = c2, ci2, aff2
	} else {
		leftKey, leftCI, leftAff = c2, ci2, aff2
		rightKey, rightCI, rightAff = c1, ci1, aff1
	}

	kL := inferVectorColumnKind(leftAff)
	kR := inferVectorColumnKind(rightAff)
	if (kL == VectorColString) != (kR == VectorColString) {
		return nil, false
	}

	// Preserve indexed MERGE JOIN / nested-loop seek when an explicit index exists on either join key
	// (unless NOT INDEXED is specified), and preserve AUTOMATIC COVERING INDEX on small (< 512 row) tables.
	if (!rL.NotIndexed && hasExplicitSeekIndexOnCol(tsL, leftCI)) ||
		(!rR.NotIndexed && hasExplicitSeekIndexOnCol(tsR, rightCI)) {
		return nil, false
	}

	estL := estimateBTreeRowCount(engL.pager, tsL.RootPage)
	if tsL.HasStat1 && tsL.Stat1RowCount > 0 {
		estL = tsL.Stat1RowCount
	}
	estR := estimateBTreeRowCount(engR.pager, tsR.RootPage)
	if tsR.HasStat1 && tsR.Stat1RowCount > 0 {
		estR = tsR.Stat1RowCount
	}
	if estL < minVectorizedHashJoinRows && estR < minVectorizedHashJoinRows {
		return nil, false
	}
	if estL == 0 || estR == 0 {
		return nil, false
	}

	buildIsRight := estR <= estL
	if jc.PinnedOrder || stmt.JoinOrderFixed || e.JoinOrderFixed() {
		buildIsRight = false
	}

	plan := &vecJoinSQLPlan{
		leftEng:      engL,
		rightEng:     engR,
		leftTS:       tsL,
		rightTS:      tsR,
		leftAlias:    rL.Alias,
		rightAlias:   rR.Alias,
		leftKeyCol:   leftKey,
		rightKeyCol:  rightKey,
		buildIsRight: buildIsRight,
	}

	addLeftCol := func(cn string) int {
		for i, existing := range plan.leftProjCols {
			if strings.EqualFold(existing, cn) {
				return i
			}
		}
		idx := len(plan.leftProjCols)
		plan.leftProjCols = append(plan.leftProjCols, cn)
		return idx
	}
	addRightCol := func(cn string) int {
		for i, existing := range plan.rightProjCols {
			if strings.EqualFold(existing, cn) {
				return i
			}
		}
		idx := len(plan.rightProjCols)
		plan.rightProjCols = append(plan.rightProjCols, cn)
		return idx
	}
	_ = addLeftCol(leftKey)
	_ = addRightCol(rightKey)

	// Check if SELECT list is pure projections or GROUP BY / aggregates over joined columns.
	hasAggExpr := len(stmt.GroupBy) > 0
	for _, it := range stmt.Items {
		if it.Star || it.TableStar != "" || it.Expr == nil {
			return nil, false
		}
		var wins []*WindowExpr
		collectWindowExprs(it.Expr, &wins)
		if len(wins) > 0 {
			return nil, false
		}
		if exprContainsAggregate(it.Expr) {
			hasAggExpr = true
		}
	}

	if !hasAggExpr {
		for _, ob := range stmt.OrderBy {
			if _, isLit := ob.Expr.(*LiteralExpr); !isLit {
				if _, isID := ob.Expr.(*IdentExpr); !isID {
					return nil, false
				}
			}
		}
		for _, it := range stmt.Items {
			fromR, cn, ci, _, okRef := resolveJoinIdent(it.Expr)
			if !okRef {
				return nil, false
			}
			label := it.Alias
			if label == "" {
				label = cn
			}
			cType := "INTEGER"
			if !fromR && ci >= 0 && ci < len(tsL.Columns) {
				cType = tsL.Columns[ci].TypeName
			} else if fromR && ci >= 0 && ci < len(tsR.Columns) {
				cType = tsR.Columns[ci].TypeName
			}
			slot := 0
			if !fromR {
				slot = addLeftCol(cn)
			} else {
				slot = addRightCol(cn)
			}
			plan.directCols = append(plan.directCols, struct {
				label     string
				colType   string
				fromRight bool
				projSlot  int
			}{label: label, colType: cType, fromRight: fromR, projSlot: slot})
		}
		return plan, true
	}

	// Aggregated join query (`SELECT k, COUNT(*), SUM(v) FROM a JOIN b ON ... GROUP BY k`).
	plan.hasAgg = true
	type groupRef struct {
		fromRight bool
		colName   string
		projSlot  int
	}
	groupRefs := make([]groupRef, len(stmt.GroupBy))
	for i, gb := range stmt.GroupBy {
		fromR, cn, _, _, okRef := resolveJoinIdent(gb)
		if !okRef {
			return nil, false
		}
		slot := 0
		if !fromR {
			slot = addLeftCol(cn)
		} else {
			slot = addRightCol(cn)
		}
		groupRefs[i] = groupRef{fromRight: fromR, colName: cn, projSlot: slot}
	}

	type pendingAgg struct {
		op        VectorAggOp
		fromRight bool
		projSlot  int
		alias     string
	}
	var pendAggs []pendingAgg
	plan.itemMappings = make([]vecSQLSelectItemMapping, len(stmt.Items))

	for i, it := range stmt.Items {
		label := it.Alias
		if label == "" {
			label = it.RawLabel
		}
		if label == "" {
			label = formatExprSQL(it.Expr)
		}
		if fromR, cn, ci, _, okRef := resolveJoinIdent(it.Expr); okRef {
			matchedG := -1
			for gPos, gr := range groupRefs {
				if gr.fromRight == fromR && strings.EqualFold(gr.colName, cn) {
					matchedG = gPos
					break
				}
			}
			if matchedG < 0 {
				return nil, false
			}
			cType := "INTEGER"
			if !fromR && ci >= 0 && ci < len(tsL.Columns) {
				cType = tsL.Columns[ci].TypeName
			} else if fromR && ci >= 0 && ci < len(tsR.Columns) {
				cType = tsR.Columns[ci].TypeName
			}
			if it.Alias == "" && it.RawLabel == "" {
				label = cn
			}
			plan.itemMappings[i] = vecSQLSelectItemMapping{
				label:      label,
				colType:    cType,
				isGroupKey: true,
				groupPos:   matchedG,
			}
			continue
		}

		fc, isFC := it.Expr.(*FuncCallExpr)
		if !isFC || fc.Distinct || fc.Filter != nil || len(fc.WithinGroup) > 0 {
			return nil, false
		}
		up := strings.ToUpper(fc.Name)
		if up == "COUNT" && fc.Star {
			aggPos := len(pendAggs)
			pendAggs = append(pendAggs, pendingAgg{op: VectorAggCountStar, projSlot: -1, alias: label})
			plan.itemMappings[i] = vecSQLSelectItemMapping{label: label, colType: "INTEGER", aggPos: aggPos}
			continue
		}
		if len(fc.Args) != 1 {
			return nil, false
		}
		fromR, cn, _, _, okArg := resolveJoinIdent(fc.Args[0])
		if !okArg {
			return nil, false
		}
		var op VectorAggOp
		cType := ""
		switch up {
		case "COUNT":
			op = VectorAggCount
			cType = "INTEGER"
		case "SUM":
			op = VectorAggSum
		case "TOTAL":
			op = VectorAggTotal
			cType = "REAL"
		case "AVG":
			op = VectorAggAvg
			cType = "REAL"
		case "MIN":
			op = VectorAggMin
		case "MAX":
			op = VectorAggMax
		default:
			return nil, false
		}
		slot := 0
		if !fromR {
			slot = addLeftCol(cn)
		} else {
			slot = addRightCol(cn)
		}
		aggPos := len(pendAggs)
		pendAggs = append(pendAggs, pendingAgg{op: op, fromRight: fromR, projSlot: slot, alias: label})
		plan.itemMappings[i] = vecSQLSelectItemMapping{label: label, colType: cType, aggPos: aggPos}
	}

	// Compute final column indices inside ExecuteVectorizedHashJoin's output batch ([buildCols..., probeCols...]).
	resolveJoinedSlot := func(fromRight bool, projSlot int) int {
		if plan.buildIsRight {
			if fromRight {
				return projSlot
			}
			return len(plan.rightProjCols) + projSlot
		}
		if !fromRight {
			return projSlot
		}
		return len(plan.leftProjCols) + projSlot
	}
	for _, gr := range groupRefs {
		plan.groupKeySlots = append(plan.groupKeySlots, resolveJoinedSlot(gr.fromRight, gr.projSlot))
	}
	for _, pa := range pendAggs {
		colIdx := -1
		if pa.op != VectorAggCountStar {
			colIdx = resolveJoinedSlot(pa.fromRight, pa.projSlot)
		}
		plan.aggSpecs = append(plan.aggSpecs, VectorAggSpec{
			Op:     pa.op,
			ColIdx: colIdx,
			Alias:  pa.alias,
		})
	}
	return plan, true
}

func (e *Engine) tryEmitVectorizedHashJoinExplain(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	stmt *SelectStmt,
	_ []*joinTableMeta,
	_ []tableBinding,
	_, _ int,
	_ []taggedConjunct,
	_ []NamedParam,
) bool {
	plan, ok := e.matchVectorizedJoinSQLPlan(ctx, stmt, nil, false)
	if !ok {
		return false
	}
	leftLabel := formatExplainTableLabel(plan.leftTS.Name, plan.leftAlias)
	rightLabel := formatExplainTableLabel(plan.rightTS.Name, plan.rightAlias)
	bloomSuffix := ""
	if e.bloomJoinEnabled() {
		bloomSuffix = " AND BLOOM FILTER"
	}
	if plan.buildIsRight {
		b.add(parentID, fmt.Sprintf("SCAN %s", rightLabel))
		b.add(parentID, fmt.Sprintf("SEARCH %s USING VECTORIZED HASH JOIN (%s=?%s)", leftLabel, plan.leftKeyCol, bloomSuffix))
	} else {
		b.add(parentID, fmt.Sprintf("SCAN %s", leftLabel))
		b.add(parentID, fmt.Sprintf("SEARCH %s USING VECTORIZED HASH JOIN (%s=?%s)", rightLabel, plan.rightKeyCol, bloomSuffix))
	}
	return true
}

func formatVecAggQueryResult(
	ctx context.Context,
	eng *Engine,
	stmt *SelectStmt,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
	mappings []vecSQLSelectItemMapping,
	ungroupedVals []Value,
	groupBatch *VectorizedBatch,
	hasGroupBy bool,
) (*QueryResult, bool, error) {
	nItems := len(mappings)
	colNames := make([]string, nItems)
	colTypes := make([]string, nItems)
	for i, m := range mappings {
		colNames[i] = m.label
		colTypes[i] = m.colType
	}

	var rows [][]Value
	if !hasGroupBy {
		row := make([]Value, nItems)
		for i, m := range mappings {
			row[i] = ungroupedVals[m.aggPos]
		}
		rows = [][]Value{row}
	} else if groupBatch != nil && groupBatch.RowCount > 0 {
		gVals := groupBatch.ToValues()
		kCount := len(stmt.GroupBy)
		rows = make([][]Value, len(gVals))
		flat := make([]Value, len(gVals)*nItems)
		for rIdx, gv := range gVals {
			row := flat[rIdx*nItems : (rIdx+1)*nItems]
			for i, m := range mappings {
				if m.isGroupKey {
					row[i] = gv[m.groupPos]
				} else {
					row[i] = gv[kCount+m.aggPos]
				}
			}
			rows[rIdx] = row
		}
	}

	return applySimplePostOrderLimitOffset(ctx, eng, stmt, params, cteScope, colNames, colTypes, rows)
}

func (e *Engine) tryExecVectorizedSelect(
	ctx context.Context,
	stmt *SelectStmt,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) (*QueryResult, bool, error) {
	if !e.VectorizedExecutionEnabled() || stmt == nil || stmt.From == nil || stmt.Distinct || stmt.HasGroupingSets || stmt.Having != nil || stmt.Qualify != nil || len(stmt.NamedWindows) > 0 {
		return nil, false, nil
	}
	if ctx != nil && ctx.Value(outerQueryScopeKey{}) != nil {
		return nil, false, nil
	}

	// Path A: Single-table vectorized columnar scan + hash GROUP BY / ungrouped aggregate.
	if len(stmt.Joins) == 0 {
		if stmt.From.HasPivotOrUnpivot() || stmt.From.Subquery != nil || stmt.From.IsTableFunc || stmt.From.IndexedBy != "" || stmt.Where != nil {
			return nil, false, nil
		}
		if stmt.From.Schema == "" && cteScope != nil && cteScope[strings.ToLower(stmt.From.Name)] != nil {
			return nil, false, nil
		}
		relEng, schName, err := e.resolveDatabase(stmt.From.Schema)
		if err != nil || relEng == nil {
			return nil, false, nil
		}
		ts := relEng.catalog.tables[strings.ToLower(stmt.From.Name)]
		if ts == nil || ts.WithoutRowID || ts.HasVirtualGenerated || ts.RootPage <= 1 {
			return nil, false, nil
		}
		scanCols, keySlots, aggSpecs, mappings, okPlan := buildSingleTableVectorAggPlan(stmt, ts, stmt.From.Alias)
		if !okPlan {
			return nil, false, nil
		}

		// Validate ORDER BY references output aliases/ordinals before scanning so unsupported ORDER BY falls back cleanly.
		if len(stmt.OrderBy) > 0 {
			tmpNames := make([]string, len(mappings))
			for i, m := range mappings {
				tmpNames[i] = m.label
			}
			for _, ob := range stmt.OrderBy {
				if matchOrderByProjectedItem(ob.Expr, tmpNames, stmt.Items) < 0 {
					return nil, false, nil
				}
			}
		}

		// Check whether a covering secondary index covers all needed columns (preserving zero Table B-Tree lookups!).
		var scanIdx *indexSchema
		if !stmt.From.NotIndexed {
			covSpec := buildSelectTableCoveringSpec(stmt, schName, ts, stmt.From.Alias)
			scanIdx = chooseBestCoveringScanIndex(ts, stmt.From.Alias, nil, covSpec)
		}

		beforeLookups := relEng.pager.tableLookups.Load()
		beforeVec := relEng.shared.vectorizedBatchCounter.Load()

		if len(stmt.GroupBy) == 0 {
			// Streaming ungrouped aggregate over reusable single VectorizedBatch!
			var batches [1]*VectorizedBatch
			partials := make([]*VectorizedBatch, 0, 16)
			streamFn := func(b *VectorizedBatch) (bool, error) {
				partials = append(partials, cloneVectorizedBatch(b))
				return true, nil
			}
			var sErr error
			if scanIdx != nil {
				sErr = relEng.scanCoveringIndexVectorizedInternal(ctx, ts, scanIdx, scanCols, DefaultVectorBatchSize, streamFn)
			} else {
				sErr = relEng.scanTableVectorizedInternal(ctx, ts.Name, scanCols, nil, DefaultVectorBatchSize, true, true, streamFn)
			}
			if sErr == errVecNonLosslessFallback {
				relEng.pager.tableLookups.Store(beforeLookups)
				relEng.shared.vectorizedBatchCounter.Store(beforeVec)
				return nil, false, nil
			}
			if sErr != nil {
				return nil, true, sErr
			}
			_ = batches
			vals, aErr := ExecuteVectorizedAggregate(partials, aggSpecs)
			if aErr != nil {
				return nil, true, aErr
			}
			return formatVecAggQueryResult(ctx, e, stmt, params, cteScope, mappings, vals, nil, false)
		}

		// Streaming hash GROUP BY over reusable single VectorizedBatch — zero intermediate batch retention!
		var grpAgg *VectorGroupByAggregator
		streamErr := func() error {
			cb := func(b *VectorizedBatch) (bool, error) {
				if grpAgg == nil {
					var gerr error
					grpAgg, gerr = newVectorGroupByAggregator(b, keySlots, aggSpecs, 128)
					if gerr != nil {
						return false, gerr
					}
				}
				if gerr := grpAgg.AddBatch(b); gerr != nil {
					return false, gerr
				}
				return true, nil
			}
			if scanIdx != nil {
				return relEng.scanCoveringIndexVectorizedInternal(ctx, ts, scanIdx, scanCols, DefaultVectorBatchSize, cb)
			}
			return relEng.scanTableVectorizedInternal(ctx, ts.Name, scanCols, nil, DefaultVectorBatchSize, true, true, cb)
		}()
		if streamErr == errVecNonLosslessFallback {
			relEng.pager.tableLookups.Store(beforeLookups)
			relEng.shared.vectorizedBatchCounter.Store(beforeVec)
			return nil, false, nil
		}
		if streamErr != nil {
			return nil, true, streamErr
		}
		var resBatch *VectorizedBatch
		if grpAgg != nil {
			resBatch = grpAgg.ResultBatch()
		}
		return formatVecAggQueryResult(ctx, e, stmt, params, cteScope, mappings, nil, resBatch, true)
	}

	// Path B: 2-table Vectorized Columnar Hash-Join (+ optional fused Vectorized GroupBy / Aggregate).
	if len(stmt.Joins) == 1 {
		plan, okJoin := e.matchVectorizedJoinSQLPlan(ctx, stmt, cteScope, false)
		if !okJoin {
			return nil, false, nil
		}

		beforeL := plan.leftEng.pager.tableLookups.Load()
		beforeR := plan.rightEng.pager.tableLookups.Load()
		beforeVecL := plan.leftEng.shared.vectorizedBatchCounter.Load()
		beforeVecR := plan.rightEng.shared.vectorizedBatchCounter.Load()
		rollbackCounters := func() {
			plan.leftEng.pager.tableLookups.Store(beforeL)
			plan.rightEng.pager.tableLookups.Store(beforeR)
			plan.leftEng.shared.vectorizedBatchCounter.Store(beforeVecL)
			plan.rightEng.shared.vectorizedBatchCounter.Store(beforeVecR)
		}

		var leftBatches, rightBatches []*VectorizedBatch
		errL := plan.leftEng.scanTableVectorizedInternal(ctx, plan.leftTS.Name, plan.leftProjCols, nil, DefaultVectorBatchSize, false, true, func(b *VectorizedBatch) (bool, error) {
			leftBatches = append(leftBatches, b)
			return true, nil
		})
		if errL == errVecNonLosslessFallback {
			rollbackCounters()
			return nil, false, nil
		}
		if errL != nil {
			return nil, true, errL
		}

		errR := plan.rightEng.scanTableVectorizedInternal(ctx, plan.rightTS.Name, plan.rightProjCols, nil, DefaultVectorBatchSize, false, true, func(b *VectorizedBatch) (bool, error) {
			rightBatches = append(rightBatches, b)
			return true, nil
		})
		if errR == errVecNonLosslessFallback {
			rollbackCounters()
			return nil, false, nil
		}
		if errR != nil {
			return nil, true, errR
		}

		projL := make([]int, len(plan.leftProjCols))
		for i := range projL {
			projL[i] = i
		}
		projR := make([]int, len(plan.rightProjCols))
		for i := range projR {
			projR[i] = i
		}

		var joined []*VectorizedBatch
		var jErr error
		if e.bloomJoinEnabled() {
			var bStats BloomJoinStats
			if plan.buildIsRight {
				joined, bStats, jErr = ExecuteVectorizedBloomHashJoin(rightBatches, 0, leftBatches, 0, projR, projL, DefaultVectorBatchSize)
			} else {
				joined, bStats, jErr = ExecuteVectorizedBloomHashJoin(leftBatches, 0, rightBatches, 0, projL, projR, DefaultVectorBatchSize)
			}
			e.recordLastBloomJoinStats(bStats)
		} else {
			if plan.buildIsRight {
				joined, jErr = ExecuteVectorizedHashJoin(rightBatches, 0, leftBatches, 0, projR, projL, DefaultVectorBatchSize)
			} else {
				joined, jErr = ExecuteVectorizedHashJoin(leftBatches, 0, rightBatches, 0, projL, projR, DefaultVectorBatchSize)
			}
		}
		if jErr != nil {
			return nil, true, jErr
		}

		if !plan.hasAgg {
			nOutCols := len(plan.directCols)
			colNames := make([]string, nOutCols)
			colTypes := make([]string, nOutCols)
			joinedSlots := make([]int, nOutCols)
			for i, dc := range plan.directCols {
				colNames[i] = dc.label
				colTypes[i] = dc.colType
				if plan.buildIsRight {
					if dc.fromRight {
						joinedSlots[i] = dc.projSlot
					} else {
						joinedSlots[i] = len(plan.rightProjCols) + dc.projSlot
					}
				} else {
					if !dc.fromRight {
						joinedSlots[i] = dc.projSlot
					} else {
						joinedSlots[i] = len(plan.leftProjCols) + dc.projSlot
					}
				}
			}

			totalRows := 0
			for _, jb := range joined {
				totalRows += jb.RowCount
			}
			rows := make([][]Value, 0, totalRows)
			flat := make([]Value, totalRows*nOutCols)
			pos := 0
			for _, jb := range joined {
				for r := 0; r < jb.RowCount; r++ {
					row := flat[pos*nOutCols : (pos+1)*nOutCols]
					for i, js := range joinedSlots {
						vc := &jb.Columns[js]
						if !vc.IsValid(r) {
							row[i] = NullValue()
						} else {
							switch vc.Kind {
							case VectorColInt64:
								row[i] = IntValue(vc.Int64s[r])
							case VectorColFloat64:
								row[i] = FloatValue(vc.Float64s[r])
							case VectorColString:
								row[i] = TextValue(vc.Strings[r])
							}
						}
					}
					rows = append(rows, row)
					pos++
				}
			}
			res, okOrd, ordErr := applySimplePostOrderLimitOffset(ctx, e, stmt, params, cteScope, colNames, colTypes, rows)
			if !okOrd {
				rollbackCounters()
				return nil, false, nil
			}
			return res, true, ordErr
		}

		// Fused post-join vectorized aggregation!
		if len(plan.groupKeySlots) == 0 {
			vals, aErr := ExecuteVectorizedAggregate(joined, plan.aggSpecs)
			if aErr != nil {
				return nil, true, aErr
			}
			res, okOrd, ordErr := formatVecAggQueryResult(ctx, e, stmt, params, cteScope, plan.itemMappings, vals, nil, false)
			if !okOrd {
				rollbackCounters()
				return nil, false, nil
			}
			return res, true, ordErr
		}

		grpBatch, gErr := ExecuteVectorizedGroupBy(joined, plan.groupKeySlots, plan.aggSpecs)
		if gErr != nil {
			return nil, true, gErr
		}
		res, okOrd, ordErr := formatVecAggQueryResult(ctx, e, stmt, params, cteScope, plan.itemMappings, nil, grpBatch, true)
		if !okOrd {
			rollbackCounters()
			return nil, false, nil
		}
		return res, true, ordErr
	}

	return nil, false, nil
}

// ============================================================================
// 2. Multi-Column Row-Value Evaluation & Composite B-Tree Range/In Pushdown
//    (v0.13.0)
// ============================================================================

func evalSQLitePrintf(format string, args []Value) string {
	var sb strings.Builder
	sb.Grow(len(format) + 16)
	argIdx := 0
	n := len(format)
	for i := 0; i < n; i++ {
		if format[i] != '%' {
			sb.WriteByte(format[i])
			continue
		}
		if i+1 < n && format[i+1] == '%' {
			sb.WriteByte('%')
			i++
			continue
		}
		specStart := i
		i++
		// Optional flags, width, precision
		for i < n && strings.ContainsRune("-+ 0#", rune(format[i])) {
			i++
		}
		for i < n && format[i] >= '0' && format[i] <= '9' {
			i++
		}
		if i < n && format[i] == '.' {
			i++
			for i < n && format[i] >= '0' && format[i] <= '9' {
				i++
			}
		}
		// Skip optional length modifiers ('l', 'll', 'z')
		modStart := i
		for i < n && (format[i] == 'l' || format[i] == 'z' || format[i] == 'h') {
			i++
		}
		if i >= n {
			sb.WriteString(format[specStart:])
			break
		}
		verb := format[i]
		goSpec := format[specStart:modStart] + string(verb)
		var v Value
		if argIdx < len(args) {
			v = args[argIdx]
			argIdx++
		} else {
			v = NullValue()
		}
		switch verb {
		case 's', 'z':
			if !v.IsNull() {
				goSpec = format[specStart:modStart] + "s"
				sb.WriteString(fmt.Sprintf(goSpec, v.AsString()))
			}
		case 'q':
			if v.IsNull() {
				sb.WriteString("(NULL)")
			} else {
				sb.WriteString(strings.ReplaceAll(v.AsString(), "'", "''"))
			}
		case 'Q':
			if v.IsNull() {
				sb.WriteString("NULL")
			} else {
				sb.WriteByte('\'')
				sb.WriteString(strings.ReplaceAll(v.AsString(), "'", "''"))
				sb.WriteByte('\'')
			}
		case 'd', 'i':
			goSpec = format[specStart:modStart] + "d"
			iv := int64(0)
			if !v.IsNull() {
				iv = toNumericValue(v).Int64()
			}
			sb.WriteString(fmt.Sprintf(goSpec, iv))
		case 'u', 'x', 'X', 'o':
			iv := uint64(0)
			if !v.IsNull() {
				iv = uint64(toNumericValue(v).Int64())
			}
			if verb == 'u' {
				goSpec = format[specStart:modStart] + "d"
			}
			sb.WriteString(fmt.Sprintf(goSpec, iv))
		case 'f', 'F', 'e', 'E', 'g', 'G':
			fv := 0.0
			if !v.IsNull() {
				nv := toNumericValue(v)
				if nv.Kind() == KindInt64 {
					fv = float64(nv.Int64())
				} else {
					fv = nv.Float64()
				}
			}
			sb.WriteString(fmt.Sprintf(goSpec, fv))
		case 'c':
			s := v.AsString()
			r := rune(0)
			for _, ch := range s {
				r = ch
				break
			}
			if r != 0 {
				sb.WriteRune(r)
			}
		default:
			sb.WriteString(format[specStart : i+1])
		}
	}
	return sb.String()
}

func isRowValueExprNode(ex Expr) bool {
	_, ok := ex.(*RowValueExpr)
	return ok
}

func evalFlatNestedRowValue(ec *evalContext, lRV, rRV *RowValueExpr, lVals *[]Value, lExprs *[]Expr, rVals *[]Value, rExprs *[]Expr) error {
	if len(lRV.Elems) != len(rRV.Elems) || len(lRV.Elems) == 0 {
		return fmt.Errorf("%w: row value misused", ErrSyntax)
	}
	for i := range lRV.Elems {
		lSub, lIsRV := lRV.Elems[i].(*RowValueExpr)
		rSub, rIsRV := rRV.Elems[i].(*RowValueExpr)
		if lIsRV != rIsRV {
			return fmt.Errorf("%w: row value misused", ErrSyntax)
		}
		if lIsRV {
			if err := evalFlatNestedRowValue(ec, lSub, rSub, lVals, lExprs, rVals, rExprs); err != nil {
				return err
			}
			continue
		}
		lv, err := evalExpr(ec, lRV.Elems[i])
		if err != nil {
			return err
		}
		rv, err := evalExpr(ec, rRV.Elems[i])
		if err != nil {
			return err
		}
		*lVals = append(*lVals, lv)
		*lExprs = append(*lExprs, lRV.Elems[i])
		*rVals = append(*rVals, rv)
		*rExprs = append(*rExprs, rRV.Elems[i])
	}
	return nil
}

func execTupleSubqueryCached(ec *evalContext, sub *SelectStmt) (*QueryResult, error) {
	if ec.engine == nil {
		return nil, fmt.Errorf("sqlite: subquery requires active engine")
	}
	if ec.uncorrSubCache != nil {
		if cached, ok := ec.uncorrSubCache[sub]; ok {
			return cached, nil
		}
	}
	canCache := false
	if len(ec.bindings) == 0 {
		canCache = true
	} else {
		var cteCols map[string][]string
		if len(ec.cteScope) > 0 {
			cteCols = make(map[string][]string, len(ec.cteScope))
			for k, v := range ec.cteScope {
				cteCols[k] = v.columns
			}
		}
		if subBindings, okSub := ec.engine.resolveSubqueryBindingsForDecorrelation(ec.ctx, sub, cteCols); okSub {
			if !selectHasOuterRefs(ec.ctx, sub, subBindings, ec.bindings) {
				canCache = true
			}
		}
	}
	subCtx := withOuterQueryScope(ec.ctx, ec)
	qr, err := ec.engine.execSelectWithCTEs(subCtx, sub, ec.params, ec.cteScope)
	if err != nil {
		return nil, err
	}
	if canCache {
		if ec.uncorrSubCache == nil {
			ec.uncorrSubCache = make(map[*SelectStmt]*QueryResult, 2)
		}
		ec.uncorrSubCache[sub] = qr
	}
	return qr, nil
}

func evalTupleOperand(ec *evalContext, ex Expr) ([]Value, []Expr, error) {
	switch t := ex.(type) {
	case *RowValueExpr:
		vals := make([]Value, len(t.Elems))
		for i, el := range t.Elems {
			v, err := evalExpr(ec, el)
			if err != nil {
				return nil, nil, err
			}
			vals[i] = v
		}
		return vals, t.Elems, nil

	case *SubqueryExpr:
		if t.Exists || t.Select == nil {
			return nil, nil, fmt.Errorf("%w: row value misused", ErrSyntax)
		}
		qr, err := execTupleSubqueryCached(ec, t.Select)
		if err != nil {
			return nil, nil, err
		}
		deg := len(qr.Columns)
		if deg == 0 {
			return nil, nil, fmt.Errorf("%w: row value misused", ErrSyntax)
		}
		if len(qr.Rows) == 0 {
			nulls := make([]Value, deg)
			for i := range nulls {
				nulls[i] = NullValue()
			}
			return nulls, nil, nil
		}
		out := make([]Value, deg)
		copy(out, qr.Rows[0])
		return out, nil, nil

	default:
		return nil, nil, fmt.Errorf("%w: row value misused", ErrSyntax)
	}
}

func applyTupleSlotAffinities(ec *evalContext, lVals []Value, lExprs []Expr, rVals []Value, rExprs []Expr) {
	for i := 0; i < len(lVals); i++ {
		var lIdent, rIdent *IdentExpr
		if i < len(lExprs) {
			lIdent, _ = lExprs[i].(*IdentExpr)
		}
		if i < len(rExprs) {
			rIdent, _ = rExprs[i].(*IdentExpr)
		}
		if lIdent != nil && rIdent == nil {
			if _, aff, okAff, err := ec.resolveIdent(lIdent); err == nil && okAff && aff != AffinityBlob {
				rVals[i] = ApplyAffinity(rVals[i], aff)
			}
		} else if rIdent != nil && lIdent == nil {
			if _, aff, okAff, err := ec.resolveIdent(rIdent); err == nil && okAff && aff != AffinityBlob {
				lVals[i] = ApplyAffinity(lVals[i], aff)
			}
		}
	}
}

func evalTupleValuesOp(op BinaryOp, lVals, rVals []Value) (Value, error) {
	if len(lVals) != len(rVals) || len(lVals) == 0 {
		return Value{}, fmt.Errorf("%w: row value misused", ErrSyntax)
	}
	switch op {
	case OpEq, OpNeq:
		hasNull := false
		allEq := true
		for i := range lVals {
			if lVals[i].IsNull() || rVals[i].IsNull() {
				hasNull = true
				continue
			}
			if CompareValues(lVals[i], rVals[i]) != 0 {
				allEq = false
				break
			}
		}
		if !allEq {
			if op == OpNeq {
				return IntValue(1), nil
			}
			return IntValue(0), nil
		}
		if hasNull {
			return NullValue(), nil
		}
		if op == OpNeq {
			return IntValue(0), nil
		}
		return IntValue(1), nil

	case OpIs, OpIsNot:
		eq := true
		for i := range lVals {
			lNull, rNull := lVals[i].IsNull(), rVals[i].IsNull()
			if lNull && rNull {
				continue
			}
			if lNull || rNull || CompareValues(lVals[i], rVals[i]) != 0 {
				eq = false
				break
			}
		}
		if op == OpIsNot {
			eq = !eq
		}
		if eq {
			return IntValue(1), nil
		}
		return IntValue(0), nil

	case OpLt, OpLte, OpGt, OpGte:
		for i := range lVals {
			if lVals[i].IsNull() || rVals[i].IsNull() {
				return NullValue(), nil
			}
			cmp := CompareValues(lVals[i], rVals[i])
			if cmp < 0 {
				if op == OpLt || op == OpLte {
					return IntValue(1), nil
				}
				return IntValue(0), nil
			}
			if cmp > 0 {
				if op == OpGt || op == OpGte {
					return IntValue(1), nil
				}
				return IntValue(0), nil
			}
		}
		if op == OpLte || op == OpGte {
			return IntValue(1), nil
		}
		return IntValue(0), nil

	default:
		return Value{}, fmt.Errorf("%w: row value misused", ErrSyntax)
	}
}

func evalRowValueBinaryOp(ec *evalContext, op BinaryOp, left, right Expr) (Value, error) {
	if lRV, okL := left.(*RowValueExpr); okL {
		if rRV, okR := right.(*RowValueExpr); okR {
			var lVals, rVals []Value
			var lExprs, rExprs []Expr
			if err := evalFlatNestedRowValue(ec, lRV, rRV, &lVals, &lExprs, &rVals, &rExprs); err != nil {
				return Value{}, err
			}
			applyTupleSlotAffinities(ec, lVals, lExprs, rVals, rExprs)
			return evalTupleValuesOp(op, lVals, rVals)
		}
	}
	lVals, lExprs, err := evalTupleOperand(ec, left)
	if err != nil {
		return Value{}, err
	}
	rVals, rExprs, err := evalTupleOperand(ec, right)
	if err != nil {
		return Value{}, err
	}
	if len(lVals) != len(rVals) {
		return Value{}, fmt.Errorf("%w: row value misused", ErrSyntax)
	}
	applyTupleSlotAffinities(ec, lVals, lExprs, rVals, rExprs)
	return evalTupleValuesOp(op, lVals, rVals)
}

func evalRowValueBinaryExpr(ec *evalContext, n *BinaryExpr) (Value, error) {
	return evalRowValueBinaryOp(ec, n.Op, n.Left, n.Right)
}

func evalRowValueBetweenExpr(ec *evalContext, n *BetweenExpr) (Value, error) {
	ge, err := evalRowValueBinaryOp(ec, OpGte, n.Expr, n.Low)
	if err != nil {
		return Value{}, err
	}
	le, err := evalRowValueBinaryOp(ec, OpLte, n.Expr, n.High)
	if err != nil {
		return Value{}, err
	}
	combined := evalThreeValuedAnd(ge, le)
	if n.Not {
		b, isNull := evalTruth(combined)
		if isNull {
			return NullValue(), nil
		}
		if !b {
			return IntValue(1), nil
		}
		return IntValue(0), nil
	}
	return combined, nil
}

func evalRowValueInExpr(ec *evalContext, n *InExpr) (Value, error) {
	lVals, lExprs, err := evalTupleOperand(ec, n.Expr)
	if err != nil {
		return Value{}, err
	}
	deg := len(lVals)

	type candTuple struct {
		vals  []Value
		exprs []Expr
	}
	var candidates []candTuple

	if n.Subquery != nil {
		qr, err := execTupleSubqueryCached(ec, n.Subquery)
		if err != nil {
			return Value{}, err
		}
		if len(qr.Columns) != deg {
			return Value{}, fmt.Errorf("%w: subquery in IN must return %d columns, got %d", ErrSyntax, deg, len(qr.Columns))
		}
		candidates = make([]candTuple, len(qr.Rows))
		for i, r := range qr.Rows {
			cp := make([]Value, deg)
			copy(cp, r[:deg])
			candidates[i] = candTuple{vals: cp}
		}
	} else {
		candidates = make([]candTuple, 0, len(n.List))
		for _, item := range n.List {
			cVals, cExprs, err := evalTupleOperand(ec, item)
			if err != nil {
				return Value{}, err
			}
			if len(cVals) != deg {
				return Value{}, fmt.Errorf("%w: row value misused", ErrSyntax)
			}
			candidates = append(candidates, candTuple{vals: cVals, exprs: cExprs})
		}
	}

	if len(candidates) == 0 {
		if n.Not {
			return IntValue(1), nil
		}
		return IntValue(0), nil
	}

	matched := false
	sawNull := false
	lBuf := make([]Value, deg)
	rBuf := make([]Value, deg)

	for _, cand := range candidates {
		copy(lBuf, lVals)
		copy(rBuf, cand.vals)
		applyTupleSlotAffinities(ec, lBuf, lExprs, rBuf, cand.exprs)
		eqRes, err := evalTupleValuesOp(OpEq, lBuf, rBuf)
		if err != nil {
			return Value{}, err
		}
		if eqRes.IsNull() {
			sawNull = true
		} else if eqRes.Int64() != 0 {
			matched = true
			break
		}
	}

	if matched {
		if n.Not {
			return IntValue(0), nil
		}
		return IntValue(1), nil
	}
	if sawNull {
		return NullValue(), nil
	}
	if n.Not {
		return IntValue(1), nil
	}
	return IntValue(0), nil
}

// exprHasRowValuePredicate performs an O(conjuncts) check for top-level row-value predicates.
func exprHasRowValuePredicate(where Expr) bool {
	if where == nil {
		return false
	}
	for _, conj := range splitConjuncts(where) {
		switch n := conj.(type) {
		case *BinaryExpr:
			if isRowValueExprNode(n.Left) || isRowValueExprNode(n.Right) {
				return true
			}
		case *BetweenExpr:
			if isRowValueExprNode(n.Expr) {
				return true
			}
		case *InExpr:
			if isRowValueExprNode(n.Expr) {
				return true
			}
		}
	}
	return false
}

// compositeTuplePred captures a sargable row-value predicate `(c_0, ..., c_{m-1}) op (v_0, ..., v_{m-1})`.
type compositeTuplePred struct {
	cols     []int  // logical column index, or -1 for rowid pseudo-column
	isRowIDs []bool // true when cols[j] is rowid / INTEGER PRIMARY KEY
	op       BinaryOp

	// Populated for execution (concrete Values coerced to column affinities):
	hasConcrete bool
	impossible  bool
	vals        []Value   // for OpEq, OpLt, OpLte, OpGt, OpGte
	inTuples    [][]Value // for IN ((...), ...)
}

func resolveCompositeTupleLHS(ts *tableSchema, alias string, rv *RowValueExpr) (cols []int, isRowIDs []bool, ok bool) {
	if rv == nil || len(rv.Elems) < 2 {
		return nil, nil, false
	}
	cols = make([]int, len(rv.Elems))
	isRowIDs = make([]bool, len(rv.Elems))
	for i, el := range rv.Elems {
		id, isID := el.(*IdentExpr)
		if !isID {
			return nil, nil, false
		}
		if id.Table != "" {
			tMatch := strings.EqualFold(id.Table, ts.Name) || (alias != "" && strings.EqualFold(id.Table, alias))
			if !tMatch {
				return nil, nil, false
			}
		}
		low := strings.ToLower(id.Name)
		if ci, exists := ts.ColIndex[low]; exists {
			if !isBinaryCollation(ts.Columns[ci].Collation) {
				return nil, nil, false
			}
			cols[i] = ci
			isRowIDs[i] = (ci == ts.RowIDColIdx && !ts.WithoutRowID)
		} else if isRowIDPseudoCol(low) && !ts.WithoutRowID {
			cols[i] = ts.RowIDColIdx // -1 if no explicit INTEGER PRIMARY KEY alias
			isRowIDs[i] = true
		} else {
			return nil, nil, false
		}
	}
	return cols, isRowIDs, true
}

func coerceTupleValForCol(ts *tableSchema, ci int, isRowID bool, v Value) Value {
	if v.IsNull() {
		return v
	}
	if isRowID {
		return ApplyAffinity(v, AffinityInteger)
	}
	if ci >= 0 && ci < len(ts.Columns) {
		return ApplyAffinity(v, ts.Columns[ci].Affinity)
	}
	return v
}

func (e *Engine) extractCompositeTuplePreds(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	where Expr,
	params []NamedParam,
	forExplain bool,
) (preds []compositeTuplePred, impossible bool) {
	ec := &evalContext{ctx: ctx, engine: e, params: params}

	evalTupleBound := func(rhs Expr, cols []int, isRowIDs []bool) (vals []Value, concrete bool, hasNull bool, sargable bool) {
		rv, ok := rhs.(*RowValueExpr)
		if !ok || len(rv.Elems) != len(cols) {
			return nil, false, false, false
		}
		vals = make([]Value, len(cols))
		concrete = true
		for i, el := range rv.Elems {
			if exprReferencesIdentCtx(ctx, el) {
				return nil, false, false, false
			}
			v, err := evalExpr(ec, el)
			if err == nil {
				if v.IsNull() {
					hasNull = true
				}
				vals[i] = coerceTupleValForCol(ts, cols[i], isRowIDs[i], v)
			} else if forExplain && exprContainsPlaceholder(el) {
				concrete = false
			} else {
				return nil, false, false, false
			}
		}
		return vals, concrete, hasNull, true
	}

	for _, conj := range splitConjuncts(where) {
		switch n := conj.(type) {
		case *BinaryExpr:
			switch n.Op {
			case OpEq, OpLt, OpLte, OpGt, OpGte:
				var lhsRV *RowValueExpr
				var rhs Expr
				op := n.Op
				if rv, ok := n.Left.(*RowValueExpr); ok {
					lhsRV = rv
					rhs = n.Right
				} else if rv, ok := n.Right.(*RowValueExpr); ok {
					lhsRV = rv
					rhs = n.Left
					op = flipComparisonOp(op)
				}
				if lhsRV == nil {
					continue
				}
				cols, isRowIDs, okLHS := resolveCompositeTupleLHS(ts, alias, lhsRV)
				if !okLHS {
					continue
				}
				vals, concrete, hasNull, sarg := evalTupleBound(rhs, cols, isRowIDs)
				if !sarg {
					continue
				}
				if concrete && hasNull {
					if op == OpEq {
						// (a, b) = (1, NULL) is never TRUE in WHERE!
						return nil, true
					}
					// If leading element is NULL, `(a, b) > (NULL, 5)` is never TRUE in WHERE!
					if vals[0].IsNull() {
						return nil, true
					}
					// Truncate range bound before the first NULL slot? Careful:
					// For `(a, b) > (1, NULL)`: if a == 1, `NULL` makes comparison NULL (false in WHERE); if a > 1, comparison is 1 (true!).
					// So `(a, b) > (1, NULL)` is equivalent in WHERE to `a > 1`!
					nullPos := -1
					for k := range vals {
						if vals[k].IsNull() {
							nullPos = k
							break
						}
					}
					if nullPos > 0 {
						strictOp := op
						switch op {
						case OpGte:
							strictOp = OpGt
						case OpLte:
							strictOp = OpLt
						}
						preds = append(preds, compositeTuplePred{
							cols:        cols[:nullPos],
							isRowIDs:    isRowIDs[:nullPos],
							op:          strictOp,
							hasConcrete: true,
							vals:        vals[:nullPos],
						})
					}
					continue
				}
				preds = append(preds, compositeTuplePred{
					cols:        cols,
					isRowIDs:    isRowIDs,
					op:          op,
					hasConcrete: concrete,
					vals:        vals,
				})
			}

		case *BetweenExpr:
			if n.Not {
				continue
			}
			lhsRV, ok := n.Expr.(*RowValueExpr)
			if !ok {
				continue
			}
			cols, isRowIDs, okLHS := resolveCompositeTupleLHS(ts, alias, lhsRV)
			if !okLHS {
				continue
			}
			lowVals, lowConc, lowNull, lowSarg := evalTupleBound(n.Low, cols, isRowIDs)
			highVals, highConc, highNull, highSarg := evalTupleBound(n.High, cols, isRowIDs)
			if lowSarg && (!lowConc || !lowNull) {
				preds = append(preds, compositeTuplePred{
					cols:        cols,
					isRowIDs:    isRowIDs,
					op:          OpGte,
					hasConcrete: lowConc,
					vals:        lowVals,
				})
			} else if lowConc && lowNull && len(lowVals) > 0 && lowVals[0].IsNull() {
				return nil, true
			}
			if highSarg && (!highConc || !highNull) {
				preds = append(preds, compositeTuplePred{
					cols:        cols,
					isRowIDs:    isRowIDs,
					op:          OpLte,
					hasConcrete: highConc,
					vals:        highVals,
				})
			} else if highConc && highNull && len(highVals) > 0 && highVals[0].IsNull() {
				return nil, true
			}

		case *InExpr:
			if n.Not || n.Subquery != nil || len(n.List) == 0 {
				continue
			}
			lhsRV, ok := n.Expr.(*RowValueExpr)
			if !ok {
				continue
			}
			cols, isRowIDs, okLHS := resolveCompositeTupleLHS(ts, alias, lhsRV)
			if !okLHS {
				continue
			}
			var tuples [][]Value
			allConcrete := true
			sarg := true
			for _, item := range n.List {
				tv, conc, hasNull, okT := evalTupleBound(item, cols, isRowIDs)
				if !okT {
					sarg = false
					break
				}
				if !conc {
					allConcrete = false
					continue
				}
				if hasNull {
					continue // A tuple containing NULL in IN (...) can never match `= 1` in WHERE.
				}
				tuples = append(tuples, tv)
			}
			if !sarg {
				continue
			}
			if allConcrete && len(tuples) == 0 {
				return nil, true
			}
			preds = append(preds, compositeTuplePred{
				cols:        cols,
				isRowIDs:    isRowIDs,
				op:          OpEq, // marks IN when inTuples != nil or opIn
				hasConcrete: allConcrete,
				inTuples:    tuples,
			})
			if !allConcrete && len(preds) > 0 {
				// Mark non-concrete explain IN with empty placeholder slice of length >= 1
				preds[len(preds)-1].inTuples = [][]Value{make([]Value, len(cols))}
			}
		}
	}
	return preds, false
}

// indexSlotMatchesCol reports whether B-Tree key slot `slot` of a rowid secondary index `idx`
// (including its implicit trailing `rowid` slot at `slot == len(idx.ColIndices)`) matches `(ci, isRowID)`.
func rowIDIndexSlotMatchesCol(ts *tableSchema, idx *indexSchema, slot int, ci int, isRowID bool) bool {
	if slot < len(idx.ColIndices) {
		if slot < len(idx.ColExprs) && idx.ColExprs[slot] != nil {
			return false
		}
		if slot < len(idx.Columns) && !isBinaryCollation(idx.Columns[slot].Collation) {
			return false
		}
		idxCI := idx.ColIndices[slot]
		if isRowID {
			return idxCI == ts.RowIDColIdx && ts.RowIDColIdx >= 0
		}
		return idxCI == ci
	}
	if slot == len(idx.ColIndices) {
		// Every SQLite rowid secondary index entry ends with the exact integer `rowid`!
		return isRowID
	}
	return false
}

func rowIDIndexEffectiveColName(ts *tableSchema, idx *indexSchema, slot int) string {
	if slot >= 0 && slot < len(idx.ColIndices) {
		return formatExplainIndexSlotName(ts, idx, slot)
	}
	if ts.RowIDColIdx >= 0 && ts.RowIDColIdx < len(ts.Columns) {
		return ts.Columns[ts.RowIDColIdx].Name
	}
	return "rowid"
}

func compareTupleSQL(a, b []Value) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if c := CompareValues(a[i], b[i]); c != 0 {
			return c
		}
	}
	return 0
}

// indexBTreeCompositeTupleRangeScan seeks directly in an Index B-Tree (or WITHOUT ROWID clustered B-Tree)
// using an equality prefix `eqPrefix` followed by composite lexicographical start/end tuple bounds!
func (p *pager) indexBTreeCompositeTupleRangeScan(
	rootPg uint32,
	eqPrefix []Value,
	hasStart bool,
	startTuple []Value,
	startInc bool,
	hasEnd bool,
	endTuple []Value,
	endInc bool,
	skipNullFirstTupleCol bool,
	desc []bool,
	allTupleDesc bool,
	fn func(entryKeys []Value) (bool, error),
) error {
	k := len(eqPrefix)

	// cmpStart returns < 0 if entryKeys is strictly before the composite start bound in B-Tree order, else >= 0.
	cmpStart := func(entryKeys []Value) int {
		if len(entryKeys) < k {
			return -1
		}
		cmpP := compareIndexPrefix(entryKeys, eqPrefix, desc)
		if cmpP != 0 {
			return cmpP
		}
		if skipNullFirstTupleCol && k < len(entryKeys) && entryKeys[k].IsNull() && !allTupleDesc {
			// In ASC order, NULLs sort before all non-NULL values; skip past NULLs!
			return -1
		}
		if !hasStart {
			return 0
		}
		m := len(startTuple)
		for j := 0; j < m && k+j < len(entryKeys); j++ {
			ej := entryKeys[k+j]
			if ej.IsNull() {
				if allTupleDesc {
					return 1
				}
				return -1
			}
			c := CompareValues(ej, startTuple[j])
			if allTupleDesc {
				c = -c
			}
			if c < 0 {
				return -1
			}
			if c > 0 {
				return 1
			}
		}
		if !startInc {
			return -1
		}
		return 0
	}

	// pastEnd returns true if entryKeys is strictly past the composite end bound in B-Tree order.
	pastEnd := func(entryKeys []Value) bool {
		if len(entryKeys) < k {
			return false
		}
		cmpP := compareIndexPrefix(entryKeys, eqPrefix, desc)
		if cmpP > 0 {
			return true
		}
		if cmpP < 0 {
			return false
		}
		if skipNullFirstTupleCol && k < len(entryKeys) && entryKeys[k].IsNull() && allTupleDesc {
			// In DESC order, NULLs appear after all non-NULL values.
			return true
		}
		if !hasEnd {
			return false
		}
		m := len(endTuple)
		for j := 0; j < m && k+j < len(entryKeys); j++ {
			ej := entryKeys[k+j]
			if ej.IsNull() {
				return allTupleDesc
			}
			c := CompareValues(ej, endTuple[j])
			if allTupleDesc {
				c = -c
			}
			if c > 0 {
				return true
			}
			if c < 0 {
				return false
			}
		}
		return !endInc
	}

	visited := make(map[uint32]bool)
	var walk func(pgno uint32) (bool, error)
	walk = func(pgno uint32) (bool, error) {
		if visited[pgno] {
			return false, fmt.Errorf("%w: cycle in composite index range scan at page %d", ErrCorruptPage, pgno)
		}
		visited[pgno] = true
		pg, err := p.parseBTreePage(pgno, true)
		if err != nil {
			return false, err
		}

		switch pg.pageType {
		case PageTypeLeafIndex:
			first := sort.Search(len(pg.indexLeaf), func(i int) bool {
				return cmpStart(pg.indexLeaf[i].keys) >= 0
			})
			for i := first; i < len(pg.indexLeaf); i++ {
				keys := pg.indexLeaf[i].keys
				if pastEnd(keys) {
					return false, nil
				}
				if skipNullFirstTupleCol && k < len(keys) && keys[k].IsNull() {
					continue
				}
				hasAnyNullInTuple := false
				tLen := len(startTuple)
				if len(endTuple) > tLen {
					tLen = len(endTuple)
				}
				for j := 1; j < tLen && k+j < len(keys); j++ {
					if keys[k+j].IsNull() {
						hasAnyNullInTuple = true
						break
					}
				}
				_ = hasAnyNullInTuple
				cont, err := fn(keys)
				if err != nil || !cont {
					return false, err
				}
			}
			return true, nil

		case PageTypeInteriorIndex:
			first := sort.Search(len(pg.indexInterior), func(i int) bool {
				return cmpStart(pg.indexInterior[i].entry.keys) >= 0
			})
			for i := first; i < len(pg.indexInterior); i++ {
				cell := pg.indexInterior[i]
				cont, err := walk(cell.leftChild)
				if err != nil || !cont {
					return false, err
				}
				keys := cell.entry.keys
				if pastEnd(keys) {
					return false, nil
				}
				if !(skipNullFirstTupleCol && k < len(keys) && keys[k].IsNull()) {
					if cmpStart(keys) >= 0 {
						cont, err := fn(keys)
						if err != nil || !cont {
							return false, err
						}
					}
				}
			}
			return walk(pg.rightChild)

		default:
			return false, fmt.Errorf("%w: unexpected page type 0x%02x in composite index scan", ErrCorruptPage, pg.pageType)
		}
	}

	_, err := walk(rootPg)
	return err
}

type matchedCompositeSeekPlan struct {
	idx       *indexSchema // nil when using WITHOUT ROWID clustered PRIMARY KEY
	usePK     bool
	eqLen     int
	eqPrefix  []Value
	tupleLen  int
	allDesc   bool
	mixedDir  bool

	isPointEq bool
	eqTuple   []Value

	isInList bool
	inTuples [][]Value

	hasLow  bool
	lowVals []Value
	lowInc  bool

	hasHigh  bool
	highVals []Value
	highInc  bool
}

func matchCompositeSeekAgainstKeyLayout(
	matchSlot func(slot int, ci int, isRowID bool) bool,
	keyCap int,
	desc []bool,
	scalarEqByCol map[int]Value,
	scalarEqFlags map[int]bool,
	slotColAt func(slot int) (ci int, ok bool),
	tPreds []compositeTuplePred,
	forExplain bool,
) (plan matchedCompositeSeekPlan, ok bool) {
	// Determine how many leading slots are bound by scalar `col = ?` predicates,
	// trying `eqLen` from max down to 0 so both `WHERE (a, b) > (?, ?)` (`eqLen = 0`)
	// and `WHERE p = ? AND (a, b) > (?, ?)` (`eqLen = 1`) match cleanly!
	maxScalarEq := 0
	for maxScalarEq < keyCap {
		ci, okSlot := slotColAt(maxScalarEq)
		if !okSlot {
			break
		}
		if forExplain {
			if !scalarEqFlags[ci] {
				break
			}
		} else {
			if _, exists := scalarEqByCol[ci]; !exists {
				break
			}
		}
		maxScalarEq++
	}

	var best matchedCompositeSeekPlan
	bestScore := -1

	for eqLen := maxScalarEq; eqLen >= 0; eqLen-- {
		var eqPrefix []Value
		if !forExplain && eqLen > 0 {
			eqPrefix = make([]Value, eqLen)
			for s := 0; s < eqLen; s++ {
				ci, _ := slotColAt(s)
				eqPrefix[s] = scalarEqByCol[ci]
			}
		}

		// Group matching tuple predicates starting at `eqLen`.
		for pIdx, tp := range tPreds {
			m := len(tp.cols)
			if eqLen+m > keyCap {
				continue
			}
			matchesAll := true
			for j := 0; j < m; j++ {
				if !matchSlot(eqLen+j, tp.cols[j], tp.isRowIDs[j]) {
					matchesAll = false
					break
				}
			}
			if !matchesAll {
				continue
			}

			// Check B-Tree sort direction uniformity across the tuple slots [eqLen .. eqLen+m-1].
			firstDesc := eqLen < len(desc) && desc[eqLen]
			mixed := false
			for j := 1; j < m; j++ {
				d := (eqLen+j < len(desc)) && desc[eqLen+j]
				if d != firstDesc {
					mixed = true
					break
				}
			}

			cand := matchedCompositeSeekPlan{
				eqLen:    eqLen,
				eqPrefix: eqPrefix,
				tupleLen: m,
				allDesc:  firstDesc && !mixed,
				mixedDir: mixed,
			}

			if len(tp.inTuples) > 0 {
				cand.isInList = true
				cand.inTuples = tp.inTuples
				score := (eqLen+m)*100 + 80
				if score > bestScore {
					best = cand
					bestScore = score
				}
				continue
			}

			if tp.op == OpEq {
				cand.isPointEq = true
				cand.eqTuple = tp.vals
				score := (eqLen+m)*100 + 95
				if score > bestScore {
					best = cand
					bestScore = score
				}
				continue
			}

			// Range predicate (`>`, `>=`, `<`, `<=`) — also combine any companion opposite bound on the same tuple columns!
			applyRangePred := func(c *matchedCompositeSeekPlan, rp compositeTuplePred) {
				switch rp.op {
				case OpGt, OpGte:
					inc := rp.op == OpGte
					if !c.hasLow {
						c.hasLow = true
						c.lowVals = rp.vals
						c.lowInc = inc
					} else if !forExplain && rp.hasConcrete {
						cmp := compareTupleSQL(rp.vals, c.lowVals)
						if cmp > 0 || (cmp == 0 && !inc) {
							c.lowVals = rp.vals
							c.lowInc = inc
						}
					}
				case OpLt, OpLte:
					inc := rp.op == OpLte
					if !c.hasHigh {
						c.hasHigh = true
						c.highVals = rp.vals
						c.highInc = inc
					} else if !forExplain && rp.hasConcrete {
						cmp := compareTupleSQL(rp.vals, c.highVals)
						if cmp < 0 || (cmp == 0 && !inc) {
							c.highVals = rp.vals
							c.highInc = inc
						}
					}
				}
			}

			applyRangePred(&cand, tp)
			for qIdx, other := range tPreds {
				if qIdx == pIdx || len(other.inTuples) > 0 || other.op == OpEq || len(other.cols) != m {
					continue
				}
				sameCols := true
				for j := 0; j < m; j++ {
					if other.cols[j] != tp.cols[j] || other.isRowIDs[j] != tp.isRowIDs[j] {
						sameCols = false
						break
					}
				}
				if sameCols {
					applyRangePred(&cand, other)
				}
			}

			score := (eqLen+m)*100 + 50
			if cand.hasLow && cand.hasHigh {
				score += 20
			}
			if score > bestScore {
				best = cand
				bestScore = score
			}
		}
	}

	if bestScore < 0 {
		return matchedCompositeSeekPlan{}, false
	}
	return best, true
}

func compositeRangeToBTreeBounds(plan matchedCompositeSeekPlan) (
	hasStart bool, startTuple []Value, startInc bool,
	hasEnd bool, endTuple []Value, endInc bool,
) {
	if plan.mixedDir {
		// On mixed-direction `(a ASC, b DESC)` indexes, seek accurately on the first tuple slot
		// (inclusive) and let `matchesFilter` evaluate exact remaining mixed-direction slots.
		firstDesc := false // if mixedDir, slot 0 direction is checked by caller; keep safe 1-slot inclusive bound:
		_ = firstDesc
	}
	if !plan.allDesc {
		hasStart, startTuple, startInc = plan.hasLow, plan.lowVals, plan.lowInc
		hasEnd, endTuple, endInc = plan.hasHigh, plan.highVals, plan.highInc
	} else {
		hasStart, startTuple, startInc = plan.hasHigh, plan.highVals, plan.highInc
		hasEnd, endTuple, endInc = plan.hasLow, plan.lowVals, plan.lowInc
	}
	if plan.mixedDir {
		if hasStart && len(startTuple) > 1 {
			startTuple = startTuple[:1]
			startInc = true
		}
		if hasEnd && len(endTuple) > 1 {
			endTuple = endTuple[:1]
			endInc = true
		}
	}
	return
}

func (e *Engine) tryExecRowIDCompositeTupleSeek(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	where Expr,
	preds tableIndexPredicates,
	params []NamedParam,
	covSpec *coveringScanSpec,
	forcedIdx *indexSchema,
	matchesFilter func(rowSlice) (bool, error),
) ([]rowSlice, bool, error) {
	tPreds, impossible := e.extractCompositeTuplePreds(ctx, ts, alias, where, params, false)
	if impossible {
		return nil, true, nil
	}
	if len(tPreds) == 0 {
		return nil, false, nil
	}

	candidates := ts.Indexes
	if forcedIdx != nil {
		candidates = []*indexSchema{forcedIdx}
	}

	var bestPlan matchedCompositeSeekPlan
	hasBest := false
	bestCov := false

	for _, idx := range candidates {
		if idx.IsPartial && forcedIdx == nil && !queryImpliesPartialPredicate(ts, alias, where, idx.Where) {
			continue
		}
		keyCap := len(idx.ColIndices) + 1 // +1 for implicit trailing integer rowid!
		desc := make([]bool, keyCap)
		copy(desc, idx.Desc)

		pl, ok := matchCompositeSeekAgainstKeyLayout(
			func(slot int, ci int, isRowID bool) bool {
				return rowIDIndexSlotMatchesCol(ts, idx, slot, ci, isRowID)
			},
			keyCap,
			desc,
			preds.eqByCol,
			nil,
			func(slot int) (int, bool) {
				if slot < len(idx.ColIndices) && (slot >= len(idx.ColExprs) || idx.ColExprs[slot] == nil) {
					return idx.ColIndices[slot], true
				}
				return -1, false
			},
			tPreds,
			false,
		)
		if !ok {
			continue
		}
		pl.idx = idx
		if pl.mixedDir && pl.eqLen < len(desc) && desc[pl.eqLen] {
			pl.allDesc = true
		}
		cov := isCoveringRowIDOrExprIndex(ts, idx, covSpec)
		if !hasBest ||
			(pl.eqLen+pl.tupleLen > bestPlan.eqLen+bestPlan.tupleLen) ||
			(pl.eqLen+pl.tupleLen == bestPlan.eqLen+bestPlan.tupleLen && cov && !bestCov) {
			bestPlan = pl
			hasBest = true
			bestCov = cov
		}
	}

	if !hasBest {
		return nil, false, nil
	}

	// Only supersede scalar index selection if composite seek binds more columns than scalar selection
	// (or forcedIdx was explicitly requested).
	if forcedIdx == nil {
		scalarIdx, scalarPrefix, scalarRange := chooseBestRowIDIndex(ts, preds, alias, where, covSpec)
		scalarBoundCols := len(scalarPrefix)
		if scalarRange != nil {
			scalarBoundCols++
		}
		if scalarIdx != nil && scalarBoundCols >= bestPlan.eqLen+bestPlan.tupleLen {
			return nil, false, nil
		}
	}

	idx := bestPlan.idx
	useCovering := isCoveringRowIDOrExprIndex(ts, idx, covSpec)
	fullDesc := make([]bool, len(idx.ColIndices)+1)
	copy(fullDesc, idx.Desc)

	stopLim := -1
	if covSpec != nil && covSpec.stopLimit >= 0 && len(covSpec.orderBy) > 0 && !bestPlan.isInList {
		if isOrderByCoveredByIndexSchema(ts, alias, covSpec.orderBy, idx, bestPlan.eqLen) {
			stopLim = covSpec.stopLimit
		}
	}
	if stopLim == 0 {
		return nil, true, nil
	}

	emitIndexEntry := func(out *[]rowSlice, entryKeys []Value) (bool, error) {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return false, err
			}
		}
		if len(entryKeys) == 0 {
			return true, nil
		}
		rowid := entryKeys[len(entryKeys)-1].Int64()
		rs, exists, err := e.fetchRowSliceFromRowIDIndexEntry(ts, idx, entryKeys, rowid, useCovering)
		if err != nil || !exists {
			return true, err
		}
		ok, err := matchesFilter(rs)
		if err != nil {
			return false, err
		}
		if ok {
			*out = append(*out, rs)
			if stopLim > 0 && len(*out) >= stopLim {
				return false, nil
			}
		}
		return true, nil
	}

	if bestPlan.isPointEq {
		fullPrefix := make([]Value, 0, bestPlan.eqLen+len(bestPlan.eqTuple))
		fullPrefix = append(fullPrefix, bestPlan.eqPrefix...)
		fullPrefix = append(fullPrefix, bestPlan.eqTuple...)
		var out []rowSlice
		err := e.pager.indexBTreeCompositeTupleRangeScan(
			idx.RootPage,
			fullPrefix,
			false, nil, true,
			false, nil, true,
			false,
			fullDesc,
			false,
			func(entryKeys []Value) (bool, error) {
				return emitIndexEntry(&out, entryKeys)
			},
		)
		return out, true, err
	}

	if bestPlan.isInList {
		// Deduplicate and sort IN tuples in index B-Tree order for locality and duplicate-probe prevention.
		tuples := make([][]Value, len(bestPlan.inTuples))
		copy(tuples, bestPlan.inTuples)
		sort.Slice(tuples, func(i, j int) bool {
			return compareIndexPrefix(tuples[i], tuples[j], fullDesc[bestPlan.eqLen:]) < 0
		})
		var out []rowSlice
		seenRowID := make(map[int64]bool)
		for tIdx, tv := range tuples {
			if tIdx > 0 && compareIndexPrefix(tv, tuples[tIdx-1], fullDesc[bestPlan.eqLen:]) == 0 {
				continue
			}
			fullPrefix := make([]Value, 0, bestPlan.eqLen+len(tv))
			fullPrefix = append(fullPrefix, bestPlan.eqPrefix...)
			fullPrefix = append(fullPrefix, tv...)
			err := e.pager.indexBTreeCompositeTupleRangeScan(
				idx.RootPage,
				fullPrefix,
				false, nil, true,
				false, nil, true,
				false,
				fullDesc,
				false,
				func(entryKeys []Value) (bool, error) {
					if len(entryKeys) == 0 {
						return true, nil
					}
					rowid := entryKeys[len(entryKeys)-1].Int64()
					if seenRowID[rowid] {
						return true, nil
					}
					prevLen := len(out)
					cont, err := emitIndexEntry(&out, entryKeys)
					if len(out) > prevLen {
						seenRowID[rowid] = true
					}
					return cont, err
				},
			)
			if err != nil {
				return nil, true, err
			}
		}
		return out, true, nil
	}

	// Range / BETWEEN composite tuple B-Tree seek!
	if bestPlan.hasLow && bestPlan.hasHigh {
		cmp := compareTupleSQL(bestPlan.lowVals, bestPlan.highVals)
		if cmp > 0 || (cmp == 0 && (!bestPlan.lowInc || !bestPlan.highInc)) {
			return nil, true, nil
		}
	}
	hasStart, startT, startInc, hasEnd, endT, endInc := compositeRangeToBTreeBounds(bestPlan)
	var out []rowSlice
	err := e.pager.indexBTreeCompositeTupleRangeScan(
		idx.RootPage,
		bestPlan.eqPrefix,
		hasStart, startT, startInc,
		hasEnd, endT, endInc,
		true,
		fullDesc,
		bestPlan.allDesc,
		func(entryKeys []Value) (bool, error) {
			return emitIndexEntry(&out, entryKeys)
		},
	)
	return out, true, err
}

func (e *Engine) tryExecWithoutRowIDCompositeTupleSeek(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	where Expr,
	preds tableIndexPredicates,
	params []NamedParam,
	covSpec *coveringScanSpec,
	forcedIdx *indexSchema,
	matchesFilter func(rowSlice) (bool, error),
) ([]rowSlice, bool, error) {
	tPreds, impossible := e.extractCompositeTuplePreds(ctx, ts, alias, where, params, false)
	if impossible {
		return nil, true, nil
	}
	if len(tPreds) == 0 {
		return nil, false, nil
	}

	var bestPlan matchedCompositeSeekPlan
	hasBest := false

	// 1. Check clustered PRIMARY KEY when no explicit secondary index is forced.
	if forcedIdx == nil && len(ts.PKColIndices) >= 2 {
		pl, ok := matchCompositeSeekAgainstKeyLayout(
			func(slot int, ci int, _ bool) bool {
				return slot < len(ts.PKColIndices) && ts.PKColIndices[slot] == ci
			},
			len(ts.PKColIndices),
			ts.PKDesc,
			preds.eqByCol,
			nil,
			func(slot int) (int, bool) {
				if slot < len(ts.PKColIndices) {
					return ts.PKColIndices[slot], true
				}
				return -1, false
			},
			tPreds,
			false,
		)
		if ok {
			pl.usePK = true
			if pl.mixedDir && pl.eqLen < len(ts.PKDesc) && ts.PKDesc[pl.eqLen] {
				pl.allDesc = true
			}
			bestPlan = pl
			hasBest = true
		}
	}

	// 2. Check secondary indexes on WITHOUT ROWID table.
	candidates := ts.Indexes
	if forcedIdx != nil {
		candidates = []*indexSchema{forcedIdx}
	}
	for _, idx := range candidates {
		if idx.IsPartial && forcedIdx == nil && !queryImpliesPartialPredicate(ts, alias, where, idx.Where) {
			continue
		}
		fullCols, fullDesc, _ := withoutRowIDSecondaryLayout(ts, idx)
		pl, ok := matchCompositeSeekAgainstKeyLayout(
			func(slot int, ci int, _ bool) bool {
				if slot < len(idx.ColExprs) && idx.ColExprs[slot] != nil {
					return false
				}
				return slot < len(fullCols) && fullCols[slot] == ci
			},
			len(fullCols),
			fullDesc,
			preds.eqByCol,
			nil,
			func(slot int) (int, bool) {
				if slot < len(fullCols) && (slot >= len(idx.ColExprs) || idx.ColExprs[slot] == nil) {
					return fullCols[slot], true
				}
				return -1, false
			},
			tPreds,
			false,
		)
		if !ok {
			continue
		}
		pl.idx = idx
		if pl.mixedDir && pl.eqLen < len(fullDesc) && fullDesc[pl.eqLen] {
			pl.allDesc = true
		}
		if !hasBest || pl.eqLen+pl.tupleLen > bestPlan.eqLen+bestPlan.tupleLen {
			bestPlan = pl
			hasBest = true
		}
	}

	if !hasBest {
		return nil, false, nil
	}

	stopLim := -1
	if covSpec != nil && covSpec.stopLimit >= 0 && len(covSpec.orderBy) > 0 && !bestPlan.isInList {
		if bestPlan.usePK {
			if isOrderByCoveredByIndex(ts, alias, covSpec.orderBy, ts.PKColIndices, ts.PKDesc, bestPlan.eqLen) {
				stopLim = covSpec.stopLimit
			}
		} else if bestPlan.idx != nil {
			if isOrderByCoveredByIndexSchema(ts, alias, covSpec.orderBy, bestPlan.idx, bestPlan.eqLen) {
				stopLim = covSpec.stopLimit
			}
		}
	}
	if stopLim == 0 {
		return nil, true, nil
	}

	var rootPg uint32
	var fullDesc []bool
	if bestPlan.usePK {
		rootPg = ts.RootPage
		fullDesc = ts.PKDesc
	} else {
		rootPg = bestPlan.idx.RootPage
		_, fullDesc, _ = withoutRowIDSecondaryLayout(ts, bestPlan.idx)
	}

	emitWithoutRowIDEntry := func(out *[]rowSlice, rec []Value) (bool, error) {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return false, err
			}
		}
		var vals []Value
		if bestPlan.usePK {
			vals = decodeClusteredRow(ts, rec)
		} else {
			pkVals := extractPKFromWithoutRowIDSecondaryRecord(ts, bestPlan.idx, rec)
			var exists bool
			var err error
			vals, exists, err = e.pager.clusteredGet(ts.RootPage, ts, pkVals)
			if err != nil || !exists {
				return true, err
			}
		}
		rs := rowSlice{hasRowID: false, values: vals}
		ok, err := matchesFilter(rs)
		if err != nil {
			return false, err
		}
		if ok {
			*out = append(*out, rs)
			if stopLim > 0 && len(*out) >= stopLim {
				return false, nil
			}
		}
		return true, nil
	}

	if bestPlan.isPointEq {
		fullPrefix := append(append([]Value(nil), bestPlan.eqPrefix...), bestPlan.eqTuple...)
		if bestPlan.usePK && len(fullPrefix) == len(ts.PKColIndices) {
			vals, exists, err := e.pager.clusteredGet(ts.RootPage, ts, fullPrefix)
			if err != nil || !exists {
				return nil, true, err
			}
			rs := rowSlice{hasRowID: false, values: vals}
			ok, err := matchesFilter(rs)
			if err != nil || !ok {
				return nil, true, err
			}
			return []rowSlice{rs}, true, nil
		}
		var out []rowSlice
		err := e.pager.indexBTreeCompositeTupleRangeScan(
			rootPg, fullPrefix,
			false, nil, true, false, nil, true,
			false, fullDesc, false,
			func(rec []Value) (bool, error) { return emitWithoutRowIDEntry(&out, rec) },
		)
		return out, true, err
	}

	if bestPlan.isInList {
		var out []rowSlice
		for _, tv := range bestPlan.inTuples {
			fullPrefix := append(append([]Value(nil), bestPlan.eqPrefix...), tv...)
			err := e.pager.indexBTreeCompositeTupleRangeScan(
				rootPg, fullPrefix,
				false, nil, true, false, nil, true,
				false, fullDesc, false,
				func(rec []Value) (bool, error) { return emitWithoutRowIDEntry(&out, rec) },
			)
			if err != nil {
				return nil, true, err
			}
		}
		return out, true, nil
	}

	if bestPlan.hasLow && bestPlan.hasHigh {
		cmp := compareTupleSQL(bestPlan.lowVals, bestPlan.highVals)
		if cmp > 0 || (cmp == 0 && (!bestPlan.lowInc || !bestPlan.highInc)) {
			return nil, true, nil
		}
	}
	hasStart, startT, startInc, hasEnd, endT, endInc := compositeRangeToBTreeBounds(bestPlan)
	var out []rowSlice
	err := e.pager.indexBTreeCompositeTupleRangeScan(
		rootPg,
		bestPlan.eqPrefix,
		hasStart, startT, startInc,
		hasEnd, endT, endInc,
		true,
		fullDesc,
		bestPlan.allDesc,
		func(rec []Value) (bool, error) { return emitWithoutRowIDEntry(&out, rec) },
	)
	return out, true, err
}

func formatCompositeExplainConds(plan matchedCompositeSeekPlan, slotName func(slot int) string) string {
	var conds []string
	for i := 0; i < plan.eqLen; i++ {
		conds = append(conds, slotName(i)+"=?")
	}
	if plan.isPointEq || plan.isInList {
		for j := 0; j < plan.tupleLen; j++ {
			conds = append(conds, slotName(plan.eqLen+j)+"=?")
		}
		return strings.Join(conds, " AND ")
	}
	leadCol := slotName(plan.eqLen)
	if plan.hasLow {
		if plan.lowInc {
			conds = append(conds, leadCol+">=?")
		} else {
			conds = append(conds, leadCol+">?")
		}
	}
	if plan.hasHigh {
		if plan.highInc {
			conds = append(conds, leadCol+"<=?")
		} else {
			conds = append(conds, leadCol+"<?")
		}
	}
	return strings.Join(conds, " AND ")
}

func (e *Engine) tryExplainRowIDCompositeTupleSeek(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	ts *tableSchema,
	alias string,
	where Expr,
	orderBy []OrderByItem,
	canCoverOrder bool,
	params []NamedParam,
	covSpec *coveringScanSpec,
	forcedIdx *indexSchema,
) (bool, bool) {
	tPreds, _ := e.extractCompositeTuplePreds(ctx, ts, alias, where, params, true)
	if len(tPreds) == 0 {
		return false, false
	}
	_, eqCols, rangeCols, eqExprs, rangeExprs := e.extractExplainTablePredicates(ctx, ts, alias, where, params)
	concretePreds := e.extractConcreteConstantPredicates(ctx, ts, alias, where, params)

	candidates := ts.Indexes
	if forcedIdx != nil {
		candidates = []*indexSchema{forcedIdx}
	}

	var bestPlan matchedCompositeSeekPlan
	hasBest := false
	bestCov := false

	for _, idx := range candidates {
		if idx.IsPartial && forcedIdx == nil && !queryImpliesPartialPredicate(ts, alias, where, idx.Where) {
			continue
		}
		keyCap := len(idx.ColIndices) + 1
		desc := make([]bool, keyCap)
		copy(desc, idx.Desc)

		pl, ok := matchCompositeSeekAgainstKeyLayout(
			func(slot int, ci int, isRowID bool) bool {
				return rowIDIndexSlotMatchesCol(ts, idx, slot, ci, isRowID)
			},
			keyCap,
			desc,
			nil,
			eqCols,
			func(slot int) (int, bool) {
				if slot < len(idx.ColIndices) && (slot >= len(idx.ColExprs) || idx.ColExprs[slot] == nil) {
					return idx.ColIndices[slot], true
				}
				return -1, false
			},
			tPreds,
			true,
		)
		if !ok {
			continue
		}
		pl.idx = idx
		cov := isCoveringRowIDIndex(ts, idx, covSpec)
		if !hasBest ||
			(pl.eqLen+pl.tupleLen > bestPlan.eqLen+bestPlan.tupleLen) ||
			(pl.eqLen+pl.tupleLen == bestPlan.eqLen+bestPlan.tupleLen && cov && !bestCov) {
			bestPlan = pl
			hasBest = true
			bestCov = cov
		}
	}

	if !hasBest {
		return false, false
	}

	if forcedIdx == nil {
		scalarIdx, scalarEq, scalarRange := chooseBestExplainRowIDIndexWithStat4(ts, eqCols, rangeCols, eqExprs, rangeExprs, alias, where, covSpec, concretePreds)
		scalarBound := scalarEq
		if scalarRange != nil {
			scalarBound++
		}
		if scalarIdx != nil && scalarBound >= bestPlan.eqLen+bestPlan.tupleLen {
			return false, false
		}
	}

	idx := bestPlan.idx
	tblLabel := formatExplainTableLabel(ts.Name, alias)
	condStr := formatCompositeExplainConds(bestPlan, func(slot int) string {
		return rowIDIndexEffectiveColName(ts, idx, slot)
	})
	if isCoveringRowIDIndex(ts, idx, covSpec) {
		b.add(parentID, fmt.Sprintf("SEARCH %s USING COVERING INDEX %s (%s)", tblLabel, idx.Name, condStr))
	} else {
		b.add(parentID, fmt.Sprintf("SEARCH %s USING INDEX %s (%s)", tblLabel, idx.Name, condStr))
	}
	if bestPlan.isInList {
		return false, true
	}
	eqCovered := bestPlan.eqLen
	if bestPlan.isPointEq {
		eqCovered += bestPlan.tupleLen
	}
	covered := canCoverOrder && isOrderByCoveredByIndexSchema(ts, alias, orderBy, idx, eqCovered)
	return covered, true
}

func (e *Engine) tryExplainWithoutRowIDCompositeTupleSeek(
	ctx context.Context,
	b *explainPlanBuilder,
	parentID int64,
	ts *tableSchema,
	alias string,
	where Expr,
	orderBy []OrderByItem,
	canCoverOrder bool,
	params []NamedParam,
	forcedIdx *indexSchema,
) (bool, bool) {
	tPreds, _ := e.extractCompositeTuplePreds(ctx, ts, alias, where, params, true)
	if len(tPreds) == 0 {
		return false, false
	}
	_, eqCols, _, _, _ := e.extractExplainTablePredicates(ctx, ts, alias, where, params)

	var bestPlan matchedCompositeSeekPlan
	hasBest := false

	if forcedIdx == nil && len(ts.PKColIndices) >= 2 {
		pl, ok := matchCompositeSeekAgainstKeyLayout(
			func(slot int, ci int, _ bool) bool {
				return slot < len(ts.PKColIndices) && ts.PKColIndices[slot] == ci
			},
			len(ts.PKColIndices),
			ts.PKDesc,
			nil,
			eqCols,
			func(slot int) (int, bool) {
				if slot < len(ts.PKColIndices) {
					return ts.PKColIndices[slot], true
				}
				return -1, false
			},
			tPreds,
			true,
		)
		if ok {
			pl.usePK = true
			bestPlan = pl
			hasBest = true
		}
	}

	candidates := ts.Indexes
	if forcedIdx != nil {
		candidates = []*indexSchema{forcedIdx}
	}
	for _, idx := range candidates {
		if idx.IsPartial && forcedIdx == nil && !queryImpliesPartialPredicate(ts, alias, where, idx.Where) {
			continue
		}
		fullCols, fullDesc, _ := withoutRowIDSecondaryLayout(ts, idx)
		pl, ok := matchCompositeSeekAgainstKeyLayout(
			func(slot int, ci int, _ bool) bool {
				if slot < len(idx.ColExprs) && idx.ColExprs[slot] != nil {
					return false
				}
				return slot < len(fullCols) && fullCols[slot] == ci
			},
			len(fullCols),
			fullDesc,
			nil,
			eqCols,
			func(slot int) (int, bool) {
				if slot < len(fullCols) && (slot >= len(idx.ColExprs) || idx.ColExprs[slot] == nil) {
					return fullCols[slot], true
				}
				return -1, false
			},
			tPreds,
			true,
		)
		if !ok {
			continue
		}
		pl.idx = idx
		if !hasBest || pl.eqLen+pl.tupleLen > bestPlan.eqLen+bestPlan.tupleLen {
			bestPlan = pl
			hasBest = true
		}
	}

	if !hasBest {
		return false, false
	}

	tblLabel := formatExplainTableLabel(ts.Name, alias)
	if bestPlan.usePK {
		condStr := formatCompositeExplainConds(bestPlan, func(slot int) string {
			return ts.Columns[ts.PKColIndices[slot]].Name
		})
		b.add(parentID, fmt.Sprintf("SEARCH %s USING PRIMARY KEY (%s)", tblLabel, condStr))
		if bestPlan.isInList {
			return false, true
		}
		eqCov := bestPlan.eqLen
		if bestPlan.isPointEq {
			eqCov += bestPlan.tupleLen
		}
		if eqCov >= len(ts.PKColIndices) {
			return canCoverOrder, true
		}
		return canCoverOrder && isOrderByCoveredByIndex(ts, alias, orderBy, ts.PKColIndices, ts.PKDesc, eqCov), true
	}

	idx := bestPlan.idx
	fullCols, _, _ := withoutRowIDSecondaryLayout(ts, idx)
	condStr := formatCompositeExplainConds(bestPlan, func(slot int) string {
		if slot < len(idx.ColIndices) {
			return formatExplainIndexSlotName(ts, idx, slot)
		}
		if slot < len(fullCols) && fullCols[slot] >= 0 && fullCols[slot] < len(ts.Columns) {
			return ts.Columns[fullCols[slot]].Name
		}
		return "<pk>"
	})
	b.add(parentID, fmt.Sprintf("SEARCH %s USING INDEX %s (%s)", tblLabel, idx.Name, condStr))
	if bestPlan.isInList {
		return false, true
	}
	eqCov := bestPlan.eqLen
	if bestPlan.isPointEq {
		eqCov += bestPlan.tupleLen
	}
	return canCoverOrder && isOrderByCoveredByIndexSchema(ts, alias, orderBy, idx, eqCov), true
}
