package ops

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/raft"
	"github.com/ericsonweah/rawgo/primitives/wasi"
	"github.com/ericsonweah/rawgo/primitives/wasm"
)

// WasmWASIRaftGuardRequest configures the Wave 5 deterministic WebAssembly 1.0 static validator +
// call_indirect + instant snapshot/restore + WASI VFS/FD/stdout quotas & Merkle StateDigest +
// Raft v0.3.0 3-to-4 node Joint-Consensus AddLearner/PromoteLearner & lease-free ReadIndex guard.
type WasmWASIRaftGuardRequest struct {
	PluginInput   uint64 `json:"plugin_input,omitempty"`
	MaxVFSBytes   uint64 `json:"max_vfs_bytes,omitempty"`
	MaxOpenFDs    int    `json:"max_open_fds,omitempty"`
	MaxStdoutByte uint64 `json:"max_stdout_bytes,omitempty"`
	EpochValue    string `json:"epoch_value,omitempty"`
}

// WasmWASIRaftGuardReport summarizes the verified runtime invariants across wasm v0.2.0,
// wasi v0.2.0, and raft v0.3.0.
type WasmWASIRaftGuardReport struct {
	WasmValidated                bool     `json:"wasm_validated"`
	WasmInvalidBytecodeRejected  bool     `json:"wasm_invalid_bytecode_rejected"`
	WasmCallIndirectResult       uint64   `json:"wasm_call_indirect_result"`
	WasmSnapshotDigestHex        string   `json:"wasm_snapshot_digest_hex"`
	WasmSnapshotRestoredExact    bool     `json:"wasm_snapshot_restored_exact"`
	WASIQuotaEnforced            bool     `json:"wasi_quota_enforced"`
	WASIDeterministicStateDigest string   `json:"wasi_deterministic_state_digest"`
	WASIReaddirEntries           []string `json:"wasi_readdir_entries"`
	RaftVotingMembers            []string `json:"raft_voting_members"`
	RaftReadIndex                uint64   `json:"raft_read_index"`
	RaftReadIndexRounds          uint64   `json:"raft_read_index_rounds"`
	RaftZeroWALWritesOnRead      bool     `json:"raft_zero_wal_writes_on_read"`
	RaftEpochValue               string   `json:"raft_epoch_value"`
	AllVerified                  bool     `json:"all_verified"`
}

