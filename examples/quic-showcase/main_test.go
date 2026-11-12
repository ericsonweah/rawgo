package main

import "testing"

func TestRunDemo(t *testing.T) {
	msg, cwnd, h3Body, wtEcho, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if msg != "HTTP/3-over-QUIC" || cwnd <= 12000 {
		t.Fatalf("unexpected v0.1 demo output: msg=%q cwnd=%d", msg, cwnd)
	}
	if h3Body != "HTTP/3.0:live-tls13-udp" {
		t.Fatalf("unexpected live HTTP/3 body: %q", h3Body)
	}
	if wtEcho != "wt:ping" {
		t.Fatalf("unexpected live WebTransport echo: %q", wtEcho)
	}
}
