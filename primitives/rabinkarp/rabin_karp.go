// Package rabinkarp implements Karp & Rabin's (1987, IBM J. Res. Dev. 31(2):249-260)
// O(N + M) modular polynomial rolling-hash stream scanner over Mersenne prime
// q = 2^61 - 1 with Las Vegas exact byte-by-byte collision verification.
package rabinkarp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"sort"
	"strings"
)

const (
	mersennePrime61 uint64 = (uint64(1) << 61) - 1
	rollingRadixB   uint64 = 257
	auditModulusQ   uint64 = 997
)

// ChunkSignature defines one release or supervision signature hashed by Karp-Rabin.
type ChunkSignature struct {
	SigID      string `json:"sig_id"`
	Pattern    string `json:"pattern"`
	Severity   string `json:"severity"` // "CLEAN_CHUNK", "SUSPICIOUS_DRIFT", "CRITICAL_TAMPER"
	RiskWeight int    `json:"risk_weight"`
}

// RabinKarpSpec configures a Karp-Rabin modular rolling-hash certification run.
type RabinKarpSpec struct {
	ScannerName string           `json:"scanner_name"`
	Preset      string           `json:"preset"`
	RiskCap     int              `json:"risk_cap"`
	Signatures  []ChunkSignature `json:"signatures"`
	ChunkStream string           `json:"chunk_stream"`
}

// RabinKarpHit records one Las Vegas-verified match and its 61-bit Mersenne rolling fingerprint.
type RabinKarpHit struct {
	HitIndex          int    `json:"hit_index"`
	SigID             string `json:"sig_id"`
	Pattern           string `json:"pattern"`
	Severity          string `json:"severity"`
	StartByteOffset   int    `json:"start_byte_offset"`
	EndByteOffset     int    `json:"end_byte_offset"`
	FingerprintHex61  string `json:"fingerprint_hex_61"`
	ClampedOffsetPct  int    `json:"clamped_offset_pct"`
}

// RabinKarpReport summarizes a Karp-Rabin modular rolling-hash & Las Vegas verification proof.
type RabinKarpReport struct {
	ProofID                   string         `json:"proof_id"`
	ScannerName               string         `json:"scanner_name"`
	Preset                    string         `json:"preset"`
	SignaturesCount           int            `json:"signatures_count"`
	StreamBytesN              int            `json:"stream_bytes_n"`
	RollingWindowUpdates      int            `json:"rolling_window_updates"`
	Mersenne61SpuriousHits    int            `json:"mersenne_61_spurious_hits"`
	AuditMod997SpuriousHits   int            `json:"audit_mod_997_spurious_hits"`
	LasVegasExactChecks       int            `json:"las_vegas_exact_checks"`
	TotalVerifiedMatches      int            `json:"total_verified_matches"`
	SuspiciousDriftMatches    int            `json:"suspicious_drift_matches"`
	CriticalTamperMatches     int            `json:"critical_tamper_matches"`
	WeightedRiskScore         int            `json:"weighted_risk_score"`
	RiskCap                   int            `json:"risk_cap"`
	RiskUtilizationPct        float64        `json:"risk_utilization_pct"`
	ClampedRiskRingPct        int            `json:"clamped_risk_ring_pct"`
	RollingHornerExactOK      bool           `json:"rolling_horner_exact_ok"`
	LasVegasOracleAgreementOK bool           `json:"las_vegas_oracle_agreement_ok"`
	AssuranceScorePct         int            `json:"assurance_score_pct"`
	Diagnostic                string         `json:"diagnostic"`
	Matches                   []RabinKarpHit `json:"matches"`
	Verdict                   string         `json:"verdict"`
	GateRabinKarpSafe         bool           `json:"gate_rabin_karp_safe"`
	ProofDigestSHA256         string         `json:"proof_digest_sha256"`
}

func addMod61(a, b uint64) uint64 {
	s := a + b
	if s >= mersennePrime61 {
		s -= mersennePrime61
	}
	return s
}

func subMod61(a, b uint64) uint64 {
	if a >= b {
		return a - b
	}
	return mersennePrime61 - (b - a)
}

func mulMod61(a, b uint64) uint64 {
	hi, lo := bits.Mul64(a, b)
	bot := lo & mersennePrime61
	top := (hi << 3) | (lo >> 61)
	s := top + bot
	if s >= mersennePrime61 {
		s -= mersennePrime61
	}
	if s >= mersennePrime61 {
		s -= mersennePrime61
	}
	return s
}

func hornerHash61(s string) uint64 {
	var h uint64
	for i := 0; i < len(s); i++ {
		h = addMod61(mulMod61(h, rollingRadixB), uint64(s[i])+1)
	}
	return h
}

