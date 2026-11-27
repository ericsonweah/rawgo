// Package ops implements a standalone, non-web RawGo infrastructure operations engine
// composing public RawGo primitive APIs directly (without importing github.com/ericsonweah/rawgo/mvc).
package ops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/concurrency"
	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/vault"
)

const (
	JobTypeHostExec    = "host.exec"
	JobTypeStateBackup = "state.backup"
)

// Options configures an isolated RawX Ops Runtime rooted at StateDir.
type Options struct {
	StateDir               string
	MaxWorkers             int
	MaxInFlight            int
	MaxPendingPerTenant    int
	MaxConcurrentPerTenant int
	LogWriter              io.Writer
	// FaultAfterExternalEffect optionally injects an error right after the external host
	// side effect commits to disk/DB, BEFORE queue.CompleteExternalEffect runs, simulating
	// a worker crash or network partition during commit so restart reconciliation is proven.
	FaultAfterExternalEffect func(jobID, effectKey string) error
}

// OperationRecord is persisted in store.DB ("operations" table) upon host operation completion.
type OperationRecord struct {
	ID             string    `json:"id"`
	TenantID       string    `json:"tenant_id"`
	Kind           string    `json:"kind"`
	Command        string    `json:"command,omitempty"`
	ExitCode       int       `json:"exit_code"`
	ArtifactPath   string    `json:"artifact_path,omitempty"`
	ArtifactSHA256 string    `json:"artifact_sha256,omitempty"`
	StdoutPreview  string    `json:"stdout_preview,omitempty"`
	CompletedAt    time.Time `json:"completed_at"`
}

// SubmitRequest describes a host process or state backup job to enqueue.
type SubmitRequest struct {
	TenantID       string
	ActorID        string
	Role           string
	Kind           string // "host.exec" or "state.backup"
	ResourceKey    string
	IdempotencyKey string
	Command        string
	Args           []string
	WorkDir        string
	ArtifactPath   string
	BackupDest     string
	Env            map[string]string
}

// Runtime owns the standalone RawGo primitives for non-web host & process operations.
type Runtime struct {
	StateDir    string
	DB          *store.DB
	Migrator    *store.Migrator
	Queue       *queue.Queue
	Supervisor  *pm.Supervisor
	Journal     *journal.Journal
	AccessStore *access.FileStore
	Access      *access.Engine
	Vault       *vault.Vault
	Budget      *concurrency.Budget
	Executor    *concurrency.Executor
	Logger      *observe.Logger
	Metrics     *observe.MetricsRegistry

	maxWorkers       int
	activeExecs      atomic.Int64
	peakActiveExecs  atomic.Int64
	totalProcessRuns atomic.Int64
	faultHook        func(jobID, effectKey string) error

	closeOnce sync.Once
	closeErr  error
}

