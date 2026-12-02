package sqlite

import (
	"context"
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
)

// ============================================================================
// WITHOUT ROWID Clustered Record & Secondary Index Layout (SQLite 3 Format)
// ============================================================================

// encodeClusteredRow builds the SQLite 3 WITHOUT ROWID clustered record:
// [pk_0, ..., pk_{K-1}, nonpk_0, ..., nonpk_{M-1}].
func encodeClusteredRow(ts *tableSchema, logicalVals []Value) []Value {
	out := make([]Value, len(ts.ClusteredToLogical))
	for cSlot, lIdx := range ts.ClusteredToLogical {
		if lIdx < len(logicalVals) {
			out[cSlot] = logicalVals[lIdx]
		} else {
			out[cSlot] = NullValue()
		}
	}
	return out
}

// decodeClusteredRow converts a clustered WITHOUT ROWID B-Tree record back into
// logical table column declaration order (0..len(ts.Columns)-1).
func decodeClusteredRow(ts *tableSchema, clustered []Value) []Value {
	out := make([]Value, len(ts.Columns))
	for cSlot, lIdx := range ts.ClusteredToLogical {
		if cSlot < len(clustered) {
			out[lIdx] = clustered[cSlot]
		} else if ts.Columns[lIdx].HasLiteralDefault {
			out[lIdx] = ts.Columns[lIdx].DefaultVal
		} else {
			out[lIdx] = NullValue()
		}
	}
	if ts.HasVirtualGenerated {
		_ = evalVirtualGeneratedColumns(ts, 0, false, out)
	}
	return out
}

func extractPKValues(ts *tableSchema, logicalVals []Value) []Value {
	pk := make([]Value, len(ts.PKColIndices))
	for i, ci := range ts.PKColIndices {
		if ci < len(logicalVals) {
			pk[i] = logicalVals[ci]
		} else {
			pk[i] = NullValue()
		}
	}
	return pk
}

func extractPKFromClustered(ts *tableSchema, clustered []Value) []Value {
	k := len(ts.PKColIndices)
	pk := make([]Value, k)
	for i := 0; i < k && i < len(clustered); i++ {
		pk[i] = clustered[i]
	}
	return pk
}

func equalPKTuples(a, b []Value) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if CompareValues(a[i], b[i]) != 0 {
			return false
		}
	}
	return true
}

// withoutRowIDSecondaryLayout computes the exact SQLite 3 secondary index column layout
// on a WITHOUT ROWID table:
//   - Leading M columns: idx.ColIndices[0..M-1] with sort directions idx.Desc[0..M-1]
//   - Trailing columns: any PK column in ts.PKColIndices not already present in idx.ColIndices,
//     with sort direction false (ASC) for sqlite_autoindex_* and ts.PKDesc[j] for explicit CREATE INDEX.
func withoutRowIDSecondaryLayout(ts *tableSchema, idx *indexSchema) (extraPKCols []int, fullDesc []bool, pkSlotInRec []int) {
	m := len(idx.ColIndices)
	k := len(ts.PKColIndices)
	fullDesc = make([]bool, 0, m+k)
	fullDesc = append(fullDesc, idx.Desc...)
	pkSlotInRec = make([]int, k)

	for j, pkCol := range ts.PKColIndices {
		existingSlot := -1
		for pos, ic := range idx.ColIndices {
			if ic == pkCol {
				existingSlot = pos
				break
			}
		}
		if existingSlot >= 0 {
			pkSlotInRec[j] = existingSlot
		} else {
			pkSlotInRec[j] = m + len(extraPKCols)
			extraPKCols = append(extraPKCols, pkCol)
			if idx.AutoIndex {
				fullDesc = append(fullDesc, false)
			} else if j < len(ts.PKDesc) {
				fullDesc = append(fullDesc, ts.PKDesc[j])
			} else {
				fullDesc = append(fullDesc, false)
			}
		}
	}
	return extraPKCols, fullDesc, pkSlotInRec
}

func buildWithoutRowIDSecondaryRecord(ts *tableSchema, idx *indexSchema, logicalVals []Value) ([]Value, []bool, error) {
	extraPKCols, fullDesc, _ := withoutRowIDSecondaryLayout(ts, idx)
	keyCols, err := evalIndexKeyCols(ts, idx, 0, false, logicalVals)
	if err != nil {
		return nil, nil, err
	}
	m := len(keyCols)
	rec := make([]Value, m+len(extraPKCols))
	copy(rec, keyCols)
	for i, pkCol := range extraPKCols {
		if pkCol >= 0 && pkCol < len(logicalVals) {
			rec[m+i] = logicalVals[pkCol]
		} else {
			rec[m+i] = NullValue()
		}
	}
	return rec, fullDesc, nil
}

func extractPKFromWithoutRowIDSecondaryRecord(ts *tableSchema, idx *indexSchema, rec []Value) []Value {
	_, _, pkSlotInRec := withoutRowIDSecondaryLayout(ts, idx)
	pk := make([]Value, len(pkSlotInRec))
	for j, slot := range pkSlotInRec {
		if slot >= 0 && slot < len(rec) {
			pk[j] = rec[slot]
		} else {
			pk[j] = NullValue()
		}
	}
	return pk
}

func withoutRowIDSecondaryInsert(p *pager, ts *tableSchema, idx *indexSchema, logicalVals []Value) error {
	matched, err := indexRowMatchesWhere(ts, idx, 0, false, logicalVals)
	if err != nil {
		return err
	}
	if !matched {
		return nil
	}
	keyCols, err := evalIndexKeyCols(ts, idx, 0, false, logicalVals)
	if err != nil {
		return err
	}
	curPK := extractPKValues(ts, logicalVals)
	if idx.Unique && len(keyCols) > 0 {
		allNonNull := true
		for _, kv := range keyCols {
			if kv.IsNull() {
				allNonNull = false
				break
			}
		}
		if allNonNull {
			var conflict bool
			err := p.indexLookupEqual(idx.RootPage, keyCols, idx.Desc, func(entryKeys []Value, _ int64) (bool, error) {
				existingPK := extractPKFromWithoutRowIDSecondaryRecord(ts, idx, entryKeys)
				if !equalPKTuples(existingPK, curPK) {
					conflict = true
					return false, nil
				}
				return true, nil
			})
			if err != nil {
				return err
			}
			if conflict {
				return fmt.Errorf("%w: UNIQUE constraint failed: %s", ErrConstraint, idx.Name)
			}
		}
	}

	fullRec, fullDesc, err := buildWithoutRowIDSecondaryRecord(ts, idx, logicalVals)
	if err != nil {
		return err
	}
	return p.insertIndexKeyCount(idx.RootPage, fullRec, len(fullRec), fullDesc)
}

func withoutRowIDSecondaryDelete(p *pager, ts *tableSchema, idx *indexSchema, logicalVals []Value) error {
	matched, err := indexRowMatchesWhere(ts, idx, 0, false, logicalVals)
	if err != nil {
		return err
	}
	if !matched {
		return nil
	}
	fullRec, fullDesc, err := buildWithoutRowIDSecondaryRecord(ts, idx, logicalVals)
	if err != nil {
		return err
	}
	_, err = p.deleteIndexKeyCount(idx.RootPage, fullRec, len(fullRec), fullDesc)
	return err
}

// ============================================================================
// Generalized Key-Count Index B-Tree Operations (0x0a Leaf, 0x02 Interior)
// ============================================================================

func compareIndexKeyCount(a, b []Value, keyCount int, desc []bool) int {
	limit := keyCount
	if len(a) < limit {
		limit = len(a)
	}
	if len(b) < limit {
		limit = len(b)
	}
	for i := 0; i < limit; i++ {
		cmp := CompareValues(a[i], b[i])
		if cmp != 0 {
			if i < len(desc) && desc[i] {
				return -cmp
			}
			return cmp
		}
	}
	return 0
}

func (p *pager) insertIndexKeyCount(rootPg uint32, fullKeys []Value, keyCount int, desc []bool) error {
	cell, err := p.buildIndexCell(fullKeys)
	if err != nil {
		return err
	}
	_, _, err = p.insertIndexNodeKeyCount(rootPg, true, cell, keyCount, desc)
	return err
}

