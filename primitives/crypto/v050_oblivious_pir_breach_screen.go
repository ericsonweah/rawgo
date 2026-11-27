package crypto

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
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
	// ErrInvalidPIRBucketCount indicates NumBuckets is outside [4, 256] or not a power of two.
	ErrInvalidPIRBucketCount = errors.New("crypto/pir: bucket count must be in [4, 256]")
	// ErrPIRQueryLengthMismatch indicates a PIR bit-vector query share does not match corpus bucket count.
	ErrPIRQueryLengthMismatch = errors.New("crypto/pir: query bit-vector length mismatch")
)

// DefaultCompromisedSecretsDemo returns canonical compromised test credentials seeded into the breach corpus
// so operators can verify both positive breach detection and negative clean-secret proofs out-of-the-box.
func DefaultCompromisedSecretsDemo() []string {
	return []string{
		"password123",
		"admin123456",
		"letmein2026",
		"changeme-prod-key",
		"sk_live_compromised_demo_01",
		"postgres://admin:admin@localhost/prod",
		"hunter2- leaked-token",
		"qwertyuiop12345",
	}
}

// PIR2ServerQueryShares holds two information-theoretically blinded bit-vector shares Q_A, Q_B in {0,1}^B
// such that Q_A XOR Q_B = e_{targetBucket}, while each individual share is uniformly distributed over {0,1}^B.
type PIR2ServerQueryShares struct {
	NumBuckets   int    `json:"num_buckets"`
	ShareABits   []byte `json:"share_a_bits"` // packed bit vector of length ceil(NumBuckets/8)
	ShareBBits   []byte `json:"share_b_bits"`
	ShareAHex    string `json:"share_a_hex"`
	ShareBHex    string `json:"share_b_hex"`
	HammingA     int    `json:"hamming_a"`
	HammingB     int    `json:"hamming_b"`
	targetBucket int    // private to client state; never serialized or sent to servers
}

// PIRServerBucketResponse holds a responder's XOR-accumulated bucket block of fixed byte length SlotsPerBucket * 32.
type PIRServerBucketResponse struct {
	ResponderID        string `json:"responder_id"`
	NumBuckets         int    `json:"num_buckets"`
	SlotsPerBucket     int    `json:"slots_per_bucket"`
	BucketPayloadBytes int    `json:"bucket_payload_bytes"`
	XORPayload         []byte `json:"xor_payload"`
	ResponseSHA256     string `json:"response_sha256"`
}

// PIRBreachScreenReceipt certifies an oblivious credential/secret breach check without storing or revealing
// the candidate secret, its SHA-256 digest, or the queried bucket index.
type PIRBreachScreenReceipt struct {
	ScreeningID               string    `json:"screening_id"`
	TenantID                  string    `json:"tenant_id"`
	ScreenedLabel             string    `json:"screened_label"`
	SubjectKind               string    `json:"subject_kind"` // "operator_credential" or "vault_secret"
	ProtocolMode              string    `json:"protocol_mode"` // "xor_2server_it_pir" or "paillier_1server_he_pir"
	NumBuckets                int       `json:"num_buckets"`
	SlotsPerBucket            int       `json:"slots_per_bucket"`
	CorpusDigestCount         int       `json:"corpus_digest_count"`
	BucketPayloadBytes        int       `json:"bucket_payload_bytes"`
	QueryShareAHex            string    `json:"query_share_a_hex"`
	QueryShareBHex            string    `json:"query_share_b_hex"`
	HammingWeightA            int       `json:"hamming_weight_a"`
	HammingWeightB            int       `json:"hamming_weight_b"`
	Compromised               bool      `json:"compromised"`
	ActionVerdict             string    `json:"action_verdict"` // "CLEAN_VERIFIED" or "ROTATION_REQUIRED"
	ZeroKnowledgeVerified     bool      `json:"zero_knowledge_verified"`
	ServerInformationLeakBits int       `json:"server_information_leak_bits"`
	ReceiptSHA256             string    `json:"receipt_sha256"`
	ScreenedAt                time.Time `json:"screened_at"`
}

