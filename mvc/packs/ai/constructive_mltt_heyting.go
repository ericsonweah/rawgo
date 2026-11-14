package ai

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/lattice"
)

// ConstructivePolicyWitnessRequest configures a Curry-Howard dependent proof-carrying budget check:
//
//	Sigma(slack : Nat). Id(Nat, add(proposed_spend, slack), budget_cap)
type ConstructivePolicyWitnessRequest struct {
	BudgetCap     int `json:"budget_cap"`
	ProposedSpend int `json:"proposed_spend"`
}

// ConstructivePolicyWitnessReport summarizes MLTT bidirectional proof checking + NbE normalization
// alongside intuitionistic Complete Heyting Algebra and Cousot-Cousot Galois soundness certificates.
type ConstructivePolicyWitnessReport struct {
	Allowed                     bool                                    `json:"allowed"`
	ProposedSpend               int                                     `json:"proposed_spend"`
	BudgetCap                   int                                     `json:"budget_cap"`
	ConstructiveSlackWitness    int                                     `json:"constructive_slack_witness"`
	MLTTSigmaGoalNormalized     string                                  `json:"mltt_sigma_goal_normalized"`
	MLTTProofTermNormalized     string                                  `json:"mltt_proof_term_normalized,omitempty"`
	MLTTJudgment                *gentzen.MLTTJudgment                   `json:"mltt_judgment,omitempty"`
	RejectionReason             string                                  `json:"rejection_reason,omitempty"`
	MLTTBenchmark               gentzen.MLTTConstructiveBenchmarkReport `json:"mltt_benchmark"`
	HeytingIntuitionisticNonLEM bool                                    `json:"heyting_intuitionistic_non_lem"`
	HeytingGlivenkoVerified     bool                                    `json:"heyting_glivenko_verified"`
	HeytingBrouwerTripleNegOK   bool                                    `json:"heyting_brouwer_triple_neg_ok"`
	GaloisAbstractInterpSound   bool                                    `json:"galois_abstract_interp_sound"`
}

// VerifyConstructivePolicyWitness synthesizes and kernel-checks an intuitionistic Martin-Lof
// Dependent Type Theory (MLTT) Sigma-type certificate proving `proposedSpend + slack =_Nat budgetCap`
// via Normalization-by-Evaluation (NbE), coupled with Kripke topological Heyting algebra and
// Cousot-Cousot Galois abstract-interpretation soundness checks.
func VerifyConstructivePolicyWitness(budgetCap, proposedSpend int) (ConstructivePolicyWitnessReport, error) {
	if budgetCap < 0 || proposedSpend < 0 || budgetCap > 250 || proposedSpend > 250 {
		return ConstructivePolicyWitnessReport{}, fmt.Errorf("ai/mltt: budgetCap (%d) and proposedSpend (%d) must be in Peano kernel range [0, 250]", budgetCap, proposedSpend)
	}

	mlttBench, err := gentzen.VerifyMLTTConstructiveBenchmark()
	if err != nil {
		return ConstructivePolicyWitnessReport{}, err
	}
	cha, err := lattice.NewKripkeOpenSetHeytingAlgebra(2, [][2]int{{0, 1}})
	if err != nil {
		return ConstructivePolicyWitnessReport{}, err
	}
	galois, err := lattice.BuildSignGaloisAbstractInterpretationBenchmark()
	if err != nil {
		return ConstructivePolicyWitnessReport{}, err
	}

	// Goal type in U_0: Sigma(slack : Nat). Id(Nat, add(proposedSpend, slack), budgetCap)
	addFn := gentzen.BuildPeanoAddTerm()
	goalType := gentzen.MLTTSigma("slack", gentzen.MLTTNat(),
		gentzen.MLTTId(
			gentzen.MLTTNat(),
			gentzen.MLTTApps(addFn, gentzen.MLTTNatLit(proposedSpend), gentzen.MLTTVar("slack")),
			gentzen.MLTTNatLit(budgetCap),
		),
	)
	goalJudg, err := gentzen.InferMLTTType(goalType)
	if err != nil {
		return ConstructivePolicyWitnessReport{}, err
	}

	rep := ConstructivePolicyWitnessReport{
		ProposedSpend:               proposedSpend,
		BudgetCap:                   budgetCap,
		MLTTSigmaGoalNormalized:     goalJudg.NormalizedTerm,
		MLTTBenchmark:               mlttBench,
		HeytingIntuitionisticNonLEM: cha.AdjunctionVerified && !cha.ExcludedMiddleHoldsEverywhere && len(cha.NonLEMWitnesses) > 0,
		HeytingGlivenkoVerified:     cha.GlivenkoDoubleNegLEMVerified,
		HeytingBrouwerTripleNegOK:   cha.BrouwerTripleNegationVerified,
		GaloisAbstractInterpSound:   galois.AdjunctionEquivalenceVerified && galois.TransferSoundnessVerified && galois.FixedPointOverApproxVerified,
	}

	if proposedSpend <= budgetCap {
		slack := budgetCap - proposedSpend
		proof := gentzen.MLTTPair(
			gentzen.MLTTNatLit(slack),
			gentzen.MLTTRefl(gentzen.MLTTNatLit(budgetCap)),
		)
		judg, cErr := gentzen.CheckMLTTTheorem(proof, goalType)
		if cErr != nil {
			return ConstructivePolicyWitnessReport{}, cErr
		}
		rep.Allowed = judg.Valid
		rep.ConstructiveSlackWitness = slack
		rep.MLTTProofTermNormalized = judg.NormalizedTerm
		rep.MLTTJudgment = &judg
		return rep, nil
	}

	// Negative constructive case: proposedSpend > budgetCap has no inhabitant in Nat; verify kernel
	// deterministically rejects a candidate zero-slack refl witness via NbE conversion failure.
	bogusProof := gentzen.MLTTPair(
		gentzen.MLTTZero(),
		gentzen.MLTTRefl(gentzen.MLTTNatLit(budgetCap)),
	)
	_, cErr := gentzen.CheckMLTTTheorem(bogusProof, goalType)
	rep.Allowed = false
	rep.ConstructiveSlackWitness = -1
	if cErr != nil {
		rep.RejectionReason = cErr.Error()
	} else {
		return ConstructivePolicyWitnessReport{}, fmt.Errorf("ai/mltt: unsound kernel accepted out-of-budget spend %d > %d", proposedSpend, budgetCap)
	}
	return rep, nil
}
