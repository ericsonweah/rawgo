package resilience

import (
	"testing"
)

func TestKalmanPIDConcurrencyControllerInResilience(t *testing.T) {
	ctrl := NewKalmanPIDConcurrencyController(50.0, 64, 8, 256)
	// Simulate latency overload (120ms > 50ms target) -> concurrency limit must decrease
	var limit int
	for i := 0; i < 15; i++ {
		limit, _ = ctrl.ObserveAndAdjust(120.0)
	}
	if limit >= 64 {
		t.Fatalf("expected Kalman-PID controller to reduce concurrency below 64 under overload, got %d", limit)
	}
	// Simulate low latency (15ms < 50ms target) -> concurrency limit must recover upward
	for i := 0; i < 30; i++ {
		limit, _ = ctrl.ObserveAndAdjust(15.0)
	}
	if limit <= 64 {
		t.Fatalf("expected Kalman-PID controller to scale concurrency above 64 when latency is low, got %d", limit)
	}
}
