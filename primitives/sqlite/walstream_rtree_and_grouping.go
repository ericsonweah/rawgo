package sqlite

import (
	"container/heap"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// ============================================================================
// Capability 1: Online Physical WAL-Frame Streaming Replication ("RGW1")
// ============================================================================

const (
	defaultReplicationLogLimit = 256
	walStreamMagicStr          = "RGW1"
)

var (
	walStreamMagicBytes = [4]byte{'R', 'G', 'W', '1'}
	walStreamCRC32CTbl  = crc32.MakeTable(crc32.Castagnoli)

	// ErrWALStreamCorrupt indicates a malformed or checksum-failing RGW1 WAL stream batch.
	ErrWALStreamCorrupt = errors.New("sqlite: corrupt wal stream batch")
	// ErrWALStreamGap indicates a replication sequence discontinuity, evicted log position, or generation mismatch.
	ErrWALStreamGap = errors.New("sqlite: wal stream sequence gap or generation mismatch")
)

// WALReplicationPosition identifies the exact physical WAL replication watermark of an Engine.
type WALReplicationPosition struct {
	GenerationID string
	CommitSeq    uint64
	FrameOffset  uint32
	DBPageCount  uint32
	PageSize     uint32
	Encrypted    bool
}

// WALFrameBatch represents a deterministic, CRC32C-verified batch of physical committed WAL frames.
type WALFrameBatch struct {
	Magic         [4]byte // "RGW1"
	GenerationID  string
	FromCommitSeq uint64
	ToCommitSeq   uint64
	PageSize      uint32
	DBPageCount   uint32
	Frames        []WALStreamFrame
	BatchCRC32C   uint32
}

// WALStreamFrame represents a single committed page image within a WALFrameBatch.
type WALStreamFrame struct {
	PageNo            uint32
	DBSizeAfterCommit uint32
	Data              []byte
	FrameCRC32C       uint32
}

func computeWALStreamFrameCRC(pageNo, dbSizeAfterCommit uint32, data []byte) uint32 {
	var hdr [12]byte
	binary.BigEndian.PutUint32(hdr[0:4], pageNo)
	binary.BigEndian.PutUint32(hdr[4:8], dbSizeAfterCommit)
	binary.BigEndian.PutUint32(hdr[8:12], uint32(len(data)))
	h := crc32.Update(0, walStreamCRC32CTbl, hdr[:])
	return crc32.Update(h, walStreamCRC32CTbl, data)
}

// EncodeWALFrameBatch serializes a WALFrameBatch into the deterministic RGW1 binary wire format,
// computing per-frame and whole-batch Castagnoli CRC32C checksums.
func EncodeWALFrameBatch(b *WALFrameBatch) ([]byte, error) {
	if b == nil {
		return nil, fmt.Errorf("%w: nil batch", ErrWALStreamCorrupt)
	}
	magic := b.Magic
	if magic == ([4]byte{}) {
		magic = walStreamMagicBytes
		b.Magic = magic
	}
	if magic != walStreamMagicBytes {
		return nil, fmt.Errorf("%w: invalid magic %q", ErrWALStreamCorrupt, string(magic[:]))
	}
	if len(b.GenerationID) == 0 || len(b.GenerationID) > 4096 {
		return nil, fmt.Errorf("%w: invalid GenerationID length %d", ErrWALStreamCorrupt, len(b.GenerationID))
	}
	if b.PageSize < 512 || b.PageSize > 65536 || (b.PageSize&(b.PageSize-1)) != 0 {
		return nil, fmt.Errorf("%w: invalid PageSize %d", ErrWALStreamCorrupt, b.PageSize)
	}
	if len(b.Frames) == 0 {
		if b.ToCommitSeq != b.FromCommitSeq {
			return nil, fmt.Errorf("%w: empty batch has mismatched FromCommitSeq=%d ToCommitSeq=%d", ErrWALStreamCorrupt, b.FromCommitSeq, b.ToCommitSeq)
		}
	} else if b.FromCommitSeq == 0 || b.ToCommitSeq < b.FromCommitSeq {
		return nil, fmt.Errorf("%w: invalid sequence range [%d..%d]", ErrWALStreamCorrupt, b.FromCommitSeq, b.ToCommitSeq)
	}

	genBytes := []byte(b.GenerationID)
	totalLen := 4 + 2 + len(genBytes) + 8 + 8 + 4 + 4 + 4 + 4
	encFrameLen := int(b.PageSize) + CipherSaltSize + CipherPageOverhead
	for i := range b.Frames {
		f := &b.Frames[i]
		if f.PageNo == 0 {
			return nil, fmt.Errorf("%w: frame %d has invalid PageNo 0", ErrWALStreamCorrupt, i)
		}
		if len(f.Data) != int(b.PageSize) && len(f.Data) != encFrameLen {
			return nil, fmt.Errorf("%w: frame %d data length %d does not match PageSize %d", ErrWALStreamCorrupt, i, len(f.Data), b.PageSize)
		}
		totalLen += 4 + 4 + 4 + len(f.Data) + 4
	}

	out := make([]byte, 0, totalLen)
	out = append(out, magic[:]...)

	var u16 [2]byte
	binary.BigEndian.PutUint16(u16[:], uint16(len(genBytes)))
	out = append(out, u16[:]...)
	out = append(out, genBytes...)

	var hdrNums [28]byte
	binary.BigEndian.PutUint64(hdrNums[0:8], b.FromCommitSeq)
	binary.BigEndian.PutUint64(hdrNums[8:16], b.ToCommitSeq)
	binary.BigEndian.PutUint32(hdrNums[16:20], b.PageSize)
	binary.BigEndian.PutUint32(hdrNums[20:24], b.DBPageCount)
	binary.BigEndian.PutUint32(hdrNums[24:28], uint32(len(b.Frames)))
	out = append(out, hdrNums[:]...)

	var fHdr [12]byte
	var u32 [4]byte
	for i := range b.Frames {
		f := &b.Frames[i]
		binary.BigEndian.PutUint32(fHdr[0:4], f.PageNo)
		binary.BigEndian.PutUint32(fHdr[4:8], f.DBSizeAfterCommit)
		binary.BigEndian.PutUint32(fHdr[8:12], uint32(len(f.Data)))
		out = append(out, fHdr[:]...)
		out = append(out, f.Data...)
		fCRC := computeWALStreamFrameCRC(f.PageNo, f.DBSizeAfterCommit, f.Data)
		f.FrameCRC32C = fCRC
		binary.BigEndian.PutUint32(u32[:], fCRC)
		out = append(out, u32[:]...)
	}

	batchCRC := crc32.Checksum(out, walStreamCRC32CTbl)
	b.BatchCRC32C = batchCRC
	binary.BigEndian.PutUint32(u32[:], batchCRC)
	out = append(out, u32[:]...)
	return out, nil
}

// DecodeWALFrameBatch parses and verifies an RGW1 binary WAL frame batch, failing closed with
// ErrWALStreamCorrupt on magic mismatch, truncation, trailing bytes, or CRC32C bit-flip.
func DecodeWALFrameBatch(raw []byte) (*WALFrameBatch, error) {
	const minBatchBytes = 4 + 2 + 1 + 28 + 4
	if len(raw) < minBatchBytes {
		return nil, fmt.Errorf("%w: truncated batch (%d bytes)", ErrWALStreamCorrupt, len(raw))
	}
	var magic [4]byte
	copy(magic[:], raw[0:4])
	if magic != walStreamMagicBytes {
		return nil, fmt.Errorf("%w: invalid magic %q", ErrWALStreamCorrupt, string(magic[:]))
	}

	payloadEnd := len(raw) - 4
	wantBatchCRC := binary.BigEndian.Uint32(raw[payloadEnd:])
	gotBatchCRC := crc32.Checksum(raw[:payloadEnd], walStreamCRC32CTbl)
	if gotBatchCRC != wantBatchCRC {
		return nil, fmt.Errorf("%w: batch CRC32C mismatch (got 0x%08x, want 0x%08x)", ErrWALStreamCorrupt, gotBatchCRC, wantBatchCRC)
	}

	genLen := int(binary.BigEndian.Uint16(raw[4:6]))
	if genLen <= 0 || genLen > 4096 || 6+genLen+28 > payloadEnd {
		return nil, fmt.Errorf("%w: invalid header / GenerationID length", ErrWALStreamCorrupt)
	}
	off := 6
	genID := string(raw[off : off+genLen])
	off += genLen

	fromSeq := binary.BigEndian.Uint64(raw[off : off+8])
	toSeq := binary.BigEndian.Uint64(raw[off+8 : off+16])
	pageSize := binary.BigEndian.Uint32(raw[off+16 : off+20])
	dbPageCount := binary.BigEndian.Uint32(raw[off+20 : off+24])
	frameCount := binary.BigEndian.Uint32(raw[off+24 : off+28])
	off += 28

	if pageSize < 512 || pageSize > 65536 || (pageSize&(pageSize-1)) != 0 {
		return nil, fmt.Errorf("%w: invalid PageSize %d", ErrWALStreamCorrupt, pageSize)
	}
	if frameCount == 0 {
		if toSeq != fromSeq {
			return nil, fmt.Errorf("%w: empty batch sequence mismatch", ErrWALStreamCorrupt)
		}
	} else if fromSeq == 0 || toSeq < fromSeq {
		return nil, fmt.Errorf("%w: invalid sequence range [%d..%d]", ErrWALStreamCorrupt, fromSeq, toSeq)
	}
	if uint64(frameCount)*16 > uint64(payloadEnd-off) {
		return nil, fmt.Errorf("%w: truncated frame array", ErrWALStreamCorrupt)
	}

	encFrameLen := int(pageSize) + CipherSaltSize + CipherPageOverhead
	var frames []WALStreamFrame
	if frameCount > 0 {
		frames = make([]WALStreamFrame, frameCount)
	}
	for i := uint32(0); i < frameCount; i++ {
		if off+12 > payloadEnd {
			return nil, fmt.Errorf("%w: truncated frame %d header", ErrWALStreamCorrupt, i)
		}
		pgno := binary.BigEndian.Uint32(raw[off : off+4])
		dbAfter := binary.BigEndian.Uint32(raw[off+4 : off+8])
		dLen := int(binary.BigEndian.Uint32(raw[off+8 : off+12]))
		off += 12
		if pgno == 0 || (dLen != int(pageSize) && dLen != encFrameLen) {
			return nil, fmt.Errorf("%w: invalid frame %d metadata (pgno=%d, len=%d)", ErrWALStreamCorrupt, i, pgno, dLen)
		}
		if off+dLen+4 > payloadEnd {
			return nil, fmt.Errorf("%w: truncated frame %d payload", ErrWALStreamCorrupt, i)
		}
		data := make([]byte, dLen)
		copy(data, raw[off:off+dLen])
		off += dLen
		wantFCRC := binary.BigEndian.Uint32(raw[off : off+4])
		off += 4
		gotFCRC := computeWALStreamFrameCRC(pgno, dbAfter, data)
		if gotFCRC != wantFCRC {
			return nil, fmt.Errorf("%w: frame %d CRC32C mismatch", ErrWALStreamCorrupt, i)
		}
		frames[i] = WALStreamFrame{
			PageNo:            pgno,
			DBSizeAfterCommit: dbAfter,
			Data:              data,
			FrameCRC32C:       wantFCRC,
		}
	}
	if off != payloadEnd {
		return nil, fmt.Errorf("%w: unexpected trailing bytes in batch", ErrWALStreamCorrupt)
	}

	return &WALFrameBatch{
		Magic:         magic,
		GenerationID:  genID,
		FromCommitSeq: fromSeq,
		ToCommitSeq:   toSeq,
		PageSize:      pageSize,
		DBPageCount:   dbPageCount,
		Frames:        frames,
		BatchCRC32C:   wantBatchCRC,
	}, nil
}

type replLogPage struct {
	pageNo uint32
	plain  []byte
}

type replLogCommit struct {
	commitSeq   uint64
	dbPageCount uint32
	pages       []replLogPage
}

type walReplState struct {
	mu          sync.Mutex
	genID       string
	genPinned   bool // true once local commit, SnapshotWithPosition, or ApplyWALStreamBatch binds generation
	commitSeq   uint64
	frameOffset uint32
	maxCommits  int
	commits     []replLogCommit
}

type persistedReplWatermark struct {
	genID             string
	commitSeq         uint64
	frameOffset       uint32
	fileChangeCounter uint32
	dbPageCount       uint32
}

var (
	replWatermarkMu       sync.Mutex
	replWatermarkRegistry = make(map[string]persistedReplWatermark)
	replWatermarkByPage1  = make(map[[32]byte]persistedReplWatermark)
)

func newGenerationID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		binary.BigEndian.PutUint64(b[0:8], nextConnID.Add(1))
	}
	return hex.EncodeToString(b[:])
}

func savePersistedReplWatermark(dbPath string, wm persistedReplWatermark) {
	if dbPath == "" || dbPath == ":memory:" {
		return
	}
	key := canonicalDBKey(dbPath)
	replWatermarkMu.Lock()
	replWatermarkRegistry[key] = wm
	replWatermarkMu.Unlock()
}

func savePersistedSnapPage1Watermark(page1 []byte, wm persistedReplWatermark) {
	if len(page1) == 0 {
		return
	}
	sum := sha256.Sum256(page1)
	replWatermarkMu.Lock()
	replWatermarkByPage1[sum] = wm
	replWatermarkMu.Unlock()
}

