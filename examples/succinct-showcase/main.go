package main

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/succinct"
)

func newSuccinctShowcaseMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":    "ok",
			"primitive": "github.com/ericsonweah/rawgo/primitives/succinct",
		})
	})
	mux.HandleFunc("/summary", func(w http.ResponseWriter, r *http.Request) {
		ef := succinct.EncodeEliasFano([]uint64{5, 18, 42, 130, 512, 1024, 2048})
		val, idx, ok := ef.NextGEQ(100)
		wt := succinct.BuildWaveletTree([]int{8, 2, 6, 4, 9, 1, 7, 3})
		median := wt.RangeQuantile(0, 8, 3)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"elias_fano_bits_per_elem": ef.BitsPerElement,
			"next_geq_100":             val,
			"next_geq_idx":             idx,
			"next_geq_found":           ok,
			"wavelet_range_quantile":   median,
		})
	})
	return mux
}

func main() {
	ef := succinct.EncodeEliasFano([]uint64{5, 18, 42, 130, 512, 1024, 2048})
	val, _, _ := ef.NextGEQ(100)
	fmt.Printf("succinct-showcase: bpe=%.2f nextGEQ(100)=%d\n", ef.BitsPerElement, val)
}
