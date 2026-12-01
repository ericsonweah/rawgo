package sqlite

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
)

var journalMagic = [8]byte{0xd9, 0xd5, 0x05, 0xf9, 0x20, 0xa1, 0x63, 0xd7}

const journalSectorSize = 512

type pagerSnapshot struct {
	header    Header
	pageCount uint32
	dirty     map[uint32][]byte
}

// pager manages 4096-byte pages, the SQLite hot rollback journal, SQLite3 WAL mode,
// freelist pages, and overflow chains for both file-backed and :memory: databases.
type pager struct {
	path        string
	inMemory    bool
	readOnly    bool
	journalMode string // "delete", "truncate", "memory", "wal"
	file        *os.File
	header      Header
	pageCount   uint32
	baseStore   *basePageStore
	wal         *walManager
	cipher      *pageCipher

	// Read-only WAL snapshot fields (used by concurrent snapshot readers).
	ownsHandles  bool
	isSnapshot   bool
	snapWALFrame uint32

	inTx                  bool
	holdsWALWriteLock     bool
	txBaseWALFrame        uint32
	lastCommittedWALFrame uint32
	pendingWALSyncTarget  uint32
	txSpilledCount        int
	txHeader          Header
	txPageCount       uint32
	txDirty           map[uint32][]byte

	// Test hook invoked after journal fsync (and optional partial main-file write)
	// before journal deletion to test crash recovery deterministically.
	crashAfterJournalSync func(dbFile *os.File) error

	// Test hook invoked after intermediate uncommitted WAL frames (DBSizeAfterCommit=0)
	// are written to <db>-wal before the commit frame is written.
	crashAfterWALUncommittedWrite func(walFile *os.File) error

	// Diagnostic counter of user-table B-Tree lookups/page scans (rootPg > 1).
	tableLookups atomic.Int64

	// Optional hook invoked when a write transaction commits page images.
	onCommit func(dirty map[uint32][]byte, hdr Header, pageCount uint32)
}

func openPager(path string, readOnly bool) (*pager, error) {
	return openPagerWithKey(path, readOnly, nil)
}

func openPagerWithKey(path string, readOnly bool, rawKey []byte) (*pager, error) {
	inMem := path == "" || path == ":memory:"
	p := &pager{
		path:        path,
		inMemory:    inMem,
		readOnly:    readOnly,
		ownsHandles: true,
		journalMode: "delete",
		baseStore:   newBasePageStore(),
	}
	if inMem {
		if len(rawKey) > 0 {
			c, err := newPageCipherWithRandomSalt(rawKey, DefaultPageSize)
			if err != nil {
				return nil, err
			}
			p.cipher = c
		}
		p.journalMode = "memory"
		p.initFreshMemory()
		return p, nil
	}

	if !readOnly {
		if err := recoverHotJournalWithKey(path, rawKey); err != nil {
			return nil, err
		}
	}

	flags := os.O_RDWR | os.O_CREATE
	if readOnly {
		flags = os.O_RDONLY
	}
	f, err := os.OpenFile(path, flags, 0o644)
	if err != nil {
		return nil, err
	}
	p.file = f

	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}

	if info.Size() == 0 {
		if readOnly {
			_ = f.Close()
			return nil, fmt.Errorf("%w: empty database file", ErrInvalidHeader)
		}
		if len(rawKey) > 0 {
			c, err := newPageCipherWithRandomSalt(rawKey, DefaultPageSize)
			if err != nil {
				_ = f.Close()
				return nil, err
			}
			p.cipher = c
		}
		if err := p.initFreshFile(); err != nil {
			_ = f.Close()
			return nil, err
		}
		return p, nil
	}

	if info.Size() >= CipherEnvelopeMagicLen {
		var magicProbe [CipherEnvelopeMagicLen]byte
		if _, err := f.ReadAt(magicProbe[:], 0); err == nil && isEncryptedEnvelopeMagic(magicProbe[:]) {
			return openEncryptedExistingPager(p, f, info.Size(), rawKey, readOnly)
		}
	}
	if len(rawKey) > 0 {
		_ = f.Close()
		return nil, fmt.Errorf("%w: database file is not encrypted", ErrInvalidCipherKey)
	}

	var hdrBuf [HeaderSize]byte
	if _, err := f.ReadAt(hdrBuf[:], 0); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("%w: %v", ErrInvalidHeader, err)
	}
	hdr, err := ParseHeader(hdrBuf[:])
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	ps := int64(hdr.PageSize)
	if info.Size()%ps != 0 {
		_ = f.Close()
		return nil, fmt.Errorf("%w: file size %d is not a multiple of page size %d", ErrInvalidHeader, info.Size(), ps)
	}
	filePages := uint32(info.Size() / ps)
	if hdr.DatabaseSizePages == 0 || hdr.VersionValidFor != hdr.FileChangeCounter {
		hdr.DatabaseSizePages = filePages
	}
	p.header = hdr
	p.pageCount = filePages

	// Activate WAL mode if header indicates WAL (WriteVersion=2 or ReadVersion=2) or <path>-wal exists on disk.
	hasWALFile := false
	if walInfo, werr := os.Stat(path + "-wal"); werr == nil && walInfo.Size() >= WALHeaderSize {
		hasWALFile = true
	}
	if hdr.WriteVersion == 2 || hdr.ReadVersion == 2 || hasWALFile {
		wal, err := acquireSharedWAL(path, readOnly, hdr, filePages)
		if err != nil {
			_ = f.Close()
			return nil, err
		}
		p.wal = wal
		p.baseStore = wal.baseStore
		p.journalMode = "wal"
		maxF, _, _, dbPages, dbHdr := wal.currentCommittedState()
		p.header = dbHdr
		p.pageCount = dbPages
		if readOnly {
			p.isSnapshot = true
			p.snapWALFrame = maxF
		}
	}

	return p, nil
}

