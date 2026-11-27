package zkp

import (
	"errors"
	"math/big"
	"testing"
)

func TestMersenne127FieldMultilinearAndLFKNSumcheck(t *testing.T) {
	p := Mersenne127Modulus()
	// Verify M_127 is prime and has bit length 127
	if p.BitLen() != 127 || !p.ProbablyPrime(32) {
		t.Fatalf("expected 127-bit Mersenne prime, got bitlen=%d", p.BitLen())
	}

	// Test large field elements near 2^127 - 1
	a := new(big.Int).Sub(p, big.NewInt(17))
	b := new(big.Int).Sub(p, big.NewInt(29))
	prod := F127Mul(a, b) // (-17)*(-29) == 493 mod p
	if !F127Equal(prod, big.NewInt(493)) {
		t.Fatalf("expected (-17)*(-29) == 493 mod M_127, got %s", prod.String())
	}
	invA := F127Inv(a)
	if !F127Equal(F127Mul(a, invA), big.NewInt(1)) {
		t.Fatalf("expected a * a^-1 == 1 mod M_127")
	}

	// Verify Multilinear Extension agrees on {0,1}^3 and matches explicit ~eq expansion at random point
	table := []*big.Int{
		F127FromInt64(11), F127FromInt64(23), F127FromInt64(37), F127FromInt64(41),
		F127FromInt64(53), F127FromInt64(67), F127FromInt64(79), F127FromInt64(97),
	}
	for idx := 0; idx < 8; idx++ {
		pt := []*big.Int{
			F127FromInt64(int64((idx >> 2) & 1)),
			F127FromInt64(int64((idx >> 1) & 1)),
			F127FromInt64(int64(idx & 1)),
		}
		got, err := EvalMultilinear(table, pt)
		if err != nil || !F127Equal(got, table[idx]) {
			t.Fatalf("EvalMultilinear hypercube mismatch at %d: got %v want %v err=%v", idx, got, table[idx], err)
		}
	}
	offCube := []*big.Int{
		new(big.Int).Lsh(big.NewInt(7), 90),
		new(big.Int).Lsh(big.NewInt(13), 85),
		F127FromInt64(-42),
	}
	gotMLE, err := EvalMultilinear(table, offCube)
	if err != nil {
		t.Fatalf("EvalMultilinear off-cube failed: %v", err)
	}
	explicitSum := new(big.Int)
	for idx := 0; idx < 8; idx++ {
		bVec := []*big.Int{
			F127FromInt64(int64((idx >> 2) & 1)),
			F127FromInt64(int64((idx >> 1) & 1)),
			F127FromInt64(int64(idx & 1)),
		}
		explicitSum = F127Add(explicitSum, F127Mul(table[idx], EqMultilinear(offCube, bVec)))
	}
	if !F127Equal(gotMLE, explicitSum) {
		t.Fatalf("EvalMultilinear mismatch vs ~eq sum: got %s want %s", gotMLE, explicitSum)
	}

	// Prove & Verify LFKN Sumcheck on a cubic product of 3 multilinear polynomials over {0,1}^4
	f1 := make([]*big.Int, 16)
	f2 := make([]*big.Int, 16)
	f3 := make([]*big.Int, 16)
	expectedHyperSum := new(big.Int)
	for i := 0; i < 16; i++ {
		f1[i] = F127FromInt64(int64(3*i + 5))
		f2[i] = F127FromInt64(int64(7*i*i + 2))
		f3[i] = new(big.Int).Add(new(big.Int).Lsh(big.NewInt(int64(i+1)), 70), big.NewInt(19))
		expectedHyperSum = F127Add(expectedHyperSum, F127Mul(f1[i], F127Mul(f2[i], f3[i])))
	}
	oracle, err := NewProductMultilinearSumcheck(f1, f2, f3)
	if err != nil {
		t.Fatalf("NewProductMultilinearSumcheck: %v", err)
	}
	scProof, err := ProveSumcheck("cubic-mle-sumcheck", oracle)
	if err != nil {
		t.Fatalf("ProveSumcheck failed: %v", err)
	}
	if !F127Equal(scProof.ClaimedSum, expectedHyperSum) {
		t.Fatalf("unexpected ClaimedSum: got %s want %s", scProof.ClaimedSum, expectedHyperSum)
	}
	if err := VerifySumcheck("cubic-mle-sumcheck", scProof, oracle.Eval); err != nil {
		t.Fatalf("VerifySumcheck failed on valid proof: %v", err)
	}

	// Forged ClaimedSum must fail verification
	forgedSum := *scProof
	forgedSum.ClaimedSum = F127Add(scProof.ClaimedSum, big.NewInt(1))
	if err := VerifySumcheck("cubic-mle-sumcheck", &forgedSum, oracle.Eval); !errors.Is(err, ErrInvalidSumcheckProof) {
		t.Fatalf("expected ErrInvalidSumcheckProof on forged ClaimedSum, got %v", err)
	}

	// Tampered round polynomial (preserving g_0(0)+g_0(1) by adding +1 to c_1 and -1 to c_2: 0 at X=0, 0 at X=1!) must STILL fail!
	tamperedRound := *scProof
	tamperedPolys := make([][]*big.Int, len(scProof.RoundPolys))
	copy(tamperedPolys, scProof.RoundPolys)
	r0 := append([]*big.Int(nil), scProof.RoundPolys[0]...)
	r0[1] = F127Add(r0[1], big.NewInt(1))
	r0[2] = F127Sub(r0[2], big.NewInt(1))
	tamperedPolys[0] = r0
	tamperedRound.RoundPolys = tamperedPolys
	if err := VerifySumcheck("cubic-mle-sumcheck", &tamperedRound, oracle.Eval); !errors.Is(err, ErrInvalidSumcheckProof) {
		t.Fatalf("expected ErrInvalidSumcheckProof on cleverly tampered round polynomial, got %v", err)
	}
}

