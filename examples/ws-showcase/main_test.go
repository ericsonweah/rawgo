package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestWSShowcaseEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	out, err := runDemo(ctx)
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if !strings.Contains(out, `broadcast="operator-1:deployment green"`) {
		t.Fatalf("unexpected showcase output: %s", out)
	}
	if !strings.Contains(out, "agent=rawgo-ws-showcase-cli/v0.2.0") {
		t.Fatalf("expected server-to-client RPC agent in output: %s", out)
	}
}
