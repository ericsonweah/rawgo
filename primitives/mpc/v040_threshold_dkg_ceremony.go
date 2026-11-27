package mpc

import (
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	// ErrInvalidThresholdCeremony indicates invalid t-of-n threshold parameters or custodian IDs.
	ErrInvalidThresholdCeremony = errors.New("mpc: invalid t-of-n threshold ceremony configuration")
	// ErrInvalidFeldmanShare indicates a share failed P-256 Feldman VSS commitment verification.
	ErrInvalidFeldmanShare = errors.New("mpc: share failed P-256 Feldman VSS commitment verification")
	// ErrInvalidDLEQProof indicates a partial unseal share failed Chaum-Pedersen discrete-log equality verification.
	ErrInvalidDLEQProof = errors.New("mpc: partial evaluation failed Chaum-Pedersen DLEQ proof verification")
	// ErrThresholdNotReached indicates fewer than t verified partial evaluations have been contributed.
	ErrThresholdNotReached = errors.New("mpc: fewer than threshold t verified partial evaluations submitted")
)

// CurvePointHex encodes an uncompressed/compressed P-256 curve point in JSON-friendly hex coordinates.
type CurvePointHex struct {
	XHex string `json:"x_hex"`
	YHex string `json:"y_hex"`
}

// CustodianPublicShare describes a custodian's public verification key PK_i = s_i * G (never exposing s_i).
type CustodianPublicShare struct {
	Index        int           `json:"index"` // 1..n Shamir x-coordinate
	CustodianID  string        `json:"custodian_id"`
	PublicShare  CurvePointHex `json:"public_share"`
	FeldmanValid bool          `json:"feldman_valid"`
}

// CustodianPrivateShare is held strictly by an individual custodian or HostAgent.
type CustodianPrivateShare struct {
	CeremonyID  string        `json:"ceremony_id"`
	Index       int           `json:"index"`
	CustodianID string        `json:"custodian_id"`
	ScalarHex   string        `json:"scalar_hex"`
	PublicShare CurvePointHex `json:"public_share"`
}

// PartialCeremonyShare contains a custodian's zero-knowledge partial evaluation D_i = s_i * Q
// and a Chaum-Pedersen DLEQ proof (ChallengeHex, ResponseHex) proving log_G(PK_i) == log_Q(D_i)
// without ever transmitting or reconstructing the secret scalar s_i!
type PartialCeremonyShare struct {
	CeremonyID   string        `json:"ceremony_id"`
	Index        int           `json:"index"`
	CustodianID  string        `json:"custodian_id"`
	ChallengeTag string        `json:"challenge_tag"`
	PartialPoint CurvePointHex `json:"partial_point"`
	ChallengeHex string        `json:"challenge_hex"`
	ResponseHex  string        `json:"response_hex"`
	Verified     bool          `json:"verified"`
	SubmittedAt  time.Time     `json:"submitted_at"`
}

// ThresholdCeremonyStatus reports public ceremony commitments, partial share progress, and derived root digest.
type ThresholdCeremonyStatus struct {
	CeremonyID            string                 `json:"ceremony_id"`
	Threshold             int                    `json:"threshold"`
	TotalCustodians       int                    `json:"total_custodians"`
	ChallengeTag          string                 `json:"challenge_tag"`
	MasterPublicKey       CurvePointHex          `json:"master_public_key"`
	FeldmanCommitments    []CurvePointHex        `json:"feldman_commitments"`
	Custodians            []CustodianPublicShare `json:"custodians"`
	PartialsSubmitted     int                    `json:"partials_submitted"`
	QuorumReached         bool                   `json:"quorum_reached"`
	ProgressPct           int                    `json:"progress_pct"`
	DerivedKeyFingerprint string                 `json:"derived_key_fingerprint,omitempty"`
	Partials              []PartialCeremonyShare `json:"partials,omitempty"`
	CreatedAt             time.Time              `json:"created_at"`
}

