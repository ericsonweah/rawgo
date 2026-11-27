package mvc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/rawmongo"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
)

// HybridOutboxEntry represents a durable, transactionally committed domain transition
// queued inside SQL (`_rawgo_hybrid_outbox`) for idempotent read-model projection into
// rawmongo and committed domain-event publication.
type HybridOutboxEntry struct {
	Seq              int64          `json:"seq,omitempty"`
	ID               string         `json:"id"`
	IdempotencyKey   string         `json:"idempotency_key"`
	TenantID         string         `json:"tenant_id,omitempty"`
	AggregateType    string         `json:"aggregate_type"`
	AggregateID      string         `json:"aggregate_id"`
	EventName        string         `json:"event_name"`
	TargetCollection string         `json:"target_collection,omitempty"`
	Operation        string         `json:"operation"` // "upsert" | "delete"
	Payload          map[string]any `json:"payload"`
	Status           string         `json:"status"` // "pending" | "relayed" | "failed"
	Attempts         int            `json:"attempts"`
	LastError        string         `json:"last_error,omitempty"`
	CreatedAt        time.Time      `json:"created_at"`
	RelayedAt        *time.Time     `json:"relayed_at,omitempty"`
}

// HybridRelayReport summarizes one bounded execution of HybridOutboxManager.RelayPending.
type HybridRelayReport struct {
	ExaminedCount      int   `json:"examined_count"`
	RelayedCount       int   `json:"relayed_count"`
	DeduplicatedCount  int   `json:"deduplicated_count"`
	FailedCount        int   `json:"failed_count"`
	RemainingPending   int   `json:"remaining_pending"`
	MaxLagMilliseconds int64 `json:"max_lag_ms"`
}

// HybridReconcileReport summarizes read-model drift detection and convergence between
// authoritative SQL rows and a rawmongo projection collection.
type HybridReconcileReport struct {
	Collection        string           `json:"collection"`
	AuthoritativeRows int              `json:"authoritative_rows"`
	ProjectedDocs     int              `json:"projected_docs"`
	MissingIDs        []string         `json:"missing_ids,omitempty"`
	OrphanIDs         []string         `json:"orphan_ids,omitempty"`
	DriftedIDs        []string         `json:"drifted_ids,omitempty"`
	RepairedCount     int              `json:"repaired_count"`
	Converged         bool             `json:"converged"`
	ReconcileOutcome  reconcile.Result `json:"reconcile_result"`
}

// HybridOutboxManager coordinates explicit SQL + NoSQL hybrid persistence:
//   - Transactional SQL outbox insertion (`EnqueueInSQLTx`) participating in the caller's
//     `rawsql.Executor` (`*rawsql.Tx` / `*rawsql.DB`) with `AfterCommit` wakeup.
//   - Idempotent relay into `rawmongo.Database` read-model collections + `app.Events` (`KindDomain`).
//   - Explicit drift detection and deterministic repair (`ReconcileReadModel`) backed by `primitives/reconcile`.
type HybridOutboxManager struct {
	app *App

	mu             sync.Mutex
	defaultDB      *rawsql.DB
	relayedTotal   atomic.Uint64
	dedupTotal     atomic.Uint64
	failedTotal    atomic.Uint64
	reconcileTotal atomic.Uint64
	lastLagMillis  atomic.Int64
}

