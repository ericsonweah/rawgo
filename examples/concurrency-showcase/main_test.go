package main

import (
	"reflect"
	"testing"
)

func TestConcurrencyShowcaseEndToEnd(t *testing.T) {
	rep, err := RunShowcase()
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if rep.DirectExecutorValue != "batch-digest:ok" || !rep.DirectExecutorClean {
		t.Fatalf("unexpected direct executor result: %+v", rep)
	}
	if !rep.FanOutCancelledSiblings {
		t.Fatalf("expected fanout CancelOnError to cancel sibling task")
	}
	wantSquares := []int{1, 4, 9, 16}
	if !reflect.DeepEqual(rep.FanOutOrderedSquares, wantSquares) {
		t.Fatalf("expected ordered squares %v, got %v", wantSquares, rep.FanOutOrderedSquares)
	}
	if rep.PipelineOrderedCount != 6 || rep.PipelineEarlyExitCount != 3 {
		t.Fatalf("unexpected pipeline counts: ordered=%d early=%d", rep.PipelineOrderedCount, rep.PipelineEarlyExitCount)
	}
	if !rep.SharedBudgetImpossible || !rep.SharedBudgetOverloaded || rep.SharedBudgetFinalReserve != 0 {
		t.Fatalf("unexpected budget outcomes: %+v", rep)
	}
	if !rep.StubbornTimeoutDetected || !rep.StubbornEventuallyClean {
		t.Fatalf("unexpected stubborn shutdown outcomes: %+v", rep)
	}
}
