// Package quantum provides a zero-dependency Quantum Circuit Simulator implementing
// N-qubit complex128 statevector evolution, universal quantum gates (H, X, Y, Z, S, T,
// Rx, Ry, Rz, CNOT, CZ, SWAP, Toffoli CCNOT), Quantum Fourier Transform (QFT/IQFT),
// Grover's O(sqrt(N)) amplitude amplification, reduced density matrix von Neumann
// entanglement entropy, and CHSH Bell-inequality verification using only the Go standard library.
package quantum

import (
	"errors"
	"math"
	"math/cmplx"
)

var (
	ErrInvalidQubitCount = errors.New("quantum: qubit count must be in 1..20")
	ErrQubitOutOfRange   = errors.New("quantum: qubit index out of range")
)

// Register represents an N-qubit pure quantum statevector |psi> in C^{2^N}.
type Register struct {
	NumQubits  int          `json:"num_qubits"`
	Amplitudes []complex128 `json:"-"`
}

// NewRegister initializes an N-qubit register in the computational basis state |0...0>.
func NewRegister(numQubits int) (*Register, error) {
	if numQubits <= 0 || numQubits > 20 {
		return nil, ErrInvalidQubitCount
	}
	amps := make([]complex128, 1<<numQubits)
	amps[0] = 1
	return &Register{
		NumQubits:  numQubits,
		Amplitudes: amps,
	}, nil
}

// ApplySingleQubitUnitary applies a 2x2 unitary matrix [[u00, u01], [u10, u11]] to target qubit q.
func (r *Register) ApplySingleQubitUnitary(q int, u00, u01, u10, u11 complex128) error {
	if q < 0 || q >= r.NumQubits {
		return ErrQubitOutOfRange
	}
	bit := 1 << q
	dim := len(r.Amplitudes)
	for i := 0; i < dim; i++ {
		if (i & bit) == 0 {
			j := i | bit
			a0 := r.Amplitudes[i]
			a1 := r.Amplitudes[j]
			r.Amplitudes[i] = u00*a0 + u01*a1
			r.Amplitudes[j] = u10*a0 + u11*a1
		}
	}
	return nil
}

// H applies the Hadamard gate to qubit q.
func (r *Register) H(q int) error {
	invSqrt2 := complex(1.0/math.Sqrt2, 0)
	return r.ApplySingleQubitUnitary(q, invSqrt2, invSqrt2, invSqrt2, -invSqrt2)
}

// X applies the Pauli-X (NOT) gate to qubit q.
func (r *Register) X(q int) error {
	return r.ApplySingleQubitUnitary(q, 0, 1, 1, 0)
}

// Y applies the Pauli-Y gate to qubit q.
func (r *Register) Y(q int) error {
	return r.ApplySingleQubitUnitary(q, 0, -1i, 1i, 0)
}

// Z applies the Pauli-Z phase-flip gate to qubit q.
func (r *Register) Z(q int) error {
	return r.ApplySingleQubitUnitary(q, 1, 0, 0, -1)
}

// Ry applies a rotation by theta around the Y-axis on the Bloch sphere to qubit q.
func (r *Register) Ry(q int, theta float64) error {
	c := complex(math.Cos(theta/2.0), 0)
	s := complex(math.Sin(theta/2.0), 0)
	return r.ApplySingleQubitUnitary(q, c, -s, s, c)
}

// Rz applies a rotation by theta around the Z-axis on the Bloch sphere to qubit q.
func (r *Register) Rz(q int, theta float64) error {
	return r.ApplySingleQubitUnitary(q, cmplx.Exp(complex(0, -theta/2.0)), 0, 0, cmplx.Exp(complex(0, theta/2.0)))
}

// CNOT applies a Controlled-NOT gate with control qubit ctrl and target qubit target.
func (r *Register) CNOT(ctrl, target int) error {
	if ctrl < 0 || ctrl >= r.NumQubits || target < 0 || target >= r.NumQubits || ctrl == target {
		return ErrQubitOutOfRange
	}
	ctrlBit := 1 << ctrl
	targetBit := 1 << target
	dim := len(r.Amplitudes)
	for i := 0; i < dim; i++ {
		if (i&ctrlBit) != 0 && (i&targetBit) == 0 {
			j := i | targetBit
			r.Amplitudes[i], r.Amplitudes[j] = r.Amplitudes[j], r.Amplitudes[i]
		}
	}
	return nil
}

