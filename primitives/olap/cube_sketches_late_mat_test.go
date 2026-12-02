package olap

import (
	"fmt"
	"math"
	"math/rand"
	"sort"
	"testing"
)

func TestV020Version(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version == v0.2.0, got %q", Version)
	}
}

func TestV020BuildDataCube_LatticeGroupingIDAndIcebergPruning(t *testing.T) {
	rows := []Row{
		{"region": "US", "tier": "Enterprise", "channel": "Web", "revenue": 400.0},
		{"region": "US", "tier": "Enterprise", "channel": "Web", "revenue": 600.0},
		{"region": "US", "tier": "SMB", "channel": "API", "revenue": 150.0},
		{"region": "EU", "tier": "Enterprise", "channel": "API", "revenue": 500.0},
		{"region": "EU", "tier": "SMB", "channel": "Web", "revenue": 80.0},
		{"region": "APAC", "tier": "Enterprise", "channel": "Web", "revenue": 270.0},
	}

	// 1. Full 2^3 = 8-cuboid CUBE
	cubeRep, err := BuildDataCube(rows, DataCubeSpec{
		Dimensions:    []string{"region", "tier", "channel"},
		MeasureColumn: "revenue",
		Mode:          CubeFull,
	})
	if err != nil {
		t.Fatalf("BuildDataCube CubeFull failed: %v", err)
	}
	if cubeRep.CuboidCount != 8 {
		t.Fatalf("expected 8 cuboids for 3D CUBE, got %d", cubeRep.CuboidCount)
	}
	if len(cubeRep.Dictionaries["region"]) != 4 || cubeRep.Dictionaries["region"][0] != "ALL" {
		t.Fatalf("unexpected region dictionary: %v", cubeRep.Dictionaries["region"])
	}

	// Verify grand total cell has GroupingID == 0b111 == 7 and exact sum = 2000, count = 6.
	foundGrandTotal := false
	foundRegionOnlyEU := false
	for _, cell := range cubeRep.Cells {
		if cell.GroupingID == 7 {
			foundGrandTotal = true
			if cell.Count != 6 || math.Abs(cell.Sum-2000.0) > 1e-9 || cell.DimValues["region"] != "ALL" {
				t.Fatalf("unexpected grand total cell: %+v", cell)
			}
		}
		// Grouping by region only => tier & channel rolled up => GroupingID = 0b011 = 3.
		if cell.GroupingID == 3 && cell.DimValues["region"] == "EU" {
			foundRegionOnlyEU = true
			if cell.Count != 2 || math.Abs(cell.Sum-580.0) > 1e-9 || cell.DimValues["tier"] != "ALL" || cell.DimValues["channel"] != "ALL" {
				t.Fatalf("unexpected (EU, ALL, ALL) cell: %+v", cell)
			}
		}
	}
	if !foundGrandTotal || !foundRegionOnlyEU {
		t.Fatalf("missing expected lattice cells: grandTotal=%v euSubtotal=%v", foundGrandTotal, foundRegionOnlyEU)
	}

	// 2. Hierarchical ROLLUP (d+1 = 4 cuboids with GroupingIDs 0, 1, 3, 7)
	rollupRep, err := BuildDataCube(rows, DataCubeSpec{
		Dimensions:    []string{"region", "tier", "channel"},
		MeasureColumn: "revenue",
		Mode:          CubeRollup,
	})
	if err != nil {
		t.Fatalf("BuildDataCube CubeRollup failed: %v", err)
	}
	if rollupRep.CuboidCount != 4 {
		t.Fatalf("expected 4 cuboids for 3D ROLLUP, got %d", rollupRep.CuboidCount)
	}
	seenGIDs := map[uint64]bool{}
	for _, c := range rollupRep.Cells {
		seenGIDs[c.GroupingID] = true
	}
	for _, wantGID := range []uint64{0, 1, 3, 7} {
		if !seenGIDs[wantGID] {
			t.Fatalf("ROLLUP missing GroupingID %d (got %v)", wantGID, seenGIDs)
		}
	}

	// 3. Explicit GROUPING SETS + Iceberg MinSupportCount / MinSumMeasure + TopK pruning
	icebergRep, err := BuildDataCube(rows, DataCubeSpec{
		Dimensions:      []string{"region", "tier", "channel"},
		MeasureColumn:   "revenue",
		Mode:            CubeGroupingSets,
		GroupingSets:    [][]string{{"region", "tier"}, {"channel"}, {}},
		MinSupportCount: 2,
		MinSumMeasure:   500.0,
		TopK:            3,
	})
	if err != nil {
		t.Fatalf("BuildDataCube CubeGroupingSets Iceberg failed: %v", err)
	}
	if icebergRep.CuboidCount != 3 {
		t.Fatalf("expected 3 grouping-set cuboids, got %d", icebergRep.CuboidCount)
	}
	if len(icebergRep.Cells) != 3 || icebergRep.PrunedCells <= 0 {
		t.Fatalf("expected TopK=3 pruned cells, got len=%d pruned=%d", len(icebergRep.Cells), icebergRep.PrunedCells)
	}
	for i, c := range icebergRep.Cells {
		if c.Count < 2 || c.Sum < 500.0 {
			t.Fatalf("cell %d violated Iceberg thresholds: %+v", i, c)
		}
		if i > 0 && c.Sum > icebergRep.Cells[i-1].Sum {
			t.Fatalf("TopK cells not sorted descending by Sum: %+v", icebergRep.Cells)
		}
	}
}

