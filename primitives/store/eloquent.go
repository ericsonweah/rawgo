package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Int returns the integer value of field k, or 0 if absent or non-numeric.
func (r Record) Int(k string) int {
	v, ok := r[k]
	if !ok || v == nil {
		return 0
	}
	switch tv := v.(type) {
	case int:
		return tv
	case int64:
		return int(tv)
	case float64:
		return int(tv)
	default:
		n, _ := strconv.Atoi(strings.TrimSpace(fmt.Sprint(v)))
		return n
	}
}

func cloneRecord(r Record) Record {
	return r.Clone()
}

// ============================================================================
// Pillar 1: Dedicated Model Observers, Dirty Tracking & Quiet Execution
// ============================================================================

// DirtyField captures the before and after values of a modified column.
type DirtyField struct {
	Old any `json:"old"`
	New any `json:"new"`
}

// DirtyChanges tracks attribute modifications between two model states.
type DirtyChanges struct {
	original map[string]any
	current  map[string]any
	changed  map[string]DirtyField
}

// DiffModels computes the column-level DirtyChanges between oldModel and newModel.
func DiffModels[T any](oldModel, newModel T) *DirtyChanges {
	meta, err := inspectModelType(reflect.TypeOf(oldModel))
	if err != nil || meta == nil {
		return &DirtyChanges{
			original: map[string]any{},
			current:  map[string]any{},
			changed:  map[string]DirtyField{},
		}
	}
	oldRV := reflect.ValueOf(oldModel)
	for oldRV.Kind() == reflect.Pointer {
		oldRV = oldRV.Elem()
	}
	newRV := reflect.ValueOf(newModel)
	for newRV.Kind() == reflect.Pointer {
		newRV = newRV.Elem()
	}
	oldRec := structToRecord(oldRV, meta)
	newRec := structToRecord(newRV, meta)
	changed := make(map[string]DirtyField)
	for _, fm := range meta.Fields {
		col := fm.Column
		ov := oldRec[col]
		nv := newRec[col]
		if fm.Encrypted || fm.Cast == "encrypted" || fm.Cast == "encrypted_json" {
			oPlain := canonicalPlainFieldValue(oldRV, fm)
			nPlain := canonicalPlainFieldValue(newRV, fm)
			oldRec[col] = oPlain
			newRec[col] = nPlain
			if fmt.Sprint(oPlain) != fmt.Sprint(nPlain) {
				changed[col] = DirtyField{Old: oPlain, New: nPlain}
			}
			continue
		}
		if fmt.Sprint(ov) != fmt.Sprint(nv) {
			changed[col] = DirtyField{Old: ov, New: nv}
		}
	}
	return &DirtyChanges{
		original: oldRec,
		current:  newRec,
		changed:  changed,
	}
}

func canonicalPlainFieldValue(rv reflect.Value, fm *fieldMeta) any {
	if !rv.IsValid() || rv.Kind() != reflect.Struct {
		return ""
	}
	fv := rv.FieldByIndex(fm.Index)
	if fv.Kind() == reflect.Pointer && fv.IsNil() {
		return nil
	}
	for fv.Kind() == reflect.Pointer {
		fv = fv.Elem()
	}
	if fm.Cast == "encrypted_json" {
		if b, err := json.Marshal(fv.Interface()); err == nil {
			return string(b)
		}
	}
	return fv.Interface()
}

// IsDirty reports whether the model has any modified columns (or whether any of the specified columns changed).
func (dc *DirtyChanges) IsDirty(columns ...string) bool {
	if dc == nil || len(dc.changed) == 0 {
		return false
	}
	if len(columns) == 0 {
		return true
	}
	for _, c := range columns {
		if _, ok := dc.changed[strings.TrimSpace(c)]; ok {
			return true
		}
	}
	return false
}

// IsClean reports whether the model (or the specified columns) has no modifications.
func (dc *DirtyChanges) IsClean(columns ...string) bool {
	return !dc.IsDirty(columns...)
}

// ChangedColumns returns the sorted list of modified column names.
func (dc *DirtyChanges) ChangedColumns() []string {
	if dc == nil || len(dc.changed) == 0 {
		return nil
	}
	cols := make([]string, 0, len(dc.changed))
	for k := range dc.changed {
		cols = append(cols, k)
	}
	sort.Strings(cols)
	return cols
}

// Original returns the original value of column before mutation.
func (dc *DirtyChanges) Original(column string) any {
	if dc == nil {
		return nil
	}
	return dc.original[column]
}

// Current returns the new value of column.
func (dc *DirtyChanges) Current(column string) any {
	if dc == nil {
		return nil
	}
	return dc.current[column]
}

// DiffMap returns a copy of the changed columns map (column -> DirtyField{Old, New}).
func (dc *DirtyChanges) DiffMap() map[string]DirtyField {
	if dc == nil {
		return nil
	}
	out := make(map[string]DirtyField, len(dc.changed))
	for k, v := range dc.changed {
		out[k] = v
	}
	return out
}

// Observer defines the full 13-event Laravel Eloquent lifecycle contract for model T.
// Embed BaseObserver[T] to implement only the methods you need.
type Observer[T any] interface {
	Retrieved(ctx context.Context, model *T) error
	Creating(ctx context.Context, model *T) error
	Created(ctx context.Context, model *T) error
	Updating(ctx context.Context, model *T, changes *DirtyChanges) error
	Updated(ctx context.Context, model *T, changes *DirtyChanges) error
	Saving(ctx context.Context, model *T) error
	Saved(ctx context.Context, model *T) error
	Deleting(ctx context.Context, model *T) error
	Deleted(ctx context.Context, model *T) error
	Restoring(ctx context.Context, model *T) error
	Restored(ctx context.Context, model *T) error
	ForceDeleting(ctx context.Context, model *T) error
	ForceDeleted(ctx context.Context, model *T) error
}

// BaseObserver provides no-op default implementations for all 13 Observer[T] methods.
type BaseObserver[T any] struct{}

func (BaseObserver[T]) Retrieved(context.Context, *T) error                  { return nil }
func (BaseObserver[T]) Creating(context.Context, *T) error                   { return nil }
func (BaseObserver[T]) Created(context.Context, *T) error                    { return nil }
func (BaseObserver[T]) Updating(context.Context, *T, *DirtyChanges) error    { return nil }
func (BaseObserver[T]) Updated(context.Context, *T, *DirtyChanges) error     { return nil }
func (BaseObserver[T]) Saving(context.Context, *T) error                     { return nil }
func (BaseObserver[T]) Saved(context.Context, *T) error                      { return nil }
func (BaseObserver[T]) Deleting(context.Context, *T) error                   { return nil }
func (BaseObserver[T]) Deleted(context.Context, *T) error                    { return nil }
func (BaseObserver[T]) Restoring(context.Context, *T) error                  { return nil }
func (BaseObserver[T]) Restored(context.Context, *T) error                   { return nil }
func (BaseObserver[T]) ForceDeleting(context.Context, *T) error              { return nil }
func (BaseObserver[T]) ForceDeleted(context.Context, *T) error               { return nil }

// FuncObserver allows registering inline callback functions as an Observer[T].
type FuncObserver[T any] struct {
	OnRetrieved     func(ctx context.Context, model *T) error
	OnCreating      func(ctx context.Context, model *T) error
	OnCreated       func(ctx context.Context, model *T) error
	OnUpdating      func(ctx context.Context, model *T, changes *DirtyChanges) error
	OnUpdated       func(ctx context.Context, model *T, changes *DirtyChanges) error
	OnSaving        func(ctx context.Context, model *T) error
	OnSaved         func(ctx context.Context, model *T) error
	OnDeleting      func(ctx context.Context, model *T) error
	OnDeleted       func(ctx context.Context, model *T) error
	OnRestoring     func(ctx context.Context, model *T) error
	OnRestored      func(ctx context.Context, model *T) error
	OnForceDeleting func(ctx context.Context, model *T) error
	OnForceDeleted  func(ctx context.Context, model *T) error
}

func (f FuncObserver[T]) Retrieved(ctx context.Context, m *T) error {
	if f.OnRetrieved != nil {
		return f.OnRetrieved(ctx, m)
	}
	return nil
}
func (f FuncObserver[T]) Creating(ctx context.Context, m *T) error {
	if f.OnCreating != nil {
		return f.OnCreating(ctx, m)
	}
	return nil
}
func (f FuncObserver[T]) Created(ctx context.Context, m *T) error {
	if f.OnCreated != nil {
		return f.OnCreated(ctx, m)
	}
	return nil
}
func (f FuncObserver[T]) Updating(ctx context.Context, m *T, c *DirtyChanges) error {
	if f.OnUpdating != nil {
		return f.OnUpdating(ctx, m, c)
	}
	return nil
}
func (f FuncObserver[T]) Updated(ctx context.Context, m *T, c *DirtyChanges) error {
	if f.OnUpdated != nil {
		return f.OnUpdated(ctx, m, c)
	}
	return nil
}
func (f FuncObserver[T]) Saving(ctx context.Context, m *T) error {
	if f.OnSaving != nil {
		return f.OnSaving(ctx, m)
	}
	return nil
}
func (f FuncObserver[T]) Saved(ctx context.Context, m *T) error {
	if f.OnSaved != nil {
		return f.OnSaved(ctx, m)
	}
	return nil
}
func (f FuncObserver[T]) Deleting(ctx context.Context, m *T) error {
	if f.OnDeleting != nil {
		return f.OnDeleting(ctx, m)
	}
	return nil
}
func (f FuncObserver[T]) Deleted(ctx context.Context, m *T) error {
	if f.OnDeleted != nil {
		return f.OnDeleted(ctx, m)
	}
	return nil
}
func (f FuncObserver[T]) Restoring(ctx context.Context, m *T) error {
	if f.OnRestoring != nil {
		return f.OnRestoring(ctx, m)
	}
	return nil
}
func (f FuncObserver[T]) Restored(ctx context.Context, m *T) error {
	if f.OnRestored != nil {
		return f.OnRestored(ctx, m)
	}
	return nil
}
func (f FuncObserver[T]) ForceDeleting(ctx context.Context, m *T) error {
	if f.OnForceDeleting != nil {
		return f.OnForceDeleting(ctx, m)
	}
	return nil
}
func (f FuncObserver[T]) ForceDeleted(ctx context.Context, m *T) error {
	if f.OnForceDeleted != nil {
		return f.OnForceDeleted(ctx, m)
	}
	return nil
}

// Observe registers an external Observer[T] on db for model T.
func Observe[T any](db *DB, obs Observer[T]) {
	if db == nil || obs == nil {
		return
	}
	var zero T
	meta, err := inspectModelType(reflect.TypeOf(zero))
	if err != nil || meta == nil {
		return
	}
	db.eloquentMu.Lock()
	defer db.eloquentMu.Unlock()
	if db.modelObservers == nil {
		db.modelObservers = make(map[reflect.Type][]any)
	}
	db.modelObservers[meta.StructType] = append(db.modelObservers[meta.StructType], obs)
}

func (mq *ModelQuery[T]) getObservers() []Observer[T] {
	db := mq.effectiveDB()
	if db == nil || mq.meta == nil {
		return nil
	}
	db.eloquentMu.RLock()
	rawList := db.modelObservers[mq.meta.StructType]
	db.eloquentMu.RUnlock()
	if len(rawList) == 0 {
		return nil
	}
	out := make([]Observer[T], 0, len(rawList))
	for _, item := range rawList {
		if obs, ok := item.(Observer[T]); ok {
			out = append(out, obs)
		}
	}
	return out
}

// ModelEvent represents a transport-ready Eloquent model lifecycle notification
// with automatic `db:"hidden"` field redaction, `Appends()` computed attributes,
// dirty column diffing, and transaction commit awareness.
type ModelEvent struct {
	EventName    string                `json:"event_name"`               // e.g. "eloquent.users.updated"
	Table        string                `json:"table"`                    // e.g. "users"
	Stage        string                `json:"stage"`                    // e.g. "updated"
	ModelID      string                `json:"model_id"`                 // primary key of the model
	TenantID     string                `json:"tenant_id,omitempty"`      // RLS tenant identifier when applicable
	Model        map[string]any        `json:"model"`                    // sanitized via ToMap (db:"hidden" stripped, Appends included)
	DirtyColumns []string              `json:"dirty_columns,omitempty"`  // changed non-hidden column names
	Diff         map[string]DirtyField `json:"diff,omitempty"`           // old/new values for changed non-hidden columns
	Committed    bool                  `json:"committed"`                // true once transaction has durably committed
	Replicated   bool                  `json:"replicated,omitempty"`     // true when applied from a cluster peer WAL/event stream
	OriginNodeID string                `json:"origin_node_id,omitempty"` // cluster node ID that originated the mutation
	TxID         uint64                `json:"tx_id,omitempty"`          // WAL transaction ID
	Timestamp    time.Time             `json:"timestamp"`
}

// ModelEventHandler handles a matching ModelEvent.
type ModelEventHandler func(ctx context.Context, ev ModelEvent)

type modelEventSub struct {
	id                 uint64
	pattern            string
	includeUncommitted bool
	fn                 ModelEventHandler
}

// ModelEventHub is a concurrency-safe pub/sub hub for Eloquent ModelEvents
// supporting wildcard pattern matching (e.g., "eloquent.users.*", "eloquent.*.updated", "*").
type ModelEventHub struct {
	mu     sync.RWMutex
	nextID uint64
	subs   map[uint64]modelEventSub
}

// NewModelEventHub creates an initialized ModelEventHub.
func NewModelEventHub() *ModelEventHub {
	return &ModelEventHub{
		subs: make(map[uint64]modelEventSub),
	}
}

// Subscribe registers a callback for committed post-mutation model events matching pattern
// (e.g. "eloquent.users.*", "eloquent.*.updated", "eloquent.users.created", "*").
// It returns an idempotent unsubscribe function.
func (h *ModelEventHub) Subscribe(pattern string, fn ModelEventHandler) func() {
	return h.subscribeInternal(pattern, false, fn)
}

// SubscribeAll registers a callback for both pre-mutation (uncommitted) and committed
// post-mutation model events matching pattern.
func (h *ModelEventHub) SubscribeAll(pattern string, fn ModelEventHandler) func() {
	return h.subscribeInternal(pattern, true, fn)
}

func (h *ModelEventHub) subscribeInternal(pattern string, includeUncommitted bool, fn ModelEventHandler) func() {
	if h == nil || fn == nil {
		return func() {}
	}
	clean := strings.TrimSpace(pattern)
	if clean == "" {
		clean = "eloquent.*"
	}
	h.mu.Lock()
	h.nextID++
	id := h.nextID
	if h.subs == nil {
		h.subs = make(map[uint64]modelEventSub)
	}
	h.subs[id] = modelEventSub{
		id:                 id,
		pattern:            clean,
		includeUncommitted: includeUncommitted,
		fn:                 fn,
	}
	h.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subs, id)
			h.mu.Unlock()
		})
	}
}

// SubscriberCount returns the number of active subscribers on the hub.
func (h *ModelEventHub) SubscriberCount() int {
	if h == nil {
		return 0
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs)
}

// Publish dispatches ev to all matching subscribers.
func (h *ModelEventHub) Publish(ctx context.Context, ev ModelEvent) {
	if h == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	h.mu.RLock()
	if len(h.subs) == 0 {
		h.mu.RUnlock()
		return
	}
	matched := make([]ModelEventHandler, 0, len(h.subs))
	for _, sub := range h.subs {
		if !ev.Committed && !sub.includeUncommitted {
			continue
		}
		if MatchModelEventPattern(sub.pattern, ev.EventName) {
			matched = append(matched, sub.fn)
		}
	}
	h.mu.RUnlock()

	for _, fn := range matched {
		fn(ctx, ev)
	}
}

// MatchModelEventPattern reports whether eventName (e.g. "eloquent.users.updated")
// matches pattern (e.g. "*", "eloquent.*", "eloquent.users.*", "eloquent.*.updated",
// or comma-separated patterns like "eloquent.users.created,eloquent.users.deleted").
func MatchModelEventPattern(pattern, eventName string) bool {
	eventName = strings.TrimSpace(eventName)
	if eventName == "" {
		return false
	}
	for _, rawPart := range strings.Split(pattern, ",") {
		p := strings.TrimSpace(rawPart)
		if p == "" {
			continue
		}
		if p == "*" || p == "**" || p == eventName {
			return true
		}
		pTokens := strings.Split(p, ".")
		eTokens := strings.Split(eventName, ".")
		if matchModelTokens(pTokens, eTokens) {
			return true
		}
	}
	return false
}

func matchModelTokens(pTokens, eTokens []string) bool {
	for i := 0; i < len(pTokens); i++ {
		pt := pTokens[i]
		if pt == "**" {
			return true
		}
		if i >= len(eTokens) {
			return false
		}
		if pt == "*" {
			// Trailing "*" matches one or more remaining segments (e.g. "eloquent.*" matches "eloquent.users.created")
			if i == len(pTokens)-1 {
				return true
			}
			continue
		}
		if pt != eTokens[i] {
			return false
		}
	}
	return len(pTokens) == len(eTokens)
}

func isPostMutationStage(stage string) bool {
	switch stage {
	case "created", "updated", "saved", "deleted", "restored", "force_deleted":
		return true
	default:
		return false
	}
}

func (mq *ModelQuery[T]) emitLifecycleEvent(ctx context.Context, stage string, model *T, changes *DirtyChanges) {
	db := mq.effectiveDB()
	if db == nil || model == nil {
		return
	}
	sanitizedModel := ToMap(*model)
	modelID := ""
	if mq.meta != nil && mq.meta.PrimaryField != nil {
		rv := reflect.ValueOf(*model)
		if rv.Kind() == reflect.Pointer && !rv.IsNil() {
			rv = rv.Elem()
		}
		if rv.Kind() == reflect.Struct {
			modelID = strings.TrimSpace(fmt.Sprint(rv.FieldByIndex(mq.meta.PrimaryField.Index).Interface()))
		}
	}
	if modelID == "" && sanitizedModel != nil {
		if rawID, ok := sanitizedModel["id"]; ok && rawID != nil {
			modelID = strings.TrimSpace(fmt.Sprint(rawID))
		}
	}

	hiddenCols := make(map[string]bool)
	if mq.meta != nil {
		for _, fm := range mq.meta.Fields {
			if fm.Hidden {
				hiddenCols[fm.Column] = true
			}
		}
	}

	var dirtyCols []string
	var diffMap map[string]DirtyField
	if changes != nil && len(changes.changed) > 0 {
		for _, col := range changes.ChangedColumns() {
			if hiddenCols[col] {
				continue
			}
			dirtyCols = append(dirtyCols, col)
			if diffMap == nil {
				diffMap = make(map[string]DirtyField)
			}
			diffMap[col] = changes.changed[col]
		}
	}

	postMutation := isPostMutationStage(stage)
	tenantID := ""
	if mq.meta != nil && mq.meta.RLSField != nil {
		if sanitizedModel != nil {
			if rawT, ok := sanitizedModel[mq.meta.RLSField.Column]; ok && rawT != nil {
				tenantID = strings.TrimSpace(fmt.Sprint(rawT))
			}
		}
		if tenantID == "" {
			rv := reflect.ValueOf(*model)
			for rv.Kind() == reflect.Pointer && !rv.IsNil() {
				rv = rv.Elem()
			}
			tenantID = extractStructRLSTenant(rv, mq.meta)
		}
		if tenantID == "" {
			tenantID = strings.TrimSpace(mq.tenantID)
		}
		if tenantID == "" {
			tenantID = CurrentTenantID(ctx)
		}
	}
	ev := ModelEvent{
		EventName:    "eloquent." + mq.table + "." + stage,
		Table:        mq.table,
		Stage:        stage,
		ModelID:      modelID,
		TenantID:     tenantID,
		Model:        sanitizedModel,
		DirtyColumns: dirtyCols,
		Diff:         diffMap,
		Committed:    postMutation,
		Timestamp:    time.Now().UTC(),
	}

	publishFn := func(emitCtx context.Context) {
		payload := map[string]any{
			"event_name": ev.EventName,
			"table":      ev.Table,
			"stage":      ev.Stage,
			"model_id":   ev.ModelID,
			"model":      ev.Model,
			"committed":  ev.Committed,
			"timestamp":  ev.Timestamp,
		}
		if ev.TenantID != "" {
			payload["tenant_id"] = ev.TenantID
		}
		if len(ev.DirtyColumns) > 0 {
			payload["dirty_columns"] = ev.DirtyColumns
			payload["diff"] = ev.Diff
		}
		db.emitEvent(emitCtx, ev.EventName, payload)
		db.ModelEvents().Publish(emitCtx, ev)
	}

	// If executing inside an explicit uncommitted transaction, stage any CDC outbox record
	// inside the transaction and defer post-mutation realtime broadcasts + outbox notifications
	// until AfterCommit so rolled-back transactions never leak phantom events or outbox rows.
	activeTx := mq.tx
	if activeTx == nil {
		activeTx = TxFromContext(ctx)
	}
	if postMutation && activeTx != nil && !activeTx.readOnly {
		stagedOutbox, hasOutbox := db.stageOutboxInTx(activeTx, mq.meta, ev)
		activeTx.AfterCommit(func(commitCtx context.Context) {
			ev.Timestamp = time.Now().UTC()
			publishFn(commitCtx)
			if hasOutbox {
				db.Outbox().notifyCommitted(commitCtx, stagedOutbox)
			}
		})
		return
	}
	if postMutation {
		if cfg, ok := db.resolveOutboxConfig(mq.meta, ev.Table, ev.Stage); ok {
			outboxEv := db.buildCDCOutboxEvent(cfg, ev)
			if persisted, err := db.AppendOutboxEvent(ctx, outboxEv); err == nil {
				outboxEv = persisted
			}
			publishFn(ctx)
			db.Outbox().notifyCommitted(ctx, outboxEv)
			return
		}
	}
	publishFn(ctx)
}

func (mq *ModelQuery[T]) fireObserverRetrieved(ctx context.Context, model *T) error {
	for _, obs := range mq.getObservers() {
		if err := obs.Retrieved(ctx, model); err != nil {
			return err
		}
	}
	mq.emitLifecycleEvent(ctx, "retrieved", model, nil)
	return nil
}

func (mq *ModelQuery[T]) fireObserverCreating(ctx context.Context, model *T) error {
	for _, obs := range mq.getObservers() {
		if err := obs.Creating(ctx, model); err != nil {
			return err
		}
	}
	mq.emitLifecycleEvent(ctx, "creating", model, nil)
	return nil
}

func (mq *ModelQuery[T]) fireObserverCreated(ctx context.Context, model *T) error {
	for _, obs := range mq.getObservers() {
		if err := obs.Created(ctx, model); err != nil {
			return err
		}
	}
	mq.emitLifecycleEvent(ctx, "created", model, nil)
	return nil
}

func (mq *ModelQuery[T]) fireObserverUpdating(ctx context.Context, model *T, changes *DirtyChanges) error {
	for _, obs := range mq.getObservers() {
		if err := obs.Updating(ctx, model, changes); err != nil {
			return err
		}
	}
	mq.emitLifecycleEvent(ctx, "updating", model, changes)
	return nil
}

