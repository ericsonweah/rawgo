package crdt

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// WALMagic is the 8-byte header written at offset 0 of every DocumentStore WAL file.
	WALMagic = "RWCRDWL1"
	// SnapshotMagic identifies atomic snapshot files written by DocumentStore.
	SnapshotMagic = "RWCRDSNP1"

	walRecordHeaderBytes = 9
	maxWALRecordBytes    = 64 << 20 // 64 MiB safety cap per WAL record

	walKindDelta     uint8 = 1
	walKindDocState  uint8 = 2
	walKindDeleteDoc uint8 = 3
)

var (
	ErrStoreLocked = errors.New("crdt: document store directory is locked")
	ErrStoreClosed = errors.New("crdt: document store is closed")
	ErrCorruptWAL  = errors.New("crdt: corrupt WAL or snapshot header")

	crc32cTable = crc32.MakeTable(crc32.Castagnoli)
)

// StoreOptions configures durability and automatic compaction policies for DocumentStore.
type StoreOptions struct {
	NodeID                string
	SyncWrites            bool
	AutoCompactWALRecords int
	DocOptions            DocumentOptions
}

// StoreStats reports operational metrics and crash-recovery telemetry for a DocumentStore.
type StoreStats struct {
	WALRecords         uint64 `json:"wal_records"`
	WALBytes           int64  `json:"wal_bytes"`
	SnapshotsWritten   uint64 `json:"snapshots_written"`
	TornTailRecoveries uint64 `json:"torn_tail_recoveries"`
	TruncatedBytes     int64  `json:"truncated_bytes"`
	DocumentCount      int    `json:"document_count"`
}

// StoreInspection summarizes on-disk health of a DocumentStore directory without acquiring an exclusive lock.
type StoreInspection struct {
	Dir                string   `json:"dir"`
	LockFileExists     bool     `json:"lock_file_exists"`
	SnapshotExists     bool     `json:"snapshot_exists"`
	SnapshotValid      bool     `json:"snapshot_valid"`
	SnapshotBytes      int64    `json:"snapshot_bytes"`
	SnapshotDocs       int      `json:"snapshot_docs"`
	TempSnapshotExists bool     `json:"temp_snapshot_exists"`
	WALExists          bool     `json:"wal_exists"`
	WALBytes           int64    `json:"wal_bytes"`
	WALMagicValid      bool     `json:"wal_magic_valid"`
	WALValidRecords    int      `json:"wal_valid_records"`
	WALTornTail        bool     `json:"wal_torn_tail"`
	WALTornTailBytes   int64    `json:"wal_torn_tail_bytes"`
	DocumentIDs        []string `json:"document_ids,omitempty"`
}

type snapshotFileEnvelope struct {
	Magic     string          `json:"magic"`
	CRC32C    uint32          `json:"crc32c"`
	CreatedAt int64           `json:"created_at"`
	Payload   json.RawMessage `json:"payload"`
}

type walDocStateEntry struct {
	NodeID   string            `json:"node_id"`
	Snapshot *DocumentSnapshot `json:"snapshot"`
	OpLog    []OpEntry         `json:"op_log,omitempty"`
}

type walDeleteEntry struct {
	DocID string `json:"doc_id"`
}

// DocumentStore provides crash-durable persistence for CRDT Documents backed by a
// CRC32C Castagnoli Write-Ahead Log ("RWCRDWL1"), atomic snapshots, and LOCK file fencing.
type DocumentStore struct {
	mu         sync.RWMutex
	dir        string
	opts       StoreOptions
	lockFile   *os.File
	walFile    *os.File
	walScratch []byte
	walSize    int64
	closed     bool
	docs       map[string]*Document
	stats      StoreStats
}

// OpenDocumentStore opens or initializes a crash-durable DocumentStore at dir with fsync enabled.
func OpenDocumentStore(dir string) (*DocumentStore, error) {
	return OpenDocumentStoreWithOptions(dir, StoreOptions{
		NodeID:     "store-node",
		SyncWrites: true,
	})
}