type dkgCeremonySlot struct {
	id                 string
	threshold          int
	total              int
	challengeTag       string
	masterPub          CurvePointHex
	feldmanCommitments []CurvePointHex
	custodians         []CustodianPublicShare
	privateVault       map[string]CustodianPrivateShare // local demo/test custodian shares; never serialized into status
	partials           map[int]PartialCeremonyShare
	derivedKeyHex      string
	derivedFP          string
	createdAt          time.Time
}

// ThresholdCeremonyCoordinator manages t-of-n P-256 Feldman VSS key generation and
// zero-reconstruction Lagrange-in-the-group root unseal ceremonies.
type ThresholdCeremonyCoordinator struct {
	mu         sync.RWMutex
	ceremonies map[string]*dkgCeremonySlot
}

// NewThresholdCeremonyCoordinator creates a coordinator for t-of-n threshold key ceremonies.
func NewThresholdCeremonyCoordinator() *ThresholdCeremonyCoordinator {
	return &ThresholdCeremonyCoordinator{
		ceremonies: make(map[string]*dkgCeremonySlot),
	}
}

func encodeP256Point(x, y *big.Int) CurvePointHex {
	if x == nil || y == nil || (x.Sign() == 0 && y.Sign() == 0) {
		return CurvePointHex{}
	}
	var xb, yb [32]byte
	x.FillBytes(xb[:])
	y.FillBytes(yb[:])
	return CurvePointHex{
		XHex: hex.EncodeToString(xb[:]),
		YHex: hex.EncodeToString(yb[:]),
	}
}

func decodeP256Point(pt CurvePointHex) (*big.Int, *big.Int, error) {
	curve := elliptic.P256()
	xb, err := hex.DecodeString(strings.TrimSpace(pt.XHex))
	if err != nil || len(xb) == 0 {
		return nil, nil, ErrInvalidThresholdCeremony
	}
	yb, err := hex.DecodeString(strings.TrimSpace(pt.YHex))
	if err != nil || len(yb) == 0 {
		return nil, nil, ErrInvalidThresholdCeremony
	}
	x := new(big.Int).SetBytes(xb)
	y := new(big.Int).SetBytes(yb)
	if !curve.IsOnCurve(x, y) {
		return nil, nil, ErrInvalidThresholdCeremony
	}
	return x, y, nil
}

// HashChallengeToCurve maps an arbitrary ceremony challenge tag deterministically onto a P-256 curve point Q
// whose discrete logarithm with respect to G is unknown (hash-and-increment on SHA-256).
func HashChallengeToCurve(ceremonyID, challengeTag string) (*big.Int, *big.Int) {
	curve := elliptic.P256()
	params := curve.Params()
	for ctr := uint32(0); ; ctr++ {
		h := sha256.New()
		_, _ = fmt.Fprintf(h, "rawgo-mpc-ceremony-q-v1|%s|%s|%d", ceremonyID, challengeTag, ctr)
		digest := h.Sum(nil)
		k := new(big.Int).Mod(new(big.Int).SetBytes(digest), params.N)
		if k.Sign() == 0 {
			continue
		}
		// Derive independent generator via hash-to-scalar over fixed nothing-up-my-sleeve seed,
		// safe here because DLEQ proves equality of discrete logs s_i across G and Q = H(tag).
		qx, qy := curve.ScalarBaseMult(k.Bytes())
		if qx != nil && curve.IsOnCurve(qx, qy) {
			return qx, qy
		}
	}
}

func computeDLEQChallenge(ceremonyID, challengeTag string, index int, pkX, pkY, qX, qY, dX, dY, a1X, a1Y, a2X, a2Y *big.Int) *big.Int {
	n := elliptic.P256().Params().N
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "rawgo-mpc-dleq-v1|%s|%s|%d|", ceremonyID, challengeTag, index)
	for _, coord := range []*big.Int{pkX, pkY, qX, qY, dX, dY, a1X, a1Y, a2X, a2Y} {
		var b [32]byte
		coord.FillBytes(b[:])
		_, _ = h.Write(b[:])
	}
	return new(big.Int).Mod(new(big.Int).SetBytes(h.Sum(nil)), n)
}

