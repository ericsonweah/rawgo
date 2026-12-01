package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
)

// ErrReplicationChecksumMismatch indicates that a replicated WAL frame or snapshot
// failed SHA-256 integrity verification.
var ErrReplicationChecksumMismatch = errors.New("store: replication checksum mismatch")

// ErrStaleFencingToken indicates that a replicated WAL frame or snapshot was rejected
// because its leadership term or split-brain fencing token is older than the local node's authority.
var ErrStaleFencingToken = errors.New("store: stale fencing token or replication term")

// ErrReadOnlyReplica indicates that a local write transaction was rejected because
// this database node is currently fenced as a read-only cluster replica.
var ErrReadOnlyReplica = errors.New("store: write rejected on read-only replica")

// ErrWriteQuorumFailed indicates that a synchronous cluster write transaction failed
// to obtain acknowledgements from the required write quorum (e.g. majority of voting nodes).
var ErrWriteQuorumFailed = errors.New("store: synchronous write quorum not reached")

// WriteConcern specifies the cluster acknowledgment requirement before a write transaction commits.
type WriteConcern string

const (
	// WriteConcernLocal commits locally to the WAL immediately and replicates asynchronously.
	WriteConcernLocal WriteConcern = "local"
	// WriteConcernMajority requires synchronous acknowledgment from a majority quorum of voting cluster nodes.
	WriteConcernMajority WriteConcern = "majority"
	// WriteConcernAll requires synchronous acknowledgment from all active voting cluster nodes.
	WriteConcernAll WriteConcern = "all"
)

// WALQuorumCommitFunc is invoked during WithTx before local commit when WriteConcern is Majority or All.
type WALQuorumCommitFunc func(ctx context.Context, frame WALReplicationFrame, concern WriteConcern) error

// ReplicatedTableData represents the serialized schema and records of a table
// inside a WALReplicationFrame or ReplicationSnapshot.
type ReplicatedTableData struct {
	Schema  TableSchema       `json:"schema"`
	Records map[string]Record `json:"records"`
}

func (rtd *ReplicatedTableData) toTableData() *tableData {
	if rtd == nil {
		return nil
	}
	cols := make([]ColumnDef, len(rtd.Schema.Columns))
	copy(cols, rtd.Schema.Columns)
	recs := make(map[string]Record, len(rtd.Records))
	for id, rec := range rtd.Records {
		recs[id] = rec.Clone()
	}
	td := &tableData{
		Schema: TableSchema{
			Name:    rtd.Schema.Name,
			Columns: cols,
		},
		Records: recs,
	}
	td.rebuildIndexes()
	return td
}

func tableDataToReplicated(td *tableData) *ReplicatedTableData {
	if td == nil {
		return nil
	}
	cols := make([]ColumnDef, len(td.Schema.Columns))
	copy(cols, td.Schema.Columns)
	recs := make(map[string]Record, len(td.Records))
	for id, rec := range td.Records {
		recs[id] = rec.Clone()
	}
	return &ReplicatedTableData{
		Schema: TableSchema{
			Name:    td.Schema.Name,
			Columns: cols,
		},
		Records: recs,
	}
}

// WALReplicationFrame represents a single committed WAL transaction frame and its
// associated Eloquent ModelEvents ready for streaming cluster replication.
type WALReplicationFrame struct {
	NodeID       string                          `json:"node_id,omitempty"`
	Term         uint64                          `json:"term,omitempty"`
	FencingToken uint64                          `json:"fencing_token,omitempty"`
	TxID         uint64                          `json:"tx_id"`
	CommittedAt  time.Time                       `json:"committed_at"`
	Tables       map[string]*ReplicatedTableData `json:"tables"`
	Events       []ModelEvent                    `json:"events,omitempty"`
	Checksum     string                          `json:"checksum"`
}

// ReplicationSnapshot represents a full point-in-time database state snapshot
// for bootstrapping or catching up cluster replica nodes.
type ReplicationSnapshot struct {
	NodeID         string                          `json:"node_id,omitempty"`
	Term           uint64                          `json:"term,omitempty"`
	FencingToken   uint64                          `json:"fencing_token,omitempty"`
	LastTxID       uint64                          `json:"last_tx_id"`
	PeerWatermarks map[string]uint64               `json:"peer_watermarks,omitempty"`
	CapturedAt     time.Time                       `json:"captured_at"`
	Tables         map[string]*ReplicatedTableData `json:"tables"`
	Checksum       string                          `json:"checksum"`
}