func (p *pager) close() error {
	if p.inTx {
		p.rollbackTx()
	}
	var walErr error
	if p.wal != nil && p.ownsHandles {
		walErr = p.wal.release()
		p.wal = nil
	}
	if p.file != nil && p.ownsHandles {
		err := p.file.Close()
		p.file = nil
		if err != nil {
			return err
		}
	}
	return walErr
}

// newSnapshotPager creates a lightweight, lock-free read-only pager pinned at a consistent WAL snapshot.
func (p *pager) newSnapshotPager() (*pager, func()) {
	if p.wal != nil {
		pinID, maxF, dbPages, dbHdr := p.wal.acquirePin()
		snap := &pager{
			path:         p.path,
			inMemory:     false,
			readOnly:     true,
			journalMode:  "wal",
			file:         p.file,
			header:       dbHdr,
			pageCount:    dbPages,
			baseStore:    p.baseStore,
			wal:          p.wal,
			cipher:       p.cipher,
			isSnapshot:   true,
			snapWALFrame: maxF,
		}
		return snap, func() {
			p.wal.releasePin(pinID)
		}
	}
	snap := &pager{
		path:        p.path,
		inMemory:    p.inMemory,
		readOnly:    true,
		journalMode: p.journalMode,
		file:        p.file,
		header:      p.header,
		pageCount:   p.pageCount,
		baseStore:   p.baseStore,
		cipher:      p.cipher,
		isSnapshot:  true,
	}
	return snap, func() {}
}

func makeEmptyLeafTablePage1(hdr Header) ([]byte, error) {
	page := make([]byte, hdr.PageSize)
	hb, err := hdr.MarshalBinary()
	if err != nil {
		return nil, err
	}
	copy(page[0:HeaderSize], hb[:])
	// Offset 100: empty Table Leaf B-Tree header (0x0d)
	page[HeaderSize] = PageTypeLeafTable
	binary.BigEndian.PutUint16(page[HeaderSize+1:HeaderSize+3], 0) // first freeblock
	binary.BigEndian.PutUint16(page[HeaderSize+3:HeaderSize+5], 0) // ncells = 0
	usable := hdr.UsableSize()
	cstart := uint16(0)
	if usable < 65536 {
		cstart = uint16(usable)
	}
	binary.BigEndian.PutUint16(page[HeaderSize+5:HeaderSize+7], cstart)
	page[HeaderSize+7] = 0 // fragmented bytes
	return page, nil
}

func (p *pager) initFreshMemory() {
	hdr := NewDefaultHeader(1)
	page1, _ := makeEmptyLeafTablePage1(hdr)
	p.header = hdr
	p.pageCount = 1
	p.baseStore.put(1, page1)
}

func (p *pager) initFreshFile() error {
	hdr := NewDefaultHeader(1)
	page1, err := makeEmptyLeafTablePage1(hdr)
	if err != nil {
		return err
	}
	if p.cipher != nil {
		return p.writeEncryptedFreshFile(hdr, page1)
	}
	if _, err := p.file.WriteAt(page1, 0); err != nil {
		return err
	}
	if err := p.file.Sync(); err != nil {
		return err
	}
	p.header = hdr
	p.pageCount = 1
	p.baseStore.put(1, page1)
	return nil
}

func journalChecksum(nonce uint32, page []byte) uint32 {
	c := nonce
	for i := len(page) - 200; i > 0; i -= 200 {
		c += uint32(page[i])
	}
	return c
}

