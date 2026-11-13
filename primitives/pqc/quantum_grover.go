// Origin: github.com/ericsonweah/rawgo/primitives/quantum (Grover Key-Search Simulation & NIST Post-Quantum Security Level Estimator)
package pqc

import "math"

// GroverKeySearchAudit reports simulated Grover amplitude amplification and NIST post-quantum security margin.
type GroverKeySearchAudit struct {
	SimulatedQubits       int     `json:"simulated_qubits"`
	TargetKeyIndex        int     `json:"target_key_index"`
	OracleQueries         int     `json:"oracle_queries"`
	SuccessProbability    float64 `json:"success_probability"`
	ClassicalKeyBits      int     `json:"classical_key_bits"`
	EffectiveGroverBits   float64 `json:"effective_grover_bits"`
	MeetsNISTCategory3    bool    `json:"meets_nist_category_3"`
}

// AuditGroverResistance simulates Grover's amplitude amplification on a reduced N-qubit key register
// and evaluates the effective post-quantum security level of a symmetric/KEM key of classicalKeyBits.
func AuditGroverResistance(simulatedQubits, targetKeyIndex, classicalKeyBits int) GroverKeySearchAudit {
	if simulatedQubits < 2 {
		simulatedQubits = 5
	}
	dim := 1 << simulatedQubits
	if targetKeyIndex < 0 || targetKeyIndex >= dim {
		targetKeyIndex = 0
	}
	amps := make([]float64, dim)
	invSqrtN := 1.0 / math.Sqrt(float64(dim))
	for i := range amps {
		amps[i] = invSqrtN
	}
	iters := int(math.Floor((math.Pi / 4.0) * math.Sqrt(float64(dim))))
	if iters < 1 {
		iters = 1
	}
	for it := 0; it < iters; it++ {
		amps[targetKeyIndex] = -amps[targetKeyIndex]
		var sum float64
		for _, a := range amps {
			sum += a
		}
		mean := sum / float64(dim)
		for i := range amps {
			amps[i] = 2.0*mean - amps[i]
		}
	}
	prob := amps[targetKeyIndex] * amps[targetKeyIndex]
	effectiveBits := float64(classicalKeyBits) / 2.0

	return GroverKeySearchAudit{
		SimulatedQubits:     simulatedQubits,
		TargetKeyIndex:      targetKeyIndex,
		OracleQueries:       iters,
		SuccessProbability:  prob,
		ClassicalKeyBits:    classicalKeyBits,
		EffectiveGroverBits: effectiveBits,
		MeetsNISTCategory3:  effectiveBits >= 128.0,
	}
}
