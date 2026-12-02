package scheduler

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// WorkloadCronSpec defines an environment-scoped cron schedule with timezone and timeout bounds.
type WorkloadCronSpec struct {
	JobID      string `json:"job_id"`
	Expression string `json:"expression"`
	TimeZone   string `json:"time_zone"`
	Command    string `json:"command"`
	TimeoutSec int    `json:"timeout_sec"`
}

// ValidateAndPreviewCron validates a 5-field POSIX cron expression (or @hourly/@daily/@weekly/@monthly descriptor)
// and IANA timezone, returning its canonical expression and up to count upcoming occurrences after `after`.
func ValidateAndPreviewCron(expr, timezone string, after time.Time, count int) ([]time.Time, string, error) {
	tzName := strings.TrimSpace(timezone)
	if tzName == "" {
		tzName = "UTC"
	}
	loc, err := ResolveLocation(tzName)
	if err != nil {
		return nil, "", err
	}
	sched, err := ParseCronWithOptions(expr, CronOptions{Location: loc})
	if err != nil {
		return nil, "", err
	}
	if after.IsZero() {
		after = time.Now().UTC()
	}
	if count <= 0 {
		count = 3
	}
	runs := sched.PreviewInLocation(after, count, loc, DOMDOWOr, DSTSkipForwardRunOnce)
	outUTC := make([]time.Time, len(runs))
	for i, r := range runs {
		outUTC[i] = r.UTC()
	}
	return outUTC, sched.String(), nil
}

// LeasedCronDispatcher coordinates single-runner cron slot execution using monotonic fencing tokens
// and slot deduplication so concurrent scheduler ticks never double-fire the same scheduled occurrence.
type LeasedCronDispatcher struct {
	coord        LeaseCoordinator
	mu           sync.Mutex
	completedMap map[string]time.Time
}

// NewLeasedCronDispatcher creates a LeasedCronDispatcher backed by coord (defaulting to NewMemoryLeaseCoordinator).
func NewLeasedCronDispatcher(coord LeaseCoordinator) *LeasedCronDispatcher {
	if coord == nil {
		coord = NewMemoryLeaseCoordinator()
	}
	return &LeasedCronDispatcher{
		coord:        coord,
		completedMap: make(map[string]time.Time),
	}
}

func cronSlotKey(jobID string, slot time.Time) string {
	return fmt.Sprintf("%s@%d", strings.TrimSpace(jobID), slot.UTC().Truncate(time.Second).Unix())
}

// ClaimSlot acquires a fenced lease for (jobID, slot) unless already claimed or completed.
func (d *LeasedCronDispatcher) ClaimSlot(ctx context.Context, jobID string, slot time.Time, ttl time.Duration) (LeaseToken, bool, error) {
	cleanID := strings.TrimSpace(jobID)
	if cleanID == "" {
		return LeaseToken{}, false, fmt.Errorf("%w: empty cron job ID", ErrInvalidDefinition)
	}
	slotKey := cronSlotKey(cleanID, slot)

	d.mu.Lock()
	if _, done := d.completedMap[slotKey]; done {
		d.mu.Unlock()
		return LeaseToken{}, false, nil
	}
	d.mu.Unlock()

	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	return d.coord.Acquire(ctx, "cron:"+cleanID, slotKey, ttl)
}

// CompleteSlot marks the scheduled slot finished and releases the active lease if still fenced to tok.
func (d *LeasedCronDispatcher) CompleteSlot(ctx context.Context, tok LeaseToken) error {
	if tok.OccurrenceID != "" {
		d.mu.Lock()
		// Bound deduplication map size cleanly
		if len(d.completedMap) >= 2048 {
			cutoff := time.Now().UTC().Add(-24 * time.Hour)
			for k, ts := range d.completedMap {
				if ts.Before(cutoff) {
					delete(d.completedMap, k)
				}
			}
		}
		d.completedMap[tok.OccurrenceID] = time.Now().UTC()
		d.mu.Unlock()
	}
	return d.coord.Release(ctx, tok)
}