// OpenDocumentStoreWithOptions opens or initializes a DocumentStore with explicit StoreOptions.
func OpenDocumentStoreWithOptions(dir string, opts StoreOptions) (*DocumentStore, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, errors.New("crdt: store directory path must not be empty")
	}
	if strings.TrimSpace(opts.NodeID) == "" {
		opts.NodeID = "store-node"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}

	lockFile, err := lockStoreFile(dir)
	if err != nil {
		return nil, err
	}

	s := &DocumentStore{
		dir:      dir,
		opts:     opts,
		lockFile: lockFile,
		docs:     make(map[string]*Document),
	}

	if err := s.recoverLocked(); err != nil {
		_ = unlockStoreFile(dir, lockFile)
		return nil, err
	}
	return s, nil
}

func computeRecordCRC32C(kind uint8, payload []byte) uint32 {
	var kindBuf [1]byte
	kindBuf[0] = kind
	crc := crc32.Update(0, crc32cTable, kindBuf[:])
	return crc32.Update(crc, crc32cTable, payload)
}

func writeAll(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

func (s *DocumentStore) snapshotPath() string {
	return filepath.Join(s.dir, "snapshot.json")
}

func (s *DocumentStore) tempSnapshotPath() string {
	return filepath.Join(s.dir, "snapshot.json.tmp")
}

func (s *DocumentStore) walPath() string {
	return filepath.Join(s.dir, "crdt.wal")
}

func (s *DocumentStore) recoverLocked() error {
	// Remove any incomplete temporary snapshot left behind by an interrupted compaction.
	_ = os.Remove(s.tempSnapshotPath())

	// 1. Load atomic snapshot if present.
	snapPath := s.snapshotPath()
	if rawSnap, err := os.ReadFile(snapPath); err == nil {
		var env snapshotFileEnvelope
		if err := json.Unmarshal(rawSnap, &env); err != nil {
			return fmt.Errorf("%w: invalid snapshot JSON: %v", ErrCorruptWAL, err)
		}
		if env.Magic != SnapshotMagic {
			return fmt.Errorf("%w: unexpected snapshot magic %q", ErrCorruptWAL, env.Magic)
		}
		if crc32.Checksum(env.Payload, crc32cTable) != env.CRC32C {
			return fmt.Errorf("%w: snapshot CRC32C mismatch", ErrCorruptWAL)
		}
		var docSnaps map[string]*DocumentSnapshot
		if err := json.Unmarshal(env.Payload, &docSnaps); err != nil {
			return fmt.Errorf("%w: invalid snapshot payload: %v", ErrCorruptWAL, err)
		}
		for docID, snap := range docSnaps {
			if snap == nil {
				continue
			}
			doc := NewDocumentWithOptions(docID, s.opts.NodeID, s.opts.DocOptions)
			doc.mu.Lock()
			doc.mergeSnapshotLocked(snap)
			doc.mu.Unlock()
			s.docs[docID] = doc
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	// 2. Open and replay CRC32C WAL, truncating any torn tail write safely.
	wf, err := os.OpenFile(s.walPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}

	info, err := wf.Stat()
	if err != nil {
		_ = wf.Close()
		return err
	}
	fileSize := info.Size()

	if fileSize == 0 {
		if err := writeAll(wf, []byte(WALMagic)); err != nil {
			_ = wf.Close()
			return err
		}
		if s.opts.SyncWrites {
			if err := wf.Sync(); err != nil {
				_ = wf.Close()
				return err
			}
		}
		s.walFile = wf
		s.walSize = int64(len(WALMagic))
		s.stats.WALBytes = s.walSize
		s.stats.DocumentCount = len(s.docs)
		return nil
	}

	if fileSize < int64(len(WALMagic)) {
		// Torn initial magic header from an interrupted creation; reset cleanly.
		if err := wf.Truncate(0); err != nil {
			_ = wf.Close()
			return err
		}
		if _, err := wf.Seek(0, io.SeekStart); err != nil {
			_ = wf.Close()
			return err
		}
		if err := writeAll(wf, []byte(WALMagic)); err != nil {
			_ = wf.Close()
			return err
		}
		if err := wf.Sync(); err != nil {
			_ = wf.Close()
			return err
		}
		s.stats.TornTailRecoveries++
		s.stats.TruncatedBytes += fileSize
		s.walFile = wf
		s.walSize = int64(len(WALMagic))
		s.stats.WALBytes = s.walSize
		s.stats.DocumentCount = len(s.docs)
		return nil
	}

	br := bufio.NewReaderSize(wf, 32*1024)
	var magicBuf [len(WALMagic)]byte
	if _, err := io.ReadFull(br, magicBuf[:]); err != nil {
		_ = wf.Close()
		return err
	}
	if string(magicBuf[:]) != WALMagic {
		_ = wf.Close()
		return fmt.Errorf("%w: expected %q, got %q", ErrCorruptWAL, WALMagic, string(magicBuf[:]))
	}

	validOffset := int64(len(WALMagic))
	var hdr [walRecordHeaderBytes]byte

	for {
		_, err := io.ReadFull(br, hdr[:])
		if errors.Is(err, io.EOF) {
			break
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			if err := s.truncateTornTailOnOpen(wf, validOffset, fileSize); err != nil {
				_ = wf.Close()
				return err
			}
			break
		}
		if err != nil {
			_ = wf.Close()
			return err
		}

		kind := hdr[0]
		payloadLen := binary.BigEndian.Uint32(hdr[1:5])
		expectedCRC := binary.BigEndian.Uint32(hdr[5:9])
		validKind := kind == walKindDelta || kind == walKindDocState || kind == walKindDeleteDoc
		recordEnd := validOffset + walRecordHeaderBytes + int64(payloadLen)

		if !validKind || payloadLen > maxWALRecordBytes {
			// Only treat invalid header as torn tail if it ends at EOF or all remaining bytes are zero.
			if recordEnd != fileSize && fileSize-validOffset > walRecordHeaderBytes {
				nonZero, nzErr := hasNonZeroTrailingBytes(wf, validOffset, fileSize)
				if nzErr != nil {
					_ = wf.Close()
					return nzErr
				}
				if nonZero {
					_ = wf.Close()
					return fmt.Errorf("%w: mid-file WAL header corruption at offset %d", ErrCorruptWAL, validOffset)
				}
			}
			if err := s.truncateTornTailOnOpen(wf, validOffset, fileSize); err != nil {
				_ = wf.Close()
				return err
			}
			break
		}

		if recordEnd > fileSize {
			// Incomplete final record payload truncated at EOF.
			if err := s.truncateTornTailOnOpen(wf, validOffset, fileSize); err != nil {
				_ = wf.Close()
				return err
			}
			break
		}

		payload := make([]byte, payloadLen)
		if _, err := io.ReadFull(br, payload); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				if err := s.truncateTornTailOnOpen(wf, validOffset, fileSize); err != nil {
					_ = wf.Close()
					return err
				}
				break
			}
			_ = wf.Close()
			return err
		}

		if computeRecordCRC32C(kind, payload) != expectedCRC {
			if recordEnd < fileSize {
				nonZero, nzErr := hasNonZeroTrailingBytes(wf, recordEnd, fileSize)
				if nzErr != nil {
					_ = wf.Close()
					return nzErr
				}
				if nonZero {
					_ = wf.Close()
					return fmt.Errorf("%w: mid-file WAL CRC32C mismatch at offset %d", ErrCorruptWAL, validOffset)
				}
			}
			if err := s.truncateTornTailOnOpen(wf, validOffset, fileSize); err != nil {
				_ = wf.Close()
				return err
			}
			break
		}

		if err := s.applyWALRecordReplay(kind, payload); err != nil {
			if recordEnd < fileSize {
				nonZero, nzErr := hasNonZeroTrailingBytes(wf, recordEnd, fileSize)
				if nzErr != nil {
					_ = wf.Close()
					return nzErr
				}
				if nonZero {
					_ = wf.Close()
					return fmt.Errorf("%w: mid-file WAL payload corruption at offset %d: %v", ErrCorruptWAL, validOffset, err)
				}
			}
			if err := s.truncateTornTailOnOpen(wf, validOffset, fileSize); err != nil {
				_ = wf.Close()
				return err
			}
			break
		}

		validOffset = recordEnd
		s.stats.WALRecords++
	}

	if _, err := wf.Seek(validOffset, io.SeekStart); err != nil {
		_ = wf.Close()
		return err
	}
	s.walFile = wf
	s.walSize = validOffset
	s.stats.WALBytes = validOffset
	s.stats.DocumentCount = len(s.docs)
	return nil
}

func hasNonZeroTrailingBytes(f *os.File, startOffset, fileSize int64) (bool, error) {
	if startOffset >= fileSize {
		return false, nil
	}
	var buf [4096]byte
	for off := startOffset; off < fileSize; {
		toRead := int64(len(buf))
		if rem := fileSize - off; rem < toRead {
			toRead = rem
		}
		n, err := f.ReadAt(buf[:toRead], off)
		for i := 0; i < n; i++ {
			if buf[i] != 0 {
				return true, nil
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return false, err
		}
		if n == 0 {
			break
		}
		off += int64(n)
	}
	return false, nil
}

func (s *DocumentStore) truncateTornTailOnOpen(wf *os.File, validOffset, origSize int64) error {
	if err := wf.Truncate(validOffset); err != nil {
		return err
	}
	if err := wf.Sync(); err != nil {
		return err
	}
	s.stats.TornTailRecoveries++
	if origSize > validOffset {
		s.stats.TruncatedBytes += origSize - validOffset
	}
	return nil
}

func (s *DocumentStore) applyWALRecordReplay(kind uint8, payload []byte) error {
	switch kind {
	case walKindDelta:
		var batch DeltaBatch
		if err := json.Unmarshal(payload, &batch); err != nil {
			return err
		}
		if strings.TrimSpace(batch.DocID) == "" {
			return errors.New("empty doc_id in WAL delta")
		}
		doc := s.docs[batch.DocID]
		if doc == nil {
			doc = NewDocumentWithOptions(batch.DocID, s.opts.NodeID, s.opts.DocOptions)
			s.docs[batch.DocID] = doc
		}
		doc.ApplyDelta(batch)
		return nil

	case walKindDocState:
		var entry walDocStateEntry
		if err := json.Unmarshal(payload, &entry); err != nil {
			return err
		}
		if entry.Snapshot == nil || strings.TrimSpace(entry.Snapshot.DocID) == "" {
			return errors.New("empty snapshot in WAL doc state")
		}
		docID := entry.Snapshot.DocID
		nodeID := entry.NodeID
		if strings.TrimSpace(nodeID) == "" {
			nodeID = s.opts.NodeID
		}
		doc := s.docs[docID]
		if doc == nil {
			doc = NewDocumentWithOptions(docID, nodeID, s.opts.DocOptions)
			s.docs[docID] = doc
		}
		doc.mu.Lock()
		doc.mergeSnapshotLocked(entry.Snapshot)
		for _, op := range entry.OpLog {
			doc.recordOpLocked(op)
		}
		doc.mu.Unlock()
		return nil

	case walKindDeleteDoc:
		var entry walDeleteEntry
		if err := json.Unmarshal(payload, &entry); err != nil {
			return err
		}
		delete(s.docs, entry.DocID)
		return nil

	default:
		return fmt.Errorf("unknown WAL record kind %d", kind)
	}
}

func (s *DocumentStore) appendWALRecordLocked(kind uint8, payload []byte) error {
	if s.closed || s.walFile == nil {
		return ErrStoreClosed
	}
	if len(payload) > maxWALRecordBytes {
		return ErrPayloadTooLarge
	}

	crc := computeRecordCRC32C(kind, payload)
	totalLen := walRecordHeaderBytes + len(payload)
	if cap(s.walScratch) < totalLen {
		s.walScratch = make([]byte, totalLen)
	} else {
		s.walScratch = s.walScratch[:totalLen]
	}
	frame := s.walScratch
	frame[0] = kind
	binary.BigEndian.PutUint32(frame[1:5], uint32(len(payload)))
	binary.BigEndian.PutUint32(frame[5:9], crc)
	copy(frame[walRecordHeaderBytes:], payload)

	writeErr := writeAll(s.walFile, frame)
	if cap(s.walScratch) > 1<<20 {
		s.walScratch = nil
	}
	if writeErr != nil {
		return writeErr
	}
	if s.opts.SyncWrites {
		if err := s.walFile.Sync(); err != nil {
			return err
		}
	}
	s.walSize += int64(totalLen)
	s.stats.WALRecords++
	s.stats.WALBytes = s.walSize

	if s.opts.AutoCompactWALRecords > 0 && int(s.stats.WALRecords) >= s.opts.AutoCompactWALRecords {
		return s.compactSnapshotLocked()
	}
	return nil
}

// AppendDelta durably logs a DeltaBatch to the CRC32C WAL and applies it to the store's replica.
func (s *DocumentStore) AppendDelta(batch DeltaBatch) error {
	raw, err := json.Marshal(batch)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrStoreClosed
	}
	if err := s.appendWALRecordLocked(walKindDelta, raw); err != nil {
		return err
	}
	doc := s.docs[batch.DocID]
	if doc == nil {
		doc = NewDocumentWithOptions(batch.DocID, s.opts.NodeID, s.opts.DocOptions)
		s.docs[batch.DocID] = doc
	}
	doc.ApplyDelta(batch)
	s.stats.DocumentCount = len(s.docs)
	return nil
}

// SaveDocument durably persists the full state and uncompacted OpLog of doc to the WAL.
func (s *DocumentStore) SaveDocument(doc *Document) error {
	if doc == nil {
		return errors.New("crdt: nil document")
	}
	doc.mu.RLock()
	snap := doc.exportSnapshotRLocked()
	opLogCopy := make([]OpEntry, len(doc.OpLog))
	copy(opLogCopy, doc.OpLog)
	nodeID := doc.NodeID
	docID := doc.DocID
	doc.mu.RUnlock()

	entry := walDocStateEntry{
		NodeID:   nodeID,
		Snapshot: snap,
		OpLog:    opLogCopy,
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrStoreClosed
	}
	if err := s.appendWALRecordLocked(walKindDocState, raw); err != nil {
		return err
	}

	stored := s.docs[docID]
	if stored == nil {
		stored = NewDocumentWithOptions(docID, nodeID, s.opts.DocOptions)
		s.docs[docID] = stored
	}
	if stored != doc {
		stored.mu.Lock()
		stored.mergeSnapshotLocked(snap)
		for _, op := range opLogCopy {
			stored.recordOpLocked(op)
		}
		stored.mu.Unlock()
	}
	s.stats.DocumentCount = len(s.docs)
	return nil
}

// DeleteDocument durably removes docID from the store.
func (s *DocumentStore) DeleteDocument(docID string) error {
	raw, err := json.Marshal(walDeleteEntry{DocID: docID})
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrStoreClosed
	}
	if err := s.appendWALRecordLocked(walKindDeleteDoc, raw); err != nil {
		return err
	}
	delete(s.docs, docID)
	s.stats.DocumentCount = len(s.docs)
	return nil
}