func loadPersistedReplWatermark(p *pager) (persistedReplWatermark, bool) {
	if p == nil || p.inMemory || p.path == "" || p.path == ":memory:" {
		return persistedReplWatermark{}, false
	}
	fcc := p.header.FileChangeCounter
	pageCount := p.pageCount
	key := canonicalDBKey(p.path)
	replWatermarkMu.Lock()
	wm, ok := replWatermarkRegistry[key]
	replWatermarkMu.Unlock()
	if ok && wm.dbPageCount == pageCount && wm.fileChangeCounter == fcc {
		return wm, true
	}
	if pg1, err := p.readPage(1); err == nil && len(pg1) > 0 {
		sum := sha256.Sum256(pg1)
		replWatermarkMu.Lock()
		wm2, ok2 := replWatermarkByPage1[sum]
		replWatermarkMu.Unlock()
		if ok2 && wm2.dbPageCount == pageCount && wm2.fileChangeCounter == fcc {
			return wm2, true
		}
	}
	return persistedReplWatermark{}, false
}

func initEngineV0110State(sh *engineShared, p *pager, cat *catalog) {
	rs := &walReplState{
		genID:      newGenerationID(),
		maxCommits: defaultReplicationLogLimit,
	}
	if !p.inMemory {
		if wm, ok := loadPersistedReplWatermark(p); ok {
			rs.genID = wm.genID
			rs.commitSeq = wm.commitSeq
			rs.frameOffset = wm.frameOffset
			rs.genPinned = true
		} else if p.pageCount > 1 || (cat != nil && len(cat.objects) > 0) {
			rs.genPinned = true
		}
	}
	sh.repl = rs
	sh.rtreeGeomReg = newDefaultRTreeGeomRegistry()
	p.onCommit = func(dirty map[uint32][]byte, hdr Header, pageCount uint32) {
		sh.recordCommittedTx(dirty, hdr, pageCount)
	}
}

func shPersistV0110OnClose(sh *engineShared, p *pager) {
	if sh == nil || sh.repl == nil || p == nil || p.inMemory {
		return
	}
	sh.repl.mu.Lock()
	wm := persistedReplWatermark{
		genID:             sh.repl.genID,
		commitSeq:         sh.repl.commitSeq,
		frameOffset:       sh.repl.frameOffset,
		fileChangeCounter: p.header.FileChangeCounter,
		dbPageCount:       p.pageCount,
	}
	pinned := sh.repl.genPinned
	sh.repl.mu.Unlock()
	if pinned {
		savePersistedReplWatermark(p.path, wm)
	}
}

func (sh *engineShared) recordCommittedTx(dirty map[uint32][]byte, hdr Header, pageCount uint32) {
	if sh == nil || sh.repl == nil || len(dirty) == 0 {
		return
	}
	pgnos := make([]int, 0, len(dirty))
	for pgno := range dirty {
		if pgno >= 1 && pgno <= pageCount {
			pgnos = append(pgnos, int(pgno))
		}
	}
	if len(pgnos) == 0 {
		return
	}
	sort.Ints(pgnos)
	pages := make([]replLogPage, len(pgnos))
	for i, pg := range pgnos {
		src := dirty[uint32(pg)]
		cp := make([]byte, len(src))
		copy(cp, src)
		pages[i] = replLogPage{pageNo: uint32(pg), plain: cp}
	}

	sh.repl.mu.Lock()
	sh.repl.genPinned = true
	sh.repl.commitSeq++
	seq := sh.repl.commitSeq
	sh.repl.frameOffset += uint32(len(pages))
	fOff := sh.repl.frameOffset
	genID := sh.repl.genID

	if sh.repl.maxCommits > 0 {
		sh.repl.commits = append(sh.repl.commits, replLogCommit{
			commitSeq:   seq,
			dbPageCount: pageCount,
			pages:       pages,
		})
		if len(sh.repl.commits) > sh.repl.maxCommits {
			excess := len(sh.repl.commits) - sh.repl.maxCommits
			trimmed := make([]replLogCommit, sh.repl.maxCommits)
			copy(trimmed, sh.repl.commits[excess:])
			sh.repl.commits = trimmed
		}
	} else {
		sh.repl.commits = nil
	}
	sh.repl.mu.Unlock()

	savePersistedReplWatermark(sh.dsn.path, persistedReplWatermark{
		genID:             genID,
		commitSeq:         seq,
		frameOffset:       fOff,
		fileChangeCounter: hdr.FileChangeCounter,
		dbPageCount:       pageCount,
	})
}

// SetReplicationLogLimit configures the maximum number of committed transactions retained
// in memory for incremental ExportWALFramesSince streaming.
func (e *Engine) SetReplicationLogLimit(maxCommits int) {
	if e == nil || e.shared == nil || e.shared.repl == nil {
		return
	}
	if maxCommits < 0 {
		maxCommits = 0
	}
	r := e.shared.repl
	r.mu.Lock()
	r.maxCommits = maxCommits
	if maxCommits == 0 {
		r.commits = nil
	} else if len(r.commits) > maxCommits {
		excess := len(r.commits) - maxCommits
		trimmed := make([]replLogCommit, maxCommits)
		copy(trimmed, r.commits[excess:])
		r.commits = trimmed
	}
	r.mu.Unlock()
}

// ReplicationPosition returns the Engine's current physical WAL replication watermark.
func (e *Engine) ReplicationPosition() WALReplicationPosition {
	if e == nil || e.shared == nil || e.shared.repl == nil {
		return WALReplicationPosition{}
	}
	hdr := e.Header()
	pageCount := e.PageCount()

	e.shared.snapMu.RLock()
	encrypted := e.shared.cipher != nil
	e.shared.snapMu.RUnlock()

	r := e.shared.repl
	r.mu.Lock()
	genID := r.genID
	seq := r.commitSeq
	fOff := r.frameOffset
	r.mu.Unlock()

	return WALReplicationPosition{
		GenerationID: genID,
		CommitSeq:    seq,
		FrameOffset:  fOff,
		DBPageCount:  pageCount,
		PageSize:     hdr.PageSize,
		Encrypted:    encrypted,
	}
}

// SnapshotWithPosition creates an atomic, physical page-consistent single-file hot snapshot
// at dstPath (preserving AES-256-GCM encryption key/salt when encrypted, or standard SQLite3 v3
// binary format when plaintext) and returns the exact WALReplicationPosition from which
// incremental ExportWALFramesSince streaming continues.
func (e *Engine) SnapshotWithPosition(ctx context.Context, dstPath string) (WALReplicationPosition, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return WALReplicationPosition{}, err
	}
	if e == nil || e.shared == nil || e.shared.repl == nil {
		return WALReplicationPosition{}, fmt.Errorf("sqlite: database is closed")
	}

	absDst, err := e.validateBackupDestination(dstPath)
	if err != nil {
		return WALReplicationPosition{}, err
	}

	snapCaller := nextConnID.Add(1)
	if _, err := e.acquireForCaller(ctx, snapCaller); err != nil {
		return WALReplicationPosition{}, err
	}
	defer e.finishForCaller(snapCaller)

	p := e.pager
	pageCount := p.currentPageCount()
	hdr := p.currentHeader()
	ps := int64(hdr.PageSize)
	pc := p.cipher

	e.shared.repl.mu.Lock()
	e.shared.repl.genPinned = true
	genID := e.shared.repl.genID
	seq := e.shared.repl.commitSeq
	fOff := e.shared.repl.frameOffset
	e.shared.repl.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(absDst), 0o755); err != nil {
		return WALReplicationPosition{}, err
	}
	tmpPath := absDst + ".tmp"
	_ = os.Remove(tmpPath)
	_ = os.Remove(tmpPath + "-wal")
	_ = os.Remove(tmpPath + "-journal")

	outFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
	if err != nil {
		return WALReplicationPosition{}, err
	}
	cleanupTmp := func() {
		_ = outFile.Close()
		_ = os.Remove(tmpPath)
	}

	if pc != nil {
		envHdr := pc.marshalEnvelopeHeader()
		if _, err := outFile.WriteAt(envHdr[:], 0); err != nil {
			cleanupTmp()
			return WALReplicationPosition{}, err
		}
	}

	snapHdr := hdr
	snapHdr.WriteVersion = 1
	snapHdr.ReadVersion = 1
	snapHdr.DatabaseSizePages = pageCount
	snapHdr.VersionValidFor = snapHdr.FileChangeCounter

	var snapPage1 []byte
	for pgno := uint32(1); pgno <= pageCount; pgno++ {
		if err := ctx.Err(); err != nil {
			cleanupTmp()
			return WALReplicationPosition{}, err
		}
		rawPage, err := p.readPage(pgno)
		if err != nil {
			cleanupTmp()
			return WALReplicationPosition{}, err
		}
		pageBuf := make([]byte, len(rawPage))
		copy(pageBuf, rawPage)
		if pgno == 1 {
			hb, err := snapHdr.MarshalBinary()
			if err != nil {
				cleanupTmp()
				return WALReplicationPosition{}, err
			}
			copy(pageBuf[0:HeaderSize], hb[:])
			snapPage1 = make([]byte, len(pageBuf))
			copy(snapPage1, pageBuf)
		}
		if pc != nil {
			if err := pc.writeEncryptedPage(outFile, pgno, pageBuf); err != nil {
				cleanupTmp()
				return WALReplicationPosition{}, err
			}
		} else {
			if _, err := outFile.WriteAt(pageBuf, int64(pgno-1)*ps); err != nil {
				cleanupTmp()
				return WALReplicationPosition{}, err
			}
		}
	}

	if err := outFile.Sync(); err != nil {
		cleanupTmp()
		return WALReplicationPosition{}, err
	}
	if err := outFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return WALReplicationPosition{}, err
	}

	_ = os.Remove(absDst + "-wal")
	_ = os.Remove(absDst + "-journal")
	if err := os.Rename(tmpPath, absDst); err != nil {
		_ = os.Remove(tmpPath)
		return WALReplicationPosition{}, err
	}

	wm := persistedReplWatermark{
		genID:             genID,
		commitSeq:         seq,
		frameOffset:       fOff,
		fileChangeCounter: snapHdr.FileChangeCounter,
		dbPageCount:       pageCount,
	}
	savePersistedReplWatermark(absDst, wm)
	savePersistedSnapPage1Watermark(snapPage1, wm)

	return WALReplicationPosition{
		GenerationID: genID,
		CommitSeq:    seq,
		FrameOffset:  fOff,
		DBPageCount:  pageCount,
		PageSize:     hdr.PageSize,
		Encrypted:    pc != nil,
	}, nil
}

// ExportWALFramesSince exports committed physical page mutations strictly after afterCommitSeq
// in deterministic RGW1 wire format.
func (e *Engine) ExportWALFramesSince(afterCommitSeq uint64) ([]byte, WALReplicationPosition, error) {
	if e == nil || e.shared == nil || e.shared.repl == nil {
		return nil, WALReplicationPosition{}, fmt.Errorf("sqlite: database is closed")
	}
	caller := nextConnID.Add(1)
	if _, err := e.acquireForCaller(context.Background(), caller); err != nil {
		return nil, WALReplicationPosition{}, err
	}
	defer e.finishForCaller(caller)

	p := e.pager
	pageCount := p.currentPageCount()
	pageSize := p.currentHeader().PageSize
	pc := p.cipher

	r := e.shared.repl
	r.mu.Lock()
	r.genPinned = true
	genID := r.genID
	curSeq := r.commitSeq
	fOff := r.frameOffset

	pos := WALReplicationPosition{
		GenerationID: genID,
		CommitSeq:    curSeq,
		FrameOffset:  fOff,
		DBPageCount:  pageCount,
		PageSize:     pageSize,
		Encrypted:    pc != nil,
	}

	if afterCommitSeq > curSeq {
		r.mu.Unlock()
		return nil, pos, fmt.Errorf("%w: requested afterCommitSeq %d exceeds primary CommitSeq %d", ErrWALStreamGap, afterCommitSeq, curSeq)
	}
	if afterCommitSeq == curSeq {
		r.mu.Unlock()
		emptyBatch := &WALFrameBatch{
			Magic:         walStreamMagicBytes,
			GenerationID:  genID,
			FromCommitSeq: curSeq,
			ToCommitSeq:   curSeq,
			PageSize:      pageSize,
			DBPageCount:   pageCount,
		}
		raw, err := EncodeWALFrameBatch(emptyBatch)
		return raw, pos, err
	}

	wantFirst := afterCommitSeq + 1
	if len(r.commits) == 0 || r.commits[0].commitSeq > wantFirst {
		earliest := uint64(0)
		if len(r.commits) > 0 {
			earliest = r.commits[0].commitSeq
		}
		r.mu.Unlock()
		return nil, pos, fmt.Errorf("%w: commit %d evicted from replication log (earliest=%d)", ErrWALStreamGap, wantFirst, earliest)
	}

	startIdx := -1
	for i := range r.commits {
		if r.commits[i].commitSeq == wantFirst {
			startIdx = i
			break
		}
	}
	if startIdx < 0 {
		r.mu.Unlock()
		return nil, pos, fmt.Errorf("%w: commit %d not found in replication log", ErrWALStreamGap, wantFirst)
	}

	selected := make([]replLogCommit, len(r.commits)-startIdx)
	copy(selected, r.commits[startIdx:])
	r.mu.Unlock()

	var frames []WALStreamFrame
	finalDBPages := pageCount
	for _, cm := range selected {
		finalDBPages = cm.dbPageCount
		for idx, pg := range cm.pages {
			dbAfter := uint32(0)
			if idx == len(cm.pages)-1 {
				dbAfter = cm.dbPageCount
			}
			var wireData []byte
			if pc != nil {
				slot, err := pc.encryptDBPage(pg.pageNo, pg.plain)
				if err != nil {
					return nil, pos, err
				}
				wireData = make([]byte, CipherSaltSize+len(slot))
				copy(wireData[:CipherSaltSize], pc.salt[:])
				copy(wireData[CipherSaltSize:], slot)
			} else {
				wireData = make([]byte, len(pg.plain))
				copy(wireData, pg.plain)
			}
			frames = append(frames, WALStreamFrame{
				PageNo:            pg.pageNo,
				DBSizeAfterCommit: dbAfter,
				Data:              wireData,
			})
		}
	}

	batch := &WALFrameBatch{
		Magic:         walStreamMagicBytes,
		GenerationID:  genID,
		FromCommitSeq: wantFirst,
		ToCommitSeq:   selected[len(selected)-1].commitSeq,
		PageSize:      pageSize,
		DBPageCount:   finalDBPages,
		Frames:        frames,
	}
	raw, err := EncodeWALFrameBatch(batch)
	if err != nil {
		return nil, pos, err
	}
	return raw, pos, nil
}

