package main

import "testing"

func TestRunDemo(t *testing.T) {
	owner, bucket, moves := runDemo()
	if owner == "" || bucket < 0 || bucket >= 8 || moves <= 0 {
		t.Fatalf("unexpected sharding demo output: owner=%q bucket=%d moves=%d", owner, bucket, moves)
	}
}