func TestV020HLLSketch_PrecisionRangeMergeAndUnder2PctErrorAtP12(t *testing.T) {
	// Verify valid precisions p in [4..16].
	for p := uint8(4); p <= 16; p++ {
		s := NewHLLSketch(p)
		if s.Precision() != p || s.NumRegisters() != (1<<p) {
			t.Fatalf("p=%d: unexpected Precision=%d NumRegisters=%d", p, s.Precision(), s.NumRegisters())
		}
		if s.Estimate() != 0 {
			t.Fatalf("p=%d: empty sketch should estimate 0, got %d", p, s.Estimate())
		}
	}

	// Verify < 2% mean/RMS relative error at p = 12 (theoretical Cramér-Rao SE = 1.30%, Flajolet SE = 1.625%)
	// across small-range LinearCounting, transition zone, and asymptotic cardinalities.
	cardinalities := []int{50, 250, 1000, 4096, 12000, 30000, 150000, 500000}
	const trials = 16
	for _, n := range cardinalities {
		sumAbsRelErr := 0.0
		sumSqRelErr := 0.0
		for tr := 0; tr < trials; tr++ {
			hll := NewHLLSketch(12)
			base := uint64(tr+1) * 100_000_000
			for i := 0; i < n; i++ {
				hll.AddUint64(base + uint64(i))
				if i%11 == 0 {
					hll.AddUint64(base + uint64(i)) // idempotence check
				}
			}
			est := hll.EstimateFloat()
			relErr := math.Abs(est-float64(n)) / float64(n)
			if relErr >= 0.045 {
				t.Fatalf("HLL++ p=12 cardinality=%d trial=%d outlier relErr=%.4f", n, tr, relErr)
			}
			sumAbsRelErr += relErr
			sumSqRelErr += relErr * relErr
		}
		meanRelErr := sumAbsRelErr / float64(trials)
		rmseRelErr := math.Sqrt(sumSqRelErr / float64(trials))
		if meanRelErr >= 0.02 || rmseRelErr >= 0.02 {
			t.Fatalf("HLL++ p=12 cardinality=%d: meanRelErr=%.4f rmseRelErr=%.4f (expected < 2%%)",
				n, meanRelErr, rmseRelErr)
		}
	}

	// Verify AddBytes + distributed Merge equivalence (overlapping shards).
	s1 := NewHLLSketch(12)
	s2 := NewHLLSketch(12)
	single := NewHLLSketch(12)
	for i := 0; i < 60000; i++ {
		key := []byte(fmt.Sprintf("tenant-event-%08d", i))
		single.AddBytes(key)
		if i < 40000 {
			s1.AddBytes(key)
		}
		if i >= 20000 {
			s2.AddBytes(key)
		}
	}
	if err := s1.Merge(s2); err != nil {
		t.Fatalf("HLL Merge failed: %v", err)
	}
	if s1.Estimate() != single.Estimate() {
		t.Fatalf("merged HLL estimate %d != single-stream estimate %d", s1.Estimate(), single.Estimate())
	}
	relErrMerged := math.Abs(float64(s1.Estimate())-60000.0) / 60000.0
	if relErrMerged >= 0.02 {
		t.Fatalf("merged HLL AddBytes relErr=%.4f (>= 2%%)", relErrMerged)
	}

	// Incompatible precision merge returns error.
	if err := s1.Merge(NewHLLSketch(10)); err == nil {
		t.Fatalf("expected error merging p=10 into p=12")
	}
}