// Open initializes or reopens a durable RawX Ops Runtime at opts.StateDir.
// Importing package ops starts zero background goroutines and opens zero files.
func Open(ctx context.Context, opts Options) (*Runtime, error) {
	stateDir := filepath.Clean(strings.TrimSpace(opts.StateDir))
	if stateDir == "" {
		return nil, errors.New("ops: StateDir is required")
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, err
	}

	maxWorkers := opts.MaxWorkers
	if maxWorkers <= 0 {
		maxWorkers = 4
	}
	maxInFlight := opts.MaxInFlight
	if maxInFlight <= 0 {
		maxInFlight = maxWorkers
	}
	maxPendingTenant := opts.MaxPendingPerTenant
	if maxPendingTenant <= 0 {
		maxPendingTenant = 32
	}
	maxConcTenant := opts.MaxConcurrentPerTenant
	if maxConcTenant <= 0 {
		maxConcTenant = 2
	}

	logOut := opts.LogWriter
	if logOut == nil {
		logOut = io.Discard
	}
	logger := observe.NewLogger(observe.LoggerOptions{
		Writer:       logOut,
		Level:        slog.LevelInfo,
		JSONFormat:   true,
		RingCapacity: 256,
	})
	metrics := observe.NewMetricsRegistry()

	db, err := store.OpenExclusive(filepath.Join(stateDir, "db"))
	if err != nil {
		return nil, err
	}

	migrator, err := store.NewMigrator(db, store.Migration{
		Version: 1,
		Name:    "create_operations_table",
		Up: func(tx *store.Tx) error {
			return tx.CreateTable(store.TableSchema{
				Name: "operations",
				Columns: []store.ColumnDef{
					{Name: "tenant_id", Required: true, Index: true},
					{Name: "kind", Required: true, Index: true},
				},
			})
		},
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := migrator.Up(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}

	jrn, err := journal.Open(filepath.Join(stateDir, "audit"))
	if err != nil {
		_ = db.Close()
		return nil, err
	}

	accStore, err := access.OpenFileStore(filepath.Join(stateDir, "access", "policies.json"))
	if err != nil {
		_ = jrn.Shutdown(ctx)
		_ = db.Close()
		return nil, err
	}
	accEngine := access.NewEngine(access.Config{
		Store:          accStore,
		SuperAdminRole: "platform-admin",
		EnableCache:    true,
		CacheTTL:       time.Minute,
	})

	vlt, err := vault.Open(filepath.Join(stateDir, "vault"))
	if err != nil {
		_ = jrn.Shutdown(ctx)
		_ = db.Close()
		return nil, err
	}
	sharesPath := filepath.Join(stateDir, "vault", "bootstrap_shares.json")
	if !vlt.Status().Initialized {
		shares, err := vlt.Initialize(2, 3)
		if err != nil {
			_ = jrn.Shutdown(ctx)
			_ = db.Close()
			return nil, err
		}
		if rawShares, merr := json.Marshal(shares[:2]); merr == nil {
			_ = os.WriteFile(sharesPath, rawShares, 0o600)
		}
		_, _ = vlt.CreateKey("ops-kek")
	} else if vlt.Status().Sealed {
		if rawShares, rerr := os.ReadFile(sharesPath); rerr == nil {
			var shares []vault.Share
			if json.Unmarshal(rawShares, &shares) == nil {
				for _, sh := range shares {
					if unsealed, _, uerr := vlt.SubmitUnsealShare(sh); uerr == nil && unsealed {
						break
					}
				}
			}
		}
	}

	sup, err := pm.NewSupervisor(pm.SupervisorConfig{
		StateDir:           filepath.Join(stateDir, "pm"),
		ExclusiveStateLock: true,
	})
	if err != nil {
		_ = jrn.Shutdown(ctx)
		_ = db.Close()
		return nil, err
	}
	_, _ = sup.RecoverAndReconcile()

	budget, err := concurrency.NewBudget(concurrency.BudgetConfig{
		Name:       "rawx-ops-budget",
		Capacity:   int64(maxInFlight),
		MaxWaiters: 64,
	})
	if err != nil {
		_ = sup.Shutdown(ctx)
		_ = jrn.Shutdown(ctx)
		_ = db.Close()
		return nil, err
	}
	execPool, err := concurrency.NewExecutor(concurrency.ExecutorConfig{
		Name:          "rawx-ops-executor",
		MaxWorkers:    maxWorkers,
		QueueCapacity: 32,
		MaxWaiters:    64,
		Budget:        budget,
	})
	if err != nil {
		budget.Close()
		_ = sup.Shutdown(ctx)
		_ = jrn.Shutdown(ctx)
		_ = db.Close()
		return nil, err
	}

	jq, err := queue.New(queue.Options{
		StoragePath:            filepath.Join(stateDir, "queue", "jobs.json"),
		MaxPending:             256,
		MaxPendingPerTenant:    maxPendingTenant,
		MaxInFlight:            maxInFlight,
		MaxConcurrentPerTenant: maxConcTenant,
		DefaultMaxRetries:      2,
		RetryBackoff:           25 * time.Millisecond,
		PollInterval:           15 * time.Millisecond,
		LeaseDuration:          5 * time.Second,
		ShutdownCancelInFlight: true,
	})
	if err != nil {
		_, _ = execPool.Shutdown(ctx)
		budget.Close()
		_ = sup.Shutdown(ctx)
		_ = jrn.Shutdown(ctx)
		_ = db.Close()
		return nil, err
	}

	rt := &Runtime{
		StateDir:    stateDir,
		DB:          db,
		Migrator:    migrator,
		Queue:       jq,
		Supervisor:  sup,
		Journal:     jrn,
		AccessStore: accStore,
		Access:      accEngine,
		Vault:       vlt,
		Budget:      budget,
		Executor:    execPool,
		Logger:      logger,
		Metrics:     metrics,
		maxWorkers:  maxWorkers,
		faultHook:   opts.FaultAfterExternalEffect,
	}
	rt.registerHandlers()
	return rt, nil
}

// BootstrapTenant grants operator permissions ("ops:submit", "ops:read", "ops:cancel", "ops:backup")
// to actorID within tenantID and optionally stores tenant secrets in Vault.
func (rt *Runtime) BootstrapTenant(ctx context.Context, tenantID, actorID string, secrets map[string]string) error {
	tenantID = strings.TrimSpace(tenantID)
	actorID = strings.TrimSpace(actorID)
	if tenantID == "" || actorID == "" {
		return errors.New("ops: tenantID and actorID are required")
	}
	if err := rt.Access.DefineRole(ctx, access.RoleDefinition{
		TenantID:    tenantID,
		Name:        "operator",
		Permissions: []string{"ops:submit", "ops:read", "ops:cancel", "ops:backup"},
	}); err != nil {
		return err
	}
	if err := rt.Access.AssignRole(ctx, access.RoleAssignment{
		ID:        "ra-" + tenantID + "-" + actorID,
		TenantID:  tenantID,
		SubjectID: actorID,
		Role:      "operator",
	}); err != nil {
		return err
	}
	if len(secrets) > 0 {
		if err := rt.Vault.PutTenantSecret(tenantID, tenantID, "runtime", secrets); err != nil {
			return err
		}
	}
	return rt.appendAudit(ctx, tenantID, actorID, "", "tenant.bootstrapped", map[string]any{
		"tenant_id": tenantID,
		"actor_id":  actorID,
	})
}

// Submit authorizes the caller and enqueues a durable host operation or state backup job.
func (rt *Runtime) Submit(ctx context.Context, req SubmitRequest) (queue.Job, error) {
	tenantID := strings.TrimSpace(req.TenantID)
	if tenantID == "" {
		tenantID = "default"
	}
	actorID := strings.TrimSpace(req.ActorID)
	if actorID == "" {
		actorID = "cli-operator"
	}
	kind := strings.TrimSpace(req.Kind)
	if kind == "" {
		kind = JobTypeHostExec
	}

	reqPerm := "ops:submit"
	if kind == JobTypeStateBackup {
		reqPerm = "ops:backup"
	}
	if err := rt.Access.Authorize(ctx, access.Request{
		Subject:  access.Subject{ID: actorID, TenantID: tenantID, Roles: nonEmptySlice(req.Role)},
		Action:   reqPerm,
		Resource: access.Resource{Type: "operation", ID: req.ResourceKey, TenantID: tenantID},
	}); err != nil {
		_ = rt.appendAudit(ctx, tenantID, actorID, "", "operation.denied", map[string]any{
			"action": reqPerm,
			"kind":   kind,
			"error":  err.Error(),
		})
		return queue.Job{}, err
	}

	argsJSON, _ := json.Marshal(req.Args)
	envJSON, _ := json.Marshal(req.Env)
	payload := map[string]string{
		"command":       strings.TrimSpace(req.Command),
		"args_json":     string(argsJSON),
		"work_dir":      strings.TrimSpace(req.WorkDir),
		"artifact_path": strings.TrimSpace(req.ArtifactPath),
		"backup_dest":   strings.TrimSpace(req.BackupDest),
		"env_json":      string(envJSON),
	}

	jobSpec := queue.Job{
		Type:           kind,
		Queue:          "infra",
		Payload:        payload,
		TenantID:       tenantID,
		CreatedBy:      actorID,
		IdempotencyKey: strings.TrimSpace(req.IdempotencyKey),
	}
	if strings.TrimSpace(req.ResourceKey) != "" {
		jobSpec.ResourceKey = strings.TrimSpace(req.ResourceKey)
		jobSpec.ConflictPolicy = queue.ConflictReject
	}

	job, err := rt.Queue.Enqueue(ctx, jobSpec)
	if err != nil {
		return queue.Job{}, err
	}

	_ = rt.appendAudit(ctx, tenantID, actorID, job.ID, "operation.submitted", map[string]any{
		"kind":         kind,
		"resource_key": req.ResourceKey,
	})
	return job, nil
}

// StartWorkers reconciles any uncertain jobs left by a prior crash and starts bounded background workers.
func (rt *Runtime) StartWorkers(ctx context.Context) (int, error) {
	reconciled, err := rt.Queue.ReconcileUncertainJobs(ctx)
	if err != nil {
		return reconciled, err
	}
	rt.Queue.StartWorkers(ctx, rt.maxWorkers)
	return reconciled, nil
}

// Reconcile runs explicit crash/uncertain-outcome reconciliation without starting background workers.
func (rt *Runtime) Reconcile(ctx context.Context) (int, error) {
	return rt.Queue.ReconcileUncertainJobs(ctx)
}

// Cancel cancels an active or queued operation for tenantID with an audit trail.
func (rt *Runtime) Cancel(ctx context.Context, tenantID, actorID, jobID, reason string) error {
	if err := rt.Access.Authorize(ctx, access.Request{
		Subject:  access.Subject{ID: actorID, TenantID: tenantID},
		Action:   "ops:cancel",
		Resource: access.Resource{Type: "operation", ID: jobID, TenantID: tenantID},
	}); err != nil {
		return err
	}
	if err := rt.Queue.CancelJobForTenant(ctx, tenantID, jobID, reason); err != nil {
		return err
	}
	return rt.appendAudit(ctx, tenantID, actorID, jobID, "operation.cancelled", map[string]any{
		"reason": reason,
	})
}

// Status returns the queue job and persisted OperationRecord (if completed) for tenantID.
func (rt *Runtime) Status(ctx context.Context, tenantID, actorID, jobID string) (queue.Job, *OperationRecord, error) {
	if err := rt.Access.Authorize(ctx, access.Request{
		Subject:  access.Subject{ID: actorID, TenantID: tenantID},
		Action:   "ops:read",
		Resource: access.Resource{Type: "operation", ID: jobID, TenantID: tenantID},
	}); err != nil {
		return queue.Job{}, nil, err
	}
	job, err := rt.Queue.GetForTenant(tenantID, jobID)
	if err != nil {
		return queue.Job{}, nil, err
	}
	var opRec *OperationRecord
	_ = rt.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		rec, gerr := tx.Get("operations", jobID)
		if gerr == nil {
			rawJSON := rec.String("record_json")
			var parsed OperationRecord
			if json.Unmarshal([]byte(rawJSON), &parsed) == nil {
				opRec = &parsed
			}
		}
		return nil
	})
	return job, opRec, nil
}

