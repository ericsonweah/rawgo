package ops

import (
	"bytes"
	"context"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/oram"
	"github.com/ericsonweah/rawgo/primitives/pqc"
	"github.com/ericsonweah/rawgo/primitives/timedauto"
)

// PQCORAMTimedAutoRequest configures optional inputs for the Operations Wave 7 certification endpoint.
type PQCORAMTimedAutoRequest struct {
	ContextDomain string `json:"context_domain,omitempty"`
	ORAMBlocks    int    `json:"oram_blocks,omitempty"`
}

// PQCORAMTimedAutoReport summarizes end-to-end verification of Operations Pack Wave 7:
//   - pqc v0.2.0 (NIST FIPS 204 ML-DSA-65 + MLDSANTT256/MLDSADecompose + NIST FIPS 205 SLH-DSA-SHA2-128f)
//   - oram v0.2.0 (RecursivePathORAM AES-256-GCM O(1) client map + statistical indistinguishability audit)
//   - timedauto v0.2.0 (ExtraLUPlus Settlement SLA timed suite + ReplayConcreteTimedTrace rational witness check)
type PQCORAMTimedAutoReport struct {
	PQCVersion                     string  `json:"pqc_version"`
	ORAMVersion                    string  `json:"oram_version"`
	TimedAutoVersion               string  `json:"timedauto_version"`
	MLDSA65PublicKeyBytes          int     `json:"mldsa65_public_key_bytes"`
	MLDSA65SignatureBytes          int     `json:"mldsa65_signature_bytes"`
	MLDSA65Verified                bool    `json:"mldsa65_verified"`
	MLDSANTTDecomposeVerified      bool    `json:"mldsa_ntt_decompose_verified"`
	SLHDSA128fSignatureBytes       int     `json:"slh_dsa_128f_signature_bytes"`
	SLHDSA128fVerified             bool    `json:"slh_dsa_128f_verified"`
	ORAMRecursionDepth             int     `json:"oram_recursion_depth"`
	ORAMClientPositionMapBytes     int     `json:"oram_client_position_map_bytes"`
	ORAMReadWriteVerified          bool    `json:"oram_read_write_verified"`
	ORAMTotalVariationDistance     float64 `json:"oram_total_variation_distance"`
	ORAMIndistinguishable          bool    `json:"oram_indistinguishable"`
	TimedAutoExtraLUPlusZones      int     `json:"timedauto_extra_lu_plus_zones"`
	TimedAutoNormalizeKZones       int     `json:"timedauto_normalize_k_zones"`
	TimedAutoExtraLUPlusCoarser    bool    `json:"timedauto_extra_lu_plus_coarser"`
	TimedAutoWitnessReplayVerified bool    `json:"timedauto_witness_replay_verified"`
	AllCertified                   bool    `json:"all_certified"`
}