func TestGKRLayeredCircuitZeroTrustedSetupAndSoundness(t *testing.T) {
	// Construct a 3-layer arithmetic circuit with 8 inputs (InputBits = 3):
	//   Layer 0 (4 gates):
	//     g0 = in[0] + in[1]
	//     g1 = in[2] * in[3]
	//     g2 = in[4] + in[5]
	//     g3 = in[6] * in[7]
	//   Layer 1 (2 gates):
	//     h0 = g0 * g1
	//     h1 = g2 * g2 + ... let's do h1 = g2 + g3
	//   Layer 2 (2 output gates):
	//     out0 = h0 + h1
	//     out1 = h0 * h1
	circ, err := NewLayeredCircuit(3)
	if err != nil {
		t.Fatalf("NewLayeredCircuit: %v", err)
	}
	if err := circ.AddLayer([]GKRGate{
		{Op: GKRAdd, Left: 0, Right: 1},
		{Op: GKRMul, Left: 2, Right: 3},
		{Op: GKRAdd, Left: 4, Right: 5},
		{Op: GKRMul, Left: 6, Right: 7},
	}); err != nil {
		t.Fatalf("AddLayer 0: %v", err)
	}
	if err := circ.AddLayer([]GKRGate{
		{Op: GKRMul, Left: 0, Right: 1},
		{Op: GKRAdd, Left: 2, Right: 3},
	}); err != nil {
		t.Fatalf("AddLayer 1: %v", err)
	}
	if err := circ.AddLayer([]GKRGate{
		{Op: GKRAdd, Left: 0, Right: 1},
		{Op: GKRMul, Left: 0, Right: 1},
	}); err != nil {
		t.Fatalf("AddLayer 2: %v", err)
	}

	inputs := []*big.Int{
		F127FromInt64(10),
		F127FromInt64(25), // g0 = 35
		F127FromInt64(6),
		F127FromInt64(7), // g1 = 42  => h0 = 35*42 = 1470
		F127FromInt64(100),
		F127FromInt64(23), // g2 = 123
		F127FromInt64(9),
		F127FromInt64(11), // g3 = 99  => h1 = 123+99 = 222
	}
	// Expected outputs: out0 = 1470 + 222 = 1692; out1 = 1470 * 222 = 326340
	_, outputs, err := circ.Evaluate(inputs)
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if !F127Equal(outputs[0], F127FromInt64(1692)) || !F127Equal(outputs[1], F127FromInt64(326340)) {
		t.Fatalf("unexpected circuit outputs: [%s, %s]", outputs[0], outputs[1])
	}

	proof, err := ProveGKR(circ, inputs)
	if err != nil {
		t.Fatalf("ProveGKR failed: %v", err)
	}
	if err := VerifyGKR(circ, inputs, outputs, proof); err != nil {
		t.Fatalf("VerifyGKR failed on honest proof: %v", err)
	}

	// 1. Reject forged output claims
	forgedOut := []*big.Int{F127Add(outputs[0], big.NewInt(1)), outputs[1]}
	if err := VerifyGKR(circ, inputs, forgedOut, proof); !errors.Is(err, ErrInvalidGKRProof) {
		t.Fatalf("expected ErrInvalidGKRProof on forged output claim, got %v", err)
	}

	// 2. Reject tampered middle-layer sumcheck round polynomial (both sum-violating and sum-preserving!)
	tamperedProof := *proof
	tamperedLayers := append([]GKRLayerProof(nil), proof.LayerProofs...)
	lp1 := tamperedLayers[1]
	lp1Polys := append([][]*big.Int(nil), lp1.RoundPolys...)
	badPoly := append([]*big.Int(nil), lp1Polys[0]...)
	badPoly[1] = F127Add(badPoly[1], big.NewInt(1))
	badPoly[2] = F127Sub(badPoly[2], big.NewInt(1)) // preserves g(0) + g(1) while forging higher-degree evaluation!
	lp1Polys[0] = badPoly
	lp1.RoundPolys = lp1Polys
	tamperedLayers[1] = lp1
	tamperedProof.LayerProofs = tamperedLayers
	if err := VerifyGKR(circ, inputs, outputs, &tamperedProof); !errors.Is(err, ErrInvalidGKRProof) {
		t.Fatalf("expected ErrInvalidGKRProof on sum-preserving tampered GKR round polynomial, got %v", err)
	}

	// 3. Reject tampered line-restriction polynomial
	tamperedLine := *proof
	tamperedLineLayers := append([]GKRLayerProof(nil), proof.LayerProofs...)
	lp0 := tamperedLineLayers[0]
	badLine := append([]*big.Int(nil), lp0.LineRestriction...)
	badLine[0] = F127Add(badLine[0], big.NewInt(1))
	lp0.LineRestriction = badLine
	tamperedLineLayers[0] = lp0
	tamperedLine.LayerProofs = tamperedLineLayers
	if err := VerifyGKR(circ, inputs, outputs, &tamperedLine); !errors.Is(err, ErrInvalidGKRProof) {
		t.Fatalf("expected ErrInvalidGKRProof on tampered line restriction, got %v", err)
	}
}

