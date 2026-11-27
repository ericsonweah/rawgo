package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/twopc"
)

func TestRunDemo(t *testing.T) {
	st, walLen, err := runDemo()
	if err != nil || st != twopc.StateCommitted || walLen < 3 {
		t.Fatalf("unexpected twopc demo output: state=%s wal=%d err=%v", st, walLen, err)
	}
}