func (mq *ModelQuery[T]) fireObserverUpdated(ctx context.Context, model *T, changes *DirtyChanges) error {
	for _, obs := range mq.getObservers() {
		if err := obs.Updated(ctx, model, changes); err != nil {
			return err
		}
	}
	mq.emitLifecycleEvent(ctx, "updated", model, changes)
	return nil
}

func (mq *ModelQuery[T]) fireObserverSaving(ctx context.Context, model *T) error {
	for _, obs := range mq.getObservers() {
		if err := obs.Saving(ctx, model); err != nil {
			return err
		}
	}
	mq.emitLifecycleEvent(ctx, "saving", model, nil)
	return nil
}

func (mq *ModelQuery[T]) fireObserverSaved(ctx context.Context, model *T) error {
	for _, obs := range mq.getObservers() {
		if err := obs.Saved(ctx, model); err != nil {
			return err
		}
	}
	mq.emitLifecycleEvent(ctx, "saved", model, nil)
	return nil
}

func (mq *ModelQuery[T]) fireObserverDeleting(ctx context.Context, model *T) error {
	for _, obs := range mq.getObservers() {
		if err := obs.Deleting(ctx, model); err != nil {
			return err
		}
	}
	mq.emitLifecycleEvent(ctx, "deleting", model, nil)
	return nil
}

func (mq *ModelQuery[T]) fireObserverDeleted(ctx context.Context, model *T) error {
	for _, obs := range mq.getObservers() {
		if err := obs.Deleted(ctx, model); err != nil {
			return err
		}
	}
	mq.emitLifecycleEvent(ctx, "deleted", model, nil)
	return nil
}

func (mq *ModelQuery[T]) fireObserverRestoring(ctx context.Context, model *T) error {
	for _, obs := range mq.getObservers() {
		if err := obs.Restoring(ctx, model); err != nil {
			return err
		}
	}
	mq.emitLifecycleEvent(ctx, "restoring", model, nil)
	return nil
}

func (mq *ModelQuery[T]) fireObserverRestored(ctx context.Context, model *T) error {
	for _, obs := range mq.getObservers() {
		if err := obs.Restored(ctx, model); err != nil {
			return err
		}
	}
	mq.emitLifecycleEvent(ctx, "restored", model, nil)
	return nil
}

func (mq *ModelQuery[T]) fireObserverForceDeleting(ctx context.Context, model *T) error {
	for _, obs := range mq.getObservers() {
		if err := obs.ForceDeleting(ctx, model); err != nil {
			return err
		}
	}
	mq.emitLifecycleEvent(ctx, "force_deleting", model, nil)
	return nil
}

func (mq *ModelQuery[T]) fireObserverForceDeleted(ctx context.Context, model *T) error {
	for _, obs := range mq.getObservers() {
		if err := obs.ForceDeleted(ctx, model); err != nil {
			return err
		}
	}
	mq.emitLifecycleEvent(ctx, "force_deleted", model, nil)
	return nil
}

// WithoutEvents disables model hooks and registered observers for all operations on this query.
func (mq *ModelQuery[T]) WithoutEvents() *ModelQuery[T] {
	mq = mq.cow()
	mq.withoutEvents = true
	return mq
}

// CreateQuietly inserts model without firing any hooks or observers.
func (mq *ModelQuery[T]) CreateQuietly(ctx context.Context, model *T) error {
	cloned := mq.Clone()
	cloned.withoutEvents = true
	return cloned.Create(ctx, model)
}

// SaveQuietly inserts or updates model without firing any hooks or observers.
func (mq *ModelQuery[T]) SaveQuietly(ctx context.Context, model *T) error {
	cloned := mq.Clone()
	cloned.withoutEvents = true
	return cloned.Save(ctx, model)
}

// UpdateQuietly updates a record by id without firing any hooks or observers.
func (mq *ModelQuery[T]) UpdateQuietly(ctx context.Context, id string, patch map[string]any) (T, error) {
	cloned := mq.Clone()
	cloned.withoutEvents = true
	return cloned.Update(ctx, id, patch)
}

// DeleteQuietly deletes a record by id without firing any hooks or observers.
func (mq *ModelQuery[T]) DeleteQuietly(ctx context.Context, id string) error {
	cloned := mq.Clone()
	cloned.withoutEvents = true
	return cloned.Delete(ctx, id)
}

// ============================================================================
// Pillar 2: Deep Relationships, Polymorphic Relations, WhereHas, WithCount & Pivot
// ============================================================================

// WithConstrained registers an eager-loaded relationship with a custom query constraint.
func (mq *ModelQuery[T]) WithConstrained(relation string, constraint func(qb *QueryBuilder)) *ModelQuery[T] {
	mq = mq.cow()
	clean := strings.TrimSpace(relation)
	if clean == "" {
		return mq
	}
	mq.preloads = append(mq.preloads, clean)
	if constraint != nil {
		if mq.preloadConstraints == nil {
			mq.preloadConstraints = make(map[string]func(*QueryBuilder))
		}
		mq.preloadConstraints[clean] = constraint
		mq.preloadConstraints[strings.ToLower(clean)] = constraint
	}
	return mq
}

// WithCount populates integer fields tagged with count_of=<Relation> without loading full related slices.
func (mq *ModelQuery[T]) WithCount(relations ...string) *ModelQuery[T] {
	mq = mq.cow()
	for _, r := range relations {
		for _, part := range strings.Split(r, ",") {
			if clean := strings.TrimSpace(part); clean != "" {
				mq.withCounts = append(mq.withCounts, clean)
			}
		}
	}
	return mq
}

// WhereHas filters parent models to those having at least one matching related record on relation.
func (mq *ModelQuery[T]) WhereHas(relation string, constraint func(qb *QueryBuilder)) *ModelQuery[T] {
	mq = mq.cow()
	mq.txPredicates = append(mq.txPredicates, func(tx *Tx, parentRec Record) bool {
		return mq.evaluateRelationExistence(tx, parentRec, relation, constraint) > 0
	})
	return mq
}

// OrWhereHas adds an OR filter matching parent models that have at least one matching related record,
// evaluating within the active transaction or snapshot without opening an untracked background transaction.
func (mq *ModelQuery[T]) OrWhereHas(relation string, constraint func(qb *QueryBuilder)) *ModelQuery[T] {
	mq = mq.cow()
	mq.orTxPredicates = append(mq.orTxPredicates, func(tx *Tx, parentRec Record) bool {
		return mq.evaluateRelationExistence(tx, parentRec, relation, constraint) > 0
	})
	return mq
}

// WhereDoesntHave filters parent models to those having zero matching related records on relation.
func (mq *ModelQuery[T]) WhereDoesntHave(relation string, constraint func(qb *QueryBuilder)) *ModelQuery[T] {
	mq = mq.cow()
	mq.txPredicates = append(mq.txPredicates, func(tx *Tx, parentRec Record) bool {
		return mq.evaluateRelationExistence(tx, parentRec, relation, constraint) == 0
	})
	return mq
}

func (mq *ModelQuery[T]) evaluateRelationExistence(tx *Tx, parentRec Record, relation string, constraint func(qb *QueryBuilder)) int {
	if mq.meta == nil {
		return 0
	}
	relField := lookupRelationField(mq.meta, relation)
	if relField == nil {
		return 0
	}
	recs, err := fetchRelatedRecordsForParent(tx, mq.meta, mq.table, parentRec, relField, constraint)
	if err != nil {
		return 0
	}
	return len(recs)
}

func lookupRelationField(meta *modelMeta, name string) *fieldMeta {
	if meta == nil {
		return nil
	}
	if rf, ok := meta.Relations[name]; ok {
		return rf
	}
	if rf, ok := meta.Relations[strings.ToLower(name)]; ok {
		return rf
	}
	return nil
}

func resolveRelationTargetMeta(rel *fieldMeta) (*modelMeta, reflect.Type, bool, bool, error) {
	elemType := rel.FieldType
	isSlice := elemType.Kind() == reflect.Slice
	if isSlice {
		elemType = elemType.Elem()
	}
	isPtr := elemType.Kind() == reflect.Pointer
	targetStructType := elemType
	for targetStructType.Kind() == reflect.Pointer {
		targetStructType = targetStructType.Elem()
	}
	if targetStructType.Kind() != reflect.Struct {
		return nil, targetStructType, isSlice, isPtr, nil
	}
	targetMeta, err := inspectModelType(targetStructType)
	return targetMeta, targetStructType, isSlice, isPtr, err
}

func fetchRelatedRecordsForParent(tx *Tx, parentMeta *modelMeta, parentTable string, parentRec Record, rel *fieldMeta, constraint func(*QueryBuilder)) ([]Record, error) {
	targetMeta, _, _, _, err := resolveRelationTargetMeta(rel)
	if err != nil {
		return nil, err
	}
	targetTable := rel.RelTargetTable
	if targetTable == "" && targetMeta != nil {
		targetTable = targetMeta.TableName
	}

	switch rel.RelKind {
	case relHasMany, relHasOne:
		if !tx.HasTable(targetTable) {
			return nil, nil
		}
		fk := rel.ForeignKey
		if fk == "" {
			fk = singularSnake(parentTable) + "_id"
		}
		ownerKey := rel.OwnerKey
		if ownerKey == "" {
			ownerKey = "id"
		}
		ownerID := parentRec.String(ownerKey)
		if ownerID == "" {
			return nil, nil
		}
		qb := tx.Query(targetTable).WhereEq(fk, ownerID)
		applySoftDeleteFilter(qb, targetMeta)
		applyRLSTargetFilter(tx, qb, targetMeta, parentMeta, parentRec)
		runQueryBuilderConstraint(qb, constraint)
		return qb.All()

	case relBelongsTo:
		if !tx.HasTable(targetTable) {
			return nil, nil
		}
		fk := rel.ForeignKey
		if fk == "" {
			fk = toSnakeCase(rel.StructFieldName) + "_id"
		}
		ownerKey := rel.OwnerKey
		if ownerKey == "" {
			ownerKey = "id"
		}
		fkVal := parentRec.String(fk)
		if fkVal == "" {
			return nil, nil
		}
		qb := tx.Query(targetTable).WhereEq(ownerKey, fkVal)
		applySoftDeleteFilter(qb, targetMeta)
		applyRLSTargetFilter(tx, qb, targetMeta, parentMeta, parentRec)
		runQueryBuilderConstraint(qb, constraint)
		return qb.All()

	case relBelongsToMany:
		pivot, fk, relatedKey := resolvePivotNames(parentTable, targetTable, rel)
		if !tx.HasTable(pivot) || !tx.HasTable(targetTable) {
			return nil, nil
		}
		pID := parentRec.String("id")
		if pID == "" {
			return nil, nil
		}
		pivots, err := tx.Query(pivot).WhereEq(fk, pID).All()
		if err != nil || len(pivots) == 0 {
			return nil, err
		}
		targetIDs := make(map[string]bool, len(pivots))
		for _, pr := range pivots {
			if tid := pr.String(relatedKey); tid != "" {
				targetIDs[tid] = true
			}
		}
		qb := tx.Query(targetTable).Where(func(r Record) bool {
			return targetIDs[r.String("id")]
		})
		applySoftDeleteFilter(qb, targetMeta)
		applyRLSTargetFilter(tx, qb, targetMeta, parentMeta, parentRec)
		runQueryBuilderConstraint(qb, constraint)
		return qb.All()

	case relMorphMany, relMorphOne:
		if !tx.HasTable(targetTable) {
			return nil, nil
		}
		morphPrefix := rel.MorphName
		if morphPrefix == "" {
			morphPrefix = singularSnake(targetTable) + "able"
		}
		typeCol := morphPrefix + "_type"
		idCol := morphPrefix + "_id"
		ownerID := parentRec.String("id")
		if ownerID == "" {
			return nil, nil
		}
		qb := tx.Query(targetTable).WhereEq(idCol, ownerID).Where(func(r Record) bool {
			mt := r.String(typeCol)
			return mt == parentTable || (parentMeta != nil && strings.EqualFold(mt, parentMeta.StructType.Name()))
		})
		applySoftDeleteFilter(qb, targetMeta)
		applyRLSTargetFilter(tx, qb, targetMeta, parentMeta, parentRec)
		runQueryBuilderConstraint(qb, constraint)
		return qb.All()

	case relMorphToMany, relMorphedByMany:
		pivot, typeCol, parentKeyCol, childKeyCol, morphTypeVal, morphAltType := resolveMorphPivotNames(parentMeta, parentTable, targetMeta, targetTable, rel)
		if !tx.HasTable(pivot) || !tx.HasTable(targetTable) {
			return nil, nil
		}
		pID := parentRec.String("id")
		if pID == "" {
			return nil, nil
		}
		pivots, err := tx.Query(pivot).WhereEq(parentKeyCol, pID).Where(func(r Record) bool {
			return matchesMorphType(r.String(typeCol), morphTypeVal, morphAltType)
		}).All()
		if err != nil || len(pivots) == 0 {
			return nil, err
		}
		targetIDs := make(map[string]bool, len(pivots))
		for _, pr := range pivots {
			if tid := pr.String(childKeyCol); tid != "" {
				targetIDs[tid] = true
			}
		}
		qb := tx.Query(targetTable).Where(func(r Record) bool {
			return targetIDs[r.String("id")]
		})
		applySoftDeleteFilter(qb, targetMeta)
		applyRLSTargetFilter(tx, qb, targetMeta, parentMeta, parentRec)
		runQueryBuilderConstraint(qb, constraint)
		return qb.All()

	case relHasManyThrough, relHasOneThrough:
		throughTable := rel.ThroughTable
		if throughTable == "" || !tx.HasTable(throughTable) || !tx.HasTable(targetTable) {
			return nil, nil
		}
		firstKey := rel.ThroughForeignKey
		if firstKey == "" {
			firstKey = singularSnake(parentTable) + "_id"
		}
		secondKey := rel.SecondKey
		if secondKey == "" {
			secondKey = singularSnake(throughTable) + "_id"
		}
		ownerID := parentRec.String("id")
		if ownerID == "" {
			return nil, nil
		}
		midRecs, err := tx.Query(throughTable).WhereEq(firstKey, ownerID).All()
		if err != nil || len(midRecs) == 0 {
			return nil, err
		}
		midIDs := make(map[string]bool, len(midRecs))
		for _, mr := range midRecs {
			if mid := mr.String("id"); mid != "" {
				midIDs[mid] = true
			}
		}
		qb := tx.Query(targetTable).Where(func(r Record) bool {
			return midIDs[r.String(secondKey)]
		})
		applySoftDeleteFilter(qb, targetMeta)
		applyRLSTargetFilter(tx, qb, targetMeta, parentMeta, parentRec)
		runQueryBuilderConstraint(qb, constraint)
		return qb.All()
	}
	return nil, nil
}

func runQueryBuilderConstraint(qb *QueryBuilder, constraint func(*QueryBuilder)) {
	if qb == nil || constraint == nil {
		return
	}
	prev := qb.mutateInPlace
	qb.mutateInPlace = true
	defer func() { qb.mutateInPlace = prev }()
	constraint(qb)
}

func applySoftDeleteFilter(qb *QueryBuilder, meta *modelMeta) {
	if qb == nil {
		return
	}
	if meta != nil && meta.SoftDeleteField != nil {
		sdCol := meta.SoftDeleteField.Column
		prev := qb.mutateInPlace
		qb.mutateInPlace = true
		qb.Where(func(r Record) bool {
			return strings.TrimSpace(r.String(sdCol)) == ""
		})
		qb.mutateInPlace = prev
	}
}

func resolvePivotNames(parentTable, targetTable string, rel *fieldMeta) (pivot, fk, relatedKey string) {
	pivot = rel.PivotTable
	if pivot == "" {
		names := []string{singularSnake(parentTable), singularSnake(targetTable)}
		sort.Strings(names)
		pivot = names[0] + "_" + names[1] + "s"
	}
	fk = rel.ForeignKey
	if fk == "" {
		fk = singularSnake(parentTable) + "_id"
	}
	relatedKey = rel.RelatedKey
	if relatedKey == "" {
		relatedKey = singularSnake(targetTable) + "_id"
	}
	return pivot, fk, relatedKey
}

func matchesMorphType(actual, canonicalTable, structName string) bool {
	clean := strings.TrimSpace(actual)
	if clean == "" {
		return false
	}
	if clean == canonicalTable || strings.EqualFold(clean, canonicalTable) {
		return true
	}
	if structName != "" && strings.EqualFold(clean, structName) {
		return true
	}
	return false
}

func resolveMorphPivotNames(
	parentMeta *modelMeta,
	parentTable string,
	targetMeta *modelMeta,
	targetTable string,
	rel *fieldMeta,
) (pivot, typeCol, parentKeyCol, childKeyCol, morphTypeVal, morphAltType string) {
	morphPrefix := strings.TrimSpace(rel.MorphName)
	if morphPrefix == "" {
		if rel.PivotTable != "" {
			morphPrefix = singularSnake(rel.PivotTable)
		} else if rel.RelKind == relMorphedByMany {
			morphPrefix = singularSnake(parentTable) + "able"
		} else {
			morphPrefix = singularSnake(targetTable) + "able"
		}
	}
	pivot = strings.TrimSpace(rel.PivotTable)
	if pivot == "" {
		pivot = pluralizeSnake(morphPrefix)
	}
	typeCol = morphPrefix + "_type"
	idCol := morphPrefix + "_id"

	if rel.RelKind == relMorphedByMany {
		parentKeyCol = strings.TrimSpace(rel.ForeignKey)
		if parentKeyCol == "" {
			parentKeyCol = strings.TrimSpace(rel.RelatedKey)
		}
		if parentKeyCol == "" {
			parentKeyCol = singularSnake(parentTable) + "_id"
		}
		childKeyCol = idCol
		morphTypeVal = targetTable
		if targetMeta != nil {
			morphAltType = targetMeta.StructType.Name()
		}
		return pivot, typeCol, parentKeyCol, childKeyCol, morphTypeVal, morphAltType
	}

	// Default: relMorphToMany (parent is the morphable entity, target is the tag/category)
	parentKeyCol = idCol
	childKeyCol = strings.TrimSpace(rel.RelatedKey)
	if childKeyCol == "" {
		childKeyCol = strings.TrimSpace(rel.ForeignKey)
	}
	if childKeyCol == "" {
		childKeyCol = singularSnake(targetTable) + "_id"
	}
	morphTypeVal = parentTable
	if parentMeta != nil {
		morphAltType = parentMeta.StructType.Name()
	}
	return pivot, typeCol, parentKeyCol, childKeyCol, morphTypeVal, morphAltType
}

