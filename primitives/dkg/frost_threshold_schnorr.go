package dkg

import (
	"bytes"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"sync"
	"sync/atomic"
)

const frostContextString = "FROST-P256-SHA256-v1"

var (
	// ErrFROSTInvalidPoint is returned when an elliptic-curve point is off-curve or at infinity.
	ErrFROSTInvalidPoint = errors.New("dkg/frost: invalid or identity P-256 curve point")
	// ErrFROSTInvalidPoK is returned when a dealer's Schnorr proof-of-knowledge of a_{i,0} fails.
	ErrFROSTInvalidPoK = errors.New("dkg/frost: Schnorr proof-of-knowledge verification failed (rogue-key defense)")
	// ErrFROSTInvalidVSSShare is returned when a Pedersen or Feldman VSS share fails verification.
	ErrFROSTInvalidVSSShare = errors.New("dkg/frost: share failed Pedersen/Feldman VSS commitment verification")
	// ErrFROSTNonceReused is returned when a Round-1 signing nonce pair is used more than once.
	ErrFROSTNonceReused = errors.New("dkg/frost: signing nonces already consumed (single-use enforcement)")
	// ErrFROSTDuplicateSigner is returned when duplicate or invalid signer identifiers appear in a session.
	ErrFROSTDuplicateSigner = errors.New("dkg/frost: duplicate or out-of-range signer identifier")
	// ErrFROSTUnknownSigner is returned when a signer identifier is missing from the group configuration.
	ErrFROSTUnknownSigner = errors.New("dkg/frost: signer identifier not found in group verification shares")
	// ErrFROSTIdentifiableAbort is returned when one or more signers submit invalid Round-2 signature shares.
	ErrFROSTIdentifiableAbort = errors.New("dkg/frost: identifiable abort triggered by invalid signature share(s)")
	// ErrFROSTRefreshThreshold is returned when proactive share refresh is invoked with threshold t < 2.
	ErrFROSTRefreshThreshold = errors.New("dkg/frost: proactive share refresh requires threshold 2 <= t <= n")
)

// FROSTAbortError reports the exact sorted list of cheating signer IDs detected during FROST aggregation.
type FROSTAbortError struct {
	CheaterIDs []int
}

func (e *FROSTAbortError) Error() string {
	return fmt.Sprintf("dkg/frost: identifiable abort; corrupted signature shares from signer IDs %v", e.CheaterIDs)
}

func (e *FROSTAbortError) Unwrap() error {
	return ErrFROSTIdentifiableAbort
}

// ECPoint represents an affine point on NIST P-256 (or the point at infinity when X == nil || Y == nil).
type ECPoint struct {
	X *big.Int `json:"x"`
	Y *big.Int `json:"y"`
}

// IsIdentity reports whether p represents the point at infinity O.
func (p ECPoint) IsIdentity() bool {
	return p.X == nil || p.Y == nil || (p.X.Sign() == 0 && p.Y.Sign() == 0)
}

// IsValidP256 reports whether p is a valid non-identity point on NIST P-256.
func (p ECPoint) IsValidP256() bool {
	if p.IsIdentity() {
		return false
	}
	curve := elliptic.P256()
	params := curve.Params()
	if p.X.Sign() < 0 || p.X.Cmp(params.P) >= 0 || p.Y.Sign() < 0 || p.Y.Cmp(params.P) >= 0 {
		return false
	}
	return curve.IsOnCurve(p.X, p.Y)
}

// Equal reports whether p and other represent the same P-256 group element.
func (p ECPoint) Equal(other ECPoint) bool {
	if p.IsIdentity() && other.IsIdentity() {
		return true
	}
	if p.IsIdentity() || other.IsIdentity() {
		return false
	}
	return p.X.Cmp(other.X) == 0 && p.Y.Cmp(other.Y) == 0
}

// CompressedBytes returns the 33-byte SEC1 compressed encoding of a non-identity P-256 point.
func (p ECPoint) CompressedBytes() ([]byte, error) {
	if !p.IsValidP256() {
		return nil, ErrFROSTInvalidPoint
	}
	var out [33]byte
	out[0] = 0x02 + byte(p.Y.Bit(0))
	p.X.FillBytes(out[1:33])
	return out[:], nil
}

func cloneECPoint(p ECPoint) ECPoint {
	if p.IsIdentity() {
		return ECPoint{}
	}
	return ECPoint{
		X: new(big.Int).Set(p.X),
		Y: new(big.Int).Set(p.Y),
	}
}

func p256Order() *big.Int {
	return elliptic.P256().Params().N
}

func p256ScalarBaseMult(k *big.Int) ECPoint {
	if k == nil {
		return ECPoint{}
	}
	n := p256Order()
	kMod := new(big.Int).Mod(k, n)
	if kMod.Sign() == 0 {
		return ECPoint{}
	}
	var scalar [32]byte
	kMod.FillBytes(scalar[:])
	x, y := elliptic.P256().ScalarBaseMult(scalar[:])
	if x.Sign() == 0 && y.Sign() == 0 {
		return ECPoint{}
	}
	return ECPoint{X: x, Y: y}
}

