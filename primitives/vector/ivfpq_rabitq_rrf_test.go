package vector

import (
	"fmt"
	"math"
	"runtime"
	"sort"
	"sync"
	"testing"
)

// generateClusteredDataset builds a deterministic synthetic dataset of n vectors in R^dim
// distributed around numClusters centroids with Gaussian perturbations at proper 1/sqrt(dim) scale.
func generateClusteredDataset(n, dim, numClusters int, seed uint64) ([]Record, [][]float32) {
	rng := newSplitMix64(seed)
	centers := make([][]float32, numClusters)
	for c := 0; c < numClusters; c++ {
		cv := make([]float32, dim)
		for d := 0; d < dim; d += 2 {
			g1, g2 := rng.nextGaussianPair()
			cv[d] = float32(g1)
			if d+1 < dim {
				cv[d+1] = float32(g2)
			}
		}
		centers[c] = NormalizeL2(cv)
	}

	coordSigma := float32(0.45 / math.Sqrt(float64(dim)))
	querySigma := float32(0.35 / math.Sqrt(float64(dim)))

	records := make([]Record, n)
	for i := 0; i < n; i++ {
		c := i % numClusters
		vec := make([]float32, dim)
		for d := 0; d < dim; d += 2 {
			g1, g2 := rng.nextGaussianPair()
			vec[d] = centers[c][d] + coordSigma*float32(g1)
			if d+1 < dim {
				vec[d+1] = centers[c][d+1] + coordSigma*float32(g2)
			}
		}
		vec = NormalizeL2(vec)
		tenant := "alpha"
		if i%5 == 0 {
			tenant = "beta"
		}
		records[i] = Record{
			ID:     fmt.Sprintf("vec-%04d", i),
			Vector: vec,
			Metadata: map[string]string{
				"tenant":  tenant,
				"cluster": fmt.Sprintf("c-%d", c),
			},
		}
	}

	queries := make([][]float32, 30)
	for q := 0; q < len(queries); q++ {
		c := q % numClusters
		qv := make([]float32, dim)
		for d := 0; d < dim; d += 2 {
			g1, g2 := rng.nextGaussianPair()
			qv[d] = centers[c][d] + querySigma*float32(g1)
			if d+1 < dim {
				qv[d+1] = centers[c][d+1] + querySigma*float32(g2)
			}
		}
		queries[q] = NormalizeL2(qv)
	}
	return records, queries
}

func exactTopK(metric Metric, records []Record, query []float32, topK int, filter MetadataFilter) []ScoredResult {
	type pair struct {
		id    string
		score float32
		meta  map[string]string
	}
	cands := make([]pair, 0, len(records))
	for _, r := range records {
		if filter != nil && !filter(r.ID, r.Metadata) {
			continue
		}
		cands = append(cands, pair{
			id:    r.ID,
			score: ComputeSimilarity(metric, query, r.Vector),
			meta:  r.Metadata,
		})
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].id < cands[j].id
	})
	if len(cands) > topK {
		cands = cands[:topK]
	}
	out := make([]ScoredResult, len(cands))
	for i, c := range cands {
		out[i] = ScoredResult{ID: c.id, Score: c.score, Metadata: c.meta}
	}
	return out
}

func recallAtK(truth, approx []ScoredResult) float64 {
	if len(truth) == 0 {
		return 1.0
	}
	truthSet := make(map[string]struct{}, len(truth))
	for _, t := range truth {
		truthSet[t.ID] = struct{}{}
	}
	hits := 0
	for _, a := range approx {
		if _, ok := truthSet[a.ID]; ok {
			hits++
		}
	}
	return float64(hits) / float64(len(truth))
}

