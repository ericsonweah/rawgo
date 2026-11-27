package fhe

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	// ErrUnknownMeteringTenant is returned when a tenant keyring has not been initialized.
	ErrUnknownMeteringTenant = errors.New("fhe: tenant blind metering keypair not initialized")
	// ErrInvalidMeteringEnvelope is returned when an encrypted host counter fails envelope or Z_{N^2}* checks.
	ErrInvalidMeteringEnvelope = errors.New("fhe: invalid homomorphic metering ciphertext envelope")
)

// BlindTariffSchedule defines minor-currency unit weights applied homomorphically via ScalarMul + AddPlaintext.
type BlindTariffSchedule struct {
	BasePlatformFeeMinor   int64 `json:"base_platform_fee_minor"`
	PerComputeMinuteMinor  int64 `json:"per_compute_minute_minor"`
	PerEgressGBMinor       int64 `json:"per_egress_gb_minor"`
	PerTenThousandReqMinor int64 `json:"per_10k_requests_minor"`
}

// DefaultBlindTariffSchedule returns a deterministic integer tariff schedule in minor currency units (cents).
func DefaultBlindTariffSchedule() BlindTariffSchedule {
	return BlindTariffSchedule{
		BasePlatformFeeMinor:   2900, // $29.00 base
		PerComputeMinuteMinor:  2,    // $0.02 / compute-min
		PerEgressGBMinor:       9,    // $0.09 / GB
		PerTenThousandReqMinor: 4,    // $0.04 / 10k reqs
	}
}

// BlindHostUsagePlaintext holds raw host resource counters encrypted locally on HostAgent before transmission.
type BlindHostUsagePlaintext struct {
	HostID          string `json:"host_id"`
	EpochID         string `json:"epoch_id"`
	ComputeMinutes  int64  `json:"compute_minutes"`
	EgressGB        int64  `json:"egress_gb"`
	TenThousandReqs int64  `json:"ten_thousand_reqs"`
}

// EncryptedHostUsageEnvelope carries Paillier ciphertexts over Z_{N^2}* with zero plaintext counter values.
type EncryptedHostUsageEnvelope struct {
	EnvelopeID          string    `json:"envelope_id"`
	TenantID            string    `json:"tenant_id"`
	HostID              string    `json:"host_id"`
	EpochID             string    `json:"epoch_id"`
	KeyFingerprint      string    `json:"key_fingerprint"`
	EncComputeHex       string    `json:"enc_compute_hex"`
	EncEgressHex        string    `json:"enc_egress_hex"`
	EncRequestsHex      string    `json:"enc_requests_hex"`
	EnvelopeDigestSHA   string    `json:"envelope_digest_sha256"`
	EncryptedAt         time.Time `json:"encrypted_at"`
}

// EncryptedBillingAggregate holds rerandomized homomorphic sum ciphertexts computed by an untrusted aggregator.
type EncryptedBillingAggregate struct {
	TenantID              string              `json:"tenant_id"`
	KeyFingerprint        string              `json:"key_fingerprint"`
	KeyBitLen             int                 `json:"key_bit_len"`
	EnvelopesAggregated   int                 `json:"envelopes_aggregated"`
	HostsContributing     []string            `json:"hosts_contributing"`
	Tariff                BlindTariffSchedule `json:"tariff"`
	AggComputeCipherHex   string              `json:"agg_compute_cipher_hex"`
	AggEgressCipherHex    string              `json:"agg_egress_cipher_hex"`
	AggRequestsCipherHex  string              `json:"agg_requests_cipher_hex"`
	AggInvoiceCipherHex   string              `json:"agg_invoice_cipher_hex"`
	TranscriptDigestSHA   string              `json:"transcript_digest_sha256"`
	ComputedAt            time.Time           `json:"computed_at"`
}

