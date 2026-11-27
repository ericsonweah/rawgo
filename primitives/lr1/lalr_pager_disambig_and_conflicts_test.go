package lr1

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestCompileLALR1PagerWeakCompatibilityAndOperatorPrecedence(t *testing.T) {
	// 1. Dragon Book Example 4.58: LR(1) grammar that is NOT DeRemer LALR(1):
	// S -> a E c | a F d | b F c | b E d ; E -> e ; F -> e
	nonLALRProds := []Production{
		{LHS: "S", RHS: []string{"a", "E", "c"}},
		{LHS: "S", RHS: []string{"a", "F", "d"}},
		{LHS: "S", RHS: []string{"b", "F", "c"}},
		{LHS: "S", RHS: []string{"b", "E", "d"}},
		{LHS: "E", RHS: []string{"e"}},
		{LHS: "F", RHS: []string{"e"}},
	}

	deremerParser, err := CompileLALR1(GrammarSpec{
		StartSymbol:   "S",
		Productions:   nonLALRProds,
		MergeStrategy: "lalr1",
	})
	if err != nil {
		t.Fatalf("CompileLALR1(lalr1): %v", err)
	}
	if len(deremerParser.UnresolvedConflicts) == 0 {
		t.Fatalf("expected DeRemer LALR(1) to exhibit mysterious Reduce/Reduce conflicts on Example 4.58")
	}

	pagerParser, err := CompileLALR1(GrammarSpec{
		StartSymbol:   "S",
		Productions:   nonLALRProds,
		MergeStrategy: "pager",
	})
	if err != nil {
		t.Fatalf("CompileLALR1(pager): %v", err)
	}
	if len(pagerParser.UnresolvedConflicts) != 0 {
		t.Fatalf("expected Pager weak-compatibility merging to yield 0 conflicts on Example 4.58, got %+v",
			pagerParser.UnresolvedConflicts)
	}
	for _, sample := range [][]string{{"a", "e", "c"}, {"a", "e", "d"}, {"b", "e", "c"}, {"b", "e", "d"}} {
		tree, err := pagerParser.Parse(sample)
		if err != nil || !reflect.DeepEqual(tree.Frontier(), sample) {
			t.Fatalf("Pager parse(%v) failed: tree=%v err=%v", sample, tree, err)
		}
	}

	// 2. Operator Precedence & Associativity (%left, %right, %nonassoc, and %prec UMINUS)
	exprSpec := GrammarSpec{
		StartSymbol: "E",
		Productions: []Production{
			{LHS: "E", RHS: []string{"E", "+", "E"}}, // idx 0
			{LHS: "E", RHS: []string{"E", "-", "E"}}, // idx 1
			{LHS: "E", RHS: []string{"E", "*", "E"}}, // idx 2
			{LHS: "E", RHS: []string{"E", "^", "E"}}, // idx 3
			{LHS: "E", RHS: []string{"E", "<", "E"}}, // idx 4
			{LHS: "E", RHS: []string{"-", "E"}},      // idx 5 (%prec UMINUS)
			{LHS: "E", RHS: []string{"(", "E", ")"}}, // idx 6
			{LHS: "E", RHS: []string{"id"}},          // idx 7
		},
		Precedence: []PrecedenceDecl{
			{Assoc: AssocNonAssoc, Level: 1, Symbols: []string{"<"}},
			{Assoc: AssocLeft, Level: 2, Symbols: []string{"+", "-"}},
			{Assoc: AssocLeft, Level: 3, Symbols: []string{"*"}},
			{Assoc: AssocRight, Level: 4, Symbols: []string{"^"}},
			{Assoc: AssocRight, Level: 5, Symbols: []string{"UMINUS"}},
		},
		RulePrecedence: map[int]string{
			5: "UMINUS",
		},
		MergeStrategy: "pager",
	}

	exprParser, err := CompileLALR1(exprSpec)
	if err != nil {
		t.Fatalf("CompileLALR1(exprSpec): %v", err)
	}
	if len(exprParser.UnresolvedConflicts) != 0 || exprParser.ResolvedByPrecedence == 0 {
		t.Fatalf("expected 0 unresolved conflicts after precedence disambiguation, got unresolved=%+v resolved=%d",
			exprParser.UnresolvedConflicts, exprParser.ResolvedByPrecedence)
	}

	// Verify exact AST associativity & precedence on: - id + id - id * id ^ id ^ id
	toks := []string{"-", "id", "+", "id", "-", "id", "*", "id", "^", "id", "^", "id"}
	ast, err := exprParser.Parse(toks)
	if err != nil {
		t.Fatalf("exprParser.Parse: %v", err)
	}
	wantAST := "(E (E (E - (E id)) + (E id)) - (E (E id) * (E (E id) ^ (E (E id) ^ (E id)))))"
	if ast.Bracketed() != wantAST {
		t.Fatalf("operator precedence AST mismatch:\n got: %s\nwant: %s", ast.Bracketed(), wantAST)
	}

	// Verify %nonassoc "<": single comparison succeeds; chained id < id < id is rejected!
	if _, err := exprParser.Parse([]string{"id", "<", "id"}); err != nil {
		t.Fatalf("expected single '<' to parse, got %v", err)
	}
	if _, err := exprParser.Parse([]string{"id", "<", "id", "<", "id"}); err == nil || !strings.Contains(err.Error(), "non-associative") {
		t.Fatalf("expected %%nonassoc rejection on 'id < id < id', got err=%v", err)
	}
}