// VerifyPQCORAMAndTimedAutoSLA runs the Operations Pack Wave 7 post-quantum, oblivious RAM, and timed-automata suite.
func VerifyPQCORAMAndTimedAutoSLA(ctx context.Context, req PQCORAMTimedAutoRequest) (*PQCORAMTimedAutoReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	domain := req.ContextDomain
	if domain == "" {
		domain = "rawgo/ops/wave7/control-plane"
	}

	// 1. PQC v0.2.0: FIPS 204 ML-DSA-65 + NTT/Decompose + FIPS 205 SLH-DSA-SHA2-128f.
	var seed32 [32]byte
	for i := range seed32 {
		seed32[i] = byte(0x5C ^ (i * 9))
	}
	msg := []byte("rawgo-ops-wave7-signed-rollout-and-sla-manifest")
	kp65, err := pqc.DeriveMLDSAKeyPairFromSeed(pqc.MLDSA65, seed32)
	if err != nil {
		return nil, fmt.Errorf("ops/wave7: DeriveMLDSAKeyPairFromSeed(MLDSA65): %w", err)
	}
	sig65, err := pqc.SignMLDSA(kp65, msg, domain, true)
	if err != nil {
		return nil, fmt.Errorf("ops/wave7: SignMLDSA: %w", err)
	}
	if err := pqc.VerifyMLDSA(pqc.MLDSA65, kp65.PublicKeyBytes, msg, sig65, domain); err != nil {
		return nil, fmt.Errorf("ops/wave7: VerifyMLDSA: %w", err)
	}

	var poly pqc.MLDSAPoly
	for i := 0; i < pqc.MLDSAN; i++ {
		poly[i] = int32((i*173 + 29) % int(pqc.MLDSAQ))
	}
	nttRT := pqc.MLDSAInvNTT256(pqc.MLDSANTT256(poly)) == poly
	rTest := int32(4_321_987)
	r1, r0 := pqc.MLDSADecompose(rTest, pqc.MLDSAGamma2_65_87)
	reconstructed := (int64(r1)*int64(2*pqc.MLDSAGamma2_65_87) + int64(r0)) % int64(pqc.MLDSAQ)
	if reconstructed < 0 {
		reconstructed += int64(pqc.MLDSAQ)
	}
	hint := pqc.MLDSAMakeHint(1234, rTest, pqc.MLDSAGamma2_65_87)
	hintOK := pqc.MLDSAUseHint(hint, rTest, pqc.MLDSAGamma2_65_87) == pqc.MLDSAHighBits((rTest+1234)%pqc.MLDSAQ, pqc.MLDSAGamma2_65_87)
	nttDecompOK := nttRT && int32(reconstructed) == rTest && hintOK
	if !nttDecompOK {
		return nil, fmt.Errorf("ops/wave7: MLDSANTT256/MLDSADecompose/UseHint invariant check failed")
	}

	seed48 := make([]byte, 48)
	for i := range seed48 {
		seed48[i] = byte(0x3A ^ (i * 13))
	}
	slhKP, err := pqc.GenerateSLHDSAKeyPairFromSeed(pqc.SLHDSASHA2_128f, seed48)
	if err != nil {
		return nil, fmt.Errorf("ops/wave7: GenerateSLHDSAKeyPairFromSeed: %w", err)
	}
	slhSig, err := pqc.SignSLHDSA(slhKP, msg, domain, true)
	if err != nil {
		return nil, fmt.Errorf("ops/wave7: SignSLHDSA: %w", err)
	}
	if err := pqc.VerifySLHDSA(pqc.SLHDSASHA2_128f, slhKP.PublicKeyBytes, msg, slhSig, domain); err != nil {
		return nil, fmt.Errorf("ops/wave7: VerifySLHDSA: %w", err)
	}

	// 2. ORAM v0.2.0: RecursivePathORAM AES-256-GCM read/write + AuditORAMIndistinguishability.
	blocks := req.ORAMBlocks
	if blocks <= 0 {
		blocks = 64
	}
	masterKey := []byte("rawgo-ops-wave7-oram-aes256-key!")
	roram, err := oram.NewRecursivePathORAM(blocks, 64, 4, 4, 4, masterKey)
	if err != nil {
		return nil, fmt.Errorf("ops/wave7: NewRecursivePathORAM: %w", err)
	}
	secretBlock := make([]byte, 64)
	copy(secretBlock, []byte("vault-kek-shard:ops-wave7-oblivious- enclave-secret-v020"))
	if _, err := roram.Write(7%blocks, secretBlock); err != nil {
		return nil, fmt.Errorf("ops/wave7: roram.Write: %w", err)
	}
	readBack, trace, err := roram.Read(7 % blocks)
	if err != nil {
		return nil, fmt.Errorf("ops/wave7: roram.Read: %w", err)
	}
	oramRWOK := bytes.Equal(readBack, secretBlock) && len(trace.LevelLeaves) == roram.RecursionDepth()
	if !oramRWOK {
		return nil, fmt.Errorf("ops/wave7: RecursivePathORAM read/write verification failed")
	}

	oramAudit, err := oram.AuditORAMIndistinguishability(32, 400, 0.25)
	if err != nil || !oramAudit.Indistinguishable || oramAudit.NonceCollisions != 0 || oramAudit.PlaintextLeakMatches != 0 {
		return nil, fmt.Errorf("ops/wave7: AuditORAMIndistinguishability failed: audit=%+v err=%v", oramAudit, err)
	}

	// 3. TimedAuto v0.2.0: VerifySettlementSLATimedSuite (ExtraLUPlus) + explicit ReplayConcreteTimedTrace.
	slaRep, err := timedauto.VerifySettlementSLATimedSuite()
	if err != nil || !slaRep.AllChecksPassed || !slaRep.ExtraLUPlusStrictlyCoarser || !slaRep.LaggingWitnessReplayVerified {
		return nil, fmt.Errorf("ops/wave7: VerifySettlementSLATimedSuite failed: rep=%+v err=%v", slaRep, err)
	}

	// Also synthesize and replay a concrete fractional open-interval witness directly via ReplayConcreteTimedTrace.
	ta := &timedauto.TimedAutomaton{
		Clocks: []string{"x", "y"},
		Locations: []timedauto.Location{
			{Name: "arm", Invariants: []timedauto.ClockConstraint{{Clock: "x", Op: "<=", Bound: 2}}},
			{Name: "handoff", Invariants: []timedauto.ClockConstraint{{Clock: "x", Op: "<=", Bound: 2}}},
			{Name: "sla_breach"},
		},
		InitialLocation: "arm",
		Edges: []timedauto.Edge{
			{
				Source: "arm",
				Target: "handoff",
				Action: "stage",
				Guards: []timedauto.ClockConstraint{{Clock: "x", Op: ">", Bound: 1}, {Clock: "x", Op: "<", Bound: 2}},
				Resets: []string{"y"},
			},
			{
				Source: "handoff",
				Target: "sla_breach",
				Action: "expire",
				Guards: []timedauto.ClockConstraint{{Clock: "y", Op: ">", Bound: 0}, {Clock: "x", Op: "<", Bound: 2}},
			},
		},
	}
	spec := timedauto.TimedSafetySpec{
		UnsafeLocation: "sla_breach",
		Extrapolation:  timedauto.ExtrapolationExtraLUPlus,
	}
	witRes, err := timedauto.VerifyTimedSafetyWithWitness(ta, spec)
	if err != nil || !witRes.UnsafeReachable {
		return nil, fmt.Errorf("ops/wave7: VerifyTimedSafetyWithWitness failed: res=%+v err=%v", witRes, err)
	}
	if err := timedauto.ReplayConcreteTimedTrace(ta, witRes.CounterexampleTrace, spec); err != nil {
		return nil, fmt.Errorf("ops/wave7: ReplayConcreteTimedTrace failed: %w", err)
	}

	return &PQCORAMTimedAutoReport{
		PQCVersion:                     pqc.Version,
		ORAMVersion:                    oram.Version,
		TimedAutoVersion:               timedauto.Version,
		MLDSA65PublicKeyBytes:          len(kp65.PublicKeyBytes),
		MLDSA65SignatureBytes:          len(sig65),
		MLDSA65Verified:                true,
		MLDSANTTDecomposeVerified:      nttDecompOK,
		SLHDSA128fSignatureBytes:       len(slhSig),
		SLHDSA128fVerified:             true,
		ORAMRecursionDepth:             roram.RecursionDepth(),
		ORAMClientPositionMapBytes:     roram.ClientPositionMapBytes(),
		ORAMReadWriteVerified:          oramRWOK,
		ORAMTotalVariationDistance:     oramAudit.TotalVariationDistance,
		ORAMIndistinguishable:          oramAudit.Indistinguishable,
		TimedAutoExtraLUPlusZones:      slaRep.CompliantExtraLUPlusZones,
		TimedAutoNormalizeKZones:       slaRep.CompliantNormalizeKZones,
		TimedAutoExtraLUPlusCoarser:    slaRep.ExtraLUPlusStrictlyCoarser,
		TimedAutoWitnessReplayVerified: true,
		AllCertified:                   true,
	}, nil
}
