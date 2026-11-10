package orderbook

import "testing"

func TestClearCombinatorialBlockVCG(t *testing.T) {
	rep, err := ClearCombinatorialBlockVCG(
		2,
		[]string{"Fund-A", "Fund-B", "Fund-C"},
		[]uint64{0b01, 0b10, 0b11},
		[]float64{60, 70, 110},
	)
	if err != nil {
		t.Fatalf("ClearCombinatorialBlockVCG failed: %v", err)
	}
	if rep.OptimalWelfare != 130 || rep.TotalVCGRevenue != 90 || !rep.IndividuallyRational {
		t.Fatalf("unexpected VCG block report: %+v", rep)
	}
}
