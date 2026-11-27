package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/store"
)

func newTestOperationsApp(t *testing.T) *App {
	t.Helper()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGoOpsTest")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	app, err := New(Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	t.Cleanup(func() {
		_ = app.Shutdown(context.Background())
	})
	return app
}

func TestMVCRequestLifetimeSeparationAndMultiTenantAuthorization(t *testing.T) {
	app := newTestOperationsApp(t)

	app.Queue.Register("site.release.deploy", func(jctx context.Context, job queue.Job) error {
		if err := queue.RecordStep(jctx, "fetch-artifact", "completed", "fetched release artifact"); err != nil {
			return err
		}
		queue.ReportProgress(jctx, 50, "artifact verified")
		if err := queue.BeginExternalEffect(jctx, "activate-symlink", "switch current release symlink", nil); err != nil {
			return err
		}
		if err := queue.CompleteExternalEffect(jctx, "activate-symlink", "release-20261105", nil); err != nil {
			return err
		}
		return queue.RecordStep(jctx, "reload-php-fpm", "completed", "reloaded php-fpm gracefully")
	})

	acmeActor := OperationActor{
		SubjectID: "user-alice",
		TenantID:  "org-acme",
		Roles:     []string{"deployer"},
	}
	globexActor := OperationActor{
		SubjectID: "user-mallory",
		TenantID:  "org-globex",
		Roles:     []string{"deployer"},
	}

	// Create a short-lived HTTP request context that we cancel immediately after submission
	reqCtx, cancelHTTPRequest := context.WithCancel(context.Background())
	reqCtx = observe.WithCorrelationID(reqCtx, "corr-http-req-77")
	reqCtx = WithOperationActor(reqCtx, acmeActor)

	acceptedJob, err := app.SubmitManagedOperation(reqCtx, ManagedOperationRequest{
		JobType:        "site.release.deploy",
		TenantID:       "org-acme",
		ResourceType:   "site",
		ResourceID:     "wp-prod-1",
		Action:         "deploy",
		ConflictPolicy: queue.ConflictReject,
		Payload:        map[string]any{"commit": "a1b2c3d"},
	})
	if err != nil {
		t.Fatalf("SubmitManagedOperation failed: %v", err)
	}

	// Cancel the originating HTTP request context immediately after 202 acceptance!
	cancelHTTPRequest()

	// Verify cross-tenant authorization blocks org-globex across all 5 operational surfaces:
	globexCtx := WithOperationActor(context.Background(), globexActor)

	// Surface 1: Cross-tenant submission into org-acme
	if _, err := app.SubmitManagedOperation(globexCtx, ManagedOperationRequest{
		JobType:      "site.release.deploy",
		TenantID:     "org-acme",
		ResourceType: "site",
		ResourceID:   "wp-prod-1",
		Action:       "deploy",
	}); !errors.Is(err, ErrOperationForbidden) {
		t.Fatalf("expected cross-tenant submission to fail with ErrOperationForbidden, got %v", err)
	}

	// Surface 2: Cross-tenant status inspection
	if _, err := app.InspectManagedOperation(globexCtx, acceptedJob.ID); !errors.Is(err, ErrOperationForbidden) {
		t.Fatalf("expected cross-tenant InspectManagedOperation to fail with ErrOperationForbidden, got %v", err)
	}

	// Surface 3: Cross-tenant cancellation
	if _, err := app.CancelManagedOperation(globexCtx, acceptedJob.ID, "malicious cancel"); !errors.Is(err, ErrOperationForbidden) {
		t.Fatalf("expected cross-tenant CancelManagedOperation to fail with ErrOperationForbidden, got %v", err)
	}

	// Surface 4: Cross-tenant event log retrieval
	if _, err := app.ManagedOperationEvents(globexCtx, acceptedJob.ID, 0); !errors.Is(err, ErrOperationForbidden) {
		t.Fatalf("expected cross-tenant ManagedOperationEvents to fail with ErrOperationForbidden, got %v", err)
	}

	// Surface 5: Cross-tenant live stream subscription
	if _, _, err := app.SubscribeManagedOperation(globexCtx, acceptedJob.ID, 0, 16); !errors.Is(err, ErrOperationForbidden) {
		t.Fatalf("expected cross-tenant SubscribeManagedOperation to fail with ErrOperationForbidden, got %v", err)
	}

	// Now process the job in background worker and prove cancelling reqCtx did NOT abort the job!
	ran, err := app.Queue.ProcessNext(context.Background())
	if err != nil || !ran {
		t.Fatalf("expected background job to execute despite cancelled HTTP request context: ran=%v err=%v", ran, err)
	}

	acmeCtx := WithOperationActor(context.Background(), acmeActor)
	completed, err := app.InspectManagedOperation(acmeCtx, acceptedJob.ID)
	if err != nil {
		t.Fatalf("InspectManagedOperation by owning tenant failed: %v", err)
	}
	if completed.Status != queue.StatusCompleted {
		t.Fatalf("expected job status %q, got %q", queue.StatusCompleted, completed.Status)
	}
	if completed.CorrelationID != "corr-http-req-77" || completed.CreatedBy != "user-alice" {
		t.Fatalf("expected CorrelationID and CreatedBy propagated, got %+v", completed)
	}

	events, err := app.ManagedOperationEvents(acmeCtx, acceptedJob.ID, 0)
	if err != nil || len(events) == 0 {
		t.Fatalf("expected owning tenant to read operation events, got len=%d err=%v", len(events), err)
	}
}

