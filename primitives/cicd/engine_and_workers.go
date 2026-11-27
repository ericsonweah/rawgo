package cicd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	// ErrRunNotFound is returned when a pipeline run ID does not exist.
	ErrRunNotFound = errors.New("cicd: pipeline run not found")
	// ErrTaskNotAwaitingApproval is returned when approving or rejecting a task that is not waiting on a manual gate.
	ErrTaskNotAwaitingApproval = errors.New("cicd: task is not awaiting approval")
	// ErrApprovalRejected is returned when an operator rejects a manual approval gate.
	ErrApprovalRejected = errors.New("cicd: manual approval gate rejected")
	// ErrUnknownAction is returned when a task references an unregistered Action handler.
	ErrUnknownAction = errors.New("cicd: unknown task action handler")
)

// TaskExecutionContext provides task handlers with parameters, merged environment variables,
// secret-redacting log output, and access to the engine's artifact and build cache subsystems.
type TaskExecutionContext struct {
	RunID      string
	PipelineID string
	Task       PlannedTask
	Params     map[string]string
	Env        map[string]string
	Artifacts  *ArtifactStore
	Cache      *BuildCache
	logBuf     *bytes.Buffer
	scrubber   *SecretScrubber
}

// Logf writes a formatted log line through the run's SecretScrubber.
func (tc *TaskExecutionContext) Logf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if tc.scrubber != nil {
		msg = tc.scrubber.Scrub(msg)
	}
	tc.logBuf.WriteString(msg)
	if !strings.HasSuffix(msg, "\n") {
		tc.logBuf.WriteByte('\n')
	}
}

// TaskHandlerFunc is an in-process Go task execution handler.
type TaskHandlerFunc func(ctx context.Context, tc *TaskExecutionContext) error

// SecretScrubber replaces registered secret values with "[REDACTED]" in logs and diagnostic messages.
type SecretScrubber struct {
	secrets []string
}

// NewSecretScrubber creates a SecretScrubber from a map of secret key-value pairs.
func NewSecretScrubber(secretMap map[string]string) *SecretScrubber {
	var vals []string
	for _, v := range secretMap {
		trimmed := strings.TrimSpace(v)
		if len(trimmed) >= 3 {
			vals = append(vals, trimmed)
		}
	}
	// Sort longest first so longer secrets are scrubbed before substrings
	slices.SortFunc(vals, func(a, b string) int {
		return len(b) - len(a)
	})
	return &SecretScrubber{secrets: vals}
}

// Scrub replaces any occurrence of a registered secret value in s with "[REDACTED]".
func (s *SecretScrubber) Scrub(text string) string {
	if s == nil || len(s.secrets) == 0 || text == "" {
		return text
	}
	out := text
	for _, sec := range s.secrets {
		out = strings.ReplaceAll(out, sec, "[REDACTED]")
	}
	return out
}

