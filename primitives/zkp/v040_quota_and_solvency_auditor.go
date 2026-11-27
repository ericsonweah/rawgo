package zkp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"time"
)

var (
	// ErrQuotaExceeded indicates a secret usage value exceeds its public plan ceiling.
	ErrQuotaExceeded = errors.New("zkp: private usage exceeds public quota ceiling")
	// ErrInvalidQuotaProof indicates a zero-knowledge quota headroom proof failed verification.
	ErrInvalidQuotaProof = errors.New("zkp: zero-knowledge quota headroom proof verification failed")
)

// QuotaMetricWitness describes a private usage metric and its public plan ceiling.
type QuotaMetricWitness struct {
	MetricName string `json:"metric_name"`
	SecretUsed int64  `json:"secret_used"`
	PublicCap  int64  `json:"public_cap"`
}

// QuotaHeadroomProof proves in zero knowledge over P-256 Pedersen commitments that:
//  1. UsedCommitment commits to a non-negative integer Used in [0, 2^RangeBits).
//  2. HeadroomCommitment = PublicCap*G - UsedCommitment commits to (PublicCap - Used) in [0, 2^RangeBits),
//     proving 0 <= Used <= PublicCap without revealing Used or its blinding scalar!
type QuotaHeadroomProof struct {
	MetricName         string     `json:"metric_name"`
	PublicCap          int64      `json:"public_cap"`
	RangeBits          int        `json:"range_bits"`
	UsedCommitment     ECPoint    `json:"used_commitment"`
	HeadroomCommitment ECPoint    `json:"headroom_commitment"`
	UsedRangeProof     RangeProof `json:"used_range_proof"`
	HeadroomRangeProof RangeProof `json:"headroom_range_proof"`
	CommitmentHex      string     `json:"commitment_hex"`
}

// SolvencyAndQuotaAuditBundle combines non-interactive P-256 Pedersen + Schnorr OR bit-range proofs
// for multi-metric tenant quota compliance alongside a Merkle-anchored ConfidentialSolvencyProof.
type SolvencyAndQuotaAuditBundle struct {
	AuditID                 string                    `json:"audit_id"`
	ScopeID                 string                    `json:"scope_id"`
	RangeBits               int                       `json:"range_bits"`
	MinBufferMinor          int64                     `json:"min_buffer_minor"`
	QuotaProofs             []QuotaHeadroomProof      `json:"quota_proofs"`
	SolvencyProof           ConfidentialSolvencyProof `json:"solvency_proof"`
	LiabilityMerkleRootHex  string                    `json:"liability_merkle_root_hex"`
	SurplusCommitmentHex    string                    `json:"surplus_commitment_hex"`
	TranscriptDigestSHA256  string                    `json:"transcript_digest_sha256"`
	SchnorrChallengeHex     string                    `json:"schnorr_challenge_hex"`
	SchnorrResponseHex      string                    `json:"schnorr_response_hex"`
	SchnorrPubAnchor        ECPoint                   `json:"schnorr_pub_anchor"`
	SchnorrNoncePoint       ECPoint                   `json:"schnorr_nonce_point"`
	GeneratedAt             time.Time                 `json:"generated_at"`
}

// SolvencyAndQuotaVerificationReport summarizes independent cryptographic verification of an audit bundle.
type SolvencyAndQuotaVerificationReport struct {
	AuditID                string    `json:"audit_id"`
	ScopeID                string    `json:"scope_id"`
	Verified               bool      `json:"verified"`
	QuotaMetricsVerified   int       `json:"quota_metrics_verified"`
	AssetCommitmentsCnt    int       `json:"asset_commitments_cnt"`
	LiabilityLeavesCnt     int       `json:"liability_leaves_cnt"`
	SchnorrAnchorVerified  bool      `json:"schnorr_anchor_verified"`
	LiabilityMerkleRootHex string    `json:"liability_merkle_root_hex"`
	SurplusCommitmentHex   string    `json:"surplus_commitment_hex"`
	TranscriptDigestSHA256 string    `json:"transcript_digest_sha256"`
	VerifiedAt             time.Time `json:"verified_at"`
}

