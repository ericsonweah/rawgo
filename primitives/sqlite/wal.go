package sqlite

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
)

// SQLite3 Write-Ahead Log (WAL) format constants.
const (
	WALMagicLE         uint32 = 0x377f0682
	WALMagicBE         uint32 = 0x377f0683
	WALFormatVersion   uint32 = 3007000
	WALHeaderSize             = 32
	WALFrameHeaderSize        = 24
)

// ErrCorruptWAL indicates a malformed WAL header or frame.
var ErrCorruptWAL = errors.New("sqlite: corrupt wal file")

// WALCheckpointMode selects the SQLite3 PRAGMA wal_checkpoint behavior.
type WALCheckpointMode uint8

const (
	WALCheckpointPassive WALCheckpointMode = iota
	WALCheckpointFull
	WALCheckpointRestart
	WALCheckpointTruncate
)

// WALHeader represents the exact 32-byte SQLite3 WAL file header at offset 0 of <db>-wal.
type WALHeader struct {
	Magic         uint32 // 0x377f0682 (little-endian checksum words) or 0x377f0683 (big-endian checksum words)
	FormatVersion uint32 // 3007000 (0x002de218)
	PageSize      uint32 // Database page size (e.g., 4096)
	CheckpointSeq uint32 // Checkpoint sequence number
	Salt1         uint32 // Incremented on each checkpoint reset
	Salt2         uint32 // New random value on each checkpoint reset
	Checksum0     uint32 // Cumulative checksum word 0 over bytes [0:24]
	Checksum1     uint32 // Cumulative checksum word 1 over bytes [0:24]
}

// WALFrameHeader represents the exact 24-byte SQLite3 WAL frame header preceding each page payload.
type WALFrameHeader struct {
	PageNumber        uint32 // 1-based page number in database file
	DBSizeAfterCommit uint32 // Total DB pages on final frame of a committed transaction; 0 on intermediate frames
	Salt1             uint32 // Copied from WALHeader.Salt1
	Salt2             uint32 // Copied from WALHeader.Salt2
	Checksum0         uint32 // Cumulative checksum word 0 chaining from previous frame (or WALHeader for frame 1)
	Checksum1         uint32 // Cumulative checksum word 1 chaining from previous frame (or WALHeader for frame 1)
}

// WALChecksumBytes computes SQLite's exact rolling two-word checksum (walChecksumBytes)
// over 8-byte aligned chunks. When bigEndianWords is true (magic 0x377f0683), 32-bit words
// are interpreted as big-endian; when false (magic 0x377f0682), as little-endian.
func WALChecksumBytes(bigEndianWords bool, data []byte, s0, s1 uint32) (uint32, uint32) {
	n := len(data) &^ 7
	if bigEndianWords {
		for i := 0; i < n; i += 8 {
			w0 := binary.BigEndian.Uint32(data[i : i+4])
			w1 := binary.BigEndian.Uint32(data[i+4 : i+8])
			s0 += w0 + s1
			s1 += w1 + s0
		}
	} else {
		for i := 0; i < n; i += 8 {
			w0 := binary.LittleEndian.Uint32(data[i : i+4])
			w1 := binary.LittleEndian.Uint32(data[i+4 : i+8])
			s0 += w0 + s1
			s1 += w1 + s0
		}
	}
	return s0, s1
}

// MarshalBinary encodes h into its 32-byte SQLite3 WAL header representation, computing Checksum0/Checksum1.
func (h *WALHeader) MarshalBinary() ([WALHeaderSize]byte, error) {
	var out [WALHeaderSize]byte
	if h.Magic != WALMagicLE && h.Magic != WALMagicBE {
		return out, fmt.Errorf("%w: invalid magic 0x%08x", ErrCorruptWAL, h.Magic)
	}
	if h.FormatVersion == 0 {
		h.FormatVersion = WALFormatVersion
	}
	if h.FormatVersion != WALFormatVersion {
		return out, fmt.Errorf("%w: unsupported format version %d", ErrCorruptWAL, h.FormatVersion)
	}
	if h.PageSize < 512 || h.PageSize > 65536 || (h.PageSize&(h.PageSize-1)) != 0 {
		return out, fmt.Errorf("%w: invalid page size %d", ErrCorruptWAL, h.PageSize)
	}
	binary.BigEndian.PutUint32(out[0:4], h.Magic)
	binary.BigEndian.PutUint32(out[4:8], h.FormatVersion)
	binary.BigEndian.PutUint32(out[8:12], h.PageSize)
	binary.BigEndian.PutUint32(out[12:16], h.CheckpointSeq)
	binary.BigEndian.PutUint32(out[16:20], h.Salt1)
	binary.BigEndian.PutUint32(out[20:24], h.Salt2)

	s0, s1 := WALChecksumBytes(h.Magic == WALMagicBE, out[0:24], 0, 0)
	h.Checksum0 = s0
	h.Checksum1 = s1
	binary.BigEndian.PutUint32(out[24:28], s0)
	binary.BigEndian.PutUint32(out[28:32], s1)
	return out, nil
}

// ParseWALHeader decodes and validates a 32-byte SQLite3 WAL header.
func ParseWALHeader(b []byte) (WALHeader, error) {
	if len(b) < WALHeaderSize {
		return WALHeader{}, fmt.Errorf("%w: header truncated (%d bytes)", ErrCorruptWAL, len(b))
	}
	magic := binary.BigEndian.Uint32(b[0:4])
	if magic != WALMagicLE && magic != WALMagicBE {
		return WALHeader{}, fmt.Errorf("%w: bad magic 0x%08x", ErrCorruptWAL, magic)
	}
	ver := binary.BigEndian.Uint32(b[4:8])
	if ver != WALFormatVersion {
		return WALHeader{}, fmt.Errorf("%w: unsupported WAL version %d", ErrCorruptWAL, ver)
	}
	ps := binary.BigEndian.Uint32(b[8:12])
	if ps < 512 || ps > 65536 || (ps&(ps-1)) != 0 {
		return WALHeader{}, fmt.Errorf("%w: invalid WAL page size %d", ErrCorruptWAL, ps)
	}
	h := WALHeader{
		Magic:         magic,
		FormatVersion: ver,
		PageSize:      ps,
		CheckpointSeq: binary.BigEndian.Uint32(b[12:16]),
		Salt1:         binary.BigEndian.Uint32(b[16:20]),
		Salt2:         binary.BigEndian.Uint32(b[20:24]),
		Checksum0:     binary.BigEndian.Uint32(b[24:28]),
		Checksum1:     binary.BigEndian.Uint32(b[28:32]),
	}
	want0, want1 := WALChecksumBytes(magic == WALMagicBE, b[0:24], 0, 0)
	if h.Checksum0 != want0 || h.Checksum1 != want1 {
		return WALHeader{}, fmt.Errorf("%w: WAL header checksum mismatch", ErrCorruptWAL)
	}
	return h, nil
}

