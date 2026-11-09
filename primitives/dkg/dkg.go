package dkg

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
)

var (
	// ErrInvalidThreshold is returned when t < 1 or t > n.
	ErrInvalidThreshold = errors.New("dkg: invalid threshold parameters (require 1 <= t <= n)")
	// ErrInvalidShareCommitment is returned when a Feldman VSS share fails commitment verification.
	ErrInvalidShareCommitment = errors.New("dkg: share failed Feldman VSS homomorphic commitment verification")
	// ErrInsufficientSigners is returned when fewer than t signers participate.
	ErrInsufficientSigners = errors.New("dkg: fewer than threshold t signers provided")
)

// GroupParams defines a prime-order Schnorr subgroup of Z_p^* where p = 2q + 1 (safe prime)
// and g is a generator of the prime-order subgroup G_q of order q.
type GroupParams struct {
	P *big.Int
	Q *big.Int
	G *big.Int
}

// DefaultSafePrimeGroup returns a verified safe-prime Schnorr subgroup (p = 2q + 1, g = 4 mod p)
// where both p and q are prime and g generates the order-q quadratic residue subgroup.
func DefaultSafePrimeGroup() GroupParams {
	// Start at q == 5 (mod 6) so 2q + 1 is never divisible by 2 or 3:
	// 170141183460469231731687303715884105757: let's adjust mod 6 to 5 and step by 6.
	qSafe, _ := new(big.Int).SetString("170141183460469231731687303715884105161", 10)
	rem := new(big.Int).Mod(qSafe, big.NewInt(6)).Int64()
	if rem != 5 {
		qSafe.Add(qSafe, big.NewInt((5-rem+6)%6))
	}
	pSafe := new(big.Int).Mul(qSafe, big.NewInt(2))
	pSafe.Add(pSafe, big.NewInt(1))
	for !qSafe.ProbablyPrime(15) || !pSafe.ProbablyPrime(15) {
		qSafe.Add(qSafe, big.NewInt(6))
		pSafe.Mul(qSafe, big.NewInt(2))
		pSafe.Add(pSafe, big.NewInt(1))
	}
	// Since p = 2q + 1, g = 4 = 2^2 mod p has exact prime order q in Z_p^*!
	return GroupParams{
		P: pSafe,
		Q: qSafe,
		G: big.NewInt(4),
	}
}

// Share represents a participant's secret share (Index i >= 1, Value s_i in Z_q).
type Share struct {
	Index int      `json:"index"`
	Value *big.Int `json:"value"`
}

// FeldmanDealing contains the dealer's public polynomial commitments C_k = g^{a_k} mod p
// and the private shares distributed to each of the n participants.
type FeldmanDealing struct {
	Secret      *big.Int   `json:"-"`
	Commitments []*big.Int `json:"commitments"`
	Shares      []Share    `json:"shares"`
}

func randomScalar(q *big.Int) (*big.Int, error) {
	max := new(big.Int).Sub(q, big.NewInt(1))
	r, err := rand.Int(rand.Reader, max)
	if err != nil {
		return nil, err
	}
	return r.Add(r, big.NewInt(1)), nil
}

// DealFeldmanVSS deals a secret (or random secret if secret == nil) into n verifiable shares
// with reconstruction threshold t (1 <= t <= n) using Feldman's homomorphic commitments.
func DealFeldmanVSS(params GroupParams, secret *big.Int, t, n int) (*FeldmanDealing, error) {
	if t < 1 || t > n {
		return nil, ErrInvalidThreshold
	}
	coeffs := make([]*big.Int, t)
	if secret != nil {
		coeffs[0] = new(big.Int).Mod(secret, params.Q)
	} else {
		s, err := randomScalar(params.Q)
		if err != nil {
			return nil, err
		}
		coeffs[0] = s
	}
	for k := 1; k < t; k++ {
		c, err := randomScalar(params.Q)
		if err != nil {
			return nil, err
		}
		coeffs[k] = c
	}

	commitments := make([]*big.Int, t)
	for k := 0; k < t; k++ {
		commitments[k] = new(big.Int).Exp(params.G, coeffs[k], params.P)
	}

	shares := make([]Share, n)
	for i := 1; i <= n; i++ {
		x := big.NewInt(int64(i))
		// Evaluate f(x) = sum_{k=0}^{t-1} coeffs[k] * x^k mod q via Horner's method
		val := big.NewInt(0)
		for k := t - 1; k >= 0; k-- {
			val.Mul(val, x)
			val.Add(val, coeffs[k])
			val.Mod(val, params.Q)
		}
		shares[i-1] = Share{Index: i, Value: val}
	}

	return &FeldmanDealing{
		Secret:      coeffs[0],
		Commitments: commitments,
		Shares:      shares,
	}, nil
}

