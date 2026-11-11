package compliance

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	ErrSubjectCryptoShredded = errors.New("compliance: subject DEK has been crypto-shredded (GDPR/HIPAA right-to-erasure)")
	ErrInvalidEnvelope       = errors.New("compliance: invalid or tampered subject encrypted envelope")
	ErrTamperedAuditChain    = errors.New("compliance: tamper-evident audit hash chain or bundle signature invalid")
)

type subjectKeyEntry struct {
	SubjectID    string
	KeyVersion   int
	rawKey       []byte // zeroed on CryptoShredSubject
	Shredded     bool
	ShreddedAt   time.Time
	ShredReason  string
	ShredActor   string
	KeyFingerprint string
}

// EncryptedSubjectEnvelope holds ciphertext encrypted under a subject-specific DEK.
type EncryptedSubjectEnvelope struct {
	SubjectID     string `json:"subject_id"`
	KeyVersion    int    `json:"key_version"`
	Purpose       string `json:"purpose"`
	NonceB64      string `json:"nonce_b64"`
	CiphertextB64 string `json:"ciphertext_b64"`
	AADHashHex    string `json:"aad_hash_hex"`
}

// ErasureCertificate is a verifiable proof that a subject's DEK was cryptographically destroyed.
type ErasureCertificate struct {
	CertificateID  string    `json:"certificate_id"`
	SubjectID      string    `json:"subject_id"`
	KeyVersion     int       `json:"key_version"`
	KeyFingerprint string    `json:"key_fingerprint"`
	Reason         string    `json:"reason"`
	Actor          string    `json:"actor"`
	ShreddedAt     time.Time `json:"shredded_at"`
	AuditEntryHash string    `json:"audit_entry_hash"`
}

// AuditLedgerEntry represents an immutable hash-chained compliance event.
type AuditLedgerEntry struct {
	Seq        int       `json:"seq"`
	Timestamp  time.Time `json:"timestamp"`
	EventType  string    `json:"event_type"`
	SubjectID  string    `json:"subject_id,omitempty"`
	Actor      string    `json:"actor"`
	Details    string    `json:"details"`
	PrevHash   string    `json:"prev_hash"`
	EntryHash  string    `json:"entry_hash"`
}

// ComplianceEvidenceBundle is a signed SOC2/HIPAA/GDPR audit package.
type ComplianceEvidenceBundle struct {
	BundleID              string               `json:"bundle_id"`
	TenantID              string               `json:"tenant_id"`
	GeneratedAt           time.Time            `json:"generated_at"`
	ActiveSubjectsCount   int                  `json:"active_subjects_count"`
	ShreddedSubjectsCount int                  `json:"shredded_subjects_count"`
	LineageNodeCount      int                  `json:"lineage_node_count"`
	LineageEdgeCount      int                  `json:"lineage_edge_count"`
	PolicyViolationCount  int                  `json:"policy_violation_count"`
	AuditChainTipHash     string               `json:"audit_chain_tip_hash"`
	AuditEntries          []AuditLedgerEntry   `json:"audit_entries"`
	ErasureCertificates   []ErasureCertificate `json:"erasure_certificates"`
	PublicKeyHex          string               `json:"public_key_hex"`
	SignatureHex          string               `json:"signature_hex"`
}

// Engine manages per-subject crypto-shredding keys, the Data Lineage DAG, and the hash-chained compliance audit ledger.
type Engine struct {
	mu           sync.RWMutex
	tenantID     string
	subjects     map[string]*subjectKeyEntry
	certs        []ErasureCertificate
	auditEntries []AuditLedgerEntry
	lineage      *LineageGraph
	edPub        ed25519.PublicKey
	edPriv       ed25519.PrivateKey
}

// NewEngine creates a new sovereign compliance & crypto-shredding engine.
func NewEngine(tenantID string) (*Engine, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(tenantID) == "" {
		tenantID = "default"
	}
	return &Engine{
		tenantID: strings.TrimSpace(tenantID),
		subjects: make(map[string]*subjectKeyEntry),
		lineage:  NewLineageGraph(),
		edPub:    pub,
		edPriv:   priv,
	}, nil
}

// Lineage returns the Engine's field-level Data Lineage DAG.
func (e *Engine) Lineage() *LineageGraph {
	return e.lineage
}

func (e *Engine) getOrCreateSubjectKeyLocked(subjectID string) (*subjectKeyEntry, error) {
	sub := strings.TrimSpace(subjectID)
	if sub == "" {
		return nil, errors.New("compliance: subjectID is required")
	}
	if existing, ok := e.subjects[sub]; ok {
		if existing.Shredded {
			return nil, ErrSubjectCryptoShredded
		}
		return existing, nil
	}
	raw := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return nil, err
	}
	fp := sha256.Sum256(raw)
	entry := &subjectKeyEntry{
		SubjectID:      sub,
		KeyVersion:     1,
		rawKey:         raw,
		KeyFingerprint: hex.EncodeToString(fp[:16]),
	}
	e.subjects[sub] = entry
	e.appendAuditLocked("subject.dek.provisioned", sub, "system", fmt.Sprintf("keyVersion=%d fp=%s", entry.KeyVersion, entry.KeyFingerprint))
	return entry, nil
}