// ApplyWALStreamBatch validates an RGW1 batch, enforces monotonic CommitSeq & GenerationID
// continuity (treating already-applied batches idempotently as a no-op), and atomically applies
// committed physical page images to the replica database.
func (e *Engine) ApplyWALStreamBatch(ctx context.Context, rawBatch []byte) (WALReplicationPosition, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return WALReplicationPosition{}, err
	}
	if e == nil || e.shared == nil || e.shared.repl == nil {
		return WALReplicationPosition{}, fmt.Errorf("sqlite: database is closed")
	}

	batch, err := DecodeWALFrameBatch(rawBatch)
	if err != nil {
		return WALReplicationPosition{}, err
	}

	caller := nextConnID.Add(1)
	if _, err := e.acquireForCaller(ctx, caller); err != nil {
		return WALReplicationPosition{}, err
	}
	defer e.finishForCaller(caller)

	if e.explicitTx || len(e.savepoints) > 0 || e.pager.inTx {
		return WALReplicationPosition{}, fmt.Errorf("%w: cannot apply WAL stream batch inside an active transaction", ErrTransactionState)
	}
	if e.pager.readOnly {
		return WALReplicationPosition{}, fmt.Errorf("%w: replica database is read-only", ErrTransactionState)
	}

	p := e.pager
	pc := p.cipher

	r := e.shared.repl
	r.mu.Lock()
	replicaGen := r.genID
	genPinned := r.genPinned
	replicaSeq := r.commitSeq
	replicaFrameOff := r.frameOffset
	r.mu.Unlock()

	curPos := func() WALReplicationPosition {
		return WALReplicationPosition{
			GenerationID: replicaGen,
			CommitSeq:    replicaSeq,
			FrameOffset:  replicaFrameOff,
			DBPageCount:  p.currentPageCount(),
			PageSize:     p.currentHeader().PageSize,
			Encrypted:    pc != nil,
		}
	}

	if batch.PageSize != p.currentHeader().PageSize {
		return curPos(), fmt.Errorf("%w: batch PageSize %d mismatches replica PageSize %d", ErrWALStreamCorrupt, batch.PageSize, p.currentHeader().PageSize)
	}

	if genPinned && batch.GenerationID != replicaGen {
		return curPos(), fmt.Errorf("%w: batch GenerationID %q mismatches replica GenerationID %q", ErrWALStreamGap, batch.GenerationID, replicaGen)
	}

	// Empty 0-frame heartbeat / caught-up batch.
	if len(batch.Frames) == 0 {
		if batch.FromCommitSeq > replicaSeq {
			return curPos(), fmt.Errorf("%w: empty batch at CommitSeq %d ahead of replica CommitSeq %d", ErrWALStreamGap, batch.FromCommitSeq, replicaSeq)
		}
		if !genPinned && batch.FromCommitSeq == 0 {
			r.mu.Lock()
			r.genID = batch.GenerationID
			r.genPinned = true
			replicaGen = r.genID
			r.mu.Unlock()
		}
		return curPos(), nil
	}

	// Idempotent duplicate replay: entire batch already applied.
	if genPinned && batch.FromCommitSeq <= replicaSeq && batch.ToCommitSeq <= replicaSeq {
		return curPos(), nil
	}

	if batch.FromCommitSeq > replicaSeq+1 {
		return curPos(), fmt.Errorf("%w: batch FromCommitSeq %d > replica CommitSeq %d + 1", ErrWALStreamGap, batch.FromCommitSeq, replicaSeq)
	}

	// Determine starting frame if batch partially overlaps already-applied commits [FromCommitSeq..replicaSeq].
	startFrameIdx := 0
	if batch.FromCommitSeq <= replicaSeq {
		commitsToSkip := replicaSeq - batch.FromCommitSeq + 1
		var seenCommits uint64
		for i, f := range batch.Frames {
			if f.DBSizeAfterCommit > 0 {
				seenCommits++
				if seenCommits == commitsToSkip {
					startFrameIdx = i + 1
					break
				}
			}
		}
		if seenCommits < commitsToSkip {
			return curPos(), nil
		}
	}

	framesToApply := batch.Frames[startFrameIdx:]
	if len(framesToApply) == 0 {
		return curPos(), nil
	}

	// Decrypt / validate all incoming page images in memory BEFORE mutating replica storage!
	encFrameLen := int(batch.PageSize) + CipherSaltSize + CipherPageOverhead
	derivedCiphers := make(map[[CipherSaltSize]byte]*pageCipher)
	latestPages := make(map[uint32][]byte, len(framesToApply))

	for _, f := range framesToApply {
		var plain []byte
		if len(f.Data) == encFrameLen {
			if pc == nil {
				return curPos(), fmt.Errorf("%w: encrypted WAL stream requires an encrypted replica", ErrInvalidCipherKey)
			}
			var fSalt [CipherSaltSize]byte
			copy(fSalt[:], f.Data[:CipherSaltSize])
			slot := f.Data[CipherSaltSize:]
			decCipher := pc
			if fSalt != pc.salt {
				var ok bool
				decCipher, ok = derivedCiphers[fSalt]
				if !ok {
					var dErr error
					decCipher, dErr = derivePageCipher(pc.masterKey[:], fSalt, batch.PageSize)
					if dErr != nil {
						return curPos(), dErr
					}
					derivedCiphers[fSalt] = decCipher
				}
			}
			var decErr error
			plain, decErr = decCipher.decryptDBPage(f.PageNo, slot)
			if decErr != nil {
				return curPos(), decErr
			}
		} else {
			if pc != nil {
				return curPos(), fmt.Errorf("%w: plaintext WAL stream cannot be applied to encrypted replica", ErrInvalidCipherKey)
			}
			plain = make([]byte, len(f.Data))
			copy(plain, f.Data)
		}
		latestPages[f.PageNo] = plain
	}

	newPageCount := batch.DBPageCount
	if newPageCount == 0 {
		newPageCount = p.currentPageCount()
	}

	// Acquire snapMu write lock while mutating replica pages & resetting WAL / baseStore.
	e.shared.snapMu.Lock()

	// Normalize Page 1 journal-mode bytes [18..19] to match replica's active journal mode.
	var newHdr Header
	if pg1, hasPg1 := latestPages[1]; hasPg1 {
		parsedHdr, pErr := ParseHeader(pg1[:HeaderSize])
		if pErr != nil {
			e.shared.snapMu.Unlock()
			return curPos(), fmt.Errorf("%w: %v", ErrWALStreamCorrupt, pErr)
		}
		if p.wal != nil {
			parsedHdr.WriteVersion = 2
			parsedHdr.ReadVersion = 2
		} else {
			parsedHdr.WriteVersion = 1
			parsedHdr.ReadVersion = 1
		}
		parsedHdr.DatabaseSizePages = newPageCount
		parsedHdr.VersionValidFor = parsedHdr.FileChangeCounter
		hb, mErr := parsedHdr.MarshalBinary()
		if mErr != nil {
			e.shared.snapMu.Unlock()
			return curPos(), mErr
		}
		copy(pg1[0:HeaderSize], hb[:])
		latestPages[1] = pg1
		newHdr = parsedHdr
	} else {
		newHdr = p.currentHeader()
		if newHdr.DatabaseSizePages != newPageCount {
			rawPg1, rErr := p.readPage(1)
			if rErr == nil && len(rawPg1) >= HeaderSize {
				pg1 := make([]byte, len(rawPg1))
				copy(pg1, rawPg1)
				newHdr.DatabaseSizePages = newPageCount
				newHdr.FileChangeCounter++
				newHdr.VersionValidFor = newHdr.FileChangeCounter
				if hb, mErr := newHdr.MarshalBinary(); mErr == nil {
					copy(pg1[0:HeaderSize], hb[:])
					latestPages[1] = pg1
				}
			} else {
				newHdr.DatabaseSizePages = newPageCount
			}
		}
	}

	// Remove pages beyond newPageCount if transaction/VACUUM truncated the database.
	for pgno := range latestPages {
		if pgno > newPageCount {
			delete(latestPages, pgno)
		}
	}

	if p.inMemory {
		p.baseStore.applyBatch(latestPages, newPageCount)
		p.header = newHdr
		p.pageCount = newPageCount
	} else {
		ps := int64(batch.PageSize)
		pgnos := make([]int, 0, len(latestPages))
		for pgno := range latestPages {
			pgnos = append(pgnos, int(pgno))
		}
		sort.Ints(pgnos)

		for _, pgInt := range pgnos {
			pgno := uint32(pgInt)
			data := latestPages[pgno]
			if pc != nil {
				if err := pc.writeEncryptedPage(p.file, pgno, data); err != nil {
					e.shared.snapMu.Unlock()
					return curPos(), err
				}
			} else {
				if _, err := p.file.WriteAt(data, int64(pgno-1)*ps); err != nil {
					e.shared.snapMu.Unlock()
					return curPos(), err
				}
			}
		}

		if pc != nil {
			wantSize := pc.encryptedFileSize(newPageCount, batch.PageSize)
			if info, sErr := p.file.Stat(); sErr == nil && info.Size() > wantSize {
				if err := p.file.Truncate(wantSize); err != nil {
					e.shared.snapMu.Unlock()
					return curPos(), err
				}
			}
		} else {
			wantSize := int64(newPageCount) * ps
			if info, sErr := p.file.Stat(); sErr == nil && info.Size() > wantSize {
				if err := p.file.Truncate(wantSize); err != nil {
					e.shared.snapMu.Unlock()
					return curPos(), err
				}
			}
		}
		if err := p.file.Sync(); err != nil {
			e.shared.snapMu.Unlock()
			return curPos(), err
		}

		if p.wal != nil {
			if err := p.wal.syncAfterExternalPageApply(newHdr, newPageCount); err != nil {
				e.shared.snapMu.Unlock()
				return curPos(), err
			}
		} else if p.baseStore != nil {
			p.baseStore.clear()
		}
		p.baseStore.applyBatch(latestPages, newPageCount)
		p.header = newHdr
		p.pageCount = newPageCount
	}

	e.shared.snapMu.Unlock()

	if err := e.reloadCatalog(); err != nil {
		return curPos(), err
	}
	e.publishCommittedCatalog()

	r.mu.Lock()
	r.genID = batch.GenerationID
	r.genPinned = true
	r.commitSeq = batch.ToCommitSeq
	r.frameOffset += uint32(len(framesToApply))
	newGen := r.genID
	newSeq := r.commitSeq
	newOff := r.frameOffset
	r.mu.Unlock()

	if !p.inMemory {
		savePersistedReplWatermark(p.path, persistedReplWatermark{
			genID:             newGen,
			commitSeq:         newSeq,
			frameOffset:       newOff,
			fileChangeCounter: newHdr.FileChangeCounter,
			dbPageCount:       newPageCount,
		})
	}

	return WALReplicationPosition{
		GenerationID: newGen,
		CommitSeq:    newSeq,
		FrameOffset:  newOff,
		DBPageCount:  newPageCount,
		PageSize:     batch.PageSize,
		Encrypted:    pc != nil,
	}, nil
}

// ============================================================================
// Capability 2: R*-Tree +aux Columns, Overlap-Minimizing Splits, k-NN & Geometry
// ============================================================================

// LastRTreeScanStats returns traversal statistics from the most recent R-Tree query.
func (e *Engine) LastRTreeScanStats() RTreeScanStats {
	return LastRTreeScanStats()
}

func rtreeBoxesIdentical(a, b rtreeBox) bool {
	if len(a.mins) != len(b.mins) || len(a.maxs) != len(b.maxs) {
		return false
	}
	for i := range a.mins {
		if a.mins[i] != b.mins[i] || a.maxs[i] != b.maxs[i] {
			return false
		}
	}
	return true
}

func (e *Engine) readRTreeAuxValues(sh *rtreeShadowHandles, id int64, auxCount int) ([]Value, error) {
	return e.readRTreeAuxValuesInto(nil, sh, id, auxCount)
}

func (e *Engine) readRTreeAuxValuesInto(dst []Value, sh *rtreeShadowHandles, id int64, auxCount int) ([]Value, error) {
	if auxCount <= 0 {
		return nil, nil
	}
	payload, ok, err := e.pager.tableGetBorrowed(sh.rowTS.RootPage, id)
	if err != nil {
		return nil, err
	}
	var out []Value
	if cap(dst) >= auxCount {
		out = dst[:auxCount]
	} else {
		out = make([]Value, auxCount)
	}
	for i := range out {
		out[i] = NullValue()
	}
	if !ok {
		return out, nil
	}
	if err := decodeRecordRangeInto(out, payload, 2+2*sh.dims); err != nil {
		return nil, err
	}
	return out, nil
}

