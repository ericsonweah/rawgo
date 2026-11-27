package sqlite

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync/atomic"
)

const (
	rtreeMaxEntries = 16
	rtreeMinEntries = 6
)

// Atomic telemetry counters for the most recent R-Tree spatial scan (used by tests & diagnostics).
var (
	lastRTreeNodesVisited atomic.Int64
	lastRTreeTotalNodes   atomic.Int64
	lastRTreeMaxLevel     atomic.Int64
)

// RTreeScanStats summarizes node-traversal pruning for the last R-Tree query executed.
type RTreeScanStats struct {
	NodesVisited int64
	TotalNodes   int64
	TreeHeight   int64 // 1 = leaf-only root (level 0), >= 2 = multi-level directory hierarchy
}

// LastRTreeScanStats returns traversal statistics from the most recent R-Tree query.
func LastRTreeScanStats() RTreeScanStats {
	return RTreeScanStats{
		NodesVisited: lastRTreeNodesVisited.Load(),
		TotalNodes:   lastRTreeTotalNodes.Load(),
		TreeHeight:   lastRTreeMaxLevel.Load() + 1,
	}
}

func isSupportedRTreeModule(mod string) bool {
	switch strings.ToLower(strings.TrimSpace(mod)) {
	case "rtree", "rawgo_rtree", "rtree_i32":
		return true
	default:
		return false
	}
}

func isRTreeVTab(vt *vtabSchema) bool {
	if vt == nil {
		return false
	}
	return strings.EqualFold(vt.Module, "rawgo_rtree") || isSupportedRTreeModule(vt.OriginalModule)
}

func rtreeDimensions(vt *vtabSchema) int {
	if vt != nil && vt.AuxColStart > 0 {
		return (vt.AuxColStart - 1) / 2
	}
	return (len(vt.Columns) - 1) / 2
}

func rtreeCoordColLimit(vt *vtabSchema) int {
	if vt != nil && vt.AuxColStart > 0 && vt.AuxColStart <= len(vt.Columns) {
		return vt.AuxColStart
	}
	return len(vt.Columns)
}

func rtreeAuxColCount(vt *vtabSchema) int {
	lim := rtreeCoordColLimit(vt)
	if lim >= len(vt.Columns) {
		return 0
	}
	return len(vt.Columns) - lim
}

func rtreeRowIDTableName(vtabName string) string { return vtabName + "_rowid" }
func rtreeNodesTableName(vtabName string) string { return vtabName + "_nodes" }
func rtreeMetaTableName(vtabName string) string  { return vtabName + "_meta" }

func isVirtualShadowTable(cat *catalog, tblName string) bool {
	if cat == nil || len(cat.vtabs) == 0 {
		return false
	}
	low := strings.ToLower(tblName)
	for _, vt := range cat.vtabs {
		base := strings.ToLower(vt.Name)
		if isRTreeVTab(vt) {
			switch low {
			case base + "_rowid", base + "_boxes", base + "_nodes", base + "_meta":
				return true
			}
		} else {
			switch low {
			case base + "_content", base + "_doclen", base + "_postings", base + "_meta":
				return true
			}
		}
	}
	return false
}

func buildRTreeVTabSchemaFromAST(schemaRowID int64, rawSQL string, stmt *CreateVirtualTableStmt) (*vtabSchema, error) {
	nCols := len(stmt.Columns)
	auxStart := nCols
	seenAux := false
	for i, c := range stmt.Columns {
		if c.IsAux {
			if i == 0 {
				return nil, fmt.Errorf("%w: R-Tree integer primary key column %s cannot be auxiliary (+)", ErrSyntax, c.Name)
			}
			if !seenAux {
				auxStart = i
				seenAux = true
			}
		} else if seenAux {
			return nil, fmt.Errorf("%w: R-Tree coordinate column %s cannot follow +auxiliary columns", ErrSyntax, c.Name)
		}
	}
	if auxStart < 3 || auxStart > 11 || auxStart%2 == 0 {
		return nil, fmt.Errorf("%w: Wrong number of columns for an rtree table (got %d coordinate columns; expected 1 + 2*D for 1 <= D <= 5)", ErrSyntax, auxStart)
	}
	colNames := make([]string, nCols)
	colIdx := make(map[string]int, nCols)
	for i, c := range stmt.Columns {
		low := strings.ToLower(c.Name)
		if i > 0 && isRowIDPseudoCol(low) {
			return nil, fmt.Errorf("%w: reserved R-Tree column name %s", ErrSyntax, c.Name)
		}
		if _, exists := colIdx[low]; exists {
			return nil, fmt.Errorf("%w: duplicate column name %s", ErrSyntax, c.Name)
		}
		colNames[i] = c.Name
		colIdx[low] = i
	}
	origMod := strings.ToLower(strings.TrimSpace(stmt.Module))
	if origMod == "rawgo_rtree" {
		origMod = "rtree"
	}
	return &vtabSchema{
		SchemaRowID:    schemaRowID,
		Name:           stmt.Name,
		Module:         "rawgo_rtree",
		OriginalModule: origMod,
		Columns:        stmt.Columns,
		ColNames:       colNames,
		ColIndex:       colIdx,
		AuxColStart:    auxStart,
		SQL:            rawSQL,
	}, nil
}

func countVTabRows(p *pager, cat *catalog, vt *vtabSchema) (int64, error) {
	if isRTreeVTab(vt) {
		rowTS := cat.tables[strings.ToLower(rtreeRowIDTableName(vt.Name))]
		if rowTS == nil {
			return 0, nil
		}
		var count int64
		err := p.tableScan(rowTS.RootPage, func(_ int64, _ []byte) (bool, error) {
			count++
			return true, nil
		})
		return count, err
	}
	return countFTSRows(p, cat, vt)
}

// ============================================================================
// R-Tree Bounding Box & Node Binary Encoding
// ============================================================================

type rtreeBox struct {
	mins []float64
	maxs []float64
}

type rtreeEntry struct {
	id  int64 // leaf: entry rowid; internal node (level > 0): child nodeno
	box rtreeBox
}

type rtreeNode struct {
	nodeno  int64
	level   int // 0 = leaf, >= 1 = internal directory node
	parent  int64
	entries []rtreeEntry
}

func cloneRTreeBox(b rtreeBox) rtreeBox {
	mins := make([]float64, len(b.mins))
	maxs := make([]float64, len(b.maxs))
	copy(mins, b.mins)
	copy(maxs, b.maxs)
	return rtreeBox{mins: mins, maxs: maxs}
}

func combineRTreeBoxes(a, b rtreeBox) rtreeBox {
	d := len(a.mins)
	mins := make([]float64, d)
	maxs := make([]float64, d)
	for i := 0; i < d; i++ {
		mins[i] = min(a.mins[i], b.mins[i])
		maxs[i] = max(a.maxs[i], b.maxs[i])
	}
	return rtreeBox{mins: mins, maxs: maxs}
}

func computeEntriesMBR(entries []rtreeEntry, dims int) rtreeBox {
	if len(entries) == 0 {
		return rtreeBox{
			mins: make([]float64, dims),
			maxs: make([]float64, dims),
		}
	}
	mbr := cloneRTreeBox(entries[0].box)
	for i := 1; i < len(entries); i++ {
		for d := 0; d < dims; d++ {
			if entries[i].box.mins[d] < mbr.mins[d] {
				mbr.mins[d] = entries[i].box.mins[d]
			}
			if entries[i].box.maxs[d] > mbr.maxs[d] {
				mbr.maxs[d] = entries[i].box.maxs[d]
			}
		}
	}
	return mbr
}

func rtreeHyperVolume(b rtreeBox) float64 {
	vol := 1.0
	for i := range b.mins {
		span := b.maxs[i] - b.mins[i]
		if span < 0 {
			return 0
		}
		vol *= span
	}
	return vol
}

func rtreeMargin(b rtreeBox) float64 {
	sum := 0.0
	for i := range b.mins {
		span := b.maxs[i] - b.mins[i]
		if span > 0 {
			sum += span
		}
	}
	return sum
}

func rtreeEnlargement(mbr, add rtreeBox) (volDiff float64, marginDiff float64) {
	comb := combineRTreeBoxes(mbr, add)
	return rtreeHyperVolume(comb) - rtreeHyperVolume(mbr), rtreeMargin(comb) - rtreeMargin(mbr)
}

