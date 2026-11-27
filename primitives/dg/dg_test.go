package dg

import "testing"

func TestNodalDGHighOrderAndBurgersTVB(t *testing.T) {
	conv, err := BuildSmoothAdvectionHighOrderDGBenchmark()
	if err != nil {
		t.Fatalf("BuildSmoothAdvectionHighOrderDGBenchmark: %v", err)
	}
	if !conv.OperatorsExactVerified || !conv.HighOrderVerified {
		t.Fatalf("expected 4th-order p=3 Nodal DG accuracy and exact operators, got order=%.3f, fineL2=%e, drift=%e",
			conv.EmpiricalOrderL2, conv.FineResult.L2Error, conv.FineResult.MassDriftAbs)
	}

	shock, err := BuildBurgersShockTVBDGBenchmark()
	if err != nil {
		t.Fatalf("BuildBurgersShockTVBDGBenchmark: %v", err)
	}
	if !shock.ConservationVerified || !shock.MaximumPrincipleVerified || shock.LimiterTriggeredCount == 0 {
		t.Fatalf("unexpected Burgers TVB shock report: %+v", shock)
	}
}