// VerifyFeldmanShare checks the Feldman VSS verification equation:
// g^{s_i} == prod_{k=0}^{t-1} (C_k)^{i^k} (mod p).
func VerifyFeldmanShare(params GroupParams, commitments []*big.Int, share Share) bool {
	if share.Index <= 0 || share.Value == nil || len(commitments) == 0 {
		return false
	}
	lhs := new(big.Int).Exp(params.G, share.Value, params.P)

	rhs := big.NewInt(1)
	iBig := big.NewInt(int64(share.Index))
	iPow := big.NewInt(1) // i^0 = 1
	for k, c := range commitments {
		if k > 0 {
			iPow.Mul(iPow, iBig)
			iPow.Mod(iPow, params.Q)
		}
		term := new(big.Int).Exp(c, iPow, params.P)
		rhs.Mul(rhs, term)
		rhs.Mod(rhs, params.P)
	}
	return lhs.Cmp(rhs) == 0
}

// DKGParticipantShare holds a participant's combined secret share S_i and public verification share Y_i = g^{S_i} mod p.
type DKGParticipantShare struct {
	Index       int      `json:"index"`
	SecretShare *big.Int `json:"secret_share"`
	PublicShare *big.Int `json:"public_share"`
}

// DKGResult contains the output of a dealerless Joint-Feldman DKG ceremony.
type DKGResult struct {
	Threshold         int                   `json:"threshold"`
	NumParticipants   int                   `json:"num_participants"`
	QualifiedDealers  []int                 `json:"qualified_dealers"`
	DisqualifiedNodes []int                 `json:"disqualified_nodes"`
	JointPublicKey    *big.Int              `json:"joint_public_key"`
	JointCommitments  []*big.Int            `json:"joint_commitments"`
	ParticipantShares []DKGParticipantShare `json:"participant_shares"`
}

// RunJointFeldmanDKG executes an n-party dealerless Joint-Feldman Distributed Key Generation
// ceremony with threshold t. Any dealer index present in corruptDealers injects a corrupted
// share and is automatically detected via VerifyFeldmanShare complaints and disqualified.
func RunJointFeldmanDKG(params GroupParams, t, n int, corruptDealers map[int]bool) (*DKGResult, error) {
	if t < 1 || t > n {
		return nil, ErrInvalidThreshold
	}
	dealings := make([]*FeldmanDealing, n)
	for j := 0; j < n; j++ {
		d, err := DealFeldmanVSS(params, nil, t, n)
		if err != nil {
			return nil, err
		}
		if corruptDealers[j+1] {
			// Byzantine dealer corrupts share for participant 1
			d.Shares[0].Value = new(big.Int).Add(d.Shares[0].Value, big.NewInt(1))
			d.Shares[0].Value.Mod(d.Shares[0].Value, params.Q)
		}
		dealings[j] = d
	}

	var qualified []int
	var disqualified []int
	for j := 0; j < n; j++ {
		validDealer := true
		for i := 0; i < n; i++ {
			if !VerifyFeldmanShare(params, dealings[j].Commitments, dealings[j].Shares[i]) {
				validDealer = false
				break
			}
		}
		if validDealer {
			qualified = append(qualified, j+1)
		} else {
			disqualified = append(disqualified, j+1)
		}
	}
	if len(qualified) < t {
		return nil, errors.New("dkg: fewer than t honest dealers qualified in Joint-Feldman DKG")
	}

	// Combine commitments C_k = prod_{j in Qual} C_{j,k} mod p
	jointCommits := make([]*big.Int, t)
	for k := 0; k < t; k++ {
		prod := big.NewInt(1)
		for _, dealerID := range qualified {
			prod.Mul(prod, dealings[dealerID-1].Commitments[k])
			prod.Mod(prod, params.P)
		}
		jointCommits[k] = prod
	}

	// Combine each participant's private share S_i = sum_{j in Qual} s_{j -> i} mod q
	partShares := make([]DKGParticipantShare, n)
	for i := 0; i < n; i++ {
		sumShare := big.NewInt(0)
		for _, dealerID := range qualified {
			sumShare.Add(sumShare, dealings[dealerID-1].Shares[i].Value)
			sumShare.Mod(sumShare, params.Q)
		}
		pubShare := new(big.Int).Exp(params.G, sumShare, params.P)
		partShares[i] = DKGParticipantShare{
			Index:       i + 1,
			SecretShare: sumShare,
			PublicShare: pubShare,
		}
	}

	return &DKGResult{
		Threshold:         t,
		NumParticipants:   n,
		QualifiedDealers:  qualified,
		DisqualifiedNodes: disqualified,
		JointPublicKey:    jointCommits[0],
		JointCommitments:  jointCommits,
		ParticipantShares: partShares,
	}, nil
}

// LagrangeCoefficient computes the Lagrange basis coefficient at x = 0:
// lambda_i = prod_{j in subset, j != i} (j / (j - i)) mod q.
func LagrangeCoefficient(participantID int, subsetIDs []int, q *big.Int) *big.Int {
	num := big.NewInt(1)
	den := big.NewInt(1)
	iBig := big.NewInt(int64(participantID))

	for _, j := range subsetIDs {
		if j == participantID {
			continue
		}
		jBig := big.NewInt(int64(j))
		num.Mul(num, jBig)
		num.Mod(num, q)

		diff := new(big.Int).Sub(jBig, iBig)
		diff.Mod(diff, q)
		den.Mul(den, diff)
		den.Mod(den, q)
	}
	denInv := new(big.Int).ModInverse(den, q)
	res := new(big.Int).Mul(num, denInv)
	return res.Mod(res, q)
}

