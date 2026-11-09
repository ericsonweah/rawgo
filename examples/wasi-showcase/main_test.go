package main

import "testing"

func TestWASIShowcase(t *testing.T) {
	res, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if res["escape_blocked"] != true || res["file_readback"] != "sandboxed-wasi-payload" {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
