package olap

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"sort"
	"strings"
)

var (
	ErrSketchIncompatible = errors.New("olap: incompatible sketch configuration for merge")
	ErrInvalidCubeSpec    = errors.New("olap: invalid data cube specification")
)

// ============================================================================
// 1. Columnar Cuboid Lattice (GROUPING SETS, ROLLUP, CUBE, Iceberg Pruning)
// ============================================================================

// CubeMode selects how the cuboid lattice generates grouping combinations.
type CubeMode string

const (
	CubeGroupingSets CubeMode = "GROUPING_SETS"
	CubeRollup       CubeMode = "ROLLUP"
	CubeFull         CubeMode = "CUBE"
)

// DataCubeSpec configures BuildDataCube over dictionary-encoded dimensions and a numeric measure.
type DataCubeSpec struct {
	Dimensions      []string   `json:"dimensions"`
	MeasureColumn   string     `json:"measure_column"`
	Mode            CubeMode   `json:"mode"`
	GroupingSets    [][]string `json:"grouping_sets,omitempty"` // used when Mode == CubeGroupingSets
	MinSupportCount int64      `json:"min_support_count,omitempty"`
	MinSumMeasure   float64    `json:"min_sum_measure,omitempty"`
	TopK            int        `json:"top_k,omitempty"`
}

// CuboidCell represents one aggregated cell in the multi-dimensional cuboid lattice.
type CuboidCell struct {
	GroupingID uint64            `json:"grouping_id"`
	ActiveDims []string          `json:"active_dims"`
	DimCodes   []uint32          `json:"dim_codes"` // 0 = rolled-up ALL wildcard, 1..K = dictionary ID
	DimValues  map[string]string `json:"dim_values"`
	Count      int64             `json:"count"`
	Sum        float64           `json:"sum"`
	Min        float64           `json:"min"`
	Max        float64           `json:"max"`
	Avg        float64           `json:"avg"`
}

// DataCubeReport summarizes the dictionary-encoded cuboid lattice build and Iceberg pruning.
type DataCubeReport struct {
	Mode          CubeMode            `json:"mode"`
	Dimensions    []string            `json:"dimensions"`
	Dictionaries  map[string][]string `json:"dictionaries"` // 0th element is "ALL", 1..K are sorted distinct values
	CuboidCount   int                 `json:"cuboid_count"`
	InputRows     int                 `json:"input_rows"`
	UnprunedCells int                 `json:"unpruned_cells"`
	PrunedCells   int                 `json:"pruned_cells"`
	Cells         []CuboidCell        `json:"cells"`
}

type cuboidAccum struct {
	codes   []uint32
	count   int64
	numCnt  int64
	sum     float64
	minVal  float64
	maxVal  float64
}