func p256ScalarMult(pt ECPoint, k *big.Int) ECPoint {
	if pt.IsIdentity() || k == nil {
		return ECPoint{}
	}
	n := p256Order()
	kMod := new(big.Int).Mod(k, n)
	if kMod.Sign() == 0 {
		return ECPoint{}
	}
	var scalar [32]byte
	kMod.FillBytes(scalar[:])
	x, y := elliptic.P256().ScalarMult(pt.X, pt.Y, scalar[:])
	if x.Sign() == 0 && y.Sign() == 0 {
		return ECPoint{}
	}
	return ECPoint{X: x, Y: y}
}

func p256Add(a, b ECPoint) ECPoint {
	if a.IsIdentity() {
		return cloneECPoint(b)
	}
	if b.IsIdentity() {
		return cloneECPoint(a)
	}
	curve := elliptic.P256()
	fieldP := curve.Params().P
	if a.X.Cmp(b.X) == 0 {
		sumY := new(big.Int).Add(a.Y, b.Y)
		if sumY.Cmp(fieldP) == 0 {
			return ECPoint{}
		}
		if a.Y.Cmp(b.Y) == 0 {
			x, y := curve.Double(a.X, a.Y)
			if x.Sign() == 0 && y.Sign() == 0 {
				return ECPoint{}
			}
			return ECPoint{X: x, Y: y}
		}
	}
	x, y := curve.Add(a.X, a.Y, b.X, b.Y)
	if x.Sign() == 0 && y.Sign() == 0 {
		return ECPoint{}
	}
	return ECPoint{X: x, Y: y}
}

var (
	pedersenGenOnce sync.Once
	pedersenGenH    ECPoint
)

// FROSTPedersenGeneratorH returns a deterministic nothing-up-my-sleeve secondary generator H on NIST P-256
// derived via SHA-256 try-and-increment hash-to-curve so nobody knows log_G(H).
// Computed lazily via sync.Once to guarantee inert package import.
func FROSTPedersenGeneratorH() ECPoint {
	pedersenGenOnce.Do(func() {
		curve := elliptic.P256()
		params := curve.Params()
		p := params.P
		three := big.NewInt(3)

		for ctr := uint32(0); ; ctr++ {
			h := sha256.New()
			h.Write([]byte(frostContextString + "/pedersen-generator-H:"))
			var cBuf [4]byte
			binary.BigEndian.PutUint32(cBuf[:], ctr)
			h.Write(cBuf[:])
			x := new(big.Int).SetBytes(h.Sum(nil))
			x.Mod(x, p)
			if x.Sign() == 0 {
				continue
			}

			// y^2 = x^3 - 3x + B (mod p)
			rhs := new(big.Int).Exp(x, three, p)
			threeX := new(big.Int).Mul(three, x)
			rhs.Sub(rhs, threeX)
			rhs.Add(rhs, params.B)
			rhs.Mod(rhs, p)

			y := new(big.Int).ModSqrt(rhs, p)
			if y == nil {
				continue
			}
			// Canonical even Y coordinate
			if y.Bit(0) == 1 {
				y.Sub(p, y)
			}
			pt := ECPoint{X: x, Y: y}
			if pt.IsValidP256() {
				pedersenGenH = pt
				return
			}
		}
	})
	return cloneECPoint(pedersenGenH)
}

// frostHashToScalar maps arbitrary domain-separated bytes uniformly into Z_n via 512-bit wide reduction
// (bias < 2^-256, matching RFC 9591 expand_message_xmd wide-reduction security).
func frostHashToScalar(domainTag string, chunks ...[]byte) *big.Int {
	var wide [64]byte
	for blk := byte(0); blk < 2; blk++ {
		h := sha256.New()
		h.Write([]byte(frostContextString))
		h.Write([]byte(domainTag))
		h.Write([]byte{blk})
		for _, c := range chunks {
			h.Write(c)
		}
		copy(wide[int(blk)*32:(int(blk)+1)*32], h.Sum(nil))
	}
	v := new(big.Int).SetBytes(wide[:])
	return v.Mod(v, p256Order())
}

func frostRandomNonZeroScalar() (*big.Int, error) {
	return randomScalar(p256Order())
}

func encodeUint32BE(v int) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(v))
	return b[:]
}

// FROSTSchnorrPoK is a non-interactive Schnorr proof of knowledge of a dealer's secret constant term a_{i,0}.
type FROSTSchnorrPoK struct {
	R  ECPoint  `json:"r"`
	Mu *big.Int `json:"mu"`
}

// NewFROSTSchnorrPoK constructs C_{i,0} = a0 * G and a Fiat-Shamir Schnorr proof-of-knowledge (R_i, mu_i)
// bound to participantID and frostContextString, preventing rogue-key cancellation attacks.
func NewFROSTSchnorrPoK(participantID int, a0 *big.Int) (ECPoint, FROSTSchnorrPoK, error) {
	if participantID <= 0 || a0 == nil {
		return ECPoint{}, FROSTSchnorrPoK{}, ErrFROSTInvalidPoK
	}
	n := p256Order()
	a0Mod := new(big.Int).Mod(a0, n)
	if a0Mod.Sign() == 0 {
		return ECPoint{}, FROSTSchnorrPoK{}, ErrFROSTInvalidPoK
	}
	c0 := p256ScalarBaseMult(a0Mod)
	k, err := frostRandomNonZeroScalar()
	if err != nil {
		return ECPoint{}, FROSTSchnorrPoK{}, err
	}
	rPt := p256ScalarBaseMult(k)
	c0Bytes, err := c0.CompressedBytes()
	if err != nil {
		return ECPoint{}, FROSTSchnorrPoK{}, err
	}
	rBytes, err := rPt.CompressedBytes()
	if err != nil {
		return ECPoint{}, FROSTSchnorrPoK{}, err
	}
	chal := frostHashToScalar("dkg", encodeUint32BE(participantID), c0Bytes, rBytes)
	mu := new(big.Int).Mul(a0Mod, chal)
	mu.Add(mu, k)
	mu.Mod(mu, n)
	return c0, FROSTSchnorrPoK{R: rPt, Mu: mu}, nil
}