// VerifyDeterministicWasmPluginAndRaftReadIndex composes:
//  1. wasm.ParseAndValidateModule + call_indirect + CaptureSnapshot / RestoreSnapshot (exact SHA-256 digest verification),
//  2. wasi.Sandbox with hard VFS/FD/stdout quotas, PathCreateDirectory / FDPwrite / FDPread / FDReaddir,
//     and deterministic Merkle SHA-256 StateDigest(), and
//  3. raft v0.3.0 3-to-4 node Joint-Consensus AddLearner + PromoteLearner (ProposeMembershipChange) +
//     lease-free LinearizableGetReadIndex (0 log/WAL appends for linearizable reads).
func VerifyDeterministicWasmPluginAndRaftReadIndex(ctx context.Context, req WasmWASIRaftGuardRequest) (*WasmWASIRaftGuardReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	inVal := req.PluginInput
	if inVal == 0 {
		inVal = 21
	}
	maxVFS := req.MaxVFSBytes
	if maxVFS == 0 {
		maxVFS = 128
	}
	maxFDs := req.MaxOpenFDs
	if maxFDs <= 0 {
		maxFDs = 8
	}
	maxStdout := req.MaxStdoutByte
	if maxStdout == 0 {
		maxStdout = 64
	}
	epochVal := req.EpochValue
	if epochVal == "" {
		epochVal = "wave5-epoch-v030"
	}

	// 1. WebAssembly 1.0 static validator + call_indirect + CaptureSnapshot / RestoreSnapshot.
	mb := wasm.NewModuleBuilder().
		WithMemory(1, 2).
		WithTable(2, 4)
	mutCounter := mb.AddGlobal(wasm.ValI32, true, 10)
	doubleFn := mb.AddFunction("double_plus_counter", []wasm.ValType{wasm.ValI32}, []wasm.ValType{wasm.ValI32}, nil, []byte{
		wasm.OpLocalGet, 0,
		wasm.OpI32Const, 2,
		wasm.OpI32Mul,
		wasm.OpGlobalGet, byte(mutCounter),
		wasm.OpI32Add,
		wasm.OpEnd,
	})
	mb.AddElementSegment(0, []uint32{doubleFn})
	unaryType := mb.AddType([]wasm.ValType{wasm.ValI32}, []wasm.ValType{wasm.ValI32})

	var invokeCode []byte
	// Mutate global counter (+5) and linear memory via bulk memory.fill, then dispatch via call_indirect(slot 0).
	invokeCode = append(invokeCode,
		wasm.OpGlobalGet, byte(mutCounter),
		wasm.OpI32Const, 5,
		wasm.OpI32Add,
		wasm.OpGlobalSet, byte(mutCounter),
	)
	invokeCode = append(invokeCode, wasm.I32Const(64)...)
	invokeCode = append(invokeCode, wasm.I32Const(0x5A)...)
	invokeCode = append(invokeCode, wasm.I32Const(16)...)
	invokeCode = append(invokeCode, wasm.MemoryFill()...)
	invokeCode = append(invokeCode,
		wasm.OpLocalGet, 0,
		wasm.OpI32Const, 0,
	)
	invokeCode = append(invokeCode, wasm.CallIndirect(unaryType)...)
	invokeCode = append(invokeCode, wasm.OpEnd)
	mb.AddFunction("dispatch", []wasm.ValType{wasm.ValI32}, []wasm.ValType{wasm.ValI32}, nil, invokeCode)

	validMod, err := wasm.ParseAndValidateModule(mb.Build())
	if err != nil {
		return nil, fmt.Errorf("ops/wasm: ParseAndValidateModule failed: %w", err)
	}

	// Verify static validator rejects ill-typed stack bytecode (returning i64 for i32 signature).
	badMB := wasm.NewModuleBuilder()
	badMB.AddFunction("ill_typed", nil, []wasm.ValType{wasm.ValI32}, nil, []byte{wasm.OpI64Const, 7, wasm.OpEnd})
	_, badErr := wasm.ParseAndValidateModule(badMB.Build())
	invalidRejected := errors.Is(badErr, wasm.ErrValidation)
	if !invalidRejected {
		return nil, fmt.Errorf("ops/wasm: expected ErrValidation on ill-typed module, got %v", badErr)
	}

	inst, err := wasm.Instantiate(validMod)
	if err != nil {
		return nil, fmt.Errorf("ops/wasm: Instantiate failed: %w", err)
	}
	baseSnap, err := inst.CaptureSnapshot()
	if err != nil {
		return nil, fmt.Errorf("ops/wasm: CaptureSnapshot(base) failed: %w", err)
	}
	if err := baseSnap.VerifyDigest(); err != nil {
		return nil, fmt.Errorf("ops/wasm: VerifyDigest failed: %w", err)
	}

	exec1, err := inst.Call(runCtx, "dispatch", inVal)
	if err != nil || len(exec1.Results) != 1 {
		return nil, fmt.Errorf("ops/wasm: Call(dispatch) #1 failed: %v", err)
	}
	wantResult := inVal*2 + 15 // mutCounter started at 10, incremented by 5 -> 15
	if exec1.Results[0] != wantResult {
		return nil, fmt.Errorf("ops/wasm: unexpected call_indirect result %d, want %d", exec1.Results[0], wantResult)
	}

	// RestoreSnapshot resets linear memory & mutable globals back to exact baseSnap digest!
	if err := inst.RestoreSnapshot(baseSnap); err != nil {
		return nil, fmt.Errorf("ops/wasm: RestoreSnapshot failed: %w", err)
	}
	restoredSnap, err := inst.CaptureSnapshot()
	if err != nil {
		return nil, fmt.Errorf("ops/wasm: CaptureSnapshot(restored) failed: %w", err)
	}
	snapExact := restoredSnap.Digest == baseSnap.Digest
	exec2, err := inst.Call(runCtx, "dispatch", inVal)
	if err != nil || len(exec2.Results) != 1 || exec2.Results[0] != wantResult || !snapExact {
		return nil, fmt.Errorf("ops/wasm: post-restore execution mismatch (%+v, snapExact=%v, err=%v)", exec2, snapExact, err)
	}

	// 2. WASI preview1 capability sandbox with VFS/FD/stdout quotas & deterministic StateDigest().
	runSandbox := func() ([32]byte, []string, bool, error) {
		sb := wasi.NewSandbox(wasi.Config{
			MaxVFSBytes:    maxVFS,
			MaxOpenFDs:     maxFDs,
			MaxStdoutBytes: maxStdout,
			Mounts: []wasi.PreopenMount{
				{GuestPath: "/work", Rights: wasi.RightAll},
			},
		})
		if errno := sb.PathCreateDirectory(3, "plugins"); errno != wasi.ErrnoSuccess {
			return [32]byte{}, nil, false, fmt.Errorf("PathCreateDirectory: errno=%d", errno)
		}
		fd, errno := sb.PathOpen(3, "plugins/state.bin", wasi.RightFDRead|wasi.RightFDWrite, true)
		if errno != wasi.ErrnoSuccess {
			return [32]byte{}, nil, false, fmt.Errorf("PathOpen: errno=%d", errno)
		}
		payload := []byte("deterministic-plugin-v020")
		if _, errno := sb.FDPwrite(fd, payload, 0); errno != wasi.ErrnoSuccess {
			return [32]byte{}, nil, false, fmt.Errorf("FDPwrite: errno=%d", errno)
		}
		readBack, errno := sb.FDPread(fd, len(payload), 0)
		if errno != wasi.ErrnoSuccess || !bytes.Equal(readBack, payload) {
			return [32]byte{}, nil, false, fmt.Errorf("FDPread mismatch: got=%q errno=%d", string(readBack), errno)
		}
		// Verify hard VFS quota rejects oversized pwrite with ErrnoNospec without corrupting state!
		oversized := make([]byte, int(maxVFS)+64)
		_, vfsQuotaErrno := sb.FDPwrite(fd, oversized, 64)
		// Verify hard stdout quota rejects oversized write with ErrnoNospec!
		_, stdoutQuotaErrno := sb.FDWrite(1, make([]byte, int(maxStdout)+16))
		quotaOK := vfsQuotaErrno == wasi.ErrnoNospec && stdoutQuotaErrno == wasi.ErrnoNospec

		dirents, errno := sb.FDReaddir(3, 0, 16)
		if errno != wasi.ErrnoSuccess {
			return [32]byte{}, nil, false, fmt.Errorf("FDReaddir: errno=%d", errno)
		}
		names := make([]string, 0, len(dirents))
		for _, d := range dirents {
			names = append(names, d.Name)
		}
		return sb.StateDigest(), names, quotaOK, nil
	}

	digest1, entries, quotaOK, err := runSandbox()
	if err != nil {
		return nil, fmt.Errorf("ops/wasi: sandbox run #1 failed: %w", err)
	}
	digest2, _, _, err := runSandbox()
	if err != nil {
		return nil, fmt.Errorf("ops/wasi: sandbox run #2 failed: %w", err)
	}
	if digest1 != digest2 || !quotaOK {
		return nil, fmt.Errorf("ops/wasi: non-deterministic digest or quota failure (d1=%x d2=%x quotaOK=%v)", digest1, digest2, quotaOK)
	}

	// 3. Raft v0.3.0 3-to-4 node Joint-Consensus AddLearner + PromoteLearner + lease-free LinearizableGetReadIndex.
	cluster := raft.NewCluster([]string{"n1", "n2", "n3"}, raft.Config{
		PreVote:          true,
		LeaseReadEnabled: false,
		RPCTimeout:       200 * time.Millisecond,
	})
	defer cluster.Close()

	leader := cluster.Nodes["n1"]
	if err := leader.Campaign(runCtx); err != nil {
		return nil, fmt.Errorf("ops/raft: leader Campaign failed: %w", err)
	}
	if _, err := leader.ProposeKV(runCtx, "cluster/epoch", []byte(epochVal)); err != nil {
		return nil, fmt.Errorf("ops/raft: ProposeKV failed: %w", err)
	}

	// Register 4th node n4 as non-voting learner, catch up, then promote to full voting member via Joint Consensus!
	n4 := raft.NewNode(raft.Config{
		NodeID:     "n4",
		Peers:      []string{"n1", "n2", "n3"},
		NonVoter:   true,
		PreVote:    true,
		RPCTimeout: 200 * time.Millisecond,
		Transport:  cluster.Transport,
	})
	cluster.Nodes["n4"] = n4
	cluster.NodeOrder = append(cluster.NodeOrder, "n4")
	cluster.Transport.Register(n4)

	if _, err := leader.AddLearner(runCtx, "n4", ""); err != nil {
		return nil, fmt.Errorf("ops/raft: AddLearner(n4) failed: %w", err)
	}
	if _, err := leader.PromoteLearner(runCtx, "n4"); err != nil {
		return nil, fmt.Errorf("ops/raft: PromoteLearner(n4) failed: %w", err)
	}
	voters := leader.ClusterConfiguration().Voters
	if len(voters) != 4 {
		return nil, fmt.Errorf("ops/raft: expected 4 voting members after PromoteLearner, got %v", voters)
	}

	logLenBefore := len(leader.LogEntries())
	gotVal, readIdx, ok, err := leader.LinearizableGetReadIndex(runCtx, "cluster/epoch")
	if err != nil || !ok || string(gotVal) != epochVal {
		return nil, fmt.Errorf("ops/raft: LinearizableGetReadIndex failed: ok=%v val=%q err=%v", ok, string(gotVal), err)
	}
	logLenAfter := len(leader.LogEntries())
	zeroWALWrites := logLenAfter == logLenBefore
	rounds := leader.ReadIndexRounds()
	if !zeroWALWrites || rounds < 1 {
		return nil, fmt.Errorf("ops/raft: expected 0 log appends on ReadIndex (before=%d after=%d) and rounds>=1 (got %d)",
			logLenBefore, logLenAfter, rounds)
	}

	return &WasmWASIRaftGuardReport{
		WasmValidated:                true,
		WasmInvalidBytecodeRejected:  invalidRejected,
		WasmCallIndirectResult:       exec2.Results[0],
		WasmSnapshotDigestHex:        hex.EncodeToString(baseSnap.Digest[:]),
		WasmSnapshotRestoredExact:    snapExact,
		WASIQuotaEnforced:            quotaOK,
		WASIDeterministicStateDigest: hex.EncodeToString(digest1[:]),
		WASIReaddirEntries:           entries,
		RaftVotingMembers:            voters,
		RaftReadIndex:                readIdx,
		RaftReadIndexRounds:          rounds,
		RaftZeroWALWritesOnRead:      zeroWALWrites,
		RaftEpochValue:               string(gotVal),
		AllVerified:                  true,
	}, nil
}
