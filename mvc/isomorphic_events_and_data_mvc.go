package mvc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/rawmongo"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// IsomorphicQuerySpec defines a backend-agnostic query contract executable across
// RawGo's embedded ACID store ("store"), relational SQL engine ("sql"), and MongoDB ("mongo").
type IsomorphicQuerySpec struct {
	Backend    string         `json:"backend"` // "store" (default), "sql", or "mongo"
	Collection string         `json:"collection"`
	Filters    map[string]any `json:"filters,omitempty"`
	SortField  string         `json:"sortField,omitempty"`
	SortDesc   bool           `json:"sortDesc,omitempty"`
	Page       int            `json:"page,omitempty"`
	PerPage    int            `json:"perPage,omitempty"`
}

// IsomorphicQueryResult carries the normalized page of records along with a deterministic
// SHA-256 state digest (`StateSHA256`) directly verifiable by `UniversalViewRuntime.js`.
type IsomorphicQueryResult struct {
	Backend     string           `json:"backend"`
	Collection  string           `json:"collection"`
	Items       []map[string]any `json:"items"`
	Total       int              `json:"total"`
	Page        int              `json:"page"`
	PerPage     int              `json:"perPage"`
	HasNext     bool             `json:"hasNext"`
	StateJSON   string           `json:"stateJson"`
	StateSHA256 string           `json:"stateSha256"`
}

// IsomorphicMutationSpec defines a backend-agnostic write operation ("insert", "upsert", "update", "delete")
// across "store", "sql", or "mongo" that automatically emits a signed UniversalEventEnvelope v3 on commit.
type IsomorphicMutationSpec struct {
	Backend    string         `json:"backend"` // "store" (default), "sql", or "mongo"
	Collection string         `json:"collection"`
	Action     string         `json:"action"` // "insert", "upsert", "update", "delete"
	ID         string         `json:"id,omitempty"`
	Record     map[string]any `json:"record,omitempty"`
}

// IsomorphicMutationResult reports the committed record, updated state SHA-256, and the signed
// UniversalEventEnvelope v3 broadcast to UniversalEventFabric / Live / SSE subscribers.
type IsomorphicMutationResult struct {
	Backend     string                       `json:"backend"`
	Collection  string                       `json:"collection"`
	Action      string                       `json:"action"`
	ID          string                       `json:"id"`
	Record      map[string]any               `json:"record,omitempty"`
	Envelope    event.UniversalEventEnvelope `json:"envelope"`
	StateSHA256 string                       `json:"stateSha256"`
}

func (app *App) configureIsomorphicEventsAndData(secretBytes []byte) error {
	fabricSecret, err := security.DeriveKey(secretBytes, "rawgo-mvc-universal-events-hmac", 32)
	if err != nil {
		return err
	}
	app.EventFabricSecret = fabricSecret
	app.EventFabricSeen = event.NewSeenEventWindow(10000, 10*time.Minute)

	// Register reusable MVC operations for the Universal Event Fabric bridge
	app.RegisterOperation("events.fabric.export", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		name, _ := input["name"].(string)
		channel, _ := input["channel"].(string)
		payload := input["payload"]
		ev := event.Event{
			Name:           name,
			Payload:        payload,
			Broadcast:      channel != "",
			BroadcastTopic: channel,
		}
		return a.ExportUniversalEventEnvelope(ev)
	})

	app.RegisterOperation("events.fabric.ingest", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		var rawBytes []byte
		switch v := input["envelope"].(type) {
		case []byte:
			rawBytes = v
		case string:
			rawBytes = []byte(v)
		default:
			b, err := json.Marshal(v)
			if err != nil {
				return nil, err
			}
			rawBytes = b
		}
		_, env, err := a.IngestUniversalEventEnvelope(ctx, rawBytes)
		if err != nil {
			return nil, err
		}
		return env, nil
	})

	// Register reusable MVC operations for unified SQL + NoSQL isomorphic queries & mutations
	app.RegisterOperation("data.isomorphic.query", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var spec IsomorphicQuerySpec
		if err := json.Unmarshal(raw, &spec); err != nil {
			return nil, err
		}
		return a.ExecuteIsomorphicQuery(ctx, spec)
	})

	app.RegisterOperation("data.isomorphic.mutate", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var spec IsomorphicMutationSpec
		if err := json.Unmarshal(raw, &spec); err != nil {
			return nil, err
		}
		return a.ExecuteIsomorphicMutation(ctx, spec)
	})

	// Mount HTTP endpoints for BrowserEventFabric and Isomorphic Data operations
	app.Router.Post("/api/events/fabric", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		rep, env, err := app.IngestUniversalEventEnvelopeRequest(r, body)
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, event.ErrUniversalEnvelopeSignatureInvalid) || errors.Is(err, event.ErrUniversalEnvelopeSignatureRequired) {
				status = http.StatusUnauthorized
			} else if errors.Is(err, event.ErrUniversalEnvelopeDuplicate) {
				status = http.StatusConflict
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"accepted": false,
				"error":    err.Error(),
			})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accepted":   true,
			"eventId":    env.ID,
			"name":       env.Name,
			"deliveries": rep.CompletedDeliveries,
		})
	})

	return nil
}

