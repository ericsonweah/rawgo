package reconcile

import (
	"container/heap"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Kubernetes-style ResourceStore, Finalizer, GarbageCollector, and WorkQueue errors.
var (
	ErrConflictResourceVersion = errors.New("reconcile: optimistic concurrency conflict on ResourceVersion")
	ErrResourceAlreadyExists   = errors.New("reconcile: resource already exists")
	ErrResourceNotFound        = errors.New("reconcile: resource not found")
	ErrWorkQueueShutDown       = errors.New("reconcile: rate-limiting workqueue is shut down")
)

// DeletionPropagation specifies how dependent child resources are handled when an owner is deleted.
type DeletionPropagation string

const (
	// PropagationBackground purges the owner once its own finalizers complete and lets
	// RunGarbageCollector cascade-delete orphaned dependents asynchronously.
	PropagationBackground DeletionPropagation = "Background"
	// PropagationForeground attaches ForegroundDeletionFinalizer to the owner, cascade-deletes
	// dependents, and retains the owner until all BlockOwnerDeletion dependents are purged.
	PropagationForeground DeletionPropagation = "Foreground"
	// PropagationOrphan attaches OrphanDeletionFinalizer to the owner, strips the owner's
	// OwnerReference from dependents without deleting them, and then purges the owner.
	PropagationOrphan DeletionPropagation = "Orphan"
)

const (
	// ForegroundDeletionFinalizer blocks owner removal until all BlockOwnerDeletion dependents are gone.
	ForegroundDeletionFinalizer = "foregroundDeletion"
	// OrphanDeletionFinalizer blocks owner removal until dependent OwnerReferences are detached.
	OrphanDeletionFinalizer = "orphan"
)

// OwnerReference identifies an owning parent resource for cascading garbage collection.
type OwnerReference struct {
	APIVersion         string `json:"apiVersion,omitempty"`
	Kind               string `json:"kind"`
	Name               string `json:"name"`
	UID                string `json:"uid"`
	Controller         bool   `json:"controller,omitempty"`
	BlockOwnerDeletion bool   `json:"blockOwnerDeletion,omitempty"`
}

// ResourceCondition represents a Kubernetes-style status condition entry on a ResourceObject.
type ResourceCondition struct {
	Type               string    `json:"type"`
	Status             string    `json:"status"`
	Reason             string    `json:"reason,omitempty"`
	Message            string    `json:"message,omitempty"`
	ObservedGeneration int64     `json:"observedGeneration,omitempty"`
	LastTransitionTime time.Time `json:"lastTransitionTime,omitempty"`
}

// ResourceStatus holds observed controller status (separate from desired Spec),
// including ObservedGeneration to detect whether the latest Spec Generation has been reconciled.
type ResourceStatus struct {
	ObservedGeneration int64               `json:"observedGeneration"`
	Phase              string              `json:"phase,omitempty"`
	Conditions         []ResourceCondition `json:"conditions,omitempty"`
	Data               map[string]any      `json:"data,omitempty"`
}

// ResourceObject is a Kubernetes-style desired/observed state resource envelope with
// optimistic concurrency (`ResourceVersion`), `Generation` vs `Status.ObservedGeneration`,
// `Finalizers`, `DeletionTimestamp`, and `OwnerReferences`.
type ResourceObject struct {
	APIVersion        string              `json:"apiVersion,omitempty"`
	Namespace         string              `json:"namespace"`
	Kind              string              `json:"kind"`
	Name              string              `json:"name"`
	UID               string              `json:"uid"`
	ResourceVersion   uint64              `json:"resourceVersion"`
	Generation        int64               `json:"generation"`
	Labels            map[string]string   `json:"labels,omitempty"`
	Annotations       map[string]string   `json:"annotations,omitempty"`
	Finalizers        []string            `json:"finalizers,omitempty"`
	OwnerReferences   []OwnerReference    `json:"ownerReferences,omitempty"`
	CreationTimestamp time.Time           `json:"creationTimestamp"`
	DeletionTimestamp *time.Time          `json:"deletionTimestamp,omitempty"`
	DeletionPolicy    DeletionPropagation `json:"deletionPolicy,omitempty"`
	Spec              map[string]any      `json:"spec,omitempty"`
	Status            ResourceStatus      `json:"status"`
}

// Key returns the canonical reconcile.Key (Namespace/Kind/Name) for r.
func (r ResourceObject) Key() Key {
	ns := strings.TrimSpace(r.Namespace)
	if ns == "" {
		ns = "default"
	}
	return NewKey(ns, r.Kind, r.Name)
}

// NeedsReconciliation reports whether the resource is terminating or its Status.ObservedGeneration
// lags behind its desired Spec Generation.
func (r ResourceObject) NeedsReconciliation() bool {
	return r.DeletionTimestamp != nil || r.Status.ObservedGeneration < r.Generation
}

// HasFinalizer reports whether name is present in r.Finalizers.
func (r *ResourceObject) HasFinalizer(name string) bool {
	return hasFinalizerSlice(r.Finalizers, name)
}

// AddFinalizer appends name to r.Finalizers if not already present, returning true if added.
func (r *ResourceObject) AddFinalizer(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || hasFinalizerSlice(r.Finalizers, name) {
		return false
	}
	r.Finalizers = append(r.Finalizers, name)
	return true
}

// RemoveFinalizer removes name from r.Finalizers if present, returning true if removed.
func (r *ResourceObject) RemoveFinalizer(name string) bool {
	name = strings.TrimSpace(name)
	out := make([]string, 0, len(r.Finalizers))
	removed := false
	for _, f := range r.Finalizers {
		if f == name {
			removed = true
			continue
		}
		out = append(out, f)
	}
	if removed {
		r.Finalizers = out
	}
	return removed
}

// Clone returns a deep copy of r.
func (r ResourceObject) Clone() ResourceObject {
	cp := r
	if r.Labels != nil {
		cp.Labels = make(map[string]string, len(r.Labels))
		for k, v := range r.Labels {
			cp.Labels[k] = v
		}
	}
	if r.Annotations != nil {
		cp.Annotations = make(map[string]string, len(r.Annotations))
		for k, v := range r.Annotations {
			cp.Annotations[k] = v
		}
	}
	if r.Finalizers != nil {
		cp.Finalizers = append([]string(nil), r.Finalizers...)
	}
	if r.OwnerReferences != nil {
		cp.OwnerReferences = append([]OwnerReference(nil), r.OwnerReferences...)
	}
	if r.DeletionTimestamp != nil {
		ts := *r.DeletionTimestamp
		cp.DeletionTimestamp = &ts
	}
	cp.Spec = cloneAnyMapDeep(r.Spec)
	cp.Status = cloneResourceStatus(r.Status)
	return cp
}

func cloneResourceStatus(st ResourceStatus) ResourceStatus {
	cp := st
	if st.Conditions != nil {
		cp.Conditions = append([]ResourceCondition(nil), st.Conditions...)
	}
	cp.Data = cloneAnyMapDeep(st.Data)
	return cp
}

func cloneAnyMapDeep(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		switch tv := v.(type) {
		case map[string]any:
			out[k] = cloneAnyMapDeep(tv)
		case []any:
			sl := make([]any, len(tv))
			copy(sl, tv)
			out[k] = sl
		case []string:
			out[k] = append([]string(nil), tv...)
		default:
			out[k] = v
		}
	}
	return out
}