func TestMVCSupervisedSubprocessExecutionAndMidFlightCancellation(t *testing.T) {
	app := newTestOperationsApp(t)

	acmeActor := OperationActor{
		SubjectID: "user-devops",
		TenantID:  "org-acme",
		Roles:     []string{"devops"},
	}
	acmeCtx := WithOperationActor(context.Background(), acmeActor)

	subprocStarted := make(chan struct{})
	var spawnedPID int

	app.Queue.Register("server.provision.script", func(jctx context.Context, job queue.Job) error {
		// Step 1: fast command that succeeds and streams stdout
		res1, err := app.RunSupervisedStepCommand(jctx, SupervisedStepCommandSpec{
			StepName: "preflight-check",
			Command:  "/bin/sh",
			Args:     []string{"-c", "echo 'preflight: kernel ok'; echo 'preflight: disk ok'"},
		})
		if err != nil {
			return err
		}
		if !strings.Contains(res1.Stdout, "preflight: kernel ok") {
			t.Errorf("expected preflight stdout captured, got %q", res1.Stdout)
		}

		// Step 2: long-running command that spawns a child sleep and waits; we cancel it mid-flight
		close(subprocStarted)
		res2, err := app.RunSupervisedStepCommand(jctx, SupervisedStepCommandSpec{
			StepName:    "install-packages",
			Command:     "/bin/sh",
			Args:        []string{"-c", "echo 'installing nginx...'; sleep 30"},
			GracePeriod: 200 * time.Millisecond,
		})
		spawnedPID = res2.PID
		return err
	})

	job, err := app.SubmitManagedOperation(acmeCtx, ManagedOperationRequest{
		JobType:        "server.provision.script",
		TenantID:       "org-acme",
		ResourceType:   "server",
		ResourceID:     "srv-nyc-01",
		Action:         "provision",
		ConflictPolicy: queue.ConflictReject,
	})
	if err != nil {
		t.Fatalf("SubmitManagedOperation failed: %v", err)
	}

	workerDone := make(chan error, 1)
	go func() {
		_, err := app.Queue.ProcessNext(context.Background())
		workerDone <- err
	}()

	<-subprocStarted
	// Give /bin/sh a brief moment to start its child sleep process
	time.Sleep(60 * time.Millisecond)

	cancellingSnap, err := app.CancelManagedOperation(acmeCtx, job.ID, "aborting server provision during package install")
	if err != nil {
		t.Fatalf("CancelManagedOperation failed: %v", err)
	}
	if cancellingSnap.Status != queue.StatusCancelling && cancellingSnap.Status != queue.StatusCancelled {
		t.Fatalf("expected status cancelling or cancelled immediately after CancelManagedOperation, got %q", cancellingSnap.Status)
	}

	if err := <-workerDone; err != nil {
		t.Fatalf("ProcessNext returned error: %v", err)
	}

	finalSnap, err := app.InspectManagedOperation(acmeCtx, job.ID)
	if err != nil {
		t.Fatalf("InspectManagedOperation failed: %v", err)
	}
	if finalSnap.Status != queue.StatusCancelled {
		t.Fatalf("expected final status %q after subprocess termination, got %q", queue.StatusCancelled, finalSnap.Status)
	}
	if !finalSnap.CancelAcknowledged {
		t.Fatalf("expected CancelAcknowledged=true after supervised subprocess exited")
	}

	// Verify the subprocess process group was completely terminated (ESRCH on Unix)
	if spawnedPID > 0 {
		if err := isSupervisedProcessGroupDead(spawnedPID); err != nil {
			t.Fatalf("expected process group -%d to be dead, got %v", spawnedPID, err)
		}
	}
}

