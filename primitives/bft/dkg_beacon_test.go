package bft

import (
	"testing"
)

func TestThresholdDKGRandomBeaconLeaderSelectionInBFT(t *testing.T) {
	comm, err := NewThresholdBeaconCommittee(3, 5, 2026)
	if err != nil {
		t.Fatalf("NewThresholdBeaconCommittee failed: %v", err)
	}
	beacon1, leader1, err := comm.ComputeEpochRandomBeacon(42, []int{1, 3, 5}, 7)
	if err != nil {
		t.Fatalf("ComputeEpochRandomBeacon subset {1,3,5} failed: %v", err)
	}
	beacon2, leader2, err := comm.ComputeEpochRandomBeacon(42, []int{2, 3, 4}, 7)
	if err != nil {
		t.Fatalf("ComputeEpochRandomBeacon subset {2,3,4} failed: %v", err)
	}
	// Crucial uniqueness property of threshold randomness beacons: any t-of-n subset produces
	// the exact same cryptographic beacon output and elects the exact same BFT leader!
	if beacon1.Cmp(beacon2) != 0 || leader1 != leader2 {
		t.Fatalf("expected identical threshold beacon & leader across subsets, got (%s, %d) vs (%s, %d)",
			beacon1.String(), leader1, beacon2.String(), leader2)
	}
}
