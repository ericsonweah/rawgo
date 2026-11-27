package main

import "testing"

func TestSpatialShowcase(t *testing.T) {
	res, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if res["nearest"] != "zone-alpha" || res["clipped_area"] != 25.0 || res["triangle_count"] != 2 {
		t.Fatalf("unexpected spatial showcase result: %+v", res)
	}
}
