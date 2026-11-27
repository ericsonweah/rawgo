package queue

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Version is the semantic version of the standalone rawgo-queue primitive.
const Version = "0.3.0"

var (
	// ErrDependencyCycle indicates a submitted job or EnqueueDAG specification contains a dependency cycle.
	ErrDependencyCycle = errors.New("queue: dependency graph contains a cycle")

	// ErrInvalidDependency indicates a job references an empty, duplicate, or non-existent parent dependency.
	ErrInvalidDependency = errors.New("queue: invalid or unknown parent job dependency")
)

// DependencyFailurePolicy governs how a child job behaves when any parent in DependsOn enters
// a terminal non-completed state (StatusFailed, StatusCancelled, or StatusExpired).
type DependencyFailurePolicy string

const (
	// DependencyFailCancel (default) durably cancels the child job with reason "dependency_failed:<parentID>"
	// and cascades cancellation transitively down the DAG.
	DependencyFailCancel DependencyFailurePolicy = "cancel"

	// DependencyAllowFailedParent treats terminal failed/cancelled/expired parents as satisfied dependencies
	// so cleanup, compensation, or fan-in summary jobs can still execute once all parents finish.
	DependencyAllowFailedParent DependencyFailurePolicy = "allow_failed_parent"
)

func normalizeDependencyFailurePolicy(p DependencyFailurePolicy) (DependencyFailurePolicy, error) {
	switch DependencyFailurePolicy(strings.ToLower(strings.TrimSpace(string(p)))) {
	case "", DependencyFailCancel:
		return DependencyFailCancel, nil
	case DependencyAllowFailedParent:
		return DependencyAllowFailedParent, nil
	default:
		return "", fmt.Errorf("%w: unsupported OnDependencyFailure policy %q", ErrInvalidDependency, p)
	}
}

// WithDependsOn configures parent job IDs that must reach StatusCompleted before this job becomes eligible.
func WithDependsOn(parentIDs ...string) JobOption {
	return func(j *Job) {
		for _, id := range parentIDs {
			if clean := strings.TrimSpace(id); clean != "" {
				j.DependsOn = append(j.DependsOn, clean)
			}
		}
	}
}

// WithDependencyFailurePolicy sets OnDependencyFailure ("cancel" default vs "allow_failed_parent").
func WithDependencyFailurePolicy(policy DependencyFailurePolicy) JobOption {
	return func(j *Job) {
		j.OnDependencyFailure = policy
	}
}

// DAGNodeSpec describes a single vertex in a multi-stage job DAG submitted via EnqueueDAG.
type DAGNodeSpec struct {
	// NodeKey is an optional logical node name within this DAG (e.g. "extract", "transform-a", "load").
	// Downstream nodes in the same EnqueueDAG call may reference either NodeKey or Job.ID in DependsOn.
	NodeKey string `json:"node_key,omitempty"`

	// Job defines the job payload, type, queue, retries, priority, and optional explicit Job.ID.
	Job Job `json:"job"`

	// DependsOn lists parent NodeKeys or Job IDs (merged with Job.DependsOn) that must complete first.
	DependsOn []string `json:"depends_on,omitempty"`

	// OnDependencyFailure overrides Job.OnDependencyFailure when non-empty ("cancel" default vs "allow_failed_parent").
	OnDependencyFailure DependencyFailurePolicy `json:"on_dependency_failure,omitempty"`
}

func sanitizeDAGKeyToken(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-' {
			b.WriteByte(ch)
		} else {
			b.WriteByte('_')
		}
		if b.Len() >= 32 {
			break
		}
	}
	return b.String()
}

func deterministicDAGJobID(dagID string, index int, key string, jobType string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(dagID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strconv.Itoa(index)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(key))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(jobType))
	sum := h.Sum(nil)
	tok := sanitizeDAGKeyToken(key)
	if tok == "" {
		tok = "n" + strconv.Itoa(index)
	}
	return fmt.Sprintf("%s_%s_%s", dagID, tok, hex.EncodeToString(sum[:6]))
}