// PresetRabinKarpSpec returns one of three deterministic Karp-Rabin stream scenarios.
func PresetRabinKarpSpec(preset, scannerName string) RabinKarpSpec {
	name := strings.TrimSpace(scannerName)
	if name == "" {
		name = "rabin-karp-mersenne61-v61"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_rabin_karp_rolling_stream_clean"
	}

	sigs := []ChunkSignature{
		{SigID: "rk-manifest-ok", Pattern: "rk_manifest_ok", Severity: "CLEAN_CHUNK", RiskWeight: 4},
		{SigID: "rk-merkle-sync", Pattern: "rk_merkle_sync", Severity: "CLEAN_CHUNK", RiskWeight: 4},
		{SigID: "rk-drift-warn", Pattern: "rk_drift_warn", Severity: "SUSPICIOUS_DRIFT", RiskWeight: 18},
		{SigID: "rk-repack-warn", Pattern: "rk_repack_warn", Severity: "SUSPICIOUS_DRIFT", RiskWeight: 18},
		{SigID: "rk-sig-forged", Pattern: "rk_sig_forged", Severity: "CRITICAL_TAMPER", RiskWeight: 34},
		{SigID: "rk-elf-tamper", Pattern: "rk_elf_tamper", Severity: "CRITICAL_TAMPER", RiskWeight: 34},
	}

	switch p {
	case "collision_dense_advisory_stream_near_cap_warn":
		return RabinKarpSpec{
			ScannerName: name,
			Preset:      p,
			RiskCap:     40,
			Signatures:  sigs,
			ChunkStream: "chunk=01 hdr=rk_manifest_ok note=rk_drift_warn pad=collision_probe_window_997 retry=rk_repack_warn tail=end",
		}

	case "critical_tampered_chunk_signature_breach":
		return RabinKarpSpec{
			ScannerName: name,
			Preset:      p,
			RiskCap:     40,
			Signatures:  sigs,
			ChunkStream: "chunk=02 alert=rk_sig_forged bin=rk_elf_tamper drift=rk_drift_warn halt=true",
		}

	default:
		return RabinKarpSpec{
			ScannerName: name,
			Preset:      "certified_rabin_karp_rolling_stream_clean",
			RiskCap:     40,
			Signatures:  sigs,
			ChunkStream: "chunk=00 hdr=rk_manifest_ok root=rk_merkle_sync epoch=6101 verify=las_vegas_exact status=clean",
		}
	}
}

