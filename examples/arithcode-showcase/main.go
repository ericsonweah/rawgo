package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/arithcode"
)

func runSummary() (map[string]any, error) {
	res, err := arithcode.Compress(arithcode.BuildSkewedSourceArithmeticBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive":                         "github.com/ericsonweah/rawgo/primitives/arithcode",
		"input_bytes":                       res.InputBytes,
		"shannon_entropy_bits_per_byte":     res.ShannonEntropyBitsPerByte,
		"static_payload_bits_per_byte":      res.StaticPayloadBitsPerByte,
		"adaptive_bits_per_byte":            res.AdaptiveBitsPerByte,
		"rans_bits_per_byte":                res.RANSBitsPerByte,
		"fenwick_prefix_invariant_verified": res.FenwickPrefixInvariantVerified,
		"lossless_roundtrip_verified":       res.LosslessRoundtripVerified,
		"shannon_bound_verified":            res.ShannonBoundVerified,
		"sub_bit_per_symbol_verified":       res.SubBitPerSymbolVerified,
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "arithcode-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