// recoverHotJournal checks for <path>-journal left behind by an interrupted commit
// and atomically restores pre-transaction page contents and database size.
func recoverHotJournal(dbPath string) error {
	jPath := dbPath + "-journal"
	jInfo, err := os.Stat(jPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if jInfo.Size() < journalSectorSize {
		// Header never completed before crash; main database was not touched.
		return os.Remove(jPath)
	}

	jf, err := os.Open(jPath)
	if err != nil {
		return err
	}
	defer jf.Close()

	var jhdr [journalSectorSize]byte
	if _, err := io.ReadFull(jf, jhdr[:]); err != nil {
		_ = jf.Close()
		return os.Remove(jPath)
	}
	var magic [8]byte
	copy(magic[:], jhdr[0:8])
	if magic != journalMagic {
		_ = jf.Close()
		return os.Remove(jPath)
	}

	recCount := int32(binary.BigEndian.Uint32(jhdr[8:12]))
	nonce := binary.BigEndian.Uint32(jhdr[12:16])
	initialPages := binary.BigEndian.Uint32(jhdr[16:20])
	sectorSize := binary.BigEndian.Uint32(jhdr[20:24])
	pageSize := binary.BigEndian.Uint32(jhdr[24:28])

	if pageSize < 512 || pageSize > 65536 || (pageSize&(pageSize-1)) != 0 {
		_ = jf.Close()
		return os.Remove(jPath)
	}
	if sectorSize < journalSectorSize {
		sectorSize = journalSectorSize
	}
	if _, err := jf.Seek(int64(sectorSize), io.SeekStart); err != nil {
		return err
	}

	dbf, err := os.OpenFile(dbPath, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	defer dbf.Close()

	recSize := 4 + int(pageSize) + 4
	recBuf := make([]byte, recSize)
	limit := int(recCount)
	for i := 0; recCount < 0 || i < limit; i++ {
		if _, err := io.ReadFull(jf, recBuf); err != nil {
			// Truncated tail record in journal: stop replaying further records.
			break
		}
		pgno := binary.BigEndian.Uint32(recBuf[0:4])
		if pgno == 0 || (initialPages > 0 && pgno > initialPages) {
			break
		}
		pgData := recBuf[4 : 4+int(pageSize)]
		wantSum := binary.BigEndian.Uint32(recBuf[4+int(pageSize):])
		if journalChecksum(nonce, pgData) != wantSum {
			break
		}
		offset := int64(pgno-1) * int64(pageSize)
		if _, err := dbf.WriteAt(pgData, offset); err != nil {
			return err
		}
	}

	if err := dbf.Truncate(int64(initialPages) * int64(pageSize)); err != nil {
		return err
	}
	if err := dbf.Sync(); err != nil {
		return err
	}
	_ = dbf.Close()
	_ = jf.Close()
	return os.Remove(jPath)
}

func (p *pager) currentHeader() Header {
	if p.inTx {
		return p.txHeader
	}
	if p.isSnapshot {
		return p.header
	}
	if p.wal != nil {
		_, _, _, _, hdr := p.wal.currentCommittedState()
		return hdr
	}
	return p.header
}

func (p *pager) currentPageCount() uint32 {
	if p.inTx {
		return p.txPageCount
	}
	if p.isSnapshot {
		return p.pageCount
	}
	if p.wal != nil {
		_, _, _, pages, _ := p.wal.currentCommittedState()
		return pages
	}
	return p.pageCount
}

func (p *pager) usableSize() int {
	return p.currentHeader().UsableSize()
}

func (p *pager) pageSize() int {
	return int(p.currentHeader().PageSize)
}

func (p *pager) beginTx() error {
	if p.readOnly || p.isSnapshot {
		return errors.New("sqlite: cannot start write transaction on read-only database")
	}
	if p.inTx {
		return fmt.Errorf("%w: transaction already active", ErrTransactionState)
	}

	if p.wal != nil {
		p.wal.writeMu.Lock()
		p.holdsWALWriteLock = true
		if err := p.refreshFromDiskIfChanged(); err != nil {
			p.holdsWALWriteLock = false
			p.wal.writeMu.Unlock()
			return err
		}
		maxF, _, _, dbPages, dbHdr := p.wal.currentStagedState()
		p.header = dbHdr
		p.pageCount = dbPages
		p.txBaseWALFrame = maxF
		p.txSpilledCount = 0
		p.inTx = true
		p.txHeader = dbHdr
		p.txPageCount = dbPages
		p.txDirty = make(map[uint32][]byte)
		return nil
	}

	// Reload disk header if another external process (such as /usr/bin/sqlite3) modified the file.
	if !p.inMemory && p.file != nil {
		if err := p.refreshFromDiskIfChanged(); err != nil {
			return err
		}
	}
	p.inTx = true
	p.txHeader = p.header
	p.txPageCount = p.pageCount
	p.txDirty = make(map[uint32][]byte)
	return nil
}

func (p *pager) refreshFromDiskIfChanged() error {
	if p.inMemory || p.file == nil || p.isSnapshot {
		return nil
	}
	if p.cipher != nil {
		return p.refreshEncryptedFromDiskIfChanged()
	}
	info, err := p.file.Stat()
	if err != nil {
		return err
	}
	if info.Size() < HeaderSize {
		return nil
	}
	var hdrBuf [HeaderSize]byte
	if _, err := p.file.ReadAt(hdrBuf[:], 0); err != nil {
		return err
	}
	diskHdr, err := ParseHeader(hdrBuf[:])
	if err != nil {
		return err
	}
	filePages := uint32(info.Size() / int64(diskHdr.PageSize))
	if diskHdr.DatabaseSizePages == 0 || diskHdr.VersionValidFor != diskHdr.FileChangeCounter {
		diskHdr.DatabaseSizePages = filePages
	}

	if p.wal != nil {
		walChanged, werr := p.wal.refreshFromDiskIfExternal(diskHdr, filePages)
		if werr != nil {
			return werr
		}
		var dbPages uint32
		var dbHdr Header
		if p.holdsWALWriteLock {
			_, _, _, dbPages, dbHdr = p.wal.currentStagedState()
		} else {
			_, _, _, dbPages, dbHdr = p.wal.currentCommittedState()
		}
		if walChanged || dbHdr.FileChangeCounter != p.header.FileChangeCounter || dbPages != p.pageCount || dbHdr.SchemaCookie != p.header.SchemaCookie {
			p.header = dbHdr
			p.pageCount = dbPages
			if walChanged {
				p.baseStore.clear()
			}
		}
		return nil
	}

	// Check if an external process switched the database to WAL mode while idle.
	if diskHdr.WriteVersion == 2 || diskHdr.ReadVersion == 2 {
		wal, werr := acquireSharedWAL(p.path, p.readOnly, diskHdr, filePages)
		if werr == nil {
			p.wal = wal
			p.baseStore = wal.baseStore
			p.journalMode = "wal"
			_, _, _, dbPages, dbHdr := wal.currentCommittedState()
			p.header = dbHdr
			p.pageCount = dbPages
			return nil
		}
	}

	if diskHdr.FileChangeCounter != p.header.FileChangeCounter || filePages != p.pageCount || diskHdr.SchemaCookie != p.header.SchemaCookie {
		diskHdr.DatabaseSizePages = filePages
		p.header = diskHdr
		p.pageCount = filePages
		p.baseStore.clear()
	}
	return nil
}

func (p *pager) rollbackTx() {
	if p.wal != nil && p.holdsWALWriteLock {
		p.wal.rollbackUncommitted()
	}
	p.inTx = false
	p.txDirty = nil
	p.txSpilledCount = 0
	if p.holdsWALWriteLock {
		p.holdsWALWriteLock = false
		p.wal.writeMu.Unlock()
	}
}

// spillUncommittedWAL appends uncommitted frames (DBSizeAfterCommit=0) beyond maxCommittedFrame
// during an active multi-page WAL write transaction without advancing maxCommittedFrame.
func (p *pager) spillUncommittedWAL() error {
	if !p.inTx || p.wal == nil || !p.holdsWALWriteLock || len(p.txDirty) == 0 {
		return nil
	}
	if len(p.txDirty) <= p.txSpilledCount {
		return nil
	}
	if err := p.wal.appendUncommittedFrames(p.txDirty, p.txHeader.PageSize); err != nil {
		return err
	}
	p.txSpilledCount = len(p.txDirty)
	return nil
}

func (p *pager) snapshot() pagerSnapshot {
	dirtyCopy := make(map[uint32][]byte, len(p.txDirty))
	for k, v := range p.txDirty {
		cp := make([]byte, len(v))
		copy(cp, v)
		dirtyCopy[k] = cp
	}
	return pagerSnapshot{
		header:    p.txHeader,
		pageCount: p.txPageCount,
		dirty:     dirtyCopy,
	}
}

func (p *pager) restore(snap pagerSnapshot) {
	p.txHeader = snap.header
	p.txPageCount = snap.pageCount
	dirtyCopy := make(map[uint32][]byte, len(snap.dirty))
	for k, v := range snap.dirty {
		cp := make([]byte, len(v))
		copy(cp, v)
		dirtyCopy[k] = cp
	}
	p.txDirty = dirtyCopy
}

func (p *pager) getBasePage(pgno uint32) ([]byte, error) {
	maxPg := p.currentPageCount()
	if pgno == 0 || pgno > maxPg {
		return nil, fmt.Errorf("%w: base page %d out of range (1..%d)", ErrCorruptPage, pgno, maxPg)
	}
	if cached, ok := p.baseStore.get(pgno); ok {
		return cached, nil
	}
	if p.inMemory {
		return nil, fmt.Errorf("%w: missing in-memory page %d", ErrCorruptPage, pgno)
	}
	ps := p.pageSize()
	if p.cipher != nil {
		buf, err := p.cipher.readEncryptedPage(p.file, pgno, ps, p.wal != nil)
		if err != nil {
			return nil, err
		}
		p.baseStore.put(pgno, buf)
		return buf, nil
	}
	buf := make([]byte, ps)
	offset := int64(pgno-1) * int64(ps)
	if _, err := p.file.ReadAt(buf, offset); err != nil {
		if errors.Is(err, io.EOF) && p.wal != nil {
			return buf, nil
		}
		return nil, err
	}
	p.baseStore.put(pgno, buf)
	return buf, nil
}

// readPage returns a read-only slice for pgno (1-based). Callers must not mutate the returned slice.
func (p *pager) readPage(pgno uint32) ([]byte, error) {
	maxPg := p.currentPageCount()
	if pgno == 0 || pgno > maxPg {
		return nil, fmt.Errorf("%w: page %d out of range (1..%d)", ErrCorruptPage, pgno, maxPg)
	}
	if p.inTx {
		if dirty, ok := p.txDirty[pgno]; ok {
			return dirty, nil
		}
	}
	if p.wal != nil {
		var walLimit uint32
		if p.isSnapshot {
			walLimit = p.snapWALFrame
		} else if p.inTx {
			walLimit = p.txBaseWALFrame
		} else {
			walLimit, _, _, _, _ = p.wal.currentCommittedState()
			if p.lastCommittedWALFrame > walLimit {
				walLimit = p.lastCommittedWALFrame
			}
		}
		if walLimit > 0 {
			buf, found, err := p.wal.lookupPage(pgno, walLimit)
			if err != nil {
				return nil, err
			}
			if found {
				return buf, nil
			}
		}
	}
	return p.getBasePage(pgno)
}

// writePage stores a full page image into the active transaction overlay.
func (p *pager) writePage(pgno uint32, data []byte) error {
	if !p.inTx {
		return fmt.Errorf("%w: writePage outside transaction", ErrTransactionState)
	}
	ps := p.pageSize()
	if len(data) != ps {
		return fmt.Errorf("sqlite: invalid page buffer size %d (want %d)", len(data), ps)
	}
	cp := make([]byte, ps)
	copy(cp, data)
	if pgno == 1 {
		hb, err := p.txHeader.MarshalBinary()
		if err != nil {
			return err
		}
		copy(cp[0:HeaderSize], hb[:])
	}
	p.txDirty[pgno] = cp
	if pgno > p.txPageCount {
		p.txPageCount = pgno
	}
	return nil
}

func (p *pager) syncTxHeaderToPage1() error {
	pg1, err := p.readPage(1)
	if err != nil {
		return err
	}
	cp := make([]byte, len(pg1))
	copy(cp, pg1)
	hb, err := p.txHeader.MarshalBinary()
	if err != nil {
		return err
	}
	copy(cp[0:HeaderSize], hb[:])
	p.txDirty[1] = cp
	return nil
}

func (p *pager) commitTx() error {
	return p.commitTxWithMode(false)
}

func (p *pager) commitTxWithMode(deferWALSync bool) error {
	p.pendingWALSyncTarget = 0
	if !p.inTx {
		return fmt.Errorf("%w: commitTx with no active transaction", ErrTransactionState)
	}
	if len(p.txDirty) == 0 && p.txHeader == p.header && p.txPageCount == p.pageCount {
		p.rollbackTx()
		return nil
	}

	if p.txHeader.LargestRootPage > 0 {
		if p.txHeader.IncrementalVacuum == 0 && p.txHeader.TotalFreelistPages > 0 {
			if _, err := p.incrementalVacuumPages(0, nil); err != nil {
				return err
			}
		}
		if err := p.syncAutoVacuumPtrmap(); err != nil {
			return err
		}
	}

	schemaChanged := p.txHeader.SchemaCookie != p.header.SchemaCookie
	p.txHeader.FileChangeCounter++
	p.txHeader.DatabaseSizePages = p.txPageCount
	p.txHeader.VersionValidFor = p.txHeader.FileChangeCounter
	p.txHeader.SQLiteVersion = SQLiteVersionNumber
	if err := p.syncTxHeaderToPage1(); err != nil {
		return err
	}

	if p.inMemory {
		committedDirty := p.txDirty
		p.baseStore.applyBatch(p.txDirty, p.txPageCount)
		p.header = p.txHeader
		p.pageCount = p.txPageCount
		p.inTx = false
		p.txDirty = nil
		if p.onCommit != nil {
			p.onCommit(committedDirty, p.header, p.pageCount)
		}
		return nil
	}

	// WAL Mode Commit: write coalesced frames to <path>-wal, release w.writeMu, and group-fsync.
	if p.wal != nil {
		committedDirty := p.txDirty
		targetFrame, err := p.wal.commitTransactionStaged(p.txDirty, p.txHeader, p.txPageCount, p.crashAfterWALUncommittedWrite)
		if err != nil {
			return err
		}
		p.header = p.txHeader
		p.pageCount = p.txPageCount
		if targetFrame > p.lastCommittedWALFrame {
			p.lastCommittedWALFrame = targetFrame
		}
		p.inTx = false
		p.txDirty = nil
		p.txSpilledCount = 0
		if p.holdsWALWriteLock {
			p.holdsWALWriteLock = false
			p.wal.writeMu.Unlock()
		}
		if p.onCommit != nil {
			p.onCommit(committedDirty, p.header, p.pageCount)
		}
		if targetFrame > 0 {
			if deferWALSync && !schemaChanged && p.crashAfterWALUncommittedWrite == nil {
				p.pendingWALSyncTarget = targetFrame
			} else {
				if err := p.wal.waitForDurableSync(targetFrame); err != nil {
					return err
				}
			}
		}
		return nil
	}

	// Classic Rollback Journal Commit (DELETE / TRUNCATE / MEMORY).
	jPath := p.path + "-journal"
	if p.journalMode != "memory" {
		if err := p.writeAndSyncJournal(jPath); err != nil {
			return err
		}
	}

	if p.crashAfterJournalSync != nil {
		if err := p.crashAfterJournalSync(p.file); err != nil {
			p.inTx = false
			p.txDirty = nil
			p.baseStore.clear()
			return err
		}
	}

	ps := int64(p.txHeader.PageSize)
	if p.cipher != nil {
		if err := p.writeEncryptedCommitPages(uint32(ps)); err != nil {
			return err
		}
	} else {
		for pgno := uint32(1); pgno <= p.txPageCount; pgno++ {
			data, ok := p.txDirty[pgno]
			if !ok {
				continue
			}
			if _, err := p.file.WriteAt(data, int64(pgno-1)*ps); err != nil {
				return err
			}
		}
		if p.txPageCount < p.pageCount {
			if err := p.file.Truncate(int64(p.txPageCount) * ps); err != nil {
				return err
			}
		}
		if err := p.file.Sync(); err != nil {
			return err
		}
	}
	if p.journalMode == "truncate" {
		if err := os.Truncate(jPath, 0); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else if p.journalMode != "memory" {
		if err := os.Remove(jPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	committedDirty := p.txDirty
	p.baseStore.applyBatch(p.txDirty, p.txPageCount)
	p.header = p.txHeader
	p.pageCount = p.txPageCount
	p.inTx = false
	p.txDirty = nil
	if p.onCommit != nil {
		p.onCommit(committedDirty, p.header, p.pageCount)
	}
	return nil
}

// setJournalMode transitions the pager between WAL, DELETE, TRUNCATE, and MEMORY journal modes.
func (p *pager) setJournalMode(requested string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(requested))
	if p.inMemory {
		return "memory", nil
	}
	if p.readOnly || p.isSnapshot {
		return p.journalMode, errors.New("sqlite: cannot change journal_mode on read-only database")
	}

	switch mode {
	case "wal", "delete", "truncate", "memory":
	default:
		return p.journalMode, fmt.Errorf("%w: unsupported journal_mode %q", ErrSyntax, requested)
	}

	if mode == p.journalMode {
		return p.journalMode, nil
	}
	if p.inTx && (mode == "wal" || p.journalMode == "wal") {
		return p.journalMode, fmt.Errorf("%w: cannot change into or out of wal mode from within a transaction", ErrTransactionState)
	}

	if mode == "wal" {
		// Remove any stale 0-byte journal file left by TRUNCATE mode.
		_ = os.Remove(p.path + "-journal")

		pg1, err := p.getBasePage(1)
		if err != nil {
			return p.journalMode, err
		}
		cp1 := make([]byte, len(pg1))
		copy(cp1, pg1)

		newHdr := p.header
		newHdr.WriteVersion = 2
		newHdr.ReadVersion = 2
		newHdr.FileChangeCounter++
		newHdr.DatabaseSizePages = p.pageCount
		newHdr.VersionValidFor = newHdr.FileChangeCounter
		newHdr.SQLiteVersion = SQLiteVersionNumber
		hb, err := newHdr.MarshalBinary()
		if err != nil {
			return p.journalMode, err
		}
		copy(cp1[0:HeaderSize], hb[:])
		if p.cipher != nil {
			if err := p.cipher.writeEncryptedPage(p.file, 1, cp1); err != nil {
				return p.journalMode, err
			}
		} else {
			if _, err := p.file.WriteAt(cp1, 0); err != nil {
				return p.journalMode, err
			}
		}
		if err := p.file.Sync(); err != nil {
			return p.journalMode, err
		}

		wal, err := acquireSharedWALWithCipher(p.path, false, newHdr, p.pageCount, p.cipher)
		if err != nil {
			return p.journalMode, err
		}
		if err := wal.ensureHeaderInitialized(newHdr.PageSize); err != nil {
			_ = wal.release()
			return p.journalMode, err
		}
		wal.baseStore.put(1, cp1)

		p.header = newHdr
		p.wal = wal
		p.baseStore = wal.baseStore
		p.journalMode = "wal"
		return "wal", nil
	}

	// Leaving WAL mode -> checkpoint all committed frames into main DB file, delete <db>-wal, restore WriteVersion=1, ReadVersion=1.
	if p.journalMode == "wal" && p.wal != nil {
		busy, _, _, newHdr, newPages, err := p.wal.checkpoint(WALCheckpointTruncate, p.file)
		if err != nil {
			return p.journalMode, err
		}
		if busy != 0 {
			return p.journalMode, errors.New("sqlite: database is locked by active WAL snapshot readers")
		}
		if err := p.wal.closeAndRemoveFiles(); err != nil {
			return p.journalMode, err
		}
		p.wal = nil
		p.baseStore = newBasePageStore()

		ps := int(newHdr.PageSize)
		var pg1 []byte
		if p.cipher != nil {
			pg1, err = p.cipher.readEncryptedPage(p.file, 1, ps, false)
			if err != nil {
				return p.journalMode, err
			}
		} else {
			pg1 = make([]byte, ps)
			if _, err := p.file.ReadAt(pg1, 0); err != nil {
				return p.journalMode, err
			}
		}
		newHdr.WriteVersion = 1
		newHdr.ReadVersion = 1
		newHdr.FileChangeCounter++
		newHdr.DatabaseSizePages = newPages
		newHdr.VersionValidFor = newHdr.FileChangeCounter
		newHdr.SQLiteVersion = SQLiteVersionNumber
		hb, err := newHdr.MarshalBinary()
		if err != nil {
			return p.journalMode, err
		}
		copy(pg1[0:HeaderSize], hb[:])
		if p.cipher != nil {
			if err := p.cipher.writeEncryptedPage(p.file, 1, pg1); err != nil {
				return p.journalMode, err
			}
		} else {
			if _, err := p.file.WriteAt(pg1, 0); err != nil {
				return p.journalMode, err
			}
		}
		if err := p.file.Sync(); err != nil {
			return p.journalMode, err
		}
		p.header = newHdr
		p.pageCount = newPages
		p.baseStore.put(1, pg1)
		p.journalMode = mode
		return mode, nil
	}

	if p.journalMode == "truncate" && mode != "truncate" {
		_ = os.Remove(p.path + "-journal")
	}
	p.journalMode = mode
	return mode, nil
}

// walCheckpoint executes PRAGMA wal_checkpoint(PASSIVE|FULL|RESTART|TRUNCATE).
func (p *pager) walCheckpoint(modeStr string) (busy int, logFrames int, ckptFrames int, err error) {
	if p.inTx {
		return 0, 0, 0, fmt.Errorf("%w: cannot checkpoint from within an active write transaction", ErrTransactionState)
	}
	var mode WALCheckpointMode
	switch strings.ToUpper(strings.TrimSpace(modeStr)) {
	case "", "PASSIVE":
		mode = WALCheckpointPassive
	case "FULL":
		mode = WALCheckpointFull
	case "RESTART":
		mode = WALCheckpointRestart
	case "TRUNCATE":
		mode = WALCheckpointTruncate
	default:
		return 0, 0, 0, fmt.Errorf("%w: unknown wal_checkpoint mode %q", ErrSyntax, modeStr)
	}

	if p.wal == nil || p.inMemory {
		return 0, -1, -1, nil
	}
	if p.readOnly || p.isSnapshot {
		return 1, 0, 0, errors.New("sqlite: cannot checkpoint read-only database")
	}
	b, l, c, newHdr, newPages, err := p.wal.checkpoint(mode, p.file)
	if err != nil {
		return b, l, c, err
	}
	p.header = newHdr
	p.pageCount = newPages
	return b, l, c, nil
}

func (p *pager) writeAndSyncJournal(jPath string) error {
	if p.cipher != nil {
		return p.writeAndSyncEncryptedJournal(jPath)
	}
	var nonceBytes [4]byte
	_, _ = rand.Read(nonceBytes[:])
	nonce := binary.BigEndian.Uint32(nonceBytes[:])
	if nonce == 0 {
		nonce = 0x5a7e1234
	}

	var preExisting []uint32
	for pgno := uint32(1); pgno <= p.pageCount; pgno++ {
		if _, dirty := p.txDirty[pgno]; dirty {
			preExisting = append(preExisting, pgno)
		}
	}

	jf, err := os.OpenFile(jPath, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}

	var jhdr [journalSectorSize]byte
	copy(jhdr[0:8], journalMagic[:])
	binary.BigEndian.PutUint32(jhdr[8:12], uint32(int32(len(preExisting))))
	binary.BigEndian.PutUint32(jhdr[12:16], nonce)
	binary.BigEndian.PutUint32(jhdr[16:20], p.pageCount)
	binary.BigEndian.PutUint32(jhdr[20:24], journalSectorSize)
	binary.BigEndian.PutUint32(jhdr[24:28], p.header.PageSize)

	if _, err := jf.Write(jhdr[:]); err != nil {
		_ = jf.Close()
		return err
	}

	ps := int(p.header.PageSize)
	rec := make([]byte, 4+ps+4)
	for _, pgno := range preExisting {
		orig, err := p.getBasePage(pgno)
		if err != nil {
			_ = jf.Close()
			return err
		}
		binary.BigEndian.PutUint32(rec[0:4], pgno)
		copy(rec[4:4+ps], orig)
		binary.BigEndian.PutUint32(rec[4+ps:], journalChecksum(nonce, orig))
		if _, err := jf.Write(rec); err != nil {
			_ = jf.Close()
			return err
		}
	}

	if err := jf.Sync(); err != nil {
		_ = jf.Close()
		return err
	}
	return jf.Close()
}

// allocPage allocates a page from the SQLite freelist if available, or extends the database by 1 page.
func (p *pager) allocPage() (uint32, error) {
	if !p.inTx {
		return 0, fmt.Errorf("%w: allocPage outside transaction", ErrTransactionState)
	}
	if p.txHeader.FirstFreelistTrunkPage != 0 && p.txHeader.TotalFreelistPages > 0 {
		trunkPg := p.txHeader.FirstFreelistTrunkPage
		trunkData, err := p.readPage(trunkPg)
		if err != nil {
			return 0, err
		}
		nextTrunk := binary.BigEndian.Uint32(trunkData[0:4])
		leafCount := binary.BigEndian.Uint32(trunkData[4:8])
		maxLeaves := uint32((p.usableSize() - 8) / 4)
		if leafCount > maxLeaves {
			return 0, fmt.Errorf("%w: corrupt freelist trunk %d leaf count %d", ErrCorruptPage, trunkPg, leafCount)
		}
		if leafCount > 0 {
			pos := 8 + int(leafCount-1)*4
			leafPg := binary.BigEndian.Uint32(trunkData[pos : pos+4])
			updated := make([]byte, len(trunkData))
			copy(updated, trunkData)
			binary.BigEndian.PutUint32(updated[4:8], leafCount-1)
			binary.BigEndian.PutUint32(updated[pos:pos+4], 0)
			if err := p.writePage(trunkPg, updated); err != nil {
				return 0, err
			}
			p.txHeader.TotalFreelistPages--
			if err := p.syncTxHeaderToPage1(); err != nil {
				return 0, err
			}
			zero := make([]byte, p.pageSize())
			if err := p.writePage(leafPg, zero); err != nil {
				return 0, err
			}
			return leafPg, nil
		}
		// Pop the trunk page itself.
		p.txHeader.FirstFreelistTrunkPage = nextTrunk
		p.txHeader.TotalFreelistPages--
		if err := p.syncTxHeaderToPage1(); err != nil {
			return 0, err
		}
		zero := make([]byte, p.pageSize())
		if err := p.writePage(trunkPg, zero); err != nil {
			return 0, err
		}
		return trunkPg, nil
	}

	p.txPageCount++
	if p.txHeader.LargestRootPage > 0 {
		for p.txPageCount <= p.txHeader.LargestRootPage || p.isPtrmapPageWithMode(p.txPageCount, true) {
			if err := p.writePage(p.txPageCount, make([]byte, p.pageSize())); err != nil {
				return 0, err
			}
			p.txPageCount++
		}
	}
	pgno := p.txPageCount
	p.txHeader.DatabaseSizePages = p.txPageCount
	zero := make([]byte, p.pageSize())
	if err := p.writePage(pgno, zero); err != nil {
		return 0, err
	}
	if err := p.syncTxHeaderToPage1(); err != nil {
		return 0, err
	}
	return pgno, nil
}

// freePage adds pgno (must be > 1) onto the SQLite freelist.
func (p *pager) freePage(pgno uint32) error {
	if !p.inTx {
		return fmt.Errorf("%w: freePage outside transaction", ErrTransactionState)
	}
	if pgno <= 1 {
		return fmt.Errorf("sqlite: cannot free page %d", pgno)
	}
	maxLeaves := uint32((p.usableSize() / 4) - 8)
	if p.txHeader.FirstFreelistTrunkPage != 0 {
		trunkPg := p.txHeader.FirstFreelistTrunkPage
		trunkData, err := p.readPage(trunkPg)
		if err != nil {
			return err
		}
		leafCount := binary.BigEndian.Uint32(trunkData[4:8])
		if leafCount < maxLeaves {
			updated := make([]byte, len(trunkData))
			copy(updated, trunkData)
			pos := 8 + int(leafCount)*4
			binary.BigEndian.PutUint32(updated[4:8], leafCount+1)
			binary.BigEndian.PutUint32(updated[pos:pos+4], pgno)
			if err := p.writePage(trunkPg, updated); err != nil {
				return err
			}
			zero := make([]byte, p.pageSize())
			if err := p.writePage(pgno, zero); err != nil {
				return err
			}
			p.txHeader.TotalFreelistPages++
			return p.syncTxHeaderToPage1()
		}
	}

	// Make pgno a new freelist trunk page.
	newTrunk := make([]byte, p.pageSize())
	binary.BigEndian.PutUint32(newTrunk[0:4], p.txHeader.FirstFreelistTrunkPage)
	binary.BigEndian.PutUint32(newTrunk[4:8], 0)
	if err := p.writePage(pgno, newTrunk); err != nil {
		return err
	}
	p.txHeader.FirstFreelistTrunkPage = pgno
	p.txHeader.TotalFreelistPages++
	return p.syncTxHeaderToPage1()
}

// maxLocalPayload computes SQLite's exact (X, M) overflow thresholds for usableSize.
func payloadThresholds(usable int, isIndex bool) (maxLocal int, minLocal int) {
	minLocal = ((usable - 12) * 32 / 255) - 23
	if isIndex {
		maxLocal = ((usable - 12) * 64 / 255) - 23
	} else {
		maxLocal = usable - 35
	}
	return maxLocal, minLocal
}

// localPayloadSize computes how many bytes of a payload of totalLen reside directly on the B-Tree page.
func localPayloadSize(totalLen int, usable int, isIndex bool) int {
	maxLocal, minLocal := payloadThresholds(usable, isIndex)
	if totalLen <= maxLocal {
		return totalLen
	}
	k := minLocal + ((totalLen - minLocal) % (usable - 4))
	if k <= maxLocal {
		return k
	}
	return minLocal
}

// writeOverflowChain writes excess payload bytes across linked SQLite overflow pages and returns the first page number.
func (p *pager) writeOverflowChain(excess []byte) (uint32, error) {
	if len(excess) == 0 {
		return 0, nil
	}
	chunkCap := p.usableSize() - 4
	var pages []uint32
	for off := 0; off < len(excess); off += chunkCap {
		pg, err := p.allocPage()
		if err != nil {
			return 0, err
		}
		pages = append(pages, pg)
	}
	ps := p.pageSize()
	for i, pg := range pages {
		buf := make([]byte, ps)
		nextPg := uint32(0)
		if i+1 < len(pages) {
			nextPg = pages[i+1]
		}
		binary.BigEndian.PutUint32(buf[0:4], nextPg)
		start := i * chunkCap
		end := start + chunkCap
		if end > len(excess) {
			end = len(excess)
		}
		copy(buf[4:], excess[start:end])
		if err := p.writePage(pg, buf); err != nil {
			return 0, err
		}
	}
	return pages[0], nil
}

// readFullPayload reconstructs a complete cell payload from its local portion and optional overflow chain.
func (p *pager) readFullPayload(local []byte, totalLen int, firstOverflow uint32) ([]byte, error) {
	if totalLen <= len(local) {
		out := make([]byte, totalLen)
		copy(out, local[:totalLen])
		return out, nil
	}
	if firstOverflow == 0 {
		return nil, fmt.Errorf("%w: missing overflow page for payload size %d (local %d)", ErrCorruptPage, totalLen, len(local))
	}
	out := make([]byte, 0, totalLen)
	out = append(out, local...)
	usable := p.usableSize()
	chunkCap := usable - 4
	cur := firstOverflow
	steps := uint32(0)
	maxSteps := p.currentPageCount()
	for len(out) < totalLen {
		if cur == 0 || steps > maxSteps {
			return nil, fmt.Errorf("%w: broken or cyclic overflow chain at page %d", ErrCorruptPage, cur)
		}
		pg, err := p.readPage(cur)
		if err != nil {
			return nil, err
		}
		next := binary.BigEndian.Uint32(pg[0:4])
		rem := totalLen - len(out)
		take := chunkCap
		if rem < take {
			take = rem
		}
		out = append(out, pg[4:4+take]...)
		cur = next
		steps++
	}
	return out, nil
}

// freeOverflowChain returns all pages in an overflow chain starting at firstOverflow to the freelist.
func (p *pager) freeOverflowChain(firstOverflow uint32) error {
	cur := firstOverflow
	steps := uint32(0)
	maxSteps := p.currentPageCount()
	for cur != 0 {
		if steps > maxSteps {
			return fmt.Errorf("%w: cyclic overflow chain", ErrCorruptPage)
		}
		pg, err := p.readPage(cur)
		if err != nil {
			return err
		}
		next := binary.BigEndian.Uint32(pg[0:4])
		if err := p.freePage(cur); err != nil {
			return err
		}
		cur = next
		steps++
	}
	return nil
}