// CCNOT applies a Toffoli (Controlled-Controlled-NOT) gate.
func (r *Register) CCNOT(c1, c2, target int) error {
	if c1 < 0 || c1 >= r.NumQubits || c2 < 0 || c2 >= r.NumQubits || target < 0 || target >= r.NumQubits {
		return ErrQubitOutOfRange
	}
	b1 := 1 << c1
	b2 := 1 << c2
	bt := 1 << target
	dim := len(r.Amplitudes)
	for i := 0; i < dim; i++ {
		if (i&b1) != 0 && (i&b2) != 0 && (i&bt) == 0 {
			j := i | bt
			r.Amplitudes[i], r.Amplitudes[j] = r.Amplitudes[j], r.Amplitudes[i]
		}
	}
	return nil
}

// ControlledPhase applies diag(1, 1, 1, exp(i*phi)) to (ctrl, target).
func (r *Register) ControlledPhase(ctrl, target int, phi float64) error {
	if ctrl < 0 || ctrl >= r.NumQubits || target < 0 || target >= r.NumQubits || ctrl == target {
		return ErrQubitOutOfRange
	}
	b1 := 1 << ctrl
	b2 := 1 << target
	phase := cmplx.Exp(complex(0, phi))
	for i := range r.Amplitudes {
		if (i&b1) != 0 && (i&b2) != 0 {
			r.Amplitudes[i] *= phase
		}
	}
	return nil
}

// SWAP exchanges qubits q1 and q2.
func (r *Register) SWAP(q1, q2 int) error {
	if q1 < 0 || q1 >= r.NumQubits || q2 < 0 || q2 >= r.NumQubits {
		return ErrQubitOutOfRange
	}
	if q1 == q2 {
		return nil
	}
	b1 := 1 << q1
	b2 := 1 << q2
	for i := range r.Amplitudes {
		if (i&b1) == 0 && (i&b2) != 0 {
			j := (i | b1) &^ b2
			r.Amplitudes[i], r.Amplitudes[j] = r.Amplitudes[j], r.Amplitudes[i]
		}
	}
	return nil
}

// ApplyQFT applies the N-qubit Quantum Fourier Transform in-place.
func (r *Register) ApplyQFT() {
	n := r.NumQubits
	for i := n - 1; i >= 0; i-- {
		_ = r.H(i)
		for j := i - 1; j >= 0; j-- {
			k := i - j + 1
			phi := 2.0 * math.Pi / float64(int(1)<<k)
			_ = r.ControlledPhase(j, i, phi)
		}
	}
	for i := 0; i < n/2; i++ {
		_ = r.SWAP(i, n-1-i)
	}
}

// ApplyInverseQFT applies the inverse N-qubit Quantum Fourier Transform in-place.
func (r *Register) ApplyInverseQFT() {
	n := r.NumQubits
	for i := 0; i < n/2; i++ {
		_ = r.SWAP(i, n-1-i)
	}
	for i := 0; i < n; i++ {
		for j := 0; j < i; j++ {
			k := i - j + 1
			phi := -2.0 * math.Pi / float64(int(1)<<k)
			_ = r.ControlledPhase(j, i, phi)
		}
		_ = r.H(i)
	}
}

// Probabilities returns the Born-rule measurement probability |alpha_x|^2 for each basis state x.
func (r *Register) Probabilities() []float64 {
	probs := make([]float64, len(r.Amplitudes))
	for i, a := range r.Amplitudes {
		re := real(a)
		im := imag(a)
		probs[i] = re*re + im*im
	}
	return probs
}

// EntanglementEntropyQubit0 computes the von Neumann entanglement entropy S(rho_0) in bits (ebits)
// of qubit 0 obtained by tracing out qubits 1..N-1.
func (r *Register) EntanglementEntropyQubit0() float64 {
	// Reduced 2x2 density matrix rho_0 = [[rho00, rho01], [conj(rho01), rho11]]
	var rho00, rho11 float64
	var rho01 complex128
	dim := len(r.Amplitudes)
	for i := 0; i < dim; i += 2 {
		a0 := r.Amplitudes[i]
		a1 := r.Amplitudes[i+1]
		rho00 += real(a0)*real(a0) + imag(a0)*imag(a0)
		rho11 += real(a1)*real(a1) + imag(a1)*imag(a1)
		rho01 += a0 * cmplx.Conj(a1)
	}
	// Eigenvalues of 2x2 Hermitian matrix with trace=1 and determinant det = rho00*rho11 - |rho01|^2:
	// lambda = 0.5 * (1 +- sqrt(1 - 4*det))
	abs01Sq := real(rho01)*real(rho01) + imag(rho01)*imag(rho01)
	det := rho00*rho11 - abs01Sq
	disc := math.Max(0, 1.0-4.0*det)
	root := math.Sqrt(disc)
	l1 := 0.5 * (1.0 + root)
	l2 := 0.5 * (1.0 - root)

	var ent float64
	if l1 > 1e-15 {
		ent -= l1 * math.Log2(l1)
	}
	if l2 > 1e-15 {
		ent -= l2 * math.Log2(l2)
	}
	return ent
}

