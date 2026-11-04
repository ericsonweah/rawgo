package main

import (
	"context"
	"flag"
	"os"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	workerRole := flag.String("worker", "", "Internal child worker role")
	flag.Parse()
	if *workerRole != "" {
		os.Exit(runChildWorkerRole(*workerRole))
	}
	os.Exit(m.Run())
}

func TestShowcaseEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	summary, err := RunShowcase(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if len(summary.DependencyWaves) != 3 {
		t.Fatalf("expected 3 dependency waves, got %d", len(summary.DependencyWaves))
	}
	if summary.InitialInstanceCount != 4 { // schema-migrate + cache-node + 2x api-worker
		t.Fatalf("expected 4 initial instances, got %d", summary.InitialInstanceCount)
	}
	if summary.ScaledInstanceCount != 5 { // schema-migrate + cache-node + 3x api-worker
		t.Fatalf("expected 5 scaled instances, got %d", summary.ScaledInstanceCount)
	}
	if !summary.RollingRestarted {
		t.Fatalf("expected RollingRestarted=true")
	}
	for _, st := range summary.ControlPlaneStatuses {
		if st.TemplateName == "api-worker" && st.Spec.Env["API_SIGNING_SECRET"] != "[REDACTED]" {
			t.Fatalf("expected secret env variable redacted in control plane status, got %q", st.Spec.Env["API_SIGNING_SECRET"])
		}
	}
}
