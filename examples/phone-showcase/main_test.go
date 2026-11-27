package main

import "testing"

func TestRunShowcase(t *testing.T) {
	report, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if report.RegisteredRegions < 50 {
		t.Fatalf("expected >= 50 registered regions, got %d", report.RegisteredRegions)
	}
	if len(report.ParsedExamples) != 7 {
		t.Fatalf("expected 7 parsed examples, got %d", len(report.ParsedExamples))
	}
	if report.OTPVerifiedE164 != "+447400123456" || !report.AttestationValid || !report.HTMLFormRendered {
		t.Fatalf("unexpected showcase report: %+v", report)
	}
}
