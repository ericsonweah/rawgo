package vcs

import "testing"

func TestComputeMyersUnifiedDiffInVCS(t *testing.T) {
	oldB := []byte("alpha\nbeta\ngamma\ndelta\n")
	newB := []byte("alpha\nbeta_v2\ngamma\nepsilon\ndelta\n")
	rep, err := ComputeMyersUnifiedDiff(oldB, newB, 2)
	if err != nil {
		t.Fatalf("ComputeMyersUnifiedDiff failed: %v", err)
	}
	if rep.EditDistance != 3 || rep.LCSLength != 3 || !rep.SESIdentityVerified || !rep.UnifiedPatchRoundtripVerified {
		t.Fatalf("unexpected Myers VCS diff summary: %+v", rep)
	}
}
