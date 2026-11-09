package zkp

import "testing"

func TestR1CSCircuitQAPDivisibilityAndSuccinctProof(t *testing.T) {
	// Prove knowledge of secret x such that x^3 + x + 5 == out (for x = 3, out = 35)
	// Wire 0: 1
	// Wire 1 (public): out = 35
	// Wire 2 (secret): x = 3
	// Wire 3 (secret): sym1 = x * x = 9
	// Wire 4 (secret): y = sym1 * x = 27
	circ := NewCircuit()
	wOut := circ.AllocPublic() // 1
	wX := circ.AllocSecret()   // 2
	wSym1 := circ.AllocSecret() // 3
	wY := circ.AllocSecret()    // 4

	// Constraint 1: x * x = sym1
	circ.AddConstraint(map[int]uint64{wX: 1}, map[int]uint64{wX: 1}, map[int]uint64{wSym1: 1})
	// Constraint 2: sym1 * x = y
	circ.AddConstraint(map[int]uint64{wSym1: 1}, map[int]uint64{wX: 1}, map[int]uint64{wY: 1})
	// Constraint 3: (y + x + 5*1) * 1 = out
	circ.AddConstraint(map[int]uint64{wY: 1, wX: 1, 0: 5}, map[int]uint64{0: 1}, map[int]uint64{wOut: 1})

	validWitness := []uint64{1, 35, 3, 9, 27}
	proof, err := circ.Prove(validWitness)
	if err != nil {
		t.Fatalf("Prove valid witness failed: %v", err)
	}
	if err := circ.Verify(proof); err != nil {
		t.Fatalf("Verify valid proof failed: %v", err)
	}

	// Tampering with the proof evaluation must fail verification
	tampered := proof
	tampered.ATau = FieldAdd(tampered.ATau, 1)
	if err := circ.Verify(tampered); err != ErrInvalidProof {
		t.Fatalf("expected ErrInvalidProof on tampered QAP evaluation, got %v", err)
	}

	// Invalid witness (x = 4 != 3 for out = 35) must be rejected by Prove
	invalidWitness := []uint64{1, 35, 4, 16, 64}
	if _, err := circ.Prove(invalidWitness); err != ErrWitnessUnsatisfied {
		t.Fatalf("expected ErrWitnessUnsatisfied on false witness, got %v", err)
	}
}