func hasFinalizerSlice(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func dedupeFinalizers(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, raw := range in {
		f := strings.TrimSpace(raw)
		if f != "" && !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

var uidSeqCounter atomic.Uint64

func generateResourceUID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return fmt.Sprintf("uid-%s-%d", hex.EncodeToString(b[:]), uidSeqCounter.Add(1))
	}
	return fmt.Sprintf("uid-fallback-%d", uidSeqCounter.Add(1))
}

// ============================================================================
// 1. ResourceStore (Optimistic CAS, Generation/ObservedGeneration, Finalizers)
// ============================================================================

// ResourceEventType classifies mutations on a ResourceStore.
type ResourceEventType string

const (
	ResourceEventAdded    ResourceEventType = "ADDED"
	ResourceEventModified ResourceEventType = "MODIFIED"
	ResourceEventDeleted  ResourceEventType = "DELETED"
)

// ResourceEvent is delivered to watchers registered on a ResourceStore.
type ResourceEvent struct {
	Type   ResourceEventType
	Key    Key
	Object ResourceObject
}

// FinalizerFunc executes external cleanup for a named finalizer when DeletionTimestamp != nil.
// Returning nil indicates cleanup succeeded and the finalizer may be removed from Finalizers.
type FinalizerFunc func(ctx context.Context, obj *ResourceObject) error

// DeleteOptions configures ResourceStore.Delete.
type DeleteOptions struct {
	PropagationPolicy          DeletionPropagation
	PreconditionUID            string
	PreconditionResourceVerion uint64
}

// DeleteOption customizes DeleteOptions.
type DeleteOption func(*DeleteOptions)

// WithPropagationPolicy sets Foreground, Background, or Orphan cascading deletion semantics.
func WithPropagationPolicy(policy DeletionPropagation) DeleteOption {
	return func(o *DeleteOptions) {
		o.PropagationPolicy = policy
	}
}

// WithDeletePreconditionUID requires the target resource's UID to match uid before deleting.
func WithDeletePreconditionUID(uid string) DeleteOption {
	return func(o *DeleteOptions) {
		o.PreconditionUID = strings.TrimSpace(uid)
	}
}

// WithDeletePreconditionRV requires the target resource's ResourceVersion to match rv before deleting.
func WithDeletePreconditionRV(rv uint64) DeleteOption {
	return func(o *DeleteOptions) {
		o.PreconditionResourceVerion = rv
	}
}

type storeWatcher struct {
	id uint64
	fn func(ResourceEvent)
}

// ResourceStore is a thread-safe Kubernetes-style desired-state store enforcing monotonic
// ResourceVersion optimistic concurrency (CAS), Generation vs. Status.ObservedGeneration
// tracking, and DeletionTimestamp finalizer retention.
type ResourceStore struct {
	mu         sync.RWMutex
	clock      Clock
	nextRV     uint64
	objects    map[Key]ResourceObject
	finalizers map[string]FinalizerFunc

	watchMu    sync.RWMutex
	nextWatch  uint64
	watchers   map[uint64]func(ResourceEvent)
}

// NewResourceStore creates a new ResourceStore using clk (defaults to RealClock{} if nil).
func NewResourceStore(clk ...Clock) *ResourceStore {
	var c Clock = RealClock{}
	if len(clk) > 0 && clk[0] != nil {
		c = clk[0]
	}
	return &ResourceStore{
		clock:      c,
		objects:    make(map[Key]ResourceObject),
		finalizers: make(map[string]FinalizerFunc),
		watchers:   make(map[uint64]func(ResourceEvent)),
	}
}

// CurrentResourceVersion returns the latest monotonic ResourceVersion assigned by the store.
func (s *ResourceStore) CurrentResourceVersion() uint64 {
	s.mu.RLock()
	rv := s.nextRV
	s.mu.RUnlock()
	return rv
}

// Watch subscribes fn to store mutation events and returns an unsubscribe function.
func (s *ResourceStore) Watch(fn func(ResourceEvent)) (unsubscribe func()) {
	if fn == nil {
		return func() {}
	}
	s.watchMu.Lock()
	s.nextWatch++
	id := s.nextWatch
	s.watchers[id] = fn
	s.watchMu.Unlock()
	return func() {
		s.watchMu.Lock()
		delete(s.watchers, id)
		s.watchMu.Unlock()
	}
}

func (s *ResourceStore) emit(ev ResourceEvent) {
	s.watchMu.RLock()
	cbs := make([]func(ResourceEvent), 0, len(s.watchers))
	for _, fn := range s.watchers {
		cbs = append(cbs, fn)
	}
	s.watchMu.RUnlock()
	for _, fn := range cbs {
		fn(ev)
	}
}

// RegisterFinalizer registers a named FinalizerFunc hook on the store.
func (s *ResourceStore) RegisterFinalizer(name string, fn FinalizerFunc) {
	name = strings.TrimSpace(name)
	if name == "" || fn == nil {
		return
	}
	s.mu.Lock()
	s.finalizers[name] = fn
	s.mu.Unlock()
}

// Create inserts a new ResourceObject with Generation = 1 and a monotonic ResourceVersion.
func (s *ResourceStore) Create(obj ResourceObject) (ResourceObject, error) {
	if strings.TrimSpace(obj.Namespace) == "" {
		obj.Namespace = "default"
	}
	key := obj.Key()
	if err := key.Valid(); err != nil || strings.TrimSpace(obj.Kind) == "" {
		return ResourceObject{}, fmt.Errorf("%w: Kind and Name are required", ErrInvalidKey)
	}

	s.mu.Lock()
	if _, exists := s.objects[key]; exists {
		s.mu.Unlock()
		return ResourceObject{}, fmt.Errorf("%w: %s", ErrResourceAlreadyExists, key.String())
	}
	s.nextRV++
	stored := obj.Clone()
	stored.Namespace = key.Namespace
	stored.Kind = key.Kind
	stored.Name = key.Name
	if strings.TrimSpace(stored.UID) == "" {
		stored.UID = generateResourceUID()
	}
	stored.Finalizers = dedupeFinalizers(stored.Finalizers)
	stored.CreationTimestamp = s.clock.Now()
	stored.DeletionTimestamp = nil
	stored.Generation = 1
	stored.ResourceVersion = s.nextRV
	s.objects[key] = stored
	out := stored.Clone()
	s.mu.Unlock()

	s.emit(ResourceEvent{Type: ResourceEventAdded, Key: key, Object: out.Clone()})
	return out, nil
}

// Get retrieves a deep copy of the ResourceObject at key.
func (s *ResourceStore) Get(key Key) (ResourceObject, bool) {
	if strings.TrimSpace(key.Namespace) == "" {
		key.Namespace = "default"
	}
	s.mu.RLock()
	obj, ok := s.objects[key]
	s.mu.RUnlock()
	if !ok {
		return ResourceObject{}, false
	}
	return obj.Clone(), true
}

// GetByUID finds a live ResourceObject by its UID.
func (s *ResourceStore) GetByUID(uid string) (ResourceObject, bool) {
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return ResourceObject{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, obj := range s.objects {
		if obj.UID == uid {
			return obj.Clone(), true
		}
	}
	return ResourceObject{}, false
}

// List returns deep copies of all stored resources matching optional namespace and kind filters,
// sorted deterministically by Key.
func (s *ResourceStore) List(namespace, kind string) []ResourceObject {
	nsFilter := strings.TrimSpace(namespace)
	kindFilter := strings.TrimSpace(kind)

	s.mu.RLock()
	out := make([]ResourceObject, 0, len(s.objects))
	for _, obj := range s.objects {
		if nsFilter != "" && obj.Namespace != nsFilter {
			continue
		}
		if kindFilter != "" && obj.Kind != kindFilter {
			continue
		}
		out = append(out, obj.Clone())
	}
	s.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		return out[i].Key().String() < out[j].Key().String()
	})
	return out
}

