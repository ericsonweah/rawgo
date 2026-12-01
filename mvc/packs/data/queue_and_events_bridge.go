package data

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/primitives/eventsource"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/queue"
)

func decodeDataMapInput[T any](input map[string]any, dst *T) error {
	if len(input) == 0 {
		return nil
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func (p *Pack) attachDistributedQueueAndEvents(app *core.App) error {
	broker, err := p.NewSQLiteQueueBroker(context.Background(), "rawgo_data_")
	if err != nil {
		return err
	}
	p.JobBroker = broker
	p.EventStore = eventsource.NewSnapshotEventStore(eventsource.SnapshotEventStoreConfig{
		SnapshotInterval: 16,
	})

	// 1. Relational SQLite Queue Broker operations & HTTP endpoints
	app.RegisterOperation("data.queue.enqueue", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		var job queue.Job
		if err := decodeDataMapInput(input, &job); err != nil {
			return nil, err
		}
		return p.JobBroker.Enqueue(ctx, job)
	})
	app.RegisterOperation("data.queue.reserve", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		var req struct {
			Queues  []string `json:"queues"`
			LeaseMS int64    `json:"lease_ms"`
		}
		if err := decodeDataMapInput(input, &req); err != nil {
			return nil, err
		}
		leaseDur := time.Duration(req.LeaseMS) * time.Millisecond
		if leaseDur <= 0 {
			leaseDur = 30 * time.Second
		}
		res, ok, err := p.JobBroker.Reserve(ctx, req.Queues, leaseDur)
		if err != nil {
			return nil, err
		}
		return map[string]any{"claimed": ok, "reservation": res}, nil
	})
	app.RegisterOperation("data.queue.ack", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		var receipt queue.AttemptReceipt
		if err := decodeDataMapInput(input, &receipt); err != nil {
			return nil, err
		}
		return p.JobBroker.Ack(ctx, receipt)
	})
	app.RegisterOperation("data.queue.stats", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return p.JobBroker.BrokerStats(ctx)
	})

	app.Router.Handle(http.MethodPost, "/_packs/data/queue/enqueue", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var job queue.Job
		if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		enq, err := p.JobBroker.Enqueue(r.Context(), job)
		if err != nil {
			code := http.StatusUnprocessableEntity
			if errors.Is(err, queue.ErrIdempotencyConflict) || errors.Is(err, queue.ErrDuplicateJob) {
				code = http.StatusConflict
			}
			_ = rawhttp.JSON(w, code, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, enq)
	}))

	app.Router.Handle(http.MethodGet, "/_packs/data/queue/stats", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st, err := p.JobBroker.BrokerStats(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, st)
	}))

	// 2. Optimistic-Concurrency EventSource CQRS operations & HTTP endpoints
	type appendEventReq struct {
		StreamID        string                  `json:"stream_id"`
		ExpectedVersion int                     `json:"expected_version"`
		Event           eventsource.DomainEvent `json:"event"`
	}
	app.RegisterOperation("data.events.append", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		var req appendEventReq
		if err := decodeDataMapInput(input, &req); err != nil {
			return nil, err
		}
		return p.EventStore.Append(strings.TrimSpace(req.StreamID), req.ExpectedVersion, req.Event)
	})
	app.RegisterOperation("data.events.load", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		streamID, _ := input["stream_id"].(string)
		return p.EventStore.LoadAggregateFromSnapshot(strings.TrimSpace(streamID))
	})

	app.Router.Handle(http.MethodPost, "/_packs/data/events/append", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req appendEventReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		stored, err := p.EventStore.Append(strings.TrimSpace(req.StreamID), req.ExpectedVersion, req.Event)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, stored)
	}))

	app.Router.Handle(http.MethodGet, "/_packs/data/events/stream", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		streamID := strings.TrimSpace(r.URL.Query().Get("stream_id"))
		agg, err := p.EventStore.LoadAggregateFromSnapshot(streamID)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, agg)
	}))

	return nil
}
