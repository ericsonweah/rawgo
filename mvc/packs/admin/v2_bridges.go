package admin

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/crdt"
	"github.com/ericsonweah/rawgo/primitives/raft"
	"github.com/ericsonweah/rawgo/primitives/wasi"
	"github.com/ericsonweah/rawgo/primitives/wasm"
)

// RaftAdminReplicator bridges primitives/raft v0.3.0 (ProposeKV + lease-free LinearizableGetReadIndex)
// into primitives/admin's ClusterReplicator contract for multi-node Admin & CMS clusters.
type RaftAdminReplicator struct {
	Node *raft.Node
}

// NewRaftAdminReplicator constructs a linearizable Raft ClusterReplicator for *admin.Panel.
func NewRaftAdminReplicator(node *raft.Node) *RaftAdminReplicator {
	return &RaftAdminReplicator{Node: node}
}

func (r *RaftAdminReplicator) ProposeAdminState(ctx context.Context, key string, data []byte) error {
	if r == nil || r.Node == nil {
		return errors.New("mvc/packs/admin: nil raft.Node")
	}
	_, err := r.Node.ProposeKV(ctx, key, data)
	return err
}

func (r *RaftAdminReplicator) LinearizableReadAdminState(ctx context.Context, key string) ([]byte, bool, error) {
	if r == nil || r.Node == nil {
		return nil, false, errors.New("mvc/packs/admin: nil raft.Node")
	}
	val, _, ok, err := r.Node.LinearizableGetReadIndex(ctx, key)
	return val, ok, err
}

// CRDTCollabEngine implements rawadmin.CollabEngine backed by primitives/crdt v0.3.0:
//   - PeritextRichText (Fugue character tree + inline mark spans) per block
//   - MoveTree (Kleppmann cycle-free replicated hierarchy) for concurrent block reorganizations
type CRDTCollabEngine struct {
	mu        sync.Mutex
	replicaID string
	peerTTL   time.Duration
	rooms     map[string]*crdtCollabRoom
}

type crdtCollabRoom struct {
	seq      uint64
	tree     *crdt.MoveTree
	blocks   map[string]*crdt.PeritextRichText
	peers    map[string]rawadmin.CollabPeer
	ops      []rawadmin.CollabOperation
}

// NewCRDTCollabEngine initializes a Peritext + MoveTree collaborative CMS Studio engine.
func NewCRDTCollabEngine(replicaID string, peerTTL time.Duration) *CRDTCollabEngine {
	if strings.TrimSpace(replicaID) == "" {
		replicaID = "admin-replica-1"
	}
	if peerTTL <= 0 {
		peerTTL = 2 * time.Minute
	}
	return &CRDTCollabEngine{
		replicaID: replicaID,
		peerTTL:   peerTTL,
		rooms:     make(map[string]*crdtCollabRoom),
	}
}

func (e *CRDTCollabEngine) getRoomLocked(docKey string) *crdtCollabRoom {
	rm, ok := e.rooms[docKey]
	if !ok {
		rm = &crdtCollabRoom{
			tree:   crdt.NewMoveTree(e.replicaID),
			blocks: make(map[string]*crdt.PeritextRichText),
			peers:  make(map[string]rawadmin.CollabPeer),
		}
		e.rooms[docKey] = rm
	}
	return rm
}

func (e *CRDTCollabEngine) ensureBlockLocked(rm *crdtCollabRoom, blockID string) *crdt.PeritextRichText {
	doc, ok := rm.blocks[blockID]
	if !ok {
		doc = crdt.NewPeritextRichText(e.replicaID)
		rm.blocks[blockID] = doc
	}
	return doc
}

func (e *CRDTCollabEngine) Heartbeat(_ context.Context, docKey string, peer rawadmin.CollabPeer) ([]rawadmin.CollabPeer, error) {
	now := time.Now().UTC()
	peer.UpdatedAt = now
	e.mu.Lock()
	defer e.mu.Unlock()
	rm := e.getRoomLocked(docKey)
	rm.peers[peer.ActorID] = peer
	return e.livePeersLocked(rm, now), nil
}