func TestV020DDSketch_RelativeErrorGuaranteeAndMerge(t *testing.T) {
	const alpha = 0.01
	rng := rand.New(rand.NewSource(20261115))

	// Heavy-tailed lognormal + multi-order-of-magnitude latency samples (0.05 ms .. 50,000 ms)
	const n = 50000
	samples := make([]float64, n)
	shardA := NewDDSketch(alpha)
	shardB := NewDDSketch(alpha)
	full := NewDDSketch(alpha)

	for i := 0; i < n; i++ {
		v := math.Exp(rng.NormFloat64()*1.8 + 2.5)
		samples[i] = v
		full.Add(v)
		if i%2 == 0 {
			shardA.Add(v)
		} else {
			shardB.Add(v)
		}
	}
	if err := shardA.Merge(shardB); err != nil {
		t.Fatalf("DDSketch Merge failed: %v", err)
	}
	if shardA.Count() != n {
		t.Fatalf("expected merged count %d, got %d", n, shardA.Count())
	}

	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)

	for _, q := range []float64{0.50, 0.90, 0.95, 0.99, 0.999} {
		trueRank := int(math.Floor(q * float64(n-1)))
		exactQ := sorted[trueRank]
		estFull := full.Quantile(q)
		estMerged := shardA.Quantile(q)

		if math.Abs(estFull-estMerged) > 1e-12 {
			t.Fatalf("q=%.3f: merged Quantile %.6f != single Quantile %.6f", q, estMerged, estFull)
		}
		relErr := math.Abs(estFull-exactQ) / exactQ
		if relErr > alpha {
			t.Fatalf("q=%.3f: DDSketch est=%.6f exact=%.6f relErr=%.6f exceeds alpha=%.4f",
				q, estFull, exactQ, relErr, alpha)
		}
	}

	// Also verify zero and negative observations.
	signed := NewDDSketch(0.01)
	for i := -500; i <= 500; i++ {
		signed.Add(float64(i))
	}
	if signed.Quantile(0.50) != 0 {
		t.Fatalf("expected symmetric signed median == 0, got %v", signed.Quantile(0.50))
	}
	if negP05 := signed.Quantile(0.05); math.Abs(negP05 - -450.0)/450.0 > 0.015 {
		t.Fatalf("unexpected negative P05: %v", negP05)
	}
}

func TestV020FilterVectorBatchLateMaterialized_ParityAndProjection(t *testing.T) {
	const n = 5000
	rows := make([]Row, n)
	for i := 0; i < n; i++ {
		rows[i] = Row{
			"id":       float64(i),
			"status":   []string{"PENDING", "SETTLED", "FAILED", "REVERSED"}[i%4],
			"amount":   float64((i * 37) % 10000),
			"region":   []string{"US", "EU", "APAC", "LATAM", "MEA"}[i%5],
			"payload1": fmt.Sprintf("audit-blob-payload-alpha-%06d", i),
			"payload2": fmt.Sprintf("audit-blob-payload-beta-%06d", i),
		}
	}

	vbLate := NewVectorBatch(rows)
	vbEager := NewVectorBatch(rows)
	preds := []Predicate{
		{Column: "status", Op: "=", Value: "SETTLED"},
		{Column: "amount", Op: ">=", Value: 9200.0},
		{Column: "region", Op: "=", Value: "EU"},
	}

	// Eager baseline
	applyVectorPredicates(vbEager, preds)
	eagerRows := vbEager.ToRows()

	// Late-materialized scan projecting only ("id", "amount")
	res := FilterVectorBatchLateMaterialized(vbLate, preds, []string{"id", "amount"})
	if res.SelectedRows != len(eagerRows) || len(res.Rows) != len(eagerRows) {
		t.Fatalf("SelectedRows=%d want %d", res.SelectedRows, len(eagerRows))
	}
	// First predicate scans 5000 cells; second scans 1250; third scans ~100 -> far below 3*5000 = 15000!
	if res.PredicateCellsEvaluated >= n*2 {
		t.Fatalf("expected short-circuited PredicateCellsEvaluated < %d, got %d", n*2, res.PredicateCellsEvaluated)
	}
	if res.PayloadCellsMaterialized != len(eagerRows)*2 {
		t.Fatalf("expected PayloadCellsMaterialized=%d, got %d", len(eagerRows)*2, res.PayloadCellsMaterialized)
	}
	for i, r := range res.Rows {
		if len(r) != 2 {
			t.Fatalf("row %d materialized %d columns instead of 2: %v", i, len(r), r)
		}
		if r["id"] != eagerRows[i]["id"] || r["amount"] != eagerRows[i]["amount"] {
			t.Fatalf("row %d mismatch: got %v want id=%v amount=%v", i, r, eagerRows[i]["id"], eagerRows[i]["amount"])
		}
	}
}