// Logs returns redacted stdout/stderr process logs for jobID after verifying tenant authorization.
func (rt *Runtime) Logs(ctx context.Context, tenantID, actorID, jobID string, limit int) ([]pm.LogEntry, error) {
	if _, _, err := rt.Status(ctx, tenantID, actorID, jobID); err != nil {
		return nil, err
	}
	procName := sanitizeProcessName(jobID)
	entries, err := rt.Supervisor.Logs(procName, "", limit)
	if err != nil {
		return nil, err
	}
	var secretVals []string
	if sec, serr := rt.Vault.GetTenantSecret(tenantID, tenantID, "runtime"); serr == nil {
		for _, v := range sec {
			secretVals = append(secretVals, v)
		}
	}
	if len(secretVals) > 0 {
		for i := range entries {
			entries[i].Line = vault.ScrubSecretValues(entries[i].Line, secretVals...)
		}
	}
	return entries, nil
}

// AuditRecords replays durable audit entries from journal, optionally filtered by jobID.
func (rt *Runtime) AuditRecords(ctx context.Context, jobID string) ([]map[string]any, error) {
	var out []map[string]any
	_, err := rt.Journal.Replay(ctx, 1, func(rec journal.Record) error {
		if jobID != "" && rec.Headers["operation_id"] != jobID {
			return nil
		}
		var body map[string]any
		_ = json.Unmarshal(rec.Payload, &body)
		if body == nil {
			body = map[string]any{}
		}
		body["seq"] = rec.Seq
		body["kind"] = rec.Kind
		body["timestamp"] = rec.Timestamp
		out = append(out, body)
		return nil
	})
	return out, err
}