func encodeRTreeEntries(entries []rtreeEntry, dims int) []byte {
	entryBytes := 8 + 16*dims
	buf := make([]byte, 3+len(entries)*entryBytes)
	binary.BigEndian.PutUint16(buf[0:2], uint16(len(entries)))
	buf[2] = byte(dims)
	off := 3
	for _, e := range entries {
		binary.BigEndian.PutUint64(buf[off:off+8], uint64(e.id))
		off += 8
		for d := 0; d < dims; d++ {
			binary.BigEndian.PutUint64(buf[off:off+8], math.Float64bits(e.box.mins[d]))
			binary.BigEndian.PutUint64(buf[off+8:off+16], math.Float64bits(e.box.maxs[d]))
			off += 16
		}
	}
	return buf
}

func decodeRTreeEntries(raw []byte, expectedDims int) ([]rtreeEntry, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) < 3 {
		return nil, fmt.Errorf("%w: truncated R-Tree node blob", ErrCorruptRecord)
	}
	count := int(binary.BigEndian.Uint16(raw[0:2]))
	dims := int(raw[2])
	if dims != expectedDims || dims < 1 || dims > 5 {
		return nil, fmt.Errorf("%w: R-Tree node dimension mismatch (%d vs %d)", ErrCorruptRecord, dims, expectedDims)
	}
	entryBytes := 8 + 16*dims
	if len(raw) < 3+count*entryBytes {
		return nil, fmt.Errorf("%w: truncated R-Tree node entries", ErrCorruptRecord)
	}
	entries := make([]rtreeEntry, count)
	off := 3
	for i := 0; i < count; i++ {
		id := int64(binary.BigEndian.Uint64(raw[off : off+8]))
		off += 8
		mins := make([]float64, dims)
		maxs := make([]float64, dims)
		for d := 0; d < dims; d++ {
			mins[d] = math.Float64frombits(binary.BigEndian.Uint64(raw[off : off+8]))
			maxs[d] = math.Float64frombits(binary.BigEndian.Uint64(raw[off+8 : off+16]))
			off += 16
		}
		entries[i] = rtreeEntry{id: id, box: rtreeBox{mins: mins, maxs: maxs}}
	}
	return entries, nil
}

// ============================================================================
// Shadow B-Tree DDL & Metadata Persistence
// ============================================================================

type rtreeShadowHandles struct {
	rowTS   *tableSchema
	nodesTS *tableSchema
	metaTS  *tableSchema
	dims    int
}

func (e *Engine) getRTreeShadowHandles(vt *vtabSchema) (*rtreeShadowHandles, error) {
	rowTS := e.catalog.tables[strings.ToLower(rtreeRowIDTableName(vt.Name))]
	nodesTS := e.catalog.tables[strings.ToLower(rtreeNodesTableName(vt.Name))]
	metaTS := e.catalog.tables[strings.ToLower(rtreeMetaTableName(vt.Name))]
	if rowTS == nil || nodesTS == nil || metaTS == nil {
		return nil, fmt.Errorf("%w: missing R-Tree shadow B-Tree tables for %s", ErrCorruptPage, vt.Name)
	}
	return &rtreeShadowHandles{
		rowTS:   rowTS,
		nodesTS: nodesTS,
		metaTS:  metaTS,
		dims:    rtreeDimensions(vt),
	}, nil
}

func (e *Engine) execCreateRTreeVirtualTable(stmt *CreateVirtualTableStmt) error {
	vt, err := buildRTreeVTabSchemaFromAST(0, stmt.RawSQL, stmt)
	if err != nil {
		return err
	}
	dims := rtreeDimensions(vt)

	shadowNames := []string{
		rtreeRowIDTableName(vt.Name),
		rtreeNodesTableName(vt.Name),
		rtreeMetaTableName(vt.Name),
	}
	for _, sn := range shadowNames {
		if e.catalog.tables[strings.ToLower(sn)] != nil {
			return fmt.Errorf("sqlite: shadow table %s already exists", sn)
		}
	}

	// 1. <name>_rowid(id INTEGER PRIMARY KEY, leaf_nodeno INTEGER, c0 REAL, c1 REAL, ..., a0, a1, ...)
	var rowCols strings.Builder
	rowCols.WriteString("id INTEGER PRIMARY KEY, leaf_nodeno INTEGER")
	for i := 0; i < 2*dims; i++ {
		fmt.Fprintf(&rowCols, ", c%d REAL", i)
	}
	auxCount := rtreeAuxColCount(vt)
	for i := 0; i < auxCount; i++ {
		fmt.Fprintf(&rowCols, ", a%d", i)
	}
	rowDDL := fmt.Sprintf("CREATE TABLE %s(%s)", formatSQLIdent(rtreeRowIDTableName(vt.Name)), rowCols.String())
	if err := e.execInternalShadowDDL(rowDDL); err != nil {
		return err
	}

	// 2. <name>_nodes(nodeno INTEGER PRIMARY KEY, level INTEGER, parent INTEGER, entries BLOB)
	nodesDDL := fmt.Sprintf(
		"CREATE TABLE %s(nodeno INTEGER PRIMARY KEY, level INTEGER, parent INTEGER, entries BLOB)",
		formatSQLIdent(rtreeNodesTableName(vt.Name)),
	)
	if err := e.execInternalShadowDDL(nodesDDL); err != nil {
		return err
	}

	// 3. <name>_meta(k TEXT, v TEXT)
	metaDDL := fmt.Sprintf("CREATE TABLE %s(k TEXT, v TEXT)", formatSQLIdent(rtreeMetaTableName(vt.Name)))
	if err := e.execInternalShadowDDL(metaDDL); err != nil {
		return err
	}

	// Initialize empty root leaf node (nodeno = 1, level = 0, parent = 0)
	nodesTS := e.catalog.tables[strings.ToLower(rtreeNodesTableName(vt.Name))]
	if nodesTS != nil {
		initRoot := &rtreeNode{nodeno: 1, level: 0, parent: 0}
		if err := e.putRTreeNode(nodesTS, dims, initRoot); err != nil {
			return err
		}
	}

	metaTS := e.catalog.tables[strings.ToLower(rtreeMetaTableName(vt.Name))]
	if metaTS != nil {
		if err := e.writeRTreeMetaState(metaTS, vt.OriginalModule, dims, 1, 2, vt.ColNames); err != nil {
			return err
		}
	}

	// 4. Persist virtual table definition in sqlite_schema with rootpage = 0 and USING rawgo_rtree(...)
	if _, err := e.pager.insertSchemaEntry("table", vt.Name, vt.Name, 0, TextValue(vt.SQL)); err != nil {
		return err
	}
	return e.reloadCatalog()
}

func (e *Engine) execDropRTreeVirtualTable(vt *vtabSchema) error {
	shadows := []string{
		rtreeNodesTableName(vt.Name),
		rtreeRowIDTableName(vt.Name),
		rtreeMetaTableName(vt.Name),
	}
	for _, sh := range shadows {
		if e.catalog.tables[strings.ToLower(sh)] != nil {
			if err := e.execDropTable(&DropTableStmt{Name: sh, IfExists: true}); err != nil {
				return err
			}
		}
	}
	if err := e.pager.deleteSchemaEntry(vt.SchemaRowID); err != nil {
		return err
	}
	return e.reloadCatalog()
}

func (e *Engine) readRTreeMetaState(sh *rtreeShadowHandles) (rootNodeNo int64, nextNodeNo int64, err error) {
	rootNodeNo = 1
	nextNodeNo = 2
	err = e.pager.tableScan(sh.metaTS.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, decErr := decodeTableRow(sh.metaTS, rowid, payload)
		if decErr != nil || len(vals) < 2 {
			return true, nil
		}
		switch strings.ToLower(vals[0].AsString()) {
		case "root_nodeno":
			if v, pErr := strconv.ParseInt(vals[1].AsString(), 10, 64); pErr == nil && v >= 1 {
				rootNodeNo = v
			}
		case "next_nodeno":
			if v, pErr := strconv.ParseInt(vals[1].AsString(), 10, 64); pErr == nil && v >= 2 {
				nextNodeNo = v
			}
		}
		return true, nil
	})
	return rootNodeNo, nextNodeNo, err
}

