package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBookingInspectCLISelfTestAndICSOperations(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"booking-inspect", "--self-test"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("booking-inspect --self-test exited %d: stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}
	if !strings.Contains(stdout.String(), "booking-inspect OK:") {
		t.Fatalf("unexpected stdout: %s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"booking-inspect", "--self-test", "--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("booking-inspect --self-test --json exited %d: stderr=%s", code, stderr.String())
	}
	var rep bookingInspectReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("decode JSON report: %v (raw=%s)", err, stdout.String())
	}
	if rep.Status != "ok" || !rep.DSTVerified || rep.ConcurrentSlotWinners != 1 || rep.ExpiredHoldsSwept != 1 || !rep.LedgerBalanced {
		t.Fatalf("unexpected booking-inspect report: %+v", rep)
	}

	// Verify operational CLI flags: --import-ics, --export-ics, --sweep-holds
	dir := t.TempDir()
	stateFile := filepath.Join(dir, "state.json")
	inICS := filepath.Join(dir, "in.ics")
	outICS := filepath.Join(dir, "out.ics")
	sampleICS := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//RawGo//Test//EN\r\nBEGIN:VEVENT\r\nUID:cli-imp-1@rawgo\r\nDTSTAMP:20261201T000000Z\r\nDTSTART:20261215T140000Z\r\nDTEND:20261215T150000Z\r\nSUMMARY:CLI Imported Townhall\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	if err := os.WriteFile(inICS, []byte(sampleICS), 0o600); err != nil {
		t.Fatalf("write sample .ics: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	code = Run([]string{
		"booking-inspect",
		"--state", stateFile,
		"--import-ics", inICS,
		"--export-ics", outICS,
		"--sweep-holds",
		"--json",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("booking-inspect operational CLI exited %d: stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}
	exportedBytes, err := os.ReadFile(outICS)
	if err != nil || !bytes.Contains(exportedBytes, []byte("CLI Imported Townhall")) {
		t.Fatalf("expected exported .ics to contain imported event, err=%v body=%s", err, string(exportedBytes))
	}
}
