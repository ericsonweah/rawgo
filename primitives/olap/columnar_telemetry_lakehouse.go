package olap

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type rleRun struct {
	code   uint32
	length uint32
}

type compressedDimColumn struct {
	name       string
	dictionary []string
	runs       []rleRun
}

func encodeDictRLEColumn(name string, vals []string) (compressedDimColumn, int, int) {
	rawBytes := 0
	distinctSet := make(map[string]struct{})
	for _, s := range vals {
		rawBytes += len(s) + 8
		distinctSet[s] = struct{}{}
	}
	dict := make([]string, 0, len(distinctSet))
	for s := range distinctSet {
		dict = append(dict, s)
	}
	sort.Strings(dict)
	codeMap := make(map[string]uint32, len(dict))
	compBytes := 0
	for i, s := range dict {
		codeMap[s] = uint32(i)
		compBytes += len(s) + 4
	}

	var runs []rleRun
	for _, s := range vals {
		code := codeMap[s]
		if len(runs) > 0 && runs[len(runs)-1].code == code {
			runs[len(runs)-1].length++
		} else {
			runs = append(runs, rleRun{code: code, length: 1})
		}
	}
	compBytes += len(runs) * 8 // 4B code + 4B run length
	return compressedDimColumn{
		name:       name,
		dictionary: dict,
		runs:       runs,
	}, rawBytes, compBytes
}

func (c compressedDimColumn) decodeRowValues(rowCount int) []string {
	out := make([]string, 0, rowCount)
	for _, r := range c.runs {
		val := ""
		if int(r.code) < len(c.dictionary) {
			val = c.dictionary[r.code]
		}
		for k := uint32(0); k < r.length; k++ {
			out = append(out, val)
		}
	}
	for len(out) < rowCount {
		out = append(out, "")
	}
	return out[:rowCount]
}

// TelemetrySpanRecord represents a structured telemetry span/log row ingested into a columnar lakehouse block.
type TelemetrySpanRecord struct {
	TraceID     string  `json:"trace_id"`
	Service     string  `json:"service"`
	Region      string  `json:"region"`
	Route       string  `json:"route"`
	StatusClass string  `json:"status_class"` // "2xx", "4xx", "5xx"
	HostID      string  `json:"host_id"`
	LatencyMS   float64 `json:"latency_ms"`
	BytesOut    int64   `json:"bytes_out"`
}

// LakehouseBlockSummary reports dictionary/RLE compression and zone-map bounds for one immutable columnar block.
type LakehouseBlockSummary struct {
	BlockID          string    `json:"block_id"`
	ScopeID          string    `json:"scope_id"`
	RowCount         int       `json:"row_count"`
	RawBytes         int       `json:"raw_bytes"`
	CompressedBytes  int       `json:"compressed_bytes"`
	CompressionRatio float64   `json:"compression_ratio"`
	MinLatencyMS     float64   `json:"min_latency_ms"`
	MaxLatencyMS     float64   `json:"max_latency_ms"`
	DistinctServices int       `json:"distinct_services"`
	DistinctRegions  int       `json:"distinct_regions"`
	CreatedAt        time.Time `json:"created_at"`
}

// LakehouseRollupQuery specifies a vectorized analytical rollup with optional zone-map & dimension predicates.
type LakehouseRollupQuery struct {
	GroupByDimension string  `json:"group_by_dimension"` // "service", "region", "route", "status_class", "host_id"
	FilterService    string  `json:"filter_service,omitempty"`
	FilterRegion     string  `json:"filter_region,omitempty"`
	MinLatencyMS     float64 `json:"min_latency_ms,omitempty"`
}

