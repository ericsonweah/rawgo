package belief

import "testing"

func TestAGMRevisionContractionAndEightPostulates(t *testing.T) {
	// Classic Tweety / Regulatory Exception Belief Base:
	//   b_law  (entrenchment 0.95): penguin -> !flies  (hard zoological / regulatory rule)
	//   b_bird (entrenchment 0.90): penguin -> bird
	//   b_def  (entrenchment 0.50): bird -> flies      (defeasible default presumption)
	//   b_init (entrenchment 0.80): bird               (Tweety is a bird => initially entails flies!)
	base := []EntrenchedBelief{
		{ID: "b_law", Source: "zoology_statute", Entrenchment: 0.95, Formula: PImplies(PAtom("penguin"), PNot(PAtom("flies")))},
		{ID: "b_bird", Source: "taxonomy_core", Entrenchment: 0.90, Formula: PImplies(PAtom("penguin"), PAtom("bird"))},
		{ID: "b_init", Source: "observation_1", Entrenchment: 0.80, Formula: PAtom("bird")},
		{ID: "b_def", Source: "default_heuristic", Entrenchment: 0.50, Formula: PImplies(PAtom("bird"), PAtom("flies"))},
	}

	// Revise with new hard telemetry: Tweety is a penguin!
	// Prior state entails flies (via bird & (bird -> flies)).
	// Revising by "penguin" creates contradiction with b_def (0.50) vs b_law (0.95):
	// AGM revision MUST retract b_def (0.50), retain b_law, b_bird, b_init, and entail !flies!
	psi := PAtom("antarctic")
	res, err := ReviseAGM(AGMRevisionRequest{
		Base:         base,
		Operation:    "revise",
		Input:        PAtom("penguin"),
		SecondaryPsi: &psi,
		QueryEntailments: map[string]PropFormula{
			"is_penguin": PAtom("penguin"),
			"is_bird":    PAtom("bird"),
			"not_flies":  PNot(PAtom("flies")),
			"flies":      PAtom("flies"),
		},
	})
	if err != nil {
		t.Fatalf("ReviseAGM: %v", err)
	}
	if !res.RawBaseConsistent || !res.ResultConsistent || !res.Postulates.AllVerified {
		t.Fatalf("expected consistent revision with all 8 AGM postulates + Levi/Harper verified, got %+v", res)
	}
	if !res.Entailments["is_penguin"] || !res.Entailments["is_bird"] || !res.Entailments["not_flies"] || res.Entailments["flies"] {
		t.Fatalf("unexpected AGM entailments after penguin revision: %+v", res.Entailments)
	}
	if len(res.RetractedBeliefs) != 1 || res.RetractedBeliefs[0].ID != "b_def" {
		t.Fatalf("expected sole retracted belief to be lowest-entrenchment b_def, got %+v", res.RetractedBeliefs)
	}

	// Test AGM Contraction: contract "flies" from the prior belief base without asserting "penguin":
	// Between b_init (0.80: bird) and b_def (0.50: bird -> flies), minimal entrenchment cut drops b_def (0.50) and keeps b_init (0.80)!
	conRes, err := ReviseAGM(AGMRevisionRequest{
		Base:      base,
		Operation: "contract",
		Input:     PAtom("flies"),
		QueryEntailments: map[string]PropFormula{
			"still_bird":  PAtom("bird"),
			"still_flies": PAtom("flies"),
		},
	})
	if err != nil {
		t.Fatalf("ReviseAGM contract: %v", err)
	}
	if !conRes.Postulates.AllVerified || !conRes.Entailments["still_bird"] || conRes.Entailments["still_flies"] {
		t.Fatalf("expected contraction K div flies to retain bird (0.80) and drop flies, got %+v", conRes)
	}
}

func TestAGMConflictingRAGChunkConsolidation(t *testing.T) {
	// Conflicting RAG chunks retrieved simultaneously:
	//   chunk_v2 (entrenchment 0.92): rate_limit_100 & !rate_limit_10
	//   chunk_v1 (entrenchment 0.35): rate_limit_10 & !rate_limit_100
	res, err := ReviseAGM(AGMRevisionRequest{
		Base: []EntrenchedBelief{
			{ID: "chunk_v2_spec", Source: "docs/v2/limits.md", Entrenchment: 0.92, Formula: PAnd(PAtom("limit_100"), PNot(PAtom("limit_10")))},
			{ID: "chunk_v1_stale", Source: "docs/v1/limits_old.md", Entrenchment: 0.35, Formula: PAnd(PAtom("limit_10"), PNot(PAtom("limit_100")))},
		},
		Operation: "revise",
		Input:     PTrue(),
		QueryEntailments: map[string]PropFormula{
			"v2_wins": PAtom("limit_100"),
			"v1_wins": PAtom("limit_10"),
		},
	})
	if err != nil {
		t.Fatalf("ReviseAGM conflicting RAG chunks: %v", err)
	}
	if res.RawBaseConsistent {
		t.Fatalf("expected RawBaseConsistent=false for mutually contradictory RAG chunks")
	}
	if !res.ResultConsistent || !res.Postulates.AllVerified || !res.Entailments["v2_wins"] || res.Entailments["v1_wins"] {
		t.Fatalf("expected Grove consolidation to select higher-authority v2 chunk and satisfy all AGM postulates, got %+v", res)
	}
	if len(res.RetractedBeliefs) != 1 || res.RetractedBeliefs[0].ID != "chunk_v1_stale" {
		t.Fatalf("expected stale v1 chunk to be retracted with provenance, got %+v", res.RetractedBeliefs)
	}
}

func BenchmarkReviseAGM(b *testing.B) {
	req := AGMRevisionRequest{
		Base: []EntrenchedBelief{
			{ID: "b_law", Entrenchment: 0.95, Formula: PImplies(PAtom("penguin"), PNot(PAtom("flies")))},
			{ID: "b_bird", Entrenchment: 0.90, Formula: PImplies(PAtom("penguin"), PAtom("bird"))},
			{ID: "b_init", Entrenchment: 0.80, Formula: PAtom("bird")},
			{ID: "b_def", Entrenchment: 0.50, Formula: PImplies(PAtom("bird"), PAtom("flies"))},
		},
		Operation: "revise",
		Input:     PAtom("penguin"),
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		res, err := ReviseAGM(req)
		if err != nil || !res.Postulates.AllVerified {
			b.Fatalf("unexpected AGM benchmark result: %+v err=%v", res, err)
		}
	}
}
