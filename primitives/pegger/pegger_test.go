package pegger

import "testing"

func TestPackratPEGAnBnCnMemoHitsAndLeftRecursion(t *testing.T) {
	grammar := BuildAnBnCnGrammar()

	// 1. Valid a^3 b^3 c^3 ("aaabbbccc")
	res, err := ParsePEG(ParseRequest{
		StartRule:        "S",
		Rules:            grammar,
		Input:            "aaabbbccc",
		RequireFullMatch: true,
	})
	if err != nil {
		t.Fatalf("ParsePEG failed on aaabbbccc: %v", err)
	}
	if !res.Matched || !res.FullInputMatched || res.ConsumedBytes != 9 {
		t.Fatalf("expected full match on aaabbbccc, got %+v", res)
	}
	if !res.LinearBoundVerified || !res.UnambiguousChoiceProof {
		t.Fatalf("expected linear bound & unambiguous choice proof, got %+v", res)
	}

	// 2. Reject unequal counts ("aaabbbcc" and "aaabbccc")
	for _, bad := range []string{"aaabbbcc", "aaabbccc", "aabbbccc", "abcx"} {
		badRes, err := ParsePEG(ParseRequest{
			StartRule:        "S",
			Rules:            grammar,
			Input:            bad,
			RequireFullMatch: true,
		})
		if err != nil {
			t.Fatalf("unexpected error on %q: %v", bad, err)
		}
		if badRes.Matched {
			t.Fatalf("expected %q to be rejected by a^n b^n c^n PEG", bad)
		}
	}

	// 3. Demonstrate Packrat Memoization Hits on overlapping ordered choice:
	// S <- (Expr "+" Num) / (Expr "-" Num) / (Expr "*" Num) / Num
	// Expr <- Num
	// Num <- [0-9]+
	arithRules := []Rule{
		{
			Name: "S",
			Body: Expr{
				Kind: ExprOrderedChoice,
				Children: []Expr{
					{
						Kind: ExprSequence,
						Children: []Expr{
							{Kind: ExprNonTerminal, RuleName: "Expr"},
							{Kind: ExprLiteral, Literal: "+"},
							{Kind: ExprNonTerminal, RuleName: "Num"},
						},
					},
					{
						Kind: ExprSequence,
						Children: []Expr{
							{Kind: ExprNonTerminal, RuleName: "Expr"},
							{Kind: ExprLiteral, Literal: "-"},
							{Kind: ExprNonTerminal, RuleName: "Num"},
						},
					},
					{
						Kind: ExprSequence,
						Children: []Expr{
							{Kind: ExprNonTerminal, RuleName: "Expr"},
							{Kind: ExprLiteral, Literal: "*"},
							{Kind: ExprNonTerminal, RuleName: "Num"},
						},
					},
					{Kind: ExprNonTerminal, RuleName: "Expr"},
				},
			},
		},
		{
			Name: "Expr",
			Body: Expr{Kind: ExprNonTerminal, RuleName: "Num"},
		},
		{
			Name: "Num",
			Body: Expr{
				Kind:     ExprOneOrMore,
				Children: []Expr{{Kind: ExprCharRange, RangeLow: '0', RangeHi: '9'}},
			},
		},
	}

	arithRes, err := ParsePEG(ParseRequest{
		StartRule:        "S",
		Rules:            arithRules,
		Input:            "12345*67890",
		RequireFullMatch: true,
	})
	if err != nil {
		t.Fatalf("ParsePEG failed on arithmetic expression: %v", err)
	}
	if !arithRes.Matched || arithRes.Memo.MemoHits < 2 {
		t.Fatalf("expected Packrat memo hits >= 2 across ordered choice branches, got %+v", arithRes)
	}

	// 4. Detect direct left-recursion (L <- L "a" / "a")
	leftRecRules := []Rule{
		{
			Name: "L",
			Body: Expr{
				Kind: ExprOrderedChoice,
				Children: []Expr{
					{
						Kind: ExprSequence,
						Children: []Expr{
							{Kind: ExprNonTerminal, RuleName: "L"},
							{Kind: ExprLiteral, Literal: "a"},
						},
					},
					{Kind: ExprLiteral, Literal: "a"},
				},
			},
		},
	}
	lrRes, err := ParsePEG(ParseRequest{
		StartRule: "L",
		Rules:     leftRecRules,
		Input:     "aaa",
	})
	if err == nil || !lrRes.LeftRecursionDetected || lrRes.LeftRecursiveRule != "L" {
		t.Fatalf("expected left recursion detection on rule L, got res=%+v err=%v", lrRes, err)
	}
}
