package main

import "testing"

func TestNetworkSimplexShowcase(t *testing.T) {
	out, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !out.SupplyChain.StrongDualityZeroGapVerified || !out.NegativeCycle.StrongDualityZeroGapVerified {
		t.Fatalf("strong duality failed: %+v", out)
	}
}