func TestSynthesizeMenhirConflictCounterexamplesShiftReduceAndReduceReduce(t *testing.T) {
	// 1. Dangling-Else Shift/Reduce Conflict Counterexample
	danglingParser, err := CompileLALR1(GrammarSpec{
		StartSymbol: "S",
		Productions: []Production{
			{LHS: "S", RHS: []string{"if", "c", "then", "S"}},
			{LHS: "S", RHS: []string{"if", "c", "then", "S", "else", "S"}},
			{LHS: "S", RHS: []string{"stmt"}},
		},
	})
	if err != nil {
		t.Fatalf("CompileLALR1(dangling-else): %v", err)
	}
	if len(danglingParser.UnresolvedConflicts) != 1 || danglingParser.UnresolvedConflicts[0].Kind != "shift/reduce" {
		t.Fatalf("expected 1 shift/reduce conflict in dangling-else, got %+v", danglingParser.UnresolvedConflicts)
	}

	srCEs, err := SynthesizeConflictCounterexamples(danglingParser)
	if err != nil || len(srCEs) != 1 {
		t.Fatalf("SynthesizeConflictCounterexamples(dangling): ces=%+v err=%v", srCEs, err)
	}
	ce := srCEs[0]
	if !ce.Unifying || ce.TreeA == nil || ce.TreeB == nil || ce.BracketedTreeA == ce.BracketedTreeB {
		t.Fatalf("expected unifying dangling-else counterexample with 2 distinct parse trees, got %+v", ce)
	}
	if !reflect.DeepEqual(ce.TreeA.Frontier(), ce.Tokens) || !reflect.DeepEqual(ce.TreeB.Frontier(), ce.Tokens) {
		t.Fatalf("expected both counterexample parse trees to share exact frontier %v, got A=%v B=%v",
			ce.Tokens, ce.TreeA.Frontier(), ce.TreeB.Frontier())
	}

	// 2. Ambiguous Reduce/Reduce Conflict Counterexample: S -> A x | B x ; A -> id ; B -> id
	rrParser, err := CompileLALR1(GrammarSpec{
		StartSymbol: "S",
		Productions: []Production{
			{LHS: "S", RHS: []string{"A", "x"}},
			{LHS: "S", RHS: []string{"B", "x"}},
			{LHS: "A", RHS: []string{"id"}},
			{LHS: "B", RHS: []string{"id"}},
		},
	})
	if err != nil {
		t.Fatalf("CompileLALR1(rr): %v", err)
	}
	if len(rrParser.UnresolvedConflicts) != 1 || rrParser.UnresolvedConflicts[0].Kind != "reduce/reduce" {
		t.Fatalf("expected 1 reduce/reduce conflict, got %+v", rrParser.UnresolvedConflicts)
	}

	rrCEs, err := SynthesizeConflictCounterexamples(rrParser)
	if err != nil || len(rrCEs) != 1 {
		t.Fatalf("SynthesizeConflictCounterexamples(rr): ces=%+v err=%v", rrCEs, err)
	}
	rr := rrCEs[0]
	if !rr.Unifying || !reflect.DeepEqual(rr.Tokens, []string{"id", "x"}) || rr.BracketedTreeA == rr.BracketedTreeB {
		t.Fatalf("expected unifying R/R counterexample [id x] with (S (A id) x) vs (S (B id) x), got %+v", rr)
	}
}

