package main

import "testing"

func TestAngluinShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if res.LearnedNumStates != 4 || !res.TableClosedVerified || !res.TableConsistentVerified || !res.TargetEquivalenceVerified {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