// Update performs an optimistic-concurrency CAS update on metadata and Spec:
//   - Returns ErrConflictResourceVersion if obj.ResourceVersion != current ResourceVersion.
//   - Increments Generation ONLY when Spec changes.
//   - Preserves Status (updated separately via UpdateStatus).
//   - If DeletionTimestamp != nil and Finalizers reaches empty, immediately purges the object!
func (s *ResourceStore) Update(obj ResourceObject) (ResourceObject, error) {
	key := obj.Key()
	s.mu.Lock()
	existing, exists := s.objects[key]
	if !exists {
		s.mu.Unlock()
		return ResourceObject{}, fmt.Errorf("%w: %s", ErrResourceNotFound, key.String())
	}
	if obj.ResourceVersion != existing.ResourceVersion {
		s.mu.Unlock()
		return ResourceObject{}, fmt.Errorf("%w: key %s expected RV %d, actual RV %d",
			ErrConflictResourceVersion, key.String(), obj.ResourceVersion, existing.ResourceVersion)
	}
	if obj.UID != "" && obj.UID != existing.UID {
		s.mu.Unlock()
		return ResourceObject{}, fmt.Errorf("%w: UID mismatch on %s", ErrIncarnationMismatch, key.String())
	}

	s.nextRV++
	updated := obj.Clone()
	updated.Namespace = existing.Namespace
	updated.Kind = existing.Kind
	updated.Name = existing.Name
	updated.UID = existing.UID
	updated.CreationTimestamp = existing.CreationTimestamp
	updated.DeletionTimestamp = existing.DeletionTimestamp
	if existing.DeletionPolicy != "" && updated.DeletionPolicy == "" {
		updated.DeletionPolicy = existing.DeletionPolicy
	}
	updated.Status = cloneResourceStatus(existing.Status)
	updated.Finalizers = dedupeFinalizers(updated.Finalizers)
	updated.Generation = existing.Generation
	if !reflect.DeepEqual(existing.Spec, updated.Spec) {
		updated.Generation++
	}
	updated.ResourceVersion = s.nextRV

	// Lifecycle Finalizer Completion Rule: once DeletionTimestamp is set and Finalizers == [], purge!
	if updated.DeletionTimestamp != nil && len(updated.Finalizers) == 0 {
		delete(s.objects, key)
		out := updated.Clone()
		s.mu.Unlock()
		s.emit(ResourceEvent{Type: ResourceEventDeleted, Key: key, Object: out.Clone()})
		return out, nil
	}

	s.objects[key] = updated
	out := updated.Clone()
	s.mu.Unlock()

	s.emit(ResourceEvent{Type: ResourceEventModified, Key: key, Object: out.Clone()})
	return out, nil
}