// VerifyFROSTSchnorrPoK verifies that pok proves knowledge of the discrete logarithm of c0 for participantID:
// mu * G == R + H_dkg(participantID, C_{i,0}, R) * C_{i,0}.
func VerifyFROSTSchnorrPoK(participantID int, c0 ECPoint, pok FROSTSchnorrPoK) bool {
	if participantID <= 0 || !c0.IsValidP256() || !pok.R.IsValidP256() || pok.Mu == nil {
		return false
	}
	n := p256Order()
	if pok.Mu.Sign() < 0 || pok.Mu.Cmp(n) >= 0 {
		return false
	}
	c0Bytes, err := c0.CompressedBytes()
	if err != nil {
		return false
	}
	rBytes, err := pok.R.CompressedBytes()
	if err != nil {
		return false
	}
	chal := frostHashToScalar("dkg", encodeUint32BE(participantID), c0Bytes, rBytes)
	lhs := p256ScalarBaseMult(pok.Mu)
	rhs := p256Add(pok.R, p256ScalarMult(c0, chal))
	return lhs.Equal(rhs)
}

// FROSTKeyGenRound1Package holds participant i's broadcast commitments and Schnorr rogue-key PoK.
type FROSTKeyGenRound1Package struct {
	ParticipantID       int             `json:"participant_id"`
	FeldmanCommitments  []ECPoint       `json:"feldman_commitments"`
	PedersenCommitments []ECPoint       `json:"pedersen_commitments"`
	ProofOfKnowledge    FROSTSchnorrPoK `json:"proof_of_knowledge"`
}

// FROSTKeyGenSecretShare holds the secret evaluation f_j(i) and Pedersen blinding evaluation g_j(i)
// sent privately from dealer FromID to recipient ToID.
type FROSTKeyGenSecretShare struct {
	FromID       int      `json:"from_id"`
	ToID         int      `json:"to_id"`
	SecretEval   *big.Int `json:"secret_eval"`
	BlindingEval *big.Int `json:"blinding_eval"`
}

// FROSTSignerKeyShare holds an individual custodian's private signing share s_i and verification share Y_i = s_i * G.
type FROSTSignerKeyShare struct {
	ID                int      `json:"id"`
	SecretShare       *big.Int `json:"-"`
	BlindingShare     *big.Int `json:"-"`
	VerificationShare ECPoint  `json:"verification_share"`
}

// FROSTGroupPublic holds the public parameters of a (t, n) FROST threshold group needed by verifiers and coordinators.
type FROSTGroupPublic struct {
	Threshold          int             `json:"threshold"`
	NumParticipants    int             `json:"num_participants"`
	GroupPublicKey     ECPoint         `json:"group_public_key"`
	VerificationShares map[int]ECPoint `json:"verification_shares"`
	FeldmanCommitments []ECPoint       `json:"feldman_commitments"`
}

// FROSTKeyGenOutput bundles the public group configuration, each custodian's secret key share, and Round-1 transcripts.
type FROSTKeyGenOutput struct {
	GroupPublic    *FROSTGroupPublic          `json:"group_public"`
	SignerShares   []FROSTSignerKeyShare      `json:"signer_shares"`
	Round1Packages []FROSTKeyGenRound1Package `json:"round1_packages"`
}

func evalPolyModN(coeffs []*big.Int, x int64, n *big.Int) *big.Int {
	xBig := big.NewInt(x)
	acc := big.NewInt(0)
	for k := len(coeffs) - 1; k >= 0; k-- {
		acc.Mul(acc, xBig)
		acc.Add(acc, coeffs[k])
		acc.Mod(acc, n)
	}
	return acc
}

// evalCommitmentPolyP256 evaluates sum_{k=0}^{len-1} (i^k mod n) * C_k on P-256.
func evalCommitmentPolyP256(commitments []ECPoint, idx int) ECPoint {
	n := p256Order()
	iBig := big.NewInt(int64(idx))
	iPow := big.NewInt(1)
	acc := ECPoint{}
	for k, c := range commitments {
		if k > 0 {
			iPow.Mul(iPow, iBig)
			iPow.Mod(iPow, n)
		}
		if c.IsIdentity() {
			continue
		}
		acc = p256Add(acc, p256ScalarMult(c, iPow))
	}
	return acc
}

