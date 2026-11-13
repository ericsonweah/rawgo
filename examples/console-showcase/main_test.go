package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/console"
)

func TestConsoleShowcaseAndDirectBusinessReuse(t *testing.T) {
	ctx := context.Background()

	// 1. Run the full showcase workflow
	summary, err := RunShowcase(ctx)
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if !strings.Contains(summary.TextOutput, "deployed v1.0.0 to us-east") {
		t.Fatalf("unexpected TextOutput: %s", summary.TextOutput)
	}
	if summary.JSONEnvelope == nil || !summary.JSONEnvelope.OK {
		t.Fatalf("expected valid JSONEnvelope, got %+v", summary.JSONEnvelope)
	}
	if summary.NDJSONLines != 2 {
		t.Fatalf("expected 2 NDJSON lines, got %d", summary.NDJSONLines)
	}
	if len(summary.CompletionCandidates) != 2 {
		t.Fatalf("expected 2 edge-* completion candidates, got %+v", summary.CompletionCandidates)
	}
	if summary.ActiveLocksAfterRun != 0 {
		t.Fatalf("expected 0 active session locks after cleanup hooks, got %d", summary.ActiveLocksAfterRun)
	}

	// 2. Direct reusable business service calls without CLI wrapper
	svc := NewReleaseCatalogService()
	directRec, err := svc.CreateRelease(ctx, CreateReleaseInput{
		Tenant:   "org-direct",
		Version:  "v2.0.0",
		Region:   "us-west",
		Channel:  "stable",
		Replicas: 4,
	})
	if err != nil {
		t.Fatalf("direct CreateRelease failed: %v", err)
	}
	if directRec.Version != "v2.0.0" {
		t.Fatalf("unexpected direct release version: %s", directRec.Version)
	}

	// 3. CLI reusing the exact same service with injected streams (list, rollback confirmation, validation failure)
	app := NewReleaseCLI(svc)
	var out, errBuf bytes.Buffer
	resList := app.Execute(ctx, console.RunRequest{
		Args:   []string{"--tenant=org-direct", "releases", "ls", "--format=json"},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if resList.ExitCode != console.ExitOK {
		t.Fatalf("releases ls failed: %v", resList.Err)
	}
	var env console.ResponseEnvelope
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("invalid JSON from releases ls: %v", err)
	}

	// Interactive rollback confirmation via injected Stdin
	out.Reset()
	errBuf.Reset()
	resRollback := app.Execute(ctx, console.RunRequest{
		Args:   []string{"--tenant=org-direct", "releases", "rollback", "v1.9.0"},
		Stdin:  strings.NewReader("yes\n"),
		Stdout: &out,
		Stderr: &errBuf,
	})
	if resRollback.ExitCode != console.ExitOK || !strings.Contains(out.String(), "rolled back org-direct to v1.9.0") {
		t.Fatalf("unexpected rollback result: exit=%d out=%q err=%v", resRollback.ExitCode, out.String(), resRollback.Err)
	}

	// Non-interactive rollback without --yes fails clearly with ErrNonInteractive
	resRollbackNI := app.Execute(ctx, console.RunRequest{
		Args:           []string{"--tenant=org-direct", "releases", "rollback", "v1.9.0"},
		NonInteractive: true,
	})
	if !errors.Is(resRollbackNI.Err, console.ErrNonInteractive) {
		t.Fatalf("expected ErrNonInteractive when NonInteractive=true without --yes, got %v", resRollbackNI.Err)
	}

	// Validation failure still runs LIFO cleanup (ActiveLocks == 0)
	resInvalid := app.Execute(ctx, console.RunRequest{
		Args: []string{"releases", "create", "invalid-ver-no-v"},
	})
	if resInvalid.ExitCode != console.ExitUsage {
		t.Fatalf("expected ExitUsage (2) for invalid version, got %d", resInvalid.ExitCode)
	}
	if svc.ActiveLocks() != 0 {
		t.Fatalf("expected LIFO cleanup to release lock after handler validation failure, got %d locks", svc.ActiveLocks())
	}
}