// UnsealedBillingSettlement holds the threshold/owner-decrypted aggregate totals and algebraic verification proof.
type UnsealedBillingSettlement struct {
	TenantID             string    `json:"tenant_id"`
	KeyFingerprint       string    `json:"key_fingerprint"`
	EnvelopesAggregated  int       `json:"envelopes_aggregated"`
	TotalComputeMinutes  int64     `json:"total_compute_minutes"`
	TotalEgressGB        int64     `json:"total_egress_gb"`
	TotalTenThousandReqs int64     `json:"total_ten_thousand_reqs"`
	TotalInvoiceMinor    int64     `json:"total_invoice_minor"`
	HomomorphicVerified  bool      `json:"homomorphic_verified"`
	TranscriptDigestSHA  string    `json:"transcript_digest_sha256"`
	UnsealedAt           time.Time `json:"unsealed_at"`
}

// PublicKeyFingerprint computes a deterministic SHA-256 hex fingerprint over Paillier modulus N.
func PublicKeyFingerprint(pk *PublicKey) string {
	if pk == nil || pk.N == nil {
		return ""
	}
	sum := sha256.Sum256([]byte("rawgo-fhe-paillier-pk-v1:" + pk.N.Text(16)))
	return hex.EncodeToString(sum[:16])
}

func computeMeteringEnvelopeDigest(tenantID, hostID, epochID, keyFP, c1, c2, c3 string) string {
	mac := hmac.New(sha256.New, []byte("rawgo-fhe-blind-envelope-v1:"+keyFP))
	fmt.Fprintf(mac, "%s|%s|%s|%s|%s|%s", tenantID, hostID, epochID, c1, c2, c3)
	return hex.EncodeToString(mac.Sum(nil))
}

// EncryptHostUsageSample encrypts host metering counters using ONLY the tenant's Paillier PublicKey.
func EncryptHostUsageSample(pk *PublicKey, tenantID string, sample BlindHostUsagePlaintext) (EncryptedHostUsageEnvelope, error) {
	if pk == nil || pk.N == nil || pk.NSq == nil {
		return EncryptedHostUsageEnvelope{}, ErrInvalidCiphertext
	}
	if sample.ComputeMinutes < 0 || sample.EgressGB < 0 || sample.TenThousandReqs < 0 {
		return EncryptedHostUsageEnvelope{}, errors.New("fhe: metering counters must be non-negative")
	}
	cComp, err := Encrypt(pk, sample.ComputeMinutes)
	if err != nil {
		return EncryptedHostUsageEnvelope{}, err
	}
	cEg, err := Encrypt(pk, sample.EgressGB)
	if err != nil {
		return EncryptedHostUsageEnvelope{}, err
	}
	cReq, err := Encrypt(pk, sample.TenThousandReqs)
	if err != nil {
		return EncryptedHostUsageEnvelope{}, err
	}

	tID := strings.TrimSpace(tenantID)
	hID := strings.TrimSpace(sample.HostID)
	if hID == "" {
		hID = "host-default"
	}
	epID := strings.TrimSpace(sample.EpochID)
	if epID == "" {
		epID = fmt.Sprintf("epoch-%d", time.Now().UTC().UnixNano())
	}
	fp := PublicKeyFingerprint(pk)
	dig := computeMeteringEnvelopeDigest(tID, hID, epID, fp, cComp.Hex(), cEg.Hex(), cReq.Hex())
	return EncryptedHostUsageEnvelope{
		EnvelopeID:          "fheenv_" + dig[:16],
		TenantID:            tID,
		HostID:              hID,
		EpochID:             epID,
		KeyFingerprint:      fp,
		EncComputeHex:       cComp.Hex(),
		EncEgressHex:        cEg.Hex(),
		EncRequestsHex:      cReq.Hex(),
		EnvelopeDigestSHA:   dig,
		EncryptedAt:         time.Now().UTC(),
	}, nil
}

