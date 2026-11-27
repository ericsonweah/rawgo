package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	pidcontrol "github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/crypto"
	"github.com/ericsonweah/rawgo/primitives/rpc"
)

// SetSimulateBinaryTamper enables or clears out-of-band PCR4 binary drift simulation on HostAgent.
func (ha *HostAgent) SetSimulateBinaryTamper(tamper bool) {
	ha.enclaveTamperSim.Store(tamper)
}

func (ha *HostAgent) loadOrCreateEnclaveQuoteKey() (ed25519.PrivateKey, error) {
	keyPath := filepath.Join(ha.HostDir, "enclave_attest_key.hex")
	if raw, err := os.ReadFile(keyPath); err == nil {
		if b, dErr := hex.DecodeString(strings.TrimSpace(string(raw))); dErr == nil && len(b) == ed25519.PrivateKeySize {
			return ed25519.PrivateKey(b), nil
		}
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	_ = os.WriteFile(keyPath, []byte(hex.EncodeToString(priv)), 0o600)
	return priv, nil
}

func (ha *HostAgent) measureLivePCRRegisters(profile string, forceTamper bool) crypto.HostMeasurementRegisters {
	prof := strings.ToLower(strings.TrimSpace(profile))
	if prof == "" {
		prof = "tpm2-quote"
	}
	// PCR-0: Deterministic platform/kernel/boot profile measurement
	pcr0Sum := sha256.Sum256([]byte("rawxforge:pcr0:v1|" + runtime.GOOS + "|" + runtime.GOARCH + "|" + ha.HostID))
	pcr0Hex := hex.EncodeToString(pcr0Sum[:])

	// PCR-4: Cryptographic SHA-256 measurement of the running executable binary on disk
	var pcr4Hex string
	if forceTamper || ha.enclaveTamperSim.Load() {
		tampered := sha256.Sum256([]byte("tampered-host-agent-binary|" + ha.HostID))
		pcr4Hex = hex.EncodeToString(tampered[:])
	} else {
		if exePath, err := os.Executable(); err == nil {
			if f, oErr := os.Open(exePath); oErr == nil {
				h := sha256.New()
				_, _ = io.Copy(h, io.LimitReader(f, 128<<20))
				_ = f.Close()
				pcr4Hex = hex.EncodeToString(h.Sum(nil))
			}
		}
		if pcr4Hex == "" {
			fallback := sha256.Sum256([]byte("rawxforge:pcr4:fallback|" + AgentVersionString))
			pcr4Hex = hex.EncodeToString(fallback[:])
		}
	}

	// PCR-7: Pinned TLS X.509 identity binding
	pcr7Hex := strings.ToLower(strings.TrimSpace(ha.TLSFingerprintSHA))
	if len(pcr7Hex) != 64 {
		s7 := sha256.Sum256([]byte("rawxforge:pcr7|" + ha.HostID))
		pcr7Hex = hex.EncodeToString(s7[:])
	}

	return crypto.HostMeasurementRegisters{
		EnclaveProfile: prof,
		PCR0Hex:        pcr0Hex,
		PCR4Hex:        pcr4Hex,
		PCR7Hex:        pcr7Hex,
	}
}

func (ha *HostAgent) rpcAttestHostEnclave(_ context.Context, req AttestHostEnclaveReq) (AttestHostEnclaveResp, error) {
	priv, err := ha.loadOrCreateEnclaveQuoteKey()
	if err != nil {
		return AttestHostEnclaveResp{}, rpc.NewErrorf(rpc.CodeInternal, "enclave quote key error: %v", err)
	}
	regs := ha.measureLivePCRRegisters(req.EnclaveProfile, req.SimulateBinaryTamper)
	quote, err := crypto.GenerateHostAttestationQuote(ha.HostID, req.ChallengeNonceHex, regs, priv, time.Now().UTC())
	if err != nil {
		return AttestHostEnclaveResp{}, rpc.NewErrorf(rpc.CodeInternal, "quote signing failed: %v", err)
	}
	return AttestHostEnclaveResp{
		HostID: ha.HostID,
		Quote:  quote,
	}, nil
}

func (ha *HostAgent) rpcUnsealHostPCRBundle(_ context.Context, req UnsealHostPCRBundleReq) (UnsealHostPCRBundleResp, error) {
	envID := strings.TrimSpace(req.EnvID)
	if envID == "" {
		envID = "org_vault"
	}
	priv, err := ha.loadOrCreateEnclaveQuoteKey()
	if err != nil {
		return UnsealHostPCRBundleResp{}, rpc.NewErrorf(rpc.CodeInternal, "enclave quote key error: %v", err)
	}
	wrapKey, err := hex.DecodeString(strings.TrimSpace(req.WrappingKeyHex))
	if err != nil || len(wrapKey) == 0 {
		return UnsealHostPCRBundleResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "invalid wrapping_key_hex")
	}

	now := time.Now().UTC()
	liveRegs := ha.measureLivePCRRegisters(req.Envelope.Version, false)
	// Preserve profile from baseline quote policy by matching envelope's profile convention ("tpm2-quote" default)
	if prof := strings.TrimSpace(req.Policy.PinnedQuotePubHex); prof == "" {
		// keep measured profile
	}
	// Re-measure using each standard enclave profile if caller sealed under sev-snp / tdx / software-measured-boot
	for _, candidateProf := range []string{"tpm2-quote", "sev-snp", "tdx", "software-measured-boot"} {
		candRegs := ha.measureLivePCRRegisters(candidateProf, false)
		if candRegs.ComputeCompositeDigest() == req.Envelope.BoundCompositeMeasurement {
			liveRegs = candRegs
			break
		}
	}

	liveQuote, err := crypto.GenerateHostAttestationQuote(ha.HostID, req.ChallengeNonceHex, liveRegs, priv, now)
	if err != nil {
		return UnsealHostPCRBundleResp{}, rpc.NewErrorf(rpc.CodeInternal, "quote generation failed: %v", err)
	}

	pt, unsealErr := crypto.UnsealSecretWithQuote(wrapKey, req.Envelope, liveQuote, req.ChallengeNonceHex, req.Policy, now)
	if unsealErr != nil {
		return UnsealHostPCRBundleResp{
			HostID:   ha.HostID,
			Unsealed: false,
			Quote:    liveQuote,
		}, rpc.NewErrorf(rpc.CodePermissionDenied, "confidential PCR secret unwrap denied: %v", unsealErr)
	}

	var kv map[string]string
	_ = json.Unmarshal(pt, &kv)

	receiptDir := filepath.Join(ha.HostDir, "enclave")
	_ = os.MkdirAll(receiptDir, 0o700)
	receiptPath := filepath.Join(receiptDir, envID+".unseal.json")
	receiptRaw, _ := json.MarshalIndent(map[string]any{
		"host_id":                      ha.HostID,
		"env_id":                       envID,
		"composite_measurement_sha256": liveQuote.CompositeMeasurementSHA256,
		"unsealed_keys_count":          len(kv),
		"verified_at":                  now,
	}, "", "  ")
	_ = os.WriteFile(receiptPath, receiptRaw, 0o600)

	return UnsealHostPCRBundleResp{
		HostID:          ha.HostID,
		Unsealed:        true,
		UnsealedKeysCnt: len(kv),
		ReceiptPath:     receiptPath,
		Quote:           liveQuote,
	}, nil
}