func (e *Engine) updateRTreeRowAuxValues(sh *rtreeShadowHandles, id int64, auxVals []Value) error {
	payload, ok, err := e.pager.tableGet(sh.rowTS.RootPage, id)
	if err != nil || !ok {
		return err
	}
	vals, err := decodeTableRow(sh.rowTS, id, payload)
	if err != nil || len(vals) < 2+2*sh.dims {
		return err
	}
	totalCols := len(sh.rowTS.Columns)
	if len(vals) < totalCols {
		grown := make([]Value, totalCols)
		copy(grown, vals)
		for i := len(vals); i < totalCols; i++ {
			grown[i] = NullValue()
		}
		vals = grown
	}
	base := 2 + 2*sh.dims
	for i := base; i < len(vals); i++ {
		ai := i - base
		if ai < len(auxVals) {
			vals[i] = auxVals[ai]
		} else {
			vals[i] = NullValue()
		}
	}
	_, err = e.pager.tableInsert(sh.rowTS.RootPage, id, encodeTableRow(sh.rowTS, vals), true)
	return err
}

func rtreeOverlapVolume(a, b rtreeBox) float64 {
	vol := 1.0
	for d := range a.mins {
		lo := math.Max(a.mins[d], b.mins[d])
		hi := math.Min(a.maxs[d], b.maxs[d])
		if hi <= lo {
			return 0
		}
		vol *= (hi - lo)
	}
	return vol
}

// rtreeChooseRStarLeafIdx implements Beckmann et al. (1990) Section 3.1 ChooseSubtree
// for nodes whose children are leaves: minimize overlap enlargement, tie-broken by
// hypervolume enlargement and hypervolume.
func rtreeChooseRStarLeafIdx(entries []rtreeEntry, box rtreeBox) int {
	n := len(entries)
	bestIdx := 0
	bestOverlapDelta := math.MaxFloat64
	bestEnl := math.MaxFloat64
	bestVol := math.MaxFloat64

	for i := 0; i < n; i++ {
		candBox := combineRTreeBoxes(entries[i].box, box)
		var curOverlap, newOverlap float64
		for j := 0; j < n; j++ {
			if j == i {
				continue
			}
			curOverlap += rtreeOverlapVolume(entries[i].box, entries[j].box)
			newOverlap += rtreeOverlapVolume(candBox, entries[j].box)
		}
		ovDelta := newOverlap - curOverlap
		enl, _ := rtreeEnlargement(entries[i].box, box)
		vol := rtreeHyperVolume(entries[i].box)
		if ovDelta < bestOverlapDelta ||
			(ovDelta == bestOverlapDelta && (enl < bestEnl || (enl == bestEnl && vol < bestVol))) {
			bestIdx = i
			bestOverlapDelta = ovDelta
			bestEnl = enl
			bestVol = vol
		}
	}
	return bestIdx
}

// rtreeRStarSplit implements the Beckmann-Kriegel-Schneider-Seeger (1990) R*-Tree
// topological split algorithm:
//  1. ChooseSplitAxis: pick axis minimizing total perimeter/margin sum across all
//     valid distributions k in [m, M+1-m] along sorted lower and upper projections.
//  2. ChooseSplitIndex: along the chosen axis, pick the distribution minimizing
//     directory overlap volume (tie-broken by combined hypervolume, then margin).
func rtreeRStarSplit(entries []rtreeEntry, dims int) ([]rtreeEntry, []rtreeEntry) {
	n := len(entries)
	m := rtreeMinEntries
	if m*2 > n {
		m = n / 2
	}

	sortByBound := func(d int, upper bool) []rtreeEntry {
		cp := make([]rtreeEntry, n)
		copy(cp, entries)
		sort.Slice(cp, func(i, j int) bool {
			var a1, b1, a2, b2 float64
			if upper {
				a1, b1 = cp[i].box.maxs[d], cp[j].box.maxs[d]
				a2, b2 = cp[i].box.mins[d], cp[j].box.mins[d]
			} else {
				a1, b1 = cp[i].box.mins[d], cp[j].box.mins[d]
				a2, b2 = cp[i].box.maxs[d], cp[j].box.maxs[d]
			}
			if a1 != b1 {
				return a1 < b1
			}
			if a2 != b2 {
				return a2 < b2
			}
			return cp[i].id < cp[j].id
		})
		return cp
	}

	// Precompute prefix & suffix MBRs in O(n * dims) for a sorted projection.
	prefixSuffixMBRs := func(sorted []rtreeEntry) ([]rtreeBox, []rtreeBox) {
		pref := make([]rtreeBox, n)
		suff := make([]rtreeBox, n)
		pref[0] = cloneRTreeBox(sorted[0].box)
		for i := 1; i < n; i++ {
			pref[i] = combineRTreeBoxes(pref[i-1], sorted[i].box)
		}
		suff[n-1] = cloneRTreeBox(sorted[n-1].box)
		for i := n - 2; i >= 0; i-- {
			suff[i] = combineRTreeBoxes(suff[i+1], sorted[i].box)
		}
		return pref, suff
	}

	bestAxis := 0
	bestAxisMarginSum := math.MaxFloat64
	var bestLowerOrder, bestUpperOrder []rtreeEntry

	for d := 0; d < dims; d++ {
		lowOrd := sortByBound(d, false)
		upOrd := sortByBound(d, true)
		var marginSum float64
		for _, ord := range [][]rtreeEntry{lowOrd, upOrd} {
			pref, suff := prefixSuffixMBRs(ord)
			for k := m; k <= n-m; k++ {
				marginSum += rtreeMargin(pref[k-1]) + rtreeMargin(suff[k])
			}
		}
		if d == 0 || marginSum < bestAxisMarginSum {
			bestAxis = d
			bestAxisMarginSum = marginSum
			bestLowerOrder = lowOrd
			bestUpperOrder = upOrd
		}
	}
	_ = bestAxis

	var chosenOrder []rtreeEntry
	chosenK := m
	bestOverlap := math.MaxFloat64
	bestArea := math.MaxFloat64
	bestMargin := math.MaxFloat64

	for _, ord := range [][]rtreeEntry{bestLowerOrder, bestUpperOrder} {
		pref, suff := prefixSuffixMBRs(ord)
		for k := m; k <= n-m; k++ {
			mbrA := pref[k-1]
			mbrB := suff[k]
			ov := rtreeOverlapVolume(mbrA, mbrB)
			area := rtreeHyperVolume(mbrA) + rtreeHyperVolume(mbrB)
			marg := rtreeMargin(mbrA) + rtreeMargin(mbrB)
			if chosenOrder == nil ||
				ov < bestOverlap ||
				(ov == bestOverlap && (area < bestArea || (area == bestArea && marg < bestMargin))) {
				chosenOrder = ord
				chosenK = k
				bestOverlap = ov
				bestArea = area
				bestMargin = marg
			}
		}
	}

	gA := make([]rtreeEntry, chosenK)
	gB := make([]rtreeEntry, n-chosenK)
	copy(gA, chosenOrder[:chosenK])
	copy(gB, chosenOrder[chosenK:])
	return gA, gB
}

// RTreeKNNHit represents a single nearest-neighbor result returned by QueryRTreeKNN.
type RTreeKNNHit struct {
	RowID     int64
	Distance  float64
	Coords    []float64
	AuxValues []Value
}

func rtreePointBoxMinDistSq(point []float64, box rtreeBox) float64 {
	var sumSq float64
	for d := range point {
		q := point[d]
		var delta float64
		if q < box.mins[d] {
			delta = box.mins[d] - q
		} else if q > box.maxs[d] {
			delta = q - box.maxs[d]
		}
		sumSq += delta * delta
	}
	return sumSq
}

type rtreeKNNQueueItem struct {
	distSq      float64
	isLeafEntry bool
	id          int64 // nodeno if !isLeafEntry; rowid if isLeafEntry
	box         rtreeBox
}

type rtreeKNNMinHeap []rtreeKNNQueueItem

func (h rtreeKNNMinHeap) Len() int { return len(h) }
func (h rtreeKNNMinHeap) Less(i, j int) bool {
	if h[i].distSq != h[j].distSq {
		return h[i].distSq < h[j].distSq
	}
	if h[i].isLeafEntry != h[j].isLeafEntry {
		return h[i].isLeafEntry // pop exact leaf entries before expanding ties at same distance
	}
	return h[i].id < h[j].id
}
func (h rtreeKNNMinHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *rtreeKNNMinHeap) Push(x any)   { *h = append(*h, x.(rtreeKNNQueueItem)) }
func (h *rtreeKNNMinHeap) Pop() any {
	old := *h
	n := len(old)
	it := old[n-1]
	*h = old[:n-1]
	return it
}

// QueryRTreeKNN executes a Hjaltason-Samet priority-queue best-first k-Nearest-Neighbor
// search on the named R*-Tree virtual table using exact Euclidean MINDIST(point, MBR).
func (e *Engine) QueryRTreeKNN(ctx context.Context, table string, point []float64, k int) ([]RTreeKNNHit, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if e == nil || e.shared == nil {
		return nil, fmt.Errorf("sqlite: database is closed")
	}

	e.shared.stateMu.Lock()
	ownsWrite := e.shared.writeOwner == directCallerID
	e.shared.stateMu.Unlock()

	if !ownsWrite && !e.hasAttachedOrTemp() {
		if readEng, release, ok, err := e.tryAcquireWALReadSnapshot(); err == nil && ok {
			defer release()
			return readEng.queryRTreeKNNInternal(ctx, "", table, point, k)
		}
	}

	caller := nextConnID.Add(1)
	if ownsWrite {
		caller = directCallerID
	}
	alreadyOwned, err := e.acquireForCaller(ctx, caller)
	if err != nil {
		return nil, err
	}
	if !alreadyOwned {
		defer e.finishForCaller(caller)
	}
	return e.queryRTreeKNNInternal(ctx, "", table, point, k)
}

func (e *Engine) resolveRTreeVTab(schemaName, table string) (*Engine, *vtabSchema, error) {
	sch := schemaName
	tbl := strings.TrimSpace(table)
	if sch == "" {
		if dot := strings.IndexByte(tbl, '.'); dot > 0 && dot < len(tbl)-1 {
			sch = tbl[:dot]
			tbl = tbl[dot+1:]
		}
	}
	relEng, _, err := e.resolveRelationEngine(sch, tbl)
	if err != nil {
		return nil, nil, err
	}
	vt := relEng.catalog.vtabs[strings.ToLower(tbl)]
	if vt == nil || !isRTreeVTab(vt) {
		return nil, nil, fmt.Errorf("%w: %s is not an R-Tree virtual table", ErrNoSuchTable, table)
	}
	return relEng, vt, nil
}

func (e *Engine) queryRTreeKNNInternal(ctx context.Context, schemaName, table string, point []float64, k int) ([]RTreeKNNHit, error) {
	relEng, vt, err := e.resolveRTreeVTab(schemaName, table)
	if err != nil {
		return nil, err
	}
	sh, err := relEng.getRTreeShadowHandles(vt)
	if err != nil {
		return nil, err
	}
	if len(point) != sh.dims {
		return nil, fmt.Errorf("%w: QueryRTreeKNN point has %d dimensions, R-Tree %s has %d", ErrSyntax, len(point), vt.Name, sh.dims)
	}
	for _, coord := range point {
		if math.IsNaN(coord) || math.IsInf(coord, 0) {
			return nil, fmt.Errorf("%w: non-finite query coordinate", ErrConstraint)
		}
	}
	if k <= 0 {
		lastRTreeNodesVisited.Store(0)
		return nil, nil
	}

	rootNodeNo, _, err := relEng.readRTreeMetaState(sh)
	if err != nil {
		return nil, err
	}
	totalNodes, _ := relEng.pager.tableCountCells(sh.nodesTS.RootPage)
	lastRTreeTotalNodes.Store(totalNodes)

	rootNode, err := relEng.getRTreeNode(sh.nodesTS, sh.dims, rootNodeNo)
	if err != nil {
		return nil, err
	}
	lastRTreeMaxLevel.Store(int64(rootNode.level))

	auxCount := rtreeAuxColCount(vt)
	var visited int64
	pq := make(rtreeKNNMinHeap, 0, 64)

	// Visit root node and enqueue its children/entries ordered by exact MINDIST^2.
	visited++
	if rootNode.level == 0 {
		for _, ent := range rootNode.entries {
			heap.Push(&pq, rtreeKNNQueueItem{
				distSq:      rtreePointBoxMinDistSq(point, ent.box),
				isLeafEntry: true,
				id:          ent.id,
				box:         ent.box,
			})
		}
	} else {
		for _, child := range rootNode.entries {
			heap.Push(&pq, rtreeKNNQueueItem{
				distSq:      rtreePointBoxMinDistSq(point, child.box),
				isLeafEntry: false,
				id:          child.id,
				box:         child.box,
			})
		}
	}

	hits := make([]RTreeKNNHit, 0, k)
	coordsArena := make([]float64, k*2*sh.dims)
	var auxArena []Value
	if auxCount > 0 {
		auxArena = make([]Value, k*auxCount)
	}
	for pq.Len() > 0 && len(hits) < k {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		item := heap.Pop(&pq).(rtreeKNNQueueItem)
		if item.isLeafEntry {
			hitIdx := len(hits)
			cBase := hitIdx * 2 * sh.dims
			coords := coordsArena[cBase : cBase+2*sh.dims : cBase+2*sh.dims]
			for d := 0; d < sh.dims; d++ {
				coords[2*d] = item.box.mins[d]
				coords[2*d+1] = item.box.maxs[d]
			}
			var auxVals []Value
			if auxCount > 0 {
				aBase := hitIdx * auxCount
				auxVals, err = relEng.readRTreeAuxValuesInto(auxArena[aBase:aBase:aBase+auxCount], sh, item.id, auxCount)
				if err != nil {
					return nil, err
				}
			}
			hits = append(hits, RTreeKNNHit{
				RowID:     item.id,
				Distance:  math.Sqrt(item.distSq),
				Coords:    coords,
				AuxValues: auxVals,
			})
			continue
		}

		// Directory or leaf B-Tree node popped in best-first order; subtrees with MINDIST > d_k
		// remain in pq and are never visited once len(hits) == k!
		node, nErr := relEng.getRTreeNode(sh.nodesTS, sh.dims, item.id)
		if nErr != nil {
			return nil, nErr
		}
		visited++
		if node.level == 0 {
			for _, ent := range node.entries {
				heap.Push(&pq, rtreeKNNQueueItem{
					distSq:      rtreePointBoxMinDistSq(point, ent.box),
					isLeafEntry: true,
					id:          ent.id,
					box:         ent.box,
				})
			}
		} else {
			for _, child := range node.entries {
				heap.Push(&pq, rtreeKNNQueueItem{
					distSq:      rtreePointBoxMinDistSq(point, child.box),
					isLeafEntry: false,
					id:          child.id,
					box:         child.box,
				})
			}
		}
	}

	lastRTreeNodesVisited.Store(visited)
	return hits, nil
}