func (p *pager) insertIndexNodeKeyCount(pgno uint32, isRoot bool, newCell indexCell, keyCount int, desc []bool) ([]uint32, []indexCell, error) {
	pg, err := p.parseBTreePage(pgno, true)
	if err != nil {
		return nil, nil, err
	}

	switch pg.pageType {
	case PageTypeLeafIndex:
		cells := pg.indexLeaf
		idx := sort.Search(len(cells), func(i int) bool {
			return compareIndexKeyCount(cells[i].keys, newCell.keys, keyCount, desc) >= 0
		})
		if idx < len(cells) && compareIndexKeyCount(cells[idx].keys, newCell.keys, keyCount, desc) == 0 {
			if cells[idx].overflowPage != 0 {
				if err := p.freeOverflowChain(cells[idx].overflowPage); err != nil {
					return nil, nil, err
				}
			}
			cells[idx] = newCell
		} else {
			cells = append(cells, indexCell{})
			copy(cells[idx+1:], cells[idx:])
			cells[idx] = newCell
		}

		raws := make([][]byte, len(cells))
		for i := range cells {
			raws[i] = cells[i].rawPayload
		}
		if p.rawCellsFit(pgno, PageTypeLeafIndex, raws) {
			if err := p.writeRawCellsPage(pgno, PageTypeLeafIndex, 0, raws); err != nil {
				return nil, nil, err
			}
			return nil, nil, nil
		}

		mid := len(cells) / 2
		prom := cells[mid]
		leftRaws := raws[:mid]
		rightRaws := raws[mid+1:]

		if isRoot {
			leftPg, err := p.allocPage()
			if err != nil {
				return nil, nil, err
			}
			rightPg, err := p.allocPage()
			if err != nil {
				return nil, nil, err
			}
			if err := p.writeRawCellsPage(leftPg, PageTypeLeafIndex, 0, leftRaws); err != nil {
				return nil, nil, err
			}
			if err := p.writeRawCellsPage(rightPg, PageTypeLeafIndex, 0, rightRaws); err != nil {
				return nil, nil, err
			}
			ic := buildIndexInteriorCell(leftPg, prom)
			if err := p.writeRawCellsPage(pgno, PageTypeInteriorIndex, rightPg, [][]byte{ic.raw}); err != nil {
				return nil, nil, err
			}
			return nil, nil, nil
		}

		rightPg, err := p.allocPage()
		if err != nil {
			return nil, nil, err
		}
		if err := p.writeRawCellsPage(pgno, PageTypeLeafIndex, 0, leftRaws); err != nil {
			return nil, nil, err
		}
		if err := p.writeRawCellsPage(rightPg, PageTypeLeafIndex, 0, rightRaws); err != nil {
			return nil, nil, err
		}
		return []uint32{pgno, rightPg}, []indexCell{prom}, nil

	case PageTypeInteriorIndex:
		icells := pg.indexInterior
		slot := sort.Search(len(icells), func(i int) bool {
			return compareIndexKeyCount(newCell.keys, icells[i].entry.keys, keyCount, desc) <= 0
		})
		if slot < len(icells) && compareIndexKeyCount(newCell.keys, icells[slot].entry.keys, keyCount, desc) == 0 {
			if icells[slot].entry.overflowPage != 0 {
				if err := p.freeOverflowChain(icells[slot].entry.overflowPage); err != nil {
					return nil, nil, err
				}
			}
			icells[slot] = buildIndexInteriorCell(icells[slot].leftChild, newCell)
			raws := make([][]byte, len(icells))
			for i := range icells {
				raws[i] = icells[i].raw
			}
			if p.rawCellsFit(pgno, PageTypeInteriorIndex, raws) {
				return nil, nil, p.writeRawCellsPage(pgno, PageTypeInteriorIndex, pg.rightChild, raws)
			}
		} else {
			childPg := pg.rightChild
			if slot < len(icells) {
				childPg = icells[slot].leftChild
			}
			subPages, subProms, err := p.insertIndexNodeKeyCount(childPg, false, newCell, keyCount, desc)
			if err != nil || len(subPages) == 0 {
				return nil, nil, err
			}

			oldChildren := make([]uint32, len(icells)+1)
			oldEntries := make([]indexCell, len(icells))
			for i, c := range icells {
				oldChildren[i] = c.leftChild
				oldEntries[i] = c.entry
			}
			oldChildren[len(icells)] = pg.rightChild

			newChildren := make([]uint32, 0, len(oldChildren)+len(subPages)-1)
			newChildren = append(newChildren, oldChildren[:slot]...)
			newChildren = append(newChildren, subPages...)
			newChildren = append(newChildren, oldChildren[slot+1:]...)

			newEntries := make([]indexCell, 0, len(oldEntries)+len(subProms))
			newEntries = append(newEntries, oldEntries[:slot]...)
			newEntries = append(newEntries, subProms...)
			newEntries = append(newEntries, oldEntries[slot:]...)

			icells = make([]indexInteriorCell, len(newEntries))
			for i := range newEntries {
				icells[i] = buildIndexInteriorCell(newChildren[i], newEntries[i])
			}
			pg.rightChild = newChildren[len(newChildren)-1]
		}

		raws := make([][]byte, len(icells))
		for i := range icells {
			raws[i] = icells[i].raw
		}
		if p.rawCellsFit(pgno, PageTypeInteriorIndex, raws) {
			return nil, nil, p.writeRawCellsPage(pgno, PageTypeInteriorIndex, pg.rightChild, raws)
		}

		mid := len(icells) / 2
		prom := icells[mid].entry
		leftRaws := raws[:mid]
		leftRight := icells[mid].leftChild
		rightRaws := raws[mid+1:]
		rightRight := pg.rightChild

		if isRoot {
			leftPg, err := p.allocPage()
			if err != nil {
				return nil, nil, err
			}
			rightPg, err := p.allocPage()
			if err != nil {
				return nil, nil, err
			}
			if err := p.writeRawCellsPage(leftPg, PageTypeInteriorIndex, leftRight, leftRaws); err != nil {
				return nil, nil, err
			}
			if err := p.writeRawCellsPage(rightPg, PageTypeInteriorIndex, rightRight, rightRaws); err != nil {
				return nil, nil, err
			}
			rc := buildIndexInteriorCell(leftPg, prom)
			return nil, nil, p.writeRawCellsPage(pgno, PageTypeInteriorIndex, rightPg, [][]byte{rc.raw})
		}

		rightPg, err := p.allocPage()
		if err != nil {
			return nil, nil, err
		}
		if err := p.writeRawCellsPage(pgno, PageTypeInteriorIndex, leftRight, leftRaws); err != nil {
			return nil, nil, err
		}
		if err := p.writeRawCellsPage(rightPg, PageTypeInteriorIndex, rightRight, rightRaws); err != nil {
			return nil, nil, err
		}
		return []uint32{pgno, rightPg}, []indexCell{prom}, nil

	default:
		return nil, nil, fmt.Errorf("%w: unexpected page type 0x%02x in clustered/index insert", ErrCorruptPage, pg.pageType)
	}
}

func (p *pager) deleteIndexKeyCount(rootPg uint32, target []Value, keyCount int, desc []bool) (bool, error) {
	deleted, _, _, err := p.deleteIndexNodeKeyCount(rootPg, true, target, keyCount, desc)
	return deleted, err
}

func (p *pager) deleteIndexNodeKeyCount(pgno uint32, isRoot bool, target []Value, keyCount int, desc []bool) (deleted bool, empty bool, replacementPg uint32, err error) {
	pg, err := p.parseBTreePage(pgno, true)
	if err != nil {
		return false, false, 0, err
	}

	switch pg.pageType {
	case PageTypeLeafIndex:
		cells := pg.indexLeaf
		idx := sort.Search(len(cells), func(i int) bool {
			return compareIndexKeyCount(cells[i].keys, target, keyCount, desc) >= 0
		})
		if idx >= len(cells) || compareIndexKeyCount(cells[idx].keys, target, keyCount, desc) != 0 {
			return false, false, 0, nil
		}
		if cells[idx].overflowPage != 0 {
			if err := p.freeOverflowChain(cells[idx].overflowPage); err != nil {
				return false, false, 0, err
			}
		}
		cells = append(cells[:idx], cells[idx+1:]...)
		if len(cells) == 0 {
			if isRoot {
				return true, false, 0, p.writeRawCellsPage(pgno, PageTypeLeafIndex, 0, nil)
			}
			return true, true, 0, nil
		}
		raws := make([][]byte, len(cells))
		for i := range cells {
			raws[i] = cells[i].rawPayload
		}
		return true, false, 0, p.writeRawCellsPage(pgno, PageTypeLeafIndex, 0, raws)

	case PageTypeInteriorIndex:
		icells := pg.indexInterior
		slot := sort.Search(len(icells), func(i int) bool {
			return compareIndexKeyCount(target, icells[i].entry.keys, keyCount, desc) <= 0
		})
		if slot < len(icells) && compareIndexKeyCount(target, icells[slot].entry.keys, keyCount, desc) == 0 {
			if icells[slot].entry.overflowPage != 0 {
				if err := p.freeOverflowChain(icells[slot].entry.overflowPage); err != nil {
					return false, false, 0, err
				}
			}
			pred, childEmpty, repPg, err := p.popMaxIndexEntry(icells[slot].leftChild)
			if err != nil {
				return false, false, 0, err
			}
			pg.indexInterior[slot] = buildIndexInteriorCell(icells[slot].leftChild, pred)
			var outRep uint32
			if err := p.rebalanceIndexInteriorAfterDelete(pgno, isRoot, pg, slot, childEmpty, repPg, descDummy{}, &outRep); err != nil {
				return false, false, 0, err
			}
			return true, false, outRep, nil
		}

		childPg := pg.rightChild
		if slot < len(icells) {
			childPg = icells[slot].leftChild
		}
		del, childEmpty, repPg, err := p.deleteIndexNodeKeyCount(childPg, false, target, keyCount, desc)
		if err != nil || !del {
			return false, false, 0, err
		}
		var outRep uint32
		if err := p.rebalanceIndexInteriorAfterDelete(pgno, isRoot, pg, slot, childEmpty, repPg, descDummy{}, &outRep); err != nil {
			return false, false, 0, err
		}
		return true, false, outRep, nil

	default:
		return false, false, 0, fmt.Errorf("%w: unexpected page type 0x%02x in clustered/index delete", ErrCorruptPage, pg.pageType)
	}
}

// indexBTreeScan traverses an Index B-Tree (0x0a/0x02) in key order.
func (p *pager) indexBTreeScan(rootPg uint32, fn func(keys []Value) (bool, error)) error {
	visited := make(map[uint32]bool)
	var walk func(pgno uint32) (bool, error)
	walk = func(pgno uint32) (bool, error) {
		if visited[pgno] {
			return false, fmt.Errorf("%w: cycle in index b-tree at page %d", ErrCorruptPage, pgno)
		}
		visited[pgno] = true
		pg, err := p.parseBTreePage(pgno, true)
		if err != nil {
			return false, err
		}
		switch pg.pageType {
		case PageTypeLeafIndex:
			for _, ic := range pg.indexLeaf {
				cont, err := fn(ic.keys)
				if err != nil || !cont {
					return false, err
				}
			}
			return true, nil
		case PageTypeInteriorIndex:
			for _, ic := range pg.indexInterior {
				cont, err := walk(ic.leftChild)
				if err != nil || !cont {
					return false, err
				}
				cont, err = fn(ic.entry.keys)
				if err != nil || !cont {
					return false, err
				}
			}
			return walk(pg.rightChild)
		default:
			return false, fmt.Errorf("%w: unexpected page type 0x%02x in index scan", ErrCorruptPage, pg.pageType)
		}
	}
	_, err := walk(rootPg)
	return err
}