func (mq *ModelQuery[T]) hydrateRelationsCountsAndObservers(ctx context.Context, items []T, recs []Record) error {
	if len(items) == 0 {
		return nil
	}
	if mq.withoutRLS {
		ctx = WithRLSBypass(ctx)
	} else if mq.tenantID != "" && CurrentTenantID(ctx) == "" {
		ctx = WithTenant(ctx, mq.tenantID)
	}
	if len(mq.preloads) > 0 {
		if err := mq.eagerLoadAll(ctx, items, recs); err != nil {
			return err
		}
	}
	if len(mq.withCounts) > 0 && mq.meta != nil {
		if err := mq.runRead(ctx, func(tx *Tx) error {
			for _, relName := range mq.withCounts {
				relField := lookupRelationField(mq.meta, relName)
				if relField == nil {
					return fmt.Errorf("%w: unknown relation %q for WithCount on %s", ErrSchemaViolation, relName, mq.meta.StructType.Name())
				}
				countField := mq.meta.CountFields[relName]
				if countField == nil {
					countField = mq.meta.CountFields[strings.ToLower(relName)]
				}
				var constraint func(*QueryBuilder)
				if mq.preloadConstraints != nil {
					constraint = mq.preloadConstraints[relName]
					if constraint == nil {
						constraint = mq.preloadConstraints[strings.ToLower(relName)]
					}
				}
				for i := range items {
					relatedRecs, err := fetchRelatedRecordsForParent(tx, mq.meta, mq.table, recs[i], relField, constraint)
					if err != nil {
						return err
					}
					if countField != nil {
						rv := reflect.ValueOf(&items[i]).Elem()
						assignReflectedValue(rv.FieldByIndex(countField.Index), len(relatedRecs))
					}
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if !mq.withoutEvents {
		for i := range items {
			if err := mq.fireObserverRetrieved(ctx, &items[i]); err != nil {
				return err
			}
		}
	}
	return nil
}

func eagerLoadPathReflect(
	tx *Tx,
	db *DB,
	parentMeta *modelMeta,
	parentTable string,
	parentVals []reflect.Value,
	parentRecs []Record,
	relPath string,
	constraints map[string]func(*QueryBuilder),
) error {
	if parentMeta == nil || len(parentVals) == 0 || relPath == "" {
		return nil
	}
	parts := strings.SplitN(relPath, ".", 2)
	head := strings.TrimSpace(parts[0])
	tail := ""
	if len(parts) > 1 {
		tail = strings.TrimSpace(parts[1])
	}

	rel := lookupRelationField(parentMeta, head)
	if rel == nil {
		return fmt.Errorf("%w: unknown relation %q on model %s", ErrSchemaViolation, head, parentMeta.StructType.Name())
	}

	var constraint func(*QueryBuilder)
	if constraints != nil {
		constraint = constraints[relPath]
		if constraint == nil {
			constraint = constraints[head]
		}
		if constraint == nil {
			constraint = constraints[strings.ToLower(head)]
		}
	}

	targetMeta, targetStructType, isSlice, isPtr, err := resolveRelationTargetMeta(rel)
	if err != nil {
		return err
	}
	targetTable := rel.RelTargetTable
	if targetTable == "" && targetMeta != nil {
		targetTable = targetMeta.TableName
	}

	var childVals []reflect.Value
	var childRecs []Record

	switch rel.RelKind {
	case relHasMany, relHasOne:
		fk := rel.ForeignKey
		if fk == "" {
			fk = singularSnake(parentTable) + "_id"
		}
		ownerKey := rel.OwnerKey
		if ownerKey == "" {
			ownerKey = "id"
		}
		ownerIDs := make(map[string]bool, len(parentRecs))
		for _, pr := range parentRecs {
			if id := pr.String(ownerKey); id != "" {
				ownerIDs[id] = true
			}
		}
		if len(ownerIDs) == 0 || !tx.HasTable(targetTable) {
			return nil
		}
		qb := tx.Query(targetTable).Where(func(r Record) bool {
			return ownerIDs[r.String(fk)]
		})
		applySoftDeleteFilter(qb, targetMeta)
		applyRLSTargetFilter(tx, qb, targetMeta, parentMeta, parentRecs...)
		runQueryBuilderConstraint(qb, constraint)
		relatedRecs, err := qb.All()
		if err != nil {
			return err
		}
		byOwner := make(map[string][]Record)
		for _, rr := range relatedRecs {
			byOwner[rr.String(fk)] = append(byOwner[rr.String(fk)], rr)
		}
		for i, pv := range parentVals {
			ownerID := parentRecs[i].String(ownerKey)
			matches := byOwner[ownerID]
			fieldVal := pv.FieldByIndex(rel.Index)
			assignHydratedRelationSliceOrItem(fieldVal, matches, targetMeta, targetStructType, isSlice, isPtr, db, &childVals, &childRecs)
		}

	case relBelongsTo:
		fk := rel.ForeignKey
		if fk == "" {
			fk = toSnakeCase(rel.StructFieldName) + "_id"
		}
		ownerKey := rel.OwnerKey
		if ownerKey == "" {
			ownerKey = "id"
		}
		fkValues := make(map[string]bool, len(parentRecs))
		for _, pr := range parentRecs {
			if v := pr.String(fk); v != "" {
				fkValues[v] = true
			}
		}
		if len(fkValues) == 0 || !tx.HasTable(targetTable) {
			return nil
		}
		qb := tx.Query(targetTable).Where(func(r Record) bool {
			return fkValues[r.String(ownerKey)]
		})
		applySoftDeleteFilter(qb, targetMeta)
		applyRLSTargetFilter(tx, qb, targetMeta, parentMeta, parentRecs...)
		runQueryBuilderConstraint(qb, constraint)
		relatedRecs, err := qb.All()
		if err != nil {
			return err
		}
		byKey := make(map[string]Record, len(relatedRecs))
		for _, rr := range relatedRecs {
			byKey[rr.String(ownerKey)] = rr
		}
		for i, pv := range parentVals {
			fkVal := parentRecs[i].String(fk)
			if matchRec, ok := byKey[fkVal]; ok {
				fieldVal := pv.FieldByIndex(rel.Index)
				assignHydratedRelationSliceOrItem(fieldVal, []Record{matchRec}, targetMeta, targetStructType, isSlice, isPtr, db, &childVals, &childRecs)
			}
		}

	case relBelongsToMany:
		pivot, fk, relatedKey := resolvePivotNames(parentTable, targetTable, rel)
		if !tx.HasTable(pivot) || !tx.HasTable(targetTable) {
			return nil
		}
		parentIDs := make(map[string]bool, len(parentRecs))
		for _, pr := range parentRecs {
			parentIDs[pr.String("id")] = true
		}
		pivotRecs, err := tx.Find(pivot, func(r Record) bool {
			return parentIDs[r.String(fk)]
		}, nil, 0)
		if err != nil {
			return err
		}
		targetIDs := make(map[string]bool)
		parentToTargets := make(map[string][]string)
		for _, pRec := range pivotRecs {
			pID := pRec.String(fk)
			tID := pRec.String(relatedKey)
			if pID != "" && tID != "" {
				targetIDs[tID] = true
				parentToTargets[pID] = append(parentToTargets[pID], tID)
			}
		}
		if len(targetIDs) == 0 {
			return nil
		}
		qb := tx.Query(targetTable).Where(func(r Record) bool {
			return targetIDs[r.String("id")]
		})
		applySoftDeleteFilter(qb, targetMeta)
		applyRLSTargetFilter(tx, qb, targetMeta, parentMeta, parentRecs...)
		runQueryBuilderConstraint(qb, constraint)
		relatedRecs, err := qb.All()
		if err != nil {
			return err
		}
		byTargetID := make(map[string]Record, len(relatedRecs))
		for _, rr := range relatedRecs {
			byTargetID[rr.String("id")] = rr
		}
		for i, pv := range parentVals {
			pID := parentRecs[i].String("id")
			var matches []Record
			for _, tID := range parentToTargets[pID] {
				if mr, ok := byTargetID[tID]; ok {
					matches = append(matches, mr)
				}
			}
			fieldVal := pv.FieldByIndex(rel.Index)
			assignHydratedRelationSliceOrItem(fieldVal, matches, targetMeta, targetStructType, isSlice, isPtr, db, &childVals, &childRecs)
		}

	case relMorphMany, relMorphOne:
		if !tx.HasTable(targetTable) {
			return nil
		}
		morphPrefix := rel.MorphName
		if morphPrefix == "" {
			morphPrefix = singularSnake(targetTable) + "able"
		}
		typeCol := morphPrefix + "_type"
		idCol := morphPrefix + "_id"
		ownerIDs := make(map[string]bool, len(parentRecs))
		for _, pr := range parentRecs {
			if id := pr.String("id"); id != "" {
				ownerIDs[id] = true
			}
		}
		if len(ownerIDs) == 0 {
			return nil
		}
		qb := tx.Query(targetTable).Where(func(r Record) bool {
			mt := r.String(typeCol)
			return ownerIDs[r.String(idCol)] && (mt == parentTable || strings.EqualFold(mt, parentMeta.StructType.Name()))
		})
		applySoftDeleteFilter(qb, targetMeta)
		applyRLSTargetFilter(tx, qb, targetMeta, parentMeta, parentRecs...)
		runQueryBuilderConstraint(qb, constraint)
		relatedRecs, err := qb.All()
		if err != nil {
			return err
		}
		byOwner := make(map[string][]Record)
		for _, rr := range relatedRecs {
			byOwner[rr.String(idCol)] = append(byOwner[rr.String(idCol)], rr)
		}
		for i, pv := range parentVals {
			ownerID := parentRecs[i].String("id")
			matches := byOwner[ownerID]
			fieldVal := pv.FieldByIndex(rel.Index)
			assignHydratedRelationSliceOrItem(fieldVal, matches, targetMeta, targetStructType, isSlice, isPtr, db, &childVals, &childRecs)
		}

	case relMorphToMany, relMorphedByMany:
		pivot, typeCol, parentKeyCol, childKeyCol, morphTypeVal, morphAltType := resolveMorphPivotNames(parentMeta, parentTable, targetMeta, targetTable, rel)
		if !tx.HasTable(pivot) || !tx.HasTable(targetTable) {
			return nil
		}
		parentIDs := make(map[string]bool, len(parentRecs))
		for _, pr := range parentRecs {
			parentIDs[pr.String("id")] = true
		}
		pivotRecs, err := tx.Find(pivot, func(r Record) bool {
			return parentIDs[r.String(parentKeyCol)] && matchesMorphType(r.String(typeCol), morphTypeVal, morphAltType)
		}, nil, 0)
		if err != nil {
			return err
		}
		targetIDs := make(map[string]bool)
		parentToTargets := make(map[string][]string)
		for _, pRec := range pivotRecs {
			pID := pRec.String(parentKeyCol)
			tID := pRec.String(childKeyCol)
			if pID != "" && tID != "" {
				targetIDs[tID] = true
				parentToTargets[pID] = append(parentToTargets[pID], tID)
			}
		}
		if len(targetIDs) == 0 {
			return nil
		}
		qb := tx.Query(targetTable).Where(func(r Record) bool {
			return targetIDs[r.String("id")]
		})
		applySoftDeleteFilter(qb, targetMeta)
		applyRLSTargetFilter(tx, qb, targetMeta, parentMeta, parentRecs...)
		runQueryBuilderConstraint(qb, constraint)
		relatedRecs, err := qb.All()
		if err != nil {
			return err
		}
		byTargetID := make(map[string]Record, len(relatedRecs))
		for _, rr := range relatedRecs {
			byTargetID[rr.String("id")] = rr
		}
		for i, pv := range parentVals {
			pID := parentRecs[i].String("id")
			var matches []Record
			for _, tID := range parentToTargets[pID] {
				if mr, ok := byTargetID[tID]; ok {
					matches = append(matches, mr)
				}
			}
			fieldVal := pv.FieldByIndex(rel.Index)
			assignHydratedRelationSliceOrItem(fieldVal, matches, targetMeta, targetStructType, isSlice, isPtr, db, &childVals, &childRecs)
		}

	case relMorphTo:
		morphPrefix := rel.MorphName
		if morphPrefix == "" {
			morphPrefix = toSnakeCase(rel.StructFieldName)
		}
		typeCol := morphPrefix + "_type"
		idCol := morphPrefix + "_id"
		for i, pv := range parentVals {
			mType := strings.TrimSpace(parentRecs[i].String(typeCol))
			mID := strings.TrimSpace(parentRecs[i].String(idCol))
			if mType == "" || mID == "" {
				continue
			}
			resolvedTable := pluralizeSnake(mType)
			if tx.HasTable(mType) {
				resolvedTable = mType
			}
			if !tx.HasTable(resolvedTable) {
				continue
			}
			rec, gerr := tx.Get(resolvedTable, mID)
			if gerr != nil {
				continue
			}
			if parentMeta != nil && parentMeta.RLSField != nil && !IsRLSBypassed(tx.Context()) {
				parentTenant := strings.TrimSpace(parentRecs[i].String(parentMeta.RLSField.Column))
				if parentTenant != "" {
					targetRLSCol := parentMeta.RLSField.Column
					if targetMeta != nil && targetMeta.RLSField != nil {
						targetRLSCol = targetMeta.RLSField.Column
					}
					if recTenant := strings.TrimSpace(rec.String(targetRLSCol)); recTenant != "" && recTenant != parentTenant {
						continue
					}
				}
			}
			fieldVal := pv.FieldByIndex(rel.Index)
			if targetMeta != nil {
				assignHydratedRelationSliceOrItem(fieldVal, []Record{rec}, targetMeta, targetStructType, false, isPtr, db, &childVals, &childRecs)
			} else if fieldVal.CanSet() {
				fieldVal.Set(reflect.ValueOf(rec))
			}
		}

	case relHasManyThrough, relHasOneThrough:
		throughTable := rel.ThroughTable
		if throughTable == "" || !tx.HasTable(throughTable) || !tx.HasTable(targetTable) {
			return nil
		}
		firstKey := rel.ThroughForeignKey
		if firstKey == "" {
			firstKey = singularSnake(parentTable) + "_id"
		}
		secondKey := rel.SecondKey
		if secondKey == "" {
			secondKey = singularSnake(throughTable) + "_id"
		}
		ownerIDs := make(map[string]bool, len(parentRecs))
		for _, pr := range parentRecs {
			if id := pr.String("id"); id != "" {
				ownerIDs[id] = true
			}
		}
		midRecs, err := tx.Query(throughTable).Where(func(r Record) bool {
			return ownerIDs[r.String(firstKey)]
		}).All()
		if err != nil || len(midRecs) == 0 {
			return err
		}
		midToParent := make(map[string]string, len(midRecs))
		midIDs := make(map[string]bool, len(midRecs))
		for _, mr := range midRecs {
			midID := mr.String("id")
			pID := mr.String(firstKey)
			if midID != "" && pID != "" {
				midIDs[midID] = true
				midToParent[midID] = pID
			}
		}
		qb := tx.Query(targetTable).Where(func(r Record) bool {
			return midIDs[r.String(secondKey)]
		})
		applySoftDeleteFilter(qb, targetMeta)
		applyRLSTargetFilter(tx, qb, targetMeta, parentMeta, parentRecs...)
		runQueryBuilderConstraint(qb, constraint)
		farRecs, err := qb.All()
		if err != nil {
			return err
		}
		byParent := make(map[string][]Record)
		for _, fr := range farRecs {
			pID := midToParent[fr.String(secondKey)]
			if pID != "" {
				byParent[pID] = append(byParent[pID], fr)
			}
		}
		for i, pv := range parentVals {
			pID := parentRecs[i].String("id")
			matches := byParent[pID]
			fieldVal := pv.FieldByIndex(rel.Index)
			assignHydratedRelationSliceOrItem(fieldVal, matches, targetMeta, targetStructType, isSlice, isPtr, db, &childVals, &childRecs)
		}
	}

	if tail != "" && targetMeta != nil && len(childVals) > 0 {
		return eagerLoadPathReflect(tx, db, targetMeta, targetTable, childVals, childRecs, tail, constraints)
	}
	return nil
}

func assignHydratedRelationSliceOrItem(
	fieldVal reflect.Value,
	matches []Record,
	targetMeta *modelMeta,
	targetStructType reflect.Type,
	isSlice bool,
	isPtr bool,
	db *DB,
	childVals *[]reflect.Value,
	childRecs *[]Record,
) {
	if targetMeta == nil {
		return
	}
	if isSlice {
		if fieldVal.Len() == len(matches) && len(matches) > 0 {
			for j, mr := range matches {
				elem := fieldVal.Index(j)
				if isPtr {
					*childVals = append(*childVals, elem.Elem())
				} else {
					*childVals = append(*childVals, elem)
				}
				*childRecs = append(*childRecs, mr)
			}
			return
		}
		sliceVal := reflect.MakeSlice(fieldVal.Type(), len(matches), len(matches))
		for j, mr := range matches {
			structVal := recordToStructValueWithDB(mr, targetMeta, db)
			if isPtr {
				ptr := reflect.New(targetStructType)
				ptr.Elem().Set(structVal)
				sliceVal.Index(j).Set(ptr)
				*childVals = append(*childVals, ptr.Elem())
			} else {
				sliceVal.Index(j).Set(structVal)
				*childVals = append(*childVals, sliceVal.Index(j))
			}
			*childRecs = append(*childRecs, mr)
		}
		fieldVal.Set(sliceVal)
		return
	}
	if len(matches) > 0 {
		if isPtr && !fieldVal.IsNil() {
			*childVals = append(*childVals, fieldVal.Elem())
			*childRecs = append(*childRecs, matches[0])
			return
		}
		structVal := recordToStructValueWithDB(matches[0], targetMeta, db)
		if isPtr {
			ptr := reflect.New(targetStructType)
			ptr.Elem().Set(structVal)
			fieldVal.Set(ptr)
			*childVals = append(*childVals, ptr.Elem())
		} else {
			fieldVal.Set(structVal)
			*childVals = append(*childVals, fieldVal)
		}
		*childRecs = append(*childRecs, matches[0])
	}
}

func (mq *ModelQuery[T]) touchParentTimestamps(tx *Tx, childRec Record, now time.Time) error {
	if mq.meta == nil || len(mq.meta.Touches) == 0 {
		return nil
	}
	ts := now.UTC().Format(time.RFC3339Nano)
	for _, touchTarget := range mq.meta.Touches {
		rel := lookupRelationField(mq.meta, touchTarget)
		var targetTable, fk string
		if rel != nil && rel.RelKind == relBelongsTo {
			targetMeta, _, _, _, _ := resolveRelationTargetMeta(rel)
			targetTable = rel.RelTargetTable
			if targetTable == "" && targetMeta != nil {
				targetTable = targetMeta.TableName
			}
			fk = rel.ForeignKey
			if fk == "" {
				fk = toSnakeCase(rel.StructFieldName) + "_id"
			}
		} else {
			targetTable = pluralizeSnake(touchTarget)
			if tx.HasTable(touchTarget) {
				targetTable = touchTarget
			}
			fk = singularSnake(targetTable) + "_id"
		}
		parentID := childRec.String(fk)
		if parentID == "" || !tx.HasTable(targetTable) {
			continue
		}
		_, _ = tx.Update(targetTable, parentID, map[string]any{"updated_at": ts})
	}
	return nil
}

// PivotQuery provides Laravel-style BelongsToMany and Polymorphic MorphToMany / MorphedByMany
// pivot table manipulation (Attach, Detach, Sync, Toggle, UpdateExistingPivot, PivotRecords).
type PivotQuery[T any] struct {
	db           *DB
	tx           *Tx
	meta         *modelMeta
	parentTable  string
	parentID     string
	pivotTable   string
	foreignKey   string
	relatedKey   string
	morphTypeCol string
	morphTypeVal string
	morphAltType string
}

// PivotTx returns a PivotQuery[T] bound to an active transaction tx so all pivot operations
// (Attach, Detach, Sync, Toggle, UpdateExistingPivot, PivotRecords) execute within tx.
func PivotTx[T any](tx *Tx, parentModelOrID any, relation string) *PivotQuery[T] {
	var db *DB
	if tx != nil {
		db = tx.db
	}
	pq := Pivot[T](db, parentModelOrID, relation)
	pq.tx = tx
	return pq
}

// WithTx binds pq to an active transaction tx and returns a copy of pq.
func (pq *PivotQuery[T]) WithTx(tx *Tx) *PivotQuery[T] {
	if pq == nil {
		return nil
	}
	cp := *pq
	cp.tx = tx
	if cp.db == nil && tx != nil {
		cp.db = tx.db
	}
	return &cp
}

func (pq *PivotQuery[T]) runWrite(ctx context.Context, fn func(tx *Tx) error) error {
	if pq.tx != nil {
		return runWithBoundTxContext(pq.tx, ctx, fn)
	}
	return pq.db.WithTx(ctx, fn)
}

func (pq *PivotQuery[T]) runRead(ctx context.Context, fn func(tx *Tx) error) error {
	if pq.tx != nil {
		return runWithBoundTxContext(pq.tx, ctx, fn)
	}
	return pq.db.WithReadTx(ctx, fn)
}

// Pivot returns a PivotQuery[T] for managing a BelongsToMany, MorphToMany, or MorphedByMany relationship on parentModelOrID.
func Pivot[T any](db *DB, parentModelOrID any, relation string) *PivotQuery[T] {
	var zero T
	meta, _ := inspectModelType(reflect.TypeOf(zero))
	parentTable := "records"
	if meta != nil {
		parentTable = meta.TableName
	}

	parentID := extractModelID(parentModelOrID, meta)
	rel := lookupRelationField(meta, relation)
	var pivotTable, fk, relatedKey, morphTypeCol, morphTypeVal, morphAltType string
	if rel != nil {
		targetMeta, _, _, _, _ := resolveRelationTargetMeta(rel)
		targetTable := rel.RelTargetTable
		if targetTable == "" && targetMeta != nil {
			targetTable = targetMeta.TableName
		}
		if rel.RelKind == relMorphToMany || rel.RelKind == relMorphedByMany {
			pivotTable, morphTypeCol, fk, relatedKey, morphTypeVal, morphAltType = resolveMorphPivotNames(meta, parentTable, targetMeta, targetTable, rel)
		} else {
			pivotTable, fk, relatedKey = resolvePivotNames(parentTable, targetTable, rel)
		}
	} else {
		targetTable := pluralizeSnake(relation)
		names := []string{singularSnake(parentTable), singularSnake(targetTable)}
		sort.Strings(names)
		pivotTable = names[0] + "_" + names[1] + "s"
		fk = singularSnake(parentTable) + "_id"
		relatedKey = singularSnake(targetTable) + "_id"
	}

	return &PivotQuery[T]{
		db:           db,
		meta:         meta,
		parentTable:  parentTable,
		parentID:     parentID,
		pivotTable:   pivotTable,
		foreignKey:   fk,
		relatedKey:   relatedKey,
		morphTypeCol: morphTypeCol,
		morphTypeVal: morphTypeVal,
		morphAltType: morphAltType,
	}
}

// MorphToMany is an explicit alias for Pivot[T] on a polymorphic MorphToMany relationship.
func MorphToMany[T any](db *DB, parentModelOrID any, relation string) *PivotQuery[T] {
	return Pivot[T](db, parentModelOrID, relation)
}

// MorphedByMany is an explicit alias for Pivot[T] on an inverse polymorphic MorphedByMany relationship.
func MorphedByMany[T any](db *DB, parentModelOrID any, relation string) *PivotQuery[T] {
	return Pivot[T](db, parentModelOrID, relation)
}

func extractModelID(modelOrID any, meta *modelMeta) string {
	if modelOrID == nil {
		return ""
	}
	if s, ok := modelOrID.(string); ok {
		return strings.TrimSpace(s)
	}
	rv := reflect.ValueOf(modelOrID)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return ""
		}
		rv = rv.Elem()
	}
	if rv.Kind() == reflect.Struct {
		if meta != nil && meta.PrimaryField != nil {
			return strings.TrimSpace(fmt.Sprint(rv.FieldByIndex(meta.PrimaryField.Index).Interface()))
		}
		if f := rv.FieldByName("ID"); f.IsValid() {
			return strings.TrimSpace(fmt.Sprint(f.Interface()))
		}
	}
	return strings.TrimSpace(fmt.Sprint(modelOrID))
}

func (pq *PivotQuery[T]) ensurePivotTable(tx *Tx, extra map[string]any) error {
	if !tx.HasTable(pq.pivotTable) {
		cols := []ColumnDef{
			{Name: pq.foreignKey, Required: true, Index: true},
			{Name: pq.relatedKey, Required: true, Index: true},
			{Name: "created_at"},
			{Name: "updated_at"},
		}
		if pq.morphTypeCol != "" {
			cols = append(cols, ColumnDef{Name: pq.morphTypeCol, Required: true, Index: true})
		}
		for k := range extra {
			if k != "id" && k != pq.foreignKey && k != pq.relatedKey && k != pq.morphTypeCol && k != "created_at" && k != "updated_at" {
				cols = append(cols, ColumnDef{Name: k})
			}
		}
		return tx.CreateTable(TableSchema{Name: pq.pivotTable, Columns: cols})
	}
	if pq.morphTypeCol != "" {
		_ = tx.AlterTableAddColumn(pq.pivotTable, ColumnDef{Name: pq.morphTypeCol, Index: true})
	}
	for k := range extra {
		if k != "id" {
			_ = tx.AlterTableAddColumn(pq.pivotTable, ColumnDef{Name: k})
		}
	}
	return nil
}

func (pq *PivotQuery[T]) matchingPivotRows(tx *Tx) ([]Record, error) {
	qb := tx.Query(pq.pivotTable).WhereEq(pq.foreignKey, pq.parentID)
	if pq.morphTypeCol != "" {
		qb = qb.Where(func(r Record) bool {
			return matchesMorphType(r.String(pq.morphTypeCol), pq.morphTypeVal, pq.morphAltType)
		})
	}
	return qb.All()
}

func (pq *PivotQuery[T]) notifyPivotCommitted(ctx context.Context, tx *Tx, stage string) {
	if pq == nil || pq.db == nil || tx == nil {
		return
	}
	pivotTable := pq.pivotTable
	parentTable := pq.parentTable
	parentID := pq.parentID
	db := pq.db
	tx.AfterCommit(func(commitCtx context.Context) {
		now := time.Now().UTC()
		db.ModelEvents().Publish(commitCtx, ModelEvent{
			EventName: "eloquent." + pivotTable + "." + stage,
			Table:     pivotTable,
			Stage:     stage,
			ModelID:   parentID,
			Committed: true,
			Timestamp: now,
		})
		if parentTable != "" && parentTable != pivotTable {
			db.ModelEvents().Publish(commitCtx, ModelEvent{
				EventName: "eloquent." + parentTable + ".updated",
				Table:     parentTable,
				Stage:     "updated",
				ModelID:   parentID,
				Committed: true,
				Timestamp: now,
			})
		}
	})
}

// Attach inserts pivot rows linking parentID to relatedIDs (with optional extra pivot attributes).
func (pq *PivotQuery[T]) Attach(ctx context.Context, relatedIDs []string, extra ...map[string]any) error {
	var extraAttrs map[string]any
	if len(extra) > 0 {
		extraAttrs = extra[0]
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return pq.runWrite(ctx, func(tx *Tx) error {
		if err := pq.ensurePivotTable(tx, extraAttrs); err != nil {
			return err
		}
		existing, err := pq.matchingPivotRows(tx)
		if err != nil {
			return err
		}
		byRel := make(map[string]Record, len(existing))
		for _, r := range existing {
			byRel[r.String(pq.relatedKey)] = r
		}
		changed := false
		for _, rid := range relatedIDs {
			rid = strings.TrimSpace(rid)
			if rid == "" {
				continue
			}
			if cur, exists := byRel[rid]; exists {
				if len(extraAttrs) > 0 {
					patch := make(map[string]any, len(extraAttrs)+1)
					for k, v := range extraAttrs {
						patch[k] = v
					}
					patch["updated_at"] = now
					if _, err := tx.Update(pq.pivotTable, cur.String("id"), patch); err != nil {
						return err
					}
					changed = true
				}
				continue
			}
			rec := Record{
				"id":          newModelID("piv"),
				pq.foreignKey: pq.parentID,
				pq.relatedKey: rid,
				"created_at":  now,
				"updated_at":  now,
			}
			if pq.morphTypeCol != "" {
				rec[pq.morphTypeCol] = pq.morphTypeVal
			}
			for k, v := range extraAttrs {
				rec[k] = v
			}
			if _, err := tx.Insert(pq.pivotTable, rec); err != nil {
				return err
			}
			changed = true
		}
		if changed {
			pq.notifyPivotCommitted(ctx, tx, "attached")
		}
		return nil
	})
}

// Detach removes pivot links for relatedIDs (or all links for parentID if relatedIDs is empty).
func (pq *PivotQuery[T]) Detach(ctx context.Context, relatedIDs ...string) (int, error) {
	targetSet := make(map[string]bool, len(relatedIDs))
	for _, id := range relatedIDs {
		if clean := strings.TrimSpace(id); clean != "" {
			targetSet[clean] = true
		}
	}
	removed := 0
	err := pq.runWrite(ctx, func(tx *Tx) error {
		if !tx.HasTable(pq.pivotTable) {
			return nil
		}
		rows, err := pq.matchingPivotRows(tx)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if len(targetSet) == 0 || targetSet[r.String(pq.relatedKey)] {
				if err := tx.Delete(pq.pivotTable, r.String("id")); err != nil {
					return err
				}
				removed++
			}
		}
		if removed > 0 {
			pq.notifyPivotCommitted(ctx, tx, "detached")
		}
		return nil
	})
	return removed, err
}

// SyncResult summarizes the changes applied by a BelongsToMany or MorphToMany Sync or Toggle operation.
type SyncResult struct {
	Attached []string `json:"attached"`
	Detached []string `json:"detached"`
	Updated  []string `json:"updated"`
}

// Sync ensures only the specified relatedIDs remain attached to parentID, returning attached/detached IDs.
func (pq *PivotQuery[T]) Sync(ctx context.Context, relatedIDs []string, extra ...map[string]any) (SyncResult, error) {
	var extraAttrs map[string]any
	if len(extra) > 0 {
		extraAttrs = extra[0]
	}
	desired := make(map[string]bool, len(relatedIDs))
	var orderedDesired []string
	for _, id := range relatedIDs {
		clean := strings.TrimSpace(id)
		if clean != "" && !desired[clean] {
			desired[clean] = true
			orderedDesired = append(orderedDesired, clean)
		}
	}

	var res SyncResult
	now := time.Now().UTC().Format(time.RFC3339Nano)
	err := pq.runWrite(ctx, func(tx *Tx) error {
		if err := pq.ensurePivotTable(tx, extraAttrs); err != nil {
			return err
		}
		existing, err := pq.matchingPivotRows(tx)
		if err != nil {
			return err
		}
		currentMap := make(map[string]Record, len(existing))
		for _, r := range existing {
			relID := r.String(pq.relatedKey)
			currentMap[relID] = r
			if !desired[relID] {
				if err := tx.Delete(pq.pivotTable, r.String("id")); err != nil {
					return err
				}
				res.Detached = append(res.Detached, relID)
			}
		}
		for _, relID := range orderedDesired {
			if curRec, ok := currentMap[relID]; ok {
				if len(extraAttrs) > 0 {
					patch := make(map[string]any, len(extraAttrs)+1)
					for k, v := range extraAttrs {
						patch[k] = v
					}
					patch["updated_at"] = now
					if _, err := tx.Update(pq.pivotTable, curRec.String("id"), patch); err != nil {
						return err
					}
					res.Updated = append(res.Updated, relID)
				}
				continue
			}
			rec := Record{
				"id":          newModelID("piv"),
				pq.foreignKey: pq.parentID,
				pq.relatedKey: relID,
				"created_at":  now,
				"updated_at":  now,
			}
			if pq.morphTypeCol != "" {
				rec[pq.morphTypeCol] = pq.morphTypeVal
			}
			for k, v := range extraAttrs {
				rec[k] = v
			}
			if _, err := tx.Insert(pq.pivotTable, rec); err != nil {
				return err
			}
			res.Attached = append(res.Attached, relID)
		}
		if len(res.Attached) > 0 || len(res.Detached) > 0 || len(res.Updated) > 0 {
			pq.notifyPivotCommitted(ctx, tx, "synced")
		}
		return nil
	})
	return res, err
}

// Toggle attaches any relatedIDs not currently attached and detaches any that are already attached.
func (pq *PivotQuery[T]) Toggle(ctx context.Context, relatedIDs []string, extra ...map[string]any) (SyncResult, error) {
	var extraAttrs map[string]any
	if len(extra) > 0 {
		extraAttrs = extra[0]
	}
	var res SyncResult
	now := time.Now().UTC().Format(time.RFC3339Nano)
	err := pq.runWrite(ctx, func(tx *Tx) error {
		if err := pq.ensurePivotTable(tx, extraAttrs); err != nil {
			return err
		}
		existing, err := pq.matchingPivotRows(tx)
		if err != nil {
			return err
		}
		currentMap := make(map[string]Record, len(existing))
		for _, r := range existing {
			currentMap[r.String(pq.relatedKey)] = r
		}
		for _, relID := range relatedIDs {
			relID = strings.TrimSpace(relID)
			if relID == "" {
				continue
			}
			if curRec, exists := currentMap[relID]; exists {
				if err := tx.Delete(pq.pivotTable, curRec.String("id")); err != nil {
					return err
				}
				res.Detached = append(res.Detached, relID)
			} else {
				rec := Record{
					"id":          newModelID("piv"),
					pq.foreignKey: pq.parentID,
					pq.relatedKey: relID,
					"created_at":  now,
					"updated_at":  now,
				}
				if pq.morphTypeCol != "" {
					rec[pq.morphTypeCol] = pq.morphTypeVal
				}
				for k, v := range extraAttrs {
					rec[k] = v
				}
				if _, err := tx.Insert(pq.pivotTable, rec); err != nil {
					return err
				}
				res.Attached = append(res.Attached, relID)
			}
		}
		if len(res.Attached) > 0 || len(res.Detached) > 0 {
			pq.notifyPivotCommitted(ctx, tx, "toggled")
		}
		return nil
	})
	return res, err
}

// UpdateExistingPivot updates extra columns on an existing pivot row between parentID and relatedID.
func (pq *PivotQuery[T]) UpdateExistingPivot(ctx context.Context, relatedID string, attrs map[string]any) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return pq.runWrite(ctx, func(tx *Tx) error {
		if err := pq.ensurePivotTable(tx, attrs); err != nil {
			return err
		}
		existing, err := pq.matchingPivotRows(tx)
		if err != nil {
			return err
		}
		cleanRel := strings.TrimSpace(relatedID)
		var targetRow Record
		for _, r := range existing {
			if r.String(pq.relatedKey) == cleanRel {
				targetRow = r
				break
			}
		}
		if targetRow == nil {
			return ErrNotFound
		}
		patch := make(map[string]any, len(attrs)+1)
		for k, v := range attrs {
			patch[k] = v
		}
		patch["updated_at"] = now
		if _, err := tx.Update(pq.pivotTable, targetRow.String("id"), patch); err != nil {
			return err
		}
		pq.notifyPivotCommitted(ctx, tx, "updated")
		return nil
	})
}

// PivotRecords returns all raw pivot table rows for parentID (filtered by morph type when polymorphic).
func (pq *PivotQuery[T]) PivotRecords(ctx context.Context) ([]Record, error) {
	var out []Record
	err := pq.runRead(ctx, func(tx *Tx) error {
		if !tx.HasTable(pq.pivotTable) {
			return nil
		}
		var qerr error
		out, qerr = pq.matchingPivotRows(tx)
		return qerr
	})
	return out, err
}

// ============================================================================
// Pillar 3: Full Eloquent Query Builder, Global Scopes, Aggregates & Cursor Pagination
// ============================================================================

// RegisterGlobalScope registers a named ModelScope[T] that is automatically applied to all queries for model T.
func RegisterGlobalScope[T any](db *DB, name string, scope ModelScope[T]) {
	if db == nil || scope == nil {
		return
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "default"
	}
	var zero T
	meta, err := inspectModelType(reflect.TypeOf(zero))
	if err != nil || meta == nil {
		return
	}
	db.eloquentMu.Lock()
	defer db.eloquentMu.Unlock()
	if db.globalScopes == nil {
		db.globalScopes = make(map[reflect.Type]map[string]any)
		db.globalScopeOrder = make(map[reflect.Type][]string)
	}
	if db.globalScopes[meta.StructType] == nil {
		db.globalScopes[meta.StructType] = make(map[string]any)
	}
	if _, exists := db.globalScopes[meta.StructType][cleanName]; !exists {
		db.globalScopeOrder[meta.StructType] = append(db.globalScopeOrder[meta.StructType], cleanName)
	}
	db.globalScopes[meta.StructType][cleanName] = scope
}

// WithoutGlobalScopes disables all registered global scopes (or the specific named scopes) on this query.
func (mq *ModelQuery[T]) WithoutGlobalScopes(names ...string) *ModelQuery[T] {
	mq = mq.cow()
	if len(names) == 0 {
		mq.withoutGlobalScopes = true
		return mq
	}
	if mq.excludedScopes == nil {
		mq.excludedScopes = make(map[string]bool, len(names))
	}
	for _, n := range names {
		if clean := strings.TrimSpace(n); clean != "" {
			mq.excludedScopes[clean] = true
		}
	}
	return mq
}

func (mq *ModelQuery[T]) withRegisteredGlobalScopes() *ModelQuery[T] {
	if mq == nil || mq.appliedGlobalScopes || mq.withoutGlobalScopes || mq.meta == nil {
		return mq
	}
	db := mq.effectiveDB()
	if db == nil {
		return mq
	}
	db.eloquentMu.RLock()
	order := append([]string(nil), db.globalScopeOrder[mq.meta.StructType]...)
	scopeMap := db.globalScopes[mq.meta.StructType]
	var toApply []ModelScope[T]
	for _, name := range order {
		if mq.excludedScopes != nil && mq.excludedScopes[name] {
			continue
		}
		if raw, ok := scopeMap[name]; ok {
			if fn, ok := raw.(ModelScope[T]); ok {
				toApply = append(toApply, fn)
			}
		}
	}
	db.eloquentMu.RUnlock()

	scoped := mq.Clone()
	scoped.appliedGlobalScopes = true
	for _, fn := range toApply {
		if fn != nil {
			scoped.mutateInPlace = true
			next := fn(scoped)
			scoped.mutateInPlace = false
			if next != nil {
				scoped = next
				scoped.appliedGlobalScopes = true
				scoped.mutateInPlace = false
			}
		}
	}
	return scoped
}

// OrWhere adds a disjunctive (OR) comparison filter to the query.
func (mq *ModelQuery[T]) OrWhere(column, operator string, value any) *ModelQuery[T] {
	mq = mq.cow()
	op := strings.ToUpper(strings.TrimSpace(operator))
	if blindCol, ok := mq.resolveBlindIndexColumn(column); ok {
		isRLS := mq.meta != nil && mq.meta.RLSField != nil
		switch op {
		case "=", "==", "IN":
			if isRLS {
				mq.orPredicates = append(mq.orPredicates, func(r Record) bool {
					set := mq.recordBlindCandidateSet(r, blindCol, value)
					return set[r.String(blindCol)]
				})
				return mq
			}
			set := mq.blindCandidateSetForValues(blindCol, value)
			mq.orPredicates = append(mq.orPredicates, func(r Record) bool {
				return set[r.String(blindCol)]
			})
			return mq
		case "!=", "<>", "NOT IN":
			if isRLS {
				mq.orPredicates = append(mq.orPredicates, func(r Record) bool {
					set := mq.recordBlindCandidateSet(r, blindCol, value)
					return !set[r.String(blindCol)]
				})
				return mq
			}
			set := mq.blindCandidateSetForValues(blindCol, value)
			mq.orPredicates = append(mq.orPredicates, func(r Record) bool {
				return !set[r.String(blindCol)]
			})
			return mq
		}
	}
	mq.orPredicates = append(mq.orPredicates, func(r Record) bool {
		return evaluateComparison(r[column], op, value)
	})
	return mq
}

// WhereGroup adds a nested parenthesized AND group of conditions to the query.
func (mq *ModelQuery[T]) WhereGroup(fn func(q *ModelQuery[T])) *ModelQuery[T] {
	if fn == nil {
		return mq
	}
	mq = mq.cow()
	sub := &ModelQuery[T]{
		meta:          mq.meta,
		table:         mq.table,
		db:            mq.db,
		tx:            mq.tx,
		tenantID:      mq.tenantID,
		withoutRLS:    mq.withoutRLS,
		mutateInPlace: true,
	}
	fn(sub)
	sub.mutateInPlace = false
	mq.txPredicates = append(mq.txPredicates, func(tx *Tx, r Record) bool {
		if sub.recordMatchesBase(tx, r) {
			return true
		}
		for _, orPred := range sub.orPredicates {
			if orPred(r) {
				return true
			}
		}
		return false
	})
	return mq
}

// OrWhereGroup adds a nested parenthesized OR group of conditions to the query.
func (mq *ModelQuery[T]) OrWhereGroup(fn func(q *ModelQuery[T])) *ModelQuery[T] {
	if fn == nil {
		return mq
	}
	mq = mq.cow()
	sub := &ModelQuery[T]{
		meta:          mq.meta,
		table:         mq.table,
		db:            mq.db,
		tx:            mq.tx,
		tenantID:      mq.tenantID,
		withoutRLS:    mq.withoutRLS,
		mutateInPlace: true,
	}
	fn(sub)
	sub.mutateInPlace = false
	mq.orPredicates = append(mq.orPredicates, func(r Record) bool {
		for _, eq := range sub.eqFilters {
			if eq.blindCol != "" {
				set := sub.recordBlindCandidateSet(r, eq.blindCol, eq.plainVal)
				if !set[r.String(eq.blindCol)] {
					return false
				}
				continue
			}
			if r.String(eq.column) != eq.value {
				return false
			}
		}
		for _, pred := range sub.predicates {
			if !pred(r) {
				return false
			}
		}
		return true
	})
	return mq
}

// WhereBetween filters records where column is inclusively between minVal and maxVal.
func (mq *ModelQuery[T]) WhereBetween(column string, minVal, maxVal any) *ModelQuery[T] {
	mq = mq.cow()
	mq.predicates = append(mq.predicates, func(r Record) bool {
		return evaluateComparison(r[column], ">=", minVal) && evaluateComparison(r[column], "<=", maxVal)
	})
	return mq
}

// WhereNotBetween filters records where column is outside [minVal, maxVal].
func (mq *ModelQuery[T]) WhereNotBetween(column string, minVal, maxVal any) *ModelQuery[T] {
	mq = mq.cow()
	mq.predicates = append(mq.predicates, func(r Record) bool {
		return evaluateComparison(r[column], "<", minVal) || evaluateComparison(r[column], ">", maxVal)
	})
	return mq
}

// WhereNull filters records where column is explicit nil (NULL).
func (mq *ModelQuery[T]) WhereNull(column string) *ModelQuery[T] {
	return mq.Where(column, "IS NULL", nil)
}

// WhereNotNull filters records where column is non-nil (including empty string "").
func (mq *ModelQuery[T]) WhereNotNull(column string) *ModelQuery[T] {
	return mq.Where(column, "IS NOT NULL", nil)
}

// OrWhereNull adds an OR filter matching records where column is explicit nil (NULL).
func (mq *ModelQuery[T]) OrWhereNull(column string) *ModelQuery[T] {
	return mq.OrWhere(column, "IS NULL", nil)
}

// OrWhereNotNull adds an OR filter matching records where column is non-nil.
func (mq *ModelQuery[T]) OrWhereNotNull(column string) *ModelQuery[T] {
	return mq.OrWhere(column, "IS NOT NULL", nil)
}

// WhereNotIn filters records where column's value is not in values.
func (mq *ModelQuery[T]) WhereNotIn(column string, values ...any) *ModelQuery[T] {
	mq = mq.cow()
	if blindCol, ok := mq.resolveBlindIndexColumn(column); ok {
		if mq.meta != nil && mq.meta.RLSField != nil {
			cpVals := append([]any{}, values...)
			mq.predicates = append(mq.predicates, func(r Record) bool {
				set := mq.recordBlindCandidateSet(r, blindCol, cpVals...)
				return !set[r.String(blindCol)]
			})
			return mq
		}
		set := mq.blindCandidateSetForValues(blindCol, values...)
		mq.predicates = append(mq.predicates, func(r Record) bool {
			return !set[r.String(blindCol)]
		})
		return mq
	}
	set := make(map[string]bool, len(values))
	for _, v := range values {
		set[fmt.Sprint(v)] = true
	}
	mq.predicates = append(mq.predicates, func(r Record) bool {
		return !set[r.String(column)]
	})
	return mq
}

// WhereDate filters records where the YYYY-MM-DD date prefix of column equals yyyyMMDD.
func (mq *ModelQuery[T]) WhereDate(column, yyyyMMDD string) *ModelQuery[T] {
	mq = mq.cow()
	want := strings.TrimSpace(yyyyMMDD)
	mq.predicates = append(mq.predicates, func(r Record) bool {
		val := strings.TrimSpace(r.String(column))
		return len(val) >= 10 && val[:10] == want
	})
	return mq
}

// Latest orders results descending by column (defaulting to "created_at").
func (mq *ModelQuery[T]) Latest(column ...string) *ModelQuery[T] {
	col := "created_at"
	if len(column) > 0 && strings.TrimSpace(column[0]) != "" {
		col = strings.TrimSpace(column[0])
	}
	return mq.OrderBy(col, true)
}

// Oldest orders results ascending by column (defaulting to "created_at").
func (mq *ModelQuery[T]) Oldest(column ...string) *ModelQuery[T] {
	col := "created_at"
	if len(column) > 0 && strings.TrimSpace(column[0]) != "" {
		col = strings.TrimSpace(column[0])
	}
	return mq.OrderBy(col, false)
}

// When conditionally applies fn to a cloned query only when condition is true.
func (mq *ModelQuery[T]) When(condition bool, fn func(q *ModelQuery[T]) *ModelQuery[T]) *ModelQuery[T] {
	if condition && fn != nil {
		if next := fn(mq.cow()); next != nil {
			return next
		}
	}
	return mq.cow()
}

// Unless conditionally applies fn to a cloned query only when condition is false.
func (mq *ModelQuery[T]) Unless(condition bool, fn func(q *ModelQuery[T]) *ModelQuery[T]) *ModelQuery[T] {
	if !condition && fn != nil {
		if next := fn(mq.cow()); next != nil {
			return next
		}
	}
	return mq.cow()
}

// FindOrFail retrieves a model by primary key id or returns a descriptive ErrNotFound error.
func (mq *ModelQuery[T]) FindOrFail(ctx context.Context, id string) (T, error) {
	item, err := mq.Find(ctx, id)
	if err != nil {
		var zero T
		return zero, fmt.Errorf("%w: model %s [%s] not found", err, mq.table, id)
	}
	return item, nil
}

// FirstOrFail returns the first matching model or a descriptive ErrNotFound error.
func (mq *ModelQuery[T]) FirstOrFail(ctx context.Context) (T, error) {
	item, err := mq.First(ctx)
	if err != nil {
		var zero T
		return zero, fmt.Errorf("%w: no matching %s record found", err, mq.table)
	}
	return item, nil
}

// FirstOrNew finds the first model matching searchAttrs or returns an unpersisted model merged with defaults.
func (mq *ModelQuery[T]) FirstOrNew(ctx context.Context, searchAttrs map[string]any, defaults ...map[string]any) (T, bool, error) {
	q := Model[T](mq.effectiveDB()).Table(mq.table)
	q.tx = mq.tx
	q.tenantID = mq.tenantID
	q.withoutRLS = mq.withoutRLS
	for k, v := range searchAttrs {
		q = q.WhereEq(k, v)
	}
	existing, err := q.First(ctx)
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, ErrNotFound) {
		var zero T
		return zero, false, err
	}
	merged := make(Record, len(searchAttrs)+2)
	for k, v := range searchAttrs {
		merged[k] = v
	}
	if len(defaults) > 0 {
		for k, v := range defaults[0] {
			merged[k] = v
		}
	}
	if tenantID, rlsCol, _, rerr := mq.resolveRLSTenant(ctx); rerr == nil && rlsCol != "" && tenantID != "" {
		if strings.TrimSpace(merged.String(rlsCol)) == "" {
			merged[rlsCol] = tenantID
		}
	}
	inst := recordToStructValueWithDB(merged, mq.meta, mq.effectiveDB()).Interface().(T)
	return inst, true, nil
}

// FirstOrCreate finds the first model matching searchAttrs or creates and persists a new one with defaults.
func (mq *ModelQuery[T]) FirstOrCreate(ctx context.Context, searchAttrs map[string]any, defaults ...map[string]any) (T, bool, error) {
	inst, created, err := mq.FirstOrNew(ctx, searchAttrs, defaults...)
	if err != nil || !created {
		return inst, false, err
	}
	if err := mq.Create(ctx, &inst); err != nil {
		var zero T
		return zero, false, err
	}
	return inst, true, nil
}

// UpdateOrCreate finds a model matching searchAttrs and updates it with values, or creates a new model if none exists.
func (mq *ModelQuery[T]) UpdateOrCreate(ctx context.Context, searchAttrs map[string]any, values map[string]any) (T, bool, error) {
	q := Model[T](mq.effectiveDB()).Table(mq.table)
	q.tx = mq.tx
	q.tenantID = mq.tenantID
	q.withoutRLS = mq.withoutRLS
	for k, v := range searchAttrs {
		q = q.WhereEq(k, v)
	}
	existing, err := q.First(ctx)
	if err == nil {
		id := extractModelID(existing, mq.meta)
		updated, uerr := mq.Update(ctx, id, values)
		return updated, false, uerr
	}
	if !errors.Is(err, ErrNotFound) {
		var zero T
		return zero, false, err
	}
	merged := make(Record, len(searchAttrs)+len(values)+2)
	for k, v := range searchAttrs {
		merged[k] = v
	}
	for k, v := range values {
		merged[k] = v
	}
	if tenantID, rlsCol, _, rerr := mq.resolveRLSTenant(ctx); rerr == nil && rlsCol != "" && tenantID != "" {
		if strings.TrimSpace(merged.String(rlsCol)) == "" {
			merged[rlsCol] = tenantID
		}
	}
	inst := recordToStructValueWithDB(merged, mq.meta, mq.effectiveDB()).Interface().(T)
	if err := mq.Create(ctx, &inst); err != nil {
		var zero T
		return zero, false, err
	}
	return inst, true, nil
}

// Increment atomically adds delta (default 1) to column on the record identified by id.
func (mq *ModelQuery[T]) Increment(ctx context.Context, id, column string, delta ...int) (T, error) {
	var zero T
	tenantID, rlsCol, enforced, rerr := mq.resolveRLSTenant(ctx)
	if rerr != nil {
		return zero, rerr
	}
	step := 1
	if len(delta) > 0 {
		step = delta[0]
	}
	var curVal int
	if err := mq.runRead(ctx, func(tx *Tx) error {
		r, err := tx.Get(mq.table, id)
		if err != nil {
			return err
		}
		if rlsCol != "" && (enforced || tenantID != "") && strings.TrimSpace(r.String(rlsCol)) != tenantID {
			return fmt.Errorf("%w: cannot increment record %q belonging to tenant %q from tenant context %q", ErrCrossTenantAccess, id, r.String(rlsCol), tenantID)
		}
		curVal = r.Int(column)
		return nil
	}); err != nil {
		return zero, err
	}
	return mq.Update(ctx, id, map[string]any{column: curVal + step})
}

// Decrement atomically subtracts delta (default 1) from column on the record identified by id.
func (mq *ModelQuery[T]) Decrement(ctx context.Context, id, column string, delta ...int) (T, error) {
	step := 1
	if len(delta) > 0 {
		step = delta[0]
	}
	return mq.Increment(ctx, id, column, -step)
}

// Exists reports whether at least one record matches the query.
func (mq *ModelQuery[T]) Exists(ctx context.Context) (bool, error) {
	c, err := mq.Count(ctx)
	return c > 0, err
}

// DoesntExist reports whether zero records match the query.
func (mq *ModelQuery[T]) DoesntExist(ctx context.Context) (bool, error) {
	c, err := mq.Count(ctx)
	return c == 0, err
}

// Sum computes the numeric sum of column across all matching records.
func (mq *ModelQuery[T]) Sum(ctx context.Context, column string) (float64, error) {
	var sum float64
	err := mq.runRead(ctx, func(tx *Tx) error {
		recs, err := mq.matchingRecords(tx)
		if err != nil {
			return err
		}
		for _, r := range recs {
			if f, err := strconv.ParseFloat(strings.TrimSpace(r.String(column)), 64); err == nil {
				sum += f
			}
		}
		return nil
	})
	return sum, err
}

// Avg computes the arithmetic mean of column across all matching records.
func (mq *ModelQuery[T]) Avg(ctx context.Context, column string) (float64, error) {
	var sum float64
	var count int
	err := mq.runRead(ctx, func(tx *Tx) error {
		recs, err := mq.matchingRecords(tx)
		if err != nil {
			return err
		}
		for _, r := range recs {
			if f, err := strconv.ParseFloat(strings.TrimSpace(r.String(column)), 64); err == nil {
				sum += f
				count++
			}
		}
		return nil
	})
	if err != nil || count == 0 {
		return 0, err
	}
	return sum / float64(count), nil
}

// Min returns the minimum numeric value of column across all matching records.
func (mq *ModelQuery[T]) Min(ctx context.Context, column string) (float64, error) {
	minVal := math.Inf(1)
	found := false
	err := mq.runRead(ctx, func(tx *Tx) error {
		recs, err := mq.matchingRecords(tx)
		if err != nil {
			return err
		}
		for _, r := range recs {
			if f, err := strconv.ParseFloat(strings.TrimSpace(r.String(column)), 64); err == nil {
				if !found || f < minVal {
					minVal = f
					found = true
				}
			}
		}
		return nil
	})
	if !found {
		return 0, err
	}
	return minVal, err
}

// Max returns the maximum numeric value of column across all matching records.
func (mq *ModelQuery[T]) Max(ctx context.Context, column string) (float64, error) {
	maxVal := math.Inf(-1)
	found := false
	err := mq.runRead(ctx, func(tx *Tx) error {
		recs, err := mq.matchingRecords(tx)
		if err != nil {
			return err
		}
		for _, r := range recs {
			if f, err := strconv.ParseFloat(strings.TrimSpace(r.String(column)), 64); err == nil {
				if !found || f > maxVal {
					maxVal = f
					found = true
				}
			}
		}
		return nil
	})
	if !found {
		return 0, err
	}
	return maxVal, err
}

// ErrStopChunk can be returned by a Chunk, ChunkById, Each, EachById, or Stream callback
// to stop batch iteration early without returning an error to the caller.
var ErrStopChunk = errors.New("store: stop chunk iteration")

// Clone returns a shallow copy of mq with independent filter, preload, and scope slice/map state
// so pagination, chunking, and streaming helpers can add constraints without mutating the receiver.
func (mq *ModelQuery[T]) Clone() *ModelQuery[T] {
	if mq == nil {
		return nil
	}
	cp := *mq
	cp.mutateInPlace = false
	if len(mq.eqFilters) > 0 {
		cp.eqFilters = append([]eqFilter(nil), mq.eqFilters...)
	} else {
		cp.eqFilters = nil
	}
	if len(mq.predicates) > 0 {
		cp.predicates = append([]func(Record) bool(nil), mq.predicates...)
	} else {
		cp.predicates = nil
	}
	if len(mq.orPredicates) > 0 {
		cp.orPredicates = append([]func(Record) bool(nil), mq.orPredicates...)
	} else {
		cp.orPredicates = nil
	}
	if len(mq.txPredicates) > 0 {
		cp.txPredicates = append([]func(*Tx, Record) bool(nil), mq.txPredicates...)
	} else {
		cp.txPredicates = nil
	}
	if len(mq.orTxPredicates) > 0 {
		cp.orTxPredicates = append([]func(*Tx, Record) bool(nil), mq.orTxPredicates...)
	} else {
		cp.orTxPredicates = nil
	}
	if len(mq.selectCols) > 0 {
		cp.selectCols = append([]string(nil), mq.selectCols...)
	} else {
		cp.selectCols = nil
	}
	if len(mq.preloads) > 0 {
		cp.preloads = append([]string(nil), mq.preloads...)
	} else {
		cp.preloads = nil
	}
	if len(mq.preloadConstraints) > 0 {
		cp.preloadConstraints = make(map[string]func(*QueryBuilder), len(mq.preloadConstraints))
		for k, v := range mq.preloadConstraints {
			cp.preloadConstraints[k] = v
		}
	} else {
		cp.preloadConstraints = nil
	}
	if len(mq.withCounts) > 0 {
		cp.withCounts = append([]string(nil), mq.withCounts...)
	} else {
		cp.withCounts = nil
	}
	if len(mq.excludedScopes) > 0 {
		cp.excludedScopes = make(map[string]bool, len(mq.excludedScopes))
		for k, v := range mq.excludedScopes {
			cp.excludedScopes[k] = v
		}
	} else {
		cp.excludedScopes = nil
	}
	if mq.asOfTx != nil {
		txCopy := *mq.asOfTx
		cp.asOfTx = &txCopy
	}
	if mq.asOfTime != nil {
		tsCopy := *mq.asOfTime
		cp.asOfTime = &tsCopy
	}
	return &cp
}

func (mq *ModelQuery[T]) hydrateRecords(ctx context.Context, recs []Record) ([]T, error) {
	if len(recs) == 0 {
		return []T{}, nil
	}
	db := mq.effectiveDB()
	items := make([]T, 0, len(recs))
	for _, r := range recs {
		items = append(items, mq.hydrateSingleRecord(r, db))
	}
	if err := mq.hydrateRelationsCountsAndObservers(ctx, items, recs); err != nil {
		return nil, err
	}
	return items, nil
}

func (mq *ModelQuery[T]) primaryKeyColumn() string {
	if mq != nil && mq.meta != nil && mq.meta.PrimaryField != nil && mq.meta.PrimaryField.Column != "" {
		return mq.meta.PrimaryField.Column
	}
	return "id"
}

func extractModelColumnValue[T any](item T, rec Record, meta *modelMeta, col string) any {
	clean := strings.TrimSpace(col)
	if clean == "" {
		return nil
	}
	mp := ToMap(item)
	if v, ok := mp[clean]; ok {
		return v
	}
	if meta != nil {
		if fm, ok := meta.ByColumn[clean]; ok {
			rv := reflect.ValueOf(item)
			for rv.Kind() == reflect.Pointer {
				if rv.IsNil() {
					break
				}
				rv = rv.Elem()
			}
			if rv.IsValid() && rv.Kind() == reflect.Struct {
				return rv.FieldByIndex(fm.Index).Interface()
			}
		}
		for _, fm := range meta.Fields {
			if strings.EqualFold(fm.StructFieldName, clean) {
				rv := reflect.ValueOf(item)
				for rv.Kind() == reflect.Pointer {
					if rv.IsNil() {
						break
					}
					rv = rv.Elem()
				}
				if rv.IsValid() && rv.Kind() == reflect.Struct {
					return rv.FieldByIndex(fm.Index).Interface()
				}
			}
		}
	}
	if rec != nil {
		if v, ok := rec[clean]; ok {
			return v
		}
	}
	return nil
}

// Pluck extracts a slice of values for column from all matching models (supporting struct columns,
// cast attributes, WithCount columns, and Appends() virtual attributes).
func (mq *ModelQuery[T]) Pluck(ctx context.Context, column string) ([]any, error) {
	var recs []Record
	if err := mq.runRead(ctx, func(tx *Tx) error {
		var qerr error
		recs, qerr = mq.matchingRecords(tx)
		return qerr
	}); err != nil {
		return nil, err
	}
	items, err := mq.hydrateRecords(ctx, recs)
	if err != nil {
		return nil, err
	}
	out := make([]any, 0, len(items))
	for i, item := range items {
		var r Record
		if i < len(recs) {
			r = recs[i]
		}
		out = append(out, extractModelColumnValue(item, r, mq.meta, column))
	}
	return out, nil
}

// PluckStrings extracts a slice of string values for column from all matching models.
func (mq *ModelQuery[T]) PluckStrings(ctx context.Context, column string) ([]string, error) {
	vals, err := mq.Pluck(ctx, column)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		if v == nil {
			out = append(out, "")
		} else {
			out = append(out, fmt.Sprint(v))
		}
	}
	return out, nil
}

