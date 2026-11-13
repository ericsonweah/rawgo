package mvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/schemareg"
	"github.com/ericsonweah/rawgo/primitives/stream"
)

// SchemaRegManager integrates the standalone Versioned Schema Registry (`AVRO`/`JSON`/`WIRE`),
// Upcaster/Downcaster Pipeline, and Transactional CDC Log Miner (`github.com/ericsonweah/rawgo/primitives/schemareg`)
// with `app.DB` (`github.com/ericsonweah/rawgo/primitives/store`) and `app.Streams` (`github.com/ericsonweah/rawgo/primitives/stream`).
type SchemaRegManager struct {
	app      *App
	Registry *schemareg.SchemaRegistry
	Migrator *schemareg.SchemaMigrator
	Miner    *schemareg.CDCLogMiner
}

func (a *App) configureSchemaRegIntegration() error {
	reg := schemareg.NewSchemaRegistry(schemareg.CompatFullTransitive)
	migrator := schemareg.NewSchemaMigrator(reg)
	miner := schemareg.NewCDCLogMiner(reg, migrator)

	if a.DB != nil {
		_ = a.DB.EnsureCDCOutboxTable(context.Background())
	}

	mgr := &SchemaRegManager{
		app:      a,
		Registry: reg,
		Migrator: migrator,
		Miner:    miner,
	}
	a.SchemaReg = mgr
	mgr.registerRoutes()
	mgr.registerOperations()
	return nil
}

// TailStoreOutboxToStreams mines all committed WAL outbox entries from app.DB since the miner's LSN checkpoint,
// validates & migrates their schema versions, frames them with the 5-byte Schema Registry wire header,
// and publishes them idempotently to app.Streams.Broker.
func (m *SchemaRegManager) TailStoreOutboxToStreams(ctx context.Context) ([]schemareg.RoutedStreamEnvelope, []stream.PublishAck, error) {
	if m.app == nil || m.app.DB == nil {
		return nil, nil, nil
	}
	walEntries, err := m.app.DB.ReadCDCOutboxSinceLSN(ctx, m.Miner.CheckpointLSN())
	if err != nil {
		return nil, nil, err
	}
	events := make([]schemareg.WALChangeEvent, len(walEntries))
	for i, w := range walEntries {
		events[i] = schemareg.WALChangeEvent{
			LSN:           w.LSN,
			TxID:          w.TxID,
			Committed:     w.Committed,
			Subject:       w.Subject,
			Operation:     w.Operation,
			Key:           w.Key,
			SchemaVersion: w.SchemaVersion,
			After:         w.After,
			TimestampNs:   w.CreatedAt.UnixNano(),
		}
	}
	envelopes, err := m.Miner.MineBatch(events)
	if err != nil {
		return nil, nil, err
	}

	var acks []stream.PublishAck
	if m.app.Streams != nil && m.app.Streams.Broker != nil {
		for _, env := range envelopes {
			ack, pubErr := m.app.Streams.Broker.PublishCDCWireEnvelope(
				env.Topic,
				env.Key,
				env.LSN,
				env.TxID,
				env.SchemaID,
				env.SchemaVersion,
				env.WireFrame,
			)
			if pubErr != nil {
				return envelopes, acks, pubErr
			}
			acks = append(acks, ack)
		}
	}
	return envelopes, acks, nil
}

func (m *SchemaRegManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/schemareg/register", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Subject string                      `json:"subject"`
			Mode    schemareg.CompatibilityMode `json:"mode,omitempty"`
			Schema  schemareg.SchemaDef         `json:"schema"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if req.Mode != "" {
			m.Registry.SetSubjectCompatibility(req.Subject, req.Mode)
		}
		registered, err := m.Registry.Register(req.Subject, req.Schema)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"registered": registered,
		})
	})

	m.app.Router.Post("/api/schemareg/mine", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Route  schemareg.OutboxRoute      `json:"route,omitempty"`
			Events []schemareg.WALChangeEvent `json:"events,omitempty"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Route.Subject != "" {
			m.Miner.RegisterRoute(req.Route)
		}
		if len(req.Events) > 0 {
			envelopes, err := m.Miner.MineBatch(req.Events)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"ok":             true,
				"envelopes":      envelopes,
				"checkpoint_lsn": m.Miner.CheckpointLSN(),
				"dead_letters":   m.Miner.DeadLetters(),
			})
			return
		}

		envelopes, acks, err := m.TailStoreOutboxToStreams(r.Context())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":             true,
			"envelopes":      envelopes,
			"stream_acks":    acks,
			"checkpoint_lsn": m.Miner.CheckpointLSN(),
			"dead_letters":   m.Miner.DeadLetters(),
		})
	})

	m.app.Router.Get("/_rawgo/schemareg/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"primitive":      "github.com/ericsonweah/rawgo/primitives/schemareg",
			"subjects":       m.Registry.Subjects(),
			"checkpoint_lsn": m.Miner.CheckpointLSN(),
			"dead_letters":   len(m.Miner.DeadLetters()),
		})
	})
}

func (m *SchemaRegManager) registerOperations() {
	if m.app == nil {
		return
	}
	m.app.RegisterOperation("schemareg.tail_outbox", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
		subject := fmt.Sprint(input["subject"])
		topic := fmt.Sprint(input["topic"])
		var targetVer int
		switch v := input["target_schema_version"].(type) {
		case int:
			targetVer = v
		case float64:
			targetVer = int(v)
		}
		if subject != "" && subject != "<nil>" {
			m.Miner.RegisterRoute(schemareg.OutboxRoute{
				Subject:             subject,
				Topic:               topic,
				TargetSchemaVersion: targetVer,
			})
		}
		envelopes, acks, err := m.TailStoreOutboxToStreams(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"envelopes":      envelopes,
			"stream_acks":    acks,
			"checkpoint_lsn": m.Miner.CheckpointLSN(),
		}, nil
	})
}
