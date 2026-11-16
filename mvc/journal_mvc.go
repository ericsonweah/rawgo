package mvc

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
)

func (app *App) configureJournalIntegration(customOpts *journal.Options) error {
	journalDir := filepath.Join(app.DataDir, "journal")

	var opts journal.Options
	if customOpts != nil {
		opts = *customOpts
	}
	if opts.DurabilityPolicy == "" {
		if app.Config != nil && app.Config.String("APP_ENV", "") == "production" {
			opts.DurabilityPolicy = journal.DurabilitySyncEveryAppend
		} else {
			opts.DurabilityPolicy = journal.DurabilitySyncEveryAppend
		}
	}

	userObserver := opts.Observer
	opts.Observer = func(ev journal.JournalEvent) {
		if userObserver != nil {
			userObserver(ev)
		}
		app.Metrics.Counter("rawgo_journal_events_total").Inc()
		switch ev.Type {
		case "journal.segment_rotated":
			app.Metrics.Counter("rawgo_journal_rotations_total").Inc()
		case "journal.retention_applied":
			app.Metrics.Counter("rawgo_journal_reclaimed_total").Inc()
		case "journal.sync_ambiguous":
			app.Metrics.Counter("rawgo_journal_sync_failures_total").Inc()
		}

		app.Logger.InfoContext(context.Background(), "journal lifecycle event",
			slog.String("event_type", ev.Type),
			slog.Uint64("seq", ev.Seq),
			slog.Uint64("segment_id", ev.SegmentID),
			slog.Int64("bytes", ev.Bytes),
		)

		_ = app.Events.Publish(context.Background(), event.Event{
			Name:   ev.Type,
			Source: "journal",
			Payload: map[string]any{
				"seq":        ev.Seq,
				"segment_id": ev.SegmentID,
				"bytes":      ev.Bytes,
				"error":      ev.ErrorText,
			},
		})
	}

	j, err := journal.Open(journalDir, opts)
	if err != nil {
		return err
	}
	app.Journal = j

	app.Health.Register("journal", func(_ context.Context) error {
		st := app.Journal.Stats()
		if st.Closed {
			return journal.ErrJournalClosed
		}
		if st.Unhealthy {
			return journal.ErrJournalUnhealthy
		}
		return nil
	})

	// Register reusable MVC business operations for HTTP controllers, CLI commands, and queue jobs.
	app.RegisterOperation("journal.append", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		kind, _ := input["kind"].(string)
		var keyBytes []byte
		switch k := input["key"].(type) {
		case string:
			keyBytes = []byte(k)
		case []byte:
			keyBytes = k
		}
		var payloadBytes []byte
		switch p := input["payload"].(type) {
		case []byte:
			payloadBytes = p
		case string:
			payloadBytes = []byte(p)
		default:
			if p != nil {
				raw, err := json.Marshal(p)
				if err != nil {
					return nil, err
				}
				payloadBytes = raw
			}
		}
		var hdrs map[string]string
		if hm, ok := input["headers"].(map[string]string); ok {
			hdrs = hm
		}
		return a.Journal.Append(ctx, journal.Entry{
			Kind:    kind,
			Key:     keyBytes,
			Headers: hdrs,
			Payload: payloadBytes,
		})
	})

	app.RegisterOperation("journal.read_range", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		var fromSeq uint64 = 1
		switch v := input["from_seq"].(type) {
		case uint64:
			fromSeq = v
		case int:
			if v > 0 {
				fromSeq = uint64(v)
			}
		case float64:
			if v > 0 {
				fromSeq = uint64(v)
			}
		}
		limit := 50
		switch v := input["limit"].(type) {
		case int:
			if v > 0 {
				limit = v
			}
		case float64:
			if v > 0 {
				limit = int(v)
			}
		}
		kindFilter, _ := input["kind"].(string)
		return a.Journal.ReadRangeWithOptions(ctx, fromSeq, limit, journal.ReadOptions{
			FilterKind: kindFilter,
		})
	})

	app.RegisterOperation("journal.watermarks", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		return a.Journal.Watermarks(), nil
	})

	app.RegisterOperation("journal.stats", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		return a.Journal.Stats(), nil
	})

	app.RegisterOperation("journal.sync", func(ctx context.Context, a *App, _ map[string]any) (any, error) {
		seq, err := a.Journal.Sync(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"durable_seq": seq}, nil
	})

	app.RegisterOperation("journal.rotate", func(ctx context.Context, a *App, _ map[string]any) (any, error) {
		segID, err := a.Journal.Rotate(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"active_segment_id": segID}, nil
	})

	app.RegisterOperation("journal.compact", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		var minSeq uint64
		switch v := input["min_retained_seq"].(type) {
		case uint64:
			minSeq = v
		case int:
			if v > 0 {
				minSeq = uint64(v)
			}
		case float64:
			if v > 0 {
				minSeq = uint64(v)
			}
		}
		respectCP, _ := input["respect_active_checkpoints"].(bool)
		return a.Journal.ApplyRetention(ctx, journal.RetentionPolicy{
			MinRetainedSeq:           minSeq,
			RespectActiveCheckpoints: respectCP,
		})
	})

	app.RegisterOperation("journal.checkpoint.save", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		consumerID, _ := input["consumer_id"].(string)
		var seq uint64
		switch v := input["seq"].(type) {
		case uint64:
			seq = v
		case int:
			if v >= 0 {
				seq = uint64(v)
			}
		case float64:
			if v >= 0 {
				seq = uint64(v)
			}
		}
		meta, _ := input["metadata"].(map[string]string)
		return a.Journal.SaveCheckpoint(ctx, consumerID, seq, meta)
	})

	app.RegisterOperation("journal.checkpoint.load", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		consumerID, _ := input["consumer_id"].(string)
		cp, ok, err := a.Journal.LoadCheckpoint(ctx, consumerID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"found": ok, "checkpoint": cp}, nil
	})

	app.RegisterOperation("journal.checkpoint.list", func(ctx context.Context, a *App, _ map[string]any) (any, error) {
		return a.Journal.ListCheckpoints(ctx)
	})

	return nil
}