func parseDAGSeqFromID(dagID string) uint64 {
	if !strings.HasPrefix(dagID, "dag_") {
		return 0
	}
	rest := strings.TrimPrefix(dagID, "dag_")
	if under := strings.IndexByte(rest, '_'); under > 0 {
		rest = rest[:under]
	}
	v, err := strconv.ParseUint(rest, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func isTerminalFailureStatus(st JobStatus) bool {
	return st == StatusFailed || st == StatusCancelled || st == StatusExpired
}

func isTerminalStatus(st JobStatus) bool {
	return st == StatusCompleted || isTerminalFailureStatus(st)
}

func (q *Queue) registerJobDependenciesLocked(childID string, parentIDs []string) {
	if childID == "" || len(parentIDs) == 0 {
		return
	}
	for _, pid := range parentIDs {
		existing := q.dependents[pid]
		already := false
		for _, cid := range existing {
			if cid == childID {
				already = true
				break
			}
		}
		if !already {
			q.dependents[pid] = append(existing, childID)
		}
	}
}

func (q *Queue) unregisterJobDependenciesLocked(childID string) {
	j := q.jobs[childID]
	if j == nil || len(j.DependsOn) == 0 {
		return
	}
	for _, pid := range j.DependsOn {
		kids := q.dependents[pid]
		for i := len(kids) - 1; i >= 0; i-- {
			if kids[i] == childID {
				kids = append(kids[:i], kids[i+1:]...)
			}
		}
		if len(kids) == 0 {
			delete(q.dependents, pid)
		} else {
			q.dependents[pid] = kids
		}
	}
}

func (q *Queue) hasNonTerminalDependentLocked(parentID string) bool {
	for _, cid := range q.dependents[parentID] {
		if child := q.jobs[cid]; child != nil && !isTerminalStatus(child.Status) {
			return true
		}
	}
	return false
}

// hasDependencyPathLocked checks whether targetID can reach startID by following DependsOn edges
// (i.e. whether adding childID -> parentID would create a cycle in existing jobs).
func (q *Queue) hasDependencyPathLocked(startParentID, childID string) bool {
	if startParentID == "" || childID == "" {
		return false
	}
	if startParentID == childID {
		return true
	}
	visited := map[string]bool{startParentID: true}
	stack := []string{startParentID}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		j := q.jobs[cur]
		if j == nil {
			continue
		}
		for _, anc := range j.DependsOn {
			if anc == childID {
				return true
			}
			if !visited[anc] {
				visited[anc] = true
				stack = append(stack, anc)
			}
		}
	}
	return false
}

func (q *Queue) validateAndEvaluateJobDepsLocked(
	jobID string,
	rawDeps []string,
	rawPolicy DependencyFailurePolicy,
) (normDeps []string, policy DependencyFailurePolicy, unmet int, failedParentID string, err error) {
	policy, err = normalizeDependencyFailurePolicy(rawPolicy)
	if err != nil {
		return nil, "", 0, "", err
	}
	if len(rawDeps) == 0 {
		return nil, "", 0, "", nil
	}

	seen := make(map[string]bool, len(rawDeps))
	normDeps = make([]string, 0, len(rawDeps))
	for _, d := range rawDeps {
		clean := strings.TrimSpace(d)
		if clean == "" {
			return nil, "", 0, "", fmt.Errorf("%w: empty dependency ID", ErrInvalidDependency)
		}
		if jobID != "" && clean == jobID {
			return nil, "", 0, "", fmt.Errorf("%w: job %q cannot depend on itself", ErrDependencyCycle, jobID)
		}
		if seen[clean] {
			continue
		}
		seen[clean] = true
		parent, exists := q.jobs[clean]
		if !exists || parent == nil {
			return nil, "", 0, "", fmt.Errorf("%w: unknown parent job %q", ErrInvalidDependency, clean)
		}
		if jobID != "" && q.hasDependencyPathLocked(clean, jobID) {
			return nil, "", 0, "", fmt.Errorf("%w: adding edge %q -> %q creates a cycle", ErrDependencyCycle, jobID, clean)
		}
		normDeps = append(normDeps, clean)

		switch parent.Status {
		case StatusCompleted:
			// Already satisfied.
		case StatusFailed, StatusCancelled, StatusExpired:
			if policy == DependencyAllowFailedParent {
				// Terminal parent is allowed by policy.
			} else if failedParentID == "" {
				failedParentID = clean
			}
		default:
			unmet++
		}
	}
	return normDeps, policy, unmet, failedParentID, nil
}

// evaluateChildStateFromParentsLocked idempotently computes unmet parent count and any disqualifying
// failed parent for child against live q.jobs state.
func (q *Queue) evaluateChildStateFromParentsLocked(child *Job, preferredTriggerParentID string) (unmet int, failedParentID string) {
	policy, err := normalizeDependencyFailurePolicy(child.OnDependencyFailure)
	if err != nil {
		policy = DependencyFailCancel
	}
	for _, pid := range child.DependsOn {
		p := q.jobs[pid]
		if p == nil {
			// If a completed parent was ever externally absent, treat as satisfied rather than wedging.
			continue
		}
		switch p.Status {
		case StatusCompleted:
			// Satisfied.
		case StatusFailed, StatusCancelled, StatusExpired:
			if policy == DependencyAllowFailedParent {
				// Satisfied under allow_failed_parent.
			} else {
				if pid == preferredTriggerParentID || failedParentID == "" {
					failedParentID = pid
				}
			}
		default:
			unmet++
		}
	}
	return unmet, failedParentID
}

// resolveDependentsOnTerminalLocked updates all direct and transitive downstream DAG dependents when
// parent transitions into StatusCompleted, StatusFailed, StatusCancelled, or StatusExpired.
// Caller must hold q.mu and include the returned mutated jobs in preparePersistJobsLocked.
func (q *Queue) resolveDependentsOnTerminalLocked(parent *Job, now time.Time) []*Job {
	mutated, _ := q.resolveDependentsWithPriorsLocked(parent, now)
	return mutated
}

func (q *Queue) resolveDependentsWithPriorsLocked(parent *Job, now time.Time) ([]*Job, []Job) {
	if parent == nil || !isTerminalStatus(parent.Status) || len(q.dependents[parent.ID]) == 0 {
		return nil, nil
	}

	worklist := []*Job{parent}
	mutatedSet := make(map[string]bool)
	var mutated []*Job
	var priors []Job

	for len(worklist) > 0 {
		cur := worklist[0]
		worklist = worklist[1:]

		children := q.dependents[cur.ID]
		for _, childID := range children {
			child := q.jobs[childID]
			if child == nil || child.Status != StatusPending {
				continue
			}

			unmet, failedParentID := q.evaluateChildStateFromParentsLocked(child, cur.ID)
			if failedParentID != "" {
				if !mutatedSet[child.ID] {
					priors = append(priors, child.Clone())
				}
				reason := "dependency_failed:" + failedParentID
				child.Status = StatusCancelled
				child.BlockedByDependencies = false
				child.UnmetDependencies = unmet
				child.CancelRequestedAt = now
				child.CancelledAt = now
				child.CancelReason = reason
				child.CancelAcknowledged = true
				child.LastError = reason
				child.UpdatedAt = now
				q.totalCancelled.Add(1)
				q.syncJobIndexesLocked(child)
				q.appendJobEventLocked(child, "job.cancelled", reason, "", child.Progress, map[string]string{
					"reason":           reason,
					"failed_parent_id": failedParentID,
				})
				if !mutatedSet[child.ID] {
					mutatedSet[child.ID] = true
					mutated = append(mutated, child)
				}
				// Cascade transitively to grandchildren!
				worklist = append(worklist, child)
				continue
			}

			wasBlocked := child.BlockedByDependencies
			nowBlocked := unmet > 0
			if child.UnmetDependencies != unmet || wasBlocked != nowBlocked {
				if !mutatedSet[child.ID] {
					priors = append(priors, child.Clone())
				}
				child.UnmetDependencies = unmet
				child.BlockedByDependencies = nowBlocked
				child.UpdatedAt = now
				q.syncJobIndexesLocked(child)
				if wasBlocked && !nowBlocked {
					q.appendJobEventLocked(child, "job.dependencies_resolved", "All parent dependencies completed; job unblocked", "", child.Progress, nil)
				}
				if !mutatedSet[child.ID] {
					mutatedSet[child.ID] = true
					mutated = append(mutated, child)
				}
			}
		}
	}
	return mutated, priors
}

// rebuildAndReconcileDAGDependenciesLocked reconstructs q.dependents on WAL/snapshot load and reconciles
// any pending child jobs whose parents completed or were cancelled during crash recovery.
func (q *Queue) rebuildAndReconcileDAGDependenciesLocked(now time.Time) []*Job {
	q.dependents = make(map[string][]string)
	var maxDAGSeq uint64
	for _, id := range q.order {
		j := q.jobs[id]
		if j == nil {
			continue
		}
		if j.DAGID != "" {
			if ds := parseDAGSeqFromID(j.DAGID); ds > maxDAGSeq {
				maxDAGSeq = ds
			}
		}
		if len(j.DependsOn) > 0 {
			q.registerJobDependenciesLocked(j.ID, j.DependsOn)
		}
	}
	if maxDAGSeq > q.dagSeq.Load() {
		q.dagSeq.Store(maxDAGSeq)
	}

	mutatedSet := make(map[string]bool)
	var mutated []*Job
	changed := true
	for changed {
		changed = false
		for _, id := range q.order {
			child := q.jobs[id]
			if child == nil || child.Status != StatusPending || len(child.DependsOn) == 0 {
				continue
			}
			unmet, failedParentID := q.evaluateChildStateFromParentsLocked(child, "")
			if failedParentID != "" {
				reason := "dependency_failed:" + failedParentID
				child.Status = StatusCancelled
				child.BlockedByDependencies = false
				child.UnmetDependencies = unmet
				child.CancelRequestedAt = now
				child.CancelledAt = now
				child.CancelReason = reason
				child.CancelAcknowledged = true
				child.LastError = reason
				child.UpdatedAt = now
				q.totalCancelled.Add(1)
				q.syncJobIndexesLocked(child)
				q.appendJobEventLocked(child, "job.cancelled", reason, "", child.Progress, map[string]string{
					"reason":           reason,
					"failed_parent_id": failedParentID,
				})
				if !mutatedSet[child.ID] {
					mutatedSet[child.ID] = true
					mutated = append(mutated, child)
				}
				changed = true
				continue
			}
			nowBlocked := unmet > 0
			if child.UnmetDependencies != unmet || child.BlockedByDependencies != nowBlocked {
				child.UnmetDependencies = unmet
				child.BlockedByDependencies = nowBlocked
				child.UpdatedAt = now
				if !mutatedSet[child.ID] {
					mutatedSet[child.ID] = true
					mutated = append(mutated, child)
				}
				changed = true
			}
			q.syncJobIndexesLocked(child)
		}
	}
	return mutated
}

// EnqueueDAG validates referential integrity and topological acyclicity via Kahn's algorithm + DFS
// (returning ErrDependencyCycle or ErrInvalidDependency before writing any job!), assigns deterministic
// IDs, enqueues root jobs as immediately eligible StatusPending, and holds downstream child jobs out of
// worker reservation (BlockedByDependencies == true) until every parent in DependsOn completes.
func (q *Queue) EnqueueDAG(ctx context.Context, specs []DAGNodeSpec) ([]Job, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(specs) == 0 {
		return nil, nil
	}

	// Phase 1: Pure pre-validation of keys, job types, policies, referential integrity, and Kahn + DFS acyclicity
	// BEFORE acquiring WAL/queue mutations.
	n := len(specs)
	nodeKeys := make([]string, n)
	rawMergedDeps := make([][]string, n)
	policies := make([]DependencyFailurePolicy, n)
	keyToIdx := make(map[string]int, n*2)

	for i := 0; i < n; i++ {
		sp := specs[i]
		if strings.TrimSpace(sp.Job.Type) == "" {
			return nil, errors.New("queue: job Type is required in DAGNodeSpec")
		}
		polInput := sp.OnDependencyFailure
		if polInput == "" {
			polInput = sp.Job.OnDependencyFailure
		}
		pol, err := normalizeDependencyFailurePolicy(polInput)
		if err != nil {
			return nil, err
		}
		policies[i] = pol

		nk := strings.TrimSpace(sp.NodeKey)
		jid := strings.TrimSpace(sp.Job.ID)
		primaryKey := nk
		if primaryKey == "" {
			primaryKey = jid
		}
		if primaryKey == "" {
			primaryKey = fmt.Sprintf("node_%d", i)
		}
		nodeKeys[i] = primaryKey

		if prev, dup := keyToIdx[primaryKey]; dup && prev != i {
			return nil, fmt.Errorf("%w: duplicate DAG node key %q", ErrInvalidDependency, primaryKey)
		}
		keyToIdx[primaryKey] = i
		if jid != "" && jid != primaryKey {
			if prev, dup := keyToIdx[jid]; dup && prev != i {
				return nil, fmt.Errorf("%w: duplicate DAG job ID %q", ErrInvalidDependency, jid)
			}
			keyToIdx[jid] = i
		}

		// Merge spec.DependsOn and spec.Job.DependsOn preserving order and deduplicating.
		var merged []string
		seenDep := make(map[string]bool)
		for _, src := range [][]string{sp.DependsOn, sp.Job.DependsOn} {
			for _, d := range src {
				clean := strings.TrimSpace(d)
				if clean == "" {
					return nil, fmt.Errorf("%w: node %q contains an empty dependency reference", ErrInvalidDependency, primaryKey)
				}
				if !seenDep[clean] {
					seenDep[clean] = true
					merged = append(merged, clean)
				}
			}
		}
		rawMergedDeps[i] = merged
	}

	tLock := time.Now()
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return nil, ErrQueueClosed
	}

	// Verify every dependency points either to an internal DAG node or an existing job in q.jobs,
	// and build internal adjacency lists for Kahn topological sorting + 3-color DFS cycle detection.
	adj := make([][]int, n) // parentIdx -> []childIdx
	inDegree := make([]int, n)
	externalParentDeps := make([][]string, n)

	for childIdx := 0; childIdx < n; childIdx++ {
		for _, depRef := range rawMergedDeps[childIdx] {
			if parentIdx, isInternal := keyToIdx[depRef]; isInternal {
				if parentIdx == childIdx {
					q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
					q.mu.Unlock()
					return nil, fmt.Errorf("%w: self-dependency on node %q", ErrDependencyCycle, nodeKeys[childIdx])
				}
				adj[parentIdx] = append(adj[parentIdx], childIdx)
				inDegree[childIdx]++
			} else if existingParent, exists := q.jobs[depRef]; exists && existingParent != nil {
				externalParentDeps[childIdx] = append(externalParentDeps[childIdx], depRef)
			} else {
				q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
				q.mu.Unlock()
				return nil, fmt.Errorf("%w: node %q depends on unknown parent %q", ErrInvalidDependency, nodeKeys[childIdx], depRef)
			}
		}
	}

	// 1. 3-color DFS cycle detection (0=unvisited, 1=visiting, 2=visited) for crisp cycle diagnostics.
	color := make([]uint8, n)
	var dfsVisit func(u int) bool
	dfsVisit = func(u int) bool {
		color[u] = 1
		for _, v := range adj[u] {
			if color[v] == 1 {
				return true
			}
			if color[v] == 0 && dfsVisit(v) {
				return true
			}
		}
		color[u] = 2
		return false
	}
	for i := 0; i < n; i++ {
		if color[i] == 0 && dfsVisit(i) {
			q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
			q.mu.Unlock()
			return nil, fmt.Errorf("%w: cycle detected in EnqueueDAG specification", ErrDependencyCycle)
		}
	}

	// 2. Kahn's topological sort (guarantees parents are always prepared and registered before children!).
	kahnQueue := make([]int, 0, n)
	for i := 0; i < n; i++ {
		if inDegree[i] == 0 {
			kahnQueue = append(kahnQueue, i)
		}
	}
	topoOrder := make([]int, 0, n)
	for len(kahnQueue) > 0 {
		u := kahnQueue[0]
		kahnQueue = kahnQueue[1:]
		topoOrder = append(topoOrder, u)
		for _, v := range adj[u] {
			inDegree[v]--
			if inDegree[v] == 0 {
				kahnQueue = append(kahnQueue, v)
			}
		}
	}
	if len(topoOrder) != n {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return nil, fmt.Errorf("%w: topological sort visited %d of %d nodes", ErrDependencyCycle, len(topoOrder), n)
	}

	// Check pending admission capacity up front for the entire DAG so partial DAGs are never committed.
	if q.pendingAdmissionCountLocked()+n > q.maxPending {
		q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
		q.mu.Unlock()
		return nil, ErrQueueCapacityExceeded
	}

	// Assign deterministic IDs for all nodes in the DAG.
	dagNum := q.dagSeq.Add(1)
	dagID := fmt.Sprintf("dag_%06d", dagNum)
	assignedIDs := make([]string, n)
	for i := 0; i < n; i++ {
		explicitID := strings.TrimSpace(specs[i].Job.ID)
		if explicitID != "" {
			if _, collision := q.jobs[explicitID]; collision && specs[i].Job.IdempotencyKey == "" {
				q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
				q.mu.Unlock()
				return nil, fmt.Errorf("%w: explicit DAG job ID %q already exists", ErrDuplicateJob, explicitID)
			}
			assignedIDs[i] = explicitID
		} else {
			assignedIDs[i] = deterministicDAGJobID(dagID, i, nodeKeys[i], strings.TrimSpace(specs[i].Job.Type))
		}
	}

	// Prepare all jobs in topological order (parents first, then children) and batch-commit to the WAL!
	enqueuedByIdx := make([]Job, n)
	var newlyCreated []Job
	var allPriors []Job
	var allCancels []context.CancelCauseFunc
	var lastTicket persistTicket

	rollbackDAGLocked := func() {
		for i := len(newlyCreated) - 1; i >= 0; i-- {
			nj := newlyCreated[i]
			q.unregisterJobDependenciesLocked(nj.ID)
			q.rollbackEnqueuedJobLocked(nj.ID, nj.DedupKey)
		}
		q.restorePriorSnapshotsLocked(allPriors)
	}

	for _, idx := range topoOrder {
		job := specs[idx].Job.Clone()
		job.ID = assignedIDs[idx]
		job.DAGID = dagID
		job.OnDependencyFailure = policies[idx]

		// Resolve all DependsOn references to canonical assigned Job IDs!
		resolvedDeps := make([]string, 0, len(rawMergedDeps[idx]))
		for _, depRef := range rawMergedDeps[idx] {
			if pIdx, isInternal := keyToIdx[depRef]; isInternal {
				resolvedDeps = append(resolvedDeps, assignedIDs[pIdx])
			} else {
				resolvedDeps = append(resolvedDeps, depRef)
			}
		}
		job.DependsOn = resolvedDeps

		q.invokeEnqueueHook(ctx, &job)
		cloned, ticket, cancels, err := q.enqueuePrepareLocked(ctx, job, false)
		if err != nil {
			rollbackDAGLocked()
			q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
			q.mu.Unlock()
			return nil, err
		}
		enqueuedByIdx[idx] = cloned
		if ticket.seq > 0 || ticket.legacyDone || q.storagePath == "" {
			newlyCreated = append(newlyCreated, cloned)
			allPriors = append(allPriors, ticket.priorSnapshots...)
			allCancels = append(allCancels, cancels...)
			if ticket.seq > 0 || ticket.legacyDone {
				lastTicket = ticket
			}
		}
	}

	q.statsMutexHoldNanos.Add(time.Since(tLock).Nanoseconds())
	q.mu.Unlock()

	if len(newlyCreated) > 0 {
		if err := q.commitPersistTicket(lastTicket); err != nil {
			if errors.Is(err, ErrStorageSyncAmbiguous) || q.storageAmbiguous.Load() {
				return nil, &UncertainCommitError{
					JobID: newlyCreated[0].ID,
					Cause: err,
				}
			}
			q.mu.Lock()
			rollbackDAGLocked()
			q.mu.Unlock()
			return nil, err
		}
		for _, cfn := range allCancels {
			cfn(ErrJobCancelled)
		}
		select {
		case q.wakeCh <- struct{}{}:
		default:
		}
	}

	if q.hasObserver.Load() {
		q.emitEvent(ctx, "queue.dag.enqueued", map[string]any{
			"dag_id":     dagID,
			"node_count": n,
		})
	}
	return enqueuedByIdx, nil
}