// UpdateStatus performs an optimistic-concurrency CAS update exclusively on the Status subresource
// (such as setting Status.ObservedGeneration = obj.Generation) without incrementing Generation.
func (s *ResourceStore) UpdateStatus(obj ResourceObject) (ResourceObject, error) {
	key := obj.Key()
	s.mu.Lock()
	existing, exists := s.objects[key]
	if !exists {
		s.mu.Unlock()
		return ResourceObject{}, fmt.Errorf("%w: %s", ErrResourceNotFound, key.String())
	}
	if obj.ResourceVersion != existing.ResourceVersion {
		s.mu.Unlock()
		return ResourceObject{}, fmt.Errorf("%w: key %s expected RV %d, actual RV %d",
			ErrConflictResourceVersion, key.String(), obj.ResourceVersion, existing.ResourceVersion)
	}

	s.nextRV++
	existing.Status = cloneResourceStatus(obj.Status)
	existing.ResourceVersion = s.nextRV
	s.objects[key] = existing
	out := existing.Clone()
	s.mu.Unlock()

	s.emit(ResourceEvent{Type: ResourceEventModified, Key: key, Object: out.Clone()})
	return out, nil
}

// Delete initiates resource deletion:
//   - If Finalizers is non-empty (including Foreground/Orphan GC finalizers), Delete sets
//     DeletionTimestamp without removing the resource from the store (`purged == false`).
//   - If Finalizers is empty, Delete immediately removes the resource (`purged == true`).
func (s *ResourceStore) Delete(key Key, opts ...DeleteOption) (obj ResourceObject, purged bool, err error) {
	if strings.TrimSpace(key.Namespace) == "" {
		key.Namespace = "default"
	}
	dOpts := DeleteOptions{
		PropagationPolicy: PropagationBackground,
	}
	for _, fn := range opts {
		if fn != nil {
			fn(&dOpts)
		}
	}

	s.mu.Lock()
	existing, exists := s.objects[key]
	if !exists {
		s.mu.Unlock()
		return ResourceObject{}, false, fmt.Errorf("%w: %s", ErrResourceNotFound, key.String())
	}
	if dOpts.PreconditionUID != "" && existing.UID != dOpts.PreconditionUID {
		s.mu.Unlock()
		return ResourceObject{}, false, fmt.Errorf("%w: expected UID %q, actual %q",
			ErrIncarnationMismatch, dOpts.PreconditionUID, existing.UID)
	}
	if dOpts.PreconditionResourceVerion > 0 && existing.ResourceVersion != dOpts.PreconditionResourceVerion {
		s.mu.Unlock()
		return ResourceObject{}, false, fmt.Errorf("%w: expected RV %d, actual %d",
			ErrConflictResourceVersion, dOpts.PreconditionResourceVerion, existing.ResourceVersion)
	}

	if dOpts.PropagationPolicy != "" {
		existing.DeletionPolicy = dOpts.PropagationPolicy
	}
	switch existing.DeletionPolicy {
	case PropagationForeground:
		existing.AddFinalizer(ForegroundDeletionFinalizer)
	case PropagationOrphan:
		existing.AddFinalizer(OrphanDeletionFinalizer)
	}

	now := s.clock.Now()
	s.nextRV++
	existing.ResourceVersion = s.nextRV
	if existing.DeletionTimestamp == nil {
		existing.DeletionTimestamp = &now
		existing.Generation++
	}

	if len(existing.Finalizers) > 0 {
		s.objects[key] = existing
		out := existing.Clone()
		s.mu.Unlock()
		s.emit(ResourceEvent{Type: ResourceEventModified, Key: key, Object: out.Clone()})
		return out, false, nil
	}

	delete(s.objects, key)
	out := existing.Clone()
	s.mu.Unlock()
	s.emit(ResourceEvent{Type: ResourceEventDeleted, Key: key, Object: out.Clone()})
	return out, true, nil
}

// ProcessFinalizers executes any FinalizerFunc hooks registered on s (plus extraHooks if supplied)
// for a terminating resource (`DeletionTimestamp != nil`), removing each completed finalizer via
// optimistic CAS Update and purging the resource ONLY once `len(Finalizers) == 0`.
func (s *ResourceStore) ProcessFinalizers(
	ctx context.Context,
	key Key,
	extraHooks ...map[string]FinalizerFunc,
) (purged bool, err error) {
	if strings.TrimSpace(key.Namespace) == "" {
		key.Namespace = "default"
	}
	for {
		obj, exists := s.Get(key)
		if !exists {
			return true, nil
		}
		if obj.DeletionTimestamp == nil {
			return false, nil
		}
		if len(obj.Finalizers) == 0 {
			// Trigger CAS update to purge empty-finalizer terminating object if any.
			if _, uErr := s.Update(obj); uErr != nil && !errors.Is(uErr, ErrResourceNotFound) {
				return false, uErr
			}
			_, still := s.Get(key)
			return !still, nil
		}

		progressed := false
		for _, fName := range obj.Finalizers {
			hook := s.lookupFinalizer(fName, extraHooks)
			if hook == nil {
				// System or external controller-managed finalizer (e.g. foregroundDeletion): wait for it.
				continue
			}
			argCopy := obj.Clone()
			if hErr := hook(ctx, &argCopy); hErr != nil {
				return false, hErr
			}
			// Remove completed finalizer via optimistic CAS Update!
			latest, ok := s.Get(key)
			if !ok {
				return true, nil
			}
			if latest.RemoveFinalizer(fName) {
				if _, uErr := s.Update(latest); uErr != nil {
					if errors.Is(uErr, ErrConflictResourceVersion) {
						progressed = true
						break
					}
					return false, uErr
				}
				progressed = true
				break
			}
		}

		if !progressed {
			_, still := s.Get(key)
			return !still, nil
		}
	}
}

func (s *ResourceStore) lookupFinalizer(name string, extras []map[string]FinalizerFunc) FinalizerFunc {
	for _, m := range extras {
		if m != nil {
			if fn, ok := m[name]; ok && fn != nil {
				return fn
			}
		}
	}
	s.mu.RLock()
	fn := s.finalizers[name]
	s.mu.RUnlock()
	return fn
}

