package analytics

import (
	"fmt"
	"math"
	"math/bits"
	"sort"
)

// Origin: RawGo Streaming Sketch Column Rollup (synchronized with primitives/sketch).
// Maintains standalone independence of primitives/analytics while providing HyperLogLog
// cardinality and quantile sketch summaries directly over analytics tables.

// TableSketchSummary reports approximate distinct cardinality and P50/P95/P99 quantiles for a column.
type TableSketchSummary struct {
	Table           string  `json:"table"`
	DistinctColumn  string  `json:"distinct_column"`
	ApproxDistinct  uint64  `json:"approx_distinct"`
	NumericColumn   string  `json:"numeric_column"`
	P50             float64 `json:"p50"`
	P95             float64 `json:"p95"`
	P99             float64 `json:"p99"`
}

// ComputeTableSketchSummary computes a 10-bit HyperLogLog distinct count on distinctCol and P50/P95/P99 quantiles on numericCol.
func (e *Engine) ComputeTableSketchSummary(tableName, distinctCol, numericCol string) (TableSketchSummary, error) {
	rows, err := e.ExportActiveRows(tableName)
	if err != nil {
		return TableSketchSummary{}, err
	}

	const p = 10
	const m = 1 << p
	var registers [m]uint8
	var values []float64

	for _, r := range rows {
		if v, ok := r[distinctCol]; ok && v != nil {
			s := fmt.Sprint(v)
			h := uint64(14695981039346656037)
			for i := 0; i < len(s); i++ {
				h ^= uint64(s[i])
				h *= 1099511628211
			}
			h ^= h >> 30
			h *= 0xbf58476d1ce4e5b9
			h ^= h >> 27
			h *= 0x94d049bb133111eb
			h ^= h >> 31
			idx := h >> (64 - p)
			w := (h << p) | (uint64(1) << (p - 1))
			rho := uint8(bits.LeadingZeros64(w) + 1)
			if rho > registers[idx] {
				registers[idx] = rho
			}
		}
		if nv, ok := r[numericCol]; ok {
			switch n := nv.(type) {
			case float64:
				values = append(values, n)
			case int:
				values = append(values, float64(n))
			case int64:
				values = append(values, float64(n))
			}
		}
	}

	mf := float64(m)
	alpha := 0.7213 / (1.0 + 1.079/mf)
	sum := 0.0
	zeros := 0
	for _, reg := range registers {
		sum += math.Pow(2.0, -float64(reg))
		if reg == 0 {
			zeros++
		}
	}
	est := alpha * mf * mf / sum
	if est <= 2.5*mf && zeros > 0 {
		est = mf * math.Log(mf/float64(zeros))
	}

	sort.Float64s(values)
	qFn := func(q float64) float64 {
		if len(values) == 0 {
			return 0
		}
		idx := int(q * float64(len(values)-1))
		return values[idx]
	}

	return TableSketchSummary{
		Table:          tableName,
		DistinctColumn: distinctCol,
		ApproxDistinct: uint64(math.Round(est)),
		NumericColumn:  numericCol,
		P50:            qFn(0.50),
		P95:            qFn(0.95),
		P99:            qFn(0.99),
	}, nil
}