// ComputeWALReplicationChecksum computes the canonical SHA-256 hex digest over txID and tables.
func ComputeWALReplicationChecksum(txID uint64, tables map[string]*ReplicatedTableData) (string, error) {
	raw, err := json.Marshal(struct {
		TxID   uint64                          `json:"tx_id"`
		Tables map[string]*ReplicatedTableData `json:"tables"`
	}{TxID: txID, Tables: tables})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// VerifyWALReplicationFrame validates the SHA-256 checksum of frame.
func VerifyWALReplicationFrame(frame WALReplicationFrame) error {
	expected, err := ComputeWALReplicationChecksum(frame.TxID, frame.Tables)
	if err != nil {
		return err
	}
	if frame.Checksum == "" || !strings.EqualFold(expected, frame.Checksum) {
		return fmt.Errorf("%w: tx_id=%d expected=%s got=%s", ErrReplicationChecksumMismatch, frame.TxID, expected, frame.Checksum)
	}
	return nil
}

// ComputeSnapshotChecksum computes the canonical SHA-256 hex digest over lastTxID and tables.
func ComputeSnapshotChecksum(lastTxID uint64, tables map[string]*ReplicatedTableData) (string, error) {
	raw, err := json.Marshal(struct {
		LastTxID uint64                          `json:"last_tx_id"`
		Tables   map[string]*ReplicatedTableData `json:"tables"`
	}{LastTxID: lastTxID, Tables: tables})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// VerifyReplicationSnapshot validates the SHA-256 checksum of snap.
func VerifyReplicationSnapshot(snap ReplicationSnapshot) error {
	expected, err := ComputeSnapshotChecksum(snap.LastTxID, snap.Tables)
	if err != nil {
		return err
	}
	if snap.Checksum == "" || !strings.EqualFold(expected, snap.Checksum) {
		return fmt.Errorf("%w: snapshot last_tx_id=%d expected=%s got=%s", ErrReplicationChecksumMismatch, snap.LastTxID, expected, snap.Checksum)
	}
	return nil
}

// WALReplicationHandler handles a locally committed WALReplicationFrame.
type WALReplicationHandler func(ctx context.Context, frame WALReplicationFrame)

type walRepSub struct {
	fn       WALReplicationHandler
	readOnly bool
}

// WALReplicationHub manages real-time WAL frame subscriptions and a bounded
// in-memory ring buffer of recent WALReplicationFrames for replica catch-up.
type WALReplicationHub struct {
	mu        sync.RWMutex
	db        *DB
	retention int
	history   []WALReplicationFrame
	nextSubID uint64
	subs      map[uint64]walRepSub
	dedupMu   sync.Mutex
	seenEvent map[string]time.Time
}

// NewWALReplicationHub creates a WALReplicationHub retaining up to retention frames.
func NewWALReplicationHub(db *DB, retention int) *WALReplicationHub {
	if retention <= 0 {
		retention = 512
	}
	return &WALReplicationHub{
		db:        db,
		retention: retention,
		subs:      make(map[uint64]walRepSub),
		seenEvent: make(map[string]time.Time),
	}
}

// SetRetentionLimit updates the maximum number of WALReplicationFrames retained in memory.
func (h *WALReplicationHub) SetRetentionLimit(n int) {
	if h == nil || n <= 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.retention = n
	if len(h.history) > h.retention {
		h.history = append([]WALReplicationFrame(nil), h.history[len(h.history)-h.retention:]...)
	}
}

// BufferedCount returns the number of WALReplicationFrames currently buffered in memory.
func (h *WALReplicationHub) BufferedCount() int {
	if h == nil {
		return 0
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.history)
}

// PublishLocal records a locally committed WALReplicationFrame in the ring buffer
// and broadcasts it to all active WAL replication subscribers.
func (h *WALReplicationHub) PublishLocal(ctx context.Context, frame WALReplicationFrame) {
	if h == nil {
		return
	}
	h.publishLocalOwned(ctx, cloneWALReplicationFrame(frame))
}

func (h *WALReplicationHub) publishLocalOwned(ctx context.Context, ownedFrame WALReplicationFrame) {
	if h == nil {
		return
	}
	var stackSubs [4]walRepSub
	handlers := stackSubs[:0]

	h.mu.Lock()
	if len(h.history) >= h.retention {
		copy(h.history, h.history[1:])
		h.history[len(h.history)-1] = ownedFrame
	} else {
		if h.history == nil {
			h.history = make([]WALReplicationFrame, 0, min(h.retention, 64))
		}
		h.history = append(h.history, ownedFrame)
	}
	for _, s := range h.subs {
		handlers = append(handlers, s)
	}
	h.mu.Unlock()

	for _, s := range handlers {
		if s.readOnly {
			s.fn(ctx, ownedFrame)
		} else {
			s.fn(ctx, cloneWALReplicationFrame(ownedFrame))
		}
	}
}

// Subscribe registers fn to receive all subsequent locally committed WALReplicationFrames.
func (h *WALReplicationHub) Subscribe(fn WALReplicationHandler) (string, func()) {
	return h.subscribeInternal(fn, false)
}

// SubscribeReadOnly registers a read-only WALReplicationHandler that promises not to mutate
// the received WALReplicationFrame or its nested maps/slices, avoiding deep-cloning per subscriber.
func (h *WALReplicationHub) SubscribeReadOnly(fn WALReplicationHandler) (string, func()) {
	return h.subscribeInternal(fn, true)
}

func (h *WALReplicationHub) subscribeInternal(fn WALReplicationHandler, readOnly bool) (string, func()) {
	if h == nil || fn == nil {
		return "", func() {}
	}
	h.mu.Lock()
	h.nextSubID++
	id := h.nextSubID
	h.subs[id] = walRepSub{fn: fn, readOnly: readOnly}
	h.mu.Unlock()

	subID := fmt.Sprintf("wal-sub-%d", id)
	var once sync.Once
	unsub := func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subs, id)
			h.mu.Unlock()
		})
	}
	return subID, unsub
}