// BuildDataCube dictionary-encodes dimension columns, evaluates arbitrary GROUPING SETS,
// hierarchical ROLLUP, or full 2^d CUBE with SQL GROUPING_ID bitmasks, and applies
// Iceberg MinSupportCount / MinSumMeasure and Top-K pruning.
func BuildDataCube(rows []Row, spec DataCubeSpec) (DataCubeReport, error) {
	numDims := len(spec.Dimensions)
	if numDims > 60 {
		return DataCubeReport{}, fmt.Errorf("%w: at most 60 dimensions supported, got %d", ErrInvalidCubeSpec, numDims)
	}
	dimIndex := make(map[string]int, numDims)
	dims := make([]string, numDims)
	for i, raw := range spec.Dimensions {
		d := strings.TrimSpace(raw)
		if d == "" {
			return DataCubeReport{}, fmt.Errorf("%w: empty dimension name at index %d", ErrInvalidCubeSpec, i)
		}
		if _, dup := dimIndex[d]; dup {
			return DataCubeReport{}, fmt.Errorf("%w: duplicate dimension %q", ErrInvalidCubeSpec, d)
		}
		dimIndex[d] = i
		dims[i] = d
	}

	mode := spec.Mode
	if mode == "" {
		mode = CubeFull
	}

	// Build active-dimension masks (bit i = 1 means dimension i is active/grouped;
	// SQL GROUPING_ID bit (numDims-1-i) = 1 when dimension i is rolled up / aggregated).
	var activeMasks []uint64
	switch mode {
	case CubeGroupingSets:
		if len(spec.GroupingSets) == 0 {
			activeMasks = []uint64{0}
		} else {
			seen := make(map[uint64]bool, len(spec.GroupingSets))
			for _, gs := range spec.GroupingSets {
				var m uint64
				for _, col := range gs {
					idx, ok := dimIndex[strings.TrimSpace(col)]
					if !ok {
						return DataCubeReport{}, fmt.Errorf("%w: grouping set column %q not in dimensions", ErrInvalidCubeSpec, col)
					}
					m |= uint64(1) << uint(idx)
				}
				if !seen[m] {
					seen[m] = true
					activeMasks = append(activeMasks, m)
				}
			}
		}
	case CubeRollup:
		// Prefix hierarchy: [d0..d_{k-1}], [d0..d_{k-2}], ..., []
		activeMasks = make([]uint64, 0, numDims+1)
		for prefixLen := numDims; prefixLen >= 0; prefixLen-- {
			var m uint64
			for i := 0; i < prefixLen; i++ {
				m |= uint64(1) << uint(i)
			}
			activeMasks = append(activeMasks, m)
		}
	case CubeFull:
		total := 1 << numDims
		activeMasks = make([]uint64, 0, total)
		// Order by ascending GroupingID (finest cuboid first, grand total last).
		for gid := 0; gid < total; gid++ {
			var m uint64
			for i := 0; i < numDims; i++ {
				rolledBit := (gid >> uint(numDims-1-i)) & 1
				if rolledBit == 0 {
					m |= uint64(1) << uint(i)
				}
			}
			activeMasks = append(activeMasks, m)
		}
	default:
		return DataCubeReport{}, fmt.Errorf("%w: unsupported cube mode %q", ErrInvalidCubeSpec, mode)
	}

	// Dictionary-encode every dimension column into sorted deterministic uint32 codes (1..K),
	// reserving code 0 for rolled-up "ALL".
	dictionaries := make(map[string][]string, numDims)
	colCodes := make([][]uint32, numDims)
	rawStrCols := make([][]string, numDims)

	for d := 0; d < numDims; d++ {
		colName := dims[d]
		rawVals := make([]string, len(rows))
		distinctSet := make(map[string]struct{})
		for rIdx, r := range rows {
			v := r[colName]
			var s string
			if v == nil {
				s = "NULL"
			} else {
				s = fmt.Sprintf("%v", v)
			}
			rawVals[rIdx] = s
			distinctSet[s] = struct{}{}
		}
		sortedVals := make([]string, 0, len(distinctSet))
		for s := range distinctSet {
			sortedVals = append(sortedVals, s)
		}
		sort.Strings(sortedVals)

		dict := make([]string, len(sortedVals)+1)
		dict[0] = "ALL"
		valToCode := make(map[string]uint32, len(sortedVals))
		for i, s := range sortedVals {
			code := uint32(i + 1)
			dict[code] = s
			valToCode[s] = code
		}
		dictionaries[colName] = dict
		rawStrCols[d] = rawVals

		codes := make([]uint32, len(rows))
		for rIdx, s := range rawVals {
			codes[rIdx] = valToCode[s]
		}
		colCodes[d] = codes
	}

	// Extract measure column once into dense float64 array.
	measures := make([]float64, len(rows))
	hasMeasure := make([]bool, len(rows))
	if strings.TrimSpace(spec.MeasureColumn) != "" {
		for rIdx, r := range rows {
			if f, ok := toFloat(r[spec.MeasureColumn]); ok {
				measures[rIdx] = f
				hasMeasure[rIdx] = true
			}
		}
	}

	// Pre-aggregate into the union of requested active dimensions (base cuboid) using packed uint32 keys,
	// then roll up each target cuboid from the base cuboid in memory!
	var unionMask uint64
	for _, m := range activeMasks {
		unionMask |= m
	}

	baseMap := make(map[string]*cuboidAccum)
	keyBuf := make([]byte, numDims*4)
	for rIdx := 0; rIdx < len(rows); rIdx++ {
		for d := 0; d < numDims; d++ {
			var code uint32
			if (unionMask & (uint64(1) << uint(d))) != 0 {
				code = colCodes[d][rIdx]
			}
			binary.LittleEndian.PutUint32(keyBuf[d*4:], code)
		}
		k := string(keyBuf)
		acc, exists := baseMap[k]
		if !exists {
			cCopy := make([]uint32, numDims)
			for d := 0; d < numDims; d++ {
				if (unionMask & (uint64(1) << uint(d))) != 0 {
					cCopy[d] = colCodes[d][rIdx]
				}
			}
			acc = &cuboidAccum{
				codes:  cCopy,
				minVal: math.MaxFloat64,
				maxVal: -math.MaxFloat64,
			}
			baseMap[k] = acc
		}
		acc.count++
		if hasMeasure[rIdx] {
			v := measures[rIdx]
			acc.sum += v
			if v < acc.minVal {
				acc.minVal = v
			}
			if v > acc.maxVal {
				acc.maxVal = v
			}
			acc.numCnt++
		}
	}

	baseCells := make([]*cuboidAccum, 0, len(baseMap))
	for _, acc := range baseMap {
		baseCells = append(baseCells, acc)
	}

	var allCells []CuboidCell
	unprunedTotal := 0
	prunedTotal := 0

	for _, activeMask := range activeMasks {
		var groupingID uint64
		var activeDimNames []string
		for d := 0; d < numDims; d++ {
			if (activeMask & (uint64(1) << uint(d))) != 0 {
				activeDimNames = append(activeDimNames, dims[d])
			} else {
				groupingID |= uint64(1) << uint(numDims-1-d)
			}
		}

		cuboidMap := make(map[string]*cuboidAccum)
		for _, base := range baseCells {
			for d := 0; d < numDims; d++ {
				var code uint32
				if (activeMask & (uint64(1) << uint(d))) != 0 {
					code = base.codes[d]
				}
				binary.LittleEndian.PutUint32(keyBuf[d*4:], code)
			}
			k := string(keyBuf)
			acc, exists := cuboidMap[k]
			if !exists {
				cCopy := make([]uint32, numDims)
				for d := 0; d < numDims; d++ {
					if (activeMask & (uint64(1) << uint(d))) != 0 {
						cCopy[d] = base.codes[d]
					}
				}
				acc = &cuboidAccum{
					codes:  cCopy,
					minVal: math.MaxFloat64,
					maxVal: -math.MaxFloat64,
				}
				cuboidMap[k] = acc
			}
			acc.count += base.count
			acc.numCnt += base.numCnt
			acc.sum += base.sum
			if base.numCnt > 0 {
				if base.minVal < acc.minVal {
					acc.minVal = base.minVal
				}
				if base.maxVal > acc.maxVal {
					acc.maxVal = base.maxVal
				}
			}
		}

		cuboidCells := make([]CuboidCell, 0, len(cuboidMap))
		for _, acc := range cuboidMap {
			unprunedTotal++
			if spec.MinSupportCount > 0 && acc.count < spec.MinSupportCount {
				prunedTotal++
				continue
			}
			if spec.MinSumMeasure > 0 && acc.sum < spec.MinSumMeasure {
				prunedTotal++
				continue
			}
			minV, maxV, avgV := 0.0, 0.0, 0.0
			if acc.numCnt > 0 {
				minV = acc.minVal
				maxV = acc.maxVal
				avgV = acc.sum / float64(acc.numCnt)
			}
			dimVals := make(map[string]string, numDims)
			for d := 0; d < numDims; d++ {
				dimVals[dims[d]] = dictionaries[dims[d]][acc.codes[d]]
			}
			cuboidCells = append(cuboidCells, CuboidCell{
				GroupingID: groupingID,
				ActiveDims: activeDimNames,
				DimCodes:   acc.codes,
				DimValues:  dimVals,
				Count:      acc.count,
				Sum:        acc.sum,
				Min:        minV,
				Max:        maxV,
				Avg:        avgV,
			})
		}

		// Deterministic lexicographic sort by DimCodes within each cuboid.
		sort.Slice(cuboidCells, func(i, j int) bool {
			for d := 0; d < numDims; d++ {
				if cuboidCells[i].DimCodes[d] != cuboidCells[j].DimCodes[d] {
					return cuboidCells[i].DimCodes[d] < cuboidCells[j].DimCodes[d]
				}
			}
			return false
		})
		allCells = append(allCells, cuboidCells...)
	}

	if spec.TopK > 0 && len(allCells) > spec.TopK {
		sort.SliceStable(allCells, func(i, j int) bool {
			if allCells[i].Sum != allCells[j].Sum {
				return allCells[i].Sum > allCells[j].Sum
			}
			if allCells[i].Count != allCells[j].Count {
				return allCells[i].Count > allCells[j].Count
			}
			return allCells[i].GroupingID < allCells[j].GroupingID
		})
		prunedTotal += len(allCells) - spec.TopK
		allCells = allCells[:spec.TopK]
	}

	return DataCubeReport{
		Mode:          mode,
		Dimensions:    dims,
		Dictionaries:  dictionaries,
		CuboidCount:   len(activeMasks),
		InputRows:     len(rows),
		UnprunedCells: unprunedTotal,
		PrunedCells:   prunedTotal,
		Cells:         allCells,
	}, nil
}