func (e *Engine) writeRTreeMetaState(metaTS *tableSchema, origModule string, dims int, rootNodeNo, nextNodeNo int64, colNames []string) error {
	var rowIDs []int64
	_ = e.pager.tableScan(metaTS.RootPage, func(rowid int64, _ []byte) (bool, error) {
		rowIDs = append(rowIDs, rowid)
		return true, nil
	})
	for _, id := range rowIDs {
		if _, err := e.pager.tableDelete(metaTS.RootPage, id); err != nil {
			return err
		}
	}
	pairs := [][2]string{
		{"module", origModule},
		{"dimensions", strconv.Itoa(dims)},
		{"root_nodeno", strconv.FormatInt(rootNodeNo, 10)},
		{"next_nodeno", strconv.FormatInt(nextNodeNo, 10)},
		{"columns", strings.Join(colNames, ",")},
	}
	for i, kv := range pairs {
		rec := encodeTableRow(metaTS, []Value{TextValue(kv[0]), TextValue(kv[1])})
		if _, err := e.pager.tableInsert(metaTS.RootPage, int64(i+1), rec, true); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) getRTreeNode(nodesTS *tableSchema, dims int, nodeno int64) (*rtreeNode, error) {
	payload, ok, err := e.pager.tableGet(nodesTS.RootPage, nodeno)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%w: missing R-Tree node %d", ErrCorruptPage, nodeno)
	}
	vals, err := decodeTableRow(nodesTS, nodeno, payload)
	if err != nil || len(vals) < 4 {
		return nil, fmt.Errorf("%w: corrupt R-Tree node %d record", ErrCorruptRecord, nodeno)
	}
	var rawEntries []byte
	if vals[3].Kind() == KindBlob {
		rawEntries = vals[3].blob
	}
	entries, err := decodeRTreeEntries(rawEntries, dims)
	if err != nil {
		return nil, err
	}
	return &rtreeNode{
		nodeno:  nodeno,
		level:   int(vals[1].Int64()),
		parent:  vals[2].Int64(),
		entries: entries,
	}, nil
}

func (e *Engine) putRTreeNode(nodesTS *tableSchema, dims int, node *rtreeNode) error {
	blob := encodeRTreeEntries(node.entries, dims)
	row := []Value{
		IntValue(node.nodeno),
		IntValue(int64(node.level)),
		IntValue(node.parent),
		BlobValue(blob),
	}
	_, err := e.pager.tableInsert(nodesTS.RootPage, node.nodeno, encodeTableRow(nodesTS, row), true)
	return err
}

func (e *Engine) putRTreeRowRecord(sh *rtreeShadowHandles, id int64, leafNodeNo int64, box rtreeBox, auxVals []Value) error {
	totalCols := len(sh.rowTS.Columns)
	if totalCols < 2+2*sh.dims {
		totalCols = 2 + 2*sh.dims
	}
	row := make([]Value, totalCols)
	row[0] = IntValue(id)
	row[1] = IntValue(leafNodeNo)
	for d := 0; d < sh.dims; d++ {
		row[2+2*d] = FloatValue(box.mins[d])
		row[2+2*d+1] = FloatValue(box.maxs[d])
	}
	baseOff := 2 + 2*sh.dims
	for i := baseOff; i < totalCols; i++ {
		ai := i - baseOff
		if ai < len(auxVals) {
			row[i] = auxVals[ai]
		} else {
			row[i] = NullValue()
		}
	}
	_, err := e.pager.tableInsert(sh.rowTS.RootPage, id, encodeTableRow(sh.rowTS, row), true)
	return err
}

func (e *Engine) updateRTreeRowLeafPtr(sh *rtreeShadowHandles, id int64, newLeafNodeNo int64) error {
	payload, ok, err := e.pager.tableGet(sh.rowTS.RootPage, id)
	if err != nil || !ok {
		return err
	}
	vals, err := decodeTableRow(sh.rowTS, id, payload)
	if err != nil || len(vals) < 2 {
		return err
	}
	vals[1] = IntValue(newLeafNodeNo)
	_, err = e.pager.tableInsert(sh.rowTS.RootPage, id, encodeTableRow(sh.rowTS, vals), true)
	return err
}

// ============================================================================
// Guttman Quadratic-Split Hierarchical R-Tree Maintenance
// ============================================================================

// rtreeQuadraticSplit partitions > rtreeMaxEntries entries into two balanced groups
// using Guttman's (1984) Quadratic Split algorithm (PickSeeds + PickNext).
func rtreeQuadraticSplit(entries []rtreeEntry, dims int) ([]rtreeEntry, []rtreeEntry) {
	n := len(entries)
	seedA, seedB := 0, 1
	bestWaste := -math.MaxFloat64
	bestMargin := -math.MaxFloat64

	for i := 0; i < n; i++ {
		volI := rtreeHyperVolume(entries[i].box)
		for j := i + 1; j < n; j++ {
			comb := combineRTreeBoxes(entries[i].box, entries[j].box)
			waste := rtreeHyperVolume(comb) - volI - rtreeHyperVolume(entries[j].box)
			marg := rtreeMargin(comb)
			if waste > bestWaste || (waste == bestWaste && marg > bestMargin) {
				bestWaste = waste
				bestMargin = marg
				seedA = i
				seedB = j
			}
		}
	}

	assigned := make([]bool, n)
	assigned[seedA] = true
	assigned[seedB] = true

	groupA := make([]rtreeEntry, 0, n-rtreeMinEntries)
	groupB := make([]rtreeEntry, 0, n-rtreeMinEntries)
	groupA = append(groupA, entries[seedA])
	groupB = append(groupB, entries[seedB])

	mbrA := cloneRTreeBox(entries[seedA].box)
	mbrB := cloneRTreeBox(entries[seedB].box)
	remaining := n - 2

	for remaining > 0 {
		if len(groupA)+remaining == rtreeMinEntries {
			for i := 0; i < n; i++ {
				if !assigned[i] {
					groupA = append(groupA, entries[i])
					assigned[i] = true
				}
			}
			break
		}
		if len(groupB)+remaining == rtreeMinEntries {
			for i := 0; i < n; i++ {
				if !assigned[i] {
					groupB = append(groupB, entries[i])
					assigned[i] = true
				}
			}
			break
		}

		bestIdx := -1
		bestDiff := -1.0
		bestMargDiff := -1.0
		var chosenEnlA, chosenEnlB, chosenMargA, chosenMargB float64

		for i := 0; i < n; i++ {
			if assigned[i] {
				continue
			}
			enlA, margA := rtreeEnlargement(mbrA, entries[i].box)
			enlB, margB := rtreeEnlargement(mbrB, entries[i].box)
			diff := math.Abs(enlA - enlB)
			mdiff := math.Abs(margA - margB)
			if diff > bestDiff || (diff == bestDiff && mdiff > bestMargDiff) {
				bestDiff = diff
				bestMargDiff = mdiff
				bestIdx = i
				chosenEnlA, chosenEnlB = enlA, enlB
				chosenMargA, chosenMargB = margA, margB
			}
		}

		assigned[bestIdx] = true
		remaining--
		pick := entries[bestIdx]

		chooseA := false
		if chosenEnlA != chosenEnlB {
			chooseA = chosenEnlA < chosenEnlB
		} else if chosenMargA != chosenMargB {
			chooseA = chosenMargA < chosenMargB
		} else {
			volA := rtreeHyperVolume(mbrA)
			volB := rtreeHyperVolume(mbrB)
			if volA != volB {
				chooseA = volA < volB
			} else {
				chooseA = len(groupA) <= len(groupB)
			}
		}

		if chooseA {
			groupA = append(groupA, pick)
			mbrA = combineRTreeBoxes(mbrA, pick.box)
		} else {
			groupB = append(groupB, pick)
			mbrB = combineRTreeBoxes(mbrB, pick.box)
		}
	}

	return groupA, groupB
}

func (e *Engine) rtreeChooseSubtreeAtLevel(sh *rtreeShadowHandles, rootNodeNo int64, box rtreeBox, targetLevel int) (*rtreeNode, error) {
	cur, err := e.getRTreeNode(sh.nodesTS, sh.dims, rootNodeNo)
	if err != nil {
		return nil, err
	}
	for cur.level > targetLevel {
		if len(cur.entries) == 0 {
			break
		}
		var bestIdx int
		if cur.level == 1 && targetLevel == 0 {
			bestIdx = rtreeChooseRStarLeafIdx(cur.entries, box)
		} else {
			bestIdx = 0
			bestEnl, bestMarg := rtreeEnlargement(cur.entries[0].box, box)
			bestVol := rtreeHyperVolume(cur.entries[0].box)
			for i := 1; i < len(cur.entries); i++ {
				enl, marg := rtreeEnlargement(cur.entries[i].box, box)
				vol := rtreeHyperVolume(cur.entries[i].box)
				if enl < bestEnl || (enl == bestEnl && (vol < bestVol || (vol == bestVol && marg < bestMarg))) {
					bestIdx = i
					bestEnl = enl
					bestMarg = marg
					bestVol = vol
				}
			}
		}
		cur, err = e.getRTreeNode(sh.nodesTS, sh.dims, cur.entries[bestIdx].id)
		if err != nil {
			return nil, err
		}
	}
	return cur, nil
}

