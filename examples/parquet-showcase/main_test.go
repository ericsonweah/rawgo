package main

import "testing"

func TestRunDemo(t *testing.T) {
	rows, pruned, err := runDemo()
	if err != nil || rows != 3 || pruned != 1 {
		t.Fatalf("unexpected parquet demo result: rows=%d pruned=%d err=%v", rows, pruned, err)
	}
}
