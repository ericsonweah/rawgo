// Package bft provides a zero-dependency 3f+1 Byzantine Fault Tolerant (PBFT / HotStuff-style)
// consensus engine with Pre-Prepare / Prepare / Commit phases, 2f+1 cryptographic Quorum
// Certificates (QC), double-sign equivocation detection/slashing, and view-change leader rotation.
package bft

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

var (
	// ErrInsufficientValidators is returned when fewer than 4 validators (3f+1 for f=1) are configured.
	ErrInsufficientValidators = errors.New("bft: cluster requires at least 4 validators (3f+1 where f >= 1)")
	// ErrUnknownValidator is returned when a non-member attempts to propose or vote.
	ErrUnknownValidator = errors.New("bft: unknown validator ID")
	// ErrValidatorSlashed is returned when a slashed Byzantine validator attempts to participate.
	ErrValidatorSlashed = errors.New("bft: validator has been slashed for equivocation")
	// ErrNotViewLeader is returned when a non-primary validator attempts to propose a block for the current view.
	ErrNotViewLeader = errors.New("bft: proposer is not the elected leader for the current view")
	// ErrEquivocationDetected is returned when a validator double-signs conflicting block hashes at the same (phase, view, height).
	ErrEquivocationDetected = errors.New("bft: double-sign equivocation detected and validator slashed")
	// ErrPrepareQCRequired is returned when a Commit vote is cast before a 2f+1 PrepareQC exists for the block.
	ErrPrepareQCRequired = errors.New("bft: cannot cast COMMIT vote before 2f+1 PREPARE quorum certificate is formed")
	// ErrInvalidQuorumCertificate is returned when a QuorumCertificate fails cryptographic or threshold verification.
	ErrInvalidQuorumCertificate = errors.New("bft: invalid or insufficient quorum certificate")
)

// Phase represents a stage in the three-phase BFT state machine.
type Phase string

const (
	PhasePrePrepare Phase = "PRE_PREPARE"
	PhasePrepare    Phase = "PREPARE"
	PhaseCommit     Phase = "COMMIT"
	PhaseViewChange Phase = "VIEW_CHANGE"
)

// Vote represents a single validator's signed attestation for a (Phase, View, Height, BlockHash) tuple.
type Vote struct {
	ValidatorID string `json:"validator_id"`
	Phase       Phase  `json:"phase"`
	View        uint64 `json:"view"`
	Height      uint64 `json:"height"`
	BlockHash   string `json:"block_hash"`
	Signature   string `json:"signature"`
	Timestamp   int64  `json:"timestamp_unix_nano"`
}

// QuorumCertificate aggregates >= 2f+1 distinct validator signatures for a given BFT phase and block.
type QuorumCertificate struct {
	Phase        Phase             `json:"phase"`
	View         uint64            `json:"view"`
	Height       uint64            `json:"height"`
	BlockHash    string            `json:"block_hash"`
	QuorumSize   int               `json:"quorum_size"`
	Signers      []string          `json:"signers"`
	Signatures   map[string]string `json:"signatures"`
	FormedAtNano int64             `json:"formed_at_nano"`
}

// EquivocationProof is cryptographic evidence that a Byzantine validator signed two conflicting
// block hashes at the exact same (Phase, View, Height).
type EquivocationProof struct {
	ValidatorID string `json:"validator_id"`
	Phase       Phase  `json:"phase"`
	View        uint64 `json:"view"`
	Height      uint64 `json:"height"`
	FirstVote   Vote   `json:"first_vote"`
	SecondVote  Vote   `json:"second_vote"`
	SlashedAt   int64  `json:"slashed_at_nano"`
}

// Proposal represents a PRE_PREPARE block proposal broadcast by the view leader.
type Proposal struct {
	View       uint64             `json:"view"`
	Height     uint64             `json:"height"`
	ProposerID string             `json:"proposer_id"`
	ParentHash string             `json:"parent_hash"`
	BlockHash  string             `json:"block_hash"`
	Payload    []byte             `json:"payload"`
	Signature  string             `json:"signature"`
	PrepareQC  *QuorumCertificate `json:"prepare_qc,omitempty"`
	CommitQC   *QuorumCertificate `json:"commit_qc,omitempty"`
	Finalized  bool               `json:"finalized"`
}