// PluckInts extracts a slice of int values for column from all matching models.
func (mq *ModelQuery[T]) PluckInts(ctx context.Context, column string) ([]int, error) {
	vals, err := mq.Pluck(ctx, column)
	if err != nil {
		return nil, err
	}
	out := make([]int, 0, len(vals))
	for _, v := range vals {
		n, err := coercePluckValue[int](v)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

// PluckFloat64s extracts a slice of float64 values for column from all matching models.
func (mq *ModelQuery[T]) PluckFloat64s(ctx context.Context, column string) ([]float64, error) {
	vals, err := mq.Pluck(ctx, column)
	if err != nil {
		return nil, err
	}
	out := make([]float64, 0, len(vals))
	for _, v := range vals {
		f, err := coercePluckValue[float64](v)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

// PluckMap extracts a map[keyColumn]valueColumn across all matching models.
func (mq *ModelQuery[T]) PluckMap(ctx context.Context, keyColumn, valueColumn string) (map[string]any, error) {
	var recs []Record
	if err := mq.runRead(ctx, func(tx *Tx) error {
		var qerr error
		recs, qerr = mq.matchingRecords(tx)
		return qerr
	}); err != nil {
		return nil, err
	}
	items, err := mq.hydrateRecords(ctx, recs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]any, len(items))
	for i, item := range items {
		var r Record
		if i < len(recs) {
			r = recs[i]
		}
		kVal := extractModelColumnValue(item, r, mq.meta, keyColumn)
		vVal := extractModelColumnValue(item, r, mq.meta, valueColumn)
		out[fmt.Sprint(kVal)] = vVal
	}
	return out, nil
}

// PluckStringMap extracts a map[keyColumn]string(valueColumn) across all matching models.
func (mq *ModelQuery[T]) PluckStringMap(ctx context.Context, keyColumn, valueColumn string) (map[string]string, error) {
	rawMap, err := mq.PluckMap(ctx, keyColumn, valueColumn)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rawMap))
	for k, v := range rawMap {
		if v == nil {
			out[k] = ""
		} else {
			out[k] = fmt.Sprint(v)
		}
	}
	return out, nil
}

// Value extracts a single column's value from the first matching model, or returns ErrNotFound.
func (mq *ModelQuery[T]) Value(ctx context.Context, column string) (any, error) {
	clone := mq.Clone().Limit(1)
	vals, err := clone.Pluck(ctx, column)
	if err != nil {
		return nil, err
	}
	if len(vals) == 0 {
		return nil, ErrNotFound
	}
	return vals[0], nil
}

// ValueString extracts a single column's string value from the first matching model, or returns ErrNotFound.
func (mq *ModelQuery[T]) ValueString(ctx context.Context, column string) (string, error) {
	v, err := mq.Value(ctx, column)
	if err != nil {
		return "", err
	}
	if v == nil {
		return "", nil
	}
	return fmt.Sprint(v), nil
}

// Pluck extracts a strongly typed slice []V for column from all models matching mq.
func Pluck[T any, V any](ctx context.Context, mq *ModelQuery[T], column string) ([]V, error) {
	if mq == nil {
		return nil, ErrSchemaViolation
	}
	rawVals, err := mq.Pluck(ctx, column)
	if err != nil {
		return nil, err
	}
	out := make([]V, 0, len(rawVals))
	for _, raw := range rawVals {
		coerced, err := coercePluckValue[V](raw)
		if err != nil {
			return nil, err
		}
		out = append(out, coerced)
	}
	return out, nil
}

// PluckKeyed extracts a strongly typed map[K]V keyed by keyColumn with values from valueColumn.
func PluckKeyed[T any, K comparable, V any](ctx context.Context, mq *ModelQuery[T], keyColumn, valueColumn string) (map[K]V, error) {
	if mq == nil {
		return nil, ErrSchemaViolation
	}
	var recs []Record
	if err := mq.runRead(ctx, func(tx *Tx) error {
		var qerr error
		recs, qerr = mq.matchingRecords(tx)
		return qerr
	}); err != nil {
		return nil, err
	}
	items, err := mq.hydrateRecords(ctx, recs)
	if err != nil {
		return nil, err
	}
	out := make(map[K]V, len(items))
	for i, item := range items {
		var r Record
		if i < len(recs) {
			r = recs[i]
		}
		kRaw := extractModelColumnValue(item, r, mq.meta, keyColumn)
		vRaw := extractModelColumnValue(item, r, mq.meta, valueColumn)
		kTyped, err := coercePluckValue[K](kRaw)
		if err != nil {
			return nil, err
		}
		vTyped, err := coercePluckValue[V](vRaw)
		if err != nil {
			return nil, err
		}
		out[kTyped] = vTyped
	}
	return out, nil
}

func coercePluckValue[V any](raw any) (V, error) {
	var zero V
	if raw == nil {
		return zero, nil
	}
	if direct, ok := raw.(V); ok {
		return direct, nil
	}
	targetType := reflect.TypeOf(&zero).Elem()
	rv := reflect.ValueOf(raw)
	if rv.IsValid() && rv.Type().ConvertibleTo(targetType) {
		return rv.Convert(targetType).Interface().(V), nil
	}
	str := strings.TrimSpace(fmt.Sprint(raw))
	switch targetType.Kind() {
	case reflect.String:
		out := reflect.New(targetType).Elem()
		out.SetString(fmt.Sprint(raw))
		return out.Interface().(V), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if i64, err := strconv.ParseInt(str, 10, 64); err == nil {
			out := reflect.New(targetType).Elem()
			out.SetInt(i64)
			return out.Interface().(V), nil
		}
		if f64, err := strconv.ParseFloat(str, 64); err == nil {
			out := reflect.New(targetType).Elem()
			out.SetInt(int64(f64))
			return out.Interface().(V), nil
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if u64, err := strconv.ParseUint(str, 10, 64); err == nil {
			out := reflect.New(targetType).Elem()
			out.SetUint(u64)
			return out.Interface().(V), nil
		}
	case reflect.Float32, reflect.Float64:
		if f64, err := strconv.ParseFloat(str, 64); err == nil {
			out := reflect.New(targetType).Elem()
			out.SetFloat(f64)
			return out.Interface().(V), nil
		}
	case reflect.Bool:
		if b, err := strconv.ParseBool(str); err == nil {
			out := reflect.New(targetType).Elem()
			out.SetBool(b)
			return out.Interface().(V), nil
		}
	}
	return zero, fmt.Errorf("store: cannot coerce %T (%v) to %v", raw, raw, targetType)
}

// Chunk processes matching models in bounded pages of size, hydrating each page on demand
// and stopping early if fn returns ErrStopChunk (returns nil) or another error.
func (mq *ModelQuery[T]) Chunk(ctx context.Context, size int, fn func(batch []T, page int) error) error {
	if fn == nil {
		return nil
	}
	if size <= 0 {
		size = 100
	}
	baseOffset := mq.offset
	maxLimit := mq.limit
	fetched := 0
	page := 1

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		batchSize := size
		if maxLimit > 0 {
			rem := maxLimit - fetched
			if rem <= 0 {
				break
			}
			if batchSize > rem {
				batchSize = rem
			}
		}
		pageQuery := mq.Clone().Offset(baseOffset + fetched).Limit(batchSize)
		batch, err := pageQuery.Get(ctx)
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			break
		}
		if err := fn(batch, page); err != nil {
			if errors.Is(err, ErrStopChunk) {
				return nil
			}
			return err
		}
		fetched += len(batch)
		page++
		if len(batch) < batchSize {
			break
		}
	}
	return nil
}