// ============================================================================
// 2. Mergeable HyperLogLog++ (HLLSketch) & Relative-Error DDSketch
// ============================================================================

// HLLSketch is a mergeable HyperLogLog++ distinct-cardinality sketch with precision p in [4..16],
// combining small-range LinearCounting, Poisson maximum-likelihood bias elimination, and
// harmonic-mean register estimation (< 2% error at p = 12).
type HLLSketch struct {
	p         uint8
	registers []uint8
}

// NewHLLSketch creates a HyperLogLog++ sketch with precision p clamped to [4..16] (m = 2^p registers).
func NewHLLSketch(precision uint8) *HLLSketch {
	if precision < 4 {
		precision = 4
	} else if precision > 16 {
		precision = 16
	}
	return &HLLSketch{
		p:         precision,
		registers: make([]uint8, 1<<precision),
	}
}

// Precision returns the register index bit-width p in [4..16].
func (h *HLLSketch) Precision() uint8 {
	if h == nil {
		return 0
	}
	return h.p
}

// NumRegisters returns m = 2^p.
func (h *HLLSketch) NumRegisters() int {
	if h == nil {
		return 0
	}
	return len(h.registers)
}

// Reset zeroes all HLL registers.
func (h *HLLSketch) Reset() {
	if h == nil {
		return
	}
	for i := range h.registers {
		h.registers[i] = 0
	}
}

