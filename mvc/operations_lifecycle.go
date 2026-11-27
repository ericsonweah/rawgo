package mvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/security"
)

var (
	// ErrOperationUnauthenticated is returned when an operation is invoked without an authenticated actor.
	ErrOperationUnauthenticated = errors.New("mvc: unauthenticated operation actor")
	// ErrOperationForbidden is returned when an actor lacks tenant or resource permission for an operation.
	ErrOperationForbidden = errors.New("mvc: operation forbidden by tenant or resource policy")
)

// OperationActor represents the authenticated principal and tenant context for managed operations.
type OperationActor struct {
	SubjectID  string            `json:"subject_id"`
	TenantID   string            `json:"tenant_id"`
	Roles      []string          `json:"roles,omitempty"`
	Scopes     []string          `json:"scopes,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

type operationActorContextKey struct{}

// WithOperationActor attaches an OperationActor to ctx for multi-tenant operation authorization.
func WithOperationActor(ctx context.Context, actor OperationActor) context.Context {
	if cleanTenant := strings.TrimSpace(actor.TenantID); cleanTenant != "" && CurrentTenantID(ctx) == "" {
		ctx = WithTenant(ctx, cleanTenant)
	}
	return context.WithValue(ctx, operationActorContextKey{}, actor)
}

// OperationActorFromContext extracts an OperationActor from ctx, falling back to security.PrincipalFromContext.
func OperationActorFromContext(ctx context.Context) (OperationActor, bool) {
	if ctx == nil {
		return OperationActor{}, false
	}
	if a, ok := ctx.Value(operationActorContextKey{}).(OperationActor); ok && strings.TrimSpace(a.SubjectID) != "" {
		return a, true
	}
	if p, ok := security.PrincipalFromContext(ctx); ok && p != nil && strings.TrimSpace(p.ID) != "" {
		tenantID := ""
		if p.Attributes != nil {
			tenantID = p.Attributes["tenant_id"]
		}
		return OperationActor{
			SubjectID:  p.ID,
			TenantID:   tenantID,
			Roles:      append([]string(nil), p.Roles...),
			Attributes: p.Attributes,
		}, true
	}
	return OperationActor{}, false
}

// ManagedOperationRequest describes a long-running operation submission.
type ManagedOperationRequest struct {
	JobType        string               `json:"job_type"`
	Queue          string               `json:"queue,omitempty"`
	Priority       int                  `json:"priority,omitempty"`
	TenantID       string               `json:"tenant_id"`
	ResourceType   string               `json:"resource_type"`
	ResourceID     string               `json:"resource_id"`
	Action         string               `json:"action,omitempty"`
	ConflictPolicy queue.ConflictPolicy `json:"conflict_policy,omitempty"`
	DedupKey       string               `json:"dedup_key,omitempty"`
	MaxAttempts    int                  `json:"max_attempts,omitempty"`
	Timeout        time.Duration        `json:"timeout,omitempty"`
	Payload        any                  `json:"payload,omitempty"`
}

// AuthorizeManagedOperation enforces consistent multi-tenant and resource-scoped authorization
// across operation submission, status inspection, cancellation, step log retrieval, and live stream replay.
func (app *App) AuthorizeManagedOperation(ctx context.Context, tenantID, resourceType, resourceID, action string) (OperationActor, error) {
	actor, ok := OperationActorFromContext(ctx)
	if !ok || strings.TrimSpace(actor.SubjectID) == "" {
		return OperationActor{}, ErrOperationUnauthenticated
	}
	tenantID = strings.TrimSpace(tenantID)
	resourceType = strings.TrimSpace(resourceType)
	resourceID = strings.TrimSpace(resourceID)
	action = strings.TrimSpace(action)
	if action == "" {
		action = "execute"
	}

	isSuperAdmin := false
	for _, r := range actor.Roles {
		if r == "superadmin" || (r == "admin" && actor.TenantID == "*") {
			isSuperAdmin = true
			break
		}
	}

	// Enforce hard tenant boundary: an actor scoped to one tenant cannot submit, inspect,
	// cancel, or stream operations belonging to another tenant.
	if tenantID != "" && !isSuperAdmin {
		if strings.TrimSpace(actor.TenantID) == "" || actor.TenantID != tenantID {
			app.Metrics.Counter("rawgo_mvc_operations_forbidden_total").Inc()
			return OperationActor{}, fmt.Errorf("%w: actor tenant %q cannot access tenant %q resource %s:%s",
				ErrOperationForbidden, actor.TenantID, tenantID, resourceType, resourceID)
		}
	}

	if app.Access != nil {
		dec := app.Access.Evaluate(ctx, access.Request{
			Subject: access.Subject{
				ID:         actor.SubjectID,
				TenantID:   actor.TenantID,
				Roles:      actor.Roles,
				Scopes:     actor.Scopes,
				Attributes: actor.Attributes,
			},
			Action: action,
			Resource: access.Resource{
				Type:     resourceType,
				ID:       resourceID,
				TenantID: tenantID,
			},
		})
		// If an explicit deny rule matched, reject immediately.
		if dec.Effect == access.EffectDeny && (dec.MatchedRule != "" || string(dec.Reason) != "denied_by_default") {
			app.Metrics.Counter("rawgo_mvc_operations_forbidden_total").Inc()
			return OperationActor{}, fmt.Errorf("%w: %s (%s)", ErrOperationForbidden, dec.Reason, dec.MatchedRule)
		}
		// When the caller has explicit roles/policies registered in Access (or when require_access_grant is set on actor),
		// enforce that dec.Allowed is true.
		if actor.Attributes != nil && actor.Attributes["require_access_grant"] == "true" && !dec.Allowed {
			app.Metrics.Counter("rawgo_mvc_operations_forbidden_total").Inc()
			return OperationActor{}, fmt.Errorf("%w: missing explicit grant for action %q on %s:%s",
				ErrOperationForbidden, action, resourceType, resourceID)
		}
	}

	return actor, nil
}

// SubmitManagedOperation validates and authorizes the caller, detaches the durable submission from
// the originating HTTP request cancellation lifetime via context.WithoutCancel, persists the job in app.Queue,
// and publishes an acceptance event.
func (app *App) SubmitManagedOperation(reqCtx context.Context, req ManagedOperationRequest) (queue.Job, error) {
	if err := reqCtx.Err(); err != nil {
		return queue.Job{}, err
	}
	jobType := strings.TrimSpace(req.JobType)
	if jobType == "" {
		return queue.Job{}, errors.New("mvc: job_type is required")
	}
	resType := strings.TrimSpace(req.ResourceType)
	resID := strings.TrimSpace(req.ResourceID)
	action := strings.TrimSpace(req.Action)
	if action == "" {
		action = "submit"
	}

	actor, err := app.AuthorizeManagedOperation(reqCtx, req.TenantID, resType, resID, action)
	if err != nil {
		return queue.Job{}, err
	}

	// Explicitly separate request lifetime from durable background operation lifetime.
	detachedCtx := context.WithoutCancel(reqCtx)
	corrID := observe.CorrelationIDFromContext(reqCtx)

	var rawData []byte
	if req.Payload != nil {
		b, err := json.Marshal(req.Payload)
		if err != nil {
			return queue.Job{}, fmt.Errorf("mvc: encode operation payload: %w", err)
		}
		rawData = b
	}

	resourceKey := ""
	if resType != "" && resID != "" {
		resourceKey = resType + ":" + resID
	} else if resID != "" {
		resourceKey = resID
	}

	conflictPolicy := req.ConflictPolicy
	if conflictPolicy == "" && resourceKey != "" {
		conflictPolicy = queue.ConflictReject
	}

	job, err := app.Queue.Enqueue(detachedCtx, queue.Job{
		Type:           jobType,
		Queue:          req.Queue,
		Priority:       req.Priority,
		TenantID:       strings.TrimSpace(req.TenantID),
		ResourceKey:    resourceKey,
		ConflictPolicy: conflictPolicy,
		CreatedBy:      actor.SubjectID,
		CorrelationID:  corrID,
		DedupKey:       req.DedupKey,
		MaxAttempts:    req.MaxAttempts,
		Timeout:        req.Timeout,
		Data:           rawData,
		Payload: map[string]string{
			"__resource_type__": resType,
			"__resource_id__":   resID,
			"__action__":        action,
		},
	})
	if err != nil {
		return queue.Job{}, err
	}

	app.Metrics.Counter("rawgo_mvc_operations_submitted_total").Inc()
	app.Logger.InfoContext(detachedCtx, "managed operation accepted",
		slog.String("job_id", job.ID),
		slog.String("job_type", job.Type),
		slog.String("tenant_id", job.TenantID),
		slog.String("resource_key", job.ResourceKey),
		slog.String("created_by", job.CreatedBy),
		slog.String("correlation_id", job.CorrelationID),
	)
	_ = app.Events.Publish(detachedCtx, event.Event{
		Name:   "mvc.operation.accepted",
		Source: "mvc.operations",
		Payload: map[string]any{
			"job_id":       job.ID,
			"job_type":     job.Type,
			"tenant_id":    job.TenantID,
			"resource_key": job.ResourceKey,
			"created_by":   job.CreatedBy,
		},
	})
	if app.Realtime != nil && job.TenantID != "" {
		_, _ = app.Realtime.Publish("tenant:"+job.TenantID+":operations", "operation.accepted", map[string]any{
			"job_id":       job.ID,
			"job_type":     job.Type,
			"resource_key": job.ResourceKey,
			"status":       string(job.Status),
		})
	}
	return job, nil
}

func extractJobResourceParts(j queue.Job) (resType, resID string) {
	if j.Payload != nil {
		resType = j.Payload["__resource_type__"]
		resID = j.Payload["__resource_id__"]
	}
	if resType == "" && resID == "" && j.ResourceKey != "" {
		if idx := strings.IndexByte(j.ResourceKey, ':'); idx > 0 {
			resType = j.ResourceKey[:idx]
			resID = j.ResourceKey[idx+1:]
		} else {
			resID = j.ResourceKey
		}
	}
	return resType, resID
}

// InspectManagedOperation retrieves a job snapshot after verifying the caller's tenant and resource authorization.
func (app *App) InspectManagedOperation(ctx context.Context, jobID string) (queue.Job, error) {
	j, ok := app.Queue.Get(strings.TrimSpace(jobID))
	if !ok {
		return queue.Job{}, queue.ErrJobNotFound
	}
	resType, resID := extractJobResourceParts(j)
	if _, err := app.AuthorizeManagedOperation(ctx, j.TenantID, resType, resID, "inspect"); err != nil {
		return queue.Job{}, err
	}
	return j, nil
}

// CancelManagedOperation authorizes the caller and requests active cooperative cancellation of a pending or running operation.
func (app *App) CancelManagedOperation(ctx context.Context, jobID, reason string) (queue.Job, error) {
	j, ok := app.Queue.Get(strings.TrimSpace(jobID))
	if !ok {
		return queue.Job{}, queue.ErrJobNotFound
	}
	resType, resID := extractJobResourceParts(j)
	actor, err := app.AuthorizeManagedOperation(ctx, j.TenantID, resType, resID, "cancel")
	if err != nil {
		return queue.Job{}, err
	}
	fullReason := strings.TrimSpace(reason)
	if fullReason == "" {
		fullReason = "cancelled by " + actor.SubjectID
	}
	detachedCtx := context.WithoutCancel(ctx)
	if err := app.Queue.CancelJobWithReason(detachedCtx, j.ID, fullReason); err != nil {
		return queue.Job{}, err
	}
	app.Metrics.Counter("rawgo_mvc_operations_cancel_requested_total").Inc()
	updated, _ := app.Queue.Get(j.ID)
	return updated, nil
}

// ManagedOperationEvents returns retained progress/step/log events after afterSeq for jobID
// after enforcing tenant and resource authorization.
func (app *App) ManagedOperationEvents(ctx context.Context, jobID string, afterSeq uint64) ([]queue.JobEvent, error) {
	win, err := app.ManagedOperationEventWindow(ctx, jobID, afterSeq)
	if err != nil {
		return nil, err
	}
	return win.Events, nil
}

// ManagedOperationEventWindow returns a JobEventWindow (including truncation/gap metadata and terminal state)
// after enforcing tenant and resource authorization.
func (app *App) ManagedOperationEventWindow(ctx context.Context, jobID string, afterSeq uint64) (queue.JobEventWindow, error) {
	j, ok := app.Queue.Get(strings.TrimSpace(jobID))
	if !ok {
		return queue.JobEventWindow{}, queue.ErrJobNotFound
	}
	resType, resID := extractJobResourceParts(j)
	if _, err := app.AuthorizeManagedOperation(ctx, j.TenantID, resType, resID, "logs"); err != nil {
		return queue.JobEventWindow{}, err
	}
	win, ok := app.Queue.QueryJobEventsSince(j.ID, afterSeq)
	if !ok {
		return queue.JobEventWindow{}, queue.ErrJobNotFound
	}
	return win, nil
}

// SubscribeManagedOperation atomically replays events after afterSeq and subscribes to live events
// for jobID after enforcing tenant and resource authorization.
func (app *App) SubscribeManagedOperation(ctx context.Context, jobID string, afterSeq uint64, bufferSize int) (*queue.JobSubscription, []queue.JobEvent, error) {
	j, ok := app.Queue.Get(strings.TrimSpace(jobID))
	if !ok {
		return nil, nil, queue.ErrJobNotFound
	}
	resType, resID := extractJobResourceParts(j)
	if _, err := app.AuthorizeManagedOperation(ctx, j.TenantID, resType, resID, "stream"); err != nil {
		return nil, nil, err
	}
	return app.Queue.SubscribeJobSince(j.ID, afterSeq, bufferSize)
}

// SupervisedStepCommandSpec configures an external command executed as a step inside a managed operation.
type SupervisedStepCommandSpec struct {
	StepName          string
	Command           string
	Args              []string
	WorkDir           string
	Env               []string
	GracePeriod       time.Duration
	MaxLineBytes      int
	MaxOutputBytes    int
	PipeDrainDeadline time.Duration
}

// SupervisedStepCommandResult reports the outcome of a supervised step subprocess.
type SupervisedStepCommandResult struct {
	StepName        string        `json:"step_name"`
	PID             int           `json:"pid"`
	ExitCode        int           `json:"exit_code"`
	Stdout          string        `json:"stdout"`
	Stderr          string        `json:"stderr"`
	StdoutTruncated bool          `json:"stdout_truncated,omitempty"`
	StderrTruncated bool          `json:"stderr_truncated,omitempty"`
	LinesTruncated  int           `json:"lines_truncated,omitempty"`
	Duration        time.Duration `json:"duration"`
	Terminated      bool          `json:"terminated_by_cancel"`
}

// RunSupervisedStepCommand executes a child OS command inside a running queue job handler with:
//   - Fenced worker lease verification before, during, and after execution (`queue.VerifyLease`)
//   - Dedicated OS process group (`Setpgid: true`) so cancellation or lease loss terminates the entire process tree (`-pgid`)
//   - Bounded line length (`MaxLineBytes`) and bounded retained output memory (`MaxOutputBytes`)
//   - Bounded pipe drain deadline (`PipeDrainDeadline`) so inherited grandchild descriptors never hang worker goroutines
//   - Real-time line-by-line stdout/stderr capture into the job's bounded event stream (`queue.AppendLog`)
//   - Durable step checkpointing (`queue.RecordStep`)
func (app *App) RunSupervisedStepCommand(jctx context.Context, spec SupervisedStepCommandSpec) (SupervisedStepCommandResult, error) {
	if err := queue.VerifyLease(jctx); err != nil {
		return SupervisedStepCommandResult{}, err
	}
	stepName := strings.TrimSpace(spec.StepName)
	if stepName == "" {
		stepName = "command"
	}
	grace := spec.GracePeriod
	if grace <= 0 {
		grace = 500 * time.Millisecond
	}
	maxLineBytes := spec.MaxLineBytes
	if maxLineBytes <= 0 {
		maxLineBytes = 4096
	}
	maxOutputBytes := spec.MaxOutputBytes
	if maxOutputBytes <= 0 {
		maxOutputBytes = 64 * 1024
	}
	drainDeadline := spec.PipeDrainDeadline
	if drainDeadline <= 0 {
		drainDeadline = 150 * time.Millisecond
	}

	if err := queue.RecordStep(jctx, stepName, "running", "executing "+spec.Command); err != nil {
		return SupervisedStepCommandResult{}, err
	}

	startTime := time.Now()
	cmd := exec.Command(spec.Command, spec.Args...)
	if spec.WorkDir != "" {
		cmd.Dir = spec.WorkDir
	}
	if len(spec.Env) > 0 {
		cmd.Env = spec.Env
	}
	configureSupervisedProcessGroup(cmd)

	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		return SupervisedStepCommandResult{}, err
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return SupervisedStepCommandResult{}, err
	}
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW

	if err := cmd.Start(); err != nil {
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = stderrR.Close()
		_ = stderrW.Close()
		_ = queue.RecordStep(jctx, stepName, "failed", err.Error())
		return SupervisedStepCommandResult{}, err
	}
	// Close child write ends in the parent immediately so EOF arrives as soon as child/grandchild writers close.
	_ = stdoutW.Close()
	_ = stderrW.Close()

	pid := cmd.Process.Pid
	var stdoutBuf, stderrBuf bytes.Buffer
	var stdoutTrunc, stderrTrunc atomic.Bool
	var linesTruncated atomic.Int64
	var streamWG sync.WaitGroup

	consumeBoundedPipe := func(r *os.File, streamLabel string, outBuf *bytes.Buffer, outTrunc *atomic.Bool) {
		defer streamWG.Done()
		br := bufio.NewReaderSize(r, 8192)
		var lineBuf bytes.Buffer
		lineOver := false

		flushLine := func() {
			if lineBuf.Len() == 0 && !lineOver {
				return
			}
			if lineOver {
				lineBuf.WriteString("...[truncated]")
				linesTruncated.Add(1)
			}
			lineStr := lineBuf.String()
			lineBuf.Reset()
			lineOver = false

			if outBuf.Len() < maxOutputBytes {
				rem := maxOutputBytes - outBuf.Len()
				if len(lineStr)+1 <= rem {
					outBuf.WriteString(lineStr)
					outBuf.WriteByte('\n')
				} else {
					outBuf.WriteString(lineStr[:rem])
					outTrunc.Store(true)
				}
			} else {
				outTrunc.Store(true)
			}

			_ = queue.AppendLog(jctx, stepName, lineStr, map[string]string{
				"stream": streamLabel,
				"pid":    strconv.Itoa(pid),
			})
		}

		for {
			frag, readErr := br.ReadSlice('\n')
			if len(frag) > 0 {
				hasNL := frag[len(frag)-1] == '\n'
				content := frag
				if hasNL {
					content = content[:len(content)-1]
					if len(content) > 0 && content[len(content)-1] == '\r' {
						content = content[:len(content)-1]
					}
				}
				if !lineOver {
					if lineBuf.Len()+len(content) <= maxLineBytes {
						lineBuf.Write(content)
					} else {
						avail := maxLineBytes - lineBuf.Len()
						if avail > 0 {
							lineBuf.Write(content[:avail])
						}
						lineOver = true
					}
				}
				if hasNL {
					flushLine()
				}
			}
			if readErr != nil {
				if errors.Is(readErr, bufio.ErrBufferFull) {
					continue
				}
				flushLine()
				break
			}
		}
	}

	streamWG.Add(2)
	go consumeBoundedPipe(stdoutR, "stdout", &stdoutBuf, &stdoutTrunc)
	go consumeBoundedPipe(stderrR, "stderr", &stderrBuf, &stderrTrunc)

	procWaitDone := make(chan error, 1)
	go func() {
		procWaitDone <- cmd.Wait()
	}()

	leaseTicker := time.NewTicker(20 * time.Millisecond)
	defer leaseTicker.Stop()

	var waitErr error
	var terminationCause error
	terminatedByCancel := false

waitLoop:
	for {
		select {
		case waitErr = <-procWaitDone:
			break waitLoop
		case <-leaseTicker.C:
			if lerr := queue.VerifyLease(jctx); lerr != nil {
				terminatedByCancel = true
				terminationCause = lerr
				terminateSupervisedProcessGroup(cmd, pid, false)
				select {
				case waitErr = <-procWaitDone:
				case <-time.After(grace):
					terminateSupervisedProcessGroup(cmd, pid, true)
					waitErr = <-procWaitDone
				}
				break waitLoop
			}
		case <-jctx.Done():
			terminatedByCancel = true
			terminationCause = context.Cause(jctx)
			if terminationCause == nil {
				terminationCause = jctx.Err()
			}
			// Terminate the entire process group (-pid) so child processes are cleaned up.
			terminateSupervisedProcessGroup(cmd, pid, false)
			select {
			case waitErr = <-procWaitDone:
			case <-time.After(grace):
				terminateSupervisedProcessGroup(cmd, pid, true)
				waitErr = <-procWaitDone
			}
			break waitLoop
		}
	}

	// Ensure any lingering processes in the process group are terminated and bound pipe draining
	// so grandchild processes holding inherited stdout/stderr descriptors cannot hang the worker.
	pipeDone := make(chan struct{})
	go func() {
		streamWG.Wait()
		close(pipeDone)
	}()
	select {
	case <-pipeDone:
	case <-time.After(drainDeadline):
		terminateSupervisedProcessGroup(cmd, pid, true)
		_ = stdoutR.Close()
		_ = stderrR.Close()
		<-pipeDone
	}
	_ = stdoutR.Close()
	_ = stderrR.Close()

	dur := time.Since(startTime)
	exitCode := 0
	if cmd.ProcessState != nil {
		exitCode = cmd.ProcessState.ExitCode()
	}

	res := SupervisedStepCommandResult{
		StepName:        stepName,
		PID:             pid,
		ExitCode:        exitCode,
		Stdout:          stdoutBuf.String(),
		Stderr:          stderrBuf.String(),
		StdoutTruncated: stdoutTrunc.Load(),
		StderrTruncated: stderrTrunc.Load(),
		LinesTruncated:  int(linesTruncated.Load()),
		Duration:        dur,
		Terminated:      terminatedByCancel,
	}

	if terminatedByCancel {
		if terminationCause == nil {
			terminationCause = context.Cause(jctx)
			if terminationCause == nil {
				terminationCause = jctx.Err()
			}
		}
		return res, terminationCause
	}

	if lerr := queue.VerifyLease(jctx); lerr != nil {
		return res, lerr
	}

	if waitErr != nil {
		_ = queue.RecordStep(jctx, stepName, "failed", fmt.Sprintf("exit code %d: %v", exitCode, waitErr))
		return res, fmt.Errorf("step %q command failed (exit %d): %w", stepName, exitCode, waitErr)
	}

	if err := queue.RecordStep(jctx, stepName, "completed", fmt.Sprintf("completed in %s (pid %d)", dur.Round(time.Millisecond), pid)); err != nil {
		return res, err
	}
	return res, nil
}

// MountManagedOperationEndpoints registers multi-tenant authorized HTTP endpoints for inspecting,
// cancelling, querying step logs, and streaming reconnectable Server-Sent Events (SSE) for managed operations.
func (app *App) MountManagedOperationEndpoints(basePath string) {
	prefix := "/" + strings.Trim(strings.TrimSpace(basePath), "/")
	if prefix == "/" {
		prefix = "/api/operations"
	}

	writeOpError := func(w http.ResponseWriter, err error) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		switch {
		case errors.Is(err, ErrOperationUnauthenticated):
			w.WriteHeader(http.StatusUnauthorized)
		case errors.Is(err, ErrOperationForbidden):
			w.WriteHeader(http.StatusForbidden)
		case errors.Is(err, queue.ErrJobNotFound):
			w.WriteHeader(http.StatusNotFound)
		case errors.Is(err, queue.ErrConflictingJob):
			w.WriteHeader(http.StatusConflict)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
	}

	// GET <prefix>/detail?id=<jobID>
	app.Router.Get(prefix+"/detail", func(w http.ResponseWriter, r *http.Request) {
		jobID := strings.TrimSpace(r.URL.Query().Get("id"))
		job, err := app.InspectManagedOperation(r.Context(), jobID)
		if err != nil {
			writeOpError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(job)
	})

	// POST <prefix>/cancel
	app.Router.Post(prefix+"/cancel", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID     string `json:"id"`
			Reason string `json:"reason"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeOpError(w, err)
			return
		}
		job, err := app.CancelManagedOperation(r.Context(), body.ID, body.Reason)
		if err != nil {
			writeOpError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(job)
	})

	// GET <prefix>/events?id=<jobID>&after_seq=<seq>
	app.Router.Get(prefix+"/events", func(w http.ResponseWriter, r *http.Request) {
		jobID := strings.TrimSpace(r.URL.Query().Get("id"))
		afterSeq, _ := strconv.ParseUint(strings.TrimSpace(r.URL.Query().Get("after_seq")), 10, 64)
		win, err := app.ManagedOperationEventWindow(r.Context(), jobID, afterSeq)
		if err != nil {
			writeOpError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(win)
	})

	// GET <prefix>/stream?id=<jobID>&after_seq=<seq> (also supports Last-Event-ID header)
	app.Router.Get(prefix+"/stream", func(w http.ResponseWriter, r *http.Request) {
		jobID := strings.TrimSpace(r.URL.Query().Get("id"))
		afterSeq, _ := strconv.ParseUint(strings.TrimSpace(r.URL.Query().Get("after_seq")), 10, 64)
		if afterSeq == 0 {
			if lastID := strings.TrimSpace(r.Header.Get("Last-Event-ID")); lastID != "" {
				afterSeq, _ = strconv.ParseUint(lastID, 10, 64)
			}
		}

		win, err := app.ManagedOperationEventWindow(r.Context(), jobID, afterSeq)
		if err != nil {
			writeOpError(w, err)
			return
		}

		sub, replay, err := app.SubscribeManagedOperation(r.Context(), jobID, afterSeq, 64)
		if err != nil {
			writeOpError(w, err)
			return
		}
		defer sub.Close()

		flusher, ok := w.(http.Flusher)
		if !ok {
			writeOpError(w, errors.New("streaming unsupported by ResponseWriter"))
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)

		if win.Truncated || win.FutureCursor {
			gapMeta, _ := json.Marshal(map[string]any{
				"job_id":              jobID,
				"after_seq":           afterSeq,
				"oldest_retained_seq": win.OldestRetainedSeq,
				"latest_seq":          win.LatestSeq,
				"truncated":           win.Truncated,
				"future_cursor":       win.FutureCursor,
			})
			if _, err := fmt.Fprintf(w, "event: stream.gap\ndata: %s\n\n", gapMeta); err != nil {
				return
			}
			flusher.Flush()
		}

		highSeq := afterSeq
		writeSSE := func(ev queue.JobEvent) error {
			if ev.Seq <= highSeq {
				return nil
			}
			highSeq = ev.Seq
			raw, _ := json.Marshal(ev)
			if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.Seq, ev.Kind, raw); err != nil {
				return err
			}
			flusher.Flush()
			return nil
		}

		isTerminalEvent := func(kind string) bool {
			return kind == "job.completed" || kind == "job.failed" || kind == "job.cancelled" || kind == "job.uncertain" ||
				kind == "job.reconciled.completed" || kind == "job.reconciled.failed"
		}

		for i, ev := range replay {
			if err := writeSSE(ev); err != nil {
				return
			}
			if i == len(replay)-1 && isTerminalEvent(ev.Kind) {
				return
			}
		}

		// If the job is already in a terminal state after replay, emit an authoritative operation.state snapshot and close cleanly.
		if snap, exists := app.Queue.Get(jobID); exists {
			if snap.Status == queue.StatusCompleted || snap.Status == queue.StatusFailed ||
				snap.Status == queue.StatusCancelled || snap.Status == queue.StatusUncertain {
				stateRaw, _ := json.Marshal(map[string]any{
					"job_id":              snap.ID,
					"status":              snap.Status,
					"cancel_acknowledged": snap.CancelAcknowledged,
					"latest_seq":          snap.EventSeq,
				})
				_, _ = fmt.Fprintf(w, "event: operation.state\ndata: %s\n\n", stateRaw)
				flusher.Flush()
				return
			}
		}

		checkTicker := time.NewTicker(40 * time.Millisecond)
		defer checkTicker.Stop()

		for {
			if dropped := sub.TakeDroppedCount(); dropped > 0 {
				gapRaw, _ := json.Marshal(map[string]any{
					"job_id":              jobID,
					"dropped_live_events": dropped,
					"last_delivered_seq":  highSeq,
				})
				if _, err := fmt.Fprintf(w, "event: stream.gap\ndata: %s\n\n", gapRaw); err != nil {
					return
				}
				flusher.Flush()
			}

			select {
			case <-r.Context().Done():
				return
			case ev, open := <-sub.Events():
				if !open {
					return
				}
				if err := writeSSE(ev); err != nil {
					return
				}
				if isTerminalEvent(ev.Kind) {
					return
				}
			case <-checkTicker.C:
				if len(sub.Events()) == 0 {
					if snap, exists := app.Queue.Get(jobID); exists {
						if snap.Status == queue.StatusCompleted || snap.Status == queue.StatusFailed ||
							snap.Status == queue.StatusCancelled || snap.Status == queue.StatusUncertain {
							stateRaw, _ := json.Marshal(map[string]any{
								"job_id":              snap.ID,
								"status":              snap.Status,
								"cancel_acknowledged": snap.CancelAcknowledged,
								"latest_seq":          snap.EventSeq,
							})
							_, _ = fmt.Fprintf(w, "event: operation.state\ndata: %s\n\n", stateRaw)
							flusher.Flush()
							return
						}
					}
				}
			}
		}
	})
}