func (p *pager) clusteredCount(rootPg uint32) (int64, error) {
	var cnt int64
	err := p.indexBTreeScan(rootPg, func(_ []Value) (bool, error) {
		cnt++
		return true, nil
	})
	return cnt, err
}

func (p *pager) clusteredScan(rootPg uint32, ts *tableSchema, fn func(pkVals []Value, logicalVals []Value) (bool, error)) error {
	return p.indexBTreeScan(rootPg, func(clustered []Value) (bool, error) {
		pk := extractPKFromClustered(ts, clustered)
		logical := decodeClusteredRow(ts, clustered)
		return fn(pk, logical)
	})
}

func (p *pager) clusteredGet(rootPg uint32, ts *tableSchema, pkVals []Value) ([]Value, bool, error) {
	k := len(ts.PKColIndices)
	visited := make(map[uint32]bool)
	cur := rootPg
	for {
		if visited[cur] {
			return nil, false, fmt.Errorf("%w: cycle in clustered b-tree at page %d", ErrCorruptPage, cur)
		}
		visited[cur] = true
		pg, err := p.parseBTreePage(cur, true)
		if err != nil {
			return nil, false, err
		}
		switch pg.pageType {
		case PageTypeLeafIndex:
			idx := sort.Search(len(pg.indexLeaf), func(i int) bool {
				return compareIndexKeyCount(pg.indexLeaf[i].keys, pkVals, k, ts.PKDesc) >= 0
			})
			if idx < len(pg.indexLeaf) && compareIndexKeyCount(pg.indexLeaf[idx].keys, pkVals, k, ts.PKDesc) == 0 {
				return decodeClusteredRow(ts, pg.indexLeaf[idx].keys), true, nil
			}
			return nil, false, nil

		case PageTypeInteriorIndex:
			slot := sort.Search(len(pg.indexInterior), func(i int) bool {
				return compareIndexKeyCount(pkVals, pg.indexInterior[i].entry.keys, k, ts.PKDesc) <= 0
			})
			if slot < len(pg.indexInterior) && compareIndexKeyCount(pkVals, pg.indexInterior[slot].entry.keys, k, ts.PKDesc) == 0 {
				return decodeClusteredRow(ts, pg.indexInterior[slot].entry.keys), true, nil
			}
			if slot < len(pg.indexInterior) {
				cur = pg.indexInterior[slot].leftChild
			} else {
				cur = pg.rightChild
			}

		default:
			return nil, false, fmt.Errorf("%w: unexpected page type 0x%02x in clustered get", ErrCorruptPage, pg.pageType)
		}
	}
}

func (p *pager) clusteredExists(rootPg uint32, ts *tableSchema, pkVals []Value) (bool, error) {
	_, ok, err := p.clusteredGet(rootPg, ts, pkVals)
	return ok, err
}

// indexBTreeRangeScanRowIDs performs a zero-cell-allocation O(log N + K) prefix + range scan
// on a rowid secondary Index B-Tree, extracting only trailing rowids for matching entries.
func (p *pager) indexBTreeRangeScanRowIDs(
	rootPg uint32,
	eqPrefix []Value,
	hasStart bool,
	startVal Value,
	startInc bool,
	hasEnd bool,
	endVal Value,
	endInc bool,
	skipNullRangeCol bool,
	desc []bool,
	fn func(rowid int64) (bool, error),
) error {
	usable := p.usableSize()
	var visited btreeVisitedSet
	var walk func(pgno uint32) (bool, error)
	walk = func(pgno uint32) (bool, error) {
		if !visited.add(pgno) {
			return false, fmt.Errorf("%w: cycle in index range scan at page %d", ErrCorruptPage, pgno)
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
		ptrEnd := ptrStart + ncells*2
		if ptrEnd > usable || ptrEnd > cstart {
			return false, fmt.Errorf("%w: page %d cell pointer array (%d..%d) overlaps content start %d",
				ErrCorruptPage, pgno, ptrStart, ptrEnd, cstart)
		}

		switch pageType {
		case PageTypeLeafIndex:
			for i := 0; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				if off < cstart || off >= usable {
					return false, fmt.Errorf("%w: page %d index cell %d offset %d out of bounds", ErrCorruptPage, pgno, i, off)
				}
			}
			lo, hi := 0, ncells
			for lo < hi {
				mid := int(uint(lo+hi) >> 1)
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*mid : ptrStart+2*mid+2]))
				rec, rErr := p.rawIndexCellPayload(buf, off, usable)
				if rErr != nil {
					return false, rErr
				}
				cmp, cErr := compareRawRecordRangeStart(rec, eqPrefix, hasStart, startVal, startInc, skipNullRangeCol, desc)
				if cErr != nil {
					return false, cErr
				}
				if cmp >= 0 {
					hi = mid
				} else {
					lo = mid + 1
				}
			}
			for i := lo; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				rec, rErr := p.rawIndexCellPayload(buf, off, usable)
				if rErr != nil {
					return false, rErr
				}
				past, skipN, eErr := evalRawRecordRangeEnd(rec, eqPrefix, hasEnd, endVal, endInc, skipNullRangeCol, desc)
				if eErr != nil {
					return false, eErr
				}
				if past {
					return false, nil
				}
				if skipN {
					continue
				}
				rowid, idErr := extractRawRecordLastInt64(rec)
				if idErr != nil {
					return false, idErr
				}
				cont, err := fn(rowid)
				if err != nil || !cont {
					return false, err
				}
			}
			return true, nil

		case PageTypeInteriorIndex:
			rightChild := binary.BigEndian.Uint32(buf[hdrOff+8 : hdrOff+12])
			for i := 0; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				if off < cstart || off+4 >= usable {
					return false, fmt.Errorf("%w: page %d interior index cell %d offset %d out of bounds", ErrCorruptPage, pgno, i, off)
				}
			}
			lo, hi := 0, ncells
			for lo < hi {
				mid := int(uint(lo+hi) >> 1)
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*mid : ptrStart+2*mid+2]))
				rec, rErr := p.rawIndexCellPayload(buf, off+4, usable)
				if rErr != nil {
					return false, rErr
				}
				cmp, cErr := compareRawRecordRangeStart(rec, eqPrefix, hasStart, startVal, startInc, skipNullRangeCol, desc)
				if cErr != nil {
					return false, cErr
				}
				if cmp >= 0 {
					hi = mid
				} else {
					lo = mid + 1
				}
			}
			for i := lo; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				leftChild := binary.BigEndian.Uint32(buf[off : off+4])
				cont, err := walk(leftChild)
				if err != nil || !cont {
					return false, err
				}
				rec, rErr := p.rawIndexCellPayload(buf, off+4, usable)
				if rErr != nil {
					return false, rErr
				}
				past, skipN, eErr := evalRawRecordRangeEnd(rec, eqPrefix, hasEnd, endVal, endInc, skipNullRangeCol, desc)
				if eErr != nil {
					return false, eErr
				}
				if past {
					return false, nil
				}
				if !skipN {
					rowid, idErr := extractRawRecordLastInt64(rec)
					if idErr != nil {
						return false, idErr
					}
					cont, err = fn(rowid)
					if err != nil || !cont {
						return false, err
					}
				}
			}
			return walk(rightChild)

		default:
			return false, fmt.Errorf("%w: unexpected page type 0x%02x in index range scan", ErrCorruptPage, pageType)
		}
	}

	_, err := walk(rootPg)
	return err
}

