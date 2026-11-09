package main

import "testing"

func TestRunDemo(t *testing.T) {
	obj, assign, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if obj != 40.0 || assign["primary"] == assign["secondary"] {
		t.Fatalf("unexpected demo result: obj=%v assign=%v", obj, assign)
	}
}
