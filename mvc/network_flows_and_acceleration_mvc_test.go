// Domain MVC Verification Suite: Minimum-Cost/Maximum Flow Scaling, Bit-Parallel Matching & Nonlinear Sequence Acceleration.
package mvc

import (
	"testing"
)

func TestWave87MVCComposition(t *testing.T) {
	bundle, err := VerifyWave87Assurance(DefaultWave87AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave87Assurance failed: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 572 {
		t.Fatalf("expected AllPassed=true and HighestOrdinal=572, got %+v", bundle)
	}
	if bundle.SleatorTarjanFlow == nil || bundle.SleatorTarjanFlow.PrimitiveOrdinal != 570 {
		t.Fatalf("expected 570th milestone SleatorTarjanFlow report, got %+v", bundle.SleatorTarjanFlow)
	}
}

func TestWave89MVCComposition(t *testing.T) {
	bundle, err := VerifyWave89Assurance(DefaultWave89AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave89Assurance failed: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 580 || !bundle.Milestone580Reached {
		t.Fatalf("expected Wave 89 580th Milestone bundle AllPassed=true, got %+v", bundle)
	}
}

func TestWave90MVCComposition(t *testing.T) {
	bundle, err := VerifyWave90Assurance(DefaultWave90AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave90Assurance failed: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 584 {
		t.Fatalf("expected Wave 90 (584 primitives) bundle AllPassed=true, got %+v", bundle)
	}
}

func TestWave92MVCComposition(t *testing.T) {
	bundle, err := VerifyWave92Assurance(DefaultWave92AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave92Assurance: %v", err)
	}
	if !bundle.AllPassed || !bundle.Milestone590Reached || bundle.HighestOrdinal != 592 {
		t.Fatalf("unexpected Wave 92 MVC bundle: %+v", bundle)
	}
	if bundle.ColussiHancart.PrimitiveOrdinal != 589 ||
		bundle.GoldbergTarjanRadix.PrimitiveOrdinal != 590 ||
		bundle.MainLorentzSquares.PrimitiveOrdinal != 591 ||
		bundle.BrezinskiLevin.PrimitiveOrdinal != 592 {
		t.Fatalf("ordinal mismatch in Wave 92 MVC bundle: %+v", bundle)
	}
}

func TestWave94MVCComposition(t *testing.T) {
	bundle, err := VerifyWave94Assurance(DefaultWave94AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave94Assurance error: %v", err)
	}
	if !bundle.AllPassed || !bundle.Milestone600Reached || bundle.HighestOrdinal != 600 {
		t.Fatalf("expected AllPassed=true, Milestone600Reached=true, HighestOrdinal=600; got %+v", bundle)
	}
}

func TestWave95MVCComposition(t *testing.T) {
	bundle, err := VerifyWave95Assurance(DefaultWave95AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave95Assurance error: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 604 {
		t.Fatalf("expected AllPassed=true, HighestOrdinal=604; got %+v", bundle)
	}
}

func TestWave96MVCComposition(t *testing.T) {
	bundle, err := VerifyWave96Assurance(DefaultWave96AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave96Assurance: %v", err)
	}
	if !bundle.AllPassed || !bundle.GeometricKernelCertified || bundle.HighestOrdinal != 608 {
		t.Fatalf("unexpected Wave 96 MVC bundle: %+v", bundle)
	}
}

func TestWave97MVCComposition(t *testing.T) {
	bundle, err := VerifyWave97Assurance(DefaultWave97AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave97Assurance: %v", err)
	}
	if !bundle.AllPassed || !bundle.PolynomialKernelCertified || bundle.HighestOrdinal != 612 {
		t.Fatalf("unexpected Wave 97 MVC bundle: %+v", bundle)
	}
}

func TestWave98MVCComposition(t *testing.T) {
	bundle, err := VerifyWave98Assurance(DefaultWave98AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave98Assurance: %v", err)
	}
	if !bundle.AllPassed || !bundle.DividedDiffCertified || bundle.HighestOrdinal != 616 {
		t.Fatalf("unexpected Wave 98 MVC bundle: %+v", bundle)
	}
}
