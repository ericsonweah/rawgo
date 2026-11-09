package proxy

import "testing"

func TestConvertXDSEndpointsToBackendsAndTracker(t *testing.T) {
	backends := ConvertXDSEndpointsToBackends([]XDSEndpointEntry{
		{ID: "ep-1", Address: "127.0.0.1:9001", Weight: 5, Zone: "us-east-1"},
	})
	if len(backends) != 1 || backends[0].URL != "http://127.0.0.1:9001" || backends[0].Metadata["zone"] != "us-east-1" {
		t.Fatalf("unexpected converted backends: %+v", backends)
	}
	tr := NewXDSSnapshotSyncTracker()
	tr.RecordSync("v1", "default", len(backends))
	if len(tr.History()) != 1 || tr.History()[0].Version != "v1" {
		t.Fatalf("unexpected tracker history: %+v", tr.History())
	}
}