func (e *CRDTCollabEngine) ApplyOp(_ context.Context, docKey string, op rawadmin.CollabOperation) (rawadmin.CollabSessionSnapshot, error) {
	now := time.Now().UTC()
	e.mu.Lock()
	defer e.mu.Unlock()
	rm := e.getRoomLocked(docKey)
	rm.seq++
	op.Seq = rm.seq
	op.Timestamp = now

	if op.BlockID != "" {
		parent := op.ParentID
		if parent == "" {
			parent = crdt.TreeRootID
		}
		if !rm.tree.IsLive(op.BlockID) && op.Kind != "delete_block" {
			_, _ = rm.tree.MoveNode(op.BlockID, parent, map[string]string{"block_id": op.BlockID})
		}
		doc := e.ensureBlockLocked(rm, op.BlockID)
		switch op.Kind {
		case "insert_text":
			idx := max(0, min(doc.Len(), op.Index))
			if _, err := doc.InsertText(idx, op.Text); err != nil {
				return rawadmin.CollabSessionSnapshot{}, err
			}
		case "delete_text":
			start := max(0, min(doc.Len(), op.Index))
			length := max(0, min(doc.Len()-start, op.Length))
			if length > 0 {
				if _, err := doc.DeleteRange(start, length); err != nil {
					return rawadmin.CollabSessionSnapshot{}, err
				}
			}
		case "add_mark":
			start := max(0, min(doc.Len(), op.Index))
			end := max(start, min(doc.Len(), start+max(1, op.Length)))
			mt := crdt.MarkBold
			switch strings.ToLower(op.MarkType) {
			case "italic":
				mt = crdt.MarkItalic
			case "code":
				mt = crdt.MarkCode
			case "link":
				mt = crdt.MarkLink
			}
			_, _ = doc.AddMark(start, end, mt, nil, crdt.MarkExpandOptions{})
		case "move_block":
			if _, err := rm.tree.MoveNode(op.BlockID, parent, map[string]string{"block_id": op.BlockID}); err != nil {
				return rawadmin.CollabSessionSnapshot{}, err
			}
		case "delete_block":
			_, _ = rm.tree.DeleteNode(op.BlockID)
		}
	}

	if len(rm.ops) >= 512 {
		rm.ops = append(rm.ops[1:], op)
	} else {
		rm.ops = append(rm.ops, op)
	}
	if op.ActorID != "" {
		p := rm.peers[op.ActorID]
		p.ActorID = op.ActorID
		if p.Name == "" {
			p.Name = op.ActorID
		}
		p.BlockID = op.BlockID
		p.UpdatedAt = now
		rm.peers[op.ActorID] = p
	}
	return e.snapshotLocked(docKey, rm, 0, now), nil
}

func (e *CRDTCollabEngine) Snapshot(_ context.Context, docKey string, sinceSeq uint64) (rawadmin.CollabSessionSnapshot, error) {
	now := time.Now().UTC()
	e.mu.Lock()
	defer e.mu.Unlock()
	rm := e.getRoomLocked(docKey)
	return e.snapshotLocked(docKey, rm, sinceSeq, now), nil
}