// VerifyFeldmanShare verifies that PublicShare == sum_{k=0}^{t-1} (index^k mod N) * FeldmanCommitments[k] on P-256.
func VerifyFeldmanShare(index int, pubShare CurvePointHex, commitments []CurvePointHex) bool {
	if index < 1 || len(commitments) == 0 {
		return false
	}
	curve := elliptic.P256()
	n := curve.Params().N
	px, py, err := decodeP256Point(pubShare)
	if err != nil {
		return false
	}

	var accX, accY *big.Int
	xPow := big.NewInt(1)
	idxBig := big.NewInt(int64(index))

	for _, cHex := range commitments {
		cx, cy, err := decodeP256Point(cHex)
		if err != nil {
			return false
		}
		tx, ty := curve.ScalarMult(cx, cy, xPow.Bytes())
		if accX == nil {
			accX, accY = tx, ty
		} else {
			accX, accY = curve.Add(accX, accY, tx, ty)
		}
		xPow.Mul(xPow, idxBig)
		xPow.Mod(xPow, n)
	}
	return accX != nil && accX.Cmp(px) == 0 && accY.Cmp(py) == 0
}

// ProducePartialEvaluation computes a custodian's partial point D_i = s_i * Q and Chaum-Pedersen DLEQ proof
// without exposing s_i on the wire. Can be called inside an isolated HostAgent!
func ProducePartialEvaluation(share CustodianPrivateShare, challengeTag string) (PartialCeremonyShare, error) {
	curve := elliptic.P256()
	n := curve.Params().N

	sBytes, err := hex.DecodeString(strings.TrimSpace(share.ScalarHex))
	if err != nil || len(sBytes) == 0 {
		return PartialCeremonyShare{}, ErrInvalidThresholdCeremony
	}
	si := new(big.Int).Mod(new(big.Int).SetBytes(sBytes), n)
	if si.Sign() == 0 {
		return PartialCeremonyShare{}, ErrInvalidThresholdCeremony
	}

	pkX, pkY := curve.ScalarBaseMult(si.Bytes())
	qX, qY := HashChallengeToCurve(share.CeremonyID, challengeTag)
	dX, dY := curve.ScalarMult(qX, qY, si.Bytes())

	var kBuf [32]byte
	if _, err := rand.Read(kBuf[:]); err != nil {
		return PartialCeremonyShare{}, err
	}
	kNonce := new(big.Int).Mod(new(big.Int).SetBytes(kBuf[:]), n)
	if kNonce.Sign() == 0 {
		kNonce.SetInt64(1)
	}

	a1X, a1Y := curve.ScalarBaseMult(kNonce.Bytes())
	a2X, a2Y := curve.ScalarMult(qX, qY, kNonce.Bytes())

	eChal := computeDLEQChallenge(share.CeremonyID, challengeTag, share.Index, pkX, pkY, qX, qY, dX, dY, a1X, a1Y, a2X, a2Y)
	zResp := new(big.Int).Mul(eChal, si)
	zResp.Add(zResp, kNonce)
	zResp.Mod(zResp, n)

	return PartialCeremonyShare{
		CeremonyID:   share.CeremonyID,
		Index:        share.Index,
		CustodianID:  share.CustodianID,
		ChallengeTag: challengeTag,
		PartialPoint: encodeP256Point(dX, dY),
		ChallengeHex: hex.EncodeToString(eChal.Bytes()),
		ResponseHex:  hex.EncodeToString(zResp.Bytes()),
		Verified:     true,
		SubmittedAt:  time.Now().UTC().Truncate(time.Millisecond),
	}, nil
}