func TestPedersenCommitmentsRangeProofsAndConfidentialSolvency(t *testing.T) {
	if err := VerifyGeneratorsIndependent(); err != nil {
		t.Fatalf("VerifyGeneratorsIndependent failed: %v", err)
	}

	// 1. Homomorphic Pedersen identities: C(v1, r1) + C(v2, r2) == C(v1+v2, r1+r2) and Sub
	v1, r1 := big.NewInt(125_000_00), big.NewInt(987654321)
	v2, r2 := big.NewInt(75_500_00), big.NewInt(123456789)
	c1, err := PedersenCommit(v1, r1)
	if err != nil {
		t.Fatalf("PedersenCommit c1: %v", err)
	}
	c2, err := PedersenCommit(v2, r2)
	if err != nil {
		t.Fatalf("PedersenCommit c2: %v", err)
	}
	cSum, err := PedersenAdd(c1, c2)
	if err != nil {
		t.Fatalf("PedersenAdd: %v", err)
	}
	if !PedersenVerifyOpening(cSum, new(big.Int).Add(v1, v2), new(big.Int).Add(r1, r2)) {
		t.Fatalf("homomorphic PedersenAdd opening failed")
	}
	cDiff, err := PedersenSub(c1, c2)
	if err != nil {
		t.Fatalf("PedersenSub: %v", err)
	}
	if !PedersenVerifyOpening(cDiff, new(big.Int).Sub(v1, v2), new(big.Int).Sub(r1, r2)) {
		t.Fatalf("homomorphic PedersenSub opening failed")
	}

	// 2. 64-bit Range Proof: valid max uint64 (2^64 - 1), valid 0, reject negative < 0, reject overflow >= 2^64
	maxU64 := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 64), big.NewInt(1))
	rpMax, err := ProveRange(maxU64, big.NewInt(424242), 64)
	if err != nil {
		t.Fatalf("ProveRange(2^64-1) failed: %v", err)
	}
	if err := VerifyRange(rpMax.Commitment, 64, rpMax); err != nil {
		t.Fatalf("VerifyRange(2^64-1) failed: %v", err)
	}

	rpZero, err := ProveRange(big.NewInt(0), big.NewInt(77777), 16)
	if err != nil {
		t.Fatalf("ProveRange(0) failed: %v", err)
	}
	if err := VerifyRange(rpZero.Commitment, 16, rpZero); err != nil {
		t.Fatalf("VerifyRange(0) failed: %v", err)
	}

	// Negative secret (-5) and negative mod N (N - 5) must be rejected!
	if _, err := ProveRange(big.NewInt(-5), big.NewInt(111), 64); !errors.Is(err, ErrRangeOutOfBounds) {
		t.Fatalf("expected ErrRangeOutOfBounds on negative value -5, got %v", err)
	}
	negModN := new(big.Int).Sub(PedersenOrderN(), big.NewInt(5))
	if _, err := ProveRange(negModN, big.NewInt(111), 64); !errors.Is(err, ErrRangeOutOfBounds) {
		t.Fatalf("expected ErrRangeOutOfBounds on negative mod N value, got %v", err)
	}
	// Forging verification by substituting a commitment to -5 mod N against a valid range proof must fail!
	negComm, _ := PedersenCommit(big.NewInt(-5), big.NewInt(111))
	if err := VerifyRange(negComm, 64, rpMax); !errors.Is(err, ErrInvalidRangeProof) {
		t.Fatalf("expected ErrInvalidRangeProof on negative commitment, got %v", err)
	}

	// Overflow value 2^16 on 16-bit range must be rejected!
	if _, err := ProveRange(big.NewInt(1<<16), big.NewInt(222), 16); !errors.Is(err, ErrRangeOutOfBounds) {
		t.Fatalf("expected ErrRangeOutOfBounds on overflow 2^16, got %v", err)
	}

	// Tampering with a Sigma OR-proof scalar must fail VerifyRange
	tamperedRP := *rpZero
	tamperedBits := append([]BitORProof(nil), rpZero.Bits...)
	tamperedBits[0].S0 = new(big.Int).Add(tamperedBits[0].S0, big.NewInt(1))
	tamperedRP.Bits = tamperedBits
	if err := VerifyRange(rpZero.Commitment, 16, &tamperedRP); !errors.Is(err, ErrInvalidRangeProof) {
		t.Fatalf("expected ErrInvalidRangeProof on tampered OR-proof scalar, got %v", err)
	}

	// 3. Confidential Proof-of-Reserves / Solvency with Customer Merkle Inclusion Verification
	// Assets: 500_000 + 350_000 = 850_000 minor units
	// Liabilities: 200_000 + 310_000 + 190_000 = 700_000 minor units
	// Delta = 150_000 >= MinBufferMinor (100_000) => Surplus above buffer = 50_000 >= 0!
	assets := []int64{500_000, 350_000}
	liabilities := []int64{200_000, 310_000, 190_000}
	solvProof, openings, err := ProveConfidentialSolvency(assets, liabilities, 100_000, 32)
	if err != nil {
		t.Fatalf("ProveConfidentialSolvency failed: %v", err)
	}
	if err := VerifyConfidentialSolvency(solvProof); err != nil {
		t.Fatalf("VerifyConfidentialSolvency failed on solvent reserve: %v", err)
	}
	if len(openings) != len(liabilities) {
		t.Fatalf("expected %d customer openings, got %d", len(liabilities), len(openings))
	}
	for idx, op := range openings {
		if err := VerifyCustomerLiabilityInclusion(solvProof.LiabilityMerkleRoot, op); err != nil {
			t.Fatalf("customer %d VerifyCustomerLiabilityInclusion failed: %v", idx, err)
		}
		// Tampering with customer balance in opening must fail commitment opening check
		badOp := op
		badOp.BalanceMinor++
		if err := VerifyCustomerLiabilityInclusion(solvProof.LiabilityMerkleRoot, badOp); !errors.Is(err, ErrInvalidLiabilityLeaf) {
			t.Fatalf("expected ErrInvalidLiabilityLeaf on wrong balance opening, got %v", err)
		}
	}

	// Under-buffered / insolvent reserves (MinBufferMinor = 200_000 > Delta = 150_000) must fail!
	if _, _, err := ProveConfidentialSolvency(assets, liabilities, 200_000, 32); !errors.Is(err, ErrInsolventReserves) {
		t.Fatalf("expected ErrInsolventReserves when Delta < MinBufferMinor, got %v", err)
	}

	// Negative liability injection attempt must fail!
	if _, _, err := ProveConfidentialSolvency([]int64{100}, []int64{200, -150}, 0, 32); !errors.Is(err, ErrRangeOutOfBounds) {
		t.Fatalf("expected ErrRangeOutOfBounds on negative liability injection, got %v", err)
	}

	// Raising MinBufferMinor inside an existing proof without updating SurplusCommitment must fail VerifyConfidentialSolvency!
	forgedSolv := *solvProof
	forgedSolv.MinBufferMinor = 100_001
	if err := VerifyConfidentialSolvency(&forgedSolv); !errors.Is(err, ErrInvalidSolvencyProof) {
		t.Fatalf("expected ErrInvalidSolvencyProof on forged MinBufferMinor, got %v", err)
	}
}

