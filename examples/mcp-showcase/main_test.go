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
	if protoVer != "2025-06-18" {
		t.Fatalf("expected current default protocol 2025-06-18, got %q", protoVer)
	}
	if status != "verified-paid" {
		t.Fatalf("expected sampled status verified-paid, got %q", status)
	}
	if !strings.Contains(resJSON, `"ORD-900"`) {
		t.Fatalf("unexpected resource JSON: %s", resJSON)
	}
}

func TestExplicitProtocolNegotiation(t *testing.T) {
	for _, version := range []string{"2025-03-26", "2025-06-18"} {
		t.Run(version, func(t *testing.T) {
			got, status, resource, err := runDemoWithProtocol(version)
			if err != nil || got != version || status != "verified-paid" || !strings.Contains(resource, `"ORD-900"`) {
				t.Fatalf("requested %s, negotiated %s, status=%s resource=%s error=%v", version, got, status, resource, err)
			}
		})
	}
}