func splitMix64(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}

func hashBytes64(b []byte) uint64 {
	// 64-bit chunked multiply-xor-rotate + SplitMix64 finalizer.
	h := uint64(0x9e3779b97f4a7c15) ^ (uint64(len(b)) * 0xff51afd7ed558ccd)
	i := 0
	for i+8 <= len(b) {
		k := binary.LittleEndian.Uint64(b[i : i+8])
		k *= 0xbf58476d1ce4e5b9
		k = bits.RotateLeft64(k, 31)
		k *= 0x94d049bb133111eb
		h ^= k
		h = bits.RotateLeft64(h, 27)*5 + 0x52dce729
		i += 8
	}
	if i < len(b) {
		var tail uint64
		for shift := uint(0); i < len(b); i, shift = i+1, shift+8 {
			tail |= uint64(b[i]) << shift
		}
		h ^= tail * 0xbf58476d1ce4e5b9
	}
	return splitMix64(h)
}

func hashString64(s string) uint64 {
	h := uint64(0x9e3779b97f4a7c15) ^ (uint64(len(s)) * 0xff51afd7ed558ccd)
	i := 0
	for i+8 <= len(s) {
		sub := s[i : i+8]
		_ = sub[7]
		k := uint64(sub[0]) |
			uint64(sub[1])<<8 |
			uint64(sub[2])<<16 |
			uint64(sub[3])<<24 |
			uint64(sub[4])<<32 |
			uint64(sub[5])<<40 |
			uint64(sub[6])<<48 |
			uint64(sub[7])<<56
		k *= 0xbf58476d1ce4e5b9
		k = bits.RotateLeft64(k, 31)
		k *= 0x94d049bb133111eb
		h ^= k
		h = bits.RotateLeft64(h, 27)*5 + 0x52dce729
		i += 8
	}
	if i < len(s) {
		var tail uint64
		for shift := uint(0); i < len(s); i, shift = i+1, shift+8 {
			tail |= uint64(s[i]) << shift
		}
		h ^= tail * 0xbf58476d1ce4e5b9
	}
	return splitMix64(h)
}

func (h *HLLSketch) addHash(sum64 uint64) {
	p := h.p
	idx := sum64 >> (64 - p)
	// Or in sentinel bit at position (p - 1) so LeadingZeros64 is bounded to [0, 64 - p].
	w := (sum64 << p) | (uint64(1) << (p - 1))
	rho := uint8(bits.LeadingZeros64(w) + 1)
	if rho > h.registers[idx] {
		h.registers[idx] = rho
	}
}

// AddUint64 hashes v with 64-bit SplitMix64 avalanche and updates the sketch in O(1) with 0 allocs.
func (h *HLLSketch) AddUint64(v uint64) {
	if h == nil {
		return
	}
	h.addHash(splitMix64(v))
}

// AddBytes hashes b and updates the sketch in O(|b|) with 0 allocs.
func (h *HLLSketch) AddBytes(b []byte) {
	if h == nil {
		return
	}
	h.addHash(hashBytes64(b))
}

// AddString hashes s and updates the sketch in O(|s|) with 0 allocs.
func (h *HLLSketch) AddString(s string) {
	if h == nil {
		return
	}
	h.addHash(hashString64(s))
}

// Merge combines another HLLSketch of identical precision into h via element-wise register maxima.
func (h *HLLSketch) Merge(other *HLLSketch) error {
	if h == nil || other == nil {
		return nil
	}
	if h.p != other.p || len(h.registers) != len(other.registers) {
		return fmt.Errorf("%w: precision %d != %d", ErrSketchIncompatible, h.p, other.p)
	}
	for i, r := range other.registers {
		if r > h.registers[i] {
			h.registers[i] = r
		}
	}
	return nil
}

func hllAlpha(m int) float64 {
	switch m {
	case 16:
		return 0.673
	case 32:
		return 0.697
	case 64:
		return 0.709
	default:
		return 0.7213 / (1.0 + 1.079/float64(m))
	}
}

// hllPoissonScore evaluates lambda * d/d(lambda) log L(lambda) for register histogram counts[0..qMax].
// Strictly decreasing on (0, +inf) with unique root at the Poisson MLE lambda_hat = n_hat / m.
func hllPoissonScore(lambda float64, counts *[65]int, minK, maxK, qMax int) float64 {
	score := -float64(counts[0]) * lambda
	for k := minK; k <= maxK; k++ {
		ck := counts[k]
		if ck == 0 {
			continue
		}
		if k >= qMax {
			u := math.Ldexp(lambda, -(qMax - 1))
			if u < 700 {
				eu := math.Exp(-u)
				score += float64(ck) * u * eu / (1.0 - eu)
			}
			continue
		}
		u := math.Ldexp(lambda, -k)
		if u < 1e-7 {
			// Taylor expansion: u*(2*e^{-u} - 1)/(1 - e^{-u}) = 1 - 1.5*u + O(u^2)
			score += float64(ck) * (1.0 - 1.5*u)
		} else if u > 700 {
			score -= float64(ck) * u
		} else {
			eu := math.Exp(-u)
			score += float64(ck) * u * (2.0*eu - 1.0) / (1.0 - eu)
		}
	}
	return score
}

