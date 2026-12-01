package observability_test

import (
	"context"
	"testing"

	observabilitypack "github.com/ericsonweah/rawgo/mvc/packs/observability"
)

// --- Consolidated from observability_consolidated_bridge_test.go ---

func TestConsolidatedDomainPrimitivesBridge(t *testing.T) {
	p := observabilitypack.New()
	rep, err := p.VerifyConsolidatedDomainPrimitives(context.Background())
	if err != nil {
		t.Fatalf("VerifyConsolidatedDomainPrimitives: %v", err)
	}
	if rep["all_certified"] != true {
		t.Fatalf("expected all_certified=true, got %+v", rep)
	}
}
