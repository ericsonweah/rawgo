package main

import "testing"

func TestRunDemo(t *testing.T) {
	s, d, err := runDemo()
	if err != nil || s != 350 || d != 250 {
		t.Fatalf("unexpected stm demo output: s=%d d=%d err=%v", s, d, err)
	}
}