// ============================================================================
// Wave 12 Pillar 4: Adaptive PID Replica Autoscaling on HostAgent
// ============================================================================

func (ha *HostAgent) autoscalerStateFile() string {
	return filepath.Join(ha.HostDir, "autoscaler_policies.json")
}

func (ha *HostAgent) savePersistedAutoscalersLocked() {
	raw, err := json.MarshalIndent(ha.autoscalerPolicies, "", "  ")
	if err == nil {
		_ = os.WriteFile(ha.autoscalerStateFile(), raw, 0o600)
	}
}

func (ha *HostAgent) loadPersistedAutoscalers() {
	raw, err := os.ReadFile(ha.autoscalerStateFile())
	if err != nil {
		return
	}
	var saved map[string]ConfigureHostAutoscalerReq
	if json.Unmarshal(raw, &saved) != nil {
		return
	}
	ha.shadowMu.Lock()
	defer ha.shadowMu.Unlock()
	for k, req := range saved {
		ha.autoscalerPolicies[k] = req
		req.Policy.ScopeID = k
		ha.AutoscalerRegistry.ConfigurePolicy(req.Policy)
	}
}

func (ha *HostAgent) activeReplicaCountForHost(rawHost string) int {
	lookup := normalizeAgentLookupHost(rawHost)
	ha.shadowMu.Lock()
	var envID string
	for k, req := range ha.autoscalerPolicies {
		if !req.Policy.Enabled {
			continue
		}
		for _, d := range req.Domains {
			if normalizeAgentLookupHost(d) == lookup {
				envID = k
				break
			}
		}
		if envID != "" {
			break
		}
	}
	ha.shadowMu.Unlock()
	if envID == "" {
		return 0
	}
	rep, _ := ha.AutoscalerRegistry.History(envID)
	return rep
}

func (ha *HostAgent) rpcConfigureHostAutoscaler(_ context.Context, req ConfigureHostAutoscalerReq) (ConfigureHostAutoscalerResp, error) {
	envID := strings.TrimSpace(req.EnvID)
	if envID == "" {
		return ConfigureHostAutoscalerResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "env_id is required")
	}
	req.Policy.ScopeID = envID
	ha.AutoscalerRegistry.ConfigurePolicy(req.Policy)

	ha.shadowMu.Lock()
	ha.autoscalerPolicies[envID] = req
	ha.savePersistedAutoscalersLocked()
	ha.shadowMu.Unlock()

	cur, _ := ha.AutoscalerRegistry.History(envID)
	return ConfigureHostAutoscalerResp{
		EnvID:           envID,
		CurrentReplicas: cur,
	}, nil
}

func (ha *HostAgent) rpcEvaluateHostAutoscaler(_ context.Context, req EvaluateHostAutoscalerReq) (EvaluateHostAutoscalerResp, error) {
	envID := strings.TrimSpace(req.EnvID)
	if envID == "" {
		return EvaluateHostAutoscalerResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "env_id is required")
	}
	inFlight := req.ObservedInFlight
	if liveInf := ha.inFlightEdge.Load(); liveInf > inFlight {
		inFlight = liveInf
	}
	dec := ha.AutoscalerRegistry.EvaluateSample(envID, pidcontrol.WorkloadLoadSample{
		P95LatencyMS:   req.ObservedP95MS,
		ActiveInFlight: inFlight,
		QueueLag:       req.ObservedQueueLag,
		SampledAt:      time.Now().UTC(),
	})
	cur, hist := ha.AutoscalerRegistry.History(envID)
	return EvaluateHostAutoscalerResp{
		EnvID:           envID,
		CurrentReplicas: cur,
		Decision:        dec,
		History:         hist,
	}, nil
}