// FinalizedBlock represents an immutable block committed with both a 2f+1 PrepareQC and 2f+1 CommitQC.
type FinalizedBlock struct {
	View       uint64             `json:"view"`
	Height     uint64             `json:"height"`
	ProposerID string             `json:"proposer_id"`
	ParentHash string             `json:"parent_hash"`
	BlockHash  string             `json:"block_hash"`
	Payload    []byte             `json:"payload"`
	PrepareQC  *QuorumCertificate `json:"prepare_qc"`
	CommitQC   *QuorumCertificate `json:"commit_qc"`
}

// ViewChangeCertificate proves >= 2f+1 validators agreed to transition to TargetView.
type ViewChangeCertificate struct {
	FromView   uint64            `json:"from_view"`
	TargetView uint64            `json:"target_view"`
	NewLeader  string            `json:"new_leader"`
	Reason     string            `json:"reason"`
	Signers    []string          `json:"signers"`
	Signatures map[string]string `json:"signatures"`
}

// Engine manages a 3f+1 Byzantine Fault Tolerant consensus cluster.
type Engine struct {
	mu              sync.RWMutex
	validators      []string
	validatorKeys   map[string][]byte
	f               int
	quorum          int
	currentView     uint64
	currentHeight   uint64
	lastCommitHash  string
	proposals       map[string]*Proposal // blockHash -> Proposal
	votes           map[string]map[string]Vote // key(phase:view:height) -> validatorID -> Vote
	viewChangeVotes map[uint64]map[string]Vote // targetView -> validatorID -> Vote
	slashed         map[string]*EquivocationProof
	finalized       []*FinalizedBlock
}

// NewEngine initializes a 3f+1 BFT consensus engine for the given validator IDs.
func NewEngine(validators []string, clusterSecret string) (*Engine, error) {
	if len(validators) < 4 {
		return nil, ErrInsufficientValidators
	}
	seen := make(map[string]bool, len(validators))
	clean := make([]string, 0, len(validators))
	for _, v := range validators {
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		clean = append(clean, v)
	}
	if len(clean) < 4 {
		return nil, ErrInsufficientValidators
	}
	n := len(clean)
	f := (n - 1) / 3
	quorum := 2*f + 1

	keys := make(map[string][]byte, n)
	for _, v := range clean {
		h := sha256.Sum256([]byte("rawgo-bft-key:" + clusterSecret + ":" + v))
		keys[v] = h[:]
	}
	genesis := sha256.Sum256([]byte("rawgo-bft-genesis"))
	return &Engine{
		validators:      clean,
		validatorKeys:   keys,
		f:               f,
		quorum:          quorum,
		currentView:     0,
		currentHeight:   1,
		lastCommitHash:  hex.EncodeToString(genesis[:]),
		proposals:       make(map[string]*Proposal),
		votes:           make(map[string]map[string]Vote),
		viewChangeVotes: make(map[uint64]map[string]Vote),
		slashed:         make(map[string]*EquivocationProof),
		finalized:       make([]*FinalizedBlock, 0),
	}, nil
}

// FaultTolerance returns f, the maximum number of Byzantine faults tolerated by the cluster.
func (e *Engine) FaultTolerance() int { return e.f }

// QuorumSize returns 2f+1, the number of validator votes required to form a QuorumCertificate.
func (e *Engine) QuorumSize() int { return e.quorum }

// LeaderForView returns the deterministic primary validator for the given view (validators[view % n]).
func (e *Engine) LeaderForView(view uint64) string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.validators[view%uint64(len(e.validators))]
}

// CurrentLeader returns the leader for the active view.
func (e *Engine) CurrentLeader() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.validators[e.currentView%uint64(len(e.validators))]
}

