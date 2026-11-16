package config

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Version identifies the configuration live diff, guarded reload/rollback, and lock-free typed view generation.
const Version = "0.2.0"

// ErrNoRollbackHistory is returned when Rollback is called with an empty snapshot history stack.
var ErrNoRollbackHistory = errors.New("config: no previous snapshot available for rollback")

// DiffKind classifies how a leaf configuration key changed between two Snapshots.
type DiffKind string

const (
	DiffAdded    DiffKind = "added"
	DiffModified DiffKind = "modified"
	DiffRemoved  DiffKind = "removed"
)

// FieldDiff describes a single added, modified, or removed leaf configuration entry
// with automatic secret redaction on OldRedacted and NewRedacted.
type FieldDiff struct {
	Key         string   `json:"key"`
	Path        string   `json:"path,omitempty"`
	Kind        DiffKind `json:"kind"`
	OldRedacted string   `json:"old_value,omitempty"`
	NewRedacted string   `json:"new_value,omitempty"`
	Sensitive   bool     `json:"sensitive"`
}

// SnapshotDiff summarizes the structural delta from FromVersion to ToVersion.
type SnapshotDiff struct {
	FromVersion uint64      `json:"from_version"`
	ToVersion   uint64      `json:"to_version"`
	Changes     []FieldDiff `json:"changes"`
}

// HasChanges reports whether at least one key was added, modified, or removed.
func (d SnapshotDiff) HasChanges() bool {
	return len(d.Changes) > 0
}

// TouchesPrefix reports whether any changed key or canonical dot-path falls under prefix.
func (d SnapshotDiff) TouchesPrefix(prefix string) bool {
	if len(d.Changes) == 0 {
		return false
	}
	trimmed := strings.TrimSpace(prefix)
	if trimmed == "" {
		return true
	}
	normPrefix := normalizeFlatKey(trimmed)
	dotSegs := splitPathSegments(trimmed)
	dotPrefix := joinCanonicalPath(dotSegs)

	for _, ch := range d.Changes {
		if normPrefix != "" && (ch.Key == normPrefix || strings.HasPrefix(ch.Key, normPrefix+"_")) {
			return true
		}
		if dotPrefix != "" && (ch.Path == dotPrefix || strings.HasPrefix(ch.Path, dotPrefix+".")) {
			return true
		}
	}
	return false
}

func formatRedactedEntry(e entry, sensitive bool) string {
	if e.kind == KindMissing || e.kind == KindNull {
		return ""
	}
	if sensitive {
		if e.str == "" && len(e.sliceVal) == 0 && len(e.mapVal) == 0 {
			return ""
		}
		return RedactedMask
	}
	return e.str
}

