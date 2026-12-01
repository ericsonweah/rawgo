package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestQueueInspectCLISelfTestAndJSON(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"queue-inspect", "--self-test"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("queue-inspect --self-test exited %d: stderr=%s stdout=%s", code, stderr.String(), stdout.String())
	}
	if !strings.Contains(stdout.String(), "queue-inspect self-test: PASS") {
		t.Fatalf("unexpected stdout: %s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"queue-inspect", "--self-test", "--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("queue-inspect --self-test --json exited %d: stderr=%s", code, stderr.String())
	}
	var rep queueInspectReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("decode JSON report: %v (raw=%s)", err, stdout.String())
	}
	if rep.Status != "OK" || rep.RedisCompletedJobs != 16 || rep.SQLiteCompletedJobs != 16 || rep.DuplicateExecutions != 0 || rep.FencedCronLeaseWinners != 1 {
		t.Fatalf("unexpected queue-inspect report: %+v", rep)
	}
}
