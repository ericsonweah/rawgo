package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func sanitizeVaultToken(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "default_vault"
	}
	return b.String()
}

func (ha *HostAgent) rpcStoreHostErasureShard(_ context.Context, req StoreHostErasureShardReq) (StoreHostErasureShardResp, error) {
	if req.ShardIndex < 0 || req.ShardIndex > 255 {
		return StoreHostErasureShardResp{}, rpc.NewError(rpc.CodeInvalidArgument, "invalid shard_index")
	}
	crcGot := crc32.ChecksumIEEE(req.Data)
	sum := sha256.Sum256(req.Data)
	shaGot := hex.EncodeToString(sum[:])
	if req.CRC32 != 0 && crcGot != req.CRC32 {
		return StoreHostErasureShardResp{}, rpc.NewError(rpc.CodeInvalidArgument, "shard CRC32 mismatch on StoreHostErasureShard")
	}
	if req.SHA256Hex != "" && !strings.EqualFold(shaGot, strings.TrimSpace(req.SHA256Hex)) {
		return StoreHostErasureShardResp{}, rpc.NewError(rpc.CodeInvalidArgument, "shard SHA-256 mismatch on StoreHostErasureShard")
	}

	vaultDir := filepath.Join(ha.HostDir, "erasure_vault", sanitizeVaultToken(req.VaultID))
	if err := os.MkdirAll(vaultDir, 0o700); err != nil {
		return StoreHostErasureShardResp{}, rpc.NewErrorf(rpc.CodeInternal, "mkdir erasure_vault: %v", err)
	}
	shardFile := filepath.Join(vaultDir, fmt.Sprintf("shard_%03d.bin", req.ShardIndex))
	if err := os.WriteFile(shardFile, req.Data, 0o600); err != nil {
		return StoreHostErasureShardResp{}, rpc.NewErrorf(rpc.CodeInternal, "write shard: %v", err)
	}
	return StoreHostErasureShardResp{
		HostID:      ha.HostID,
		VaultID:     req.VaultID,
		ShardIndex:  req.ShardIndex,
		ByteLength:  len(req.Data),
		VerifiedCRC: true,
		ShardPath:   shardFile,
	}, nil
}

func (ha *HostAgent) rpcScrubHostErasureShard(_ context.Context, req ScrubHostErasureShardReq) (ScrubHostErasureShardResp, error) {
	vaultDir := filepath.Join(ha.HostDir, "erasure_vault", sanitizeVaultToken(req.VaultID))
	shardFile := filepath.Join(vaultDir, fmt.Sprintf("shard_%03d.bin", req.ShardIndex))

	healedOnDisk := false
	if len(req.HealData) > 0 {
		if err := os.MkdirAll(vaultDir, 0o700); err != nil {
			return ScrubHostErasureShardResp{}, rpc.NewErrorf(rpc.CodeInternal, "mkdir erasure_vault: %v", err)
		}
		if err := os.WriteFile(shardFile, req.HealData, 0o600); err != nil {
			return ScrubHostErasureShardResp{}, rpc.NewErrorf(rpc.CodeInternal, "heal write shard: %v", err)
		}
		healedOnDisk = true
	}

	raw, err := os.ReadFile(shardFile)
	if err != nil {
		return ScrubHostErasureShardResp{
			HostID:       ha.HostID,
			VaultID:      req.VaultID,
			ShardIndex:   req.ShardIndex,
			Healthy:      false,
			HealedOnDisk: healedOnDisk,
		}, nil
	}
	crcGot := crc32.ChecksumIEEE(raw)
	sum := sha256.Sum256(raw)
	shaGot := hex.EncodeToString(sum[:])

	healthy := true
	if req.ExpectedSize > 0 && len(raw) != req.ExpectedSize {
		healthy = false
	}
	if req.ExpectedCRC32 != 0 && crcGot != req.ExpectedCRC32 {
		healthy = false
	}
	if req.ExpectedSHA256 != "" && !strings.EqualFold(shaGot, strings.TrimSpace(req.ExpectedSHA256)) {
		healthy = false
	}

	return ScrubHostErasureShardResp{
		HostID:       ha.HostID,
		VaultID:      req.VaultID,
		ShardIndex:   req.ShardIndex,
		Healthy:      healthy,
		HealedOnDisk: healedOnDisk,
		ObservedSHA:  shaGot,
	}, nil
}

func (ha *HostAgent) rpcMeasureHostSpotCapacity(_ context.Context, req MeasureHostSpotCapacityReq) (MeasureHostSpotCapacityResp, error) {
	cpus := runtime.NumCPU()
	if cpus < 4 {
		cpus = 4
	}
	// Normalize to clean slot tier (8 or 16 vCPU) for combinatorial spot bin-packing.
	slotCPU := 8
	slotMemGB := 32
	reserve := 0.19
	if cpus >= 12 {
		slotCPU = 16
		slotMemGB = 64
		reserve = 0.31
	}
	activeProcs := 0
	if ha.Supervisor != nil {
		activeProcs = len(ha.Supervisor.List())
	}
	zone := strings.TrimSpace(req.DefaultZone)
	if zone == "" {
		zone = "local-edge-az1"
	}
	return MeasureHostSpotCapacityResp{
		HostID:           ha.HostID,
		Zone:             zone,
		CPUCores:         slotCPU,
		MemoryGB:         slotMemGB,
		ActiveProcesses:  activeProcs,
		ReserveHourlyUSD: reserve,
	}, nil
}
