package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/gentzen"
)

func runSummary() (map[string]any, error) {
	hauptsatz, err := gentzen.BuildCutEliminationHauptsatzBenchmark()
	if err != nil {
		return nil, err
	}
	peirce, err := gentzen.BuildPeirceClassicalVsIntuitionisticBenchmark()
	if err != nil {
		return nil, err
	}
	craig, err := gentzen.BuildMaeharaCraigInterpolationBenchmark()
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "github.com/ericsonweah/rawgo/primitives/gentzen",
		"cut_elimination_hauptsatz": map[string]any{
			"end_sequent":                             hauptsatz.EndSequent,
			"initial_cut_count":                       hauptsatz.InitialCutCount,
			"cut_free_cut_count":                      hauptsatz.CutFreeCutCount,
			"cut_free_node_count":                     hauptsatz.CutFreeNodeCount,
			"proof_tree_valid_verified":               hauptsatz.ProofTreeValidVerified,
			"cut_free_hauptsatz_verified":             hauptsatz.CutFreeHauptsatzVerified,
			"subformula_property_verified":            hauptsatz.SubformulaPropertyVerified,
			"truth_table_semantic_soundness_verified": hauptsatz.TruthTableSemanticSoundnessVerified,
		},
		"peirce_lk_vs_lj": map[string]any{
			"formula":                                 peirce.FormulaText,
			"lk_provable":                             peirce.LKProvable,
			"lj_provable":                             peirce.LJProvable,
			"kripke_worlds":                           peirce.KripkeCountermodel.NumWorlds,
			"kripke_countermodel_verified":            peirce.KripkeCountermodelVerified,
			"truth_table_semantic_soundness_verified": peirce.TruthTableSemanticSoundnessVerified,
		},
		"maehara_craig_interpolation": map[string]any{
			"interpolant":                             craig.InterpolantText,
			"shared_vocabulary":                       craig.SharedVocabulary,
			"interpolant_atoms":                       craig.InterpolantAtoms,
			"left_entails_interpolant_verified":       craig.LeftEntailsInterpolantVerified,
			"interpolant_entails_right_verified":      craig.InterpolantEntailsRightVerified,
			"craig_interpolant_vocabulary_verified":   craig.CraigInterpolantVocabularyVerified,
			"truth_table_semantic_soundness_verified": craig.TruthTableSemanticSoundnessVerified,
		},
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "gentzen-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
