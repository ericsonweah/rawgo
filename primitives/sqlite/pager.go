package sqlite

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

var journalMagic = [8]byte{0xd9, 0xd5, 0x05, 0xf9, 0x20, 0xa1, 0x63, 0xd7}

const journalSectorSize = 512

type pagerSnapshot struct {
	header    Header
	pageCount uint32
	dirty     map[uint32][]byte
}

// pager manages 4096-byte pages, the SQLite hot rollback journal, freelist pages,
// and overflow chains for both file-backed and :memory: databases.
type pager struct {
	path      string
	inMemory  bool
	readOnly  bool
	file      *os.File
	header    Header
	pageCount uint32
	baseCache map[uint32][]byte

	inTx        bool
	txHeader    Header
	txPageCount uint32
	txDirty     map[uint32][]byte

	// Test hook invoked after journal fsync (and optional partial main-file write)
	// before journal deletion to test crash recovery deterministically.
	crashAfterJournalSync func(dbFile *os.File) error
}

func openPager(path string, readOnly bool) (*pager, error) {
	inMem := path == "" || path == ":memory:"
	p := &pager{
		path:      path,
		inMemory:  inMem,
		readOnly:  readOnly,
		baseCache: make(map[uint32][]byte),
	}
	if inMem {
		p.initFreshMemory()
		return p, nil
	}

	if !readOnly {
		if err := recoverHotJournal(path); err != nil {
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
		if err := p.initFreshFile(); err != nil {
			_ = f.Close()
			return nil, err
		}
		return p, nil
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
	return p, nil
}

func (p *pager) close() error {
	if p.file != nil {
		err := p.file.Close()
		p.file = nil
		return err
	}
	return nil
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
	p.baseCache[1] = page1
}

func (p *pager) initFreshFile() error {
	hdr := NewDefaultHeader(1)
	page1, err := makeEmptyLeafTablePage1(hdr)
	if err != nil {
		return err
	}
	if _, err := p.file.WriteAt(page1, 0); err != nil {
		return err
	}
	if err := p.file.Sync(); err != nil {
		return err
	}
	p.header = hdr
	p.pageCount = 1
	p.baseCache[1] = page1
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
	return p.header
}

func (p *pager) currentPageCount() uint32 {
	if p.inTx {
		return p.txPageCount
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
	if p.readOnly {
		return errors.New("sqlite: cannot start write transaction on read-only database")
	}
	if p.inTx {
		return fmt.Errorf("%w: transaction already active", ErrTransactionState)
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
	if p.inMemory || p.file == nil {
		return nil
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
	if diskHdr.FileChangeCounter != p.header.FileChangeCounter || filePages != p.pageCount || diskHdr.SchemaCookie != p.header.SchemaCookie {
		diskHdr.DatabaseSizePages = filePages
		p.header = diskHdr
		p.pageCount = filePages
		p.baseCache = make(map[uint32][]byte)
	}
	return nil
}

func (p *pager) rollbackTx() {
	p.inTx = false
	p.txDirty = nil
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
	if pgno == 0 || pgno > p.pageCount {
		return nil, fmt.Errorf("%w: base page %d out of range (1..%d)", ErrCorruptPage, pgno, p.pageCount)
	}
	if cached, ok := p.baseCache[pgno]; ok {
		return cached, nil
	}
	if p.inMemory {
		return nil, fmt.Errorf("%w: missing in-memory page %d", ErrCorruptPage, pgno)
	}
	ps := int(p.header.PageSize)
	buf := make([]byte, ps)
	offset := int64(pgno-1) * int64(ps)
	if _, err := p.file.ReadAt(buf, offset); err != nil {
		return nil, err
	}
	p.baseCache[pgno] = buf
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
	if !p.inTx {
		return fmt.Errorf("%w: commitTx with no active transaction", ErrTransactionState)
	}
	if len(p.txDirty) == 0 && p.txHeader == p.header && p.txPageCount == p.pageCount {
		p.inTx = false
		p.txDirty = nil
		return nil
	}

	p.txHeader.FileChangeCounter++
	p.txHeader.DatabaseSizePages = p.txPageCount
	p.txHeader.VersionValidFor = p.txHeader.FileChangeCounter
	p.txHeader.SQLiteVersion = SQLiteVersionNumber
	if err := p.syncTxHeaderToPage1(); err != nil {
		return err
	}

	if p.inMemory {
		for pgno, data := range p.txDirty {
			cp := make([]byte, len(data))
			copy(cp, data)
			p.baseCache[pgno] = cp
		}
		for pgno := range p.baseCache {
			if pgno > p.txPageCount {
				delete(p.baseCache, pgno)
			}
		}
		p.header = p.txHeader
		p.pageCount = p.txPageCount
		p.inTx = false
		p.txDirty = nil
		return nil
	}

	// File-backed atomic commit using SQLite rollback journal (<path>-journal).
	jPath := p.path + "-journal"
	if err := p.writeAndSyncJournal(jPath); err != nil {
		return err
	}

	if p.crashAfterJournalSync != nil {
		if err := p.crashAfterJournalSync(p.file); err != nil {
			p.inTx = false
			p.txDirty = nil
			p.baseCache = make(map[uint32][]byte)
			return err
		}
	}

	ps := int64(p.txHeader.PageSize)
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
	if err := os.Remove(jPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	for pgno, data := range p.txDirty {
		cp := make([]byte, len(data))
		copy(cp, data)
		p.baseCache[pgno] = cp
	}
	for pgno := range p.baseCache {
		if pgno > p.txPageCount {
			delete(p.baseCache, pgno)
		}
	}
	p.header = p.txHeader
	p.pageCount = p.txPageCount
	p.inTx = false
	p.txDirty = nil
	return nil
}

func (p *pager) writeAndSyncJournal(jPath string) error {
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