// DiffSnapshots computes a deterministic, sorted, secret-redacted structural delta
// between oldSnap and newSnap. Sensitive keys never expose raw secret values.
func DiffSnapshots(oldSnap, newSnap *Snapshot) SnapshotDiff {
	var out SnapshotDiff
	if oldSnap != nil {
		out.FromVersion = oldSnap.Version()
	}
	if newSnap != nil {
		out.ToVersion = newSnap.Version()
	}
	if oldSnap == nil && newSnap == nil {
		return out
	}

	keysMap := make(map[string]struct{})
	if oldSnap != nil {
		for k := range oldSnap.flat {
			keysMap[k] = struct{}{}
		}
	}
	if newSnap != nil {
		for k := range newSnap.flat {
			keysMap[k] = struct{}{}
		}
	}
	sortedKeys := make([]string, 0, len(keysMap))
	for k := range keysMap {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Strings(sortedKeys)

	for _, k := range sortedKeys {
		var oldE, newE entry
		var hasOld, hasNew bool
		if oldSnap != nil {
			oldE, hasOld = oldSnap.flat[k]
		}
		if newSnap != nil {
			newE, hasNew = newSnap.flat[k]
		}
		if hasOld && hasNew && entriesEqual(oldE, newE) {
			continue
		}
		sens := IsSensitiveKey(k) || (hasOld && oldE.sensitive) || (hasNew && newE.sensitive)
		path := newE.dotPath
		if path == "" {
			path = oldE.dotPath
		}
		switch {
		case !hasOld && hasNew:
			out.Changes = append(out.Changes, FieldDiff{
				Key:         k,
				Path:        path,
				Kind:        DiffAdded,
				NewRedacted: formatRedactedEntry(newE, sens),
				Sensitive:   sens,
			})
		case hasOld && !hasNew:
			out.Changes = append(out.Changes, FieldDiff{
				Key:         k,
				Path:        path,
				Kind:        DiffRemoved,
				OldRedacted: formatRedactedEntry(oldE, sens),
				Sensitive:   sens,
			})
		default:
			out.Changes = append(out.Changes, FieldDiff{
				Key:         k,
				Path:        path,
				Kind:        DiffModified,
				OldRedacted: formatRedactedEntry(oldE, sens),
				NewRedacted: formatRedactedEntry(newE, sens),
				Sensitive:   sens,
			})
		}
	}
	return out
}

// AdmissionHook inspects a candidate configuration Snapshot and its structural diff
// prior to activation. Returning a non-nil error aborts activation and preserves
// the currently active Snapshot without exposing partial state.
type AdmissionHook func(ctx context.Context, prev, candidate *Snapshot, diff SnapshotDiff) error

type rollbackEntry struct {
	snap    *Snapshot
	sources []Source
}

type prefixSubscriber struct {
	id     uint64
	prefix string
	fn     func(SnapshotDiff)
}

// GuardedReloader coordinates pre-activation admission hooks, prefix-filtered change
// notifications, and bounded atomic multi-version Rollback over a *Config.
type GuardedReloader struct {
	cfg        *Config
	mu         sync.Mutex
	maxHistory int
	history    []rollbackEntry
	hooks      []AdmissionHook
	nextSubID  uint64
	subs       []prefixSubscriber
}

// NewGuardedReloader constructs a GuardedReloader retaining up to maxHistory prior Snapshots.
func NewGuardedReloader(cfg *Config, maxHistory int) *GuardedReloader {
	if maxHistory <= 0 {
		maxHistory = 16
	}
	return &GuardedReloader{
		cfg:        cfg,
		maxHistory: maxHistory,
	}
}

// RegisterAdmissionHook appends a pre-activation AdmissionHook.
func (gr *GuardedReloader) RegisterAdmissionHook(hook AdmissionHook) {
	if gr == nil || hook == nil {
		return
	}
	gr.mu.Lock()
	gr.hooks = append(gr.hooks, hook)
	gr.mu.Unlock()
}

// SubscribePrefix registers a listener invoked only when a reload or rollback modifies
// at least one key under prefix. Calling the returned function unsubscribes it.
func (gr *GuardedReloader) SubscribePrefix(prefix string, fn func(SnapshotDiff)) func() {
	if gr == nil || fn == nil {
		return func() {}
	}
	gr.mu.Lock()
	gr.nextSubID++
	id := gr.nextSubID
	gr.subs = append(gr.subs, prefixSubscriber{id: id, prefix: prefix, fn: fn})
	gr.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			gr.mu.Lock()
			defer gr.mu.Unlock()
			for i, s := range gr.subs {
				if s.id == id {
					gr.subs = append(gr.subs[:i], gr.subs[i+1:]...)
					break
				}
			}
		})
	}
}

// HistoryDepth returns the number of prior Snapshots currently retained for Rollback.
func (gr *GuardedReloader) HistoryDepth() int {
	if gr == nil {
		return 0
	}
	gr.mu.Lock()
	defer gr.mu.Unlock()
	return len(gr.history)
}

