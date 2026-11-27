package mpc

import "testing"

func TestBeaverTripleSecretSharedArithmeticAndYaoGarbledCircuit(t *testing.T) {
	// 1. Evaluate f(x, y, z) = (x * y) + 5*z across 4 distrusting MPC parties
	// where x = 420, y = 130, z = 100 -> 420*130 + 500 = 54600 + 500 = 55100
	numParties := 4
	xShares, err := ShareSecret(420, numParties)
	if err != nil {
		t.Fatalf("ShareSecret(420) failed: %v", err)
	}
	yShares, err := ShareSecret(130, numParties)
	if err != nil {
		t.Fatalf("ShareSecret(130) failed: %v", err)
	}
	zShares, err := ShareSecret(100, numParties)
	if err != nil {
		t.Fatalf("ShareSecret(100) failed: %v", err)
	}

	triple, err := GenerateBeaverTriple(numParties)
	if err != nil {
		t.Fatalf("GenerateBeaverTriple failed: %v", err)
	}
	xyShares, err := MultiplyWithBeaverTriple(xShares, yShares, triple)
	if err != nil {
		t.Fatalf("MultiplyWithBeaverTriple failed: %v", err)
	}
	fiveZShares := ScalarMulShares(zShares, 5)
	finalShares, err := AddShares(xyShares, fiveZShares)
	if err != nil {
		t.Fatalf("AddShares failed: %v", err)
	}
	if got := ReconstructSecret(finalShares); got != 55100 {
		t.Fatalf("expected MPC polynomial evaluation 55100, got %d", got)
	}

	// 2. Test Point-and-Permute Yao Garbled Circuit for a 1-Bit Full Adder:
	// Inputs: wire 0 = A, wire 1 = B, wire 2 = Cin
	// wire 3 = A XOR B
	// wire 4 = (A XOR B) XOR Cin  [Sum output]
	// wire 5 = A AND B
	// wire 6 = (A XOR B) AND Cin
	// wire 7 = wire 5 OR wire 6   [CarryOut output]
	gc := NewGarbledCircuit(8, []int{4, 7})
	gc.AddGate(GateXOR, 0, 1, 3)
	gc.AddGate(GateXOR, 3, 2, 4)
	gc.AddGate(GateAND, 0, 1, 5)
	gc.AddGate(GateAND, 3, 2, 6)
	gc.AddGate(GateOR, 5, 6, 7)

	pkg, labels, err := gc.Garble()
	if err != nil {
		t.Fatalf("Garble failed: %v", err)
	}

	// Exhaustively verify all 8 truth-table combinations (A, B, Cin) in {0,1}^3
	for a := uint8(0); a <= 1; a++ {
		for b := uint8(0); b <= 1; b++ {
			for cin := uint8(0); cin <= 1; cin++ {
				inLabels := map[int][16]byte{
					0: labels[0][a],
					1: labels[1][b],
					2: labels[2][cin],
				}
				outs, err := EvaluateGarbled(pkg, inLabels)
				if err != nil {
					t.Fatalf("EvaluateGarbled(%d,%d,%d) failed: %v", a, b, cin, err)
				}
				expectedSum := a ^ b ^ cin
				expectedCout := (a & b) | ((a ^ b) & cin)
				if outs[4] != expectedSum || outs[7] != expectedCout {
					t.Fatalf("FullAdder(%d,%d,%d) mismatch: got sum=%d cout=%d, expected sum=%d cout=%d",
						a, b, cin, outs[4], outs[7], expectedSum, expectedCout)
				}
			}
		}
	}
}