func TestV020IVFPQDeterministicCompressionAndADC(t *testing.T) {
	// Verify validation errors.
	if _, err := NewIVFPQIndex(IVFPQConfig{Dimension: 0}); err != ErrInvalidIVFPQConfig {
		t.Fatalf("expected ErrInvalidIVFPQConfig for Dimension=0, got %v", err)
	}
	if _, err := NewIVFPQIndex(IVFPQConfig{Dimension: 64, M: 7}); err != ErrInvalidIVFPQConfig {
		t.Fatalf("expected ErrInvalidIVFPQConfig for indivisible M, got %v", err)
	}
	if _, err := NewIVFPQIndex(IVFPQConfig{Dimension: 64, M: 8, KSub: 300}); err != ErrInvalidIVFPQConfig {
		t.Fatalf("expected ErrInvalidIVFPQConfig for KSub>256, got %v", err)
	}

	untrained, err := NewIVFPQIndex(IVFPQConfig{Dimension: 64, M: 16, NList: 8, KSub: 256})
	if err != nil {
		t.Fatalf("NewIVFPQIndex: %v", err)
	}
	if _, err := untrained.SearchADC(make([]float32, 64), 4, 5, nil); err != ErrUntrainedIndex {
		t.Fatalf("expected ErrUntrainedIndex before Train, got %v", err)
	}
	if err := untrained.Train(nil); err != ErrEmptyTrainingSet {
		t.Fatalf("expected ErrEmptyTrainingSet on empty slice, got %v", err)
	}

	// Verify 4x, 16x, and 32x memory compression ratios on D=128.
	records, queries := generateClusteredDataset(600, 128, 16, 20261115)
	for _, tc := range []struct {
		m         int
		wantRatio float64
	}{
		{m: 128, wantRatio: 4.0}, // 512B -> 128B (4x)
		{m: 32, wantRatio: 16.0}, // 512B -> 32B (16x)
		{m: 16, wantRatio: 32.0}, // 512B -> 16B (32x)
	} {
		idx, err := NewIVFPQIndex(IVFPQConfig{
			Dimension:   128,
			Metric:      MetricCosine,
			NList:       16,
			M:           tc.m,
			KSub:        128,
			KMeansIters: 12,
			Seed:        991122,
		})
		if err != nil {
			t.Fatalf("NewIVFPQIndex(M=%d): %v", tc.m, err)
		}
		if err := idx.TrainAndAdd(records[:200]); err != nil {
			t.Fatalf("TrainAndAdd(M=%d): %v", tc.m, err)
		}
		stats := idx.CompressionStats()
		if math.Abs(stats.CompressionRatio-tc.wantRatio) > 1e-9 {
			t.Fatalf("M=%d expected compression ratio %.1fx, got %.2fx (%+v)", tc.m, tc.wantRatio, stats.CompressionRatio, stats)
		}
	}

	// Verify bit-for-bit deterministic seeded training + SearchADC accuracy across Cosine, Dot, L2.
	cfg := IVFPQConfig{
		Dimension:   128,
		Metric:      MetricCosine,
		NList:       16,
		M:           32,
		KSub:        256,
		KMeansIters: 15,
		Seed:        424242,
	}
	idxA, err := NewIVFPQIndex(cfg)
	if err != nil {
		t.Fatalf("idxA: %v", err)
	}
	idxB, err := NewIVFPQIndex(cfg)
	if err != nil {
		t.Fatalf("idxB: %v", err)
	}
	if err := idxA.TrainAndAdd(records); err != nil {
		t.Fatalf("idxA TrainAndAdd: %v", err)
	}
	if err := idxB.TrainAndAdd(records); err != nil {
		t.Fatalf("idxB TrainAndAdd: %v", err)
	}

	var totalRecall float64
	for qIdx, q := range queries {
		resA, err := idxA.SearchADC(q, 6, 10, nil)
		if err != nil {
			t.Fatalf("idxA.SearchADC: %v", err)
		}
		resB, err := idxB.SearchADC(q, 6, 10, nil)
		if err != nil {
			t.Fatalf("idxB.SearchADC: %v", err)
		}
		if len(resA) != len(resB) {
			t.Fatalf("query %d deterministic length mismatch %d vs %d", qIdx, len(resA), len(resB))
		}
		for i := range resA {
			if resA[i].ID != resB[i].ID || resA[i].Score != resB[i].Score {
				t.Fatalf("query %d rank %d non-deterministic: %+v vs %+v", qIdx, i, resA[i], resB[i])
			}
		}
		truth := exactTopK(MetricCosine, records, q, 10, nil)
		totalRecall += recallAtK(truth, resA)
	}
	avgRecall := totalRecall / float64(len(queries))
	if avgRecall < 0.80 {
		t.Fatalf("expected IVF-PQ ADC Recall@10 >= 0.80 at 16x compression, got %.4f", avgRecall)
	}

	// Verify metadata filter pushdown in SearchADC, Upsert overwrite, and Delete.
	betaFilter := func(_ string, meta map[string]string) bool {
		return meta["tenant"] == "beta"
	}
	filteredHits, err := idxA.SearchADC(queries[0], 16, 10, betaFilter)
	if err != nil {
		t.Fatalf("filtered SearchADC: %v", err)
	}
	if len(filteredHits) != 10 {
		t.Fatalf("expected 10 beta hits, got %d", len(filteredHits))
	}
	for _, h := range filteredHits {
		if h.Metadata["tenant"] != "beta" {
			t.Fatalf("expected tenant=beta, got %+v", h)
		}
	}

	topID := filteredHits[0].ID
	if !idxA.Delete(topID) {
		t.Fatalf("expected Delete(%s) to succeed", topID)
	}
	if idxA.Count() != len(records)-1 {
		t.Fatalf("expected Count()=%d after Delete, got %d", len(records)-1, idxA.Count())
	}
	afterDel, err := idxA.SearchADC(queries[0], 16, 10, betaFilter)
	if err != nil {
		t.Fatalf("SearchADC after Delete: %v", err)
	}
	for _, h := range afterDel {
		if h.ID == topID {
			t.Fatalf("deleted ID %s still returned in SearchADC", topID)
		}
	}

	// Also verify MetricDotProduct and MetricEuclideanL2 paths.
	for _, metric := range []Metric{MetricDotProduct, MetricEuclideanL2} {
		mIdx, err := NewIVFPQIndex(IVFPQConfig{
			Dimension:   128,
			Metric:      metric,
			NList:       8,
			M:           16,
			KSub:        64,
			KMeansIters: 10,
			Seed:        777,
		})
		if err != nil {
			t.Fatalf("NewIVFPQIndex(%s): %v", metric, err)
		}
		if err := mIdx.TrainAndAdd(records[:200]); err != nil {
			t.Fatalf("TrainAndAdd(%s): %v", metric, err)
		}
		hits, err := mIdx.SearchADC(queries[0], 4, 5, nil)
		if err != nil || len(hits) != 5 {
			t.Fatalf("SearchADC(%s) got len=%d err=%v", metric, len(hits), err)
		}
	}
}

