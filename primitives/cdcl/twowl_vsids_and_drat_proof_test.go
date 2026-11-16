package cdcl

import (
	"math/bits"
	"strings"
	"testing"
)

// buildPigeonholeCNF constructs PHP_{holes}^{pigeons} (pigeons into holes):
// Variables x_{i,j} = (i-1)*holes + j for pigeon i in 1..pigeons and hole j in 1..holes.
func buildPigeonholeCNF(pigeons, holes int) (int, [][]int) {
	numVars := pigeons * holes
	varIdx := func(p, h int) int {
		return (p-1)*holes + h
	}
	var clauses [][]int
	// 1. At-least-one hole per pigeon
	for p := 1; p <= pigeons; p++ {
		cl := make([]int, holes)
		for h := 1; h <= holes; h++ {
			cl[h-1] = varIdx(p, h)
		}
		clauses = append(clauses, cl)
	}
	// 2. At-most-one pigeon per hole
	for h := 1; h <= holes; h++ {
		for p1 := 1; p1 <= pigeons; p1++ {
			for p2 := p1 + 1; p2 <= pigeons; p2++ {
				clauses = append(clauses, []int{-varIdx(p1, h), -varIdx(p2, h)})
			}
		}
	}
	return numVars, clauses
}

// buildTseitinGraphCNF constructs a Tseitin parity CNF over graph edges (u, v) (0-indexed vertices)
// with vertex parity charges in {0, 1}. Sum(charges) % 2 == 1 => guaranteed UNSAT; == 0 (connected) => SAT.
func buildTseitinGraphCNF(numVertices int, edges [][2]int, charges []int) (int, [][]int) {
	inc := make([][]int, numVertices)
	for eIdx, e := range edges {
		edgeVar := eIdx + 1
		inc[e[0]] = append(inc[e[0]], edgeVar)
		inc[e[1]] = append(inc[e[1]], edgeVar)
	}

	var clauses [][]int
	for v := 0; v < numVertices; v++ {
		vars := inc[v]
		deg := len(vars)
		wantParity := charges[v] & 1
		// For each truth assignment mask over incident edge variables whose XOR != wantParity,
		// forbid that assignment via a clause of size deg.
		for mask := 0; mask < (1 << deg); mask++ {
			parity := bits.OnesCount(uint(mask)) & 1
			if parity != wantParity {
				cl := make([]int, deg)
				for i := 0; i < deg; i++ {
					if (mask & (1 << i)) != 0 {
						// Variable i was 1 in forbidden assignment -> negate literal
						cl[i] = -vars[i]
					} else {
						cl[i] = vars[i]
					}
				}
				clauses = append(clauses, cl)
			}
		}
	}
	return len(edges), clauses
}

func TestCDCLVersionV020(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("expected Version = %q, got %q", "v0.2.0", Version)
	}
}

func TestSolveCDCL2WLPigeonholePHP54AndDRATVerification(t *testing.T) {
	// Pigeonhole Principle PHP_4^5: 5 pigeons into 4 holes (20 vars, 45 clauses) -> UNSAT
	numVars, phpClauses := buildPigeonholeCNF(5, 4)

	res, err := SolveCDCL2WL(numVars, phpClauses)
	if err != nil {
		t.Fatalf("SolveCDCL2WL(PHP_4^5) error: %v", err)
	}
	if res.Satisfiable {
		t.Fatalf("expected PHP_4^5 to be UNSAT, got SAT model %v", res.SignedModel)
	}
	if !res.CertificateVerified {
		t.Fatal("expected PHP_4^5 DRAT certificate to be self-verified")
	}
	if len(res.DRATProof) < 2 {
		t.Fatalf("expected non-trivial DRAT proof steps for PHP_4^5, got %d", len(res.DRATProof))
	}
	lastStep := res.DRATProof[len(res.DRATProof)-1]
	if lastStep.IsDelete || len(lastStep.Literals) != 0 {
		t.Fatalf("expected final DRAT step to be empty clause `0`, got %+v", lastStep)
	}
	if res.Stats.WatchInspected == 0 || res.Stats.WatchMoves == 0 || res.Stats.Conflicts == 0 {
		t.Fatalf("expected 2WL watch movements and conflicts on PHP_4^5, got %+v", res.Stats)
	}

	// Round-trip DRAT text serialization & independent verification
	dratText := FormatDRATText(res.DRATProof)
	if !strings.HasSuffix(dratText, "\n0\n") && dratText != "0\n" {
		t.Fatalf("expected formatted DRAT text to terminate with `0\\n`, got tail %q", dratText[max(0, len(dratText)-20):])
	}
	parsedProof, err := ParseDRATText(dratText)
	if err != nil {
		t.Fatalf("ParseDRATText failed: %v", err)
	}
	if len(parsedProof) != len(res.DRATProof) {
		t.Fatalf("parsed proof step count = %d, want %d", len(parsedProof), len(res.DRATProof))
	}

	ok, err := VerifyDRATProof(phpClauses, parsedProof)
	if !ok || err != nil {
		t.Fatalf("independent VerifyDRATProof(PHP_4^5) failed: ok=%v err=%v", ok, err)
	}
}

