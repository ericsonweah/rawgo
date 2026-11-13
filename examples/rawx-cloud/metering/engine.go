// Package metering implements a durable, idempotent, event-time-attributed resource usage
// metering and reconciliation engine backed by primitives/journal and primitives/store.
// Live billing and external payment gateways are intentionally outside this boundary.
package metering

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/store"
)

const (
	UnitRequests     = "requests"
	UnitEgressBytes  = "egress_bytes"
	UnitCPUMillis    = "cpu_ms"
	UnitMemoryMBSec  = "memory_mb_sec"
	UnitStorageBytes = "storage_bytes"
	UnitBuildMillis  = "build_ms"
)

var (
	ErrDuplicateEvent       = errors.New("metering: duplicate event_id ignored")
	ErrEventTooLate         = errors.New("metering: event_time older than allowed lateness watermark")
	ErrTenantMeteringCeased = errors.New("metering: tenant has been torn down; metering ceased")
	ErrInvalidUsageEvent    = errors.New("metering: invalid usage event")
)

// UsageEvent represents an atomic resource consumption measurement with explicit unit and timestamp.
type UsageEvent struct {
	EventID   string    `json:"event_id"`
	TenantID  string    `json:"tenant_id"`
	AppID     string    `json:"app_id"`
	Unit      string    `json:"unit"`
	Quantity  int64     `json:"quantity"`
	EventTime time.Time `json:"event_time"`
}

// WindowSummary aggregates attributed usage for a tenant within a deterministic tumbling window.
type WindowSummary struct {
	TenantID    string           `json:"tenant_id"`
	WindowStart time.Time        `json:"window_start"`
	WindowEnd   time.Time        `json:"window_end"`
	Totals      map[string]int64 `json:"totals"`
	EventCount  int64            `json:"event_count"`
}

// AuthoritativeSnapshot holds ground-truth underlying resource counters for reconciliation.
type AuthoritativeSnapshot struct {
	Requests     int64 `json:"requests"`
	EgressBytes  int64 `json:"egress_bytes"`
	CPUMillis    int64 `json:"cpu_ms"`
	MemoryMBSec  int64 `json:"memory_mb_sec"`
	StorageBytes int64 `json:"storage_bytes"`
	BuildMillis  int64 `json:"build_ms"`
}

// ReconciliationReport compares metered usage totals against authoritative underlying resources.
type ReconciliationReport struct {
	TenantID      string           `json:"tenant_id"`
	Matched       bool             `json:"matched"`
	MeteredTotals map[string]int64 `json:"metered_totals"`
	GroundTruth   map[string]int64 `json:"ground_truth"`
	Discrepancies map[string]int64 `json:"discrepancies,omitempty"`
}

// Engine persists deduplicated usage events in journal + store.DB and enforces teardown cessation.
type Engine struct {
	db             *store.DB
	journal        *journal.Journal
	windowDuration time.Duration
	maxLateness    time.Duration
	nowFn          func() time.Time

	mu             sync.Mutex
	ceasedTenants  map[string]time.Time // tenantID -> cessation timestamp
	pendingBuf     []UsageEvent
}

// New creates a durable metering Engine over db and jrn.
func New(ctx context.Context, db *store.DB, jrn *journal.Journal, windowDuration, maxLateness time.Duration) (*Engine, error) {
	if windowDuration <= 0 {
		windowDuration = time.Minute
	}
	if maxLateness <= 0 {
		maxLateness = 15 * time.Minute
	}
	mig, err := store.NewMigrator(db, store.Migration{
		Version: 1,
		Name:    "metering_tables",
		Up: func(tx *store.Tx) error {
			if err := tx.CreateTable(store.TableSchema{
				Name: "metering_events_seen",
				Columns: []store.ColumnDef{
					{Name: "tenant_id", Required: true, Index: true},
					{Name: "window_start", Required: true, Index: true},
					{Name: "unit", Required: true},
					{Name: "quantity", Required: true},
				},
			}); err != nil {
				return err
			}
			return tx.CreateTable(store.TableSchema{
				Name: "metering_cessation",
				Columns: []store.ColumnDef{
					{Name: "ceased_at", Required: true},
				},
			})
		},
	})
	if err != nil {
		return nil, err
	}
	if _, err := mig.Up(ctx); err != nil {
		return nil, err
	}

	eng := &Engine{
		db:             db,
		journal:        jrn,
		windowDuration: windowDuration,
		maxLateness:    maxLateness,
		nowFn:          func() time.Time { return time.Now().UTC() },
		ceasedTenants:  make(map[string]time.Time),
		pendingBuf:     make([]UsageEvent, 0, 256),
	}
	_ = db.WithReadTx(ctx, func(tx *store.Tx) error {
		recs, err := tx.Find("metering_cessation", nil, nil, 0)
		if err == nil {
			for _, r := range recs {
				if ts, perr := time.Parse(time.RFC3339Nano, r.String("ceased_at")); perr == nil {
					eng.ceasedTenants[r.String("id")] = ts
				}
			}
		}
		return nil
	})
	return eng, nil
}

