// Package main demonstrates an ordinary Go application consuming rawgo-scheduler
// directly via standard context.Context and net/http contracts without importing
// or adopting the RawGo MVC framework. It also demonstrates an application-level
// queue-dispatch adapter connecting rawgo-scheduler to rawgo-queue while keeping
// both primitives 100% independent of each other.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
)

// ShowcaseService bundles a standalone durable Scheduler, an optional application-level
// Queue for dispatched jobs, and a standard net/http control plane.
type ShowcaseService struct {
	Scheduler *scheduler.Scheduler
	Queue     *queue.Queue
	Clock     *scheduler.ManualClock

	mu         sync.Mutex
	execLog    []string
	dispatched []string
}

// NewShowcaseService constructs a standalone ordinary-Go scheduling service.
func NewShowcaseService(ctx context.Context, dataDir string, clock *scheduler.ManualClock) (*ShowcaseService, error) {
	if clock == nil {
		clock = scheduler.NewManualClock(time.Date(2026, time.March, 8, 1, 0, 0, 0, time.UTC))
	}

	q, err := queue.New(queue.Options{
		StoragePath: filepath.Join(dataDir, "queue", "jobs.json"),
		MaxPending:  256,
	})
	if err != nil {
		return nil, err
	}

	svc := &ShowcaseService{
		Queue: q,
		Clock: clock,
	}

	// Register queue worker handler for occurrences dispatched from the scheduler
	q.Register("settlement.dispatch_export", func(ctx context.Context, job queue.Job) error {
		svc.mu.Lock()
		svc.dispatched = append(svc.dispatched, fmt.Sprintf("%s:%s", job.Payload["schedule_id"], job.IdempotencyKey))
		svc.mu.Unlock()
		return nil
	})

	// Application-level Dispatcher adapter connecting rawgo-scheduler -> rawgo-queue
	// without rawgo-scheduler importing rawgo-queue.
	appQueueDispatcher := scheduler.DispatcherFunc(func(ctx context.Context, env scheduler.DispatchEnvelope) error {
		_, err := q.Enqueue(ctx, queue.Job{
			Type:           env.TaskName,
			DedupKey:       env.IdempotencyKey,
			IdempotencyKey: env.IdempotencyKey,
			Timeout:        env.Timeout,
			Payload: map[string]string{
				"schedule_id":     env.ScheduleID,
				"occurrence_id":   env.OccurrenceID,
				"coalesced_count": strconv.Itoa(env.CoalescedCount),
			},
		})
		if errors.Is(err, queue.ErrDuplicateJob) {
			return nil
		}
		return err
	})

	sched, err := scheduler.New(scheduler.Options{
		Clock:           clock,
		DefaultTimeZone: "UTC",
		StorageDir:      filepath.Join(dataDir, "scheduler"),
		Dispatcher:      appQueueDispatcher,
	})
	if err != nil {
		_ = q.Shutdown(ctx)
		return nil, err
	}
	svc.Scheduler = sched

	// Bind direct handlers by stable TaskName so durable restart recovery reconnects cleanly
	_ = sched.RegisterHandler("ny.market_open", func(ctx context.Context, exec scheduler.ExecutionContext) error {
		svc.recordExec(fmt.Sprintf("%s:seq=%d:source=%s", exec.ScheduleID, exec.Sequence, exec.TriggerSource))
		return nil
	})
	_ = sched.RegisterHandler("heartbeat.fixed_rate", func(ctx context.Context, exec scheduler.ExecutionContext) error {
		svc.recordExec(fmt.Sprintf("%s:seq=%d:coalesced=%d", exec.ScheduleID, exec.Sequence, exec.CoalescedCount))
		return nil
	})

	// Register initial schedules if not already restored from durable disk
	if _, exists := sched.Inspect("ny.market_open"); !exists {
		_, err = sched.Register(scheduler.Definition{
			ID:        "ny.market_open",
			Name:      "NYC DST-Aware Cron",
			TaskName:  "ny.market_open",
			Kind:      scheduler.KindCron,
			CronExpr:  "30 2 * * *",
			TimeZone:  "America/New_York",
			DSTPolicy: scheduler.DSTSkipForwardRunOnce,
		})
		if err != nil {
			_ = sched.Shutdown(ctx)
			return nil, err
		}
	}

	if _, exists := sched.Inspect("heartbeat.fixed_rate"); !exists {
		_, err = sched.Register(scheduler.Definition{
			ID:            "heartbeat.fixed_rate",
			Name:          "Coalescing Heartbeat",
			TaskName:      "heartbeat.fixed_rate",
			Kind:          scheduler.KindFixedRate,
			Interval:      5 * time.Minute,
			MisfirePolicy: scheduler.MisfireCoalesce,
			OverlapPolicy: scheduler.OverlapSkip,
		})
		if err != nil {
			_ = sched.Shutdown(ctx)
			return nil, err
		}
	}

	if _, exists := sched.Inspect("settlement.hourly_export"); !exists {
		_, err = sched.Register(scheduler.Definition{
			ID:            "settlement.hourly_export",
			Name:          "Queue-Dispatched Settlement Export",
			TaskName:      "settlement.dispatch_export",
			Kind:          scheduler.KindFixedDelay,
			Interval:      1 * time.Hour,
			ExecutionMode: scheduler.ExecutionModeDispatch,
		})
		if err != nil {
			_ = sched.Shutdown(ctx)
			return nil, err
		}
	}

	return svc, nil
}

func (svc *ShowcaseService) recordExec(entry string) {
	svc.mu.Lock()
	svc.execLog = append(svc.execLog, entry)
	svc.mu.Unlock()
}

// ExecutionLog returns a snapshot of recorded direct handler executions.
func (svc *ShowcaseService) ExecutionLog() []string {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	out := make([]string, len(svc.execLog))
	copy(out, svc.execLog)
	return out
}

// DispatchedLog returns a snapshot of queue jobs processed from dispatched occurrences.
func (svc *ShowcaseService) DispatchedLog() []string {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	out := make([]string, len(svc.dispatched))
	copy(out, svc.dispatched)
	return out
}

// Handler returns a standard net/http Handler exposing schedule inspection,
// preview, and manual trigger endpoints.
func (svc *ShowcaseService) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/schedules", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"metrics":   svc.Scheduler.Metrics(),
			"schedules": svc.Scheduler.List(),
		})
	})

	mux.HandleFunc("/schedules/trigger", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		id := r.URL.Query().Get("id")
		occ, err := svc.Scheduler.Trigger(r.Context(), id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(occ)
	})

	return mux
}

// Shutdown cleanly drains the scheduler and the queue.
func (svc *ShowcaseService) Shutdown(ctx context.Context) error {
	err1 := svc.Scheduler.Shutdown(ctx)
	err2 := svc.Queue.Shutdown(ctx)
	return errors.Join(err1, err2)
}

func main() {
	ctx := context.Background()
	dataDir, err := os.MkdirTemp("", "rawgo-scheduler-showcase-*")
	if err != nil {
		os.Exit(1)
	}
	defer os.RemoveAll(dataDir)

	svc, err := NewShowcaseService(ctx, dataDir, nil)
	if err != nil {
		os.Exit(1)
	}
	defer func() { _ = svc.Shutdown(ctx) }()

	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8094"
	}
	_ = http.ListenAndServe(addr, svc.Handler())
}