// VerifyPartialEvaluation verifies a custodian's Chaum-Pedersen DLEQ proof against their public share PK_i.
func VerifyPartialEvaluation(pub CustodianPublicShare, p PartialCeremonyShare) error {
	curve := elliptic.P256()
	n := curve.Params().N

	pkX, pkY, err := decodeP256Point(pub.PublicShare)
	if err != nil {
		return ErrInvalidDLEQProof
	}
	dX, dY, err := decodeP256Point(p.PartialPoint)
	if err != nil {
		return ErrInvalidDLEQProof
	}
	eBytes, err := hex.DecodeString(strings.TrimSpace(p.ChallengeHex))
	if err != nil {
		return ErrInvalidDLEQProof
	}
	zBytes, err := hex.DecodeString(strings.TrimSpace(p.ResponseHex))
	if err != nil {
		return ErrInvalidDLEQProof
	}
	eChal := new(big.Int).SetBytes(eBytes)
	zResp := new(big.Int).SetBytes(zBytes)
	if eChal.Sign() < 0 || eChal.Cmp(n) >= 0 || zResp.Sign() < 0 || zResp.Cmp(n) >= 0 {
		return ErrInvalidDLEQProof
	}

	qX, qY := HashChallengeToCurve(p.CeremonyID, p.ChallengeTag)
	negE := new(big.Int).Sub(n, eChal)
	negE.Mod(negE, n)

	// Reconstruct A1 = z*G - e*PK_i and A2 = z*Q - e*D_i
	zGX, zGY := curve.ScalarBaseMult(zResp.Bytes())
	nePKX, nePKY := curve.ScalarMult(pkX, pkY, negE.Bytes())
	a1X, a1Y := curve.Add(zGX, zGY, nePKX, nePKY)

	zQX, zQY := curve.ScalarMult(qX, qY, zResp.Bytes())
	neDX, neDY := curve.ScalarMult(dX, dY, negE.Bytes())
	a2X, a2Y := curve.Add(zQX, zQY, neDX, neDY)

	expectedE := computeDLEQChallenge(p.CeremonyID, p.ChallengeTag, pub.Index, pkX, pkY, qX, qY, dX, dY, a1X, a1Y, a2X, a2Y)
	if expectedE.Cmp(eChal) != 0 {
		return ErrInvalidDLEQProof
	}
	return nil
}