// FramesSince returns all buffered WALReplicationFrames with TxID > sinceTxID, along with
// a boolean indicating whether the buffered history contiguously covers sinceTxID.
func (h *WALReplicationHub) FramesSince(sinceTxID uint64) ([]WALReplicationFrame, bool) {
	if h == nil {
		return nil, false
	}
	var currentTxID uint64
	if h.db != nil {
		currentTxID = h.db.LastTxID()
	}
	h.mu.RLock()
	defer h.mu.RUnlock()

	if sinceTxID >= currentTxID {
		return nil, true
	}
	if len(h.history) == 0 {
		return nil, sinceTxID == 0 && currentTxID == 0
	}
	earliest := h.history[0].TxID
	if sinceTxID+1 < earliest {
		return nil, false
	}
	var out []WALReplicationFrame
	for _, f := range h.history {
		if f.TxID > sinceTxID {
			out = append(out, cloneWALReplicationFrame(f))
		}
	}
	if uint64(len(out)) != currentTxID-sinceTxID {
		return nil, false
	}
	expected := sinceTxID + 1
	for _, f := range out {
		if f.TxID != expected {
			return nil, false
		}
		expected++
	}
	return out, true
}

// SubscribeSince replays buffered WAL frames with TxID > sinceTxID (if contiguously available)
// and subscribes fn to live subsequent WAL frames. If sinceTxID is older than the retained
// ring buffer, needSnapshot is returned as true so the caller can bootstrap from a snapshot first.
func (h *WALReplicationHub) SubscribeSince(ctx context.Context, sinceTxID uint64, fn WALReplicationHandler) (replayed int, needSnapshot bool, subID string, unsub func()) {
	if h == nil || fn == nil {
		return 0, false, "", func() {}
	}
	frames, contiguous := h.FramesSince(sinceTxID)
	if !contiguous {
		subID, unsub = h.Subscribe(fn)
		return 0, true, subID, unsub
	}
	for _, f := range frames {
		fn(ctx, f)
		replayed++
	}
	subID, unsub = h.Subscribe(fn)
	return replayed, false, subID, unsub
}

func cloneWALReplicationFrame(in WALReplicationFrame) WALReplicationFrame {
	out := in
	if in.Tables != nil {
		out.Tables = make(map[string]*ReplicatedTableData, len(in.Tables))
		for k, v := range in.Tables {
			if v == nil {
				out.Tables[k] = nil
				continue
			}
			cols := make([]ColumnDef, len(v.Schema.Columns))
			copy(cols, v.Schema.Columns)
			recs := make(map[string]Record, len(v.Records))
			for id, r := range v.Records {
				recs[id] = r.Clone()
			}
			out.Tables[k] = &ReplicatedTableData{
				Schema:  TableSchema{Name: v.Schema.Name, Columns: cols},
				Records: recs,
			}
		}
	}
	if len(in.Events) > 0 {
		out.Events = make([]ModelEvent, len(in.Events))
		copy(out.Events, in.Events)
	}
	return out
}

// WALReplication returns the DB's WALReplicationHub.
func (db *DB) WALReplication() *WALReplicationHub {
	if db == nil {
		return nil
	}
	db.eloquentMu.RLock()
	hub := db.walReplicationHub
	db.eloquentMu.RUnlock()
	if hub != nil {
		return hub
	}
	db.eloquentMu.Lock()
	defer db.eloquentMu.Unlock()
	if db.walReplicationHub == nil {
		db.walReplicationHub = NewWALReplicationHub(db, 512)
	}
	return db.walReplicationHub
}

