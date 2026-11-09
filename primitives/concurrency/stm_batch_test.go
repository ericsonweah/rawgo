package concurrency

import "testing"

func TestOptimisticStateMap(t *testing.T) {
	sm := NewOptimisticStateMap()
	if err := sm.UpdateAtomically(func(read func(string) int64) (map[string]int64, error) {
		return map[string]int64{"a": 100, "b": 200}, nil
	}); err != nil {
		t.Fatalf("UpdateAtomically 1 failed: %v", err)
	}
	if err := sm.UpdateAtomically(func(read func(string) int64) (map[string]int64, error) {
		return map[string]int64{"a": read("a") - 30, "b": read("b") + 30}, nil
	}); err != nil {
		t.Fatalf("UpdateAtomically 2 failed: %v", err)
	}
	if sm.Get("a") != 70 || sm.Get("b") != 230 {
		t.Fatalf("unexpected state map values: a=%d b=%d", sm.Get("a"), sm.Get("b"))
	}
}