func computeAAD(subjectID, purpose string, keyVersion int) []byte {
	return []byte(fmt.Sprintf("rawgo-compliance-v1|sub=%s|purpose=%s|ver=%d", strings.TrimSpace(subjectID), strings.TrimSpace(purpose), keyVersion))
}

// EncryptSubjectData encrypts plaintext under the subject's dedicated DEK bound to subjectID + purpose + keyVersion AAD.
func (e *Engine) EncryptSubjectData(subjectID, purpose string, plaintext []byte) (EncryptedSubjectEnvelope, error) {
	e.mu.Lock()
	entry, err := e.getOrCreateSubjectKeyLocked(subjectID)
	if err != nil {
		e.mu.Unlock()
		return EncryptedSubjectEnvelope{}, err
	}
	keyCopy := slices.Clone(entry.rawKey)
	keyVer := entry.KeyVersion
	sub := entry.SubjectID
	e.mu.Unlock()

	block, err := aes.NewCipher(keyCopy)
	if err != nil {
		return EncryptedSubjectEnvelope{}, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return EncryptedSubjectEnvelope{}, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return EncryptedSubjectEnvelope{}, err
	}
	aad := computeAAD(sub, purpose, keyVer)
	aadSum := sha256.Sum256(aad)
	ct := aead.Seal(nil, nonce, plaintext, aad)
	return EncryptedSubjectEnvelope{
		SubjectID:     sub,
		KeyVersion:    keyVer,
		Purpose:       strings.TrimSpace(purpose),
		NonceB64:      base64.RawStdEncoding.EncodeToString(nonce),
		CiphertextB64: base64.RawStdEncoding.EncodeToString(ct),
		AADHashHex:    hex.EncodeToString(aadSum[:]),
	}, nil
}

// DecryptSubjectData decrypts an EncryptedSubjectEnvelope. If the subject has been crypto-shredded,
// it immediately returns ErrSubjectCryptoShredded.
func (e *Engine) DecryptSubjectData(env EncryptedSubjectEnvelope) ([]byte, error) {
	e.mu.RLock()
	entry, ok := e.subjects[strings.TrimSpace(env.SubjectID)]
	if !ok {
		e.mu.RUnlock()
		return nil, ErrInvalidEnvelope
	}
	if entry.Shredded || len(entry.rawKey) == 0 {
		e.mu.RUnlock()
		return nil, ErrSubjectCryptoShredded
	}
	keyCopy := slices.Clone(entry.rawKey)
	e.mu.RUnlock()

	block, err := aes.NewCipher(keyCopy)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce, err := base64.RawStdEncoding.DecodeString(env.NonceB64)
	if err != nil || len(nonce) != aead.NonceSize() {
		return nil, ErrInvalidEnvelope
	}
	ct, err := base64.RawStdEncoding.DecodeString(env.CiphertextB64)
	if err != nil {
		return nil, ErrInvalidEnvelope
	}
	aad := computeAAD(env.SubjectID, env.Purpose, env.KeyVersion)
	pt, err := aead.Open(nil, nonce, ct, aad)
	if err != nil {
		return nil, ErrInvalidEnvelope
	}
	return pt, nil
}

// CryptoShredSubject permanently destroys and zeroes the subject's DEK, rendering all historical
// ciphertexts (including backups and WAL logs) unrecoverable, and emits an ErasureCertificate.
func (e *Engine) CryptoShredSubject(subjectID, reason, actor string) (ErasureCertificate, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	sub := strings.TrimSpace(subjectID)
	entry, ok := e.subjects[sub]
	if !ok {
		// Create and immediately shred a tombstone so future encryptions are also blocked
		var err error
		entry, err = e.getOrCreateSubjectKeyLocked(sub)
		if err != nil {
			return ErasureCertificate{}, err
		}
	}
	if entry.Shredded {
		for _, c := range e.certs {
			if c.SubjectID == sub {
				return c, nil
			}
		}
	}

	// Zeroize raw key bytes in memory
	clear(entry.rawKey)
	entry.rawKey = nil
	entry.Shredded = true
	entry.ShreddedAt = time.Now().UTC()
	entry.ShredReason = strings.TrimSpace(reason)
	entry.ShredActor = strings.TrimSpace(actor)

	auditEntry := e.appendAuditLocked(
		"subject.crypto_shredded",
		sub,
		entry.ShredActor,
		fmt.Sprintf("reason=%q fp=%s ver=%d", entry.ShredReason, entry.KeyFingerprint, entry.KeyVersion),
	)
	cert := ErasureCertificate{
		CertificateID:  "eras-" + auditEntry.EntryHash[:16],
		SubjectID:      sub,
		KeyVersion:     entry.KeyVersion,
		KeyFingerprint: entry.KeyFingerprint,
		Reason:         entry.ShredReason,
		Actor:          entry.ShredActor,
		ShreddedAt:     entry.ShreddedAt,
		AuditEntryHash: auditEntry.EntryHash,
	}
	e.certs = append(e.certs, cert)
	return cert, nil
}