// DeriveSessionEventFabricKey derives a session-scoped HMAC-SHA256 signing key for a browser
// client session so the application's global EventFabricSecret is never exported over HTTP.
func (app *App) DeriveSessionEventFabricKey(r *http.Request) (keyID string, secret []byte, err error) {
	if app == nil || len(app.EventFabricSecret) == 0 {
		return "", nil, errors.New("mvc: event fabric secret not configured")
	}
	sess := app.Session(r)
	if sess == nil && app.Sessions != nil && r != nil {
		sess, err = app.Sessions.LoadRequest(r)
		if err != nil {
			return "", nil, err
		}
	}
	if sess == nil || strings.TrimSpace(sess.ID()) == "" {
		return "", nil, errors.New("mvc: active session required for browser event fabric key")
	}
	if !sess.Has("_fabric_hs") {
		sess.Set("_fabric_hs", "1")
	}
	sid := strings.TrimSpace(sess.ID())
	pfx := sid
	if len(pfx) > 16 {
		pfx = pfx[:16]
	}
	derived, err := security.DeriveKey(app.EventFabricSecret, "rawgo-mvc-session-event-fabric:"+sid, 32)
	if err != nil {
		return "", nil, err
	}
	return "session:" + pfx, derived, nil
}

// ExportSessionUniversalEventEnvelope signs a UniversalEventEnvelope v3 using the caller's
// derived per-session browser fabric key instead of the global EventFabricSecret.
func (app *App) ExportSessionUniversalEventEnvelope(r *http.Request, ev event.Event, extraOpts ...event.UniversalEnvelopeOption) (event.UniversalEventEnvelope, error) {
	keyID, secret, err := app.DeriveSessionEventFabricKey(r)
	if err != nil {
		return event.UniversalEventEnvelope{}, err
	}
	opts := append([]event.UniversalEnvelopeOption{}, extraOpts...)
	opts = append(opts, event.WithEnvelopeSigning(keyID, secret))
	return app.ExportUniversalEventEnvelope(ev, opts...)
}

// ExportUniversalEventEnvelope converts a Go event.Event into a signed v3 UniversalEventEnvelope
// using app.EventFabricSecret (unless overridden via extraOpts).
func (app *App) ExportUniversalEventEnvelope(ev event.Event, extraOpts ...event.UniversalEnvelopeOption) (event.UniversalEventEnvelope, error) {
	appName := "rawgo-app"
	if app != nil && app.Config != nil {
		appName = app.Config.String("APP_NAME", "rawgo-app")
	}
	topic := strings.TrimSpace(ev.BroadcastTopic)
	if topic == "" {
		topic = "events"
	}
	opts := []event.UniversalEnvelopeOption{
		event.WithEnvelopeApplication(appName),
		event.WithEnvelopeNodeID("rawgo-mvc"),
		event.WithEnvelopeTenantAndActor("default", "system"),
		event.WithEnvelopeChannel(topic, "broadcast", "websocket", "live", "sse"),
	}
	if app != nil && len(app.EventFabricSecret) > 0 {
		opts = append(opts, event.WithEnvelopeSigning("events-primary", app.EventFabricSecret))
	}
	opts = append(opts, extraOpts...)
	return ev.ToUniversalEnvelope(opts...)
}

