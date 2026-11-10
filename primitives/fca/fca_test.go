package fca

import "testing"

func TestGanterNextClosureLatticeAndImplications(t *testing.T) {
	ctx := &FormalContext{
		Objects:    []string{"svc-api", "svc-worker", "svc-db", "svc-admin"},
		Attributes: []string{"tls", "jwt", "audit", "root"},
		Incidence: [][]bool{
			// tls, jwt, audit, root
			{true, true, false, false}, // svc-api
			{true, false, false, false}, // svc-worker
			{true, false, true, false},  // svc-db
			{true, true, true, true},    // svc-admin
		},
	}

	lat, err := ComputeConceptLattice(ctx)
	if err != nil {
		t.Fatalf("ComputeConceptLattice failed: %v", err)
	}
	// Every object has "tls", so the top concept (\emptyset'') must have intent ["tls"] and extent all 4 objects
	top := lat.Concepts[lat.TopConceptID]
	if len(top.Extent) != 4 || len(top.Intent) != 1 || top.Intent[0] != "tls" {
		t.Fatalf("unexpected top concept: %+v", top)
	}
	// Bottom concept has intent all 4 attributes and extent ["svc-admin"]
	bot := lat.Concepts[lat.BotConceptID]
	if len(bot.Intent) != 4 || len(bot.Extent) != 1 || bot.Extent[0] != "svc-admin" {
		t.Fatalf("unexpected bottom concept: %+v", bot)
	}
	if len(lat.HasseEdges) == 0 {
		t.Fatalf("expected non-empty Hasse diagram covering edges")
	}

	// Verify attribute implication closure: "root" -> ["tls", "jwt", "audit"]
	closed := CloseUnderImplications([]string{"root"}, lat.Implications)
	if len(closed) != 4 {
		t.Fatalf("expected closure of {'root'} to contain all 4 attributes, got %v", closed)
	}
}
