package main

import (
	"strings"
	"testing"
)

func TestMeshShowcase(t *testing.T) {
	out, err := RunMeshShowcase()
	if err != nil {
		t.Fatalf("RunMeshShowcase failed: %v", err)
	}
	if !strings.Contains(out, "payload=replicate-log-idx-99") || !strings.Contains(out, "epoch=2") {
		t.Fatalf("unexpected showcase output: %s", out)
	}
}