// indexBTreeRangeScan performs an O(log N + K) prefix + range scan on an Index B-Tree.
// eqPrefix constrains columns 0..len(eqPrefix)-1 to exact equality, while optional
// startVal / endVal constrain column k = len(eqPrefix) in B-Tree sort order (respecting desc[k]).
func (p *pager) indexBTreeRangeScan(
	rootPg uint32,
	eqPrefix []Value,
	hasStart bool,
	startVal Value,
	startInc bool,
	hasEnd bool,
	endVal Value,
	endInc bool,
	skipNullRangeCol bool,
	desc []bool,
	fn func(keys []Value) (bool, error),
) error {
	usable := p.usableSize()
	var visited btreeVisitedSet
	var walk func(pgno uint32) (bool, error)
	walk = func(pgno uint32) (bool, error) {
		if !visited.add(pgno) {
			return false, fmt.Errorf("%w: cycle in index range scan at page %d", ErrCorruptPage, pgno)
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
		ptrEnd := ptrStart + ncells*2
		if ptrEnd > usable || ptrEnd > cstart {
			return false, fmt.Errorf("%w: page %d cell pointer array (%d..%d) overlaps content start %d",
				ErrCorruptPage, pgno, ptrStart, ptrEnd, cstart)
		}

		switch pageType {
		case PageTypeLeafIndex:
			for i := 0; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				if off < cstart || off >= usable {
					return false, fmt.Errorf("%w: page %d index cell %d offset %d out of bounds", ErrCorruptPage, pgno, i, off)
				}
			}
			lo, hi := 0, ncells
			for lo < hi {
				mid := int(uint(lo+hi) >> 1)
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*mid : ptrStart+2*mid+2]))
				rec, rErr := p.rawIndexCellPayload(buf, off, usable)
				if rErr != nil {
					return false, rErr
				}
				cmp, cErr := compareRawRecordRangeStart(rec, eqPrefix, hasStart, startVal, startInc, skipNullRangeCol, desc)
				if cErr != nil {
					return false, cErr
				}
				if cmp >= 0 {
					hi = mid
				} else {
					lo = mid + 1
				}
			}
			for i := lo; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				rec, rErr := p.rawIndexCellPayload(buf, off, usable)
				if rErr != nil {
					return false, rErr
				}
				past, skipN, eErr := evalRawRecordRangeEnd(rec, eqPrefix, hasEnd, endVal, endInc, skipNullRangeCol, desc)
				if eErr != nil {
					return false, eErr
				}
				if past {
					return false, nil
				}
				if skipN {
					continue
				}
				keys, dErr := DecodeRecord(rec)
				if dErr != nil {
					return false, dErr
				}
				cont, err := fn(keys)
				if err != nil || !cont {
					return false, err
				}
			}
			return true, nil

		case PageTypeInteriorIndex:
			rightChild := binary.BigEndian.Uint32(buf[hdrOff+8 : hdrOff+12])
			for i := 0; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				if off < cstart || off+4 >= usable {
					return false, fmt.Errorf("%w: page %d interior index cell %d offset %d out of bounds", ErrCorruptPage, pgno, i, off)
				}
			}
			lo, hi := 0, ncells
			for lo < hi {
				mid := int(uint(lo+hi) >> 1)
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*mid : ptrStart+2*mid+2]))
				rec, rErr := p.rawIndexCellPayload(buf, off+4, usable)
				if rErr != nil {
					return false, rErr
				}
				cmp, cErr := compareRawRecordRangeStart(rec, eqPrefix, hasStart, startVal, startInc, skipNullRangeCol, desc)
				if cErr != nil {
					return false, cErr
				}
				if cmp >= 0 {
					hi = mid
				} else {
					lo = mid + 1
				}
			}
			for i := lo; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				leftChild := binary.BigEndian.Uint32(buf[off : off+4])
				cont, err := walk(leftChild)
				if err != nil || !cont {
					return false, err
				}
				rec, rErr := p.rawIndexCellPayload(buf, off+4, usable)
				if rErr != nil {
					return false, rErr
				}
				past, skipN, eErr := evalRawRecordRangeEnd(rec, eqPrefix, hasEnd, endVal, endInc, skipNullRangeCol, desc)
				if eErr != nil {
					return false, eErr
				}
				if past {
					return false, nil
				}
				if !skipN {
					keys, dErr := DecodeRecord(rec)
					if dErr != nil {
						return false, dErr
					}
					cont, err = fn(keys)
					if err != nil || !cont {
						return false, err
					}
				}
			}
			return walk(rightChild)

		default:
			return false, fmt.Errorf("%w: unexpected page type 0x%02x in index range scan", ErrCorruptPage, pageType)
		}
	}

	_, err := walk(rootPg)
	return err
}

// resetBTreeKeepRoot releases all descendant and overflow pages of rootPg while keeping
// rootPg itself allocated and re-initializing it as an empty leaf page of rootType.
func (p *pager) resetBTreeKeepRoot(rootPg uint32, rootType byte) error {
	pg, err := p.parseBTreePage(rootPg, false)
	if err != nil {
		return err
	}
	switch pg.pageType {
	case PageTypeLeafTable:
		for _, c := range pg.tableLeaf {
			if c.overflowPage != 0 {
				if err := p.freeOverflowChain(c.overflowPage); err != nil {
					return err
				}
			}
		}
	case PageTypeInteriorTable:
		for _, c := range pg.tableInterior {
			if err := p.freeBTree(c.leftChild); err != nil {
				return err
			}
		}
		if err := p.freeBTree(pg.rightChild); err != nil {
			return err
		}
	case PageTypeLeafIndex:
		for _, c := range pg.indexLeaf {
			if c.overflowPage != 0 {
				if err := p.freeOverflowChain(c.overflowPage); err != nil {
					return err
				}
			}
		}
	case PageTypeInteriorIndex:
		for _, c := range pg.indexInterior {
			if c.entry.overflowPage != 0 {
				if err := p.freeOverflowChain(c.entry.overflowPage); err != nil {
					return err
				}
			}
			if err := p.freeBTree(c.leftChild); err != nil {
				return err
			}
		}
		if err := p.freeBTree(pg.rightChild); err != nil {
			return err
		}
	}
	return p.initBTreeRootPage(rootPg, rootType)
}

// ============================================================================
// WITHOUT ROWID Query Planning & Range Pushdown
// ============================================================================

type sqlColRangeBound struct {
	hasLow   bool
	lowVal   Value
	lowInc   bool
	hasHigh  bool
	highVal  Value
	highInc  bool
	nonNull  bool
	conflict bool
}

func (b *sqlColRangeBound) addLower(v Value, inc bool) {
	b.nonNull = true
	if !b.hasLow {
		b.hasLow = true
		b.lowVal = v
		b.lowInc = inc
		return
	}
	cmp := CompareValues(v, b.lowVal)
	if cmp > 0 {
		b.lowVal = v
		b.lowInc = inc
	} else if cmp == 0 && !inc {
		b.lowInc = false
	}
}

func (b *sqlColRangeBound) addUpper(v Value, inc bool) {
	b.nonNull = true
	if !b.hasHigh {
		b.hasHigh = true
		b.highVal = v
		b.highInc = inc
		return
	}
	cmp := CompareValues(v, b.highVal)
	if cmp < 0 {
		b.highVal = v
		b.highInc = inc
	} else if cmp == 0 && !inc {
		b.highInc = false
	}
}

func (e *Engine) extractWithoutRowIDPredicates(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	where Expr,
	params []NamedParam,
) (eqByCol map[int]Value, rangeByCol map[int]*sqlColRangeBound, impossible bool) {
	eqByCol = make(map[int]Value)
	rangeByCol = make(map[int]*sqlColRangeBound)
	if where == nil {
		return eqByCol, rangeByCol, false
	}

	evalConst := func(ex Expr) (Value, bool) {
		if exprReferencesIdentCtx(ctx, ex) {
			return Value{}, false
		}
		ec := &evalContext{ctx: ctx, engine: e, params: params}
		v, err := evalExpr(ec, ex)
		if err != nil {
			return Value{}, false
		}
		return v, true
	}

	resolveCol := func(ex Expr) (int, bool) {
		id, ok := ex.(*IdentExpr)
		if !ok {
			return -1, false
		}
		if id.Table != "" {
			tMatch := strings.EqualFold(id.Table, ts.Name) || (alias != "" && strings.EqualFold(id.Table, alias))
			if !tMatch {
				return -1, false
			}
		}
		ci, exists := ts.ColIndex[strings.ToLower(id.Name)]
		return ci, exists
	}

	getBound := func(ci int) *sqlColRangeBound {
		rb := rangeByCol[ci]
		if rb == nil {
			rb = &sqlColRangeBound{}
			rangeByCol[ci] = rb
		}
		return rb
	}

	for _, conj := range splitConjuncts(where) {
		switch n := conj.(type) {
		case *BinaryExpr:
			switch n.Op {
			case OpEq, OpLt, OpLte, OpGt, OpGte:
				ci, okCol := resolveCol(n.Left)
				valExpr := n.Right
				op := n.Op
				if !okCol {
					ci, okCol = resolveCol(n.Right)
					valExpr = n.Left
					switch op {
					case OpLt:
						op = OpGt
					case OpLte:
						op = OpGte
					case OpGt:
						op = OpLt
					case OpGte:
						op = OpLte
					}
				}
				if !okCol {
					continue
				}
				rawVal, okVal := evalConst(valExpr)
				if !okVal {
					continue
				}
				if rawVal.IsNull() {
					return nil, nil, true
				}
				coerced := ApplyAffinity(rawVal, ts.Columns[ci].Affinity)
				switch op {
				case OpEq:
					if prev, exists := eqByCol[ci]; exists && CompareValues(prev, coerced) != 0 {
						return nil, nil, true
					}
					eqByCol[ci] = coerced
				case OpGt:
					getBound(ci).addLower(coerced, false)
				case OpGte:
					getBound(ci).addLower(coerced, true)
				case OpLt:
					getBound(ci).addUpper(coerced, false)
				case OpLte:
					getBound(ci).addUpper(coerced, true)
				}
			}

		case *BetweenExpr:
			if n.Not {
				continue
			}
			ci, okCol := resolveCol(n.Expr)
			if !okCol {
				continue
			}
			lv, okL := evalConst(n.Low)
			hv, okH := evalConst(n.High)
			if !okL || !okH {
				continue
			}
			if lv.IsNull() || hv.IsNull() {
				return nil, nil, true
			}
			aff := ts.Columns[ci].Affinity
			getBound(ci).addLower(ApplyAffinity(lv, aff), true)
			getBound(ci).addUpper(ApplyAffinity(hv, aff), true)
		}
	}

	for _, rb := range rangeByCol {
		if rb.hasLow && rb.hasHigh {
			cmp := CompareValues(rb.lowVal, rb.highVal)
			if cmp > 0 || (cmp == 0 && (!rb.lowInc || !rb.highInc)) {
				return nil, nil, true
			}
		}
	}
	return eqByCol, rangeByCol, false
}

func sqlBoundToBTreeBound(rb *sqlColRangeBound, isDesc bool) (hasStart bool, startVal Value, startInc bool, hasEnd bool, endVal Value, endInc bool, skipNull bool) {
	if rb == nil {
		return false, Value{}, false, false, Value{}, false, false
	}
	skipNull = rb.nonNull
	if !isDesc {
		return rb.hasLow, rb.lowVal, rb.lowInc, rb.hasHigh, rb.highVal, rb.highInc, skipNull
	}
	// When column sort direction is DESC, SQL upper bound is the B-Tree start bound
	// and SQL lower bound is the B-Tree end bound.
	return rb.hasHigh, rb.highVal, rb.highInc, rb.hasLow, rb.lowVal, rb.lowInc, skipNull
}

func (e *Engine) scanWithoutRowIDTableWithFilterCTE(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	where Expr,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) ([]rowSlice, error) {
	return e.scanWithoutRowIDTableWithFilterOrder(ctx, ts, alias, where, params, cteScope, nil)
}

