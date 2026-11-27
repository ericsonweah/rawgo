package reconcile

import "testing"

func TestTwoPCBarrierRegistry(t *testing.T) {
	reg := NewTwoPCBarrierRegistry()
	reg.RecordBarrier("tx-reconcile-1", []string{"db-a", "db-b"}, true)
	st, ok := reg.GetBarrier("tx-reconcile-1")
	if !ok || !st.Committed || len(st.Participants) != 2 {
		t.Fatalf("unexpected barrier status: %+v", st)
	}
}
