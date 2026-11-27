package rosenbrock

import "testing"

func TestRosenbrockRODAS4AndROS3PStiffDAEAndProtheroRobinson(t *testing.T) {
	// 1. Audit both RODAS4 and ROS3P tableaus to machine precision
	aud4, err := VerifyRosenbrockTableau("rodas4")
	if err != nil {
		t.Fatalf("VerifyRosenbrockTableau(rodas4) failed: %v", err)
	}
	if !aud4.OrderConditionsVerified || !aud4.AStableVerified || !aud4.LStableVerified || !aud4.StifflyAccurateDAEVerified {
		t.Fatalf("unexpected RODAS4 tableau audit: %+v", aud4)
	}

	aud3, err := VerifyRosenbrockTableau("ros3p")
	if err != nil {
		t.Fatalf("VerifyRosenbrockTableau(ros3p) failed: %v", err)
	}
	if !aud3.OrderConditionsVerified || !aud3.AStableVerified {
		t.Fatalf("unexpected ROS3P tableau audit: %+v", aud3)
	}

	// 2. Singular-mass-matrix Robertson Index-1 DAE (zero nonlinear Newton loops, 1 LU per step!)
	robRes, err := Integrate(BuildRobertsonRosenbrockDAEBenchmark())
	if err != nil {
		t.Fatalf("Integrate Robertson DAE failed: %v", err)
	}
	if !robRes.MassMatrixSingular || robRes.NonlinearNewtonIterations != 0 || !robRes.SingleLUPerStepVerified ||
		!robRes.TableauOrderVerified || !robRes.StabilityVerified || !robRes.DAEOrAnalyticalTargetVerified {
		t.Fatalf("unexpected Robertson Rosenbrock DAE result: %+v", robRes)
	}

	// 3. Stiff Van der Pol & Non-autonomous Prothero-Robinson benchmarks
	vdpReq, prReq := BuildVanDerPolAndProtheroBenchmarks()
	vdpRes, err := Integrate(vdpReq)
	if err != nil || !vdpRes.DAEOrAnalyticalTargetVerified || !vdpRes.SingleLUPerStepVerified {
		t.Fatalf("Van der Pol Rosenbrock failed: err=%v res=%+v", err, vdpRes)
	}

	prRes, err := Integrate(prReq)
	if err != nil || !prRes.DAEOrAnalyticalTargetVerified || prRes.MaxAlgebraicOrExactError > 1e-6 {
		t.Fatalf("Prothero-Robinson Rosenbrock failed: err=%v res=%+v", err, prRes)
	}

	// 4. Also exercise ROS3P on Prothero-Robinson
	prReq.Method = "ros3p"
	pr3Res, err := Integrate(prReq)
	if err != nil || !pr3Res.TableauOrderVerified || !pr3Res.StabilityVerified || pr3Res.MaxAlgebraicOrExactError > 5e-5 {
		t.Fatalf("ROS3P Prothero-Robinson failed: err=%v res=%+v", err, pr3Res)
	}
}
