package main

import "testing"

func TestRunDemo(t *testing.T) {
	uv, hits, p95, found := runDemo()
	if uv < 900 || uv > 1100 || hits != 42 || p95 < 90 || !found {
		t.Fatalf("unexpected sketch demo result: uv=%d hits=%d p95=%f found=%v", uv, hits, p95, found)
	}
}