// ============================================================================
// Per-Queue Token-Bucket Outbound Rate Pacing (SetQueueRateLimit, NextReadyIn)
// ============================================================================

// QueueRateLimit reports the configured token-bucket rate pacing parameters and live token balance
// for a named outbound queue.
type QueueRateLimit struct {
	Queue           string  `json:"queue"`
	RatePerSec      float64 `json:"rate_per_sec"`
	Burst           int     `json:"burst"`
	AvailableTokens float64 `json:"available_tokens"`
}

type queueRateBucket struct {
	ratePerSec float64
	burst      int
	tokens     float64
	lastRefill time.Time
}

type queueRateUndo struct {
	tokens     float64
	lastRefill time.Time
}

func normalizeRateQueueName(queueName string) string {
	qn := strings.TrimSpace(queueName)
	if qn == "" {
		return "default"
	}
	return qn
}

// SetRateClock installs an optional clock function used for deterministic zero-sleep testing of
// per-queue token-bucket rate pacing (defaults to time.Now when nil).
func (q *Queue) SetRateClock(nowFn func() time.Time) {
	q.mu.Lock()
	q.rateClockFn = nowFn
	q.mu.Unlock()
}

func (q *Queue) rateClockNowLocked() time.Time {
	if q.rateClockFn != nil {
		return q.rateClockFn().UTC()
	}
	return time.Now().UTC()
}

