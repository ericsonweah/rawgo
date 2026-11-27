package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/erasure"
)

func runDemo() (map[string]any, error) {
	codec, err := erasure.NewCodec(4, 2)
	if err != nil {
		return nil, err
	}
	payload := []byte("RawGo Erasure Coding (4,2) Cauchy Reed-Solomon over GF(2^8) with CRC32/SHA-256 Bitrot Self-Healing")
	stripe, err := codec.Encode(payload)
	if err != nil {
		return nil, err
	}
	// Simulate losing shard 1 (catastrophic disk failure) and silent bitrot on parity shard 4
	stripe.Shards[1] = nil
	stripe.Shards[4].Data[0] ^= 0xAA

	scrubBefore := codec.Scrub(stripe)
	recovered, healReport, err := codec.Reconstruct(stripe)
	if err != nil {
		return nil, err
	}
	scrubAfter := codec.Scrub(stripe)

	return map[string]any{
		"codec":          "RS(4,2)-GF256-Cauchy",
		"original_bytes": len(payload),
		"scrub_before":   scrubBefore,
		"heal_report":    healReport,
		"scrub_after":    scrubAfter,
		"exact_match":    string(recovered) == string(payload),
	}, nil
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "erasure-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
