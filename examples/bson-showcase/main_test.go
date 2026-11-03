package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestBSONStandaloneShowcase(t *testing.T) {
	var buf bytes.Buffer
	if err := RunShowcase(&buf); err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"Streamed 2 BSON documents",
		"Decimal128=1250000.00000000000000000000000001",
		`"$numberDecimal":"1250000.00000000000000000000000001"`,
		`"source_region":"us-east"`,
		`"2026-11-03T12:00:00Z"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("showcase output missing %q:\n%s", want, out)
		}
	}
}