// ReconstructSecretLagrange reconstructs f(0) mod q from any subset of >= t shares.
func ReconstructSecretLagrange(params GroupParams, shares []Share) *big.Int {
	ids := make([]int, len(shares))
	for idx, s := range shares {
		ids[idx] = s.Index
	}
	secret := big.NewInt(0)
	for _, s := range shares {
		lam := LagrangeCoefficient(s.Index, ids, params.Q)
		term := new(big.Int).Mul(lam, s.Value)
		secret.Add(secret, term)
		secret.Mod(secret, params.Q)
	}
	return secret
}

// ReconstructPublicKeyInExponent reconstructs the joint public key Y = prod_{i in S} Y_i^{lambda_i} mod p
// purely in the exponent without ever reconstructing the secret key.
func ReconstructPublicKeyInExponent(params GroupParams, shares []DKGParticipantShare) *big.Int {
	ids := make([]int, len(shares))
	for idx, s := range shares {
		ids[idx] = s.Index
	}
	y := big.NewInt(1)
	for _, s := range shares {
		lam := LagrangeCoefficient(s.Index, ids, params.Q)
		term := new(big.Int).Exp(s.PublicShare, lam, params.P)
		y.Mul(y, term)
		y.Mod(y, params.P)
	}
	return y
}

// SchnorrSignature represents a standard Schnorr signature (R = g^k mod p, S = k + e*x mod q).
type SchnorrSignature struct {
	R *big.Int `json:"r"`
	S *big.Int `json:"s"`
	E *big.Int `json:"e"`
}

func hashSchnorrChallenge(q, r, pubKey *big.Int, msg []byte) *big.Int {
	h := sha256.New()
	h.Write([]byte(fmt.Sprintf("%s|%s|", r.String(), pubKey.String())))
	h.Write(msg)
	sum := h.Sum(nil)
	e := new(big.Int).SetBytes(sum)
	return e.Mod(e, q)
}

// ThresholdSignSchnorr produces a t-of-n threshold Schnorr signature over msg using
// the provided subset of >= t DKGParticipantShares without ever reconstructing the private key.
func ThresholdSignSchnorr(params GroupParams, jointPubKey *big.Int, t int, signers []DKGParticipantShare, msg []byte) (SchnorrSignature, error) {
	if len(signers) < t {
		return SchnorrSignature{}, ErrInsufficientSigners
	}
	active := signers[:t]
	ids := make([]int, t)
	nonces := make([]*big.Int, t)
	rCommit := big.NewInt(1)

	for idx, s := range active {
		ids[idx] = s.Index
		k, err := randomScalar(params.Q)
		if err != nil {
			return SchnorrSignature{}, err
		}
		nonces[idx] = k
	}

	// Aggregate nonce commitment R = prod_{i in S} (g^{k_i})^{lambda_i} mod p
	for idx, s := range active {
		lam := LagrangeCoefficient(s.Index, ids, params.Q)
		ri := new(big.Int).Exp(params.G, nonces[idx], params.P)
		term := new(big.Int).Exp(ri, lam, params.P)
		rCommit.Mul(rCommit, term)
		rCommit.Mod(rCommit, params.P)
	}

	e := hashSchnorrChallenge(params.Q, rCommit, jointPubKey, msg)

	// Each participant computes partial signature sigma_i = k_i + e * S_i mod q
	// Combiner aggregates S = sum_{i in S} lambda_i * sigma_i mod q
	sTotal := big.NewInt(0)
	for idx, s := range active {
		sigmaI := new(big.Int).Mul(e, s.SecretShare)
		sigmaI.Add(sigmaI, nonces[idx])
		sigmaI.Mod(sigmaI, params.Q)

		lam := LagrangeCoefficient(s.Index, ids, params.Q)
		weighted := new(big.Int).Mul(lam, sigmaI)
		sTotal.Add(sTotal, weighted)
		sTotal.Mod(sTotal, params.Q)
	}

	return SchnorrSignature{
		R: rCommit,
		S: sTotal,
		E: e,
	}, nil
}

// VerifySchnorrSignature verifies a threshold (or single-party) Schnorr signature against
// the public key Y using the standard Schnorr verification equation g^S == R * Y^e (mod p).
func VerifySchnorrSignature(params GroupParams, pubKey *big.Int, msg []byte, sig SchnorrSignature) bool {
	if pubKey == nil || sig.R == nil || sig.S == nil {
		return false
	}
	e := hashSchnorrChallenge(params.Q, sig.R, pubKey, msg)
	lhs := new(big.Int).Exp(params.G, sig.S, params.P)
	ye := new(big.Int).Exp(pubKey, e, params.P)
	rhs := new(big.Int).Mul(sig.R, ye)
	rhs.Mod(rhs, params.P)
	return lhs.Cmp(rhs) == 0
}