// EstimateFloat returns the bias-corrected HyperLogLog++ distinct cardinality estimate as float64,
// combining small-range LinearCounting, harmonic-mean initialization, and Poisson MLE refinement.
func (h *HLLSketch) EstimateFloat() float64 {
	if h == nil || len(h.registers) == 0 {
		return 0
	}
	m := len(h.registers)
	mf := float64(m)
	var counts [65]int
	sumInv := 0.0
	minK := 65
	maxK := 0
	for _, r := range h.registers {
		counts[r]++
		if r == 0 {
			sumInv += 1.0
		} else {
			if int(r) < minK {
				minK = int(r)
			}
			if int(r) > maxK {
				maxK = int(r)
			}
			sumInv += math.Ldexp(1.0, -int(r))
		}
	}
	zeroCount := counts[0]
	if zeroCount == m {
		return 0
	}

	// Initial seed from LinearCounting (small range) or Flajolet harmonic mean.
	var initEst float64
	if zeroCount > 0 {
		lc := mf * math.Log(mf/float64(zeroCount))
		if lc <= 2.5*mf {
			initEst = lc
		}
	}
	if initEst == 0 {
		initEst = hllAlpha(m) * mf * mf / sumInv
	}

	qMax := int(64 - h.p + 1)
	if counts[qMax] == m {
		return initEst
	}

	// Refine via exact Poisson MLE over register multiplicity histogram C[0..qMax].
	lambda0 := initEst / mf
	lo := lambda0 * 0.25
	hi := lambda0 * 4.0
	for hllPoissonScore(lo, &counts, minK, maxK, qMax) < 0 && lo > 1e-12 {
		hi = lo
		lo *= 0.25
	}
	for hllPoissonScore(hi, &counts, minK, maxK, qMax) > 0 && hi < 1e15 {
		lo = hi
		hi *= 4.0
	}
	for iter := 0; iter < 40; iter++ {
		mid := 0.5 * (lo + hi)
		if hllPoissonScore(mid, &counts, minK, maxK, qMax) > 0 {
			lo = mid
		} else {
			hi = mid
		}
	}
	return mf * 0.5 * (lo + hi)
}

// Estimate returns the rounded distinct cardinality estimate.
func (h *HLLSketch) Estimate() uint64 {
	est := h.EstimateFloat()
	if est <= 0 {
		return 0
	}
	return uint64(math.Round(est))
}

const ddSketchMinPositive = 1e-300
const ddSketchMaxBins = 8192

type ddStore struct {
	counts []int64
	offset int
	total  int64
}

func (s *ddStore) add(idx int, delta int64) {
	if delta <= 0 {
		return
	}
	if len(s.counts) == 0 {
		s.counts = make([]int64, 64)
		s.offset = idx - 32
	}
	if idx < s.offset {
		newOffset := idx - 16
		needLen := (s.offset + len(s.counts)) - newOffset
		if needLen > ddSketchMaxBins {
			// Collapse lowest bins into the bottom bin to stay bounded while preserving upper-tail accuracy.
			s.counts[0] += delta
			s.total += delta
			return
		}
		grown := make([]int64, needLen)
		copy(grown[s.offset-newOffset:], s.counts)
		s.counts = grown
		s.offset = newOffset
	} else if idx >= s.offset+len(s.counts) {
		needLen := idx - s.offset + 16
		if needLen > ddSketchMaxBins {
			// Shift window upward by collapsing oldest low bins into bin 0.
			shift := needLen - ddSketchMaxBins
			collapsed := int64(0)
			for i := 0; i < shift && i < len(s.counts); i++ {
				collapsed += s.counts[i]
			}
			grown := make([]int64, ddSketchMaxBins)
			if shift < len(s.counts) {
				copy(grown, s.counts[shift:])
			}
			grown[0] += collapsed
			s.counts = grown
			s.offset += shift
		} else {
			grown := make([]int64, needLen)
			copy(grown, s.counts)
			s.counts = grown
		}
	}
	s.counts[idx-s.offset] += delta
	s.total += delta
}

// DDSketch is a mergeable logarithmic-bucket quantile sketch (Masson, Rim & Lee, VLDB 2019)
// guaranteeing worst-case relative error <= alpha across P50, P95, P99, and arbitrary quantiles.
type DDSketch struct {
	alpha     float64
	gamma     float64
	logGamma  float64
	pos       ddStore
	neg       ddStore
	zeroCount int64
	count     int64
	minVal    float64
	maxVal    float64
	sumVal    float64
}