// VerifyMeteringEnvelope checks envelope integrity and confirms all ciphertexts lie within Z_{N^2}*.
func VerifyMeteringEnvelope(pk *PublicKey, env EncryptedHostUsageEnvelope) error {
	if pk == nil || pk.NSq == nil {
		return ErrInvalidMeteringEnvelope
	}
	fp := PublicKeyFingerprint(pk)
	if env.KeyFingerprint != fp {
		return ErrInvalidMeteringEnvelope
	}
	expected := computeMeteringEnvelopeDigest(
		env.TenantID,
		env.HostID,
		env.EpochID,
		fp,
		env.EncComputeHex,
		env.EncEgressHex,
		env.EncRequestsHex,
	)
	if !hmac.Equal([]byte(expected), []byte(env.EnvelopeDigestSHA)) {
		return ErrInvalidMeteringEnvelope
	}
	for _, rawHex := range []string{env.EncComputeHex, env.EncEgressHex, env.EncRequestsHex} {
		ct, err := ParseCiphertextHex(rawHex)
		if err != nil || ct.C.Cmp(pk.NSq) >= 0 {
			return ErrInvalidMeteringEnvelope
		}
	}
	return nil
}

type tenantBlindMeteringSlot struct {
	keyPair   *KeyPair
	tariff    BlindTariffSchedule
	envelopes []EncryptedHostUsageEnvelope
	lastUnseal *UnsealedBillingSettlement
}

// BlindBillingEngine coordinates tenant Paillier keys, untrusted homomorphic ciphertext aggregation,
// and authorized aggregate-only settlement decryption without inspecting individual host usage plaintexts.
type BlindBillingEngine struct {
	mu      sync.RWMutex
	bitLen  int
	tenants map[string]*tenantBlindMeteringSlot
}

// NewBlindBillingEngine constructs a concurrency-safe Paillier blind metering coordinator.
func NewBlindBillingEngine(defaultBits int) *BlindBillingEngine {
	if defaultBits < 256 {
		defaultBits = 512
	}
	return &BlindBillingEngine{
		bitLen:  defaultBits,
		tenants: make(map[string]*tenantBlindMeteringSlot),
	}
}