// MergePeerEngine merges all PeritextRichText and MoveTree operations for docKey from peer into e,
// proving conflict-free, cycle-free convergence across concurrent Admin nodes.
func (e *CRDTCollabEngine) MergePeerEngine(peer *CRDTCollabEngine, docKey string) error {
	if peer == nil || peer == e {
		return nil
	}
	peer.mu.Lock()
	peerRm, exists := peer.rooms[docKey]
	var treeOps []crdt.MoveOp
	blockOps := make(map[string][]crdt.PeritextOp)
	if exists {
		treeOps = peerRm.tree.ExportOps()
		for bid, doc := range peerRm.blocks {
			blockOps[bid] = doc.ExportOps()
		}
	}
	peer.mu.Unlock()
	if !exists {
		return nil
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	rm := e.getRoomLocked(docKey)
	rm.tree.ApplyMoveOps(treeOps)
	if err := rm.tree.CheckInvariants(); err != nil {
		return err
	}
	for bid, ops := range blockOps {
		doc := e.ensureBlockLocked(rm, bid)
		if err := doc.ApplyOps(ops); err != nil {
			return err
		}
	}
	return nil
}

func (e *CRDTCollabEngine) livePeersLocked(rm *crdtCollabRoom, now time.Time) []rawadmin.CollabPeer {
	var out []rawadmin.CollabPeer
	for id, p := range rm.peers {
		if now.Sub(p.UpdatedAt) > e.peerTTL {
			delete(rm.peers, id)
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ActorID < out[j].ActorID })
	return out
}

func (e *CRDTCollabEngine) snapshotLocked(docKey string, rm *crdtCollabRoom, sinceSeq uint64, now time.Time) rawadmin.CollabSessionSnapshot {
	texts := make(map[string]string, len(rm.blocks))
	for bid, doc := range rm.blocks {
		texts[bid] = doc.PlainText()
	}
	var ops []rawadmin.CollabOperation
	for _, o := range rm.ops {
		if o.Seq > sinceSeq {
			ops = append(ops, o)
		}
	}
	return rawadmin.CollabSessionSnapshot{
		DocumentKey: docKey,
		ReplicaText: texts,
		BlockOrder:  slices.Clone(rm.tree.ChildrenOf(crdt.TreeRootID)),
		Peers:       e.livePeersLocked(rm, now),
		Operations:  ops,
		LatestSeq:   rm.seq,
	}
}

// WASICustomBlockQuotas configures hard per-invocation resource limits for WASI-sandboxed custom blocks.
type WASICustomBlockQuotas struct {
	MaxFuel        uint64
	MaxVFSBytes    uint64
	MaxOpenFDs     int
	MaxStdoutBytes uint64
}

// BuildVerifiedMetricCardWasmModule builds a statically validated W3C Wasm 1.0 module
// exporting `compute_score(input: i32) -> i32` (`input * 10 + 100`) used by default WASI metric blocks.
func BuildVerifiedMetricCardWasmModule() []byte {
	mb := wasm.NewModuleBuilder().WithMemory(1, 2)
	var body []byte
	body = append(body, wasm.OpLocalGet, 0)
	body = append(body, wasm.I32Const(10)...)
	body = append(body, wasm.OpI32Mul)
	body = append(body, wasm.I32Const(100)...)
	body = append(body, wasm.OpI32Add, wasm.OpEnd)
	mb.AddFunction("compute_score", []wasm.ValType{wasm.ValI32}, []wasm.ValType{wasm.ValI32}, nil, body)
	return mb.Build()
}

// NewWASISandboxedBlockRenderer validates Wasm 1.0 bytecode via wasm.ParseAndValidateModule,
// captures a golden SHA-256 InstanceSnapshot, and executes each block render inside a fresh
// quota-bounded wasi.Sandbox + snapshot-restored Wasm instance.
func NewWASISandboxedBlockRenderer(
	wasmBytes []byte,
	exportFunc string,
	quotas WASICustomBlockQuotas,
	formatHTML func(blk rawadmin.ContentBlock, wasmResult uint64, stateDigestHex string) string,
) (rawadmin.CustomBlockRenderer, error) {
	mod, err := wasm.ParseAndValidateModule(wasmBytes)
	if err != nil {
		return nil, fmt.Errorf("mvc/packs/admin: Wasm static validation failed: %w", err)
	}
	sbCfg := wasm.DefaultSandboxConfig()
	if quotas.MaxFuel > 0 {
		sbCfg.MaxFuel = quotas.MaxFuel
	} else {
		sbCfg.MaxFuel = 50_000
	}
	inst, err := wasm.Instantiate(mod, sbCfg)
	if err != nil {
		return nil, fmt.Errorf("mvc/packs/admin: Wasm instantiate failed: %w", err)
	}
	goldenSnap, err := inst.CaptureSnapshot()
	if err != nil {
		return nil, err
	}
	if err := goldenSnap.VerifyDigest(); err != nil {
		return nil, err
	}

	if quotas.MaxVFSBytes == 0 {
		quotas.MaxVFSBytes = 4096
	}
	if quotas.MaxOpenFDs <= 0 {
		quotas.MaxOpenFDs = 8
	}
	if quotas.MaxStdoutBytes == 0 {
		quotas.MaxStdoutBytes = 2048
	}
	if exportFunc == "" {
		exportFunc = "compute_score"
	}

	var mu sync.Mutex
	return func(ctx context.Context, blk rawadmin.ContentBlock) (string, error) {
		// 1. Enforce WASI preview1 VFS & stdout quotas on block payload bytes
		wasiSB := wasi.NewSandbox(wasi.Config{
			MaxVFSBytes:    quotas.MaxVFSBytes,
			MaxOpenFDs:     quotas.MaxOpenFDs,
			MaxStdoutBytes: quotas.MaxStdoutBytes,
			Mounts: []wasi.PreopenMount{
				{GuestPath: "/block", Rights: wasi.RightAll},
			},
		})
		fd, errno := wasiSB.PathOpen(3, "input.txt", wasi.RightFDRead|wasi.RightFDWrite, true)
		if errno != wasi.ErrnoSuccess {
			return "", fmt.Errorf("wasi sandbox PathOpen failed: errno=%d", errno)
		}
		if _, errno := wasiSB.FDPwrite(fd, []byte(blk.Text), 0); errno != wasi.ErrnoSuccess {
			return "", fmt.Errorf("wasi sandbox VFS quota exceeded (errno=%d)", errno)
		}
		if _, errno := wasiSB.FDWrite(1, []byte(blk.Text)); errno != wasi.ErrnoSuccess {
			return "", fmt.Errorf("wasi sandbox stdout quota exceeded (errno=%d)", errno)
		}
		digest := wasiSB.StateDigest()
		digestHex := hex.EncodeToString(digest[:8])

		// 2. Execute Wasm function deterministically from restored golden snapshot
		var arg uint64 = uint64(len(blk.Text))
		if blk.Attrs != nil && blk.Attrs["input"] != "" {
			if parsed, pErr := strconv.ParseUint(blk.Attrs["input"], 10, 32); pErr == nil {
				arg = parsed
			}
		}

		mu.Lock()
		if rErr := inst.RestoreSnapshot(goldenSnap); rErr != nil {
			mu.Unlock()
			return "", rErr
		}
		execRes, callErr := inst.Call(ctx, exportFunc, arg)
		mu.Unlock()
		if callErr != nil {
			return "", fmt.Errorf("wasm sandbox execution trapped: %w", callErr)
		}
		var outVal uint64
		if len(execRes.Results) > 0 {
			outVal = execRes.Results[0]
		}
		if formatHTML != nil {
			return formatHTML(blk, outVal, digestHex), nil
		}
		return fmt.Sprintf(
			`<aside class="rg-callout" role="note"><strong>WASI Sandboxed Block</strong> · <p>%s</p><small>Computed=%d · WASI Digest=%s</small></aside>`,
			html.EscapeString(blk.Text),
			outVal,
			digestHex,
		), nil
	}, nil
}