func (e *Engine) rtreeInsertAtLevel(
	vt *vtabSchema,
	sh *rtreeShadowHandles,
	rootNodeNo *int64,
	nextNodeNo *int64,
	entry rtreeEntry,
	targetLevel int,
) (leafNodeNo int64, metaDirty bool, err error) {
	target, err := e.rtreeChooseSubtreeAtLevel(sh, *rootNodeNo, entry.box, targetLevel)
	if err != nil {
		return 0, false, err
	}
	target.entries = append(target.entries, entry)
	leafNodeNo = target.nodeno

	// If inserting an internal subtree entry, reparent that child to target.
	if targetLevel > 0 {
		child, cErr := e.getRTreeNode(sh.nodesTS, sh.dims, entry.id)
		if cErr != nil {
			return 0, false, cErr
		}
		child.parent = target.nodeno
		if err := e.putRTreeNode(sh.nodesTS, sh.dims, child); err != nil {
			return 0, false, err
		}
	}

	cur := target
	var splitSibling *rtreeNode

	for {
		if len(cur.entries) > rtreeMaxEntries {
			gA, gB := rtreeRStarSplit(cur.entries, sh.dims)
			cur.entries = gA

			sibNo := *nextNodeNo
			*nextNodeNo++
			metaDirty = true
			splitSibling = &rtreeNode{
				nodeno:  sibNo,
				level:   cur.level,
				parent:  cur.parent,
				entries: gB,
			}

			if cur.level == 0 {
				for _, moved := range gB {
					if moved.id == entry.id && targetLevel == 0 {
						leafNodeNo = sibNo
					} else {
						if err := e.updateRTreeRowLeafPtr(sh, moved.id, sibNo); err != nil {
							return 0, false, err
						}
					}
				}
			} else {
				for _, movedChild := range gB {
					chNode, cErr := e.getRTreeNode(sh.nodesTS, sh.dims, movedChild.id)
					if cErr != nil {
						return 0, false, cErr
					}
					chNode.parent = sibNo
					if err := e.putRTreeNode(sh.nodesTS, sh.dims, chNode); err != nil {
						return 0, false, err
					}
				}
			}
		} else {
			splitSibling = nil
		}

		if cur.parent == 0 {
			// Reached root.
			if splitSibling == nil {
				if err := e.putRTreeNode(sh.nodesTS, sh.dims, cur); err != nil {
					return 0, false, err
				}
				break
			}
			// Grow tree height by creating a new root over cur and splitSibling.
			newRootNo := *nextNodeNo
			*nextNodeNo++
			metaDirty = true

			cur.parent = newRootNo
			splitSibling.parent = newRootNo
			if err := e.putRTreeNode(sh.nodesTS, sh.dims, cur); err != nil {
				return 0, false, err
			}
			if err := e.putRTreeNode(sh.nodesTS, sh.dims, splitSibling); err != nil {
				return 0, false, err
			}

			newRoot := &rtreeNode{
				nodeno: newRootNo,
				level:  cur.level + 1,
				parent: 0,
				entries: []rtreeEntry{
					{id: cur.nodeno, box: computeEntriesMBR(cur.entries, sh.dims)},
					{id: splitSibling.nodeno, box: computeEntriesMBR(splitSibling.entries, sh.dims)},
				},
			}
			if err := e.putRTreeNode(sh.nodesTS, sh.dims, newRoot); err != nil {
				return 0, false, err
			}
			*rootNodeNo = newRootNo
			break
		}

		if err := e.putRTreeNode(sh.nodesTS, sh.dims, cur); err != nil {
			return 0, false, err
		}
		if splitSibling != nil {
			if err := e.putRTreeNode(sh.nodesTS, sh.dims, splitSibling); err != nil {
				return 0, false, err
			}
		}

		parentNode, pErr := e.getRTreeNode(sh.nodesTS, sh.dims, cur.parent)
		if pErr != nil {
			return 0, false, pErr
		}
		curMBR := computeEntriesMBR(cur.entries, sh.dims)
		updated := false
		for i := range parentNode.entries {
			if parentNode.entries[i].id == cur.nodeno {
				parentNode.entries[i].box = curMBR
				updated = true
				break
			}
		}
		if !updated {
			parentNode.entries = append(parentNode.entries, rtreeEntry{id: cur.nodeno, box: curMBR})
		}
		if splitSibling != nil {
			parentNode.entries = append(parentNode.entries, rtreeEntry{
				id:  splitSibling.nodeno,
				box: computeEntriesMBR(splitSibling.entries, sh.dims),
			})
		}
		cur = parentNode
	}

	return leafNodeNo, metaDirty, nil
}

func (e *Engine) insertRTreeBox(
	vt *vtabSchema,
	sh *rtreeShadowHandles,
	rootNodeNo *int64,
	nextNodeNo *int64,
	id int64,
	box rtreeBox,
	auxVals []Value,
) (bool, error) {
	entry := rtreeEntry{id: id, box: cloneRTreeBox(box)}
	leafNodeNo, metaDirty, err := e.rtreeInsertAtLevel(vt, sh, rootNodeNo, nextNodeNo, entry, 0)
	if err != nil {
		return false, err
	}
	if err := e.putRTreeRowRecord(sh, id, leafNodeNo, box, auxVals); err != nil {
		return metaDirty, err
	}
	return metaDirty, nil
}

func (e *Engine) deleteRTreeBox(
	vt *vtabSchema,
	sh *rtreeShadowHandles,
	rootNodeNo *int64,
	nextNodeNo *int64,
	id int64,
) (deleted bool, metaDirty bool, err error) {
	payload, exists, err := e.pager.tableGet(sh.rowTS.RootPage, id)
	if err != nil || !exists {
		return false, false, err
	}
	vals, err := decodeTableRow(sh.rowTS, id, payload)
	if err != nil || len(vals) < 2 {
		return false, false, err
	}
	leafNo := vals[1].Int64()

	leaf, err := e.getRTreeNode(sh.nodesTS, sh.dims, leafNo)
	if err != nil {
		return false, false, err
	}

	removed := false
	for i := range leaf.entries {
		if leaf.entries[i].id == id {
			leaf.entries = append(leaf.entries[:i], leaf.entries[i+1:]...)
			removed = true
			break
		}
	}
	if !removed {
		// Defensive fallback: locate leaf containing id across _nodes.
		_ = e.pager.tableScan(sh.nodesTS.RootPage, func(nodeno int64, npayload []byte) (bool, error) {
			n, nErr := e.getRTreeNode(sh.nodesTS, sh.dims, nodeno)
			if nErr != nil || n.level != 0 {
				return true, nil
			}
			for i := range n.entries {
				if n.entries[i].id == id {
					n.entries = append(n.entries[:i], n.entries[i+1:]...)
					leaf = n
					removed = true
					return false, nil
				}
			}
			return true, nil
		})
	}

	if _, err := e.pager.tableDelete(sh.rowTS.RootPage, id); err != nil {
		return false, false, err
	}
	if !removed {
		return true, false, nil
	}

	// Guttman CondenseTree: eliminate underflowed non-root nodes and reinsert their entries.
	type orphanItem struct {
		level int
		entry rtreeEntry
	}
	var orphans []orphanItem

	cur := leaf
	for cur.parent != 0 {
		parentNode, pErr := e.getRTreeNode(sh.nodesTS, sh.dims, cur.parent)
		if pErr != nil {
			return true, metaDirty, pErr
		}
		if len(cur.entries) < rtreeMinEntries {
			for _, oe := range cur.entries {
				orphans = append(orphans, orphanItem{level: cur.level, entry: oe})
			}
			if _, err := e.pager.tableDelete(sh.nodesTS.RootPage, cur.nodeno); err != nil {
				return true, metaDirty, err
			}
			for i := range parentNode.entries {
				if parentNode.entries[i].id == cur.nodeno {
					parentNode.entries = append(parentNode.entries[:i], parentNode.entries[i+1:]...)
					break
				}
			}
		} else {
			if err := e.putRTreeNode(sh.nodesTS, sh.dims, cur); err != nil {
				return true, metaDirty, err
			}
			curMBR := computeEntriesMBR(cur.entries, sh.dims)
			for i := range parentNode.entries {
				if parentNode.entries[i].id == cur.nodeno {
					parentNode.entries[i].box = curMBR
					break
				}
			}
		}
		cur = parentNode
	}

	// Persist updated root before reinserting orphans.
	if err := e.putRTreeNode(sh.nodesTS, sh.dims, cur); err != nil {
		return true, metaDirty, err
	}

	// Reinsert orphaned entries from highest level down to leaf level 0.
	for i := len(orphans) - 1; i >= 0; i-- {
		oi := orphans[i]
		leafPtr, md, iErr := e.rtreeInsertAtLevel(vt, sh, rootNodeNo, nextNodeNo, oi.entry, oi.level)
		if iErr != nil {
			return true, metaDirty, iErr
		}
		if md {
			metaDirty = true
		}
		if oi.level == 0 {
			if err := e.updateRTreeRowLeafPtr(sh, oi.entry.id, leafPtr); err != nil {
				return true, metaDirty, err
			}
		}
	}

	// Collapse single-child internal root if applicable.
	rootNode, err := e.getRTreeNode(sh.nodesTS, sh.dims, *rootNodeNo)
	if err != nil {
		return true, metaDirty, err
	}
	for rootNode.level > 0 && len(rootNode.entries) == 1 {
		childNo := rootNode.entries[0].id
		childNode, cErr := e.getRTreeNode(sh.nodesTS, sh.dims, childNo)
		if cErr != nil {
			return true, metaDirty, cErr
		}
		if _, err := e.pager.tableDelete(sh.nodesTS.RootPage, rootNode.nodeno); err != nil {
			return true, metaDirty, err
		}
		childNode.parent = 0
		if err := e.putRTreeNode(sh.nodesTS, sh.dims, childNode); err != nil {
			return true, metaDirty, err
		}
		*rootNodeNo = childNo
		metaDirty = true
		rootNode = childNode
	}
	if rootNode.level > 0 && len(rootNode.entries) == 0 {
		rootNode.level = 0
		if err := e.putRTreeNode(sh.nodesTS, sh.dims, rootNode); err != nil {
			return true, metaDirty, err
		}
	}

	return true, metaDirty, nil
}