// EnsureTenantKey initializes or updates a tenant's Paillier keypair and tariff schedule, returning only the PublicKey.
func (e *BlindBillingEngine) EnsureTenantKey(tenantID string, bits int, tariff *BlindTariffSchedule, rotate bool) (*PublicKey, BlindTariffSchedule, error) {
	tID := strings.TrimSpace(tenantID)
	if tID == "" {
		return nil, BlindTariffSchedule{}, errors.New("fhe: tenant_id required")
	}
	if bits < 256 {
		bits = e.bitLen
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	slot, exists := e.tenants[tID]
	if !exists || rotate {
		kp, err := GenerateKeyPair(bits)
		if err != nil {
			return nil, BlindTariffSchedule{}, err
		}
		sched := DefaultBlindTariffSchedule()
		if exists {
			sched = slot.tariff
		}
		slot = &tenantBlindMeteringSlot{
			keyPair: kp,
			tariff:  sched,
		}
		e.tenants[tID] = slot
	}
	if tariff != nil {
		if tariff.BasePlatformFeeMinor >= 0 {
			slot.tariff.BasePlatformFeeMinor = tariff.BasePlatformFeeMinor
		}
		if tariff.PerComputeMinuteMinor > 0 {
			slot.tariff.PerComputeMinuteMinor = tariff.PerComputeMinuteMinor
		}
		if tariff.PerEgressGBMinor > 0 {
			slot.tariff.PerEgressGBMinor = tariff.PerEgressGBMinor
		}
		if tariff.PerTenThousandReqMinor > 0 {
			slot.tariff.PerTenThousandReqMinor = tariff.PerTenThousandReqMinor
		}
	}
	return slot.keyPair.Public, slot.tariff, nil
}

// SubmitEncryptedEnvelope validates and appends an encrypted host usage envelope without decrypting it.
func (e *BlindBillingEngine) SubmitEncryptedEnvelope(env EncryptedHostUsageEnvelope) (EncryptedBillingAggregate, error) {
	e.mu.Lock()
	slot, ok := e.tenants[strings.TrimSpace(env.TenantID)]
	if !ok {
		e.mu.Unlock()
		return EncryptedBillingAggregate{}, ErrUnknownMeteringTenant
	}
	if err := VerifyMeteringEnvelope(slot.keyPair.Public, env); err != nil {
		e.mu.Unlock()
		return EncryptedBillingAggregate{}, err
	}
	slot.envelopes = append(slot.envelopes, env)
	if len(slot.envelopes) > 64 {
		slot.envelopes = slot.envelopes[len(slot.envelopes)-64:]
	}
	e.mu.Unlock()
	return e.ComputeBlindAggregate(env.TenantID)
}

// ComputeBlindAggregate homomorphically sums all encrypted envelopes and computes the encrypted linear invoice
// using ONLY the tenant's PublicKey (zero access to PrivateKey Lambda/Mu).
func (e *BlindBillingEngine) ComputeBlindAggregate(tenantID string) (EncryptedBillingAggregate, error) {
	e.mu.RLock()
	slot, ok := e.tenants[strings.TrimSpace(tenantID)]
	if !ok {
		e.mu.RUnlock()
		return EncryptedBillingAggregate{}, ErrUnknownMeteringTenant
	}
	pk := slot.keyPair.Public
	tariff := slot.tariff
	envs := append([]EncryptedHostUsageEnvelope(nil), slot.envelopes...)
	e.mu.RUnlock()

	zeroComp, err := Encrypt(pk, 0)
	if err != nil {
		return EncryptedBillingAggregate{}, err
	}
	zeroEg, err := Encrypt(pk, 0)
	if err != nil {
		return EncryptedBillingAggregate{}, err
	}
	zeroReq, err := Encrypt(pk, 0)
	if err != nil {
		return EncryptedBillingAggregate{}, err
	}

	sumComp := zeroComp
	sumEg := zeroEg
	sumReq := zeroReq
	hostSet := make(map[string]bool)

	for _, env := range envs {
		c1, _ := ParseCiphertextHex(env.EncComputeHex)
		c2, _ := ParseCiphertextHex(env.EncEgressHex)
		c3, _ := ParseCiphertextHex(env.EncRequestsHex)
		sumComp = AddCiphertexts(pk, sumComp, c1)
		sumEg = AddCiphertexts(pk, sumEg, c2)
		sumReq = AddCiphertexts(pk, sumReq, c3)
		hostSet[env.HostID] = true
	}

	// Homomorphic linear tariff combination:
	// E(Invoice) = E(sumComp)*rateComp + E(sumEg)*rateEg + E(sumReq)*rateReq + BasePlatformFeeMinor
	invCT, err := LinearCombination(
		pk,
		[]*Ciphertext{sumComp, sumEg, sumReq},
		[]int64{tariff.PerComputeMinuteMinor, tariff.PerEgressGBMinor, tariff.PerTenThousandReqMinor},
		tariff.BasePlatformFeeMinor,
	)
	if err != nil {
		return EncryptedBillingAggregate{}, err
	}

	// Re-randomize aggregate ciphertexts so blinding factors cannot be correlated to individual envelopes
	sumComp, _ = Rerandomize(pk, sumComp)
	sumEg, _ = Rerandomize(pk, sumEg)
	sumReq, _ = Rerandomize(pk, sumReq)
	invCT, _ = Rerandomize(pk, invCT)

	hosts := make([]string, 0, len(hostSet))
	for h := range hostSet {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)

	fp := PublicKeyFingerprint(pk)
	th := sha256.New()
	fmt.Fprintf(th, "rawgo-fhe-agg-v1|%s|%s|%d|%s|%s|%s|%s",
		tenantID, fp, len(envs), sumComp.Hex(), sumEg.Hex(), sumReq.Hex(), invCT.Hex())
	transcriptSHA := hex.EncodeToString(th.Sum(nil))

	return EncryptedBillingAggregate{
		TenantID:             strings.TrimSpace(tenantID),
		KeyFingerprint:       fp,
		KeyBitLen:            pk.BitLen,
		EnvelopesAggregated:  len(envs),
		HostsContributing:    hosts,
		Tariff:               tariff,
		AggComputeCipherHex:  sumComp.Hex(),
		AggEgressCipherHex:   sumEg.Hex(),
		AggRequestsCipherHex: sumReq.Hex(),
		AggInvoiceCipherHex:  invCT.Hex(),
		TranscriptDigestSHA:  transcriptSHA,
		ComputedAt:           time.Now().UTC(),
	}, nil
}

// UnsealAggregateSettlement decrypts ONLY the homomorphically aggregated totals and verifies algebraic tariff conservation.
func (e *BlindBillingEngine) UnsealAggregateSettlement(tenantID string) (UnsealedBillingSettlement, EncryptedBillingAggregate, error) {
	agg, err := e.ComputeBlindAggregate(tenantID)
	if err != nil {
		return UnsealedBillingSettlement{}, EncryptedBillingAggregate{}, err
	}

	e.mu.Lock()
	slot, ok := e.tenants[strings.TrimSpace(tenantID)]
	if !ok {
		e.mu.Unlock()
		return UnsealedBillingSettlement{}, EncryptedBillingAggregate{}, ErrUnknownMeteringTenant
	}
	sk := slot.keyPair.Private
	tariff := slot.tariff
	e.mu.Unlock()

	cComp, _ := ParseCiphertextHex(agg.AggComputeCipherHex)
	cEg, _ := ParseCiphertextHex(agg.AggEgressCipherHex)
	cReq, _ := ParseCiphertextHex(agg.AggRequestsCipherHex)
	cInv, _ := ParseCiphertextHex(agg.AggInvoiceCipherHex)

	totComp, err := Decrypt(sk, cComp)
	if err != nil {
		return UnsealedBillingSettlement{}, agg, err
	}
	totEg, err := Decrypt(sk, cEg)
	if err != nil {
		return UnsealedBillingSettlement{}, agg, err
	}
	totReq, err := Decrypt(sk, cReq)
	if err != nil {
		return UnsealedBillingSettlement{}, agg, err
	}
	totInv, err := Decrypt(sk, cInv)
	if err != nil {
		return UnsealedBillingSettlement{}, agg, err
	}

	expectedInv := tariff.BasePlatformFeeMinor +
		totComp*tariff.PerComputeMinuteMinor +
		totEg*tariff.PerEgressGBMinor +
		totReq*tariff.PerTenThousandReqMinor

	settlement := UnsealedBillingSettlement{
		TenantID:             agg.TenantID,
		KeyFingerprint:       agg.KeyFingerprint,
		EnvelopesAggregated:  agg.EnvelopesAggregated,
		TotalComputeMinutes:  totComp,
		TotalEgressGB:        totEg,
		TotalTenThousandReqs: totReq,
		TotalInvoiceMinor:    totInv,
		HomomorphicVerified:  totInv == expectedInv,
		TranscriptDigestSHA:  agg.TranscriptDigestSHA,
		UnsealedAt:           time.Now().UTC(),
	}

	e.mu.Lock()
	if cur, exists := e.tenants[strings.TrimSpace(tenantID)]; exists {
		cp := settlement
		cur.lastUnseal = &cp
	}
	e.mu.Unlock()
	return settlement, agg, nil
}

// Envelopes returns a copy of encrypted host envelopes stored for tenantID (ciphertexts only).
func (e *BlindBillingEngine) Envelopes(tenantID string) []EncryptedHostUsageEnvelope {
	e.mu.RLock()
	defer e.mu.RUnlock()
	slot, ok := e.tenants[strings.TrimSpace(tenantID)]
	if !ok {
		return nil
	}
	out := make([]EncryptedHostUsageEnvelope, len(slot.envelopes))
	copy(out, slot.envelopes)
	return out
}
