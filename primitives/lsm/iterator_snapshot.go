package lsm

import (
	"bytes"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

type cursorKind uint8

const (
	cursorKindMem cursorKind = iota + 1
	cursorKindSST
)

type mergeCursor struct {
	kind        cursorKind
	sourceOrder int
	curr        Entry
	valid       bool

	// Shared range bound
	endKey []byte

	// MemTable cursor state
	mem      *MemTable
	readSeq  uint64
	memBatch []Entry
	memIdx   int
	memEOF   bool
	memLastK []byte

	// SSTable cursor state (1 table for L0/compaction, or sorted disjoint slice for L1+)
	eng         *Engine
	singleTable [1]*SSTable
	tables      []*SSTable
	tableIdx    int
	blkIdx      int
	blkEntries  []Entry
	entryIdx    int
	useCache    bool
}

func initMemMergeCursor(c *mergeCursor, mem *MemTable, startKey, endKey []byte, readSeq uint64, sourceOrder int) {
	*c = mergeCursor{
		kind:        cursorKindMem,
		sourceOrder: sourceOrder,
		endKey:      endKey,
		mem:         mem,
		readSeq:     readSeq,
	}
	const batchCap = 64
	batch := mem.readRangeBatch(startKey, false, endKey, readSeq, batchCap)
	if len(batch) == 0 {
		c.valid = false
		c.memEOF = true
		return
	}
	if len(batch) < batchCap {
		c.memEOF = true
	}
	c.memBatch = batch
	c.memIdx = 0
	c.curr = batch[0]
	c.memLastK = append(c.memLastK[:0], batch[len(batch)-1].Key...)
	c.valid = true
}

func newMemMergeCursor(mem *MemTable, startKey, endKey []byte, readSeq uint64, sourceOrder int) *mergeCursor {
	c := &mergeCursor{}
	initMemMergeCursor(c, mem, startKey, endKey, readSeq, sourceOrder)
	return c
}

func initSSTSingleCursor(c *mergeCursor, eng *Engine, sst *SSTable, startKey, endKey []byte, useCache bool, sourceOrder int) error {
	*c = mergeCursor{
		kind:        cursorKindSST,
		sourceOrder: sourceOrder,
		endKey:      endKey,
		eng:         eng,
		useCache:    useCache,
	}
	c.singleTable[0] = sst
	c.tables = c.singleTable[:]
	return c.seekInitial(startKey)
}

func initSSTLevelCursor(c *mergeCursor, eng *Engine, tables []*SSTable, startKey, endKey []byte, useCache bool, sourceOrder int) error {
	*c = mergeCursor{
		kind:        cursorKindSST,
		sourceOrder: sourceOrder,
		endKey:      endKey,
		eng:         eng,
		tables:      tables,
		useCache:    useCache,
	}
	return c.seekInitial(startKey)
}

func newSSTBlockCursor(sst *SSTable, startKey, endKey []byte, useCache bool, sourceOrder int) (*mergeCursor, error) {
	c := &mergeCursor{}
	if err := initSSTSingleCursor(c, nil, sst, startKey, endKey, useCache, sourceOrder); err != nil {
		return nil, err
	}
	return c, nil
}

func newSSTLevelCursor(eng *Engine, tables []*SSTable, startKey, endKey []byte, useCache bool, sourceOrder int) (*mergeCursor, error) {
	c := &mergeCursor{}
	if err := initSSTLevelCursor(c, eng, tables, startKey, endKey, useCache, sourceOrder); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *mergeCursor) decodeSSTBlock(t *SSTable, blkIdx int) ([]Entry, error) {
	entries, hit, err := t.getDecodedBlock(blkIdx, c.useCache)
	if err != nil {
		return nil, err
	}
	if c.eng != nil && c.useCache {
		c.eng.recordSSTableLookupStats(false, hit)
	}
	return entries, nil
}

func (c *mergeCursor) seekInitial(startKey []byte) error {
	seekKey := startKey
	for c.tableIdx < len(c.tables) {
		t := c.tables[c.tableIdx]
		if len(t.index) == 0 {
			c.tableIdx++
			continue
		}
		if len(c.endKey) > 0 && len(t.minKey) > 0 && bytes.Compare(t.minKey, c.endKey) >= 0 {
			c.valid = false
			return nil
		}
		if len(seekKey) > 0 && len(t.maxKey) > 0 && bytes.Compare(t.maxKey, seekKey) < 0 {
			c.tableIdx++
			continue
		}

		blkIdx := 0
		if len(seekKey) > 0 {
			lo, hi := 0, len(t.index)
			for lo < hi {
				mid := int(uint(lo+hi) >> 1)
				if bytes.Compare(t.index[mid].FirstKey, seekKey) > 0 {
					hi = mid
				} else {
					lo = mid + 1
				}
			}
			if lo > 0 {
				blkIdx = lo - 1
			}
		}

		for blkIdx < len(t.index) {
			if len(c.endKey) > 0 && bytes.Compare(t.index[blkIdx].FirstKey, c.endKey) >= 0 {
				c.valid = false
				return nil
			}
			entries, err := c.decodeSSTBlock(t, blkIdx)
			if err != nil {
				c.valid = false
				return err
			}
			eIdx := 0
			if len(seekKey) > 0 {
				lo, hi := 0, len(entries)
				for lo < hi {
					mid := int(uint(lo+hi) >> 1)
					if bytes.Compare(entries[mid].Key, seekKey) >= 0 {
						hi = mid
					} else {
						lo = mid + 1
					}
				}
				eIdx = lo
			}
			if eIdx < len(entries) {
				if len(c.endKey) > 0 && bytes.Compare(entries[eIdx].Key, c.endKey) >= 0 {
					c.valid = false
					return nil
				}
				c.blkIdx = blkIdx
				c.blkEntries = entries
				c.entryIdx = eIdx
				c.curr = entries[eIdx]
				c.valid = true
				return nil
			}
			blkIdx++
			seekKey = nil
		}

		c.tableIdx++
		seekKey = nil
	}
	c.valid = false
	return nil
}

func (c *mergeCursor) step() error {
	if !c.valid {
		return nil
	}
	if c.kind == cursorKindMem {
		c.memIdx++
		if c.memIdx < len(c.memBatch) {
			c.curr = c.memBatch[c.memIdx]
			return nil
		}
		if c.memEOF {
			c.valid = false
			return nil
		}
		const batchCap = 64
		batch := c.mem.readRangeBatch(c.memLastK, true, c.endKey, c.readSeq, batchCap)
		if len(batch) == 0 {
			c.valid = false
			c.memEOF = true
			return nil
		}
		if len(batch) < batchCap {
			c.memEOF = true
		}
		c.memBatch = batch
		c.memIdx = 0
		c.curr = batch[0]
		c.memLastK = append(c.memLastK[:0], batch[len(batch)-1].Key...)
		return nil
	}

	// SSTable block-streaming step
	c.entryIdx++
	if c.entryIdx < len(c.blkEntries) {
		cand := c.blkEntries[c.entryIdx]
		if len(c.endKey) > 0 && bytes.Compare(cand.Key, c.endKey) >= 0 {
			c.valid = false
			return nil
		}
		c.curr = cand
		return nil
	}

	c.blkIdx++
	for {
		for c.tableIdx < len(c.tables) && c.blkIdx >= len(c.tables[c.tableIdx].index) {
			c.tableIdx++
			c.blkIdx = 0
		}
		if c.tableIdx >= len(c.tables) {
			c.valid = false
			return nil
		}
		t := c.tables[c.tableIdx]
		if len(c.endKey) > 0 && len(t.minKey) > 0 && bytes.Compare(t.minKey, c.endKey) >= 0 {
			c.valid = false
			return nil
		}
		if len(c.endKey) > 0 && bytes.Compare(t.index[c.blkIdx].FirstKey, c.endKey) >= 0 {
			c.valid = false
			return nil
		}
		entries, err := c.decodeSSTBlock(t, c.blkIdx)
		if err != nil {
			c.valid = false
			return err
		}
		if len(entries) == 0 {
			c.blkIdx++
			continue
		}
		if len(c.endKey) > 0 && bytes.Compare(entries[0].Key, c.endKey) >= 0 {
			c.valid = false
			return nil
		}
		c.blkEntries = entries
		c.entryIdx = 0
		c.curr = entries[0]
		c.valid = true
		return nil
	}
}

func cursorLess(a, b *mergeCursor) bool {
	if cmp := bytes.Compare(a.curr.Key, b.curr.Key); cmp != 0 {
		return cmp < 0
	}
	if a.curr.SeqNum != b.curr.SeqNum {
		return a.curr.SeqNum > b.curr.SeqNum // newest sequence first
	}
	return a.sourceOrder < b.sourceOrder
}

type mergeCursorHeap []*mergeCursor

func heapInit(h mergeCursorHeap) {
	n := len(h)
	for i := n/2 - 1; i >= 0; i-- {
		heapSiftDown(h, i, n)
	}
}

func heapSiftDown(h mergeCursorHeap, i, n int) {
	for {
		left := 2*i + 1
		if left >= n || left < 0 {
			break
		}
		smallest := left
		if right := left + 1; right < n && cursorLess(h[right], h[left]) {
			smallest = right
		}
		if !cursorLess(h[smallest], h[i]) {
			break
		}
		h[i], h[smallest] = h[smallest], h[i]
		i = smallest
	}
}

func advanceTopCursor(hp *mergeCursorHeap) error {
	h := *hp
	top := h[0]
	if err := top.step(); err != nil {
		*hp = nil
		return err
	}
	if top.valid {
		heapSiftDown(h, 0, len(h))
		return nil
	}
	last := len(h) - 1
	h[0] = h[last]
	h[last] = nil
	h = h[:last]
	if len(h) > 0 {
		heapSiftDown(h, 0, len(h))
	}
	*hp = h
	return nil
}

// =============================================================================
// Streaming Block-Seeking K-Way Merge Iterator
// =============================================================================

// Iterator streams live keys in [startKey, endKey) in ascending lexicographical order
// using a block-seeking min-heap k-way merge across MemTable and L0..Ln SSTables.
type Iterator struct {
	eng          *Engine
	pinnedMem    *MemTable
	pinnedTables []*SSTable
	pinnedBuf    [4]*SSTable
	cursorBuf    [4]mergeCursor
	cursorUsed   int
	heapBuf      [4]*mergeCursor
	heap         mergeCursorHeap
	endKey       []byte
	readSeq      uint64
	nowNano      int64
	curr         Entry
	valid        bool
	err          error
	keyScratch   []byte
	valScratch   []byte
	closeOnce    sync.Once
}

func (it *Iterator) allocCursor() *mergeCursor {
	if it.cursorUsed < len(it.cursorBuf) {
		c := &it.cursorBuf[it.cursorUsed]
		it.cursorUsed++
		return c
	}
	return &mergeCursor{}
}

// NewIterator creates a streaming, block-seeking k-way merge iterator over [startKey, endKey).
// If endKey is nil or empty, iteration proceeds to the end of the keyspace.
// Callers must call Close() when finished to release pinned MemTable and SSTable references.
func (e *Engine) NewIterator(startKey, endKey []byte) (*Iterator, error) {
	e.mu.RLock()
	if e.closed {
		e.mu.RUnlock()
		return nil, ErrEngineClosed
	}
	readSeq := e.seq.Load()
	nowNano := time.Now().UnixNano()
	it, err := e.buildIteratorFromView(startKey, endKey, readSeq, nowNano, e.mem, e.levels)
	e.mu.RUnlock()
	return it, err
}

func (e *Engine) buildIteratorFromView(startKey, endKey []byte, readSeq uint64, nowNano int64, mem *MemTable, levels [][]*SSTable) (*Iterator, error) {
	var startCopy, endCopy []byte
	if len(startKey) > 0 {
		startCopy = make([]byte, len(startKey))
		copy(startCopy, startKey)
	}
	if len(endKey) > 0 {
		endCopy = make([]byte, len(endKey))
		copy(endCopy, endKey)
	}
	if len(startCopy) > 0 && len(endCopy) > 0 && bytes.Compare(startCopy, endCopy) >= 0 {
		return &Iterator{eng: e, endKey: endCopy, readSeq: readSeq, nowNano: nowNano}, nil
	}

	it := &Iterator{
		eng:       e,
		pinnedMem: mem,
		endKey:    endCopy,
		readSeq:   readSeq,
		nowNano:   nowNano,
	}
	it.pinnedTables = it.pinnedBuf[:0]
	it.heap = it.heapBuf[:0]

	mem.pinnedCount.Add(1)
	type levelSelection struct {
		single *SSTable
		tables []*SSTable
	}
	var selBuf [8]levelSelection
	selections := selBuf[:0]

	for lvlIdx, lvlTables := range levels {
		if len(lvlTables) == 0 {
			continue
		}
		if lvlIdx == 0 {
			for _, sst := range lvlTables {
				if len(endCopy) > 0 && len(sst.minKey) > 0 && bytes.Compare(sst.minKey, endCopy) >= 0 {
					continue
				}
				if len(startCopy) > 0 && len(sst.maxKey) > 0 && bytes.Compare(sst.maxKey, startCopy) < 0 {
					continue
				}
				sst.incRef()
				it.pinnedTables = append(it.pinnedTables, sst)
				selections = append(selections, levelSelection{single: sst})
			}
			continue
		}

		// L1+: inline binary search first table with maxKey >= startCopy
		firstIdx := 0
		if len(startCopy) > 0 {
			lo, hi := 0, len(lvlTables)
			for lo < hi {
				mid := int(uint(lo+hi) >> 1)
				if len(lvlTables[mid].maxKey) == 0 || bytes.Compare(lvlTables[mid].maxKey, startCopy) >= 0 {
					hi = mid
				} else {
					lo = mid + 1
				}
			}
			firstIdx = lo
		}
		if firstIdx >= len(lvlTables) {
			continue
		}
		var singleFirst *SSTable
		var disjoint []*SSTable
		for i := firstIdx; i < len(lvlTables); i++ {
			sst := lvlTables[i]
			if len(endCopy) > 0 && len(sst.minKey) > 0 && bytes.Compare(sst.minKey, endCopy) >= 0 {
				break
			}
			sst.incRef()
			it.pinnedTables = append(it.pinnedTables, sst)
			if singleFirst == nil && disjoint == nil {
				singleFirst = sst
			} else {
				if disjoint == nil {
					disjoint = make([]*SSTable, 0, len(lvlTables)-firstIdx)
					disjoint = append(disjoint, singleFirst)
					singleFirst = nil
				}
				disjoint = append(disjoint, sst)
			}
		}
		if singleFirst != nil {
			selections = append(selections, levelSelection{single: singleFirst})
		} else if len(disjoint) > 0 {
			selections = append(selections, levelSelection{tables: disjoint})
		}
	}

	sourceOrder := 0
	memCur := it.allocCursor()
	initMemMergeCursor(memCur, mem, startCopy, endCopy, readSeq, sourceOrder)
	sourceOrder++
	if memCur.valid {
		it.heap = append(it.heap, memCur)
	}

	for _, sel := range selections {
		cur := it.allocCursor()
		var err error
		if sel.single != nil {
			err = initSSTSingleCursor(cur, e, sel.single, startCopy, endCopy, true, sourceOrder)
		} else {
			err = initSSTLevelCursor(cur, e, sel.tables, startCopy, endCopy, true, sourceOrder)
		}
		if err != nil {
			_ = it.Close()
			return nil, err
		}
		sourceOrder++
		if cur.valid {
			it.heap = append(it.heap, cur)
		}
	}
	heapInit(it.heap)
	it.advance()
	if it.err != nil {
		err := it.err
		_ = it.Close()
		return nil, err
	}
	return it, nil
}

func (it *Iterator) advance() {
	if it.err != nil {
		it.valid = false
		return
	}
	if it.eng != nil && it.eng.closedAtomic.Load() {
		it.err = ErrEngineClosed
		it.valid = false
		it.heap = nil
		return
	}

	for len(it.heap) > 0 {
		top := it.heap[0]
		cand := top.curr
		if len(it.endKey) > 0 && bytes.Compare(cand.Key, it.endKey) >= 0 {
			it.heap = nil
			it.valid = false
			return
		}
		if cand.SeqNum > it.readSeq {
			if err := advanceTopCursor(&it.heap); err != nil {
				it.err = err
				it.valid = false
				return
			}
			continue
		}

		// cand is the highest visible version (SeqNum <= readSeq) for cand.Key.
		// Copy into reusable scratch slices so Entry() clones once instead of twice.
		candSeq := cand.SeqNum
		candTomb := cand.Tombstone
		candExp := cand.ExpiresAtUnixNano
		dead := candTomb || (candExp > 0 && it.nowNano >= candExp)
		it.keyScratch = append(it.keyScratch[:0], cand.Key...)
		if !dead {
			if len(cand.Value) > 0 {
				it.valScratch = append(it.valScratch[:0], cand.Value...)
			} else {
				it.valScratch = it.valScratch[:0]
			}
		}

		for len(it.heap) > 0 && bytes.Equal(it.heap[0].curr.Key, it.keyScratch) {
			if err := advanceTopCursor(&it.heap); err != nil {
				it.err = err
				it.valid = false
				return
			}
		}

		if dead {
			continue
		}
		var currVal []byte
		if len(it.valScratch) > 0 {
			currVal = it.valScratch
		}
		it.curr = Entry{
			Key:               it.keyScratch,
			Value:             currVal,
			SeqNum:            candSeq,
			Tombstone:         false,
			ExpiresAtUnixNano: candExp,
		}
		it.valid = true
		return
	}

	it.valid = false
}

// Valid reports whether the iterator is currently positioned at a live entry.
func (it *Iterator) Valid() bool {
	return it != nil && it.valid && it.err == nil
}

// Next advances the iterator to the next live entry in ascending key order.
func (it *Iterator) Next() {
	if it == nil || !it.valid || it.err != nil {
		return
	}
	it.advance()
}

// Entry returns a defensive copy of the current live Entry.
func (it *Iterator) Entry() Entry {
	if it == nil || !it.valid {
		return Entry{}
	}
	return cloneEntry(it.curr)
}

// Err returns any I/O or corruption error encountered during iteration.
func (it *Iterator) Err() error {
	if it == nil {
		return nil
	}
	return it.err
}

// Close releases pinned MemTable and SSTable references held by the iterator.
func (it *Iterator) Close() error {
	if it == nil {
		return nil
	}
	it.closeOnce.Do(func() {
		it.valid = false
		it.heap = nil
		if it.pinnedMem != nil {
			it.pinnedMem.pinnedCount.Add(-1)
			it.pinnedMem = nil
		}
		for _, sst := range it.pinnedTables {
			sst.decRef()
		}
		it.pinnedTables = nil
	})
	return nil
}

var _ io.Closer = (*Iterator)(nil)

// Scan returns all live entries with keys in [startKey, endKey) in ascending lexicographical order.
// If endKey is nil/empty, scans to the end of the keyspace. If limit > 0, returns at most limit entries.
func (e *Engine) Scan(startKey, endKey []byte, limit int) ([]Entry, error) {
	it, err := e.NewIterator(startKey, endKey)
	if err != nil {
		return nil, err
	}
	defer func() { _ = it.Close() }()

	var out []Entry
	if limit > 0 && limit <= 256 {
		out = make([]Entry, 0, limit)
	}
	for it.Valid() {
		out = append(out, it.Entry())
		if limit > 0 && len(out) >= limit {
			break
		}
		it.Next()
	}
	if err := it.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// =============================================================================
// Point-in-Time MVCC Snapshot
// =============================================================================

// Snapshot provides an isolated point-in-time read view of the Engine at a fixed sequence number.
// Mutations, flushes, and compactions occurring after NewSnapshot() do not affect Snapshot reads.
type Snapshot struct {
	eng           *Engine
	seq           uint64
	createdAtNano int64
	mem           *MemTable
	levels        [][]*SSTable
	closedAtomic  atomic.Bool
	closeOnce     sync.Once
}

// NewSnapshot captures a consistent point-in-time read snapshot of the Engine.
func (e *Engine) NewSnapshot() *Snapshot {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed {
		s := &Snapshot{eng: e}
		s.closedAtomic.Store(true)
		return s
	}

	seq := e.seq.Load()
	nowNano := time.Now().UnixNano()
	e.mem.pinnedCount.Add(1)

	levelsSnap := make([][]*SSTable, len(e.levels))
	for i, lvl := range e.levels {
		if len(lvl) == 0 {
			continue
		}
		cp := make([]*SSTable, len(lvl))
		for j, sst := range lvl {
			sst.incRef()
			cp[j] = sst
		}
		levelsSnap[i] = cp
	}

	return &Snapshot{
		eng:           e,
		seq:           seq,
		createdAtNano: nowNano,
		mem:           e.mem,
		levels:        levelsSnap,
	}
}

// SeqNum returns the MVCC sequence watermark captured by the snapshot.
func (s *Snapshot) SeqNum() uint64 {
	if s == nil {
		return 0
	}
	return s.seq
}

// Get retrieves the value for key as of the snapshot's sequence number (SeqNum <= snapSeq).
func (s *Snapshot) Get(key []byte) ([]byte, bool, error) {
	if len(key) == 0 {
		return nil, false, ErrEmptyKey
	}
	if s == nil || s.closedAtomic.Load() || s.eng == nil || s.eng.closedAtomic.Load() {
		return nil, false, ErrEngineClosed
	}
	return s.eng.getFromView(key, s.seq, s.createdAtNano, s.mem, s.levels)
}

// NewIterator returns a streaming k-way merge iterator over [start, end) at the snapshot's sequence number.
func (s *Snapshot) NewIterator(start, end []byte) (*Iterator, error) {
	if s == nil || s.closedAtomic.Load() || s.eng == nil || s.eng.closedAtomic.Load() {
		return nil, ErrEngineClosed
	}
	return s.eng.buildIteratorFromView(start, end, s.seq, s.createdAtNano, s.mem, s.levels)
}

// Scan returns live entries in [start, end) visible at the snapshot's sequence number.
func (s *Snapshot) Scan(start, end []byte, limit int) ([]Entry, error) {
	it, err := s.NewIterator(start, end)
	if err != nil {
		return nil, err
	}
	defer func() { _ = it.Close() }()

	var out []Entry
	if limit > 0 && limit <= 256 {
		out = make([]Entry, 0, limit)
	}
	for it.Valid() {
		out = append(out, it.Entry())
		if limit > 0 && len(out) >= limit {
			break
		}
		it.Next()
	}
	if err := it.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ScanPrefix returns live entries matching prefix visible at the snapshot's sequence number.
func (s *Snapshot) ScanPrefix(prefix []byte, limit int) ([]Entry, error) {
	var endKey []byte
	if len(prefix) > 0 {
		endKey = prefixSuccessor(prefix)
	}
	return s.Scan(prefix, endKey, limit)
}

// Close releases pinned MemTable and SSTable references held by the snapshot.
func (s *Snapshot) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.closedAtomic.Store(true)
		if s.mem != nil {
			s.mem.pinnedCount.Add(-1)
			s.mem = nil
		}
		for _, lvl := range s.levels {
			for _, sst := range lvl {
				sst.decRef()
			}
		}
		s.levels = nil
	})
	return nil
}

var _ io.Closer = (*Snapshot)(nil)
