package main

import (
	"context"
	"testing"
	"time"
)

func TestRunShowcase(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	report, err := RunShowcase(ctx)
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if report.PrimaryHits != 6 || report.SecondaryHits != 2 {
		t.Fatalf("expected 6:2 weighted split, got primary=%d secondary=%d", report.PrimaryHits, report.SecondaryHits)
	}
	if len(report.SSELines) != 2 || report.SSELines[0] != "data: tick-1" || report.SSELines[1] != "data: tick-2" {
		t.Fatalf("unexpected SSE lines: %v", report.SSELines)
	}
	if report.WebSocketEcho != "ws-ack:ping-frame" {
		t.Fatalf("unexpected WebSocket echo: %q", report.WebSocketEcho)
	}
	if report.PostDrainTarget != "api-secondary" {
		t.Fatalf("expected post-drain traffic on api-secondary, got %q", report.PostDrainTarget)
	}
	if !report.HealthyPoolsAtClose || report.TotalProxied < 11 {
		t.Fatalf("unexpected snapshot report: %+v", report)
	}
}