func (e *Engine) scanWithoutRowIDTableWithFilterOrder(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	where Expr,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
	covSpec *coveringScanSpec,
) ([]rowSlice, error) {
	bindings := singleTableBinding(ts, alias)
	ec := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: bindings,
		cteScope: cteScope,
	}

	matchesFilter := func(rs rowSlice) (bool, error) {
		if where == nil {
			return true, nil
		}
		ec.row = &evalRow{slices: []rowSlice{rs}}
		v, err := evalExpr(ec, where)
		if err != nil {
			return false, err
		}
		return isTruthyWhere(v), nil
	}

	if where != nil {
		preds := e.extractTableIndexPredicates(ctx, ts, alias, where, params)
		if preds.impossible {
			return nil, nil
		}

		if exprHasRowValuePredicate(where) {
			if out, handled, err := e.tryExecWithoutRowIDCompositeTupleSeek(ctx, ts, alias, where, preds, params, covSpec, nil, matchesFilter); handled || err != nil {
				return out, err
			}
		}

		// 1. Check clustered PRIMARY KEY prefix & range usability.
		var pkPrefix []Value
		for _, pkCol := range ts.PKColIndices {
			if v, ok := preds.eqByCol[pkCol]; ok {
				pkPrefix = append(pkPrefix, v)
			} else {
				break
			}
		}

		// Exact composite/single PK point lookup: O(log N) direct clustered lookup!
		if len(pkPrefix) == len(ts.PKColIndices) {
			vals, exists, err := e.pager.clusteredGet(ts.RootPage, ts, pkPrefix)
			if err != nil || !exists {
				return nil, err
			}
			rs := rowSlice{hasRowID: false, values: vals}
			ok, err := matchesFilter(rs)
			if err != nil || !ok {
				return nil, err
			}
			return []rowSlice{rs}, nil
		}

		var pkRange *sqlColRangeBound
		if len(pkPrefix) < len(ts.PKColIndices) {
			pkRange = preds.rangeByCol[ts.PKColIndices[len(pkPrefix)]]
		}

		usePK, bestIdx, bestIdxPrefix, bestIdxRange := chooseBestWithoutRowIDPlan(ts, pkPrefix, pkRange, preds, alias, where)

		if usePK {
			isDescNext := len(pkPrefix) < len(ts.PKDesc) && ts.PKDesc[len(pkPrefix)]
			hasStart, startV, startInc, hasEnd, endV, endInc, skipNull := sqlBoundToBTreeBound(pkRange, isDescNext)
			var out []rowSlice
			err := e.pager.indexBTreeRangeScan(
				ts.RootPage,
				pkPrefix,
				hasStart, startV, startInc,
				hasEnd, endV, endInc,
				skipNull,
				ts.PKDesc,
				func(clustered []Value) (bool, error) {
					if err := ctx.Err(); err != nil {
						return false, err
					}
					vals := decodeClusteredRow(ts, clustered)
					rs := rowSlice{hasRowID: false, values: vals}
					ok, err := matchesFilter(rs)
					if err != nil {
						return false, err
					}
					if ok {
						out = append(out, rs)
					}
					return true, nil
				},
			)
			return out, err
		}

		if bestIdx != nil {
			_, fullDesc, _ := withoutRowIDSecondaryLayout(ts, bestIdx)
			isDescNext := len(bestIdxPrefix) < len(fullDesc) && fullDesc[len(bestIdxPrefix)]
			hasStart, startV, startInc, hasEnd, endV, endInc, skipNull := sqlBoundToBTreeBound(bestIdxRange, isDescNext)
			var out []rowSlice
			err := e.pager.indexBTreeRangeScan(
				bestIdx.RootPage,
				bestIdxPrefix,
				hasStart, startV, startInc,
				hasEnd, endV, endInc,
				skipNull,
				fullDesc,
				func(idxRec []Value) (bool, error) {
					if err := ctx.Err(); err != nil {
						return false, err
					}
					pkVals := extractPKFromWithoutRowIDSecondaryRecord(ts, bestIdx, idxRec)
					vals, exists, err := e.pager.clusteredGet(ts.RootPage, ts, pkVals)
					if err != nil || !exists {
						return true, err
					}
					rs := rowSlice{hasRowID: false, values: vals}
					ok, err := matchesFilter(rs)
					if err != nil {
						return false, err
					}
					if ok {
						out = append(out, rs)
					}
					return true, nil
				},
			)
			return out, err
		}

		if usePKIn, pkInVals, inIdx, inPrefix, inVals := chooseBestWithoutRowIDInPlan(ts, pkPrefix, preds, alias, where); usePKIn || inIdx != nil {
			if usePKIn {
				return e.execWithoutRowIDPKMultiSeekIn(ctx, ts, pkPrefix, pkInVals, matchesFilter)
			}
			return e.execWithoutRowIDIndexMultiSeekIn(ctx, ts, inIdx, inPrefix, inVals, matchesFilter)
		}
	}

	if orderIdx, orderRev := chooseBestOrderByScanIndex(ts, alias, where, covSpec); orderIdx != nil {
		return e.execWithoutRowIDOrderByIndexScan(ctx, ts, orderIdx, orderRev, covSpec, matchesFilter)
	}

	// Full clustered Index B-Tree scan
	var out []rowSlice
	err := e.pager.clusteredScan(ts.RootPage, ts, func(_ []Value, vals []Value) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		rs := rowSlice{hasRowID: false, values: vals}
		ok, err := matchesFilter(rs)
		if err != nil {
			return false, err
		}
		if ok {
			out = append(out, rs)
		}
		return true, nil
	})
	return out, err
}

// ============================================================================
// WITHOUT ROWID DML: INSERT (with Upsert / OR REPLACE / OR IGNORE), UPDATE, DELETE
// ============================================================================

type withoutRowIDConflict struct {
	pkVals  []Value
	idx     *indexSchema
	colSet  map[string]bool
	summary string
}

func validateWithoutRowIDPKNotNull(ts *tableSchema, logicalVals []Value) error {
	for _, ci := range ts.PKColIndices {
		if logicalVals[ci].IsNull() {
			return fmt.Errorf("%w: NOT NULL constraint failed: %s.%s", ErrConstraint, ts.Name, ts.Columns[ci].Name)
		}
	}
	return nil
}

func (e *Engine) findWithoutRowIDUniquenessConflict(ts *tableSchema, logicalVals []Value, ignorePK []Value) (*withoutRowIDConflict, error) {
	pkVals := extractPKValues(ts, logicalVals)
	if ignorePK == nil || !equalPKTuples(pkVals, ignorePK) {
		exists, err := e.pager.clusteredExists(ts.RootPage, ts, pkVals)
		if err != nil {
			return nil, err
		}
		if exists {
			cols := make(map[string]bool, len(ts.PKColIndices))
			names := make([]string, len(ts.PKColIndices))
			for i, ci := range ts.PKColIndices {
				cName := ts.Columns[ci].Name
				cols[strings.ToLower(cName)] = true
				names[i] = ts.Name + "." + cName
			}
			return &withoutRowIDConflict{
				pkVals:  pkVals,
				colSet:  cols,
				summary: strings.Join(names, ", "),
			}, nil
		}
	}

	for _, idx := range ts.Indexes {
		if !idx.Unique || len(idx.ColIndices) == 0 {
			continue
		}
		matched, err := indexRowMatchesWhere(ts, idx, 0, false, logicalVals)
		if err != nil {
			return nil, err
		}
		if !matched {
			continue
		}
		keys, err := evalIndexKeyCols(ts, idx, 0, false, logicalVals)
		if err != nil {
			return nil, err
		}
		allNonNull := true
		for _, kv := range keys {
			if kv.IsNull() {
				allNonNull = false
				break
			}
		}
		if !allNonNull {
			continue
		}
		var foundPK []Value
		var conflict bool
		err = e.pager.indexLookupEqual(idx.RootPage, keys, idx.Desc, func(entryKeys []Value, _ int64) (bool, error) {
			existingPK := extractPKFromWithoutRowIDSecondaryRecord(ts, idx, entryKeys)
			if ignorePK == nil || !equalPKTuples(existingPK, ignorePK) {
				foundPK = existingPK
				conflict = true
				return false, nil
			}
			return true, nil
		})
		if err != nil {
			return nil, err
		}
		if conflict {
			cols, summary := formatConflictSummaryForIndex(ts, idx)
			return &withoutRowIDConflict{
				pkVals:  foundPK,
				idx:     idx,
				colSet:  cols,
				summary: summary,
			}, nil
		}
	}

	return nil, nil
}

func (e *Engine) evalWithoutRowIDAssignments(ec *evalContext, ts *tableSchema, oldVals []Value, assigns []Assignment) ([]Value, error) {
	newVals := make([]Value, len(oldVals))
	copy(newVals, oldVals)

	for _, a := range assigns {
		colLow := strings.ToLower(a.Column)
		ci, ok := ts.ColIndex[colLow]
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, a.Column)
		}
		if ts.Columns[ci].IsGenerated {
			return nil, fmt.Errorf("%w: cannot UPDATE generated column %q", ErrConstraint, ts.Columns[ci].Name)
		}
		val, err := evalExpr(ec, a.Expr)
		if err != nil {
			return nil, err
		}
		newVals[ci] = applyColumnValueAffinity(ts.Columns[ci], val)
	}
	if err := e.computeAllGeneratedColumns(ec.ctx, ts, 0, false, newVals); err != nil {
		return nil, err
	}
	return newVals, nil
}