func TestSolveCDCL2WLTseitinParityGraphsAndLubyRestarts(t *testing.T) {
	// Construct a 3-regular Petersen-like / prism graph on 8 vertices (12 edges)
	edges := [][2]int{
		{0, 1}, {1, 2}, {2, 3}, {3, 0}, // outer 4-cycle
		{4, 5}, {5, 6}, {6, 7}, {7, 4}, // inner 4-cycle
		{0, 4}, {1, 5}, {2, 6}, {3, 7}, // 4 spokes (cube graph Q_3: 8 vertices, 12 edges, all deg 3)
	}

	// 1. Odd total charge (sum = 1 mod 2) -> UNSAT Tseitin parity instance (zero input unit clauses!)
	oddCharges := []int{1, 0, 0, 0, 0, 0, 0, 0}
	numVarsOdd, unsatTseitin := buildTseitinGraphCNF(8, edges, oddCharges)
	unsatRes, err := SolveCDCL2WL(numVarsOdd, unsatTseitin)
	if err != nil {
		t.Fatalf("SolveCDCL2WL(Tseitin odd) error: %v", err)
	}
	if unsatRes.Satisfiable || !unsatRes.CertificateVerified {
		t.Fatalf("expected Tseitin odd-charge Q_3 to be UNSAT with verified DRAT proof, got %+v", unsatRes)
	}
	ok, err := VerifyDRATProof(unsatTseitin, unsatRes.DRATProof)
	if !ok || err != nil {
		t.Fatalf("VerifyDRATProof(Tseitin odd) failed: ok=%v err=%v", ok, err)
	}

	// 2. Even total charge (sum = 2 == 0 mod 2) -> SAT Tseitin parity instance!
	evenCharges := []int{1, 0, 0, 0, 0, 0, 1, 0}
	numVarsEven, satTseitin := buildTseitinGraphCNF(8, edges, evenCharges)
	satRes, err := SolveCDCL2WL(numVarsEven, satTseitin)
	if err != nil {
		t.Fatalf("SolveCDCL2WL(Tseitin even) error: %v", err)
	}
	if !satRes.Satisfiable || !satRes.CertificateVerified || !VerifyCNFModel(satTseitin, satRes.Assignment) {
		t.Fatalf("expected Tseitin even-charge Q_3 to be SAT with verified model, got %+v", satRes)
	}

	// 3. Larger Pigeonhole PHP_5^6 (30 vars, 81 clauses -> >64 conflicts exercising Luby restarts & phase-saving!)
	nv65, php65 := buildPigeonholeCNF(6, 5)
	res65, err := SolveCDCL2WL(nv65, php65)
	if err != nil {
		t.Fatalf("SolveCDCL2WL(PHP_5^6) error: %v", err)
	}
	if res65.Satisfiable || !res65.CertificateVerified || res65.Stats.Restarts == 0 {
		t.Fatalf("expected PHP_5^6 UNSAT with Luby restarts > 0 and verified DRAT proof, got stats=%+v verified=%v",
			res65.Stats, res65.CertificateVerified)
	}
}

