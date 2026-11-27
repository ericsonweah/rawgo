package main

import "testing"

func TestActorShowcase(t *testing.T) {
	out, err := RunShowcase()
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if out != "before_restart=10 after_restart=5" {
		t.Fatalf("unexpected showcase output: %q", out)
	}
}
