package main

import "testing"

func TestFMIndexShowcase(t *testing.T) {
	res, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if res["count"] != 3 || res["myers_edit_dist"] != 2 {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