func randomOutboxHex(bytesLen int) string {
	buf := make([]byte, bytesLen)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("obx_%d", time.Now().UTC().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func (app *App) configureHybridOutboxIntegration() error {
	mgr := &HybridOutboxManager{app: app}
	app.HybridOutbox = mgr
	mgr.registerOperationsAndRoutes()
	return nil
}

// DefaultSQLDB lazily opens (and initializes schema on) the default pure-Go SQLite outbox database.
func (m *HybridOutboxManager) DefaultSQLDB(ctx context.Context) (*rawsql.DB, error) {
	if m == nil || m.app == nil || m.app.SQLite == nil {
		return nil, errors.New("mvc/hybrid_outbox: SQLiteManager is not initialized")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.defaultDB != nil {
		return m.defaultDB, nil
	}
	db, err := m.app.SQLite.OpenRawSQL(ctx, "hybrid_outbox.sqlite")
	if err != nil {
		return nil, err
	}
	if err := m.EnsureOutboxSchema(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	m.defaultDB = db
	return db, nil
}

// Close releases any owned default SQLite outbox handle.
func (m *HybridOutboxManager) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	db := m.defaultDB
	m.defaultDB = nil
	m.mu.Unlock()
	if db != nil {
		return db.Close()
	}
	return nil
}

// EnsureOutboxSchema creates the transactional outbox and consumer idempotency tables on exec.
func (m *HybridOutboxManager) EnsureOutboxSchema(ctx context.Context, exec rawsql.Executor) error {
	if exec == nil {
		return errors.New("mvc/hybrid_outbox: nil SQL executor")
	}
	const outboxDDL = `CREATE TABLE IF NOT EXISTS _rawgo_hybrid_outbox (
		seq INTEGER PRIMARY KEY AUTOINCREMENT,
		id TEXT NOT NULL UNIQUE,
		idempotency_key TEXT NOT NULL UNIQUE,
		tenant_id TEXT NOT NULL DEFAULT '',
		aggregate_type TEXT NOT NULL,
		aggregate_id TEXT NOT NULL,
		event_name TEXT NOT NULL,
		target_collection TEXT NOT NULL DEFAULT '',
		operation TEXT NOT NULL DEFAULT 'upsert',
		payload_json TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT 'pending',
		attempts INTEGER NOT NULL DEFAULT 0,
		last_error TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		relayed_at TEXT NOT NULL DEFAULT ''
	)`
	if _, err := exec.Exec(ctx, outboxDDL); err != nil {
		return fmt.Errorf("mvc/hybrid_outbox: create outbox table: %w", err)
	}
	const appliedDDL = `CREATE TABLE IF NOT EXISTS _rawgo_projection_applied (
		idempotency_key TEXT PRIMARY KEY,
		aggregate_type TEXT NOT NULL,
		aggregate_id TEXT NOT NULL,
		applied_at TEXT NOT NULL
	)`
	if _, err := exec.Exec(ctx, appliedDDL); err != nil {
		return fmt.Errorf("mvc/hybrid_outbox: create projection_applied table: %w", err)
	}
	return nil
}

// EnqueueInSQLTx writes an outbox entry inside the caller's active SQL transaction (or DB handle)
// and registers a rawsql.RegisterAfterCommit callback that wakes an optional post-commit hook
// strictly AFTER the outermost SQL transaction commits. If the SQL transaction rolls back,
// the outbox row is rolled back atomically and onAfterCommit never fires.
func (m *HybridOutboxManager) EnqueueInSQLTx(
	ctx context.Context,
	exec rawsql.Executor,
	entry HybridOutboxEntry,
	onAfterCommit func(commitCtx context.Context, committed HybridOutboxEntry) error,
) (HybridOutboxEntry, error) {
	if exec == nil {
		return HybridOutboxEntry{}, errors.New("mvc/hybrid_outbox: nil SQL executor")
	}
	now := time.Now().UTC()
	if strings.TrimSpace(entry.ID) == "" {
		entry.ID = "obx_" + randomOutboxHex(10)
	}
	if strings.TrimSpace(entry.Operation) == "" {
		entry.Operation = "upsert"
	}
	if strings.TrimSpace(entry.AggregateType) == "" || strings.TrimSpace(entry.AggregateID) == "" {
		return HybridOutboxEntry{}, errors.New("mvc/hybrid_outbox: aggregate_type and aggregate_id are required")
	}
	if strings.TrimSpace(entry.EventName) == "" {
		entry.EventName = entry.AggregateType + "." + entry.Operation
	}
	if strings.TrimSpace(entry.IdempotencyKey) == "" {
		entry.IdempotencyKey = fmt.Sprintf("%s:%s:%s:%s", entry.TenantID, entry.AggregateType, entry.AggregateID, entry.ID)
	}
	entry.Status = "pending"
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = now
	} else {
		entry.CreatedAt = entry.CreatedAt.UTC()
	}
	if entry.Payload == nil {
		entry.Payload = map[string]any{}
	}
	payloadBytes, err := json.Marshal(entry.Payload)
	if err != nil {
		return HybridOutboxEntry{}, fmt.Errorf("mvc/hybrid_outbox: marshal payload: %w", err)
	}

	const insertSQL = `INSERT INTO _rawgo_hybrid_outbox (
		id, idempotency_key, tenant_id, aggregate_type, aggregate_id,
		event_name, target_collection, operation, payload_json, status,
		attempts, last_error, created_at, relayed_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending', 0, '', ?, '')`

	if _, err := exec.Exec(
		ctx,
		insertSQL,
		entry.ID,
		entry.IdempotencyKey,
		strings.TrimSpace(entry.TenantID),
		strings.TrimSpace(entry.AggregateType),
		strings.TrimSpace(entry.AggregateID),
		strings.TrimSpace(entry.EventName),
		strings.TrimSpace(entry.TargetCollection),
		strings.TrimSpace(entry.Operation),
		string(payloadBytes),
		entry.CreatedAt.Format(time.RFC3339Nano),
	); err != nil {
		return HybridOutboxEntry{}, err
	}

	committedCopy := entry
	if err := rawsql.RegisterAfterCommit(ctx, exec, func(commitCtx context.Context) error {
		if m != nil && m.app != nil && m.app.Metrics != nil {
			m.app.Metrics.Counter("rawgo_hybrid_outbox_enqueued_total").Inc()
		}
		if onAfterCommit != nil {
			return onAfterCommit(commitCtx, committedCopy)
		}
		return nil
	}); err != nil {
		return HybridOutboxEntry{}, err
	}
	return entry, nil
}

// RelayPending drains up to batchSize pending SQL outbox entries in strict commit order,
// projecting each entry idempotently into mongoDB (when non-nil and target_collection != "")
// and publishing a committed KindDomain event onto app.Events.
func (m *HybridOutboxManager) RelayPending(
	ctx context.Context,
	sqlDB *rawsql.DB,
	mongoDB *rawmongo.Database,
	batchSize int,
) (HybridRelayReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var err error
	if sqlDB == nil {
		sqlDB, err = m.DefaultSQLDB(ctx)
		if err != nil {
			return HybridRelayReport{}, err
		}
	}
	if mongoDB == nil && m != nil && m.app != nil {
		mongoDB = m.app.MongoDB
	}
	if batchSize <= 0 {
		batchSize = 50
	}

	rows, err := sqlDB.Query(ctx, `SELECT seq, id, idempotency_key, tenant_id, aggregate_type, aggregate_id,
		event_name, target_collection, operation, payload_json, attempts, created_at
		FROM _rawgo_hybrid_outbox
		WHERE status = 'pending'
		ORDER BY seq ASC
		LIMIT ?`, batchSize)
	if err != nil {
		return HybridRelayReport{}, err
	}
	var pending []HybridOutboxEntry
	for rows.Next() {
		var e HybridOutboxEntry
		var payloadJSON, createdStr string
		if scanErr := rows.Scan(
			&e.Seq,
			&e.ID,
			&e.IdempotencyKey,
			&e.TenantID,
			&e.AggregateType,
			&e.AggregateID,
			&e.EventName,
			&e.TargetCollection,
			&e.Operation,
			&payloadJSON,
			&e.Attempts,
			&createdStr,
		); scanErr != nil {
			_ = rows.Close()
			return HybridRelayReport{}, scanErr
		}
		e.Status = "pending"
		_ = json.Unmarshal([]byte(payloadJSON), &e.Payload)
		if ts, pErr := time.Parse(time.RFC3339Nano, createdStr); pErr == nil {
			e.CreatedAt = ts
		}
		pending = append(pending, e)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return HybridRelayReport{}, err
	}
	_ = rows.Close()

	now := time.Now().UTC()
	var rep HybridRelayReport
	rep.ExaminedCount = len(pending)

	for _, item := range pending {
		if !item.CreatedAt.IsZero() {
			lag := now.Sub(item.CreatedAt).Milliseconds()
			if lag > rep.MaxLagMilliseconds {
				rep.MaxLagMilliseconds = lag
			}
		}

		alreadyApplied, chkErr := m.isAlreadyApplied(ctx, sqlDB, mongoDB, item.IdempotencyKey)
		if chkErr != nil {
			rep.FailedCount++
			m.failedTotal.Add(1)
			_, _ = sqlDB.Exec(ctx, `UPDATE _rawgo_hybrid_outbox SET attempts = attempts + 1, last_error = ? WHERE id = ?`, chkErr.Error(), item.ID)
			continue
		}

		if alreadyApplied {
			rep.DeduplicatedCount++
			m.dedupTotal.Add(1)
			_, _ = sqlDB.Exec(ctx, `UPDATE _rawgo_hybrid_outbox SET status = 'relayed', relayed_at = ? WHERE id = ?`, now.Format(time.RFC3339Nano), item.ID)
			continue
		}

		if projErr := m.applyReadModelProjection(ctx, mongoDB, item); projErr != nil {
			rep.FailedCount++
			m.failedTotal.Add(1)
			if m.app != nil && m.app.Metrics != nil {
				m.app.Metrics.Counter("rawgo_hybrid_outbox_failed_total").Inc()
			}
			_, _ = sqlDB.Exec(ctx, `UPDATE _rawgo_hybrid_outbox SET attempts = attempts + 1, last_error = ? WHERE id = ?`, projErr.Error(), item.ID)
			continue
		}

		if err := m.markApplied(ctx, sqlDB, mongoDB, item, now); err != nil {
			rep.FailedCount++
			m.failedTotal.Add(1)
			_, _ = sqlDB.Exec(ctx, `UPDATE _rawgo_hybrid_outbox SET attempts = attempts + 1, last_error = ? WHERE id = ?`, err.Error(), item.ID)
			continue
		}

		if m.app != nil && m.app.Events != nil {
			ev := event.Event{
				Name:    item.EventName,
				Source:  "mvc.hybrid_outbox",
				Payload: item.Payload,
				Metadata: map[string]any{
					"outbox_id":       item.ID,
					"idempotency_key": item.IdempotencyKey,
					"tenant_id":       item.TenantID,
					"resource_type":   item.AggregateType,
					"resource_id":     item.AggregateID,
				},
			}
			ev = m.app.EnrichEventEnvelopeFromContext(ctx, ev, event.KindDomain, event.GuaranteeDurableOutbox)
			_ = m.app.Events.Publish(ctx, ev)
		}

		rep.RelayedCount++
		m.relayedTotal.Add(1)
		if m.app != nil && m.app.Metrics != nil {
			m.app.Metrics.Counter("rawgo_hybrid_outbox_relayed_total").Inc()
		}
	}

	remRows, remErr := sqlDB.Query(ctx, `SELECT COUNT(*) FROM _rawgo_hybrid_outbox WHERE status = 'pending'`)
	if remErr == nil {
		if remRows.Next() {
			_ = remRows.Scan(&rep.RemainingPending)
		}
		_ = remRows.Close()
	}
	m.lastLagMillis.Store(rep.MaxLagMilliseconds)
	return rep, nil
}

func (m *HybridOutboxManager) isAlreadyApplied(ctx context.Context, sqlDB *rawsql.DB, mongoDB *rawmongo.Database, idempotencyKey string) (bool, error) {
	r, err := sqlDB.Query(ctx, `SELECT COUNT(*) FROM _rawgo_projection_applied WHERE idempotency_key = ?`, idempotencyKey)
	if err != nil {
		return false, err
	}
	var count int
	if r.Next() {
		_ = r.Scan(&count)
	}
	_ = r.Close()
	if count > 0 {
		return true, nil
	}
	if mongoDB != nil {
		dedupColl := mongoDB.Collection("_rawgo_projection_applied")
		n, mErr := dedupColl.CountDocuments(ctx, rawmongo.M{"_id": idempotencyKey})
		if mErr == nil && n > 0 {
			return true, nil
		}
	}
	return false, nil
}

func (m *HybridOutboxManager) applyReadModelProjection(ctx context.Context, mongoDB *rawmongo.Database, item HybridOutboxEntry) error {
	if mongoDB == nil || strings.TrimSpace(item.TargetCollection) == "" {
		return nil
	}
	coll := mongoDB.Collection(strings.TrimSpace(item.TargetCollection))
	filter := rawmongo.M{"_id": item.AggregateID}
	if strings.TrimSpace(item.TenantID) != "" {
		filter["tenant_id"] = strings.TrimSpace(item.TenantID)
	}

	switch strings.ToLower(strings.TrimSpace(item.Operation)) {
	case "delete":
		_, err := coll.DeleteOne(ctx, filter)
		return err
	default:
		doc := rawmongo.M{"_id": item.AggregateID}
		for k, v := range item.Payload {
			doc[k] = v
		}
		doc["_id"] = item.AggregateID
		if strings.TrimSpace(item.TenantID) != "" {
			doc["tenant_id"] = strings.TrimSpace(item.TenantID)
		}
		doc["_outbox_idempotency_key"] = item.IdempotencyKey
		_, err := coll.ReplaceOne(ctx, filter, doc, rawmongo.ReplaceOptions{Upsert: true})
		return err
	}
}

func (m *HybridOutboxManager) markApplied(ctx context.Context, sqlDB *rawsql.DB, mongoDB *rawmongo.Database, item HybridOutboxEntry, now time.Time) error {
	nowStr := now.Format(time.RFC3339Nano)
	if mongoDB != nil {
		dedupColl := mongoDB.Collection("_rawgo_projection_applied")
		_, _ = dedupColl.ReplaceOne(
			ctx,
			rawmongo.M{"_id": item.IdempotencyKey},
			rawmongo.M{
				"_id":            item.IdempotencyKey,
				"aggregate_type": item.AggregateType,
				"aggregate_id":   item.AggregateID,
				"applied_at":     nowStr,
			},
			rawmongo.ReplaceOptions{Upsert: true},
		)
	}
	if _, err := sqlDB.Exec(
		ctx,
		`INSERT OR IGNORE INTO _rawgo_projection_applied (idempotency_key, aggregate_type, aggregate_id, applied_at) VALUES (?, ?, ?, ?)`,
		item.IdempotencyKey,
		item.AggregateType,
		item.AggregateID,
		nowStr,
	); err != nil {
		return err
	}
	_, err := sqlDB.Exec(
		ctx,
		`UPDATE _rawgo_hybrid_outbox SET status = 'relayed', attempts = attempts + 1, relayed_at = ?, last_error = '' WHERE id = ?`,
		nowStr,
		item.ID,
	)
	return err
}

// ReconcileReadModel audits a rawmongo read-model projection collection against authoritative SQL
// source rows keyed by idField, detecting missing, orphaned, and payload-drifted documents, and
// deterministically repairing drift when repair == true.
func (m *HybridOutboxManager) ReconcileReadModel(
	ctx context.Context,
	sourceRows []map[string]any,
	idField string,
	targetColl *rawmongo.Collection,
	compareFields []string,
	repair bool,
) (HybridReconcileReport, error) {
	if targetColl == nil {
		return HybridReconcileReport{}, errors.New("mvc/hybrid_outbox: target rawmongo collection is nil")
	}
	if strings.TrimSpace(idField) == "" {
		idField = "id"
	}

	desiredByID := make(map[string]map[string]any, len(sourceRows))
	for _, row := range sourceRows {
		rawID := fmt.Sprint(row[idField])
		if strings.TrimSpace(rawID) == "" || rawID == "<nil>" {
			continue
		}
		desiredByID[rawID] = row
	}

	cur, err := targetColl.Find(ctx, rawmongo.M{})
	if err != nil {
		return HybridReconcileReport{}, err
	}
	var projected []rawmongo.M
	if err := cur.All(ctx, &projected); err != nil {
		return HybridReconcileReport{}, err
	}

	observedByID := make(map[string]rawmongo.M, len(projected))
	for _, doc := range projected {
		docID := fmt.Sprint(doc["_id"])
		if docID == "" || docID == "<nil>" {
			docID = fmt.Sprint(doc[idField])
		}
		if docID != "" && docID != "<nil>" {
			observedByID[docID] = doc
		}
	}

	rep := HybridReconcileReport{
		Collection:        targetColl.Name(),
		AuthoritativeRows: len(desiredByID),
		ProjectedDocs:     len(observedByID),
	}

	for id, desired := range desiredByID {
		obs, exists := observedByID[id]
		if !exists {
			rep.MissingIDs = append(rep.MissingIDs, id)
			continue
		}
		fields := compareFields
		if len(fields) == 0 {
			for k := range desired {
				if strings.HasPrefix(k, "_") {
					continue
				}
				fields = append(fields, k)
			}
		}
		drifted := false
		for _, f := range fields {
			if !normalizedProjectionEqual(desired[f], obs[f]) {
				drifted = true
				break
			}
		}
		if drifted {
			rep.DriftedIDs = append(rep.DriftedIDs, id)
		}
	}

	for id := range observedByID {
		if _, exists := desiredByID[id]; !exists {
			rep.OrphanIDs = append(rep.OrphanIDs, id)
		}
	}

	sort.Strings(rep.MissingIDs)
	sort.Strings(rep.DriftedIDs)
	sort.Strings(rep.OrphanIDs)

	if repair {
		for _, id := range append(append([]string(nil), rep.MissingIDs...), rep.DriftedIDs...) {
			src := desiredByID[id]
			replacement := rawmongo.M{"_id": id}
			for k, v := range src {
				replacement[k] = v
			}
			replacement["_id"] = id
			replacement["_reconciled_at"] = time.Now().UTC().Format(time.RFC3339Nano)
			if _, uErr := targetColl.ReplaceOne(ctx, rawmongo.M{"_id": id}, replacement, rawmongo.ReplaceOptions{Upsert: true}); uErr != nil {
				return rep, uErr
			}
			rep.RepairedCount++
		}
		for _, orphanID := range rep.OrphanIDs {
			if _, dErr := targetColl.DeleteOne(ctx, rawmongo.M{"_id": orphanID}); dErr != nil {
				return rep, dErr
			}
			rep.RepairedCount++
		}
		rep.Converged = true
	} else {
		rep.Converged = len(rep.MissingIDs) == 0 && len(rep.DriftedIDs) == 0 && len(rep.OrphanIDs) == 0
	}

	rev := fmt.Sprintf("rows=%d:repaired=%d", rep.AuthoritativeRows, rep.RepairedCount)
	if rep.Converged {
		rep.ReconcileOutcome = reconcile.Converged(rev, reconcile.WithNote("hybrid read-model converged"))
	} else {
		rep.ReconcileOutcome = reconcile.RecheckAfter(5*time.Second, "read-model drift detected", reconcile.WithObservedRevision(rev))
	}

	m.reconcileTotal.Add(1)
	if m.app != nil && m.app.Metrics != nil {
		m.app.Metrics.Counter("rawgo_hybrid_reconcile_runs_total").Inc()
		if rep.RepairedCount > 0 {
			m.app.Metrics.Counter("rawgo_hybrid_reconcile_repaired_total").Add(int64(rep.RepairedCount))
		}
	}
	return rep, nil
}

func normalizedProjectionEqual(a, b any) bool {
	if reflect.DeepEqual(a, b) {
		return true
	}
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	if errA == nil && errB == nil && string(ja) == string(jb) {
		return true
	}
	return fmt.Sprint(a) == fmt.Sprint(b)
}

func (m *HybridOutboxManager) registerOperationsAndRoutes() {
	if m == nil || m.app == nil {
		return
	}
	m.app.RegisterOperation("data.outbox.relay", func(ctx context.Context, a *App, input map[string]any) (any, error) {
		batchSize := 50
		if v, ok := input["batch_size"].(int); ok && v > 0 {
			batchSize = v
		} else if vf, ok := input["batch_size"].(float64); ok && vf > 0 {
			batchSize = int(vf)
		}
		return a.HybridOutbox.RelayPending(ctx, nil, a.MongoDB, batchSize)
	})

	m.app.RegisterOperation("data.outbox.status", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		return a.HybridOutbox.Stats(), nil
	})

	if m.app.Router != nil {
		m.app.Router.Get("/_rawgo/hybrid-outbox/status", func(w http.ResponseWriter, _ *http.Request) {
			_ = rawhttp.JSON(w, http.StatusOK, m.Stats())
		}).Name("hybrid_outbox.status")
	}
}

// Stats returns live operational counters for the HybridOutboxManager.
func (m *HybridOutboxManager) Stats() map[string]any {
	if m == nil {
		return map[string]any{"initialized": false}
	}
	return map[string]any{
		"initialized":       true,
		"relayed_total":     m.relayedTotal.Load(),
		"dedup_total":       m.dedupTotal.Load(),
		"failed_total":      m.failedTotal.Load(),
		"reconcile_runs":    m.reconcileTotal.Load(),
		"last_max_lag_ms":   m.lastLagMillis.Load(),
		"sql_dialect":       SQLiteDialect.Name(),
		"delivery_contract": string(event.GuaranteeDurableOutbox),
	}
}
