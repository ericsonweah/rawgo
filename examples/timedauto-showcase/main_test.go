package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/timedauto"
)

func TestTimedAutoShowcaseEndToEnd(t *testing.T) {
	rep, err := runReport()
	if err != nil {
		t.Fatalf("runReport failed: %v", err)
	}
	comm := rep["committed"].(*timedauto.ReachabilityResult)
	viol := rep["violation"].(*timedauto.ReachabilityResult)
	if !comm.TargetReachable || viol.TargetReachable {
		t.Fatalf("unexpected timed reachability results: comm=%+v viol=%+v", comm, viol)
	}
}
