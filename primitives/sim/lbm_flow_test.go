package sim

import "testing"

func TestSimulateDatacenterAirflowLBM2D(t *testing.T) {
	obs := make([][]bool, 8)
	for y := 0; y < 8; y++ {
		obs[y] = make([]bool, 16)
		if y == 0 || y == 7 {
			for x := 0; x < 16; x++ {
				obs[y][x] = true
			}
		}
	}
	obs[3][4] = true
	obs[4][4] = true
	rep, err := SimulateDatacenterAirflowLBM2D(16, 8, 40, 0.8, 1e-4, obs)
	if err != nil {
		t.Fatalf("SimulateDatacenterAirflowLBM2D failed: %v", err)
	}
	if rep.MeanAirflowUx <= 0 || rep.MaxWakeVorticity <= 0 || rep.MassDrift > 1e-9 {
		t.Fatalf("unexpected LBM report: %+v", rep)
	}
}