// NewDDSketch creates a DDSketch with target relative accuracy alpha in (0, 1) (default 0.01).
func NewDDSketch(relativeAccuracy float64) *DDSketch {
	if relativeAccuracy <= 0 || relativeAccuracy >= 1 || math.IsNaN(relativeAccuracy) {
		relativeAccuracy = 0.01
	}
	gamma := (1.0 + relativeAccuracy) / (1.0 - relativeAccuracy)
	logGamma := math.Log1p(relativeAccuracy) - math.Log1p(-relativeAccuracy)
	return &DDSketch{
		alpha:    relativeAccuracy,
		gamma:    gamma,
		logGamma: logGamma,
		minVal:   math.Inf(1),
		maxVal:   math.Inf(-1),
	}
}

// RelativeAccuracy returns the configured relative error bound alpha.
func (d *DDSketch) RelativeAccuracy() float64 {
	if d == nil {
		return 0
	}
	return d.alpha
}

// Count returns the total number of non-NaN observations added to the sketch.
func (d *DDSketch) Count() int64 {
	if d == nil {
		return 0
	}
	return d.count
}

// Min returns the exact minimum observed value (or 0 if empty).
func (d *DDSketch) Min() float64 {
	if d == nil || d.count == 0 {
		return 0
	}
	return d.minVal
}

// Max returns the exact maximum observed value (or 0 if empty).
func (d *DDSketch) Max() float64 {
	if d == nil || d.count == 0 {
		return 0
	}
	return d.maxVal
}

// Sum returns the exact sum of observed values.
func (d *DDSketch) Sum() float64 {
	if d == nil {
		return 0
	}
	return d.sumVal
}

func (d *DDSketch) bucketIndex(absVal float64) int {
	return int(math.Ceil(math.Log(absVal) / d.logGamma))
}

func (d *DDSketch) bucketRepresentative(idx int) float64 {
	return (2.0 * math.Exp(float64(idx)*d.logGamma)) / (d.gamma + 1.0)
}

// Add inserts observation v into the DDSketch.
func (d *DDSketch) Add(v float64) {
	if d == nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return
	}
	d.count++
	d.sumVal += v
	if v < d.minVal {
		d.minVal = v
	}
	if v > d.maxVal {
		d.maxVal = v
	}
	if v > ddSketchMinPositive {
		d.pos.add(d.bucketIndex(v), 1)
	} else if v < -ddSketchMinPositive {
		d.neg.add(d.bucketIndex(-v), 1)
	} else {
		d.zeroCount++
	}
}

// Merge combines another DDSketch with identical relativeAccuracy into d in O(bins) time.
func (d *DDSketch) Merge(other *DDSketch) error {
	if d == nil || other == nil || other.count == 0 {
		return nil
	}
	if math.Abs(d.alpha-other.alpha) > 1e-12 {
		return fmt.Errorf("%w: DDSketch alpha %.6g != %.6g", ErrSketchIncompatible, d.alpha, other.alpha)
	}
	for i, c := range other.pos.counts {
		if c > 0 {
			d.pos.add(other.pos.offset+i, c)
		}
	}
	for i, c := range other.neg.counts {
		if c > 0 {
			d.neg.add(other.neg.offset+i, c)
		}
	}
	d.zeroCount += other.zeroCount
	d.count += other.count
	d.sumVal += other.sumVal
	if other.minVal < d.minVal {
		d.minVal = other.minVal
	}
	if other.maxVal > d.maxVal {
		d.maxVal = other.maxVal
	}
	return nil
}

// Quantile returns the estimated q-quantile (q in [0, 1]) with worst-case relative error <= alpha.
func (d *DDSketch) Quantile(q float64) float64 {
	if d == nil || d.count == 0 || math.IsNaN(q) {
		return 0
	}
	if q <= 0 {
		return d.minVal
	}
	if q >= 1 {
		return d.maxVal
	}

	// 0-based target order-statistic rank in [0, count - 1].
	rank := int64(math.Floor(q * float64(d.count-1)))
	if rank < d.neg.total {
		// Negative values: larger magnitude index = more negative (smaller value), so traverse high-to-low.
		acc := int64(0)
		for i := len(d.neg.counts) - 1; i >= 0; i-- {
			acc += d.neg.counts[i]
			if acc > rank {
				return -d.bucketRepresentative(d.neg.offset + i)
			}
		}
	}
	rank -= d.neg.total
	if rank < d.zeroCount {
		return 0
	}
	rank -= d.zeroCount

	acc := int64(0)
	for i, c := range d.pos.counts {
		acc += c
		if acc > rank {
			return d.bucketRepresentative(d.pos.offset + i)
		}
	}
	return d.maxVal
}

// ============================================================================
// 3. Late-Materialized Selection-Vector Scan
// ============================================================================

// SelectionVector maintains a tight array of active uint32 row indices during lazy predicate evaluation.
type SelectionVector struct {
	Indices     []uint32
	AllSelected bool
	TotalRows   int
}