func TestPanicModeErrorRecoveryAndWagnerGrahamIncrementalParsing(t *testing.T) {
	// Statement language:
	// Prog -> Prog Stmt | Stmt
	// Stmt -> id = Expr ;
	// Expr -> Expr + Term | Term
	// Term -> Term * id | id
	stmtParser, err := CompileLALR1(GrammarSpec{
		StartSymbol: "Prog",
		Productions: []Production{
			{LHS: "Prog", RHS: []string{"Prog", "Stmt"}},
			{LHS: "Prog", RHS: []string{"Stmt"}},
			{LHS: "Stmt", RHS: []string{"id", "=", "Expr", ";"}},
			{LHS: "Expr", RHS: []string{"Expr", "+", "Term"}},
			{LHS: "Expr", RHS: []string{"Term"}},
			{LHS: "Term", RHS: []string{"Term", "*", "id"}},
			{LHS: "Term", RHS: []string{"id"}},
		},
		SyncTokens: []string{";"},
	})
	if err != nil {
		t.Fatalf("CompileLALR1(stmtParser): %v", err)
	}

	// 1. Panic-Mode Synchronizing-Token Recovery across 3 statements where middle statement is malformed!
	brokenInput := []string{
		"id", "=", "id", ";",
		"id", "=", "*", "+", ";", // syntax error at '*'
		"id", "=", "id", "+", "id", ";",
	}
	recRes := stmtParser.ParseWithRecovery(brokenInput)
	if !recRes.Accepted || recRes.Tree == nil || len(recRes.Diagnostics) != 1 {
		t.Fatalf("expected Accepted=true with 1 diagnostic, got %+v", recRes)
	}
	if recRes.Diagnostics[0].UnexpectedToken != "*" || recRes.Diagnostics[0].SyncToken != ";" {
		t.Fatalf("unexpected diagnostic details: %+v", recRes.Diagnostics[0])
	}
	treeStr := recRes.Tree.Bracketed()
	if !strings.Contains(treeStr, "(Stmt ERROR)") || !strings.Contains(treeStr, "(Expr (Expr (Term id)) + (Term id))") {
		t.Fatalf("expected recovered CST containing both ERROR node and 3rd valid statement AST, got %s", treeStr)
	}

	// 2. Wagner-Graham Incremental Subtree Reuse across 150 statements (~900 tokens)
	const numStmts = 150
	var oldToks []string
	for i := 0; i < numStmts; i++ {
		oldToks = append(oldToks, "id", "=", "id", "+", "id", ";") // 6 tokens per statement = 900 tokens
	}

	oldTree, err := stmtParser.Parse(oldToks)
	if err != nil {
		t.Fatalf("initial Parse(900 tokens): %v", err)
	}

	// Collect all Stmt node IDs from oldTree to verify exact pointer/ID reuse!
	collectStmtIDs := func(root *CSTNode) []uint64 {
		var ids []uint64
		var walk func(n *CSTNode)
		walk = func(n *CSTNode) {
			if n == nil {
				return
			}
			for _, ch := range n.Children {
				walk(ch)
			}
			if n.Symbol == "Stmt" {
				ids = append(ids, n.ID)
			}
		}
		walk(root)
		return ids
	}
	oldStmtIDs := collectStmtIDs(oldTree)
	if len(oldStmtIDs) != numStmts {
		t.Fatalf("expected %d Stmt nodes, got %d", numStmts, len(oldStmtIDs))
	}

	// Edit statement #75 (offset 75*6 = 450): replace "id = id + id ;" with "id = id * id + id ;" (+2 tokens!)
	editOffset := 75 * 6
	newToks := make([]string, 0, len(oldToks)+2)
	newToks = append(newToks, oldToks[:editOffset]...)
	newToks = append(newToks, "id", "=", "id", "*", "id", "+", "id", ";")
	newToks = append(newToks, oldToks[editOffset+6:]...)

	edit := DiffTokenEdit(oldToks, newToks)
	incRes, err := ParseIncremental(stmtParser, oldTree, edit, newToks)
	if err != nil {
		t.Fatalf("ParseIncremental: %v", err)
	}

	// Verify 100% identical bracketed parse tree against full scratch parse!
	fullNewTree, err := stmtParser.Parse(newToks)
	if err != nil {
		t.Fatalf("scratch Parse(newToks): %v", err)
	}
	if incRes.Tree.Bracketed() != fullNewTree.Bracketed() {
		t.Fatalf("incremental CST differs from full scratch CST!")
	}

	// Verify massive token reuse (>95% of 902 tokens reused, <= 20 tokens reparsed!)
	if incRes.ReusedTokens < 880 || incRes.ReparsedTokens > 20 {
		t.Fatalf("expected >=880 reused tokens and <=20 reparsed tokens, got %+v", incRes)
	}

	// Verify untouched Stmt CSTNode IDs both BEFORE (#0..#74) and AFTER (#76..#149) the edit were reused identically!
	newStmtIDs := collectStmtIDs(incRes.Tree)
	if len(newStmtIDs) != numStmts {
		t.Fatalf("expected %d Stmt nodes after edit, got %d", numStmts, len(newStmtIDs))
	}
	for i := 0; i < 74; i++ {
		if newStmtIDs[i] != oldStmtIDs[i] {
			t.Fatalf("expected pre-edit Stmt #%d ID preserved (%d != %d)", i, newStmtIDs[i], oldStmtIDs[i])
		}
	}
	for i := 76; i < numStmts; i++ {
		if newStmtIDs[i] != oldStmtIDs[i] {
			t.Fatalf("expected post-edit Stmt #%d ID preserved (%d != %d)", i, newStmtIDs[i], oldStmtIDs[i])
		}
	}
	if newStmtIDs[75] == oldStmtIDs[75] {
		t.Fatalf("expected edited Stmt #75 to be freshly constructed")
	}
	_ = fmt.Sprint(incRes.ReusedSubtrees)
}