// ApprovalRecord captures an audit trail entry for a manual approval gate.
type ApprovalRecord struct {
	TaskID    string    `json:"task_id"`
	Approver  string    `json:"approver"`
	Approved  bool      `json:"approved"`
	Comment   string    `json:"comment,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// TaskResult records the execution state and diagnostics of a single task node.
type TaskResult struct {
	TaskID          string            `json:"task_id"`
	Status          RunStatus         `json:"status"`
	Attempts        int               `json:"attempts"`
	WorkerID        string            `json:"worker_id,omitempty"`
	StartedAt       time.Time         `json:"started_at,omitempty"`
	CompletedAt     time.Time         `json:"completed_at,omitempty"`
	Duration        time.Duration     `json:"duration,omitempty"`
	Output          string            `json:"output,omitempty"`
	Error           string            `json:"error,omitempty"`
	CacheHit        bool              `json:"cache_hit,omitempty"`
	ArtifactDigests map[string]string `json:"artifact_digests,omitempty"`
}

// PipelineRun represents the durable state of a pipeline execution.
type PipelineRun struct {
	RunID       string                 `json:"run_id"`
	PipelineID  string                 `json:"pipeline_id"`
	CommitSHA   string                 `json:"commit_sha,omitempty"`
	Branch      string                 `json:"branch,omitempty"`
	TriggeredBy string                 `json:"triggered_by,omitempty"`
	Status      RunStatus              `json:"status"`
	Params      map[string]string      `json:"params,omitempty"`
	TaskResults map[string]*TaskResult `json:"task_results"`
	Approvals   []ApprovalRecord       `json:"approvals,omitempty"`
	StartedAt   time.Time              `json:"started_at"`
	CompletedAt time.Time              `json:"completed_at,omitempty"`
}

// RunStateStore persists PipelineRun state for auditability and crash recovery.
type RunStateStore interface {
	SaveRun(run *PipelineRun) error
	GetRun(runID string) (*PipelineRun, error)
	ListRuns() ([]*PipelineRun, error)
}

// MemoryStateStore is a concurrency-safe in-memory RunStateStore.
type MemoryStateStore struct {
	mu   sync.RWMutex
	runs map[string]*PipelineRun
}

// NewMemoryStateStore creates an in-memory RunStateStore.
func NewMemoryStateStore() *MemoryStateStore {
	return &MemoryStateStore{
		runs: make(map[string]*PipelineRun),
	}
}

// SaveRun stores a deep copy of run.
func (s *MemoryStateStore) SaveRun(run *PipelineRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs[run.RunID] = clonePipelineRun(run)
	return nil
}

// GetRun retrieves a cloned PipelineRun by ID.
func (s *MemoryStateStore) GetRun(runID string) (*PipelineRun, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.runs[runID]
	if !ok {
		return nil, ErrRunNotFound
	}
	return clonePipelineRun(r), nil
}

// ListRuns returns all stored pipeline runs sorted newest-first.
func (s *MemoryStateStore) ListRuns() ([]*PipelineRun, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*PipelineRun, 0, len(s.runs))
	for _, r := range s.runs {
		out = append(out, clonePipelineRun(r))
	}
	slices.SortFunc(out, func(a, b *PipelineRun) int {
		return b.StartedAt.Compare(a.StartedAt)
	})
	return out, nil
}

// FileStateStore persists each PipelineRun atomically as a JSON file in a directory.
type FileStateStore struct {
	mu  sync.Mutex
	dir string
}

// NewFileStateStore creates a durable FileStateStore rooted at dir.
func NewFileStateStore(dir string) (*FileStateStore, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	return &FileStateStore{dir: dir}, nil
}

// SaveRun writes run atomically via a temporary file and rename.
func (fs *FileStateStore) SaveRun(run *PipelineRun) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	data, err := json.MarshalIndent(run, "", "  ")
	if err != nil {
		return err
	}
	target := filepath.Join(fs.dir, run.RunID+".json")
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

// GetRun loads a PipelineRun from disk.
func (fs *FileStateStore) GetRun(runID string) (*PipelineRun, error) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	cleanID := filepath.Base(runID)
	data, err := os.ReadFile(filepath.Join(fs.dir, cleanID+".json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrRunNotFound
		}
		return nil, err
	}
	var run PipelineRun
	if err := json.Unmarshal(data, &run); err != nil {
		return nil, err
	}
	return &run, nil
}

// ListRuns reads all persisted PipelineRun records from disk.
func (fs *FileStateStore) ListRuns() ([]*PipelineRun, error) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	entries, err := os.ReadDir(fs.dir)
	if err != nil {
		return nil, err
	}
	var out []*PipelineRun
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(fs.dir, entry.Name()))
		if err != nil {
			continue
		}
		var r PipelineRun
		if err := json.Unmarshal(data, &r); err == nil {
			out = append(out, &r)
		}
	}
	slices.SortFunc(out, func(a, b *PipelineRun) int {
		return b.StartedAt.Compare(a.StartedAt)
	})
	return out, nil
}

// WorkerLease represents a time-bounded task execution lease granted to a remote or local worker.
type WorkerLease struct {
	LeaseID    string    `json:"lease_id"`
	RunID      string    `json:"run_id"`
	TaskID     string    `json:"task_id"`
	WorkerID   string    `json:"worker_id"`
	AcquiredAt time.Time `json:"acquired_at"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// RunOptions supplies runtime parameters, secrets, and trigger metadata for a pipeline execution.
type RunOptions struct {
	RunID       string
	CommitSHA   string
	Branch      string
	TriggeredBy string
	Params      map[string]string
	Secrets     map[string]string
	ResumeRun   *PipelineRun
}

// EngineOptions configures a CI/CD Engine instance.
type EngineOptions struct {
	MaxConcurrency int
	StateStore     RunStateStore
	Artifacts      *ArtifactStore
	Cache          *BuildCache
	LeaseTTL       time.Duration
}

type approvalGateChan struct {
	approved bool
	approver string
	comment  string
}

// Engine orchestrates pipeline planning, DAG execution, worker leases, approval gates,
// build caching, artifact storage, and deployment coordination.
type Engine struct {
	mu             sync.RWMutex
	maxConcurrency int
	stateStore     RunStateStore
	Artifacts      *ArtifactStore
	Cache          *BuildCache
	Deployments    *DeploymentManager
	leaseTTL       time.Duration

	handlers  map[string]TaskHandlerFunc
	pipelines map[string]PipelineSpec
	gates     map[string]chan approvalGateChan
	leases    map[string]*WorkerLease
}

// NewEngine creates a configured CI/CD Engine without starting background goroutines on import.
func NewEngine(opts EngineOptions) *Engine {
	if opts.MaxConcurrency <= 0 {
		opts.MaxConcurrency = 4
	}
	if opts.StateStore == nil {
		opts.StateStore = NewMemoryStateStore()
	}
	if opts.Artifacts == nil {
		opts.Artifacts = NewArtifactStore(0)
	}
	if opts.Cache == nil {
		opts.Cache = NewBuildCache()
	}
	if opts.LeaseTTL <= 0 {
		opts.LeaseTTL = 30 * time.Second
	}
	e := &Engine{
		maxConcurrency: opts.MaxConcurrency,
		stateStore:     opts.StateStore,
		Artifacts:      opts.Artifacts,
		Cache:          opts.Cache,
		Deployments:    NewDeploymentManager(),
		leaseTTL:       opts.LeaseTTL,
		handlers:       make(map[string]TaskHandlerFunc),
		pipelines:      make(map[string]PipelineSpec),
		gates:          make(map[string]chan approvalGateChan),
		leases:         make(map[string]*WorkerLease),
	}
	// Register built-in "exec" action handler using explicit argv (never sh -c)
	e.RegisterAction("exec", func(ctx context.Context, tc *TaskExecutionContext) error {
		if len(tc.Task.Spec.Command) == 0 {
			return errors.New("cicd: exec action requires non-empty Command argv")
		}
		cmd := exec.CommandContext(ctx, tc.Task.Spec.Command[0], tc.Task.Spec.Command[1:]...)
		envList := os.Environ()
		for k, v := range tc.Env {
			envList = append(envList, k+"="+v)
		}
		cmd.Env = envList
		out, err := cmd.CombinedOutput()
		if len(out) > 0 {
			tc.Logf("%s", string(out))
		}
		return err
	})
	return e
}

// RegisterAction registers a named in-process Go TaskHandlerFunc.
func (e *Engine) RegisterAction(name string, fn TaskHandlerFunc) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.handlers[strings.TrimSpace(name)] = fn
}