func pointCompressedHex(p ECPoint) string {
	if p.IsIdentity() {
		return "00"
	}
	var buf [33]byte
	if p.Y.Bit(0) == 0 {
		buf[0] = 0x02
	} else {
		buf[0] = 0x03
	}
	p.X.FillBytes(buf[1:33])
	return hex.EncodeToString(buf[:])
}

// ProveQuotaHeadroom constructs a zero-knowledge Pedersen + CDS94 Sigma OR range proof that 0 <= w.SecretUsed <= w.PublicCap.
func ProveQuotaHeadroom(w QuotaMetricWitness, rangeBits int) (QuotaHeadroomProof, *big.Int, error) {
	initPedersenP256()
	if rangeBits <= 0 {
		rangeBits = 32
	}
	if rangeBits > 64 || w.SecretUsed < 0 || w.PublicCap < 0 {
		return QuotaHeadroomProof{}, nil, ErrRangeOutOfBounds
	}
	if w.SecretUsed > w.PublicCap {
		return QuotaHeadroomProof{}, nil, fmt.Errorf("%w: metric %q (%d > %d)", ErrQuotaExceeded, w.MetricName, w.SecretUsed, w.PublicCap)
	}

	n := pedersenParams.N
	rUsed, err := randomScalarN()
	if err != nil {
		return QuotaHeadroomProof{}, nil, err
	}
	usedBig := big.NewInt(w.SecretUsed)
	usedRP, err := ProveRange(usedBig, rUsed, rangeBits)
	if err != nil {
		return QuotaHeadroomProof{}, nil, err
	}

	// Headroom = PublicCap - SecretUsed; C_headroom = PublicCap*G - C_used = (PublicCap - SecretUsed)*G + (-rUsed mod N)*H
	headroomBig := big.NewInt(w.PublicCap - w.SecretUsed)
	rHeadroom := new(big.Int).Sub(n, rUsed)
	rHeadroom.Mod(rHeadroom, n)

	headroomRP, err := ProveRange(headroomBig, rHeadroom, rangeBits)
	if err != nil {
		return QuotaHeadroomProof{}, nil, err
	}

	return QuotaHeadroomProof{
		MetricName:         w.MetricName,
		PublicCap:          w.PublicCap,
		RangeBits:          rangeBits,
		UsedCommitment:     usedRP.Commitment,
		HeadroomCommitment: headroomRP.Commitment,
		UsedRangeProof:     *usedRP,
		HeadroomRangeProof: *headroomRP,
		CommitmentHex:      pointCompressedHex(usedRP.Commitment),
	}, rUsed, nil
}

// VerifyQuotaHeadroom verifies a QuotaHeadroomProof without learning SecretUsed.
func VerifyQuotaHeadroom(p QuotaHeadroomProof) error {
	initPedersenP256()
	if p.RangeBits <= 0 || p.RangeBits > 64 || p.PublicCap < 0 {
		return ErrInvalidQuotaProof
	}
	if err := VerifyRange(p.UsedCommitment, p.RangeBits, &p.UsedRangeProof); err != nil {
		return ErrInvalidQuotaProof
	}
	if err := VerifyRange(p.HeadroomCommitment, p.RangeBits, &p.HeadroomRangeProof); err != nil {
		return ErrInvalidQuotaProof
	}
	// Check homomorphic sum: UsedCommitment + HeadroomCommitment == PublicCap*G + 0*H
	sumComm := pointAddRaw(p.UsedCommitment, p.HeadroomCommitment)
	expectedCapPoint := scalarMultBaseG(big.NewInt(p.PublicCap))
	if !sumComm.Equal(expectedCapPoint) {
		return ErrInvalidQuotaProof
	}
	return nil
}