// ============================================================================
// R-Tree DML: INSERT, UPDATE, DELETE
// ============================================================================

func parseAndValidateRTreeBox(vt *vtabSchema, coordVals []Value) (rtreeBox, error) {
	dims := rtreeDimensions(vt)
	if len(coordVals) != 2*dims {
		return rtreeBox{}, fmt.Errorf("%w: expected %d coordinate values for %s", ErrSyntax, 2*dims, vt.Name)
	}
	mins := make([]float64, dims)
	maxs := make([]float64, dims)
	roundI32 := strings.EqualFold(vt.OriginalModule, "rtree_i32")

	for d := 0; d < dims; d++ {
		minV := coordVals[2*d]
		maxV := coordVals[2*d+1]
		var minF, maxF float64
		if !minV.IsNull() {
			nv := toNumericValue(minV)
			if nv.Kind() != KindInt64 && nv.Kind() != KindFloat64 {
				return rtreeBox{}, fmt.Errorf("%w: non-numeric coordinate on %s.%s", ErrTypeMismatch, vt.Name, vt.ColNames[1+2*d])
			}
			minF = nv.Float64()
		}
		if !maxV.IsNull() {
			nv := toNumericValue(maxV)
			if nv.Kind() != KindInt64 && nv.Kind() != KindFloat64 {
				return rtreeBox{}, fmt.Errorf("%w: non-numeric coordinate on %s.%s", ErrTypeMismatch, vt.Name, vt.ColNames[2+2*d])
			}
			maxF = nv.Float64()
		}
		if math.IsNaN(minF) || math.IsNaN(maxF) || math.IsInf(minF, 0) || math.IsInf(maxF, 0) {
			return rtreeBox{}, fmt.Errorf("%w: invalid non-finite R-Tree coordinate on %s", ErrConstraint, vt.Name)
		}
		if roundI32 {
			minF = math.Trunc(minF)
			maxF = math.Trunc(maxF)
		}
		if minF > maxF {
			return rtreeBox{}, fmt.Errorf(
				"%w: rtree constraint failed: %s.(%s<=%s)",
				ErrConstraint, vt.Name, vt.ColNames[1+2*d], vt.ColNames[2+2*d],
			)
		}
		mins[d] = minF
		maxs[d] = maxF
	}
	return rtreeBox{mins: mins, maxs: maxs}, nil
}

func coerceRTreeID(vt *vtabSchema, v Value) (int64, bool, error) {
	if v.IsNull() {
		return 0, false, nil
	}
	if v.Kind() == KindInt64 {
		return v.Int64(), true, nil
	}
	nv := toNumericValue(v)
	if nv.Kind() == KindInt64 {
		return nv.Int64(), true, nil
	}
	if nv.Kind() == KindFloat64 && nv.Float64() == math.Trunc(nv.Float64()) {
		return int64(nv.Float64()), true, nil
	}
	return 0, false, fmt.Errorf("%w: datatype mismatch on %s.%s", ErrTypeMismatch, vt.Name, vt.ColNames[0])
}

func (e *Engine) execInsertRTree(ctx context.Context, vt *vtabSchema, stmt *InsertStmt, params []NamedParam) (*QueryResult, error) {
	sh, err := e.getRTreeShadowHandles(vt)
	if err != nil {
		return nil, err
	}

	colSlots := make([]int, 0, len(vt.Columns))
	if len(stmt.Columns) == 0 {
		for i := range vt.Columns {
			colSlots = append(colSlots, i)
		}
	} else {
		seen := make(map[int]bool, len(stmt.Columns))
		for _, cname := range stmt.Columns {
			low := strings.ToLower(cname)
			idx, ok := vt.ColIndex[low]
			if !ok && isRowIDPseudoCol(low) {
				idx = 0
				ok = true
			}
			if !ok {
				return nil, fmt.Errorf("%w: table %s has no column named %s", ErrNoSuchColumn, vt.Name, cname)
			}
			if seen[idx] {
				return nil, fmt.Errorf("%w: duplicate column %s in INSERT", ErrSyntax, cname)
			}
			seen[idx] = true
			colSlots = append(colSlots, idx)
		}
	}

	var inputTuples [][]Value
	if stmt.DefaultValues {
		tup := make([]Value, len(colSlots))
		for i := range tup {
			tup[i] = NullValue()
		}
		inputTuples = [][]Value{tup}
	} else if stmt.Select != nil {
		selEng := e.rootCoordinator()
		if e.coord != nil {
			selEng = e
		}
		qr, err := selEng.execSelectInternal(ctx, stmt.Select, params)
		if err != nil {
			return nil, err
		}
		for _, r := range qr.Rows {
			if len(r) != len(colSlots) {
				return nil, fmt.Errorf("%w: INSERT SELECT provides %d values for %d columns", ErrSyntax, len(r), len(colSlots))
			}
			inputTuples = append(inputTuples, r)
		}
	} else {
		ec := &evalContext{ctx: ctx, engine: e, params: params}
		for _, rowExprs := range stmt.Values {
			if len(rowExprs) != len(colSlots) {
				return nil, fmt.Errorf("%w: %d values for %d columns", ErrSyntax, len(rowExprs), len(colSlots))
			}
			tup := make([]Value, len(rowExprs))
			for j, ex := range rowExprs {
				v, err := evalExpr(ec, ex)
				if err != nil {
					return nil, err
				}
				tup[j] = v
			}
			inputTuples = append(inputTuples, tup)
		}
	}

	rootNodeNo, nextNodeNo, err := e.readRTreeMetaState(sh)
	if err != nil {
		return nil, err
	}
	metaDirty := false
	var affected int64
	var lastID int64

	for _, tup := range inputTuples {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}

		fullVals := make([]Value, len(vt.Columns))
		for i := range fullVals {
			fullVals[i] = NullValue()
		}
		for j, slot := range colSlots {
			fullVals[slot] = tup[j]
		}

		id, hasExplicitID, err := coerceRTreeID(vt, fullVals[0])
		if err != nil {
			return nil, err
		}
		if !hasExplicitID {
			id, err = e.nextAutoRowID(sh.rowTS)
			if err != nil {
				return nil, err
			}
		}

		coordLim := rtreeCoordColLimit(vt)
		box, err := parseAndValidateRTreeBox(vt, fullVals[1:coordLim])
		if err != nil {
			if stmt.OrAction == ConflictIgnore {
				continue
			}
			return nil, err
		}
		var auxVals []Value
		if coordLim < len(fullVals) {
			auxVals = fullVals[coordLim:]
		}

		_, exists, err := e.pager.tableGet(sh.rowTS.RootPage, id)
		if err != nil {
			return nil, err
		}
		if exists {
			switch stmt.OrAction {
			case ConflictIgnore:
				continue
			case ConflictReplace:
				_, md, dErr := e.deleteRTreeBox(vt, sh, &rootNodeNo, &nextNodeNo, id)
				if dErr != nil {
					return nil, dErr
				}
				if md {
					metaDirty = true
				}
			default:
				return nil, fmt.Errorf("%w: UNIQUE constraint failed: %s.%s", ErrConstraint, vt.Name, vt.ColNames[0])
			}
		}

		md, err := e.insertRTreeBox(vt, sh, &rootNodeNo, &nextNodeNo, id, box, auxVals)
		if err != nil {
			return nil, err
		}
		if md {
			metaDirty = true
		}
		lastID = id
		affected++
	}

	if metaDirty {
		if err := e.writeRTreeMetaState(sh.metaTS, vt.OriginalModule, sh.dims, rootNodeNo, nextNodeNo, vt.ColNames); err != nil {
			return nil, err
		}
	}

	root := e.rootCoordinator()
	if affected > 0 {
		e.setLastInsertID(lastID)
		root.setLastInsertID(lastID)
	}
	e.setLastChanges(affected)
	root.setLastChanges(affected)
	return &QueryResult{
		LastID:   root.getLastInsertID(),
		Affected: affected,
	}, nil
}

