package bdd

import (
	"math/big"
	"slices"
	"testing"
)

func TestMinatoZDDSparseAlgebraBigCountAndBergeMinimalHittingSets(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected bdd.Version = v0.2.0, got %q", Version)
	}

	z := NewZDDManager()
	if z.EmptyFamily() != EmptyZDD || z.UnitFamily() != UnitZDD {
		t.Fatalf("unexpected ZDD terminals")
	}

	// 1. Zero-suppression property: singleton {500} over a 1000-element universe needs only 1 internal node!
	s500 := z.Change(z.UnitFamily(), 500)
	if sz := z.SubgraphSize(s500); sz != 3 { // EmptyZDD, UnitZDD, and node(500)
		t.Fatalf("expected sparse ZDD subgraph size 3 for {500}, got %d", sz)
	}
	if z.Subset1(s500, 500) != UnitZDD || z.Subset0(s500, 500) != EmptyZDD || z.Subset1(s500, 12) != EmptyZDD {
		t.Fatalf("Subset1/Subset0 mismatch on singleton {500}")
	}

	// 2. Family algebra: Union, Intersect, Difference, Product, Change
	famA := z.FamilyFromSets([][]int{{0, 2}, {1, 3}})
	famB := z.FamilyFromSets([][]int{{1, 3}, {2, 4}})

	unionAB := z.Union(famA, famB)
	if cnt := z.CountSets(unionAB); cnt != 3 {
		t.Fatalf("expected |A U B| = 3, got %d", cnt)
	}
	interAB := z.Intersect(famA, famB)
	if got := z.EnumerateSets(interAB); len(got) != 1 || !slices.Equal(got[0], []int{1, 3}) {
		t.Fatalf("expected A n B = {{1,3}}, got %v", got)
	}
	diffAB := z.Difference(famA, famB)
	if got := z.EnumerateSets(diffAB); len(got) != 1 || !slices.Equal(got[0], []int{0, 2}) {
		t.Fatalf("expected A \\ B = {{0,2}}, got %v", got)
	}

	// Join Product: {{0,1}} * {{1,2}, {3}} = {{0,1,2}, {0,1,3}}
	pLeft := z.FamilyFromSets([][]int{{0, 1}})
	pRight := z.FamilyFromSets([][]int{{1, 2}, {3}})
	prod := z.Product(pLeft, pRight)
	gotProd := z.EnumerateSets(prod)
	if len(gotProd) != 2 || !slices.Equal(gotProd[0], []int{0, 1, 2}) || !slices.Equal(gotProd[1], []int{0, 1, 3}) {
		t.Fatalf("unexpected ZDD Product: %v", gotProd)
	}

	// 3. Exact *big.Int cardinality over 2^80 subsets in O(80) ZDD nodes
	pow80 := z.UnitFamily()
	for v := 79; v >= 0; v-- {
		pow80 = z.Union(pow80, z.Change(pow80, v))
	}
	want2Pow80 := new(big.Int).Lsh(big.NewInt(1), 80)
	if gotBig := z.CountSetsBig(pow80); gotBig.Cmp(want2Pow80) != 0 {
		t.Fatalf("CountSetsBig(2^80) mismatch: got %s want %s", gotBig.String(), want2Pow80.String())
	}

	// 4. Fault-Tree Minimal Cut-Sets & Berge Hypergraph Duality: Tr(Tr(Antichain)) == Antichain in O(1) ZDD equality!
	faultClauses := z.FamilyFromSets([][]int{
		{0, 1},
		{1, 2},
		{0, 1, 3}, // non-minimal superset of {0,1}
		{2, 4, 5},
		{0, 4},
	})
	minCut := z.MinimalSets(faultClauses)
	if z.CountSets(minCut) != 4 {
		t.Fatalf("expected 4 minimal fault clauses after pruning {0,1,3}, got %d", z.CountSets(minCut))
	}
	hitting := z.MinimalHittingSets(faultClauses)
	dualBack := z.MinimalHittingSets(hitting)
	if dualBack != minCut {
		t.Fatalf("Berge hypergraph transversal duality failed: Tr(Tr(F))=%d != Min(F)=%d\nTr(F)=%v\nTr(Tr(F))=%v",
			dualBack, minCut, z.EnumerateSets(hitting), z.EnumerateSets(dualBack))
	}
}