// evalRTreeDistanceScalarFunc implements rtree_distance(min0, max0, ..., q0, q1, ...).
func evalRTreeDistanceScalarFunc(ec *evalContext, fc *FuncCallExpr) (Value, error) {
	if len(fc.Args) < 3 || len(fc.Args)%3 != 0 {
		return Value{}, fmt.Errorf("%w: rtree_distance() requires 3*D arguments (min0, max0, ..., q0, ...)", ErrSyntax)
	}
	dims := len(fc.Args) / 3
	vals := make([]float64, len(fc.Args))
	for i, arg := range fc.Args {
		v, err := evalExpr(ec, arg)
		if err != nil {
			return Value{}, err
		}
		if v.IsNull() {
			return NullValue(), nil
		}
		vals[i] = toNumericValue(v).Float64()
	}
	mins := make([]float64, dims)
	maxs := make([]float64, dims)
	point := make([]float64, dims)
	for d := 0; d < dims; d++ {
		mins[d] = vals[2*d]
		maxs[d] = vals[2*d+1]
		if mins[d] > maxs[d] {
			mins[d], maxs[d] = maxs[d], mins[d]
		}
		point[d] = vals[2*dims+d]
	}
	dist := math.Sqrt(rtreePointBoxMinDistSq(point, rtreeBox{mins: mins, maxs: maxs}))
	return FloatValue(dist), nil
}

func isRTreeKNNTableFuncName(name string) bool {
	return strings.EqualFold(name, "rtree_knn")
}

func isSupportedTableFuncName(name string) bool {
	return isJSONTableFuncName(name) || isRTreeKNNTableFuncName(name)
}

func (e *Engine) supportedTableFuncBinding(ref TableRef, params []NamedParam) tableBinding {
	if isRTreeKNNTableFuncName(ref.Name) {
		return e.rtreeKNNTableFuncBinding(ref, params)
	}
	return jsonTableFuncBinding(ref)
}

func (e *Engine) rtreeKNNTableFuncBinding(ref TableRef, params []NamedParam) tableBinding {
	cols := []string{"rowid", "distance"}
	if len(ref.TableFuncArgs) >= 1 && e != nil {
		var tblName string
		switch a0 := ref.TableFuncArgs[0].(type) {
		case *LiteralExpr:
			tblName = a0.Val.AsString()
		case *IdentExpr:
			if a0.Table != "" {
				tblName = a0.Table + "." + a0.Name
			} else {
				tblName = a0.Name
			}
		case *PlaceholderExpr:
			ec := &evalContext{engine: e, params: params}
			if v, err := ec.resolveParam(a0); err == nil && !v.IsNull() {
				tblName = v.AsString()
			}
		}
		if tblName != "" {
			if _, vt, err := e.resolveRTreeVTab(ref.Schema, tblName); err == nil && vt != nil {
				coordLim := rtreeCoordColLimit(vt)
				for i := coordLim; i < len(vt.ColNames); i++ {
					cols = append(cols, vt.ColNames[i])
				}
			}
		}
	}
	return tableBinding{
		tableName: strings.ToLower(ref.Name),
		alias:     ref.Alias,
		colNames:  cols,
		colIndex:  makeColIndexMap(cols),
	}
}

func (e *Engine) evalSupportedTableFunc(outerEC *evalContext, ref TableRef) (tableBinding, []rowSlice, error) {
	if isRTreeKNNTableFuncName(ref.Name) {
		return e.evalRTreeKNNTableFuncRows(outerEC, ref)
	}
	b := jsonTableFuncBinding(ref)
	rows, err := evalJSONTableFuncRows(outerEC, ref)
	return b, rows, err
}

func (e *Engine) evalRTreeKNNTableFuncRows(outerEC *evalContext, ref TableRef) (tableBinding, []rowSlice, error) {
	if len(ref.TableFuncArgs) < 3 {
		return tableBinding{}, nil, fmt.Errorf("%w: rtree_knn() requires (table, q0, ..., k)", ErrSyntax)
	}
	var tblName string
	if id, ok := ref.TableFuncArgs[0].(*IdentExpr); ok && outerEC.row == nil {
		if id.Table != "" {
			tblName = id.Table + "." + id.Name
		} else {
			tblName = id.Name
		}
	} else {
		tv, err := evalExpr(outerEC, ref.TableFuncArgs[0])
		if err != nil {
			return tableBinding{}, nil, err
		}
		if tv.IsNull() {
			return e.rtreeKNNTableFuncBinding(ref, outerEC.params), nil, nil
		}
		tblName = tv.AsString()
	}

	relEng, vt, err := e.resolveRTreeVTab(ref.Schema, tblName)
	if err != nil {
		return tableBinding{}, nil, err
	}
	dims := rtreeDimensions(vt)
	wantArgs := 1 + dims + 1
	if len(ref.TableFuncArgs) != wantArgs {
		return tableBinding{}, nil, fmt.Errorf("%w: rtree_knn(%q, ...) expects %d arguments (table, %d coords, k), got %d", ErrSyntax, vt.Name, wantArgs, dims, len(ref.TableFuncArgs))
	}

	cols := []string{"rowid", "distance"}
	coordLim := rtreeCoordColLimit(vt)
	for i := coordLim; i < len(vt.ColNames); i++ {
		cols = append(cols, vt.ColNames[i])
	}
	binding := tableBinding{
		tableName: "rtree_knn",
		alias:     ref.Alias,
		colNames:  cols,
		colIndex:  makeColIndexMap(cols),
	}

	point := make([]float64, dims)
	for d := 0; d < dims; d++ {
		cv, err := evalExpr(outerEC, ref.TableFuncArgs[1+d])
		if err != nil {
			return binding, nil, err
		}
		if cv.IsNull() {
			return binding, nil, nil
		}
		point[d] = toNumericValue(cv).Float64()
	}

	kv, err := evalExpr(outerEC, ref.TableFuncArgs[1+dims])
	if err != nil {
		return binding, nil, err
	}
	if kv.IsNull() {
		return binding, nil, nil
	}
	k := int(toNumericValue(kv).Int64())

	hits, err := relEng.queryRTreeKNNInternal(outerEC.ctx, "", vt.Name, point, k)
	if err != nil {
		return binding, nil, err
	}

	auxCount := rtreeAuxColCount(vt)
	colStride := 2 + auxCount
	out := make([]rowSlice, len(hits))
	valArena := make([]Value, len(hits)*colStride)
	for i, hit := range hits {
		base := i * colStride
		vals := valArena[base : base+colStride : base+colStride]
		vals[0] = IntValue(hit.RowID)
		vals[1] = FloatValue(hit.Distance)
		for a := 0; a < auxCount; a++ {
			if a < len(hit.AuxValues) {
				vals[2+a] = hit.AuxValues[a]
			} else {
				vals[2+a] = NullValue()
			}
		}
		out[i] = rowSlice{
			rowid:    hit.RowID,
			hasRowID: true,
			values:   vals,
		}
	}
	return binding, out, nil
}

// ============================================================================
// Custom R-Tree Geometry Regions (RegisterRTreeGeometry, rtree_circle, rtree_polygon)
// ============================================================================

// RTreeGeomRelation classifies the spatial relationship between a query geometry and an R-Tree MBR.
type RTreeGeomRelation uint8

const (
	// RTreeDisjoint indicates the MBR does not intersect the query geometry (prune subtree).
	RTreeDisjoint RTreeGeomRelation = iota
	// RTreePartlyWithin indicates the MBR intersects the query geometry (descend subtree or include leaf).
	RTreePartlyWithin
	// RTreeFullyWithin indicates the entire MBR lies inside the query geometry (fast-emit all subtree leaves).
	RTreeFullyWithin
)

// RTreeGeometryCallback evaluates a parameterized query region against an R-Tree node/entry MBR.
type RTreeGeometryCallback func(params []float64, mins, maxs []float64) (RTreeGeomRelation, error)

type rtreeGeomRegistry struct {
	mu  sync.RWMutex
	cbs map[string]RTreeGeometryCallback
}

func newDefaultRTreeGeomRegistry() *rtreeGeomRegistry {
	return &rtreeGeomRegistry{
		cbs: map[string]RTreeGeometryCallback{
			"rtree_circle":  builtinRTreeCircleCallback,
			"rtree_polygon": builtinRTreePolygonCallback,
		},
	}
}

// RegisterRTreeGeometry registers a custom R-Tree geometry region callback usable in
// `WHERE id MATCH <name>(p0, p1, ...)` or `WHERE <table> MATCH <name>(...)`.
func (e *Engine) RegisterRTreeGeometry(name string, cb RTreeGeometryCallback) error {
	if e == nil || e.shared == nil || e.shared.rtreeGeomReg == nil {
		return fmt.Errorf("sqlite: database is closed")
	}
	trimmed := strings.ToLower(strings.TrimSpace(name))
	if trimmed == "" {
		return fmt.Errorf("%w: geometry name cannot be empty", ErrSyntax)
	}
	if cb == nil {
		return fmt.Errorf("%w: geometry callback for %q cannot be nil", ErrSyntax, name)
	}
	root := e.rootCoordinator()
	reg := root.shared.rtreeGeomReg
	reg.mu.Lock()
	reg.cbs[trimmed] = cb
	reg.mu.Unlock()
	if e.shared.rtreeGeomReg != reg {
		e.shared.rtreeGeomReg.mu.Lock()
		e.shared.rtreeGeomReg.cbs[trimmed] = cb
		e.shared.rtreeGeomReg.mu.Unlock()
	}
	return nil
}

func (e *Engine) lookupRTreeGeometry(name string) (RTreeGeometryCallback, bool) {
	if e == nil || e.shared == nil {
		return nil, false
	}
	low := strings.ToLower(strings.TrimSpace(name))
	if e.shared.rtreeGeomReg != nil {
		e.shared.rtreeGeomReg.mu.RLock()
		cb, ok := e.shared.rtreeGeomReg.cbs[low]
		e.shared.rtreeGeomReg.mu.RUnlock()
		if ok {
			return cb, true
		}
	}
	root := e.rootCoordinator()
	if root != nil && root.shared != nil && root.shared.rtreeGeomReg != nil {
		root.shared.rtreeGeomReg.mu.RLock()
		cb, ok := root.shared.rtreeGeomReg.cbs[low]
		root.shared.rtreeGeomReg.mu.RUnlock()
		if ok {
			return cb, true
		}
	}
	return nil, false
}

// builtinRTreeCircleCallback implements exact 2D circle-vs-MBR classification:
// params = [cx, cy, radius].
func builtinRTreeCircleCallback(params []float64, mins, maxs []float64) (RTreeGeomRelation, error) {
	if len(params) != 3 {
		return RTreeDisjoint, fmt.Errorf("%w: rtree_circle(cx, cy, radius) expects 3 arguments, got %d", ErrSyntax, len(params))
	}
	if len(mins) < 2 || len(maxs) < 2 {
		return RTreeDisjoint, fmt.Errorf("%w: rtree_circle requires at least 2D R-Tree", ErrSyntax)
	}
	cx, cy, r := params[0], params[1], params[2]
	if r < 0 {
		return RTreeDisjoint, nil
	}
	rSq := r * r

	// Minimum squared distance from (cx, cy) to [minX, maxX] x [minY, maxY].
	var dxMin, dyMin float64
	if cx < mins[0] {
		dxMin = mins[0] - cx
	} else if cx > maxs[0] {
		dxMin = cx - maxs[0]
	}
	if cy < mins[1] {
		dyMin = mins[1] - cy
	} else if cy > maxs[1] {
		dyMin = cy - maxs[1]
	}
	if dxMin*dxMin+dyMin*dyMin > rSq {
		return RTreeDisjoint, nil
	}

	// Maximum squared distance from (cx, cy) to the 4 corners of the MBR.
	dxMax := math.Max(math.Abs(mins[0]-cx), math.Abs(maxs[0]-cx))
	dyMax := math.Max(math.Abs(mins[1]-cy), math.Abs(maxs[1]-cy))
	if dxMax*dxMax+dyMax*dyMax <= rSq {
		return RTreeFullyWithin, nil
	}
	return RTreePartlyWithin, nil
}

