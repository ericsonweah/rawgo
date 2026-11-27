package agent

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/orlinscaling"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/simonautomaton"
)

func (ha *HostAgent) loadPersistedTrustedBuilderKeys(initial ed25519.PublicKey) {
	keysFile := filepath.Join(ha.HostDir, "trusted_builder_keys.json")
	if raw, err := os.ReadFile(keysFile); err == nil {
		var saved []string
		if json.Unmarshal(raw, &saved) == nil && len(saved) > 0 {
			var pubs []ed25519.PublicKey
			for _, hx := range saved {
				b, dErr := hex.DecodeString(strings.ToLower(strings.TrimSpace(hx)))
				if dErr == nil && len(b) == ed25519.PublicKeySize {
					pubs = append(pubs, ed25519.PublicKey(b))
				}
			}
			if len(pubs) > 0 {
				ha.trustedPubMu.Lock()
				ha.trustedPubs = pubs
				ha.trustedPub = append(ed25519.PublicKey(nil), pubs[0]...)
				ha.trustedPubMu.Unlock()
				return
			}
		}
	}
	if len(initial) == ed25519.PublicKeySize {
		ha.trustedPubMu.Lock()
		cp := append(ed25519.PublicKey(nil), initial...)
		ha.trustedPubs = []ed25519.PublicKey{cp}
		ha.trustedPub = cp
		ha.trustedPubMu.Unlock()
	}
}

func (ha *HostAgent) currentTrustedBuilderPubs() []ed25519.PublicKey {
	ha.trustedPubMu.RLock()
	defer ha.trustedPubMu.RUnlock()
	if len(ha.trustedPubs) > 0 {
		out := make([]ed25519.PublicKey, len(ha.trustedPubs))
		for i, k := range ha.trustedPubs {
			out[i] = append(ed25519.PublicKey(nil), k...)
		}
		return out
	}
	if len(ha.trustedPub) == ed25519.PublicKeySize {
		return []ed25519.PublicKey{append(ed25519.PublicKey(nil), ha.trustedPub...)}
	}
	return nil
}

// SetTrustedBuilderPublicKeys atomically updates the accepted Ed25519 builder public keys on the host
// and persists them to trusted_builder_keys.json (0600) so key-rotation overlap and retirement survive restarts.
func (ha *HostAgent) SetTrustedBuilderPublicKeys(pubHexes []string) ([]string, error) {
	seen := make(map[string]bool, len(pubHexes))
	pubs := make([]ed25519.PublicKey, 0, len(pubHexes))
	cleanHexes := make([]string, 0, len(pubHexes))
	for _, rawHex := range pubHexes {
		clean := strings.ToLower(strings.TrimSpace(rawHex))
		if clean == "" || seen[clean] {
			continue
		}
		b, err := hex.DecodeString(clean)
		if err != nil || len(b) != ed25519.PublicKeySize {
			return nil, rpc.NewErrorf(rpc.CodeInvalidArgument, "invalid Ed25519 public key hex %q", rawHex)
		}
		seen[clean] = true
		cleanHexes = append(cleanHexes, clean)
		pubs = append(pubs, ed25519.PublicKey(b))
	}
	if len(pubs) == 0 {
		return nil, rpc.NewError(rpc.CodeInvalidArgument, "at least one trusted builder Ed25519 public key is required")
	}
	rawJSON, _ := json.Marshal(cleanHexes)
	if err := os.WriteFile(filepath.Join(ha.HostDir, "trusted_builder_keys.json"), rawJSON, 0o600); err != nil {
		return nil, rpc.WrapError(rpc.CodeInternal, "persist trusted_builder_keys.json failed", err)
	}
	ha.trustedPubMu.Lock()
	ha.trustedPubs = pubs
	ha.trustedPub = append(ed25519.PublicKey(nil), pubs[0]...)
	ha.trustedPubMu.Unlock()
	return cleanHexes, nil
}

func (ha *HostAgent) rpcUpdateTrustedBuilderKeys(_ context.Context, req UpdateTrustedBuilderKeysReq) (UpdateTrustedBuilderKeysResp, error) {
	activeHexes, err := ha.SetTrustedBuilderPublicKeys(req.TrustedBuilderPubHexes)
	if err != nil {
		return UpdateTrustedBuilderKeysResp{}, err
	}
	return UpdateTrustedBuilderKeysResp{
		HostID:            ha.HostID,
		ActiveKeyCount:    len(activeHexes),
		ActivePubKeyHexes: activeHexes,
		UpdatedAt:         time.Now().UTC(),
	}, nil
}

func (ha *HostAgent) rpcCertifyHostSimonAutomaton(_ context.Context, req CertifyHostSimonAutomatonReq) (CertifyHostSimonAutomatonResp, error) {
	rep, err := simonautomaton.CertifySimonAutomaton(req.Spec)
	if err != nil {
		return CertifyHostSimonAutomatonResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "simonautomaton certification failed", err)
	}
	dir := filepath.Join(ha.HostDir, "simonautomaton_receipts")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	raw, _ := json.MarshalIndent(map[string]any{
		"host_id":      ha.HostID,
		"certified_at": time.Now().UTC().Format(time.RFC3339Nano),
		"report":       rep,
	}, "", "  ")
	_ = os.WriteFile(receiptPath, raw, 0o600)

	return CertifyHostSimonAutomatonResp{
		HostID:          ha.HostID,
		SupervisedProcs: len(ha.Supervisor.List()),
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}

func (ha *HostAgent) rpcCertifyHostOrlinScaling(_ context.Context, req CertifyHostOrlinScalingReq) (CertifyHostOrlinScalingResp, error) {
	rep, err := orlinscaling.CertifyOrlinScaling(req.Spec)
	if err != nil {
		return CertifyHostOrlinScalingResp{}, rpc.WrapError(rpc.CodeInvalidArgument, "orlinscaling certification failed", err)
	}
	dir := filepath.Join(ha.HostDir, "orlinscaling_receipts")
	_ = os.MkdirAll(dir, 0o700)
	receiptPath := filepath.Join(dir, rep.ProofID+".json")
	raw, _ := json.MarshalIndent(map[string]any{
		"host_id":      ha.HostID,
		"certified_at": time.Now().UTC().Format(time.RFC3339Nano),
		"report":       rep,
	}, "", "  ")
	_ = os.WriteFile(receiptPath, raw, 0o600)

	return CertifyHostOrlinScalingResp{
		HostID:          ha.HostID,
		SupervisedProcs: len(ha.Supervisor.List()),
		ReceiptPath:     receiptPath,
		Report:          *rep,
	}, nil
}
