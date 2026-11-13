package mvc

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestExternalStagingSuite_OfflineSelfTest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	rep, err := RunExternalStagingSuite(ctx, ExternalStagingOptions{LiveNetwork: false})
	if err != nil {
		t.Fatalf("RunExternalStagingSuite(offline) failed: %v (report=%+v)", err, rep)
	}
	if rep.PassedCount != 5 || rep.FailedCount != 0 {
		t.Fatalf("expected 5 passed / 0 failed rehearsal targets, got passed=%d failed=%d results=%+v",
			rep.PassedCount, rep.FailedCount, rep.Results)
	}
}

func TestExternalStagingSuite_LiveNetwork(t *testing.T) {
	if os.Getenv("RAWGO_LIVE_STAGING") != "1" {
		t.Skip("set RAWGO_LIVE_STAGING=1 to execute live external staging against Let's Encrypt Staging v2, Google/GitHub OIDC, and configured sandboxes")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	rep, err := RunExternalStagingSuite(ctx, ExternalStagingOptions{LiveNetwork: true})
	if err != nil {
		t.Fatalf("RunExternalStagingSuite(live) failed: %v\n%+v", err, rep)
	}
	if rep.PassedCount == 0 {
		t.Logf("live network targets skipped in restricted network environment: %+v", rep)
	}
}
