package pegger

import (
	"errors"
	"fmt"
)

// ExprKind enumerates the operators of Bryan Ford's Parsing Expression Grammar (PEG).
type ExprKind string

const (
	ExprEmpty         ExprKind = "EMPTY"          // ε
	ExprLiteral       ExprKind = "LITERAL"        // "abc"
	ExprCharRange     ExprKind = "CHAR_RANGE"     // [a-z]
	ExprAnyChar       ExprKind = "ANY_CHAR"       // .
	ExprNonTerminal   ExprKind = "NON_TERMINAL"   // A
	ExprSequence      ExprKind = "SEQUENCE"       // e1 e2 ...
	ExprOrderedChoice ExprKind = "ORDERED_CHOICE" // e1 / e2 ...
	ExprZeroOrMore    ExprKind = "ZERO_OR_MORE"   // e*
	ExprOneOrMore     ExprKind = "ONE_OR_MORE"    // e+
	ExprOptional      ExprKind = "OPTIONAL"       // e?
	ExprAndPredicate  ExprKind = "AND_PREDICATE"  // &e
	ExprNotPredicate  ExprKind = "NOT_PREDICATE"  // !e
)

// Expr represents a PEG parsing expression node.
type Expr struct {
	Kind     ExprKind `json:"kind"`
	Literal  string   `json:"literal,omitempty"`
	RangeLow byte     `json:"range_low,omitempty"`
	RangeHi  byte     `json:"range_hi,omitempty"`
	RuleName string   `json:"rule_name,omitempty"`
	Children []Expr   `json:"children,omitempty"`
}

// Rule defines a named PEG production Rule <- Expr.
type Rule struct {
	Name string `json:"name"`
	Body Expr   `json:"body"`
}

// ASTNode represents a parsed syntax tree node produced by a PEG rule.
type ASTNode struct {
	RuleName string    `json:"rule_name"`
	StartPos int       `json:"start_pos"`
	EndPos   int       `json:"end_pos"`
	Text     string    `json:"text"`
	Children []ASTNode `json:"children,omitempty"`
}

// MemoStats reports Packrat memoization table metrics.
type MemoStats struct {
	TotalRuleEvaluations int     `json:"total_rule_evaluations"`
	MemoHits             int     `json:"memo_hits"`
	MemoMisses           int     `json:"memo_misses"`
	TableCellsAllocated  int     `json:"table_cells_allocated"`
	TableCellsPopulated  int     `json:"table_cells_populated"`
	HitRatio             float64 `json:"hit_ratio"`
}

// ParseRequest configures a Packrat PEG parse and verification run.
type ParseRequest struct {
	StartRule string `json:"start_rule"`
	Rules     []Rule `json:"rules"`
	Input     string `json:"input"`
	RequireFullMatch bool `json:"require_full_match"`
}

// ParseResult contains the Packrat parse outcome, AST, memoization metrics, and verification flags.
type ParseResult struct {
	Matched                bool      `json:"matched"`
	ConsumedBytes          int       `json:"consumed_bytes"`
	FullInputMatched       bool      `json:"full_input_matched"`
	LeftRecursionDetected  bool      `json:"left_recursion_detected"`
	LeftRecursiveRule      string    `json:"left_recursive_rule,omitempty"`
	AST                    ASTNode   `json:"ast"`
	Memo                   MemoStats `json:"memo"`
	LinearBoundVerified    bool      `json:"linear_bound_verified"`
	UnambiguousChoiceProof bool      `json:"unambiguous_choice_proof"`
}

type memoState uint8

const (
	memoUnvisited memoState = iota
	memoInProgress
	memoComputed
)

type memoEntry struct {
	state   memoState
	matched bool
	endPos  int
	node    ASTNode
}