// EncodeWALFrame encodes a 24-byte WAL frame header + page payload, chaining checksums from (prevS0, prevS1).
func EncodeWALFrame(walHdr WALHeader, prevS0, prevS1 uint32, pageNo, dbSizeAfterCommit uint32, pageData []byte) ([]byte, uint32, uint32, error) {
	if uint32(len(pageData)) != walHdr.PageSize {
		return nil, 0, 0, fmt.Errorf("%w: frame page length %d != %d", ErrCorruptWAL, len(pageData), walHdr.PageSize)
	}
	if pageNo == 0 {
		return nil, 0, 0, fmt.Errorf("%w: frame page number 0", ErrCorruptWAL)
	}
	out := make([]byte, WALFrameHeaderSize+len(pageData))
	binary.BigEndian.PutUint32(out[0:4], pageNo)
	binary.BigEndian.PutUint32(out[4:8], dbSizeAfterCommit)
	binary.BigEndian.PutUint32(out[8:12], walHdr.Salt1)
	binary.BigEndian.PutUint32(out[12:16], walHdr.Salt2)

	be := walHdr.Magic == WALMagicBE
	s0, s1 := WALChecksumBytes(be, out[0:8], prevS0, prevS1)
	s0, s1 = WALChecksumBytes(be, pageData, s0, s1)
	binary.BigEndian.PutUint32(out[16:20], s0)
	binary.BigEndian.PutUint32(out[20:24], s1)
	copy(out[WALFrameHeaderSize:], pageData)
	return out, s0, s1, nil
}

// ParseWALFrameHeader decodes a 24-byte WAL frame header without validating cumulative page checksums.
func ParseWALFrameHeader(b []byte) (WALFrameHeader, error) {
	if len(b) < WALFrameHeaderSize {
		return WALFrameHeader{}, fmt.Errorf("%w: frame header truncated (%d bytes)", ErrCorruptWAL, len(b))
	}
	return WALFrameHeader{
		PageNumber:        binary.BigEndian.Uint32(b[0:4]),
		DBSizeAfterCommit: binary.BigEndian.Uint32(b[4:8]),
		Salt1:             binary.BigEndian.Uint32(b[8:12]),
		Salt2:             binary.BigEndian.Uint32(b[12:16]),
		Checksum0:         binary.BigEndian.Uint32(b[16:20]),
		Checksum1:         binary.BigEndian.Uint32(b[20:24]),
	}, nil
}

// DecodeWALFrame decodes and verifies a full WAL frame (24-byte header + page payload) against walHdr and (prevS0, prevS1).
func DecodeWALFrame(walHdr WALHeader, prevS0, prevS1 uint32, rawFrame []byte) (WALFrameHeader, []byte, error) {
	wantLen := WALFrameHeaderSize + int(walHdr.PageSize)
	if len(rawFrame) < wantLen {
		return WALFrameHeader{}, nil, fmt.Errorf("%w: truncated frame (%d < %d)", ErrCorruptWAL, len(rawFrame), wantLen)
	}
	fh, err := ParseWALFrameHeader(rawFrame[:WALFrameHeaderSize])
	if err != nil {
		return WALFrameHeader{}, nil, err
	}
	if fh.PageNumber == 0 {
		return WALFrameHeader{}, nil, fmt.Errorf("%w: invalid page number 0", ErrCorruptWAL)
	}
	if fh.Salt1 != walHdr.Salt1 || fh.Salt2 != walHdr.Salt2 {
		return WALFrameHeader{}, nil, fmt.Errorf("%w: frame salt mismatch", ErrCorruptWAL)
	}
	page := rawFrame[WALFrameHeaderSize:wantLen]
	be := walHdr.Magic == WALMagicBE
	s0, s1 := WALChecksumBytes(be, rawFrame[0:8], prevS0, prevS1)
	s0, s1 = WALChecksumBytes(be, page, s0, s1)
	if s0 != fh.Checksum0 || s1 != fh.Checksum1 {
		return WALFrameHeader{}, nil, fmt.Errorf("%w: frame checksum mismatch", ErrCorruptWAL)
	}
	cp := make([]byte, len(page))
	copy(cp, page)
	return fh, cp, nil
}

func randomSalt() uint32 {
	var b [4]byte
	_, _ = rand.Read(b[:])
	v := binary.BigEndian.Uint32(b[:])
	if v == 0 {
		return 0x9e3779b9
	}
	return v
}

func walFrameFileOffset(frameNo uint32, pageSize uint32) int64 {
	return int64(WALHeaderSize) + int64(frameNo-1)*int64(WALFrameHeaderSize+pageSize)
}

func walFrameFileOffsetWithCipher(frameNo uint32, pageSize uint32, c *pageCipher) int64 {
	if c != nil {
		return int64(WALHeaderSize) + int64(frameNo-1)*int64(WALFrameHeaderSize+pageSize+CipherWALPayloadOverhead)
	}
	return walFrameFileOffset(frameNo, pageSize)
}

// basePageStore is a concurrency-safe cache of committed pages residing in the main .sqlite file.
type basePageStore struct {
	mu    sync.RWMutex
	pages map[uint32][]byte
}

func newBasePageStore() *basePageStore {
	return &basePageStore{pages: make(map[uint32][]byte)}
}

func (s *basePageStore) get(pgno uint32) ([]byte, bool) {
	s.mu.RLock()
	b, ok := s.pages[pgno]
	s.mu.RUnlock()
	return b, ok
}

func (s *basePageStore) put(pgno uint32, data []byte) {
	cp := make([]byte, len(data))
	copy(cp, data)
	s.mu.Lock()
	s.pages[pgno] = cp
	s.mu.Unlock()
}

func (s *basePageStore) applyBatch(updated map[uint32][]byte, newPageCount uint32) {
	s.mu.Lock()
	for pgno, data := range updated {
		cp := make([]byte, len(data))
		copy(cp, data)
		s.pages[pgno] = cp
	}
	for pgno := range s.pages {
		if pgno > newPageCount {
			delete(s.pages, pgno)
		}
	}
	s.mu.Unlock()
}

func (s *basePageStore) clear() {
	s.mu.Lock()
	s.pages = make(map[uint32][]byte)
	s.mu.Unlock()
}

// sharedWALRegistry coordinates in-process WAL managers opening the same database path.
var sharedWALRegistry = struct {
	mu    sync.Mutex
	items map[string]*walManager
}{
	items: make(map[string]*walManager),
}

// walManager coordinates <dbPath>-wal binary I/O, the in-memory WAL frame index,
// non-blocking concurrent snapshot reader pins, single-writer frame appends, and checkpointing.
type walManager struct {
	dbPath    string
	walPath   string
	baseStore *basePageStore
	cipher    *pageCipher

	writeMu sync.Mutex // serializes WAL writers and checkpoints

	mu                 sync.RWMutex
	refCount           int
	readOnly           bool
	file               *os.File
	hasHeader          bool
	hdr                WALHeader
	pageFrames         map[uint32][]uint32 // pageNo -> sorted frame numbers (1-based)
	framePageNos       []uint32            // index f-1 -> pageNo for frames 1..stagedMaxFrame
	maxCommittedFrame  uint32              // durable watermark visible to snapshot readers
	stagedMaxFrame     uint32              // latest written watermark visible to serialized writers
	checkpointedFrame  uint32
	uncommittedFrames  uint32
	committedCksum0    uint32
	committedCksum1    uint32
	stagedCksum0       uint32
	stagedCksum1       uint32
	writeCksum0        uint32
	writeCksum1        uint32
	committedDBPages   uint32
	committedDBHeader  Header
	stagedDBPages      uint32
	stagedDBHeader     Header
	mainFilePages      uint32
	lastScannedFileLen int64

	nextPinID uint64
	pins      map[uint64]uint32 // pinID -> pinned maxCommittedFrame watermark

	// Group-commit sync pipeline (strict lock order: writeMu / syncFileMu -> mu -> syncMu).
	syncFileMu         sync.Mutex
	syncMu             sync.Mutex
	syncPending        []*walSyncWaiter
	syncRunning        bool
	syncIdleCond       *sync.Cond
	stagedCommits      []walStagedCommitMeta
	stagedWriteQueue   []walQueuedWrite
	stagedPageCache    map[uint32][]byte
	gcTotalCommits     atomic.Uint64
	gcTotalSyncBatches atomic.Uint64
	gcMaxBatchSize     atomic.Uint64
}