// GetDocument retrieves a Document by ID if present in the store.
func (s *DocumentStore) GetDocument(docID string) (*Document, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	doc, ok := s.docs[docID]
	return doc, ok
}

// GetOrCreateDocument retrieves or creates a Document in the store.
func (s *DocumentStore) GetOrCreateDocument(docID, nodeID string) *Document {
	s.mu.Lock()
	defer s.mu.Unlock()
	if doc, ok := s.docs[docID]; ok {
		return doc
	}
	if strings.TrimSpace(nodeID) == "" {
		nodeID = s.opts.NodeID
	}
	doc := NewDocumentWithOptions(docID, nodeID, s.opts.DocOptions)
	s.docs[docID] = doc
	s.stats.DocumentCount = len(s.docs)
	return doc
}

// DocumentIDs returns sorted IDs of all documents currently in the store.
func (s *DocumentStore) DocumentIDs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := make([]string, 0, len(s.docs))
	for id := range s.docs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// CompactSnapshot writes a CRC32C-verified atomic snapshot (.tmp -> fsync -> rename -> dir fsync)
// and resets the WAL back to its 8-byte "RWCRDWL1" header.
func (s *DocumentStore) CompactSnapshot() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrStoreClosed
	}
	return s.compactSnapshotLocked()
}