// VerifyFROSTPedersenFeldmanShare checks both the hiding Pedersen VSS commitment equation
// (s_{j->i}*G + b_{j->i}*H == sum_{k=0}^{t-1} i^k P_{j,k}) and the public Feldman VSS equation
// (s_{j->i}*G == sum_{k=0}^{t-1} i^k C_{j,k}).
func VerifyFROSTPedersenFeldmanShare(pkg FROSTKeyGenRound1Package, share FROSTKeyGenSecretShare) bool {
	if share.FromID != pkg.ParticipantID || share.ToID <= 0 || share.SecretEval == nil || share.BlindingEval == nil {
		return false
	}
	if len(pkg.FeldmanCommitments) == 0 || len(pkg.FeldmanCommitments) != len(pkg.PedersenCommitments) {
		return false
	}
	for k := range pkg.FeldmanCommitments {
		if !pkg.FeldmanCommitments[k].IsValidP256() || !pkg.PedersenCommitments[k].IsValidP256() {
			return false
		}
	}
	hGen := FROSTPedersenGeneratorH()
	sG := p256ScalarBaseMult(share.SecretEval)
	expectedFeldman := evalCommitmentPolyP256(pkg.FeldmanCommitments, share.ToID)
	if !sG.Equal(expectedFeldman) {
		return false
	}
	sGbH := p256Add(sG, p256ScalarMult(hGen, share.BlindingEval))
	expectedPedersen := evalCommitmentPolyP256(pkg.PedersenCommitments, share.ToID)
	return sGbH.Equal(expectedPedersen)
}

// GenerateFROSTDealerArtifacts creates one participant's Round-1 broadcast package (Pedersen + Feldman commitments + Schnorr PoK)
// and Round-2 private sub-shares for all n participants.
func GenerateFROSTDealerArtifacts(participantID, t, n int) (FROSTKeyGenRound1Package, []FROSTKeyGenSecretShare, error) {
	if t < 1 || t > n || participantID < 1 || participantID > n {
		return FROSTKeyGenRound1Package{}, nil, ErrInvalidThreshold
	}
	order := p256Order()
	hGen := FROSTPedersenGeneratorH()

	aCoeffs := make([]*big.Int, t)
	bCoeffs := make([]*big.Int, t)
	feldman := make([]ECPoint, t)
	pedersen := make([]ECPoint, t)

	for k := 0; k < t; k++ {
		ak, err := frostRandomNonZeroScalar()
		if err != nil {
			return FROSTKeyGenRound1Package{}, nil, err
		}
		bk, err := frostRandomNonZeroScalar()
		if err != nil {
			return FROSTKeyGenRound1Package{}, nil, err
		}
		aCoeffs[k] = ak
		bCoeffs[k] = bk
		feldman[k] = p256ScalarBaseMult(ak)
		pedersen[k] = p256Add(feldman[k], p256ScalarMult(hGen, bk))
	}

	c0, pok, err := NewFROSTSchnorrPoK(participantID, aCoeffs[0])
	if err != nil {
		return FROSTKeyGenRound1Package{}, nil, err
	}
	feldman[0] = c0

	shares := make([]FROSTKeyGenSecretShare, n)
	for i := 1; i <= n; i++ {
		shares[i-1] = FROSTKeyGenSecretShare{
			FromID:       participantID,
			ToID:         i,
			SecretEval:   evalPolyModN(aCoeffs, int64(i), order),
			BlindingEval: evalPolyModN(bCoeffs, int64(i), order),
		}
	}

	pkg := FROSTKeyGenRound1Package{
		ParticipantID:       participantID,
		FeldmanCommitments:  feldman,
		PedersenCommitments: pedersen,
		ProofOfKnowledge:    pok,
	}
	return pkg, shares, nil
}

