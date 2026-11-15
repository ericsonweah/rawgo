package ai

import (
	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/kripke"
)

// CohesiveDELRequest configures Pfenning-Davies / Shulman Crisp-Cohesive Modal HoTT
// (Box / Dia / Non-Collapse / Crisp Modal Univalence) and Plaza / Baltag-Moss-Solecki
// Dynamic Epistemic Logic (PAL, Muddy Children, BMS Action Models, Bisimulation & LP-PAL).
type CohesiveDELRequest struct {
	MuddyAgents int `json:"muddy_agents,omitempty"`
	MuddyCount  int `json:"muddy_count,omitempty"`
}

// CohesiveDELReport summarizes machine-checked Cohesive Modal HoTT and Dynamic Epistemic Logic results.
type CohesiveDELReport struct {
	CohesiveModalSuite  gentzen.CohesiveModalReport `json:"cohesive_modal_suite"`
	DELSuite            kripke.DELSuiteReport       `json:"del_suite"`
	CustomMuddyChildren kripke.MuddyChildrenReport  `json:"custom_muddy_children"`
	AllVerified         bool                        `json:"all_verified"`
}

// VerifyCohesiveModalAndDELPipeline executes dual-context Pfenning-Davies / Shulman
// Crisp-Cohesive Modal HoTT verification (Modal K/T/4, Lax Dia monad, modal non-collapse
// refutation, and crisp modal univalence) alongside Dynamic Epistemic Logic (Moore's
// paradox, Muddy Children common-knowledge induction, BMS private/wiretap product updates,
// Paige-Tarjan bisimulation quotienting, and dynamic justification announcements).
func VerifyCohesiveModalAndDELPipeline(req CohesiveDELRequest) (CohesiveDELReport, error) {
	cmRep, err := gentzen.VerifyCohesiveModalSuite()
	if err != nil {
		return CohesiveDELReport{}, err
	}
	delRep, err := kripke.VerifyDELAndActionModelSuite()
	if err != nil {
		return CohesiveDELReport{}, err
	}

	nAgents := req.MuddyAgents
	if nAgents < 2 || nAgents > 5 {
		nAgents = 4
	}
	kMuddy := req.MuddyCount
	if kMuddy < 1 || kMuddy > nAgents {
		kMuddy = min(3, nAgents)
	}
	mcRep, err := kripke.SolveMuddyChildrenPAL(nAgents, kMuddy)
	if err != nil {
		return CohesiveDELReport{}, err
	}

	return CohesiveDELReport{
		CohesiveModalSuite:  cmRep,
		DELSuite:            delRep,
		CustomMuddyChildren: mcRep,
		AllVerified: cmRep.AllChecksPassed &&
			delRep.AllChecksPassed &&
			mcRep.Solved &&
			mcRep.CommonKnowledgeAchieved,
	}, nil
}