// PeakConcurrency returns the peak simultaneous host executions observed and total process spawns.
func (rt *Runtime) PeakConcurrency() (peakActive int64, totalRuns int64) {
	return rt.peakActiveExecs.Load(), rt.totalProcessRuns.Load()
}

// Shutdown cleanly drains queue workers, terminates managed processes, closes executor/budget,
// flushes the audit journal, seals Vault in RAM, and releases exclusive store/supervisor locks.
func (rt *Runtime) Shutdown(ctx context.Context) error {
	rt.closeOnce.Do(func() {
		var errs []error
		if rt.Queue != nil {
			if err := rt.Queue.Shutdown(ctx); err != nil && !errors.Is(err, context.Canceled) {
				errs = append(errs, err)
			}
		}
		if rt.Supervisor != nil {
			if err := rt.Supervisor.Shutdown(ctx); err != nil {
				errs = append(errs, err)
			}
		}
		if rt.Executor != nil {
			if _, err := rt.Executor.Shutdown(ctx); err != nil {
				errs = append(errs, err)
			}
		}
		if rt.Budget != nil {
			rt.Budget.Close()
		}
		if rt.Vault != nil {
			rt.Vault.Seal()
		}
		if rt.Journal != nil {
			if err := rt.Journal.Shutdown(ctx); err != nil {
				errs = append(errs, err)
			}
		}
		if rt.DB != nil {
			if err := rt.DB.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		rt.closeErr = errors.Join(errs...)
	})
	return rt.closeErr
}

func (rt *Runtime) registerHandlers() {
	rt.Queue.Register(JobTypeHostExec, rt.handleHostExec)
	rt.Queue.Register(JobTypeStateBackup, rt.handleStateBackup)
	rt.Queue.RegisterReconciler(JobTypeHostExec, rt.reconcileHostExec)
}

func (rt *Runtime) handleHostExec(ctx context.Context, job queue.Job) error {
	cur := rt.activeExecs.Add(1)
	for {
		prev := rt.peakActiveExecs.Load()
		if cur <= prev || rt.peakActiveExecs.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer rt.activeExecs.Add(-1)

	permit, err := rt.Budget.Acquire(ctx, 1)
	if err != nil {
		return err
	}
	defer permit.Release()

	// Check if effect was already completed or reconciled in an earlier attempt
	if ef, ok := queue.GetExternalEffect(ctx, "host.exec.commit"); ok &&
		(ef.Status == queue.EffectCompleted || ef.Status == queue.EffectReconciledCompleted) {
		_ = rt.Queue.UpdateProgress(ctx, job.ID, 100, "reconciled host execution complete")
		return nil
	}

	if err := queue.RecordStep(ctx, "prepare", "completed", "validated process specification"); err != nil {
		return err
	}
	_ = rt.Queue.UpdateProgress(ctx, job.ID, 20, "starting supervised host process")

	cmdStr := strings.TrimSpace(job.Payload["command"])
	if cmdStr == "" {
		return queue.PermanentError(errors.New("ops: command is required for host.exec"))
	}
	var args []string
	_ = json.Unmarshal([]byte(job.Payload["args_json"]), &args)
	var envMap map[string]string
	_ = json.Unmarshal([]byte(job.Payload["env_json"]), &envMap)
	if envMap == nil {
		envMap = make(map[string]string)
	}

	var secretKeys []string
	var secretVals []string
	if sec, serr := rt.Vault.GetTenantSecret(job.TenantID, job.TenantID, "runtime"); serr == nil {
		for k, v := range sec {
			envMap[k] = v
			secretKeys = append(secretKeys, k)
			secretVals = append(secretVals, v)
		}
	}

	workDir := strings.TrimSpace(job.Payload["work_dir"])
	if workDir == "" {
		workDir = filepath.Join(rt.StateDir, "work", job.TenantID, sanitizeProcessName(job.ID))
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return err
	}

	artifactPath := strings.TrimSpace(job.Payload["artifact_path"])
	if artifactPath == "" {
		artifactPath = filepath.Join(workDir, "result.txt")
	}

	if err := queue.BeginExternalEffect(ctx, "host.exec.commit", "execute supervised host command and persist artifact", map[string]string{
		"artifact_path": artifactPath,
	}); err != nil {
		return err
	}

	procName := sanitizeProcessName(job.ID)
	spec := pm.ProcessSpec{
		Name:          procName,
		Command:       cmdStr,
		Args:          args,
		WorkingDir:    workDir,
		Env:           envMap,
		SecretEnvKeys: secretKeys,
		Mode:          pm.ModeOneshot,
		RestartPolicy: pm.RestartNever,
		Signals: pm.SignalPolicy{
			StopSignal:       "SIGTERM",
			GracePeriod:      200 * time.Millisecond,
			KillProcessGroup: true,
		},
	}
	if _, sErr := rt.Supervisor.Status(procName); errors.Is(sErr, pm.ErrProcessNotFound) {
		if err := rt.Supervisor.Register(spec); err != nil {
			_ = queue.AbortExternalEffect(ctx, "host.exec.commit", "process registration failed before start")
			return queue.PermanentError(err)
		}
	}

	rt.totalProcessRuns.Add(1)
	if err := rt.Supervisor.Start(ctx, procName); err != nil {
		if _, statErr := os.Stat(artifactPath); errors.Is(statErr, os.ErrNotExist) {
			_ = queue.AbortExternalEffect(ctx, "host.exec.commit", "process failed to start")
		}
		return err
	}
	_ = rt.Queue.UpdateProgress(ctx, job.ID, 55, "process running")

	// Poll process completion while honoring cooperative context cancellation immediately
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	var finalStatus pm.ProcessStatus
	for {
		st, serr := rt.Supervisor.Status(procName)
		if serr != nil {
			return serr
		}
		if st.State == pm.StateExited || st.State == pm.StateStopped || st.State == pm.StateFailed {
			finalStatus = st
			break
		}
		select {
		case <-ctx.Done():
			stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			stopErr := rt.Supervisor.Stop(stopCtx, procName)
			cancel()
			if _, statErr := os.Stat(artifactPath); errors.Is(statErr, os.ErrNotExist) && stopErr == nil {
				_ = queue.AbortExternalEffect(ctx, "host.exec.commit", "supervised process terminated cleanly on cancellation")
			}
			return ctx.Err()
		case <-ticker.C:
		}
	}

	if finalStatus.LastExitCode != 0 || finalStatus.State == pm.StateFailed {
		if _, statErr := os.Stat(artifactPath); errors.Is(statErr, os.ErrNotExist) {
			_ = queue.AbortExternalEffect(ctx, "host.exec.commit", "process exited non-zero before artifact commit")
		}
		return fmt.Errorf("ops: process %s exited with code %d", procName, finalStatus.LastExitCode)
	}

	logs, _ := rt.Supervisor.Logs(procName, pm.StreamStdout, 20)
	var lines []string
	for _, l := range logs {
		lines = append(lines, vault.ScrubSecretValues(l.Line, secretVals...))
	}
	stdoutPreview := strings.Join(lines, "\n")

	// Ensure artifact exists (if command didn't write directly to artifactPath, write stdout transcript)
	if _, statErr := os.Stat(artifactPath); errors.Is(statErr, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(artifactPath), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(artifactPath, []byte(stdoutPreview+"\n"), 0o600); err != nil {
			return err
		}
	}
	artBytes, err := os.ReadFile(artifactPath)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(artBytes)
	artSHA := hex.EncodeToString(sum[:])

	opRec := OperationRecord{
		ID:             job.ID,
		TenantID:       job.TenantID,
		Kind:           JobTypeHostExec,
		Command:        cmdStr,
		ExitCode:       finalStatus.LastExitCode,
		ArtifactPath:   artifactPath,
		ArtifactSHA256: artSHA,
		StdoutPreview:  stdoutPreview,
		CompletedAt:    time.Now().UTC(),
	}
	if err := rt.saveOperationRecord(ctx, opRec); err != nil {
		return err
	}

	// Deterministic fault-injection hook AFTER external side effect & DB write, BEFORE CompleteExternalEffect!
	if rt.faultHook != nil {
		if ferr := rt.faultHook(job.ID, "host.exec.commit"); ferr != nil {
			return fmt.Errorf("%w: %v", queue.ErrUncertainOutcome, ferr)
		}
	}

	if err := queue.CompleteExternalEffect(ctx, "host.exec.commit", "sha256:"+artSHA, map[string]string{
		"artifact_sha256": artSHA,
	}); err != nil {
		return err
	}
	_ = queue.RecordStep(ctx, "record_outcome", "completed", "persisted artifact sha256:"+artSHA[:12])
	_ = rt.Queue.UpdateProgress(ctx, job.ID, 100, "completed")
	_ = rt.appendAudit(ctx, job.TenantID, job.CreatedBy, job.ID, "operation.completed", map[string]any{
		"artifact_sha256": artSHA,
		"exit_code":       finalStatus.LastExitCode,
	})
	return nil
}

func (rt *Runtime) reconcileHostExec(ctx context.Context, job queue.Job, effect queue.ExternalEffectRecord) (queue.ReconcileResult, error) {
	artPath := strings.TrimSpace(effect.Metadata["artifact_path"])
	if artPath != "" {
		if raw, err := os.ReadFile(artPath); err == nil {
			sum := sha256.Sum256(raw)
			artSHA := hex.EncodeToString(sum[:])
			opRec := OperationRecord{
				ID:             job.ID,
				TenantID:       job.TenantID,
				Kind:           JobTypeHostExec,
				Command:        job.Payload["command"],
				ExitCode:       0,
				ArtifactPath:   artPath,
				ArtifactSHA256: artSHA,
				CompletedAt:    time.Now().UTC(),
			}
			_ = rt.saveOperationRecord(ctx, opRec)
			_ = rt.appendAudit(ctx, job.TenantID, "reconciler", job.ID, "operation.reconciled_completed", map[string]any{
				"artifact_sha256": artSHA,
			})
			return queue.ReconcileResult{
				Outcome:     queue.ReconcileConfirmedCompleted,
				ExternalRef: "sha256:" + artSHA,
				Note:        "verified committed artifact on disk without re-executing host command",
				CompleteJob: true,
			}, nil
		}
	}
	_ = rt.appendAudit(ctx, job.TenantID, "reconciler", job.ID, "operation.reconciled_absent", nil)
	return queue.ReconcileResult{
		Outcome: queue.ReconcileConfirmedAbsent,
		Note:    "artifact absent; safe to re-queue host command",
	}, nil
}

func (rt *Runtime) handleStateBackup(ctx context.Context, job queue.Job) error {
	dest := strings.TrimSpace(job.Payload["backup_dest"])
	if dest == "" {
		dest = filepath.Join(rt.StateDir, "backups", job.ID+".bak.json")
	}
	_ = rt.Queue.UpdateProgress(ctx, job.ID, 30, "capturing online store backup")
	mf, err := rt.DB.Backup(ctx, dest)
	if err != nil {
		return err
	}
	if _, err := store.VerifyBackup(dest); err != nil {
		return err
	}
	opRec := OperationRecord{
		ID:             job.ID,
		TenantID:       job.TenantID,
		Kind:           JobTypeStateBackup,
		ArtifactPath:   dest,
		ArtifactSHA256: mf.SnapshotSHA256,
		CompletedAt:    time.Now().UTC(),
	}
	if err := rt.saveOperationRecord(ctx, opRec); err != nil {
		return err
	}
	_ = rt.Queue.UpdateProgress(ctx, job.ID, 100, "backup verified")
	_ = rt.appendAudit(ctx, job.TenantID, job.CreatedBy, job.ID, "backup.completed", map[string]any{
		"backup_dest":     dest,
		"snapshot_sha256": mf.SnapshotSHA256,
	})
	return nil
}

func (rt *Runtime) saveOperationRecord(ctx context.Context, rec OperationRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return rt.DB.WithTx(ctx, func(tx *store.Tx) error {
		if _, gerr := tx.Get("operations", rec.ID); gerr == nil {
			_, uerr := tx.Update("operations", rec.ID, store.Record{
				"tenant_id":   rec.TenantID,
				"kind":        rec.Kind,
				"record_json": string(raw),
			})
			return uerr
		}
		_, ierr := tx.Insert("operations", store.Record{
			"id":          rec.ID,
			"tenant_id":   rec.TenantID,
			"kind":        rec.Kind,
			"record_json": string(raw),
		})
		return ierr
	})
}

func (rt *Runtime) appendAudit(ctx context.Context, tenantID, actorID, opID, kind string, data map[string]any) error {
	if data == nil {
		data = map[string]any{}
	}
	data["tenant_id"] = tenantID
	data["actor_id"] = actorID
	if opID != "" {
		data["operation_id"] = opID
	}
	raw, _ := json.Marshal(data)
	_, err := rt.Journal.Append(ctx, journal.Entry{
		Kind: kind,
		Key:  []byte(tenantID + ":" + opID),
		Headers: map[string]string{
			"tenant_id":    tenantID,
			"actor_id":     actorID,
			"operation_id": opID,
		},
		Payload: raw,
	})
	return err
}

func sanitizeProcessName(id string) string {
	r := strings.NewReplacer(":", "-", "/", "-", "\\", "-", "#", "-", " ", "-")
	out := strings.Trim(r.Replace(strings.TrimSpace(id)), "-")
	if out == "" {
		return "op-proc"
	}
	return out
}

func nonEmptySlice(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return []string{s}
}