// CombineFROSTKeyGenPackages validates all n participants' Schnorr PoKs and Pedersen+Feldman VSS shares,
// then derives each custodian's private signing share s_i, verification share Y_i, and joint public key Y.
func CombineFROSTKeyGenPackages(t, n int, r1 []FROSTKeyGenRound1Package, dealerShares [][]FROSTKeyGenSecretShare) (*FROSTKeyGenOutput, error) {
	if t < 1 || t > n {
		return nil, ErrInvalidThreshold
	}
	if len(r1) != n || len(dealerShares) != n {
		return nil, errors.New("dkg/frost: incomplete Round-1 or Round-2 dealer packages")
	}

	// Step 1: Verify every participant's Schnorr PoK on C_{j,0} (rogue-key defense) and commitment lengths.
	for j := 0; j < n; j++ {
		pkg := r1[j]
		if pkg.ParticipantID != j+1 || len(pkg.FeldmanCommitments) != t || len(pkg.PedersenCommitments) != t {
			return nil, ErrFROSTInvalidPoK
		}
		if !VerifyFROSTSchnorrPoK(pkg.ParticipantID, pkg.FeldmanCommitments[0], pkg.ProofOfKnowledge) {
			return nil, fmt.Errorf("%w: participant %d", ErrFROSTInvalidPoK, pkg.ParticipantID)
		}
	}

	// Step 2: Verify all n x n Pedersen + Feldman VSS shares.
	for j := 0; j < n; j++ {
		if len(dealerShares[j]) != n {
			return nil, ErrFROSTInvalidVSSShare
		}
		for i := 0; i < n; i++ {
			sh := dealerShares[j][i]
			if sh.ToID != i+1 || !VerifyFROSTPedersenFeldmanShare(r1[j], sh) {
				return nil, fmt.Errorf("%w: dealer %d -> recipient %d", ErrFROSTInvalidVSSShare, j+1, i+1)
			}
		}
	}

	// Step 3: Aggregate joint Feldman commitments C_k = sum_{j=1}^n C_{j,k} and group public key Y = C_0.
	order := p256Order()
	jointFeldman := make([]ECPoint, t)
	for k := 0; k < t; k++ {
		acc := ECPoint{}
		for j := 0; j < n; j++ {
			acc = p256Add(acc, r1[j].FeldmanCommitments[k])
		}
		jointFeldman[k] = acc
	}
	groupPub := jointFeldman[0]
	if !groupPub.IsValidP256() {
		return nil, ErrFROSTInvalidPoint
	}

	// Step 4: Derive each participant's long-term signing share s_i and verification share Y_i = s_i * G.
	signerShares := make([]FROSTSignerKeyShare, n)
	verShares := make(map[int]ECPoint, n)
	for i := 0; i < n; i++ {
		id := i + 1
		sSum := big.NewInt(0)
		bSum := big.NewInt(0)
		for j := 0; j < n; j++ {
			sSum.Add(sSum, dealerShares[j][i].SecretEval)
			sSum.Mod(sSum, order)
			bSum.Add(bSum, dealerShares[j][i].BlindingEval)
			bSum.Mod(bSum, order)
		}
		yi := p256ScalarBaseMult(sSum)
		// Cross-check Y_i against public joint Feldman polynomial evaluation
		expectedYi := evalCommitmentPolyP256(jointFeldman, id)
		if !yi.Equal(expectedYi) {
			return nil, ErrFROSTInvalidVSSShare
		}
		signerShares[i] = FROSTSignerKeyShare{
			ID:                id,
			SecretShare:       sSum,
			BlindingShare:     bSum,
			VerificationShare: yi,
		}
		verShares[id] = yi
	}

	return &FROSTKeyGenOutput{
		GroupPublic: &FROSTGroupPublic{
			Threshold:          t,
			NumParticipants:    n,
			GroupPublicKey:     groupPub,
			VerificationShares: verShares,
			FeldmanCommitments: jointFeldman,
		},
		SignerShares:   signerShares,
		Round1Packages: r1,
	}, nil
}

// RunFROSTKeyGen executes a complete Pedersen + Feldman Verifiable (t, n) Distributed Key Generation
// ceremony over NIST P-256 with Schnorr Proofs-of-Knowledge on every participant's constant term a_{i,0}.
func RunFROSTKeyGen(t, n int) (*FROSTKeyGenOutput, error) {
	if t < 1 || t > n {
		return nil, ErrInvalidThreshold
	}
	r1 := make([]FROSTKeyGenRound1Package, n)
	allShares := make([][]FROSTKeyGenSecretShare, n)
	for j := 0; j < n; j++ {
		pkg, shares, err := GenerateFROSTDealerArtifacts(j+1, t, n)
		if err != nil {
			return nil, err
		}
		r1[j] = pkg
		allShares[j] = shares
	}
	return CombineFROSTKeyGenPackages(t, n, r1, allShares)
}

// FROSTSigningNonces holds a signer's secret single-use hiding/binding nonces (d_i, e_i).
type FROSTSigningNonces struct {
	SignerID int
	d        *big.Int
	e        *big.Int
	PubD     ECPoint
	PubE     ECPoint
	consumed atomic.Bool
}

// FROSTCommitment holds a signer's public Round-1 hiding and binding nonce commitments (D_i, E_i) = (d_i G, e_i G).
type FROSTCommitment struct {
	SignerID int     `json:"signer_id"`
	D        ECPoint `json:"d"`
	E        ECPoint `json:"e"`
}

// FROSTSignatureShare holds a signer's Round-2 partial signature z_i in Z_n.
type FROSTSignatureShare struct {
	SignerID int      `json:"signer_id"`
	Z        *big.Int `json:"z"`
}

// FROSTSignature represents an aggregated RFC 9591 FROST Schnorr signature (R, z) over NIST P-256.
type FROSTSignature struct {
	R ECPoint  `json:"r"`
	Z *big.Int `json:"z"`
}

func frostHedgedNonce(secretShare *big.Int) (*big.Int, error) {
	var rnd [32]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return nil, err
	}
	var skBytes [32]byte
	new(big.Int).Mod(secretShare, p256Order()).FillBytes(skBytes[:])
	for ctr := byte(0); ; ctr++ {
		v := frostHashToScalar("nonce", rnd[:], skBytes[:], []byte{ctr})
		if v.Sign() != 0 {
			return v, nil
		}
	}
}

// FROSTRound1Commit generates RFC 9591 hedged hiding/binding nonces (d_i, e_i) and public commitments (D_i, E_i).
func FROSTRound1Commit(signer FROSTSignerKeyShare) (*FROSTSigningNonces, FROSTCommitment, error) {
	if signer.ID <= 0 || signer.SecretShare == nil {
		return nil, FROSTCommitment{}, ErrFROSTUnknownSigner
	}
	di, err := frostHedgedNonce(signer.SecretShare)
	if err != nil {
		return nil, FROSTCommitment{}, err
	}
	ei, err := frostHedgedNonce(signer.SecretShare)
	if err != nil {
		return nil, FROSTCommitment{}, err
	}
	pubD := p256ScalarBaseMult(di)
	pubE := p256ScalarBaseMult(ei)

	nonces := &FROSTSigningNonces{
		SignerID: signer.ID,
		d:        di,
		e:        ei,
		PubD:     pubD,
		PubE:     pubE,
	}
	comm := FROSTCommitment{
		SignerID: signer.ID,
		D:        pubD,
		E:        pubE,
	}
	return nonces, comm, nil
}