// ChunkById processes matching models in bounded keyset batches ordered by idColumn (defaulting to the model's primary key).
// Because each subsequent batch seeks via Where(idColumn, ">", lastID), mutating or deleting filtered columns inside fn
// never causes offset drift, skipped rows, or duplicate processing.
func (mq *ModelQuery[T]) ChunkById(ctx context.Context, size int, fn func(batch []T, page int) error, idColumn ...string) error {
	return mq.chunkByIDInternal(ctx, size, false, fn, idColumn...)
}

// ChunkByID is an alias for ChunkById following Go naming conventions.
func (mq *ModelQuery[T]) ChunkByID(ctx context.Context, size int, fn func(batch []T, page int) error, idColumn ...string) error {
	return mq.chunkByIDInternal(ctx, size, false, fn, idColumn...)
}

// ChunkByIdDesc processes matching models in descending keyset batches ordered by idColumn.
func (mq *ModelQuery[T]) ChunkByIdDesc(ctx context.Context, size int, fn func(batch []T, page int) error, idColumn ...string) error {
	return mq.chunkByIDInternal(ctx, size, true, fn, idColumn...)
}

// ChunkByIDDesc is an alias for ChunkByIdDesc following Go naming conventions.
func (mq *ModelQuery[T]) ChunkByIDDesc(ctx context.Context, size int, fn func(batch []T, page int) error, idColumn ...string) error {
	return mq.chunkByIDInternal(ctx, size, true, fn, idColumn...)
}

func (mq *ModelQuery[T]) chunkByIDInternal(ctx context.Context, size int, desc bool, fn func(batch []T, page int) error, idColumn ...string) error {
	if fn == nil {
		return nil
	}
	if size <= 0 {
		size = 100
	}
	col := mq.primaryKeyColumn()
	if len(idColumn) > 0 && strings.TrimSpace(idColumn[0]) != "" {
		col = strings.TrimSpace(idColumn[0])
	}

	maxLimit := mq.limit
	fetched := 0
	page := 1
	var lastBookmark any
	hasBookmark := false

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		batchSize := size
		if maxLimit > 0 {
			rem := maxLimit - fetched
			if rem <= 0 {
				break
			}
			if batchSize > rem {
				batchSize = rem
			}
		}

		pageQuery := mq.Clone()
		if hasBookmark {
			pageQuery.offset = 0
			op := ">"
			if desc {
				op = "<"
			}
			bookmark := lastBookmark
			pageQuery = pageQuery.Where(col, op, bookmark)
		}
		pageQuery = pageQuery.OrderBy(col, desc)
		pageQuery.limit = 0 // sort deterministically first, then slice to batchSize

		var recs []Record
		if err := pageQuery.runRead(ctx, func(tx *Tx) error {
			var qerr error
			recs, qerr = pageQuery.matchingRecords(tx)
			return qerr
		}); err != nil {
			return err
		}
		if len(recs) == 0 {
			break
		}
		sortRecordsByColumnAndPK(recs, col, mq.primaryKeyColumn(), desc)
		if len(recs) > batchSize {
			recs = recs[:batchSize]
		}
		lastRec := recs[len(recs)-1]
		lastBookmark = lastRec[col]
		if lastBookmark == nil {
			lastBookmark = lastRec.String(col)
		}
		hasBookmark = true

		batch, err := pageQuery.hydrateRecords(ctx, recs)
		if err != nil {
			return err
		}
		if err := fn(batch, page); err != nil {
			if errors.Is(err, ErrStopChunk) {
				return nil
			}
			return err
		}
		fetched += len(batch)
		page++
		if len(batch) < batchSize {
			break
		}
	}
	return nil
}

// Each iterates over matching models in chunks of size, invoking fn(item, index) for each model.
// Returning ErrStopChunk stops iteration early and returns nil.
func (mq *ModelQuery[T]) Each(ctx context.Context, size int, fn func(item T, index int) error) error {
	if fn == nil {
		return nil
	}
	idx := 0
	return mq.Chunk(ctx, size, func(batch []T, _ int) error {
		for _, item := range batch {
			if err := fn(item, idx); err != nil {
				return err
			}
			idx++
		}
		return nil
	})
}

// EachById iterates over matching models in keyset-paginated batches of size ordered by idColumn,
// invoking fn(item, index) for each model. Mutating or deleting filtered columns inside fn is safe.
func (mq *ModelQuery[T]) EachById(ctx context.Context, size int, fn func(item T, index int) error, idColumn ...string) error {
	if fn == nil {
		return nil
	}
	idx := 0
	return mq.ChunkById(ctx, size, func(batch []T, _ int) error {
		for _, item := range batch {
			if err := fn(item, idx); err != nil {
				return err
			}
			idx++
		}
		return nil
	}, idColumn...)
}

// EachByID is an alias for EachById following Go naming conventions.
func (mq *ModelQuery[T]) EachByID(ctx context.Context, size int, fn func(item T, index int) error, idColumn ...string) error {
	return mq.EachById(ctx, size, fn, idColumn...)
}

// Stream streams matching models in keyset-safe batches of chunkSize and invokes fn(item) for each record.
// Returning ErrStopChunk from fn stops streaming cleanly and returns nil.
func (mq *ModelQuery[T]) Stream(ctx context.Context, chunkSize int, fn func(item T) error) error {
	if fn == nil {
		return nil
	}
	return mq.ChunkById(ctx, chunkSize, func(batch []T, _ int) error {
		for _, item := range batch {
			if err := fn(item); err != nil {
				return err
			}
		}
		return nil
	})
}