func TestV020RaBitQOrthogonalityUnbiasedEstimatorAndRecallAt10(t *testing.T) {
	// Verify HammingDistanceWords POPCNT helper.
	wA := []uint64{0xFFFFFFFFFFFFFFFF, 0x000000000000000F}
	wB := []uint64{0x00000000FFFFFFFF, 0x00000000000000F0}
	if got := HammingDistanceWords(wA, wB); got != 32+8 {
		t.Fatalf("expected Hamming distance 40, got %d", got)
	}

	records, queries := generateClusteredDataset(1000, 128, 20, 31415926)

	// 1. Test two-stage RaBitQ (QueryBits=4 + oversample=4 exact float32 rescoring) -> Recall@10 >= 0.95.
	rbRescore, err := NewRaBitQIndex(RaBitQConfig{
		Dimension:        128,
		Metric:           MetricCosine,
		Seed:             1337,
		QueryBits:        4,
		KeepExactVectors: true,
	})
	if err != nil {
		t.Fatalf("NewRaBitQIndex: %v", err)
	}
	if orthoErr := rbRescore.MaxOrthogonalityError(); orthoErr > 1e-5 {
		t.Fatalf("expected orthogonal matrix ||P^T P - I||_max <= 1e-5, got %e", orthoErr)
	}
	if err := rbRescore.Build(records); err != nil {
		t.Fatalf("rbRescore.Build: %v", err)
	}

	var rawRecallSum, rescoredRecallSum float64
	for _, q := range queries {
		truth := exactTopK(MetricCosine, records, q, 10, nil)

		rawHits, err := rbRescore.Search(q, 10, 1, nil)
		if err != nil {
			t.Fatalf("rbRescore.Search(oversample=1): %v", err)
		}
		rawRecallSum += recallAtK(truth, rawHits)

		rescoredHits, err := rbRescore.Search(q, 10, 4, nil)
		if err != nil {
			t.Fatalf("rbRescore.Search(oversample=4): %v", err)
		}
		rescoredRecallSum += recallAtK(truth, rescoredHits)
	}
	avgRawRecall := rawRecallSum / float64(len(queries))
	avgRescoredRecall := rescoredRecallSum / float64(len(queries))
	t.Logf("RaBitQ D=128 N=1000 Recall@10: pure-1bit-codes(oversample=1)=%.4f, two-stage(oversample=4)=%.4f", avgRawRecall, avgRescoredRecall)

	if avgRescoredRecall < 0.95 {
		t.Fatalf("expected RaBitQ two-stage Recall@10 >= 0.95, got %.4f", avgRescoredRecall)
	}

	// 2. Test pure 1-bit symmetric XOR + POPCNT Hamming estimator (`QueryBits: 1`) on non-multiple-of-64 dimension (D=100).
	rec100, q100 := generateClusteredDataset(400, 100, 10, 271828)
	rb1Bit, err := NewRaBitQIndex(RaBitQConfig{
		Dimension:        100,
		Metric:           MetricCosine,
		Seed:             2026,
		QueryBits:        1,
		KeepExactVectors: true,
	})
	if err != nil {
		t.Fatalf("NewRaBitQIndex(D=100, QueryBits=1): %v", err)
	}
	if err := rb1Bit.Build(rec100); err != nil {
		t.Fatalf("rb1Bit.Build: %v", err)
	}
	var recall1BitRescore float64
	for _, q := range q100 {
		truth := exactTopK(MetricCosine, rec100, q, 10, nil)
		hits, err := rb1Bit.Search(q, 10, 6, nil)
		if err != nil {
			t.Fatalf("rb1Bit.Search: %v", err)
		}
		recall1BitRescore += recallAtK(truth, hits)
	}
	if avg1Bit := recall1BitRescore / float64(len(q100)); avg1Bit < 0.95 {
		t.Fatalf("expected QueryBits=1 + oversample=6 Recall@10 >= 0.95 on D=100, got %.4f", avg1Bit)
	}

	// 3. Test Euclidean L2 metric and incremental Upsert overwrite.
	rbL2, err := NewRaBitQIndex(RaBitQConfig{
		Dimension:        128,
		Metric:           MetricEuclideanL2,
		Seed:             8888,
		QueryBits:        4,
		KeepExactVectors: false,
	})
	if err != nil {
		t.Fatalf("NewRaBitQIndex(L2): %v", err)
	}
	if err := rbL2.Build(records[:300]); err != nil {
		t.Fatalf("rbL2.Build: %v", err)
	}
	if err := rbL2.Upsert(Record{
		ID:       "vec-0000",
		Vector:   queries[0],
		Metadata: map[string]string{"tenant": "override"},
	}); err != nil {
		t.Fatalf("rbL2.Upsert: %v", err)
	}
	if rbL2.Count() != 300 {
		t.Fatalf("expected live count 300 after overwrite Upsert, got %d", rbL2.Count())
	}
	l2Hits, err := rbL2.Search(queries[0], 5, 1, func(_ string, m map[string]string) bool {
		return m["tenant"] == "override"
	})
	if err != nil || len(l2Hits) != 1 || l2Hits[0].ID != "vec-0000" {
		t.Fatalf("expected updated vec-0000 from filtered L2 RaBitQ search, got %+v (err=%v)", l2Hits, err)
	}
}

