package observability_test

import (
	"context"
	"testing"

	pack "github.com/ericsonweah/rawgo/mvc/packs/observability"
)

func TestConsolidatedDomainPrimitivesBridge(t *testing.T) {
	p := pack.New()
	rep, err := p.VerifyConsolidatedDomainPrimitives(context.Background())
	if err != nil {
		t.Fatalf("VerifyConsolidatedDomainPrimitives: %v", err)
	}
	if rep["all_certified"] != true {
		t.Fatalf("expected all_certified=true, got %+v", rep)
	}
}