func (s *DocumentStore) compactSnapshotLocked() error {
	snaps := make(map[string]*DocumentSnapshot, len(s.docs))
	for docID, doc := range s.docs {
		snaps[docID] = doc.ExportSnapshot()
	}

	payloadBytes, err := json.Marshal(snaps)
	if err != nil {
		return err
	}
	env := snapshotFileEnvelope{
		Magic:     SnapshotMagic,
		CRC32C:    crc32.Checksum(payloadBytes, crc32cTable),
		CreatedAt: time.Now().UTC().UnixMilli(),
		Payload:   payloadBytes,
	}
	envBytes, err := json.Marshal(env)
	if err != nil {
		return err
	}

	tmpPath := s.tempSnapshotPath()
	finalPath := s.snapshotPath()

	tf, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := writeAll(tf, envBytes); err != nil {
		_ = tf.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tf.Sync(); err != nil {
		_ = tf.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tf.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := syncDir(s.dir); err != nil {
		return err
	}

	// Reset WAL back to magic header only.
	if err := s.walFile.Truncate(0); err != nil {
		return err
	}
	if _, err := s.walFile.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := writeAll(s.walFile, []byte(WALMagic)); err != nil {
		return err
	}
	if err := s.walFile.Sync(); err != nil {
		return err
	}

	s.walSize = int64(len(WALMagic))
	s.stats.WALRecords = 0
	s.stats.WALBytes = s.walSize
	s.stats.SnapshotsWritten++
	s.stats.DocumentCount = len(s.docs)
	return nil
}

// Stats returns a snapshot of the DocumentStore's operational counters.
func (s *DocumentStore) Stats() StoreStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.stats
	st.DocumentCount = len(s.docs)
	return st
}

// Close flushes and closes the WAL and releases the store directory LOCK.
func (s *DocumentStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true

	var firstErr error
	if s.walFile != nil {
		if s.opts.SyncWrites {
			if err := s.walFile.Sync(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if err := s.walFile.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		s.walFile = nil
	}
	if s.lockFile != nil {
		if err := unlockStoreFile(s.dir, s.lockFile); err != nil && firstErr == nil {
			firstErr = err
		}
		s.lockFile = nil
	}
	return firstErr
}

// InspectStoreDir inspects the on-disk snapshot, WAL ("RWCRDWL1"), CRC32C records, and torn-tail status
// of dir without acquiring an exclusive lock or mutating any files.
func InspectStoreDir(dir string) (StoreInspection, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return StoreInspection{}, err
	}
	if !info.IsDir() {
		return StoreInspection{}, errors.New("crdt: inspect target is not a directory")
	}

	out := StoreInspection{Dir: dir}
	docSet := make(map[string]struct{})

	if _, err := os.Stat(filepath.Join(dir, "LOCK")); err == nil {
		out.LockFileExists = true
	}
	if _, err := os.Stat(filepath.Join(dir, "snapshot.json.tmp")); err == nil {
		out.TempSnapshotExists = true
	}

	snapPath := filepath.Join(dir, "snapshot.json")
	if snapStat, err := os.Stat(snapPath); err == nil {
		out.SnapshotExists = true
		out.SnapshotBytes = snapStat.Size()
		if raw, readErr := os.ReadFile(snapPath); readErr == nil {
			var env snapshotFileEnvelope
			if json.Unmarshal(raw, &env) == nil &&
				env.Magic == SnapshotMagic &&
				crc32.Checksum(env.Payload, crc32cTable) == env.CRC32C {
				var snaps map[string]*DocumentSnapshot
				if json.Unmarshal(env.Payload, &snaps) == nil {
					out.SnapshotValid = true
					out.SnapshotDocs = len(snaps)
					for id := range snaps {
						docSet[id] = struct{}{}
					}
				}
			}
		}
	}

	walPath := filepath.Join(dir, "crdt.wal")
	if walStat, err := os.Stat(walPath); err == nil {
		out.WALExists = true
		out.WALBytes = walStat.Size()
		wf, openErr := os.Open(walPath)
		if openErr != nil {
			return out, openErr
		}
		defer wf.Close()

		if out.WALBytes < int64(len(WALMagic)) {
			if out.WALBytes > 0 {
				out.WALTornTail = true
				out.WALTornTailBytes = out.WALBytes
			}
		} else {
			br := bufio.NewReaderSize(wf, 32*1024)
			var magic [len(WALMagic)]byte
			if _, err := io.ReadFull(br, magic[:]); err == nil && string(magic[:]) == WALMagic {
				out.WALMagicValid = true
				validOffset := int64(len(WALMagic))
				var hdr [walRecordHeaderBytes]byte
				for {
					_, err := io.ReadFull(br, hdr[:])
					if errors.Is(err, io.EOF) {
						break
					}
					if err != nil {
						out.WALTornTail = true
						out.WALTornTailBytes = out.WALBytes - validOffset
						break
					}
					kind := hdr[0]
					pLen := binary.BigEndian.Uint32(hdr[1:5])
					expCRC := binary.BigEndian.Uint32(hdr[5:9])
					validKind := kind == walKindDelta || kind == walKindDocState || kind == walKindDeleteDoc
					recordEnd := validOffset + walRecordHeaderBytes + int64(pLen)

					if !validKind || pLen > maxWALRecordBytes {
						if recordEnd != out.WALBytes && out.WALBytes-validOffset > walRecordHeaderBytes {
							if nonZero, nzErr := hasNonZeroTrailingBytes(wf, validOffset, out.WALBytes); nzErr != nil {
								return out, nzErr
							} else if nonZero {
								return out, fmt.Errorf("%w: mid-file WAL header corruption at offset %d", ErrCorruptWAL, validOffset)
							}
						}
						out.WALTornTail = true
						out.WALTornTailBytes = out.WALBytes - validOffset
						break
					}
					if recordEnd > out.WALBytes {
						out.WALTornTail = true
						out.WALTornTailBytes = out.WALBytes - validOffset
						break
					}
					payload := make([]byte, pLen)
					if _, err := io.ReadFull(br, payload); err != nil {
						out.WALTornTail = true
						out.WALTornTailBytes = out.WALBytes - validOffset
						break
					}
					if computeRecordCRC32C(kind, payload) != expCRC {
						if recordEnd < out.WALBytes {
							if nonZero, nzErr := hasNonZeroTrailingBytes(wf, recordEnd, out.WALBytes); nzErr != nil {
								return out, nzErr
							} else if nonZero {
								return out, fmt.Errorf("%w: mid-file WAL CRC32C mismatch at offset %d", ErrCorruptWAL, validOffset)
							}
						}
						out.WALTornTail = true
						out.WALTornTailBytes = out.WALBytes - validOffset
						break
					}
					payloadInvalid := false
					switch kind {
					case walKindDelta:
						var b DeltaBatch
						if json.Unmarshal(payload, &b) != nil || strings.TrimSpace(b.DocID) == "" {
							payloadInvalid = true
						} else {
							docSet[b.DocID] = struct{}{}
						}
					case walKindDocState:
						var e walDocStateEntry
						if json.Unmarshal(payload, &e) != nil || e.Snapshot == nil || strings.TrimSpace(e.Snapshot.DocID) == "" {
							payloadInvalid = true
						} else {
							docSet[e.Snapshot.DocID] = struct{}{}
						}
					case walKindDeleteDoc:
						var e walDeleteEntry
						if json.Unmarshal(payload, &e) != nil {
							payloadInvalid = true
						} else {
							delete(docSet, e.DocID)
						}
					}
					if payloadInvalid {
						if recordEnd < out.WALBytes {
							if nonZero, nzErr := hasNonZeroTrailingBytes(wf, recordEnd, out.WALBytes); nzErr != nil {
								return out, nzErr
							} else if nonZero {
								return out, fmt.Errorf("%w: mid-file WAL payload corruption at offset %d", ErrCorruptWAL, validOffset)
							}
						}
						out.WALTornTail = true
						out.WALTornTailBytes = out.WALBytes - validOffset
						break
					}
					validOffset = recordEnd
					out.WALValidRecords++
				}
			}
		}
	}

	if len(docSet) > 0 {
		out.DocumentIDs = make([]string, 0, len(docSet))
		for id := range docSet {
			out.DocumentIDs = append(out.DocumentIDs, id)
		}
		sort.Strings(out.DocumentIDs)
	}
	return out, nil
}
