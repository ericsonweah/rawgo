package main

import (
	"strings"
	"testing"
)

func TestRunShowcase(t *testing.T) {
	rep, err := RunShowcase()
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if rep.UncertainPaymentAttempts != 1 || !rep.UncertainPaymentPreserved {
		t.Fatalf("expected uncertain payment to execute 1 attempt and preserve uncertainty, got %+v", rep)
	}
	if !strings.Contains(rep.UncertainReconciliationHint, "pay_801") {
		t.Fatalf("expected reconciliation hint to contain pay_801, got %q", rep.UncertainReconciliationHint)
	}
	if !rep.DeduplicatedPaymentSucceeded || rep.DeduplicatedPaymentAttempts != 3 {
		t.Fatalf("expected deduplicated payment to succeed in 3 attempts, got %+v", rep)
	}
	if rep.BulkheadInFlightDuringBackoff != 0 {
		t.Fatalf("expected BulkheadInFlightDuringBackoff == 0, got %d", rep.BulkheadInFlightDuringBackoff)
	}
	if rep.HTTPAttemptsWithRetryAfter != 2 || rep.HTTPDiscardedBytesDrained != 2048 {
		t.Fatalf("expected 2 HTTP attempts and 2048 discarded bytes drained, got %+v", rep)
	}
	if !rep.InboundTenantFloodProtected {
		t.Fatal("expected inbound tenant flood protection to preserve rate limit on tenant-alpha")
	}
}
