package sqlite

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// ============================================================================
// 1. Multi-Column Histogram & Skew Selectivity (sqlite_stat4)
// ============================================================================

const (
	stat4CreateSQL  = "CREATE TABLE sqlite_stat4(tbl,idx,neq,nlt,ndlt,sample)"
	maxStat4Samples = 24
)

type stat4Sample struct {
	neq  []int64
	nlt  []int64
	ndlt []int64
	vals []Value
}

type stat4RawRow struct {
	neq        string
	nlt        string
	ndlt       string
	sampleBlob []byte
}

func cloneValues(in []Value) []Value {
	if len(in) == 0 {
		return nil
	}
	out := make([]Value, len(in))
	for i, v := range in {
		if v.Kind() == KindBlob {
			out[i] = BlobValue(v.blob)
		} else {
			out[i] = v
		}
	}
	return out
}

func cloneStat4Entry(in Stat4Entry) Stat4Entry {
	neq := make([]int64, len(in.NEq))
	copy(neq, in.NEq)
	nlt := make([]int64, len(in.NLt))
	copy(nlt, in.NLt)
	ndlt := make([]int64, len(in.NDLt))
	copy(ndlt, in.NDLt)
	vals := cloneValues(in.SampleValues)
	return Stat4Entry{
		Table:        in.Table,
		Index:        in.Index,
		NEq:          neq,
		NLt:          nlt,
		NDLt:         ndlt,
		SampleValues: vals,
	}
}

func cloneStat4Entries(in []Stat4Entry) []Stat4Entry {
	if len(in) == 0 {
		return nil
	}
	out := make([]Stat4Entry, len(in))
	for i := range in {
		out[i] = cloneStat4Entry(in[i])
	}
	return out
}

func parseSpaceInt64Slice(raw string) []int64 {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return nil
	}
	out := make([]int64, 0, len(fields))
	for _, f := range fields {
		v, err := strconv.ParseInt(f, 10, 64)
		if err != nil {
			return nil
		}
		if v < 0 {
			v = 0
		}
		out = append(out, v)
	}
	return out
}

func formatSpaceInt64Slice(vals []int64) string {
	var b strings.Builder
	for i, v := range vals {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(strconv.FormatInt(v, 10))
	}
	return b.String()
}

func (p *pager) loadStat4IntoCatalog(cat *catalog) {
	statTbl := cat.tables["sqlite_stat4"]
	if statTbl == nil || statTbl.RootPage == 0 || statTbl.WithoutRowID {
		return
	}

	var entries []Stat4Entry
	_ = p.tableScan(statTbl.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, err := decodeTableRow(statTbl, rowid, payload)
		if err != nil || len(vals) < 6 {
			return true, nil
		}
		if vals[0].IsNull() || vals[1].IsNull() || vals[2].IsNull() || vals[3].IsNull() || vals[4].IsNull() || vals[5].IsNull() {
			return true, nil
		}
		tblName := strings.TrimSpace(vals[0].AsString())
		idxName := strings.TrimSpace(vals[1].AsString())
		if tblName == "" || idxName == "" {
			return true, nil
		}

		neq := parseSpaceInt64Slice(vals[2].AsString())
		nlt := parseSpaceInt64Slice(vals[3].AsString())
		ndlt := parseSpaceInt64Slice(vals[4].AsString())
		if len(neq) == 0 || len(nlt) != len(neq) || len(ndlt) != len(neq) {
			return true, nil
		}

		var rawSample []byte
		if vals[5].Kind() == KindBlob {
			rawSample = vals[5].Bytes()
		} else {
			rawSample = []byte(vals[5].AsString())
		}
		sampleVals, err := DecodeRecord(rawSample)
		if err != nil {
			return true, nil
		}

		entries = append(entries, Stat4Entry{
			Table:        tblName,
			Index:        idxName,
			NEq:          neq,
			NLt:          nlt,
			NDLt:         ndlt,
			SampleValues: sampleVals,
		})

		ts := cat.tables[strings.ToLower(tblName)]
		if ts == nil {
			return true, nil
		}
		samp := &stat4Sample{
			neq:  neq,
			nlt:  nlt,
			ndlt: ndlt,
			vals: sampleVals,
		}
		ts.HasStat4 = true

		matchedIdx := false
		for _, idx := range ts.Indexes {
			if strings.EqualFold(idx.Name, idxName) {
				idx.Stat4 = append(idx.Stat4, samp)
				matchedIdx = true
				break
			}
		}
		if !matchedIdx && ts.WithoutRowID && strings.EqualFold(idxName, ts.Name) {
			ts.PKStat4 = append(ts.PKStat4, samp)
		}
		return true, nil
	})

	// Ensure every loaded index's Stat4 slice is sorted in B-Tree key order.
	for _, ts := range cat.tables {
		if len(ts.PKStat4) > 1 {
			desc := ts.PKDesc
			sort.SliceStable(ts.PKStat4, func(i, j int) bool {
				return compareStat4Tuple(ts.PKStat4[i].vals, ts.PKStat4[j].vals, desc) < 0
			})
		}
		for _, idx := range ts.Indexes {
			if len(idx.Stat4) > 1 {
				desc := stat4IndexSortDesc(ts, idx)
				sort.SliceStable(idx.Stat4, func(i, j int) bool {
					return compareStat4Tuple(idx.Stat4[i].vals, idx.Stat4[j].vals, desc) < 0
				})
			}
		}
	}

	cat.stat4Entries = entries
}

func stat4IndexSortDesc(ts *tableSchema, idx *indexSchema) []bool {
	if ts != nil && ts.WithoutRowID {
		_, fullDesc, _ := withoutRowIDSecondaryLayout(ts, idx)
		return fullDesc
	}
	out := make([]bool, len(idx.Desc)+1)
	copy(out, idx.Desc)
	return out
}

func compareIndexKeyVal(a, b Value, isDesc bool) int {
	c := CompareValues(a, b)
	if isDesc {
		return -c
	}
	return c
}

func compareStat4Tuple(a, b []Value, desc []bool) int {
	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		va := NullValue()
		if i < len(a) {
			va = a[i]
		}
		vb := NullValue()
		if i < len(b) {
			vb = b[i]
		}
		isDesc := i < len(desc) && desc[i]
		if c := compareIndexKeyVal(va, vb, isDesc); c != 0 {
			return c
		}
	}
	return 0
}

func (e *Engine) ensureStat4Table() (*tableSchema, error) {
	if st := e.catalog.tables["sqlite_stat4"]; st != nil {
		return st, nil
	}
	statRoot, err := e.pager.allocBTreeRootPage(e.catalog)
	if err != nil {
		return nil, err
	}
	if err := e.pager.initBTreeRootPage(statRoot, PageTypeLeafTable); err != nil {
		return nil, err
	}
	if _, err := e.pager.insertSchemaEntry("table", "sqlite_stat4", "sqlite_stat4", statRoot, TextValue(stat4CreateSQL)); err != nil {
		return nil, err
	}
	if err := e.reloadCatalog(); err != nil {
		return nil, err
	}
	return e.catalog.tables["sqlite_stat4"], nil
}

func (e *Engine) insertStat4Row(stat4Tbl *tableSchema, tblName, idxName string, row stat4RawRow) error {
	maxID, ok, err := e.pager.tableMaxRowID(stat4Tbl.RootPage)
	if err != nil {
		return err
	}
	nextID := int64(1)
	if ok && maxID >= 0 {
		nextID = maxID + 1
	}
	rec := EncodeRecord([]Value{
		TextValue(tblName),
		TextValue(idxName),
		TextValue(row.neq),
		TextValue(row.nlt),
		TextValue(row.ndlt),
		BlobValue(row.sampleBlob),
	})
	_, err = e.pager.tableInsert(stat4Tbl.RootPage, nextID, rec, false)
	return err
}

