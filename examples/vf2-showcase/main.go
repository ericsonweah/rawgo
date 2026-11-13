package main

import (
	"encoding/json"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/vf2"
)

// ShowcaseSummary captures VF2 isomorphism, |Aut(GP(5,2))|=120, and 1-WL regular-graph separation.
type ShowcaseSummary struct {
	PetersenIso    vf2.MatchResult `json:"petersen_iso"`
	RegularWLTrap  vf2.MatchResult `json:"regular_wl_trap"`
}

func BuildSummary() (ShowcaseSummary, error) {
	iso, err := vf2.Match(vf2.BuildPetersenIsomorphismBenchmark())
	if err != nil {
		return ShowcaseSummary{}, err
	}
	trap, err := vf2.Match(vf2.BuildRegularWLTrapNonIsomorphicBenchmark())
	if err != nil {
		return ShowcaseSummary{}, err
	}
	return ShowcaseSummary{
		PetersenIso:   iso,
		RegularWLTrap: trap,
	}, nil
}

func main() {
	s, err := BuildSummary()
	if err != nil {
		panic(err)
	}
	raw, _ := json.MarshalIndent(s, "", "  ")
	fmt.Println(string(raw))
}
