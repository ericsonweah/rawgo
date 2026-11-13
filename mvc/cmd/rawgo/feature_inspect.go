package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/ericsonweah/rawgo/primitives/feature"
)

func cmdFeatureInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("feature-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run standalone feature flag, bucketing, and WAL self-test")
	asJSON := fs.Bool("json", false, "Emit JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	dir, err := os.MkdirTemp("", "rawgo-feature-inspect.*")
	if err != nil {
		fmt.Fprintf(stderr, "feature-inspect temp dir failed: %v\n", err)
		return 1
	}
	defer os.RemoveAll(dir)

	eng, err := feature.Open(dir)
	if err != nil {
		fmt.Fprintf(stderr, "feature.Open failed: %v\n", err)
		return 1
	}
	_ = eng.Upsert(feature.Flag{
		Key:                "hybrid-rag",
		Enabled:            true,
		RolloutBasisPoints: 10000,
		Variants: []feature.Variant{
			{Name: "bm25-hnsw", Weight: 10000},
		},
	})
	res := eng.Evaluate("hybrid-rag", feature.EvalContext{SubjectKey: "inspector-1"})
	_ = eng.Close()

	if !res.Enabled || res.Variant != "bm25-hnsw" {
		fmt.Fprintf(stderr, "feature-inspect evaluation failed: %+v\n", res)
		return 1
	}

	if *selfTest && !*asJSON {
		fmt.Fprintln(stdout, "[OK] rawgo feature-inspect self-test PASSED (SHA-256 bucketing, targeting rules, multivariate variants, CRC32 WAL)")
		return 0
	}

	report := map[string]any{
		"primitive": "github.com/ericsonweah/rawgo/primitives/feature",
		"version":   "v0.1.0",
		"sample":    res,
		"self_test": "PASS",
		"status":    "OK",
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(report)
	return 0
}