func TestMVCHTTPEndpointsAndReconnectableSSEStream(t *testing.T) {
	app := newTestOperationsApp(t)

	// Middleware to bind actor from X-Actor-ID and X-Tenant-ID headers for testing HTTP endpoints
	app.Router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			actorID := strings.TrimSpace(r.Header.Get("X-Actor-ID"))
			tenantID := strings.TrimSpace(r.Header.Get("X-Tenant-ID"))
			if actorID != "" {
				r = r.WithContext(WithOperationActor(r.Context(), OperationActor{
					SubjectID: actorID,
					TenantID:  tenantID,
					Roles:     []string{"operator"},
				}))
			}
			next.ServeHTTP(w, r)
		})
	})
	app.MountManagedOperationEndpoints("/api/operations")

	// Second unrelated general-purpose workflow: Healthcare EDI Claims Export
	app.Queue.Register("healthcare.claims.export", func(jctx context.Context, job queue.Job) error {
		if err := queue.RecordStep(jctx, "scrub-phi", "completed", "validated HIPAA EDI 837 segments"); err != nil {
			return err
		}
		queue.ReportProgress(jctx, 60, "scrubbed 420 claim records")
		if err := queue.RecordStep(jctx, "write-edi-archive", "completed", "archived batch edi-2026-11.x12"); err != nil {
			return err
		}
		return nil
	})

	ctx := WithOperationActor(context.Background(), OperationActor{
		SubjectID: "claims-bot",
		TenantID:  "hospital-mercy",
	})
	job, err := app.SubmitManagedOperation(ctx, ManagedOperationRequest{
		JobType:        "healthcare.claims.export",
		TenantID:       "hospital-mercy",
		ResourceType:   "claims-batch",
		ResourceID:     "2026-11",
		Action:         "export",
		ConflictPolicy: queue.ConflictSerialize,
	})
	if err != nil {
		t.Fatalf("SubmitManagedOperation failed: %v", err)
	}

	if _, err := app.Queue.ProcessNext(context.Background()); err != nil {
		t.Fatalf("ProcessNext failed: %v", err)
	}

	// 1. Cross-tenant HTTP detail check -> 403 Forbidden
	reqForbidden := httptest.NewRequest(http.MethodGet, "/api/operations/detail?id="+job.ID, nil)
	reqForbidden.Header.Set("X-Actor-ID", "other-user")
	reqForbidden.Header.Set("X-Tenant-ID", "hospital-rival")
	// Simulate a tenant already authorized by the application boundary.
	reqForbidden = reqForbidden.WithContext(store.WithTenant(reqForbidden.Context(), "hospital-rival"))
	recForbidden := httptest.NewRecorder()
	app.Router.ServeHTTP(recForbidden, reqForbidden)
	if recForbidden.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for rival tenant, got %d (%s)", recForbidden.Code, recForbidden.Body.String())
	}

	// 2. Owning tenant HTTP detail check -> 200 OK
	reqOK := httptest.NewRequest(http.MethodGet, "/api/operations/detail?id="+job.ID, nil)
	reqOK.Header.Set("X-Actor-ID", "claims-bot")
	reqOK.Header.Set("X-Tenant-ID", "hospital-mercy")
	// Simulate a tenant already authorized by the application boundary.
	reqOK = reqOK.WithContext(store.WithTenant(reqOK.Context(), "hospital-mercy"))
	recOK := httptest.NewRecorder()
	app.Router.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for owning tenant, got %d (%s)", recOK.Code, recOK.Body.String())
	}

	// 3. Reconnectable SSE stream with Last-Event-ID cursor
	reqSSE := httptest.NewRequest(http.MethodGet, "/api/operations/stream?id="+job.ID, nil)
	reqSSE.Header.Set("X-Actor-ID", "claims-bot")
	reqSSE.Header.Set("X-Tenant-ID", "hospital-mercy")
	// Simulate a tenant already authorized by the application boundary.
	reqSSE = reqSSE.WithContext(store.WithTenant(reqSSE.Context(), "hospital-mercy"))
	reqSSE.Header.Set("Last-Event-ID", "2")
	recSSE := httptest.NewRecorder()
	app.Router.ServeHTTP(recSSE, reqSSE)
	if recSSE.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from SSE stream, got %d", recSSE.Code)
	}
	sseBody := recSSE.Body.String()
	if strings.Contains(sseBody, "id: 1\n") || strings.Contains(sseBody, "id: 2\n") {
		t.Fatalf("expected SSE stream with Last-Event-ID=2 to skip events 1 and 2, got:\n%s", sseBody)
	}
	if !strings.Contains(sseBody, "event: job.completed") {
		t.Fatalf("expected SSE stream to replay through job.completed, got:\n%s", sseBody)
	}

	// 4. Test HTTP cancel endpoint on a pending job
	jobPending, err := app.SubmitManagedOperation(ctx, ManagedOperationRequest{
		JobType:        "healthcare.claims.export",
		TenantID:       "hospital-mercy",
		ResourceType:   "claims-batch",
		ResourceID:     "2026-12",
		Action:         "export",
		ConflictPolicy: queue.ConflictSerialize,
	})
	if err != nil {
		t.Fatalf("SubmitManagedOperation pending failed: %v", err)
	}
	cancelPayload, _ := json.Marshal(map[string]string{
		"id":     jobPending.ID,
		"reason": "batch superseded by corrected EDI file",
	})
	reqCancel := httptest.NewRequest(http.MethodPost, "/api/operations/cancel", bytes.NewReader(cancelPayload))
	requesttest.AddCSRF(t, app.CSRF, reqCancel)
	reqCancel.Header.Set("X-Actor-ID", "claims-bot")
	reqCancel.Header.Set("X-Tenant-ID", "hospital-mercy")
	// Simulate a tenant already authorized by the application boundary.
	reqCancel = reqCancel.WithContext(store.WithTenant(reqCancel.Context(), "hospital-mercy"))
	recCancel := httptest.NewRecorder()
	app.Router.ServeHTTP(recCancel, reqCancel)
	if recCancel.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/operations/cancel, got %d (%s)", recCancel.Code, recCancel.Body.String())
	}
}

