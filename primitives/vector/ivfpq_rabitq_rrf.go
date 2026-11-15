package vector

import (
	"errors"
	"math"
	"math/bits"
	"sort"
	"strings"
	"sync"
)

// Version is the semantic version of the RawGo primitives/vector module.
const Version = "0.2.0"

const defaultDeterministicSeed uint64 = 0x524157474f564543 // "RAWGOVEC"

var (
	// ErrInvalidIVFPQConfig indicates invalid Dimension, M, NList, or KSub parameters.
	ErrInvalidIVFPQConfig = errors.New("vector: invalid IVF-PQ configuration")
	// ErrUntrainedIndex indicates search or encoding was attempted before codebook training.
	ErrUntrainedIndex = errors.New("vector: quantized index must be trained before use")
	// ErrEmptyTrainingSet indicates zero training records were supplied.
	ErrEmptyTrainingSet = errors.New("vector: training records must not be empty")
)

// MetadataFilter is a pushdown predicate evaluated during candidate traversal.
type MetadataFilter func(id string, meta map[string]string) bool

// ScoredResult represents a ranked retrieval result shared across HNSW, IVF-PQ, RaBitQ, and RRF fusion.
type ScoredResult struct {
	ID       string            `json:"id"`
	Score    float32           `json:"score"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

// HitsToScoredResults converts a slice of HNSW Hit structs into ScoredResult values.
func HitsToScoredResults(hits []Hit) []ScoredResult {
	out := make([]ScoredResult, len(hits))
	for i, h := range hits {
		out[i] = ScoredResult{
			ID:       h.ID,
			Score:    h.Score,
			Metadata: h.Metadata,
		}
	}
	return out
}

// ============================================================================
// Deterministic SplitMix64 PRNG (zero global state, 100% reproducible)
// ============================================================================

type splitMix64 struct {
	state uint64
}

func newSplitMix64(seed uint64) splitMix64 {
	if seed == 0 {
		seed = defaultDeterministicSeed
	}
	return splitMix64{state: seed}
}

func (r *splitMix64) nextUint64() uint64 {
	r.state += 0x9e3779b97f4a7c15
	z := r.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (r *splitMix64) nextFloat64() float64 {
	return float64(r.nextUint64()>>11) * (1.0 / (1 << 53))
}

func (r *splitMix64) nextIntn(n int) int {
	if n <= 1 {
		return 0
	}
	return int(r.nextUint64() % uint64(n))
}

func (r *splitMix64) nextGaussianPair() (float64, float64) {
	u1 := r.nextFloat64()
	if u1 < 1e-15 {
		u1 = 1e-15
	}
	u2 := r.nextFloat64()
	mag := math.Sqrt(-2.0 * math.Log(u1))
	theta := 2.0 * math.Pi * u2
	return mag * math.Cos(theta), mag * math.Sin(theta)
}

func cloneMetadata(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	cp := make(map[string]string, len(m))
	for k, v := range m {
		cp[k] = v
	}
	return cp
}

// ============================================================================
// Bounded Top-K Min-Heap (0 per-candidate heap allocations)
// ============================================================================

type candidateItem struct {
	idx   int
	id    string
	score float32 // higher is better
	meta  map[string]string
}

type topKMinHeap struct {
	items []candidateItem
	capK  int
}

func newTopKMinHeap(k int) topKMinHeap {
	if k < 1 {
		k = 1
	}
	return topKMinHeap{
		items: make([]candidateItem, 0, k),
		capK:  k,
	}
}

func candidateBetter(a, b candidateItem) bool {
	if a.score != b.score {
		return a.score > b.score
	}
	return a.id < b.id
}

func (h *topKMinHeap) push(c candidateItem) {
	if len(h.items) < h.capK {
		h.items = append(h.items, c)
		h.siftUp(len(h.items) - 1)
		return
	}
	// Root items[0] is the worst (lowest score) among current top-K.
	if candidateBetter(c, h.items[0]) {
		h.items[0] = c
		h.siftDown(0)
	}
}

func (h *topKMinHeap) siftUp(i int) {
	for i > 0 {
		p := (i - 1) >> 1
		if !candidateBetter(h.items[p], h.items[i]) {
			break
		}
		h.items[p], h.items[i] = h.items[i], h.items[p]
		i = p
	}
}

func (h *topKMinHeap) siftDown(i int) {
	n := len(h.items)
	for {
		l := (i << 1) + 1
		if l >= n {
			break
		}
		worst := l
		r := l + 1
		if r < n && candidateBetter(h.items[worst], h.items[r]) {
			worst = r
		}
		if !candidateBetter(h.items[i], h.items[worst]) {
			break
		}
		h.items[i], h.items[worst] = h.items[worst], h.items[i]
		i = worst
	}
}

func (h *topKMinHeap) drainSortedDesc() []candidateItem {
	sort.Slice(h.items, func(i, j int) bool {
		return candidateBetter(h.items[i], h.items[j])
	})
	return h.items
}

// ============================================================================
// 1. Inverted File with Product Quantization (IVFPQIndex)
// ============================================================================

// IVFPQConfig configures an Inverted File with Product Quantization index.
type IVFPQConfig struct {
	Dimension   int
	Metric      Metric
	NList       int    // Coarse Voronoi cells (default 16)
	M           int    // Product Quantizer subspaces; Dimension must be divisible by M
	KSub        int    // Centroids per subspace in [2, 256] (default 256 -> 1 byte per subspace)
	KMeansIters int    // Lloyd refinement iterations (default 20)
	Seed        uint64 // Deterministic PRNG seed
}

// IVFPQCompressionStats summarizes memory footprint and compression ratio of an IVFPQIndex.
type IVFPQCompressionStats struct {
	Count               int     `json:"count"`
	Dimension           int     `json:"dimension"`
	M                   int     `json:"m"`
	NList               int     `json:"n_list"`
	KSub                int     `json:"k_sub"`
	RawFloat32Bytes     int64   `json:"raw_float32_bytes"`
	QuantizedCodeBytes  int64   `json:"quantized_code_bytes"`
	CompressionRatio    float64 `json:"compression_ratio"`
}

type ivfEntryMeta struct {
	id      string
	meta    map[string]string
	deleted bool
}

type ivfInvertedList struct {
	entries []ivfEntryMeta
	codes   []uint8 // Flat contiguous [len(entries) * M] uint8 PQ codes
}

type ivfIDLoc struct {
	cell int
	slot int
}

// IVFPQIndex implements a two-level Inverted File + Residual Product Quantizer with
// zero-multiplication Asymmetric Distance Computation (ADC) lookup tables.
type IVFPQIndex struct {
	mu          sync.RWMutex
	cfg         IVFPQConfig
	dSub        int
	trained     bool
	actualNList int
	actualKSub  int

	// Flat [actualNList * Dimension] coarse Voronoi centroids.
	coarseCentroids []float32
	// Flat [M * 256 * dSub] residual subspace PQ codebooks.
	pqCodebooks []float32

	lists  []ivfInvertedList
	idMap  map[string]ivfIDLoc
	liveCt int
}

// NewIVFPQIndex constructs an untrained IVFPQIndex and validates subspace geometry.
func NewIVFPQIndex(cfg IVFPQConfig) (*IVFPQIndex, error) {
	if cfg.Dimension <= 0 {
		return nil, ErrInvalidIVFPQConfig
	}
	if cfg.Metric == "" {
		cfg.Metric = MetricCosine
	}
	if cfg.NList <= 0 {
		cfg.NList = 16
	}
	if cfg.M <= 0 {
		switch {
		case cfg.Dimension%8 == 0:
			cfg.M = cfg.Dimension / 4
			if cfg.M == 0 {
				cfg.M = 1
			}
		case cfg.Dimension%4 == 0:
			cfg.M = cfg.Dimension / 4
		default:
			cfg.M = 1
		}
	}
	if cfg.Dimension%cfg.M != 0 {
		return nil, ErrInvalidIVFPQConfig
	}
	if cfg.KSub <= 0 {
		cfg.KSub = 256
	}
	if cfg.KSub < 2 || cfg.KSub > 256 {
		return nil, ErrInvalidIVFPQConfig
	}
	if cfg.KMeansIters <= 0 {
		cfg.KMeansIters = 20
	}
	if cfg.Seed == 0 {
		cfg.Seed = defaultDeterministicSeed
	}
	return &IVFPQIndex{
		cfg:   cfg,
		dSub:  cfg.Dimension / cfg.M,
		idMap: make(map[string]ivfIDLoc),
	}, nil
}

func (ix *IVFPQIndex) prepareVector(vec []float32) []float32 {
	if ix.cfg.Metric == MetricCosine {
		return NormalizeL2(vec)
	}
	cp := make([]float32, len(vec))
	copy(cp, vec)
	return cp
}

// Train fits the deterministic k-means++ coarse Voronoi quantizer and M residual PQ codebooks.
func (ix *IVFPQIndex) Train(records []Record) error {
	if len(records) == 0 {
		return ErrEmptyTrainingSet
	}
	dim := ix.cfg.Dimension
	vectors := make([][]float32, 0, len(records))
	for _, r := range records {
		if len(r.Vector) != dim {
			return ErrInvalidDimension
		}
		vectors = append(vectors, ix.prepareVector(r.Vector))
	}

	rng := newSplitMix64(ix.cfg.Seed)

	nList := ix.cfg.NList
	if nList > len(vectors) {
		nList = len(vectors)
	}
	coarse := runKMeansPlusPlus(vectors, dim, nList, ix.cfg.KMeansIters, &rng)

	// Compute residuals r_i = x_i - coarse[nearest(x_i)].
	residuals := make([][]float32, len(vectors))
	for i, v := range vectors {
		cIdx := nearestCentroidFlat(v, coarse, dim, nList)
		res := make([]float32, dim)
		cOff := cIdx * dim
		for d := 0; d < dim; d++ {
			res[d] = v[d] - coarse[cOff+d]
		}
		residuals[i] = res
	}

	kSub := ix.cfg.KSub
	if kSub > len(vectors) {
		kSub = len(vectors)
	}
	mSub := ix.cfg.M
	dSub := ix.dSub
	pqFlat := make([]float32, mSub*256*dSub)
	subVecs := make([][]float32, len(residuals))

	for m := 0; m < mSub; m++ {
		startD := m * dSub
		endD := startD + dSub
		for i, r := range residuals {
			subVecs[i] = r[startD:endD]
		}
		subCentroids := runKMeansPlusPlus(subVecs, dSub, kSub, ix.cfg.KMeansIters, &rng)
		copy(pqFlat[m*256*dSub:m*256*dSub+kSub*dSub], subCentroids)
	}

	ix.mu.Lock()
	ix.trained = true
	ix.actualNList = nList
	ix.actualKSub = kSub
	ix.coarseCentroids = coarse
	ix.pqCodebooks = pqFlat
	ix.lists = make([]ivfInvertedList, nList)
	ix.idMap = make(map[string]ivfIDLoc, len(records))
	ix.liveCt = 0
	ix.mu.Unlock()
	return nil
}

// TrainAndAdd trains the IVF-PQ codebooks on records and indexes every record into its inverted list.
func (ix *IVFPQIndex) TrainAndAdd(records []Record) error {
	if err := ix.Train(records); err != nil {
		return err
	}
	for _, r := range records {
		if err := ix.Upsert(r); err != nil {
			return err
		}
	}
	return nil
}

// Upsert quantizes rec into M 1-byte subspace codes and stores it in its nearest Voronoi cell.
func (ix *IVFPQIndex) Upsert(rec Record) error {
	id := strings.TrimSpace(rec.ID)
	if id == "" {
		return ErrEmptyRecordID
	}
	if len(rec.Vector) != ix.cfg.Dimension {
		return ErrInvalidDimension
	}
	vec := ix.prepareVector(rec.Vector)

	ix.mu.Lock()
	defer ix.mu.Unlock()
	if !ix.trained {
		return ErrUntrainedIndex
	}

	if prev, exists := ix.idMap[id]; exists {
		ix.lists[prev.cell].entries[prev.slot].deleted = true
		ix.liveCt--
	}

	dim := ix.cfg.Dimension
	cell := nearestCentroidFlat(vec, ix.coarseCentroids, dim, ix.actualNList)
	cOff := cell * dim

	mSub := ix.cfg.M
	dSub := ix.dSub
	kSub := ix.actualKSub

	list := &ix.lists[cell]
	slot := len(list.entries)
	list.entries = append(list.entries, ivfEntryMeta{
		id:   id,
		meta: cloneMetadata(rec.Metadata),
	})

	// Encode M subspace residual codes (1 uint8 byte per subspace).
	codeStart := len(list.codes)
	list.codes = append(list.codes, make([]uint8, mSub)...)
	for m := 0; m < mSub; m++ {
		subOff := m * dSub
		cbBase := m * 256 * dSub
		bestK := 0
		bestDist := float32(math.MaxFloat32)
		for k := 0; k < kSub; k++ {
			kOff := cbBase + k*dSub
			var sq float32
			for d := 0; d < dSub; d++ {
				resD := (vec[subOff+d] - ix.coarseCentroids[cOff+subOff+d]) - ix.pqCodebooks[kOff+d]
				sq += resD * resD
			}
			if sq < bestDist {
				bestDist = sq
				bestK = k
			}
		}
		list.codes[codeStart+m] = uint8(bestK)
	}

	ix.idMap[id] = ivfIDLoc{cell: cell, slot: slot}
	ix.liveCt++
	return nil
}

// Delete removes a vector from the IVFPQIndex by ID.
func (ix *IVFPQIndex) Delete(id string) bool {
	clean := strings.TrimSpace(id)
	ix.mu.Lock()
	defer ix.mu.Unlock()
	loc, exists := ix.idMap[clean]
	if !exists {
		return false
	}
	delete(ix.idMap, clean)
	ix.lists[loc.cell].entries[loc.slot].deleted = true
	ix.liveCt--
	return true
}

// Count returns the number of live indexed vectors.
func (ix *IVFPQIndex) Count() int {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.liveCt
}

// CompressionStats reports exact raw float32 vs PQ-compressed byte sizes and compression ratio.
func (ix *IVFPQIndex) CompressionStats() IVFPQCompressionStats {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	rawBytes := int64(ix.liveCt) * int64(ix.cfg.Dimension) * 4
	codeBytes := int64(ix.liveCt) * int64(ix.cfg.M)
	ratio := 0.0
	if codeBytes > 0 {
		ratio = float64(rawBytes) / float64(codeBytes)
	}
	return IVFPQCompressionStats{
		Count:              ix.liveCt,
		Dimension:          ix.cfg.Dimension,
		M:                  ix.cfg.M,
		NList:              ix.actualNList,
		KSub:               ix.actualKSub,
		RawFloat32Bytes:    rawBytes,
		QuantizedCodeBytes: codeBytes,
		CompressionRatio:   ratio,
	}
}

// SearchADC executes an Asymmetric Distance Computation search across the nProbe closest
// coarse Voronoi cells. Each candidate is scored in M table lookups with ZERO floating-point
// multiplications per candidate.
func (ix *IVFPQIndex) SearchADC(query []float32, nProbe int, topK int, filterFn MetadataFilter) ([]ScoredResult, error) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()

	if !ix.trained {
		return nil, ErrUntrainedIndex
	}
	dim := ix.cfg.Dimension
	if len(query) != dim {
		return nil, ErrInvalidDimension
	}
	if ix.liveCt == 0 {
		return nil, nil
	}
	if topK <= 0 {
		topK = 10
	}
	if nProbe <= 0 {
		nProbe = 1
	}
	if nProbe > ix.actualNList {
		nProbe = ix.actualNList
	}

	q := ix.prepareVector(query)

	// Rank coarse Voronoi cells by proximity to q.
	type cellScore struct {
		cell int
		dist float32
	}
	cells := make([]cellScore, ix.actualNList)
	for c := 0; c < ix.actualNList; c++ {
		cOff := c * dim
		if ix.cfg.Metric == MetricDotProduct {
			cells[c] = cellScore{cell: c, dist: -DotProduct(q, ix.coarseCentroids[cOff:cOff+dim])}
		} else {
			cells[c] = cellScore{cell: c, dist: SquaredL2(q, ix.coarseCentroids[cOff:cOff+dim])}
		}
	}
	sort.Slice(cells, func(i, j int) bool {
		if cells[i].dist != cells[j].dist {
			return cells[i].dist < cells[j].dist
		}
		return cells[i].cell < cells[j].cell
	})

	mSub := ix.cfg.M
	dSub := ix.dSub
	kSub := ix.actualKSub
	lut := make([]float32, mSub*256)

	var baseDotLUT []float32
	if ix.cfg.Metric == MetricDotProduct {
		baseDotLUT = make([]float32, mSub*256)
		for m := 0; m < mSub; m++ {
			qSub := q[m*dSub : (m+1)*dSub]
			cbBase := m * 256 * dSub
			lutBase := m * 256
			for k := 0; k < kSub; k++ {
				var dot float32
				kOff := cbBase + k*dSub
				for d := 0; d < dSub; d++ {
					dot += qSub[d] * ix.pqCodebooks[kOff+d]
				}
				baseDotLUT[lutBase+k] = dot
			}
		}
	}

	heap := newTopKMinHeap(topK)
	isDot := ix.cfg.Metric == MetricDotProduct

	for p := 0; p < nProbe; p++ {
		cellIdx := cells[p].cell
		list := &ix.lists[cellIdx]
		if len(list.entries) == 0 {
			continue
		}
		cOff := cellIdx * dim

		// Precompute M x 256 ADC lookup table for this coarse Voronoi cell.
		if isDot {
			copy(lut, baseDotLUT)
			coarseDot := DotProduct(q, ix.coarseCentroids[cOff:cOff+dim])
			for k := 0; k < kSub; k++ {
				lut[k] += coarseDot
			}
		} else {
			for m := 0; m < mSub; m++ {
				subOff := m * dSub
				cbBase := m * 256 * dSub
				lutBase := m * 256
				for k := 0; k < kSub; k++ {
					kOff := cbBase + k*dSub
					var sq float32
					for d := 0; d < dSub; d++ {
						diff := (q[subOff+d] - ix.coarseCentroids[cOff+subOff+d]) - ix.pqCodebooks[kOff+d]
						sq += diff * diff
					}
					lut[lutBase+k] = sq
				}
			}
		}

		// Score every candidate in inverted list using ONLY M table lookups + additions
		// (0 floating-point multiplications per candidate!).
		entries := list.entries
		codes := list.codes
		for i := range entries {
			if entries[i].deleted {
				continue
			}
			if filterFn != nil && !filterFn(entries[i].id, entries[i].meta) {
				continue
			}
			codeOff := i * mSub
			var acc float32
			for m := 0; m < mSub; m++ {
				acc += lut[m*256+int(codes[codeOff+m])]
			}
			// Convert accumulator to higher-is-better monotonic proxy for heap comparison.
			scoreProxy := acc
			if !isDot {
				scoreProxy = -acc
			}
			heap.push(candidateItem{
				id:    entries[i].id,
				score: scoreProxy,
				meta:  entries[i].meta,
			})
		}
	}

	winners := heap.drainSortedDesc()
	out := make([]ScoredResult, len(winners))
	for i, w := range winners {
		var finalScore float32
		switch ix.cfg.Metric {
		case MetricDotProduct:
			finalScore = w.score
		case MetricEuclideanL2:
			sqDist := -w.score
			if sqDist < 0 {
				sqDist = 0
			}
			finalScore = 1.0 / (1.0 + float32(math.Sqrt(float64(sqDist))))
		default: // MetricCosine on unit-normalized vectors: ||q - x||^2 = 2 - 2*cos(q, x)
			sqDist := -w.score
			if sqDist < 0 {
				sqDist = 0
			}
			cosEst := 1.0 - 0.5*sqDist
			if cosEst > 1.0 {
				cosEst = 1.0
			} else if cosEst < -1.0 {
				cosEst = -1.0
			}
			finalScore = cosEst
		}
		out[i] = ScoredResult{
			ID:       w.id,
			Score:    finalScore,
			Metadata: w.meta,
		}
	}
	return out, nil
}

func nearestCentroidFlat(vec []float32, centroids []float32, dim int, kCount int) int {
	bestIdx := 0
	bestDist := float32(math.MaxFloat32)
	for k := 0; k < kCount; k++ {
		off := k * dim
		var sq float32
		for d := 0; d < dim; d++ {
			diff := vec[d] - centroids[off+d]
			sq += diff * diff
		}
		if sq < bestDist {
			bestDist = sq
			bestIdx = k
		}
	}
	return bestIdx
}

// runKMeansPlusPlus runs deterministic seeded k-means++ initialization followed by Lloyd refinement.
func runKMeansPlusPlus(vecs [][]float32, dim int, k int, maxIters int, rng *splitMix64) []float32 {
	n := len(vecs)
	centroids := make([]float32, k*dim)
	if n == 0 || k == 0 {
		return centroids
	}

	// 1. Seeded k-means++ initialization.
	first := rng.nextIntn(n)
	copy(centroids[0:dim], vecs[first])

	minSqDist := make([]float64, n)
	for i := 0; i < n; i++ {
		minSqDist[i] = float64(SquaredL2(vecs[i], centroids[0:dim]))
	}

	for c := 1; c < k; c++ {
		var totalWeight float64
		for _, w := range minSqDist {
			totalWeight += w
		}
		chosen := 0
		if totalWeight <= 1e-18 {
			chosen = c % n
		} else {
			target := rng.nextFloat64() * totalWeight
			var cum float64
			chosen = n - 1
			for i, w := range minSqDist {
				cum += w
				if cum >= target {
					chosen = i
					break
				}
			}
		}
		cOff := c * dim
		copy(centroids[cOff:cOff+dim], vecs[chosen])

		for i := 0; i < n; i++ {
			d := float64(SquaredL2(vecs[i], centroids[cOff:cOff+dim]))
			if d < minSqDist[i] {
				minSqDist[i] = d
			}
		}
	}

	// 2. Lloyd k-means refinement iterations.
	assign := make([]int, n)
	sums := make([]float64, k*dim)
	counts := make([]int, k)

	for it := 0; it < maxIters; it++ {
		changed := false
		for i := range sums {
			sums[i] = 0
		}
		for c := range counts {
			counts[c] = 0
		}

		farthestIdx := 0
		farthestDist := float32(-1)

		for i, v := range vecs {
			bestC := 0
			bestDist := float32(math.MaxFloat32)
			for c := 0; c < k; c++ {
				off := c * dim
				var sq float32
				for d := 0; d < dim; d++ {
					diff := v[d] - centroids[off+d]
					sq += diff * diff
				}
				if sq < bestDist {
					bestDist = sq
					bestC = c
				}
			}
			if it == 0 || assign[i] != bestC {
				assign[i] = bestC
				changed = true
			}
			if bestDist > farthestDist {
				farthestDist = bestDist
				farthestIdx = i
			}
			counts[bestC]++
			sOff := bestC * dim
			for d := 0; d < dim; d++ {
				sums[sOff+d] += float64(v[d])
			}
		}

		for c := 0; c < k; c++ {
			off := c * dim
			if counts[c] == 0 {
				// Deterministically re-seed empty cluster from high-residual vector.
				pick := (farthestIdx + c) % n
				copy(centroids[off:off+dim], vecs[pick])
				continue
			}
			inv := 1.0 / float64(counts[c])
			for d := 0; d < dim; d++ {
				centroids[off+d] = float32(sums[off+d] * inv)
			}
		}
		if !changed {
			break
		}
	}
	return centroids
}

// ============================================================================
// 2. RaBitQ 1-Bit Randomized Orthogonal Binary Quantization (RaBitQIndex)
// ============================================================================

// RaBitQConfig configures a RaBitQ 1-bit randomized orthogonal binary quantization index.
type RaBitQConfig struct {
	Dimension        int
	Metric           Metric // MetricCosine (default), MetricEuclideanL2, MetricDotProduct
	Seed             uint64 // Deterministic seed for orthogonal rotation matrix P
	QueryBits        int    // 1 = 1-bit XOR Hamming POPCNT; 4 = 4-bitplane asymmetric POPCNT (default 4)
	KeepExactVectors bool   // Retain exact float32 vectors for optional Stage-2 rescoring
}

type rabitqEntry struct {
	id          string
	meta        map[string]string
	resNorm     float32 // ||x - c||_2
	invBarDotU  float32 // 1 / <\bar{o}, P^T o> unbiased RaBitQ scaling factor
	dotCentroid float32 // <x, c>
	onesCount   uint16  // POPCNT(x_bits)
	deleted     bool
}

// RaBitQIndex implements Gao & Long (SIGMOD 2024) 1-Bit Randomized Orthogonal Binary
// Quantization with `bits.OnesCount64` POPCNT inner-product estimation and optional
// two-stage exact float32 rescoring.
type RaBitQIndex struct {
	mu       sync.RWMutex
	cfg      RaBitQConfig
	numWords int
	tailMask uint64
	built    bool

	// Deterministic D x D orthogonal matrix P^T stored row-major [D * D].
	rotPT    []float32
	centroid []float32
	cosLUT   []float32 // Precomputed cos(pi * h / D) for 1-bit Hamming POPCNT mode

	entries    []rabitqEntry
	packedBits []uint64  // Contiguous [len(entries) * numWords] 1-bit sign codes
	exactVecs  []float32 // Optional contiguous [len(entries) * Dimension] float32 vectors
	idMap      map[string]int
	liveCt     int
}

// NewRaBitQIndex initializes a RaBitQIndex with a deterministic Gram-Schmidt orthogonal rotation matrix P.
func NewRaBitQIndex(cfg RaBitQConfig) (*RaBitQIndex, error) {
	if cfg.Dimension <= 0 {
		return nil, ErrInvalidDimension
	}
	if cfg.Metric == "" {
		cfg.Metric = MetricCosine
	}
	if cfg.Seed == 0 {
		cfg.Seed = defaultDeterministicSeed ^ 0x9e3779b97f4a7c15
	}
	if cfg.QueryBits <= 0 {
		cfg.QueryBits = 4
	}
	if cfg.QueryBits != 1 && cfg.QueryBits != 4 {
		cfg.QueryBits = 4
	}

	dim := cfg.Dimension
	numWords := (dim + 63) / 64
	tailMask := ^uint64(0)
	if rem := dim & 63; rem != 0 {
		tailMask = (uint64(1) << uint(rem)) - 1
	}

	rotPT := buildOrthogonalMatrix(dim, cfg.Seed)
	cosLUT := make([]float32, dim+1)
	for h := 0; h <= dim; h++ {
		cosLUT[h] = float32(math.Cos(math.Pi * float64(h) / float64(dim)))
	}

	return &RaBitQIndex{
		cfg:      cfg,
		numWords: numWords,
		tailMask: tailMask,
		rotPT:    rotPT,
		centroid: make([]float32, dim),
		cosLUT:   cosLUT,
		idMap:    make(map[string]int),
	}, nil
}

// buildOrthogonalMatrix generates a deterministic D x D orthogonal matrix via seeded Gaussian
// sampling and two-pass Modified Gram-Schmidt orthonormalization (achieving ||P^T P - I|| < 1e-13).
func buildOrthogonalMatrix(dim int, seed uint64) []float32 {
	rng := newSplitMix64(seed)
	mat := make([]float64, dim*dim)
	for i := 0; i < len(mat); i += 2 {
		g1, g2 := rng.nextGaussianPair()
		mat[i] = g1
		if i+1 < len(mat) {
			mat[i+1] = g2
		}
	}

	// Two-pass Modified Gram-Schmidt over rows of P^T (columns of P).
	for r := 0; r < dim; r++ {
		rOff := r * dim
		row := mat[rOff : rOff+dim]
		for pass := 0; pass < 2; pass++ {
			for prev := 0; prev < r; prev++ {
				pRow := mat[prev*dim : (prev+1)*dim]
				var dot float64
				for d := 0; d < dim; d++ {
					dot += row[d] * pRow[d]
				}
				for d := 0; d < dim; d++ {
					row[d] -= dot * pRow[d]
				}
			}
		}
		var normSq float64
		for d := 0; d < dim; d++ {
			normSq += row[d] * row[d]
		}
		if normSq < 1e-24 {
			for d := 0; d < dim; d++ {
				row[d] = 0
			}
			row[r] = 1.0
			for prev := 0; prev < r; prev++ {
				pRow := mat[prev*dim : (prev+1)*dim]
				var dot float64
				for d := 0; d < dim; d++ {
					dot += row[d] * pRow[d]
				}
				for d := 0; d < dim; d++ {
					row[d] -= dot * pRow[d]
				}
			}
			normSq = 0
			for d := 0; d < dim; d++ {
				normSq += row[d] * row[d]
			}
		}
		invNorm := 1.0 / math.Sqrt(normSq)
		for d := 0; d < dim; d++ {
			row[d] *= invNorm
		}
	}

	out := make([]float32, dim*dim)
	for i, v := range mat {
		out[i] = float32(v)
	}
	return out
}

// MaxOrthogonalityError returns max_{i,j} |(P^T P)_{i,j} - delta_{i,j}| to verify orthogonality.
func (rb *RaBitQIndex) MaxOrthogonalityError() float64 {
	rb.mu.RLock()
	defer rb.mu.RUnlock()
	dim := rb.cfg.Dimension
	var maxErr float64
	for i := 0; i < dim; i++ {
		rowI := rb.rotPT[i*dim : (i+1)*dim]
		for j := i; j < dim; j++ {
			rowJ := rb.rotPT[j*dim : (j+1)*dim]
			var dot float64
			for d := 0; d < dim; d++ {
				dot += float64(rowI[d]) * float64(rowJ[d])
			}
			want := 0.0
			if i == j {
				want = 1.0
			}
			if err := math.Abs(dot - want); err > maxErr {
				maxErr = err
			}
		}
	}
	return maxErr
}

// HammingDistanceWords computes the exact bit-level Hamming distance between two packed uint64 slices
// using hardware POPCNT (`bits.OnesCount64`).
func HammingDistanceWords(a, b []uint64) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	dist := 0
	for i := 0; i < n; i++ {
		dist += bits.OnesCount64(a[i] ^ b[i])
	}
	return dist
}

func (rb *RaBitQIndex) prepareVec(vec []float32) []float32 {
	if rb.cfg.Metric == MetricCosine {
		return NormalizeL2(vec)
	}
	cp := make([]float32, len(vec))
	copy(cp, vec)
	return cp
}

// Build computes the dataset centroid, normalizes residuals around the centroid, rotates by P^T,
// and packs 1-bit sign codes into contiguous []uint64 words.
func (rb *RaBitQIndex) Build(records []Record) error {
	if len(records) == 0 {
		return ErrEmptyTrainingSet
	}
	dim := rb.cfg.Dimension
	prepared := make([][]float32, len(records))
	centroidSum := make([]float64, dim)

	for i, rec := range records {
		if strings.TrimSpace(rec.ID) == "" {
			return ErrEmptyRecordID
		}
		if len(rec.Vector) != dim {
			return ErrInvalidDimension
		}
		v := rb.prepareVec(rec.Vector)
		prepared[i] = v
		for d := 0; d < dim; d++ {
			centroidSum[d] += float64(v[d])
		}
	}

	centroid := make([]float32, dim)
	invN := 1.0 / float64(len(records))
	for d := 0; d < dim; d++ {
		centroid[d] = float32(centroidSum[d] * invN)
	}

	rb.mu.Lock()
	rb.centroid = centroid
	rb.entries = make([]rabitqEntry, 0, len(records))
	rb.packedBits = make([]uint64, 0, len(records)*rb.numWords)
	if rb.cfg.KeepExactVectors {
		rb.exactVecs = make([]float32, 0, len(records)*dim)
	} else {
		rb.exactVecs = nil
	}
	rb.idMap = make(map[string]int, len(records))
	rb.liveCt = 0
	rb.built = true

	unitRes := make([]float32, dim)
	rotU := make([]float32, dim)
	for i, rec := range records {
		rb.insertPreparedLocked(strings.TrimSpace(rec.ID), prepared[i], rec.Metadata, unitRes, rotU)
	}
	rb.mu.Unlock()
	return nil
}

// Upsert adds or updates a single Record in an already-built RaBitQIndex.
func (rb *RaBitQIndex) Upsert(rec Record) error {
	id := strings.TrimSpace(rec.ID)
	if id == "" {
		return ErrEmptyRecordID
	}
	if len(rec.Vector) != rb.cfg.Dimension {
		return ErrInvalidDimension
	}
	v := rb.prepareVec(rec.Vector)

	rb.mu.Lock()
	defer rb.mu.Unlock()
	if !rb.built {
		// Initialize zero centroid if Upsert is called directly without prior Build.
		rb.built = true
	}
	unitRes := make([]float32, rb.cfg.Dimension)
	rotU := make([]float32, rb.cfg.Dimension)
	rb.insertPreparedLocked(id, v, rec.Metadata, unitRes, rotU)
	return nil
}

func (rb *RaBitQIndex) insertPreparedLocked(id string, v []float32, meta map[string]string, unitRes, rotU []float32) {
	if prevSlot, exists := rb.idMap[id]; exists {
		rb.entries[prevSlot].deleted = true
		rb.liveCt--
	}

	dim := rb.cfg.Dimension
	var resNormSq float64
	var dotC float32
	for d := 0; d < dim; d++ {
		diff := v[d] - rb.centroid[d]
		unitRes[d] = diff
		resNormSq += float64(diff) * float64(diff)
		dotC += v[d] * rb.centroid[d]
	}
	resNorm := float32(math.Sqrt(resNormSq))
	if resNorm > 1e-12 {
		inv := 1.0 / resNorm
		for d := 0; d < dim; d++ {
			unitRes[d] *= inv
		}
	}

	// Orthogonal rotation: rotU = P^T * unitRes.
	var l1Sum float64
	for r := 0; r < dim; r++ {
		row := rb.rotPT[r*dim : (r+1)*dim]
		var s float32
		for d := 0; d < dim; d++ {
			s += row[d] * unitRes[d]
		}
		rotU[r] = s
		l1Sum += math.Abs(float64(s))
	}

	// <\bar{o}, rotU> = (1 / sqrt(D)) * sum_j |rotU_j|.
	barDotU := float32(l1Sum / math.Sqrt(float64(dim)))
	invBarDotU := float32(1.0)
	if barDotU > 1e-6 {
		invBarDotU = 1.0 / barDotU
	}

	wordBase := len(rb.packedBits)
	rb.packedBits = append(rb.packedBits, make([]uint64, rb.numWords)...)
	var ones uint16
	for d := 0; d < dim; d++ {
		if rotU[d] >= 0 {
			rb.packedBits[wordBase+(d>>6)] |= uint64(1) << uint(d&63)
			ones++
		}
	}

	if rb.cfg.KeepExactVectors {
		rb.exactVecs = append(rb.exactVecs, v...)
	}

	slot := len(rb.entries)
	rb.entries = append(rb.entries, rabitqEntry{
		id:          id,
		meta:        cloneMetadata(meta),
		resNorm:     resNorm,
		invBarDotU:  invBarDotU,
		dotCentroid: dotC,
		onesCount:   ones,
	})
	rb.idMap[id] = slot
	rb.liveCt++
}

// Count returns the number of live vectors in the RaBitQIndex.
func (rb *RaBitQIndex) Count() int {
	rb.mu.RLock()
	defer rb.mu.RUnlock()
	return rb.liveCt
}

// Search ranks candidates using the `bits.OnesCount64` POPCNT unbiased RaBitQ metric estimator,
// and optionally rescores the top `oversample * topK` candidates using exact float32 vectors
// when oversample > 1 and KeepExactVectors is enabled.
func (rb *RaBitQIndex) Search(query []float32, topK int, oversample int, filterFn MetadataFilter) ([]ScoredResult, error) {
	rb.mu.RLock()
	defer rb.mu.RUnlock()

	if !rb.built {
		return nil, ErrUntrainedIndex
	}
	dim := rb.cfg.Dimension
	if len(query) != dim {
		return nil, ErrInvalidDimension
	}
	if rb.liveCt == 0 {
		return nil, nil
	}
	if topK <= 0 {
		topK = 10
	}
	if oversample <= 0 {
		oversample = 1
	}

	q := rb.prepareVec(query)

	// Compute query residual qRes = q - c, ||qRes||_2, and <c, qRes>.
	qUnit := make([]float32, dim)
	var qResNormSq float64
	var cDotQRes float32
	for d := 0; d < dim; d++ {
		diff := q[d] - rb.centroid[d]
		qUnit[d] = diff
		qResNormSq += float64(diff) * float64(diff)
		cDotQRes += rb.centroid[d] * diff
	}
	qResNorm := float32(math.Sqrt(qResNormSq))
	if qResNorm > 1e-12 {
		inv := 1.0 / qResNorm
		for d := 0; d < dim; d++ {
			qUnit[d] *= inv
		}
	}

	// Rotate query unit residual: qRot = P^T * qUnit.
	qRot := make([]float32, dim)
	minQ := float32(math.MaxFloat32)
	maxQ := float32(-math.MaxFloat32)
	for r := 0; r < dim; r++ {
		row := rb.rotPT[r*dim : (r+1)*dim]
		var s float32
		for d := 0; d < dim; d++ {
			s += row[d] * qUnit[d]
		}
		qRot[r] = s
		if s < minQ {
			minQ = s
		}
		if s > maxQ {
			maxQ = s
		}
	}

	numWords := rb.numWords
	candBudget := topK
	if oversample > 1 && rb.cfg.KeepExactVectors {
		candBudget = topK * oversample
		if candBudget > rb.liveCt {
			candBudget = rb.liveCt
		}
	}
	heap := newTopKMinHeap(candBudget)

	invSqrtD := float32(1.0 / math.Sqrt(float64(dim)))
	qResNormSq32 := float32(qResNormSq)
	isL2 := rb.cfg.Metric == MetricEuclideanL2

	if rb.cfg.QueryBits == 1 {
		// Pure 1-bit symmetric Hamming XOR + POPCNT (`bits.OnesCount64`) unbiased estimator.
		qWords := make([]uint64, numWords)
		for d := 0; d < dim; d++ {
			if qRot[d] >= 0 {
				qWords[d>>6] |= uint64(1) << uint(d&63)
			}
		}
		lastW := numWords - 1
		tailMask := rb.tailMask

		for i := range rb.entries {
			e := &rb.entries[i]
			if e.deleted {
				continue
			}
			if filterFn != nil && !filterFn(e.id, e.meta) {
				continue
			}
			wOff := i * numWords
			ham := 0
			for w := 0; w < lastW; w++ {
				ham += bits.OnesCount64(rb.packedBits[wOff+w] ^ qWords[w])
			}
			ham += bits.OnesCount64((rb.packedBits[wOff+lastW] ^ qWords[lastW]) & tailMask)

			// Unbiased unit-sphere inner product estimate cos(pi * ham / D).
			estUnitIP := rb.cosLUT[ham]
			resIP := e.resNorm * qResNorm * estUnitIP

			var score float32
			if isL2 {
				sqDist := e.resNorm*e.resNorm + qResNormSq32 - 2.0*resIP
				if sqDist < 0 {
					sqDist = 0
				}
				score = -sqDist
			} else {
				score = e.dotCentroid + cDotQRes + resIP
			}
			heap.push(candidateItem{idx: i, id: e.id, score: score, meta: e.meta})
		}
	} else {
		// 4-bitplane asymmetric RaBitQ POPCNT inner-product estimator (Gao & Long SIGMOD 2024).
		var qPlanes [4][]uint64
		for b := 0; b < 4; b++ {
			qPlanes[b] = make([]uint64, numWords)
		}
		span := maxQ - minQ
		var delta float32
		sumQQuant := float32(dim) * minQ
		if span > 1e-9 {
			delta = span / 15.0
			invDelta := 15.0 / span
			sumQQuant = 0
			for d := 0; d < dim; d++ {
				qv := int((qRot[d]-minQ)*invDelta + 0.5)
				if qv < 0 {
					qv = 0
				} else if qv > 15 {
					qv = 15
				}
				sumQQuant += minQ + delta*float32(qv)
				w := d >> 6
				bit := uint64(1) << uint(d&63)
				if qv&1 != 0 {
					qPlanes[0][w] |= bit
				}
				if qv&2 != 0 {
					qPlanes[1][w] |= bit
				}
				if qv&4 != 0 {
					qPlanes[2][w] |= bit
				}
				if qv&8 != 0 {
					qPlanes[3][w] |= bit
				}
			}
		}

		p0, p1, p2, p3 := qPlanes[0], qPlanes[1], qPlanes[2], qPlanes[3]
		for i := range rb.entries {
			e := &rb.entries[i]
			if e.deleted {
				continue
			}
			if filterFn != nil && !filterFn(e.id, e.meta) {
				continue
			}
			wOff := i * numWords
			var weightedPop int
			for w := 0; w < numWords; w++ {
				xw := rb.packedBits[wOff+w]
				weightedPop += bits.OnesCount64(xw & p0[w])
				weightedPop += bits.OnesCount64(xw&p1[w]) << 1
				weightedPop += bits.OnesCount64(xw&p2[w]) << 2
				weightedPop += bits.OnesCount64(xw&p3[w]) << 3
			}

			// Reconstruct <\bar{o}_i, qRot> from POPCNT bitplane inner products:
			// sum_j x_bit[j]*qQuant[j] = minQ * onesCount(x) + delta * weightedPop
			bitDotQ := minQ*float32(e.onesCount) + delta*float32(weightedPop)
			barDotQ := (2.0*bitDotQ - sumQQuant) * invSqrtD
			estUnitIP := barDotQ * e.invBarDotU
			if estUnitIP > 1.0 {
				estUnitIP = 1.0
			} else if estUnitIP < -1.0 {
				estUnitIP = -1.0
			}
			resIP := e.resNorm * qResNorm * estUnitIP

			var score float32
			if isL2 {
				sqDist := e.resNorm*e.resNorm + qResNormSq32 - 2.0*resIP
				if sqDist < 0 {
					sqDist = 0
				}
				score = -sqDist
			} else {
				score = e.dotCentroid + cDotQRes + resIP
			}
			heap.push(candidateItem{idx: i, id: e.id, score: score, meta: e.meta})
		}
	}

	finalists := heap.drainSortedDesc()
	if len(finalists) == 0 {
		return nil, nil
	}

	// Stage 2: Exact float32 rescoring over top `oversample * topK` candidates when requested.
	if oversample > 1 && rb.cfg.KeepExactVectors {
		for i := range finalists {
			slot := finalists[i].idx
			exactVec := rb.exactVecs[slot*dim : (slot+1)*dim]
			finalists[i].score = ComputeSimilarity(rb.cfg.Metric, query, exactVec)
		}
		sort.Slice(finalists, func(i, j int) bool {
			return candidateBetter(finalists[i], finalists[j])
		})
		if len(finalists) > topK {
			finalists = finalists[:topK]
		}
		out := make([]ScoredResult, len(finalists))
		for i, f := range finalists {
			out[i] = ScoredResult{
				ID:       f.id,
				Score:    f.score,
				Metadata: f.meta,
			}
		}
		return out, nil
	}

	if len(finalists) > topK {
		finalists = finalists[:topK]
	}
	out := make([]ScoredResult, len(finalists))
	for i, f := range finalists {
		sc := f.score
		if isL2 {
			sqDist := -sc
			if sqDist < 0 {
				sqDist = 0
			}
			sc = 1.0 / (1.0 + float32(math.Sqrt(float64(sqDist))))
		} else if rb.cfg.Metric == MetricCosine {
			if sc > 1.0 {
				sc = 1.0
			} else if sc < -1.0 {
				sc = -1.0
			}
		}
		out[i] = ScoredResult{
			ID:       f.id,
			Score:    sc,
			Metadata: f.meta,
		}
	}
	return out, nil
}

// ============================================================================
// 3. Filter-Pushdown HNSW & Reciprocal Rank Fusion (SearchFiltered + RRF)
// ============================================================================

type navFrontierHeap []Hit

func (h *navFrontierHeap) push(x Hit) {
	*h = append(*h, x)
	i := len(*h) - 1
	for i > 0 {
		p := (i - 1) >> 1
		if (*h)[p].Score >= (*h)[i].Score {
			break
		}
		(*h)[p], (*h)[i] = (*h)[i], (*h)[p]
		i = p
	}
}

func (h *navFrontierHeap) pop() Hit {
	old := *h
	n := len(old) - 1
	top := old[0]
	old[0] = old[n]
	*h = old[:n]
	i := 0
	for {
		l := (i << 1) + 1
		if l >= n {
			break
		}
		best := l
		r := l + 1
		if r < n && (*h)[r].Score > (*h)[l].Score {
			best = r
		}
		if (*h)[i].Score >= (*h)[best].Score {
			break
		}
		(*h)[i], (*h)[best] = (*h)[best], (*h)[i]
		i = best
	}
	return top
}

// SearchFiltered executes a predicate-pushdown HNSW graph search on idx, evaluating
// filter(id, meta) inline during greedy layer-0 beam expansion while traversing
// non-matching bridge nodes so selective predicates never suffer post-filtering starvation.
func (idx *Index) SearchFiltered(query []float32, topK int, efSearch int, filter MetadataFilter) ([]ScoredResult, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	if idx.closed {
		return nil, ErrIndexClosed
	}
	if len(query) == 0 || (idx.opts.Dimension > 0 && len(query) != idx.opts.Dimension) {
		return nil, ErrInvalidDimension
	}
	if topK <= 0 {
		topK = 10
	}
	if len(idx.nodes) == 0 || idx.entryID == "" {
		return nil, nil
	}
	if efSearch <= 0 {
		efSearch = idx.opts.EfSearch
	}
	efTarget := maxInt(efSearch, topK*2)

	// Upper-layer greedy descent to locate the geometric neighborhood on layer 0.
	currID := idx.entryID
	currNode := idx.nodes[currID]
	if currNode == nil {
		return nil, nil
	}
	currSim := ComputeSimilarity(idx.opts.Metric, query, currNode.effectiveVector())
	for l := idx.maxLayer; l > 0; l-- {
		changed := true
		for changed {
			changed = false
			cn := idx.nodes[currID]
			if cn == nil || l >= len(cn.Links) {
				break
			}
			for _, nbID := range cn.Links[l] {
				nb := idx.nodes[nbID]
				if nb == nil {
					continue
				}
				sim := ComputeSimilarity(idx.opts.Metric, query, nb.effectiveVector())
				if sim > currSim {
					currSim = sim
					currID = nbID
					changed = true
				}
			}
		}
	}

	visited := make(map[string]bool, minInt(len(idx.nodes), efTarget*4))
	frontier := make(navFrontierHeap, 0, efTarget*2)
	navBeam := newTopKMinHeap(efTarget)
	accepted := newTopKMinHeap(efTarget)

	admitNode := func(id string, n *hnswNode) {
		visited[id] = true
		sim := ComputeSimilarity(idx.opts.Metric, query, n.effectiveVector())
		frontier.push(Hit{ID: id, Score: sim})
		navBeam.push(candidateItem{id: id, score: sim})
		if filter == nil || filter(id, n.Metadata) {
			accepted.push(candidateItem{id: id, score: sim, meta: n.Metadata})
		}
	}

	if startNode := idx.nodes[currID]; startNode != nil {
		admitNode(currID, startNode)
	}

	exploreFrontier := func() {
		for len(frontier) > 0 {
			curr := frontier.pop()

			// Only allow early beam termination AFTER we have collected at least efTarget
			// predicate-matching candidates AND the frontier score falls below both the
			// worst accepted match and worst navigation beam bound (preventing starvation!).
			if len(accepted.items) >= efTarget && len(navBeam.items) >= efTarget {
				if curr.Score < accepted.items[0].score && curr.Score < navBeam.items[0].score {
					break
				}
			}

			cn := idx.nodes[curr.ID]
			if cn == nil || len(cn.Links) == 0 {
				continue
			}
			// Explore layer-0 links (and upper-layer shortcut links when accepted < topK to cross sparse bridges).
			maxL := 0
			if len(accepted.items) < topK && len(cn.Links) > 1 {
				maxL = len(cn.Links) - 1
			}
			for l := 0; l <= maxL; l++ {
				for _, nbID := range cn.Links[l] {
					if visited[nbID] {
						continue
					}
					nb := idx.nodes[nbID]
					if nb == nil {
						visited[nbID] = true
						continue
					}
					admitNode(nbID, nb)
				}
			}
		}
	}

	exploreFrontier()

	// Safety net for disconnected graph islands after heavy deletions when < topK matches found.
	if len(accepted.items) < topK && len(visited) < len(idx.nodes) {
		for id, n := range idx.nodes {
			if visited[id] || n == nil {
				continue
			}
			admitNode(id, n)
			exploreFrontier()
			if len(accepted.items) >= efTarget {
				break
			}
		}
	}

	winners := accepted.drainSortedDesc()
	if len(winners) > topK {
		winners = winners[:topK]
	}
	out := make([]ScoredResult, len(winners))
	for i, w := range winners {
		out[i] = ScoredResult{
			ID:       w.id,
			Score:    w.score,
			Metadata: w.meta,
		}
	}
	return out, nil
}

// FuseReciprocalRank fuses an arbitrary number of ranked retrieval lists (e.g., dense HNSW,
// lexical BM25, IVF-PQ, and RaBitQ) using Reciprocal Rank Fusion `sum_i 1 / (k + rank_i)`
// where `rank_i` is 1-based (`1, 2, ...`). Defaults k to 60 when k <= 0.
func FuseReciprocalRank(k int, rankedLists ...[]ScoredResult) []ScoredResult {
	if k <= 0 {
		k = 60
	}
	if len(rankedLists) == 0 {
		return nil
	}

	scores := make(map[string]float64)
	metas := make(map[string]map[string]string)

	for _, list := range rankedLists {
		if len(list) == 0 {
			continue
		}
		seenInList := make(map[string]struct{}, len(list))
		rank := 0
		for _, item := range list {
			id := strings.TrimSpace(item.ID)
			if id == "" {
				continue
			}
			if _, dup := seenInList[id]; dup {
				continue
			}
			seenInList[id] = struct{}{}
			rank++
			scores[id] += 1.0 / float64(k+rank)
			if len(item.Metadata) > 0 && metas[id] == nil {
				metas[id] = item.Metadata
			}
		}
	}

	out := make([]ScoredResult, 0, len(scores))
	for id, sc := range scores {
		out = append(out, ScoredResult{
			ID:       id,
			Score:    float32(sc),
			Metadata: metas[id],
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].ID < out[j].ID
	})
	return out
}
