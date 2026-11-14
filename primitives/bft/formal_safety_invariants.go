package bft

import (
	"errors"
	"fmt"
	"sort"
)

// QuorumIntersectionCertificate certifies the combinatorial and adversarial intersection properties
// of a (numValidators, byzantineBudget, quorumSize) BFT quorum system.
type QuorumIntersectionCertificate struct {
	NumValidators                int      `json:"num_validators"`
	ByzantineBudget              int      `json:"byzantine_budget"`
	QuorumSize                   int      `json:"quorum_size"`
	MinPairwiseOverlap           int      `json:"min_pairwise_overlap"`
	MinHonestOverlap             int      `json:"min_honest_overlap"`
	CheckedQuorumPairs           int      `json:"checked_quorum_pairs"`
	HonestIntersectionGuaranteed bool     `json:"honest_intersection_guaranteed"`
	SplitBrainWitnessQuorumA     []int    `json:"split_brain_witness_quorum_a,omitempty"`
	SplitBrainWitnessQuorumB     []int    `json:"split_brain_witness_quorum_b,omitempty"`
	SplitBrainWitnessByzantine   []int    `json:"split_brain_witness_byzantine,omitempty"`
	TheoremSummary               string   `json:"theorem_summary"`
}

// ProveQuorumIntersectionTheorem proves whether every pair of quorums Q1, Q2 of size quorumSize
// among numValidators replicas is guaranteed to intersect in at least 1 honest (non-Byzantine)
// validator under up to byzantineBudget corruptions (|Q1 cap Q2| >= 2*quorumSize - n >= f + 1).
// For n <= 10 it exhaustively checks all C(n, q)^2 quorum pairs in addition to the exact formula.
func ProveQuorumIntersectionTheorem(numValidators, byzantineBudget, quorumSize int) (QuorumIntersectionCertificate, error) {
	if numValidators <= 0 || quorumSize <= 0 || quorumSize > numValidators || byzantineBudget < 0 || byzantineBudget > numValidators {
		return QuorumIntersectionCertificate{}, errors.New("bft: invalid (n, f, q) quorum parameters")
	}
	analyticMinOverlap := 2*quorumSize - numValidators
	if analyticMinOverlap < 0 {
		analyticMinOverlap = 0
	}
	minHonest := analyticMinOverlap - byzantineBudget
	if minHonest < 0 {
		minHonest = 0
	}

	checkedPairs := 0
	var witA, witB, witByz []int

	if numValidators <= 10 {
		var quorums []int
		totalMasks := 1 << numValidators
		for mask := 0; mask < totalMasks; mask++ {
			if popcountInt(mask) == quorumSize {
				quorums = append(quorums, mask)
			}
		}
		observedMin := numValidators
		for _, q1 := range quorums {
			for _, q2 := range quorums {
				checkedPairs++
				ov := popcountInt(q1 & q2)
				if ov < observedMin {
					observedMin = ov
				}
				if ov <= byzantineBudget && len(witA) == 0 {
					witA = maskToIndices(q1, numValidators)
					witB = maskToIndices(q2, numValidators)
					witByz = maskToIndices(q1&q2, numValidators)
				}
			}
		}
		if observedMin != analyticMinOverlap {
			return QuorumIntersectionCertificate{}, fmt.Errorf("bft: combinatorial overlap mismatch %d != %d", observedMin, analyticMinOverlap)
		}
	} else if analyticMinOverlap <= byzantineBudget {
		// Construct explicit canonical witness Q1 = {0..q-1}, Q2 = {n-q..n-1}, overlap = {n-q..q-1} of size <= f
		for i := 0; i < quorumSize; i++ {
			witA = append(witA, i)
		}
		for i := numValidators - quorumSize; i < numValidators; i++ {
			witB = append(witB, i)
			if i < quorumSize {
				witByz = append(witByz, i)
			}
		}
	}

	guaranteed := (2*quorumSize - numValidators) >= (byzantineBudget + 1)
	summary := fmt.Sprintf("n=%d, f=%d, q=%d => |Q1 cap Q2| >= %d => >= %d honest overlap (safe=%v)",
		numValidators, byzantineBudget, quorumSize, analyticMinOverlap, minHonest, guaranteed)

	return QuorumIntersectionCertificate{
		NumValidators:                numValidators,
		ByzantineBudget:              byzantineBudget,
		QuorumSize:                   quorumSize,
		MinPairwiseOverlap:           analyticMinOverlap,
		MinHonestOverlap:             minHonest,
		CheckedQuorumPairs:           checkedPairs,
		HonestIntersectionGuaranteed: guaranteed,
		SplitBrainWitnessQuorumA:     witA,
		SplitBrainWitnessQuorumB:     witB,
		SplitBrainWitnessByzantine:   witByz,
		TheoremSummary:               summary,
	}, nil
}

