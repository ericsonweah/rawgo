package reconcile

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestResourceStoreOptimisticCASGenerationAndObservedGeneration(t *testing.T) {
	clk := NewManualClock(time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC))
	store := NewResourceStore(clk)

	created, err := store.Create(ResourceObject{
		Namespace:  "prod",
		Kind:       "Deployment",
		Name:       "api",
		Finalizers: []string{"apps/cleanup"},
		Spec:       map[string]any{"replicas": 3, "image": "app:v1"},
	})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if created.ResourceVersion != 1 || created.Generation != 1 || !created.NeedsReconciliation() {
		t.Fatalf("unexpected initial object metadata: %+v", created)
	}

	// 1. Metadata-only update (Labels) increments ResourceVersion (1 -> 2) WITHOUT incrementing Generation (stays 1)
	metaEdit := created.Clone()
	metaEdit.Labels = map[string]string{"tier": "backend"}
	afterMeta, err := store.Update(metaEdit)
	if err != nil {
		t.Fatalf("metadata Update failed: %v", err)
	}
	if afterMeta.ResourceVersion != 2 || afterMeta.Generation != 1 {
		t.Fatalf("expected RV=2, Generation=1 after label update, got RV=%d Gen=%d", afterMeta.ResourceVersion, afterMeta.Generation)
	}

	// 2. Stale ResourceVersion CAS update MUST fail with ErrConflictResourceVersion!
	staleEdit := created.Clone() // still at RV=1
	staleEdit.Spec["replicas"] = 5
	if _, err := store.Update(staleEdit); !errors.Is(err, ErrConflictResourceVersion) {
		t.Fatalf("expected ErrConflictResourceVersion on stale Update, got %v", err)
	}

	// 3. Valid Spec update increments BOTH ResourceVersion (2 -> 3) AND Generation (1 -> 2)
	specEdit := afterMeta.Clone()
	specEdit.Spec["replicas"] = 5
	afterSpec, err := store.Update(specEdit)
	if err != nil {
		t.Fatalf("Spec Update failed: %v", err)
	}
	if afterSpec.ResourceVersion != 3 || afterSpec.Generation != 2 || !afterSpec.NeedsReconciliation() {
		t.Fatalf("expected RV=3, Generation=2, NeedsReconciliation=true, got %+v", afterSpec)
	}

	// 4. Stale UpdateStatus fails with ErrConflictResourceVersion; current UpdateStatus records ObservedGeneration=2
	if _, err := store.UpdateStatus(afterMeta); !errors.Is(err, ErrConflictResourceVersion) {
		t.Fatalf("expected ErrConflictResourceVersion on stale UpdateStatus, got %v", err)
	}
	statusEdit := afterSpec.Clone()
	statusEdit.Status = ResourceStatus{
		ObservedGeneration: afterSpec.Generation,
		Phase:              "Available",
	}
	convergedObj, err := store.UpdateStatus(statusEdit)
	if err != nil {
		t.Fatalf("UpdateStatus failed: %v", err)
	}
	if convergedObj.ResourceVersion != 4 || convergedObj.Generation != 2 ||
		convergedObj.Status.ObservedGeneration != 2 || convergedObj.NeedsReconciliation() {
		t.Fatalf("expected ObservedGeneration=2 & NeedsReconciliation=false, got %+v", convergedObj)
	}
}

