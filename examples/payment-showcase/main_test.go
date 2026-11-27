package main

import (
	"context"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/payment"
)

func TestRunShowcase(t *testing.T) {
	report, err := RunShowcase(context.Background())
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if len(report.AllocatedShares) != 3 || report.AllocatedShares[0] != "33.34 USD" || report.AllocatedShares[1] != "33.33 USD" || report.AllocatedShares[2] != "33.33 USD" {
		t.Fatalf("unexpected allocated shares: %v", report.AllocatedShares)
	}
	if report.FinalPaymentStatus != payment.StatusPartiallyRefunded {
		t.Fatalf("expected StatusPartiallyRefunded, got %s", report.FinalPaymentStatus)
	}
	if report.CapturedAmount != "120.00 USD" || report.RefundedAmount != "25.00 USD" {
		t.Fatalf("unexpected captured/refunded amounts: %s / %s", report.CapturedAmount, report.RefundedAmount)
	}
	if report.ReconciledStatus != payment.StatusCaptured {
		t.Fatalf("expected uncertain payment to reconcile to StatusCaptured, got %s", report.ReconciledStatus)
	}
	if !report.WebhookDuplicate {
		t.Fatalf("expected duplicate webhook delivery to be flagged")
	}
	if report.ProrationInvoicePaid != "20.00 USD" {
		t.Fatalf("expected 20.00 USD proration invoice paid, got %s", report.ProrationInvoicePaid)
	}
}
