package payment

import (
	"testing"
)

func TestTreasuryFXVaRAndOptionHedgeInPayment(t *testing.T) {
	rep, err := ComputeTreasuryFXVaRAndOptionHedge(1_000_000, 0.0, 0.15, 0.04, 10, 2000)
	if err != nil {
		t.Fatalf("ComputeTreasuryFXVaRAndOptionHedge failed: %v", err)
	}
	if rep.VaR95USD <= 0 || rep.CVaR95USD < rep.VaR95USD || rep.HedgingCallCost <= 0 {
		t.Fatalf("expected positive VaR95 <= CVaR95 and positive option hedge cost, got %+v", rep)
	}
}