// LakehouseRollupCell represents one aggregated group from a vectorized columnar scan + DDSketch/HLL rollup.
type LakehouseRollupCell struct {
	GroupKey       string  `json:"group_key"`
	SpanCount      int64   `json:"span_count"`
	ErrorCount     int64   `json:"error_count"`
	ErrorRatePct   float64 `json:"error_rate_pct"`
	AvgLatencyMS   float64 `json:"avg_latency_ms"`
	P50LatencyMS   float64 `json:"p50_latency_ms"`
	P95LatencyMS   float64 `json:"p95_latency_ms"`
	P99LatencyMS   float64 `json:"p99_latency_ms"`
	MaxLatencyMS   float64 `json:"max_latency_ms"`
	TotalBytesOut  int64   `json:"total_bytes_out"`
	DistinctTraces uint64  `json:"distinct_traces"`
}

// LakehouseRollupResult reports query latency, zone-map block pruning, compression stats, and rollup cells.
type LakehouseRollupResult struct {
	ScopeID          string                  `json:"scope_id"`
	GroupByDimension string                  `json:"group_by_dimension"`
	TotalBlocks      int                     `json:"total_blocks"`
	ScannedBlocks    int                     `json:"scanned_blocks"`
	PrunedBlocks     int                     `json:"pruned_blocks"`
	TotalRowsStored  int                     `json:"total_rows_stored"`
	MatchedRows      int                     `json:"matched_rows"`
	RawBytesTotal    int                     `json:"raw_bytes_total"`
	CompressedBytes  int                     `json:"compressed_bytes"`
	CompressionRatio float64                 `json:"compression_ratio"`
	ExecMicros       int64                   `json:"exec_micros"`
	Cells            []LakehouseRollupCell   `json:"cells"`
	RecentBlocks     []LakehouseBlockSummary `json:"recent_blocks,omitempty"`
	QueriedAt        time.Time               `json:"queried_at"`
}

type columnarBlock struct {
	summary   LakehouseBlockSummary
	service   compressedDimColumn
	region    compressedDimColumn
	route     compressedDimColumn
	status    compressedDimColumn
	host      compressedDimColumn
	traceHashes []uint64
	latencies []float64
	bytesOut  []int64
}

// TelemetryLakehouse stores dictionary + RLE compressed columnar blocks per tenant/host scope
// and executes zone-map-pruned vectorized GROUP BY + DDSketch percentile + HLL distinct rollups.
type TelemetryLakehouse struct {
	mu     sync.RWMutex
	scopes map[string][]*columnarBlock
	seq    atomic.Uint64
}

// NewTelemetryLakehouse constructs an empty columnar analytical telemetry lakehouse.
func NewTelemetryLakehouse() *TelemetryLakehouse {
	return &TelemetryLakehouse{
		scopes: make(map[string][]*columnarBlock),
	}
}

// SyntheticTelemetryBatch generates a realistic, deterministic batch of multi-region service spans
// sorted by (Service, Region, Route) so dictionary + RLE columnar compression achieves high density.
func SyntheticTelemetryBatch(hostID string, count int) []TelemetrySpanRecord {
	if count <= 0 {
		count = 120
	}
	if strings.TrimSpace(hostID) == "" {
		hostID = "srv-iad-01"
	}
	services := []string{"checkout-api", "edge-gateway", "identity-sso", "ledger-worker"}
	regions := []string{"us-east", "eu-central", "ap-northeast"}
	routes := []string{"POST /v1/checkout", "GET /v1/session", "POST /v1/webhook", "GET /healthz"}

	rows := make([]TelemetrySpanRecord, count)
	for i := 0; i < count; i++ {
		svc := services[(i/15)%len(services)]
		reg := regions[(i/10)%len(regions)]
		rt := routes[(i/8)%len(routes)]
		status := "2xx"
		baseLat := 14.0 + float64((i*7)%35)
		if i%19 == 0 {
			status = "5xx"
			baseLat = 210.0 + float64((i*13)%90)
		} else if i%11 == 0 {
			status = "4xx"
			baseLat = 48.0 + float64((i*5)%25)
		}
		if reg == "ap-northeast" {
			baseLat += 22.0
		}
		rows[i] = TelemetrySpanRecord{
			TraceID:     fmt.Sprintf("tr_%s_%05d", hostID, i+1),
			Service:     svc,
			Region:      reg,
			Route:       rt,
			StatusClass: status,
			HostID:      hostID,
			LatencyMS:   baseLat,
			BytesOut:    int64(1024 + (i%16)*512),
		}
	}
	return rows
}

