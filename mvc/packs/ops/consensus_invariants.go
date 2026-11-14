package ops

import (
	"github.com/ericsonweah/rawgo/primitives/bft"
	"github.com/ericsonweah/rawgo/primitives/pdr"
)

// ConsensusSafetyRequest configures joint combinatorial/state-space BFT safety verification
// and TLA+-style IC3/PDR + Sheeran-Singh-Stalmarck k-induction inductive invariant synthesis.
type ConsensusSafetyRequest struct {
	NumValidators   int `json:"num_validators,omitempty"`
	ActualFaults    int `json:"actual_faults,omitempty"`
	MaxViews        int `json:"max_views,omitempty"`
	KInductionDepth int `json:"k_induction_depth,omitempty"`
}

// ConsensusSafetyReport bundles formal certificates across rawgo-bft and rawgo-pdr.
type ConsensusSafetyReport struct {
	QuorumTheorem          bft.QuorumIntersectionCertificate `json:"quorum_theorem"`
	HotStuffModelCheck     bft.HotStuffModelCheckResult      `json:"hotstuff_model_check"`
	PDRQuorumLockSafe      pdr.ProtocolProveResult           `json:"pdr_quorum_lock_safe"`
	PDRSplitBrainFalsified pdr.ProtocolProveResult           `json:"pdr_split_brain_falsified"`
	KInductionQuorumLock   pdr.KInductionResult              `json:"k_induction_quorum_lock"`
	AllInvariantsCertified bool                              `json:"all_invariants_certified"`
}

// VerifyDistributedConsensusInvariants formally verifies quorum intersection, multi-view
// asynchronous HotStuff SafeNode/LockedQC state-space agreement, IC3/PDR minimal irreducible
// inductive invariant synthesis, and Sheeran-Singh-Stalmarck SAT temporal k-induction.
func VerifyDistributedConsensusInvariants(req ConsensusSafetyRequest) (ConsensusSafetyReport, error) {
	n := req.NumValidators
	fActual := req.ActualFaults
	if n <= 0 {
		n = 4
		if fActual <= 0 {
			fActual = 1
		}
	}
	maxViews := req.MaxViews
	if maxViews <= 0 {
		maxViews = 3
	}
	kDepth := req.KInductionDepth
	if kDepth <= 0 {
		kDepth = 8
	}

	nominalF := (n - 1) / 3
	quorum := 2*nominalF + 1

	qCert, err := bft.ProveQuorumIntersectionTheorem(n, fActual, quorum)
	if err != nil {
		return ConsensusSafetyReport{}, err
	}
	hsCheck, err := bft.VerifyHotStuffLockedQCSafety(n, fActual, maxViews)
	if err != nil {
		return ConsensusSafetyReport{}, err
	}

	safeProto := pdr.BuildBFTQuorumLockSafeProtocol()
	pdrSafe, err := pdr.ProveProtocolPDR(safeProto)
	if err != nil {
		return ConsensusSafetyReport{}, err
	}
	pdrUnsafe, err := pdr.ProveProtocolPDR(pdr.BuildBFTSplitBrainUnsafeProtocol())
	if err != nil {
		return ConsensusSafetyReport{}, err
	}
	safeSys, _, err := pdr.CompileGuardedProtocolToSystem(safeProto)
	if err != nil {
		return ConsensusSafetyReport{}, err
	}
	kInd, err := pdr.ProveKInduction(safeSys, kDepth)
	if err != nil {
		return ConsensusSafetyReport{}, err
	}

	allOK := qCert.HonestIntersectionGuaranteed &&
		hsCheck.CrossViewAgreementVerified &&
		hsCheck.LockedQCMonotonicityVerified &&
		pdrSafe.Safe &&
		pdrSafe.InitiationVerified &&
		pdrSafe.ConsecutionVerified &&
		pdrSafe.SafetyEntailmentVerified &&
		pdrSafe.MinimalCoreIrreducible &&
		!pdrUnsafe.Safe &&
		len(pdrUnsafe.ActionCounterexample) > 0 &&
		kInd.Safe &&
		kInd.SimplePathStepVerified

	return ConsensusSafetyReport{
		QuorumTheorem:          qCert,
		HotStuffModelCheck:     hsCheck,
		PDRQuorumLockSafe:      pdrSafe,
		PDRSplitBrainFalsified: pdrUnsafe,
		KInductionQuorumLock:   kInd,
		AllInvariantsCertified: allOK,
	}, nil
}