func BenchmarkGKRLayeredAndConfidentialSolvency(b *testing.B) {
	circ, _ := NewLayeredCircuit(3)
	_ = circ.AddLayer([]GKRGate{
		{Op: GKRAdd, Left: 0, Right: 1},
		{Op: GKRMul, Left: 2, Right: 3},
		{Op: GKRAdd, Left: 4, Right: 5},
		{Op: GKRMul, Left: 6, Right: 7},
	})
	_ = circ.AddLayer([]GKRGate{
		{Op: GKRMul, Left: 0, Right: 1},
		{Op: GKRAdd, Left: 2, Right: 3},
	})
	_ = circ.AddLayer([]GKRGate{
		{Op: GKRAdd, Left: 0, Right: 1},
		{Op: GKRMul, Left: 0, Right: 1},
	})
	inputs := []*big.Int{
		F127FromInt64(10), F127FromInt64(25), F127FromInt64(6), F127FromInt64(7),
		F127FromInt64(100), F127FromInt64(23), F127FromInt64(9), F127FromInt64(11),
	}
	assets := []int64{500_000, 350_000}
	liabs := []int64{200_000, 310_000}

	// Warm up P-256 generator table once before timing loop
	_ = VerifyGeneratorsIndependent()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		gkrProof, err := ProveGKR(circ, inputs)
		if err != nil {
			b.Fatal(err)
		}
		if err := VerifyGKR(circ, inputs, gkrProof.Outputs, gkrProof); err != nil {
			b.Fatal(err)
		}
		solvProof, openings, err := ProveConfidentialSolvency(assets, liabs, 50_000, 32)
		if err != nil {
			b.Fatal(err)
		}
		if err := VerifyConfidentialSolvency(solvProof); err != nil {
			b.Fatal(err)
		}
		if err := VerifyCustomerLiabilityInclusion(solvProof.LiabilityMerkleRoot, openings[0]); err != nil {
			b.Fatal(err)
		}
	}
}