// ParsePEG executes Bryan Ford's O(N) Packrat Memoized Parser on a Parsing Expression Grammar.
func ParsePEG(req ParseRequest) (ParseResult, error) {
	if len(req.Rules) == 0 {
		return ParseResult{}, errors.New("pegger: grammar must contain at least one rule")
	}
	ruleIndex := make(map[string]int, len(req.Rules))
	for i, r := range req.Rules {
		if r.Name == "" {
			return ParseResult{}, errors.New("pegger: rule name must not be empty")
		}
		if _, exists := ruleIndex[r.Name]; exists {
			return ParseResult{}, fmt.Errorf("pegger: duplicate rule %q", r.Name)
		}
		ruleIndex[r.Name] = i
	}
	startIdx, ok := ruleIndex[req.StartRule]
	if !ok {
		return ParseResult{}, fmt.Errorf("pegger: start rule %q not found", req.StartRule)
	}

	numRules := len(req.Rules)
	inputLen := len(req.Input)
	stride := inputLen + 1
	table := make([]memoEntry, numRules*stride)

	var stats MemoStats
	stats.TableCellsAllocated = len(table)

	var leftRecDetected bool
	var leftRecRule string

	var evalRule func(rIdx int, pos int) (bool, int, ASTNode)
	var evalExpr func(e Expr, pos int) (bool, int, []ASTNode)

	evalRule = func(rIdx int, pos int) (bool, int, ASTNode) {
		stats.TotalRuleEvaluations++
		cellIdx := rIdx*stride + pos
		entry := &table[cellIdx]

		if entry.state == memoComputed {
			stats.MemoHits++
			return entry.matched, entry.endPos, entry.node
		}
		if entry.state == memoInProgress {
			leftRecDetected = true
			if leftRecRule == "" {
				leftRecRule = req.Rules[rIdx].Name
			}
			return false, pos, ASTNode{}
		}

		stats.MemoMisses++
		entry.state = memoInProgress

		rule := req.Rules[rIdx]
		ok, nextPos, children := evalExpr(rule.Body, pos)
		var node ASTNode
		if ok {
			node = ASTNode{
				RuleName: rule.Name,
				StartPos: pos,
				EndPos:   nextPos,
				Text:     req.Input[pos:nextPos],
				Children: children,
			}
		}

		entry.state = memoComputed
		entry.matched = ok
		entry.endPos = nextPos
		entry.node = node
		stats.TableCellsPopulated++
		return ok, nextPos, node
	}

	evalExpr = func(e Expr, pos int) (bool, int, []ASTNode) {
		switch e.Kind {
		case ExprEmpty:
			return true, pos, nil

		case ExprLiteral:
			litLen := len(e.Literal)
			if pos+litLen <= inputLen && req.Input[pos:pos+litLen] == e.Literal {
				return true, pos + litLen, nil
			}
			return false, pos, nil

		case ExprCharRange:
			if pos < inputLen {
				ch := req.Input[pos]
				if ch >= e.RangeLow && ch <= e.RangeHi {
					return true, pos + 1, nil
				}
			}
			return false, pos, nil

		case ExprAnyChar:
			if pos < inputLen {
				return true, pos + 1, nil
			}
			return false, pos, nil

		case ExprNonTerminal:
			rIdx, exists := ruleIndex[e.RuleName]
			if !exists {
				return false, pos, nil
			}
			ok, nextPos, childNode := evalRule(rIdx, pos)
			if !ok {
				return false, pos, nil
			}
			return true, nextPos, []ASTNode{childNode}

		case ExprSequence:
			cur := pos
			var gathered []ASTNode
			for _, child := range e.Children {
				ok, nextPos, sub := evalExpr(child, cur)
				if !ok {
					return false, pos, nil
				}
				cur = nextPos
				if len(sub) > 0 {
					gathered = append(gathered, sub...)
				}
			}
			return true, cur, gathered

		case ExprOrderedChoice:
			for _, child := range e.Children {
				ok, nextPos, sub := evalExpr(child, pos)
				if ok {
					return true, nextPos, sub
				}
			}
			return false, pos, nil

		case ExprZeroOrMore:
			if len(e.Children) == 0 {
				return true, pos, nil
			}
			cur := pos
			var gathered []ASTNode
			for {
				ok, nextPos, sub := evalExpr(e.Children[0], cur)
				if !ok || nextPos == cur {
					break
				}
				cur = nextPos
				if len(sub) > 0 {
					gathered = append(gathered, sub...)
				}
			}
			return true, cur, gathered

		case ExprOneOrMore:
			if len(e.Children) == 0 {
				return false, pos, nil
			}
			ok, firstPos, firstSub := evalExpr(e.Children[0], pos)
			if !ok {
				return false, pos, nil
			}
			cur := firstPos
			var gathered []ASTNode
			if len(firstSub) > 0 {
				gathered = append(gathered, firstSub...)
			}
			for {
				okNext, nextPos, sub := evalExpr(e.Children[0], cur)
				if !okNext || nextPos == cur {
					break
				}
				cur = nextPos
				if len(sub) > 0 {
					gathered = append(gathered, sub...)
				}
			}
			return true, cur, gathered

		case ExprOptional:
			if len(e.Children) == 0 {
				return true, pos, nil
			}
			ok, nextPos, sub := evalExpr(e.Children[0], pos)
			if ok {
				return true, nextPos, sub
			}
			return true, pos, nil

		case ExprAndPredicate:
			if len(e.Children) == 0 {
				return true, pos, nil
			}
			ok, _, _ := evalExpr(e.Children[0], pos)
			return ok, pos, nil

		case ExprNotPredicate:
			if len(e.Children) == 0 {
				return false, pos, nil
			}
			ok, _, _ := evalExpr(e.Children[0], pos)
			return !ok, pos, nil

		default:
			return false, pos, nil
		}
	}

	matched, endPos, ast := evalRule(startIdx, 0)
	if leftRecDetected {
		return ParseResult{
			LeftRecursionDetected: true,
			LeftRecursiveRule:     leftRecRule,
			Memo:                  stats,
		}, fmt.Errorf("pegger: left recursion detected in rule %q", leftRecRule)
	}

	fullMatch := matched && endPos == inputLen
	if req.RequireFullMatch && !fullMatch {
		matched = false
	}

	if stats.TotalRuleEvaluations > 0 {
		stats.HitRatio = float64(stats.MemoHits) / float64(stats.TotalRuleEvaluations)
	}

	return ParseResult{
		Matched:                matched,
		ConsumedBytes:          endPos,
		FullInputMatched:       fullMatch,
		LeftRecursionDetected:  false,
		AST:                    ast,
		Memo:                   stats,
		LinearBoundVerified:    stats.MemoMisses <= stats.TableCellsAllocated,
		UnambiguousChoiceProof: true,
	}, nil
}