func canonicalizeCommitments(commitments []FROSTCommitment) ([]FROSTCommitment, []byte, []int, error) {
	sorted := make([]FROSTCommitment, len(commitments))
	copy(sorted, commitments)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].SignerID < sorted[j].SignerID
	})

	var buf bytes.Buffer
	ids := make([]int, len(sorted))
	for idx, c := range sorted {
		if c.SignerID <= 0 {
			return nil, nil, nil, ErrFROSTDuplicateSigner
		}
		if idx > 0 && sorted[idx-1].SignerID == c.SignerID {
			return nil, nil, nil, ErrFROSTDuplicateSigner
		}
		dComp, err := c.D.CompressedBytes()
		if err != nil {
			return nil, nil, nil, err
		}
		eComp, err := c.E.CompressedBytes()
		if err != nil {
			return nil, nil, nil, err
		}
		buf.Write(encodeUint32BE(c.SignerID))
		buf.Write(dComp)
		buf.Write(eComp)
		ids[idx] = c.SignerID
	}
	return sorted, buf.Bytes(), ids, nil
}

// computeFROSTSessionValues computes per-signer binding factors rho_i = H_1(i, msg, B),
// group commitment R = sum_{i in S} (D_i + rho_i E_i), and Fiat-Shamir challenge c = H_2(R, Y, msg).
func computeFROSTSessionValues(groupPublicKey ECPoint, msg []byte, commitments []FROSTCommitment) ([]FROSTCommitment, []int, map[int]*big.Int, ECPoint, *big.Int, error) {
	if !groupPublicKey.IsValidP256() {
		return nil, nil, nil, ECPoint{}, nil, ErrFROSTInvalidPoint
	}
	sorted, encB, ids, err := canonicalizeCommitments(commitments)
	if err != nil {
		return nil, nil, nil, ECPoint{}, nil, err
	}

	msgHash := sha256.Sum256(msg)
	rhos := make(map[int]*big.Int, len(sorted))
	rGroup := ECPoint{}
	for _, c := range sorted {
		rho := frostHashToScalar("rho", encodeUint32BE(c.SignerID), msgHash[:], encB)
		rhos[c.SignerID] = rho
		term := p256Add(c.D, p256ScalarMult(c.E, rho))
		rGroup = p256Add(rGroup, term)
	}
	if !rGroup.IsValidP256() {
		return nil, nil, nil, ECPoint{}, nil, ErrFROSTInvalidPoint
	}

	rBytes, err := rGroup.CompressedBytes()
	if err != nil {
		return nil, nil, nil, ECPoint{}, nil, err
	}
	yBytes, err := groupPublicKey.CompressedBytes()
	if err != nil {
		return nil, nil, nil, ECPoint{}, nil, err
	}
	chal := frostHashToScalar("chal", rBytes, yBytes, msg)
	return sorted, ids, rhos, rGroup, chal, nil
}

// FROSTRound2SignShare executes RFC 9591 Round 2 for signer i in S (|S| >= threshold),
// computing z_i = d_i + e_i * rho_i + lambda_i * s_i * c (mod n) and permanently consuming nonces.
func FROSTRound2SignShare(
	signer FROSTSignerKeyShare,
	nonces *FROSTSigningNonces,
	msg []byte,
	commitments []FROSTCommitment,
	groupPublicKey ECPoint,
	threshold int,
) (FROSTSignatureShare, error) {
	if threshold < 1 || len(commitments) < threshold {
		return FROSTSignatureShare{}, ErrInsufficientSigners
	}
	if nonces == nil || nonces.SignerID != signer.ID || signer.SecretShare == nil {
		return FROSTSignatureShare{}, ErrFROSTUnknownSigner
	}
	if !nonces.consumed.CompareAndSwap(false, true) {
		return FROSTSignatureShare{}, ErrFROSTNonceReused
	}

	sorted, ids, rhos, _, chal, err := computeFROSTSessionValues(groupPublicKey, msg, commitments)
	if err != nil {
		return FROSTSignatureShare{}, err
	}

	foundSelf := false
	for _, c := range sorted {
		if c.SignerID == signer.ID {
			if !c.D.Equal(nonces.PubD) || !c.E.Equal(nonces.PubE) {
				return FROSTSignatureShare{}, ErrFROSTInvalidPoint
			}
			foundSelf = true
			break
		}
	}
	if !foundSelf {
		return FROSTSignatureShare{}, ErrFROSTUnknownSigner
	}

	order := p256Order()
	lam := LagrangeCoefficient(signer.ID, ids, order)
	rhoI := rhos[signer.ID]

	// z_i = d_i + e_i * rho_i + lambda_i * s_i * c mod n
	z := new(big.Int).Mul(nonces.e, rhoI)
	z.Add(z, nonces.d)
	z.Mod(z, order)

	keyTerm := new(big.Int).Mul(lam, signer.SecretShare)
	keyTerm.Mod(keyTerm, order)
	keyTerm.Mul(keyTerm, chal)
	keyTerm.Mod(keyTerm, order)

	z.Add(z, keyTerm)
	z.Mod(z, order)

	// Erase secret nonces in memory after computing z_i
	nonces.d.SetInt64(0)
	nonces.e.SetInt64(0)

	return FROSTSignatureShare{
		SignerID: signer.ID,
		Z:        z,
	}, nil
}