func (e *Engine) execInsertWithoutRowID(ctx context.Context, ts *tableSchema, stmt *InsertStmt, params []NamedParam) (*QueryResult, error) {
	var targetColIdx []int
	if len(stmt.Columns) == 0 {
		wCols := ts.writableCols()
		targetColIdx = make([]int, len(wCols))
		copy(targetColIdx, wCols)
	} else {
		targetColIdx = make([]int, len(stmt.Columns))
		seen := make(map[int]bool, len(stmt.Columns))
		for i, cname := range stmt.Columns {
			cLow := strings.ToLower(cname)
			ci, ok := ts.ColIndex[cLow]
			if !ok {
				return nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, cname)
			}
			if ts.Columns[ci].IsGenerated {
				return nil, fmt.Errorf("%w: cannot INSERT into generated column %q", ErrConstraint, ts.Columns[ci].Name)
			}
			if seen[ci] {
				return nil, fmt.Errorf("%w: duplicate column %s in INSERT", ErrSyntax, cname)
			}
			seen[ci] = true
			targetColIdx[i] = ci
		}
	}
	if stmt.Upsert != nil {
		if err := validateUpsertTarget(ts, stmt.Alias, stmt.Upsert); err != nil {
			return nil, err
		}
		if !stmt.Upsert.DoNothing {
			for _, a := range stmt.Upsert.Assignments {
				if ci, ok := ts.ColIndex[strings.ToLower(a.Column)]; ok && ts.Columns[ci].IsGenerated {
					return nil, fmt.Errorf("%w: cannot UPDATE generated column %q", ErrConstraint, ts.Columns[ci].Name)
				}
			}
		}
	}

	var inputRows [][]Value
	baseEC := &evalContext{ctx: ctx, engine: e, params: params}

	if stmt.DefaultValues {
		inputRows = [][]Value{nil}
	} else if stmt.Select != nil {
		selRes, err := e.execSelectInternal(ctx, stmt.Select, params)
		if err != nil {
			return nil, err
		}
		if len(selRes.Columns) != len(targetColIdx) {
			return nil, fmt.Errorf("%w: INSERT has %d target columns but SELECT returns %d",
				ErrSyntax, len(targetColIdx), len(selRes.Columns))
		}
		inputRows = selRes.Rows
	} else {
		inputRows = make([][]Value, len(stmt.Values))
		for ri, exprList := range stmt.Values {
			if len(exprList) != len(targetColIdx) {
				return nil, fmt.Errorf("%w: %d values for %d columns", ErrSyntax, len(exprList), len(targetColIdx))
			}
			vals := make([]Value, len(exprList))
			for ci, ex := range exprList {
				v, err := evalExpr(baseEC, ex)
				if err != nil {
					return nil, err
				}
				vals[ci] = v
			}
			inputRows[ri] = vals
		}
	}

	var retCols []string
	var retRows [][]Value
	if len(stmt.Returning) > 0 {
		retCols = buildReturningHeader(ts, stmt.Alias, stmt.Returning)
	}

	var rowsAffected int64
	root := e.rootCoordinator()
	lastID := root.getLastInsertID()

	for _, tup := range inputRows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		logicalVals := make([]Value, len(ts.Columns))
		supplied := make([]bool, len(ts.Columns))
		if !stmt.DefaultValues {
			for i, ci := range targetColIdx {
				logicalVals[ci] = tup[i]
				supplied[ci] = true
			}
		}

		for i, col := range ts.Columns {
			if col.IsGenerated {
				continue
			}
			if !supplied[i] {
				if col.HasDefault && col.DefaultExpr != nil {
					dv, err := evalExpr(baseEC, col.DefaultExpr)
					if err != nil {
						return nil, err
					}
					logicalVals[i] = dv
				} else {
					logicalVals[i] = NullValue()
				}
			}
			logicalVals[i] = applyColumnValueAffinity(col, logicalVals[i])
		}
		if err := e.computeAllGeneratedColumns(ctx, ts, 0, false, logicalVals); err != nil {
			return nil, err
		}

		beforeScope := &triggerRowScope{
			withoutRowID: true,
			hasNew:       true,
			newCols:      buildTriggerColMap(ts.Columns, logicalVals),
		}
		skippedBefore, err := e.fireRowTriggers(ctx, ts.Name, TriggerBefore, TriggerInsert, nil, beforeScope)
		if err != nil {
			return nil, err
		}
		if skippedBefore {
			continue
		}

		if err := validateStrictRowTypes(ts, logicalVals); err != nil {
			return nil, err
		}

		if err := validateWithoutRowIDPKNotNull(ts, logicalVals); err != nil {
			if stmt.OrAction == ConflictIgnore {
				continue
			}
			return nil, err
		}

		conflict, err := e.findWithoutRowIDUniquenessConflict(ts, logicalVals, nil)
		if err != nil {
			return nil, err
		}

		if conflict != nil {
			if stmt.Upsert != nil {
				matchedUpsert := (conflict.idx == nil && upsertMatchesPK(ts, stmt.Alias, stmt.Upsert)) ||
					(conflict.idx != nil && upsertMatchesUniqueIndex(ts, stmt.Alias, stmt.Upsert, conflict.idx))
				if !matchedUpsert {
					return nil, fmt.Errorf("%w: UNIQUE constraint failed: %s", ErrConstraint, conflict.summary)
				}
				if stmt.Upsert.DoNothing {
					continue
				}
				existingVals, ok, err := e.pager.clusteredGet(ts.RootPage, ts, conflict.pkVals)
				if err != nil || !ok {
					return nil, fmt.Errorf("sqlite: conflict row in %s vanished: %w", ts.Name, err)
				}
				exclMap := make(map[string]Value, len(ts.Columns))
				for i, c := range ts.Columns {
					exclMap[strings.ToLower(c.Name)] = logicalVals[i]
				}
				upEC := &evalContext{
					ctx:      ctx,
					engine:   e,
					params:   params,
					bindings: singleTableBinding(ts, stmt.Alias),
					row:      &evalRow{slices: []rowSlice{{hasRowID: false, values: existingVals}}},
					excluded: exclMap,
				}
				if stmt.Upsert.Where != nil {
					wv, err := evalExpr(upEC, stmt.Upsert.Where)
					if err != nil {
						return nil, err
					}
					if !isTruthyWhere(wv) {
						continue
					}
				}
				updatedVals, err := e.evalWithoutRowIDAssignments(upEC, ts, existingVals, stmt.Upsert.Assignments)
				if err != nil {
					return nil, err
				}
				upsertModCols := make(map[string]bool, len(stmt.Upsert.Assignments))
				for _, a := range stmt.Upsert.Assignments {
					upsertModCols[strings.ToLower(a.Column)] = true
				}
				upScope := &triggerRowScope{
					withoutRowID: true,
					hasOld:       true,
					oldCols:      buildTriggerColMap(ts.Columns, existingVals),
					hasNew:       true,
					newCols:      buildTriggerColMap(ts.Columns, updatedVals),
				}
				skippedUpsert, err := e.fireRowTriggers(ctx, ts.Name, TriggerBefore, TriggerUpdate, upsertModCols, upScope)
				if err != nil {
					return nil, err
				}
				if skippedUpsert {
					continue
				}
				if err := e.updateWithoutRowIDSingleRowWithDepth(ctx, ts, conflict.pkVals, existingVals, updatedVals, params, 0); err != nil {
					return nil, err
				}
				rowsAffected++
				if _, err := e.fireRowTriggers(ctx, ts.Name, TriggerAfter, TriggerUpdate, upsertModCols, upScope); err != nil {
					return nil, err
				}
				if len(stmt.Returning) > 0 {
					rRow, err := e.evalReturningRow(ctx, ts, stmt.Alias, 0, updatedVals, stmt.Returning, params)
					if err != nil {
						return nil, err
					}
					retRows = append(retRows, rRow)
				}
				continue
			}

			switch stmt.OrAction {
			case ConflictIgnore:
				continue
			case ConflictReplace:
				for conflict != nil {
					oldVals, ok, err := e.pager.clusteredGet(ts.RootPage, ts, conflict.pkVals)
					if err != nil {
						return nil, err
					}
					if ok {
						if err := e.deleteWithoutRowIDSingleRowWithDepth(ctx, ts, conflict.pkVals, oldVals, params, 0); err != nil {
							return nil, err
						}
					}
					conflict, err = e.findWithoutRowIDUniquenessConflict(ts, logicalVals, nil)
					if err != nil {
						return nil, err
					}
				}
			default:
				return nil, fmt.Errorf("%w: UNIQUE constraint failed: %s", ErrConstraint, conflict.summary)
			}
		}

		if err := e.validateRowConstraints(ctx, ts, 0, logicalVals, params); err != nil {
			if stmt.OrAction == ConflictIgnore {
				continue
			}
			return nil, err
		}

		e.recordSessionBaselineInsert(ts, logicalVals)
		clusteredRec := encodeClusteredRow(ts, logicalVals)
		if err := e.pager.insertIndexKeyCount(ts.RootPage, clusteredRec, len(ts.PKColIndices), ts.PKDesc); err != nil {
			return nil, err
		}
		for _, idx := range ts.Indexes {
			if err := withoutRowIDSecondaryInsert(e.pager, ts, idx, logicalVals); err != nil {
				return nil, err
			}
		}
		if err := e.validateChildForeignKeys(ts, logicalVals); err != nil {
			return nil, err
		}

		rowsAffected++

		afterScope := &triggerRowScope{
			withoutRowID: true,
			hasNew:       true,
			newCols:      buildTriggerColMap(ts.Columns, logicalVals),
		}
		if _, err := e.fireRowTriggers(ctx, ts.Name, TriggerAfter, TriggerInsert, nil, afterScope); err != nil {
			return nil, err
		}

		if len(stmt.Returning) > 0 {
			rRow, err := e.evalReturningRow(ctx, ts, stmt.Alias, 0, logicalVals, stmt.Returning, params)
			if err != nil {
				return nil, err
			}
			retRows = append(retRows, rRow)
		}
	}

	e.setLastChanges(rowsAffected)
	root.setLastChanges(rowsAffected)
	return &QueryResult{
		Columns:  retCols,
		Rows:     retRows,
		LastID:   lastID,
		Affected: rowsAffected,
	}, nil
}