// ============================================================================
// 2. OwnerReference Cascading Garbage Collector (`RunGarbageCollector`)
// ============================================================================

// GarbageCollectionReport summarizes actions taken by RunGarbageCollector.
type GarbageCollectionReport struct {
	CascadedDeletes           []Key `json:"cascaded_deletes,omitempty"`
	OrphanedResources         []Key `json:"orphaned_resources,omitempty"`
	PrunedOwnerRefs           int   `json:"pruned_owner_refs"`
	UnblockedForegroundOwners []Key `json:"unblocked_foreground_owners,omitempty"`
	UnblockedOrphanOwners     []Key `json:"unblocked_orphan_owners,omitempty"`
}

// RunGarbageCollector executes Kubernetes-style OwnerReference cascading garbage collection
// across store, handling Background, Foreground (`BlockOwnerDeletion`), Multi-Owner reference
// retention, and Orphan propagation policies until quiescent for the current store state.
func RunGarbageCollector(ctx context.Context, store *ResourceStore) (GarbageCollectionReport, error) {
	var report GarbageCollectionReport
	if store == nil {
		return report, nil
	}

	for pass := 0; pass < 32; pass++ {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		changed := false

		// 1. Process terminating owners with PropagationOrphan: detach their OwnerReferences from children!
		allObjs := store.List("", "")
		byUID := make(map[string]ResourceObject, len(allObjs))
		for _, o := range allObjs {
			byUID[o.UID] = o
		}

		for _, owner := range allObjs {
			if owner.DeletionTimestamp == nil {
				continue
			}
			if owner.DeletionPolicy != PropagationOrphan && !owner.HasFinalizer(OrphanDeletionFinalizer) {
				continue
			}
			stillReferenced := false
			for _, cand := range store.List("", "") {
				if !hasOwnerUID(cand.OwnerReferences, owner.UID) {
					continue
				}
				latest, ok := store.Get(cand.Key())
				if !ok {
					continue
				}
				latest.OwnerReferences = filterOutOwnerUID(latest.OwnerReferences, owner.UID)
				if _, err := store.Update(latest); err == nil {
					report.OrphanedResources = append(report.OrphanedResources, latest.Key())
					report.PrunedOwnerRefs++
					changed = true
				} else {
					stillReferenced = true
				}
			}
			if !stillReferenced {
				if latestOwner, ok := store.Get(owner.Key()); ok && latestOwner.RemoveFinalizer(OrphanDeletionFinalizer) {
					if _, err := store.Update(latestOwner); err == nil {
						report.UnblockedOrphanOwners = append(report.UnblockedOrphanOwners, owner.Key())
						changed = true
					}
				}
			}
		}

		// Refresh snapshot after orphan pass
		allObjs = store.List("", "")
		byUID = make(map[string]ResourceObject, len(allObjs))
		for _, o := range allObjs {
			byUID[o.UID] = o
		}

		// 2. Evaluate dependent resources with OwnerReferences for multi-owner retention vs cascading delete.
		for _, child := range allObjs {
			if len(child.OwnerReferences) == 0 {
				continue
			}

			var solidRefs []OwnerReference
			var fgDeletingRefs []OwnerReference
			deadCount := 0

			for _, ref := range child.OwnerReferences {
				owner, exists := resolveOwnerObject(store, byUID, child.Namespace, ref)
				if !exists {
					deadCount++
					continue
				}
				isOrphanDeleting := owner.DeletionTimestamp != nil &&
					(owner.DeletionPolicy == PropagationOrphan || owner.HasFinalizer(OrphanDeletionFinalizer))
				if isOrphanDeleting {
					deadCount++
					continue
				}
				isFGDeleting := owner.DeletionTimestamp != nil &&
					(owner.DeletionPolicy == PropagationForeground || owner.HasFinalizer(ForegroundDeletionFinalizer))
				if isFGDeleting {
					fgDeletingRefs = append(fgDeletingRefs, ref)
					continue
				}
				solidRefs = append(solidRefs, ref)
			}

			if len(solidRefs) > 0 {
				// Multi-owner retention: at least one live non-deleting owner still owns child!
				// Prune any dead or foreground-deleting owner references so child stays alive
				// and does not deadlock a foreground-deleting co-owner.
				if deadCount > 0 || len(fgDeletingRefs) > 0 {
					if latest, ok := store.Get(child.Key()); ok {
						pruned := len(latest.OwnerReferences) - len(solidRefs)
						latest.OwnerReferences = solidRefs
						if _, err := store.Update(latest); err == nil && pruned > 0 {
							report.PrunedOwnerRefs += pruned
							changed = true
						}
					}
				}
				continue
			}

			// Zero solid owners remain! Cascade deletion onto child if not already deleting.
			if child.DeletionTimestamp == nil {
				cascadePolicy := PropagationBackground
				if len(fgDeletingRefs) > 0 {
					cascadePolicy = PropagationForeground
				}
				if _, _, err := store.Delete(child.Key(), WithPropagationPolicy(cascadePolicy)); err == nil {
					report.CascadedDeletes = append(report.CascadedDeletes, child.Key())
					changed = true
				}
			}
		}

		// 3. Check Foreground-deleting owners: remove ForegroundDeletionFinalizer ONLY once
		// zero blocking dependents (`BlockOwnerDeletion: true`) remain in store!
		allObjs = store.List("", "")
		for _, owner := range allObjs {
			if owner.DeletionTimestamp == nil || !owner.HasFinalizer(ForegroundDeletionFinalizer) {
				continue
			}
			hasBlockingChild := false
			for _, cand := range allObjs {
				if cand.UID == owner.UID {
					continue
				}
				for _, ref := range cand.OwnerReferences {
					if ref.UID == owner.UID && ref.BlockOwnerDeletion {
						hasBlockingChild = true
						break
					}
				}
				if hasBlockingChild {
					break
				}
			}
			if !hasBlockingChild {
				if latestOwner, ok := store.Get(owner.Key()); ok && latestOwner.RemoveFinalizer(ForegroundDeletionFinalizer) {
					if _, err := store.Update(latestOwner); err == nil {
						report.UnblockedForegroundOwners = append(report.UnblockedForegroundOwners, owner.Key())
						changed = true
					}
				}
			}
		}

		if !changed {
			break
		}
	}

	return report, nil
}