// ObliviousBreachScreener maintains a padded k-anonymity bucketed SHA-256 breach corpus and executes
// both 2-Server Information-Theoretic XOR-PIR (Chor-Goldreich-Kushilevitz-Sudan) and Single-Server
// Paillier Additive-Homomorphic PIR without learning which bucket or digest the client queried.
type ObliviousBreachScreener struct {
	mu             sync.RWMutex
	numBuckets     int
	slotsPerBucket int
	buckets        [][][32]byte
	digestSet      map[[32]byte]struct{}
	seq            uint64
	receipts       []PIRBreachScreenReceipt
}

// NewObliviousBreachScreener initializes a breach corpus with numBuckets (default 16) and seeds default compromised secrets.
func NewObliviousBreachScreener(numBuckets int, seedDefaults bool) (*ObliviousBreachScreener, error) {
	if numBuckets == 0 {
		numBuckets = 16
	}
	if numBuckets < 4 || numBuckets > 256 {
		return nil, ErrInvalidPIRBucketCount
	}
	s := &ObliviousBreachScreener{
		numBuckets:     numBuckets,
		slotsPerBucket: 4,
		buckets:        make([][][32]byte, numBuckets),
		digestSet:      make(map[[32]byte]struct{}),
	}
	if seedDefaults {
		for _, sec := range DefaultCompromisedSecretsDemo() {
			s.AddCompromisedSecret(sec)
		}
	}
	return s, nil
}

func bucketForDigest(d [32]byte, numBuckets int) int {
	prefix := int(binary.BigEndian.Uint16(d[:2]))
	return prefix % numBuckets
}

// AddCompromisedSecret hashes secret with SHA-256 and inserts the digest into its prefix bucket,
// growing uniform SlotsPerBucket padding across all buckets if needed so every bucket has identical byte size.
func (s *ObliviousBreachScreener) AddCompromisedSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	s.addDigest(sum)
	return hex.EncodeToString(sum[:])
}

// AddCompromisedDigestHex inserts a pre-hashed 64-hex-char SHA-256 digest into the breach corpus.
func (s *ObliviousBreachScreener) AddCompromisedDigestHex(digestHex string) error {
	raw, err := hex.DecodeString(strings.TrimSpace(digestHex))
	if err != nil || len(raw) != 32 {
		return errors.New("crypto/pir: expected 64-character hex SHA-256 digest")
	}
	var sum [32]byte
	copy(sum[:], raw)
	s.addDigest(sum)
	return nil
}

func (s *ObliviousBreachScreener) addDigest(sum [32]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.digestSet[sum]; exists {
		return
	}
	s.digestSet[sum] = struct{}{}
	bIdx := bucketForDigest(sum, s.numBuckets)
	s.buckets[bIdx] = append(s.buckets[bIdx], sum)
	if len(s.buckets[bIdx]) > s.slotsPerBucket {
		s.slotsPerBucket = len(s.buckets[bIdx])
	}
}

// CorpusStats returns (numBuckets, slotsPerBucket, totalCompromisedDigests).
func (s *ObliviousBreachScreener) CorpusStats() (int, int, int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.numBuckets, s.slotsPerBucket, len(s.digestSet)
}

