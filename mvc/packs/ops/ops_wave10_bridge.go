package ops

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/crypto"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/vass"
)

// MLSTreeKEMReconcileVASSReport summarizes the Wave 10 Ops verification suite across:
//   - crypto v0.2.0: RFC 9420 MLS TreeKEM O(log N) group key agreement (CreateMLSGroup, AddMember,
//     CommitUpdatePath, RemoveMember forward/post-compromise secrecy) + Signal Double Ratchet
//     out-of-order skipped-key decryption & replay rejection
//   - reconcile v0.3.0: Kubernetes-grade ResourceStore optimistic CAS, lifecycle Finalizers,
//     OwnerReference Foreground/Background Garbage Collector, and RateLimitingWorkQueue dirty/processing invariant
//   - vass v0.2.0: Backward Coverability on infinite-state Vector Addition Systems with States
//     (Dickson's Lemma antichain saturation) + Rackoff ω-Boundedness witness certification
type MLSTreeKEMReconcileVASSReport struct {
	CryptoVersion                        string `json:"crypto_version"`
	ReconcileVersion                     string `json:"reconcile_version"`
	VASSVersion                          string `json:"vass_version"`
	MLSInitialGroupSize                  int    `json:"mls_initial_group_size"`
	MLSLogNCiphertextCount               int    `json:"mls_log_n_ciphertext_count"`
	MLSEpochSynchronizedOK               bool   `json:"mls_epoch_synchronized_ok"`
	MLSPostRemovalEvictionVerified       bool   `json:"mls_post_removal_eviction_verified"`
	DoubleRatchetOutOfOrderDelivered     int    `json:"double_ratchet_out_of_order_delivered"`
	DoubleRatchetReplayRejected          bool   `json:"double_ratchet_replay_rejected"`
	ReconcileCASConflictRejected         bool   `json:"reconcile_cas_conflict_rejected"`
	ReconcileForegroundFinalizerBlocked  bool   `json:"reconcile_foreground_finalizer_blocked"`
	ReconcileOwnerGCCascadedOK           bool   `json:"reconcile_owner_gc_cascaded_ok"`
	WorkQueueDirtyProcessingSerializedOK bool   `json:"work_queue_dirty_processing_serialized_ok"`
	VASSCoverableWitnessVerified         bool   `json:"vass_coverable_witness_verified"`
	VASSUncoverableAntichainBasisSize    int    `json:"vass_uncoverable_antichain_basis_size"`
	VASSUnboundedOmegaWitnessVerified    bool   `json:"vass_unbounded_omega_witness_verified"`
	VASSBoundedMutexVerified             bool   `json:"vass_bounded_mutex_verified"`
	AllCertified                         bool   `json:"all_certified"`
}

