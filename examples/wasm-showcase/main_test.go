package main

import "testing"

func TestStandaloneWasmShowcase(t *testing.T) {
	val, rev, err := runWasmShowcase()
	if err != nil {
		t.Fatalf("runWasmShowcase failed: %v", err)
	}
	if val != 42 || rev != 1 {
		t.Fatalf("expected val=42 rev=1, got val=%d rev=%d", val, rev)
	}
}