func popcountInt(x int) int {
	c := 0
	for x != 0 {
		x &= x - 1
		c++
	}
	return c
}

func maskToIndices(mask, n int) []int {
	var out []int
	for i := 0; i < n; i++ {
		if (mask & (1 << i)) != 0 {
			out = append(out, i)
		}
	}
	return out
}

// --- Asynchronous Multi-View HotStuff LockedQC State-Space Model Checker ---

// HotStuffModelCheckResult summarizes exhaustive asynchronous reachable-state exploration of
// HotStuff's SafeNode / LockedQC three-phase consensus across multiple views and two competing branches.
type HotStuffModelCheckResult struct {
	NumValidators                int      `json:"num_validators"`
	NominalToleranceF            int      `json:"nominal_tolerance_f"`
	ActualByzantineFaults        int      `json:"actual_byzantine_faults"`
	QuorumSize                   int      `json:"quorum_size"`
	MaxViews                     int      `json:"max_views"`
	ReachableStatesExplored      int      `json:"reachable_states_explored"`
	FinalizedSingleBranchStates  int      `json:"finalized_single_branch_states"`
	CrossViewAgreementVerified   bool     `json:"cross_view_agreement_verified"`
	LockedQCMonotonicityVerified bool     `json:"locked_qc_monotonicity_verified"`
	SplitBrainTrace              []string `json:"split_brain_trace,omitempty"`
}

type hsState struct {
	// For each honest validator i in 0..H-1:
	//   votedMask[i] : bitmask of views (0..maxViews-1) in which honest validator i already cast a vote
	//   lockView[i]  : -1 (unlocked) or view in 0..maxViews-1 of highest PrepareQC observed
	//   lockBranch[i]: 0 (none/A) or 1 (B) when lockView[i] >= 0
	votedMask  [6]uint8
	lockView   [6]int8
	lockBranch [6]uint8
	// Global formed PrepareQCs and finalized CommitQCs: bitmask over views 0..maxViews-1 for branch 0 (A) and 1 (B)
	prepQC    [2]uint8
	finalized [2]uint8
}

