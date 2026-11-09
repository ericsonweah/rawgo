package main

import "testing"

func TestRunDemo(t *testing.T) {
	ip, port, cands, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if ip != "198.51.100.42" || port != 49152 || cands != 1 {
		t.Fatalf("unexpected demo result: %s:%d cands=%d", ip, port, cands)
	}
}