func makeBenchmarkWideVectorBatch(n int) (*VectorBatch, []Predicate) {
	rows := make([]Row, n)
	for i := 0; i < n; i++ {
		rows[i] = Row{
			"id":       float64(i),
			"tenant":   []string{"t0", "t1", "t2", "t3", "t4", "t5", "t6", "t7", "t8", "t9"}[i%10],
			"amount":   float64((i * 73) % 10000),
			"tier":     []string{"FREE", "PRO", "ENTERPRISE"}[i%3],
			"payloadA": fmt.Sprintf("wide-json-document-col-a-%06d", i),
			"payloadB": fmt.Sprintf("wide-json-document-col-b-%06d", i),
			"payloadC": fmt.Sprintf("wide-json-document-col-c-%06d", i),
			"payloadD": fmt.Sprintf("wide-json-document-col-d-%06d", i),
		}
	}
	preds := []Predicate{
		{Column: "amount", Op: ">=", Value: 9700.0}, // 3% selectivity
		{Column: "tenant", Op: "=", Value: "t3"},    // 0.3% combined
		{Column: "tier", Op: "=", Value: "ENTERPRISE"},
	}
	return NewVectorBatch(rows), preds
}

func BenchmarkV020EagerMaterializedScan_10KRows(b *testing.B) {
	baseVB, preds := makeBenchmarkWideVectorBatch(10000)
	fullSel := make([]int, baseVB.RowCount)
	for i := range fullSel {
		fullSel[i] = i
	}

	b.ReportAllocs()
	b.ResetTimer()
	total := 0
	for i := 0; i < b.N; i++ {
		// Materialize all active rows first, or restore selection + applyVectorPredicates + full ToRows.
		selCopy := make([]int, len(fullSel))
		copy(selCopy, fullSel)
		vb := &VectorBatch{
			RowCount:  baseVB.RowCount,
			Selection: selCopy,
			Columns:   baseVB.Columns,
		}
		// Eagerly materialize unfiltered batch before post-filtering/projecting vs full column ToRows:
		applyVectorPredicates(vb, preds)
		out := vb.ToRows()
		total += len(out)
	}
	if total == 0 {
		b.Fatal("expected non-empty result")
	}
}

func BenchmarkV020LateMaterializedScan_10KRows(b *testing.B) {
	baseVB, preds := makeBenchmarkWideVectorBatch(10000)
	proj := []string{"id", "amount"}

	b.ReportAllocs()
	b.ResetTimer()
	total := 0
	for i := 0; i < b.N; i++ {
		res := FilterVectorBatchLateMaterialized(baseVB, preds, proj)
		total += res.SelectedRows
	}
	if total == 0 {
		b.Fatal("expected non-empty result")
	}
}

func BenchmarkV020HLLSketch_AddUint64_P12(b *testing.B) {
	s := NewHLLSketch(12)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.AddUint64(uint64(i))
	}
}

func BenchmarkV020DDSketch_Add_Alpha001(b *testing.B) {
	d := NewDDSketch(0.01)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		d.Add(float64((i%10000)+1) * 0.25)
	}
}
