package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/mail"
)

func TestRunMailShowcaseStandalone(t *testing.T) {
	report, err := runShowcase(t.TempDir())
	if err != nil {
		t.Fatalf("runShowcase: %v", err)
	}
	if !report.TemplateRendered {
		t.Fatalf("expected TemplateRendered=true")
	}
	if !report.DKIMVerified {
		t.Fatalf("expected DKIMVerified=true")
	}
	if !report.TLSActive {
		t.Fatalf("expected TLSActive=true")
	}
	if !report.ConnectionReused {
		t.Fatalf("expected ConnectionReused=true")
	}
	if report.QueueDeliveredCount != 1 {
		t.Fatalf("expected QueueDeliveredCount=1, got %d", report.QueueDeliveredCount)
	}
	if !report.InboundParsed {
		t.Fatalf("expected InboundParsed=true")
	}
	if report.BounceDetected != mail.BounceHard {
		t.Fatalf("expected BounceHard, got %q", report.BounceDetected)
	}
}