// Cursor returns a Go iter.Seq2[T, error] streaming iterator that reads matching raw records
// and lazily hydrates one model T at a time as the caller ranges over the sequence.
// Breaking out of the range loop immediately stops hydration of remaining rows.
func (mq *ModelQuery[T]) Cursor(ctx context.Context) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		var zero T
		if err := ctx.Err(); err != nil {
			yield(zero, err)
			return
		}
		var recs []Record
		if err := mq.runRead(ctx, func(tx *Tx) error {
			var qerr error
			recs, qerr = mq.matchingRecords(tx)
			return qerr
		}); err != nil {
			yield(zero, err)
			return
		}
		for _, r := range recs {
			if err := ctx.Err(); err != nil {
				yield(zero, err)
				return
			}
			hydrated, err := mq.hydrateRecords(ctx, []Record{r})
			if err != nil {
				yield(zero, err)
				return
			}
			if len(hydrated) == 0 {
				continue
			}
			if !yield(hydrated[0], nil) {
				return
			}
		}
	}
}

// Lazy returns a Go iter.Seq2[T, error] iterator that fetches models in bounded chunks (default 100)
// and yields them one by one.
func (mq *ModelQuery[T]) Lazy(ctx context.Context, chunkSize ...int) iter.Seq2[T, error] {
	size := 100
	if len(chunkSize) > 0 && chunkSize[0] > 0 {
		size = chunkSize[0]
	}
	return func(yield func(T, error) bool) {
		var zero T
		stoppedByCaller := false
		err := mq.Chunk(ctx, size, func(batch []T, _ int) error {
			for _, item := range batch {
				if !yield(item, nil) {
					stoppedByCaller = true
					return ErrStopChunk
				}
			}
			return nil
		})
		if err != nil && !stoppedByCaller {
			yield(zero, err)
		}
	}
}

// LazyById returns a Go iter.Seq2[T, error] iterator backed by keyset ChunkById pagination,
// safe against concurrent mutations or deletions of filtered columns while ranging over the results.
func (mq *ModelQuery[T]) LazyById(ctx context.Context, chunkSize int, idColumn ...string) iter.Seq2[T, error] {
	return mq.lazyByIDInternal(ctx, chunkSize, false, idColumn...)
}

// LazyByID is an alias for LazyById following Go naming conventions.
func (mq *ModelQuery[T]) LazyByID(ctx context.Context, chunkSize int, idColumn ...string) iter.Seq2[T, error] {
	return mq.lazyByIDInternal(ctx, chunkSize, false, idColumn...)
}

// LazyByIdDesc returns a descending keyset-backed Go iter.Seq2[T, error] iterator.
func (mq *ModelQuery[T]) LazyByIdDesc(ctx context.Context, chunkSize int, idColumn ...string) iter.Seq2[T, error] {
	return mq.lazyByIDInternal(ctx, chunkSize, true, idColumn...)
}

// LazyByIDDesc is an alias for LazyByIdDesc following Go naming conventions.
func (mq *ModelQuery[T]) LazyByIDDesc(ctx context.Context, chunkSize int, idColumn ...string) iter.Seq2[T, error] {
	return mq.lazyByIDInternal(ctx, chunkSize, true, idColumn...)
}

func (mq *ModelQuery[T]) lazyByIDInternal(ctx context.Context, chunkSize int, desc bool, idColumn ...string) iter.Seq2[T, error] {
	if chunkSize <= 0 {
		chunkSize = 100
	}
	return func(yield func(T, error) bool) {
		var zero T
		stoppedByCaller := false
		err := mq.chunkByIDInternal(ctx, chunkSize, desc, func(batch []T, _ int) error {
			for _, item := range batch {
				if !yield(item, nil) {
					stoppedByCaller = true
					return ErrStopChunk
				}
			}
			return nil
		}, idColumn...)
		if err != nil && !stoppedByCaller {
			yield(zero, err)
		}
	}
}

// CursorToken represents a decoded composite keyset pagination cursor `(orderCol, orderVal, primaryID, desc, direction)`.
type CursorToken struct {
	Column    string `json:"col,omitempty"`
	Value     any    `json:"val,omitempty"`
	ID        string `json:"id"`
	Desc      bool   `json:"desc,omitempty"`
	Direction string `json:"dir,omitempty"` // "next" (default) or "prev"
	legacyID  bool
}

