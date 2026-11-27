package main

import "testing"

func TestNystromShowcase(t *testing.T) {
	res, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if !res.LeverageSumMatchesEffDim || !res.LOOCVShortcutIdentityVerified || res.RelativeFrobeniusError > 0.01 {
		t.Fatalf("unexpected Nyström showcase result: %+v", res)
	}
}