func (b *queueRateBucket) refillAt(now time.Time) {
	if elapsed := now.Sub(b.lastRefill); elapsed > 0 {
		b.tokens += elapsed.Seconds() * b.ratePerSec
		if b.tokens > float64(b.burst) {
			b.tokens = float64(b.burst)
		}
		b.lastRefill = now
	} else if b.tokens > float64(b.burst) {
		b.tokens = float64(b.burst)
	}
}

func (b *queueRateBucket) peekTokensAt(now time.Time) float64 {
	tok := b.tokens
	if elapsed := now.Sub(b.lastRefill); elapsed > 0 {
		tok += elapsed.Seconds() * b.ratePerSec
	}
	if tok > float64(b.burst) {
		tok = float64(b.burst)
	}
	return tok
}

func (b *queueRateBucket) waitDurationAt(now time.Time) time.Duration {
	tok := b.peekTokensAt(now)
	if tok >= 1.0 {
		return 0
	}
	deficit := 1.0 - tok
	nanos := math.Ceil((deficit / b.ratePerSec) * float64(time.Second))
	if nanos < 1 {
		nanos = 1
	}
	return time.Duration(nanos)
}

// SetQueueRateLimit configures or updates per-queue token-bucket outbound rate pacing on queueName.
// Passing ratePerSec <= 0 clears any rate limit configured for queueName; burst <= 0 defaults to 1.
func (q *Queue) SetQueueRateLimit(queueName string, ratePerSec float64, burst int) {
	qn := normalizeRateQueueName(queueName)
	q.mu.Lock()
	if q.queueRateLimits == nil {
		q.queueRateLimits = make(map[string]*queueRateBucket)
	}
	if ratePerSec <= 0 || math.IsNaN(ratePerSec) || math.IsInf(ratePerSec, 0) {
		delete(q.queueRateLimits, qn)
		q.mu.Unlock()
		select {
		case q.wakeCh <- struct{}{}:
		default:
		}
		return
	}
	if burst <= 0 {
		burst = 1
	}
	now := q.rateClockNowLocked()
	q.queueRateLimits[qn] = &queueRateBucket{
		ratePerSec: ratePerSec,
		burst:      burst,
		tokens:     float64(burst),
		lastRefill: now,
	}
	q.mu.Unlock()
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
}

