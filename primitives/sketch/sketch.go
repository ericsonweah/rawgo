package sketch

import (
	"errors"
	"math"
	"math/bits"
	"sort"
	"sync"
)

var (
	ErrPrecisionMismatch = errors.New("sketch: incompatible sketch dimensions for merge")
)

func hash64WithSeed(s string, seed uint64) uint64 {
	h := uint64(14695981039346656037) ^ seed
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	// SplitMix64 finalizer
	h ^= h >> 30
	h *= 0xbf58476d1ce4e5b9
	h ^= h >> 27
	h *= 0x94d049bb133111eb
	h ^= h >> 31
	return h
}

// HyperLogLog estimates distinct cardinality in O(2^p) bytes.
type HyperLogLog struct {
	mu        sync.RWMutex
	p         uint8
	m         uint32
	registers []uint8
}

// NewHyperLogLog creates a HyperLogLog++ sketch with precision p in [4, 16].
func NewHyperLogLog(p uint8) *HyperLogLog {
	if p < 4 {
		p = 4
	}
	if p > 16 {
		p = 16
	}
	m := uint32(1) << p
	return &HyperLogLog{
		p:         p,
		m:         m,
		registers: make([]uint8, m),
	}
}

// Add inserts an element into the HyperLogLog sketch.
func (h *HyperLogLog) Add(val string) {
	x := hash64WithSeed(val, 0x243f6a8885a308d3)
	idx := x >> (64 - h.p)
	w := (x << h.p) | (uint64(1) << (h.p - 1))
	rho := uint8(bits.LeadingZeros64(w) + 1)

	h.mu.Lock()
	if rho > h.registers[idx] {
		h.registers[idx] = rho
	}
	h.mu.Unlock()
}

// Count returns the estimated distinct cardinality.
func (h *HyperLogLog) Count() uint64 {
	h.mu.RLock()
	defer h.mu.RUnlock()

	m := float64(h.m)
	alpha := 0.7213 / (1.0 + 1.079/m)
	sum := 0.0
	zeros := 0
	for _, r := range h.registers {
		sum += math.Pow(2.0, -float64(r))
		if r == 0 {
			zeros++
		}
	}
	est := alpha * m * m / sum
	if est <= 2.5*m && zeros > 0 {
		// Small-range LinearCounting correction
		est = m * math.Log(m/float64(zeros))
	}
	return uint64(math.Round(est))
}

// Merge combines another HyperLogLog of identical precision into h.
func (h *HyperLogLog) Merge(other *HyperLogLog) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	other.mu.RLock()
	defer other.mu.RUnlock()
	if h.p != other.p {
		return ErrPrecisionMismatch
	}
	for i, r := range other.registers {
		if r > h.registers[i] {
			h.registers[i] = r
		}
	}
	return nil
}

// CountMinSketch estimates item frequencies using Conservative Update to reduce overestimation.
type CountMinSketch struct {
	mu    sync.RWMutex
	depth int
	width int
	table [][]uint64
}

// NewCountMinSketch creates a d x w Count-Min Sketch.
func NewCountMinSketch(depth, width int) *CountMinSketch {
	if depth <= 0 {
		depth = 4
	}
	if width <= 0 {
		width = 1024
	}
	table := make([][]uint64, depth)
	for i := range table {
		table[i] = make([]uint64, width)
	}
	return &CountMinSketch{
		depth: depth,
		width: width,
		table: table,
	}
}

// Add increments key's frequency by delta using Conservative Update.
func (c *CountMinSketch) Add(key string, delta uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()

	indices := make([]int, c.depth)
	minVal := uint64(math.MaxUint64)
	for d := 0; d < c.depth; d++ {
		col := int(hash64WithSeed(key, uint64(d+1)*0x9e3779b97f4a7c15) % uint64(c.width))
		indices[d] = col
		if c.table[d][col] < minVal {
			minVal = c.table[d][col]
		}
	}
	target := minVal + delta
	for d := 0; d < c.depth; d++ {
		col := indices[d]
		if c.table[d][col] < target {
			c.table[d][col] = target
		}
	}
}

// Estimate returns the point frequency estimate for key.
func (c *CountMinSketch) Estimate(key string) uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	minVal := uint64(math.MaxUint64)
	for d := 0; d < c.depth; d++ {
		col := int(hash64WithSeed(key, uint64(d+1)*0x9e3779b97f4a7c15) % uint64(c.width))
		if c.table[d][col] < minVal {
			minVal = c.table[d][col]
		}
	}
	return minVal
}

const cuckooBucketSlots = 4
const cuckooMaxKicks = 500

// CuckooFilter is a compact probabilistic set supporting Insert, Lookup, and Delete.
type CuckooFilter struct {
	mu         sync.RWMutex
	numBuckets uint64
	buckets    [][cuckooBucketSlots]uint16
	count      int
}

// NewCuckooFilter creates a CuckooFilter with a power-of-two bucket count.
func NewCuckooFilter(capacity int) *CuckooFilter {
	if capacity < 64 {
		capacity = 64
	}
	b := uint64(1)
	for b*cuckooBucketSlots < uint64(capacity) {
		b <<= 1
	}
	return &CuckooFilter{
		numBuckets: b,
		buckets:    make([][cuckooBucketSlots]uint16, b),
	}
}

func (cf *CuckooFilter) indexAndFP(item string) (uint64, uint64, uint16) {
	h := hash64WithSeed(item, 0x517cc1b727220a95)
	fp := uint16(h & 0xFFFF)
	if fp == 0 {
		fp = 1
	}
	i1 := (h >> 16) & (cf.numBuckets - 1)
	fpHash := uint64(fp) * 0x9e3779b97f4a7c15
	i2 := (i1 ^ (fpHash >> 16)) & (cf.numBuckets - 1)
	return i1, i2, fp
}