// FROSTAggregate verifies every signer's Round-2 signature share via the RFC 9591 identifiable-abort equation
// z_i * G == D_i + rho_i * E_i + (lambda_i * c mod n) * Y_i.
// If any signer submits an invalid share, FROSTAggregate returns (nil, cheaterIDs, *FROSTAbortError).
// Otherwise, it returns the standard Schnorr signature (R, z = sum_{i in S} z_i mod n).
func FROSTAggregate(
	pub *FROSTGroupPublic,
	msg []byte,
	commitments []FROSTCommitment,
	sigShares []FROSTSignatureShare,
) (*FROSTSignature, []int, error) {
	if pub == nil || pub.Threshold < 1 {
		return nil, nil, ErrInvalidThreshold
	}
	if len(commitments) < pub.Threshold || len(sigShares) < pub.Threshold {
		return nil, nil, ErrInsufficientSigners
	}
	if len(commitments) != len(sigShares) {
		return nil, nil, errors.New("dkg/frost: commitments and signature shares count mismatch")
	}

	sortedComms, ids, rhos, rGroup, chal, err := computeFROSTSessionValues(pub.GroupPublicKey, msg, commitments)
	if err != nil {
		return nil, nil, err
	}

	shareMap := make(map[int]*big.Int, len(sigShares))
	for _, sh := range sigShares {
		if _, dup := shareMap[sh.SignerID]; dup {
			return nil, nil, ErrFROSTDuplicateSigner
		}
		shareMap[sh.SignerID] = sh.Z
	}

	order := p256Order()
	var cheaters []int
	zSum := big.NewInt(0)

	for _, comm := range sortedComms {
		id := comm.SignerID
		yi, okY := pub.VerificationShares[id]
		if !okY || !yi.IsValidP256() {
			return nil, nil, fmt.Errorf("%w: signer %d", ErrFROSTUnknownSigner, id)
		}
		zi, okZ := shareMap[id]
		if !okZ || zi == nil || zi.Sign() < 0 || zi.Cmp(order) >= 0 {
			cheaters = append(cheaters, id)
			continue
		}

		// Check z_i * G == D_i + rho_i * E_i + (lambda_i * c mod n) * Y_i
		lhs := p256ScalarBaseMult(zi)
		lam := LagrangeCoefficient(id, ids, order)
		lamChal := new(big.Int).Mul(lam, chal)
		lamChal.Mod(lamChal, order)

		rhs := p256Add(comm.D, p256ScalarMult(comm.E, rhos[id]))
		rhs = p256Add(rhs, p256ScalarMult(yi, lamChal))

		if !lhs.Equal(rhs) {
			cheaters = append(cheaters, id)
			continue
		}

		zSum.Add(zSum, zi)
		zSum.Mod(zSum, order)
	}

	if len(cheaters) > 0 {
		sort.Ints(cheaters)
		return nil, cheaters, &FROSTAbortError{CheaterIDs: cheaters}
	}

	return &FROSTSignature{
		R: rGroup,
		Z: zSum,
	}, nil, nil
}

// FROSTVerify verifies an aggregated FROST Schnorr signature (R, z) against the group public key Y
// in a single elliptic-curve verification equation: z * G == R + H_2(R, Y, msg) * Y.
func FROSTVerify(groupPublicKey ECPoint, msg []byte, sig *FROSTSignature) bool {
	if sig == nil || sig.Z == nil || !groupPublicKey.IsValidP256() || !sig.R.IsValidP256() {
		return false
	}
	order := p256Order()
	if sig.Z.Sign() <= 0 || sig.Z.Cmp(order) >= 0 {
		return false
	}
	rBytes, err := sig.R.CompressedBytes()
	if err != nil {
		return false
	}
	yBytes, err := groupPublicKey.CompressedBytes()
	if err != nil {
		return false
	}
	chal := frostHashToScalar("chal", rBytes, yBytes, msg)

	lhs := p256ScalarBaseMult(sig.Z)
	rhs := p256Add(sig.R, p256ScalarMult(groupPublicKey, chal))
	return lhs.Equal(rhs)
}