func (e *Engine) execUpdateRTree(ctx context.Context, vt *vtabSchema, stmt *UpdateStmt, params []NamedParam) (*QueryResult, error) {
	sh, err := e.getRTreeShadowHandles(vt)
	if err != nil {
		return nil, err
	}

	type rtreeAssign struct {
		colIdx int
		expr   Expr
	}
	assigns := make([]rtreeAssign, len(stmt.Assignments))
	for i, a := range stmt.Assignments {
		low := strings.ToLower(a.Column)
		idx, ok := vt.ColIndex[low]
		if !ok && isRowIDPseudoCol(low) {
			idx = 0
			ok = true
		}
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, a.Column)
		}
		assigns[i] = rtreeAssign{colIdx: idx, expr: a.Expr}
	}

	binding, slices, err := e.loadRTreeTableRef(ctx, vt, e.effectiveSchemaName(), stmt.Alias, stmt.Where, stmt.Where, params, nil)
	if err != nil {
		return nil, err
	}
	bindings := []tableBinding{binding}

	type pendingRTreeUpdate struct {
		oldID   int64
		oldBox  rtreeBox
		newID   int64
		newBox  rtreeBox
		auxVals []Value
	}
	var updates []pendingRTreeUpdate
	coordLim := rtreeCoordColLimit(vt)

	for _, rs := range slices {
		ec := &evalContext{
			ctx:      ctx,
			engine:   e,
			params:   params,
			bindings: bindings,
			row:      &evalRow{slices: []rowSlice{rs}},
		}
		if stmt.Where != nil {
			wv, err := evalExpr(ec, stmt.Where)
			if err != nil {
				return nil, err
			}
			if !isTruthyWhere(wv) {
				continue
			}
		}

		oldBox, _ := parseAndValidateRTreeBox(vt, rs.values[1:coordLim])

		newVals := make([]Value, len(vt.Columns))
		copy(newVals, rs.values)
		for _, asg := range assigns {
			v, err := evalExpr(ec, asg.expr)
			if err != nil {
				return nil, err
			}
			newVals[asg.colIdx] = v
		}

		newID, hasID, err := coerceRTreeID(vt, newVals[0])
		if err != nil {
			return nil, err
		}
		if !hasID {
			return nil, fmt.Errorf("%w: R-Tree id may not be NULL", ErrConstraint)
		}
		newBox, err := parseAndValidateRTreeBox(vt, newVals[1:coordLim])
		if err != nil {
			return nil, err
		}
		var auxVals []Value
		if coordLim < len(newVals) {
			auxVals = append([]Value(nil), newVals[coordLim:]...)
		}
		updates = append(updates, pendingRTreeUpdate{
			oldID:   rs.rowid,
			oldBox:  oldBox,
			newID:   newID,
			newBox:  newBox,
			auxVals: auxVals,
		})
	}

	rootNodeNo, nextNodeNo, err := e.readRTreeMetaState(sh)
	if err != nil {
		return nil, err
	}
	metaDirty := false

	for _, u := range updates {
		if u.newID == u.oldID && rtreeBoxesIdentical(u.oldBox, u.newBox) {
			if err := e.updateRTreeRowAuxValues(sh, u.newID, u.auxVals); err != nil {
				return nil, err
			}
			continue
		}
		if u.newID != u.oldID {
			_, exists, err := e.pager.tableGet(sh.rowTS.RootPage, u.newID)
			if err != nil {
				return nil, err
			}
			if exists {
				return nil, fmt.Errorf("%w: UNIQUE constraint failed: %s.%s", ErrConstraint, vt.Name, vt.ColNames[0])
			}
		}
		_, mdDel, err := e.deleteRTreeBox(vt, sh, &rootNodeNo, &nextNodeNo, u.oldID)
		if err != nil {
			return nil, err
		}
		if mdDel {
			metaDirty = true
		}
		mdIns, err := e.insertRTreeBox(vt, sh, &rootNodeNo, &nextNodeNo, u.newID, u.newBox, u.auxVals)
		if err != nil {
			return nil, err
		}
		if mdIns {
			metaDirty = true
		}
	}

	if metaDirty {
		if err := e.writeRTreeMetaState(sh.metaTS, vt.OriginalModule, sh.dims, rootNodeNo, nextNodeNo, vt.ColNames); err != nil {
			return nil, err
		}
	}

	affected := int64(len(updates))
	root := e.rootCoordinator()
	e.setLastChanges(affected)
	root.setLastChanges(affected)
	return &QueryResult{
		LastID:   root.getLastInsertID(),
		Affected: affected,
	}, nil
}

func (e *Engine) execDeleteRTree(ctx context.Context, vt *vtabSchema, stmt *DeleteStmt, params []NamedParam) (*QueryResult, error) {
	sh, err := e.getRTreeShadowHandles(vt)
	if err != nil {
		return nil, err
	}

	binding, slices, err := e.loadRTreeTableRef(ctx, vt, e.effectiveSchemaName(), stmt.Alias, stmt.Where, stmt.Where, params, nil)
	if err != nil {
		return nil, err
	}
	bindings := []tableBinding{binding}

	var targetIDs []int64
	for _, rs := range slices {
		if stmt.Where != nil {
			ec := &evalContext{
				ctx:      ctx,
				engine:   e,
				params:   params,
				bindings: bindings,
				row:      &evalRow{slices: []rowSlice{rs}},
			}
			wv, err := evalExpr(ec, stmt.Where)
			if err != nil {
				return nil, err
			}
			if !isTruthyWhere(wv) {
				continue
			}
		}
		targetIDs = append(targetIDs, rs.rowid)
	}

	rootNodeNo, nextNodeNo, err := e.readRTreeMetaState(sh)
	if err != nil {
		return nil, err
	}
	metaDirty := false
	var affected int64

	for _, id := range targetIDs {
		del, md, err := e.deleteRTreeBox(vt, sh, &rootNodeNo, &nextNodeNo, id)
		if err != nil {
			return nil, err
		}
		if md {
			metaDirty = true
		}
		if del {
			affected++
		}
	}

	if metaDirty {
		if err := e.writeRTreeMetaState(sh.metaTS, vt.OriginalModule, sh.dims, rootNodeNo, nextNodeNo, vt.ColNames); err != nil {
			return nil, err
		}
	}

	root := e.rootCoordinator()
	e.setLastChanges(affected)
	root.setLastChanges(affected)
	return &QueryResult{
		LastID:   root.getLastInsertID(),
		Affected: affected,
	}, nil
}

// ============================================================================
// Spatial Query Acceleration: O(log_M N + K) Hierarchical Pruning
// ============================================================================