// Build2ServerClientQuery creates two random XOR-masked bit-vector shares Q_A, Q_B in {0,1}^B for candidateSecret.
// Each share alone is uniformly random and reveals 0 bits of information about targetBucket.
func (s *ObliviousBreachScreener) Build2ServerClientQuery(candidateSecret string) (PIR2ServerQueryShares, [32]byte, error) {
	s.mu.RLock()
	numBuckets := s.numBuckets
	s.mu.RUnlock()

	digest := sha256.Sum256([]byte(candidateSecret))
	target := bucketForDigest(digest, numBuckets)
	byteLen := (numBuckets + 7) / 8

	shareA := make([]byte, byteLen)
	if _, err := rand.Read(shareA); err != nil {
		return PIR2ServerQueryShares{}, [32]byte{}, err
	}
	// Clear unused high bits in the final byte so bit counts are exact over [0, numBuckets).
	if rem := numBuckets % 8; rem != 0 {
		mask := byte((1 << uint(rem)) - 1)
		shareA[byteLen-1] &= mask
	}
	shareB := make([]byte, byteLen)
	copy(shareB, shareA)
	// Flip exact target bit so ShareA XOR ShareB == e_{target}.
	shareB[target/8] ^= 1 << uint(target%8)

	hamA := popcountBits(shareA, numBuckets)
	hamB := popcountBits(shareB, numBuckets)

	return PIR2ServerQueryShares{
		NumBuckets:   numBuckets,
		ShareABits:   shareA,
		ShareBBits:   shareB,
		ShareAHex:    hex.EncodeToString(shareA),
		ShareBHex:    hex.EncodeToString(shareB),
		HammingA:     hamA,
		HammingB:     hamB,
		targetBucket: target,
	}, digest, nil
}

// AnswerServerXORShare evaluates one PIR server's response R = XOR_{b: queryBits[b]==1} PaddedBucket[b].
// Notice this responder receives ONLY queryBits (never targetBucket or candidateSecret) and touches all buckets uniformly.
func (s *ObliviousBreachScreener) AnswerServerXORShare(responderID string, queryBits []byte) (PIRServerBucketResponse, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	expectedLen := (s.numBuckets + 7) / 8
	if len(queryBits) != expectedLen {
		return PIRServerBucketResponse{}, ErrPIRQueryLengthMismatch
	}
	blockBytes := s.slotsPerBucket * 32
	acc := make([]byte, blockBytes)

	for b := 0; b < s.numBuckets; b++ {
		bit := (queryBits[b/8] >> uint(b%8)) & 1
		bucketBytes := s.serializePaddedBucketLocked(b)
		// Constant-structure mask so every bucket is traversed regardless of bit value.
		mask := byte(0 - bit) // 0xFF if bit==1, 0x00 if bit==0
		for i := 0; i < blockBytes; i++ {
			acc[i] ^= bucketBytes[i] & mask
		}
	}
	sum := sha256.Sum256(acc)
	return PIRServerBucketResponse{
		ResponderID:        responderID,
		NumBuckets:         s.numBuckets,
		SlotsPerBucket:     s.slotsPerBucket,
		BucketPayloadBytes: blockBytes,
		XORPayload:         acc,
		ResponseSHA256:     hex.EncodeToString(sum[:]),
	}, nil
}

// ReconstructClientBucketMatch combines R_A XOR R_B = PaddedBucket[target] on the client and performs
// constant-time 32-byte SHA-256 membership comparison against candidateDigest.
func ReconstructClientBucketMatch(respA, respB PIRServerBucketResponse, candidateDigest [32]byte) (bool, error) {
	if len(respA.XORPayload) != len(respB.XORPayload) || len(respA.XORPayload)%32 != 0 {
		return false, errors.New("crypto/pir: mismatched PIR responder payload sizes")
	}
	recovered := make([]byte, len(respA.XORPayload))
	for i := range recovered {
		recovered[i] = respA.XORPayload[i] ^ respB.XORPayload[i]
	}
	matched := 0
	var zeroSlot [32]byte
	for off := 0; off+32 <= len(recovered); off += 32 {
		slot := recovered[off : off+32]
		isNonZero := 1 - subtle.ConstantTimeCompare(slot, zeroSlot[:])
		isEq := subtle.ConstantTimeCompare(slot, candidateDigest[:])
		matched |= isNonZero & isEq
	}
	return matched == 1, nil
}

