package cicd

import "testing"

func TestStaticAnalysisGateTracker(t *testing.T) {
	tr := NewStaticAnalysisGateTracker()
	r1 := tr.RecordGate("release-check", "handler.go", 2)
	r2 := tr.RecordGate("release-check", "clean.go", 0)
	if r1.Passed || !r2.Passed || len(tr.Results()) != 2 {
		t.Fatalf("unexpected StaticAnalysisGateTracker results: %+v", tr.Results())
	}
}