type walQueuedWrite struct {
	offset     int64
	buf        *[]byte
	startFrame uint32
	endFrame   uint32
	truncateTo int64
}

type walStagedCommitMeta struct {
	endFrame uint32
	cksum0   uint32
	cksum1   uint32
	dbPages  uint32
	dbHeader Header
}

type walSyncWaiter struct {
	targetFrame uint32
	done        chan error
}

var sqliteWALBatchPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, 16*1024)
		return &b
	},
}

func getSQLiteWALBatchBuf(minCap int) *[]byte {
	bp := sqliteWALBatchPool.Get().(*[]byte)
	if cap(*bp) < minCap {
		b := make([]byte, 0, minCap)
		*bp = b
	} else {
		*bp = (*bp)[:0]
	}
	return bp
}

func putSQLiteWALBatchBuf(bp *[]byte) {
	if bp == nil || cap(*bp) > 8*1024*1024 {
		return
	}
	*bp = (*bp)[:0]
	sqliteWALBatchPool.Put(bp)
}

// WALGroupCommitStats reports WAL group-sync batching statistics for an Engine.
type WALGroupCommitStats struct {
	TotalCommits     uint64
	TotalSyncBatches uint64
	MaxBatchSize     uint64
}

func canonicalDBKey(dbPath string) string {
	abs, err := filepath.Abs(dbPath)
	if err != nil {
		return filepath.Clean(dbPath)
	}
	return filepath.Clean(abs)
}

func acquireSharedWAL(dbPath string, readOnly bool, baseHdr Header, mainFilePages uint32) (*walManager, error) {
	return acquireSharedWALWithCipher(dbPath, readOnly, baseHdr, mainFilePages, nil)
}

func acquireSharedWALWithCipher(dbPath string, readOnly bool, baseHdr Header, mainFilePages uint32, c *pageCipher) (*walManager, error) {
	key := canonicalDBKey(dbPath)
	sharedWALRegistry.mu.Lock()
	defer sharedWALRegistry.mu.Unlock()

	if existing, ok := sharedWALRegistry.items[key]; ok {
		existing.mu.Lock()
		if !samePageCipherKey(existing.cipher, c) {
			existing.mu.Unlock()
			return nil, ErrInvalidCipherKey
		}
		// Upgrade file handle from read-only to read-write if a writable Engine opens after a read-only handle.
		if existing.readOnly && !readOnly {
			f, err := os.OpenFile(existing.walPath, os.O_RDWR|os.O_CREATE, 0o644)
			if err != nil {
				existing.mu.Unlock()
				return nil, err
			}
			if existing.file != nil {
				_ = existing.file.Close()
			}
			existing.file = f
			existing.readOnly = false
		}
		existing.refCount++
		existing.mu.Unlock()
		return existing, nil
	}

	w := &walManager{
		dbPath:            dbPath,
		walPath:           dbPath + "-wal",
		baseStore:         newBasePageStore(),
		cipher:            c,
		refCount:          1,
		readOnly:          readOnly,
		pageFrames:        make(map[uint32][]uint32),
		committedDBPages:  mainFilePages,
		committedDBHeader: baseHdr,
		stagedDBPages:     mainFilePages,
		stagedDBHeader:    baseHdr,
		mainFilePages:     mainFilePages,
		pins:              make(map[uint64]uint32),
	}
	if err := w.openAndRecoverLocked(readOnly, baseHdr, mainFilePages); err != nil {
		if w.file != nil {
			_ = w.file.Close()
		}
		return nil, err
	}
	sharedWALRegistry.items[key] = w
	return w, nil
}

func (w *walManager) release() error {
	w.waitGroupSyncIdle()
	key := canonicalDBKey(w.dbPath)
	sharedWALRegistry.mu.Lock()
	defer sharedWALRegistry.mu.Unlock()

	w.mu.Lock()
	w.refCount--
	if w.refCount > 0 {
		w.mu.Unlock()
		return nil
	}
	var err error
	if w.file != nil {
		err = w.file.Close()
		w.file = nil
	}
	w.mu.Unlock()
	delete(sharedWALRegistry.items, key)
	return err
}