// builtinRTreePolygonCallback implements exact 2D simple-polygon (convex or concave) vs MBR
// classification: params = [x0, y0, x1, y1, x2, y2, ...].
func builtinRTreePolygonCallback(params []float64, mins, maxs []float64) (RTreeGeomRelation, error) {
	if len(params) < 6 || len(params)%2 != 0 {
		return RTreeDisjoint, fmt.Errorf("%w: rtree_polygon(x0, y0, ...) requires >= 3 2D vertices (even arg count >= 6), got %d", ErrSyntax, len(params))
	}
	if len(mins) < 2 || len(maxs) < 2 {
		return RTreeDisjoint, fmt.Errorf("%w: rtree_polygon requires at least 2D R-Tree", ErrSyntax)
	}
	nVerts := len(params) / 2
	pMinX, pMaxX := params[0], params[0]
	pMinY, pMaxY := params[1], params[1]
	for i := 1; i < nVerts; i++ {
		vx, vy := params[2*i], params[2*i+1]
		if vx < pMinX {
			pMinX = vx
		}
		if vx > pMaxX {
			pMaxX = vx
		}
		if vy < pMinY {
			pMinY = vy
		}
		if vy > pMaxY {
			pMaxY = vy
		}
	}

	rx0, rx1 := mins[0], maxs[0]
	ry0, ry1 := mins[1], maxs[1]
	if rx1 < pMinX || rx0 > pMaxX || ry1 < pMinY || ry0 > pMaxY {
		return RTreeDisjoint, nil
	}

	corners := [4][2]float64{
		{rx0, ry0},
		{rx1, ry0},
		{rx1, ry1},
		{rx0, ry1},
	}
	allCornersIn := true
	anyCornerIn := false
	for _, c := range corners {
		if pointInOrOnPolygon2D(c[0], c[1], params) {
			anyCornerIn = true
		} else {
			allCornersIn = false
		}
	}

	anyVertInRect := false
	anyVertStrictlyInRect := false
	for i := 0; i < nVerts; i++ {
		vx, vy := params[2*i], params[2*i+1]
		if vx >= rx0 && vx <= rx1 && vy >= ry0 && vy <= ry1 {
			anyVertInRect = true
			if vx > rx0 && vx < rx1 && vy > ry0 && vy < ry1 {
				anyVertStrictlyInRect = true
			}
		}
	}

	rectEdges := [4][4]float64{
		{rx0, ry0, rx1, ry0},
		{rx1, ry0, rx1, ry1},
		{rx1, ry1, rx0, ry1},
		{rx0, ry1, rx0, ry0},
	}
	anyEdgeIntersects := false
	anyEdgeCrossesInterior := false
	for i := 0; i < nVerts; i++ {
		j := (i + 1) % nVerts
		ax, ay := params[2*i], params[2*i+1]
		bx, by := params[2*j], params[2*j+1]
		for _, re := range rectEdges {
			if segmentsIntersect2D(ax, ay, bx, by, re[0], re[1], re[2], re[3]) {
				anyEdgeIntersects = true
			}
		}
		if !anyEdgeCrossesInterior && segmentIntersectsOpenRect2D(ax, ay, bx, by, rx0, ry0, rx1, ry1) {
			anyEdgeCrossesInterior = true
		}
	}

	if !anyCornerIn && !anyVertInRect && !anyEdgeIntersects {
		return RTreeDisjoint, nil
	}

	midX, midY := 0.5*(rx0+rx1), 0.5*(ry0+ry1)
	if allCornersIn && !anyVertStrictlyInRect && !anyEdgeCrossesInterior && pointInOrOnPolygon2D(midX, midY, params) {
		return RTreeFullyWithin, nil
	}
	return RTreePartlyWithin, nil
}

func pointOnSegment2D(px, py, ax, ay, bx, by float64) bool {
	const eps = 1e-11
	if px < math.Min(ax, bx)-eps || px > math.Max(ax, bx)+eps ||
		py < math.Min(ay, by)-eps || py > math.Max(ay, by)+eps {
		return false
	}
	cross := (bx-ax)*(py-ay) - (by-ay)*(px-ax)
	segLen := math.Hypot(bx-ax, by-ay)
	if segLen == 0 {
		return math.Hypot(px-ax, py-ay) <= eps
	}
	return math.Abs(cross)/segLen <= eps
}

func pointInOrOnPolygon2D(px, py float64, poly []float64) bool {
	n := len(poly) / 2
	inside := false
	for i, j := 0, n-1; i < n; j, i = i, i+1 {
		xi, yi := poly[2*i], poly[2*i+1]
		xj, yj := poly[2*j], poly[2*j+1]
		if pointOnSegment2D(px, py, xj, yj, xi, yi) {
			return true
		}
		if (yi > py) != (yj > py) {
			xIntersect := xj + (py-yj)*(xi-xj)/(yi-yj)
			if px < xIntersect {
				inside = !inside
			}
		}
	}
	return inside
}

func orient2D(ax, ay, bx, by, cx, cy float64) float64 {
	return (bx-ax)*(cy-ay) - (by-ay)*(cx-ax)
}

func segmentsIntersect2D(ax, ay, bx, by, cx, cy, dx, dy float64) bool {
	if pointOnSegment2D(ax, ay, cx, cy, dx, dy) ||
		pointOnSegment2D(bx, by, cx, cy, dx, dy) ||
		pointOnSegment2D(cx, cy, ax, ay, bx, by) ||
		pointOnSegment2D(dx, dy, ax, ay, bx, by) {
		return true
	}
	o1 := orient2D(ax, ay, bx, by, cx, cy)
	o2 := orient2D(ax, ay, bx, by, dx, dy)
	o3 := orient2D(cx, cy, dx, dy, ax, ay)
	o4 := orient2D(cx, cy, dx, dy, bx, by)
	return (o1 > 0) != (o2 > 0) && (o3 > 0) != (o4 > 0)
}

// segmentIntersectsOpenRect2D checks whether segment AB enters the strict open interior
// (rx0, rx1) x (ry0, ry1) via Liang-Barsky parametric clipping.
func segmentIntersectsOpenRect2D(ax, ay, bx, by, rx0, ry0, rx1, ry1 float64) bool {
	const eps = 1e-11
	if rx1-rx0 <= 2*eps || ry1-ry0 <= 2*eps {
		return false
	}
	ix0, ix1 := rx0+eps, rx1-eps
	iy0, iy1 := ry0+eps, ry1-eps
	dx, dy := bx-ax, by-ay
	t0, t1 := 0.0, 1.0
	clip := func(p, q float64) bool {
		if p == 0 {
			return q >= 0
		}
		r := q / p
		if p < 0 {
			if r > t1 {
				return false
			}
			if r > t0 {
				t0 = r
			}
		} else {
			if r < t0 {
				return false
			}
			if r < t1 {
				t1 = r
			}
		}
		return true
	}
	if !clip(-dx, ax-ix0) || !clip(dx, ix1-ax) || !clip(-dy, ay-iy0) || !clip(dy, iy1-ay) {
		return false
	}
	return t0 <= t1
}

type rtreeBoundGeometry struct {
	srcExpr *MatchExpr
	name    string
	cb      RTreeGeometryCallback
	params  []float64
}

func rtreeMatchTargetsVTab(vt *vtabSchema, alias string, lhs Expr) bool {
	id, ok := lhs.(*IdentExpr)
	if !ok {
		return false
	}
	effName := vt.Name
	if alias != "" {
		effName = alias
	}
	if id.Table == "" {
		if strings.EqualFold(id.Name, effName) || (alias == "" && strings.EqualFold(id.Name, vt.Name)) {
			return true
		}
		low := strings.ToLower(id.Name)
		if isRowIDPseudoCol(low) {
			return true
		}
		if ci, exists := vt.ColIndex[low]; exists && ci == 0 {
			return true
		}
		return false
	}
	tMatch := strings.EqualFold(id.Table, effName) || (alias == "" && strings.EqualFold(id.Table, vt.Name))
	if !tMatch {
		return false
	}
	low := strings.ToLower(id.Name)
	if isRowIDPseudoCol(low) || strings.EqualFold(id.Name, vt.Name) || strings.EqualFold(id.Name, effName) {
		return true
	}
	if ci, exists := vt.ColIndex[low]; exists && ci == 0 {
		return true
	}
	return false
}

func (e *Engine) tryBuildRTreePlanGeomFilter(constEC *evalContext, vt *vtabSchema, alias string, m *MatchExpr, plan *rtreeSearchPlan) {
	if m == nil || m.Not || !rtreeMatchTargetsVTab(vt, alias, m.Expr) {
		return
	}
	fc, ok := m.Pattern.(*FuncCallExpr)
	if !ok {
		return
	}
	cb, found := e.lookupRTreeGeometry(fc.Name)
	if !found {
		plan.buildErr = fmt.Errorf("%w: unknown R-Tree geometry function %s", ErrSyntax, fc.Name)
		return
	}
	if len(plan.geomFilters) >= 64 {
		return
	}
	params := make([]float64, len(fc.Args))
	for i, arg := range fc.Args {
		if exprReferencesIdentCtx(constEC.ctx, arg) {
			return
		}
		v, err := evalExpr(constEC, arg)
		if err != nil {
			plan.buildErr = err
			return
		}
		if v.IsNull() {
			plan.impossible = true
			return
		}
		nv := toNumericValue(v)
		if nv.Kind() != KindInt64 && nv.Kind() != KindFloat64 {
			plan.buildErr = fmt.Errorf("%w: non-numeric argument %d to %s()", ErrTypeMismatch, i+1, strings.ToLower(fc.Name))
			return
		}
		f := nv.Float64()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			plan.buildErr = fmt.Errorf("%w: non-finite argument %d to %s()", ErrConstraint, i+1, strings.ToLower(fc.Name))
			return
		}
		params[i] = f
	}
	plan.geomFilters = append(plan.geomFilters, rtreeBoundGeometry{
		srcExpr: m,
		name:    strings.ToLower(fc.Name),
		cb:      cb,
		params:  params,
	})
}

func stripBoundGeomConjuncts(where Expr, filters []rtreeBoundGeometry) Expr {
	if where == nil || len(filters) == 0 {
		return where
	}
	bound := make(map[*MatchExpr]bool, len(filters))
	for _, f := range filters {
		if f.srcExpr != nil {
			bound[f.srcExpr] = true
		}
	}
	var kept []Expr
	for _, c := range splitConjuncts(where) {
		if me, ok := c.(*MatchExpr); ok && bound[me] {
			continue
		}
		kept = append(kept, c)
	}
	if len(kept) == 0 {
		return nil
	}
	res := kept[0]
	for i := 1; i < len(kept); i++ {
		res = &BinaryExpr{Op: OpAnd, Left: res, Right: kept[i]}
	}
	return res
}

func evalRTreeGeomFilters(box rtreeBox, filters []rtreeBoundGeometry, fullyWithinMask uint64) (bool, uint64, error) {
	nextMask := fullyWithinMask
	for i, gf := range filters {
		bit := uint64(1) << uint(i)
		if (fullyWithinMask & bit) != 0 {
			continue // Ancestor directory MBR was already RTreeFullyWithin!
		}
		rel, err := gf.cb(gf.params, box.mins, box.maxs)
		if err != nil {
			return false, nextMask, err
		}
		switch rel {
		case RTreeDisjoint:
			return false, nextMask, nil
		case RTreeFullyWithin:
			nextMask |= bit
		case RTreePartlyWithin:
		default:
			return false, nextMask, fmt.Errorf("sqlite: invalid RTreeGeomRelation %d returned by %s", rel, gf.name)
		}
	}
	return true, nextMask, nil
}

func evalRTreeGeometryMatchExpr(ec *evalContext, m *MatchExpr) (Value, bool, error) {
	if ec == nil || m == nil {
		return Value{}, false, nil
	}
	id, ok := m.Expr.(*IdentExpr)
	if !ok {
		return Value{}, false, nil
	}

	row := ec.row
	if row == nil && len(ec.groupRows) > 0 {
		row = ec.groupRows[0]
	}

	matchedBindIdx := -1
	for bi, b := range ec.bindings {
		if !b.isRTree {
			continue
		}
		eff := b.tableName
		if b.alias != "" {
			eff = b.alias
		}
		if id.Table == "" {
			low := strings.ToLower(id.Name)
			if strings.EqualFold(id.Name, eff) || (b.alias == "" && strings.EqualFold(id.Name, b.tableName)) ||
				isRowIDPseudoCol(low) || (len(b.colNames) > 0 && strings.EqualFold(id.Name, b.colNames[0])) {
				matchedBindIdx = bi
				break
			}
		} else {
			if strings.EqualFold(id.Table, eff) || (b.alias == "" && strings.EqualFold(id.Table, b.tableName)) {
				low := strings.ToLower(id.Name)
				if isRowIDPseudoCol(low) || strings.EqualFold(id.Name, b.tableName) || strings.EqualFold(id.Name, eff) ||
					(len(b.colNames) > 0 && strings.EqualFold(id.Name, b.colNames[0])) {
					matchedBindIdx = bi
					break
				}
			}
		}
	}
	if matchedBindIdx < 0 {
		return Value{}, false, nil
	}

	fc, ok := m.Pattern.(*FuncCallExpr)
	if !ok {
		return Value{}, false, fmt.Errorf("%w: R-Tree MATCH expects a geometry function call", ErrSyntax)
	}
	if ec.engine == nil {
		return Value{}, true, fmt.Errorf("sqlite: R-Tree geometry requires active engine")
	}
	cb, found := ec.engine.lookupRTreeGeometry(fc.Name)
	if !found {
		return Value{}, true, fmt.Errorf("%w: unknown R-Tree geometry function %s", ErrSyntax, fc.Name)
	}

	params := make([]float64, len(fc.Args))
	for i, arg := range fc.Args {
		v, err := evalExpr(ec, arg)
		if err != nil {
			return Value{}, true, err
		}
		if v.IsNull() {
			return IntValue(0), true, nil
		}
		params[i] = toNumericValue(v).Float64()
	}

	if row == nil || matchedBindIdx >= len(row.slices) || row.slices[matchedBindIdx].isNullRow {
		return IntValue(0), true, nil
	}
	rs := row.slices[matchedBindIdx]
	b := ec.bindings[matchedBindIdx]

	dims := (len(b.colNames) - 1) / 2
	if ec.engine != nil {
		if relEng, vt, err := ec.engine.resolveRTreeVTab(b.schemaName, b.tableName); err == nil && vt != nil {
			_ = relEng
			dims = rtreeDimensions(vt)
		}
	}
	if len(rs.values) < 1+2*dims {
		return IntValue(0), true, nil
	}
	mins := make([]float64, dims)
	maxs := make([]float64, dims)
	for d := 0; d < dims; d++ {
		mins[d] = rs.values[1+2*d].Float64()
		maxs[d] = rs.values[2+2*d].Float64()
	}

	rel, err := cb(params, mins, maxs)
	if err != nil {
		return Value{}, true, err
	}
	matched := rel == RTreePartlyWithin || rel == RTreeFullyWithin
	if m.Not {
		matched = !matched
	}
	if matched {
		return IntValue(1), true, nil
	}
	return IntValue(0), true, nil
}