func (e *Engine) collectAndWriteTableStat4(ctx context.Context, stat4Tbl *tableSchema, ts *tableSchema) error {
	if stat4Tbl == nil || ts == nil {
		return nil
	}
	if ts.WithoutRowID {
		k := len(ts.PKColIndices)
		if k > 0 {
			var pkKeys [][]Value
			err := e.pager.clusteredScan(ts.RootPage, ts, func(pkVals []Value, _ []Value) (bool, error) {
				if cerr := ctx.Err(); cerr != nil {
					return false, cerr
				}
				pkKeys = append(pkKeys, cloneValues(pkVals))
				return true, nil
			})
			if err != nil {
				return err
			}
			rows := buildStat4SamplesFromSortedKeys(pkKeys, k)
			for _, r := range rows {
				if err := e.insertStat4Row(stat4Tbl, ts.Name, ts.Name, r); err != nil {
					return err
				}
			}
		}
	}
	for _, idx := range ts.Indexes {
		if err := e.collectAndWriteIndexStat4(ctx, stat4Tbl, idx); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) collectAndWriteIndexStat4(ctx context.Context, stat4Tbl *tableSchema, idx *indexSchema) error {
	if stat4Tbl == nil || idx == nil {
		return nil
	}
	var allKeys [][]Value
	err := e.pager.indexBTreeScan(idx.RootPage, func(keys []Value) (bool, error) {
		if cerr := ctx.Err(); cerr != nil {
			return false, cerr
		}
		if len(keys) > 0 {
			allKeys = append(allKeys, cloneValues(keys))
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	rows := buildStat4SamplesFromSortedKeys(allKeys, len(idx.ColIndices))
	for _, r := range rows {
		if err := e.insertStat4Row(stat4Tbl, idx.Table, idx.Name, r); err != nil {
			return err
		}
	}
	return nil
}

// buildStat4SamplesFromSortedKeys constructs up to 24 canonical sqlite_stat4 sample rows
// from sorted B-Tree index entries, combining first/last keys, heavy-hitter skew runs
// (multiplicity > max(2, N/16)), distinct-prefix runs, and equi-spaced quantiles.
func buildStat4SamplesFromSortedKeys(allKeys [][]Value, indexedColCount int) []stat4RawRow {
	n := len(allKeys)
	if n == 0 {
		return nil
	}
	arity := len(allKeys[0])
	if arity == 0 {
		return nil
	}
	if indexedColCount <= 0 || indexedColCount > arity {
		indexedColCount = arity
	}

	// Track run start, run end, and prior distinct-prefix count for every key slot 0..arity-1.
	// Using compact flat slices over n*arity keeps exact neq/nlt/ndlt computation O(n * arity).
	runStart := make([]int, n*arity)
	runEnd := make([]int, n*arity)
	runNDLt := make([]int64, n*arity)

	curStart := make([]int, arity)
	curNDLt := make([]int64, arity)

	type prefixRun struct {
		start int
		end   int // exclusive
		depth int
	}
	var leadRuns []prefixRun
	var heavyRuns []prefixRun
	heavyThresh := n / 16
	if heavyThresh < 2 {
		heavyThresh = 2
	}

	for r := 0; r < n; r++ {
		if r > 0 {
			firstDiff := -1
			for p := 0; p < arity; p++ {
				va := NullValue()
				if p < len(allKeys[r-1]) {
					va = allKeys[r-1][p]
				}
				vb := NullValue()
				if p < len(allKeys[r]) {
					vb = allKeys[r][p]
				}
				if CompareValues(va, vb) != 0 {
					firstDiff = p
					break
				}
			}
			if firstDiff >= 0 {
				for p := firstDiff; p < arity; p++ {
					st := curStart[p]
					cnt := r - st
					for k := st; k < r; k++ {
						runEnd[k*arity+p] = r
					}
					if p == 0 {
						leadRuns = append(leadRuns, prefixRun{start: st, end: r, depth: 0})
					}
					if p < indexedColCount && cnt > heavyThresh {
						heavyRuns = append(heavyRuns, prefixRun{start: st, end: r, depth: p})
					}
					curNDLt[p]++
					curStart[p] = r
				}
			}
		}
		for p := 0; p < arity; p++ {
			runStart[r*arity+p] = curStart[p]
			runNDLt[r*arity+p] = curNDLt[p]
		}
	}
	for p := 0; p < arity; p++ {
		st := curStart[p]
		cnt := n - st
		for k := st; k < n; k++ {
			runEnd[k*arity+p] = n
		}
		if p == 0 {
			leadRuns = append(leadRuns, prefixRun{start: st, end: n, depth: 0})
		}
		if p < indexedColCount && cnt > heavyThresh {
			heavyRuns = append(heavyRuns, prefixRun{start: st, end: n, depth: p})
		}
	}

	var chosen []int
	if n <= maxStat4Samples {
		chosen = make([]int, n)
		for i := 0; i < n; i++ {
			chosen[i] = i
		}
	} else {
		picked := make(map[int]bool, maxStat4Samples)
		leadCovered := make(map[int]bool, maxStat4Samples)
		addRow := func(idx int) {
			if idx < 0 || idx >= n || picked[idx] || len(picked) >= maxStat4Samples {
				return
			}
			picked[idx] = true
			leadCovered[runStart[idx*arity+0]] = true
		}

		// 1. Always include first and last sorted keys.
		addRow(0)
		addRow(n - 1)

		// 2. Include heavy-hitter skew runs (heaviest multiplicity first, preferring shallower prefixes).
		sort.SliceStable(heavyRuns, func(i, j int) bool {
			ci := heavyRuns[i].end - heavyRuns[i].start
			cj := heavyRuns[j].end - heavyRuns[j].start
			if ci != cj {
				return ci > cj
			}
			if heavyRuns[i].depth != heavyRuns[j].depth {
				return heavyRuns[i].depth < heavyRuns[j].depth
			}
			return heavyRuns[i].start < heavyRuns[j].start
		})
		for _, hr := range heavyRuns {
			if len(picked) >= maxStat4Samples {
				break
			}
			if hr.depth == 0 && leadCovered[hr.start] {
				continue
			}
			mid := hr.start + (hr.end-hr.start)/2
			// Check whether an existing sample already shares this exact prefix (0..hr.depth).
			alreadyHasPrefix := false
			for existing := range picked {
				if runStart[existing*arity+hr.depth] == hr.start {
					alreadyHasPrefix = true
					break
				}
			}
			if !alreadyHasPrefix {
				addRow(mid)
			}
		}

		// 3. Distribute remaining sample slots across uncovered distinct leading-column runs first
		// (so heavy-hitter runs never crowd out rare values or uniform quantiles across the rest of the keyspace).
		var uncoveredLead []prefixRun
		for _, lr := range leadRuns {
			if !leadCovered[lr.start] {
				uncoveredLead = append(uncoveredLead, lr)
			}
		}
		rem := maxStat4Samples - len(picked)
		if rem > 0 && len(uncoveredLead) > 0 {
			if len(uncoveredLead) <= rem {
				for _, lr := range uncoveredLead {
					addRow(lr.start + (lr.end-lr.start)/2)
				}
			} else {
				for q := 0; q < rem; q++ {
					pos := ((2*q + 1) * len(uncoveredLead)) / (2 * rem)
					lr := uncoveredLead[pos]
					addRow(lr.start + (lr.end-lr.start)/2)
				}
			}
		}

		// 4. Fill any remaining slots with equi-spaced row quantiles across 0..n-1.
		rem = maxStat4Samples - len(picked)
		if rem > 0 {
			for q := 1; q <= rem*2 && len(picked) < maxStat4Samples; q++ {
				pos := (q * (n - 1)) / (rem*2 + 1)
				addRow(pos)
			}
			for i := 0; i < n && len(picked) < maxStat4Samples; i++ {
				addRow(i)
			}
		}

		chosen = make([]int, 0, len(picked))
		for idx := range picked {
			chosen = append(chosen, idx)
		}
		sort.Ints(chosen)
	}

	out := make([]stat4RawRow, 0, len(chosen))
	neqSlice := make([]int64, arity)
	nltSlice := make([]int64, arity)
	ndltSlice := make([]int64, arity)
	for _, r := range chosen {
		for p := 0; p < arity; p++ {
			st := runStart[r*arity+p]
			en := runEnd[r*arity+p]
			neqSlice[p] = int64(en - st)
			nltSlice[p] = int64(st)
			ndltSlice[p] = runNDLt[r*arity+p]
		}
		out = append(out, stat4RawRow{
			neq:        formatSpaceInt64Slice(neqSlice),
			nlt:        formatSpaceInt64Slice(nltSlice),
			ndlt:       formatSpaceInt64Slice(ndltSlice),
			sampleBlob: EncodeRecord(allKeys[r]),
		})
	}
	return out
}

func (e *Engine) deleteStat4ForTable(tblName string) error {
	statTbl := e.catalog.tables["sqlite_stat4"]
	if statTbl == nil {
		return nil
	}
	var delIDs []int64
	err := e.pager.tableScan(statTbl.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, err := decodeTableRow(statTbl, rowid, payload)
		if err == nil && len(vals) >= 1 && !vals[0].IsNull() && strings.EqualFold(vals[0].AsString(), tblName) {
			delIDs = append(delIDs, rowid)
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	for _, rid := range delIDs {
		if _, err := e.pager.tableDelete(statTbl.RootPage, rid); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) deleteStat4ForIndex(tblName, idxName string) error {
	statTbl := e.catalog.tables["sqlite_stat4"]
	if statTbl == nil {
		return nil
	}
	var delIDs []int64
	err := e.pager.tableScan(statTbl.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, err := decodeTableRow(statTbl, rowid, payload)
		if err == nil && len(vals) >= 2 &&
			!vals[0].IsNull() && strings.EqualFold(vals[0].AsString(), tblName) &&
			!vals[1].IsNull() && strings.EqualFold(vals[1].AsString(), idxName) {
			delIDs = append(delIDs, rowid)
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	for _, rid := range delIDs {
		if _, err := e.pager.tableDelete(statTbl.RootPage, rid); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) renameStat4Table(oldName, newName string) error {
	statTbl := e.catalog.tables["sqlite_stat4"]
	if statTbl == nil {
		return nil
	}
	type stat4Update struct {
		rowid int64
		vals  []Value
	}
	var updates []stat4Update
	err := e.pager.tableScan(statTbl.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, err := decodeTableRow(statTbl, rowid, payload)
		if err != nil || len(vals) < 6 {
			return true, nil
		}
		if !vals[0].IsNull() && strings.EqualFold(vals[0].AsString(), oldName) {
			cp := cloneValues(vals)
			cp[0] = TextValue(newName)
			if !cp[1].IsNull() && strings.EqualFold(cp[1].AsString(), oldName) {
				cp[1] = TextValue(newName)
			}
			updates = append(updates, stat4Update{rowid: rowid, vals: cp})
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	for _, u := range updates {
		rec := EncodeRecord(u.vals)
		if _, err := e.pager.tableInsert(statTbl.RootPage, u.rowid, rec, true); err != nil {
			return err
		}
	}
	return nil
}

// ============================================================================
// Skew-Aware Equality & Range Cardinality Estimation from sqlite_stat4
// ============================================================================

func compareStat4Prefix(sampleVals []Value, probePrefix []Value, desc []bool) int {
	for i := 0; i < len(probePrefix); i++ {
		sv := NullValue()
		if i < len(sampleVals) {
			sv = sampleVals[i]
		}
		if c := compareIndexKeyVal(sv, probePrefix[i], i < len(desc) && desc[i]); c != 0 {
			return c
		}
	}
	return 0
}

func stat4EffectiveTotalRows(samples []*stat4Sample, fallbackTotal int64) int64 {
	total := fallbackTotal
	if len(samples) > 0 {
		last := samples[len(samples)-1]
		if len(last.nlt) > 0 && len(last.neq) > 0 {
			end := last.nlt[0] + last.neq[0]
			if end > total {
				total = end
			}
		}
	}
	if total < 1 {
		total = 1
	}
	return total
}

// estimateStat4EqRows estimates equality prefix selectivity from sorted sqlite_stat4 samples:
//   - Exact sample match at prefix depth d: returns sample.neq[d].
//   - Between adjacent samples (s_{i-1}, s_i): returns (nlt_i - nlt_{i-1} - neq_{i-1}) / max(1, ndlt_i - ndlt_{i-1} - 1), clamped >= 1.
func estimateStat4EqRows(samples []*stat4Sample, desc []bool, fallbackTotal int64, prefix []Value) int64 {
	if len(samples) == 0 || len(prefix) == 0 {
		return 1
	}
	d := len(prefix) - 1
	totalRows := stat4EffectiveTotalRows(samples, fallbackTotal)

	// Binary search for first sample >= prefix in B-Tree key order.
	idx := sort.Search(len(samples), func(i int) bool {
		return compareStat4Prefix(samples[i].vals, prefix, desc) >= 0
	})

	if idx < len(samples) && compareStat4Prefix(samples[idx].vals, prefix, desc) == 0 {
		if d < len(samples[idx].neq) {
			if samples[idx].neq[d] < 1 {
				return 1
			}
			return samples[idx].neq[d]
		}
		return 1
	}

	if idx == 0 {
		if d >= len(samples[0].nlt) || d >= len(samples[0].ndlt) {
			return 1
		}
		gapRows := samples[0].nlt[d]
		gapDist := samples[0].ndlt[d]
		if gapRows <= 0 || gapDist <= 0 {
			return 1
		}
		est := gapRows / gapDist
		if est < 1 {
			est = 1
		}
		return est
	}

	if idx >= len(samples) {
		prev := samples[len(samples)-1]
		if d >= len(prev.nlt) || d >= len(prev.neq) {
			return 1
		}
		after := totalRows - (prev.nlt[d] + prev.neq[d])
		if after <= 0 {
			return 1
		}
		return after
	}

	prev := samples[idx-1]
	cur := samples[idx]
	if d >= len(prev.nlt) || d >= len(prev.neq) || d >= len(prev.ndlt) ||
		d >= len(cur.nlt) || d >= len(cur.ndlt) {
		return 1
	}
	gapRows := cur.nlt[d] - prev.nlt[d] - prev.neq[d]
	gapDist := cur.ndlt[d] - prev.ndlt[d] - 1
	if gapDist < 1 {
		gapDist = 1
	}
	if gapRows <= 0 {
		return 1
	}
	est := gapRows / gapDist
	if est < 1 {
		est = 1
	}
	return est
}

func valueAsFloatForInterp(v Value) (float64, bool) {
	switch v.Kind() {
	case KindInt64:
		return float64(v.Int64()), true
	case KindFloat64:
		f := v.Float64()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func estimateStat4RankBounds(samples []*stat4Sample, desc []bool, totalRows int64, keyPrefix []Value) (rankBefore int64, rankAfter int64) {
	if len(samples) == 0 || len(keyPrefix) == 0 {
		return 0, totalRows
	}
	d := len(keyPrefix) - 1
	idx := sort.Search(len(samples), func(i int) bool {
		return compareStat4Prefix(samples[i].vals, keyPrefix, desc) >= 0
	})

	if idx < len(samples) && compareStat4Prefix(samples[idx].vals, keyPrefix, desc) == 0 {
		s := samples[idx]
		if d < len(s.nlt) && d < len(s.neq) {
			return s.nlt[d], s.nlt[d] + s.neq[d]
		}
		return 0, totalRows
	}

	if idx == 0 {
		s0 := samples[0]
		if d >= len(s0.nlt) {
			return 0, 0
		}
		if s0.nlt[d] <= 0 {
			return 0, 0
		}
		mid := s0.nlt[d] / 2
		return mid, mid
	}

	if idx >= len(samples) {
		last := samples[len(samples)-1]
		if d < len(last.nlt) && d < len(last.neq) {
			end := last.nlt[d] + last.neq[d]
			if totalRows > end {
				mid := end + (totalRows-end)/2
				return mid, mid
			}
			return end, end
		}
		return totalRows, totalRows
	}

	prev := samples[idx-1]
	cur := samples[idx]
	if d >= len(prev.nlt) || d >= len(prev.neq) || d >= len(cur.nlt) {
		return 0, totalRows
	}
	loRank := prev.nlt[d] + prev.neq[d]
	hiRank := cur.nlt[d]
	if hiRank <= loRank {
		return loRank, loRank
	}

	// Interpolate smoothly between prev and cur when sharing the leading equality prefix (d == 0 or equal 0..d-1).
	frac := 0.5
	sameLeading := d == 0 || compareStat4Prefix(prev.vals, keyPrefix[:d], desc) == 0 && compareStat4Prefix(cur.vals, keyPrefix[:d], desc) == 0
	if sameLeading && d < len(prev.vals) && d < len(cur.vals) {
		fPrev, okP := valueAsFloatForInterp(prev.vals[d])
		fCur, okC := valueAsFloatForInterp(cur.vals[d])
		fVal, okV := valueAsFloatForInterp(keyPrefix[d])
		if okP && okC && okV && fCur != fPrev {
			raw := (fVal - fPrev) / (fCur - fPrev)
			if raw < 0 {
				raw = 0
			} else if raw > 1 {
				raw = 1
			}
			frac = raw
		}
	}
	interp := loRank + int64(math.Round(frac*float64(hiRank-loRank)))
	return interp, interp
}

// estimateStat4RangeRows interpolates nlt / nlt+neq across sorted sqlite_stat4 samples
// to estimate cardinality for >, >=, <, <=, and BETWEEN predicates (with optional leading equality prefix).
func estimateStat4RangeRows(samples []*stat4Sample, desc []bool, fallbackTotal int64, eqPrefix []Value, rb *sqlColRangeBound) int64 {
	if len(samples) == 0 || rb == nil {
		return 1
	}
	totalRows := stat4EffectiveTotalRows(samples, fallbackTotal)
	rSlot := len(eqPrefix)
	isDesc := rSlot < len(desc) && desc[rSlot]

	sliceLo := int64(0)
	sliceHi := totalRows
	if len(eqPrefix) > 0 {
		sliceLo, sliceHi = estimateStat4RankBounds(samples, desc, totalRows, eqPrefix)
		if sliceHi <= sliceLo {
			return 1
		}
	}

	hasStart, startVal, startInc, hasEnd, endVal, endInc, skipNull := sqlBoundToBTreeBound(rb, isDesc)

	makeKey := func(v Value) []Value {
		k := make([]Value, len(eqPrefix)+1)
		copy(k, eqPrefix)
		k[len(eqPrefix)] = v
		return k
	}

	if skipNull {
		nBefore, nAfter := estimateStat4RankBounds(samples, desc, totalRows, makeKey(NullValue()))
		if !isDesc {
			if nAfter > sliceLo {
				sliceLo = nAfter
			}
		} else {
			if nBefore < sliceHi {
				sliceHi = nBefore
			}
		}
	}

	if hasStart {
		sBefore, sAfter := estimateStat4RankBounds(samples, desc, totalRows, makeKey(startVal))
		if startInc {
			if sBefore > sliceLo {
				sliceLo = sBefore
			}
		} else {
			if sAfter > sliceLo {
				sliceLo = sAfter
			}
		}
	}

	if hasEnd {
		eBefore, eAfter := estimateStat4RankBounds(samples, desc, totalRows, makeKey(endVal))
		if endInc {
			if eAfter < sliceHi {
				sliceHi = eAfter
			}
		} else {
			if eBefore < sliceHi {
				sliceHi = eBefore
			}
		}
	}

	est := sliceHi - sliceLo
	if est < 1 {
		est = 1
	}
	if est > totalRows {
		est = totalRows
	}
	return est
}

// tryExtractConcreteStat4Bounds checks whether concretePreds supplies concrete bound values
// for all eqCount prefix slots (and the trailing range slot when useRange is true).
func tryExtractConcreteIndexStat4Bounds(
	ts *tableSchema,
	idx *indexSchema,
	eqCount int,
	useRange bool,
	concretePreds *tableIndexPredicates,
) (prefix []Value, rb *sqlColRangeBound, ok bool) {
	if concretePreds == nil || (eqCount == 0 && !useRange) {
		return nil, nil, false
	}
	if eqCount > 0 {
		prefix = make([]Value, eqCount)
		for slot := 0; slot < eqCount; slot++ {
			if slot >= len(idx.ColIndices) {
				return nil, nil, false
			}
			ci := idx.ColIndices[slot]
			if ci >= 0 {
				v, exists := concretePreds.eqByCol[ci]
				if !exists {
					return nil, nil, false
				}
				prefix[slot] = v
			} else if slot < len(idx.ColExprs) && idx.ColExprs[slot] != nil {
				v, exists := concretePreds.eqByExpr[normalizeIndexExpr(ts, "", idx.ColExprs[slot])]
				if !exists {
					return nil, nil, false
				}
				prefix[slot] = v
			} else {
				return nil, nil, false
			}
		}
	}
	if useRange {
		if eqCount >= len(idx.ColIndices) {
			return nil, nil, false
		}
		ci := idx.ColIndices[eqCount]
		if ci >= 0 {
			rb = concretePreds.rangeByCol[ci]
		} else if eqCount < len(idx.ColExprs) && idx.ColExprs[eqCount] != nil {
			rb = concretePreds.rangeByExpr[normalizeIndexExpr(ts, "", idx.ColExprs[eqCount])]
		}
		if rb == nil {
			return nil, nil, false
		}
	}
	return prefix, rb, true
}

func tryExtractConcretePKStat4Bounds(
	ts *tableSchema,
	pkEqCount int,
	pkHasRange bool,
	concretePreds *tableIndexPredicates,
) (prefix []Value, rb *sqlColRangeBound, ok bool) {
	if concretePreds == nil || (pkEqCount == 0 && !pkHasRange) {
		return nil, nil, false
	}
	if pkEqCount > 0 {
		prefix = make([]Value, pkEqCount)
		for i := 0; i < pkEqCount; i++ {
			if i >= len(ts.PKColIndices) {
				return nil, nil, false
			}
			v, exists := concretePreds.eqByCol[ts.PKColIndices[i]]
			if !exists {
				return nil, nil, false
			}
			prefix[i] = v
		}
	}
	if pkHasRange {
		if pkEqCount >= len(ts.PKColIndices) {
			return nil, nil, false
		}
		rb = concretePreds.rangeByCol[ts.PKColIndices[pkEqCount]]
		if rb == nil {
			return nil, nil, false
		}
	}
	return prefix, rb, true
}

func estimateCandidateRowsWithStat4(
	samples []*stat4Sample,
	desc []bool,
	tableRows int64,
	stat1 *stat1Stats,
	totalKeyCols int,
	isUnique bool,
	eqCount int,
	hasRange bool,
	hasConcrete bool,
	concretePrefix []Value,
	concreteRange *sqlColRangeBound,
) (estRows int64, usedStat4 bool) {
	if isUnique && totalKeyCols > 0 && eqCount >= totalKeyCols {
		return 1, true
	}
	baseTotal := tableRows
	if stat1 != nil && stat1.RowCount > baseTotal {
		baseTotal = stat1.RowCount
	}
	if len(samples) > 0 && hasConcrete {
		if hasRange && concreteRange != nil {
			return estimateStat4RangeRows(samples, desc, baseTotal, concretePrefix, concreteRange), true
		}
		if eqCount > 0 {
			return estimateStat4EqRows(samples, desc, baseTotal, concretePrefix), true
		}
	}
	return 0, false
}

func estimateCandidateCostWithStat4(
	tableRows int64,
	stat1 *stat1Stats,
	samples []*stat4Sample,
	desc []bool,
	totalKeyCols int,
	isUnique bool,
	isPartial bool,
	noTableLookup bool,
	coversWhere bool,
	eqCount int,
	hasRange bool,
	hasConcrete bool,
	concretePrefix []Value,
	concreteRange *sqlColRangeBound,
) int64 {
	if estRows, ok := estimateCandidateRowsWithStat4(
		samples, desc, tableRows, stat1, totalKeyCols, isUnique,
		eqCount, hasRange, hasConcrete, concretePrefix, concreteRange,
	); ok {
		unitCost := int64(200)
		if noTableLookup {
			unitCost = 100
		}
		cost := estRows * unitCost
		if hasRange {
			cost -= 20
		}
		if isUnique && totalKeyCols > 0 && eqCount >= totalKeyCols {
			cost -= 15
		}
		if coversWhere {
			cost -= 10
		}
		if isPartial {
			cost -= 4
		}
		eqBonus := int64(eqCount)
		if eqBonus > 8 {
			eqBonus = 8
		}
		cost -= eqBonus
		if cost < 1 {
			cost = 1
		}
		return cost
	}

	return estimateStat1CandidateCost(
		tableRows, stat1, totalKeyCols, isUnique, isPartial,
		noTableLookup, coversWhere, eqCount, hasRange,
	)
}

// extractConcreteConstantPredicates extracts any concrete literal/bound-parameter equality and range
// bounds on ts from where (ignoring cross-table join expressions or unbound placeholders).
func (e *Engine) extractConcreteConstantPredicates(
	ctx context.Context,
	ts *tableSchema,
	alias string,
	where Expr,
	params []NamedParam,
) *tableIndexPredicates {
	if where == nil || ts == nil {
		return nil
	}
	preds := &tableIndexPredicates{
		eqByCol:     make(map[int]Value),
		rangeByCol:  make(map[int]*sqlColRangeBound),
		eqByExpr:    make(map[string]Value),
		rangeByExpr: make(map[string]*sqlColRangeBound),
	}

	resolveTargetCol := func(ex Expr) (ci int, isRowID bool, ok bool) {
		id, isID := ex.(*IdentExpr)
		if !isID {
			return -1, false, false
		}
		if id.Table != "" {
			tMatch := strings.EqualFold(id.Table, ts.Name) || (alias != "" && strings.EqualFold(id.Table, alias))
			if !tMatch {
				return -1, false, false
			}
		}
		cLow := strings.ToLower(id.Name)
		if idx, exists := ts.ColIndex[cLow]; exists {
			if idx == ts.RowIDColIdx && !ts.WithoutRowID {
				return idx, true, true
			}
			return idx, false, true
		}
		if isRowIDPseudoCol(cLow) && !ts.WithoutRowID {
			return -1, true, true
		}
		return -1, false, false
	}

	getColBound := func(ci int) *sqlColRangeBound {
		rb := preds.rangeByCol[ci]
		if rb == nil {
			rb = &sqlColRangeBound{}
			preds.rangeByCol[ci] = rb
		}
		return rb
	}
	getExprBound := func(sig string) *sqlColRangeBound {
		rb := preds.rangeByExpr[sig]
		if rb == nil {
			rb = &sqlColRangeBound{}
			preds.rangeByExpr[sig] = rb
		}
		return rb
	}
	recordOp := func(rb *sqlColRangeBound, op BinaryOp, v Value) {
		switch op {
		case OpGt:
			rb.addLower(v, false)
		case OpGte:
			rb.addLower(v, true)
		case OpLt:
			rb.addUpper(v, false)
		case OpLte:
			rb.addUpper(v, true)
		}
	}

	anyRecorded := false
	for _, conj := range splitConjuncts(where) {
		switch n := conj.(type) {
		case *BinaryExpr:
			switch n.Op {
			case OpEq, OpLt, OpLte, OpGt, OpGte:
				ci, isRID, okCol := resolveTargetCol(n.Left)
				rhs := n.Right
				op := n.Op
				if !okCol {
					ci, isRID, okCol = resolveTargetCol(n.Right)
					rhs = n.Left
					op = flipComparisonOp(op)
				}
				if okCol {
					if isRID {
						continue
					}
					val, hasVal, sarg := e.isSargableExplainValue(ctx, rhs, params)
					if !sarg || !hasVal || val.IsNull() {
						continue
					}
					coerced := ApplyAffinity(val, ts.Columns[ci].Affinity)
					if op == OpEq {
						preds.eqByCol[ci] = coerced
					} else {
						recordOp(getColBound(ci), op, coerced)
					}
					anyRecorded = true
					continue
				}
				if exprReferencesOnlyTable(ts, alias, n.Left) {
					val, hasVal, sarg := e.isSargableExplainValue(ctx, n.Right, params)
					if sarg && hasVal && !val.IsNull() {
						sig := normalizeIndexExpr(ts, alias, n.Left)
						coerced := ApplyAffinity(val, exprIndexTargetAffinity(ts, n.Left))
						if n.Op == OpEq {
							preds.eqByExpr[sig] = coerced
						} else {
							recordOp(getExprBound(sig), n.Op, coerced)
						}
						anyRecorded = true
						continue
					}
				}
				if exprReferencesOnlyTable(ts, alias, n.Right) {
					val, hasVal, sarg := e.isSargableExplainValue(ctx, n.Left, params)
					if sarg && hasVal && !val.IsNull() {
						sig := normalizeIndexExpr(ts, alias, n.Right)
						coerced := ApplyAffinity(val, exprIndexTargetAffinity(ts, n.Right))
						fop := flipComparisonOp(n.Op)
						if fop == OpEq {
							preds.eqByExpr[sig] = coerced
						} else {
							recordOp(getExprBound(sig), fop, coerced)
						}
						anyRecorded = true
						continue
					}
				}
			}
		case *BetweenExpr:
			if n.Not {
				continue
			}
			vL, hasL, sL := e.isSargableExplainValue(ctx, n.Low, params)
			vH, hasH, sH := e.isSargableExplainValue(ctx, n.High, params)
			if !sL || !sH || !hasL || !hasH || vL.IsNull() || vH.IsNull() {
				continue
			}
			if ci, isRID, okCol := resolveTargetCol(n.Expr); okCol && !isRID {
				aff := ts.Columns[ci].Affinity
				rb := getColBound(ci)
				rb.addLower(ApplyAffinity(vL, aff), true)
				rb.addUpper(ApplyAffinity(vH, aff), true)
				anyRecorded = true
			} else if exprReferencesOnlyTable(ts, alias, n.Expr) {
				aff := exprIndexTargetAffinity(ts, n.Expr)
				rb := getExprBound(normalizeIndexExpr(ts, alias, n.Expr))
				rb.addLower(ApplyAffinity(vL, aff), true)
				rb.addUpper(ApplyAffinity(vH, aff), true)
				anyRecorded = true
			}
		}
	}
	if !anyRecorded {
		return nil
	}
	return preds
}

// ============================================================================
// 2. Automatic Transient Join Lookup Indexes (AUTOMATIC COVERING INDEX)
// ============================================================================

const autoJoinIndexMinRows = 64

type autoJoinKeyCol struct {
	colIdx       int
	colName      string
	affinity     ColumnAffinity
	outerExpr    Expr
	outerIsIdent bool
}

type autoJoinIndexPlan struct {
	cols []autoJoinKeyCol
}

func hasAnyBoundTable(boundMask []bool) bool {
	for _, b := range boundMask {
		if b {
			return true
		}
	}
	return false
}

// extractAutoJoinKeyCols finds one or more equi-join predicates `T.col = <outer_expr>`
// where `<outer_expr>` depends only on already-bound outer tables (referencing >= 1 bound table).
func extractAutoJoinKeyCols(
	ctx context.Context,
	bindings []tableBinding,
	targetSlot int,
	ts *tableSchema,
	boundMask []bool,
	sargWhere Expr,
) []autoJoinKeyCol {
	if sargWhere == nil || ts == nil || !hasAnyBoundTable(boundMask) {
		return nil
	}

	resolveCol := func(ex Expr) (int, bool) {
		id, isID := ex.(*IdentExpr)
		if !isID {
			return -1, false
		}
		slot, isTrig, ok := resolveBindingSlotForIdent(ctx, bindings, id)
		if !ok || isTrig || slot != targetSlot {
			return -1, false
		}
		ci, exists := ts.ColIndex[strings.ToLower(id.Name)]
		if !exists || ci < 0 || ci >= len(ts.Columns) {
			return -1, false
		}
		if !isBinaryCollation(ts.Columns[ci].Collation) {
			return -1, false
		}
		return ci, true
	}

	isValidOuterJoinExpr := func(ex Expr) bool {
		if ex == nil {
			return false
		}
		info := analyzeExprTableRefs(ctx, bindings, ex)
		if info.volatile || info.tables[targetSlot] || len(info.tables) == 0 {
			return false
		}
		return refsSubsetOf(info.tables, boundMask)
	}

	seenCol := make(map[int]bool)
	var cols []autoJoinKeyCol
	for _, conj := range splitConjuncts(sargWhere) {
		bin, ok := conj.(*BinaryExpr)
		if !ok || bin.Op != OpEq {
			continue
		}
		if ci, okL := resolveCol(bin.Left); okL && !seenCol[ci] && isValidOuterJoinExpr(bin.Right) {
			seenCol[ci] = true
			_, outerIdent := bin.Right.(*IdentExpr)
			cols = append(cols, autoJoinKeyCol{
				colIdx:       ci,
				colName:      ts.Columns[ci].Name,
				affinity:     ts.Columns[ci].Affinity,
				outerExpr:    bin.Right,
				outerIsIdent: outerIdent,
			})
			continue
		}
		if ci, okR := resolveCol(bin.Right); okR && !seenCol[ci] && isValidOuterJoinExpr(bin.Left) {
			seenCol[ci] = true
			_, outerIdent := bin.Left.(*IdentExpr)
			cols = append(cols, autoJoinKeyCol{
				colIdx:       ci,
				colName:      ts.Columns[ci].Name,
				affinity:     ts.Columns[ci].Affinity,
				outerExpr:    bin.Left,
				outerIsIdent: outerIdent,
			})
		}
	}
	return cols
}

// planAutoJoinIndex determines whether joined base table m should materialize and probe a
// transient AUTOMATIC COVERING INDEX at the current join step.
func (e *Engine) planAutoJoinIndex(
	ctx context.Context,
	m *joinTableMeta,
	bindings []tableBinding,
	boundMask []bool,
	sargWhere Expr,
	params []NamedParam,
) *autoJoinIndexPlan {
	if m == nil || m.kind != jtRegularTable || m.ts == nil || m.hint.hasHint() {
		return nil
	}
	if !hasAnyBoundTable(boundMask) || sargWhere == nil {
		return nil
	}
	if baseTableCardinality(m) < autoJoinIndexMinRows {
		return nil
	}

	ts := m.ts
	alias := m.ref.Alias
	hasRowIDEq, eqCols, rangeCols, eqExprs, rangeExprs, _ := rewriteTargetExprWithBoundSargability(
		ctx, e, bindings, m.origIdx, ts, alias, boundMask, sargWhere, params,
	)
	concretePreds := m.relEng.extractConcreteConstantPredicates(ctx, ts, alias, sargWhere, params)

	if ts.WithoutRowID {
		pkEqCount := 0
		for _, pkCol := range ts.PKColIndices {
			if eqCols[pkCol] {
				pkEqCount++
			} else {
				break
			}
		}
		var pkRange *explainRangeFlags
		if pkEqCount < len(ts.PKColIndices) {
			pkRange = rangeCols[ts.PKColIndices[pkEqCount]]
		}
		usePK, bestIdx, _, _ := chooseBestExplainWithoutRowIDPlanWithStat4(
			ts, pkEqCount, pkRange, eqCols, rangeCols, eqExprs, rangeExprs, alias, sargWhere, concretePreds,
		)
		if usePK || bestIdx != nil {
			return nil
		}
	} else {
		if hasRowIDEq {
			return nil
		}
		bestIdx, _, _ := chooseBestExplainRowIDIndexWithStat4(
			ts, eqCols, rangeCols, eqExprs, rangeExprs, alias, sargWhere, m.covSpec, concretePreds,
		)
		if bestIdx != nil {
			return nil
		}
	}

	keyCols := extractAutoJoinKeyCols(ctx, bindings, m.origIdx, ts, boundMask, sargWhere)
	if len(keyCols) == 0 {
		return nil
	}
	return &autoJoinIndexPlan{cols: keyCols}
}

func formatAutoJoinIndexExplain(m *joinTableMeta, plan *autoJoinIndexPlan) string {
	tblLabel := formatExplainTableLabel(m.ts.Name, m.ref.Alias)
	conds := make([]string, len(plan.cols))
	for i, c := range plan.cols {
		conds[i] = c.colName + "=?"
	}
	return fmt.Sprintf("SEARCH %s USING AUTOMATIC COVERING INDEX (%s)", tblLabel, strings.Join(conds, " AND "))
}

type transientAutoJoinIndex struct {
	plan    *autoJoinIndexPlan
	buckets map[string][]rowSlice
}

// appendCanonicalEqKey serializes v into dst such that two non-NULL SQLite Values satisfy
// CompareValues(a, b) == 0 if and only if they produce the exact same byte sequence.
func appendCanonicalEqKey(dst []byte, v Value) []byte {
	var tmp [8]byte
	switch v.Kind() {
	case KindInt64:
		dst = append(dst, 'I')
		binary.BigEndian.PutUint64(tmp[:], uint64(v.Int64()))
		return append(dst, tmp[:]...)

	case KindFloat64:
		f := v.Float64()
		if f == 0 {
			dst = append(dst, 'I')
			binary.BigEndian.PutUint64(tmp[:], 0)
			return append(dst, tmp[:]...)
		}
		if !math.IsNaN(f) && !math.IsInf(f, 0) && f >= -9223372036854775808.0 && f < 9223372036854775808.0 && math.Trunc(f) == f {
			i := int64(f)
			if compareIntFloat(i, f) == 0 {
				dst = append(dst, 'I')
				binary.BigEndian.PutUint64(tmp[:], uint64(i))
				return append(dst, tmp[:]...)
			}
		}
		dst = append(dst, 'F')
		binary.BigEndian.PutUint64(tmp[:], math.Float64bits(f))
		return append(dst, tmp[:]...)

	case KindText:
		s := v.Text()
		dst = append(dst, 'T')
		binary.BigEndian.PutUint64(tmp[:], uint64(len(s)))
		dst = append(dst, tmp[:]...)
		return append(dst, s...)

	case KindBlob:
		b := v.blob
		dst = append(dst, 'B')
		binary.BigEndian.PutUint64(tmp[:], uint64(len(b)))
		dst = append(dst, tmp[:]...)
		return append(dst, b...)

	default:
		return append(dst, 'N')
	}
}

func (e *Engine) buildTransientAutoJoinIndex(
	ctx context.Context,
	m *joinTableMeta,
	plan *autoJoinIndexPlan,
	bindings []tableBinding,
	sargWhere Expr,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) (*transientAutoJoinIndex, error) {
	var localOnly []Expr
	for _, c := range splitConjuncts(sargWhere) {
		info := analyzeExprTableRefs(ctx, bindings, c)
		if !info.volatile && len(info.tables) == 1 && info.tables[m.origIdx] {
			localOnly = append(localOnly, c)
		}
	}
	localWhere := combineConjunctSlice(localOnly)

	var scanned []rowSlice
	var err error
	if m.ts.WithoutRowID {
		scanned, err = m.relEng.scanWithoutRowIDTableWithFilterCTE(ctx, m.ts, m.ref.Alias, localWhere, params, cteScope)
	} else {
		scanned, err = m.relEng.scanSingleTableWithFilterCTE(ctx, m.ts, m.ref.Alias, localWhere, params, cteScope)
	}
	if err != nil {
		return nil, err
	}

	buckets := make(map[string][]rowSlice, len(scanned))
	keyBuf := make([]byte, 0, len(plan.cols)*16)
	for _, rs := range scanned {
		keyBuf = keyBuf[:0]
		hasNull := false
		for _, kc := range plan.cols {
			if kc.colIdx >= len(rs.values) || rs.values[kc.colIdx].IsNull() {
				hasNull = true
				break
			}
			v := rs.values[kc.colIdx]
			if kc.affinity != AffinityBlob {
				v = ApplyAffinity(v, kc.affinity)
			}
			keyBuf = appendCanonicalEqKey(keyBuf, v)
		}
		if hasNull {
			continue
		}
		k := string(keyBuf)
		buckets[k] = append(buckets[k], rs)
	}

	return &transientAutoJoinIndex{
		plan:    plan,
		buckets: buckets,
	}, nil
}

func (idx *transientAutoJoinIndex) probe(outerEC *evalContext, lRow *evalRow) ([]rowSlice, error) {
	if idx == nil || len(idx.buckets) == 0 {
		return nil, nil
	}
	outerEC.row = lRow
	var stackBuf [64]byte
	keyBuf := stackBuf[:0]
	for _, kc := range idx.plan.cols {
		v, err := evalExpr(outerEC, kc.outerExpr)
		if err != nil {
			return nil, err
		}
		if v.IsNull() {
			return nil, nil
		}
		if kc.affinity != AffinityBlob {
			v = ApplyAffinity(v, kc.affinity)
		}
		keyBuf = appendCanonicalEqKey(keyBuf, v)
	}
	return idx.buckets[string(keyBuf)], nil
}

// ============================================================================
// 3. Advanced FTS5: UNINDEXED Metadata, NEAR(...) Clump Proximity, ^ Anchor,
//    and Maintenance Control Commands ('rebuild', 'integrity-check', 'optimize')
// ============================================================================

type ftsTokenSpan struct {
	start int
	end   int
}

type ftsDocColKey struct {
	docid int64
	col   int
}

type ftsDocColPosKey struct {
	docid int64
	col   int
	pos   int
}

func formatFTSUnindexedMeta(cols []VirtualColumnDef) string {
	var b strings.Builder
	for i, c := range cols {
		if i > 0 {
			b.WriteByte(',')
		}
		if c.Unindexed {
			b.WriteByte('1')
		} else {
			b.WriteByte('0')
		}
	}
	return b.String()
}

func applyFTSUnindexedMeta(vt *vtabSchema, raw string) {
	if vt == nil || raw == "" {
		return
	}
	parts := strings.Split(raw, ",")
	for i := 0; i < len(parts) && i < len(vt.Columns); i++ {
		flag := strings.TrimSpace(parts[i])
		if flag == "1" || strings.EqualFold(flag, "true") {
			vt.Columns[i].Unindexed = true
		}
	}
}

// countNearClumpMatches counts valid FTS5 NEAR(..., maxDist) clumps in a single document column.
// Per SQLite FTS5 NEAR semantics, a combination of spans [s_j, e_j] (one per child j) forms a valid
// NEAR clump iff max_j(s_j) - min_j(e_j) - 1 <= maxDist.
func countNearClumpMatches(childSpans [][]ftsTokenSpan, maxDist int) int {
	m := len(childSpans)
	if m == 0 {
		return 0
	}
	for j := 0; j < m; j++ {
		if len(childSpans[j]) == 0 {
			return 0
		}
	}
	if m == 1 {
		return len(childSpans[0])
	}

	idx := make([]int, m)
	matches := 0
	for {
		minJ := 0
		minEnd := childSpans[0][idx[0]].end
		maxStart := childSpans[0][idx[0]].start
		for j := 1; j < m; j++ {
			sp := childSpans[j][idx[j]]
			if sp.end < minEnd {
				minEnd = sp.end
				minJ = j
			}
			if sp.start > maxStart {
				maxStart = sp.start
			}
		}
		if maxStart-minEnd-1 <= maxDist {
			matches++
		}
		idx[minJ]++
		if idx[minJ] >= len(childSpans[minJ]) {
			break
		}
	}
	return matches
}

// markNearClumpSpans marks every token position in hitMask that participates in at least one
// valid FTS5 NEAR(..., maxDist) clump within a single column (for highlight() and snippet()).
func markNearClumpSpans(childSpans [][]ftsTokenSpan, maxDist int, hitMask []bool) bool {
	m := len(childSpans)
	if m == 0 {
		return false
	}
	for j := 0; j < m; j++ {
		if len(childSpans[j]) == 0 {
			return false
		}
	}
	if m == 1 {
		for _, sp := range childSpans[0] {
			for k := sp.start; k <= sp.end && k < len(hitMask); k++ {
				if k >= 0 {
					hitMask[k] = true
				}
			}
		}
		return true
	}

	matchedAny := false
	for anchorJ := 0; anchorJ < m; anchorJ++ {
		for _, anchorSpan := range childSpans[anchorJ] {
			minE := anchorSpan.end
			maxS := minE + maxDist + 1
			if anchorSpan.start > maxS {
				continue
			}
			allSatisfied := true
			for k := 0; k < m; k++ {
				hasK := false
				for _, sp := range childSpans[k] {
					if sp.end >= minE && sp.start <= maxS {
						hasK = true
						break
					}
				}
				if !hasK {
					allSatisfied = false
					break
				}
			}
			if !allSatisfied {
				continue
			}
			matchedAny = true
			for k := 0; k < m; k++ {
				for _, sp := range childSpans[k] {
					if sp.end >= minE && sp.start <= maxS {
						for p := sp.start; p <= sp.end && p < len(hitMask); p++ {
							if p >= 0 {
								hitMask[p] = true
							}
						}
					}
				}
			}
		}
	}
	return matchedAny
}

func (e *Engine) collectFTSSpansByDocCol(
	vt *vtabSchema,
	sh *ftsShadowHandles,
	node *ftsQueryNode,
	effectiveColFilter int,
) (map[ftsDocColKey][]ftsTokenSpan, error) {
	if effectiveColFilter >= 0 && effectiveColFilter < len(vt.Columns) && vt.Columns[effectiveColFilter].Unindexed {
		return map[ftsDocColKey][]ftsTokenSpan{}, nil
	}

	switch node.kind {
	case ftsNodeTerm, ftsNodePrefix:
		var rawHits []ftsPostingHit
		var err error
		if node.kind == ftsNodeTerm {
			rawHits, err = e.lookupExactTermPostings(sh, node.term, effectiveColFilter)
		} else {
			rawHits, err = e.lookupPrefixPostings(sh, node.term, effectiveColFilter)
		}
		if err != nil {
			return nil, err
		}
		out := make(map[ftsDocColKey][]ftsTokenSpan)
		for _, h := range rawHits {
			if h.col >= 0 && h.col < len(vt.Columns) && vt.Columns[h.col].Unindexed {
				continue
			}
			if node.anchored && h.pos != 0 {
				continue
			}
			key := ftsDocColKey{docid: h.docid, col: h.col}
			out[key] = append(out[key], ftsTokenSpan{start: h.pos, end: h.pos})
		}
		for k := range out {
			spans := out[k]
			sort.Slice(spans, func(i, j int) bool {
				if spans[i].end != spans[j].end {
					return spans[i].end < spans[j].end
				}
				return spans[i].start < spans[j].start
			})
		}
		return out, nil

	case ftsNodePhrase:
		plen := len(node.phrase)
		if plen == 0 {
			return map[ftsDocColKey][]ftsTokenSpan{}, nil
		}
		firstHits, err := e.lookupExactTermPostings(sh, node.phrase[0], effectiveColFilter)
		if err != nil {
			return nil, err
		}
		if len(firstHits) == 0 {
			return map[ftsDocColKey][]ftsTokenSpan{}, nil
		}
		occ0 := make(map[ftsDocColKey][]int)
		for _, h := range firstHits {
			if h.col >= 0 && h.col < len(vt.Columns) && vt.Columns[h.col].Unindexed {
				continue
			}
			if node.anchored && h.pos != 0 {
				continue
			}
			k := ftsDocColKey{docid: h.docid, col: h.col}
			occ0[k] = append(occ0[k], h.pos)
		}
		if len(occ0) == 0 {
			return map[ftsDocColKey][]ftsTokenSpan{}, nil
		}

		subSets := make([]map[ftsDocColPosKey]bool, plen)
		for j := 1; j < plen; j++ {
			jhits, err := e.lookupExactTermPostings(sh, node.phrase[j], effectiveColFilter)
			if err != nil {
				return nil, err
			}
			if len(jhits) == 0 {
				return map[ftsDocColKey][]ftsTokenSpan{}, nil
			}
			m := make(map[ftsDocColPosKey]bool, len(jhits))
			for _, h := range jhits {
				k := ftsDocColKey{docid: h.docid, col: h.col}
				if _, ok := occ0[k]; ok {
					m[ftsDocColPosKey{docid: h.docid, col: h.col, pos: h.pos}] = true
				}
			}
			if len(m) == 0 {
				return map[ftsDocColKey][]ftsTokenSpan{}, nil
			}
			subSets[j] = m
		}

		out := make(map[ftsDocColKey][]ftsTokenSpan)
		for key, starts := range occ0 {
			sort.Ints(starts)
			for _, p0 := range starts {
				okSeq := true
				for j := 1; j < plen; j++ {
					if !subSets[j][ftsDocColPosKey{docid: key.docid, col: key.col, pos: p0 + j}] {
						okSeq = false
						break
					}
				}
				if okSeq {
					out[key] = append(out[key], ftsTokenSpan{start: p0, end: p0 + plen - 1})
				}
			}
		}
		return out, nil

	default:
		return map[ftsDocColKey][]ftsTokenSpan{}, nil
	}
}

func collectInMemoryChildSpans(colToks []ftsToken, node *ftsQueryNode) []ftsTokenSpan {
	if len(colToks) == 0 || node == nil {
		return nil
	}
	switch node.kind {
	case ftsNodeTerm:
		var out []ftsTokenSpan
		for _, tk := range colToks {
			if node.anchored && tk.pos != 0 {
				continue
			}
			if tk.term == node.term {
				out = append(out, ftsTokenSpan{start: tk.pos, end: tk.pos})
			}
		}
		return out

	case ftsNodePrefix:
		var out []ftsTokenSpan
		for _, tk := range colToks {
			if node.anchored && tk.pos != 0 {
				continue
			}
			if strings.HasPrefix(tk.term, node.term) {
				out = append(out, ftsTokenSpan{start: tk.pos, end: tk.pos})
			}
		}
		return out

	case ftsNodePhrase:
		plen := len(node.phrase)
		if plen == 0 || len(colToks) < plen {
			return nil
		}
		var out []ftsTokenSpan
		maxI := len(colToks) - plen
		if node.anchored {
			maxI = 0
		}
		for i := 0; i <= maxI; i++ {
			if node.anchored && colToks[i].pos != 0 {
				break
			}
			ok := true
			for j := 0; j < plen; j++ {
				if colToks[i+j].term != node.phrase[j] {
					ok = false
					break
				}
			}
			if ok {
				out = append(out, ftsTokenSpan{start: colToks[i].pos, end: colToks[i+plen-1].pos})
			}
		}
		return out

	default:
		return nil
	}
}

// execFTSControlCommand handles SQLite FTS5 special maintenance commands invoked via
// INSERT INTO <vtab>(<vtab>) VALUES ('rebuild'), ('integrity-check'), or ('optimize').
func (e *Engine) execFTSControlCommand(ctx context.Context, vt *vtabSchema, sh *ftsShadowHandles, cmdVal Value) error {
	if cmdVal.IsNull() {
		return fmt.Errorf("%w: invalid NULL fts5 control command on %s", ErrSyntax, vt.Name)
	}
	cmd := strings.ToLower(strings.TrimSpace(cmdVal.AsString()))
	switch cmd {
	case "rebuild":
		return e.rebuildFTSShadowIndex(ctx, vt, sh)
	case "integrity-check":
		return e.verifyFTSShadowIntegrity(ctx, vt, sh)
	case "optimize":
		return e.optimizeFTSShadowIndex(ctx, vt, sh)
	default:
		return fmt.Errorf("%w: unknown fts5 special command %q for %s", ErrSyntax, cmdVal.AsString(), vt.Name)
	}
}

type ftsContentSnapshotRow struct {
	docid   int64
	colVals []Value
}

func (e *Engine) readAllFTSContentRows(ctx context.Context, vt *vtabSchema, sh *ftsShadowHandles) ([]ftsContentSnapshotRow, error) {
	var rows []ftsContentSnapshotRow
	err := e.pager.tableScan(sh.contentTS.RootPage, func(rowid int64, payload []byte) (bool, error) {
		if ctx != nil {
			if cerr := ctx.Err(); cerr != nil {
				return false, cerr
			}
		}
		vals, err := decodeTableRow(sh.contentTS, rowid, payload)
		if err != nil {
			return false, err
		}
		colVals := make([]Value, len(vt.Columns))
		for i := range vt.Columns {
			if 1+i < len(vals) {
				colVals[i] = vals[1+i]
			} else {
				colVals[i] = NullValue()
			}
		}
		rows = append(rows, ftsContentSnapshotRow{docid: rowid, colVals: colVals})
		return true, nil
	})
	return rows, err
}

func (e *Engine) rebuildFTSShadowIndex(ctx context.Context, vt *vtabSchema, sh *ftsShadowHandles) error {
	contentRows, err := e.readAllFTSContentRows(ctx, vt, sh)
	if err != nil {
		return err
	}

	// Reset postings table, both postings B-Tree indexes, and doclen table cleanly in place.
	if err := e.pager.resetBTreeKeepRoot(sh.postTS.RootPage, PageTypeLeafTable); err != nil {
		return err
	}
	if err := e.pager.resetBTreeKeepRoot(sh.termIdx.RootPage, PageTypeLeafIndex); err != nil {
		return err
	}
	if err := e.pager.resetBTreeKeepRoot(sh.docIdx.RootPage, PageTypeLeafIndex); err != nil {
		return err
	}
	if err := e.pager.resetBTreeKeepRoot(sh.doclenTS.RootPage, PageTypeLeafTable); err != nil {
		return err
	}

	nextPostID := int64(1)
	for _, cr := range contentRows {
		if ctx != nil {
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}
		}
		totalTokens := int64(0)
		colLens := make([]string, len(vt.Columns))
		for colIdx, colDef := range vt.Columns {
			if colDef.Unindexed || cr.colVals[colIdx].IsNull() {
				colLens[colIdx] = "0"
				continue
			}
			toks := tokenizeFTS(cr.colVals[colIdx].AsString(), vt.Tokenizer)
			colLens[colIdx] = strconv.Itoa(len(toks))
			totalTokens += int64(len(toks))

			for _, tk := range toks {
				pid := nextPostID
				nextPostID++
				postRow := []Value{
					IntValue(pid),
					TextValue(tk.term),
					IntValue(cr.docid),
					IntValue(int64(colIdx)),
					IntValue(int64(tk.pos)),
				}
				if _, err := e.pager.tableInsert(sh.postTS.RootPage, pid, encodeTableRow(sh.postTS, postRow), false); err != nil {
					return err
				}
				if err := e.pager.indexInsert(
					sh.termIdx.RootPage,
					[]Value{TextValue(tk.term), IntValue(cr.docid)},
					pid,
					false,
					sh.termIdx.Desc,
					sh.termIdx.Name,
				); err != nil {
					return err
				}
				if err := e.pager.indexInsert(
					sh.docIdx.RootPage,
					[]Value{IntValue(cr.docid)},
					pid,
					false,
					sh.docIdx.Desc,
					sh.docIdx.Name,
				); err != nil {
					return err
				}
			}
		}

		doclenRow := []Value{
			IntValue(cr.docid),
			IntValue(totalTokens),
			TextValue(strings.Join(colLens, ",")),
		}
		if _, err := e.pager.tableInsert(sh.doclenTS.RootPage, cr.docid, encodeTableRow(sh.doclenTS, doclenRow), true); err != nil {
			return err
		}
	}
	return nil
}

type ftsPostingTuple struct {
	docid int64
	col   int64
	pos   int64
	term  string
}

func sortFTSPostingTuples(s []ftsPostingTuple) {
	sort.Slice(s, func(i, j int) bool {
		if s[i].docid != s[j].docid {
			return s[i].docid < s[j].docid
		}
		if s[i].col != s[j].col {
			return s[i].col < s[j].col
		}
		if s[i].pos != s[j].pos {
			return s[i].pos < s[j].pos
		}
		return s[i].term < s[j].term
	})
}

func (e *Engine) verifyFTSShadowIntegrity(ctx context.Context, vt *vtabSchema, sh *ftsShadowHandles) error {
	contentRows, err := e.readAllFTSContentRows(ctx, vt, sh)
	if err != nil {
		return err
	}

	type doclenSpec struct {
		total   int64
		colLens string
	}
	wantDoclen := make(map[int64]doclenSpec, len(contentRows))
	var wantPostings []ftsPostingTuple

	for _, cr := range contentRows {
		totalTokens := int64(0)
		colLens := make([]string, len(vt.Columns))
		for colIdx, colDef := range vt.Columns {
			if colDef.Unindexed || cr.colVals[colIdx].IsNull() {
				colLens[colIdx] = "0"
				continue
			}
			toks := tokenizeFTS(cr.colVals[colIdx].AsString(), vt.Tokenizer)
			colLens[colIdx] = strconv.Itoa(len(toks))
			totalTokens += int64(len(toks))
			for _, tk := range toks {
				wantPostings = append(wantPostings, ftsPostingTuple{
					docid: cr.docid,
					col:   int64(colIdx),
					pos:   int64(tk.pos),
					term:  tk.term,
				})
			}
		}
		wantDoclen[cr.docid] = doclenSpec{
			total:   totalTokens,
			colLens: strings.Join(colLens, ","),
		}
	}

	// 1. Verify <vtab>_doclen matches content rows 1-to-1.
	gotDoclenCount := 0
	err = e.pager.tableScan(sh.doclenTS.RootPage, func(rowid int64, payload []byte) (bool, error) {
		gotDoclenCount++
		vals, err := decodeTableRow(sh.doclenTS, rowid, payload)
		if err != nil {
			return false, fmt.Errorf("%w: fts5 integrity-check failed for %s: corrupt doclen row %d: %v", ErrCorruptPage, vt.Name, rowid, err)
		}
		want, exists := wantDoclen[rowid]
		if !exists {
			return false, fmt.Errorf("%w: fts5 integrity-check failed for %s: orphan doclen row %d", ErrCorruptPage, vt.Name, rowid)
		}
		if len(vals) < 3 || vals[1].Kind() != KindInt64 || vals[1].Int64() != want.total || vals[2].AsString() != want.colLens {
			return false, fmt.Errorf("%w: fts5 integrity-check failed for %s: doclen mismatch at rowid %d", ErrCorruptPage, vt.Name, rowid)
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	if gotDoclenCount != len(wantDoclen) {
		return fmt.Errorf("%w: fts5 integrity-check failed for %s: doclen row count %d != content row count %d", ErrCorruptPage, vt.Name, gotDoclenCount, len(wantDoclen))
	}

	// 2. Verify <vtab>_postings table rows (postid, term, docid, col, pos) match expected postings 1-to-1.
	type pidTermDoc struct {
		term  string
		docid int64
	}
	tableByPID := make(map[int64]pidTermDoc)
	var gotTablePostings []ftsPostingTuple
	err = e.pager.tableScan(sh.postTS.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, err := decodeTableRow(sh.postTS, rowid, payload)
		if err != nil {
			return false, fmt.Errorf("%w: fts5 integrity-check failed for %s: corrupt posting row %d: %v", ErrCorruptPage, vt.Name, rowid, err)
		}
		if len(vals) < 5 || vals[1].Kind() != KindText || vals[2].Kind() != KindInt64 || vals[3].Kind() != KindInt64 || vals[4].Kind() != KindInt64 {
			return false, fmt.Errorf("%w: fts5 integrity-check failed for %s: invalid posting columns at row %d", ErrCorruptPage, vt.Name, rowid)
		}
		tableByPID[rowid] = pidTermDoc{term: vals[1].Text(), docid: vals[2].Int64()}
		gotTablePostings = append(gotTablePostings, ftsPostingTuple{
			docid: vals[2].Int64(),
			col:   vals[3].Int64(),
			pos:   vals[4].Int64(),
			term:  vals[1].Text(),
		})
		return true, nil
	})
	if err != nil {
		return err
	}

	// 3. Verify term index B-Tree entries ([term, docid, pid]) match <vtab>_postings 1-to-1.
	idxEntryCount := 0
	err = e.pager.indexBTreeScan(sh.termIdx.RootPage, func(keys []Value) (bool, error) {
		if len(keys) < 3 || keys[0].Kind() != KindText || keys[1].Kind() != KindInt64 || keys[2].Kind() != KindInt64 {
			return false, fmt.Errorf("%w: fts5 integrity-check failed for %s: invalid term index entry", ErrCorruptPage, vt.Name)
		}
		idxEntryCount++
		pid := keys[2].Int64()
		rec, ok := tableByPID[pid]
		if !ok || rec.term != keys[0].Text() || rec.docid != keys[1].Int64() {
			return false, fmt.Errorf("%w: fts5 integrity-check failed for %s: term index out of sync at postid %d", ErrCorruptPage, vt.Name, pid)
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	if idxEntryCount != len(gotTablePostings) {
		return fmt.Errorf("%w: fts5 integrity-check failed for %s: term index count %d != postings count %d", ErrCorruptPage, vt.Name, idxEntryCount, len(gotTablePostings))
	}

	// 4. Verify docid index B-Tree entries ([docid, pid]) match <vtab>_postings 1-to-1.
	docIdxCount := 0
	err = e.pager.indexBTreeScan(sh.docIdx.RootPage, func(keys []Value) (bool, error) {
		if len(keys) < 2 || keys[0].Kind() != KindInt64 || keys[1].Kind() != KindInt64 {
			return false, fmt.Errorf("%w: fts5 integrity-check failed for %s: invalid docid index entry", ErrCorruptPage, vt.Name)
		}
		docIdxCount++
		pid := keys[1].Int64()
		rec, ok := tableByPID[pid]
		if !ok || rec.docid != keys[0].Int64() {
			return false, fmt.Errorf("%w: fts5 integrity-check failed for %s: docid index out of sync at postid %d", ErrCorruptPage, vt.Name, pid)
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	if docIdxCount != len(gotTablePostings) {
		return fmt.Errorf("%w: fts5 integrity-check failed for %s: docid index count %d != postings count %d", ErrCorruptPage, vt.Name, docIdxCount, len(gotTablePostings))
	}

	sortFTSPostingTuples(wantPostings)
	sortFTSPostingTuples(gotTablePostings)

	if len(gotTablePostings) != len(wantPostings) {
		return fmt.Errorf("%w: fts5 integrity-check failed for %s: postings count %d != expected %d", ErrCorruptPage, vt.Name, len(gotTablePostings), len(wantPostings))
	}
	for i := range wantPostings {
		if gotTablePostings[i] != wantPostings[i] {
			return fmt.Errorf("%w: fts5 integrity-check failed for %s: posting mismatch at #%d (%+v vs %+v)", ErrCorruptPage, vt.Name, i, gotTablePostings[i], wantPostings[i])
		}
	}
	return nil
}

func (e *Engine) optimizeFTSShadowIndex(ctx context.Context, vt *vtabSchema, sh *ftsShadowHandles) error {
	// Compact postings & doclen shadow B-Trees in canonical ascending (docid, col, pos) order.
	return e.rebuildFTSShadowIndex(ctx, vt, sh)
}