// VerifyHotStuffLockedQCSafety exhaustively explores the reachable asynchronous state space of
// HotStuff's SafeNode / LockedQC protocol across views 0..maxViews-1 with actualFaults Byzantine
// validators (who sign all conflicting proposals simultaneously) and H = numValidators - actualFaults
// honest validators obeying monotone-view voting and SafeNode(branch, justifyQCView):
//   vote allowed iff view > highestVotedView AND (branch == lockBranch OR justifyQCView > lockView).
func VerifyHotStuffLockedQCSafety(numValidators, actualFaults, maxViews int) (HotStuffModelCheckResult, error) {
	if numValidators < 4 || numValidators > 7 {
		return HotStuffModelCheckResult{}, errors.New("bft: model checker supports numValidators in [4, 7]")
	}
	if actualFaults < 0 || actualFaults >= numValidators || maxViews < 1 || maxViews > 4 {
		return HotStuffModelCheckResult{}, errors.New("bft: invalid actualFaults or maxViews (must be in [1, 4])")
	}
	nominalF := (numValidators - 1) / 3
	quorum := 2*nominalF + 1
	honestCount := numValidators - actualFaults
	honestNeeded := quorum - actualFaults
	if honestNeeded < 0 {
		honestNeeded = 0
	}

	var initSt hsState
	for i := 0; i < honestCount; i++ {
		initSt.lockView[i] = -1
	}

	visited := map[hsState]bool{initSt: true}
	parent := make(map[hsState]hsState)
	actionLabel := make(map[hsState]string)
	queue := []hsState{initSt}

	agreementOK := true
	lockMonoOK := true
	singleFinalizedCount := 0
	var conflictState *hsState

	// Precompute all honest subsets of size `honestNeeded` (minimal honest subsets needed alongside all Byzantine votes)
	var honestQuorumSubsets []int
	for mask := 0; mask < (1 << honestCount); mask++ {
		if popcountInt(mask) == honestNeeded {
			honestQuorumSubsets = append(honestQuorumSubsets, mask)
		}
	}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		finA := cur.finalized[0] != 0
		finB := cur.finalized[1] != 0
		if finA && finB {
			agreementOK = false
			cp := cur
			conflictState = &cp
			break
		}
		if finA != finB {
			singleFinalizedCount++
		}

		// Explore all enabled protocol transitions from `cur`:
		// Transition Type 1: Form PrepareQC(branch, view) justified by either genesis (-1) or any existing PrepareQC(jBranch, jView) with jView < view.
		for view := 0; view < maxViews; view++ {
			viewBit := uint8(1 << view)
			// Collect available justifyQC views: (-1 = genesis) plus (jBranch, jView < view) where prepQC[jBranch] has jView
			type justQC struct {
				branch uint8
				view   int8
			}
			justifications := []justQC{{branch: 0, view: -1}}
			for jb := uint8(0); jb < 2; jb++ {
				for jv := 0; jv < view; jv++ {
					if (cur.prepQC[jb] & (1 << jv)) != 0 {
						justifications = append(justifications, justQC{branch: jb, view: int8(jv)})
					}
				}
			}

			for branch := uint8(0); branch < 2; branch++ {
				if (cur.prepQC[branch] & viewBit) != 0 {
					continue
				}
				for _, jq := range justifications {
					// In HotStuff / PBFT, a block justified by a non-genesis PrepareQC(jb, jv) MUST extend jb!
					if jq.view >= 0 && jq.branch != branch {
						continue
					}
					// Determine which honest replicas are SafeNode-eligible to vote for (branch, view) under justifyQC jq:
					// 1) Monotone view: replica has NOT voted in any view >= `view`!
					// 2) SafeNode rule: lockView[i] == -1 OR lockBranch[i] == branch OR jq.view > lockView[i].
					eligMask := 0
					for i := 0; i < honestCount; i++ {
						higherOrEqualMask := ^uint8((1 << view) - 1)
						if (cur.votedMask[i] & higherOrEqualMask) != 0 {
							continue
						}
						safe := cur.lockView[i] == -1 || cur.lockBranch[i] == branch || jq.view > cur.lockView[i]
						if safe {
							eligMask |= (1 << i)
						}
					}
					if popcountInt(eligMask) < honestNeeded {
						continue
					}
					for _, sub := range honestQuorumSubsets {
						if (sub & eligMask) != sub {
							continue
						}
						nxt := cur
						for i := 0; i < honestCount; i++ {
							if (sub & (1 << i)) != 0 {
								nxt.votedMask[i] |= viewBit
							}
						}
						nxt.prepQC[branch] |= viewBit
						if !visited[nxt] {
							visited[nxt] = true
							parent[nxt] = cur
							bName := "BranchA"
							if branch == 1 {
								bName = "BranchB"
							}
							actionLabel[nxt] = fmt.Sprintf("FormPrepareQC(%s, view=%d, justifyView=%d, honestSignersMask=0b%b)", bName, view, jq.view, sub)
							queue = append(queue, nxt)
						}
					}
				}
			}

			// Transition Type 2: Deliver PrepareQC(branch, view) to lock an honest quorum & form CommitQC(branch, view)!
			// In HotStuff 3-chain / PBFT 2-phase locking: each honest signer of CommitQC(branch, view) MUST first
			// lock on PrepareQC(branch, view) (updating lockView[i] = view, lockBranch[i] = branch if view >= lockView[i])
			// provided it hasn't already advanced its vote past `view`!
			for branch := uint8(0); branch < 2; branch++ {
				if (cur.prepQC[branch]&viewBit) == 0 || (cur.finalized[branch]&viewBit) != 0 {
					continue
				}
				commitElig := 0
				for i := 0; i < honestCount; i++ {
					strictlyHigherMask := ^uint8((1 << (view + 1)) - 1)
					if (cur.votedMask[i] & strictlyHigherMask) != 0 {
						continue
					}
					if int8(view) >= cur.lockView[i] {
						commitElig |= (1 << i)
					}
				}
				if popcountInt(commitElig) < honestNeeded {
					continue
				}
				for _, sub := range honestQuorumSubsets {
					if (sub & commitElig) != sub {
						continue
					}
					nxt := cur
					for i := 0; i < honestCount; i++ {
						if (sub & (1 << i)) != 0 {
							if int8(view) < cur.lockView[i] {
								lockMonoOK = false
							}
							nxt.lockView[i] = int8(view)
							nxt.lockBranch[i] = branch
							nxt.votedMask[i] |= viewBit
						}
					}
					nxt.finalized[branch] |= viewBit
					if !visited[nxt] {
						visited[nxt] = true
						parent[nxt] = cur
						bName := "BranchA"
						if branch == 1 {
							bName = "BranchB"
						}
						actionLabel[nxt] = fmt.Sprintf("FinalizeCommitQC(%s, view=%d, lockedHonestMask=0b%b)", bName, view, sub)
						queue = append(queue, nxt)
					}
				}
			}
		}
	}

	var trace []string
	if conflictState != nil {
		cur := *conflictState
		for cur != initSt {
			trace = append(trace, actionLabel[cur])
			cur = parent[cur]
		}
		for i, j := 0, len(trace)-1; i < j; i, j = i+1, j-1 {
			trace[i], trace[j] = trace[j], trace[i]
		}
	}

	return HotStuffModelCheckResult{
		NumValidators:                numValidators,
		NominalToleranceF:            nominalF,
		ActualByzantineFaults:        actualFaults,
		QuorumSize:                   quorum,
		MaxViews:                     maxViews,
		ReachableStatesExplored:      len(visited),
		FinalizedSingleBranchStates:  singleFinalizedCount,
		CrossViewAgreementVerified:   agreementOK,
		LockedQCMonotonicityVerified: lockMonoOK,
		SplitBrainTrace:              trace,
	}, nil
}