func (e *Engine) explainRTreeGeometryMatchCond(ctx context.Context, vt *vtabSchema, alias string, m *MatchExpr, params []NamedParam) (string, bool) {
	if m == nil || m.Not || !rtreeMatchTargetsVTab(vt, alias, m.Expr) {
		return "", false
	}
	fc, ok := m.Pattern.(*FuncCallExpr)
	if !ok {
		return "", false
	}
	if _, found := e.lookupRTreeGeometry(fc.Name); !found {
		return "", false
	}
	for _, arg := range fc.Args {
		if _, _, sarg := e.isSargableExplainValue(ctx, arg, params); !sarg {
			return "", false
		}
	}
	return fmt.Sprintf("%s MATCH %s", vt.ColNames[0], strings.ToLower(fc.Name)), true
}

// ============================================================================
// Capability 3: SQL:1999 GROUPING SETS, ROLLUP, CUBE & GROUPING(...) Bitmask
// ============================================================================

type expandedItem struct {
	label     string
	alias     string
	colType   string
	bindIdx   int
	colIdx    int
	isDirect  bool
	hasWindow bool
	expr      Expr
}

func (p *parser) peekAtKeyword(offset int, kw string) bool {
	idx := p.pos + offset
	if idx < 0 || idx >= len(p.tokens) {
		return false
	}
	tok := p.tokens[idx]
	return tok.kind == tokIdent && tok.upper == kw
}

func (p *parser) parseGroupByClause(stmt *SelectStmt) error {
	var allElemSets [][][]Expr
	usedExtended := false

	for {
		elemSets, ext, err := p.parseGroupingElement()
		if err != nil {
			return err
		}
		if ext {
			usedExtended = true
		}
		allElemSets = append(allElemSets, elemSets)
		if !p.matchKind(tokComma) {
			break
		}
	}

	if !usedExtended {
		for _, es := range allElemSets {
			if len(es) == 1 && len(es[0]) == 1 {
				stmt.GroupBy = append(stmt.GroupBy, es[0][0])
			}
		}
		return nil
	}

	// SQL:1999 Cartesian product concatenation across comma-separated grouping elements.
	combined := [][]Expr{nil}
	for _, elemSets := range allElemSets {
		next := make([][]Expr, 0, len(combined)*len(elemSets))
		for _, prefix := range combined {
			for _, suffix := range elemSets {
				merged := make([]Expr, 0, len(prefix)+len(suffix))
				merged = append(merged, prefix...)
				merged = append(merged, suffix...)
				next = append(next, merged)
			}
		}
		combined = next
	}

	stmt.HasGroupingSets = true
	stmt.GroupingSets = combined

	// Populate stmt.GroupBy with all referenced grouping expressions (preserving order)
	// so CTE discovery, subquery analysis, and covering index planning inspect them seamlessly.
	var flat []Expr
	seenFlat := make(map[string]bool)
	for _, gs := range combined {
		for _, ex := range gs {
			k := astGroupingFingerprint(ex)
			if !seenFlat[k] {
				seenFlat[k] = true
				flat = append(flat, ex)
			}
		}
	}
	stmt.GroupBy = flat
	return nil
}

func (p *parser) parseGroupingElement() ([][]Expr, bool, error) {
	// 1. GROUPING SETS ( ... )
	if p.peekAtKeyword(0, "GROUPING") && p.peekAtKeyword(1, "SETS") {
		p.next() // GROUPING
		p.next() // SETS
		if _, err := p.expectKind(tokLParen, "("); err != nil {
			return nil, true, err
		}
		if p.peek().kind == tokRParen {
			return nil, true, fmt.Errorf("%w: GROUPING SETS () cannot be empty", ErrSyntax)
		}
		var sets [][]Expr
		for {
			subSets, _, err := p.parseGroupingSetSpec()
			if err != nil {
				return nil, true, err
			}
			sets = append(sets, subSets...)
			if !p.matchKind(tokComma) {
				break
			}
		}
		if _, err := p.expectKind(tokRParen, ")"); err != nil {
			return nil, true, err
		}
		return sets, true, nil
	}

	// 2. ROLLUP ( u1, u2, ... )
	if p.peekAtKeyword(0, "ROLLUP") && p.pos+1 < len(p.tokens) && p.tokens[p.pos+1].kind == tokLParen {
		p.next() // ROLLUP
		units, err := p.parseRollupOrCubeUnits("ROLLUP")
		if err != nil {
			return nil, true, err
		}
		sets := make([][]Expr, 0, len(units)+1)
		for k := len(units); k >= 0; k-- {
			var s []Expr
			for i := 0; i < k; i++ {
				s = append(s, units[i]...)
			}
			sets = append(sets, s)
		}
		return sets, true, nil
	}

	// 3. CUBE ( u1, u2, ... )
	if p.peekAtKeyword(0, "CUBE") && p.pos+1 < len(p.tokens) && p.tokens[p.pos+1].kind == tokLParen {
		p.next() // CUBE
		units, err := p.parseRollupOrCubeUnits("CUBE")
		if err != nil {
			return nil, true, err
		}
		if len(units) > 20 {
			return nil, true, fmt.Errorf("%w: CUBE exceeds maximum supported arity (20)", ErrSyntax)
		}
		n := len(units)
		total := 1 << n
		sets := make([][]Expr, 0, total)
		for mask := total - 1; mask >= 0; mask-- {
			var s []Expr
			for j := 0; j < n; j++ {
				if (mask & (1 << (n - 1 - j))) != 0 {
					s = append(s, units[j]...)
				}
			}
			sets = append(sets, s)
		}
		return sets, true, nil
	}

	// 4. Empty grouping set () directly in GROUP BY
	if p.peek().kind == tokLParen && p.pos+1 < len(p.tokens) && p.tokens[p.pos+1].kind == tokRParen {
		p.next() // (
		p.next() // )
		return [][]Expr{nil}, true, nil
	}

	// 5. Ordinary grouping expression (or composite tuple (a, b) directly in GROUP BY)
	if p.peek().kind == tokLParen {
		savedPos := p.pos
		p.next() // (
		firstEx, err := p.parseExpr()
		if err == nil && p.matchKind(tokComma) {
			tup := []Expr{firstEx}
			for {
				nx, err := p.parseExpr()
				if err != nil {
					return nil, true, err
				}
				tup = append(tup, nx)
				if !p.matchKind(tokComma) {
					break
				}
			}
			if _, err := p.expectKind(tokRParen, ")"); err != nil {
				return nil, true, err
			}
			return [][]Expr{tup}, true, nil
		}
		p.pos = savedPos
	}

	ex, err := p.parseExpr()
	if err != nil {
		return nil, false, err
	}
	return [][]Expr{{ex}}, false, nil
}

func (p *parser) parseGroupingSetSpec() ([][]Expr, bool, error) {
	if (p.peekAtKeyword(0, "GROUPING") && p.peekAtKeyword(1, "SETS")) ||
		(p.peekAtKeyword(0, "ROLLUP") && p.pos+1 < len(p.tokens) && p.tokens[p.pos+1].kind == tokLParen) ||
		(p.peekAtKeyword(0, "CUBE") && p.pos+1 < len(p.tokens) && p.tokens[p.pos+1].kind == tokLParen) {
		return p.parseGroupingElement()
	}
	if p.peek().kind == tokLParen {
		if p.pos+1 < len(p.tokens) && p.tokens[p.pos+1].kind == tokRParen {
			p.next()
			p.next()
			return [][]Expr{nil}, true, nil
		}
		savedPos := p.pos
		p.next() // (
		var tup []Expr
		tupleOK := true
		for {
			ex, err := p.parseExpr()
			if err != nil {
				tupleOK = false
				break
			}
			tup = append(tup, ex)
			if !p.matchKind(tokComma) {
				break
			}
		}
		if tupleOK && p.matchKind(tokRParen) && (p.peek().kind == tokComma || p.peek().kind == tokRParen) {
			return [][]Expr{tup}, true, nil
		}
		p.pos = savedPos
	}
	ex, err := p.parseExpr()
	if err != nil {
		return nil, true, err
	}
	return [][]Expr{{ex}}, true, nil
}

func (p *parser) parseRollupOrCubeUnits(kw string) ([][]Expr, error) {
	if _, err := p.expectKind(tokLParen, "("); err != nil {
		return nil, err
	}
	if p.peek().kind == tokRParen {
		return nil, fmt.Errorf("%w: %s() requires at least one expression", ErrSyntax, kw)
	}
	var units [][]Expr
	for {
		if p.peek().kind == tokLParen {
			if p.pos+1 < len(p.tokens) && p.tokens[p.pos+1].kind == tokRParen {
				p.next()
				p.next()
				units = append(units, nil)
			} else {
				savedPos := p.pos
				p.next() // (
				var tup []Expr
				tupleOK := true
				for {
					ex, err := p.parseExpr()
					if err != nil {
						tupleOK = false
						break
					}
					tup = append(tup, ex)
					if !p.matchKind(tokComma) {
						break
					}
				}
				if tupleOK && p.matchKind(tokRParen) && (p.peek().kind == tokComma || p.peek().kind == tokRParen) {
					units = append(units, tup)
				} else {
					p.pos = savedPos
					ex, err := p.parseExpr()
					if err != nil {
						return nil, err
					}
					units = append(units, []Expr{ex})
				}
			}
		} else {
			ex, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			units = append(units, []Expr{ex})
		}
		if !p.matchKind(tokComma) {
			break
		}
	}
	if _, err := p.expectKind(tokRParen, ")"); err != nil {
		return nil, err
	}
	return units, nil
}

func astGroupingFingerprint(e Expr) string {
	return canonicalGroupingExprKey(nil, nil, e)
}

type boundColCoord struct {
	bindIdx int
	colIdx  int
}

func resolveGroupingIdentCoord(bindings []tableBinding, id *IdentExpr) (boundColCoord, bool) {
	if id == nil || len(bindings) == 0 {
		return boundColCoord{}, false
	}
	colLow := strings.ToLower(id.Name)
	if id.Table != "" {
		tLow := strings.ToLower(id.Table)
		for bi, b := range bindings {
			if id.Schema != "" && b.schemaName != "" && !strings.EqualFold(id.Schema, b.schemaName) {
				continue
			}
			matchAlias := id.Schema == "" && b.alias != "" && strings.ToLower(b.alias) == tLow
			matchTable := b.alias == "" && strings.ToLower(b.tableName) == tLow
			if !matchAlias && !matchTable && strings.ToLower(b.tableName) != tLow {
				continue
			}
			if ci, ok := b.colIndex[colLow]; ok {
				return boundColCoord{bindIdx: bi, colIdx: ci}, true
			}
		}
		return boundColCoord{}, false
	}
	found := -1
	foundCol := -1
	for bi, b := range bindings {
		if ci, ok := b.colIndex[colLow]; ok {
			if found >= 0 {
				return boundColCoord{}, false
			}
			found = bi
			foundCol = ci
		}
	}
	if found >= 0 {
		return boundColCoord{bindIdx: found, colIdx: foundCol}, true
	}
	return boundColCoord{}, false
}

func resolveGroupingOrdinalOrAliasExpr(ex Expr, expItems []expandedItem, bindings []tableBinding) Expr {
	if ex == nil {
		return nil
	}
	if lit, ok := ex.(*LiteralExpr); ok && lit.Val.Kind() == KindInt64 {
		ord := int(lit.Val.Int64())
		if ord >= 1 && ord <= len(expItems) {
			ei := expItems[ord-1]
			if ei.isDirect && ei.bindIdx < len(bindings) && ei.colIdx < len(bindings[ei.bindIdx].colNames) {
				tbl := bindings[ei.bindIdx].tableName
				if bindings[ei.bindIdx].alias != "" {
					tbl = bindings[ei.bindIdx].alias
				}
				return &IdentExpr{Table: tbl, Name: bindings[ei.bindIdx].colNames[ei.colIdx]}
			}
			if ei.expr != nil {
				return ei.expr
			}
		}
	}
	if id, ok := ex.(*IdentExpr); ok && id.Table == "" {
		if _, foundCol := resolveGroupingIdentCoord(bindings, id); !foundCol {
			for _, ei := range expItems {
				if strings.EqualFold(ei.alias, id.Name) && !ei.isDirect && !ei.hasWindow && ei.expr != nil {
					return ei.expr
				}
			}
		}
	}
	return ex
}

