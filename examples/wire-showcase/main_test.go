package main

import "testing"

func TestRunDemo(t *testing.T) {
	id, msg, err := runDemo()
	if err != nil || id != 2026 || msg != "zero-copy-rpc-frame" {
		t.Fatalf("unexpected wire demo output: id=%d msg=%q err=%v", id, msg, err)
	}
}