// Insert adds item to the CuckooFilter.
func (cf *CuckooFilter) Insert(item string) bool {
	cf.mu.Lock()
	defer cf.mu.Unlock()

	i1, i2, fp := cf.indexAndFP(item)
	for s := 0; s < cuckooBucketSlots; s++ {
		if cf.buckets[i1][s] == 0 {
			cf.buckets[i1][s] = fp
			cf.count++
			return true
		}
	}
	for s := 0; s < cuckooBucketSlots; s++ {
		if cf.buckets[i2][s] == 0 {
			cf.buckets[i2][s] = fp
			cf.count++
			return true
		}
	}

	idx := i1
	for n := 0; n < cuckooMaxKicks; n++ {
		slot := n % cuckooBucketSlots
		evicted := cf.buckets[idx][slot]
		cf.buckets[idx][slot] = fp
		fp = evicted
		fpHash := uint64(fp) * 0x9e3779b97f4a7c15
		idx = (idx ^ (fpHash >> 16)) & (cf.numBuckets - 1)
		for s := 0; s < cuckooBucketSlots; s++ {
			if cf.buckets[idx][s] == 0 {
				cf.buckets[idx][s] = fp
				cf.count++
				return true
			}
		}
	}
	return false
}

// Lookup tests whether item is in the CuckooFilter.
func (cf *CuckooFilter) Lookup(item string) bool {
	cf.mu.RLock()
	defer cf.mu.RUnlock()
	i1, i2, fp := cf.indexAndFP(item)
	for s := 0; s < cuckooBucketSlots; s++ {
		if cf.buckets[i1][s] == fp || cf.buckets[i2][s] == fp {
			return true
		}
	}
	return false
}

// Delete removes one occurrence of item's fingerprint from the CuckooFilter.
func (cf *CuckooFilter) Delete(item string) bool {
	cf.mu.Lock()
	defer cf.mu.Unlock()
	i1, i2, fp := cf.indexAndFP(item)
	for s := 0; s < cuckooBucketSlots; s++ {
		if cf.buckets[i1][s] == fp {
			cf.buckets[i1][s] = 0
			cf.count--
			return true
		}
		if cf.buckets[i2][s] == fp {
			cf.buckets[i2][s] = 0
			cf.count--
			return true
		}
	}
	return false
}

// Centroid represents a weighted cluster in a streaming TDigest.
type Centroid struct {
	Mean   float64 `json:"mean"`
	Weight float64 `json:"weight"`
}

// TDigest computes accurate online quantiles (e.g., P50, P95, P99) over streaming float64 values.
type TDigest struct {
	mu          sync.RWMutex
	compression float64
	centroids   []Centroid
	totalWeight float64
	minVal      float64
	maxVal      float64
}

// NewTDigest creates a streaming TDigest with the given compression parameter (default 100).
func NewTDigest(compression float64) *TDigest {
	if compression <= 10 {
		compression = 100
	}
	return &TDigest{
		compression: compression,
		minVal:      math.Inf(1),
		maxVal:      math.Inf(-1),
	}
}

// Add inserts sample x with weight w into the t-Digest and compresses centroids when needed.
func (td *TDigest) Add(x, w float64) {
	if w <= 0 || math.IsNaN(x) {
		return
	}
	td.mu.Lock()
	defer td.mu.Unlock()
	if x < td.minVal {
		td.minVal = x
	}
	if x > td.maxVal {
		td.maxVal = x
	}
	td.centroids = append(td.centroids, Centroid{Mean: x, Weight: w})
	td.totalWeight += w
	if float64(len(td.centroids)) > 4*td.compression {
		td.compressLocked()
	}
}

func (td *TDigest) compressLocked() {
	if len(td.centroids) <= 1 {
		return
	}
	sort.Slice(td.centroids, func(i, j int) bool { return td.centroids[i].Mean < td.centroids[j].Mean })
	merged := []Centroid{td.centroids[0]}
	cumWeight := td.centroids[0].Weight

	for _, c := range td.centroids[1:] {
		q := (cumWeight + c.Weight/2.0) / td.totalWeight
		maxClusterWeight := (4.0 * td.totalWeight * q * (1.0 - q)) / td.compression
		if maxClusterWeight < 1.0 {
			maxClusterWeight = 1.0
		}
		last := &merged[len(merged)-1]
		if last.Weight+c.Weight <= maxClusterWeight {
			newWeight := last.Weight + c.Weight
			last.Mean = (last.Mean*last.Weight + c.Mean*c.Weight) / newWeight
			last.Weight = newWeight
		} else {
			merged = append(merged, c)
		}
		cumWeight += c.Weight
	}
	td.centroids = merged
}

// Quantile estimates the value at quantile q in [0, 1].
func (td *TDigest) Quantile(q float64) float64 {
	td.mu.Lock()
	td.compressLocked()
	defer td.mu.Unlock()

	if len(td.centroids) == 0 {
		return 0
	}
	if q <= 0 {
		return td.minVal
	}
	if q >= 1 {
		return td.maxVal
	}
	target := q * td.totalWeight
	cum := 0.0
	for i, c := range td.centroids {
		mid := cum + c.Weight/2.0
		if target <= mid {
			if i == 0 {
				return c.Mean
			}
			prev := td.centroids[i-1]
			prevMid := cum - prev.Weight/2.0
			frac := (target - prevMid) / (mid - prevMid)
			return prev.Mean + frac*(c.Mean-prev.Mean)
		}
		cum += c.Weight
	}
	return td.centroids[len(td.centroids)-1].Mean
}