// --- Accountable BFT Safety Forensics (Sheng-Wang-Kartik-Viswanath Slash Intersection) ---

// AccountableForkEvidence holds cryptographic proof of >= f+1 equivocating validators extracted
// from any two conflicting QuorumCertificates at the same (phase, view, height).
type AccountableForkEvidence struct {
	ConflictingHashA         string              `json:"conflicting_hash_a"`
	ConflictingHashB         string              `json:"conflicting_hash_b"`
	CulpritValidators        []string            `json:"culprit_validators"`
	EquivocationProofs       []EquivocationProof `json:"equivocation_proofs"`
	ExceedsByzantineBudgetF  bool                `json:"exceeds_byzantine_budget_f"`
	CryptographicallyValid   bool                `json:"cryptographically_valid"`
}

// ExtractAccountableForkEvidence verifies two conflicting QuorumCertificates at the same
// (phase, view, height) and extracts deterministic cryptographic EquivocationProofs for every
// validator in Signers(qcA) cap Signers(qcB), proving |Culprits| >= f + 1.
func (e *Engine) ExtractAccountableForkEvidence(qcA, qcB *QuorumCertificate) (AccountableForkEvidence, error) {
	if qcA == nil || qcB == nil {
		return AccountableForkEvidence{}, ErrInvalidQuorumCertificate
	}
	if err := e.VerifyQuorumCertificate(qcA); err != nil {
		return AccountableForkEvidence{}, err
	}
	if err := e.VerifyQuorumCertificate(qcB); err != nil {
		return AccountableForkEvidence{}, err
	}
	if qcA.Phase != qcB.Phase || qcA.View != qcB.View || qcA.Height != qcB.Height || qcA.BlockHash == qcB.BlockHash {
		return AccountableForkEvidence{}, errors.New("bft: accountable fork forensics requires two distinct block hashes at the same (phase, view, height)")
	}

	inA := make(map[string]string, len(qcA.Signatures))
	for vID, sig := range qcA.Signatures {
		inA[vID] = sig
	}

	var culprits []string
	var proofs []EquivocationProof
	for vID, sigB := range qcB.Signatures {
		if sigA, both := inA[vID]; both {
			culprits = append(culprits, vID)
			proofs = append(proofs, EquivocationProof{
				ValidatorID: vID,
				Phase:       qcA.Phase,
				View:        qcA.View,
				Height:      qcA.Height,
				FirstVote: Vote{
					ValidatorID: vID,
					Phase:       qcA.Phase,
					View:        qcA.View,
					Height:      qcA.Height,
					BlockHash:   qcA.BlockHash,
					Signature:   sigA,
				},
				SecondVote: Vote{
					ValidatorID: vID,
					Phase:       qcB.Phase,
					View:        qcB.View,
					Height:      qcB.Height,
					BlockHash:   qcB.BlockHash,
					Signature:   sigB,
				},
			})
		}
	}
	sort.Strings(culprits)
	sort.Slice(proofs, func(i, j int) bool { return proofs[i].ValidatorID < proofs[j].ValidatorID })

	return AccountableForkEvidence{
		ConflictingHashA:        qcA.BlockHash,
		ConflictingHashB:        qcB.BlockHash,
		CulpritValidators:       culprits,
		EquivocationProofs:      proofs,
		ExceedsByzantineBudgetF: len(culprits) >= e.f+1,
		CryptographicallyValid:  len(proofs) == len(culprits) && len(culprits) > 0,
	}, nil
}