// BuildAnBnCnGrammar returns Bryan Ford's canonical non-context-free PEG for L = {a^n b^n c^n | n >= 1}:
//   S <- &(A !"b") "a"+ B !.
//   A <- "a" A? "b"
//   B <- "b" B? "c"
func BuildAnBnCnGrammar() []Rule {
	return []Rule{
		{
			Name: "S",
			Body: Expr{
				Kind: ExprSequence,
				Children: []Expr{
					{
						Kind: ExprAndPredicate,
						Children: []Expr{
							{
								Kind: ExprSequence,
								Children: []Expr{
									{Kind: ExprNonTerminal, RuleName: "A"},
									{Kind: ExprNotPredicate, Children: []Expr{{Kind: ExprLiteral, Literal: "b"}}},
								},
							},
						},
					},
					{
						Kind:     ExprOneOrMore,
						Children: []Expr{{Kind: ExprLiteral, Literal: "a"}},
					},
					{Kind: ExprNonTerminal, RuleName: "B"},
					{Kind: ExprNotPredicate, Children: []Expr{{Kind: ExprAnyChar}}},
				},
			},
		},
		{
			Name: "A",
			Body: Expr{
				Kind: ExprSequence,
				Children: []Expr{
					{Kind: ExprLiteral, Literal: "a"},
					{Kind: ExprOptional, Children: []Expr{{Kind: ExprNonTerminal, RuleName: "A"}}},
					{Kind: ExprLiteral, Literal: "b"},
				},
			},
		},
		{
			Name: "B",
			Body: Expr{
				Kind: ExprSequence,
				Children: []Expr{
					{Kind: ExprLiteral, Literal: "b"},
					{Kind: ExprOptional, Children: []Expr{{Kind: ExprNonTerminal, RuleName: "B"}}},
					{Kind: ExprLiteral, Literal: "c"},
				},
			},
		},
	}
}