func buildMutexKripkeBDD(t testing.TB) *SymbolicKripkeBDD {
	t.Helper()
	mgr := NewManager()
	// Interleaved current/next variables:
	// Process 0: try0(0->1), crit0(2->3)
	// Process 1: try1(4->5), crit1(6->7)
	// Arbiter turn(8->9): turn=false favors P0, turn=true favors P1
	stateVars := []int{0, 2, 4, 6, 8}
	nextVars := []int{1, 3, 5, 7, 9}
	vMap := map[string]int{
		"t0": 0, "t0p": 1,
		"c0": 2, "c0p": 3,
		"t1": 4, "t1p": 5,
		"c1": 6, "c1p": 7,
		"turn": 8, "turnp": 9,
	}

	mustCompile := func(expr string) NodeID {
		n, _, err := mgr.CompileFormula(expr, vMap)
		if err != nil {
			t.Fatalf("CompileFormula(%q): %v", expr, err)
		}
		return n
	}

	initNode := mustCompile("!t0 & !c0 & !t1 & !c1 & !turn")

	// Asynchronous fair-turn scheduler step: either P0 steps or P1 steps
	// P0 step (P1 unchanged):
	//   - idle (!t0 & !c0) -> requests trying (t0p & !c0p & turnp) [sets turn=1 yielding priority if contested]
	//   - trying (t0 & !c0) & (!t1 | !turn) -> enters critical (!t0p & c0p & (turnp <-> turn))
	//   - trying (t0 & !c0) & (t1 & turn) -> waits (t0p & !c0p & (turnp <-> turn))
	//   - critical (c0) -> exits to idle (!t0p & !c0p & turnp)
	stepP0 := mustCompile(`
		((t1p <-> t1) & (c1p <-> c1)) & (
			((!t0 & !c0) & (t0p & !c0p & turnp)) |
			((t0 & !c0 & !c1 & (!t1 | !turn)) & (!t0p & c0p & (turnp <-> turn))) |
			((t0 & !c0 & (c1 | (t1 & turn))) & (t0p & !c0p & (turnp <-> turn))) |
			((c0) & (!t0p & !c0p & turnp))
		)
	`)
	stepP1 := mustCompile(`
		((t0p <-> t0) & (c0p <-> c0)) & (
			((!t1 & !c1) & (t1p & !c1p & !turnp)) |
			((t1 & !c1 & !c0 & (!t0 | turn)) & (!t1p & c1p & (turnp <-> turn))) |
			((t1 & !c1 & (c0 | (t0 & !turn))) & (t1p & !c1p & (turnp <-> turn))) |
			((c1) & (!t1p & !c1p & !turnp))
		)
	`)

	transNode := mgr.Or(stepP0, stepP1)
	return &SymbolicKripkeBDD{
		Manager:       mgr,
		StateVars:     stateVars,
		NextStateVars: nextVars,
		Init:          initNode,
		Trans:         transNode,
		Atoms: map[string]NodeID{
			"try0":  mgr.Var(0),
			"crit0": mgr.Var(2),
			"try1":  mgr.Var(4),
			"crit1": mgr.Var(6),
			"turn":  mgr.Var(8),
		},
	}
}