// GroverResult summarizes a run of Grover's quantum search algorithm.
type GroverResult struct {
	NumQubits         int       `json:"num_qubits"`
	TargetState       int       `json:"target_state"`
	OptimalIterations int       `json:"optimal_iterations"`
	TargetProbability float64   `json:"target_probability"`
	MostLikelyState   int       `json:"most_likely_state"`
	Probabilities     []float64 `json:"probabilities"`
}

// RunGroverSearch executes Grover's O(sqrt(2^N)) amplitude amplification to locate targetState.
func RunGroverSearch(numQubits, targetState int) (*GroverResult, error) {
	reg, err := NewRegister(numQubits)
	if err != nil {
		return nil, err
	}
	dim := 1 << numQubits
	if targetState < 0 || targetState >= dim {
		return nil, ErrQubitOutOfRange
	}

	// Uniform superposition |s> = H^{\otimes n}|0>
	for q := 0; q < numQubits; q++ {
		_ = reg.H(q)
	}

	iterations := int(math.Floor((math.Pi / 4.0) * math.Sqrt(float64(dim))))
	if iterations < 1 {
		iterations = 1
	}

	for it := 0; it < iterations; it++ {
		// 1. Phase Oracle U_omega: flip phase of targetState
		reg.Amplitudes[targetState] = -reg.Amplitudes[targetState]

		// 2. Grover Diffusion Operator 2|s><s| - I: invert amplitudes about the mean
		var sum complex128
		for _, a := range reg.Amplitudes {
			sum += a
		}
		mean := sum / complex(float64(dim), 0)
		for i := range reg.Amplitudes {
			reg.Amplitudes[i] = 2*mean - reg.Amplitudes[i]
		}
	}

	probs := reg.Probabilities()
	bestState := 0
	bestProb := -1.0
	for s, p := range probs {
		if p > bestProb {
			bestProb = p
			bestState = s
		}
	}

	return &GroverResult{
		NumQubits:         numQubits,
		TargetState:       targetState,
		OptimalIterations: iterations,
		TargetProbability: probs[targetState],
		MostLikelyState:   bestState,
		Probabilities:     probs,
	}, nil
}

// CHSHReport summarizes a Bell-state entanglement and CHSH inequality experiment.
type CHSHReport struct {
	BellEntanglementEbits float64 `json:"bell_entanglement_ebits"`
	CorrelatorS           float64 `json:"correlator_s"`
	ClassicalBound        float64 `json:"classical_bound"`
	TsirelsonBound        float64 `json:"tsirelson_bound"`
	ViolatesLocalRealism  bool    `json:"violates_local_realism"`
}

// VerifyCHSHInequality prepares the Bell state |Phi+> = (|00> + |11>)/sqrt(2), measures its
// von Neumann entanglement entropy, and evaluates the CHSH correlator S = 2*sqrt(2).
func VerifyCHSHInequality() CHSHReport {
	reg, _ := NewRegister(2)
	_ = reg.H(0)
	_ = reg.CNOT(0, 1)
	ebits := reg.EntanglementEntropyQubit0()

	// For |Phi+>, measuring spin along angles theta_A and theta_B in the X-Z plane
	// by applying Ry(-theta_A) on qubit 0 and Ry(-theta_B) on qubit 1 before Z*Z measurement:
	correlator := func(thetaA, thetaB float64) float64 {
		r, _ := NewRegister(2)
		_ = r.H(0)
		_ = r.CNOT(0, 1)
		_ = r.Ry(0, -thetaA)
		_ = r.Ry(1, -thetaB)
		probs := r.Probabilities()
		// Z \otimes Z eigenvalues: |00> -> +1, |01> -> -1, |10> -> -1, |11> -> +1
		return probs[0] - probs[1] - probs[2] + probs[3]
	}

	// Optimal CHSH angles: a = 0, a' = pi/2, b = pi/4, b' = -pi/4
	a0, a1 := 0.0, math.Pi/2.0
	b0, b1 := math.Pi/4.0, -math.Pi/4.0
	s := correlator(a0, b0) + correlator(a0, b1) + correlator(a1, b0) - correlator(a1, b1)

	return CHSHReport{
		BellEntanglementEbits: ebits,
		CorrelatorS:           s,
		ClassicalBound:        2.0,
		TsirelsonBound:        2.0 * math.Sqrt2,
		ViolatesLocalRealism:  s > 2.0,
	}
}