// NewSelectionVector creates a lazy SelectionVector covering [0, rowCount) without eagerly
// populating index memory until the first selective filter runs.
func NewSelectionVector(rowCount int) *SelectionVector {
	if rowCount < 0 {
		rowCount = 0
	}
	return &SelectionVector{
		AllSelected: true,
		TotalRows:   rowCount,
	}
}

// Len returns the number of surviving rows in the selection vector.
func (sv *SelectionVector) Len() int {
	if sv == nil {
		return 0
	}
	if sv.AllSelected {
		return sv.TotalRows
	}
	return len(sv.Indices)
}

// At returns the row index at logical position pos in [0, sv.Len()).
func (sv *SelectionVector) At(pos int) int {
	if sv.AllSelected {
		return pos
	}
	return int(sv.Indices[pos])
}

// Reset restores the selection vector to cover [0, rowCount) lazily, reusing allocated capacity.
func (sv *SelectionVector) Reset(rowCount int) {
	if sv == nil {
		return
	}
	sv.Indices = sv.Indices[:0]
	sv.AllSelected = true
	sv.TotalRows = rowCount
}

// LateMaterializedScanResult summarizes lazy conjunctive predicate evaluation and payload projection.
type LateMaterializedScanResult struct {
	InputRows                int              `json:"input_rows"`
	SelectedRows             int              `json:"selected_rows"`
	PredicateCellsEvaluated  int              `json:"predicate_cells_evaluated"`
	PayloadCellsMaterialized int              `json:"payload_cells_materialized"`
	Selection                *SelectionVector `json:"-"`
	Rows                     []Row            `json:"rows"`
}

func filterAllSelectedInto(cv *ColumnVector, totalRows int, op string, pNum float64, pIsNum bool, pStr string, dst []uint32) []uint32 {
	if pIsNum {
		isNum := cv.IsNumeric
		floats := cv.Floats
		switch op {
		case "=":
			for idx := 0; idx < totalRows; idx++ {
				if isNum[idx] && floats[idx] == pNum {
					dst = append(dst, uint32(idx))
				}
			}
		case "!=":
			for idx := 0; idx < totalRows; idx++ {
				if (isNum[idx] && floats[idx] != pNum) || (!isNum[idx] && cv.Strings[idx] != pStr) {
					dst = append(dst, uint32(idx))
				}
			}
		case ">":
			for idx := 0; idx < totalRows; idx++ {
				if isNum[idx] && floats[idx] > pNum {
					dst = append(dst, uint32(idx))
				}
			}
		case ">=":
			for idx := 0; idx < totalRows; idx++ {
				if isNum[idx] && floats[idx] >= pNum {
					dst = append(dst, uint32(idx))
				}
			}
		case "<":
			for idx := 0; idx < totalRows; idx++ {
				if isNum[idx] && floats[idx] < pNum {
					dst = append(dst, uint32(idx))
				}
			}
		case "<=":
			for idx := 0; idx < totalRows; idx++ {
				if isNum[idx] && floats[idx] <= pNum {
					dst = append(dst, uint32(idx))
				}
			}
		}
		return dst
	}

	strs := cv.Strings
	switch op {
	case "=":
		for idx := 0; idx < totalRows; idx++ {
			if strs[idx] == pStr {
				dst = append(dst, uint32(idx))
			}
		}
	case "!=":
		for idx := 0; idx < totalRows; idx++ {
			if strs[idx] != pStr {
				dst = append(dst, uint32(idx))
			}
		}
	case ">":
		for idx := 0; idx < totalRows; idx++ {
			if strs[idx] > pStr {
				dst = append(dst, uint32(idx))
			}
		}
	case ">=":
		for idx := 0; idx < totalRows; idx++ {
			if strs[idx] >= pStr {
				dst = append(dst, uint32(idx))
			}
		}
	case "<":
		for idx := 0; idx < totalRows; idx++ {
			if strs[idx] < pStr {
				dst = append(dst, uint32(idx))
			}
		}
	case "<=":
		for idx := 0; idx < totalRows; idx++ {
			if strs[idx] <= pStr {
				dst = append(dst, uint32(idx))
			}
		}
	}
	return dst
}

