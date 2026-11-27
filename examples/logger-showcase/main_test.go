package main

import (
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/logger"
)

func TestRunShowcase(t *testing.T) {
	rep, err := RunShowcase(t.TempDir())
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if rep.Stats.AcceptedRecords != 3 || rep.Stats.WrittenRecords != 3 {
		t.Fatalf("expected 3 accepted and written records, got %+v", rep.Stats)
	}
	if rep.Stats.Rotations == 0 {
		t.Fatalf("expected at least 1 file rotation, got %+v", rep.Stats)
	}
	if rep.Stats.Health != logger.HealthClosed {
		t.Fatalf("expected closed health after graceful Close, got %s", rep.Stats.Health)
	}

	for _, secret := range []string{
		"drop-this-field",
		"4111222233334444",
		"sk_live_secret_key_value",
		"buyer@example.com",
		"gatewayPass123",
	} {
		if strings.Contains(rep.ConsoleOutput, secret) {
			t.Fatalf("showcase leaked secret %q:\n%s", secret, rep.ConsoleOutput)
		}
	}

	for _, expected := range []string{
		`"card_pan":"4111***4444"`,
		`"customer_email":"sha256:`,
		`"token_count":2`,
		`"[PROMO_REDACTED]"`,
		`"corr-standalone-9001"`,
	} {
		if !strings.Contains(rep.ConsoleOutput, expected) {
			t.Fatalf("showcase missing expected token %s:\n%s", expected, rep.ConsoleOutput)
		}
	}
}