func (e *Engine) updateWithoutRowIDSingleRowWithDepth(
	ctx context.Context,
	ts *tableSchema,
	oldPK []Value,
	oldVals []Value,
	newVals []Value,
	params []NamedParam,
	depth int,
) error {
	if err := validateWithoutRowIDPKNotNull(ts, newVals); err != nil {
		return err
	}
	conflict, err := e.findWithoutRowIDUniquenessConflict(ts, newVals, oldPK)
	if err != nil {
		return err
	}
	if conflict != nil {
		return fmt.Errorf("%w: UNIQUE constraint failed: %s", ErrConstraint, conflict.summary)
	}
	if err := e.validateRowConstraints(ctx, ts, 0, newVals, params); err != nil {
		return err
	}

	e.recordSessionBaselineUpdate(ts, oldVals, newVals)

	for _, idx := range ts.Indexes {
		if err := withoutRowIDSecondaryDelete(e.pager, ts, idx, oldVals); err != nil {
			return err
		}
	}

	newPK := extractPKValues(ts, newVals)
	if !equalPKTuples(oldPK, newPK) {
		if _, err := e.pager.deleteIndexKeyCount(ts.RootPage, oldPK, len(ts.PKColIndices), ts.PKDesc); err != nil {
			return err
		}
	}
	if err := e.pager.insertIndexKeyCount(ts.RootPage, encodeClusteredRow(ts, newVals), len(ts.PKColIndices), ts.PKDesc); err != nil {
		return err
	}

	for _, idx := range ts.Indexes {
		if err := withoutRowIDSecondaryInsert(e.pager, ts, idx, newVals); err != nil {
			return err
		}
	}

	if err := e.validateChildForeignKeys(ts, newVals); err != nil {
		return err
	}
	return e.handleForeignKeysAfterParentUpdate(ctx, ts, oldVals, newVals, params, depth)
}

func (e *Engine) deleteWithoutRowIDSingleRowWithDepth(
	ctx context.Context,
	ts *tableSchema,
	oldPK []Value,
	oldVals []Value,
	params []NamedParam,
	depth int,
) error {
	e.recordSessionBaselineDelete(ts, oldVals)
	for _, idx := range ts.Indexes {
		if err := withoutRowIDSecondaryDelete(e.pager, ts, idx, oldVals); err != nil {
			return err
		}
	}
	if _, err := e.pager.deleteIndexKeyCount(ts.RootPage, oldPK, len(ts.PKColIndices), ts.PKDesc); err != nil {
		return err
	}
	return e.handleForeignKeysAfterParentDelete(ctx, ts, oldVals, params, depth)
}

func (e *Engine) execUpdateWithoutRowID(ctx context.Context, ts *tableSchema, stmt *UpdateStmt, params []NamedParam) (*QueryResult, error) {
	modCols := make(map[string]bool, len(stmt.Assignments))
	for _, a := range stmt.Assignments {
		cLow := strings.ToLower(a.Column)
		ci, ok := ts.ColIndex[cLow]
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, a.Column)
		}
		if ts.Columns[ci].IsGenerated {
			return nil, fmt.Errorf("%w: cannot UPDATE generated column %q", ErrConstraint, ts.Columns[ci].Name)
		}
		modCols[cLow] = true
	}

	hint := indexHintSpec{indexedBy: stmt.IndexedBy, notIndexed: stmt.NotIndexed}
	rows, err := e.scanWithoutRowIDTableWithFilterHinted(ctx, ts, stmt.Alias, stmt.Where, params, nil, hint)
	if err != nil {
		return nil, err
	}

	var retCols []string
	var retRows [][]Value
	if len(stmt.Returning) > 0 {
		retCols = buildReturningHeader(ts, stmt.Alias, stmt.Returning)
	}

	ec := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: singleTableBinding(ts, stmt.Alias),
	}

	var affected int64
	for _, rs := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		oldVals := rs.values
		oldPK := extractPKValues(ts, oldVals)

		ec.row = &evalRow{slices: []rowSlice{{hasRowID: false, values: oldVals}}}
		newVals, err := e.evalWithoutRowIDAssignments(ec, ts, oldVals, stmt.Assignments)
		if err != nil {
			return nil, err
		}

		scope := &triggerRowScope{
			withoutRowID: true,
			hasOld:       true,
			oldCols:      buildTriggerColMap(ts.Columns, oldVals),
			hasNew:       true,
			newCols:      buildTriggerColMap(ts.Columns, newVals),
		}
		skippedBefore, err := e.fireRowTriggers(ctx, ts.Name, TriggerBefore, TriggerUpdate, modCols, scope)
		if err != nil {
			return nil, err
		}
		if skippedBefore {
			continue
		}

		if err := e.updateWithoutRowIDSingleRowWithDepth(ctx, ts, oldPK, oldVals, newVals, params, 0); err != nil {
			return nil, err
		}
		affected++

		if _, err := e.fireRowTriggers(ctx, ts.Name, TriggerAfter, TriggerUpdate, modCols, scope); err != nil {
			return nil, err
		}

		if len(stmt.Returning) > 0 {
			rRow, err := e.evalReturningRow(ctx, ts, stmt.Alias, 0, newVals, stmt.Returning, params)
			if err != nil {
				return nil, err
			}
			retRows = append(retRows, rRow)
		}
	}

	root := e.rootCoordinator()
	e.setLastChanges(affected)
	root.setLastChanges(affected)
	return &QueryResult{
		Columns:  retCols,
		Rows:     retRows,
		LastID:   root.getLastInsertID(),
		Affected: affected,
	}, nil
}

func (e *Engine) execDeleteWithoutRowID(ctx context.Context, ts *tableSchema, stmt *DeleteStmt, params []NamedParam) (*QueryResult, error) {
	hint := indexHintSpec{indexedBy: stmt.IndexedBy, notIndexed: stmt.NotIndexed}
	rows, err := e.scanWithoutRowIDTableWithFilterHinted(ctx, ts, stmt.Alias, stmt.Where, params, nil, hint)
	if err != nil {
		return nil, err
	}

	var retCols []string
	var retRows [][]Value
	if len(stmt.Returning) > 0 {
		retCols = buildReturningHeader(ts, stmt.Alias, stmt.Returning)
	}

	var affected int64
	for _, rs := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		oldVals := rs.values
		oldPK := extractPKValues(ts, oldVals)

		scope := &triggerRowScope{
			withoutRowID: true,
			hasOld:       true,
			oldCols:      buildTriggerColMap(ts.Columns, oldVals),
		}
		skippedBefore, err := e.fireRowTriggers(ctx, ts.Name, TriggerBefore, TriggerDelete, nil, scope)
		if err != nil {
			return nil, err
		}
		if skippedBefore {
			continue
		}

		if len(stmt.Returning) > 0 {
			rRow, err := e.evalReturningRow(ctx, ts, stmt.Alias, 0, oldVals, stmt.Returning, params)
			if err != nil {
				return nil, err
			}
			retRows = append(retRows, rRow)
		}

		if err := e.deleteWithoutRowIDSingleRowWithDepth(ctx, ts, oldPK, oldVals, params, 0); err != nil {
			return nil, err
		}
		affected++

		if _, err := e.fireRowTriggers(ctx, ts.Name, TriggerAfter, TriggerDelete, nil, scope); err != nil {
			return nil, err
		}
	}

	root := e.rootCoordinator()
	e.setLastChanges(affected)
	root.setLastChanges(affected)
	return &QueryResult{
		Columns:  retCols,
		Rows:     retRows,
		LastID:   root.getLastInsertID(),
		Affected: affected,
	}, nil
}

// ============================================================================
// WITHOUT ROWID ALTER TABLE, Foreign Keys & IntegrityCheck Support
// ============================================================================

