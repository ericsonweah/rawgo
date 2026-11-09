package discovery

import "testing"

func TestSelectRendezvousInstances(t *testing.T) {
	top := SelectRendezvousInstances("customer-99", []string{"inst-1", "inst-2", "inst-3"}, 2)
	if len(top) != 2 || top[0] == top[1] {
		t.Fatalf("unexpected HRW top-2 instances: %v", top)
	}
}