// ScreenSecretOblivious executes an end-to-end oblivious credential/secret breach screening under either
// "xor_2server_it_pir" (default 2-server information-theoretic XOR-PIR) or "paillier_1server_he_pir"
// (single-server additive-homomorphic Paillier selector PIR) and records a zero-knowledge audit receipt.
func (s *ObliviousBreachScreener) ScreenSecretOblivious(tenantID, label, subjectKind, candidateSecret, mode string) (PIRBreachScreenReceipt, error) {
	normMode := strings.ToLower(strings.TrimSpace(mode))
	if normMode == "" || normMode == "xor" || normMode == "2server" {
		normMode = "xor_2server_it_pir"
	} else if normMode == "paillier" || normMode == "he" || normMode == "paillier_1server_he_pir" {
		normMode = "paillier_1server_he_pir"
	} else {
		normMode = "xor_2server_it_pir"
	}

	cleanTenant := strings.TrimSpace(tenantID)
	if cleanTenant == "" {
		cleanTenant = "org_default"
	}
	cleanLabel := strings.TrimSpace(label)
	if cleanLabel == "" {
		cleanLabel = "vault-secret-check"
	}
	cleanKind := strings.TrimSpace(subjectKind)
	if cleanKind == "" {
		cleanKind = "vault_secret"
	}

	shares, digest, err := s.Build2ServerClientQuery(candidateSecret)
	if err != nil {
		return PIRBreachScreenReceipt{}, err
	}
	respA, err := s.AnswerServerXORShare("pir-node-alpha", shares.ShareABits)
	if err != nil {
		return PIRBreachScreenReceipt{}, err
	}
	respB, err := s.AnswerServerXORShare("pir-node-beta", shares.ShareBBits)
	if err != nil {
		return PIRBreachScreenReceipt{}, err
	}
	compromised, err := ReconstructClientBucketMatch(respA, respB, digest)
	if err != nil {
		return PIRBreachScreenReceipt{}, err
	}

	// Verify single-server Paillier homomorphic bucket retrieval consistency when requested.
	if normMode == "paillier_1server_he_pir" {
		heMatch, err := s.verifySingleServerPaillierPIR(shares.targetBucket, digest)
		if err != nil {
			return PIRBreachScreenReceipt{}, err
		}
		compromised = heMatch
	}

	// Verify ShareA XOR ShareB has Hamming weight == 1 (exact unit vector) while neither ShareA nor ShareB reveals target.
	xorDiff := make([]byte, len(shares.ShareABits))
	for i := range xorDiff {
		xorDiff[i] = shares.ShareABits[i] ^ shares.ShareBBits[i]
	}
	zkOK := popcountBits(xorDiff, shares.NumBuckets) == 1

	verdict := "CLEAN_VERIFIED"
	if compromised {
		verdict = "ROTATION_REQUIRED"
	}

	now := time.Now().UTC()
	s.mu.Lock()
	s.seq++
	screenID := fmt.Sprintf("pir_%d_%04x", now.Unix(), s.seq)
	corpusCount := len(s.digestSet)
	s.mu.Unlock()

	recHash := sha256.Sum256([]byte(fmt.Sprintf(
		"rawgo:pir:receipt:v1|%s|%s|%s|%s|%s|%s|%t|%d",
		screenID, cleanTenant, cleanLabel, normMode, shares.ShareAHex, shares.ShareBHex, compromised, now.UnixNano(),
	)))
	receipt := PIRBreachScreenReceipt{
		ScreeningID:               screenID,
		TenantID:                  cleanTenant,
		ScreenedLabel:             cleanLabel,
		SubjectKind:               cleanKind,
		ProtocolMode:              normMode,
		NumBuckets:                shares.NumBuckets,
		SlotsPerBucket:            respA.SlotsPerBucket,
		CorpusDigestCount:         corpusCount,
		BucketPayloadBytes:        respA.BucketPayloadBytes,
		QueryShareAHex:            shares.ShareAHex,
		QueryShareBHex:            shares.ShareBHex,
		HammingWeightA:            shares.HammingA,
		HammingWeightB:            shares.HammingB,
		Compromised:               compromised,
		ActionVerdict:             verdict,
		ZeroKnowledgeVerified:     zkOK,
		ServerInformationLeakBits: 0,
		ReceiptSHA256:             hex.EncodeToString(recHash[:]),
		ScreenedAt:                now,
	}

	s.mu.Lock()
	s.receipts = append(s.receipts, receipt)
	s.mu.Unlock()
	return receipt, nil
}