// JournalAfterCommit appends entry to app.Journal strictly after tx commits durably.
// If tx rolls back, entry is never appended to the journal.
func (app *App) JournalAfterCommit(ctx context.Context, tx *store.Tx, entry journal.Entry) {
	if tx == nil {
		_, _ = app.Journal.Append(ctx, entry)
		return
	}
	tx.AfterCommit(func(commitCtx context.Context) {
		_, _ = app.Journal.Append(commitCtx, entry)
	})
}

// EnableEventJournalPersistence subscribes to matching event topic patterns on app.Events
// and appends each matching event into app.Journal as a durable, replayable record.
// Events originating from "journal" itself are ignored to prevent recursion.
func (app *App) EnableEventJournalPersistence(patterns ...string) {
	for _, pat := range patterns {
		cleanPat := strings.TrimSpace(pat)
		if cleanPat == "" {
			continue
		}
		app.Events.Subscribe(cleanPat, func(ctx context.Context, ev event.Event) error {
			if ev.Source == "journal" {
				return nil
			}
			rawPayload, err := json.Marshal(ev.Payload)
			if err != nil {
				return err
			}
			hdrs := make(map[string]string)
			if ev.Source != "" {
				hdrs["source"] = ev.Source
			}
			if ev.TraceID != "" {
				hdrs["trace_id"] = ev.TraceID
			}
			_, err = app.Journal.Append(ctx, journal.Entry{
				Kind:    ev.Name,
				Key:     []byte(ev.ID),
				Headers: hdrs,
				Payload: rawPayload,
			})
			return err
		})
	}
}

// MountJournalEndpoints mounts authenticated JSON inspection and operational endpoints on app.Router under basePath.
func (app *App) MountJournalEndpoints(basePath string) {
	prefix := "/" + strings.Trim(strings.TrimSpace(basePath), "/")
	if prefix == "/" {
		prefix = "/_journal"
	}
	authMW := security.RequireAuthMiddleware("/login")

	writeJSON := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}

	app.Router.Handle(http.MethodGet, prefix+"/watermarks", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, app.Journal.Watermarks())
	}), authMW).Name("journal.watermarks")

	app.Router.Handle(http.MethodGet, prefix+"/stats", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, app.Journal.Stats())
	}), authMW).Name("journal.stats")

	app.Router.Handle(http.MethodGet, prefix+"/records", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fromSeq := uint64(1)
		if rawFrom := strings.TrimSpace(r.URL.Query().Get("from_seq")); rawFrom != "" {
			if n, err := strconv.ParseUint(rawFrom, 10, 64); err == nil && n > 0 {
				fromSeq = n
			}
		}
		limit := 50
		if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
			if n, err := strconv.Atoi(rawLim); err == nil && n > 0 && n <= 500 {
				limit = n
			}
		}
		kind := strings.TrimSpace(r.URL.Query().Get("kind"))
		win, err := app.Journal.ReadRangeWithOptions(r.Context(), fromSeq, limit, journal.ReadOptions{
			FilterKind: kind,
		})
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, win)
	}), authMW).Name("journal.records")

	app.Router.Handle(http.MethodGet, prefix+"/checkpoints", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cps, err := app.Journal.ListCheckpoints(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"checkpoints": cps})
	}), authMW).Name("journal.checkpoints")

	app.Router.Handle(http.MethodPost, prefix+"/sync", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seq, err := app.Journal.Sync(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"durable_seq": seq})
	}), authMW).Name("journal.sync")

	app.Router.Handle(http.MethodPost, prefix+"/rotate", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		segID, err := app.Journal.Rotate(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"active_segment_id": segID})
	}), authMW).Name("journal.rotate")

	app.Router.Handle(http.MethodPost, prefix+"/compact", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			MinRetainedSeq           uint64 `json:"min_retained_seq"`
			RespectActiveCheckpoints bool   `json:"respect_active_checkpoints"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		res, err := app.Journal.ApplyRetention(r.Context(), journal.RetentionPolicy{
			MinRetainedSeq:           req.MinRetainedSeq,
			RespectActiveCheckpoints: req.RespectActiveCheckpoints,
		})
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, res)
	}), authMW).Name("journal.compact")
}

// OpenJournalIndexedSegmentReader opens a lock-free concurrent pread (os.File.ReadAt) reader
// with sparse sequence-to-offset binary search over a journal segment file (journal v0.2.0).
func (app *App) OpenJournalIndexedSegmentReader(segmentPath string, sparseStride int) (*journal.IndexedSegmentReader, error) {
	return journal.OpenIndexedSegmentReader(segmentPath, sparseStride)
}

// SealJournalSegmentMerkle computes an RFC 9162 SHA-256 Merkle root and chain digest over a slice of journal records.
func (app *App) SealJournalSegmentMerkle(segmentID uint64, records []journal.Record, prevChainHash [32]byte) journal.SegmentMerkleSeal {
	return journal.SealSegmentMerkle(segmentID, records, prevChainHash)
}
