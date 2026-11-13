package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/kripke"
)

func runDemo() (kripke.ModelCheckResult, error) {
	return kripke.CheckCTLModel(kripke.ModelCheckRequest{
		States: []kripke.State{
			{ID: "n1_n2", Initial: true, Labels: []string{"idle1", "idle2", "fair_sched"}},
			{ID: "t1_n2", Labels: []string{"try1", "idle2", "fair_sched"}},
			{ID: "n1_t2", Labels: []string{"idle1", "try2", "fair_sched"}},
			{ID: "c1_n2", Labels: []string{"crit1", "idle2", "fair_sched"}},
			{ID: "n1_c2", Labels: []string{"idle1", "crit2", "fair_sched"}},
			{ID: "c1_t2", Labels: []string{"crit1", "try2", "fair_sched"}},
			{ID: "t1_c2", Labels: []string{"try1", "crit2", "fair_sched"}},
		},
		Transitions: []kripke.Transition{
			{From: "n1_n2", To: "t1_n2"},
			{From: "n1_n2", To: "n1_t2"},
			{From: "t1_n2", To: "c1_n2"},
			{From: "t1_n2", To: "c1_t2"},
			{From: "n1_t2", To: "n1_c2"},
			{From: "n1_t2", To: "t1_c2"},
			{From: "c1_n2", To: "n1_n2"},
			{From: "n1_c2", To: "n1_n2"},
			{From: "c1_t2", To: "n1_t2"},
			{From: "t1_c2", To: "t1_n2"},
		},
		FairnessAtoms: []string{"fair_sched"},
		Properties: []kripke.NamedProperty{
			{
				Name: "mutual_exclusion_AG_not_both_crit",
				Formula: kripke.CTLFormula{
					Op: "AG",
					Left: &kripke.CTLFormula{
						Op: "NOT",
						Left: &kripke.CTLFormula{
							Op:    "AND",
							Left:  &kripke.CTLFormula{Op: "atom", Atom: "crit1"},
							Right: &kripke.CTLFormula{Op: "atom", Atom: "crit2"},
						},
					},
				},
			},
			{
				Name: "starvation_freedom_AG_try1_implies_AF_crit1",
				Formula: kripke.CTLFormula{
					Op: "AG",
					Left: &kripke.CTLFormula{
						Op:    "IMPLIES",
						Left:  &kripke.CTLFormula{Op: "atom", Atom: "try1"},
						Right: &kripke.CTLFormula{Op: "AF", Left: &kripke.CTLFormula{Op: "atom", Atom: "crit1"}},
					},
				},
			},
		},
	})
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "kripke-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
