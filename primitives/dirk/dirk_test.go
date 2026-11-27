package dirk

import (
	"math"
	"testing"
)

func TestVerifyDIRKTableauxOrderAndLStability(t *testing.T) {
	for _, m := range []string{"sdirk4", "esdirk32"} {
		v, err := VerifyDIRKTableau(m)
		if err != nil {
			t.Fatalf("VerifyDIRKTableau(%q) failed: %v", m, err)
		}
		if !v.OrderVerified || !v.AStableVerified || !v.LStableVerified {
			t.Fatalf("tableau %q failed verification: %+v", m, v)
		}
	}
	vES, _ := VerifyDIRKTableau("esdirk32")
	if vES.StageOrder != 2 || !vES.ExplicitFirstStage {
		t.Fatalf("expected esdirk32 StageOrder=2 and ExplicitFirstStage=true, got %+v", vES)
	}
}

func TestRobertsonSingularMassDAESDIRK4(t *testing.T) {
	res, err := Integrate(BuildRobertsonSDIRKDAEBenchmark())
	if err != nil {
		t.Fatalf("Integrate Robertson SDIRK4 failed: %v", err)
	}
	if !res.MassMatrixSingular || !res.TableauOrderVerified || !res.LStabilityVerified || !res.SharedStageLUVerified || !res.NonlinearStageResidualVerified || !res.TargetAccuracyVerified {
		t.Fatalf("Robertson SDIRK4 certificates failed: %+v", res)
	}
	// Reference Robertson state at t = 100: y1 ~ 0.61723488, y2 ~ 6.1536e-6, y3 ~ 0.38275897.
	if math.Abs(res.FinalY[0]-0.61723488) > 2e-4 || math.Abs(res.FinalY[2]-0.38275897) > 2e-4 {
		t.Fatalf("unexpected Robertson state at t=100: %v", res.FinalY)
	}
}

func TestProtheroRobinsonStageOrder2ESDIRK32(t *testing.T) {
	res, err := Integrate(BuildProtheroRobinsonESDIRKStageOrderBenchmark())
	if err != nil {
		t.Fatalf("Integrate Prothero-Robinson ESDIRK32 failed: %v", err)
	}
	if !res.TableauOrderVerified || !res.LStabilityVerified || !res.SharedStageLUVerified || !res.NonlinearStageResidualVerified || !res.TargetAccuracyVerified {
		t.Fatalf("Prothero-Robinson ESDIRK32 certificates failed: %+v", res)
	}
	if res.AnalyticalLInfError > 1e-6 {
		t.Fatalf("expected Stage-Order-2 ESDIRK32 Prothero-Robinson error <= 1e-6, got %e", res.AnalyticalLInfError)
	}
}

func TestStiffVanDerPolAndCustomDAE(t *testing.T) {
	vdp, err := Integrate(IntegrateRequest{
		Method:      "sdirk4",
		System:      "vanderpol",
		T0:          0.0,
		TEnd:        5.0,
		StiffnessMu: 200.0,
		RelTol:      1e-6,
		AbsTol:      1e-9,
	})
	if err != nil {
		t.Fatalf("Van der Pol SDIRK4 failed: %v", err)
	}
	if !vdp.SharedStageLUVerified || !vdp.NonlinearStageResidualVerified || !vdp.TargetAccuracyVerified {
		t.Fatalf("Van der Pol certificates failed: %+v", vdp)
	}

	// Custom finite-difference Jacobian Index-1 DAE: y1' = -2*y1 + y2, 0 = y1 - y2^2 (starting at y1=1, y2=1 -> y1' = -1, y2 = sqrt(y1)).
	custom, err := IntegrateDAE(
		func(_ float64, y []float64) []float64 {
			return []float64{-y[0], y[0] - y[1]*y[1]}
		},
		nil,
		[][]float64{{1, 0}, {0, 0}},
		IntegrateRequest{
			Method: "esdirk32",
			T0:     0.0,
			TEnd:   1.0,
			Y0:     []float64{1.0, 1.0},
			RelTol: 1e-7,
			AbsTol: 1e-10,
		},
	)
	if err != nil {
		t.Fatalf("custom DAE ESDIRK32 failed: %v", err)
	}
	wantY1 := math.Exp(-1.0)
	wantY2 := math.Exp(-0.5)
	if math.Abs(custom.FinalY[0]-wantY1) > 1e-5 || math.Abs(custom.FinalY[1]-wantY2) > 1e-5 {
		t.Fatalf("custom DAE mismatch: got %v, want (%v, %v)", custom.FinalY, wantY1, wantY2)
	}
}
