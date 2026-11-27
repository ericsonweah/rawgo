package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/kolmogorov"
)

func main() {
	a := []byte("GET /api/v1/orders?tenant=alpha&limit=25 HTTP/1.1")
	b := []byte("GET /api/v1/orders?tenant=beta&limit=25 HTTP/1.1")
	lz, err := kolmogorov.ComputeLZ76Complexity(a)
	if err != nil {
		fmt.Fprintf(os.Stderr, "kolmogorov error: %v\n", err)
		os.Exit(1)
	}
	ncd, _ := kolmogorov.ComputeNormalizedCompressionDistance(a, b)

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{
		"lz_complexity": lz,
		"ncd":           ncd,
	})
}