// RegisterPipeline validates and registers a reusable PipelineSpec.
func (e *Engine) RegisterPipeline(spec PipelineSpec) (*ExecutionPlan, error) {
	plan, err := CompilePlan(spec)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	e.pipelines[spec.ID] = spec
	e.mu.Unlock()
	return plan, nil
}

// GetRun retrieves a PipelineRun from the Engine's RunStateStore.
func (e *Engine) GetRun(runID string) (*PipelineRun, error) {
	return e.stateStore.GetRun(runID)
}

// ListRuns returns all persisted runs from the Engine's RunStateStore.
func (e *Engine) ListRuns() ([]*PipelineRun, error) {
	return e.stateStore.ListRuns()
}

// ApproveTask approves a task currently paused in StatusAwaitingApproval.
func (e *Engine) ApproveTask(runID, taskID, approver, comment string) error {
	return e.resolveApprovalGate(runID, taskID, true, approver, comment)
}

// RejectTask rejects a task currently paused in StatusAwaitingApproval.
func (e *Engine) RejectTask(runID, taskID, approver, comment string) error {
	return e.resolveApprovalGate(runID, taskID, false, approver, comment)
}

func (e *Engine) resolveApprovalGate(runID, taskID string, approved bool, approver, comment string) error {
	key := runID + "::" + taskID
	e.mu.RLock()
	ch, ok := e.gates[key]
	e.mu.RUnlock()
	if !ok {
		return ErrTaskNotAwaitingApproval
	}
	select {
	case ch <- approvalGateChan{approved: approved, approver: approver, comment: comment}:
		return nil
	default:
		return nil
	}
}