func TestSymbolicCTLModelCheckerFixpointsAndDualities(t *testing.T) {
	kripke := buildMutexKripkeBDD(t)

	// 1. Mutual Exclusion Safety: AG !(crit0 & crit1)
	mutexSpec := CTLAG(CTLNot(CTLAnd(CTLAtom("crit0"), CTLAtom("crit1"))))
	repMutex, err := VerifySymbolicCTL(kripke, mutexSpec)
	if err != nil || !repMutex.Holds {
		t.Fatalf("expected AG !(crit0 & crit1) to hold, got rep=%+v err=%v", repMutex, err)
	}

	// 2. Reachability: EF crit0 and EF crit1 both hold from Init
	repEF0, err := VerifySymbolicCTL(kripke, CTLEF(CTLAtom("crit0")))
	if err != nil || !repEF0.Holds {
		t.Fatalf("expected EF(crit0) to hold, got %+v err=%v", repEF0, err)
	}
	repEF1, err := VerifySymbolicCTL(kripke, CTLEF(CTLAtom("crit1")))
	if err != nil || !repEF1.Holds {
		t.Fatalf("expected EF(crit1) to hold, got %+v err=%v", repEF1, err)
	}

	// 3. Existential Until & Next: EX(try0 | try1), AX(try0 | try1), E[!crit0 U crit1], A[!crit0 U (try0 | try1)]
	repAX, err := VerifySymbolicCTL(kripke, CTLAX(CTLOr(CTLAtom("try0"), CTLAtom("try1"))))
	if err != nil || !repAX.Holds {
		t.Fatalf("expected AX(try0 | try1) from idle init, got %+v err=%v", repAX, err)
	}
	repEX, err := VerifySymbolicCTL(kripke, CTLEX(CTLAtom("try0")))
	if err != nil || !repEX.Holds {
		t.Fatalf("expected EX(try0) from idle init, got %+v err=%v", repEX, err)
	}
	repEU, err := VerifySymbolicCTL(kripke, CTLEU(CTLNot(CTLAtom("crit0")), CTLAtom("crit1")))
	if err != nil || !repEU.Holds {
		t.Fatalf("expected E[!crit0 U crit1] to hold, got %+v err=%v", repEU, err)
	}
	repAU, err := VerifySymbolicCTL(kripke, CTLAU(CTLNot(CTLAtom("crit0")), CTLOr(CTLAtom("try0"), CTLAtom("try1"))))
	if err != nil || !repAU.Holds {
		t.Fatalf("expected A[!crit0 U (try0 | try1)] to hold, got %+v err=%v", repAU, err)
	}

	// 4. Exact O(1) ROBDD CTL Duality Checks:
	//    AG(p) === !EF(!p)  and  AF(crit0 | crit1) === !EG(!(crit0 | crit1))
	dualAG, err := VerifySymbolicCTL(kripke, CTLNot(CTLEF(CTLAnd(CTLAtom("crit0"), CTLAtom("crit1")))))
	if err != nil || dualAG.SatStates != repMutex.SatStates {
		t.Fatalf("CTL duality AG(p) == !EF(!p) failed: %d vs %d", repMutex.SatStates, dualAG.SatStates)
	}
	anyCrit := CTLOr(CTLAtom("crit0"), CTLAtom("crit1"))
	repAF, err := VerifySymbolicCTL(kripke, CTLAF(anyCrit))
	if err != nil {
		t.Fatalf("VerifySymbolicCTL AF: %v", err)
	}
	dualAF, err := VerifySymbolicCTL(kripke, CTLNot(CTLEG(CTLNot(anyCrit))))
	if err != nil || repAF.SatStates != dualAF.SatStates {
		t.Fatalf("CTL duality AF(p) == !EG(!p) failed: %d vs %d", repAF.SatStates, dualAF.SatStates)
	}

	// 5. Refuted false property: AG(!crit0) must fail and return ViolatingInitState witness!
	repFalse, err := VerifySymbolicCTL(kripke, CTLAG(CTLNot(CTLAtom("crit0"))))
	if err != nil || repFalse.Holds || repFalse.ViolatingInitState == nil {
		t.Fatalf("expected AG(!crit0) to be refuted with witness, got %+v err=%v", repFalse, err)
	}
}

func buildSeparated8BitComparator(m *Manager) (NodeID, int) {
	// Pathological ordering: a0..a7 = 0..7, b0..b7 = 8..15
	// \bigwedge_{i=0}^7 (a_i <-> b_i) requires 3*2^8 - 1 = 767 ROBDD nodes!
	const k = 8
	root := TrueNode
	for i := 0; i < k; i++ {
		eq := m.Equiv(m.Var(i), m.Var(k+i))
		root = m.And(root, eq)
	}
	return root, 2 * k
}