// CertifyRabinKarp executes Karp-Rabin O(N+M) rolling-hash scanning with Las Vegas verification.
func CertifyRabinKarp(spec RabinKarpSpec) (*RabinKarpReport, error) {
	name := strings.TrimSpace(spec.ScannerName)
	if name == "" {
		return nil, errors.New("rabinkarp: scanner_name is required")
	}
	if len(spec.Signatures) < 1 {
		return nil, errors.New("rabinkarp: at least 1 signature is required")
	}
	if spec.RiskCap < 1 {
		return nil, errors.New("rabinkarp: risk_cap must be >= 1")
	}

	stream := spec.ChunkStream
	n := len(stream)

	rollingUpdates := 0
	spurious61 := 0
	spurious997 := 0
	lasVegasChecks := 0
	hornerExactOK := true

	var matches []RabinKarpHit
	warnHits := 0
	critHits := 0
	riskScore := 0

	var rkKeys, naiveKeys []string

	for idx, sig := range spec.Signatures {
		pat := sig.Pattern
		m := len(pat)
		if m < 1 {
			return nil, fmt.Errorf("rabinkarp: empty pattern at index %d", idx)
		}

		for i := 0; i+m <= n; i++ {
			if stream[i:i+m] == pat {
				naiveKeys = append(naiveKeys, fmt.Sprintf("%s@%d", sig.SigID, i))
			}
		}
		if m > n {
			continue
		}

		patHash61 := hornerHash61(pat)
		powB61 := uint64(1)
		for i := 0; i < m-1; i++ {
			powB61 = mulMod61(powB61, rollingRadixB)
		}

		var patHash997, winHash997 uint64
		powB997 := uint64(1)
		for i := 0; i < m-1; i++ {
			powB997 = (powB997 * rollingRadixB) % auditModulusQ
		}
		for i := 0; i < m; i++ {
			patHash997 = (patHash997*rollingRadixB + uint64(pat[i]) + 1) % auditModulusQ
			winHash997 = (winHash997*rollingRadixB + uint64(stream[i]) + 1) % auditModulusQ
		}

		winHash61 := hornerHash61(stream[:m])

		for s := 0; s+m <= n; s++ {
			// Verify rolling recurrence against fresh Horner evaluation
			if s <= 8 || s%7 == 0 {
				if winHash61 != hornerHash61(stream[s:s+m]) {
					hornerExactOK = false
				}
			}

			if winHash997 == patHash997 && stream[s:s+m] != pat {
				spurious997++
			}

			if winHash61 == patHash61 {
				lasVegasChecks++
				if stream[s:s+m] == pat {
					pct := 0
					if n > 0 {
						pct = max(0, min(100, int(math.Round(float64(s+m)*100.0/float64(n)))))
					}
					if sig.Severity == "SUSPICIOUS_DRIFT" {
						warnHits++
					} else if sig.Severity == "CRITICAL_TAMPER" {
						critHits++
					}
					riskScore += sig.RiskWeight
					rkKeys = append(rkKeys, fmt.Sprintf("%s@%d", sig.SigID, s))
					matches = append(matches, RabinKarpHit{
						HitIndex:         len(matches),
						SigID:            sig.SigID,
						Pattern:          pat,
						Severity:         sig.Severity,
						StartByteOffset:  s,
						EndByteOffset:    s + m - 1,
						FingerprintHex61: fmt.Sprintf("0x%016x", patHash61),
						ClampedOffsetPct: pct,
					})
				} else {
					spurious61++
				}
			}

			if s+m < n {
				lead61 := mulMod61(uint64(stream[s])+1, powB61)
				rem61 := subMod61(winHash61, lead61)
				winHash61 = addMod61(mulMod61(rem61, rollingRadixB), uint64(stream[s+m])+1)

				lead997 := ((uint64(stream[s]) + 1) * powB997) % auditModulusQ
				rem997 := (winHash997 + auditModulusQ - lead997) % auditModulusQ
				winHash997 = (rem997*rollingRadixB + uint64(stream[s+m]) + 1) % auditModulusQ
				rollingUpdates++
			}
		}
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].StartByteOffset != matches[j].StartByteOffset {
			return matches[i].StartByteOffset < matches[j].StartByteOffset
		}
		return matches[i].SigID < matches[j].SigID
	})
	for i := range matches {
		matches[i].HitIndex = i
	}

	sort.Strings(rkKeys)
	sort.Strings(naiveKeys)
	oracleOK := len(rkKeys) == len(naiveKeys)
	if oracleOK {
		for i := range rkKeys {
			if rkKeys[i] != naiveKeys[i] {
				oracleOK = false
				break
			}
		}
	}

	utilPct := float64(riskScore) * 100.0 / float64(spec.RiskCap)
	clampedRingPct := max(0, min(100, int(math.Round(utilPct))))

	verdict := "CERTIFIED_RABIN_KARP_ROLLING_CLEAN"
	gateSafe := true
	score := 100
	var diag string

	if critHits > 0 || !hornerExactOK || !oracleOK || riskScore > spec.RiskCap {
		verdict = "VIOLATED_RABIN_KARP_CRITICAL_CHUNK_BREACH"
		gateSafe = false
		score = 22
		diag = fmt.Sprintf("Karp-Rabin critical chunk breach on %s: crit=%d, risk=%d/%d, spurious997_filtered=%d.",
			name, critHits, riskScore, spec.RiskCap, spurious997)
	} else if utilPct >= 82.0 || warnHits > 0 {
		verdict = "WARN_RABIN_KARP_SPURIOUS_COLLISION_NEAR_CAP"
		gateSafe = true
		score = 86
		diag = fmt.Sprintf("Karp-Rabin drift warning on %s: risk=%d/%d (%.1f%%), rolling=%d, spurious997_filtered=%d.",
			name, riskScore, spec.RiskCap, utilPct, rollingUpdates, spurious997)
	} else {
		diag = fmt.Sprintf("Certified Karp-Rabin O(N+M) rolling stream on %s: %d hits, %d rolls, spurious61=%d, HornerOK=%t.",
			name, len(matches), rollingUpdates, spurious61, hornerExactOK)
	}

	canon := fmt.Sprintf("rabinkarp|v1|%s|%s|%d|%d|%d|%d|%d|%d|%t|%t|%s",
		name, spec.Preset, len(spec.Signatures), n, rollingUpdates,
		spurious61, len(matches), riskScore, hornerExactOK, oracleOK, verdict)
	sum := sha256.Sum256([]byte(canon))
	digest := hex.EncodeToString(sum[:])

	return &RabinKarpReport{
		ProofID:                   "rkp_" + digest[:12],
		ScannerName:               name,
		Preset:                    spec.Preset,
		SignaturesCount:           len(spec.Signatures),
		StreamBytesN:              n,
		RollingWindowUpdates:      rollingUpdates,
		Mersenne61SpuriousHits:    spurious61,
		AuditMod997SpuriousHits:   spurious997,
		LasVegasExactChecks:       lasVegasChecks,
		TotalVerifiedMatches:      len(matches),
		SuspiciousDriftMatches:    warnHits,
		CriticalTamperMatches:     critHits,
		WeightedRiskScore:         riskScore,
		RiskCap:                   spec.RiskCap,
		RiskUtilizationPct:        math.Round(utilPct*10) / 10,
		ClampedRiskRingPct:        clampedRingPct,
		RollingHornerExactOK:      hornerExactOK,
		LasVegasOracleAgreementOK: oracleOK,
		AssuranceScorePct:         score,
		Diagnostic:                diag,
		Matches:                   matches,
		Verdict:                   verdict,
		GateRabinKarpSafe:         gateSafe,
		ProofDigestSHA256:         digest,
	}, nil
}