func TestMVCSupervisedSubprocessBoundedOutputGrandchildPipeAndSIGKILLEscalation(t *testing.T) {
	app := newTestOperationsApp(t)
	acmeCtx := WithOperationActor(context.Background(), OperationActor{
		SubjectID: "user-sre",
		TenantID:  "org-acme",
		Roles:     []string{"sre"},
	})

	var step1Res, step2Res SupervisedStepCommandResult
	sigtermIgnoredStarted := make(chan struct{})
	var sigtermIgnoredPID int

	app.Queue.Register("ops.hardening.subproc", func(jctx context.Context, job queue.Job) error {
		// 1. Single line > 100 KiB + total multi-line output > 8 KiB + background grandchild keeping pipe FD open
		r1, err := app.RunSupervisedStepCommand(jctx, SupervisedStepCommandSpec{
			StepName:          "noisy-grandchild-step",
			Command:           "/bin/sh",
			Args:              []string{"-c", "for i in 1 2 3 4 5 6; do dd if=/dev/zero bs=1024 count=20 2>/dev/null | tr '\\0' 'A'; printf '\\n'; done; (sleep 20) & echo 'child-done'"},
			MaxLineBytes:      2048,
			MaxOutputBytes:    8192,
			PipeDrainDeadline: 120 * time.Millisecond,
		})
		if err != nil {
			return err
		}
		step1Res = r1

		// 2. Process that traps SIGTERM and ignores it; cancellation must escalate to SIGKILL (-pgid)
		close(sigtermIgnoredStarted)
		r2, err := app.RunSupervisedStepCommand(jctx, SupervisedStepCommandSpec{
			StepName:          "sigterm-ignoring-step",
			Command:           "/bin/sh",
			Args:              []string{"-c", "trap '' TERM; sleep 30"},
			GracePeriod:       100 * time.Millisecond,
			PipeDrainDeadline: 100 * time.Millisecond,
		})
		step2Res = r2
		sigtermIgnoredPID = r2.PID
		return err
	})

	job, err := app.SubmitManagedOperation(acmeCtx, ManagedOperationRequest{
		JobType:        "ops.hardening.subproc",
		TenantID:       "org-acme",
		ResourceType:   "node",
		ResourceID:     "node-01",
		Action:         "verify",
		ConflictPolicy: queue.ConflictReject,
	})
	if err != nil {
		t.Fatalf("SubmitManagedOperation failed: %v", err)
	}

	workerDone := make(chan error, 1)
	go func() {
		_, err := app.Queue.ProcessNext(context.Background())
		workerDone <- err
	}()

	select {
	case <-sigtermIgnoredStarted:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for step 1 (bounded output + grandchild pipe drain) to finish")
	}

	// Verify Step 1 bounded long-line and total output and did not hang on grandchild pipe
	if step1Res.LinesTruncated < 1 {
		t.Fatalf("expected long 100 KiB line to be truncated, got LinesTruncated=%d", step1Res.LinesTruncated)
	}
	if len(step1Res.Stdout) > 8192 {
		t.Fatalf("expected retained Stdout <= 8192 bytes, got %d", len(step1Res.Stdout))
	}
	if !step1Res.StdoutTruncated {
		t.Fatalf("expected StdoutTruncated=true when output exceeds MaxOutputBytes")
	}

	// Give the SIGTERM-ignoring shell a moment to install its trap
	time.Sleep(60 * time.Millisecond)

	if _, err := app.CancelManagedOperation(acmeCtx, job.ID, "escalate to sigkill"); err != nil {
		t.Fatalf("CancelManagedOperation failed: %v", err)
	}

	select {
	case err := <-workerDone:
		if err != nil {
			t.Fatalf("ProcessNext failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for SIGKILL escalation on SIGTERM-ignoring process")
	}

	if !step2Res.Terminated {
		t.Fatalf("expected step2Res.Terminated=true")
	}
	if sigtermIgnoredPID > 0 {
		if err := isSupervisedProcessGroupDead(sigtermIgnoredPID); err != nil {
			t.Fatalf("expected SIGTERM-ignoring process group -%d to be dead after SIGKILL escalation, got %v", sigtermIgnoredPID, err)
		}
	}
}

func TestMVCSSEStreamGapDetectionAndTerminalStateFallback(t *testing.T) {
	app := newTestOperationsApp(t)
	app.Router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r = r.WithContext(WithOperationActor(r.Context(), OperationActor{
				SubjectID: "user-ops",
				TenantID:  "org-acme",
				Roles:     []string{"operator"},
			}))
			next.ServeHTTP(w, r)
		})
	})
	app.MountManagedOperationEndpoints("/api/operations")

	// Replace queue with a tight retention window (MaxEventsPerJob: 5) to trigger cursor truncation
	smallQ, err := queue.New(queue.Options{
		MaxEventsPerJob: 5,
	})
	if err != nil {
		t.Fatalf("queue.New failed: %v", err)
	}
	app.Queue = smallQ

	app.Queue.Register("ops.chatty.job", func(jctx context.Context, job queue.Job) error {
		for i := 1; i <= 12; i++ {
			_ = queue.AppendLog(jctx, "chatty", "log line", nil)
		}
		return nil
	})

	ctx := WithOperationActor(context.Background(), OperationActor{
		SubjectID: "user-ops",
		TenantID:  "org-acme",
	})
	job, err := app.SubmitManagedOperation(ctx, ManagedOperationRequest{
		JobType:      "ops.chatty.job",
		TenantID:     "org-acme",
		ResourceType: "dataset",
		ResourceID:   "ds-1",
	})
	if err != nil {
		t.Fatalf("SubmitManagedOperation failed: %v", err)
	}
	if _, err := app.Queue.ProcessNext(context.Background()); err != nil {
		t.Fatalf("ProcessNext failed: %v", err)
	}

	// 1. Query /api/operations/events with stale cursor after_seq=1 -> Truncated must be true
	reqEvents := httptest.NewRequest(http.MethodGet, "/api/operations/events?id="+job.ID+"&after_seq=1", nil)
	recEvents := httptest.NewRecorder()
	app.Router.ServeHTTP(recEvents, reqEvents)
	if recEvents.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", recEvents.Code)
	}
	var win queue.JobEventWindow
	if err := json.NewDecoder(recEvents.Body).Decode(&win); err != nil {
		t.Fatalf("decode JobEventWindow failed: %v", err)
	}
	if !win.Truncated || win.OldestRetainedSeq <= 2 || !win.Terminal {
		t.Fatalf("expected Truncated=true, OldestRetainedSeq>2, Terminal=true, got %+v", win)
	}

	// 2. Connect to SSE /api/operations/stream with stale Last-Event-ID=1 -> must receive event: stream.gap and event: job.completed
	reqSSE := httptest.NewRequest(http.MethodGet, "/api/operations/stream?id="+job.ID, nil)
	reqSSE.Header.Set("Last-Event-ID", "1")
	recSSE := httptest.NewRecorder()
	app.Router.ServeHTTP(recSSE, reqSSE)
	sseBody := recSSE.Body.String()
	if !strings.Contains(sseBody, "event: stream.gap") {
		t.Fatalf("expected SSE stream to emit event: stream.gap on truncated cursor, got:\n%s", sseBody)
	}
	if !strings.Contains(sseBody, "event: job.completed") {
		t.Fatalf("expected SSE stream to include terminal event: job.completed, got:\n%s", sseBody)
	}

	// 3. Connect to SSE /api/operations/stream with future cursor after_seq=999 -> must emit stream.gap and operation.state
	reqFuture := httptest.NewRequest(http.MethodGet, "/api/operations/stream?id="+job.ID+"&after_seq=999", nil)
	recFuture := httptest.NewRecorder()
	app.Router.ServeHTTP(recFuture, reqFuture)
	futureBody := recFuture.Body.String()
	if !strings.Contains(futureBody, "event: stream.gap") || !strings.Contains(futureBody, "event: operation.state") {
		t.Fatalf("expected future cursor SSE stream to emit stream.gap and operation.state, got:\n%s", futureBody)
	}
}