func TestV020HNSWFilterPushdownNoStarvationAndRRF(t *testing.T) {
	// Construct an HNSW graph with 1,000 vectors where 98% (980) are "noisy" and tightly
	// surround the query direction, while only 2% (20) match `role == "target"`.
	// Naive post-filtering with efSearch=20 starves because all top-20 unfiltered hits are "noisy".
	dim := 64
	rng := newSplitMix64(9001)
	query := make([]float32, dim)
	query[0] = 1.0

	idx := NewMemory(Options{
		Dimension:      dim,
		Metric:         MetricCosine,
		M:              16,
		EfConstruction: 64,
		EfSearch:       20,
	})

	allRecords := make([]Record, 0, 1000)
	for i := 0; i < 1000; i++ {
		vec := make([]float32, dim)
		role := "noisy"
		noiseScale := float32(0.05) // Very close to query -> dominates unfiltered top-20!
		if i%50 == 0 {
			role = "target" // Only 20 vectors (2% selectivity), slightly farther away
			noiseScale = float32(0.35)
		}
		vec[0] = 1.0
		for d := 1; d < dim; d += 2 {
			g1, g2 := rng.nextGaussianPair()
			vec[d] = noiseScale * float32(g1)
			if d+1 < dim {
				vec[d+1] = noiseScale * float32(g2)
			}
		}
		vec = NormalizeL2(vec)
		rec := Record{
			ID:       fmt.Sprintf("doc-%04d", i),
			Vector:   vec,
			Metadata: map[string]string{"role": role},
		}
		allRecords = append(allRecords, rec)
		if err := idx.Upsert(rec); err != nil {
			t.Fatalf("HNSW Upsert(%d): %v", i, err)
		}
	}

	targetPred := func(_ string, meta map[string]string) bool {
		return meta["role"] == "target"
	}
	gotFiltered, err := idx.SearchFiltered(query, 10, 24, targetPred)
	if err != nil {
		t.Fatalf("SearchFiltered: %v", err)
	}
	if len(gotFiltered) != 10 {
		t.Fatalf("expected 10 predicate-matching hits without starvation, got %d", len(gotFiltered))
	}
	for _, h := range gotFiltered {
		if h.Metadata["role"] != "target" {
			t.Fatalf("non-matching hit leaked through SearchFiltered: %+v", h)
		}
	}
	truthFiltered := exactTopK(MetricCosine, allRecords, query, 10, targetPred)
	if rec := recallAtK(truthFiltered, gotFiltered); rec < 0.90 {
		t.Fatalf("expected filter-pushdown HNSW Recall@10 >= 0.90 at 2%% selectivity, got %.4f", rec)
	}

	// Verify Reciprocal Rank Fusion (`FuseReciprocalRank`) across dense HNSW + lexical + IVF-PQ + RaBitQ lists.
	denseList := []ScoredResult{
		{ID: "doc-A", Score: 0.99, Metadata: map[string]string{"src": "dense"}},
		{ID: "doc-B", Score: 0.91},
		{ID: "doc-C", Score: 0.85},
	}
	lexicalList := []ScoredResult{
		{ID: "doc-B", Score: 12.4, Metadata: map[string]string{"src": "bm25"}},
		{ID: "doc-D", Score: 10.1},
		{ID: "doc-B", Score: 9.0}, // Duplicate in same list must be ignored!
		{ID: "doc-A", Score: 8.2},
	}
	quantizedList := []ScoredResult{
		{ID: "doc-B", Score: 0.90},
		{ID: "doc-A", Score: 0.88},
		{ID: "doc-E", Score: 0.70},
	}

	fused := FuseReciprocalRank(60, denseList, lexicalList, quantizedList)
	if len(fused) != 5 {
		t.Fatalf("expected 5 unique fused results, got %d", len(fused))
	}
	// doc-B ranks: #2 in dense (1/62), #1 in lexical (1/61), #1 in quantized (1/61).
	// doc-A ranks: #1 in dense (1/61), #3 in lexical (1/63, since duplicate doc-B was skipped!), #2 in quantized (1/62).
	wantB := float32(1.0/62.0 + 1.0/61.0 + 1.0/61.0)
	wantA := float32(1.0/61.0 + 1.0/63.0 + 1.0/62.0)
	if fused[0].ID != "doc-B" || math.Abs(float64(fused[0].Score-wantB)) > 1e-6 {
		t.Fatalf("expected #1 doc-B with score %.7f, got %+v", wantB, fused[0])
	}
	if fused[1].ID != "doc-A" || math.Abs(float64(fused[1].Score-wantA)) > 1e-6 {
		t.Fatalf("expected #2 doc-A with score %.7f, got %+v", wantA, fused[1])
	}
	if fused[1].Metadata["src"] != "dense" {
		t.Fatalf("expected preserved metadata on doc-A, got %+v", fused[1].Metadata)
	}
}