// IngestUniversalEventEnvelopeRequest verifies an HTTP-submitted UniversalEventEnvelope v3
// using either the caller's session-derived fabric key (for "session:<prefix>" keyIds) or
// app.EventFabricSecret, always enforcing cryptographic signature verification.
func (app *App) IngestUniversalEventEnvelopeRequest(r *http.Request, rawJSON []byte) (event.PublishReport, event.UniversalEventEnvelope, error) {
	if app == nil || app.Events == nil {
		return event.PublishReport{}, event.UniversalEventEnvelope{}, event.ErrNilBus
	}
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
	}
	secret := app.EventFabricSecret
	var probe struct {
		KeyID    string `json:"keyId"`
		Security struct {
			KeyID string `json:"keyId"`
		} `json:"security"`
	}
	if json.Unmarshal(rawJSON, &probe) == nil {
		kid := strings.TrimSpace(probe.Security.KeyID)
		if kid == "" {
			kid = strings.TrimSpace(probe.KeyID)
		}
		if strings.HasPrefix(kid, "session:") {
			wantKID, sessSecret, err := app.DeriveSessionEventFabricKey(r)
			if err != nil || kid != wantKID {
				return event.PublishReport{}, event.UniversalEventEnvelope{}, event.ErrUniversalEnvelopeSignatureInvalid
			}
			secret = sessSecret
		}
	}
	return app.Events.IngestUniversalEnvelope(ctx, rawJSON, event.UniversalIngestOptions{
		Secret:           secret,
		RequireSignature: len(secret) > 0,
		SeenWindow:       app.EventFabricSeen,
	})
}

// IngestUniversalEventEnvelope verifies, deduplicates, and dispatches an inbound UniversalEventEnvelope
// onto app.Events.
func (app *App) IngestUniversalEventEnvelope(ctx context.Context, rawJSON []byte) (event.PublishReport, event.UniversalEventEnvelope, error) {
	if app == nil || app.Events == nil {
		return event.PublishReport{}, event.UniversalEventEnvelope{}, event.ErrNilBus
	}
	return app.Events.IngestUniversalEnvelope(ctx, rawJSON, event.UniversalIngestOptions{
		Secret:           app.EventFabricSecret,
		RequireSignature: len(app.EventFabricSecret) > 0,
		SeenWindow:       app.EventFabricSeen,
	})
}

func (app *App) broadcastUniversalEventEnvelope(ctx context.Context, topic string, ev event.Event) {
	if app == nil {
		return
	}
	redactedEv := event.RedactEvent(ev)
	env, err := app.ExportUniversalEventEnvelope(redactedEv)
	if err != nil {
		return
	}
	if app.EventFabricSeen != nil {
		_ = app.EventFabricSeen.CheckAndAdd(env.ID)
	}
	if app.Realtime != nil {
		_, _ = app.Realtime.Publish(topic, "rawnode:event", env)
		_, _ = app.Realtime.Publish(topic, "rawgo:event", env)
	}
	if app.LiveEngine != nil {
		app.LiveEngine.BroadcastRoom(ctx, NormalizeRealtimeRoomTopic(topic), "rawnode:event", env)
	}
}

func validateCollectionIdentifier(name string) (string, error) {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return "", errors.New("mvc: collection/table name is required")
	}
	for _, r := range clean {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_') {
			return "", fmt.Errorf("mvc: invalid collection/table identifier %q", clean)
		}
	}
	return clean, nil
}

func computeCanonicalStateDigest(v any) (string, string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", "", err
	}
	stateJSON := strings.TrimSuffix(buf.String(), "\n")
	sum := sha256.Sum256([]byte(stateJSON))
	return stateJSON, hex.EncodeToString(sum[:]), nil
}