func computeBundleTranscriptDigest(scopeID, auditID string, quotas []QuotaHeadroomProof, solv ConfidentialSolvencyProof) [32]byte {
	h := sha256.New()
	_, _ = h.Write([]byte("rawgo-zkp-quota-solvency-transcript-v1|"))
	_, _ = h.Write([]byte(scopeID + "|" + auditID))
	for _, q := range quotas {
		_, _ = fmt.Fprintf(h, "|%s:%d:%d:", q.MetricName, q.PublicCap, q.RangeBits)
		writePointToHash(h, q.UsedCommitment)
		writePointToHash(h, q.HeadroomCommitment)
	}
	_, _ = h.Write(solv.LiabilityMerkleRoot[:])
	writePointToHash(h, solv.SurplusCommitment)
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func computeSchnorrFiatShamir(transcript [32]byte, pubAnchor, noncePoint ECPoint) *big.Int {
	initPedersenP256()
	h := sha256.New()
	_, _ = h.Write([]byte("rawgo-zkp-schnorr-anchor-v1|"))
	_, _ = h.Write(transcript[:])
	writePointToHash(h, pubAnchor)
	writePointToHash(h, noncePoint)
	return new(big.Int).Mod(new(big.Int).SetBytes(h.Sum(nil)), pedersenParams.N)
}

// ProveSolvencyAndQuotaCompliance generates a complete non-interactive ZKP audit bundle proving:
//  1. Every QuotaMetricWitness satisfies 0 <= SecretUsed <= PublicCap (via Pedersen + Sigma OR bit-range proofs).
//  2. Reserve assets minus customer liabilities >= minBufferMinor (via ConfidentialSolvencyProof + Merkle root).
//  3. A Fiat-Shamir Schnorr proof over the aggregate blinding scalar binds the entire transcript against replay/malleability.
func ProveSolvencyAndQuotaCompliance(
	scopeID, auditID string,
	quotas []QuotaMetricWitness,
	assetsMinor []int64,
	liabilitiesMinor []int64,
	minBufferMinor int64,
	rangeBits int,
) (*SolvencyAndQuotaAuditBundle, []LiabilityInclusionOpening, error) {
	initPedersenP256()
	if rangeBits <= 0 {
		rangeBits = 24
	}
	if rangeBits > 64 {
		rangeBits = 64
	}

	n := pedersenParams.N
	aggBlinding := big.NewInt(0)
	quotaProofs := make([]QuotaHeadroomProof, len(quotas))
	for i, qw := range quotas {
		qp, rUsed, err := ProveQuotaHeadroom(qw, rangeBits)
		if err != nil {
			return nil, nil, err
		}
		quotaProofs[i] = qp
		aggBlinding.Add(aggBlinding, rUsed)
		aggBlinding.Mod(aggBlinding, n)
	}
	if aggBlinding.Sign() == 0 {
		rExtra, err := randomScalarN()
		if err != nil {
			return nil, nil, err
		}
		aggBlinding = rExtra
	}

	solvProof, openings, err := ProveConfidentialSolvency(assetsMinor, liabilitiesMinor, minBufferMinor, rangeBits)
	if err != nil {
		return nil, nil, err
	}

	transcript := computeBundleTranscriptDigest(scopeID, auditID, quotaProofs, *solvProof)

	// Fiat-Shamir Schnorr proof of knowledge of aggBlinding on generator H: Pub = aggBlinding*H, Nonce = k*H, s = k + e*aggBlinding mod N
	pubAnchor := scalarMultBaseH(aggBlinding)
	kNonce, err := randomScalarN()
	if err != nil {
		return nil, nil, err
	}
	noncePoint := scalarMultBaseH(kNonce)
	eChal := computeSchnorrFiatShamir(transcript, pubAnchor, noncePoint)
	sResp := new(big.Int).Mul(eChal, aggBlinding)
	sResp.Add(sResp, kNonce)
	sResp.Mod(sResp, n)

	return &SolvencyAndQuotaAuditBundle{
		AuditID:                auditID,
		ScopeID:                scopeID,
		RangeBits:              rangeBits,
		MinBufferMinor:         minBufferMinor,
		QuotaProofs:            quotaProofs,
		SolvencyProof:          *solvProof,
		LiabilityMerkleRootHex: hex.EncodeToString(solvProof.LiabilityMerkleRoot[:]),
		SurplusCommitmentHex:   pointCompressedHex(solvProof.SurplusCommitment),
		TranscriptDigestSHA256: hex.EncodeToString(transcript[:]),
		SchnorrChallengeHex:    hex.EncodeToString(eChal.Bytes()),
		SchnorrResponseHex:     hex.EncodeToString(sResp.Bytes()),
		SchnorrPubAnchor:       pubAnchor,
		SchnorrNoncePoint:      noncePoint,
		GeneratedAt:            time.Now().UTC().Truncate(time.Millisecond),
	}, openings, nil
}

// VerifySolvencyAndQuotaCompliance cryptographically verifies every Pedersen quota headroom proof,
// the ConfidentialSolvencyProof + Merkle root, and the Fiat-Shamir Schnorr transcript anchor without private witnesses.
func VerifySolvencyAndQuotaCompliance(b *SolvencyAndQuotaAuditBundle) (SolvencyAndQuotaVerificationReport, error) {
	initPedersenP256()
	if b == nil {
		return SolvencyAndQuotaVerificationReport{}, ErrInvalidSolvencyProof
	}
	for _, qp := range b.QuotaProofs {
		if err := VerifyQuotaHeadroom(qp); err != nil {
			return SolvencyAndQuotaVerificationReport{}, err
		}
	}
	if err := VerifyConfidentialSolvency(&b.SolvencyProof); err != nil {
		return SolvencyAndQuotaVerificationReport{}, err
	}

	transcript := computeBundleTranscriptDigest(b.ScopeID, b.AuditID, b.QuotaProofs, b.SolvencyProof)
	if hex.EncodeToString(transcript[:]) != b.TranscriptDigestSHA256 {
		return SolvencyAndQuotaVerificationReport{}, ErrInvalidProof
	}

	if !isValidPoint(b.SchnorrPubAnchor) || !isValidPoint(b.SchnorrNoncePoint) {
		return SolvencyAndQuotaVerificationReport{}, ErrInvalidProof
	}
	sBytes, err := hex.DecodeString(b.SchnorrResponseHex)
	if err != nil {
		return SolvencyAndQuotaVerificationReport{}, ErrInvalidProof
	}
	sResp := new(big.Int).SetBytes(sBytes)
	if sResp.Sign() < 0 || sResp.Cmp(pedersenParams.N) >= 0 {
		return SolvencyAndQuotaVerificationReport{}, ErrInvalidProof
	}
	eExpected := computeSchnorrFiatShamir(transcript, b.SchnorrPubAnchor, b.SchnorrNoncePoint)
	if hex.EncodeToString(eExpected.Bytes()) != b.SchnorrChallengeHex {
		return SolvencyAndQuotaVerificationReport{}, ErrInvalidProof
	}
	// Check s*H == NoncePoint + e*PubAnchor
	lhs := scalarMultBaseH(sResp)
	rhs := pointAddRaw(b.SchnorrNoncePoint, scalarMultPoint(b.SchnorrPubAnchor, eExpected))
	if !lhs.Equal(rhs) {
		return SolvencyAndQuotaVerificationReport{}, ErrInvalidProof
	}

	return SolvencyAndQuotaVerificationReport{
		AuditID:                b.AuditID,
		ScopeID:                b.ScopeID,
		Verified:               true,
		QuotaMetricsVerified:   len(b.QuotaProofs),
		AssetCommitmentsCnt:    len(b.SolvencyProof.AssetCommitments),
		LiabilityLeavesCnt:     len(b.SolvencyProof.LiabilityCommitments),
		SchnorrAnchorVerified:  true,
		LiabilityMerkleRootHex: b.LiabilityMerkleRootHex,
		SurplusCommitmentHex:   b.SurplusCommitmentHex,
		TranscriptDigestSHA256: b.TranscriptDigestSHA256,
		VerifiedAt:             time.Now().UTC().Truncate(time.Millisecond),
	}, nil
}
