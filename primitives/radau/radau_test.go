package radau

import "testing"

func TestRadauIIATableauRobertsonIndex1DAEAndProtheroRobinson(t *testing.T) {
	tab := VerifyRadauIIATableau()
	if !tab.Order5AndCollocationVerified || !tab.LStableAndEigenSplitVerified {
		t.Fatalf("expected Radau IIA B(5)/C(3)/D(2) and L-stable eigen-split verified, got %+v", tab)
	}

	daeRes, err := Integrate(BuildRobertsonIndex1DAEBenchmark())
	if err != nil {
		t.Fatalf("Robertson Index-1 DAE Radau IIA failed: %v", err)
	}
	if !daeRes.MassMatrixSingular || !daeRes.TableauOrder5Verified || !daeRes.LStabilityAndSplitVerified ||
		!daeRes.StageNewtonConvergedVerified || !daeRes.DAEOrAnalyticalTargetVerified {
		t.Fatalf("expected all Robertson Index-1 DAE certificates verified, got %+v", daeRes)
	}
	if daeRes.MaxAlgebraicOrExactError > 1e-12 {
		t.Fatalf("expected machine-precision algebraic manifold satisfaction, got %g", daeRes.MaxAlgebraicOrExactError)
	}

	prRes, err := Integrate(BuildProtheroRobinsonStiffOrder5Benchmark())
	if err != nil {
		t.Fatalf("Prothero-Robinson Radau IIA failed: %v", err)
	}
	if !prRes.DAEOrAnalyticalTargetVerified || prRes.MaxAlgebraicOrExactError > 1e-8 {
		t.Fatalf("expected high-order stiff accuracy on Prothero-Robinson, got err=%g", prRes.MaxAlgebraicOrExactError)
	}
}
