package vault

import "errors"

// Origin: RawGo Vault R1CS Policy Attestation Verifier (synchronized with primitives/zkp).
// Maintains standalone independence of primitives/vault while allowing Vault secret leases
// to require a verified QAP divisibility attestation before unsealing sensitive credentials.

const zkpFieldPrime uint64 = 2147483647

var ErrZKPAttestationFailed = errors.New("vault: R1CS/QAP zero-knowledge attestation failed")

// QAPAttestation carries evaluated QAP polynomials at challenge point Tau.
type QAPAttestation struct {
	Tau            uint64 `json:"tau"`
	NumConstraints int    `json:"num_constraints"`
	ATau           uint64 `json:"a_tau"`
	BTau           uint64 `json:"b_tau"`
	CTau           uint64 `json:"c_tau"`
	HTau           uint64 `json:"h_tau"`
}

// VerifyQAPAttestation checks that A(tau)*B(tau) - C(tau) == H(tau)*Z(tau) (mod 2^31-1)
// where Z(tau) = prod_{r=1..m} (tau - r).
func VerifyQAPAttestation(att QAPAttestation) error {
	if att.NumConstraints <= 0 {
		return ErrZKPAttestationFailed
	}
	zTau := uint64(1)
	for r := 1; r <= att.NumConstraints; r++ {
		var diff uint64
		t := att.Tau % zkpFieldPrime
		rv := uint64(r) % zkpFieldPrime
		if t >= rv {
			diff = t - rv
		} else {
			diff = zkpFieldPrime - (rv - t)
		}
		zTau = (zTau * diff) % zkpFieldPrime
	}
	ab := ((att.ATau % zkpFieldPrime) * (att.BTau % zkpFieldPrime)) % zkpFieldPrime
	c := att.CTau % zkpFieldPrime
	var lhs uint64
	if ab >= c {
		lhs = ab - c
	} else {
		lhs = zkpFieldPrime - (c - ab)
	}
	rhs := ((att.HTau % zkpFieldPrime) * zTau) % zkpFieldPrime
	if lhs != rhs {
		return ErrZKPAttestationFailed
	}
	return nil
}
