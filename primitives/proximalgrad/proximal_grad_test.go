package proximalgrad

import "testing"

func TestOptimizeProximalGradSparsePresets(t *testing.T) {
	cert, err := OptimizeProximalGradSparse(PresetProximalGradSpec("certified_fista_sparse_pruning_optimal", "test-fista-cert"))
	if err != nil {
		t.Fatalf("certified preset failed: %v", err)
	}
	if cert.Verdict != "CERTIFIED_FISTA_SPARSE_OPTIMAL" || !cert.GateSparseSafe {
		t.Fatalf("expected CERTIFIED_FISTA_SPARSE_OPTIMAL, got %+v", cert)
	}
	if !cert.MonotoneDescentVerified || !cert.KKTSubgradientVerified || !cert.DemandTargetCoveredOK {
		t.Fatalf("expected monotone FISTA, KKT subgradient, and demand coverage, got %+v", cert)
	}
	if cert.PrunedZeroSKUs < 3 {
		t.Fatalf("expected >=3 SKUs pruned to exact zero, got %d (%+v)", cert.PrunedZeroSKUs, cert.SKUAllocations)
	}

	warn, err := OptimizeProximalGradSparse(PresetProximalGradSpec("weak_l1_penalty_dense_tail_warn", "test-fista-warn"))
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warn.Verdict != "WARN_SPARSITY_PRUNING_MARGINAL" || !warn.GateSparseSafe {
		t.Fatalf("expected WARN_SPARSITY_PRUNING_MARGINAL, got %+v", warn)
	}

	breach, err := OptimizeProximalGradSparse(PresetProximalGradSpec("capped_box_shortfall_spend_breach", "test-fista-breach"))
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if breach.Verdict != "VIOLATED_PROXIMAL_BUDGET_OR_DIVERGENCE" || breach.GateSparseSafe {
		t.Fatalf("expected VIOLATED_PROXIMAL_BUDGET_OR_DIVERGENCE, got %+v", breach)
	}
}

func TestOptimizeProximalGradValidationAndDeterminism(t *testing.T) {
	if _, err := OptimizeProximalGradSparse(ProximalGradSpec{}); err == nil {
		t.Fatal("expected error for empty spec")
	}
	a, err := OptimizeProximalGradSparse(PresetProximalGradSpec("", "det-fista"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := OptimizeProximalGradSparse(PresetProximalGradSpec("", "det-fista"))
	if err != nil {
		t.Fatal(err)
	}
	if a.ProofDigestSHA256 != b.ProofDigestSHA256 || a.PlanID != b.PlanID {
		t.Fatalf("non-deterministic digest: %s vs %s", a.ProofDigestSHA256, b.ProofDigestSHA256)
	}
}