// ClearQueueRateLimit removes any outbound rate pacing limit on queueName.
func (q *Queue) ClearQueueRateLimit(queueName string) {
	q.SetQueueRateLimit(queueName, 0, 0)
}

// GetQueueRateLimit returns the active QueueRateLimit configuration and available tokens for queueName.
func (q *Queue) GetQueueRateLimit(queueName string) (QueueRateLimit, bool) {
	qn := normalizeRateQueueName(queueName)
	q.mu.Lock()
	defer q.mu.Unlock()
	b, ok := q.queueRateLimits[qn]
	if !ok || b == nil {
		return QueueRateLimit{}, false
	}
	now := q.rateClockNowLocked()
	b.refillAt(now)
	return QueueRateLimit{
		Queue:           qn,
		RatePerSec:      b.ratePerSec,
		Burst:           b.burst,
		AvailableTokens: b.tokens,
	}, true
}

// NextReadyIn returns the duration until queueName can claim its next rate-paced job
// (0 when queueName is not rate-limited or already holds >= 1.0 token).
func (q *Queue) NextReadyIn(queueName string) time.Duration {
	qn := normalizeRateQueueName(queueName)
	q.mu.Lock()
	defer q.mu.Unlock()
	b, ok := q.queueRateLimits[qn]
	if !ok || b == nil {
		return 0
	}
	now := q.rateClockNowLocked()
	return b.waitDurationAt(now)
}

