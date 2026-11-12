package main

import (
	"strings"
	"testing"
)

func TestRunDemo(t *testing.T) {
	protoVer, status, resJSON, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if protoVer != "2025-03-26" {
		t.Fatalf("expected negotiated protocol 2025-03-26, got %q", protoVer)
	}
	if status != "verified-paid" {
		t.Fatalf("expected sampled status verified-paid, got %q", status)
	}
	if !strings.Contains(resJSON, `"ORD-900"`) {
		t.Fatalf("unexpected resource JSON: %s", resJSON)
	}
}
