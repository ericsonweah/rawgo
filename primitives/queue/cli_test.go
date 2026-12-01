package queue_test

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/queue"
)

func TestQueueStandaloneCLI(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := queue.RunCLI(context.Background(), []string{"self-test", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("queue.RunCLI self-test failed code=%d stderr=%s", code, stderr.String())
	}
	var rep queue.QueueSelfTestReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil || !rep.OK || !rep.DistributedFencingBlocked {
		t.Fatalf("unexpected queue self-test report: %+v err=%v", rep, err)
	}
}
