package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestLoggerInspectCLI(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"logger-inspect", "--self-test", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("logger-inspect --self-test failed code=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"status": "ok"`) {
		t.Fatalf("unexpected logger-inspect --self-test output: %s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"logger-inspect", "--redact", "Bearer sk_live_abcdef1234567890"}, &stdout, &stderr); code != 0 {
		t.Fatalf("logger-inspect --redact failed code=%d stderr=%s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "sk_live_") {
		t.Fatalf("expected secret scrubbed, got %s", stdout.String())
	}
}