// AcquireLease grants a time-bounded WorkerLease for a task to workerID.
func (e *Engine) AcquireLease(runID, taskID, workerID string) *WorkerLease {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now().UTC()
	lease := &WorkerLease{
		LeaseID:    generateID("lease"),
		RunID:      runID,
		TaskID:     taskID,
		WorkerID:   workerID,
		AcquiredAt: now,
		ExpiresAt:  now.Add(e.leaseTTL),
	}
	e.leases[lease.LeaseID] = lease
	return lease
}

// HeartbeatLease extends an active WorkerLease's expiration timestamp.
func (e *Engine) HeartbeatLease(leaseID string) (*WorkerLease, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	lease, ok := e.leases[leaseID]
	if !ok {
		return nil, errors.New("cicd: lease not found")
	}
	lease.ExpiresAt = time.Now().UTC().Add(e.leaseTTL)
	cp := *lease
	return &cp, nil
}

// ExecutePipeline compiles and executes spec across topological DAG layers with bounded concurrency,
// retries, cache restoration, secret scrubbing, and durable state persistence.
func (e *Engine) ExecutePipeline(ctx context.Context, spec PipelineSpec, opts RunOptions) (*PipelineRun, error) {
	plan, err := CompilePlan(spec)
	if err != nil {
		return nil, err
	}

	scrubber := NewSecretScrubber(opts.Secrets)
	mergedParams := make(map[string]string, len(spec.Parameters)+len(opts.Params))
	maps.Copy(mergedParams, spec.Parameters)
	maps.Copy(mergedParams, opts.Params)

	var run *PipelineRun
	if opts.ResumeRun != nil {
		run = clonePipelineRun(opts.ResumeRun)
		run.Status = StatusRunning
	} else {
		runID := strings.TrimSpace(opts.RunID)
		if runID == "" {
			runID = generateID("run")
		}
		run = &PipelineRun{
			RunID:       runID,
			PipelineID:  spec.ID,
			CommitSHA:   opts.CommitSHA,
			Branch:      opts.Branch,
			TriggeredBy: opts.TriggeredBy,
			Status:      StatusRunning,
			Params:      mergedParams,
			TaskResults: make(map[string]*TaskResult, len(plan.Tasks)),
			StartedAt:   time.Now().UTC(),
		}
		for id := range plan.Tasks {
			run.TaskResults[id] = &TaskResult{
				TaskID: id,
				Status: StatusPending,
			}
		}
	}
	_ = e.stateStore.SaveRun(run)

	var runMu sync.Mutex
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	var firstErr error
	sem := make(chan struct{}, e.maxConcurrency)

	for _, layer := range plan.Layers {
		if runCtx.Err() != nil {
			break
		}
		var wg sync.WaitGroup
		for _, pt := range layer {
			pt := pt
			runMu.Lock()
			existing := run.TaskResults[pt.Spec.ID]
			// Safe idempotent resume: skip tasks that already succeeded in a prior run attempt
			if existing != nil && existing.Status == StatusSucceeded {
				runMu.Unlock()
				continue
			}
			// Check if any upstream dependency failed or was skipped
			upstreamFailed := false
			for _, depID := range pt.Spec.Needs {
				depRes := run.TaskResults[depID]
				if depRes == nil || (depRes.Status != StatusSucceeded && !plan.Tasks[depID].Spec.ContinueOnError) {
					upstreamFailed = true
					break
				}
			}
			if upstreamFailed {
				run.TaskResults[pt.Spec.ID].Status = StatusSkipped
				_ = e.stateStore.SaveRun(run)
				runMu.Unlock()
				continue
			}
			runMu.Unlock()

			// Evaluate conditional execution
			mergedEnv := make(map[string]string, len(spec.Env)+len(pt.Spec.Env)+len(opts.Secrets))
			maps.Copy(mergedEnv, spec.Env)
			maps.Copy(mergedEnv, pt.Spec.Env)
			maps.Copy(mergedEnv, opts.Secrets)

			if !shouldRunTask(pt.Spec, mergedParams, mergedEnv) {
				runMu.Lock()
				run.TaskResults[pt.Spec.ID].Status = StatusSkipped
				_ = e.stateStore.SaveRun(run)
				runMu.Unlock()
				continue
			}

			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-runCtx.Done():
					runMu.Lock()
					if run.TaskResults[pt.Spec.ID].Status == StatusPending {
						run.TaskResults[pt.Spec.ID].Status = StatusCancelled
					}
					runMu.Unlock()
					return
				}

				// Manual approval gate check
				if pt.Spec.RequiresApproval {
					gateKey := run.RunID + "::" + pt.Spec.ID
					gateCh := make(chan approvalGateChan, 1)
					e.mu.Lock()
					e.gates[gateKey] = gateCh
					e.mu.Unlock()
					defer func() {
						e.mu.Lock()
						delete(e.gates, gateKey)
						e.mu.Unlock()
					}()

					runMu.Lock()
					run.TaskResults[pt.Spec.ID].Status = StatusAwaitingApproval
					run.Status = StatusAwaitingApproval
					_ = e.stateStore.SaveRun(run)
					runMu.Unlock()

					select {
					case <-runCtx.Done():
						runMu.Lock()
						run.TaskResults[pt.Spec.ID].Status = StatusCancelled
						_ = e.stateStore.SaveRun(run)
						runMu.Unlock()
						return
					case decision := <-gateCh:
						runMu.Lock()
						run.Approvals = append(run.Approvals, ApprovalRecord{
							TaskID:    pt.Spec.ID,
							Approver:  decision.approver,
							Approved:  decision.approved,
							Comment:   decision.comment,
							Timestamp: time.Now().UTC(),
						})
						if !decision.approved {
							run.TaskResults[pt.Spec.ID].Status = StatusFailed
							run.TaskResults[pt.Spec.ID].Error = ErrApprovalRejected.Error()
							if firstErr == nil {
								firstErr = ErrApprovalRejected
							}
							_ = e.stateStore.SaveRun(run)
							if spec.FailFast {
								cancelRun()
							}
							runMu.Unlock()
							return
						}
						run.Status = StatusRunning
						_ = e.stateStore.SaveRun(run)
						runMu.Unlock()
					}
				}

				err := e.runSingleTask(runCtx, spec, run, &runMu, pt, mergedParams, mergedEnv, scrubber)
				if err != nil && !pt.Spec.ContinueOnError {
					runMu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					runMu.Unlock()
					if spec.FailFast {
						cancelRun()
					}
				}
			}()
		}
		wg.Wait()
		if firstErr != nil && spec.FailFast {
			break
		}
	}

	runMu.Lock()
	run.CompletedAt = time.Now().UTC()
	if firstErr != nil {
		if errors.Is(firstErr, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			run.Status = StatusCancelled
		} else {
			run.Status = StatusFailed
		}
	} else if ctx.Err() != nil {
		run.Status = StatusCancelled
		firstErr = ctx.Err()
	} else {
		run.Status = StatusSucceeded
	}
	_ = e.stateStore.SaveRun(run)
	finalCopy := clonePipelineRun(run)
	runMu.Unlock()

	return finalCopy, firstErr
}