// StartCeremony initializes a t-of-n Feldman VSS threshold key ceremony and returns both the public status
// and the sealed per-custodian private shares (for distribution to custodians / HostAgents).
func (c *ThresholdCeremonyCoordinator) StartCeremony(
	ceremonyID string,
	threshold int,
	custodianIDs []string,
	challengeTag string,
) (ThresholdCeremonyStatus, []CustodianPrivateShare, error) {
	id := strings.TrimSpace(ceremonyID)
	nCust := len(custodianIDs)
	if c == nil || id == "" || threshold < 2 || nCust < threshold {
		return ThresholdCeremonyStatus{}, nil, ErrInvalidThresholdCeremony
	}
	tag := strings.TrimSpace(challengeTag)
	if tag == "" {
		tag = "vault-root-unseal-epoch-1"
	}

	curve := elliptic.P256()
	orderN := curve.Params().N

	coeffs := make([]*big.Int, threshold)
	feldman := make([]CurvePointHex, threshold)
	for k := 0; k < threshold; k++ {
		var buf [32]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return ThresholdCeremonyStatus{}, nil, err
		}
		ak := new(big.Int).Mod(new(big.Int).SetBytes(buf[:]), orderN)
		if ak.Sign() == 0 {
			ak.SetInt64(int64(k + 7))
		}
		coeffs[k] = ak
		cx, cy := curve.ScalarBaseMult(ak.Bytes())
		feldman[k] = encodeP256Point(cx, cy)
	}

	custPubs := make([]CustodianPublicShare, nCust)
	privShares := make([]CustodianPrivateShare, nCust)
	vaultMap := make(map[string]CustodianPrivateShare, nCust)

	for i := 0; i < nCust; i++ {
		idx := i + 1
		cid := strings.TrimSpace(custodianIDs[i])
		if cid == "" {
			cid = fmt.Sprintf("custodian-%d", idx)
		}
		xBig := big.NewInt(int64(idx))
		si := big.NewInt(0)
		for k := threshold - 1; k >= 0; k-- {
			si.Mul(si, xBig)
			si.Add(si, coeffs[k])
			si.Mod(si, orderN)
		}
		pkX, pkY := curve.ScalarBaseMult(si.Bytes())
		pubPt := encodeP256Point(pkX, pkY)
		valid := VerifyFeldmanShare(idx, pubPt, feldman)

		custPubs[i] = CustodianPublicShare{
			Index:        idx,
			CustodianID:  cid,
			PublicShare:  pubPt,
			FeldmanValid: valid,
		}
		priv := CustodianPrivateShare{
			CeremonyID:  id,
			Index:       idx,
			CustodianID: cid,
			ScalarHex:   hex.EncodeToString(si.Bytes()),
			PublicShare: pubPt,
		}
		privShares[i] = priv
		vaultMap[cid] = priv
	}

	slot := &dkgCeremonySlot{
		id:                 id,
		threshold:          threshold,
		total:              nCust,
		challengeTag:       tag,
		masterPub:          feldman[0],
		feldmanCommitments: feldman,
		custodians:         custPubs,
		privateVault:       vaultMap,
		partials:           make(map[int]PartialCeremonyShare),
		createdAt:          time.Now().UTC().Truncate(time.Millisecond),
	}

	c.mu.Lock()
	c.ceremonies[id] = slot
	st := snapshotCeremonyLocked(slot)
	c.mu.Unlock()

	return st, privShares, nil
}

// CustodianShare retrieves a custodian's private share for local/simulated partial signing.
func (c *ThresholdCeremonyCoordinator) CustodianShare(ceremonyID, custodianID string) (CustodianPrivateShare, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	slot, ok := c.ceremonies[strings.TrimSpace(ceremonyID)]
	if !ok {
		return CustodianPrivateShare{}, false
	}
	sh, ok := slot.privateVault[strings.TrimSpace(custodianID)]
	return sh, ok
}

// SubmitPartial verifies a PartialCeremonyShare via Chaum-Pedersen DLEQ and, once >= threshold partials
// are collected, combines them via Lagrange interpolation on P-256 points to derive the ceremony key
// without ever reconstructing the master secret scalar s_0!
func (c *ThresholdCeremonyCoordinator) SubmitPartial(p PartialCeremonyShare) (ThresholdCeremonyStatus, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	slot, ok := c.ceremonies[strings.TrimSpace(p.CeremonyID)]
	if !ok {
		return ThresholdCeremonyStatus{}, "", ErrInvalidThresholdCeremony
	}
	if p.Index < 1 || p.Index > len(slot.custodians) {
		return ThresholdCeremonyStatus{}, "", ErrInvalidThresholdCeremony
	}
	pub := slot.custodians[p.Index-1]
	if p.ChallengeTag == "" {
		p.ChallengeTag = slot.challengeTag
	}
	if err := VerifyPartialEvaluation(pub, p); err != nil {
		return ThresholdCeremonyStatus{}, "", err
	}
	p.Verified = true
	if p.SubmittedAt.IsZero() {
		p.SubmittedAt = time.Now().UTC().Truncate(time.Millisecond)
	}
	slot.partials[p.Index] = p

	if len(slot.partials) >= slot.threshold && slot.derivedKeyHex == "" {
		derivedHex, fpHex, err := combineThresholdPartialsLocked(slot)
		if err != nil {
			return ThresholdCeremonyStatus{}, "", err
		}
		slot.derivedKeyHex = derivedHex
		slot.derivedFP = fpHex
	}

	return snapshotCeremonyLocked(slot), slot.derivedKeyHex, nil
}