// FROSTRefreshShares executes a zero-sum degree-(t-1) Pedersen + Feldman proactive share refresh
// (f_j(0) = 0 for all j in {1..n}), rotating every custodian's secret share s_i -> s'_i and
// verification share Y_i -> Y'_i while keeping the group public key Y 100% unchanged and rendering
// old leaked shares incompatible with refreshed shares.
func FROSTRefreshShares(current *FROSTKeyGenOutput) (*FROSTKeyGenOutput, error) {
	if current == nil || current.GroupPublic == nil {
		return nil, ErrInvalidThreshold
	}
	t := current.GroupPublic.Threshold
	n := current.GroupPublic.NumParticipants
	if t < 2 || t > n || len(current.SignerShares) != n || len(current.GroupPublic.FeldmanCommitments) != t {
		return nil, ErrFROSTRefreshThreshold
	}

	order := p256Order()
	hGen := FROSTPedersenGeneratorH()

	// Each custodian j generates zero-constant-term polynomials delta_j(x) and beta_j(x) with delta_j(0) = 0, beta_j(0) = 0.
	deltaFeldman := make([][]ECPoint, n)
	deltaPedersen := make([][]ECPoint, n)
	subShares := make([][]FROSTKeyGenSecretShare, n)

	for j := 0; j < n; j++ {
		aCoeffs := make([]*big.Int, t)
		bCoeffs := make([]*big.Int, t)
		aCoeffs[0] = big.NewInt(0)
		bCoeffs[0] = big.NewInt(0)

		fComms := make([]ECPoint, t)
		pComms := make([]ECPoint, t)
		fComms[0] = ECPoint{} // Identity point enforces f_j(0) == 0 publicly!
		pComms[0] = ECPoint{}

		for k := 1; k < t; k++ {
			ak, err := frostRandomNonZeroScalar()
			if err != nil {
				return nil, err
			}
			bk, err := frostRandomNonZeroScalar()
			if err != nil {
				return nil, err
			}
			aCoeffs[k] = ak
			bCoeffs[k] = bk
			fComms[k] = p256ScalarBaseMult(ak)
			pComms[k] = p256Add(fComms[k], p256ScalarMult(hGen, bk))
		}
		deltaFeldman[j] = fComms
		deltaPedersen[j] = pComms

		subShares[j] = make([]FROSTKeyGenSecretShare, n)
		for i := 1; i <= n; i++ {
			subShares[j][i-1] = FROSTKeyGenSecretShare{
				FromID:       j + 1,
				ToID:         i,
				SecretEval:   evalPolyModN(aCoeffs, int64(i), order),
				BlindingEval: evalPolyModN(bCoeffs, int64(i), order),
			}
		}
	}

	// Verify all zero-constant commitments and received refresh sub-shares before applying rotation.
	for j := 0; j < n; j++ {
		if !deltaFeldman[j][0].IsIdentity() || !deltaPedersen[j][0].IsIdentity() {
			return nil, ErrFROSTInvalidVSSShare
		}
		for k := 1; k < t; k++ {
			if !deltaFeldman[j][k].IsValidP256() || !deltaPedersen[j][k].IsValidP256() {
				return nil, ErrFROSTInvalidVSSShare
			}
		}
		for i := 0; i < n; i++ {
			sh := subShares[j][i]
			sG := p256ScalarBaseMult(sh.SecretEval)
			if !sG.Equal(evalCommitmentPolyP256(deltaFeldman[j], sh.ToID)) {
				return nil, ErrFROSTInvalidVSSShare
			}
			sGbH := p256Add(sG, p256ScalarMult(hGen, sh.BlindingEval))
			if !sGbH.Equal(evalCommitmentPolyP256(deltaPedersen[j], sh.ToID)) {
				return nil, ErrFROSTInvalidVSSShare
			}
		}
	}

	// Update joint Feldman polynomial commitments: C'_0 = C_0 = Y, C'_k = C_k + sum_j C'_{j,k}.
	newJointFeldman := make([]ECPoint, t)
	newJointFeldman[0] = cloneECPoint(current.GroupPublic.GroupPublicKey)
	for k := 1; k < t; k++ {
		acc := cloneECPoint(current.GroupPublic.FeldmanCommitments[k])
		for j := 0; j < n; j++ {
			acc = p256Add(acc, deltaFeldman[j][k])
		}
		newJointFeldman[k] = acc
	}

	// Rotate each custodian's secret share s'_i = s_i + sum_j delta_j(i) mod n and Y'_i = s'_i * G.
	newSignerShares := make([]FROSTSignerKeyShare, n)
	newVerShares := make(map[int]ECPoint, n)
	for i := 0; i < n; i++ {
		orig := current.SignerShares[i]
		sNew := new(big.Int).Set(orig.SecretShare)
		bNew := new(big.Int).Set(orig.BlindingShare)
		for j := 0; j < n; j++ {
			sNew.Add(sNew, subShares[j][i].SecretEval)
			sNew.Mod(sNew, order)
			bNew.Add(bNew, subShares[j][i].BlindingEval)
			bNew.Mod(bNew, order)
		}
		yNew := p256ScalarBaseMult(sNew)
		if !yNew.Equal(evalCommitmentPolyP256(newJointFeldman, orig.ID)) {
			return nil, ErrFROSTInvalidVSSShare
		}
		newSignerShares[i] = FROSTSignerKeyShare{
			ID:                orig.ID,
			SecretShare:       sNew,
			BlindingShare:     bNew,
			VerificationShare: yNew,
		}
		newVerShares[orig.ID] = yNew
	}

	return &FROSTKeyGenOutput{
		GroupPublic: &FROSTGroupPublic{
			Threshold:          t,
			NumParticipants:    n,
			GroupPublicKey:     cloneECPoint(current.GroupPublic.GroupPublicKey),
			VerificationShares: newVerShares,
			FeldmanCommitments: newJointFeldman,
		},
		SignerShares:   newSignerShares,
		Round1Packages: current.Round1Packages,
	}, nil
}
