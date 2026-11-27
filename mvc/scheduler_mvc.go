package mvc

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
)

// NewQueueDispatcher creates a cross-primitive [scheduler.Dispatcher] that routes
// due [scheduler.DispatchEnvelope] occurrences into a [queue.Queue] using the
// envelope's IdempotencyKey as the job DedupKey.
//
// This adapter lives in the MVC integration layer so `rawgo-scheduler` and
// `rawgo-queue` remain 100% independent of each other.
func NewQueueDispatcher(q *queue.Queue, targetQueue ...string) scheduler.Dispatcher {
	qName := "default"
	if len(targetQueue) > 0 && strings.TrimSpace(targetQueue[0]) != "" {
		qName = strings.TrimSpace(targetQueue[0])
	}
	return scheduler.DispatcherFunc(func(ctx context.Context, env scheduler.DispatchEnvelope) error {
		if q == nil {
			return errors.New("mvc: queue dispatcher has nil queue")
		}
		payload := make(map[string]string, len(env.Args)+6)
		for k, v := range env.Args {
			payload[k] = v
		}
		payload["_schedule_id"] = env.ScheduleID
		payload["_schedule_name"] = env.ScheduleName
		payload["_occurrence_id"] = env.OccurrenceID
		payload["_sequence"] = strconv.FormatUint(env.Sequence, 10)
		payload["_trigger_source"] = string(env.TriggerSource)
		payload["_coalesced_count"] = strconv.Itoa(env.CoalescedCount)

		_, err := q.Enqueue(ctx, queue.Job{
			Type:           env.TaskName,
			Queue:          qName,
			DedupKey:       env.IdempotencyKey,
			IdempotencyKey: env.IdempotencyKey,
			Timeout:        env.Timeout,
			Payload:        payload,
		})
		if errors.Is(err, queue.ErrDuplicateJob) {
			return nil
		}
		return err
	})
}

func (app *App) configureSchedulerIntegration() {
	if app.Scheduler == nil {
		return
	}
	app.Scheduler.SetObserver(func(ev scheduler.Event) {
		switch ev.Type {
		case scheduler.EventOccurrenceFailed, scheduler.EventPersistenceError, scheduler.EventOccurrenceUncertain:
			if app.Events != nil {
				payload := map[string]any{
					"schedule_id":   ev.ScheduleID,
					"occurrence_id": ev.OccurrenceID,
					"outcome":       string(ev.Outcome),
					"error":         ev.Error,
				}
				_ = app.Events.Publish(context.Background(), event.Event{
					Name:     string(ev.Type),
					Source:   "scheduler",
					Payload:  payload,
					Metadata: payload,
				})
			}
		}
	})
}

// ScheduleOperation registers a schedule on app.Scheduler that invokes a
// registered reusable MVC business operation (`app.ExecuteOperation`) whenever
// the schedule becomes due.
func (app *App) ScheduleOperation(def scheduler.Definition, operationName string, staticInput map[string]any) (scheduler.ScheduleInfo, error) {
	operationName = strings.TrimSpace(operationName)
	if operationName == "" {
		return scheduler.ScheduleInfo{}, fmt.Errorf("mvc: operationName is required")
	}
	if def.ID == "" && def.Name == "" {
		def.ID = "op." + operationName
		def.Name = def.ID
	}
	if def.TaskName == "" {
		def.TaskName = "op:" + operationName
	}
	def.Handler = func(ctx context.Context, exec scheduler.ExecutionContext) error {
		input := make(map[string]any, len(staticInput)+len(exec.Args)+4)
		for k, v := range staticInput {
			input[k] = v
		}
		for k, v := range exec.Args {
			input[k] = v
		}
		input["_schedule_id"] = exec.ScheduleID
		input["_occurrence_id"] = exec.OccurrenceID
		input["_sequence"] = exec.Sequence
		input["_idempotency_key"] = exec.IdempotencyKey
		input["_fencing_token"] = exec.FencingToken
		_, err := app.ExecuteOperation(ctx, operationName, input)
		return err
	}
	return app.Scheduler.Register(def)
}

// RegisterSchedulerCalendar registers a business-day / holiday exclusion calendar on app.Scheduler.
func (app *App) RegisterSchedulerCalendar(name string, cal *scheduler.HolidayCalendar) error {
	if app == nil || app.Scheduler == nil {
		return errors.New("mvc: scheduler is not initialized")
	}
	return app.Scheduler.RegisterCalendar(name, cal)
}

// RegisterSchedulerDependency wires a DAG schedule completion trigger (parentID -> childID)
// with cycle detection on app.Scheduler.
func (app *App) RegisterSchedulerDependency(parentID, childID string) error {
	if app == nil || app.Scheduler == nil {
		return errors.New("mvc: scheduler is not initialized")
	}
	return app.Scheduler.RegisterDependency(parentID, childID)
}

// NewSchedulerFencedTaskGuard constructs a monotonic-epoch scheduler.FencedTaskGuard
// that permanently rejects stale dispatches from superseded leaders (ErrStaleFencingToken).
func (app *App) NewSchedulerFencedTaskGuard() *scheduler.FencedTaskGuard {
	return scheduler.NewFencedTaskGuard()
}