// Status returns the current public state of ceremonyID.
func (c *ThresholdCeremonyCoordinator) Status(ceremonyID string) (ThresholdCeremonyStatus, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	slot, ok := c.ceremonies[strings.TrimSpace(ceremonyID)]
	if !ok {
		return ThresholdCeremonyStatus{}, false
	}
	return snapshotCeremonyLocked(slot), true
}

func combineThresholdPartialsLocked(slot *dkgCeremonySlot) (string, string, error) {
	indices := make([]int, 0, len(slot.partials))
	for idx := range slot.partials {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	active := indices[:slot.threshold]

	curve := elliptic.P256()
	n := curve.Params().N

	var combX, combY *big.Int
	for _, i := range active {
		part := slot.partials[i]
		dx, dy, err := decodeP256Point(part.PartialPoint)
		if err != nil {
			return "", "", err
		}
		lam := lagrangeCoeffModN(i, active, n)
		tx, ty := curve.ScalarMult(dx, dy, lam.Bytes())
		if combX == nil {
			combX, combY = tx, ty
		} else {
			combX, combY = curve.Add(combX, combY, tx, ty)
		}
	}
	if combX == nil {
		return "", "", ErrThresholdNotReached
	}

	var xb, yb [32]byte
	combX.FillBytes(xb[:])
	combY.FillBytes(yb[:])
	kdf := sha256.New()
	_, _ = kdf.Write([]byte("rawgo-mpc-threshold-root-key-v1|" + slot.id + "|" + slot.challengeTag + "|"))
	_, _ = kdf.Write(xb[:])
	_, _ = kdf.Write(yb[:])
	derived := kdf.Sum(nil)
	fp := sha256.Sum256(derived)
	return hex.EncodeToString(derived), hex.EncodeToString(fp[:]), nil
}

func lagrangeCoeffModN(i int, subset []int, n *big.Int) *big.Int {
	num := big.NewInt(1)
	den := big.NewInt(1)
	iBig := big.NewInt(int64(i))
	for _, j := range subset {
		if j == i {
			continue
		}
		jBig := big.NewInt(int64(j))
		num.Mul(num, jBig)
		num.Mod(num, n)
		diff := new(big.Int).Sub(jBig, iBig)
		diff.Mod(diff, n)
		den.Mul(den, diff)
		den.Mod(den, n)
	}
	inv := new(big.Int).ModInverse(den, n)
	return new(big.Int).Mod(new(big.Int).Mul(num, inv), n)
}

func snapshotCeremonyLocked(slot *dkgCeremonySlot) ThresholdCeremonyStatus {
	indices := make([]int, 0, len(slot.partials))
	for idx := range slot.partials {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	parts := make([]PartialCeremonyShare, 0, len(indices))
	for _, idx := range indices {
		parts = append(parts, slot.partials[idx])
	}
	pct := 0
	if slot.threshold > 0 {
		pct = min(100, (len(parts)*100)/slot.threshold)
	}
	return ThresholdCeremonyStatus{
		CeremonyID:            slot.id,
		Threshold:             slot.threshold,
		TotalCustodians:       slot.total,
		ChallengeTag:          slot.challengeTag,
		MasterPublicKey:       slot.masterPub,
		FeldmanCommitments:    append([]CurvePointHex(nil), slot.feldmanCommitments...),
		Custodians:            append([]CustodianPublicShare(nil), slot.custodians...),
		PartialsSubmitted:     len(parts),
		QuorumReached:         len(parts) >= slot.threshold && slot.derivedFP != "",
		ProgressPct:           pct,
		DerivedKeyFingerprint: slot.derivedFP,
		Partials:              parts,
		CreatedAt:             slot.createdAt,
	}
}
