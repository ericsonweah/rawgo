package main

import "testing"

func TestRunDemo(t *testing.T) {
	tau, ok, err := runDemo()
	if err != nil || !ok || tau == 0 {
		t.Fatalf("unexpected zkp demo output: tau=%d ok=%v err=%v", tau, ok, err)
	}
}