func (e *Engine) execAlterAddColumnWithoutRowID(
	ctx context.Context,
	ts *tableSchema,
	ct *CreateTableStmt,
	newCol ColumnDef,
	defaultVal Value,
	params []NamedParam,
) error {
	var existing [][]Value
	err := e.pager.clusteredScan(ts.RootPage, ts, func(_ []Value, vals []Value) (bool, error) {
		existing = append(existing, vals)
		return true, nil
	})
	if err != nil {
		return err
	}

	ct.Columns = append(ct.Columns, newCol)
	newSQL := formatCreateTableSQL(ct)
	if err := e.pager.updateSchemaEntry(ts.SchemaRowID, "table", ts.Name, ts.Name, ts.RootPage, TextValue(newSQL)); err != nil {
		return err
	}
	if err := e.reloadCatalog(); err != nil {
		return err
	}

	newTS := e.catalog.tables[strings.ToLower(ts.Name)]
	if err := e.pager.resetBTreeKeepRoot(newTS.RootPage, PageTypeLeafIndex); err != nil {
		return err
	}
	for _, oldVals := range existing {
		newVals := make([]Value, len(oldVals)+1)
		copy(newVals, oldVals)
		newVals[len(oldVals)] = defaultVal
		if err := e.computeAllGeneratedColumns(ctx, newTS, 0, false, newVals); err != nil {
			return err
		}
		if err := e.validateRowConstraints(ctx, newTS, 0, newVals, params); err != nil {
			return err
		}
		if err := e.validateChildForeignKeys(newTS, newVals); err != nil {
			return err
		}
		if err := e.pager.insertIndexKeyCount(newTS.RootPage, encodeClusteredRow(newTS, newVals), len(newTS.PKColIndices), newTS.PKDesc); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) execAlterDropColumnWithoutRowID(ts *tableSchema, ct *CreateTableStmt, dropIdx int) error {
	var existing [][]Value
	err := e.pager.clusteredScan(ts.RootPage, ts, func(_ []Value, vals []Value) (bool, error) {
		existing = append(existing, vals)
		return true, nil
	})
	if err != nil {
		return err
	}

	ct.Columns = append(ct.Columns[:dropIdx], ct.Columns[dropIdx+1:]...)
	newTableSQL := formatCreateTableSQL(ct)
	if err := e.pager.updateSchemaEntry(ts.SchemaRowID, "table", ts.Name, ts.Name, ts.RootPage, TextValue(newTableSQL)); err != nil {
		return err
	}
	if err := e.reloadCatalog(); err != nil {
		return err
	}

	newTS := e.catalog.tables[strings.ToLower(ts.Name)]
	if err := e.pager.resetBTreeKeepRoot(newTS.RootPage, PageTypeLeafIndex); err != nil {
		return err
	}
	for _, oldVals := range existing {
		newVals := make([]Value, 0, len(oldVals)-1)
		for i, v := range oldVals {
			if i != dropIdx {
				newVals = append(newVals, v)
			}
		}
		if err := e.pager.insertIndexKeyCount(newTS.RootPage, encodeClusteredRow(newTS, newVals), len(newTS.PKColIndices), newTS.PKDesc); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) parentKeyExistsWithoutRowID(parent *tableSchema, refColIndices []int, coerced []Value) (bool, error) {
	// Fast path 1: refColIndices matches leading prefix (or full PK) of parent.PKColIndices.
	if len(refColIndices) <= len(parent.PKColIndices) {
		pkPrefixMatch := true
		for i, rci := range refColIndices {
			if parent.PKColIndices[i] != rci {
				pkPrefixMatch = false
				break
			}
		}
		if pkPrefixMatch {
			if len(refColIndices) == len(parent.PKColIndices) {
				return e.pager.clusteredExists(parent.RootPage, parent, coerced)
			}
			found := false
			err := e.pager.indexLookupEqual(parent.RootPage, coerced, parent.PKDesc, func(_ []Value, _ int64) (bool, error) {
				found = true
				return false, nil
			})
			return found, err
		}
	}

	// Fast path 2: matching non-partial secondary index prefix on parent.
	for _, idx := range parent.Indexes {
		if idx.IsPartial || len(idx.ColIndices) < len(refColIndices) {
			continue
		}
		prefixMatch := true
		for i, rci := range refColIndices {
			if idx.ColIndices[i] != rci || (i < len(idx.Columns) && !isBinaryCollation(idx.Columns[i].Collation)) {
				prefixMatch = false
				break
			}
		}
		if prefixMatch {
			found := false
			err := e.pager.indexLookupEqual(idx.RootPage, coerced, idx.Desc, func(_ []Value, _ int64) (bool, error) {
				found = true
				return false, nil
			})
			return found, err
		}
	}

	// Fallback: full clustered scan of parent.
	matched := false
	err := e.pager.clusteredScan(parent.RootPage, parent, func(_ []Value, pvals []Value) (bool, error) {
		for i, rci := range refColIndices {
			if pvals[rci].IsNull() || CompareValues(coerced[i], pvals[rci]) != 0 {
				return true, nil
			}
		}
		matched = true
		return false, nil
	})
	return matched, err
}

func (p *pager) checkWithoutRowIDTableAndIndexes(
	ts *tableSchema,
	markPage func(uint32, string) bool,
	markOverflow func(uint32, string),
	addIssue func(string, ...any),
) {
	k := len(ts.PKColIndices)
	clusteredRows := make(map[string][]Value)
	var prevClustered []Value

	var walkClustered func(pgno uint32, isRoot bool)
	walkClustered = func(pgno uint32, isRoot bool) {
		if !markPage(pgno, "table:"+ts.Name) {
			return
		}
		pg, err := p.parseBTreePage(pgno, true)
		if err != nil {
			addIssue("table %s page %d corrupt: %v", ts.Name, pgno, err)
			return
		}
		if !isRoot && pg.pageType == PageTypeLeafIndex && len(pg.indexLeaf) == 0 {
			addIssue("table %s non-root leaf page %d has 0 cells", ts.Name, pgno)
		}
		if !isRoot && pg.pageType == PageTypeInteriorIndex && len(pg.indexInterior) == 0 {
			addIssue("table %s non-root interior page %d has 0 cells", ts.Name, pgno)
		}

		visitClustered := func(ic indexCell) {
			if ic.overflowPage != 0 {
				markOverflow(ic.overflowPage, "table:"+ts.Name)
			}
			if len(ic.keys) < k {
				addIssue("WITHOUT ROWID table %s record arity %d < pk count %d", ts.Name, len(ic.keys), k)
				return
			}
			if prevClustered != nil {
				cmp := compareIndexKeyCount(prevClustered, ic.keys, k, ts.PKDesc)
				if cmp >= 0 {
					addIssue("WITHOUT ROWID table %s primary keys out of sort order at page %d", ts.Name, pgno)
				}
			}
			prevClustered = ic.keys

			logicalVals := decodeClusteredRow(ts, ic.keys)
			for ci, col := range ts.Columns {
				if col.NotNull && logicalVals[ci].IsNull() {
					addIssue("WITHOUT ROWID table %s violates NOT NULL on column %s", ts.Name, col.Name)
				}
			}
			checkStrictTableRowIntegrity(ts, "clustered row", logicalVals, addIssue)
			pk := extractPKFromClustered(ts, ic.keys)
			clusteredRows[canonicalRowKey(pk)] = logicalVals
		}

		switch pg.pageType {
		case PageTypeLeafIndex:
			for _, ic := range pg.indexLeaf {
				visitClustered(ic)
			}
		case PageTypeInteriorIndex:
			for _, ic := range pg.indexInterior {
				walkClustered(ic.leftChild, false)
				visitClustered(ic.entry)
			}
			walkClustered(pg.rightChild, false)
		default:
			addIssue("WITHOUT ROWID table %s page %d has non-index page type 0x%02x", ts.Name, pgno, pg.pageType)
		}
	}

	walkClustered(ts.RootPage, true)

	// Verify all secondary indexes on ts
	for _, idx := range ts.Indexes {
		extraPKCols, fullDesc, _ := withoutRowIDSecondaryLayout(ts, idx)
		wantArity := len(idx.ColIndices) + len(extraPKCols)
		expectedCount := len(clusteredRows)
		if idx.IsPartial {
			expectedCount = 0
			for _, tVals := range clusteredRows {
				matched, merr := indexRowMatchesWhere(ts, idx, 0, false, tVals)
				if merr != nil {
					addIssue("partial index %s WHERE evaluation failed: %v", idx.Name, merr)
				} else if matched {
					expectedCount++
				}
			}
		}
		indexCount := 0
		var prevKeys []Value

		var walkIdx func(pgno uint32, isRoot bool)
		walkIdx = func(pgno uint32, isRoot bool) {
			if !markPage(pgno, "index:"+idx.Name) {
				return
			}
			pg, err := p.parseBTreePage(pgno, true)
			if err != nil {
				addIssue("index %s page %d corrupt: %v", idx.Name, pgno, err)
				return
			}
			if !isRoot && pg.pageType == PageTypeLeafIndex && len(pg.indexLeaf) == 0 {
				addIssue("index %s non-root leaf page %d has 0 cells", idx.Name, pgno)
			}
			if !isRoot && pg.pageType == PageTypeInteriorIndex && len(pg.indexInterior) == 0 {
				addIssue("index %s non-root interior page %d has 0 cells", idx.Name, pgno)
			}

			visitEntry := func(ic indexCell) {
				if ic.overflowPage != 0 {
					markOverflow(ic.overflowPage, "index:"+idx.Name)
				}
				if len(ic.keys) != wantArity {
					addIssue("index %s entry arity %d != %d", idx.Name, len(ic.keys), wantArity)
					return
				}
				if prevKeys != nil {
					cmp := compareIndexKeyCount(prevKeys, ic.keys, wantArity, fullDesc)
					if cmp >= 0 {
						addIssue("index %s keys out of sort order at page %d", idx.Name, pgno)
					}
					if idx.Unique && len(idx.ColIndices) > 0 {
						allNonNull := true
						for j := 0; j < len(idx.ColIndices); j++ {
							if ic.keys[j].IsNull() || prevKeys[j].IsNull() {
								allNonNull = false
								break
							}
						}
						if allNonNull && compareIndexPrefix(ic.keys, prevKeys[:len(idx.ColIndices)], idx.Desc) == 0 {
							addIssue("unique index %s has duplicate key", idx.Name)
						}
					}
				}
				prevKeys = ic.keys
				indexCount++

				pkVals := extractPKFromWithoutRowIDSecondaryRecord(ts, idx, ic.keys)
				tVals, exists := clusteredRows[canonicalRowKey(pkVals)]
				if !exists {
					addIssue("PK row missing from WITHOUT ROWID table %s but present in index %s", ts.Name, idx.Name)
					return
				}
				if idx.IsPartial {
					matched, merr := indexRowMatchesWhere(ts, idx, 0, false, tVals)
					if merr != nil || !matched {
						addIssue("PK row in partial index %s does not satisfy index WHERE predicate", idx.Name)
						return
					}
				}
				wantKeys, kerr := evalIndexKeyCols(ts, idx, 0, false, tVals)
				if kerr != nil {
					addIssue("index %s expression evaluation failed: %v", idx.Name, kerr)
					return
				}
				for j, want := range wantKeys {
					if CompareValues(ic.keys[j], want) != 0 {
						addIssue("index %s column %d value mismatch against WITHOUT ROWID table %s", idx.Name, j, ts.Name)
					}
				}
			}

			switch pg.pageType {
			case PageTypeLeafIndex:
				for _, ic := range pg.indexLeaf {
					visitEntry(ic)
				}
			case PageTypeInteriorIndex:
				for _, ic := range pg.indexInterior {
					walkIdx(ic.leftChild, false)
					visitEntry(ic.entry)
				}
				walkIdx(pg.rightChild, false)
			default:
				addIssue("index %s page %d has non-index page type 0x%02x", idx.Name, pgno, pg.pageType)
			}
		}

		walkIdx(idx.RootPage, true)
		if indexCount != expectedCount {
			addIssue("row count mismatch between WITHOUT ROWID table %s (%d expected) and index %s (%d)",
				ts.Name, expectedCount, idx.Name, indexCount)
		}
	}
}