type rtreeSearchPlan struct {
	impossible  bool
	hasExactID  bool
	exactID     int64
	hasSpatial  bool
	reqMaxAtLst []float64 // subtree MBR must satisfy mbr.maxs[d] >= reqMaxAtLst[d]
	reqMinAtMst []float64 // subtree MBR must satisfy mbr.mins[d] <= reqMinAtMst[d]
	geomFilters []rtreeBoundGeometry
	buildErr    error
}

func (e *Engine) buildRTreeSearchPlan(
	ctx context.Context,
	vt *vtabSchema,
	dims int,
	alias string,
	pred Expr,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) rtreeSearchPlan {
	plan := rtreeSearchPlan{
		reqMaxAtLst: make([]float64, dims),
		reqMinAtMst: make([]float64, dims),
	}
	for d := 0; d < dims; d++ {
		plan.reqMaxAtLst[d] = -math.MaxFloat64
		plan.reqMinAtMst[d] = math.MaxFloat64
	}
	if pred == nil {
		return plan
	}

	constEC := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		cteScope: cteScope,
	}

	matchCol := func(ex Expr) (int, bool) {
		id, ok := ex.(*IdentExpr)
		if !ok {
			return -1, false
		}
		if id.Table != "" {
			if alias != "" {
				if !strings.EqualFold(id.Table, alias) {
					return -1, false
				}
			} else if !strings.EqualFold(id.Table, vt.Name) {
				return -1, false
			}
		}
		low := strings.ToLower(id.Name)
		if idx, found := vt.ColIndex[low]; found {
			return idx, true
		}
		if isRowIDPseudoCol(low) {
			return 0, true
		}
		return -1, false
	}

	evalConstFloat := func(ex Expr) (float64, int64, bool, bool) {
		if exprReferencesIdentCtx(ctx, ex) {
			return 0, 0, false, false
		}
		v, err := evalExpr(constEC, ex)
		if err != nil || v.IsNull() {
			return 0, 0, false, v.IsNull() && err == nil
		}
		nv := toNumericValue(v)
		if nv.Kind() == KindInt64 {
			return float64(nv.Int64()), nv.Int64(), true, false
		}
		if nv.Kind() == KindFloat64 {
			f := nv.Float64()
			return f, int64(f), true, false
		}
		return 0, 0, false, false
	}

	coordLim := rtreeCoordColLimit(vt)

	applyColOp := func(colIdx int, op BinaryOp, rhs Expr) {
		if colIdx >= coordLim {
			return
		}
		fVal, iVal, ok, isNull := evalConstFloat(rhs)
		if isNull {
			plan.impossible = true
			return
		}
		if !ok {
			return
		}
		if colIdx == 0 {
			if op == OpEq && float64(iVal) == fVal {
				if plan.hasExactID && plan.exactID != iVal {
					plan.impossible = true
					return
				}
				plan.hasExactID = true
				plan.exactID = iVal
			}
			return
		}

		// Coordinate column: colIdx = 1 + 2*d (min_d) or 2 + 2*d (max_d)
		d := (colIdx - 1) / 2
		isMaxCol := (colIdx-1)%2 == 1

		switch op {
		case OpEq:
			// Both min_d = V and max_d = V imply entry.max_d >= V AND entry.min_d <= V!
			if fVal > plan.reqMaxAtLst[d] {
				plan.reqMaxAtLst[d] = fVal
			}
			if fVal < plan.reqMinAtMst[d] {
				plan.reqMinAtMst[d] = fVal
			}
			plan.hasSpatial = true

		case OpGte, OpGt:
			// Whether min_d >= V or max_d >= V, since entry.max_d >= entry.min_d, entry.max_d >= V MUST hold!
			_ = isMaxCol
			if fVal > plan.reqMaxAtLst[d] {
				plan.reqMaxAtLst[d] = fVal
			}
			plan.hasSpatial = true

		case OpLte, OpLt:
			// Whether min_d <= V or max_d <= V, since entry.min_d <= entry.max_d, entry.min_d <= V MUST hold!
			if fVal < plan.reqMinAtMst[d] {
				plan.reqMinAtMst[d] = fVal
			}
			plan.hasSpatial = true
		}
	}

	conjuncts := splitConjuncts(pred)
	for _, c := range conjuncts {
		switch n := c.(type) {
		case *BinaryExpr:
			if ci, ok := matchCol(n.Left); ok {
				applyColOp(ci, n.Op, n.Right)
			} else if ci, ok := matchCol(n.Right); ok {
				applyColOp(ci, flipComparisonOp(n.Op), n.Left)
			}
		case *BetweenExpr:
			if !n.Not {
				if ci, ok := matchCol(n.Expr); ok {
					applyColOp(ci, OpGte, n.Low)
					applyColOp(ci, OpLte, n.High)
				}
			}
		case *MatchExpr:
			e.tryBuildRTreePlanGeomFilter(constEC, vt, alias, n, &plan)
		}
	}

	for d := 0; d < dims; d++ {
		if plan.reqMaxAtLst[d] > plan.reqMinAtMst[d] {
			plan.impossible = true
			break
		}
	}
	return plan
}

func flipComparisonOp(op BinaryOp) BinaryOp {
	switch op {
	case OpEq:
		return OpEq
	case OpLt:
		return OpGt
	case OpLte:
		return OpGte
	case OpGt:
		return OpLt
	case OpGte:
		return OpLte
	default:
		return op
	}
}

func rtreeBoxMatchesPlan(b rtreeBox, plan rtreeSearchPlan) bool {
	for d := range b.mins {
		if b.maxs[d] < plan.reqMaxAtLst[d] || b.mins[d] > plan.reqMinAtMst[d] {
			return false
		}
	}
	return true
}

func makeRTreeRowSlice(vt *vtabSchema, id int64, box rtreeBox) rowSlice {
	return makeRTreeRowSliceWithAux(vt, id, box, nil)
}

func makeRTreeRowSliceWithAux(vt *vtabSchema, id int64, box rtreeBox, auxVals []Value) rowSlice {
	isI32 := strings.EqualFold(vt.OriginalModule, "rtree_i32")
	auxCount := rtreeAuxColCount(vt)
	vals := make([]Value, 1+2*len(box.mins)+auxCount)
	vals[0] = IntValue(id)
	for d := range box.mins {
		if isI32 {
			vals[1+2*d] = IntValue(int64(box.mins[d]))
			vals[2+2*d] = IntValue(int64(box.maxs[d]))
		} else {
			vals[1+2*d] = FloatValue(box.mins[d])
			vals[2+2*d] = FloatValue(box.maxs[d])
		}
	}
	baseOff := 1 + 2*len(box.mins)
	for i := 0; i < auxCount; i++ {
		if i < len(auxVals) {
			vals[baseOff+i] = auxVals[i]
		} else {
			vals[baseOff+i] = NullValue()
		}
	}
	return rowSlice{
		rowid:    id,
		hasRowID: true,
		values:   vals,
	}
}

