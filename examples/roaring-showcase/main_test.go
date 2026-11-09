package main

import (
	"reflect"
	"testing"
)

func TestRunDemo(t *testing.T) {
	hits, card, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if !reflect.DeepEqual(hits, []uint32{1, 3}) || card != 103 {
		t.Fatalf("unexpected demo output: hits=%v card=%d", hits, card)
	}
}