func TestVerifyDRATProofRATExtensionAndTamperedProofRejection(t *testing.T) {
	numVars, phpClauses := buildPigeonholeCNF(5, 4)
	res, err := SolveCDCL2WL(numVars, phpClauses)
	if err != nil || res.Satisfiable {
		t.Fatalf("unexpected PHP_4^5 solve result: err=%v sat=%v", err, res.Satisfiable)
	}

	// 1. Tamper A: Truncate terminal empty clause `0` -> MUST REJECT!
	truncated := append([]DRATStep(nil), res.DRATProof[:len(res.DRATProof)-1]...)
	if ok, err := VerifyDRATProof(phpClauses, truncated); ok || err == nil {
		t.Fatal("VerifyDRATProof MUST reject proof missing terminal empty clause `0`")
	}

	// 2. Tamper B: Replace learned steps with premature empty clause `0` -> MUST REJECT!
	prematureEmpty := []DRATStep{{IsDelete: false, Literals: nil}}
	if ok, err := VerifyDRATProof(phpClauses, prematureEmpty); ok || err == nil {
		t.Fatal("VerifyDRATProof MUST reject ungrounded empty clause `0` on PHP_4^5")
	}

	// 3. Tamper C: Corrupt the first learned clause with a non-implied unit literal `{1}` -> MUST REJECT!
	corrupted := make([]DRATStep, len(res.DRATProof))
	copy(corrupted, res.DRATProof)
	corrupted[0] = DRATStep{IsDelete: false, Literals: []int{1}}
	if ok, err := VerifyDRATProof(phpClauses, corrupted); ok || err == nil {
		t.Fatal("VerifyDRATProof MUST reject proof containing non-RUP/non-RAT unit assertion {1}")
	}

	// 4. Tamper D: Delete all original clauses before deriving empty clause -> MUST REJECT!
	var bogusDelete []DRATStep
	for _, cl := range phpClauses {
		bogusDelete = append(bogusDelete, DRATStep{IsDelete: true, Literals: cl})
	}
	bogusDelete = append(bogusDelete, DRATStep{IsDelete: false, Literals: nil})
	if ok, err := VerifyDRATProof(phpClauses, bogusDelete); ok || err == nil {
		t.Fatal("VerifyDRATProof MUST reject proof that deletes original axioms to derive `0`")
	}

	// 5. Genuine RAT (non-RUP) addition check:
	// Formula over {1, 2}: (1 v 2), (-1 v 2), (1 v -2), (-1 v -2).
	// Introduce fresh extension variable 3 via blocked/RAT clause (3 v 1):
	// Not RUP (3 is fresh), but RAT on pivot 3 because NO active clause contains -3!
	baseClauses := [][]int{
		{1, 2},
		{-1, 2},
		{1, -2},
		{-1, -2},
	}
	ratProof := []DRATStep{
		{IsDelete: false, Literals: []int{3, 1}}, // Pure RAT step (pivot = 3, zero clauses have -3)
		{IsDelete: false, Literals: []int{2}},    // RUP from (1 v 2) & (-1 v 2)
		{IsDelete: false, Literals: []int{-2}},   // RUP from (1 v -2) & (-1 v -2)
		{IsDelete: false, Literals: nil},         // Empty clause `0` RUP from {2} & {-2}
	}
	if ok, err := VerifyDRATProof(baseClauses, ratProof); !ok || err != nil {
		t.Fatalf("expected valid RAT+RUP proof to verify cleanly, got ok=%v err=%v", ok, err)
	}
}

func BenchmarkSolveCDCL2WLPigeonholePHP54(b *testing.B) {
	numVars, phpClauses := buildPigeonholeCNF(5, 4)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := SolveCDCL2WL(numVars, phpClauses)
		if err != nil || res.Satisfiable || !res.CertificateVerified {
			b.Fatalf("SolveCDCL2WL failed in benchmark: err=%v", err)
		}
	}
}
