package helpers

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

// OrderedNumber constrains generic numeric helpers to standard integer and floating-point types.
type OrderedNumber interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 |
		~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr |
		~float32 | ~float64
}

var (
	// ErrIntegerOverflow is returned when a checked integer arithmetic operation overflows int64 bounds.
	ErrIntegerOverflow = errors.New("helpers: integer overflow")
	// ErrDivisionByZero is returned when dividing by zero in checked arithmetic.
	ErrDivisionByZero = errors.New("helpers: division by zero")
	// ErrEmptySlice is returned when statistical functions require at least one element.
	ErrEmptySlice = errors.New("helpers: empty slice")
	// ErrInvalidPercentile is returned when a requested percentile is outside [0, 100].
	ErrInvalidPercentile = errors.New("helpers: percentile must be between 0 and 100")
)

// Clamp restricts v to the inclusive range [minVal, maxVal].
// If minVal > maxVal, the bounds are swapped automatically.
func Clamp[T OrderedNumber](v, minVal, maxVal T) T {
	if minVal > maxVal {
		minVal, maxVal = maxVal, minVal
	}
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}

// InRange reports whether v lies within the inclusive range [minVal, maxVal].
func InRange[T OrderedNumber](v, minVal, maxVal T) bool {
	if minVal > maxVal {
		minVal, maxVal = maxVal, minVal
	}
	return v >= minVal && v <= maxVal
}

// Lerp performs linear interpolation between a and b by t.
func Lerp(a, b, t float64) float64 {
	return a + t*(b-a)
}

// InverseLerp returns the normalized position of v within [a, b], or 0 if a == b.
func InverseLerp(a, b, v float64) float64 {
	if a == b {
		return 0
	}
	return (v - a) / (b - a)
}

// Remap maps v from the input range [inMin, inMax] to the output range [outMin, outMax].
func Remap(v, inMin, inMax, outMin, outMax float64) float64 {
	return Lerp(outMin, outMax, InverseLerp(inMin, inMax, v))
}

// ApproxEqual reports whether a and b are within epsilon of each other (handling NaN and Inf safely).
func ApproxEqual(a, b, epsilon float64) bool {
	if math.IsNaN(a) || math.IsNaN(b) {
		return false
	}
	if math.IsInf(a, 0) || math.IsInf(b, 0) {
		return a == b
	}
	if epsilon < 0 {
		epsilon = -epsilon
	}
	return math.Abs(a-b) <= epsilon
}

// RoundToPlaces rounds v to the specified number of decimal places using half-away-from-zero rounding.
func RoundToPlaces(v float64, decimals int) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return v
	}
	if decimals <= 0 {
		return math.Round(v)
	}
	if decimals > 15 {
		decimals = 15
	}
	pow := math.Pow10(decimals)
	return math.Round(v*pow) / pow
}

// CheckedAddInt64 returns a + b or ErrIntegerOverflow if the sum overflows int64.
func CheckedAddInt64(a, b int64) (int64, error) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, ErrIntegerOverflow
	}
	return a + b, nil
}

// CheckedSubInt64 returns a - b or ErrIntegerOverflow if the difference overflows int64.
func CheckedSubInt64(a, b int64) (int64, error) {
	if (b < 0 && a > math.MaxInt64+b) || (b > 0 && a < math.MinInt64+b) {
		return 0, ErrIntegerOverflow
	}
	return a - b, nil
}

// CheckedMulInt64 returns a * b or ErrIntegerOverflow if the product overflows int64.
func CheckedMulInt64(a, b int64) (int64, error) {
	if a == 0 || b == 0 {
		return 0, nil
	}
	if (a == -1 && b == math.MinInt64) || (b == -1 && a == math.MinInt64) {
		return 0, ErrIntegerOverflow
	}
	res := a * b
	if res/b != a {
		return 0, ErrIntegerOverflow
	}
	return res, nil
}

// CheckedDivInt64 returns a / b or ErrDivisionByZero / ErrIntegerOverflow (for MinInt64 / -1).
func CheckedDivInt64(a, b int64) (int64, error) {
	if b == 0 {
		return 0, ErrDivisionByZero
	}
	if a == math.MinInt64 && b == -1 {
		return 0, ErrIntegerOverflow
	}
	return a / b, nil
}

// StatsSummary holds descriptive statistics for a numeric dataset.
type StatsSummary struct {
	Count    int     `json:"count"`
	Sum      float64 `json:"sum"`
	Min      float64 `json:"min"`
	Max      float64 `json:"max"`
	Mean     float64 `json:"mean"`
	Variance float64 `json:"variance"`
	StdDev   float64 `json:"std_dev"`
	Median   float64 `json:"median"`
	P90      float64 `json:"p90"`
	P95      float64 `json:"p95"`
	P99      float64 `json:"p99"`
}

// Sum returns the sum of all elements in values.
func Sum[T OrderedNumber](values []T) T {
	var total T
	for _, v := range values {
		total += v
	}
	return total
}