func (e *Engine) runSingleTask(
	ctx context.Context,
	spec PipelineSpec,
	run *PipelineRun,
	runMu *sync.Mutex,
	pt PlannedTask,
	params map[string]string,
	env map[string]string,
	scrubber *SecretScrubber,
) error {
	e.mu.RLock()
	handler, ok := e.handlers[strings.TrimSpace(pt.Spec.Action)]
	e.mu.RUnlock()
	if !ok {
		err := fmt.Errorf("%w: %s", ErrUnknownAction, pt.Spec.Action)
		runMu.Lock()
		tr := run.TaskResults[pt.Spec.ID]
		tr.Status = StatusFailed
		tr.Error = err.Error()
		_ = e.stateStore.SaveRun(run)
		runMu.Unlock()
		return err
	}

	lease := e.AcquireLease(run.RunID, pt.Spec.ID, "local-worker")
	start := time.Now().UTC()
	cacheHit := false
	if pt.Spec.CacheKey != "" && e.Cache != nil {
		if _, found := e.Cache.RestoreCache(pt.Spec.CacheKey); found {
			cacheHit = true
		}
	}

	runMu.Lock()
	tr := run.TaskResults[pt.Spec.ID]
	tr.Status = StatusRunning
	tr.WorkerID = lease.WorkerID
	tr.StartedAt = start
	tr.CacheHit = cacheHit
	_ = e.stateStore.SaveRun(run)
	runMu.Unlock()

	maxAttempts := 1 + max(0, pt.Spec.Retries)
	timeout := pt.Spec.Timeout
	if timeout <= 0 {
		timeout = spec.DefaultTimeout
	}
	backoff := pt.Spec.RetryBackoff
	if backoff <= 0 {
		backoff = 5 * time.Millisecond
	}

	var logBuf bytes.Buffer
	var lastErr error
	attempts := 0

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if ctx.Err() != nil {
			lastErr = ctx.Err()
			break
		}
		attempts = attempt
		tCtx := ctx
		var cancel context.CancelFunc
		if timeout > 0 {
			tCtx, cancel = context.WithTimeout(ctx, timeout)
		}
		tc := &TaskExecutionContext{
			RunID:      run.RunID,
			PipelineID: spec.ID,
			Task:       pt,
			Params:     params,
			Env:        env,
			Artifacts:  e.Artifacts,
			Cache:      e.Cache,
			logBuf:     &logBuf,
			scrubber:   scrubber,
		}
		lastErr = handler(tCtx, tc)
		if cancel != nil {
			cancel()
		}
		if lastErr == nil {
			break
		}
		if attempt < maxAttempts {
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				lastErr = ctx.Err()
			case <-timer.C:
			}
		}
	}

	completed := time.Now().UTC()
	runMu.Lock()
	defer runMu.Unlock()
	tr = run.TaskResults[pt.Spec.ID]
	tr.Attempts = attempts
	tr.CompletedAt = completed
	tr.Duration = completed.Sub(start)
	tr.Output = scrubber.Scrub(logBuf.String())
	if lastErr != nil {
		tr.Error = scrubber.Scrub(lastErr.Error())
		if errors.Is(lastErr, context.Canceled) {
			tr.Status = StatusCancelled
		} else {
			tr.Status = StatusFailed
		}
	} else {
		tr.Status = StatusSucceeded
		tr.Error = ""
		if pt.Spec.CacheKey != "" && !cacheHit && e.Cache != nil {
			e.Cache.SaveCache(pt.Spec.CacheKey, []byte("cached:"+pt.Spec.ID))
		}
	}
	_ = e.stateStore.SaveRun(run)
	return lastErr
}

func shouldRunTask(spec TaskSpec, params, env map[string]string) bool {
	for k, want := range spec.IfParamEquals {
		if params[k] != want {
			return false
		}
	}
	if spec.Condition != nil && !spec.Condition(params, env) {
		return false
	}
	return true
}

func clonePipelineRun(r *PipelineRun) *PipelineRun {
	if r == nil {
		return nil
	}
	cp := *r
	cp.Params = maps.Clone(r.Params)
	cp.Approvals = slices.Clone(r.Approvals)
	cp.TaskResults = make(map[string]*TaskResult, len(r.TaskResults))
	for k, tr := range r.TaskResults {
		if tr != nil {
			trCopy := *tr
			trCopy.ArtifactDigests = maps.Clone(tr.ArtifactDigests)
			cp.TaskResults[k] = &trCopy
		}
	}
	return &cp
}

func generateID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}