// ReloadOrReplace evaluates either the Config's existing Sources (when len(newSources) == 0)
// or newSources, executes Schema validation plus all registered AdmissionHooks BEFORE
// swapping the active Snapshot, pushes the previous Snapshot onto the rollback stack,
// and notifies matching prefix subscribers.
func (gr *GuardedReloader) ReloadOrReplace(ctx context.Context, newSources ...Source) (SnapshotDiff, error) {
	if gr == nil || gr.cfg == nil {
		return SnapshotDiff{}, errors.New("config: nil GuardedReloader or Config")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	root := gr.cfg.rootConfig()

	gr.mu.Lock()
	hooks := append([]AdmissionHook(nil), gr.hooks...)
	gr.mu.Unlock()

	root.mu.Lock()
	if root.closed {
		root.mu.Unlock()
		return SnapshotDiff{}, fmt.Errorf("config: cannot reload closed Config")
	}
	prevSources := append([]Source(nil), root.sources...)
	evalSources := prevSources
	if len(newSources) > 0 {
		evalSources = append([]Source(nil), newSources...)
	}
	opts := root.opts
	manualSens := cloneBoolMap(root.manualSens)
	prevSnap := root.snap.Load()
	nextVer := prevSnap.Version() + 1

	candidate, err := evaluateCandidateWithManualSens(ctx, opts, evalSources, manualSens, nextVer)
	if err != nil {
		root.mu.Unlock()
		return SnapshotDiff{}, err
	}

	diff := DiffSnapshots(prevSnap, candidate)
	for _, hook := range hooks {
		if err := hook(ctx, prevSnap, candidate, diff); err != nil {
			root.mu.Unlock()
			return SnapshotDiff{}, fmt.Errorf("config: admission hook rejected candidate v%d: %w", nextVer, err)
		}
	}

	changedKeys := ComputeChangedKeys(prevSnap, candidate)
	if len(newSources) > 0 {
		root.sources = evalSources
	}
	root.snap.Store(candidate)
	cfgListeners := append([]listenerEntry(nil), root.listeners...)
	root.mu.Unlock()

	gr.mu.Lock()
	if len(gr.history) >= gr.maxHistory {
		copy(gr.history, gr.history[1:])
		gr.history[len(gr.history)-1] = rollbackEntry{snap: prevSnap, sources: prevSources}
	} else {
		gr.history = append(gr.history, rollbackEntry{snap: prevSnap, sources: prevSources})
	}
	subs := append([]prefixSubscriber(nil), gr.subs...)
	gr.mu.Unlock()

	gr.dispatchNotifications(prevSnap, candidate, changedKeys, diff, cfgListeners, subs)
	return diff, nil
}

// Rollback atomically restores the most recent prior Snapshot (assigning a monotonically
// higher Snapshot.Version so lock-free LiveStruct caches observe the rollback immediately).
func (gr *GuardedReloader) Rollback(ctx context.Context) (*Snapshot, error) {
	if gr == nil || gr.cfg == nil {
		return nil, errors.New("config: nil GuardedReloader or Config")
	}
	_ = ctx
	root := gr.cfg.rootConfig()

	gr.mu.Lock()
	if len(gr.history) == 0 {
		gr.mu.Unlock()
		return nil, ErrNoRollbackHistory
	}
	target := gr.history[len(gr.history)-1]
	gr.history = gr.history[:len(gr.history)-1]
	subs := append([]prefixSubscriber(nil), gr.subs...)
	gr.mu.Unlock()

	root.mu.Lock()
	if root.closed {
		root.mu.Unlock()
		return nil, fmt.Errorf("config: cannot rollback closed Config")
	}
	curSnap := root.snap.Load()
	restored := cloneSnapshotWithVersion(target.snap, curSnap.Version()+1)
	changedKeys := ComputeChangedKeys(curSnap, restored)
	diff := DiffSnapshots(curSnap, restored)
	root.sources = append([]Source(nil), target.sources...)
	root.snap.Store(restored)
	cfgListeners := append([]listenerEntry(nil), root.listeners...)
	root.mu.Unlock()

	gr.dispatchNotifications(curSnap, restored, changedKeys, diff, cfgListeners, subs)
	return restored, nil
}

func cloneSnapshotWithVersion(src *Snapshot, newVersion uint64) *Snapshot {
	if src == nil {
		return newEmptySnapshot(newVersion)
	}
	cp := *src
	cp.version = newVersion
	return &cp
}

func (gr *GuardedReloader) dispatchNotifications(oldSnap, newSnap *Snapshot, changedKeys []string, diff SnapshotDiff, cfgListeners []listenerEntry, subs []prefixSubscriber) {
	if len(changedKeys) > 0 && len(cfgListeners) > 0 {
		ev := ChangeEvent{
			Old:         oldSnap,
			New:         newSnap,
			ChangedKeys: changedKeys,
		}
		for _, l := range cfgListeners {
			if l.fn != nil {
				l.fn(ev)
			}
		}
	}
	if diff.HasChanges() && len(subs) > 0 {
		for _, s := range subs {
			if s.fn != nil && diff.TouchesPrefix(s.prefix) {
				s.fn(diff)
			}
		}
	}
}

// =============================================================================
// Lock-Free Zero-Allocation Hot-Path LiveStruct[T] View
// =============================================================================

type liveStructState[T any] struct {
	version uint64
	val     T
}

// LiveStruct maintains a pre-decoded, immutable typed struct view over a *Config
// backed by an atomic.Pointer. Hot-path Load() executes in O(1) with 0 heap allocations
// whenever the underlying Config Snapshot.Version() has not changed, and automatically
// refreshes when Reload, Replace, GuardedReloader, or Rollback advances the version.
type LiveStruct[T any] struct {
	cfg     *Config
	prefix  string
	opts    []DecodeOption
	cached  atomic.Pointer[liveStructState[T]]
	errMu   sync.RWMutex
	lastErr error
}

// NewLiveStruct decodes the initial Snapshot into T and returns a lock-free LiveStruct[T].
func NewLiveStruct[T any](cfg *Config, prefix string, opts ...DecodeOption) (*LiveStruct[T], error) {
	if cfg == nil {
		return nil, &DecodeError{Code: ErrCodeDecodeTarget, Message: "nil *Config"}
	}
	snap := cfg.Snapshot()
	val, err := DecodeSnapshot[T](snap, prefix, opts...)
	if err != nil {
		return nil, err
	}
	ls := &LiveStruct[T]{
		cfg:    cfg,
		prefix: prefix,
		opts:   append([]DecodeOption(nil), opts...),
	}
	ls.cached.Store(&liveStructState[T]{
		version: snap.Version(),
		val:     val,
	})
	return ls, nil
}

// Load returns the decoded struct T for the active Snapshot with 0 allocations on cache hit.
// If a newer Snapshot fails struct decoding, Load retains the last-known-good T and records LastError.
func (ls *LiveStruct[T]) Load() T {
	cur := ls.cached.Load()
	snap := ls.cfg.Snapshot()
	if cur != nil && cur.version == snap.Version() {
		return cur.val
	}
	val, err := DecodeSnapshot[T](snap, ls.prefix, ls.opts...)
	if err != nil {
		ls.errMu.Lock()
		ls.lastErr = err
		ls.errMu.Unlock()
		if cur != nil {
			return cur.val
		}
		var zero T
		return zero
	}
	next := &liveStructState[T]{
		version: snap.Version(),
		val:     val,
	}
	ls.cached.Store(next)
	ls.errMu.Lock()
	ls.lastErr = nil
	ls.errMu.Unlock()
	return next.val
}

// LastError returns the most recent struct decode error observed during lazy refresh, if any.
func (ls *LiveStruct[T]) LastError() error {
	ls.errMu.RLock()
	defer ls.errMu.RUnlock()
	return ls.lastErr
}
