package main

import "testing"

func TestGeoShowcaseEndToEnd(t *testing.T) {
	rep, err := RunShowcase()
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if rep.RadiusHits < 2 {
		t.Fatalf("expected at least 2 radius hits, got %d", rep.RadiusHits)
	}
	if len(rep.GeofenceTransitions) != 2 || rep.GeofenceTransitions[0].Transition != "enter" || rep.GeofenceTransitions[1].Transition != "exit" {
		t.Fatalf("expected [enter, exit] geofence transitions, got %+v", rep.GeofenceTransitions)
	}
}