func resolveOwnerObject(
	store *ResourceStore,
	byUID map[string]ResourceObject,
	childNamespace string,
	ref OwnerReference,
) (ResourceObject, bool) {
	if owner, ok := store.Get(NewKey(childNamespace, ref.Kind, ref.Name)); ok {
		if ref.UID == "" || owner.UID == ref.UID {
			return owner, true
		}
		return ResourceObject{}, false
	}
	if ref.UID != "" {
		if owner, ok := byUID[ref.UID]; ok && (ref.Kind == "" || owner.Kind == ref.Kind) && (ref.Name == "" || owner.Name == ref.Name) {
			return owner, true
		}
	}
	return ResourceObject{}, false
}

func hasOwnerUID(refs []OwnerReference, uid string) bool {
	for _, r := range refs {
		if r.UID == uid {
			return true
		}
	}
	return false
}

func filterOutOwnerUID(refs []OwnerReference, uid string) []OwnerReference {
	var out []OwnerReference
	for _, r := range refs {
		if r.UID != uid {
			out = append(out, r)
		}
	}
	return out
}

// ============================================================================
// 3. Deduplicating RateLimitingWorkQueue[K comparable] (Dirty / Processing Two-Set)
// ============================================================================

// RateLimitingWorkQueueConfig configures exponential backoff on a RateLimitingWorkQueue[K].
type RateLimitingWorkQueueConfig struct {
	BaseDelay time.Duration // Initial backoff delay (default 5ms)
	MaxDelay  time.Duration // Maximum backoff cap (default 30s)
}

type wqDelayedEntry[K comparable] struct {
	key     K
	readyAt time.Time
	seq     uint64
	index   int
}

type wqDelayedHeap[K comparable] []*wqDelayedEntry[K]

func (h wqDelayedHeap[K]) Len() int { return len(h) }
func (h wqDelayedHeap[K]) Less(i, j int) bool {
	if h[i].readyAt.Equal(h[j].readyAt) {
		return h[i].seq < h[j].seq
	}
	return h[i].readyAt.Before(h[j].readyAt)
}
func (h wqDelayedHeap[K]) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index = i
	h[j].index = j
}
func (h *wqDelayedHeap[K]) Push(x any) {
	item := x.(*wqDelayedEntry[K])
	item.index = len(*h)
	*h = append(*h, item)
}
func (h *wqDelayedHeap[K]) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	old[n-1] = nil
	item.index = -1
	*h = old[:n-1]
	return item
}

// RateLimitingWorkQueue implements the Kubernetes controller-runtime / client-go deduplicating
// workqueue with the strict dirty/processing two-set concurrency invariant:
//   - If `Add(key)` is called while `key` is already in `dirty`, it coalesces in O(1).
//   - If `Add(key)` is called while a worker is currently processing `key` (`key` in `processing`),
//     `key` is marked in `dirty` WITHOUT entering `queue`, and is re-appended to `queue` ONLY
//     when that worker calls `Done(key)` — guaranteeing two workers NEVER reconcile the same key concurrently!
type RateLimitingWorkQueue[K comparable] struct {
	mu           sync.Mutex
	cond         *sync.Cond
	queue        []K
	dirty        map[K]struct{}
	processing   map[K]struct{}
	failures     map[K]int
	shuttingDown bool
	draining     bool

	baseDelay time.Duration
	maxDelay  time.Duration

	delayMu      sync.Mutex
	delayHeap    wqDelayedHeap[K]
	delayIndex   map[K]*wqDelayedEntry[K]
	delaySeq     uint64
	delayWakeCh  chan struct{}
	delayStopCh  chan struct{}
	delayDoneCh  chan struct{}
	delayOnce    sync.Once
	delayStarted atomic.Bool
}

// NewRateLimitingWorkQueue creates a new deduplicating RateLimitingWorkQueue[K].
func NewRateLimitingWorkQueue[K comparable](cfg ...RateLimitingWorkQueueConfig) *RateLimitingWorkQueue[K] {
	base := 5 * time.Millisecond
	maxD := 30 * time.Second
	if len(cfg) > 0 {
		if cfg[0].BaseDelay > 0 {
			base = cfg[0].BaseDelay
		}
		if cfg[0].MaxDelay > 0 {
			maxD = cfg[0].MaxDelay
		}
	}
	if maxD < base {
		maxD = base
	}
	wq := &RateLimitingWorkQueue[K]{
		dirty:       make(map[K]struct{}),
		processing:  make(map[K]struct{}),
		failures:    make(map[K]int),
		baseDelay:   base,
		maxDelay:    maxD,
		delayIndex:  make(map[K]*wqDelayedEntry[K]),
		delayWakeCh: make(chan struct{}, 1),
		delayStopCh: make(chan struct{}),
		delayDoneCh: make(chan struct{}),
	}
	wq.cond = sync.NewCond(&wq.mu)
	return wq
}

// Add marks key as dirty and enqueues it immediately unless it is already queued or currently
// in `processing` (in which case `Done(key)` will enqueue it upon completion).
func (q *RateLimitingWorkQueue[K]) Add(key K) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.shuttingDown {
		return
	}
	if _, alreadyDirty := q.dirty[key]; alreadyDirty {
		return
	}
	q.dirty[key] = struct{}{}
	if _, inProgress := q.processing[key]; inProgress {
		return
	}
	q.queue = append(q.queue, key)
	q.cond.Signal()
}

// Get blocks until a ready item is available or the queue is shut down.
// The caller MUST call `Done(key)` when finished processing `key`.
func (q *RateLimitingWorkQueue[K]) Get() (key K, shutdown bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.queue) == 0 && !q.shuttingDown {
		q.cond.Wait()
	}
	if len(q.queue) == 0 {
		var zero K
		return zero, true
	}
	key = q.queue[0]
	var zero K
	q.queue[0] = zero
	if len(q.queue) == 1 {
		q.queue = q.queue[:0]
	} else {
		q.queue = q.queue[1:]
		if cap(q.queue) > 64 && len(q.queue)*4 < cap(q.queue) {
			compacted := make([]K, len(q.queue))
			copy(compacted, q.queue)
			q.queue = compacted
		}
	}

	q.processing[key] = struct{}{}
	delete(q.dirty, key)
	return key, false
}