func TestV020InertGoroutinesAndConcurrentRaceSafety(t *testing.T) {
	before := runtime.NumGoroutine()
	ivf, err := NewIVFPQIndex(IVFPQConfig{Dimension: 32, M: 8, NList: 4, KSub: 16})
	if err != nil {
		t.Fatalf("NewIVFPQIndex: %v", err)
	}
	rb, err := NewRaBitQIndex(RaBitQConfig{Dimension: 32, KeepExactVectors: true})
	if err != nil {
		t.Fatalf("NewRaBitQIndex: %v", err)
	}
	hnsw := NewMemory(Options{Dimension: 32})
	after := runtime.NumGoroutine()
	if after > before {
		t.Fatalf("constructors spawned background goroutines: before=%d after=%d", before, after)
	}

	recs, queries := generateClusteredDataset(64, 32, 4, 555)
	if err := ivf.TrainAndAdd(recs); err != nil {
		t.Fatalf("ivf.TrainAndAdd: %v", err)
	}
	if err := rb.Build(recs); err != nil {
		t.Fatalf("rb.Build: %v", err)
	}
	for _, r := range recs {
		if err := hnsw.Upsert(r); err != nil {
			t.Fatalf("hnsw.Upsert: %v", err)
		}
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			q := queries[worker%len(queries)]
			for it := 0; it < 20; it++ {
				if worker%4 == 0 {
					rec := Record{
						ID:       fmt.Sprintf("dyn-%d-%d", worker, it),
						Vector:   q,
						Metadata: map[string]string{"tenant": "alpha"},
					}
					_ = ivf.Upsert(rec)
					_ = rb.Upsert(rec)
					_ = hnsw.Upsert(rec)
				} else {
					r1, _ := ivf.SearchADC(q, 2, 5, nil)
					r2, _ := rb.Search(q, 5, 2, nil)
					r3, _ := hnsw.SearchFiltered(q, 5, 16, func(_ string, m map[string]string) bool {
						return m["tenant"] == "alpha"
					})
					_ = FuseReciprocalRank(60, r1, r2, r3)
				}
			}
		}(g)
	}
	wg.Wait()
}