func (e *Engine) signDigest(validatorID, msg string) (string, error) {
	key, ok := e.validatorKeys[validatorID]
	if !ok {
		return "", ErrUnknownValidator
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(msg))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func voteDigest(phase Phase, view, height uint64, blockHash string) string {
	return fmt.Sprintf("%s|%d|%d|%s", phase, view, height, blockHash)
}

func slotKey(phase Phase, view, height uint64) string {
	return fmt.Sprintf("%s:%d:%d", phase, view, height)
}

// ProposeBlock creates a signed PRE_PREPARE block proposal from the current view leader.
func (e *Engine) ProposeBlock(proposerID string, payload []byte) (*Proposal, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if _, ok := e.validatorKeys[proposerID]; !ok {
		return nil, ErrUnknownValidator
	}
	if _, slashed := e.slashed[proposerID]; slashed {
		return nil, ErrValidatorSlashed
	}
	expectedLeader := e.validators[e.currentView%uint64(len(e.validators))]
	if proposerID != expectedLeader {
		return nil, fmt.Errorf("%w: got %s, expected %s for view %d", ErrNotViewLeader, proposerID, expectedLeader, e.currentView)
	}

	h := sha256.New()
	fmt.Fprintf(h, "%d|%d|%s|%s|", e.currentView, e.currentHeight, proposerID, e.lastCommitHash)
	h.Write(payload)
	blockHash := hex.EncodeToString(h.Sum(nil))

	sig, err := e.signDigest(proposerID, voteDigest(PhasePrePrepare, e.currentView, e.currentHeight, blockHash))
	if err != nil {
		return nil, err
	}

	cpPayload := make([]byte, len(payload))
	copy(cpPayload, payload)

	prop := &Proposal{
		View:       e.currentView,
		Height:     e.currentHeight,
		ProposerID: proposerID,
		ParentHash: e.lastCommitHash,
		BlockHash:  blockHash,
		Payload:    cpPayload,
		Signature:  sig,
	}
	e.proposals[blockHash] = prop
	return prop, nil
}

// CastVote records a validator's PREPARE or COMMIT vote. If the validator double-signs a
// conflicting blockHash at the same (phase, view, height), an EquivocationProof is generated
// and the validator is immediately slashed. Once 2f+1 honest votes accumulate, a QuorumCertificate
// is returned.
func (e *Engine) CastVote(validatorID string, phase Phase, view, height uint64, blockHash string) (*QuorumCertificate, *EquivocationProof, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if _, ok := e.validatorKeys[validatorID]; !ok {
		return nil, nil, ErrUnknownValidator
	}
	if _, slashed := e.slashed[validatorID]; slashed {
		return nil, nil, ErrValidatorSlashed
	}
	if phase != PhasePrepare && phase != PhaseCommit {
		return nil, nil, fmt.Errorf("bft: unsupported vote phase %q", phase)
	}

	// Enforce HotStuff / PBFT ordering: COMMIT votes require a valid PrepareQC on the proposal.
	if phase == PhaseCommit {
		prop, exists := e.proposals[blockHash]
		if !exists || prop.PrepareQC == nil {
			return nil, nil, ErrPrepareQCRequired
		}
	}

	sig, err := e.signDigest(validatorID, voteDigest(phase, view, height, blockHash))
	if err != nil {
		return nil, nil, err
	}
	newVote := Vote{
		ValidatorID: validatorID,
		Phase:       phase,
		View:        view,
		Height:      height,
		BlockHash:   blockHash,
		Signature:   sig,
		Timestamp:   time.Now().UnixNano(),
	}

	sKey := slotKey(phase, view, height)
	byVal, ok := e.votes[sKey]
	if !ok {
		byVal = make(map[string]Vote)
		e.votes[sKey] = byVal
	}

	// Check for Byzantine double-signing (equivocation) at the same (phase, view, height).
	if prevVote, hadPrev := byVal[validatorID]; hadPrev && prevVote.BlockHash != blockHash {
		proof := &EquivocationProof{
			ValidatorID: validatorID,
			Phase:       phase,
			View:        view,
			Height:      height,
			FirstVote:   prevVote,
			SecondVote:  newVote,
			SlashedAt:   time.Now().UnixNano(),
		}
		e.slashed[validatorID] = proof
		delete(byVal, validatorID)
		return nil, proof, ErrEquivocationDetected
	}

	byVal[validatorID] = newVote

	// Count non-slashed votes matching blockHash
	signers := make([]string, 0, len(byVal))
	sigs := make(map[string]string)
	for vID, v := range byVal {
		if _, isSlashed := e.slashed[vID]; isSlashed {
			continue
		}
		if v.BlockHash == blockHash {
			signers = append(signers, vID)
			sigs[vID] = v.Signature
		}
	}
	sort.Strings(signers)

	if len(signers) < e.quorum {
		return nil, nil, nil
	}

	qc := &QuorumCertificate{
		Phase:        phase,
		View:         view,
		Height:       height,
		BlockHash:    blockHash,
		QuorumSize:   e.quorum,
		Signers:      signers,
		Signatures:   sigs,
		FormedAtNano: time.Now().UnixNano(),
	}

	if prop, exists := e.proposals[blockHash]; exists {
		if phase == PhasePrepare && prop.PrepareQC == nil {
			prop.PrepareQC = qc
		} else if phase == PhaseCommit && !prop.Finalized {
			prop.CommitQC = qc
			prop.Finalized = true
			e.finalized = append(e.finalized, &FinalizedBlock{
				View:       prop.View,
				Height:     prop.Height,
				ProposerID: prop.ProposerID,
				ParentHash: prop.ParentHash,
				BlockHash:  prop.BlockHash,
				Payload:    prop.Payload,
				PrepareQC:  prop.PrepareQC,
				CommitQC:   qc,
			})
			e.lastCommitHash = prop.BlockHash
			if prop.Height >= e.currentHeight {
				e.currentHeight = prop.Height + 1
			}
		}
	}

	return qc, nil, nil
}

// VerifyQuorumCertificate cryptographically verifies every validator signature in a QC
// and confirms at least 2f+1 non-slashed validators signed it.
func (e *Engine) VerifyQuorumCertificate(qc *QuorumCertificate) error {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if qc == nil || len(qc.Signatures) < e.quorum {
		return ErrInvalidQuorumCertificate
	}
	validCount := 0
	digest := voteDigest(qc.Phase, qc.View, qc.Height, qc.BlockHash)
	for vID, sig := range qc.Signatures {
		if _, isSlashed := e.slashed[vID]; isSlashed {
			continue
		}
		expected, err := e.signDigest(vID, digest)
		if err != nil || !hmac.Equal([]byte(expected), []byte(sig)) {
			return ErrInvalidQuorumCertificate
		}
		validCount++
	}
	if validCount < e.quorum {
		return ErrInvalidQuorumCertificate
	}
	return nil
}

// TriggerViewChange casts a signed VIEW_CHANGE vote for targetView. Once 2f+1 honest
// validators vote for targetView, the engine rotates to the new view and returns a ViewChangeCertificate.
func (e *Engine) TriggerViewChange(validatorID string, targetView uint64, reason string) (*ViewChangeCertificate, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if _, ok := e.validatorKeys[validatorID]; !ok {
		return nil, ErrUnknownValidator
	}
	if _, slashed := e.slashed[validatorID]; slashed {
		return nil, ErrValidatorSlashed
	}
	if targetView <= e.currentView {
		return nil, fmt.Errorf("bft: targetView (%d) must be greater than currentView (%d)", targetView, e.currentView)
	}

	digest := voteDigest(PhaseViewChange, targetView, e.currentHeight, reason)
	sig, err := e.signDigest(validatorID, digest)
	if err != nil {
		return nil, err
	}

	byVal, ok := e.viewChangeVotes[targetView]
	if !ok {
		byVal = make(map[string]Vote)
		e.viewChangeVotes[targetView] = byVal
	}
	byVal[validatorID] = Vote{
		ValidatorID: validatorID,
		Phase:       PhaseViewChange,
		View:        targetView,
		Height:      e.currentHeight,
		BlockHash:   reason,
		Signature:   sig,
		Timestamp:   time.Now().UnixNano(),
	}

	signers := make([]string, 0, len(byVal))
	sigs := make(map[string]string, len(byVal))
	for vID, v := range byVal {
		if _, isSlashed := e.slashed[vID]; isSlashed {
			continue
		}
		signers = append(signers, vID)
		sigs[vID] = v.Signature
	}
	sort.Strings(signers)

	if len(signers) < e.quorum {
		return nil, nil
	}

	prevView := e.currentView
	e.currentView = targetView
	newLeader := e.validators[targetView%uint64(len(e.validators))]
	return &ViewChangeCertificate{
		FromView:   prevView,
		TargetView: targetView,
		NewLeader:  newLeader,
		Reason:     reason,
		Signers:    signers,
		Signatures: sigs,
	}, nil
}

// FinalizedBlocks returns a copy of the committed BFT chain.
func (e *Engine) FinalizedBlocks() []*FinalizedBlock {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]*FinalizedBlock, len(e.finalized))
	copy(out, e.finalized)
	return out
}

// SlashedValidators returns all equivocation proofs recorded by the engine.
func (e *Engine) SlashedValidators() map[string]*EquivocationProof {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make(map[string]*EquivocationProof, len(e.slashed))
	for k, v := range e.slashed {
		out[k] = v
	}
	return out
}

// Status returns a snapshot of the BFT engine state.
func (e *Engine) Status() map[string]any {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return map[string]any{
		"validators":       e.validators,
		"fault_tolerance":  e.f,
		"quorum_size":      e.quorum,
		"current_view":     e.currentView,
		"current_height":   e.currentHeight,
		"current_leader":   e.validators[e.currentView%uint64(len(e.validators))],
		"last_commit_hash": e.lastCommitHash,
		"finalized_blocks": len(e.finalized),
		"slashed_count":    len(e.slashed),
	}
}