// Done marks key as finished processing; if Add(key) was called while key was in `processing`,
// Done now moves key into the ready queue so the next worker can reconcile the new state.
func (q *RateLimitingWorkQueue[K]) Done(key K) {
	q.mu.Lock()
	defer q.mu.Unlock()
	delete(q.processing, key)
	if _, needsRequeue := q.dirty[key]; needsRequeue && !q.shuttingDown {
		q.queue = append(q.queue, key)
		q.cond.Signal()
	} else if len(q.processing) == 0 {
		q.cond.Broadcast()
	}
}

// AddAfter schedules `Add(key)` after `delay` (or immediately if `delay <= 0`).
func (q *RateLimitingWorkQueue[K]) AddAfter(key K, delay time.Duration) {
	if delay <= 0 {
		q.Add(key)
		return
	}
	q.mu.Lock()
	if q.shuttingDown {
		q.mu.Unlock()
		return
	}
	q.mu.Unlock()

	q.delayOnce.Do(func() {
		q.delayStarted.Store(true)
		go q.runDelayLoop()
	})

	readyAt := time.Now().Add(delay)
	woke := false
	q.delayMu.Lock()
	if existing, ok := q.delayIndex[key]; ok {
		if readyAt.Before(existing.readyAt) {
			existing.readyAt = readyAt
			heap.Fix(&q.delayHeap, existing.index)
			woke = existing.index == 0
		}
	} else {
		q.delaySeq++
		ent := &wqDelayedEntry[K]{
			key:     key,
			readyAt: readyAt,
			seq:     q.delaySeq,
		}
		heap.Push(&q.delayHeap, ent)
		q.delayIndex[key] = ent
		woke = ent.index == 0
	}
	q.delayMu.Unlock()

	if woke {
		select {
		case q.delayWakeCh <- struct{}{}:
		default:
		}
	}
}

// AddRateLimited increments the failure counter for key and schedules it via AddAfter
// with bounded exponential backoff `min(MaxDelay, BaseDelay * 2^(failures-1))`.
func (q *RateLimitingWorkQueue[K]) AddRateLimited(key K) {
	q.mu.Lock()
	q.failures[key]++
	n := q.failures[key]
	q.mu.Unlock()

	exp := n - 1
	if exp > 30 {
		exp = 30
	}
	backoff := float64(q.baseDelay) * math.Pow(2.0, float64(exp))
	if backoff > float64(q.maxDelay) || math.IsInf(backoff, 0) {
		backoff = float64(q.maxDelay)
	}
	q.AddAfter(key, time.Duration(backoff))
}

// Forget resets the rate-limiting exponential backoff history for key.
func (q *RateLimitingWorkQueue[K]) Forget(key K) {
	q.mu.Lock()
	delete(q.failures, key)
	q.mu.Unlock()
}

// NumRequeues returns the current consecutive rate-limited requeue count for key.
func (q *RateLimitingWorkQueue[K]) NumRequeues(key K) int {
	q.mu.Lock()
	n := q.failures[key]
	q.mu.Unlock()
	return n
}

// Len returns the number of ready items currently waiting in the FIFO queue.
func (q *RateLimitingWorkQueue[K]) Len() int {
	q.mu.Lock()
	n := len(q.queue)
	q.mu.Unlock()
	return n
}

// ProcessingCount returns the number of items currently checked out by active workers.
func (q *RateLimitingWorkQueue[K]) ProcessingCount() int {
	q.mu.Lock()
	n := len(q.processing)
	q.mu.Unlock()
	return n
}

// ShuttingDown reports whether ShutDown or ShutDownWithDrain has been initiated.
func (q *RateLimitingWorkQueue[K]) ShuttingDown() bool {
	q.mu.Lock()
	s := q.shuttingDown
	q.mu.Unlock()
	return s
}

// ShutDown stops accepting new items, joins any background delay loop, and wakes all blocked Get() callers.
func (q *RateLimitingWorkQueue[K]) ShutDown() {
	q.mu.Lock()
	already := q.shuttingDown
	q.shuttingDown = true
	q.cond.Broadcast()
	q.mu.Unlock()

	if !already {
		close(q.delayStopCh)
	}
	if q.delayStarted.Load() {
		<-q.delayDoneCh
	}
}

// ShutDownWithDrain initiates shutdown, joins any background delay loop, and blocks until all ready and currently processing items finish.
func (q *RateLimitingWorkQueue[K]) ShutDownWithDrain() {
	q.mu.Lock()
	already := q.shuttingDown
	q.shuttingDown = true
	q.draining = true
	q.cond.Broadcast()
	if !already {
		close(q.delayStopCh)
	}
	for len(q.queue) > 0 || len(q.processing) > 0 {
		q.cond.Wait()
	}
	q.mu.Unlock()
	if q.delayStarted.Load() {
		<-q.delayDoneCh
	}
}

func (q *RateLimitingWorkQueue[K]) runDelayLoop() {
	defer close(q.delayDoneCh)
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	for {
		q.delayMu.Lock()
		now := time.Now()
		for len(q.delayHeap) > 0 && !q.delayHeap[0].readyAt.After(now) {
			ent := heap.Pop(&q.delayHeap).(*wqDelayedEntry[K])
			delete(q.delayIndex, ent.key)
			q.delayMu.Unlock()
			q.Add(ent.key)
			q.delayMu.Lock()
			now = time.Now()
		}
		var nextWait time.Duration
		hasNext := len(q.delayHeap) > 0
		if hasNext {
			nextWait = time.Until(q.delayHeap[0].readyAt)
			if nextWait < 0 {
				nextWait = 0
			}
		}
		q.delayMu.Unlock()

		var timerCh <-chan time.Time
		if hasNext {
			if timer == nil {
				timer = time.NewTimer(nextWait)
			} else {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(nextWait)
			}
			timerCh = timer.C
		}

		select {
		case <-q.delayStopCh:
			return
		case <-q.delayWakeCh:
		case <-timerCh:
		}
	}
}

