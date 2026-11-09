package main

import "testing"

func TestRunDemo(t *testing.T) {
	msg, cwnd, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if msg != "HTTP/3-over-QUIC" || cwnd <= 12000 {
		t.Fatalf("unexpected demo output: msg=%q cwnd=%d", msg, cwnd)
	}
}