// IngestBatch dictionary- and RLE-compresses a batch of TelemetrySpanRecords into an immutable columnar block.
func (l *TelemetryLakehouse) IngestBatch(scopeID string, records []TelemetrySpanRecord) (LakehouseBlockSummary, error) {
	scope := strings.TrimSpace(scopeID)
	if l == nil || scope == "" || len(records) == 0 {
		return LakehouseBlockSummary{}, ErrInvalidQuery
	}

	// Sort batch by (Service, Region, Route, StatusClass) to maximize RLE run lengths inside the block!
	sorted := make([]TelemetrySpanRecord, len(records))
	copy(sorted, records)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Service != sorted[j].Service {
			return sorted[i].Service < sorted[j].Service
		}
		if sorted[i].Region != sorted[j].Region {
			return sorted[i].Region < sorted[j].Region
		}
		if sorted[i].Route != sorted[j].Route {
			return sorted[i].Route < sorted[j].Route
		}
		return sorted[i].StatusClass < sorted[j].StatusClass
	})

	n := len(sorted)
	svcs := make([]string, n)
	regs := make([]string, n)
	rts := make([]string, n)
	sts := make([]string, n)
	hosts := make([]string, n)
	traceHashes := make([]uint64, n)
	lats := make([]float64, n)
	bytesOut := make([]int64, n)

	minLat := math.Inf(1)
	maxLat := math.Inf(-1)

	for i, r := range sorted {
		svcs[i] = defaultOLAPStr(r.Service, "default-svc")
		regs[i] = defaultOLAPStr(r.Region, "us-east")
		rts[i] = defaultOLAPStr(r.Route, "GET /")
		sts[i] = defaultOLAPStr(r.StatusClass, "2xx")
		hosts[i] = defaultOLAPStr(r.HostID, "host-1")
		tid := strings.TrimSpace(r.TraceID)
		if tid == "" {
			tid = fmt.Sprintf("t_%d", i)
		} else {
			tid = r.TraceID
		}
		traceHashes[i] = hashString64(tid)
		lats[i] = r.LatencyMS
		bytesOut[i] = r.BytesOut
		if r.LatencyMS < minLat {
			minLat = r.LatencyMS
		}
		if r.LatencyMS > maxLat {
			maxLat = r.LatencyMS
		}
	}

	svcCol, r1, c1 := encodeDictRLEColumn("service", svcs)
	regCol, r2, c2 := encodeDictRLEColumn("region", regs)
	rtCol, r3, c3 := encodeDictRLEColumn("route", rts)
	stCol, r4, c4 := encodeDictRLEColumn("status_class", sts)
	hostCol, r5, c5 := encodeDictRLEColumn("host_id", hosts)

	// Numeric columns: raw struct row overhead vs packed columnar slices (delta/quantized representation estimate)
	rawTotal := r1 + r2 + r3 + r4 + r5 + n*48
	compTotal := c1 + c2 + c3 + c4 + c5 + n*14 // quantized 4B latency + 4B bytes + 6B trace fingerprint
	if compTotal <= 0 {
		compTotal = 1
	}
	ratio := math.Round((float64(rawTotal)/float64(compTotal))*100) / 100

	blkID := fmt.Sprintf("blk_%s_%d", scope, l.seq.Add(1))
	sum := LakehouseBlockSummary{
		BlockID:          blkID,
		ScopeID:          scope,
		RowCount:         n,
		RawBytes:         rawTotal,
		CompressedBytes:  compTotal,
		CompressionRatio: ratio,
		MinLatencyMS:     minLat,
		MaxLatencyMS:     maxLat,
		DistinctServices: len(svcCol.dictionary),
		DistinctRegions:  len(regCol.dictionary),
		CreatedAt:        time.Now().UTC().Truncate(time.Millisecond),
	}

	blk := &columnarBlock{
		summary:     sum,
		service:     svcCol,
		region:      regCol,
		route:       rtCol,
		status:      stCol,
		host:        hostCol,
		traceHashes: traceHashes,
		latencies:   lats,
		bytesOut:    bytesOut,
	}

	l.mu.Lock()
	blocks := append(l.scopes[scope], blk)
	if len(blocks) > 32 {
		blocks = blocks[len(blocks)-32:]
	}
	l.scopes[scope] = blocks
	l.mu.Unlock()

	return sum, nil
}