// ============================================================================
// 4. DesiredStateController (ResourceStore Watcher + WorkQueue + Finalizer Runtime)
// ============================================================================

// DesiredStateReconcileFunc reconciles a single ResourceObject toward its desired Spec.
type DesiredStateReconcileFunc func(ctx context.Context, store *ResourceStore, key Key, obj *ResourceObject) error

// DesiredStateControllerConfig configures a DesiredStateController.
type DesiredStateControllerConfig struct {
	Name      string
	Kind      string // Optional Kind filter ("" reconciles all Kinds in Store)
	Store     *ResourceStore
	Queue     *RateLimitingWorkQueue[Key]
	Workers   int
	Reconcile DesiredStateReconcileFunc
}

// DesiredStateController watches a ResourceStore, deduplicates events through a
// RateLimitingWorkQueue[Key], runs registered lifecycle Finalizers when DeletionTimestamp != nil,
// and drives DesiredStateReconcileFunc across a bounded worker pool.
type DesiredStateController struct {
	name       string
	kind       string
	store      *ResourceStore
	queue      *RateLimitingWorkQueue[Key]
	ownsQueue  bool
	workers    int
	reconcile  DesiredStateReconcileFunc

	mu         sync.RWMutex
	finalizers map[string]FinalizerFunc
	started    bool
	stopped    bool
	unsub      func()
	cancel     context.CancelFunc
	wg         sync.WaitGroup
}

// NewDesiredStateController constructs a DesiredStateController.
func NewDesiredStateController(cfg DesiredStateControllerConfig) (*DesiredStateController, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: DesiredStateController requires non-nil Store", ErrInvalidConfig)
	}
	if cfg.Reconcile == nil {
		return nil, fmt.Errorf("%w: DesiredStateController requires non-nil Reconcile function", ErrInvalidConfig)
	}
	workers := cfg.Workers
	if workers <= 0 {
		workers = 2
	}
	q := cfg.Queue
	ownsQ := false
	if q == nil {
		q = NewRateLimitingWorkQueue[Key]()
		ownsQ = true
	}
	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		name = "desired-state-controller"
	}
	return &DesiredStateController{
		name:       name,
		kind:       strings.TrimSpace(cfg.Kind),
		store:      cfg.Store,
		queue:      q,
		ownsQueue:  ownsQ,
		workers:    workers,
		reconcile:  cfg.Reconcile,
		finalizers: make(map[string]FinalizerFunc),
	}, nil
}

// Queue returns the controller's underlying RateLimitingWorkQueue[Key].
func (c *DesiredStateController) Queue() *RateLimitingWorkQueue[Key] { return c.queue }

// RegisterFinalizer registers a named FinalizerFunc hook executed when reconciling terminating objects.
func (c *DesiredStateController) RegisterFinalizer(name string, fn FinalizerFunc) {
	name = strings.TrimSpace(name)
	if name == "" || fn == nil {
		return
	}
	c.mu.Lock()
	c.finalizers[name] = fn
	c.mu.Unlock()
}

// Start subscribes to ResourceStore events, enqueues existing matching objects, and launches workers.
func (c *DesiredStateController) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return ErrAlreadyStarted
	}
	c.started = true
	runCtx, cancel := context.WithCancel(ctx)
	c.cancel = cancel

	c.unsub = c.store.Watch(func(ev ResourceEvent) {
		if c.kind != "" && ev.Object.Kind != c.kind {
			return
		}
		if ev.Type != ResourceEventDeleted {
			c.queue.Add(ev.Key)
		}
	})
	c.mu.Unlock()

	// Seed initial objects currently in Store
	for _, obj := range c.store.List("", c.kind) {
		c.queue.Add(obj.Key())
	}

	c.wg.Add(c.workers)
	for w := 0; w < c.workers; w++ {
		go c.workerLoop(runCtx)
	}
	return nil
}

// Stop unsubscribes from the store, shuts down the workqueue, cancels workers, and waits for clean exit.
func (c *DesiredStateController) Stop() {
	c.mu.Lock()
	if !c.started || c.stopped {
		c.mu.Unlock()
		return
	}
	c.stopped = true
	unsub := c.unsub
	cancel := c.cancel
	c.mu.Unlock()

	if unsub != nil {
		unsub()
	}
	c.queue.ShutDown()
	if cancel != nil {
		cancel()
	}
	c.wg.Wait()
}

func (c *DesiredStateController) snapshotFinalizers() map[string]FinalizerFunc {
	c.mu.RLock()
	cp := make(map[string]FinalizerFunc, len(c.finalizers))
	for k, v := range c.finalizers {
		cp[k] = v
	}
	c.mu.RUnlock()
	return cp
}

func (c *DesiredStateController) workerLoop(ctx context.Context) {
	defer c.wg.Done()
	for {
		key, shutdown := c.queue.Get()
		if shutdown {
			return
		}
		c.processSingleKey(ctx, key)
		c.queue.Done(key)
	}
}

func (c *DesiredStateController) processSingleKey(ctx context.Context, key Key) {
	if ctx.Err() != nil {
		return
	}
	obj, exists := c.store.Get(key)
	if !exists {
		c.queue.Forget(key)
		return
	}
	if c.kind != "" && obj.Kind != c.kind {
		c.queue.Forget(key)
		return
	}

	if obj.DeletionTimestamp != nil {
		purged, err := c.store.ProcessFinalizers(ctx, key, c.snapshotFinalizers())
		if err != nil {
			c.queue.AddRateLimited(key)
			return
		}
		if purged {
			c.queue.Forget(key)
		}
		return
	}

	if err := c.reconcile(ctx, c.store, key, &obj); err != nil {
		c.queue.AddRateLimited(key)
		return
	}
	c.queue.Forget(key)
}
