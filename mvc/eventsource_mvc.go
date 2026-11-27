package mvc

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/eventsource"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// EventSourcingManager integrates the standalone Deterministic Event-Sourcing, CQRS Projection
// Materializer, and Temporal Time-Travel Debugger (`primitives/eventsource`) with `app.DB` (`primitives/store`)
// and `/_rawgo/inspector`.
type EventSourcingManager struct {
	app    *App
	mu     sync.RWMutex
	Engine *eventsource.Engine
}

func (a *App) configureEventSourcingIntegration() error {
	if a.DB != nil {
		if err := a.DB.EnsureEventSourceTables(context.Background()); err != nil {
			return err
		}
	}
	mgr := &EventSourcingManager{
		app:    a,
		Engine: eventsource.NewEngine(nil),
	}
	a.EventSourcing = mgr
	mgr.registerRoutes()
	return nil
}

// AppendEvents appends domain events to `streamID` with optimistic concurrency checking (`expectedVersion`),
// persists each event into `app.DB` (`_rawgo_es_events`), and advances registered CQRS projections.
func (m *EventSourcingManager) AppendEvents(ctx context.Context, streamID string, expectedVersion int, events ...eventsource.DomainEvent) ([]eventsource.DomainEvent, error) {
	appended, err := m.Engine.AppendEvents(streamID, expectedVersion, events...)
	if err != nil {
		return nil, err
	}
	if m.app != nil && m.app.DB != nil {
		for _, ev := range appended {
			_ = m.app.DB.SaveEventSourceEvent(ctx, store.EventSourceEventRecord{
				GlobalSeq:     ev.GlobalSeq,
				StreamID:      ev.StreamID,
				Version:       ev.Version,
				EventType:     ev.EventType,
				SchemaVersion: ev.SchemaVersion,
				Payload:       ev.Payload,
				Timestamp:     ev.Timestamp,
			})
		}
	}
	_, _ = m.Engine.CatchUpAll()
	return appended, nil
}

// TimeTravelInspect returns point-in-time state reconstruction, optional version diffing, and persisted store records.
func (m *EventSourcingManager) TimeTravelInspect(ctx context.Context, streamID string, version, compareToVersion int) (map[string]any, error) {
	insp, err := m.Engine.ReplayAtVersion(streamID, version)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"inspection": insp,
	}
	if compareToVersion > 0 {
		if diffs, dErr := m.Engine.DiffVersions(streamID, version, compareToVersion); dErr == nil {
			out["diffs"] = diffs
		}
	}
	if m.app != nil && m.app.DB != nil {
		if recs, sErr := m.app.DB.ListEventSourceEvents(ctx, streamID); sErr == nil {
			out["persisted_events"] = len(recs)
		}
	}
	return out, nil
}

func (m *EventSourcingManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/eventsource/append", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			StreamID        string                    `json:"stream_id"`
			ExpectedVersion int                       `json:"expected_version"`
			Events          []eventsource.DomainEvent `json:"events"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		appended, err := m.AppendEvents(r.Context(), req.StreamID, req.ExpectedVersion, req.Events...)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"appended": appended,
		})
	})

	m.app.Router.Post("/api/eventsource/branch", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			SourceStreamID string `json:"source_stream_id"`
			BranchStreamID string `json:"branch_stream_id"`
			AtVersion      int    `json:"at_version"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		cloned, err := m.Engine.ForkBranchAtVersion(req.SourceStreamID, req.BranchStreamID, req.AtVersion)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":               true,
			"branch_stream_id": req.BranchStreamID,
			"cloned_events":    cloned,
		})
	})

	m.app.Router.Get("/_rawgo/inspector/eventsource/timetravel", func(w http.ResponseWriter, r *http.Request) {
		if !m.app.requireInspectorHTTPAdmin(w, r) {
			return
		}
		streamID := strings.TrimSpace(r.URL.Query().Get("stream_id"))
		ver, _ := strconv.Atoi(r.URL.Query().Get("version"))
		cmpVer, _ := strconv.Atoi(r.URL.Query().Get("compare_to"))
		res, err := m.TimeTravelInspect(r.Context(), streamID, ver, cmpVer)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
			return
		}
		res["ok"] = true
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})

	m.app.Router.Get("/_rawgo/eventsource/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"engine": "rawgo-eventsource-cqrs-timetravel",
		})
	})
}
