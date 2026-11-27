package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/merkle"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/sbom"
)

func loadOrCreateAgentEd25519Key(keyFile string) (ed25519.PrivateKey, error) {
	if raw, err := os.ReadFile(keyFile); err == nil {
		if dec, dErr := hex.DecodeString(strings.TrimSpace(string(raw))); dErr == nil && len(dec) == ed25519.PrivateKeySize {
			return ed25519.PrivateKey(dec), nil
		}
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(keyFile), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(keyFile, []byte(hex.EncodeToString(priv)), 0o600); err != nil {
		return nil, err
	}
	return priv, nil
}

func (ha *HostAgent) rpcSignHostWitnessCheckpoint(_ context.Context, req SignHostWitnessCheckpointReq) (SignHostWitnessCheckpointResp, error) {
	priv, err := loadOrCreateAgentEd25519Key(filepath.Join(ha.HostDir, "witness_ed25519.key"))
	if err != nil {
		return SignHostWitnessCheckpointResp{}, rpc.NewErrorf(rpc.CodeInternal, "load host witness key: %v", err)
	}
	region := strings.TrimSpace(req.Region)
	if region == "" {
		region = "host-edge-" + ha.HostID
	}
	witnessID := "witness-" + ha.HostID
	cosig, err := merkle.SignWitnessObservation(witnessID, region, priv, req.STH, time.Now().UTC().Unix())
	if err != nil {
		return SignHostWitnessCheckpointResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "sign witness checkpoint: %v", err)
	}
	return SignHostWitnessCheckpointResp{
		HostID:      ha.HostID,
		Cosignature: cosig,
	}, nil
}

func (ha *HostAgent) rpcVerifyHostArtifactReproducibility(_ context.Context, req VerifyHostArtifactReproducibilityReq) (VerifyHostArtifactReproducibilityResp, error) {
	priv, err := loadOrCreateAgentEd25519Key(filepath.Join(ha.HostDir, "repro_ed25519.key"))
	if err != nil {
		return VerifyHostArtifactReproducibilityResp{}, rpc.NewErrorf(rpc.CodeInternal, "load host repro key: %v", err)
	}
	verifier, err := sbom.NewReproducibleArtifactVerifier(priv)
	if err != nil {
		return VerifyHostArtifactReproducibilityResp{}, rpc.NewErrorf(rpc.CodeInternal, "init repro verifier: %v", err)
	}

	targetPath := strings.TrimSpace(req.SourcePath)
	label := strings.TrimSpace(req.ArtifactLabel)

	if targetPath == "" || targetPath == "active_release" {
		// Check if the environment has an active staged release layout on this host.
		envID := strings.TrimSpace(req.EnvID)
		ha.mu.Lock()
		if envID != "" {
			if st, ok := ha.envs[envID]; ok && st != nil && st.ActiveReleaseID != "" {
				cand := filepath.Join(ha.HostDir, "envs", envID, "releases", st.ActiveReleaseID)
				if _, sErr := os.Stat(cand); sErr == nil {
					targetPath = cand
					if label == "" {
						label = "release-" + st.ActiveReleaseID
					}
				}
			}
		}
		ha.mu.Unlock()
	}
	if targetPath == "" || targetPath == "active_release" {
		// Fall back to verifying the live HostAgent compiled executable on disk.
		if exe, eErr := os.Executable(); eErr == nil {
			targetPath = exe
			if label == "" {
				label = "rawxforge-agent-" + ha.HostID
			}
		}
	}
	if targetPath == "" {
		return VerifyHostArtifactReproducibilityResp{}, rpc.NewError(rpc.CodeInvalidArgument, "no verifiable source_path or host executable found")
	}

	rep, err := verifier.VerifyArtifactReproducibility(sbom.CanonicalTarOptions{
		ArtifactLabel:          label,
		HostID:                 ha.HostID,
		SourcePath:             targetPath,
		RequireStrippedSymbols: req.RequireStrippedSymbols,
		InjectTimestampDrift:   req.InjectTimestampDrift,
	})
	if err != nil {
		return VerifyHostArtifactReproducibilityResp{}, rpc.NewErrorf(rpc.CodeInvalidArgument, "reproducibility verification failed: %v", err)
	}

	receiptsDir := filepath.Join(ha.HostDir, "repro_receipts")
	_ = os.MkdirAll(receiptsDir, 0o700)
	receiptPath := filepath.Join(receiptsDir, rep.ReceiptID+".json")
	if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
		_ = os.WriteFile(receiptPath, raw, 0o600)
	}

	return VerifyHostArtifactReproducibilityResp{
		HostID:      ha.HostID,
		ReceiptPath: receiptPath,
		Report:      *rep,
	}, nil
}
