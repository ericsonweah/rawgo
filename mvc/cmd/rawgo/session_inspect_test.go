package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestSessionInspectCLISelfTestAndJSON(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"session-inspect", "--self-test"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("session-inspect --self-test exited %d: stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}
	if !strings.Contains(stdout.String(), "session-inspect self-test: PASS") {
		t.Fatalf("unexpected stdout: %s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"session-inspect", "--self-test", "--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("session-inspect --self-test --json exited %d: stderr=%s", code, stderr.String())
	}
	var rep sessionInspectReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("decode JSON report: %v (raw=%s)", err, stdout.String())
	}
	if rep.Status != "OK" || rep.ConcurrentCASWriters != 16 || rep.MergedRedisVersion != 17 || rep.MergedSQLiteVersion != 17 || !rep.StrictConflictChecked || !rep.FleetEpochChecked {
		t.Fatalf("unexpected session-inspect report: %+v", rep)
	}
}