func canonicalGroupingExprKey(bindings []tableBinding, expItems []expandedItem, e Expr) string {
	if e == nil {
		return "nil"
	}
	e = resolveGroupingOrdinalOrAliasExpr(e, expItems, bindings)
	switch n := e.(type) {
	case *IdentExpr:
		if coord, ok := resolveGroupingIdentCoord(bindings, n); ok {
			return fmt.Sprintf("col:%d:%d", coord.bindIdx, coord.colIdx)
		}
		return "id:" + strings.ToLower(n.Schema) + "." + strings.ToLower(n.Table) + "." + strings.ToLower(n.Name)
	case *LiteralExpr:
		return fmt.Sprintf("lit:%d:%s", n.Val.Kind(), n.Val.AsString())
	case *PlaceholderExpr:
		return fmt.Sprintf("ph:%d:%s", n.Index, strings.ToLower(n.Name))
	case *UnaryExpr:
		return fmt.Sprintf("un:%d:(%s)", n.Op, canonicalGroupingExprKey(bindings, expItems, n.Expr))
	case *BinaryExpr:
		return fmt.Sprintf("bin:%d:(%s,%s)", n.Op, canonicalGroupingExprKey(bindings, expItems, n.Left), canonicalGroupingExprKey(bindings, expItems, n.Right))
	case *CastExpr:
		return fmt.Sprintf("cast:%s:(%s)", strings.ToUpper(strings.TrimSpace(n.TypeName)), canonicalGroupingExprKey(bindings, expItems, n.Expr))
	case *IsNullExpr:
		return fmt.Sprintf("isnull:%t:(%s)", n.Not, canonicalGroupingExprKey(bindings, expItems, n.Expr))
	case *FuncCallExpr:
		var parts []string
		for _, a := range n.Args {
			parts = append(parts, canonicalGroupingExprKey(bindings, expItems, a))
		}
		var wgParts []string
		for _, wg := range n.WithinGroup {
			wgParts = append(wgParts, fmt.Sprintf("%s:%t", canonicalGroupingExprKey(bindings, expItems, wg.Expr), wg.Desc))
		}
		return fmt.Sprintf("fn:%s:%t:%t:(%s):[%s]", n.Name, n.Distinct, n.Star, strings.Join(parts, ","), strings.Join(wgParts, ","))
	case *CaseExpr:
		var sb strings.Builder
		sb.WriteString("case:(")
		sb.WriteString(canonicalGroupingExprKey(bindings, expItems, n.Operand))
		for _, w := range n.Whens {
			sb.WriteString("|")
			sb.WriteString(canonicalGroupingExprKey(bindings, expItems, w.Cond))
			sb.WriteString("->")
			sb.WriteString(canonicalGroupingExprKey(bindings, expItems, w.Then))
		}
		sb.WriteString("|else:")
		sb.WriteString(canonicalGroupingExprKey(bindings, expItems, n.Else))
		sb.WriteString(")")
		return sb.String()
	default:
		return fmt.Sprintf("ast:%T", e)
	}
}

type groupingEvalState struct {
	bindings   []tableBinding
	expItems   []expandedItem
	activeKeys map[string]bool
	maskedKeys map[string]bool
	inAggArg   bool
}

func (gs *groupingEvalState) isMaskedSuperAggregateExpr(ex Expr, _ bool) bool {
	if gs == nil || gs.inAggArg || len(gs.maskedKeys) == 0 || ex == nil {
		return false
	}
	switch ex.(type) {
	case *LiteralExpr, *PlaceholderExpr, *WindowExpr, *SubqueryExpr:
		return false
	case *FuncCallExpr:
		fc := ex.(*FuncCallExpr)
		if fc.Name == "GROUPING" || isAggregateFuncName(fc.Name) {
			return false
		}
	}
	key := canonicalGroupingExprKey(gs.bindings, gs.expItems, ex)
	return gs.maskedKeys[key]
}

func evalGroupingMetaFunc(ec *evalContext, fc *FuncCallExpr) (Value, error) {
	if len(fc.Args) == 0 {
		return Value{}, fmt.Errorf("%w: GROUPING() requires at least 1 argument", ErrSyntax)
	}
	if len(fc.Args) > 63 {
		return Value{}, fmt.Errorf("%w: GROUPING() supports at most 63 arguments", ErrSyntax)
	}
	if fc.Distinct || fc.Star || fc.Filter != nil {
		return Value{}, fmt.Errorf("%w: GROUPING() does not accept DISTINCT, *, or FILTER", ErrSyntax)
	}
	if ec == nil || ec.grouping == nil {
		return Value{}, fmt.Errorf("%w: GROUPING() can only be used in an aggregate/GROUP BY query", ErrSyntax)
	}

	// Validate column references in GROUPING(...) arguments against bound scope when possible.
	checkEC := *ec
	if checkEC.grouping != nil {
		gCopy := *checkEC.grouping
		gCopy.inAggArg = true
		checkEC.grouping = &gCopy
	}
	var mask int64
	nArgs := len(fc.Args)
	for i, arg := range fc.Args {
		if len(ec.bindings) > 0 {
			if id, ok := arg.(*IdentExpr); ok {
				if _, foundCol := resolveGroupingIdentCoord(ec.bindings, id); !foundCol {
					matchedAlias := false
					for _, ei := range ec.grouping.expItems {
						if strings.EqualFold(ei.alias, id.Name) {
							matchedAlias = true
							break
						}
					}
					if !matchedAlias {
						if _, _, _, err := checkEC.resolveIdent(id); err != nil {
							return Value{}, err
						}
					}
				}
			}
		}
		key := canonicalGroupingExprKey(ec.grouping.bindings, ec.grouping.expItems, arg)
		isActive := ec.grouping.activeKeys[key]
		if !isActive {
			mask |= int64(1) << uint(nArgs-1-i)
		}
	}
	return IntValue(mask), nil
}

func buildPlainGroupingEvalState(groupBy []Expr, expItems []expandedItem, bindings []tableBinding) *groupingEvalState {
	active := make(map[string]bool, len(groupBy))
	for _, ge := range groupBy {
		k := canonicalGroupingExprKey(bindings, expItems, ge)
		active[k] = true
	}
	return &groupingEvalState{
		bindings:   bindings,
		expItems:   expItems,
		activeKeys: active,
	}
}

func cloneRepRowWithMaskedCols(rep *evalRow, maskedCols map[boundColCoord]bool) *evalRow {
	if rep == nil || len(maskedCols) == 0 {
		return rep
	}
	newSlices := make([]rowSlice, len(rep.slices))
	copy(newSlices, rep.slices)
	for coord := range maskedCols {
		if coord.bindIdx >= 0 && coord.bindIdx < len(newSlices) && !newSlices[coord.bindIdx].isNullRow {
			oldVals := newSlices[coord.bindIdx].values
			if coord.colIdx >= 0 && coord.colIdx < len(oldVals) {
				cpVals := make([]Value, len(oldVals))
				copy(cpVals, oldVals)
				cpVals[coord.colIdx] = NullValue()
				newSlices[coord.bindIdx].values = cpVals
				newSlices[coord.bindIdx].coveredExprs = nil
			}
		}
	}
	return &evalRow{slices: newSlices}
}

type singleGroupingSetAccum struct {
	slotIndices []int
	activeKeys  map[string]bool
	maskedKeys  map[string]bool
	maskedCols  map[boundColCoord]bool
	groupMap    map[string]int
	buckets     [][]*evalRow
}

// execGroupingSetsAggregation executes all K grouping sets in a single pass over workingRows,
// evaluating each unique grouping expression once per input row and feeding all K hash
// accumulators simultaneously.
func (e *Engine) execGroupingSetsAggregation(
	ctx context.Context,
	stmt *SelectStmt,
	expItems []expandedItem,
	workingRows []*evalRow,
	bindings []tableBinding,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) ([]windowInputRow, error) {
	// 1. Build deduplicated universe U of grouping expressions across all K sets.
	var universeExprs []Expr
	var universeKeys []string
	var universeCoords []boundColCoord
	var universeHasCoord []bool
	keyToSlot := make(map[string]int)

	for _, gs := range stmt.GroupingSets {
		for _, rawEx := range gs {
			resolvedEx := resolveGroupingOrdinalOrAliasExpr(rawEx, expItems, bindings)
			k := canonicalGroupingExprKey(bindings, expItems, resolvedEx)
			if _, exists := keyToSlot[k]; !exists {
				slot := len(universeExprs)
				keyToSlot[k] = slot
				universeExprs = append(universeExprs, resolvedEx)
				universeKeys = append(universeKeys, k)
				var coord boundColCoord
				hasCoord := false
				if id, ok := resolvedEx.(*IdentExpr); ok {
					coord, hasCoord = resolveGroupingIdentCoord(bindings, id)
				}
				universeCoords = append(universeCoords, coord)
				universeHasCoord = append(universeHasCoord, hasCoord)
			}
		}
	}

	numSets := len(stmt.GroupingSets)
	accums := make([]singleGroupingSetAccum, numSets)
	for si, gs := range stmt.GroupingSets {
		slots := make([]int, len(gs))
		active := make(map[string]bool, len(gs))
		for j, rawEx := range gs {
			resolvedEx := resolveGroupingOrdinalOrAliasExpr(rawEx, expItems, bindings)
			k := canonicalGroupingExprKey(bindings, expItems, resolvedEx)
			slots[j] = keyToSlot[k]
			active[k] = true
		}
		masked := make(map[string]bool)
		maskedCols := make(map[boundColCoord]bool)
		for uIdx, uk := range universeKeys {
			if !active[uk] {
				masked[uk] = true
				if universeHasCoord[uIdx] {
					maskedCols[universeCoords[uIdx]] = true
				}
			}
		}
		accums[si] = singleGroupingSetAccum{
			slotIndices: slots,
			activeKeys:  active,
			maskedKeys:  masked,
			maskedCols:  maskedCols,
			groupMap:    make(map[string]int),
		}
	}

	// 2. Single scan over workingRows: evaluate universe expressions once per row,
	//    then insert the row into all K grouping-set accumulators simultaneously!
	grpEC := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: bindings,
		cteScope: cteScope,
	}
	uVals := make([]Value, len(universeExprs))
	var keyScratch []Value

	for _, r := range workingRows {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		grpEC.row = r
		for uIdx, uEx := range universeExprs {
			v, err := evalExpr(grpEC, uEx)
			if err != nil {
				return nil, err
			}
			uVals[uIdx] = canonicalGroupValue(v)
		}

		for si := 0; si < numSets; si++ {
			acc := &accums[si]
			if len(acc.slotIndices) == 0 {
				if len(acc.buckets) == 0 {
					acc.buckets = [][]*evalRow{{r}}
				} else {
					acc.buckets[0] = append(acc.buckets[0], r)
				}
				continue
			}
			keyScratch = keyScratch[:0]
			for _, slot := range acc.slotIndices {
				keyScratch = append(keyScratch, uVals[slot])
			}
			kBytes := string(EncodeRecord(keyScratch))
			if bIdx, exists := acc.groupMap[kBytes]; exists {
				acc.buckets[bIdx] = append(acc.buckets[bIdx], r)
			} else {
				acc.groupMap[kBytes] = len(acc.buckets)
				acc.buckets = append(acc.buckets, []*evalRow{r})
			}
		}
	}

	// 3. Emit grouped rows across the K grouping sets in canonical declaration order,
	//    applying super-aggregate NULL masking and HAVING filtering.
	var preWindowRows []windowInputRow
	for si := 0; si < numSets; si++ {
		acc := &accums[si]
		if len(acc.buckets) == 0 {
			continue
		}
		grpState := &groupingEvalState{
			bindings:   bindings,
			expItems:   expItems,
			activeKeys: acc.activeKeys,
			maskedKeys: acc.maskedKeys,
		}

		for _, bucketRows := range acc.buckets {
			var rep *evalRow
			if len(bucketRows) > 0 {
				rep = cloneRepRowWithMaskedCols(bucketRows[0], acc.maskedCols)
			}
			if stmt.Having != nil {
				ec := &evalContext{
					ctx:       ctx,
					engine:    e,
					params:    params,
					bindings:  bindings,
					row:       rep,
					groupRows: bucketRows,
					cteScope:  cteScope,
					grouping:  grpState,
				}
				havingAliases := make(map[string]Value, len(expItems))
				for _, ei := range expItems {
					if ei.hasWindow {
						continue
					}
					var v Value
					if ei.isDirect {
						if rep == nil || ei.bindIdx >= len(rep.slices) || rep.slices[ei.bindIdx].isNullRow {
							v = NullValue()
						} else {
							v = rep.slices[ei.bindIdx].values[ei.colIdx]
						}
					} else if av, aerr := evalExpr(ec, ei.expr); aerr == nil {
						v = av
					} else {
						continue
					}
					if ei.alias != "" {
						havingAliases[strings.ToLower(ei.alias)] = v
					}
					havingAliases[strings.ToLower(ei.label)] = v
				}
				ec.aliases = havingAliases
				hv, err := evalExpr(ec, stmt.Having)
				if err != nil {
					return nil, err
				}
				if !isTruthyWhere(hv) {
					continue
				}
			}
			preWindowRows = append(preWindowRows, windowInputRow{
				repRow:    rep,
				groupRows: bucketRows,
				grouping:  grpState,
			})
		}
	}
	return preWindowRows, nil
}
