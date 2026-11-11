package queue

import (
	"context"
	"fmt"
	"strings"
)

// TenantQuota defines per-tenant pending queue admission and concurrent execution caps.
type TenantQuota struct {
	MaxPending    int `json:"max_pending"`
	MaxConcurrent int `json:"max_concurrent"`
}

func cloneTenantQuotas(in map[string]TenantQuota) map[string]TenantQuota {
	if len(in) == 0 {
		return make(map[string]TenantQuota)
	}
	out := make(map[string]TenantQuota, len(in))
	for k, v := range in {
		if tk := strings.TrimSpace(k); tk != "" {
			out[tk] = v
		}
	}
	return out
}

func dedupScopeKey(tenantID, dedupKey string) string {
	dedupKey = strings.TrimSpace(dedupKey)
	if dedupKey == "" {
		return ""
	}
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return dedupKey
	}
	return tenantID + "\x00" + dedupKey
}

func (q *Queue) effectiveTenantMaxPendingLocked(tenantID string) int {
	if tenantID == "" {
		return 0
	}
	if tq, ok := q.tenantQuotas[tenantID]; ok && tq.MaxPending > 0 {
		return tq.MaxPending
	}
	return q.maxPendingPerTenant
}

func (q *Queue) effectiveTenantMaxConcurrentLocked(tenantID string) int {
	if tenantID == "" {
		return 0
	}
	if tq, ok := q.tenantQuotas[tenantID]; ok && tq.MaxConcurrent > 0 {
		return tq.MaxConcurrent
	}
	return q.maxConcurrentPerTenant
}

func (q *Queue) pendingAdmissionCountLocked() int {
	n := 0
	for _, j := range q.activeSet {
		if j != nil && j.Status == StatusPending {
			n++
		}
	}
	return n
}

func (q *Queue) checkTenantPendingQuotaLocked(tenantID string) error {
	maxPend := q.effectiveTenantMaxPendingLocked(tenantID)
	if maxPend <= 0 {
		return nil
	}
	pendingCount := 0
	for _, j := range q.activeSet {
		if j != nil && j.Status == StatusPending && j.TenantID == tenantID {
			pendingCount++
			if pendingCount >= maxPend {
				return fmt.Errorf("%w: tenant %q has %d pending jobs (limit %d)", ErrTenantQuotaExceeded, tenantID, pendingCount, maxPend)
			}
		}
	}
	return nil
}

// SetTenantQuota configures or updates custom pending and concurrency quotas for tenantID.
func (q *Queue) SetTenantQuota(tenantID string, quota TenantQuota) {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return
	}
	q.mu.Lock()
	if q.tenantQuotas == nil {
		q.tenantQuotas = make(map[string]TenantQuota)
	}
	if quota.MaxPending <= 0 && quota.MaxConcurrent <= 0 {
		delete(q.tenantQuotas, tenantID)
	} else {
		q.tenantQuotas[tenantID] = quota
	}
	q.mu.Unlock()
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
}

// GetTenantQuota returns the custom TenantQuota configured for tenantID, if any.
func (q *Queue) GetTenantQuota(tenantID string) (TenantQuota, bool) {
	tenantID = strings.TrimSpace(tenantID)
	q.mu.Lock()
	defer q.mu.Unlock()
	tq, ok := q.tenantQuotas[tenantID]
	return tq, ok
}

// TenantUsage returns the current pending and active running job counts for tenantID.
func (q *Queue) TenantUsage(tenantID string) (pending int, running int) {
	tenantID = strings.TrimSpace(tenantID)
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, j := range q.activeSet {
		if j == nil || j.TenantID != tenantID {
			continue
		}
		if j.Status == StatusPending {
			pending++
		} else if j.Status == StatusRunning || j.Status == StatusCancelling {
			running++
		}
	}
	return pending, running
}

// GetForTenant retrieves a job by ID while enforcing strict tenant ownership.
// If the job exists under a different TenantID, ErrTenantAccessDenied is returned.
func (q *Queue) GetForTenant(tenantID, jobID string) (Job, error) {
	tenantID = strings.TrimSpace(tenantID)
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[strings.TrimSpace(jobID)]
	if !ok || j == nil {
		return Job{}, ErrJobNotFound
	}
	if j.TenantID != tenantID {
		return Job{}, ErrTenantAccessDenied
	}
	return j.Clone(), nil
}

// ListForTenant returns all jobs owned by tenantID (optionally filtered by statusFilter), newest first.
func (q *Queue) ListForTenant(tenantID string, statusFilter JobStatus) []Job {
	tenantID = strings.TrimSpace(tenantID)
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []Job
	for i := len(q.order) - 1; i >= 0; i-- {
		j := q.jobs[q.order[i]]
		if j == nil || j.TenantID != tenantID {
			continue
		}
		if statusFilter != "" && j.Status != statusFilter {
			continue
		}
		out = append(out, j.Clone())
	}
	return out
}

// CancelJobForTenant cancels jobID only if it belongs to tenantID, denying cross-tenant cancellation.
func (q *Queue) CancelJobForTenant(ctx context.Context, tenantID, jobID, reason string) error {
	tenantID = strings.TrimSpace(tenantID)
	q.mu.Lock()
	j, ok := q.jobs[strings.TrimSpace(jobID)]
	if !ok || j == nil {
		q.mu.Unlock()
		return ErrJobNotFound
	}
	if j.TenantID != tenantID {
		q.mu.Unlock()
		return ErrTenantAccessDenied
	}
	q.mu.Unlock()
	return q.CancelJobWithReason(ctx, jobID, reason)
}