func (e *Engine) appendAuditLocked(eventType, subjectID, actor, details string) AuditLedgerEntry {
	seq := len(e.auditEntries) + 1
	prevHash := "GENESIS"
	if len(e.auditEntries) > 0 {
		prevHash = e.auditEntries[len(e.auditEntries)-1].EntryHash
	}
	now := time.Now().UTC()
	entry := AuditLedgerEntry{
		Seq:       seq,
		Timestamp: now,
		EventType: eventType,
		SubjectID: subjectID,
		Actor:     actor,
		Details:   details,
		PrevHash:  prevHash,
	}
	entry.EntryHash = computeAuditEntryHash(entry)
	e.auditEntries = append(e.auditEntries, entry)
	return entry
}

func computeAuditEntryHash(a AuditLedgerEntry) string {
	payload := fmt.Sprintf("seq=%d|ts=%s|evt=%s|sub=%s|actor=%s|det=%s|prev=%s",
		a.Seq, a.Timestamp.Format(time.RFC3339Nano), a.EventType, a.SubjectID, a.Actor, a.Details, a.PrevHash)
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// GenerateEvidenceBundle produces an Ed25519-signed SOC2/HIPAA/GDPR ComplianceEvidenceBundle.
func (e *Engine) GenerateEvidenceBundle() ComplianceEvidenceBundle {
	e.mu.RLock()
	activeCount := 0
	shreddedCount := 0
	for _, s := range e.subjects {
		if s.Shredded {
			shreddedCount++
		} else {
			activeCount++
		}
	}
	entries := slices.Clone(e.auditEntries)
	certs := slices.Clone(e.certs)
	tipHash := "GENESIS"
	if len(entries) > 0 {
		tipHash = entries[len(entries)-1].EntryHash
	}
	tenant := e.tenantID
	pubHex := hex.EncodeToString(e.edPub)
	priv := e.edPriv
	e.mu.RUnlock()

	nodes, edges, violations := e.lineage.Counts()
	now := time.Now().UTC()
	b := ComplianceEvidenceBundle{
		BundleID:              "evid-" + tipHash[:min(12, len(tipHash))],
		TenantID:              tenant,
		GeneratedAt:           now,
		ActiveSubjectsCount:   activeCount,
		ShreddedSubjectsCount: shreddedCount,
		LineageNodeCount:      nodes,
		LineageEdgeCount:      edges,
		PolicyViolationCount:  violations,
		AuditChainTipHash:     tipHash,
		AuditEntries:          entries,
		ErasureCertificates:   certs,
		PublicKeyHex:          pubHex,
	}
	sig := ed25519.Sign(priv, canonicalBundlePayload(b))
	b.SignatureHex = hex.EncodeToString(sig)
	return b
}

func canonicalBundlePayload(b ComplianceEvidenceBundle) []byte {
	return []byte(fmt.Sprintf("BUNDLE-V1|id=%s|tenant=%s|active=%d|shred=%d|nodes=%d|edges=%d|viol=%d|tip=%s|entries=%d",
		b.BundleID, b.TenantID, b.ActiveSubjectsCount, b.ShreddedSubjectsCount,
		b.LineageNodeCount, b.LineageEdgeCount, b.PolicyViolationCount, b.AuditChainTipHash, len(b.AuditEntries)))
}

// VerifyEvidenceBundle verifies both the unbroken SHA-256 hash chain of all AuditEntries and the Ed25519 signature.
func VerifyEvidenceBundle(b ComplianceEvidenceBundle) error {
	prev := "GENESIS"
	for i, entry := range b.AuditEntries {
		if entry.Seq != i+1 || entry.PrevHash != prev {
			return fmt.Errorf("%w: broken chain link at seq %d", ErrTamperedAuditChain, entry.Seq)
		}
		if computeAuditEntryHash(entry) != entry.EntryHash {
			return fmt.Errorf("%w: entry hash mismatch at seq %d", ErrTamperedAuditChain, entry.Seq)
		}
		prev = entry.EntryHash
	}
	if b.AuditChainTipHash != prev {
		return fmt.Errorf("%w: tip hash mismatch", ErrTamperedAuditChain)
	}
	pubBytes, err := hex.DecodeString(b.PublicKeyHex)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return ErrTamperedAuditChain
	}
	sigBytes, err := hex.DecodeString(b.SignatureHex)
	if err != nil || !ed25519.Verify(ed25519.PublicKey(pubBytes), canonicalBundlePayload(b), sigBytes) {
		return ErrTamperedAuditChain
	}
	return nil
}
