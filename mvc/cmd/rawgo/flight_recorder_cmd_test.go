package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/telemetry"
)

func TestFlightRecorderCLI(t *testing.T) {
	var outBuf, errBuf bytes.Buffer
	if code := Run([]string{"flight-recorder", "--self-test", "--json"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("rawgo flight-recorder --self-test --json failed (%d): %s", code, errBuf.String())
	}
	var report map[string]any
	if err := json.Unmarshal(outBuf.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, outBuf.String())
	}
	if report["ok"] != true || report["retroactive_spans"] != float64(2) {
		t.Fatalf("unexpected report: %+v", report)
	}

	bundlePath := filepath.Join(t.TempDir(), "test.rfrec.gz")
	snap := telemetry.FlightSnapshot{
		Version:    "rfrec/v1",
		ID:         "frec_test_1",
		Reason:     "unit_test",
		CapturedAt: time.Now().UTC(),
		Vitals:     telemetry.CaptureRuntimeVitals(),
	}
	if err := telemetry.WriteFlightSnapshotGzip(bundlePath, snap); err != nil {
		t.Fatal(err)
	}

	outBuf.Reset()
	errBuf.Reset()
	if code := Run([]string{"flight-recorder", "--inspect", bundlePath, "--json"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("rawgo flight-recorder --inspect failed (%d): %s", code, errBuf.String())
	}
}