func (e *Engine) loadRTreeTableRef(
	ctx context.Context,
	vt *vtabSchema,
	schemaName string,
	alias string,
	singleWhere Expr,
	pushdownPred Expr,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) (tableBinding, []rowSlice, error) {
	b := tableBinding{
		schemaName: schemaName,
		tableName:  vt.Name,
		alias:      alias,
		colNames:   vt.ColNames,
		colIndex:   vt.ColIndex,
		isRTree:    true,
	}
	sh, err := e.getRTreeShadowHandles(vt)
	if err != nil {
		return b, nil, err
	}

	pred := singleWhere
	if pred == nil {
		pred = pushdownPred
	}
	plan := e.buildRTreeSearchPlan(ctx, vt, sh.dims, alias, pred, params, cteScope)
	if plan.buildErr != nil {
		return b, nil, plan.buildErr
	}
	if plan.impossible {
		lastRTreeNodesVisited.Store(0)
		return b, nil, nil
	}

	residualWhere := singleWhere
	if singleWhere != nil && len(plan.geomFilters) > 0 && pred == singleWhere {
		residualWhere = stripBoundGeomConjuncts(singleWhere, plan.geomFilters)
	}

	filterEC := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: []tableBinding{b},
		cteScope: cteScope,
	}
	passesWhere := func(rs rowSlice, w Expr) (bool, error) {
		if w == nil {
			return true, nil
		}
		filterEC.row = &evalRow{slices: []rowSlice{rs}}
		v, err := evalExpr(filterEC, w)
		if err != nil {
			return false, err
		}
		return isTruthyWhere(v), nil
	}

	auxCount := rtreeAuxColCount(vt)

	// Fast path 1: O(log N) exact id lookup on <name>_rowid B-Tree.
	if plan.hasExactID {
		lastRTreeNodesVisited.Store(1)
		payload, exists, err := e.pager.tableGet(sh.rowTS.RootPage, plan.exactID)
		if err != nil || !exists {
			return b, nil, err
		}
		vals, err := decodeTableRow(sh.rowTS, plan.exactID, payload)
		if err != nil || len(vals) < 2+2*sh.dims {
			return b, nil, err
		}
		mins := make([]float64, sh.dims)
		maxs := make([]float64, sh.dims)
		for d := 0; d < sh.dims; d++ {
			mins[d] = vals[2+2*d].Float64()
			maxs[d] = vals[2+2*d+1].Float64()
		}
		box := rtreeBox{mins: mins, maxs: maxs}
		if plan.hasSpatial && !rtreeBoxMatchesPlan(box, plan) {
			return b, nil, nil
		}
		if len(plan.geomFilters) > 0 {
			okGeom, _, gErr := evalRTreeGeomFilters(box, plan.geomFilters, 0)
			if gErr != nil || !okGeom {
				return b, nil, gErr
			}
		}
		var auxVals []Value
		if auxCount > 0 && len(vals) > 2+2*sh.dims {
			auxVals = vals[2+2*sh.dims:]
		}
		rs := makeRTreeRowSliceWithAux(vt, plan.exactID, box, auxVals)
		ok, err := passesWhere(rs, residualWhere)
		if err != nil || !ok {
			return b, nil, err
		}
		return b, []rowSlice{rs}, nil
	}

	// Count total R-Tree nodes for diagnostics & determine root.
	rootNodeNo, _, err := e.readRTreeMetaState(sh)
	if err != nil {
		return b, nil, err
	}
	var totalNodes int64
	_ = e.pager.tableScan(sh.nodesTS.RootPage, func(_ int64, _ []byte) (bool, error) {
		totalNodes++
		return true, nil
	})
	lastRTreeTotalNodes.Store(totalNodes)

	// Fast path 2: Hierarchical R-Tree bounding-box & custom-geometry traversal.
	if plan.hasSpatial || len(plan.geomFilters) > 0 {
		var out []rowSlice
		var visited int64

		rootNode, err := e.getRTreeNode(sh.nodesTS, sh.dims, rootNodeNo)
		if err != nil {
			return b, nil, err
		}
		lastRTreeMaxLevel.Store(int64(rootNode.level))

		var search func(node *rtreeNode, fullyWithinMask uint64) error
		search = func(node *rtreeNode, fullyWithinMask uint64) error {
			if ctx != nil {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			visited++
			if node.level == 0 {
				for _, ent := range node.entries {
					if plan.hasSpatial && !rtreeBoxMatchesPlan(ent.box, plan) {
						continue
					}
					if len(plan.geomFilters) > 0 {
						okGeom, _, gErr := evalRTreeGeomFilters(ent.box, plan.geomFilters, fullyWithinMask)
						if gErr != nil {
							return gErr
						}
						if !okGeom {
							continue
						}
					}
					var auxVals []Value
					if auxCount > 0 {
						var aErr error
						auxVals, aErr = e.readRTreeAuxValues(sh, ent.id, auxCount)
						if aErr != nil {
							return aErr
						}
					}
					rs := makeRTreeRowSliceWithAux(vt, ent.id, ent.box, auxVals)
					ok, err := passesWhere(rs, residualWhere)
					if err != nil {
						return err
					}
					if ok {
						out = append(out, rs)
					}
				}
				return nil
			}
			for _, child := range node.entries {
				if plan.hasSpatial && !rtreeBoxMatchesPlan(child.box, plan) {
					continue // Prune entire disjoint subtree!
				}
				childMask := fullyWithinMask
				if len(plan.geomFilters) > 0 {
					var okGeom bool
					var gErr error
					okGeom, childMask, gErr = evalRTreeGeomFilters(child.box, plan.geomFilters, fullyWithinMask)
					if gErr != nil {
						return gErr
					}
					if !okGeom {
						continue // Prune RTreeDisjoint subtree!
					}
				}
				childNode, cErr := e.getRTreeNode(sh.nodesTS, sh.dims, child.id)
				if cErr != nil {
					return cErr
				}
				if err := search(childNode, childMask); err != nil {
					return err
				}
			}
			return nil
		}

		if err := search(rootNode, 0); err != nil {
			return b, nil, err
		}
		lastRTreeNodesVisited.Store(visited)
		return b, out, nil
	}

	// Fallback: Unconstrained full scan ordered by id from <name>_rowid.
	if rootNode, rErr := e.getRTreeNode(sh.nodesTS, sh.dims, rootNodeNo); rErr == nil {
		lastRTreeMaxLevel.Store(int64(rootNode.level))
	}
	lastRTreeNodesVisited.Store(totalNodes)

	var out []rowSlice
	err = e.pager.tableScan(sh.rowTS.RootPage, func(rowid int64, payload []byte) (bool, error) {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return false, err
			}
		}
		vals, dErr := decodeTableRow(sh.rowTS, rowid, payload)
		if dErr != nil || len(vals) < 2+2*sh.dims {
			return false, dErr
		}
		mins := make([]float64, sh.dims)
		maxs := make([]float64, sh.dims)
		for d := 0; d < sh.dims; d++ {
			mins[d] = vals[2+2*d].Float64()
			maxs[d] = vals[2+2*d+1].Float64()
		}
		var auxVals []Value
		if auxCount > 0 && len(vals) > 2+2*sh.dims {
			auxVals = vals[2+2*sh.dims:]
		}
		rs := makeRTreeRowSliceWithAux(vt, rowid, rtreeBox{mins: mins, maxs: maxs}, auxVals)
		ok, fErr := passesWhere(rs, singleWhere)
		if fErr != nil {
			return false, fErr
		}
		if ok {
			out = append(out, rs)
		}
		return true, nil
	})
	return b, out, err
}

// ============================================================================
// R-Tree Scalar Helper Functions: rtree_area(...) & rtree_intersects(...)
// ============================================================================

func evalRTreeScalarFunc(ec *evalContext, fc *FuncCallExpr) (Value, error) {
	switch fc.Name {
	case "RTREE_AREA":
		if len(fc.Args) < 2 || len(fc.Args)%2 != 0 {
			return Value{}, fmt.Errorf("%w: rtree_area() requires 2*D coordinate arguments (min0, max0, ...)", ErrSyntax)
		}
		dims := len(fc.Args) / 2
		vol := 1.0
		for d := 0; d < dims; d++ {
			minV, err := evalExpr(ec, fc.Args[2*d])
			if err != nil {
				return Value{}, err
			}
			maxV, err := evalExpr(ec, fc.Args[2*d+1])
			if err != nil {
				return Value{}, err
			}
			if minV.IsNull() || maxV.IsNull() {
				return NullValue(), nil
			}
			minF := toNumericValue(minV).Float64()
			maxF := toNumericValue(maxV).Float64()
			if maxF < minF {
				return FloatValue(0), nil
			}
			vol *= (maxF - minF)
		}
		return FloatValue(vol), nil

	case "RTREE_INTERSECTS":
		if len(fc.Args) < 4 || len(fc.Args)%4 != 0 {
			return Value{}, fmt.Errorf("%w: rtree_intersects() requires 4*D coordinate arguments (aMin0, aMax0, ..., bMin0, bMax0, ...)", ErrSyntax)
		}
		dims := len(fc.Args) / 4
		coords := make([]float64, len(fc.Args))
		for i, a := range fc.Args {
			v, err := evalExpr(ec, a)
			if err != nil {
				return Value{}, err
			}
			if v.IsNull() {
				return NullValue(), nil
			}
			coords[i] = toNumericValue(v).Float64()
		}
		bOff := 2 * dims
		for d := 0; d < dims; d++ {
			aMin, aMax := coords[2*d], coords[2*d+1]
			bMin, bMax := coords[bOff+2*d], coords[bOff+2*d+1]
			if aMin > aMax || bMin > bMax || aMax < bMin || aMin > bMax {
				return IntValue(0), nil
			}
		}
		return IntValue(1), nil

	case "RTREE_DISTANCE":
		return evalRTreeDistanceScalarFunc(ec, fc)
	}
	return Value{}, fmt.Errorf("%w: unknown R-Tree function %s", ErrSyntax, fc.Name)
}
