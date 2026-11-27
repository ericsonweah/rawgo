package bft

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// CeremonySealSummary records a 3-phase PBFT/HotStuff-finalized ceremony block with 2f+1 PrepareQC + CommitQC.
type CeremonySealSummary struct {
	CeremonyID      string             `json:"ceremony_id"`
	View            uint64             `json:"view"`
	Height          uint64             `json:"height"`
	LeaderID        string             `json:"leader_id"`
	BlockHash       string             `json:"block_hash"`
	FaultToleranceF int                `json:"fault_tolerance_f"`
	QuorumSize      int                `json:"quorum_size"`
	PrepareQC       *QuorumCertificate `json:"prepare_qc"`
	CommitQC        *QuorumCertificate `json:"commit_qc"`
	SlashedNodes    []string           `json:"slashed_nodes,omitempty"`
	Finalized       bool               `json:"finalized"`
	FinalizedAt     time.Time          `json:"finalized_at"`
}

// BFTCeremonyLedger coordinates 3f+1 Byzantine Fault Tolerant quorum finalization over key/vault ceremony transcripts.
type BFTCeremonyLedger struct {
	mu     sync.Mutex
	scopes map[string]*Engine
	secret string
}

// NewBFTCeremonyLedger creates a BFTCeremonyLedger using secret to derive validator HMAC signing keys.
func NewBFTCeremonyLedger(secret string) *BFTCeremonyLedger {
	if strings.TrimSpace(secret) == "" {
		secret = "rawgo-bft-ceremony-default-secret"
	}
	return &BFTCeremonyLedger{
		scopes: make(map[string]*Engine),
		secret: secret,
	}
}

// EnsureCommittee initializes (if absent) a 3f+1 validator BFT engine for scopeID.
func (l *BFTCeremonyLedger) EnsureCommittee(scopeID string, validators []string) (*Engine, error) {
	scope := strings.TrimSpace(scopeID)
	if scope == "" {
		scope = "default"
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if eng, ok := l.scopes[scope]; ok {
		return eng, nil
	}
	if len(validators) < 4 {
		validators = []string{"bft-iad-1", "bft-fra-2", "bft-nrt-3", "bft-sfo-4"}
	}
	eng, err := NewEngine(validators, l.secret+":"+scope)
	if err != nil {
		return nil, err
	}
	l.scopes[scope] = eng
	return eng, nil
}

// FinalizeCeremonyTranscript proposes a ceremony transcript on the current view leader, optionally injects
// a simulated Byzantine double-sign equivocation on equivocatorID (proving slashing), and collects 2f+1
// PREPARE + COMMIT votes from honest validators to produce verified PrepareQC and CommitQC certificates.
func (l *BFTCeremonyLedger) FinalizeCeremonyTranscript(
	scopeID, ceremonyID string,
	validators []string,
	signingVoters []string,
	equivocatorID string,
	transcript map[string]any,
) (CeremonySealSummary, *EquivocationProof, error) {
	eng, err := l.EnsureCommittee(scopeID, validators)
	if err != nil {
		return CeremonySealSummary{}, nil, err
	}

	payload, err := json.Marshal(transcript)
	if err != nil {
		return CeremonySealSummary{}, nil, err
	}

	// Ensure current leader is not already slashed; if slashed, trigger view change across honest voters first.
	leader := eng.CurrentLeader()
	eng.mu.RLock()
	_, leaderSlashed := eng.slashed[leader]
	curView := eng.currentView
	allValidators := append([]string(nil), eng.validators...)
	eng.mu.RUnlock()

	if len(signingVoters) == 0 {
		signingVoters = allValidators
	}

	if leaderSlashed {
		nextView := curView + 1
		for _, v := range signingVoters {
			if v == equivocatorID {
				continue
			}
			_, _ = eng.TriggerViewChange(v, nextView, "slashed-leader-rotation")
		}
		leader = eng.CurrentLeader()
	}

	prop, err := eng.ProposeBlock(leader, payload)
	if err != nil {
		return CeremonySealSummary{}, nil, err
	}

	var slashProof *EquivocationProof
	if eq := strings.TrimSpace(equivocatorID); eq != "" {
		_, _, _ = eng.CastVote(eq, PhasePrepare, prop.View, prop.Height, prop.BlockHash)
		_, sp, eqErr := eng.CastVote(eq, PhasePrepare, prop.View, prop.Height, "byzantine-conflicting-hash-"+ceremonyID)
		if eqErr != nil && sp != nil {
			slashProof = sp
		}
	}

	var prepQC *QuorumCertificate
	for _, voter := range signingVoters {
		if voter == strings.TrimSpace(equivocatorID) {
			continue
		}
		qc, _, vErr := eng.CastVote(voter, PhasePrepare, prop.View, prop.Height, prop.BlockHash)
		if vErr != nil {
			continue
		}
		if qc != nil {
			prepQC = qc
		}
	}
	if prepQC == nil {
		return CeremonySealSummary{}, slashProof, fmt.Errorf("%w: insufficient honest PREPARE votes", ErrPrepareQCRequired)
	}
	if err := eng.VerifyQuorumCertificate(prepQC); err != nil {
		return CeremonySealSummary{}, slashProof, err
	}

	var commitQC *QuorumCertificate
	for _, voter := range signingVoters {
		if voter == strings.TrimSpace(equivocatorID) {
			continue
		}
		qc, _, vErr := eng.CastVote(voter, PhaseCommit, prop.View, prop.Height, prop.BlockHash)
		if vErr != nil {
			continue
		}
		if qc != nil {
			commitQC = qc
		}
	}
	if commitQC == nil {
		return CeremonySealSummary{}, slashProof, fmt.Errorf("%w: insufficient honest COMMIT votes", ErrInvalidQuorumCertificate)
	}
	if err := eng.VerifyQuorumCertificate(commitQC); err != nil {
		return CeremonySealSummary{}, slashProof, err
	}

	eng.mu.RLock()
	slashedList := make([]string, 0, len(eng.slashed))
	for id := range eng.slashed {
		slashedList = append(slashedList, id)
	}
	eng.mu.RUnlock()
	sort.Strings(slashedList)

	return CeremonySealSummary{
		CeremonyID:      ceremonyID,
		View:            prop.View,
		Height:          prop.Height,
		LeaderID:        leader,
		BlockHash:       prop.BlockHash,
		FaultToleranceF: eng.FaultTolerance(),
		QuorumSize:      eng.QuorumSize(),
		PrepareQC:       prepQC,
		CommitQC:        commitQC,
		SlashedNodes:    slashedList,
		Finalized:       true,
		FinalizedAt:     time.Now().UTC().Truncate(time.Millisecond),
	}, slashProof, nil
}