// LastTxID returns the highest durably committed transaction ID on db.
func (db *DB) LastTxID() uint64 {
	if db == nil {
		return 0
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.lastTxID
}

// SetNodeID configures the logical cluster node identifier stamped onto locally committed WAL frames.
func (db *DB) SetNodeID(nodeID string) {
	if db == nil {
		return
	}
	db.mu.Lock()
	db.nodeID = strings.TrimSpace(nodeID)
	db.mu.Unlock()
}

// NodeID returns the logical cluster node identifier configured on db.
func (db *DB) NodeID() string {
	if db == nil {
		return ""
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.nodeID
}

// SetReplicationTerm updates the cluster leadership/epoch term stamped onto locally committed WAL frames.
func (db *DB) SetReplicationTerm(term uint64) {
	if db == nil {
		return
	}
	db.mu.Lock()
	db.replicationTerm = term
	db.mu.Unlock()
}

// ReplicationTerm returns the current cluster leadership/epoch term on db.
func (db *DB) ReplicationTerm() uint64 {
	if db == nil {
		return 0
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.replicationTerm
}

// SetFencingToken sets the monotonic split-brain fencing token stamped onto WAL frames and enforced on replication.
func (db *DB) SetFencingToken(token uint64) {
	if db == nil {
		return
	}
	db.mu.Lock()
	db.fencingToken = token
	db.mu.Unlock()
}

// FencingToken returns the current monotonic split-brain fencing token on db.
func (db *DB) FencingToken() uint64 {
	if db == nil {
		return 0
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.fencingToken
}

// AdvanceFencingToken atomically advances db's fencing token to at least max(current+1, minToken) and returns it.
func (db *DB) AdvanceFencingToken(minToken uint64) uint64 {
	if db == nil {
		return 0
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	next := db.fencingToken + 1
	if minToken > next {
		next = minToken
	}
	db.fencingToken = next
	return next
}

// SetRejectStaleFencing enables or disables strict rejection of replicated WAL frames and snapshots
// carrying a lower Term or FencingToken than the local node's current authority.
func (db *DB) SetRejectStaleFencing(enabled bool) {
	if db == nil {
		return
	}
	db.mu.Lock()
	db.rejectStaleFencing = enabled
	db.mu.Unlock()
}

// RejectStaleFencing reports whether strict split-brain fencing rejection is enabled on db.
func (db *DB) RejectStaleFencing() bool {
	if db == nil {
		return false
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.rejectStaleFencing
}

// SetReadOnlyReplica enables or disables read-only replica fencing on db.
// When enabled, local write transactions (WithTx) fail with ErrReadOnlyReplica, while replicated
// WAL frames and snapshots continue to apply cleanly.
func (db *DB) SetReadOnlyReplica(readOnly bool) {
	if db == nil {
		return
	}
	db.mu.Lock()
	db.readOnlyReplica = readOnly
	db.mu.Unlock()
}

// IsReadOnlyReplica reports whether db is currently fenced as a read-only replica.
func (db *DB) IsReadOnlyReplica() bool {
	if db == nil {
		return false
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.readOnlyReplica
}

// SetWriteConcern configures the cluster write acknowledgment level (WriteConcernLocal, WriteConcernMajority, WriteConcernAll).
func (db *DB) SetWriteConcern(concern WriteConcern) {
	if db == nil {
		return
	}
	if strings.TrimSpace(string(concern)) == "" {
		concern = WriteConcernLocal
	}
	db.mu.Lock()
	db.writeConcern = concern
	db.mu.Unlock()
}

// WriteConcern returns the configured cluster write concern on db.
func (db *DB) WriteConcern() WriteConcern {
	if db == nil {
		return WriteConcernLocal
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	if db.writeConcern == "" {
		return WriteConcernLocal
	}
	return db.writeConcern
}

// SetQuorumCommitter registers the callback used by WithTx to obtain synchronous quorum acknowledgments
// when WriteConcernMajority or WriteConcernAll is active.
func (db *DB) SetQuorumCommitter(fn WALQuorumCommitFunc) {
	if db == nil {
		return
	}
	db.mu.Lock()
	db.quorumCommitter = fn
	db.mu.Unlock()
}

// PeerWatermarks returns a copy of the highest applied TxID per origin cluster node ID.
func (db *DB) PeerWatermarks() map[string]uint64 {
	if db == nil {
		return nil
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	out := make(map[string]uint64, len(db.peerWatermarks))
	for k, v := range db.peerWatermarks {
		out[k] = v
	}
	return out
}

func (db *DB) buildWALReplicationFrameLocked(frame walFrame) *WALReplicationFrame {
	repTables := make(map[string]*ReplicatedTableData, len(frame.Tables))
	for tName, td := range frame.Tables {
		repTables[tName] = tableDataToReplicated(td)
	}
	return &WALReplicationFrame{
		NodeID:       db.nodeID,
		Term:         db.replicationTerm,
		FencingToken: db.fencingToken,
		TxID:         frame.TxID,
		CommittedAt:  frame.CommittedAt,
		Tables:       repTables,
		Checksum:     frame.Checksum,
	}
}

// ExportReplicationSnapshot exports a consistent, checksummed point-in-time snapshot of all tables in db.
func (db *DB) ExportReplicationSnapshot() (ReplicationSnapshot, error) {
	if db == nil {
		return ReplicationSnapshot{}, ErrClosed
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	if db.closed {
		return ReplicationSnapshot{}, ErrClosed
	}
	srcTables := db.currentReadableTablesLocked()
	repTables := make(map[string]*ReplicatedTableData, len(srcTables))
	for tName, td := range srcTables {
		repTables[tName] = tableDataToReplicated(td)
	}
	lastTx := db.syncedTxID
	if lastTx == 0 {
		lastTx = db.lastTxID
	}
	watermarks := make(map[string]uint64, len(db.peerWatermarks))
	for k, v := range db.peerWatermarks {
		watermarks[k] = v
	}
	if db.nodeID != "" && lastTx > watermarks[db.nodeID] {
		watermarks[db.nodeID] = lastTx
	}
	sum, err := ComputeSnapshotChecksum(lastTx, repTables)
	if err != nil {
		return ReplicationSnapshot{}, err
	}
	return ReplicationSnapshot{
		NodeID:         db.nodeID,
		Term:           db.replicationTerm,
		FencingToken:   db.fencingToken,
		LastTxID:       lastTx,
		PeerWatermarks: watermarks,
		CapturedAt:     time.Now().UTC(),
		Tables:         repTables,
		Checksum:       sum,
	}, nil
}

// ApplyReplicationSnapshot verifies snap's SHA-256 checksum, replaces or merges the replica's table state,
// persists a durable checkpoint, and emits Eloquent ModelEvents so local LiveQueryHub and RAG observers update.
func (db *DB) ApplyReplicationSnapshot(ctx context.Context, snap ReplicationSnapshot) (bool, error) {
	if db == nil {
		return false, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := VerifyReplicationSnapshot(snap); err != nil {
		return false, err
	}

	var derivedEvents []ModelEvent
	db.waitGroupCommitIdle()
	db.walIOMu.Lock()
	defer db.walIOMu.Unlock()
	err := func() error {
		db.mu.Lock()
		defer db.mu.Unlock()
		if db.closed {
			return ErrClosed
		}
		if db.rejectStaleFencing {
			if snap.Term > 0 && db.replicationTerm > 0 && snap.Term < db.replicationTerm {
				return fmt.Errorf("%w: snapshot term %d < local term %d", ErrStaleFencingToken, snap.Term, db.replicationTerm)
			}
			if snap.FencingToken > 0 && db.fencingToken > 0 && snap.FencingToken < db.fencingToken {
				return fmt.Errorf("%w: snapshot fencing_token %d < local fencing_token %d", ErrStaleFencingToken, snap.FencingToken, db.fencingToken)
			}
		}

		newTables := make(map[string]*tableData, len(snap.Tables))
		for tName, repTD := range snap.Tables {
			oldTD := db.tables[tName]
			nextTD := repTD.toTableData()
			if oldTD != nil && snap.LastTxID < db.lastTxID {
				mergedTD := oldTD.clone()
				for pk, rec := range nextTD.Records {
					if _, exists := mergedTD.Records[pk]; !exists {
						mergedTD.Records[pk] = rec.Clone()
					}
				}
				mergedTD.rebuildIndexes()
				nextTD = mergedTD
			}
			newTables[tName] = nextTD
			evs := db.diffTableRecordsToModelEventsLocked(tName, oldTD, nextTD, snap.NodeID, snap.LastTxID, snap.CapturedAt)
			derivedEvents = append(derivedEvents, evs...)
		}

		prevTables := make(map[string]*tableData, len(db.tables))
		for k, v := range db.tables {
			prevTables[k] = v
		}
		db.tables = newTables
		if snap.LastTxID > db.lastTxID {
			db.lastTxID = snap.LastTxID
		}
		db.syncedTables = db.tables
		db.syncedTxID = db.lastTxID
		if db.lastTxID > 0 {
			db.recordMVCCCommitLocked(db.lastTxID, snap.CapturedAt, prevTables, newTables, nil)
		}
		if snap.Term > db.replicationTerm {
			db.replicationTerm = snap.Term
		}
		if snap.FencingToken > db.fencingToken {
			db.fencingToken = snap.FencingToken
		}
		if db.peerWatermarks == nil {
			db.peerWatermarks = make(map[string]uint64)
		}
		for k, v := range snap.PeerWatermarks {
			if v > db.peerWatermarks[k] {
				db.peerWatermarks[k] = v
			}
		}
		if snap.NodeID != "" && snap.LastTxID > db.peerWatermarks[snap.NodeID] {
			db.peerWatermarks[snap.NodeID] = snap.LastTxID
		}
		return db.writeCheckpointLocked()
	}()
	if err != nil {
		return false, err
	}

	for _, ev := range derivedEvents {
		db.publishReplicatedModelEvent(ctx, ev)
	}
	return true, nil
}

// ApplyWALFrame verifies frame's SHA-256 checksum, idempotently applies its table state to db,
// writes to the local WAL and checkpoint, and fires Eloquent ModelEvents on the replica node
// (updating LiveQueryHub, Reactive Blade Components, ObserveSearchable/ObserveHybridRAG, and GraphQL subscriptions)
// without re-broadcasting the frame as a new local WAL commit.
func (db *DB) ApplyWALFrame(ctx context.Context, frame WALReplicationFrame) (bool, error) {
	if db == nil {
		return false, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := VerifyWALReplicationFrame(frame); err != nil {
		return false, err
	}

	var derivedEvents []ModelEvent
	var applied bool

	db.waitGroupCommitIdle()
	db.walIOMu.Lock()
	defer db.walIOMu.Unlock()

	err := func() error {
		db.mu.Lock()
		defer db.mu.Unlock()
		if db.closed {
			return ErrClosed
		}
		if db.rejectStaleFencing {
			if frame.Term > 0 && db.replicationTerm > 0 && frame.Term < db.replicationTerm {
				return fmt.Errorf("%w: frame term %d < local term %d", ErrStaleFencingToken, frame.Term, db.replicationTerm)
			}
			if frame.FencingToken > 0 && db.fencingToken > 0 && frame.FencingToken < db.fencingToken {
				return fmt.Errorf("%w: frame fencing_token %d < local fencing_token %d", ErrStaleFencingToken, frame.FencingToken, db.fencingToken)
			}
		}
		// Loop guard: ignore frames originated by this node itself.
		if frame.NodeID != "" && db.nodeID != "" && frame.NodeID == db.nodeID {
			return nil
		}
		if db.peerWatermarks == nil {
			db.peerWatermarks = make(map[string]uint64)
		}
		if frame.NodeID != "" {
			if frame.TxID <= db.peerWatermarks[frame.NodeID] {
				return nil
			}
		} else if frame.TxID <= db.lastTxID {
			return nil
		}

		prevTables := make(map[string]*tableData, len(db.tables))
		for k, v := range db.tables {
			prevTables[k] = v
		}
		nextTables := make(map[string]*tableData, len(db.tables)+len(frame.Tables))
		for k, v := range db.tables {
			nextTables[k] = v
		}
		changedTables := make(map[string]*tableData, len(frame.Tables))
		for tName, repTD := range frame.Tables {
			oldTD := nextTables[tName]
			if repTD == nil {
				evs := db.diffTableRecordsToModelEventsLocked(tName, oldTD, nil, frame.NodeID, frame.TxID, frame.CommittedAt)
				derivedEvents = append(derivedEvents, evs...)
				delete(nextTables, tName)
				changedTables[tName] = nil
				continue
			}
			nextTD := repTD.toTableData()
			if oldTD != nil && (frame.TxID <= db.lastTxID || (len(repTD.Records) == 0 && len(frame.Events) == 0)) {
				mergedTD := oldTD.clone()
				for pk, rec := range nextTD.Records {
					mergedTD.Records[pk] = rec.Clone()
				}
				for _, ev := range frame.Events {
					if ev.Table == tName && ev.Stage == "deleted" && ev.ModelID != "" {
						delete(mergedTD.Records, ev.ModelID)
					}
				}
				mergedTD.rebuildIndexes()
				nextTD = mergedTD
			}
			evs := db.diffTableRecordsToModelEventsLocked(tName, oldTD, nextTD, frame.NodeID, frame.TxID, frame.CommittedAt)
			derivedEvents = append(derivedEvents, evs...)
			nextTables[tName] = nextTD
			changedTables[tName] = nextTD
		}

		if frame.TxID > db.lastTxID {
			db.lastTxID = frame.TxID
		} else {
			db.lastTxID++
		}
		db.recordMVCCCommitLocked(db.lastTxID, frame.CommittedAt, prevTables, nextTables, nil)
		db.tables = nextTables
		db.syncedTables = nextTables
		db.syncedTxID = db.lastTxID
		if frame.Term > db.replicationTerm {
			db.replicationTerm = frame.Term
		}
		if frame.FencingToken > db.fencingToken {
			db.fencingToken = frame.FencingToken
		}
		if frame.NodeID != "" {
			db.peerWatermarks[frame.NodeID] = frame.TxID
		}

		if db.walFile != nil {
			if bp, bErr := encodeBinaryWALFrame(frame.TxID, frame.CommittedAt, changedTables); bErr == nil {
				_, _ = db.walFile.Write(*bp)
				putWALBuf(bp)
				_ = db.walFile.Sync()
			}
		}
		applied = true
		return db.writeCheckpointLocked()
	}()
	if err != nil {
		return false, err
	}
	if !applied {
		return false, nil
	}

	// Emit bundled or diff-derived ModelEvents so local subscribers, LiveQueryHub, Blade, RAG, and GraphQL react.
	emittedKeys := make(map[string]bool, len(frame.Events)+len(derivedEvents))
	for _, ev := range frame.Events {
		ev.Committed = true
		ev.Replicated = true
		if ev.OriginNodeID == "" {
			ev.OriginNodeID = frame.NodeID
		}
		if ev.TxID == 0 {
			ev.TxID = frame.TxID
		}
		key := fmt.Sprintf("%s:%s:%s", ev.Table, ev.Stage, ev.ModelID)
		emittedKeys[key] = true
		db.publishReplicatedModelEvent(ctx, ev)
	}
	for _, ev := range derivedEvents {
		key := fmt.Sprintf("%s:%s:%s", ev.Table, ev.Stage, ev.ModelID)
		if emittedKeys[key] {
			continue
		}
		emittedKeys[key] = true
		db.publishReplicatedModelEvent(ctx, ev)
	}
	return true, nil
}

// ApplyReplicatedModelEvent publishes a replicated ModelEvent onto db.ModelEvents() with deduplication.
func (db *DB) ApplyReplicatedModelEvent(ctx context.Context, ev ModelEvent) bool {
	if db == nil {
		return false
	}
	if ev.OriginNodeID != "" && db.NodeID() != "" && ev.OriginNodeID == db.NodeID() {
		return false
	}
	ev.Committed = true
	ev.Replicated = true
	return db.publishReplicatedModelEvent(ctx, ev)
}

func (db *DB) publishReplicatedModelEvent(ctx context.Context, ev ModelEvent) bool {
	hub := db.WALReplication()
	if hub != nil {
		dedupKey := fmt.Sprintf("%s|%d|%s|%s|%s", ev.OriginNodeID, ev.TxID, ev.Table, ev.Stage, ev.ModelID)
		hub.dedupMu.Lock()
		if len(hub.seenEvent) > 2048 {
			cutoff := time.Now().Add(-30 * time.Second)
			for k, ts := range hub.seenEvent {
				if ts.Before(cutoff) {
					delete(hub.seenEvent, k)
				}
			}
		}
		if ev.TxID > 0 || ev.OriginNodeID != "" {
			if _, exists := hub.seenEvent[dedupKey]; exists {
				hub.dedupMu.Unlock()
				return false
			}
			hub.seenEvent[dedupKey] = time.Now()
		}
		hub.dedupMu.Unlock()
	}

	payload := map[string]any{
		"event_name":     ev.EventName,
		"table":          ev.Table,
		"stage":          ev.Stage,
		"model_id":       ev.ModelID,
		"model":          ev.Model,
		"committed":      true,
		"replicated":     true,
		"origin_node_id": ev.OriginNodeID,
		"tx_id":          ev.TxID,
		"timestamp":      ev.Timestamp,
	}
	if len(ev.DirtyColumns) > 0 {
		payload["dirty_columns"] = ev.DirtyColumns
		payload["diff"] = ev.Diff
	}
	if ev.TenantID != "" {
		payload["tenant_id"] = ev.TenantID
	}
	db.emitEvent(ctx, ev.EventName, payload)
	db.ModelEvents().Publish(ctx, ev)
	return true
}

func (db *DB) diffTableRecordsToModelEventsLocked(table string, oldTD, newTD *tableData, originNodeID string, txID uint64, ts time.Time) []ModelEvent {
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	meta := lookupTableMeta(table)
	hiddenCols := make(map[string]bool)
	softDeleteCol := ""
	rlsCol := ""
	if meta != nil {
		for _, fm := range meta.Fields {
			if fm.Hidden {
				hiddenCols[fm.Column] = true
			}
		}
		if meta.SoftDeleteField != nil {
			softDeleteCol = meta.SoftDeleteField.Column
		}
		if meta.RLSField != nil {
			rlsCol = meta.RLSField.Column
		}
	}
	extractRecTenant := func(rec Record) string {
		if rec == nil {
			return ""
		}
		if rlsCol != "" {
			return strings.TrimSpace(rec.String(rlsCol))
		}
		return strings.TrimSpace(rec.String("tenant_id"))
	}

	var oldRecs map[string]Record
	if oldTD != nil {
		oldRecs = oldTD.Records
	}
	var newRecs map[string]Record
	if newTD != nil {
		newRecs = newTD.Records
	}

	var events []ModelEvent

	// Collect sorted IDs for deterministic event ordering.
	newIDs := make([]string, 0, len(newRecs))
	for id := range newRecs {
		newIDs = append(newIDs, id)
	}
	sort.Strings(newIDs)

	for _, id := range newIDs {
		newRec := newRecs[id]
		oldRec, existed := oldRecs[id]
		if !existed {
			events = append(events, ModelEvent{
				EventName:    "eloquent." + table + ".created",
				Table:        table,
				Stage:        "created",
				ModelID:      id,
				TenantID:     extractRecTenant(newRec),
				Model:        db.sanitizeReplicatedRecord(newRec, meta, hiddenCols),
				Committed:    true,
				Replicated:   true,
				OriginNodeID: originNodeID,
				TxID:         txID,
				Timestamp:    ts,
			})
			continue
		}
		if reflect.DeepEqual(oldRec, newRec) {
			continue
		}

		stage := "updated"
		if softDeleteCol != "" {
			oldSD := strings.TrimSpace(oldRec.String(softDeleteCol))
			newSD := strings.TrimSpace(newRec.String(softDeleteCol))
			if oldSD == "" && newSD != "" {
				stage = "deleted"
			} else if oldSD != "" && newSD == "" {
				stage = "restored"
			}
		}

		var dirtyCols []string
		var diffMap map[string]DirtyField
		colSet := make(map[string]bool, len(oldRec)+len(newRec))
		for k := range oldRec {
			colSet[k] = true
		}
		for k := range newRec {
			colSet[k] = true
		}
		cols := make([]string, 0, len(colSet))
		for k := range colSet {
			cols = append(cols, k)
		}
		sort.Strings(cols)
		for _, col := range cols {
			if hiddenCols[col] {
				continue
			}
			ov := oldRec[col]
			nv := newRec[col]
			if !reflect.DeepEqual(ov, nv) {
				dirtyCols = append(dirtyCols, col)
				if diffMap == nil {
					diffMap = make(map[string]DirtyField)
				}
				diffMap[col] = DirtyField{Old: ov, New: nv}
			}
		}

		events = append(events, ModelEvent{
			EventName:    "eloquent." + table + "." + stage,
			Table:        table,
			Stage:        stage,
			ModelID:      id,
			TenantID:     extractRecTenant(newRec),
			Model:        db.sanitizeReplicatedRecord(newRec, meta, hiddenCols),
			DirtyColumns: dirtyCols,
			Diff:         diffMap,
			Committed:    true,
			Replicated:   true,
			OriginNodeID: originNodeID,
			TxID:         txID,
			Timestamp:    ts,
		})
	}

	oldIDs := make([]string, 0, len(oldRecs))
	for id := range oldRecs {
		if _, stillExists := newRecs[id]; !stillExists {
			oldIDs = append(oldIDs, id)
		}
	}
	sort.Strings(oldIDs)
	for _, id := range oldIDs {
		oldRec := oldRecs[id]
		events = append(events, ModelEvent{
			EventName:    "eloquent." + table + ".deleted",
			Table:        table,
			Stage:        "deleted",
			ModelID:      id,
			TenantID:     extractRecTenant(oldRec),
			Model:        db.sanitizeReplicatedRecord(oldRec, meta, hiddenCols),
			Committed:    true,
			Replicated:   true,
			OriginNodeID: originNodeID,
			TxID:         txID,
			Timestamp:    ts,
		})
	}

	return events
}

func (db *DB) sanitizeReplicatedRecord(rec Record, meta *modelMeta, hiddenCols map[string]bool) map[string]any {
	if rec == nil {
		return map[string]any{}
	}
	if meta != nil {
		val := recordToStructValueWithDB(rec, meta, db)
		return toMapReflect(val)
	}
	out := make(map[string]any, len(rec))
	for k, v := range rec {
		if hiddenCols[k] {
			continue
		}
		out[k] = cloneValue(v)
	}
	return out
}