func TestRudellDynamicVariableSifting8BitComparatorAndAdder(t *testing.T) {
	mgr := NewManager()
	compRoot, numVars := buildSeparated8BitComparator(mgr)

	initSize := mgr.SubgraphSize(compRoot)
	if initSize != 767 {
		t.Fatalf("expected 767 nodes under separated 8-bit comparator order, got %d", initSize)
	}

	res, err := SiftVariableOrder(mgr, []NodeID{compRoot}, numVars)
	if err != nil {
		t.Fatalf("SiftVariableOrder failed: %v", err)
	}
	if res.InitialNodes != 767 || res.FinalNodes > 32 || res.ReductionRatio < 0.95 {
		t.Fatalf("expected dramatic node reduction (767 -> <=32, >95%%), got %+v", res)
	}

	// Verify #SAT preservation (exactly 2^8 = 256 equal 8-bit pairs out of 65536)
	origSat := mgr.SatCount(compRoot, numVars)
	siftedSat := res.Manager.SatCount(res.SiftedRoots[0], numVars)
	if origSat != 256 || siftedSat != 256 {
		t.Fatalf("SatCount mismatch after sifting: orig=%d sifted=%d", origSat, siftedSat)
	}

	// Verify semantic equivalence across equal and unequal bitvectors via EvalWithOrder
	for mask := 0; mask < 256; mask++ {
		eqAsgn := make(map[int]bool, numVars)
		neqAsgn := make(map[int]bool, numVars)
		for bit := 0; bit < 8; bit++ {
			val := ((mask >> bit) & 1) == 1
			eqAsgn[bit] = val
			eqAsgn[8+bit] = val
			neqAsgn[bit] = val
			neqAsgn[8+bit] = val
		}
		neqAsgn[8+(mask%8)] = !neqAsgn[8+(mask%8)]

		if !res.Manager.EvalWithOrder(res.SiftedRoots[0], eqAsgn, res.VarToLevel) {
			t.Fatalf("sifted comparator rejected equal 8-bit vector %08b", mask)
		}
		if res.Manager.EvalWithOrder(res.SiftedRoots[0], neqAsgn, res.VarToLevel) {
			t.Fatalf("sifted comparator accepted unequal 8-bit vector at mask %08b", mask)
		}
	}

	// Also verify sifting on an 8-bit ripple-carry adder carry-out function (separated a0..a7, b0..b7)
	addMgr := NewManager()
	carry := FalseNode
	for i := 0; i < 8; i++ {
		ai := addMgr.Var(i)
		bi := addMgr.Var(8 + i)
		// carry' = (ai & bi) | ((ai ^ bi) & carry)
		carry = addMgr.Or(addMgr.And(ai, bi), addMgr.And(addMgr.Xor(ai, bi), carry))
	}
	addRes, err := SiftVariableOrder(addMgr, []NodeID{carry}, 16)
	if err != nil {
		t.Fatalf("SiftVariableOrder(adder): %v", err)
	}
	if addRes.FinalNodes >= addRes.InitialNodes/4 {
		t.Fatalf("expected >=4x ROBDD node reduction on separated 8-bit adder carry, got %d -> %d", addRes.InitialNodes, addRes.FinalNodes)
	}
	if addMgr.SatCount(carry, 16) != addRes.Manager.SatCount(addRes.SiftedRoots[0], 16) {
		t.Fatalf("8-bit adder carry #SAT changed under sifting")
	}
}

func BenchmarkZDDMinimalHittingSets(b *testing.B) {
	sets := [][]int{
		{0, 1, 2}, {1, 3, 4}, {2, 4, 5}, {0, 3, 6},
		{5, 6, 7}, {1, 7, 8}, {2, 6, 9}, {0, 8, 9},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		z := NewZDDManager()
		fam := z.FamilyFromSets(sets)
		hs := z.MinimalHittingSets(fam)
		if z.CountSets(hs) == 0 {
			b.Fatal("empty hitting sets")
		}
	}
}

func BenchmarkSymbolicCTLModelChecking(b *testing.B) {
	kripke := buildMutexKripkeBDD(b)
	spec := CTLAnd(
		CTLAG(CTLNot(CTLAnd(CTLAtom("crit0"), CTLAtom("crit1")))),
		CTLEF(CTLAtom("crit0")),
	)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := VerifySymbolicCTL(kripke, spec)
		if err != nil || !rep.Holds {
			b.Fatalf("VerifySymbolicCTL failed: %v", err)
		}
	}
}

func BenchmarkRudellSift8BitComparator(b *testing.B) {
	mgr := NewManager()
	compRoot, numVars := buildSeparated8BitComparator(mgr)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := SiftVariableOrder(mgr, []NodeID{compRoot}, numVars)
		if err != nil || res.FinalNodes > 32 {
			b.Fatalf("SiftVariableOrder failed: %+v %v", res, err)
		}
	}
}
