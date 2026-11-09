package pm

import "testing"

func TestRolloutSlotTracker(t *testing.T) {
	tracker := NewRolloutSlotTracker()
	tracker.RecordSlotUpdate(RolloutSlotStatus{
		ServiceName:      "web-api",
		Phase:            "CANARY_PROGRESSING",
		ActiveStableSlot: "blue",
		CandidateSlot:    "green",
		StableWeight:     75,
		CanaryWeight:     25,
	})
	st, ok := tracker.GetSlotStatus("web-api")
	if !ok || st.CanaryWeight != 25 || st.StableWeight != 75 {
		t.Fatalf("unexpected slot status: %+v", st)
	}
}