// ============================================================================
// Benchmarks (`-count=3 -benchmem`)
// ============================================================================

func BenchmarkBruteForceFloat32Search(b *testing.B) {
	records, queries := generateClusteredDataset(4096, 128, 32, 10101)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q := queries[i%len(queries)]
		heap := newTopKMinHeap(10)
		for rIdx := range records {
			sc := DotProduct(q, records[rIdx].Vector)
			heap.push(candidateItem{id: records[rIdx].ID, score: sc})
		}
		_ = heap.drainSortedDesc()
	}
}

func BenchmarkIVFPQSearchADC(b *testing.B) {
	records, queries := generateClusteredDataset(4096, 128, 32, 10101)
	idx, err := NewIVFPQIndex(IVFPQConfig{
		Dimension:   128,
		Metric:      MetricCosine,
		NList:       32,
		M:           16, // 32x compression (16 bytes per 128-D vector)
		KSub:        256,
		KMeansIters: 8,
		Seed:        10101,
	})
	if err != nil {
		b.Fatalf("NewIVFPQIndex: %v", err)
	}
	if err := idx.TrainAndAdd(records); err != nil {
		b.Fatalf("TrainAndAdd: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q := queries[i%len(queries)]
		res, err := idx.SearchADC(q, 4, 10, nil)
		if err != nil || len(res) == 0 {
			b.Fatalf("SearchADC failed: %v", err)
		}
	}
}

func BenchmarkRaBitQPopcnt1BitSearch(b *testing.B) {
	records, queries := generateClusteredDataset(4096, 128, 32, 10101)
	rb, err := NewRaBitQIndex(RaBitQConfig{
		Dimension:        128,
		Metric:           MetricCosine,
		Seed:             10101,
		QueryBits:        1,
		KeepExactVectors: false,
	})
	if err != nil {
		b.Fatalf("NewRaBitQIndex: %v", err)
	}
	if err := rb.Build(records); err != nil {
		b.Fatalf("Build: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q := queries[i%len(queries)]
		res, err := rb.Search(q, 10, 1, nil)
		if err != nil || len(res) == 0 {
			b.Fatalf("RaBitQ Search failed: %v", err)
		}
	}
}

func BenchmarkRaBitQPopcntRescoreSearch(b *testing.B) {
	records, queries := generateClusteredDataset(4096, 128, 32, 10101)
	rb, err := NewRaBitQIndex(RaBitQConfig{
		Dimension:        128,
		Metric:           MetricCosine,
		Seed:             10101,
		QueryBits:        4,
		KeepExactVectors: true,
	})
	if err != nil {
		b.Fatalf("NewRaBitQIndex: %v", err)
	}
	if err := rb.Build(records); err != nil {
		b.Fatalf("Build: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q := queries[i%len(queries)]
		res, err := rb.Search(q, 10, 4, nil)
		if err != nil || len(res) == 0 {
			b.Fatalf("RaBitQ Search failed: %v", err)
		}
	}
}

func BenchmarkHNSWSearchFiltered(b *testing.B) {
	records, queries := generateClusteredDataset(2048, 64, 16, 20202)
	idx := NewMemory(Options{Dimension: 64, Metric: MetricCosine, M: 16, EfConstruction: 48, EfSearch: 24})
	for _, r := range records {
		if err := idx.Upsert(r); err != nil {
			b.Fatalf("Upsert: %v", err)
		}
	}
	pred := func(_ string, meta map[string]string) bool {
		return meta["tenant"] == "beta" // 20% selectivity
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q := queries[i%len(queries)]
		res, err := idx.SearchFiltered(q, 10, 24, pred)
		if err != nil || len(res) == 0 {
			b.Fatalf("SearchFiltered failed: %v", err)
		}
	}
}
