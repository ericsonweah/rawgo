package vector

import (
	"errors"
	"math"
)

var (
	// ErrInvalidDimension is returned when a vector's length is 0 or mismatches the index dimension.
	ErrInvalidDimension = errors.New("vector: invalid or mismatched vector dimension")
	// ErrEmptyRecordID is returned when a Record ID is empty.
	ErrEmptyRecordID = errors.New("vector: record ID must not be empty")
	// ErrCorruptWAL is returned when an interior WAL frame fails CRC32 verification.
	ErrCorruptWAL = errors.New("vector: corrupt interior WAL frame")
	// ErrIndexClosed is returned when operations are invoked on a closed Index.
	ErrIndexClosed = errors.New("vector: index is closed")
)

// Metric defines the similarity/distance metric used by an Index.
type Metric string

const (
	MetricCosine      Metric = "cosine"
	MetricDotProduct  Metric = "dot"
	MetricEuclideanL2 Metric = "l2"
)

// NormalizeL2 returns a unit-length copy of vec.
func NormalizeL2(vec []float32) []float32 {
	out := make([]float32, len(vec))
	var sum float64
	for _, v := range vec {
		sum += float64(v) * float64(v)
	}
	norm := math.Sqrt(sum)
	if norm == 0 || math.IsNaN(norm) || math.IsInf(norm, 0) {
		copy(out, vec)
		return out
	}
	inv := float32(1.0 / norm)
	for i, v := range vec {
		out[i] = v * inv
	}
	return out
}

// DotProduct computes the inner product of two equal-length float32 slices.
func DotProduct(a, b []float32) float32 {
	var sum float32
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		sum += a[i] * b[i]
	}
	return sum
}

// CosineSimilarity computes the cosine similarity in [-1, 1] between a and b.
func CosineSimilarity(a, b []float32) float32 {
	var dot, normA, normB float64
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		va := float64(a[i])
		vb := float64(b[i])
		dot += va * vb
		normA += va * va
		normB += vb * vb
	}
	denom := math.Sqrt(normA * normB)
	if denom == 0 {
		return 0
	}
	return float32(dot / denom)
}

// SquaredL2 computes the squared Euclidean distance between a and b.
func SquaredL2(a, b []float32) float32 {
	var sum float32
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		d := a[i] - b[i]
		sum += d * d
	}
	return sum
}

// ComputeSimilarity returns a higher-is-better similarity score for the chosen Metric.
// For MetricEuclideanL2, similarity is mapped as 1 / (1 + sqrt(SquaredL2(a, b))).
func ComputeSimilarity(metric Metric, a, b []float32) float32 {
	switch metric {
	case MetricDotProduct:
		return DotProduct(a, b)
	case MetricEuclideanL2:
		dist := float32(math.Sqrt(float64(SquaredL2(a, b))))
		return 1.0 / (1.0 + dist)
	default:
		return CosineSimilarity(a, b)
	}
}

// QuantizedSQ8 stores a scalar-quantized int8 representation of a float32 vector (4x memory reduction).
type QuantizedSQ8 struct {
	Min   float32 `json:"min"`
	Scale float32 `json:"scale"`
	Codes []int8  `json:"codes"`
}

// QuantizeSQ8 compresses a float32 vector into 8-bit signed integers with linear min/max scaling.
func QuantizeSQ8(vec []float32) QuantizedSQ8 {
	if len(vec) == 0 {
		return QuantizedSQ8{}
	}
	minVal := vec[0]
	maxVal := vec[0]
	for _, v := range vec[1:] {
		if v < minVal {
			minVal = v
		}
		if v > maxVal {
			maxVal = v
		}
	}
	span := maxVal - minVal
	var scale float32
	if span > 1e-9 {
		scale = span / 254.0
	} else {
		scale = 1.0
	}
	codes := make([]int8, len(vec))
	for i, v := range vec {
		if span <= 1e-9 {
			codes[i] = 0
			continue
		}
		norm := (v - minVal) / scale // 0..254
		q := int(math.Round(float64(norm))) - 127
		if q < -127 {
			q = -127
		} else if q > 127 {
			q = 127
		}
		codes[i] = int8(q)
	}
	return QuantizedSQ8{
		Min:   minVal,
		Scale: scale,
		Codes: codes,
	}
}

// Dequantize reconstructs the approximate float32 vector from QuantizedSQ8.
func (q QuantizedSQ8) Dequantize() []float32 {
	out := make([]float32, len(q.Codes))
	for i, c := range q.Codes {
		out[i] = q.Min + float32(int(c)+127)*q.Scale
	}
	return out
}

// ComputeSimilaritySQ8 computes the similarity between a float32 query vector and a scalar-quantized
// QuantizedSQ8 vector directly in registers with zero heap allocations (0 B/op, 0 allocs/op).
func ComputeSimilaritySQ8(metric Metric, query []float32, q *QuantizedSQ8) float32 {
	if q == nil {
		return 0
	}
	codes := q.Codes
	n := len(query)
	if len(codes) < n {
		n = len(codes)
	}
	if n == 0 {
		return 0
	}
	minVal := q.Min
	scale := q.Scale

	switch metric {
	case MetricDotProduct:
		var sum float32
		for i := 0; i < n; i++ {
			vi := minVal + float32(int(codes[i])+127)*scale
			sum += query[i] * vi
		}
		return sum

	case MetricEuclideanL2:
		var sum float32
		for i := 0; i < n; i++ {
			vi := minVal + float32(int(codes[i])+127)*scale
			d := query[i] - vi
			sum += d * d
		}
		dist := float32(math.Sqrt(float64(sum)))
		return 1.0 / (1.0 + dist)

	default:
		var dot, normA, normB float64
		for i := 0; i < n; i++ {
			vi := minVal + float32(int(codes[i])+127)*scale
			va := float64(query[i])
			vb := float64(vi)
			dot += va * vb
			normA += va * va
			normB += vb * vb
		}
		denom := math.Sqrt(normA * normB)
		if denom == 0 {
			return 0
		}
		return float32(dot / denom)
	}
}
