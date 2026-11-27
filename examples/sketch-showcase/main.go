package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/sketch"
)

func runDemo() (uint64, uint64, float64, bool) {
	hll := sketch.NewHyperLogLog(10)
	for i := 0; i < 1000; i++ {
		hll.Add(fmt.Sprintf("visitor-%d", i))
	}
	cms := sketch.NewCountMinSketch(4, 256)
	cms.Add("/api/orders", 42)
	cf := sketch.NewCuckooFilter(128)
	cf.Insert("token-1")
	td := sketch.NewTDigest(50)
	for i := 1; i <= 100; i++ {
		td.Add(float64(i), 1)
	}
	return hll.Count(), cms.Estimate("/api/orders"), td.Quantile(0.95), cf.Lookup("token-1")
}

func main() {
	uv, hits, p95, found := runDemo()
	fmt.Printf("sketch-showcase uv=%d hits=%d p95=%.1f found=%v\n", uv, hits, p95, found)
}