// Mean returns the arithmetic mean of values.
func Mean[T OrderedNumber](values []T) (float64, error) {
	if len(values) == 0 {
		return 0, ErrEmptySlice
	}
	var sum float64
	for _, v := range values {
		sum += float64(v)
	}
	return sum / float64(len(values)), nil
}

// SummarizeNumbers computes a full StatsSummary using Welford's online algorithm for
// numerically stable population variance/standard deviation and linear interpolation for percentiles.
func SummarizeNumbers[T OrderedNumber](values []T) (StatsSummary, error) {
	n := len(values)
	if n == 0 {
		return StatsSummary{}, ErrEmptySlice
	}
	sorted := make([]float64, n)
	var sum, mean, m2 float64
	for i, raw := range values {
		x := float64(raw)
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return StatsSummary{}, errors.New("helpers: NaN or Inf in SummarizeNumbers")
		}
		sorted[i] = x
		sum += x
		delta := x - mean
		mean += delta / float64(i+1)
		delta2 := x - mean
		m2 += delta * delta2
	}
	slices.SortFunc(sorted, cmp.Compare[float64])
	variance := m2 / float64(n)
	return StatsSummary{
		Count:    n,
		Sum:      sum,
		Min:      sorted[0],
		Max:      sorted[n-1],
		Mean:     mean,
		Variance: variance,
		StdDev:   math.Sqrt(variance),
		Median:   percentileSorted(sorted, 50),
		P90:      percentileSorted(sorted, 90),
		P95:      percentileSorted(sorted, 95),
		P99:      percentileSorted(sorted, 99),
	}, nil
}

// Percentile computes the p-th percentile (0 <= p <= 100) of values using linear interpolation.
func Percentile[T OrderedNumber](values []T, p float64) (float64, error) {
	if len(values) == 0 {
		return 0, ErrEmptySlice
	}
	if p < 0 || p > 100 || math.IsNaN(p) {
		return 0, ErrInvalidPercentile
	}
	sorted := make([]float64, len(values))
	for i, v := range values {
		sorted[i] = float64(v)
	}
	slices.SortFunc(sorted, cmp.Compare[float64])
	return percentileSorted(sorted, p), nil
}

func percentileSorted(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 1 {
		return sorted[0]
	}
	if p <= 0 {
		return sorted[0]
	}
	if p >= 100 {
		return sorted[n-1]
	}
	pos := (p / 100.0) * float64(n-1)
	lower := int(math.Floor(pos))
	upper := int(math.Ceil(pos))
	if lower == upper {
		return sorted[lower]
	}
	weight := pos - float64(lower)
	return sorted[lower]*(1.0-weight) + sorted[upper]*weight
}

// FormatThousands formats an int64 with the given thousands separator rune (e.g., ',' -> "1,234,567").
func FormatThousands(n int64, sep rune) string {
	if sep == 0 {
		sep = ','
	}
	raw := strconv.FormatInt(n, 10)
	neg := false
	if raw[0] == '-' {
		neg = true
		raw = raw[1:]
	}
	if len(raw) <= 3 {
		if neg {
			return "-" + raw
		}
		return raw
	}
	var b strings.Builder
	b.Grow(len(raw) + len(raw)/3 + 1)
	if neg {
		b.WriteByte('-')
	}
	rem := len(raw) % 3
	if rem > 0 {
		b.WriteString(raw[:rem])
		if len(raw) > rem {
			b.WriteRune(sep)
		}
	}
	for i := rem; i < len(raw); i += 3 {
		if i > rem {
			b.WriteRune(sep)
		}
		b.WriteString(raw[i : i+3])
	}
	return b.String()
}

// FormatBytesIEC formats a byte count using binary IEC units (KiB, MiB, GiB, TiB, PiB).
func FormatBytesIEC(b int64) string {
	neg := b < 0
	var u uint64
	if neg {
		if b == math.MinInt64 {
			u = uint64(math.MaxInt64) + 1
		} else {
			u = uint64(-b)
		}
	} else {
		u = uint64(b)
	}
	if u < 1024 {
		if neg {
			return "-" + strconv.FormatUint(u, 10) + " B"
		}
		return strconv.FormatUint(u, 10) + " B"
	}
	units := []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	val := float64(u)
	idx := -1
	for val >= 1024 && idx+1 < len(units) {
		val /= 1024
		idx++
	}
	prefix := ""
	if neg {
		prefix = "-"
	}
	return fmt.Sprintf("%s%.2f %s", prefix, val, units[idx])
}

// FormatPercentage formats a ratio (e.g., 0.875) as a percentage string (e.g., "87.5%").
func FormatPercentage(ratio float64, decimals int) string {
	if decimals < 0 {
		decimals = 0
	}
	return strconv.FormatFloat(ratio*100.0, 'f', decimals, 64) + "%"
}