// EncodeCursorToken encodes a CursorToken into a URL-safe base64 opaque cursor string.
func EncodeCursorToken(tok CursorToken) string {
	if strings.TrimSpace(tok.Direction) == "" {
		tok.Direction = "next"
	}
	b, err := json.Marshal(tok)
	if err != nil {
		return base64.RawURLEncoding.EncodeToString([]byte(tok.ID))
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// DecodeCursorToken decodes an opaque cursor string produced by EncodeCursorToken
// (or a legacy plain base64-encoded / raw primary key ID).
func DecodeCursorToken(cursor string, defaultCol string, defaultDesc bool) (CursorToken, bool) {
	clean := strings.TrimSpace(cursor)
	if clean == "" {
		return CursorToken{}, false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(clean)
	if err != nil {
		decoded, err = base64.URLEncoding.DecodeString(clean)
	}
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(clean)
	}
	if err != nil {
		decoded, err = base64.StdEncoding.DecodeString(clean)
	}
	if err == nil && len(decoded) > 0 {
		trimmed := strings.TrimSpace(string(decoded))
		if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
			var tok CursorToken
			if jerr := json.Unmarshal([]byte(trimmed), &tok); jerr == nil && tok.ID != "" {
				if tok.Column == "" {
					tok.Column = defaultCol
				}
				if tok.Direction == "" {
					tok.Direction = "next"
				}
				return tok, true
			}
		}
		return CursorToken{
			Column:    defaultCol,
			Value:     string(decoded),
			ID:        string(decoded),
			Desc:      defaultDesc,
			Direction: "next",
			legacyID:  true,
		}, true
	}
	return CursorToken{
		Column:    defaultCol,
		Value:     clean,
		ID:        clean,
		Desc:      defaultDesc,
		Direction: "next",
		legacyID:  true,
	}, true
}

func compareValuesForSort(left, right any) int {
	if left == nil && right == nil {
		return 0
	}
	if left == nil {
		return -1
	}
	if right == nil {
		return 1
	}
	if evaluateComparison(left, "<", right) {
		return -1
	}
	if evaluateComparison(left, ">", right) {
		return 1
	}
	ls := strings.TrimSpace(fmt.Sprint(left))
	rs := strings.TrimSpace(fmt.Sprint(right))
	if ls < rs {
		return -1
	}
	if ls > rs {
		return 1
	}
	return 0
}

func sortRecordsByColumnAndPK(recs []Record, orderCol, pkCol string, desc bool) {
	if orderCol == "" {
		orderCol = pkCol
	}
	sort.SliceStable(recs, func(i, j int) bool {
		cmp := compareValuesForSort(recs[i][orderCol], recs[j][orderCol])
		if cmp == 0 && orderCol != pkCol {
			cmp = compareValuesForSort(recs[i][pkCol], recs[j][pkCol])
		}
		if desc {
			return cmp > 0
		}
		return cmp < 0
	})
}

// compareRecordToCursorTuple returns:
//   -1 if r comes before tok in the query's sort order (orderCol, pkCol, desc),
//    0 if r is at the exact cursor tuple (orderVal, ID),
//   +1 if r comes after tok in the query's sort order.
func compareRecordToCursorTuple(r Record, orderCol, pkCol string, desc bool, tok CursorToken) int {
	cmp := compareValuesForSort(r[orderCol], tok.Value)
	if cmp == 0 {
		if orderCol != pkCol {
			cmp = compareValuesForSort(r[pkCol], tok.ID)
		}
	}
	if desc {
		return -cmp
	}
	return cmp
}

// CursorPageResult holds a bidirectional keyset/cursor-paginated slice of models T
// along with opaque NextCursor and PrevCursor tokens.
type CursorPageResult[T any] struct {
	Items      []T    `json:"items"`
	PerPage    int    `json:"per_page"`
	NextCursor string `json:"next_cursor"`
	PrevCursor string `json:"prev_cursor"`
	HasMore    bool   `json:"has_more"`
	HasPrev    bool   `json:"has_prev"`
}

// CursorPaginate returns a deterministic keyset/cursor page of models T.
// It supports composite `(orderCol, primaryKey)` tie-breaking so duplicate values in orderCol
// never skip or repeat records across pages, and supports both forward NextCursor and backward PrevCursor tokens.
func (mq *ModelQuery[T]) CursorPaginate(ctx context.Context, cursor string, perPage int) (CursorPageResult[T], error) {
	return mq.cursorPaginateInternal(ctx, cursor, perPage, "")
}

// CursorPaginateBefore returns the page of up to perPage models immediately preceding beforeCursor,
// ordered in the query's normal forward direction.
func (mq *ModelQuery[T]) CursorPaginateBefore(ctx context.Context, beforeCursor string, perPage int) (CursorPageResult[T], error) {
	return mq.cursorPaginateInternal(ctx, beforeCursor, perPage, "prev")
}

func (mq *ModelQuery[T]) cursorPaginateInternal(ctx context.Context, cursor string, perPage int, forceDir string) (CursorPageResult[T], error) {
	if perPage <= 0 {
		perPage = 20
	}
	pkCol := mq.primaryKeyColumn()
	orderCol := strings.TrimSpace(mq.orderCol)
	if orderCol == "" {
		orderCol = pkCol
	}
	orderDesc := mq.orderDesc

	pageQuery := mq.Clone().OrderBy(orderCol, orderDesc)
	pageQuery.limit = 0
	pageQuery.offset = 0
	var recs []Record
	if err := pageQuery.runRead(ctx, func(tx *Tx) error {
		var qerr error
		recs, qerr = pageQuery.matchingRecords(tx)
		return qerr
	}); err != nil {
		return CursorPageResult[T]{}, err
	}
	sortRecordsByColumnAndPK(recs, orderCol, pkCol, orderDesc)

	tok, hasCursor := DecodeCursorToken(cursor, orderCol, orderDesc)
	if forceDir != "" {
		tok.Direction = forceDir
	}

	var pageRecs []Record
	hasMore := false
	hasPrev := false

	if !hasCursor {
		hasMore = len(recs) > perPage
		if hasMore {
			pageRecs = recs[:perPage]
		} else {
			pageRecs = recs
		}
		hasPrev = false
	} else if tok.Direction == "prev" {
		endIdx := len(recs)
		found := false
		if tok.legacyID && orderCol != pkCol {
			for i, r := range recs {
				if r.String(pkCol) == tok.ID {
					endIdx = i
					found = true
					break
				}
			}
		}
		if !found {
			for i, r := range recs {
				if compareRecordToCursorTuple(r, orderCol, pkCol, orderDesc, tok) >= 0 {
					endIdx = i
					break
				}
			}
		}
		startIdx := endIdx - perPage
		if startIdx < 0 {
			startIdx = 0
		}
		pageRecs = recs[startIdx:endIdx]
		hasPrev = startIdx > 0
		hasMore = len(recs) > endIdx
	} else {
		startIdx := len(recs)
		found := false
		if tok.legacyID && orderCol != pkCol {
			for i, r := range recs {
				if r.String(pkCol) == tok.ID {
					startIdx = i + 1
					found = true
					break
				}
			}
		}
		if !found {
			for i, r := range recs {
				if compareRecordToCursorTuple(r, orderCol, pkCol, orderDesc, tok) > 0 {
					startIdx = i
					break
				}
			}
		}
		if startIdx > len(recs) {
			startIdx = len(recs)
		}
		rem := recs[startIdx:]
		hasMore = len(rem) > perPage
		if hasMore {
			pageRecs = rem[:perPage]
		} else {
			pageRecs = rem
		}
		hasPrev = startIdx > 0
	}

	items, err := pageQuery.hydrateRecords(ctx, pageRecs)
	if err != nil {
		return CursorPageResult[T]{}, err
	}

	nextCursor := ""
	if hasMore && len(pageRecs) > 0 {
		lastRec := pageRecs[len(pageRecs)-1]
		nextCursor = EncodeCursorToken(CursorToken{
			Column:    orderCol,
			Value:     lastRec[orderCol],
			ID:        lastRec.String(pkCol),
			Desc:      orderDesc,
			Direction: "next",
		})
	}
	prevCursor := ""
	if hasPrev && len(pageRecs) > 0 {
		firstRec := pageRecs[0]
		prevCursor = EncodeCursorToken(CursorToken{
			Column:    orderCol,
			Value:     firstRec[orderCol],
			ID:        firstRec.String(pkCol),
			Desc:      orderDesc,
			Direction: "prev",
		})
	}

	return CursorPageResult[T]{
		Items:      items,
		PerPage:    perPage,
		NextCursor: nextCursor,
		PrevCursor: prevCursor,
		HasMore:    hasMore,
		HasPrev:    hasPrev,
	}, nil
}

// UpsertResult summarizes a batch Upsert operation.
type UpsertResult[T any] struct {
	Items     []T `json:"items"`
	Inserted  int `json:"inserted"`
	Updated   int `json:"updated"`
	Unchanged int `json:"unchanged"`
}

// Upsert performs a batch insert-or-update of models matched by uniqueBy columns (defaulting to the primary key).
// If updateColumns is provided, only those columns (plus updated_at / version) are modified on existing rows;
// if updateColumns is empty, all non-primary, non-created_at, non-uniqueBy columns are updated.
// All model hooks, ModelObservers, attribute casts, optimistic version increments, and AfterCommit ModelEvents are honored.
func (mq *ModelQuery[T]) Upsert(ctx context.Context, models []T, uniqueBy []string, updateColumns ...string) (UpsertResult[T], error) {
	if mq.isTimeTravel() {
		return UpsertResult[T]{}, ErrTimeTravelReadOnly
	}
	if mq == nil || mq.meta == nil {
		return UpsertResult[T]{}, ErrSchemaViolation
	}
	if len(models) == 0 {
		return UpsertResult[T]{Items: []T{}}, nil
	}

	pkCol := mq.primaryKeyColumn()
	var uniqueCols []string
	uniqueSet := make(map[string]bool)
	for _, col := range uniqueBy {
		clean := strings.TrimSpace(col)
		if clean != "" && !uniqueSet[clean] {
			uniqueCols = append(uniqueCols, clean)
			uniqueSet[clean] = true
		}
	}
	if len(uniqueCols) == 0 {
		uniqueCols = []string{pkCol}
		uniqueSet[pkCol] = true
	}

	allowedUpdate := make(map[string]bool)
	for _, col := range updateColumns {
		clean := strings.TrimSpace(col)
		if clean != "" {
			allowedUpdate[clean] = true
		}
	}

	db := mq.effectiveDB()
	var out UpsertResult[T]

	err := mq.runWrite(ctx, func(tx *Tx) error {
		txCtx := tx.Context()
		txMQ := mq.Clone()
		txMQ.tx = tx
		batchOut := UpsertResult[T]{
			Items: make([]T, 0, len(models)),
		}

		for _, incoming := range models {
			if err := txCtx.Err(); err != nil {
				return err
			}
			candidate := incoming
			candRV := reflect.ValueOf(&candidate).Elem()
			rowTenant, terr := txMQ.resolveAndBindModelTenant(txCtx, candRV)
			if terr != nil {
				return terr
			}
			inRV := candRV
			inRec := structToRecordWithDB(inRV, txMQ.meta, db)

			canMatch := true
			for _, uCol := range uniqueCols {
				if strings.TrimSpace(inRec.String(uCol)) == "" {
					canMatch = false
					break
				}
			}

			var existingRec Record
			foundExisting := false
			if canMatch && tx.HasTable(txMQ.table) {
				if len(uniqueCols) == 1 && uniqueCols[0] == pkCol {
					if r, err := tx.Get(txMQ.table, inRec.String(pkCol)); err == nil {
						if txMQ.meta.RLSField != nil && rowTenant != "" && !txMQ.withoutRLS && !IsRLSBypassed(txCtx) {
							exTenant := strings.TrimSpace(r.String(txMQ.meta.RLSField.Column))
							if exTenant != rowTenant {
								return fmt.Errorf("%w: cannot upsert record %q belonging to tenant %q from tenant context %q", ErrCrossTenantAccess, inRec.String(pkCol), exTenant, rowTenant)
							}
						}
						existingRec = r
						foundExisting = true
					}
				} else {
					qb := tx.Query(txMQ.table)
					if txMQ.meta.RLSField != nil && rowTenant != "" {
						qb = qb.WhereEq(txMQ.meta.RLSField.Column, rowTenant)
					}
					for _, uCol := range uniqueCols {
						if blindCol, ok := txMQ.resolveBlindIndexColumn(uCol); ok {
							plainVal := db.decryptFieldValueForTenant(rowTenant, inRec.String(uCol), txMQ.table, uCol)
							cands := db.ComputeBlindIndexCandidatesForTenant(rowTenant, txMQ.table, blindCol, plainVal)
							if len(cands) == 1 {
								qb = qb.WhereEq(blindCol, cands[0])
							} else if len(cands) > 1 {
								candSet := make(map[string]bool, len(cands))
								for _, c := range cands {
									candSet[c] = true
								}
								bCol := blindCol
								qb = qb.Where(func(r Record) bool {
									return candSet[r.String(bCol)]
								})
							} else {
								qb = qb.WhereEq(blindCol, inRec.String(blindCol))
							}
							continue
						}
						qb = qb.WhereEq(uCol, inRec.String(uCol))
					}
					recs, err := qb.Limit(1).All()
					if err == nil && len(recs) > 0 {
						existingRec = recs[0]
						foundExisting = true
					}
				}
			}

			if !foundExisting {
				if err := txMQ.Clone().Create(txCtx, &candidate); err != nil {
					return err
				}
				batchOut.Items = append(batchOut.Items, candidate)
				batchOut.Inserted++
				continue
			}

			mergedVal := recordToStructValueWithDB(existingRec, txMQ.meta, db)
			for _, fm := range txMQ.meta.Fields {
				if fm.IsPrimary || fm.IsRLS || fm.AutoNowAdd || fm.VersionLock || uniqueSet[fm.Column] {
					continue
				}
				if len(allowedUpdate) > 0 {
					if !allowedUpdate[fm.Column] && !allowedUpdate[fm.StructFieldName] {
						continue
					}
				} else if fm.SoftDelete {
					continue
				}
				mergedVal.FieldByIndex(fm.Index).Set(inRV.FieldByIndex(fm.Index))
			}
			mergedModel := mergedVal.Interface().(T)
			oldModel := recordToStructValueWithDB(existingRec, txMQ.meta, db).Interface().(T)
			diff := DiffModels(oldModel, mergedModel)
			if diff == nil || !diff.IsDirty() {
				batchOut.Items = append(batchOut.Items, oldModel)
				batchOut.Unchanged++
				continue
			}
			if err := txMQ.Clone().Save(txCtx, &mergedModel); err != nil {
				return err
			}
			batchOut.Items = append(batchOut.Items, mergedModel)
			batchOut.Updated++
		}

		out = batchOut
		return nil
	})
	if err != nil {
		return UpsertResult[T]{}, err
	}
	return out, nil
}

// CreateMany atomically inserts a batch of models in order inside a single transaction,
// executing all model hooks, observers, auto-generated IDs, timestamps, casts, and AfterCommit ModelEvents.
func (mq *ModelQuery[T]) CreateMany(ctx context.Context, models []T) ([]T, error) {
	if mq.isTimeTravel() {
		return nil, ErrTimeTravelReadOnly
	}
	if mq == nil || mq.meta == nil {
		return nil, ErrSchemaViolation
	}
	if len(models) == 0 {
		return []T{}, nil
	}
	var out []T
	err := mq.runWrite(ctx, func(tx *Tx) error {
		txCtx := tx.Context()
		txMQ := mq.Clone()
		txMQ.tx = tx
		batch := make([]T, 0, len(models))
		for _, m := range models {
			if err := txCtx.Err(); err != nil {
				return err
			}
			candidate := m
			if err := txMQ.Clone().Create(txCtx, &candidate); err != nil {
				return err
			}
			batch = append(batch, candidate)
		}
		out = batch
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// InsertOrIgnore atomically inserts each model in models only if no existing record matches uniqueBy
// (defaulting to the model's primary key), returning the number of newly inserted records.
func (mq *ModelQuery[T]) InsertOrIgnore(ctx context.Context, models []T, uniqueBy ...string) (int, error) {
	if mq.isTimeTravel() {
		return 0, ErrTimeTravelReadOnly
	}
	if mq == nil || mq.meta == nil {
		return 0, ErrSchemaViolation
	}
	if len(models) == 0 {
		return 0, nil
	}
	pkCol := mq.primaryKeyColumn()
	var uniqueCols []string
	for _, col := range uniqueBy {
		if clean := strings.TrimSpace(col); clean != "" {
			uniqueCols = append(uniqueCols, clean)
		}
	}
	if len(uniqueCols) == 0 {
		uniqueCols = []string{pkCol}
	}
	db := mq.effectiveDB()
	inserted := 0

	err := mq.runWrite(ctx, func(tx *Tx) error {
		txCtx := tx.Context()
		txMQ := mq.Clone()
		txMQ.tx = tx
		batchInserted := 0

		for _, incoming := range models {
			if err := txCtx.Err(); err != nil {
				return err
			}
			candidate := incoming
			candRV := reflect.ValueOf(&candidate).Elem()
			rowTenant, terr := txMQ.resolveAndBindModelTenant(txCtx, candRV)
			if terr != nil {
				return terr
			}
			inRV := candRV
			inRec := structToRecordWithDB(inRV, txMQ.meta, db)

			canCheck := true
			for _, uCol := range uniqueCols {
				if strings.TrimSpace(inRec.String(uCol)) == "" {
					canCheck = false
					break
				}
			}
			exists := false
			if canCheck && tx.HasTable(txMQ.table) {
				qb := tx.Query(txMQ.table)
				if txMQ.meta.RLSField != nil && rowTenant != "" && !(len(uniqueCols) == 1 && uniqueCols[0] == pkCol) {
					qb = qb.WhereEq(txMQ.meta.RLSField.Column, rowTenant)
				}
				for _, uCol := range uniqueCols {
					if blindCol, ok := txMQ.resolveBlindIndexColumn(uCol); ok {
						plainVal := db.decryptFieldValueForTenant(rowTenant, inRec.String(uCol), txMQ.table, uCol)
						cands := db.ComputeBlindIndexCandidatesForTenant(rowTenant, txMQ.table, blindCol, plainVal)
						if len(cands) == 1 {
							qb = qb.WhereEq(blindCol, cands[0])
						} else if len(cands) > 1 {
							candSet := make(map[string]bool, len(cands))
							for _, c := range cands {
								candSet[c] = true
							}
							bCol := blindCol
							qb = qb.Where(func(r Record) bool {
								return candSet[r.String(bCol)]
							})
						} else {
							qb = qb.WhereEq(blindCol, inRec.String(blindCol))
						}
						continue
					}
					qb = qb.WhereEq(uCol, inRec.String(uCol))
				}
				cnt, cerr := qb.Count()
				if cerr == nil && cnt > 0 {
					exists = true
				}
			}
			if exists {
				continue
			}
			if err := txMQ.Clone().Create(txCtx, &candidate); err != nil {
				if errors.Is(err, ErrUniqueViolation) {
					continue
				}
				return err
			}
			batchInserted++
		}
		inserted = batchInserted
		return nil
	})
	if err != nil {
		return 0, err
	}
	return inserted, nil
}

// ============================================================================
// Pillar 4: Attribute Casts (JSON, AES-256-GCM Encrypted), $hidden & $appends
// ============================================================================

const encryptedValuePrefix = "enc:v1:"

func deriveStoreAESKey(rawKey []byte) []byte {
	if len(rawKey) == 0 {
		sum := sha256.Sum256([]byte("rawgo-store-default-dev-key-v2"))
		return sum[:]
	}
	if len(rawKey) == 32 {
		return rawKey
	}
	sum := sha256.Sum256(rawKey)
	return sum[:]
}

func encryptColumnString(plaintext string, db *DB) string {
	if plaintext == "" || strings.HasPrefix(plaintext, encryptedValuePrefix) {
		return plaintext
	}
	var rawKey []byte
	if db != nil {
		rawKey = db.getEncryptionKey()
	}
	key := deriveStoreAESKey(rawKey)
	block, err := aes.NewCipher(key)
	if err != nil {
		return plaintext
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return plaintext
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return plaintext
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return encryptedValuePrefix + base64.RawStdEncoding.EncodeToString(sealed)
}

func decryptColumnString(ciphertext string, db *DB) string {
	if !strings.HasPrefix(ciphertext, encryptedValuePrefix) {
		return ciphertext
	}
	rawB64 := strings.TrimPrefix(ciphertext, encryptedValuePrefix)
	data, err := base64.RawStdEncoding.DecodeString(rawB64)
	if err != nil {
		return ciphertext
	}
	var rawKey []byte
	if db != nil {
		rawKey = db.getEncryptionKey()
	}
	key := deriveStoreAESKey(rawKey)
	block, err := aes.NewCipher(key)
	if err != nil {
		return ciphertext
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(data) < gcm.NonceSize() {
		return ciphertext
	}
	nonce := data[:gcm.NonceSize()]
	plain, err := gcm.Open(nil, nonce, data[gcm.NonceSize():], nil)
	if err != nil {
		return ciphertext
	}
	return string(plain)
}

func encodeCastValue(actual reflect.Value, fm *fieldMeta, db *DB) any {
	return encodeCastValueWithTable(actual, fm, "", db)
}

func encodeCastValueWithTable(actual reflect.Value, fm *fieldMeta, tableName string, db *DB) any {
	return encodeCastValueWithTenant(actual, fm, tableName, "", db)
}

func encodeCastValueWithTenant(actual reflect.Value, fm *fieldMeta, tableName, tenantID string, db *DB) any {
	switch fm.Cast {
	case "json":
		b, err := json.Marshal(actual.Interface())
		if err != nil {
			return "{}"
		}
		return string(b)
	case "encrypted_json":
		b, err := json.Marshal(actual.Interface())
		if err != nil {
			b = []byte("{}")
		}
		return db.encryptFieldValueForTenant(tenantID, string(b), tableName, fm.Column, fm.CipherAlg)
	case "encrypted":
		return db.encryptFieldValueForTenant(tenantID, fmt.Sprint(actual.Interface()), tableName, fm.Column, fm.CipherAlg)
	case "lowercase":
		return strings.ToLower(fmt.Sprint(actual.Interface()))
	case "uppercase":
		return strings.ToUpper(fmt.Sprint(actual.Interface()))
	case "trim":
		return strings.TrimSpace(fmt.Sprint(actual.Interface()))
	default:
		if fm.Encrypted {
			return db.encryptFieldValueForTenant(tenantID, fmt.Sprint(actual.Interface()), tableName, fm.Column, fm.CipherAlg)
		}
		return actual.Interface()
	}
}

func encodeRawCastValue(raw any, fm *fieldMeta, db *DB) any {
	return encodeRawCastValueWithTable(raw, fm, "", db)
}

func encodeRawCastValueWithTable(raw any, fm *fieldMeta, tableName string, db *DB) any {
	return encodeRawCastValueWithTenant(raw, fm, tableName, "", db)
}

func encodeRawCastValueWithTenant(raw any, fm *fieldMeta, tableName, tenantID string, db *DB) any {
	if raw == nil {
		return nil
	}
	switch fm.Cast {
	case "json":
		if s, ok := raw.(string); ok && (strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[")) {
			return s
		}
		b, err := json.Marshal(raw)
		if err != nil {
			return "{}"
		}
		return string(b)
	case "encrypted_json":
		var jsonStr string
		if s, ok := raw.(string); ok && (strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[") || strings.HasPrefix(s, encryptedValuePrefix) || strings.HasPrefix(s, "enc:v2:")) {
			jsonStr = s
		} else {
			b, err := json.Marshal(raw)
			if err != nil {
				b = []byte("{}")
			}
			jsonStr = string(b)
		}
		return db.encryptFieldValueForTenant(tenantID, jsonStr, tableName, fm.Column, fm.CipherAlg)
	case "encrypted":
		return db.encryptFieldValueForTenant(tenantID, fmt.Sprint(raw), tableName, fm.Column, fm.CipherAlg)
	case "lowercase":
		return strings.ToLower(fmt.Sprint(raw))
	case "uppercase":
		return strings.ToUpper(fmt.Sprint(raw))
	case "trim":
		return strings.TrimSpace(fmt.Sprint(raw))
	default:
		if fm.Encrypted {
			return db.encryptFieldValueForTenant(tenantID, fmt.Sprint(raw), tableName, fm.Column, fm.CipherAlg)
		}
		return raw
	}
}

func decodeCastValue(target reflect.Value, raw any, fm *fieldMeta, db *DB) {
	decodeCastValueWithTable(target, raw, fm, "", db)
}

func decodeCastValueWithTable(target reflect.Value, raw any, fm *fieldMeta, tableName string, db *DB) {
	decodeCastValueWithTenant(target, raw, fm, tableName, "", db)
}

func decodeCastValueWithTenant(target reflect.Value, raw any, fm *fieldMeta, tableName, tenantID string, db *DB) {
	if !target.CanSet() || raw == nil {
		return
	}
	switch fm.Cast {
	case "json":
		switch tv := raw.(type) {
		case string:
			if strings.TrimSpace(tv) == "" {
				return
			}
			ptr := reflect.New(target.Type())
			if err := json.Unmarshal([]byte(tv), ptr.Interface()); err == nil {
				target.Set(ptr.Elem())
			}
		default:
			b, err := json.Marshal(raw)
			if err == nil {
				ptr := reflect.New(target.Type())
				if json.Unmarshal(b, ptr.Interface()) == nil {
					target.Set(ptr.Elem())
				}
			}
		}
	case "encrypted_json":
		decrypted := db.decryptFieldValueForTenant(tenantID, fmt.Sprint(raw), tableName, fm.Column)
		if strings.TrimSpace(decrypted) == "" {
			return
		}
		ptr := reflect.New(target.Type())
		if err := json.Unmarshal([]byte(decrypted), ptr.Interface()); err == nil {
			target.Set(ptr.Elem())
		}
	case "encrypted":
		decrypted := db.decryptFieldValueForTenant(tenantID, fmt.Sprint(raw), tableName, fm.Column)
		assignReflectedValue(target, decrypted)
	case "lowercase":
		assignReflectedValue(target, strings.ToLower(fmt.Sprint(raw)))
	case "uppercase":
		assignReflectedValue(target, strings.ToUpper(fmt.Sprint(raw)))
	case "trim":
		assignReflectedValue(target, strings.TrimSpace(fmt.Sprint(raw)))
	default:
		if fm.Encrypted {
			decrypted := db.decryptFieldValueForTenant(tenantID, fmt.Sprint(raw), tableName, fm.Column)
			assignReflectedValue(target, decrypted)
			return
		}
		assignReflectedValue(target, raw)
	}
}

// AppendsProvider can be implemented by models to append computed virtual attributes during ToMap/ToJSON serialization.
type AppendsProvider interface {
	Appends() map[string]any
}

// ToMap serializes model into a map[string]any, omitting any fields tagged with `db:"hidden"`,
// recursively serializing any non-empty eager-loaded relationships (With), and merging Appends().
func ToMap[T any](model T) map[string]any {
	return toMapReflect(reflect.ValueOf(model))
}

func toMapReflect(rv reflect.Value) map[string]any {
	if !rv.IsValid() {
		return map[string]any{}
	}
	orig := rv
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return map[string]any{}
		}
		rv = rv.Elem()
	}
	if rv.Kind() == reflect.Map {
		out := make(map[string]any, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			out[fmt.Sprint(iter.Key().Interface())] = iter.Value().Interface()
		}
		return out
	}
	if rv.Kind() != reflect.Struct {
		return map[string]any{}
	}
	meta, err := inspectModelType(rv.Type())
	if err != nil || meta == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(meta.Fields)+len(meta.CountFields)+len(meta.Relations))
	for _, fm := range meta.Fields {
		if fm.Hidden {
			continue
		}
		fv := rv.FieldByIndex(fm.Index)
		if fv.Kind() == reflect.Pointer && fv.IsNil() {
			out[fm.Column] = nil
			continue
		}
		actual := fv
		for actual.Kind() == reflect.Pointer {
			actual = actual.Elem()
		}
		if t, ok := actual.Interface().(time.Time); ok {
			if t.IsZero() {
				out[fm.Column] = ""
			} else {
				out[fm.Column] = t.UTC().Format(time.RFC3339Nano)
			}
			continue
		}
		out[fm.Column] = actual.Interface()
	}
	for _, cf := range meta.CountFields {
		if cf.Hidden {
			continue
		}
		fv := rv.FieldByIndex(cf.Index)
		out[cf.Column] = fv.Interface()
	}
	// Include any non-empty hydrated relationships (from With(...))
	for _, rel := range meta.Relations {
		fv := rv.FieldByIndex(rel.Index)
		relKey := toSnakeCase(rel.StructFieldName)
		sf := rv.Type().FieldByIndex(rel.Index)
		if jt := strings.TrimSpace(strings.Split(sf.Tag.Get("json"), ",")[0]); jt != "" && jt != "-" {
			relKey = jt
		}
		switch fv.Kind() {
		case reflect.Slice:
			if fv.Len() > 0 {
				items := make([]map[string]any, fv.Len())
				for i := 0; i < fv.Len(); i++ {
					items[i] = toMapReflect(fv.Index(i))
				}
				out[relKey] = items
			}
		case reflect.Pointer:
			if !fv.IsNil() {
				out[relKey] = toMapReflect(fv.Elem())
			}
		case reflect.Map:
			if fv.Len() > 0 {
				out[relKey] = toMapReflect(fv)
			}
		}
	}
	if orig.IsValid() && orig.CanInterface() {
		if ap, ok := orig.Interface().(AppendsProvider); ok {
			for k, v := range ap.Appends() {
				out[k] = v
			}
			return out
		}
	}
	if rv.CanAddr() {
		if ap, ok := rv.Addr().Interface().(AppendsProvider); ok {
			for k, v := range ap.Appends() {
				out[k] = v
			}
			return out
		}
	}
	ptr := reflect.New(rv.Type())
	ptr.Elem().Set(rv)
	if ap, ok := ptr.Interface().(AppendsProvider); ok {
		for k, v := range ap.Appends() {
			out[k] = v
		}
	}
	return out
}

// SliceToMaps serializes a slice of models into []map[string]any respecting `db:"hidden"` and Appends().
func SliceToMaps[T any](models []T) []map[string]any {
	out := make([]map[string]any, len(models))
	for i, m := range models {
		out[i] = ToMap(m)
	}
	return out
}

// ToJSON serializes model to JSON bytes while omitting `db:"hidden"` fields and including Appends() attributes.
func ToJSON[T any](model T) ([]byte, error) {
	return json.Marshal(ToMap(model))
}

// ============================================================================
// Reactive Eloquent Live Query Subscriptions (Snapshot + Incremental Diffs)
// ============================================================================

// LiveQueryFilter defines a single comparison predicate inside a LiveQuerySpec.
type LiveQueryFilter struct {
	Column   string `json:"column"`
	Operator string `json:"operator,omitempty"` // "=", "!=", ">", ">=", "<", "<=", "IN", "NOT IN", "LIKE", "CONTAINS", "IS NULL", "IS NOT NULL"
	Value    any    `json:"value,omitempty"`
}

// LiveQuerySpec is a transport-serializable reactive Eloquent query specification
// supporting filters, sorting, pagination, eager loading (With), and relation counts (WithCount).
type LiveQuerySpec struct {
	SubscriptionID string            `json:"subscription_id,omitempty"`
	Table          string            `json:"table"`
	TenantID       string            `json:"tenant_id,omitempty"`
	Where          map[string]any    `json:"where,omitempty"`
	Filters        []LiveQueryFilter `json:"filters,omitempty"`
	OrderBy        string            `json:"order_by,omitempty"`
	OrderDesc      bool              `json:"order_desc,omitempty"`
	Limit          int               `json:"limit,omitempty"`
	Offset         int               `json:"offset,omitempty"`
	With           []string          `json:"with,omitempty"`
	WithCount      []string          `json:"with_count,omitempty"`
	WithTrashed    bool              `json:"with_trashed,omitempty"`
	AsOfTx         uint64            `json:"as_of_tx,omitempty"`
	AsOfTime       string            `json:"as_of_time,omitempty"`
}

// LiveQueryDelta represents the initial "snapshot" or an incremental "delta" emitted
// whenever a committed database transaction changes a LiveQuery's result set.
type LiveQueryDelta struct {
	SubscriptionID string           `json:"subscription_id"`
	Table          string           `json:"table"`
	Kind           string           `json:"kind"`                    // "snapshot" or "delta"
	Revision       uint64           `json:"revision"`                // monotonically increasing per subscription
	TriggerEvent   string           `json:"trigger_event,omitempty"` // e.g. "eloquent.mvc_workspaces.updated"
	Items          []map[string]any `json:"items"`                   // current ordered result set (db:hidden stripped, With & Appends included)
	Added          []map[string]any `json:"added,omitempty"`         // items newly entering the query result set
	Updated        []map[string]any `json:"updated,omitempty"`       // items still in the result set whose attributes/relations changed
	RemovedIDs     []string         `json:"removed_ids,omitempty"`   // primary key IDs that left the query result set
	Total          int              `json:"total"`
	Timestamp      time.Time        `json:"timestamp"`
}

// LiveQueryEvent represents a strongly typed reactive query notification for ModelQuery[T].Watch.
type LiveQueryEvent[T any] struct {
	Kind       string           `json:"kind"` // "snapshot" or "delta"
	Revision   uint64           `json:"revision"`
	Trigger    string           `json:"trigger,omitempty"`
	Items      []T              `json:"items"`
	Added      []T              `json:"added,omitempty"`
	Updated    []T              `json:"updated,omitempty"`
	RemovedIDs []string         `json:"removed_ids,omitempty"`
	Delta      LiveQueryDelta   `json:"delta"`
}

type liveQueryEvaluatorFunc func(ctx context.Context, db *DB, spec LiveQuerySpec) (items []map[string]any, watchedTables map[string]bool, err error)

// RegisterModel registers model T's schema, relations, casts, and Appends() on db
// so declarative LiveQuerySpec subscriptions for T's table execute through the typed ModelQuery[T] pipeline.
func RegisterModel[T any](db *DB) {
	registerModelEvaluator[T](db)
}

// TableNameOf returns the resolved database table name for struct model T.
func TableNameOf[T any]() string {
	var zero T
	meta, err := inspectModelType(reflect.TypeOf(zero))
	if err != nil || meta == nil {
		return ""
	}
	return meta.TableName
}

// PrimaryKeyValue extracts the primary key value of model T as a string.
func PrimaryKeyValue[T any](model T) string {
	meta, _ := inspectModelType(reflect.TypeOf(model))
	return extractModelID(model, meta)
}

func registerModelEvaluator[T any](db *DB) {
	if db == nil {
		return
	}
	var zero T
	meta, err := inspectModelType(reflect.TypeOf(zero))
	if err != nil || meta == nil || meta.TableName == "" {
		return
	}
	db.eloquentMu.RLock()
	_, exists := db.modelEvaluators[meta.TableName]
	db.eloquentMu.RUnlock()
	if exists {
		return
	}

	evalFn := func(ctx context.Context, targetDB *DB, spec LiveQuerySpec) ([]map[string]any, map[string]bool, error) {
		mq := &ModelQuery[T]{
			db:    targetDB,
			meta:  meta,
			table: meta.TableName,
		}
		if specTenant := strings.TrimSpace(spec.TenantID); specTenant != "" {
			if ctxTenant := CurrentTenantID(ctx); ctxTenant != "" && ctxTenant != specTenant && !IsRLSBypassed(ctx) {
				return nil, nil, fmt.Errorf("%w: LiveQuerySpec tenant %q conflicts with context tenant %q", ErrCrossTenantAccess, specTenant, ctxTenant)
			}
			mq = mq.ForTenant(specTenant)
		}
		if spec.WithTrashed {
			mq = mq.WithTrashed()
		}
		if spec.AsOfTx > 0 {
			mq = mq.AsOfTx(spec.AsOfTx)
		} else if strings.TrimSpace(spec.AsOfTime) != "" {
			tsStr := strings.TrimSpace(spec.AsOfTime)
			parsedTS, pErr := time.Parse(time.RFC3339Nano, tsStr)
			if pErr != nil {
				parsedTS, pErr = time.Parse(time.RFC3339, tsStr)
			}
			if pErr != nil {
				return nil, nil, fmt.Errorf("store: invalid as_of_time %q: %w", tsStr, pErr)
			}
			mq = mq.AsOfTime(parsedTS)
		}
		if len(spec.Where) > 0 {
			keys := make([]string, 0, len(spec.Where))
			for k := range spec.Where {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				mq = mq.WhereEq(k, spec.Where[k])
			}
		}
		for _, f := range spec.Filters {
			col := strings.TrimSpace(f.Column)
			if col == "" {
				continue
			}
			op := strings.TrimSpace(f.Operator)
			if op == "" {
				op = "="
			}
			mq = mq.Where(col, op, f.Value)
		}
		if len(spec.With) > 0 {
			mq = mq.With(spec.With...)
		}
		if len(spec.WithCount) > 0 {
			mq = mq.WithCount(spec.WithCount...)
		}
		if strings.TrimSpace(spec.OrderBy) != "" {
			mq = mq.OrderBy(strings.TrimSpace(spec.OrderBy), spec.OrderDesc)
		}
		if spec.Limit > 0 {
			mq = mq.Limit(spec.Limit)
		}
		if spec.Offset > 0 {
			mq = mq.Offset(spec.Offset)
		}
		rows, qErr := mq.WithoutEvents().Get(ctx)
		if qErr != nil {
			return nil, nil, qErr
		}
		watched := collectWatchedTablesForMeta(meta, spec.With, spec.WithCount)
		return SliceToMaps(rows), watched, nil
	}

	db.eloquentMu.Lock()
	if db.modelEvaluators == nil {
		db.modelEvaluators = make(map[string]liveQueryEvaluatorFunc)
	}
	db.modelEvaluators[meta.TableName] = evalFn
	db.eloquentMu.Unlock()
}

func collectWatchedTablesForMeta(meta *modelMeta, preloads []string, withCounts []string) map[string]bool {
	watched := make(map[string]bool)
	if meta == nil {
		return watched
	}
	watched[meta.TableName] = true
	allPaths := make([]string, 0, len(preloads)+len(withCounts))
	allPaths = append(allPaths, preloads...)
	allPaths = append(allPaths, withCounts...)
	for _, rawPath := range allPaths {
		curMeta := meta
		for _, seg := range strings.Split(rawPath, ".") {
			seg = strings.TrimSpace(seg)
			if seg == "" || curMeta == nil {
				break
			}
			rel := lookupRelationField(curMeta, seg)
			if rel == nil {
				break
			}
			if rel.RelTargetTable != "" {
				watched[rel.RelTargetTable] = true
			}
			if rel.PivotTable != "" {
				watched[rel.PivotTable] = true
			}
			if (rel.RelKind == relMorphToMany || rel.RelKind == relMorphedByMany) && rel.MorphName != "" {
				watched[pluralizeSnake(rel.MorphName)] = true
			}
			if rel.ThroughTable != "" {
				watched[rel.ThroughTable] = true
			}
			if rel.FieldType != nil {
				ft := rel.FieldType
				for ft.Kind() == reflect.Slice || ft.Kind() == reflect.Pointer {
					ft = ft.Elem()
				}
				if ft.Kind() == reflect.Struct {
					nextMeta, err := inspectModelType(ft)
					if err == nil && nextMeta != nil {
						if nextMeta.TableName != "" {
							watched[nextMeta.TableName] = true
						}
						curMeta = nextMeta
					} else {
						curMeta = nil
					}
				} else {
					curMeta = nil
				}
			} else {
				curMeta = nil
			}
		}
	}
	return watched
}

func computeLiveQueryDiff(
	subID, table, kind, trigger string,
	rev uint64,
	prevOrder []string,
	prevDigests map[string]string,
	nextItems []map[string]any,
) (delta LiveQueryDelta, nextOrder []string, nextDigests map[string]string, changed bool) {
	nextOrder = make([]string, 0, len(nextItems))
	nextDigests = make(map[string]string, len(nextItems))
	nextByID := make(map[string]map[string]any, len(nextItems))

	var added []map[string]any
	var updated []map[string]any
	var removedIDs []string

	for idx, item := range nextItems {
		id := ""
		if rawID, ok := item["id"]; ok && rawID != nil {
			id = strings.TrimSpace(fmt.Sprint(rawID))
		}
		if id == "" {
			id = fmt.Sprintf("__idx_%d", idx)
		}
		rawBytes, _ := json.Marshal(item)
		digest := string(rawBytes)
		nextOrder = append(nextOrder, id)
		nextDigests[id] = digest
		nextByID[id] = item

		if kind == "delta" {
			oldDigest, existed := prevDigests[id]
			if !existed {
				added = append(added, item)
			} else if oldDigest != digest {
				updated = append(updated, item)
			}
		}
	}

	if kind == "delta" {
		for _, oldID := range prevOrder {
			if _, stillPresent := nextByID[oldID]; !stillPresent {
				removedIDs = append(removedIDs, oldID)
			}
		}
		orderChanged := len(prevOrder) != len(nextOrder)
		if !orderChanged {
			for i := range prevOrder {
				if prevOrder[i] != nextOrder[i] {
					orderChanged = true
					break
				}
			}
		}
		changed = len(added) > 0 || len(updated) > 0 || len(removedIDs) > 0 || orderChanged
	} else {
		changed = true
	}

	if nextItems == nil {
		nextItems = []map[string]any{}
	}
	delta = LiveQueryDelta{
		SubscriptionID: subID,
		Table:          table,
		Kind:           kind,
		Revision:       rev,
		TriggerEvent:   trigger,
		Items:          nextItems,
		Added:          added,
		Updated:        updated,
		RemovedIDs:     removedIDs,
		Total:          len(nextItems),
		Timestamp:      time.Now().UTC(),
	}
	return delta, nextOrder, nextDigests, changed
}

// Watch starts a reactive live query subscription on mq, immediately invoking fn with the
// initial "snapshot" LiveQueryEvent[T] and subsequently invoking fn with incremental "delta"
// events (Added, Updated, RemovedIDs) whenever a committed transaction affects the query result set.
func (mq *ModelQuery[T]) Watch(ctx context.Context, fn func(ev LiveQueryEvent[T])) (func(), error) {
	db := mq.effectiveDB()
	if db == nil {
		return func() {}, ErrClosed
	}
	if fn == nil {
		return func() {}, nil
	}

	watchTenantID, rlsCol, enforced, rerr := mq.resolveRLSTenant(ctx)
	if rerr != nil {
		return func() {}, rerr
	}
	watchCtx := ctx
	if watchCtx == nil {
		watchCtx = context.Background()
	}
	if mq.withoutRLS {
		watchCtx = WithRLSBypass(watchCtx)
	} else if watchTenantID != "" {
		watchCtx = WithTenant(watchCtx, watchTenantID)
	}

	watchedTables := collectWatchedTablesForMeta(mq.meta, mq.preloads, mq.withCounts)
	watchedTables[mq.table] = true

	var mu sync.Mutex
	var rev uint64 = 1
	var prevOrder []string
	var prevDigests map[string]string
	var prevModels map[string]T

	extractID := func(m T, fallbackIdx int) string {
		if mq.meta != nil && mq.meta.PrimaryField != nil {
			rv := reflect.ValueOf(m)
			if rv.Kind() == reflect.Pointer && !rv.IsNil() {
				rv = rv.Elem()
			}
			if rv.Kind() == reflect.Struct {
				return strings.TrimSpace(fmt.Sprint(rv.FieldByIndex(mq.meta.PrimaryField.Index).Interface()))
			}
		}
		mp := ToMap(m)
		if rawID, ok := mp["id"]; ok && rawID != nil {
			return strings.TrimSpace(fmt.Sprint(rawID))
		}
		return fmt.Sprintf("__idx_%d", fallbackIdx)
	}

	initialModels, err := mq.WithoutEvents().Get(watchCtx)
	if err != nil {
		return func() {}, err
	}
	initialMaps := SliceToMaps(initialModels)
	snapDelta, nextOrder, nextDigests, _ := computeLiveQueryDiff("watch_"+mq.table, mq.table, "snapshot", "", rev, nil, nil, initialMaps)
	prevOrder = nextOrder
	prevDigests = nextDigests
	prevModels = make(map[string]T, len(initialModels))
	for i, m := range initialModels {
		prevModels[extractID(m, i)] = m
	}

	fn(LiveQueryEvent[T]{
		Kind:     "snapshot",
		Revision: rev,
		Items:    initialModels,
		Delta:    snapDelta,
	})

	unsub := db.ModelEvents().Subscribe("eloquent.*", func(_ context.Context, modelEv ModelEvent) {
		if !watchedTables[modelEv.Table] {
			return
		}
		if rlsCol != "" && (enforced || watchTenantID != "") {
			if modelEv.TenantID != "" && modelEv.TenantID != watchTenantID {
				return
			}
		}
		mu.Lock()
		curModels, qErr := mq.WithoutEvents().Get(watchCtx)
		if qErr != nil {
			mu.Unlock()
			return
		}
		curMaps := SliceToMaps(curModels)
		nextRev := rev + 1
		delta, ord, digs, changed := computeLiveQueryDiff("watch_"+mq.table, mq.table, "delta", modelEv.EventName, nextRev, prevOrder, prevDigests, curMaps)
		if !changed {
			mu.Unlock()
			return
		}
		var addedModels []T
		var updatedModels []T
		newModelsMap := make(map[string]T, len(curModels))
		for i, m := range curModels {
			id := extractID(m, i)
			newModelsMap[id] = m
			oldDig, existed := prevDigests[id]
			if !existed {
				addedModels = append(addedModels, m)
			} else if oldDig != digs[id] {
				updatedModels = append(updatedModels, m)
			}
		}
		rev = nextRev
		prevOrder = ord
		prevDigests = digs
		prevModels = newModelsMap
		mu.Unlock()

		fn(LiveQueryEvent[T]{
			Kind:       "delta",
			Revision:   nextRev,
			Trigger:    modelEv.EventName,
			Items:      curModels,
			Added:      addedModels,
			Updated:    updatedModels,
			RemovedIDs: delta.RemovedIDs,
			Delta:      delta,
		})
	})

	return unsub, nil
}

// LiveQueryHub manages declarative LiveQuerySpec subscriptions on a *DB instance.
type LiveQueryHub struct {
	db      *DB
	mu      sync.Mutex
	nextSeq uint64
}

// NewLiveQueryHub creates a new LiveQueryHub bound to db.
func NewLiveQueryHub(db *DB) *LiveQueryHub {
	return &LiveQueryHub{db: db}
}

func (h *LiveQueryHub) evaluateSpec(ctx context.Context, spec LiveQuerySpec) ([]map[string]any, map[string]bool, error) {
	if h == nil || h.db == nil {
		return nil, nil, ErrClosed
	}
	table := strings.TrimSpace(spec.Table)
	if table == "" {
		return nil, nil, ErrTableNotFound
	}
	h.db.eloquentMu.RLock()
	evalFn := h.db.modelEvaluators[table]
	h.db.eloquentMu.RUnlock()
	if evalFn != nil {
		return evalFn(ctx, h.db, spec)
	}

	// Fallback to untyped QueryBuilder if no struct model was registered for table
	specTenant := strings.TrimSpace(spec.TenantID)
	if ctxTenant := CurrentTenantID(ctx); ctxTenant != "" {
		if specTenant != "" && specTenant != ctxTenant && !IsRLSBypassed(ctx) {
			return nil, nil, fmt.Errorf("%w: LiveQuerySpec tenant %q conflicts with context tenant %q", ErrCrossTenantAccess, specTenant, ctxTenant)
		}
		if specTenant == "" {
			specTenant = ctxTenant
		}
	}
	var recs []Record
	var asOfTxPtr *uint64
	var asOfTimePtr *time.Time
	if spec.AsOfTx > 0 {
		cp := spec.AsOfTx
		asOfTxPtr = &cp
	} else if strings.TrimSpace(spec.AsOfTime) != "" {
		tsStr := strings.TrimSpace(spec.AsOfTime)
		parsedTS, pErr := time.Parse(time.RFC3339Nano, tsStr)
		if pErr != nil {
			parsedTS, pErr = time.Parse(time.RFC3339, tsStr)
		}
		if pErr != nil {
			return nil, nil, fmt.Errorf("store: invalid as_of_time %q: %w", tsStr, pErr)
		}
		asOfTimePtr = &parsedTS
	}
	readRunner := h.db.WithReadTx
	if asOfTxPtr != nil || asOfTimePtr != nil {
		readRunner = func(rCtx context.Context, fn func(tx *Tx) error) error {
			return h.db.WithHistoricalReadTx(rCtx, asOfTxPtr, asOfTimePtr, fn)
		}
	}
	err := readRunner(ctx, func(tx *Tx) error {
		qb := tx.Query(table)
		if specTenant != "" && !IsRLSBypassed(ctx) {
			qb = qb.Where(func(r Record) bool {
				if _, hasT := r["tenant_id"]; hasT {
					return strings.TrimSpace(r.String("tenant_id")) == specTenant
				}
				return spec.TenantID == ""
			})
		}
		if len(spec.Where) > 0 {
			keys := make([]string, 0, len(spec.Where))
			for k := range spec.Where {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				qb = qb.WhereEq(k, fmt.Sprint(spec.Where[k]))
			}
		}
		for _, f := range spec.Filters {
			col := strings.TrimSpace(f.Column)
			if col == "" {
				continue
			}
			op := strings.ToUpper(strings.TrimSpace(f.Operator))
			if op == "" {
				op = "="
			}
			val := f.Value
			qb = qb.Where(func(r Record) bool {
				return evaluateComparison(r[col], op, val)
			})
		}
		if strings.TrimSpace(spec.OrderBy) != "" {
			qb = qb.OrderBy(strings.TrimSpace(spec.OrderBy), spec.OrderDesc)
		}
		if spec.Limit > 0 {
			qb = qb.Limit(spec.Limit)
		}
		var qErr error
		recs, qErr = qb.All()
		return qErr
	})
	if err != nil {
		return nil, nil, err
	}
	if spec.Offset > 0 {
		if spec.Offset >= len(recs) {
			recs = nil
		} else {
			recs = recs[spec.Offset:]
		}
	}
	items := make([]map[string]any, len(recs))
	for i, r := range recs {
		items[i] = map[string]any(r.Clone())
	}
	return items, map[string]bool{table: true}, nil
}

// QuerySpec evaluates a declarative LiveQuerySpec (including optional AsOfTx or AsOfTime time-travel parameters,
// With eager loads, WithCount, Where/Filters, OrderBy, Limit, Offset, and WithTrashed) and returns the hydrated result maps.
func (h *LiveQueryHub) QuerySpec(ctx context.Context, spec LiveQuerySpec) ([]map[string]any, error) {
	items, _, err := h.evaluateSpec(ctx, spec)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []map[string]any{}
	}
	return items, nil
}

// Subscribe evaluates spec immediately to produce the initial "snapshot" LiveQueryDelta
// and registers a reactive listener on db.ModelEvents() that invokes onDelta with an
// incremental "delta" LiveQueryDelta whenever a committed transaction changes the query's result set.
func (h *LiveQueryHub) Subscribe(ctx context.Context, spec LiveQuerySpec, onDelta func(ctx context.Context, delta LiveQueryDelta)) (LiveQueryDelta, func(), error) {
	if h == nil || h.db == nil {
		return LiveQueryDelta{}, func() {}, ErrClosed
	}
	subID := strings.TrimSpace(spec.SubscriptionID)
	if subID == "" {
		h.mu.Lock()
		h.nextSeq++
		subID = fmt.Sprintf("lq_%d", h.nextSeq)
		h.mu.Unlock()
	}
	table := strings.TrimSpace(spec.Table)

	subTenant := strings.TrimSpace(spec.TenantID)
	if ctxTenant := CurrentTenantID(ctx); ctxTenant != "" {
		if subTenant != "" && subTenant != ctxTenant && !IsRLSBypassed(ctx) {
			return LiveQueryDelta{}, func() {}, fmt.Errorf("%w: LiveQuerySpec tenant %q conflicts with context tenant %q", ErrCrossTenantAccess, subTenant, ctxTenant)
		}
		if subTenant == "" {
			subTenant = ctxTenant
		}
	}
	subCtx := ctx
	if subCtx == nil {
		subCtx = context.Background()
	}
	if subTenant != "" {
		spec.TenantID = subTenant
		if !IsRLSBypassed(subCtx) {
			subCtx = WithTenant(subCtx, subTenant)
		}
	}

	initialItems, watchedTables, err := h.evaluateSpec(subCtx, spec)
	if err != nil {
		return LiveQueryDelta{}, func() {}, err
	}

	var stateMu sync.Mutex
	var rev uint64 = 1
	snapDelta, prevOrder, prevDigests, _ := computeLiveQueryDiff(subID, table, "snapshot", "", rev, nil, nil, initialItems)

	if onDelta == nil {
		return snapDelta, func() {}, nil
	}

	unsub := h.db.ModelEvents().Subscribe("eloquent.*", func(_ context.Context, modelEv ModelEvent) {
		if subTenant != "" && !IsRLSBypassed(subCtx) && modelEv.TenantID != "" && modelEv.TenantID != subTenant {
			return
		}
		stateMu.Lock()
		isWatched := watchedTables[modelEv.Table]
		if !isWatched {
			stateMu.Unlock()
			return
		}
		curItems, newWatched, qErr := h.evaluateSpec(subCtx, spec)
		if qErr != nil {
			stateMu.Unlock()
			return
		}
		for k, v := range newWatched {
			watchedTables[k] = v
		}
		nextRev := rev + 1
		delta, ord, digs, changed := computeLiveQueryDiff(subID, table, "delta", modelEv.EventName, nextRev, prevOrder, prevDigests, curItems)
		if !changed {
			stateMu.Unlock()
			return
		}
		rev = nextRev
		prevOrder = ord
		prevDigests = digs
		stateMu.Unlock()

		onDelta(subCtx, delta)
	})

	return snapDelta, unsub, nil
}

// CursorPaginateSpec defines a transport-serializable cursor pagination query over a LiveQuerySpec.
type CursorPaginateSpec struct {
	Query     LiveQuerySpec `json:"query"`
	Cursor    string        `json:"cursor,omitempty"`
	PerPage   int           `json:"per_page,omitempty"`
	Direction string        `json:"direction,omitempty"` // optional override: "next" or "prev"
}

// PluckSpec defines a transport-serializable pluck query over a LiveQuerySpec.
type PluckSpec struct {
	Query     LiveQuerySpec `json:"query"`
	Column    string        `json:"column"`
	KeyColumn string        `json:"key_column,omitempty"`
}

// StreamSpec defines a transport-serializable chunked streaming query over a LiveQuerySpec.
type StreamSpec struct {
	StreamID  string        `json:"stream_id,omitempty"`
	Query     LiveQuerySpec `json:"query"`
	ChunkSize int           `json:"chunk_size,omitempty"`
	ByID      bool          `json:"by_id,omitempty"`
	IDColumn  string        `json:"id_column,omitempty"`
	Desc      bool          `json:"desc,omitempty"`
}

// StreamChunkFrame represents a single streamed chunk frame emitted by LiveQueryHub.StreamSpec.
type StreamChunkFrame struct {
	StreamID  string           `json:"stream_id"`
	Table     string           `json:"table"`
	Page      int              `json:"page"`
	Items     []map[string]any `json:"items"`
	Count     int              `json:"count"`
	HasMore   bool             `json:"has_more"`
	Timestamp time.Time        `json:"timestamp"`
}

// StreamSummary summarizes a completed LiveQueryHub.StreamSpec execution.
type StreamSummary struct {
	StreamID    string `json:"stream_id"`
	Table       string `json:"table"`
	TotalItems  int    `json:"total_items"`
	TotalChunks int    `json:"total_chunks"`
}

// CursorPaginateSpec evaluates spec.Query and returns a bidirectional CursorPageResult[map[string]any]
// with composite (order_by, id) tie-breaking.
func (h *LiveQueryHub) CursorPaginateSpec(ctx context.Context, spec CursorPaginateSpec) (CursorPageResult[map[string]any], error) {
	if h == nil || h.db == nil {
		return CursorPageResult[map[string]any]{}, ErrClosed
	}
	perPage := spec.PerPage
	if perPage <= 0 {
		perPage = 20
	}
	pkCol := "id"
	orderCol := strings.TrimSpace(spec.Query.OrderBy)
	if orderCol == "" {
		orderCol = pkCol
	}
	orderDesc := spec.Query.OrderDesc

	qSpec := spec.Query
	qSpec.OrderBy = orderCol
	qSpec.OrderDesc = orderDesc
	items, _, err := h.evaluateSpec(ctx, qSpec)
	if err != nil {
		return CursorPageResult[map[string]any]{}, err
	}

	sort.SliceStable(items, func(i, j int) bool {
		cmp := compareValuesForSort(items[i][orderCol], items[j][orderCol])
		if cmp == 0 && orderCol != pkCol {
			cmp = compareValuesForSort(items[i][pkCol], items[j][pkCol])
		}
		if orderDesc {
			return cmp > 0
		}
		return cmp < 0
	})

	tok, hasCursor := DecodeCursorToken(spec.Cursor, orderCol, orderDesc)
	if dir := strings.TrimSpace(spec.Direction); dir != "" {
		tok.Direction = dir
	}

	compareMapToCursor := func(m map[string]any) int {
		cmp := compareValuesForSort(m[orderCol], tok.Value)
		if cmp == 0 && orderCol != pkCol {
			cmp = compareValuesForSort(m[pkCol], tok.ID)
		}
		if orderDesc {
			return -cmp
		}
		return cmp
	}

	var pageItems []map[string]any
	hasMore := false
	hasPrev := false

	if !hasCursor {
		hasMore = len(items) > perPage
		if hasMore {
			pageItems = items[:perPage]
		} else {
			pageItems = items
		}
		hasPrev = false
	} else if tok.Direction == "prev" {
		endIdx := len(items)
		for i, m := range items {
			if compareMapToCursor(m) >= 0 {
				endIdx = i
				break
			}
		}
		startIdx := endIdx - perPage
		if startIdx < 0 {
			startIdx = 0
		}
		pageItems = items[startIdx:endIdx]
		hasPrev = startIdx > 0
		hasMore = len(items) > endIdx
	} else {
		startIdx := len(items)
		for i, m := range items {
			if compareMapToCursor(m) > 0 {
				startIdx = i
				break
			}
		}
		if startIdx > len(items) {
			startIdx = len(items)
		}
		rem := items[startIdx:]
		hasMore = len(rem) > perPage
		if hasMore {
			pageItems = rem[:perPage]
		} else {
			pageItems = rem
		}
		hasPrev = startIdx > 0
	}
	if pageItems == nil {
		pageItems = []map[string]any{}
	}

	nextCursor := ""
	if hasMore && len(pageItems) > 0 {
		lastItem := pageItems[len(pageItems)-1]
		nextCursor = EncodeCursorToken(CursorToken{
			Column:    orderCol,
			Value:     lastItem[orderCol],
			ID:        fmt.Sprint(lastItem[pkCol]),
			Desc:      orderDesc,
			Direction: "next",
		})
	}
	prevCursor := ""
	if hasPrev && len(pageItems) > 0 {
		firstItem := pageItems[0]
		prevCursor = EncodeCursorToken(CursorToken{
			Column:    orderCol,
			Value:     firstItem[orderCol],
			ID:        fmt.Sprint(firstItem[pkCol]),
			Desc:      orderDesc,
			Direction: "prev",
		})
	}

	return CursorPageResult[map[string]any]{
		Items:      pageItems,
		PerPage:    perPage,
		NextCursor: nextCursor,
		PrevCursor: prevCursor,
		HasMore:    hasMore,
		HasPrev:    hasPrev,
	}, nil
}

// PluckSpec evaluates spec.Query and extracts either a []any slice of spec.Column
// or a map[string]any keyed by spec.KeyColumn when KeyColumn is non-empty.
func (h *LiveQueryHub) PluckSpec(ctx context.Context, spec PluckSpec) (any, error) {
	if h == nil || h.db == nil {
		return nil, ErrClosed
	}
	col := strings.TrimSpace(spec.Column)
	if col == "" {
		return nil, ErrSchemaViolation
	}
	items, _, err := h.evaluateSpec(ctx, spec.Query)
	if err != nil {
		return nil, err
	}
	keyCol := strings.TrimSpace(spec.KeyColumn)
	if keyCol != "" {
		out := make(map[string]any, len(items))
		for _, m := range items {
			out[fmt.Sprint(m[keyCol])] = m[col]
		}
		return out, nil
	}
	out := make([]any, 0, len(items))
	for _, m := range items {
		out = append(out, m[col])
	}
	return out, nil
}

// StreamSpec evaluates spec.Query in bounded chunks (using keyset ID seeking when spec.ByID is true)
// and invokes onChunk for each non-empty StreamChunkFrame.
func (h *LiveQueryHub) StreamSpec(ctx context.Context, spec StreamSpec, onChunk func(frame StreamChunkFrame) error) (StreamSummary, error) {
	if h == nil || h.db == nil {
		return StreamSummary{}, ErrClosed
	}
	streamID := strings.TrimSpace(spec.StreamID)
	if streamID == "" {
		h.mu.Lock()
		h.nextSeq++
		streamID = fmt.Sprintf("stream_%d", h.nextSeq)
		h.mu.Unlock()
	}
	table := strings.TrimSpace(spec.Query.Table)
	chunkSize := spec.ChunkSize
	if chunkSize <= 0 {
		chunkSize = 50
	}
	idCol := strings.TrimSpace(spec.IDColumn)
	if idCol == "" {
		idCol = "id"
	}

	summary := StreamSummary{
		StreamID: streamID,
		Table:    table,
	}

	if spec.ByID {
		var lastID any
		hasLast := false
		page := 1
		maxLimit := spec.Query.Limit

		for {
			if err := ctx.Err(); err != nil {
				return summary, err
			}
			batchSize := chunkSize
			if maxLimit > 0 {
				rem := maxLimit - summary.TotalItems
				if rem <= 0 {
					break
				}
				if batchSize > rem {
					batchSize = rem
				}
			}
			qSpec := spec.Query
			qSpec.OrderBy = idCol
			qSpec.OrderDesc = spec.Desc
			qSpec.Limit = 0
			qSpec.Filters = append([]LiveQueryFilter(nil), spec.Query.Filters...)
			if hasLast {
				qSpec.Offset = 0
				op := ">"
				if spec.Desc {
					op = "<"
				}
				qSpec.Filters = append(qSpec.Filters, LiveQueryFilter{
					Column:   idCol,
					Operator: op,
					Value:    lastID,
				})
			}
			allMatching, _, err := h.evaluateSpec(ctx, qSpec)
			if err != nil {
				return summary, err
			}
			if len(allMatching) == 0 {
				break
			}
			sort.SliceStable(allMatching, func(i, j int) bool {
				cmp := compareValuesForSort(allMatching[i][idCol], allMatching[j][idCol])
				if spec.Desc {
					return cmp > 0
				}
				return cmp < 0
			})
			hasMore := len(allMatching) > batchSize
			if maxLimit > 0 && summary.TotalItems+batchSize >= maxLimit {
				hasMore = false
			}
			batch := allMatching
			if len(batch) > batchSize {
				batch = batch[:batchSize]
			}
			lastID = batch[len(batch)-1][idCol]
			hasLast = true

			summary.TotalItems += len(batch)
			summary.TotalChunks++
			if onChunk != nil {
				frame := StreamChunkFrame{
					StreamID:  streamID,
					Table:     table,
					Page:      page,
					Items:     batch,
					Count:     len(batch),
					HasMore:   hasMore,
					Timestamp: time.Now().UTC(),
				}
				if err := onChunk(frame); err != nil {
					if errors.Is(err, ErrStopChunk) {
						return summary, nil
					}
					return summary, err
				}
			}
			page++
			if !hasMore {
				break
			}
		}
		return summary, nil
	}

	// Offset-based chunking
	allItems, _, err := h.evaluateSpec(ctx, spec.Query)
	if err != nil {
		return summary, err
	}
	page := 1
	for start := 0; start < len(allItems); start += chunkSize {
		if err := ctx.Err(); err != nil {
			return summary, err
		}
		end := start + chunkSize
		if end > len(allItems) {
			end = len(allItems)
		}
		batch := allItems[start:end]
		hasMore := end < len(allItems)
		summary.TotalItems += len(batch)
		summary.TotalChunks++
		if onChunk != nil {
			frame := StreamChunkFrame{
				StreamID:  streamID,
				Table:     table,
				Page:      page,
				Items:     batch,
				Count:     len(batch),
				HasMore:   hasMore,
				Timestamp: time.Now().UTC(),
			}
			if err := onChunk(frame); err != nil {
				if errors.Is(err, ErrStopChunk) {
					return summary, nil
				}
				return summary, err
			}
		}
		page++
	}
	return summary, nil
}