// QueryRollup executes a zone-map-pruned, vectorized columnar scan and aggregates per-group DDSketch
// latency quantiles (P50, P95, P99) and HyperLogLog++ distinct trace cardinalities.
func (l *TelemetryLakehouse) QueryRollup(scopeID string, q LakehouseRollupQuery) (LakehouseRollupResult, error) {
	started := time.Now()
	scope := strings.TrimSpace(scopeID)
	if l == nil || scope == "" {
		return LakehouseRollupResult{}, ErrInvalidQuery
	}

	dim := strings.ToLower(strings.TrimSpace(q.GroupByDimension))
	switch dim {
	case "", "service":
		dim = "service"
	case "region", "route", "status_class", "host_id":
	default:
		return LakehouseRollupResult{}, fmt.Errorf("%w: unsupported group_by_dimension %q", ErrInvalidQuery, q.GroupByDimension)
	}

	l.mu.RLock()
	blocks := append([]*columnarBlock(nil), l.scopes[scope]...)
	l.mu.RUnlock()

	type groupAgg struct {
		count     int64
		errors    int64
		sumLat    float64
		maxLat    float64
		sumBytes  int64
		ddSketch  *DDSketch
		hllTraces *HLLSketch
	}
	groups := make(map[string]*groupAgg)

	filterSvc := strings.TrimSpace(q.FilterService)
	filterReg := strings.TrimSpace(q.FilterRegion)

	scannedBlocks := 0
	prunedBlocks := 0
	totalRows := 0
	matchedRows := 0
	rawBytesTot := 0
	compBytesTot := 0
	recentSummaries := make([]LakehouseBlockSummary, 0, min(8, len(blocks)))

	for i := len(blocks) - 1; i >= 0 && len(recentSummaries) < 8; i-- {
		recentSummaries = append(recentSummaries, blocks[i].summary)
	}

	for _, blk := range blocks {
		n := blk.summary.RowCount
		totalRows += n
		rawBytesTot += blk.summary.RawBytes
		compBytesTot += blk.summary.CompressedBytes

		// Zone-map & dictionary pruning: skip entire block without decoding RLE runs if impossible to match!
		if q.MinLatencyMS > 0 && blk.summary.MaxLatencyMS < q.MinLatencyMS {
			prunedBlocks++
			continue
		}
		var wantSvcCode uint32
		if filterSvc != "" {
			code, ok := dictLookupCode(blk.service.dictionary, filterSvc)
			if !ok {
				prunedBlocks++
				continue
			}
			wantSvcCode = code
		}
		var wantRegCode uint32
		if filterReg != "" {
			code, ok := dictLookupCode(blk.region.dictionary, filterReg)
			if !ok {
				prunedBlocks++
				continue
			}
			wantRegCode = code
		}

		scannedBlocks++

		var groupCol *compressedDimColumn
		switch dim {
		case "service":
			groupCol = &blk.service
		case "region":
			groupCol = &blk.region
		case "route":
			groupCol = &blk.route
		case "status_class":
			groupCol = &blk.status
		case "host_id":
			groupCol = &blk.host
		}

		err5xxCode, has5xx := dictLookupCode(blk.status.dictionary, "5xx")

		// Map block-local dictionary codes directly to *groupAgg pointers (zero per-row string hashing).
		var stackCodeAggs [16]*groupAgg
		var codeAggs []*groupAgg
		dictLen := len(groupCol.dictionary)
		if dictLen <= len(stackCodeAggs) {
			codeAggs = stackCodeAggs[:dictLen]
		} else {
			codeAggs = make([]*groupAgg, dictLen)
		}
		var emptyKeyAgg *groupAgg
		getGroupAggByCode := func(code uint32) *groupAgg {
			if int(code) < len(codeAggs) {
				if agg := codeAggs[code]; agg != nil {
					return agg
				}
				gk := groupCol.dictionary[code]
				agg, exists := groups[gk]
				if !exists {
					agg = &groupAgg{
						ddSketch:  NewDDSketch(0.01),
						hllTraces: NewHLLSketch(10),
					}
					groups[gk] = agg
				}
				codeAggs[code] = agg
				return agg
			}
			if emptyKeyAgg == nil {
				agg, exists := groups[""]
				if !exists {
					agg = &groupAgg{
						ddSketch:  NewDDSketch(0.01),
						hllTraces: NewHLLSketch(10),
					}
					groups[""] = agg
				}
				emptyKeyAgg = agg
			}
			return emptyKeyAgg
		}

		// Step RLE dictionary runs directly by uint32 code and runLength stride without decoding []string slices.
		gCur := newRLECursor(groupCol.runs, n)
		stCur := newRLECursor(blk.status.runs, n)
		var svcCur, regCur rleCursor
		hasSvcFilter := filterSvc != ""
		hasRegFilter := filterReg != ""
		if hasSvcFilter {
			svcCur = newRLECursor(blk.service.runs, n)
		}
		if hasRegFilter {
			regCur = newRLECursor(blk.region.runs, n)
		}

		minLatFilter := q.MinLatencyMS
		hasLatFilter := minLatFilter > 0

		r := 0
		for r < n {
			rem := uint32(n - r)
			step := gCur.rem
			if stCur.rem < step {
				step = stCur.rem
			}
			if hasSvcFilter && svcCur.rem < step {
				step = svcCur.rem
			}
			if hasRegFilter && regCur.rem < step {
				step = regCur.rem
			}
			if step > rem {
				step = rem
			}
			if step == 0 {
				break
			}

			gCode := gCur.code
			stCode := stCur.code
			svcMatch := !hasSvcFilter || svcCur.code == wantSvcCode
			regMatch := !hasRegFilter || regCur.code == wantRegCode

			end := r + int(step)
			if svcMatch && regMatch {
				is5xx := has5xx && stCode == err5xxCode
				if !hasLatFilter {
					agg := getGroupAggByCode(gCode)
					matchedRows += int(step)
					agg.count += int64(step)
					if is5xx {
						agg.errors += int64(step)
					}
					for i := r; i < end; i++ {
						lat := blk.latencies[i]
						agg.sumLat += lat
						if lat > agg.maxLat {
							agg.maxLat = lat
						}
						agg.sumBytes += blk.bytesOut[i]
						agg.ddSketch.Add(lat)
						agg.hllTraces.AddUint64(blk.traceHashes[i])
					}
				} else {
					var agg *groupAgg
					for i := r; i < end; i++ {
						lat := blk.latencies[i]
						if lat < minLatFilter {
							continue
						}
						if agg == nil {
							agg = getGroupAggByCode(gCode)
						}
						matchedRows++
						agg.count++
						if is5xx {
							agg.errors++
						}
						agg.sumLat += lat
						if lat > agg.maxLat {
							agg.maxLat = lat
						}
						agg.sumBytes += blk.bytesOut[i]
						agg.ddSketch.Add(lat)
						agg.hllTraces.AddUint64(blk.traceHashes[i])
					}
				}
			}

			gCur.advance(step, n-end)
			stCur.advance(step, n-end)
			if hasSvcFilter {
				svcCur.advance(step, n-end)
			}
			if hasRegFilter {
				regCur.advance(step, n-end)
			}
			r = end
		}
	}

	cells := make([]LakehouseRollupCell, 0, len(groups))
	for gk, agg := range groups {
		errPct := 0.0
		avgLat := 0.0
		if agg.count > 0 {
			errPct = math.Round((float64(agg.errors)*10000.0)/float64(agg.count)) / 100.0
			avgLat = math.Round((agg.sumLat/float64(agg.count))*100.0) / 100.0
		}
		cells = append(cells, LakehouseRollupCell{
			GroupKey:       gk,
			SpanCount:      agg.count,
			ErrorCount:     agg.errors,
			ErrorRatePct:   errPct,
			AvgLatencyMS:   avgLat,
			P50LatencyMS:   math.Round(agg.ddSketch.Quantile(0.50)*100.0) / 100.0,
			P95LatencyMS:   math.Round(agg.ddSketch.Quantile(0.95)*100.0) / 100.0,
			P99LatencyMS:   math.Round(agg.ddSketch.Quantile(0.99)*100.0) / 100.0,
			MaxLatencyMS:   math.Round(agg.maxLat*100.0) / 100.0,
			TotalBytesOut:  agg.sumBytes,
			DistinctTraces: agg.hllTraces.Estimate(),
		})
	}
	sort.Slice(cells, func(i, j int) bool {
		if cells[i].P95LatencyMS != cells[j].P95LatencyMS {
			return cells[i].P95LatencyMS > cells[j].P95LatencyMS
		}
		return cells[i].GroupKey < cells[j].GroupKey
	})

	compRatio := 1.0
	if compBytesTot > 0 {
		compRatio = math.Round((float64(rawBytesTot)/float64(compBytesTot))*100.0) / 100.0
	}
	execUs := max(int64(1), time.Since(started).Microseconds())

	return LakehouseRollupResult{
		ScopeID:          scope,
		GroupByDimension: dim,
		TotalBlocks:      len(blocks),
		ScannedBlocks:    scannedBlocks,
		PrunedBlocks:     prunedBlocks,
		TotalRowsStored:  totalRows,
		MatchedRows:      matchedRows,
		RawBytesTotal:    rawBytesTot,
		CompressedBytes:  compBytesTot,
		CompressionRatio: compRatio,
		ExecMicros:       execUs,
		Cells:            cells,
		RecentBlocks:     recentSummaries,
		QueriedAt:        time.Now().UTC().Truncate(time.Millisecond),
	}, nil
}