func (q *Queue) canClaimFromRateLimitedQueueLocked(queueName string, now time.Time) (bool, time.Duration) {
	if len(q.queueRateLimits) == 0 {
		return true, 0
	}
	b := q.queueRateLimits[normalizeRateQueueName(queueName)]
	if b == nil {
		return true, 0
	}
	wait := b.waitDurationAt(now)
	if wait <= 0 {
		return true, 0
	}
	return false, wait
}

func (q *Queue) consumeQueueRateTokenLocked(queueName string, now time.Time) (queueRateUndo, bool) {
	if len(q.queueRateLimits) == 0 {
		return queueRateUndo{}, false
	}
	b := q.queueRateLimits[normalizeRateQueueName(queueName)]
	if b == nil {
		return queueRateUndo{}, false
	}
	undo := queueRateUndo{
		tokens:     b.tokens,
		lastRefill: b.lastRefill,
	}
	b.refillAt(now)
	b.tokens -= 1.0
	if b.tokens < 0 {
		b.tokens = 0
	}
	return undo, true
}

func (q *Queue) restoreQueueRateTokenLocked(queueName string, undo queueRateUndo, had bool) {
	if !had || len(q.queueRateLimits) == 0 {
		return
	}
	if b := q.queueRateLimits[normalizeRateQueueName(queueName)]; b != nil {
		b.tokens = undo.tokens
		b.lastRefill = undo.lastRefill
	}
}

func (q *Queue) armRateWakeTimerLocked(delay time.Duration) {
	if delay <= 0 || !q.workersRunning || q.closed {
		return
	}
	// Only arm a real wall-clock timer when using real wall-clock time (not a manual test clock).
	if q.rateClockFn != nil {
		return
	}
	if q.rateWakeTimer == nil {
		q.rateWakeTimer = time.AfterFunc(delay, func() {
			select {
			case q.wakeCh <- struct{}{}:
			default:
			}
		})
		return
	}
	q.rateWakeTimer.Reset(delay)
}

func (q *Queue) stopRateWakeTimerLocked() {
	if q.rateWakeTimer != nil {
		q.rateWakeTimer.Stop()
		q.rateWakeTimer = nil
	}
}
