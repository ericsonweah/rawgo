package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/parquet"
)

func runDemo() (int, int, error) {
	w := parquet.NewWriter([]parquet.ColumnSchema{
		{Name: "seq", Type: parquet.ColInt64},
		{Name: "tier", Type: parquet.ColString},
	})
	_ = w.WriteRowGroup(
		map[string][]int64{"seq": {10, 11, 12}},
		map[string][]string{"tier": {"bronze", "bronze", "bronze"}},
		3,
	)
	_ = w.WriteRowGroup(
		map[string][]int64{"seq": {100, 101, 102}},
		map[string][]string{"tier": {"gold", "gold", "gold"}},
		3,
	)
	raw, err := w.Bytes()
	if err != nil {
		return 0, 0, err
	}
	res, err := parquet.ScanWithFilter(raw, &parquet.Predicate{
		IntColumn: "seq",
		MinInt:    90,
		MaxInt:    120,
	})
	if err != nil {
		return 0, 0, err
	}
	return len(res.Rows), res.RowGroupsPruned, nil
}

func main() {
	rows, pruned, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("parquet-showcase rows=%d pruned_row_groups=%d\n", rows, pruned)
}