type rleCursor struct {
	runs []rleRun
	idx  int
	code uint32
	rem  uint32
}

func newRLECursor(runs []rleRun, totalRows int) rleCursor {
	c := rleCursor{runs: runs}
	c.fillNext(totalRows)
	return c
}

func (c *rleCursor) fillNext(remainingRows int) {
	for c.idx < len(c.runs) {
		r := c.runs[c.idx]
		c.idx++
		if r.length > 0 {
			c.code = r.code
			c.rem = r.length
			return
		}
	}
	c.code = math.MaxUint32
	if remainingRows > 0 {
		c.rem = uint32(remainingRows)
	} else {
		c.rem = 0
	}
}

func (c *rleCursor) advance(step uint32, remainingRows int) {
	if c.rem > step {
		c.rem -= step
		return
	}
	c.fillNext(remainingRows)
}

func dictLookupCode(sortedDict []string, target string) (uint32, bool) {
	idx := sort.SearchStrings(sortedDict, target)
	if idx < len(sortedDict) && sortedDict[idx] == target {
		return uint32(idx), true
	}
	return 0, false
}

func dictContains(sortedDict []string, target string) bool {
	_, ok := dictLookupCode(sortedDict, target)
	return ok
}

func defaultOLAPStr(s, fb string) string {
	if strings.TrimSpace(s) == "" {
		return fb
	}
	return s
}
