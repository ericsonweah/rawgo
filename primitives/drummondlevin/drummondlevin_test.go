package drummondlevin_test

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/drummondlevin"
)

func TestDrummondLevinPresetsAndSubPicodollarPrecision(t *testing.T) {
	eq, err := drummondlevin.SolveDrummondLevin(
		drummondlevin.PresetDrummondLevinSpec("drummond_levin_equilibrium", "test-eq-612"),
	)
	if err != nil {
		t.Fatalf("equilibrium preset failed: %v", err)
	}
	if !eq.GateDrummondLevinSafe || eq.Verdict != "DRUMMOND_LEVIN_EQUILIBRIUM" ||
		!eq.PolynomialKernelCertified || !eq.PolynomialKernelExactOK || eq.PrimitiveOrdinal != 612 {
		t.Fatalf("unexpected equilibrium report: %+v", eq)
	}
	if eq.AbsoluteErrorUSD > 1e-10 || eq.PrecisionGainOverRaw < 1e5 {
		t.Fatalf("expected sub-100-picodollar precision and >1e5x gain, got err=%e gain=%e", eq.AbsoluteErrorUSD, eq.PrecisionGainOverRaw)
	}

	warn, err := drummondlevin.SolveDrummondLevin(
		drummondlevin.PresetDrummondLevinSpec("margin_drummond_drift_warn", "test-warn-612"),
	)
	if err != nil {
		t.Fatalf("warn preset failed: %v", err)
	}
	if warn.GateDrummondLevinSafe || warn.Verdict != "DRUMMOND_LEVIN_DRIFT_WARN" {
		t.Fatalf("unexpected warn report: %+v", warn)
	}

	breach, err := drummondlevin.SolveDrummondLevin(
		drummondlevin.PresetDrummondLevinSpec("overcap_drummond_budget_breach", "test-breach-612"),
	)
	if err != nil {
		t.Fatalf("breach preset failed: %v", err)
	}
	if breach.GateDrummondLevinSafe || breach.Verdict != "DRUMMOND_LEVIN_BUDGET_BREACH" {
		t.Fatalf("unexpected breach report: %+v", breach)
	}
}

func TestDrummondLevinAlternatingLog2AndOrder1AitkenIdentity(t *testing.T) {
	// Mercator ln(2) = sum_{m=0}^inf (-1)^m / (m + 1) — notoriously slow O(1/n) raw convergence!
	const nTerms = 16
	sums := make([]float64, nTerms)
	acc := 0.0
	sign := 1.0
	for m := 0; m < nTerms; m++ {
		acc += sign / float64(m+1)
		sums[m] = acc * 1000.0
		sign = -sign
	}
	want := math.Ln2 * 1000.0

	// Verify k=1 Drummond reduces identically to Aitken's Delta^2 on last 3 partial sums.
	d1, ok := drummondlevin.DrummondTransform(sums, nTerms-3, 1)
	ait := drummondlevin.AitkenDelta2(sums)
	if !ok || math.Abs(d1-ait) > 1e-11 {
		t.Fatalf("expected D_1 == Aitken Delta^2, got D_1=%.15f aitken=%.15f", d1, ait)
	}

	// Verify high-order Drummond accelerates O(1/n) Mercator series by > 1e8x!
	dk, ok := drummondlevin.DrummondTransform(sums, 0, nTerms-2)
	if !ok || math.Abs(dk-want) > 1e-8 {
		t.Fatalf("expected < 1e-8 error on 1000*ln(2), got %.15f (want %.15f, err=%e)", dk, want, math.Abs(dk-want))
	}
}