func BenchmarkCompileLALR1PagerWithPrecedence(b *testing.B) {
	spec := GrammarSpec{
		StartSymbol: "E",
		Productions: []Production{
			{LHS: "E", RHS: []string{"E", "+", "E"}},
			{LHS: "E", RHS: []string{"E", "-", "E"}},
			{LHS: "E", RHS: []string{"E", "*", "E"}},
			{LHS: "E", RHS: []string{"E", "^", "E"}},
			{LHS: "E", RHS: []string{"-", "E"}},
			{LHS: "E", RHS: []string{"(", "E", ")"}},
			{LHS: "E", RHS: []string{"id"}},
		},
		Precedence: []PrecedenceDecl{
			{Assoc: AssocLeft, Level: 1, Symbols: []string{"+", "-"}},
			{Assoc: AssocLeft, Level: 2, Symbols: []string{"*"}},
			{Assoc: AssocRight, Level: 3, Symbols: []string{"^"}},
			{Assoc: AssocRight, Level: 4, Symbols: []string{"UMINUS"}},
		},
		RulePrecedence: map[int]string{4: "UMINUS"},
		MergeStrategy:  "pager",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := CompileLALR1(spec); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkParseIncremental150Stmts(b *testing.B) {
	stmtParser, err := CompileLALR1(GrammarSpec{
		StartSymbol: "Prog",
		Productions: []Production{
			{LHS: "Prog", RHS: []string{"Prog", "Stmt"}},
			{LHS: "Prog", RHS: []string{"Stmt"}},
			{LHS: "Stmt", RHS: []string{"id", "=", "Expr", ";"}},
			{LHS: "Expr", RHS: []string{"Expr", "+", "Term"}},
			{LHS: "Expr", RHS: []string{"Term"}},
			{LHS: "Term", RHS: []string{"Term", "*", "id"}},
			{LHS: "Term", RHS: []string{"id"}},
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	var oldToks []string
	for i := 0; i < 150; i++ {
		oldToks = append(oldToks, "id", "=", "id", "+", "id", ";")
	}
	oldTree, err := stmtParser.Parse(oldToks)
	if err != nil {
		b.Fatal(err)
	}
	editOffset := 75 * 6
	newToks := make([]string, 0, len(oldToks)+2)
	newToks = append(newToks, oldToks[:editOffset]...)
	newToks = append(newToks, "id", "=", "id", "*", "id", "+", "id", ";")
	newToks = append(newToks, oldToks[editOffset+6:]...)
	edit := DiffTokenEdit(oldToks, newToks)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ParseIncremental(stmtParser, oldTree, edit, newToks); err != nil {
			b.Fatal(err)
		}
	}
}