func TestLifecycleFinalizersAndDesiredStateController(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	store := NewResourceStore()
	wq := NewRateLimitingWorkQueue[Key](RateLimitingWorkQueueConfig{
		BaseDelay: 5 * time.Millisecond,
		MaxDelay:  50 * time.Millisecond,
	})

	var mu sync.Mutex
	var hookOrder []string
	var dnsAttempts atomic.Int32

	ctrl, err := NewDesiredStateController(DesiredStateControllerConfig{
		Name:    "db-controller",
		Kind:    "Database",
		Store:   store,
		Queue:   wq,
		Workers: 2,
		Reconcile: func(_ context.Context, st *ResourceStore, _ Key, obj *ResourceObject) error {
			if obj.Status.ObservedGeneration == obj.Generation {
				return nil
			}
			upd := obj.Clone()
			upd.Status.ObservedGeneration = obj.Generation
			upd.Status.Phase = "Ready"
			_, err := st.UpdateStatus(upd)
			return err
		},
	})
	if err != nil {
		t.Fatalf("NewDesiredStateController failed: %v", err)
	}

	ctrl.RegisterFinalizer("storage/detach", func(_ context.Context, obj *ResourceObject) error {
		mu.Lock()
		hookOrder = append(hookOrder, "storage/detach:"+obj.Name)
		mu.Unlock()
		return nil
	})
	ctrl.RegisterFinalizer("dns/deregister", func(_ context.Context, obj *ResourceObject) error {
		n := dnsAttempts.Add(1)
		if n == 1 {
			return errors.New("transient dns timeout")
		}
		mu.Lock()
		hookOrder = append(hookOrder, "dns/deregister:"+obj.Name)
		mu.Unlock()
		return nil
	})

	dbKey := NewKey("prod", "Database", "orders")
	_, err = store.Create(ResourceObject{
		Namespace:  "prod",
		Kind:       "Database",
		Name:       "orders",
		Finalizers: []string{"storage/detach", "dns/deregister"},
		Spec:       map[string]any{"storageGB": 100},
	})
	if err != nil {
		t.Fatalf("Create Database failed: %v", err)
	}

	// Before controller starts, verify Delete sets DeletionTimestamp without purging while Finalizers > 0!
	delObj, purged, err := store.Delete(dbKey)
	if err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if purged || delObj.DeletionTimestamp == nil || len(delObj.Finalizers) != 2 {
		t.Fatalf("expected Delete to set DeletionTimestamp without purging while Finalizers remain: purged=%v obj=%+v", purged, delObj)
	}
	if _, still := store.Get(dbKey); !still {
		t.Fatalf("expected terminating resource to remain in store while Finalizers > 0")
	}

	// Start controller: runs storage/detach, retries transient failure on dns/deregister, and purges once Finalizers == []!
	if err := ctrl.Start(ctx); err != nil {
		t.Fatalf("ctrl.Start failed: %v", err)
	}
	defer ctrl.Stop()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, exists := store.Get(dbKey); !exists {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, exists := store.Get(dbKey); exists {
		t.Fatalf("expected resource to be purged once all finalizer hooks completed")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(hookOrder) != 2 || hookOrder[0] != "storage/detach:orders" || hookOrder[1] != "dns/deregister:orders" {
		t.Fatalf("unexpected finalizer execution order: %v", hookOrder)
	}
}

func TestOwnerReferenceGarbageCollectorForegroundBackgroundMultiOwnerAndOrphan(t *testing.T) {
	ctx := context.Background()
	store := NewResourceStore()

	// --- Scenario 1: Background Cascading Deletion (Parent -> Child -> Grandchild) ---
	bgParent, _ := store.Create(ResourceObject{Namespace: "ns1", Kind: "App", Name: "bg-app"})
	bgChild, _ := store.Create(ResourceObject{
		Namespace: "ns1",
		Kind:      "ReplicaSet",
		Name:      "bg-rs",
		OwnerReferences: []OwnerReference{{
			Kind: "App", Name: bgParent.Name, UID: bgParent.UID, Controller: true,
		}},
	})
	bgGrandchild, _ := store.Create(ResourceObject{
		Namespace: "ns1",
		Kind:      "Pod",
		Name:      "bg-pod",
		OwnerReferences: []OwnerReference{{
			Kind: "ReplicaSet", Name: bgChild.Name, UID: bgChild.UID, Controller: true,
		}},
	})

	if _, purged, err := store.Delete(bgParent.Key(), WithPropagationPolicy(PropagationBackground)); err != nil || !purged {
		t.Fatalf("Background delete of bgParent failed: purged=%v err=%v", purged, err)
	}
	if _, err := RunGarbageCollector(ctx, store); err != nil {
		t.Fatalf("RunGarbageCollector background failed: %v", err)
	}
	if _, ok := store.Get(bgChild.Key()); ok {
		t.Fatalf("expected bgChild to be cascade-deleted")
	}
	if _, ok := store.Get(bgGrandchild.Key()); ok {
		t.Fatalf("expected bgGrandchild to be cascade-deleted")
	}

	// --- Scenario 2: Foreground Cascading Deletion blocked by Child Finalizer (`BlockOwnerDeletion: true`) ---
	store.RegisterFinalizer("volume/cleanup", func(context.Context, *ResourceObject) error { return nil })
	fgParent, _ := store.Create(ResourceObject{Namespace: "ns1", Kind: "StatefulSet", Name: "fg-sts"})
	fgChild, _ := store.Create(ResourceObject{
		Namespace:  "ns1",
		Kind:       "Pod",
		Name:       "fg-pod-0",
		Finalizers: []string{"volume/cleanup"},
		OwnerReferences: []OwnerReference{{
			Kind: "StatefulSet", Name: fgParent.Name, UID: fgParent.UID,
			Controller: true, BlockOwnerDeletion: true,
		}},
	})

	_, purged, err := store.Delete(fgParent.Key(), WithPropagationPolicy(PropagationForeground))
	if err != nil || purged {
		t.Fatalf("expected Foreground delete of fgParent to attach foregroundDeletion finalizer and stay in store")
	}

	// Pass 1 of GC: marks fgChild for deletion, but fgParent MUST remain in store because fgChild still has volume/cleanup!
	if _, err := RunGarbageCollector(ctx, store); err != nil {
		t.Fatalf("RunGarbageCollector foreground pass 1 failed: %v", err)
	}
	fgChildState, childStill := store.Get(fgChild.Key())
	if !childStill || fgChildState.DeletionTimestamp == nil {
		t.Fatalf("expected fgChild to have DeletionTimestamp while waiting on volume/cleanup")
	}
	if _, parentStill := store.Get(fgParent.Key()); !parentStill {
		t.Fatalf("expected fgParent to remain blocked in store while BlockOwnerDeletion fgChild exists!")
	}

	// Complete fgChild's volume/cleanup finalizer -> fgChild is purged -> Pass 2 of GC unblocks & purges fgParent!
	if childPurged, err := store.ProcessFinalizers(ctx, fgChild.Key()); err != nil || !childPurged {
		t.Fatalf("ProcessFinalizers on fgChild failed: purged=%v err=%v", childPurged, err)
	}
	if _, err := RunGarbageCollector(ctx, store); err != nil {
		t.Fatalf("RunGarbageCollector foreground pass 2 failed: %v", err)
	}
	if _, parentStill := store.Get(fgParent.Key()); parentStill {
		t.Fatalf("expected fgParent to be unblocked and purged once blocking fgChild disappeared")
	}

	// --- Scenario 3: Multi-Owner Retention (child survives until ALL owners are deleted) ---
	ownerA, _ := store.Create(ResourceObject{Namespace: "ns1", Kind: "Service", Name: "svc-a"})
	ownerB, _ := store.Create(ResourceObject{Namespace: "ns1", Kind: "Service", Name: "svc-b"})
	sharedCert, _ := store.Create(ResourceObject{
		Namespace: "ns1",
		Kind:      "Secret",
		Name:      "shared-tls",
		OwnerReferences: []OwnerReference{
			{Kind: "Service", Name: ownerA.Name, UID: ownerA.UID, BlockOwnerDeletion: true},
			{Kind: "Service", Name: ownerB.Name, UID: ownerB.UID, BlockOwnerDeletion: true},
		},
	})

	// Delete ownerA (even with Foreground!) while ownerB is alive: sharedCert MUST survive with [ownerB], and ownerA unblocks!
	_, _, _ = store.Delete(ownerA.Key(), WithPropagationPolicy(PropagationForeground))
	repMulti1, err := RunGarbageCollector(ctx, store)
	if err != nil {
		t.Fatalf("RunGarbageCollector multi-owner 1 failed: %v", err)
	}
	certAfterA, certExists := store.Get(sharedCert.Key())
	if !certExists || certAfterA.DeletionTimestamp != nil || len(certAfterA.OwnerReferences) != 1 || certAfterA.OwnerReferences[0].UID != ownerB.UID {
		t.Fatalf("expected sharedCert to remain alive with sole ownerB (rep=%+v), got exists=%v cert=%+v", repMulti1, certExists, certAfterA)
	}
	if _, aStill := store.Get(ownerA.Key()); aStill {
		t.Fatalf("expected ownerA to finish Foreground deletion once pruned from sharedCert")
	}

	// Now delete remaining ownerB -> sharedCert has 0 live owners and is cascade-deleted!
	_, _, _ = store.Delete(ownerB.Key(), WithPropagationPolicy(PropagationBackground))
	if _, err := RunGarbageCollector(ctx, store); err != nil {
		t.Fatalf("RunGarbageCollector multi-owner 2 failed: %v", err)
	}
	if _, certStill := store.Get(sharedCert.Key()); certStill {
		t.Fatalf("expected sharedCert to be cascade-deleted once ALL owners were deleted")
	}

	// --- Scenario 4: Orphan Policy (parent deleted, child survives with OwnerReferences stripped) ---
	orpParent, _ := store.Create(ResourceObject{Namespace: "ns1", Kind: "Job", Name: "batch-job"})
	orpChild, _ := store.Create(ResourceObject{
		Namespace: "ns1",
		Kind:      "ConfigMap",
		Name:      "job-output",
		OwnerReferences: []OwnerReference{{
			Kind: "Job", Name: orpParent.Name, UID: orpParent.UID,
		}},
	})
	_, _, _ = store.Delete(orpParent.Key(), WithPropagationPolicy(PropagationOrphan))
	if _, err := RunGarbageCollector(ctx, store); err != nil {
		t.Fatalf("RunGarbageCollector orphan failed: %v", err)
	}
	if _, pStill := store.Get(orpParent.Key()); pStill {
		t.Fatalf("expected orpParent to be purged after orphaning dependents")
	}
	orpChildAfter, cStill := store.Get(orpChild.Key())
	if !cStill || orpChildAfter.DeletionTimestamp != nil || len(orpChildAfter.OwnerReferences) != 0 {
		t.Fatalf("expected orpChild to survive orphaned with 0 OwnerReferences, got exists=%v obj=%+v", cStill, orpChildAfter)
	}
}

func TestRateLimitingWorkQueueDirtyProcessingTwoSetInvariantAndBackoff(t *testing.T) {
	wq := NewRateLimitingWorkQueue[string](RateLimitingWorkQueueConfig{
		BaseDelay: 4 * time.Millisecond,
		MaxDelay:  40 * time.Millisecond,
	})
	defer wq.ShutDown()

	// 1. Coalescing before Get(): 10 duplicate Add("k1") calls produce Len() == 1
	for i := 0; i < 10; i++ {
		wq.Add("k1")
	}
	if wq.Len() != 1 {
		t.Fatalf("expected deduplicated Len()=1, got %d", wq.Len())
	}

	// 2. Dirty/processing two-set invariant: while Worker 1 holds "k1", Add("k1") marks it dirty
	//    WITHOUT making it visible in queue (Len() == 0) until Worker 1 calls Done("k1")!
	gotKey, shutdown := wq.Get()
	if shutdown || gotKey != "k1" {
		t.Fatalf("unexpected Get(): (%q, %v)", gotKey, shutdown)
	}
	if wq.ProcessingCount() != 1 || wq.Len() != 0 {
		t.Fatalf("expected ProcessingCount=1, Len=0")
	}

	for i := 0; i < 5; i++ {
		wq.Add("k1")
	}
	if wq.Len() != 0 {
		t.Fatalf("VIOLATION: key in processing MUST NOT enter ready queue before Done(key); got Len()=%d", wq.Len())
	}

	// Complete Worker 1 -> "k1" immediately moves from dirty into ready queue!
	wq.Done("k1")
	if wq.ProcessingCount() != 0 || wq.Len() != 1 {
		t.Fatalf("expected Done(k1) to re-queue dirty key (Processing=0, Len=1), got Processing=%d Len=%d", wq.ProcessingCount(), wq.Len())
	}
	gotAgain, _ := wq.Get()
	if gotAgain != "k1" {
		t.Fatalf("expected re-queued k1, got %q", gotAgain)
	}
	wq.Done("k1")

	// 3. Multi-worker concurrent stress test: verify ZERO concurrent processing of the same key!
	concWQ := NewRateLimitingWorkQueue[int]()
	const numKeys = 16
	var activePerKey [numKeys]atomic.Int32
	var maxObservedConcurrency atomic.Int32
	var processedTotal atomic.Int64

	var workersWG sync.WaitGroup
	for w := 0; w < 8; w++ {
		workersWG.Add(1)
		go func() {
			defer workersWG.Done()
			for {
				k, sd := concWQ.Get()
				if sd {
					return
				}
				cur := activePerKey[k].Add(1)
				for {
					prev := maxObservedConcurrency.Load()
					if cur <= prev || maxObservedConcurrency.CompareAndSwap(prev, cur) {
						break
					}
				}
				// Re-trigger same key concurrently from inside & outside while active!
				if processedTotal.Add(1) < 400 {
					concWQ.Add(k)
				}
				time.Sleep(200 * time.Microsecond)
				activePerKey[k].Add(-1)
				concWQ.Done(k)
			}
		}()
	}

	for i := 0; i < 200; i++ {
		concWQ.Add(i % numKeys)
	}
	deadline := time.Now().Add(3 * time.Second)
	for processedTotal.Load() < 400 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	concWQ.ShutDownWithDrain()
	workersWG.Wait()

	if maxConc := maxObservedConcurrency.Load(); maxConc != 1 {
		t.Fatalf("dirty/processing serialization violated: max concurrent workers on same key = %d (want 1)", maxConc)
	}

	// 4. Rate-limited exponential backoff & Forget(key)
	wq.AddRateLimited("flaky")
	if wq.NumRequeues("flaky") != 1 {
		t.Fatalf("expected NumRequeues=1, got %d", wq.NumRequeues("flaky"))
	}
	kFlaky, _ := wq.Get()
	if kFlaky != "flaky" {
		t.Fatalf("expected delayed flaky key, got %q", kFlaky)
	}
	wq.Done("flaky")
	wq.AddRateLimited("flaky")
	if wq.NumRequeues("flaky") != 2 {
		t.Fatalf("expected NumRequeues=2, got %d", wq.NumRequeues("flaky"))
	}
	kFlaky2, _ := wq.Get()
	wq.Forget(kFlaky2)
	wq.Done(kFlaky2)
	if wq.NumRequeues("flaky") != 0 {
		t.Fatalf("expected NumRequeues=0 after Forget, got %d", wq.NumRequeues("flaky"))
	}
}

func BenchmarkResourceStoreCASUpdate(b *testing.B) {
	store := NewResourceStore()
	obj, err := store.Create(ResourceObject{
		Namespace: "bench",
		Kind:      "Config",
		Name:      "item-1",
		Spec:      map[string]any{"v": 0},
	})
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		obj.Spec["v"] = i
		obj, err = store.Update(obj)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRateLimitingWorkQueueAddGetDone(b *testing.B) {
	wq := NewRateLimitingWorkQueue[string]()
	defer wq.ShutDown()
	keys := make([]string, 256)
	for i := range keys {
		keys[i] = fmt.Sprintf("ns/Kind/obj-%d", i)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		k := keys[i&255]
		wq.Add(k)
		got, _ := wq.Get()
		wq.Done(got)
	}
}