func (w *walManager) closeAndRemoveFiles() error {
	w.waitGroupSyncIdle()
	key := canonicalDBKey(w.dbPath)
	sharedWALRegistry.mu.Lock()
	defer sharedWALRegistry.mu.Unlock()

	w.mu.Lock()
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	w.hasHeader = false
	w.pageFrames = make(map[uint32][]uint32)
	w.framePageNos = nil
	w.maxCommittedFrame = 0
	w.checkpointedFrame = 0
	w.uncommittedFrames = 0
	w.mu.Unlock()

	delete(sharedWALRegistry.items, key)
	_ = os.Remove(w.dbPath + "-shm")
	if err := os.Remove(w.walPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// openAndRecoverLocked scans <dbPath>-wal if it exists, validating header magic, salts,
// and cumulative checksums, and indexing only up to the last valid frame with DBSizeAfterCommit > 0.
// Torn, uncommitted, salt-mismatched, or corrupted tail bytes are ignored.
func (w *walManager) openAndRecoverLocked(readOnly bool, baseHdr Header, mainFilePages uint32) error {
	if readOnly {
		f, err := os.Open(w.walPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		w.file = f
	} else {
		f, err := os.OpenFile(w.walPath, os.O_RDWR|os.O_CREATE, 0o644)
		if err != nil {
			return err
		}
		w.file = f
	}

	return w.scanDiskWALLocked(baseHdr, mainFilePages)
}

func (w *walManager) scanDiskWALLocked(baseHdr Header, mainFilePages uint32) error {
	if w.cipher != nil {
		return w.scanEncryptedDiskWALLocked(baseHdr, mainFilePages)
	}
	w.pageFrames = make(map[uint32][]uint32)
	w.framePageNos = nil
	w.maxCommittedFrame = 0
	w.stagedMaxFrame = 0
	w.checkpointedFrame = 0
	w.uncommittedFrames = 0
	w.committedDBPages = mainFilePages
	w.committedDBHeader = baseHdr
	w.stagedDBPages = mainFilePages
	w.stagedDBHeader = baseHdr
	w.mainFilePages = mainFilePages
	w.stagedCommits = nil

	if w.file == nil {
		return nil
	}
	st, err := w.file.Stat()
	if err != nil {
		return err
	}
	w.lastScannedFileLen = st.Size()
	if st.Size() < WALHeaderSize {
		w.hasHeader = false
		return nil
	}

	var hdrBuf [WALHeaderSize]byte
	if _, err := w.file.ReadAt(hdrBuf[:], 0); err != nil {
		w.hasHeader = false
		return nil
	}
	walHdr, err := ParseWALHeader(hdrBuf[:])
	if err != nil || walHdr.PageSize != baseHdr.PageSize {
		// Corrupted or mismatched WAL header before any valid transaction: ignore safely.
		w.hasHeader = false
		return nil
	}

	w.hasHeader = true
	w.hdr = walHdr
	w.committedCksum0 = walHdr.Checksum0
	w.committedCksum1 = walHdr.Checksum1
	w.stagedCksum0 = walHdr.Checksum0
	w.stagedCksum1 = walHdr.Checksum1
	w.writeCksum0 = walHdr.Checksum0
	w.writeCksum1 = walHdr.Checksum1

	frameSize := WALFrameHeaderSize + int(walHdr.PageSize)
	rawFrame := make([]byte, frameSize)

	type stagedFrame struct {
		frameNo uint32
		pageNo  uint32
		page1   []byte // only populated when pageNo == 1
	}
	var staged []stagedFrame
	var latestPage1 []byte

	curS0, curS1 := walHdr.Checksum0, walHdr.Checksum1
	off := int64(WALHeaderSize)
	for frameNo := uint32(1); off+int64(frameSize) <= st.Size(); frameNo++ {
		if _, err := io.ReadFull(io.NewSectionReader(w.file, off, int64(frameSize)), rawFrame); err != nil {
			break
		}
		fh, pageBytes, err := DecodeWALFrame(walHdr, curS0, curS1, rawFrame)
		if err != nil {
			// Salt mismatch (leftover frame from prior generation) or checksum failure (corrupt tail): stop replay.
			break
		}
		curS0, curS1 = fh.Checksum0, fh.Checksum1
		sf := stagedFrame{frameNo: frameNo, pageNo: fh.PageNumber}
		if fh.PageNumber == 1 {
			sf.page1 = pageBytes
		}
		staged = append(staged, sf)

		if fh.DBSizeAfterCommit > 0 {
			for _, s := range staged {
				w.pageFrames[s.pageNo] = append(w.pageFrames[s.pageNo], s.frameNo)
				w.framePageNos = append(w.framePageNos, s.pageNo)
				if s.pageNo == 1 && s.page1 != nil {
					latestPage1 = s.page1
				}
			}
			staged = staged[:0]
			w.maxCommittedFrame = frameNo
			w.stagedMaxFrame = frameNo
			w.committedDBPages = fh.DBSizeAfterCommit
			w.stagedDBPages = fh.DBSizeAfterCommit
			w.committedCksum0 = curS0
			w.committedCksum1 = curS1
			w.stagedCksum0 = curS0
			w.stagedCksum1 = curS1
			w.writeCksum0 = curS0
			w.writeCksum1 = curS1
		}
		off += int64(frameSize)
	}

	// Count trailing valid-but-uncommitted frames solely for diagnostic inspection;
	// writers overwrite any uncommitted tail starting at maxCommittedFrame+1.
	w.uncommittedFrames = uint32(len(staged))

	if latestPage1 != nil {
		if parsedHdr, err := ParseHeader(latestPage1); err == nil {
			parsedHdr.DatabaseSizePages = w.committedDBPages
			w.committedDBHeader = parsedHdr
		}
	} else if w.maxCommittedFrame > 0 {
		w.committedDBHeader.DatabaseSizePages = w.committedDBPages
	}
	w.stagedDBHeader = w.committedDBHeader
	return nil
}

// ensureHeaderInitialized writes a fresh 32-byte WAL header if the WAL file does not yet have one.
func (w *walManager) ensureHeaderInitialized(pageSize uint32) error {
	w.mu.Lock()
	if w.hasHeader && w.hdr.PageSize == pageSize {
		w.mu.Unlock()
		return nil
	}
	if w.readOnly || w.file == nil {
		w.mu.Unlock()
		return errors.New("sqlite: cannot initialize WAL header on read-only database")
	}
	hdr := WALHeader{
		Magic:         WALMagicLE,
		FormatVersion: WALFormatVersion,
		PageSize:      pageSize,
		CheckpointSeq: 0,
		Salt1:         randomSalt(),
		Salt2:         randomSalt(),
	}
	raw, err := hdr.MarshalBinary()
	if err != nil {
		w.mu.Unlock()
		return err
	}
	if _, err := w.file.WriteAt(raw[:], 0); err != nil {
		w.mu.Unlock()
		return err
	}
	if err := w.file.Sync(); err != nil {
		w.mu.Unlock()
		return err
	}
	w.hdr = hdr
	w.hasHeader = true
	w.committedCksum0 = hdr.Checksum0
	w.committedCksum1 = hdr.Checksum1
	w.stagedCksum0 = hdr.Checksum0
	w.stagedCksum1 = hdr.Checksum1
	w.writeCksum0 = hdr.Checksum0
	w.writeCksum1 = hdr.Checksum1
	w.lastScannedFileLen = WALHeaderSize
	w.mu.Unlock()
	return nil
}

func (w *walManager) currentStagedState() (maxFrame uint32, totalFrames uint32, ckptSeq uint32, dbPages uint32, hdr Header) {
	w.mu.RLock()
	maxFrame = w.stagedMaxFrame
	totalFrames = w.stagedMaxFrame + w.uncommittedFrames
	ckptSeq = w.hdr.CheckpointSeq
	dbPages = w.stagedDBPages
	hdr = w.stagedDBHeader
	w.mu.RUnlock()
	return
}

// acquirePin registers a non-blocking read snapshot watermark and returns (pinID, maxFrame, dbPages, dbHeader).
func (w *walManager) acquirePin() (uint64, uint32, uint32, Header) {
	w.mu.Lock()
	w.nextPinID++
	id := w.nextPinID
	maxF := w.maxCommittedFrame
	pages := w.committedDBPages
	hdr := w.committedDBHeader
	w.pins[id] = maxF
	w.mu.Unlock()
	return id, maxF, pages, hdr
}

func (w *walManager) releasePin(pinID uint64) {
	if pinID == 0 {
		return
	}
	w.mu.Lock()
	delete(w.pins, pinID)
	w.mu.Unlock()
}

func (w *walManager) currentCommittedState() (maxFrame uint32, totalFrames uint32, ckptSeq uint32, dbPages uint32, hdr Header) {
	w.mu.RLock()
	maxFrame = w.maxCommittedFrame
	totalFrames = w.maxCommittedFrame + w.uncommittedFrames
	ckptSeq = w.hdr.CheckpointSeq
	dbPages = w.committedDBPages
	hdr = w.committedDBHeader
	w.mu.RUnlock()
	return
}

// lookupPage reads pgno from the latest committed WAL frame <= maxFrame, returning (page, true, nil) if found.
func (w *walManager) lookupPage(pgno uint32, maxFrame uint32) ([]byte, bool, error) {
	if maxFrame == 0 {
		return nil, false, nil
	}
	w.mu.RLock()
	frames := w.pageFrames[pgno]
	if len(frames) == 0 {
		w.mu.RUnlock()
		return nil, false, nil
	}
	// Binary search for largest frame <= maxFrame.
	idx := sort.Search(len(frames), func(i int) bool {
		return frames[i] > maxFrame
	})
	if idx == 0 {
		w.mu.RUnlock()
		return nil, false, nil
	}
	targetFrame := frames[idx-1]
	if cachedPage, ok := w.stagedPageCache[targetFrame]; ok {
		w.mu.RUnlock()
		return cachedPage, true, nil
	}
	ps := w.hdr.PageSize
	f := w.file
	c := w.cipher
	w.mu.RUnlock()

	if f == nil {
		return nil, false, errors.New("sqlite: wal file is closed")
	}
	if c != nil {
		encBuf := make([]byte, ps+CipherWALPayloadOverhead)
		off := walFrameFileOffsetWithCipher(targetFrame, ps, c) + WALFrameHeaderSize
		if _, err := f.ReadAt(encBuf, off); err != nil {
			return nil, false, err
		}
		plain, err := c.decryptWALPage(targetFrame, pgno, encBuf)
		if err != nil {
			return nil, false, err
		}
		return plain, true, nil
	}
	buf := make([]byte, ps)
	off := walFrameFileOffset(targetFrame, ps) + WALFrameHeaderSize
	if _, err := f.ReadAt(buf, off); err != nil {
		return nil, false, err
	}
	return buf, true, nil
}

// maybeRestartBeforeWrite resets the WAL write cursor to frame 1 when all prior frames have been
// checkpointed and no active reader pins any frame. Caller must hold w.writeMu.
func (w *walManager) maybeRestartBeforeWrite() error {
	w.mu.RLock()
	shouldRestart := w.hasHeader && w.stagedMaxFrame > 0 && w.checkpointedFrame >= w.stagedMaxFrame && len(w.pins) == 0
	w.mu.RUnlock()
	if !shouldRestart {
		return nil
	}
	w.waitGroupSyncIdle()
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.hasHeader || w.stagedMaxFrame == 0 || w.checkpointedFrame < w.stagedMaxFrame || len(w.pins) > 0 {
		return nil
	}
	return w.resetHeaderLocked(false)
}

func (w *walManager) syncAfterExternalPageApply(newHdr Header, newPages uint32) error {
	w.waitGroupSyncIdle()
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.resetHeaderLocked(true); err != nil {
		return err
	}
	w.mainFilePages = newPages
	w.committedDBPages = newPages
	w.committedDBHeader = newHdr
	w.stagedDBPages = newPages
	w.stagedDBHeader = newHdr
	if w.baseStore != nil {
		w.baseStore.clear()
	}
	return nil
}

func (w *walManager) resetHeaderLocked(truncateZero bool) error {
	if truncateZero {
		if err := w.file.Truncate(0); err != nil {
			return err
		}
		if err := w.file.Sync(); err != nil {
			return err
		}
		w.hdr.CheckpointSeq++
		w.hdr.Salt1++
		w.hdr.Salt2 = randomSalt()
		w.hasHeader = false
		w.pageFrames = make(map[uint32][]uint32)
		w.framePageNos = nil
		w.maxCommittedFrame = 0
		w.stagedMaxFrame = 0
		w.checkpointedFrame = 0
		w.uncommittedFrames = 0
		w.stagedCommits = nil
		w.stagedWriteQueue = nil
		w.stagedPageCache = nil
		w.lastScannedFileLen = 0
		return nil
	}

	w.hdr.CheckpointSeq++
	w.hdr.Salt1++
	if w.hdr.Salt1 == 0 {
		w.hdr.Salt1 = 1
	}
	w.hdr.Salt2 = randomSalt()
	raw, err := w.hdr.MarshalBinary()
	if err != nil {
		return err
	}
	if _, err := w.file.WriteAt(raw[:], 0); err != nil {
		return err
	}
	if err := w.file.Sync(); err != nil {
		return err
	}
	w.pageFrames = make(map[uint32][]uint32)
	w.framePageNos = nil
	w.maxCommittedFrame = 0
	w.stagedMaxFrame = 0
	w.checkpointedFrame = 0
	w.uncommittedFrames = 0
	w.stagedCommits = nil
	w.stagedWriteQueue = nil
	w.stagedPageCache = nil
	w.committedCksum0 = w.hdr.Checksum0
	w.committedCksum1 = w.hdr.Checksum1
	w.stagedCksum0 = w.hdr.Checksum0
	w.stagedCksum1 = w.hdr.Checksum1
	w.writeCksum0 = w.hdr.Checksum0
	w.writeCksum1 = w.hdr.Checksum1
	return nil
}

// appendUncommittedFrames appends intermediate uncommitted frames (DBSizeAfterCommit == 0) beyond stagedMaxFrame
// without advancing maxCommittedFrame or blocking concurrent snapshot readers. Caller must hold w.writeMu.
func (w *walManager) appendUncommittedFrames(pages map[uint32][]byte, pageSize uint32) error {
	if len(pages) == 0 {
		return nil
	}
	if err := w.ensureHeaderInitialized(pageSize); err != nil {
		return err
	}
	if err := w.maybeRestartBeforeWrite(); err != nil {
		return err
	}

	var pgnos []uint32
	for pgno := range pages {
		pgnos = append(pgnos, pgno)
	}
	sort.Slice(pgnos, func(i, j int) bool { return pgnos[i] < pgnos[j] })

	w.mu.RLock()
	walHdr := w.hdr
	startFrame := w.stagedMaxFrame + w.uncommittedFrames + 1
	s0, s1 := w.writeCksum0, w.writeCksum1
	f := w.file
	c := w.cipher
	w.mu.RUnlock()

	for i, pgno := range pgnos {
		fno := startFrame + uint32(i)
		var (
			frameBytes []byte
			ns0, ns1   uint32
			err        error
		)
		if c != nil {
			frameBytes, ns0, ns1, err = encodeEncryptedWALFrame(c, walHdr, s0, s1, fno, pgno, 0, pages[pgno])
		} else {
			frameBytes, ns0, ns1, err = EncodeWALFrame(walHdr, s0, s1, pgno, 0, pages[pgno])
		}
		if err != nil {
			return err
		}
		off := walFrameFileOffsetWithCipher(fno, walHdr.PageSize, c)
		if _, err := f.WriteAt(frameBytes, off); err != nil {
			return err
		}
		s0, s1 = ns0, ns1
	}

	w.mu.Lock()
	w.uncommittedFrames += uint32(len(pgnos))
	w.writeCksum0 = s0
	w.writeCksum1 = s1
	w.mu.Unlock()
	return nil
}

// rollbackUncommitted discards any uncommitted frames written beyond stagedMaxFrame.
func (w *walManager) rollbackUncommitted() {
	w.mu.Lock()
	w.uncommittedFrames = 0
	w.writeCksum0 = w.stagedCksum0
	w.writeCksum1 = w.stagedCksum1
	w.mu.Unlock()
}

// commitTransaction writes all dirty transaction pages as WAL frames and fsyncs synchronously.
// Caller must hold w.writeMu.
func (w *walManager) commitTransaction(
	dirty map[uint32][]byte,
	newHeader Header,
	newPageCount uint32,
	crashHook func(walFile *os.File) error,
) error {
	targetFrame, err := w.commitTransactionStaged(dirty, newHeader, newPageCount, crashHook)
	if err != nil || targetFrame == 0 {
		return err
	}
	return w.waitForDurableSync(targetFrame)
}

// commitTransactionStaged encodes and writes all dirty transaction pages into <db>-wal in one
// coalesced WriteAt syscall (when crashHook == nil) and advances stagedMaxFrame without blocking
// on fsync. Callers must call waitForDurableSync(targetFrame) after releasing w.writeMu to
// participate in WAL group commit. Caller must hold w.writeMu.
func (w *walManager) commitTransactionStaged(
	dirty map[uint32][]byte,
	newHeader Header,
	newPageCount uint32,
	crashHook func(walFile *os.File) error,
) (uint32, error) {
	if err := w.ensureHeaderInitialized(newHeader.PageSize); err != nil {
		return 0, err
	}
	if err := w.maybeRestartBeforeWrite(); err != nil {
		return 0, err
	}

	pgnos := make([]uint32, 0, len(dirty))
	for pgno := range dirty {
		if pgno >= 1 && pgno <= newPageCount {
			pgnos = append(pgnos, pgno)
		}
	}
	sort.Slice(pgnos, func(i, j int) bool { return pgnos[i] < pgnos[j] })
	if len(pgnos) == 0 {
		return 0, nil
	}

	w.mu.RLock()
	walHdr := w.hdr
	baseFrame := w.stagedMaxFrame
	prevUncommitted := w.uncommittedFrames
	s0, s1 := w.stagedCksum0, w.stagedCksum1
	f := w.file
	c := w.cipher
	w.mu.RUnlock()

	frameSize := WALFrameHeaderSize + int(walHdr.PageSize)
	if c != nil {
		frameSize += CipherWALPayloadOverhead
	}
	commitFrameNo := baseFrame + uint32(len(pgnos))
	var finalS0, finalS1 uint32

	if crashHook == nil {
		batchPtr := getSQLiteWALBatchBuf(len(pgnos) * frameSize)
		batch := *batchPtr
		for i, pgno := range pgnos {
			fno := baseFrame + uint32(i) + 1
			dbSz := uint32(0)
			if i == len(pgnos)-1 {
				dbSz = newPageCount
			}
			var (
				fb       []byte
				ns0, ns1 uint32
				err      error
			)
			if c != nil {
				fb, ns0, ns1, err = encodeEncryptedWALFrame(c, walHdr, s0, s1, fno, pgno, dbSz, dirty[pgno])
			} else {
				fb, ns0, ns1, err = EncodeWALFrame(walHdr, s0, s1, pgno, dbSz, dirty[pgno])
			}
			if err != nil {
				*batchPtr = batch
				putSQLiteWALBatchBuf(batchPtr)
				return 0, err
			}
			batch = append(batch, fb...)
			s0, s1 = ns0, ns1
		}
		*batchPtr = batch
		finalS0, finalS1 = s0, s1

		writeOff := walFrameFileOffsetWithCipher(baseFrame+1, walHdr.PageSize, c)
		var truncTo int64
		if prevUncommitted > uint32(len(pgnos)) {
			truncTo = walFrameFileOffsetWithCipher(commitFrameNo+1, walHdr.PageSize, c)
		}

		// Enqueue encoded frames without blocking w.writeMu / writeSem on APFS vnode I/O.
		w.mu.Lock()
		if w.stagedPageCache == nil {
			w.stagedPageCache = make(map[uint32][]byte, len(pgnos)*4)
		}
		for i, pgno := range pgnos {
			fno := baseFrame + uint32(i) + 1
			w.pageFrames[pgno] = append(w.pageFrames[pgno], fno)
			w.framePageNos = append(w.framePageNos, pgno)
			w.stagedPageCache[fno] = dirty[pgno]
		}
		w.stagedMaxFrame = commitFrameNo
		w.uncommittedFrames = 0
		w.stagedCksum0 = finalS0
		w.stagedCksum1 = finalS1
		w.writeCksum0 = finalS0
		w.writeCksum1 = finalS1
		w.stagedDBPages = newPageCount
		w.stagedDBHeader = newHeader
		w.lastScannedFileLen = walFrameFileOffsetWithCipher(commitFrameNo+1, walHdr.PageSize, c)
		w.stagedCommits = append(w.stagedCommits, walStagedCommitMeta{
			endFrame: commitFrameNo,
			cksum0:   finalS0,
			cksum1:   finalS1,
			dbPages:  newPageCount,
			dbHeader: newHeader,
		})
		w.stagedWriteQueue = append(w.stagedWriteQueue, walQueuedWrite{
			offset:     writeOff,
			buf:        batchPtr,
			startFrame: baseFrame + 1,
			endFrame:   commitFrameNo,
			truncateTo: truncTo,
		})
		w.mu.Unlock()
		w.gcTotalCommits.Add(1)
		return commitFrameNo, nil
	}

	// Synchronous crash-hook path: flush any prior queued writes first so disk order matches frameNo.
	w.waitGroupSyncIdle()
	// Write intermediate frames (0 .. len-2) first so crashHook observes uncommitted WAL tail.
	if len(pgnos) > 1 {
		batchPtr := getSQLiteWALBatchBuf((len(pgnos) - 1) * frameSize)
		batch := *batchPtr
		for i := 0; i < len(pgnos)-1; i++ {
			pgno := pgnos[i]
			fno := baseFrame + uint32(i) + 1
			var (
				fb       []byte
				ns0, ns1 uint32
				err      error
			)
			if c != nil {
				fb, ns0, ns1, err = encodeEncryptedWALFrame(c, walHdr, s0, s1, fno, pgno, 0, dirty[pgno])
			} else {
				fb, ns0, ns1, err = EncodeWALFrame(walHdr, s0, s1, pgno, 0, dirty[pgno])
			}
			if err != nil {
				*batchPtr = batch
				putSQLiteWALBatchBuf(batchPtr)
				return 0, err
			}
			batch = append(batch, fb...)
			s0, s1 = ns0, ns1
		}
		_, writeErr := f.WriteAt(batch, walFrameFileOffsetWithCipher(baseFrame+1, walHdr.PageSize, c))
		*batchPtr = batch
		putSQLiteWALBatchBuf(batchPtr)
		if writeErr != nil {
			return 0, writeErr
		}
	}

	if err := crashHook(f); err != nil {
		w.rollbackUncommitted()
		return 0, err
	}

	lastIdx := len(pgnos) - 1
	lastPgno := pgnos[lastIdx]
	var (
		commitFrameBytes []byte
		err              error
	)
	if c != nil {
		commitFrameBytes, finalS0, finalS1, err = encodeEncryptedWALFrame(c, walHdr, s0, s1, commitFrameNo, lastPgno, newPageCount, dirty[lastPgno])
	} else {
		commitFrameBytes, finalS0, finalS1, err = EncodeWALFrame(walHdr, s0, s1, lastPgno, newPageCount, dirty[lastPgno])
	}
	if err != nil {
		return 0, err
	}
	if _, err := f.WriteAt(commitFrameBytes, walFrameFileOffsetWithCipher(commitFrameNo, walHdr.PageSize, c)); err != nil {
		return 0, err
	}

	if prevUncommitted > uint32(len(pgnos)) {
		if err := f.Truncate(walFrameFileOffsetWithCipher(commitFrameNo+1, walHdr.PageSize, c)); err != nil {
			return 0, err
		}
	}

	// Publish staged state for pipelined writers; maxCommittedFrame advances after fsync completes.
	w.mu.Lock()
	for i, pgno := range pgnos {
		fno := baseFrame + uint32(i) + 1
		w.pageFrames[pgno] = append(w.pageFrames[pgno], fno)
		w.framePageNos = append(w.framePageNos, pgno)
	}
	w.stagedMaxFrame = commitFrameNo
	w.uncommittedFrames = 0
	w.stagedCksum0 = finalS0
	w.stagedCksum1 = finalS1
	w.writeCksum0 = finalS0
	w.writeCksum1 = finalS1
	w.stagedDBPages = newPageCount
	w.stagedDBHeader = newHeader
	w.lastScannedFileLen = walFrameFileOffsetWithCipher(commitFrameNo+1, walHdr.PageSize, c)
	w.stagedCommits = append(w.stagedCommits, walStagedCommitMeta{
		endFrame: commitFrameNo,
		cksum0:   finalS0,
		cksum1:   finalS1,
		dbPages:  newPageCount,
		dbHeader: newHeader,
	})
	w.mu.Unlock()
	w.gcTotalCommits.Add(1)
	return commitFrameNo, nil
}

func (w *walManager) waitGroupSyncIdle() {
	w.syncMu.Lock()
	for w.syncRunning || len(w.syncPending) > 0 {
		if w.syncIdleCond == nil {
			w.syncIdleCond = sync.NewCond(&w.syncMu)
		}
		w.syncIdleCond.Wait()
	}
	w.syncMu.Unlock()
}

// waitForDurableSync coalesces concurrent WAL commits into a single f.Sync() batch
// and advances maxCommittedFrame atomically once the WAL file is durable on disk.
func (w *walManager) waitForDurableSync(targetFrame uint32) error {
	if targetFrame == 0 {
		return nil
	}
	w.mu.RLock()
	alreadyDurable := w.maxCommittedFrame >= targetFrame
	w.mu.RUnlock()
	if alreadyDurable {
		return nil
	}

	waiter := &walSyncWaiter{
		targetFrame: targetFrame,
		done:        make(chan error, 1),
	}

	w.syncMu.Lock()
	if w.syncRunning {
		w.syncPending = append(w.syncPending, waiter)
		w.syncMu.Unlock()
		return <-waiter.done
	}
	w.syncPending = append(w.syncPending, waiter)
	w.syncRunning = true
	w.syncMu.Unlock()

	w.syncFileMu.Lock()
	for {
		w.syncMu.Lock()
		batch := w.syncPending
		w.syncPending = nil
		if len(batch) == 0 {
			w.syncRunning = false
			if w.syncIdleCond != nil {
				w.syncIdleCond.Broadcast()
			}
			w.syncMu.Unlock()
			break
		}
		w.syncMu.Unlock()

		w.mu.Lock()
		durableBefore := w.maxCommittedFrame
		stagedNow := w.stagedMaxFrame
		writes := w.stagedWriteQueue
		w.stagedWriteQueue = nil
		f := w.file
		w.mu.Unlock()

		var maxWaitFrame uint32
		for _, bw := range batch {
			if bw.targetFrame > maxWaitFrame {
				maxWaitFrame = bw.targetFrame
			}
		}

		var syncErr error
		if f != nil && (len(writes) > 0 || maxWaitFrame > durableBefore) {
			// Coalesce contiguous queued WAL buffers into minimal WriteAt syscalls before one shared Sync().
			if len(writes) > 0 {
				var coalescedPtr *[]byte
				var coalesced []byte
				runStartOff := int64(-1)
				var pendingTrunc int64
				flushRun := func() error {
					if len(coalesced) == 0 {
						return nil
					}
					_, wErr := f.WriteAt(coalesced, runStartOff)
					coalesced = coalesced[:0]
					runStartOff = -1
					return wErr
				}
				for _, qw := range writes {
					b := *qw.buf
					if len(b) == 0 {
						putSQLiteWALBatchBuf(qw.buf)
						continue
					}
					if runStartOff < 0 {
						if len(writes) == 1 {
							if _, wErr := f.WriteAt(b, qw.offset); wErr != nil {
								syncErr = wErr
							}
							putSQLiteWALBatchBuf(qw.buf)
							if qw.truncateTo > 0 {
								pendingTrunc = qw.truncateTo
							} else {
								pendingTrunc = 0
							}
							break
						}
						coalescedPtr = getSQLiteWALBatchBuf(len(b) * len(writes))
						coalesced = *coalescedPtr
						runStartOff = qw.offset
						coalesced = append(coalesced, b...)
					} else if qw.offset == runStartOff+int64(len(coalesced)) {
						coalesced = append(coalesced, b...)
					} else {
						if wErr := flushRun(); wErr != nil {
							syncErr = wErr
							putSQLiteWALBatchBuf(qw.buf)
							break
						}
						runStartOff = qw.offset
						coalesced = append(coalesced, b...)
					}
					if qw.truncateTo > 0 {
						pendingTrunc = qw.truncateTo
					} else {
						pendingTrunc = 0
					}
					putSQLiteWALBatchBuf(qw.buf)
				}
				if syncErr == nil && len(coalesced) > 0 {
					if wErr := flushRun(); wErr != nil {
						syncErr = wErr
					}
				}
				if coalescedPtr != nil {
					*coalescedPtr = coalesced
					putSQLiteWALBatchBuf(coalescedPtr)
				}
				if syncErr == nil && pendingTrunc > 0 {
					if tErr := f.Truncate(pendingTrunc); tErr != nil {
						syncErr = tErr
					}
				}
			}
			if syncErr == nil {
				syncErr = f.Sync()
			}
			if syncErr == nil {
				w.mu.Lock()
				var latestMeta *walStagedCommitMeta
				keepIdx := 0
				for i := range w.stagedCommits {
					m := &w.stagedCommits[i]
					if m.endFrame <= stagedNow {
						latestMeta = m
						keepIdx = i + 1
					} else {
						break
					}
				}
				if latestMeta != nil && latestMeta.endFrame > w.maxCommittedFrame {
					w.maxCommittedFrame = latestMeta.endFrame
					w.committedCksum0 = latestMeta.cksum0
					w.committedCksum1 = latestMeta.cksum1
					w.committedDBPages = latestMeta.dbPages
					w.committedDBHeader = latestMeta.dbHeader
				}
				if keepIdx > 0 {
					w.stagedCommits = append(w.stagedCommits[:0], w.stagedCommits[keepIdx:]...)
				}
				for _, qw := range writes {
					for fno := qw.startFrame; fno <= qw.endFrame; fno++ {
						delete(w.stagedPageCache, fno)
					}
				}
				w.mu.Unlock()

				w.gcTotalSyncBatches.Add(1)
				batchCommits := uint64(len(writes))
				if uint64(len(batch)) > batchCommits {
					batchCommits = uint64(len(batch))
				}
				for {
					prevMax := w.gcMaxBatchSize.Load()
					if batchCommits <= prevMax || w.gcMaxBatchSize.CompareAndSwap(prevMax, batchCommits) {
						break
					}
				}
			}
		}

		for _, bw := range batch {
			bw.done <- syncErr
		}
	}
	w.syncFileMu.Unlock()

	return <-waiter.done
}

func (w *walManager) groupCommitStats() WALGroupCommitStats {
	return WALGroupCommitStats{
		TotalCommits:     w.gcTotalCommits.Load(),
		TotalSyncBatches: w.gcTotalSyncBatches.Load(),
		MaxBatchSize:     w.gcMaxBatchSize.Load(),
	}
}

// checkpoint flushes committed WAL frames into dbFile with fsync while respecting active snapshot reader pins.
// Returns (busy, logFrames, checkpointedFrames, updatedMainHeader, updatedMainPages, err).
func (w *walManager) checkpoint(mode WALCheckpointMode, dbFile *os.File) (int, int, int, Header, uint32, error) {
	w.waitGroupSyncIdle()
	w.writeMu.Lock()
	defer w.writeMu.Unlock()

	w.mu.RLock()
	hasHdr := w.hasHeader
	maxFrame := w.maxCommittedFrame
	alreadyCkpt := w.checkpointedFrame
	ps := w.committedDBHeader.PageSize
	curHdr := w.committedDBHeader
	curPages := w.committedDBPages
	hasActivePins := len(w.pins) > 0
	safeMaxFrame := maxFrame
	for _, pinnedFrame := range w.pins {
		if pinnedFrame < safeMaxFrame {
			safeMaxFrame = pinnedFrame
		}
	}
	// Snapshot framePageNos up to safeMaxFrame so we can read frames without holding w.mu across disk I/O.
	var framePgnos []uint32
	if safeMaxFrame > alreadyCkpt && int(safeMaxFrame) <= len(w.framePageNos) {
		framePgnos = make([]uint32, safeMaxFrame)
		copy(framePgnos, w.framePageNos[:safeMaxFrame])
	}
	walFile := w.file
	c := w.cipher
	w.mu.RUnlock()

	if !hasHdr || maxFrame == 0 {
		if mode == WALCheckpointTruncate && !hasActivePins && walFile != nil {
			w.mu.Lock()
			_ = w.resetHeaderLocked(true)
			hdrOut := w.committedDBHeader
			pgOut := w.committedDBPages
			w.mu.Unlock()
			return 0, 0, 0, hdrOut, pgOut, nil
		}
		busy := 0
		if hasActivePins && (mode == WALCheckpointRestart || mode == WALCheckpointTruncate) {
			busy = 1
		}
		return busy, int(maxFrame), int(alreadyCkpt), curHdr, curPages, nil
	}

	// Determine latest frame <= safeMaxFrame for each page modified in (alreadyCkpt .. safeMaxFrame].
	latestFrameForPage := make(map[uint32]uint32)
	for fIdx := alreadyCkpt; fIdx < safeMaxFrame; fIdx++ {
		pgno := framePgnos[fIdx]
		latestFrameForPage[pgno] = fIdx + 1
	}

	writtenPages := make(map[uint32][]byte, len(latestFrameForPage))
	if len(latestFrameForPage) > 0 {
		var sortedPgnos []uint32
		for pgno := range latestFrameForPage {
			sortedPgnos = append(sortedPgnos, pgno)
		}
		sort.Slice(sortedPgnos, func(i, j int) bool { return sortedPgnos[i] < sortedPgnos[j] })

		for _, pgno := range sortedPgnos {
			fno := latestFrameForPage[pgno]
			if c != nil {
				encBuf := make([]byte, ps+CipherWALPayloadOverhead)
				off := walFrameFileOffsetWithCipher(fno, ps, c) + WALFrameHeaderSize
				if _, err := walFile.ReadAt(encBuf, off); err != nil {
					return 0, int(maxFrame), int(alreadyCkpt), curHdr, curPages, err
				}
				plain, err := c.decryptWALPage(fno, pgno, encBuf)
				if err != nil {
					return 0, int(maxFrame), int(alreadyCkpt), curHdr, curPages, err
				}
				writtenPages[pgno] = plain
			} else {
				buf := make([]byte, ps)
				off := walFrameFileOffset(fno, ps) + WALFrameHeaderSize
				if _, err := walFile.ReadAt(buf, off); err != nil {
					return 0, int(maxFrame), int(alreadyCkpt), curHdr, curPages, err
				}
				writtenPages[pgno] = buf
			}
		}

		// When checkpointing all the way to maxFrame with no pinned readers, bump FileChangeCounter
		// on Page 1 in the main database file so external SQLite readers observe the checkpoint update.
		if safeMaxFrame == maxFrame && !hasActivePins {
			var pg1 []byte
			if b, ok := writtenPages[1]; ok {
				pg1 = b
			} else if c != nil {
				var err error
				pg1, err = c.readEncryptedPage(dbFile, 1, int(ps), false)
				if err != nil {
					return 0, int(maxFrame), int(alreadyCkpt), curHdr, curPages, err
				}
			} else {
				pg1 = make([]byte, ps)
				if _, err := dbFile.ReadAt(pg1, 0); err != nil {
					return 0, int(maxFrame), int(alreadyCkpt), curHdr, curPages, err
				}
			}
			curHdr.FileChangeCounter++
			curHdr.DatabaseSizePages = curPages
			curHdr.VersionValidFor = curHdr.FileChangeCounter
			curHdr.SQLiteVersion = SQLiteVersionNumber
			if hb, err := curHdr.MarshalBinary(); err == nil {
				cp1 := make([]byte, ps)
				copy(cp1, pg1)
				copy(cp1[0:HeaderSize], hb[:])
				writtenPages[1] = cp1
			}
		}

		// Write checkpointed pages into the main .sqlite file and fsync.
		var writeOrder []uint32
		for pgno := range writtenPages {
			writeOrder = append(writeOrder, pgno)
		}
		sort.Slice(writeOrder, func(i, j int) bool { return writeOrder[i] < writeOrder[j] })

		for _, pgno := range writeOrder {
			if c != nil {
				if err := c.writeEncryptedPage(dbFile, pgno, writtenPages[pgno]); err != nil {
					return 0, int(maxFrame), int(alreadyCkpt), curHdr, curPages, err
				}
			} else {
				if _, err := dbFile.WriteAt(writtenPages[pgno], int64(pgno-1)*int64(ps)); err != nil {
					return 0, int(maxFrame), int(alreadyCkpt), curHdr, curPages, err
				}
			}
		}
		if safeMaxFrame == maxFrame {
			if st, err := dbFile.Stat(); err == nil {
				wantBytes := int64(curPages) * int64(ps)
				if c != nil {
					wantBytes = c.encryptedFileSize(curPages, ps)
				}
				if st.Size() > wantBytes {
					if err := dbFile.Truncate(wantBytes); err != nil {
						return 0, int(maxFrame), int(alreadyCkpt), curHdr, curPages, err
					}
				}
			}
		}
		if err := dbFile.Sync(); err != nil {
			return 0, int(maxFrame), int(alreadyCkpt), curHdr, curPages, err
		}
	}

	// Acquire w.mu to update checkpointed watermark, baseStore, and optionally reset/truncate -wal.
	w.mu.Lock()
	defer w.mu.Unlock()

	if safeMaxFrame > w.checkpointedFrame {
		w.checkpointedFrame = safeMaxFrame
	}
	if len(writtenPages) > 0 {
		targetPages := w.mainFilePages
		if safeMaxFrame == w.maxCommittedFrame {
			targetPages = curPages
			w.mainFilePages = curPages
			w.committedDBHeader = curHdr
		}
		w.baseStore.applyBatch(writtenPages, targetPages)
	}

	totalLog := int(w.maxCommittedFrame)
	totalCkpt := int(w.checkpointedFrame)
	canReset := w.checkpointedFrame == w.maxCommittedFrame && len(w.pins) == 0

	busy := 0
	if safeMaxFrame < w.maxCommittedFrame && mode != WALCheckpointPassive {
		busy = 1
	}

	switch mode {
	case WALCheckpointRestart:
		if canReset {
			if err := w.resetHeaderLocked(false); err != nil {
				return busy, totalLog, totalCkpt, w.committedDBHeader, w.committedDBPages, err
			}
		} else {
			busy = 1
		}
	case WALCheckpointTruncate:
		if canReset {
			if err := w.resetHeaderLocked(true); err != nil {
				return busy, totalLog, totalCkpt, w.committedDBHeader, w.committedDBPages, err
			}
		} else {
			busy = 1
		}
	}

	return busy, totalLog, totalCkpt, w.committedDBHeader, w.committedDBPages, nil
}

// refreshFromDiskIfExternal checks whether an external process (such as /usr/bin/sqlite3)
// modified <db>-wal while no in-process readers/writers were active.
func (w *walManager) refreshFromDiskIfExternal(baseHdr Header, mainFilePages uint32) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if len(w.pins) > 0 || w.file == nil || w.stagedMaxFrame > w.maxCommittedFrame {
		return false, nil
	}
	st, err := w.file.Stat()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if st.Size() == w.lastScannedFileLen {
		if st.Size() < WALHeaderSize {
			return false, nil
		}
		var hdrBuf [WALHeaderSize]byte
		if _, err := w.file.ReadAt(hdrBuf[:], 0); err == nil {
			if diskHdr, perr := ParseWALHeader(hdrBuf[:]); perr == nil {
				if w.hasHeader && diskHdr.Salt1 == w.hdr.Salt1 && diskHdr.Salt2 == w.hdr.Salt2 && diskHdr.CheckpointSeq == w.hdr.CheckpointSeq {
					return false, nil
				}
			}
		}
	}
	if err := w.scanDiskWALLocked(baseHdr, mainFilePages); err != nil {
		return false, err
	}
	return true, nil
}