// TestMVCNonForgeDataImportAndReportWorkflow verifies that mvc.App composes
// github.com/ericsonweah/rawgo/primitives/queue through its public API for an ordinary non-Forge
// business workflow (catalog CSV import and summary report generation) with
// bounded execution, step checkpoints, progress events, cancellation, and cleanup.
func TestMVCNonForgeDataImportAndReportWorkflow(t *testing.T) {
	app := newTestOperationsApp(t)

	type catalogImportPayload struct {
		BatchCode string   `json:"batch_code"`
		Rows      []string `json:"rows"`
	}

	app.Queue.Register("catalog.csv_import", func(jctx context.Context, job queue.Job) error {
		var p catalogImportPayload
		if err := json.Unmarshal(job.Data, &p); err != nil {
			return err
		}
		if err := queue.RecordStep(jctx, "validate-schema", "completed", "validated CSV columns for "+p.BatchCode); err != nil {
			return err
		}
		queue.ReportProgress(jctx, 50, "importing catalog rows")
		if err := queue.RecordStep(jctx, "build-summary-report", "completed", "imported "+strings.Join(p.Rows, ",")); err != nil {
			return err
		}
		queue.ReportProgress(jctx, 100, "catalog import report ready")
		return nil
	})

	actor := OperationActor{
		SubjectID: "analyst-01",
		TenantID:  "org-retail",
		Roles:     []string{"analyst"},
	}
	ctx := WithOperationActor(context.Background(), actor)

	// 1. Submit and execute a bounded catalog import operation.
	importJob, err := app.SubmitManagedOperation(ctx, ManagedOperationRequest{
		JobType:        "catalog.csv_import",
		TenantID:       "org-retail",
		ResourceType:   "catalog",
		ResourceID:     "spring-2026",
		Action:         "import",
		ConflictPolicy: queue.ConflictReject,
		Timeout:        3 * time.Second,
		Payload: catalogImportPayload{
			BatchCode: "BATCH-2026-04",
			Rows:      []string{"sku-101", "sku-102", "sku-103"},
		},
	})
	if err != nil {
		t.Fatalf("SubmitManagedOperation failed: %v", err)
	}

	// Conflicting concurrent import on the same catalog resource is rejected cleanly.
	if _, err := app.SubmitManagedOperation(ctx, ManagedOperationRequest{
		JobType:        "catalog.csv_import",
		TenantID:       "org-retail",
		ResourceType:   "catalog",
		ResourceID:     "spring-2026",
		Action:         "import",
		ConflictPolicy: queue.ConflictReject,
		Payload:        catalogImportPayload{BatchCode: "BATCH-DUP"},
	}); !errors.Is(err, queue.ErrConflictingJob) {
		t.Fatalf("expected ErrConflictingJob on concurrent catalog import, got %v", err)
	}

	// 2. Submit a second import for a different catalog and cancel it before execution.
	cancelTarget, err := app.SubmitManagedOperation(ctx, ManagedOperationRequest{
		JobType:      "catalog.csv_import",
		TenantID:     "org-retail",
		ResourceType: "catalog",
		ResourceID:   "summer-2026",
		Action:       "import",
		Timeout:      3 * time.Second,
		Payload:      catalogImportPayload{BatchCode: "BATCH-CANCEL"},
	})
	if err != nil {
		t.Fatalf("SubmitManagedOperation (second catalog) failed: %v", err)
	}
	if _, err := app.CancelManagedOperation(ctx, cancelTarget.ID, "superseded by revised CSV upload"); err != nil {
		t.Fatalf("CancelManagedOperation failed: %v", err)
	}

	if _, err := app.Queue.ProcessNext(context.Background()); err != nil {
		t.Fatalf("ProcessNext failed: %v", err)
	}

	completedSnap, err := app.InspectManagedOperation(ctx, importJob.ID)
	if err != nil {
		t.Fatalf("InspectManagedOperation failed: %v", err)
	}
	if completedSnap.Status != queue.StatusCompleted || len(completedSnap.Steps) != 2 {
		t.Fatalf("expected completed catalog import with 2 steps, got status=%s steps=%d", completedSnap.Status, len(completedSnap.Steps))
	}

	cancelledSnap, err := app.InspectManagedOperation(ctx, cancelTarget.ID)
	if err != nil {
		t.Fatalf("InspectManagedOperation (cancelled) failed: %v", err)
	}
	if cancelledSnap.Status != queue.StatusCancelled || cancelledSnap.CancelReason != "superseded by revised CSV upload" {
		t.Fatalf("expected cancelled status with reason preserved, got %+v", cancelledSnap)
	}
}