// ExecuteIsomorphicQuery executes a unified filter/sort/pagination query against "store", "sql", or "mongo"
// and computes the SHA-256 state digest for UniversalViewRuntime.js hydration.
func (app *App) ExecuteIsomorphicQuery(ctx context.Context, spec IsomorphicQuerySpec) (*IsomorphicQueryResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	coll, err := validateCollectionIdentifier(spec.Collection)
	if err != nil {
		return nil, err
	}
	backend := strings.ToLower(strings.TrimSpace(spec.Backend))
	if backend == "" {
		backend = "store"
	}
	page := spec.Page
	if page < 1 {
		page = 1
	}
	perPage := spec.PerPage
	if perPage <= 0 {
		perPage = 20
	}

	var items []map[string]any
	var total int

	switch backend {
	case "store":
		var pr store.PageResult
		err := app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
			qb := tx.Query(coll)
			keys := make([]string, 0, len(spec.Filters))
			for k := range spec.Filters {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				qb = qb.WhereEq(k, fmt.Sprint(spec.Filters[k]))
			}
			if strings.TrimSpace(spec.SortField) != "" {
				qb = qb.OrderBy(spec.SortField, spec.SortDesc)
			}
			var qerr error
			pr, qerr = qb.Paginate(page, perPage)
			return qerr
		})
		if err != nil {
			if errors.Is(err, store.ErrTableNotFound) {
				items = []map[string]any{}
				total = 0
			} else {
				return nil, err
			}
		} else {
			total = pr.Total
			items = make([]map[string]any, len(pr.Items))
			for i, rec := range pr.Items {
				items[i] = map[string]any(rec.Clone())
			}
		}

	case "sql":
		sqlDB := app.OpenSQL()
		var whereParts []string
		var args []any
		keys := make([]string, 0, len(spec.Filters))
		for k := range spec.Filters {
			if _, err := validateCollectionIdentifier(k); err != nil {
				return nil, err
			}
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			whereParts = append(whereParts, fmt.Sprintf("%s = ?", k))
			args = append(args, spec.Filters[k])
		}
		whereSQL := ""
		if len(whereParts) > 0 {
			whereSQL = " WHERE " + strings.Join(whereParts, " AND ")
		}
		countQuery := "SELECT COUNT(*) FROM " + coll + whereSQL
		if err := sqlDB.QueryRowContext(ctx, countQuery, args...).Scan(&total); err != nil {
			return nil, err
		}
		if total == 0 || (page-1)*perPage >= total {
			items = []map[string]any{}
		} else {
			query := "SELECT * FROM " + coll + whereSQL
			if strings.TrimSpace(spec.SortField) != "" {
				sf, err := validateCollectionIdentifier(spec.SortField)
				if err != nil {
					return nil, err
				}
				dir := "ASC"
				if spec.SortDesc {
					dir = "DESC"
				}
				query += " ORDER BY " + sf + " " + dir
			}
			offset := (page - 1) * perPage
			pageArgs := make([]any, 0, len(args)+2)
			pageArgs = append(pageArgs, args...)
			pageArgs = append(pageArgs, perPage, offset)
			query += " LIMIT ? OFFSET ?"

			rows, err := sqlDB.QueryContext(ctx, query, pageArgs...)
			if err != nil {
				return nil, err
			}
			defer func() { _ = rows.Close() }()
			items, err = scanSQLRowsToMaps(rows)
			if err != nil {
				return nil, err
			}
		}

	case "mongo":
		if app.MongoDB == nil {
			return nil, ErrMongoNotConfigured
		}
		filterDoc := rawmongo.D{}
		keys := make([]string, 0, len(spec.Filters))
		for k := range spec.Filters {
			if err := rawmongo.ValidateSafeScalar(spec.Filters[k]); err != nil {
				return nil, err
			}
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			filterDoc = append(filterDoc, rawmongo.E{Key: k, Value: spec.Filters[k]})
		}
		cnt, err := app.MongoDB.Collection(coll).CountDocuments(ctx, filterDoc)
		if err != nil {
			return nil, err
		}
		total = int(cnt)
		findOpts := rawmongo.FindOptions{
			Skip:  int64((page - 1) * perPage),
			Limit: int64(perPage),
		}
		if strings.TrimSpace(spec.SortField) != "" {
			dir := int32(1)
			if spec.SortDesc {
				dir = -1
			}
			findOpts.Sort = rawmongo.D{{Key: spec.SortField, Value: dir}}
		}
		cur, err := app.MongoDB.Collection(coll).Find(ctx, filterDoc, findOpts)
		if err != nil {
			return nil, err
		}
		defer func() { _ = cur.Close(ctx) }()
		var docs []rawmongo.M
		if err := cur.All(ctx, &docs); err != nil {
			return nil, err
		}
		items = make([]map[string]any, len(docs))
		for i, d := range docs {
			m := make(map[string]any, len(d))
			for k, v := range d {
				m[k] = v
			}
			items[i] = m
		}

	default:
		return nil, fmt.Errorf("mvc: unsupported isomorphic backend %q", backend)
	}

	if items == nil {
		items = []map[string]any{}
	}
	hasNext := page*perPage < total
	statePayload := map[string]any{
		"backend":    backend,
		"collection": coll,
		"items":      items,
		"total":      total,
		"page":       page,
		"perPage":    perPage,
		"hasNext":    hasNext,
	}
	stateJSON, stateSHA256, err := computeCanonicalStateDigest(statePayload)
	if err != nil {
		return nil, err
	}
	return &IsomorphicQueryResult{
		Backend:     backend,
		Collection:  coll,
		Items:       items,
		Total:       total,
		Page:        page,
		PerPage:     perPage,
		HasNext:     hasNext,
		StateJSON:   stateJSON,
		StateSHA256: stateSHA256,
	}, nil
}