// BufferHotPath admits a data-plane UsageEvent into a bounded micro-batch buffer (max 256 events),
// flushing a single coalesced store.DB transaction + journal.AppendBatch when the buffer reaches capacity.
func (e *Engine) BufferHotPath(ctx context.Context, ev UsageEvent) error {
	if ev.EventID == "" || ev.TenantID == "" || ev.Unit == "" || ev.Quantity < 0 {
		return ErrInvalidUsageEvent
	}
	now := e.nowFn()
	if ev.EventTime.IsZero() {
		ev.EventTime = now
	} else {
		ev.EventTime = ev.EventTime.UTC()
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ceased := e.ceasedTenants[ev.TenantID]; ceased {
		return fmt.Errorf("%w: tenant %s torn down", ErrTenantMeteringCeased, ev.TenantID)
	}
	if now.Sub(ev.EventTime) > e.maxLateness {
		return ErrEventTooLate
	}
	e.pendingBuf = append(e.pendingBuf, ev)
	if len(e.pendingBuf) >= 256 {
		return e.flushLocked(ctx)
	}
	return nil
}

// Flush durably commits all buffered hot-path usage events in a single atomic store transaction + journal batch.
func (e *Engine) Flush(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.flushLocked(ctx)
}

func (e *Engine) flushLocked(ctx context.Context) error {
	if len(e.pendingBuf) == 0 {
		return nil
	}
	batch := append([]UsageEvent(nil), e.pendingBuf...)
	var jrnEntries []journal.Entry
	seenInBatch := make(map[string]bool, len(batch))

	err := e.db.WithTx(ctx, func(tx *store.Tx) error {
		for _, ev := range batch {
			if seenInBatch[ev.EventID] {
				continue
			}
			if _, ceased := e.ceasedTenants[ev.TenantID]; ceased {
				continue
			}
			if _, gerr := tx.Get("metering_events_seen", ev.EventID); gerr == nil {
				seenInBatch[ev.EventID] = true
				continue
			}
			winStart := ev.EventTime.UTC().Truncate(e.windowDuration)
			if _, ierr := tx.Insert("metering_events_seen", store.Record{
				"id":           ev.EventID,
				"tenant_id":    ev.TenantID,
				"app_id":       ev.AppID,
				"window_start": winStart.Format(time.RFC3339Nano),
				"unit":         ev.Unit,
				"quantity":     strconv.FormatInt(ev.Quantity, 10),
			}); ierr != nil {
				return ierr
			}
			seenInBatch[ev.EventID] = true
			raw, _ := json.Marshal(ev)
			jrnEntries = append(jrnEntries, journal.Entry{
				Kind: "metering.usage_recorded",
				Key:  []byte(ev.TenantID + ":" + ev.EventID),
				Headers: map[string]string{
					"tenant_id":    ev.TenantID,
					"app_id":       ev.AppID,
					"unit":         ev.Unit,
					"window_start": winStart.Format(time.RFC3339Nano),
				},
				Payload: raw,
			})
		}
		return nil
	})
	if err != nil {
		return err
	}
	e.pendingBuf = e.pendingBuf[:0]
	if len(jrnEntries) > 0 {
		_, _ = e.journal.AppendBatch(ctx, jrnEntries)
	}
	return nil
}

// Record ingests a UsageEvent, enforcing cessation watermarks, lateness bounds, and EventID deduplication.
// Returns (accepted=false, nil) when a duplicate EventID replay is cleanly ignored.
func (e *Engine) Record(ctx context.Context, ev UsageEvent) (bool, error) {
	if ev.EventID == "" || ev.TenantID == "" || ev.Unit == "" || ev.Quantity < 0 {
		return false, ErrInvalidUsageEvent
	}
	now := e.nowFn()
	evTime := ev.EventTime.UTC()
	if evTime.IsZero() {
		evTime = now
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.flushLocked(ctx); err != nil {
		return false, err
	}

	if ceasedAt, ceased := e.ceasedTenants[ev.TenantID]; ceased {
		if !evTime.Before(ceasedAt) {
			return false, fmt.Errorf("%w: tenant %s ceased at %s", ErrTenantMeteringCeased, ev.TenantID, ceasedAt.Format(time.RFC3339Nano))
		}
		return false, fmt.Errorf("%w: tenant %s torn down", ErrTenantMeteringCeased, ev.TenantID)
	}

	if now.Sub(evTime) > e.maxLateness {
		return false, fmt.Errorf("%w: event_time=%s now=%s max_lateness=%s", ErrEventTooLate, evTime, now, e.maxLateness)
	}

	winStart := evTime.Truncate(e.windowDuration)
	duplicate := false
	err := e.db.WithTx(ctx, func(tx *store.Tx) error {
		if _, gerr := tx.Get("metering_events_seen", ev.EventID); gerr == nil {
			duplicate = true
			return nil
		}
		_, ierr := tx.Insert("metering_events_seen", store.Record{
			"id":           ev.EventID,
			"tenant_id":    ev.TenantID,
			"app_id":       ev.AppID,
			"window_start": winStart.Format(time.RFC3339Nano),
			"unit":         ev.Unit,
			"quantity":     strconv.FormatInt(ev.Quantity, 10),
		})
		return ierr
	})
	if err != nil {
		return false, err
	}
	if duplicate {
		return false, nil
	}

	raw, _ := json.Marshal(ev)
	_, _ = e.journal.Append(ctx, journal.Entry{
		Kind: "metering.usage_recorded",
		Key:  []byte(ev.TenantID + ":" + ev.EventID),
		Headers: map[string]string{
			"tenant_id":    ev.TenantID,
			"app_id":       ev.AppID,
			"unit":         ev.Unit,
			"window_start": winStart.Format(time.RFC3339Nano),
		},
		Payload: raw,
	})
	return true, nil
}

// CeaseTenant durably marks tenantID as torn down so all subsequent usage events are rejected.
func (e *Engine) CeaseTenant(ctx context.Context, tenantID string, ceasedAt time.Time) error {
	if ceasedAt.IsZero() {
		ceasedAt = e.nowFn()
	}
	ceasedAt = ceasedAt.UTC()
	e.mu.Lock()
	defer e.mu.Unlock()
	_ = e.flushLocked(ctx)
	e.ceasedTenants[tenantID] = ceasedAt
	err := e.db.WithTx(ctx, func(tx *store.Tx) error {
		if _, gerr := tx.Get("metering_cessation", tenantID); gerr == nil {
			_, uerr := tx.Update("metering_cessation", tenantID, store.Record{"ceased_at": ceasedAt.Format(time.RFC3339Nano)})
			return uerr
		}
		_, ierr := tx.Insert("metering_cessation", store.Record{
			"id":        tenantID,
			"ceased_at": ceasedAt.Format(time.RFC3339Nano),
		})
		return ierr
	})
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(map[string]string{
		"tenant_id": tenantID,
		"ceased_at": ceasedAt.Format(time.RFC3339Nano),
	})
	_, _ = e.journal.Append(ctx, journal.Entry{
		Kind:    "metering.tenant_ceased",
		Key:     []byte(tenantID),
		Headers: map[string]string{"tenant_id": tenantID},
		Payload: raw,
	})
	return nil
}

// QueryTenantTotals aggregates recorded usage across [from, to) for tenantID, grouped by tumbling windows
// as well as returning grand totals by unit.
func (e *Engine) QueryTenantTotals(ctx context.Context, tenantID string, from, to time.Time) ([]WindowSummary, map[string]int64, error) {
	if err := e.Flush(ctx); err != nil {
		return nil, nil, err
	}
	byWin := make(map[time.Time]*WindowSummary)
	grand := make(map[string]int64)

	err := e.db.WithReadTx(ctx, func(tx *store.Tx) error {
		recs, err := tx.FindByIndex("metering_events_seen", "tenant_id", tenantID)
		if err != nil {
			return err
		}
		for _, r := range recs {
			if r.String("tenant_id") != tenantID {
				continue
			}
			ws, perr := time.Parse(time.RFC3339Nano, r.String("window_start"))
			if perr != nil {
				continue
			}
			if (!from.IsZero() && ws.Before(from)) || (!to.IsZero() && !ws.Before(to)) {
				continue
			}
			unit := r.String("unit")
			qty, _ := strconv.ParseInt(r.String("quantity"), 10, 64)
			sum, ok := byWin[ws]
			if !ok {
				sum = &WindowSummary{
					TenantID:    tenantID,
					WindowStart: ws,
					WindowEnd:   ws.Add(e.windowDuration),
					Totals:      make(map[string]int64),
				}
				byWin[ws] = sum
			}
			sum.Totals[unit] += qty
			sum.EventCount++
			grand[unit] += qty
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	out := make([]WindowSummary, 0, len(byWin))
	for _, ws := range byWin {
		out = append(out, *ws)
	}
	return out, grand, nil
}

// Reconcile compares metered grand totals for tenantID against authoritative underlying resource counters.
func (e *Engine) Reconcile(ctx context.Context, tenantID string, truth AuthoritativeSnapshot) (ReconciliationReport, error) {
	_, metered, err := e.QueryTenantTotals(ctx, tenantID, time.Time{}, time.Time{})
	if err != nil {
		return ReconciliationReport{}, err
	}
	gt := map[string]int64{
		UnitRequests:     truth.Requests,
		UnitEgressBytes:  truth.EgressBytes,
		UnitCPUMillis:    truth.CPUMillis,
		UnitMemoryMBSec:  truth.MemoryMBSec,
		UnitStorageBytes: truth.StorageBytes,
		UnitBuildMillis:  truth.BuildMillis,
	}
	diffs := make(map[string]int64)
	for unit, expected := range gt {
		got := metered[unit]
		if got != expected {
			diffs[unit] = got - expected
		}
	}
	return ReconciliationReport{
		TenantID:      tenantID,
		Matched:       len(diffs) == 0,
		MeteredTotals: metered,
		GroundTruth:   gt,
		Discrepancies: diffs,
	}, nil
}