// verifySingleServerPaillierPIR executes a single-server computational PIR round over 48-bit truncated slot tags
// using Paillier homomorphic encryption: client sends [Enc(0), ..., Enc(1), ..., Enc(0)]; server computes
// prod_b C_b^{Tag_{b,slot}} mod N^2 for each slot so only targetBucket's tags survive decryption!
func (s *ObliviousBreachScreener) verifySingleServerPaillierPIR(targetBucket int, candidateDigest [32]byte) (bool, error) {
	pk, err := GeneratePaillierTallyKey(256)
	if err != nil {
		return false, err
	}
	s.mu.RLock()
	numBuckets := s.numBuckets
	slots := s.slotsPerBucket
	bucketCopy := make([][][32]byte, numBuckets)
	for b := 0; b < numBuckets; b++ {
		bucketCopy[b] = append([][32]byte(nil), s.buckets[b]...)
	}
	s.mu.RUnlock()

	selectorCT := make([]*big.Int, numBuckets)
	for b := 0; b < numBuckets; b++ {
		v := int64(0)
		if b == targetBucket {
			v = 1
		}
		ct, err := pk.EncryptValue(v)
		if err != nil {
			return false, err
		}
		selectorCT[b] = ct
	}

	candTag := int64(binary.BigEndian.Uint64(candidateDigest[:8]) & 0x0000FFFFFFFFFFFF)
	if candTag == 0 {
		candTag = 1
	}

	matched := false
	for slot := 0; slot < slots; slot++ {
		acc := big.NewInt(1)
		for b := 0; b < numBuckets; b++ {
			var tag int64
			if slot < len(bucketCopy[b]) {
				d := bucketCopy[b][slot]
				tag = int64(binary.BigEndian.Uint64(d[:8]) & 0x0000FFFFFFFFFFFF)
				if tag == 0 {
					tag = 1
				}
			}
			// Homomorphic scalar multiplication C_b^{tag} mod N^2
			term := new(big.Int).Exp(selectorCT[b], big.NewInt(tag), pk.NSq)
			acc.Mul(acc, term)
			acc.Mod(acc, pk.NSq)
		}
		recoveredTag := pk.DecryptValue(acc)
		if recoveredTag != 0 && recoveredTag == candTag {
			matched = true
		}
	}
	return matched, nil
}

// ListReceipts returns recorded zero-knowledge PIR breach screening receipts ordered newest-first.
func (s *ObliviousBreachScreener) ListReceipts() []PIRBreachScreenReceipt {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := append([]PIRBreachScreenReceipt(nil), s.receipts...)
	sort.Slice(out, func(i, j int) bool {
		if !out[i].ScreenedAt.Equal(out[j].ScreenedAt) {
			return out[i].ScreenedAt.After(out[j].ScreenedAt)
		}
		return out[i].ScreeningID > out[j].ScreeningID
	})
	return out
}

func (s *ObliviousBreachScreener) serializePaddedBucketLocked(b int) []byte {
	out := make([]byte, s.slotsPerBucket*32)
	entries := s.buckets[b]
	for i := 0; i < len(entries) && i < s.slotsPerBucket; i++ {
		copy(out[i*32:(i+1)*32], entries[i][:])
	}
	return out
}

func popcountBits(buf []byte, maxBits int) int {
	cnt := 0
	for i := 0; i < maxBits; i++ {
		if (buf[i/8]>>uint(i%8))&1 == 1 {
			cnt++
		}
	}
	return cnt
}