// ExecuteIsomorphicMutation performs an atomic record mutation on "store", "sql", or "mongo",
// computes the updated state SHA-256 digest, and broadcasts a signed UniversalEventEnvelope v3.
func (app *App) ExecuteIsomorphicMutation(ctx context.Context, spec IsomorphicMutationSpec) (*IsomorphicMutationResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	coll, err := validateCollectionIdentifier(spec.Collection)
	if err != nil {
		return nil, err
	}
	backend := strings.ToLower(strings.TrimSpace(spec.Backend))
	if backend == "" {
		backend = "store"
	}
	action := strings.ToLower(strings.TrimSpace(spec.Action))
	if action == "" {
		action = "upsert"
	}

	rec := make(map[string]any, len(spec.Record)+1)
	for k, v := range spec.Record {
		rec[k] = v
	}
	id := strings.TrimSpace(spec.ID)
	if id == "" {
		if rID, ok := rec["id"].(string); ok && strings.TrimSpace(rID) != "" {
			id = strings.TrimSpace(rID)
		} else if rID, ok := rec["_id"].(string); ok && strings.TrimSpace(rID) != "" {
			id = strings.TrimSpace(rID)
		}
	}
	if id != "" {
		rec["id"] = id
	}

	var committed map[string]any

	switch backend {
	case "store":
		err := app.DB.WithTx(ctx, func(tx *store.Tx) error {
			if !tx.HasTable(coll) {
				if err := tx.CreateTable(store.TableSchema{Name: coll}); err != nil {
					return err
				}
			}
			switch action {
			case "insert":
				out, err := tx.Insert(coll, store.Record(rec))
				if err != nil {
					return err
				}
				committed = map[string]any(out)
			case "upsert":
				out, err := tx.Upsert(coll, store.Record(rec))
				if err != nil {
					return err
				}
				committed = map[string]any(out)
			case "update":
				out, err := tx.Update(coll, id, rec)
				if err != nil {
					return err
				}
				committed = map[string]any(out)
			case "delete":
				if err := tx.Delete(coll, id); err != nil {
					return err
				}
				committed = map[string]any{"id": id, "deleted": true}
			default:
				return fmt.Errorf("mvc: unsupported mutation action %q", action)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}

	case "sql":
		sqlDB := app.OpenSQL()
		switch action {
		case "insert", "upsert":
			_, _ = sqlDB.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+coll+" (id TEXT)")
			cols := make([]string, 0, len(rec))
			for k := range rec {
				if _, err := validateCollectionIdentifier(k); err != nil {
					return nil, err
				}
				cols = append(cols, k)
			}
			sort.Strings(cols)
			placeholders := make([]string, len(cols))
			args := make([]any, len(cols))
			for i, k := range cols {
				placeholders[i] = "?"
				args[i] = rec[k]
			}
			stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", coll, strings.Join(cols, ", "), strings.Join(placeholders, ", "))
			if _, err := sqlDB.ExecContext(ctx, stmt, args...); err != nil {
				return nil, err
			}
			committed = rec
		case "update":
			cols := make([]string, 0, len(rec))
			for k := range rec {
				if k == "id" {
					continue
				}
				if _, err := validateCollectionIdentifier(k); err != nil {
					return nil, err
				}
				cols = append(cols, k)
			}
			sort.Strings(cols)
			setParts := make([]string, len(cols))
			args := make([]any, 0, len(cols)+1)
			for i, k := range cols {
				setParts[i] = k + " = ?"
				args = append(args, rec[k])
			}
			args = append(args, id)
			stmt := fmt.Sprintf("UPDATE %s SET %s WHERE id = ?", coll, strings.Join(setParts, ", "))
			if _, err := sqlDB.ExecContext(ctx, stmt, args...); err != nil {
				return nil, err
			}
			committed = rec
		case "delete":
			stmt := fmt.Sprintf("DELETE FROM %s WHERE id = ?", coll)
			if _, err := sqlDB.ExecContext(ctx, stmt, id); err != nil {
				return nil, err
			}
			committed = map[string]any{"id": id, "deleted": true}
		default:
			return nil, fmt.Errorf("mvc: unsupported mutation action %q", action)
		}

	case "mongo":
		if app.MongoDB == nil {
			return nil, ErrMongoNotConfigured
		}
		mColl := app.MongoDB.Collection(coll)
		switch action {
		case "insert":
			if id != "" {
				rec["_id"] = id
			}
			res, err := mColl.InsertOne(ctx, rec)
			if err != nil {
				return nil, err
			}
			if id == "" && res != nil && res.InsertedID != nil {
				id = fmt.Sprint(res.InsertedID)
				rec["id"] = id
			}
			committed = rec
		case "upsert", "update":
			docFields := rawmongo.D{}
			keys := make([]string, 0, len(rec))
			for k := range rec {
				if k == "_id" {
					continue
				}
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				docFields = append(docFields, rawmongo.E{Key: k, Value: rec[k]})
			}
			_, err := mColl.UpdateOne(ctx, rawmongo.D{{Key: "id", Value: id}}, rawmongo.D{{Key: "$set", Value: docFields}}, rawmongo.UpdateOptions{
				Upsert: action == "upsert",
			})
			if err != nil {
				return nil, err
			}
			committed = rec
		case "delete":
			if _, err := mColl.DeleteOne(ctx, rawmongo.D{{Key: "id", Value: id}}); err != nil {
				return nil, err
			}
			committed = map[string]any{"id": id, "deleted": true}
		default:
			return nil, fmt.Errorf("mvc: unsupported mutation action %q", action)
		}

	default:
		return nil, fmt.Errorf("mvc: unsupported isomorphic backend %q", backend)
	}

	_, stateSHA256, err := computeCanonicalStateDigest(committed)
	if err != nil {
		return nil, err
	}

	ev := event.Event{
		Name:           fmt.Sprintf("data.%s.%s", coll, action),
		Source:         "mvc.data." + backend,
		Broadcast:      true,
		BroadcastTopic: "data." + coll,
		CoalesceKey:    coll + ":" + id,
		Payload: map[string]any{
			"backend":     backend,
			"collection":  coll,
			"action":      action,
			"id":          id,
			"record":      committed,
			"stateSha256": stateSHA256,
		},
	}
	env, err := app.ExportUniversalEventEnvelope(ev)
	if err != nil {
		return nil, err
	}
	_ = app.Events.Publish(ctx, ev)

	return &IsomorphicMutationResult{
		Backend:     backend,
		Collection:  coll,
		Action:      action,
		ID:          id,
		Record:      committed,
		Envelope:    env,
		StateSHA256: stateSHA256,
	}, nil
}

func scanSQLRowsToMaps(rows *sql.Rows) ([]map[string]any, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		rowMap := make(map[string]any, len(cols))
		for i, colName := range cols {
			if b, ok := vals[i].([]byte); ok {
				rowMap[colName] = string(b)
			} else {
				rowMap[colName] = vals[i]
			}
		}
		out = append(out, rowMap)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