// VerifyMLSTreeKEMReconcileAndVASS executes the Wave 10 Ops verification suite.
func VerifyMLSTreeKEMReconcileAndVASS(ctx context.Context) (*MLSTreeKEMReconcileVASSReport, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 1. crypto v0.2.0: RFC 9420 MLS TreeKEM (N = 8 members -> log2(8) = 3 ciphertexts) + Double Ratchet
	const numMembers = 8
	bundles := make([]*crypto.MLSKeyPackageBundle, numMembers)
	for i := 0; i < numMembers; i++ {
		b, err := crypto.GenerateMLSKeyPackage(fmt.Sprintf("ops-node-%d@rawgo.dev", i), crypto.MLSSuiteX25519AES256GCM)
		if err != nil {
			return nil, fmt.Errorf("ops/wave10: GenerateMLSKeyPackage(%d): %w", i, err)
		}
		bundles[i] = b
	}

	members := make([]*crypto.MLSGroup, numMembers)
	creator, err := crypto.CreateMLSGroup([]byte("rawgo-ops-wave10-mls"), bundles[0])
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: CreateMLSGroup: %w", err)
	}
	members[0] = creator

	for m := 1; m < numMembers; m++ {
		commit, welcome, err := members[0].AddMember(&bundles[m].Public)
		if err != nil {
			return nil, fmt.Errorf("ops/wave10: AddMember(%d): %w", m, err)
		}
		for existing := 1; existing < m; existing++ {
			if err := members[existing].ProcessCommit(commit); err != nil {
				return nil, fmt.Errorf("ops/wave10: ProcessCommit(Add %d) on %d: %w", m, existing, err)
			}
		}
		joined, err := crypto.JoinMLSGroupFromWelcome(welcome, bundles[m])
		if err != nil {
			return nil, fmt.Errorf("ops/wave10: JoinMLSGroupFromWelcome(%d): %w", m, err)
		}
		members[m] = joined
	}

	// Populate internal binary tree via CommitUpdatePath across all 8 leaves so TreeKEM achieves O(log2(8)) == 3 ciphertexts.
	for sender := 0; sender < numMembers; sender++ {
		upCommit, err := members[sender].CommitUpdatePath()
		if err != nil {
			return nil, fmt.Errorf("ops/wave10: CommitUpdatePath(%d): %w", sender, err)
		}
		for recv := 0; recv < numMembers; recv++ {
			if recv != sender {
				if err := members[recv].ProcessCommit(upCommit); err != nil {
					return nil, fmt.Errorf("ops/wave10: ProcessCommit(UpdatePath %d->%d): %w", sender, recv, err)
				}
			}
		}
	}

	logCommit, err := members[3].CommitUpdatePath()
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: CommitUpdatePath(logN): %w", err)
	}
	logNCT := logCommit.CiphertextCount()
	for recv := 0; recv < numMembers; recv++ {
		if recv != 3 {
			if err := members[recv].ProcessCommit(logCommit); err != nil {
				return nil, fmt.Errorf("ops/wave10: ProcessCommit(logCommit -> %d): %w", recv, err)
			}
		}
	}

	epochSyncOK := true
	refAuth := members[0].EpochAuthenticator()
	refHash := members[0].ComputeTreeHash()
	for i := 1; i < numMembers; i++ {
		if members[i].EpochAuthenticator() != refAuth || members[i].ComputeTreeHash() != refHash {
			epochSyncOK = false
			break
		}
	}

	// Evict member 5 via RemoveMember and verify forward secrecy on post-eviction application messages.
	remCommit, err := members[1].RemoveMember(5)
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: RemoveMember(5): %w", err)
	}
	evictedErr := members[5].ProcessCommit(remCommit)
	evictedBlocked := errors.Is(evictedErr, crypto.ErrMLSMemberRemoved)
	for _, idx := range []int{0, 2, 3, 4, 6, 7} {
		if err := members[idx].ProcessCommit(remCommit); err != nil {
			return nil, fmt.Errorf("ops/wave10: ProcessCommit(Remove 5 -> %d): %w", idx, err)
		}
	}
	postEvictCipher, err := members[0].EncryptApplicationMessage([]byte("control-plane-rotation-v10"), []byte("ops-aad"))
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: EncryptApplicationMessage: %w", err)
	}
	decPlain, err := members[7].DecryptApplicationMessage(postEvictCipher, []byte("ops-aad"))
	if err != nil || !bytes.Equal(decPlain, []byte("control-plane-rotation-v10")) {
		return nil, fmt.Errorf("ops/wave10: DecryptApplicationMessage on active member failed: %v", err)
	}
	_, evictedDecErr := members[5].DecryptApplicationMessage(postEvictCipher, []byte("ops-aad"))
	evictionVerified := evictedBlocked && evictedDecErr != nil

	// Signal Double Ratchet: 4 out-of-order messages + replay rejection
	var sharedRoot [32]byte
	if _, err := rand.Read(sharedRoot[:]); err != nil {
		return nil, err
	}
	bobInitPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	alice, err := crypto.NewDoubleRatchetInitiator(sharedRoot, bobInitPriv.PublicKey(), 8)
	if err != nil {
		return nil, err
	}
	bob, err := crypto.NewDoubleRatchetResponder(sharedRoot, bobInitPriv, 8)
	if err != nil {
		return nil, err
	}
	drAAD := []byte("ops-double-ratchet-v10")
	drMsgs := make([]*crypto.DoubleRatchetMessage, 4)
	for i := 0; i < 4; i++ {
		m, err := alice.EncryptMessage([]byte(fmt.Sprintf("ops-cmd-%d", i)), drAAD)
		if err != nil {
			return nil, err
		}
		drMsgs[i] = m
	}
	ooDelivered := 0
	for _, idx := range []int{3, 1, 0, 2} {
		plain, err := bob.DecryptMessage(drMsgs[idx], drAAD)
		if err != nil || string(plain) != fmt.Sprintf("ops-cmd-%d", idx) {
			return nil, fmt.Errorf("ops/wave10: DoubleRatchet out-of-order(%d) failed: %v", idx, err)
		}
		ooDelivered++
	}
	_, replayErr := bob.DecryptMessage(drMsgs[1], drAAD)
	replayRejected := errors.Is(replayErr, crypto.ErrDoubleRatchetReplayOrAuth)

	// 2. reconcile v0.3.0: ResourceStore CAS + Finalizers + Foreground OwnerReference GC + RateLimitingWorkQueue
	store := reconcile.NewResourceStore()
	var finalizerRan bool
	store.RegisterFinalizer("volume/detach", func(_ context.Context, _ *reconcile.ResourceObject) error {
		finalizerRan = true
		return nil
	})
	fgParent, err := store.Create(reconcile.ResourceObject{
		Namespace: "prod",
		Kind:      "StatefulSet",
		Name:      "etcd-cluster",
		Spec:      map[string]any{"replicas": 3},
	})
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: store.Create parent: %w", err)
	}
	staleClone := fgParent.Clone()
	updParent := fgParent.Clone()
	updParent.Spec["replicas"] = 5
	if _, err := store.Update(updParent); err != nil {
		return nil, fmt.Errorf("ops/wave10: store.Update parent: %w", err)
	}
	_, casErr := store.Update(staleClone)
	casConflictRejected := errors.Is(casErr, reconcile.ErrConflictResourceVersion)

	fgChild, err := store.Create(reconcile.ResourceObject{
		Namespace:  "prod",
		Kind:       "Pod",
		Name:       "etcd-cluster-0",
		Finalizers: []string{"volume/detach"},
		OwnerReferences: []reconcile.OwnerReference{{
			Kind:               "StatefulSet",
			Name:               fgParent.Name,
			UID:                fgParent.UID,
			Controller:         true,
			BlockOwnerDeletion: true,
		}},
	})
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: store.Create child: %w", err)
	}

	if _, purged, err := store.Delete(fgParent.Key(), reconcile.WithPropagationPolicy(reconcile.PropagationForeground)); err != nil || purged {
		return nil, fmt.Errorf("ops/wave10: expected Foreground delete to attach finalizer without immediate purge")
	}
	if _, err := reconcile.RunGarbageCollector(ctx, store); err != nil {
		return nil, fmt.Errorf("ops/wave10: RunGarbageCollector pass 1: %w", err)
	}
	_, parentStillBlocked := store.Get(fgParent.Key())
	childPurged, err := store.ProcessFinalizers(ctx, fgChild.Key())
	if err != nil || !childPurged || !finalizerRan {
		return nil, fmt.Errorf("ops/wave10: ProcessFinalizers child failed: purged=%v err=%v", childPurged, err)
	}
	if _, err := reconcile.RunGarbageCollector(ctx, store); err != nil {
		return nil, fmt.Errorf("ops/wave10: RunGarbageCollector pass 2: %w", err)
	}
	_, parentAfterUnblock := store.Get(fgParent.Key())
	gcCascadedOK := parentStillBlocked && !parentAfterUnblock

	wq := reconcile.NewRateLimitingWorkQueue[reconcile.Key](reconcile.RateLimitingWorkQueueConfig{
		BaseDelay: 2 * time.Millisecond,
		MaxDelay:  20 * time.Millisecond,
	})
	kTest := reconcile.NewKey("prod", "StatefulSet", "etcd-cluster")
	wq.Add(kTest)
	wq.Add(kTest) // deduplicated while in ready queue
	gotK, sd := wq.Get()
	wq.Add(kTest) // dirty while in processing -> Len() must stay 0 until Done!
	lenWhileProcessing := wq.Len()
	wq.Done(gotK)
	lenAfterDone := wq.Len()
	wq.ShutDown()
	wqSerializedOK := !sd && gotK == kTest && lenWhileProcessing == 0 && lenAfterDone == 1

	// 3. vass v0.2.0: Backward Coverability (Dickson's Lemma) + Rackoff ω-Boundedness
	doublerVASS := &vass.VASS{
		States:         []string{"PumpMode", "ReloadMode", "Committed"},
		Dimension:      3,
		Counters:       []string{"c0", "c1", "permit"},
		InitialState:   0,
		InitialMarking: []int{1, 0, 1},
		Transitions: []vass.VASSTransition{
			{Name: "double_step", From: 0, To: 0, Pre: []int{1, 0, 1}, Post: []int{0, 2, 1}},
			{Name: "enter_reload", From: 0, To: 1, Pre: []int{0, 0, 1}, Post: []int{0, 0, 0}},
			{Name: "transfer_back", From: 1, To: 1, Delta: []int{1, -1, 0}},
			{Name: "exit_reload", From: 1, To: 0, Pre: []int{0, 0, 0}, Post: []int{0, 0, 1}},
			{Name: "commit", From: 0, To: 2, Pre: []int{0, 0, 1}, Post: []int{0, 0, 0}},
		},
	}
	covRep, err := vass.DecideBackwardCoverabilityVASS(vass.BackwardCoverabilityQuery{
		System:         doublerVASS,
		InitialState:   0,
		InitialMarking: []int{1, 0, 1},
		TargetState:    2,
		TargetMarking:  []int{0, 6, 0},
	})
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: DecideBackwardCoverabilityVASS(coverable): %w", err)
	}
	uncovRep, err := vass.DecideBackwardCoverabilityVASS(vass.BackwardCoverabilityQuery{
		System:         doublerVASS,
		InitialState:   0,
		InitialMarking: []int{1, 0, 1},
		TargetState:    2,
		TargetMarking:  []int{0, 2, 1},
	})
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: DecideBackwardCoverabilityVASS(uncoverable): %w", err)
	}
	unbRep, err := vass.AnalyzeVASSBoundedness(doublerVASS, 5000)
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: AnalyzeVASSBoundedness(unbounded): %w", err)
	}
	mutexVASS, err := vass.VASSFromPetriNet(&vass.VASSNet{
		Places:      []string{"Idle", "CriticalSection", "Mutex"},
		Transitions: []string{"Acquire", "Release"},
		Pre:         [][]int{{1, 0, 1}, {0, 1, 0}},
		Post:        [][]int{{0, 1, 0}, {1, 0, 1}},
		Initial:     []int{3, 0, 1},
	})
	if err != nil {
		return nil, err
	}
	bndRep, err := vass.AnalyzeVASSBoundedness(mutexVASS, 5000)
	if err != nil {
		return nil, fmt.Errorf("ops/wave10: AnalyzeVASSBoundedness(bounded): %w", err)
	}

	covOK := covRep.Coverable && covRep.WitnessVerified && covRep.AntichainVerified && !uncovRep.Coverable && uncovRep.AntichainVerified
	unbOK := !unbRep.Bounded && unbRep.CertificateVerified && unbRep.PumpingWitness != nil && unbRep.PumpingWitness.WitnessVerified &&
		unbRep.CounterBounds[0] == vass.Omega && unbRep.CounterBounds[2] == 1
	bndOK := bndRep.Bounded && bndRep.DeadlockFree && bndRep.CertificateVerified && bndRep.CounterBounds[1] == 1

	allOK := logNCT == 3 &&
		epochSyncOK &&
		evictionVerified &&
		ooDelivered == 4 &&
		replayRejected &&
		casConflictRejected &&
		gcCascadedOK &&
		wqSerializedOK &&
		covOK &&
		unbOK &&
		bndOK

	return &MLSTreeKEMReconcileVASSReport{
		CryptoVersion:                        "v0.3.0",
		ReconcileVersion:                     "v" + reconcile.Version,
		VASSVersion:                          vass.Version,
		MLSInitialGroupSize:                  numMembers,
		MLSLogNCiphertextCount:               logNCT,
		MLSEpochSynchronizedOK:               epochSyncOK,
		MLSPostRemovalEvictionVerified:       evictionVerified,
		DoubleRatchetOutOfOrderDelivered:     ooDelivered,
		DoubleRatchetReplayRejected:          replayRejected,
		ReconcileCASConflictRejected:         casConflictRejected,
		ReconcileForegroundFinalizerBlocked:  parentStillBlocked,
		ReconcileOwnerGCCascadedOK:           gcCascadedOK,
		WorkQueueDirtyProcessingSerializedOK: wqSerializedOK,
		VASSCoverableWitnessVerified:         covOK,
		VASSUncoverableAntichainBasisSize:    uncovRep.TotalBasisElements,
		VASSUnboundedOmegaWitnessVerified:    unbOK,
		VASSBoundedMutexVerified:             bndOK,
		AllCertified:                         allOK,
	}, nil
}