func filterSelectionInPlace(cv *ColumnVector, indices []uint32, op string, pNum float64, pIsNum bool, pStr string) []uint32 {
	w := 0
	if pIsNum {
		isNum := cv.IsNumeric
		floats := cv.Floats
		switch op {
		case "=":
			for _, raw := range indices {
				if isNum[raw] && floats[raw] == pNum {
					indices[w] = raw
					w++
				}
			}
		case "!=":
			for _, raw := range indices {
				if (isNum[raw] && floats[raw] != pNum) || (!isNum[raw] && cv.Strings[raw] != pStr) {
					indices[w] = raw
					w++
				}
			}
		case ">":
			for _, raw := range indices {
				if isNum[raw] && floats[raw] > pNum {
					indices[w] = raw
					w++
				}
			}
		case ">=":
			for _, raw := range indices {
				if isNum[raw] && floats[raw] >= pNum {
					indices[w] = raw
					w++
				}
			}
		case "<":
			for _, raw := range indices {
				if isNum[raw] && floats[raw] < pNum {
					indices[w] = raw
					w++
				}
			}
		case "<=":
			for _, raw := range indices {
				if isNum[raw] && floats[raw] <= pNum {
					indices[w] = raw
					w++
				}
			}
		}
		return indices[:w]
	}

	strs := cv.Strings
	switch op {
	case "=":
		for _, raw := range indices {
			if strs[raw] == pStr {
				indices[w] = raw
				w++
			}
		}
	case "!=":
		for _, raw := range indices {
			if strs[raw] != pStr {
				indices[w] = raw
				w++
			}
		}
	case ">":
		for _, raw := range indices {
			if strs[raw] > pStr {
				indices[w] = raw
				w++
			}
		}
	case ">=":
		for _, raw := range indices {
			if strs[raw] >= pStr {
				indices[w] = raw
				w++
			}
		}
	case "<":
		for _, raw := range indices {
			if strs[raw] < pStr {
				indices[w] = raw
				w++
			}
		}
	case "<=":
		for _, raw := range indices {
			if strs[raw] <= pStr {
				indices[w] = raw
				w++
			}
		}
	}
	return indices[:w]
}

// FilterVectorBatchLateMaterialized evaluates conjunctive predicates lazily via a tight SelectionVector
// (short-circuiting and rewriting surviving uint32 indices in place without touching rejected rows on
// subsequent columns) and materializes ONLY the projected payload columns for surviving rows.
func FilterVectorBatchLateMaterialized(
	vb *VectorBatch,
	preds []Predicate,
	projectColumns []string,
) LateMaterializedScanResult {
	if vb == nil || vb.RowCount == 0 {
		return LateMaterializedScanResult{
			Selection: NewSelectionVector(0),
		}
	}

	sv := NewSelectionVector(vb.RowCount)
	// Respect pre-filtered vb.Selection if caller already narrowed vb.Selection below vb.RowCount.
	if len(vb.Selection) < vb.RowCount {
		sv.AllSelected = false
		sv.Indices = make([]uint32, len(vb.Selection))
		for i, idx := range vb.Selection {
			sv.Indices[i] = uint32(idx)
		}
	}

	cellsEvaluated := 0
	for _, p := range preds {
		if sv.Len() == 0 {
			break
		}
		cv, ok := vb.Columns[p.Column]
		if !ok {
			sv.AllSelected = false
			sv.Indices = sv.Indices[:0]
			break
		}
		pNum, pIsNum := toFloat(p.Value)
		var pStr string
		if s, isStr := p.Value.(string); isStr {
			pStr = s
		} else {
			pStr = fmt.Sprintf("%v", p.Value)
		}

		if sv.AllSelected {
			cellsEvaluated += sv.TotalRows
			initCap := sv.TotalRows / 8
			if initCap < 16 {
				initCap = 16
			}
			matched := make([]uint32, 0, initCap)
			matched = filterAllSelectedInto(cv, sv.TotalRows, p.Op, pNum, pIsNum, pStr, matched)
			sv.AllSelected = false
			sv.Indices = matched
		} else {
			cellsEvaluated += len(sv.Indices)
			sv.Indices = filterSelectionInPlace(cv, sv.Indices, p.Op, pNum, pIsNum, pStr)
		}
	}

	// Resolve projected column pointers once before materializing surviving rows.
	var projNames []string
	if len(projectColumns) > 0 {
		projNames = projectColumns
	} else {
		projNames = make([]string, 0, len(vb.Columns))
		for col := range vb.Columns {
			projNames = append(projNames, col)
		}
		sort.Strings(projNames)
	}
	projVecs := make([]*ColumnVector, 0, len(projNames))
	resolvedNames := make([]string, 0, len(projNames))
	for _, col := range projNames {
		if cv, exists := vb.Columns[col]; exists {
			projVecs = append(projVecs, cv)
			resolvedNames = append(resolvedNames, col)
		}
	}

	surviving := sv.Len()
	outRows := make([]Row, surviving)
	for pos := 0; pos < surviving; pos++ {
		rowIdx := sv.At(pos)
		r := make(Row, len(projVecs))
		for cIdx, cv := range projVecs {
			col := resolvedNames[cIdx]
			if cv.IsNumeric[rowIdx] {
				r[col] = cv.Floats[rowIdx]
			} else {
				r[col] = cv.Strings[rowIdx]
			}
		}
		outRows[pos] = r
	}

	return LateMaterializedScanResult{
		InputRows:                vb.RowCount,
		SelectedRows:             surviving,
		PredicateCellsEvaluated:  cellsEvaluated,
		PayloadCellsMaterialized: surviving * len(projVecs),
		Selection:                sv,
		Rows:                     outRows,
	}
}
