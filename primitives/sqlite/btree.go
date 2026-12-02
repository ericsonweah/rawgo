package sqlite

import (
	"encoding/binary"
	"fmt"
	"sort"
)

type tableLeafCell struct {
	rowid        int64
	payloadLen   int
	localPayload []byte
	overflowPage uint32
	raw          []byte
}

type tableInteriorCell struct {
	leftChild uint32
	key       int64
	raw       []byte
}

type indexCell struct {
	payloadLen   int
	localPayload []byte
	overflowPage uint32
	rawPayload   []byte // payload Portion inside cell (varint(len) + local + [ovf])
	keys         []Value
}

type indexInteriorCell struct {
	leftChild uint32
	entry     indexCell
	raw       []byte
}

type parsedBTreePage struct {
	pgno          uint32
	pageType      uint8
	firstFree     uint16
	cstart        int
	fragBytes     uint8
	rightChild    uint32
	tableLeaf     []tableLeafCell
	tableInterior []tableInteriorCell
	indexLeaf     []indexCell
	indexInterior []indexInteriorCell
}

func pageHeaderOffset(pgno uint32) int {
	if pgno == 1 {
		return HeaderSize
	}
	return 0
}

func btreeHeaderLen(pageType uint8) (int, error) {
	switch pageType {
	case PageTypeLeafTable, PageTypeLeafIndex:
		return 8, nil
	case PageTypeInteriorTable, PageTypeInteriorIndex:
		return 12, nil
	default:
		return 0, fmt.Errorf("%w: unknown b-tree page type 0x%02x", ErrCorruptPage, pageType)
	}
}

func (p *pager) initBTreeRootPage(pgno uint32, pageType uint8) error {
	ps := p.pageSize()
	usable := p.usableSize()
	buf := make([]byte, ps)
	hdrOff := pageHeaderOffset(pgno)
	if pgno == 1 {
		hb, err := p.txHeader.MarshalBinary()
		if err != nil {
			return err
		}
		copy(buf[0:HeaderSize], hb[:])
	}
	buf[hdrOff] = pageType
	binary.BigEndian.PutUint16(buf[hdrOff+1:hdrOff+3], 0)
	binary.BigEndian.PutUint16(buf[hdrOff+3:hdrOff+5], 0)
	cs := uint16(0)
	if usable < 65536 {
		cs = uint16(usable)
	}
	binary.BigEndian.PutUint16(buf[hdrOff+5:hdrOff+7], cs)
	buf[hdrOff+7] = 0
	return p.writePage(pgno, buf)
}

func (p *pager) parseBTreePage(pgno uint32, loadIndexKeys bool) (*parsedBTreePage, error) {
	buf, err := p.readPage(pgno)
	if err != nil {
		return nil, err
	}
	usable := p.usableSize()
	if usable > len(buf) {
		return nil, fmt.Errorf("%w: usable size %d exceeds page buffer %d", ErrCorruptPage, usable, len(buf))
	}
	hdrOff := pageHeaderOffset(pgno)
	pageType := buf[hdrOff]
	hdrLen, err := btreeHeaderLen(pageType)
	if err != nil {
		return nil, fmt.Errorf("page %d: %w", pgno, err)
	}

	firstFree := binary.BigEndian.Uint16(buf[hdrOff+1 : hdrOff+3])
	ncells := int(binary.BigEndian.Uint16(buf[hdrOff+3 : hdrOff+5]))
	rawCStart := int(binary.BigEndian.Uint16(buf[hdrOff+5 : hdrOff+7]))
	cstart := rawCStart
	if cstart == 0 {
		cstart = 65536
	}
	fragBytes := buf[hdrOff+7]
	var rightChild uint32
	if hdrLen == 12 {
		rightChild = binary.BigEndian.Uint32(buf[hdrOff+8 : hdrOff+12])
	}

	ptrStart := hdrOff + hdrLen
	ptrEnd := ptrStart + ncells*2
	if ptrEnd > usable || ptrEnd > cstart {
		return nil, fmt.Errorf("%w: page %d cell pointer array (%d..%d) overlaps content start %d",
			ErrCorruptPage, pgno, ptrStart, ptrEnd, cstart)
	}

	out := &parsedBTreePage{
		pgno:       pgno,
		pageType:   pageType,
		firstFree:  firstFree,
		cstart:     cstart,
		fragBytes:  fragBytes,
		rightChild: rightChild,
	}

	switch pageType {
	case PageTypeLeafTable:
		out.tableLeaf = make([]tableLeafCell, ncells)
		for i := 0; i < ncells; i++ {
			off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
			if off < cstart || off >= usable {
				return nil, fmt.Errorf("%w: page %d cell %d offset %d out of bounds [%d..%d)", ErrCorruptPage, pgno, i, off, cstart, usable)
			}
			pLenU64, n1 := GetVarint(buf[off:usable])
			if n1 == 0 {
				return nil, fmt.Errorf("%w: page %d cell %d bad payload length varint", ErrCorruptPage, pgno, i)
			}
			rowidU64, n2 := GetVarint(buf[off+n1 : usable])
			if n2 == 0 {
				return nil, fmt.Errorf("%w: page %d cell %d bad rowid varint", ErrCorruptPage, pgno, i)
			}
			pLen := int(pLenU64)
			localLen := localPayloadSize(pLen, usable, false)
			bodyOff := off + n1 + n2
			cellEnd := bodyOff + localLen
			var ovf uint32
			if pLen > localLen {
				if cellEnd+4 > usable {
					return nil, fmt.Errorf("%w: page %d cell %d overflow pointer out of bounds", ErrCorruptPage, pgno, i)
				}
				ovf = binary.BigEndian.Uint32(buf[cellEnd : cellEnd+4])
				cellEnd += 4
			} else if cellEnd > usable {
				return nil, fmt.Errorf("%w: page %d cell %d payload out of bounds", ErrCorruptPage, pgno, i)
			}
			localCopy := make([]byte, localLen)
			copy(localCopy, buf[bodyOff:bodyOff+localLen])
			rawCopy := make([]byte, cellEnd-off)
			copy(rawCopy, buf[off:cellEnd])
			out.tableLeaf[i] = tableLeafCell{
				rowid:        int64(rowidU64),
				payloadLen:   pLen,
				localPayload: localCopy,
				overflowPage: ovf,
				raw:          rawCopy,
			}
		}

	case PageTypeInteriorTable:
		out.tableInterior = make([]tableInteriorCell, ncells)
		for i := 0; i < ncells; i++ {
			off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
			if off < cstart || off+5 > usable {
				return nil, fmt.Errorf("%w: page %d interior cell %d offset %d out of bounds", ErrCorruptPage, pgno, i, off)
			}
			left := binary.BigEndian.Uint32(buf[off : off+4])
			keyU64, n1 := GetVarint(buf[off+4 : usable])
			if n1 == 0 {
				return nil, fmt.Errorf("%w: page %d interior cell %d bad key varint", ErrCorruptPage, pgno, i)
			}
			rawCopy := make([]byte, 4+n1)
			copy(rawCopy, buf[off:off+4+n1])
			out.tableInterior[i] = tableInteriorCell{
				leftChild: left,
				key:       int64(keyU64),
				raw:       rawCopy,
			}
		}

	case PageTypeLeafIndex:
		out.indexLeaf = make([]indexCell, ncells)
		for i := 0; i < ncells; i++ {
			off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
			if off < cstart || off >= usable {
				return nil, fmt.Errorf("%w: page %d index cell %d offset %d out of bounds", ErrCorruptPage, pgno, i, off)
			}
			ic, _, err := p.decodeIndexCellAt(buf, off, usable, loadIndexKeys)
			if err != nil {
				return nil, err
			}
			out.indexLeaf[i] = ic
		}

	case PageTypeInteriorIndex:
		out.indexInterior = make([]indexInteriorCell, ncells)
		for i := 0; i < ncells; i++ {
			off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
			if off < cstart || off+4 >= usable {
				return nil, fmt.Errorf("%w: page %d interior index cell %d offset %d out of bounds", ErrCorruptPage, pgno, i, off)
			}
			left := binary.BigEndian.Uint32(buf[off : off+4])
			ic, nBytes, err := p.decodeIndexCellAt(buf, off+4, usable, loadIndexKeys)
			if err != nil {
				return nil, err
			}
			rawCopy := make([]byte, 4+nBytes)
			copy(rawCopy, buf[off:off+4+nBytes])
			out.indexInterior[i] = indexInteriorCell{
				leftChild: left,
				entry:     ic,
				raw:       rawCopy,
			}
		}
	}

	return out, nil
}

func (p *pager) decodeIndexCellAt(buf []byte, off int, usable int, loadKeys bool) (indexCell, int, error) {
	pLenU64, n1 := GetVarint(buf[off:usable])
	if n1 == 0 {
		return indexCell{}, 0, fmt.Errorf("%w: bad index payload varint", ErrCorruptPage)
	}
	pLen := int(pLenU64)
	localLen := localPayloadSize(pLen, usable, true)
	bodyOff := off + n1
	cellEnd := bodyOff + localLen
	var ovf uint32
	if pLen > localLen {
		if cellEnd+4 > usable {
			return indexCell{}, 0, fmt.Errorf("%w: index overflow pointer out of bounds", ErrCorruptPage)
		}
		ovf = binary.BigEndian.Uint32(buf[cellEnd : cellEnd+4])
		cellEnd += 4
	} else if cellEnd > usable {
		return indexCell{}, 0, fmt.Errorf("%w: index payload out of bounds", ErrCorruptPage)
	}
	localCopy := make([]byte, localLen)
	copy(localCopy, buf[bodyOff:bodyOff+localLen])
	rawPayload := make([]byte, cellEnd-off)
	copy(rawPayload, buf[off:cellEnd])

	ic := indexCell{
		payloadLen:   pLen,
		localPayload: localCopy,
		overflowPage: ovf,
		rawPayload:   rawPayload,
	}
	if loadKeys {
		full, err := p.readFullPayload(localCopy, pLen, ovf)
		if err != nil {
			return indexCell{}, 0, err
		}
		keys, err := DecodeRecord(full)
		if err != nil {
			return indexCell{}, 0, err
		}
		ic.keys = keys
	}
	return ic, cellEnd - off, nil
}

func cellAllocBytes(raw []byte) int {
	if len(raw) < 4 {
		return 4
	}
	return len(raw)
}

func (p *pager) rawCellsFit(pgno uint32, pageType uint8, rawCells [][]byte) bool {
	hdrOff := pageHeaderOffset(pgno)
	hdrLen, _ := btreeHeaderLen(pageType)
	avail := p.usableSize() - hdrOff - hdrLen
	needed := 2 * len(rawCells)
	for _, c := range rawCells {
		needed += cellAllocBytes(c)
	}
	return needed <= avail
}

func (p *pager) writeRawCellsPage(pgno uint32, pageType uint8, rightChild uint32, rawCells [][]byte) error {
	ps := p.pageSize()
	usable := p.usableSize()
	hdrOff := pageHeaderOffset(pgno)
	hdrLen, err := btreeHeaderLen(pageType)
	if err != nil {
		return err
	}

	buf := make([]byte, ps)
	if pgno == 1 {
		hb, err := p.txHeader.MarshalBinary()
		if err != nil {
			return err
		}
		copy(buf[0:HeaderSize], hb[:])
	}

	cursor := usable
	ptrStart := hdrOff + hdrLen
	for i, c := range rawCells {
		alloc := cellAllocBytes(c)
		cursor -= alloc
		if cursor < ptrStart+2*len(rawCells) {
			return fmt.Errorf("sqlite: internal page overflow writing page %d", pgno)
		}
		copy(buf[cursor:cursor+len(c)], c)
		binary.BigEndian.PutUint16(buf[ptrStart+2*i:ptrStart+2*i+2], uint16(cursor))
	}

	buf[hdrOff] = pageType
	binary.BigEndian.PutUint16(buf[hdrOff+1:hdrOff+3], 0)
	binary.BigEndian.PutUint16(buf[hdrOff+3:hdrOff+5], uint16(len(rawCells)))
	cs := uint16(0)
	if cursor < 65536 {
		cs = uint16(cursor)
	}
	binary.BigEndian.PutUint16(buf[hdrOff+5:hdrOff+7], cs)
	buf[hdrOff+7] = 0
	if hdrLen == 12 {
		binary.BigEndian.PutUint32(buf[hdrOff+8:hdrOff+12], rightChild)
	}

	return p.writePage(pgno, buf)
}

func (p *pager) buildTableLeafCell(rowid int64, payload []byte) (tableLeafCell, error) {
	usable := p.usableSize()
	localLen := localPayloadSize(len(payload), usable, false)
	var ovf uint32
	if len(payload) > localLen {
		var err error
		ovf, err = p.writeOverflowChain(payload[localLen:])
		if err != nil {
			return tableLeafCell{}, err
		}
	}
	raw := make([]byte, 0, 18+localLen+4)
	raw = AppendVarint(raw, uint64(len(payload)))
	raw = AppendVarint(raw, uint64(rowid))
	raw = append(raw, payload[:localLen]...)
	if ovf != 0 {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], ovf)
		raw = append(raw, b[:]...)
	}
	localCopy := make([]byte, localLen)
	copy(localCopy, payload[:localLen])
	return tableLeafCell{
		rowid:        rowid,
		payloadLen:   len(payload),
		localPayload: localCopy,
		overflowPage: ovf,
		raw:          raw,
	}, nil
}

func buildTableInteriorCell(leftChild uint32, key int64) tableInteriorCell {
	raw := make([]byte, 4, 13)
	binary.BigEndian.PutUint32(raw[0:4], leftChild)
	raw = AppendVarint(raw, uint64(key))
	return tableInteriorCell{
		leftChild: leftChild,
		key:       key,
		raw:       raw,
	}
}

func (p *pager) buildIndexCell(keys []Value) (indexCell, error) {
	payload := EncodeRecord(keys)
	usable := p.usableSize()
	localLen := localPayloadSize(len(payload), usable, true)
	var ovf uint32
	if len(payload) > localLen {
		var err error
		ovf, err = p.writeOverflowChain(payload[localLen:])
		if err != nil {
			return indexCell{}, err
		}
	}
	rawPayload := make([]byte, 0, 9+localLen+4)
	rawPayload = AppendVarint(rawPayload, uint64(len(payload)))
	rawPayload = append(rawPayload, payload[:localLen]...)
	if ovf != 0 {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], ovf)
		rawPayload = append(rawPayload, b[:]...)
	}
	localCopy := make([]byte, localLen)
	copy(localCopy, payload[:localLen])
	keysCopy := make([]Value, len(keys))
	copy(keysCopy, keys)
	return indexCell{
		payloadLen:   len(payload),
		localPayload: localCopy,
		overflowPage: ovf,
		rawPayload:   rawPayload,
		keys:         keysCopy,
	}, nil
}

func buildIndexInteriorCell(leftChild uint32, entry indexCell) indexInteriorCell {
	raw := make([]byte, 4+len(entry.rawPayload))
	binary.BigEndian.PutUint32(raw[0:4], leftChild)
	copy(raw[4:], entry.rawPayload)
	return indexInteriorCell{
		leftChild: leftChild,
		entry:     entry,
		raw:       raw,
	}
}

// ============================================================================
// Table B+Tree Operations (0x0d Leaf, 0x05 Interior)
// ============================================================================

type btreeVisitedSet struct {
	inline   [32]uint32
	count    int
	overflow map[uint32]bool
}

func (v *btreeVisitedSet) add(pgno uint32) bool {
	if v.overflow != nil {
		if v.overflow[pgno] {
			return false
		}
		v.overflow[pgno] = true
		return true
	}
	for i := 0; i < v.count; i++ {
		if v.inline[i] == pgno {
			return false
		}
	}
	if v.count < len(v.inline) {
		v.inline[v.count] = pgno
		v.count++
		return true
	}
	v.overflow = make(map[uint32]bool, 64)
	for i := 0; i < v.count; i++ {
		v.overflow[v.inline[i]] = true
	}
	v.overflow[pgno] = true
	return true
}

func (p *pager) tableGet(rootPg uint32, rowid int64) ([]byte, bool, error) {
	return p.tableGetInternal(rootPg, rowid, true)
}

// tableGetBorrowed returns a read-only payload slice borrowed directly from the page cache
// when no overflow chain is involved (callers must not mutate the returned slice).
func (p *pager) tableGetBorrowed(rootPg uint32, rowid int64) ([]byte, bool, error) {
	return p.tableGetInternal(rootPg, rowid, false)
}

func (p *pager) tableGetInternal(rootPg uint32, rowid int64, copyLocal bool) ([]byte, bool, error) {
	if rootPg > 1 {
		p.tableLookups.Add(1)
	}
	usable := p.usableSize()
	cur := rootPg
	for steps := uint32(0); steps <= p.currentPageCount(); steps++ {
		buf, err := p.readPage(cur)
		if err != nil {
			return nil, false, err
		}
		if usable > len(buf) {
			return nil, false, fmt.Errorf("%w: usable size %d exceeds page buffer %d", ErrCorruptPage, usable, len(buf))
		}
		hdrOff := pageHeaderOffset(cur)
		pageType := buf[hdrOff]
		hdrLen, err := btreeHeaderLen(pageType)
		if err != nil {
			return nil, false, fmt.Errorf("page %d: %w", cur, err)
		}
		ncells := int(binary.BigEndian.Uint16(buf[hdrOff+3 : hdrOff+5]))
		cstart := int(binary.BigEndian.Uint16(buf[hdrOff+5 : hdrOff+7]))
		if cstart == 0 {
			cstart = 65536
		}
		ptrStart := hdrOff + hdrLen
		ptrEnd := ptrStart + ncells*2
		if ptrEnd > usable || ptrEnd > cstart {
			return nil, false, fmt.Errorf("%w: page %d cell pointer array (%d..%d) overlaps content start %d",
				ErrCorruptPage, cur, ptrStart, ptrEnd, cstart)
		}

		switch pageType {
		case PageTypeLeafTable:
			// Zero-alloc binary search directly over the 2-byte cell pointer array!
			lo, hi := 0, ncells
			for lo < hi {
				mid := int(uint(lo+hi) >> 1)
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*mid : ptrStart+2*mid+2]))
				if off < cstart || off >= usable {
					return nil, false, fmt.Errorf("%w: page %d cell %d offset %d out of bounds [%d..%d)", ErrCorruptPage, cur, mid, off, cstart, usable)
				}
				_, n1 := GetVarint(buf[off:usable])
				if n1 == 0 {
					return nil, false, fmt.Errorf("%w: page %d cell %d bad payload length varint", ErrCorruptPage, cur, mid)
				}
				rowidU64, n2 := GetVarint(buf[off+n1 : usable])
				if n2 == 0 {
					return nil, false, fmt.Errorf("%w: page %d cell %d bad rowid varint", ErrCorruptPage, cur, mid)
				}
				if int64(rowidU64) < rowid {
					lo = mid + 1
				} else {
					hi = mid
				}
			}
			if lo < ncells {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*lo : ptrStart+2*lo+2]))
				if off < cstart || off >= usable {
					return nil, false, fmt.Errorf("%w: page %d cell %d offset %d out of bounds [%d..%d)", ErrCorruptPage, cur, lo, off, cstart, usable)
				}
				pLenU64, n1 := GetVarint(buf[off:usable])
				if n1 == 0 {
					return nil, false, fmt.Errorf("%w: page %d cell %d bad payload length varint", ErrCorruptPage, cur, lo)
				}
				rowidU64, n2 := GetVarint(buf[off+n1 : usable])
				if n2 == 0 {
					return nil, false, fmt.Errorf("%w: page %d cell %d bad rowid varint", ErrCorruptPage, cur, lo)
				}
				if int64(rowidU64) == rowid {
					pLen := int(pLenU64)
					localLen := localPayloadSize(pLen, usable, false)
					bodyOff := off + n1 + n2
					cellEnd := bodyOff + localLen
					var ovf uint32
					if pLen > localLen {
						if cellEnd+4 > usable {
							return nil, false, fmt.Errorf("%w: page %d cell %d overflow pointer out of bounds", ErrCorruptPage, cur, lo)
						}
						ovf = binary.BigEndian.Uint32(buf[cellEnd : cellEnd+4])
					} else if cellEnd > usable {
						return nil, false, fmt.Errorf("%w: page %d cell %d payload out of bounds", ErrCorruptPage, cur, lo)
					}
					if ovf == 0 {
						if !copyLocal {
							return buf[bodyOff : bodyOff+localLen], true, nil
						}
						cp := make([]byte, localLen)
						copy(cp, buf[bodyOff:bodyOff+localLen])
						return cp, true, nil
					}
					full, err := p.readFullPayload(buf[bodyOff:bodyOff+localLen], pLen, ovf)
					if err != nil {
						return nil, false, err
					}
					return full, true, nil
				}
			}
			return nil, false, nil

		case PageTypeInteriorTable:
			rightChild := binary.BigEndian.Uint32(buf[hdrOff+8 : hdrOff+12])
			lo, hi := 0, ncells
			for lo < hi {
				mid := int(uint(lo+hi) >> 1)
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*mid : ptrStart+2*mid+2]))
				if off < cstart || off+5 > usable {
					return nil, false, fmt.Errorf("%w: page %d interior cell %d offset %d out of bounds", ErrCorruptPage, cur, mid, off)
				}
				keyU64, n1 := GetVarint(buf[off+4 : usable])
				if n1 == 0 {
					return nil, false, fmt.Errorf("%w: page %d interior cell %d bad key varint", ErrCorruptPage, cur, mid)
				}
				if rowid <= int64(keyU64) {
					hi = mid
				} else {
					lo = mid + 1
				}
			}
			if lo < ncells {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*lo : ptrStart+2*lo+2]))
				if off < cstart || off+5 > usable {
					return nil, false, fmt.Errorf("%w: page %d interior cell %d offset %d out of bounds", ErrCorruptPage, cur, lo, off)
				}
				cur = binary.BigEndian.Uint32(buf[off : off+4])
			} else {
				cur = rightChild
			}

		default:
			return nil, false, fmt.Errorf("%w: unexpected page type 0x%02x in table tree", ErrCorruptPage, pageType)
		}
	}
	return nil, false, fmt.Errorf("%w: cycle detected in table b-tree", ErrCorruptPage)
}

func (p *pager) tableMaxRowID(rootPg uint32) (int64, bool, error) {
	usable := p.usableSize()
	cur := rootPg
	for steps := uint32(0); steps <= p.currentPageCount(); steps++ {
		buf, err := p.readPage(cur)
		if err != nil {
			return 0, false, err
		}
		if usable > len(buf) {
			return 0, false, fmt.Errorf("%w: usable size %d exceeds page buffer %d", ErrCorruptPage, usable, len(buf))
		}
		hdrOff := pageHeaderOffset(cur)
		pageType := buf[hdrOff]
		hdrLen, err := btreeHeaderLen(pageType)
		if err != nil {
			return 0, false, fmt.Errorf("page %d: %w", cur, err)
		}
		ncells := int(binary.BigEndian.Uint16(buf[hdrOff+3 : hdrOff+5]))
		cstart := int(binary.BigEndian.Uint16(buf[hdrOff+5 : hdrOff+7]))
		if cstart == 0 {
			cstart = 65536
		}
		ptrStart := hdrOff + hdrLen
		ptrEnd := ptrStart + ncells*2
		if ptrEnd > usable || ptrEnd > cstart {
			return 0, false, fmt.Errorf("%w: page %d cell pointer array (%d..%d) overlaps content start %d",
				ErrCorruptPage, cur, ptrStart, ptrEnd, cstart)
		}
		switch pageType {
		case PageTypeLeafTable:
			if ncells == 0 {
				return 0, false, nil
			}
			lastIdx := ncells - 1
			off := int(binary.BigEndian.Uint16(buf[ptrStart+2*lastIdx : ptrStart+2*lastIdx+2]))
			if off < cstart || off >= usable {
				return 0, false, fmt.Errorf("%w: page %d cell %d offset %d out of bounds", ErrCorruptPage, cur, lastIdx, off)
			}
			_, n1 := GetVarint(buf[off:usable])
			if n1 == 0 {
				return 0, false, fmt.Errorf("%w: page %d cell %d bad payload length varint", ErrCorruptPage, cur, lastIdx)
			}
			rowidU64, n2 := GetVarint(buf[off+n1 : usable])
			if n2 == 0 {
				return 0, false, fmt.Errorf("%w: page %d cell %d bad rowid varint", ErrCorruptPage, cur, lastIdx)
			}
			return int64(rowidU64), true, nil
		case PageTypeInteriorTable:
			cur = binary.BigEndian.Uint32(buf[hdrOff+8 : hdrOff+12])
		default:
			return 0, false, fmt.Errorf("%w: unexpected page type 0x%02x in table tree", ErrCorruptPage, pageType)
		}
	}
	return 0, false, fmt.Errorf("%w: cycle detected in table b-tree", ErrCorruptPage)
}

func (p *pager) tableCountCells(rootPg uint32) (int64, error) {
	usable := p.usableSize()
	var visited btreeVisitedSet
	var total int64
	var walk func(pgno uint32) error
	walk = func(pgno uint32) error {
		if !visited.add(pgno) {
			return fmt.Errorf("%w: cycle at page %d", ErrCorruptPage, pgno)
		}
		buf, err := p.readPage(pgno)
		if err != nil {
			return err
		}
		if usable > len(buf) {
			return fmt.Errorf("%w: usable size %d exceeds page buffer %d", ErrCorruptPage, usable, len(buf))
		}
		hdrOff := pageHeaderOffset(pgno)
		pageType := buf[hdrOff]
		hdrLen, err := btreeHeaderLen(pageType)
		if err != nil {
			return fmt.Errorf("page %d: %w", pgno, err)
		}
		ncells := int(binary.BigEndian.Uint16(buf[hdrOff+3 : hdrOff+5]))
		cstart := int(binary.BigEndian.Uint16(buf[hdrOff+5 : hdrOff+7]))
		if cstart == 0 {
			cstart = 65536
		}
		ptrStart := hdrOff + hdrLen
		ptrEnd := ptrStart + ncells*2
		if ptrEnd > usable || ptrEnd > cstart {
			return fmt.Errorf("%w: page %d cell pointer array (%d..%d) overlaps content start %d",
				ErrCorruptPage, pgno, ptrStart, ptrEnd, cstart)
		}
		switch pageType {
		case PageTypeLeafTable:
			total += int64(ncells)
			return nil
		case PageTypeInteriorTable:
			rightChild := binary.BigEndian.Uint32(buf[hdrOff+8 : hdrOff+12])
			for i := 0; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				if off < cstart || off+5 > usable {
					return fmt.Errorf("%w: page %d interior cell %d offset %d out of bounds", ErrCorruptPage, pgno, i, off)
				}
				left := binary.BigEndian.Uint32(buf[off : off+4])
				if err := walk(left); err != nil {
					return err
				}
			}
			return walk(rightChild)
		default:
			return fmt.Errorf("%w: unexpected page type 0x%02x in table count", ErrCorruptPage, pageType)
		}
	}
	if err := walk(rootPg); err != nil {
		return 0, err
	}
	return total, nil
}

// tableScanBorrowed iterates a table B-Tree in rowid order without allocating parsedBTreePage
// or copying local cell payloads (callers must not mutate payload).
func (p *pager) tableScanBorrowed(rootPg uint32, fn func(rowid int64, payload []byte) (bool, error)) error {
	usable := p.usableSize()
	var visited btreeVisitedSet
	var walk func(pgno uint32) (bool, error)
	walk = func(pgno uint32) (bool, error) {
		if !visited.add(pgno) {
			return false, fmt.Errorf("%w: cycle at page %d", ErrCorruptPage, pgno)
		}
		if rootPg > 1 {
			p.tableLookups.Add(1)
		}
		buf, err := p.readPage(pgno)
		if err != nil {
			return false, err
		}
		if usable > len(buf) {
			return false, fmt.Errorf("%w: usable size %d exceeds page buffer %d", ErrCorruptPage, usable, len(buf))
		}
		hdrOff := pageHeaderOffset(pgno)
		pageType := buf[hdrOff]
		hdrLen, err := btreeHeaderLen(pageType)
		if err != nil {
			return false, fmt.Errorf("page %d: %w", pgno, err)
		}
		ncells := int(binary.BigEndian.Uint16(buf[hdrOff+3 : hdrOff+5]))
		cstart := int(binary.BigEndian.Uint16(buf[hdrOff+5 : hdrOff+7]))
		if cstart == 0 {
			cstart = 65536
		}
		ptrStart := hdrOff + hdrLen
		ptrEnd := ptrStart + ncells*2
		if ptrEnd > usable || ptrEnd > cstart {
			return false, fmt.Errorf("%w: page %d cell pointer array (%d..%d) overlaps content start %d",
				ErrCorruptPage, pgno, ptrStart, ptrEnd, cstart)
		}
		switch pageType {
		case PageTypeLeafTable:
			for i := 0; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				if off < cstart || off >= usable {
					return false, fmt.Errorf("%w: page %d cell %d offset %d out of bounds [%d..%d)", ErrCorruptPage, pgno, i, off, cstart, usable)
				}
				pLenU64, n1 := GetVarint(buf[off:usable])
				if n1 == 0 {
					return false, fmt.Errorf("%w: page %d cell %d bad payload length varint", ErrCorruptPage, pgno, i)
				}
				rowidU64, n2 := GetVarint(buf[off+n1 : usable])
				if n2 == 0 {
					return false, fmt.Errorf("%w: page %d cell %d bad rowid varint", ErrCorruptPage, pgno, i)
				}
				pLen := int(pLenU64)
				localLen := localPayloadSize(pLen, usable, false)
				bodyOff := off + n1 + n2
				cellEnd := bodyOff + localLen
				var full []byte
				if pLen > localLen {
					if cellEnd+4 > usable {
						return false, fmt.Errorf("%w: page %d cell %d overflow pointer out of bounds", ErrCorruptPage, pgno, i)
					}
					ovf := binary.BigEndian.Uint32(buf[cellEnd : cellEnd+4])
					var rErr error
					full, rErr = p.readFullPayload(buf[bodyOff:bodyOff+localLen], pLen, ovf)
					if rErr != nil {
						return false, rErr
					}
				} else {
					if cellEnd > usable {
						return false, fmt.Errorf("%w: page %d cell %d payload out of bounds", ErrCorruptPage, pgno, i)
					}
					full = buf[bodyOff:cellEnd]
				}
				cont, err := fn(int64(rowidU64), full)
				if err != nil || !cont {
					return cont, err
				}
			}
			return true, nil
		case PageTypeInteriorTable:
			rightChild := binary.BigEndian.Uint32(buf[hdrOff+8 : hdrOff+12])
			for i := 0; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				if off < cstart || off+5 > usable {
					return false, fmt.Errorf("%w: page %d interior cell %d offset %d out of bounds", ErrCorruptPage, pgno, i, off)
				}
				left := binary.BigEndian.Uint32(buf[off : off+4])
				if _, n1 := GetVarint(buf[off+4 : usable]); n1 == 0 {
					return false, fmt.Errorf("%w: page %d interior cell %d bad key varint", ErrCorruptPage, pgno, i)
				}
				cont, err := walk(left)
				if err != nil || !cont {
					return cont, err
				}
			}
			return walk(rightChild)
		default:
			return false, fmt.Errorf("%w: unexpected page type 0x%02x in table scan", ErrCorruptPage, pageType)
		}
	}
	_, err := walk(rootPg)
	return err
}

func (p *pager) tableScan(rootPg uint32, fn func(rowid int64, payload []byte) (bool, error)) error {
	visited := make(map[uint32]bool)
	var walk func(pgno uint32) (bool, error)
	walk = func(pgno uint32) (bool, error) {
		if visited[pgno] {
			return false, fmt.Errorf("%w: cycle at page %d", ErrCorruptPage, pgno)
		}
		visited[pgno] = true
		if rootPg > 1 {
			p.tableLookups.Add(1)
		}
		pg, err := p.parseBTreePage(pgno, false)
		if err != nil {
			return false, err
		}
		switch pg.pageType {
		case PageTypeLeafTable:
			for _, c := range pg.tableLeaf {
				full, err := p.readFullPayload(c.localPayload, c.payloadLen, c.overflowPage)
				if err != nil {
					return false, err
				}
				cont, err := fn(c.rowid, full)
				if err != nil || !cont {
					return cont, err
				}
			}
			return true, nil
		case PageTypeInteriorTable:
			for _, c := range pg.tableInterior {
				cont, err := walk(c.leftChild)
				if err != nil || !cont {
					return cont, err
				}
			}
			return walk(pg.rightChild)
		default:
			return false, fmt.Errorf("%w: unexpected page type 0x%02x in table scan", ErrCorruptPage, pg.pageType)
		}
	}
	_, err := walk(rootPg)
	return err
}

func partitionTableLeafCells(cells []tableLeafCell, leafAvail int) [][]tableLeafCell {
	total := 0
	for _, c := range cells {
		total += 2 + cellAllocBytes(c.raw)
	}
	// Try clean balanced 2-way split first (covers >99.9% of cases).
	if len(cells) >= 2 {
		bestMid := -1
		bestDiff := total + 1
		leftBytes := 0
		for i := 0; i < len(cells)-1; i++ {
			leftBytes += 2 + cellAllocBytes(cells[i].raw)
			rightBytes := total - leftBytes
			if leftBytes <= leafAvail && rightBytes <= leafAvail {
				diff := leftBytes - rightBytes
				if diff < 0 {
					diff = -diff
				}
				if diff < bestDiff {
					bestDiff = diff
					bestMid = i + 1
				}
			}
		}
		if bestMid > 0 {
			return [][]tableLeafCell{cells[:bestMid], cells[bestMid:]}
		}
	}
	// Fallback k-way greedy partition (e.g., 3-way split when ~3KB cells sit in the middle).
	var chunks [][]tableLeafCell
	cur := make([]tableLeafCell, 0, len(cells))
	curBytes := 0
	for _, c := range cells {
		need := 2 + cellAllocBytes(c.raw)
		if len(cur) > 0 && curBytes+need > leafAvail {
			chunks = append(chunks, cur)
			cur = make([]tableLeafCell, 0, len(cells))
			curBytes = 0
		}
		cur = append(cur, c)
		curBytes += need
	}
	if len(cur) > 0 {
		chunks = append(chunks, cur)
	}
	return chunks
}

func (p *pager) tableInsert(rootPg uint32, rowid int64, payload []byte, replace bool) (bool, error) {
	_, _, replaced, err := p.insertTableNode(rootPg, true, rowid, payload, replace)
	return replaced, err
}

func (p *pager) insertTableNode(pgno uint32, isRoot bool, rowid int64, payload []byte, replace bool) ([]uint32, []int64, bool, error) {
	pg, err := p.parseBTreePage(pgno, false)
	if err != nil {
		return nil, nil, false, err
	}

	switch pg.pageType {
	case PageTypeLeafTable:
		cells := pg.tableLeaf
		idx := sort.Search(len(cells), func(i int) bool {
			return cells[i].rowid >= rowid
		})
		replaced := false
		if idx < len(cells) && cells[idx].rowid == rowid {
			if !replace {
				return nil, nil, false, fmt.Errorf("%w: UNIQUE constraint failed: rowid %d", ErrConstraint, rowid)
			}
			if cells[idx].overflowPage != 0 {
				if err := p.freeOverflowChain(cells[idx].overflowPage); err != nil {
					return nil, nil, false, err
				}
			}
			newCell, err := p.buildTableLeafCell(rowid, payload)
			if err != nil {
				return nil, nil, false, err
			}
			cells[idx] = newCell
			replaced = true
		} else {
			newCell, err := p.buildTableLeafCell(rowid, payload)
			if err != nil {
				return nil, nil, false, err
			}
			cells = append(cells, tableLeafCell{})
			copy(cells[idx+1:], cells[idx:])
			cells[idx] = newCell
		}

		raws := make([][]byte, len(cells))
		for i := range cells {
			raws[i] = cells[i].raw
		}
		if p.rawCellsFit(pgno, PageTypeLeafTable, raws) {
			if err := p.writeRawCellsPage(pgno, PageTypeLeafTable, 0, raws); err != nil {
				return nil, nil, false, err
			}
			return nil, nil, replaced, nil
		}

		// Split leaf into k chunks (each fitting on a non-Page-1 leaf).
		leafAvail := p.usableSize() - 8
		chunks := partitionTableLeafCells(cells, leafAvail)
		dividers := make([]int64, len(chunks)-1)
		for i := 0; i < len(chunks)-1; i++ {
			ch := chunks[i]
			dividers[i] = ch[len(ch)-1].rowid
		}

		if isRoot {
			childPages := make([]uint32, len(chunks))
			for i, ch := range chunks {
				cp, err := p.allocPage()
				if err != nil {
					return nil, nil, false, err
				}
				childPages[i] = cp
				chRaws := make([][]byte, len(ch))
				for j := range ch {
					chRaws[j] = ch[j].raw
				}
				if err := p.writeRawCellsPage(cp, PageTypeLeafTable, 0, chRaws); err != nil {
					return nil, nil, false, err
				}
			}
			rootCells := make([][]byte, len(dividers))
			for i, div := range dividers {
				ic := buildTableInteriorCell(childPages[i], div)
				rootCells[i] = ic.raw
			}
			if err := p.writeRawCellsPage(pgno, PageTypeInteriorTable, childPages[len(childPages)-1], rootCells); err != nil {
				return nil, nil, false, err
			}
			return nil, nil, replaced, nil
		}

		outPages := make([]uint32, len(chunks))
		outPages[0] = pgno
		for i := 1; i < len(chunks); i++ {
			cp, err := p.allocPage()
			if err != nil {
				return nil, nil, false, err
			}
			outPages[i] = cp
		}
		for i, ch := range chunks {
			chRaws := make([][]byte, len(ch))
			for j := range ch {
				chRaws[j] = ch[j].raw
			}
			if err := p.writeRawCellsPage(outPages[i], PageTypeLeafTable, 0, chRaws); err != nil {
				return nil, nil, false, err
			}
		}
		return outPages, dividers, replaced, nil

	case PageTypeInteriorTable:
		icells := pg.tableInterior
		slot := sort.Search(len(icells), func(i int) bool {
			return rowid <= icells[i].key
		})
		childPg := pg.rightChild
		if slot < len(icells) {
			childPg = icells[slot].leftChild
		}
		subPages, subDivs, replaced, err := p.insertTableNode(childPg, false, rowid, payload, replace)
		if err != nil || len(subPages) == 0 {
			return nil, nil, replaced, err
		}

		// Rebuild children (N+1) and keys (N), splicing subPages and subDivs at slot.
		oldChildren := make([]uint32, len(icells)+1)
		oldKeys := make([]int64, len(icells))
		for i, c := range icells {
			oldChildren[i] = c.leftChild
			oldKeys[i] = c.key
		}
		oldChildren[len(icells)] = pg.rightChild

		newChildren := make([]uint32, 0, len(oldChildren)+len(subPages)-1)
		newChildren = append(newChildren, oldChildren[:slot]...)
		newChildren = append(newChildren, subPages...)
		newChildren = append(newChildren, oldChildren[slot+1:]...)

		newKeys := make([]int64, 0, len(oldKeys)+len(subDivs))
		newKeys = append(newKeys, oldKeys[:slot]...)
		newKeys = append(newKeys, subDivs...)
		newKeys = append(newKeys, oldKeys[slot:]...)

		built := make([]tableInteriorCell, len(newKeys))
		raws := make([][]byte, len(newKeys))
		for i := range newKeys {
			built[i] = buildTableInteriorCell(newChildren[i], newKeys[i])
			raws[i] = built[i].raw
		}
		newRight := newChildren[len(newChildren)-1]

		if p.rawCellsFit(pgno, PageTypeInteriorTable, raws) {
			if err := p.writeRawCellsPage(pgno, PageTypeInteriorTable, newRight, raws); err != nil {
				return nil, nil, false, err
			}
			return nil, nil, replaced, nil
		}

		// Split interior node at midpoint.
		mid := len(newKeys) / 2
		promKey := newKeys[mid]
		leftRaws := raws[:mid]
		leftRight := newChildren[mid]
		rightRaws := raws[mid+1:]
		rightRight := newRight

		if isRoot {
			leftPg, err := p.allocPage()
			if err != nil {
				return nil, nil, false, err
			}
			rightPg, err := p.allocPage()
			if err != nil {
				return nil, nil, false, err
			}
			if err := p.writeRawCellsPage(leftPg, PageTypeInteriorTable, leftRight, leftRaws); err != nil {
				return nil, nil, false, err
			}
			if err := p.writeRawCellsPage(rightPg, PageTypeInteriorTable, rightRight, rightRaws); err != nil {
				return nil, nil, false, err
			}
			rc := buildTableInteriorCell(leftPg, promKey)
			if err := p.writeRawCellsPage(pgno, PageTypeInteriorTable, rightPg, [][]byte{rc.raw}); err != nil {
				return nil, nil, false, err
			}
			return nil, nil, replaced, nil
		}

		rightPg, err := p.allocPage()
		if err != nil {
			return nil, nil, false, err
		}
		if err := p.writeRawCellsPage(pgno, PageTypeInteriorTable, leftRight, leftRaws); err != nil {
			return nil, nil, false, err
		}
		if err := p.writeRawCellsPage(rightPg, PageTypeInteriorTable, rightRight, rightRaws); err != nil {
			return nil, nil, false, err
		}
		return []uint32{pgno, rightPg}, []int64{promKey}, replaced, nil

	default:
		return nil, nil, false, fmt.Errorf("%w: unexpected page type 0x%02x in table insert", ErrCorruptPage, pg.pageType)
	}
}

func (p *pager) tableDelete(rootPg uint32, rowid int64) (bool, error) {
	deleted, _, _, err := p.deleteTableNode(rootPg, true, rowid)
	return deleted, err
}

func (p *pager) deleteTableNode(pgno uint32, isRoot bool, rowid int64) (deleted bool, empty bool, replacementPg uint32, err error) {
	pg, err := p.parseBTreePage(pgno, false)
	if err != nil {
		return false, false, 0, err
	}

	switch pg.pageType {
	case PageTypeLeafTable:
		cells := pg.tableLeaf
		idx := sort.Search(len(cells), func(i int) bool {
			return cells[i].rowid >= rowid
		})
		if idx >= len(cells) || cells[idx].rowid != rowid {
			return false, false, 0, nil
		}
		if cells[idx].overflowPage != 0 {
			if err := p.freeOverflowChain(cells[idx].overflowPage); err != nil {
				return false, false, 0, err
			}
		}
		cells = append(cells[:idx], cells[idx+1:]...)
		if len(cells) == 0 {
			if isRoot {
				if err := p.writeRawCellsPage(pgno, PageTypeLeafTable, 0, nil); err != nil {
					return false, false, 0, err
				}
				return true, false, 0, nil
			}
			return true, true, 0, nil
		}
		raws := make([][]byte, len(cells))
		for i := range cells {
			raws[i] = cells[i].raw
		}
		if err := p.writeRawCellsPage(pgno, PageTypeLeafTable, 0, raws); err != nil {
			return false, false, 0, err
		}
		return true, false, 0, nil

	case PageTypeInteriorTable:
		icells := pg.tableInterior
		slot := sort.Search(len(icells), func(i int) bool {
			return rowid <= icells[i].key
		})
		children := make([]uint32, len(icells)+1)
		keys := make([]int64, len(icells))
		for i, c := range icells {
			children[i] = c.leftChild
			keys[i] = c.key
		}
		children[len(icells)] = pg.rightChild

		del, childEmpty, repPg, err := p.deleteTableNode(children[slot], false, rowid)
		if err != nil || !del {
			return false, false, 0, err
		}

		if repPg != 0 {
			if err := p.freePage(children[slot]); err != nil {
				return false, false, 0, err
			}
			children[slot] = repPg
		} else if childEmpty {
			if err := p.freePage(children[slot]); err != nil {
				return false, false, 0, err
			}
			children = append(children[:slot], children[slot+1:]...)
			if slot < len(keys) {
				keys = append(keys[:slot], keys[slot+1:]...)
			} else {
				keys = keys[:len(keys)-1]
			}
		} else if slot < len(keys) {
			// Refresh divider key if maximum rowid of children[slot] decreased, keeping tighter bounds.
			if maxK, ok, err := p.tableMaxRowID(children[slot]); err == nil && ok {
				keys[slot] = maxK
			}
		}

		if len(keys) == 0 {
			soleChild := children[0]
			if isRoot {
				if err := p.collapseChildIntoRoot(pgno, soleChild); err != nil {
					return false, false, 0, err
				}
				return true, false, 0, nil
			}
			return true, false, soleChild, nil
		}

		raws := make([][]byte, len(keys))
		for i := range keys {
			c := buildTableInteriorCell(children[i], keys[i])
			raws[i] = c.raw
		}
		if err := p.writeRawCellsPage(pgno, PageTypeInteriorTable, children[len(children)-1], raws); err != nil {
			return false, false, 0, err
		}
		return true, false, 0, nil

	default:
		return false, false, 0, fmt.Errorf("%w: unexpected page type 0x%02x in table delete", ErrCorruptPage, pg.pageType)
	}
}

func (p *pager) collapseChildIntoRoot(rootPg uint32, soleChild uint32) error {
	child, err := p.parseBTreePage(soleChild, false)
	if err != nil {
		return err
	}
	var raws [][]byte
	switch child.pageType {
	case PageTypeLeafTable:
		raws = make([][]byte, len(child.tableLeaf))
		for i := range child.tableLeaf {
			raws[i] = child.tableLeaf[i].raw
		}
	case PageTypeInteriorTable:
		raws = make([][]byte, len(child.tableInterior))
		for i := range child.tableInterior {
			raws[i] = child.tableInterior[i].raw
		}
	case PageTypeLeafIndex:
		raws = make([][]byte, len(child.indexLeaf))
		for i := range child.indexLeaf {
			raws[i] = child.indexLeaf[i].rawPayload
		}
	case PageTypeInteriorIndex:
		raws = make([][]byte, len(child.indexInterior))
		for i := range child.indexInterior {
			raws[i] = child.indexInterior[i].raw
		}
	}
	if p.rawCellsFit(rootPg, child.pageType, raws) {
		if err := p.writeRawCellsPage(rootPg, child.pageType, child.rightChild, raws); err != nil {
			return err
		}
		return p.freePage(soleChild)
	}
	// Only happens if rootPg == 1 (100-byte header) and soleChild is >3988 bytes: split soleChild into 2 children.
	if child.pageType == PageTypeLeafTable && len(child.tableLeaf) >= 2 {
		mid := len(child.tableLeaf) / 2
		leftCells := child.tableLeaf[:mid]
		rightCells := child.tableLeaf[mid:]
		rightPg, err := p.allocPage()
		if err != nil {
			return err
		}
		lRaws := make([][]byte, len(leftCells))
		for i := range leftCells {
			lRaws[i] = leftCells[i].raw
		}
		rRaws := make([][]byte, len(rightCells))
		for i := range rightCells {
			rRaws[i] = rightCells[i].raw
		}
		if err := p.writeRawCellsPage(soleChild, PageTypeLeafTable, 0, lRaws); err != nil {
			return err
		}
		if err := p.writeRawCellsPage(rightPg, PageTypeLeafTable, 0, rRaws); err != nil {
			return err
		}
		div := buildTableInteriorCell(soleChild, leftCells[len(leftCells)-1].rowid)
		return p.writeRawCellsPage(rootPg, PageTypeInteriorTable, rightPg, [][]byte{div.raw})
	}
	return nil
}

// ============================================================================
// Index B-Tree Operations (0x0a Leaf, 0x02 Interior)
// ============================================================================

// compareIndexFull compares two complete index records [col_0, ..., col_{k-1}, rowid].
func compareIndexFull(a, b []Value, desc []bool) int {
	nCols := len(a) - 1
	if len(b)-1 < nCols {
		nCols = len(b) - 1
	}
	for i := 0; i < nCols; i++ {
		cmp := CompareValues(a[i], b[i])
		if cmp != 0 {
			if i < len(desc) && desc[i] {
				return -cmp
			}
			return cmp
		}
	}
	return CompareValues(a[len(a)-1], b[len(b)-1])
}

// compareIndexPrefix compares an index record's leading len(prefix) column values against prefix.
func compareIndexPrefix(rec []Value, prefix []Value, desc []bool) int {
	for i := 0; i < len(prefix); i++ {
		cmp := CompareValues(rec[i], prefix[i])
		if cmp != 0 {
			if i < len(desc) && desc[i] {
				return -cmp
			}
			return cmp
		}
	}
	return 0
}

func (p *pager) rawIndexCellPayload(buf []byte, off int, usable int) ([]byte, error) {
	pLenU64, n1 := GetVarint(buf[off:usable])
	if n1 == 0 {
		return nil, fmt.Errorf("%w: bad index payload varint", ErrCorruptPage)
	}
	pLen := int(pLenU64)
	localLen := localPayloadSize(pLen, usable, true)
	bodyOff := off + n1
	cellEnd := bodyOff + localLen
	if pLen > localLen {
		if cellEnd+4 > usable {
			return nil, fmt.Errorf("%w: index overflow pointer out of bounds", ErrCorruptPage)
		}
		ovf := binary.BigEndian.Uint32(buf[cellEnd : cellEnd+4])
		return p.readFullPayload(buf[bodyOff:bodyOff+localLen], pLen, ovf)
	}
	if cellEnd > usable {
		return nil, fmt.Errorf("%w: index payload out of bounds", ErrCorruptPage)
	}
	return buf[bodyOff:cellEnd], nil
}

// indexLookupEqualRowIDs finds all index entries whose leading columns equal prefix and invokes fn(rowid)
// with zero per-page cell allocations.
func (p *pager) indexLookupEqualRowIDs(rootPg uint32, prefix []Value, desc []bool, fn func(rowid int64) (bool, error)) error {
	usable := p.usableSize()
	var visited btreeVisitedSet
	var search func(pgno uint32) (bool, error)
	search = func(pgno uint32) (bool, error) {
		if !visited.add(pgno) {
			return false, fmt.Errorf("%w: cycle in index b-tree at page %d", ErrCorruptPage, pgno)
		}
		buf, err := p.readPage(pgno)
		if err != nil {
			return false, err
		}
		if usable > len(buf) {
			return false, fmt.Errorf("%w: usable size %d exceeds page buffer %d", ErrCorruptPage, usable, len(buf))
		}
		hdrOff := pageHeaderOffset(pgno)
		pageType := buf[hdrOff]
		hdrLen, err := btreeHeaderLen(pageType)
		if err != nil {
			return false, fmt.Errorf("page %d: %w", pgno, err)
		}
		ncells := int(binary.BigEndian.Uint16(buf[hdrOff+3 : hdrOff+5]))
		cstart := int(binary.BigEndian.Uint16(buf[hdrOff+5 : hdrOff+7]))
		if cstart == 0 {
			cstart = 65536
		}
		ptrStart := hdrOff + hdrLen
		ptrEnd := ptrStart + ncells*2
		if ptrEnd > usable || ptrEnd > cstart {
			return false, fmt.Errorf("%w: page %d cell pointer array (%d..%d) overlaps content start %d",
				ErrCorruptPage, pgno, ptrStart, ptrEnd, cstart)
		}

		switch pageType {
		case PageTypeLeafIndex:
			for i := 0; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				if off < cstart || off >= usable {
					return false, fmt.Errorf("%w: page %d index cell %d offset %d out of bounds", ErrCorruptPage, pgno, i, off)
				}
			}
			lo, hi := 0, ncells
			for lo < hi {
				mid := int(uint(lo+hi) >> 1)
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*mid : ptrStart+2*mid+2]))
				rec, rErr := p.rawIndexCellPayload(buf, off, usable)
				if rErr != nil {
					return false, rErr
				}
				cmp, cErr := compareRawRecordPrefix(rec, prefix, desc)
				if cErr != nil {
					return false, cErr
				}
				if cmp >= 0 {
					hi = mid
				} else {
					lo = mid + 1
				}
			}
			for i := lo; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				rec, rErr := p.rawIndexCellPayload(buf, off, usable)
				if rErr != nil {
					return false, rErr
				}
				cmp, cErr := compareRawRecordPrefix(rec, prefix, desc)
				if cErr != nil {
					return false, cErr
				}
				if cmp != 0 {
					break
				}
				rowid, idErr := extractRawRecordLastInt64(rec)
				if idErr != nil {
					return false, idErr
				}
				cont, err := fn(rowid)
				if err != nil || !cont {
					return cont, err
				}
			}
			return true, nil

		case PageTypeInteriorIndex:
			rightChild := binary.BigEndian.Uint32(buf[hdrOff+8 : hdrOff+12])
			for i := 0; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				if off < cstart || off+4 >= usable {
					return false, fmt.Errorf("%w: page %d interior index cell %d offset %d out of bounds", ErrCorruptPage, pgno, i, off)
				}
			}
			lo, hi := 0, ncells
			for lo < hi {
				mid := int(uint(lo+hi) >> 1)
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*mid : ptrStart+2*mid+2]))
				rec, rErr := p.rawIndexCellPayload(buf, off+4, usable)
				if rErr != nil {
					return false, rErr
				}
				cmp, cErr := compareRawRecordPrefix(rec, prefix, desc)
				if cErr != nil {
					return false, cErr
				}
				if cmp >= 0 {
					hi = mid
				} else {
					lo = mid + 1
				}
			}
			for i := lo; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				leftChild := binary.BigEndian.Uint32(buf[off : off+4])
				cont, err := search(leftChild)
				if err != nil || !cont {
					return cont, err
				}
				rec, rErr := p.rawIndexCellPayload(buf, off+4, usable)
				if rErr != nil {
					return false, rErr
				}
				cmp, cErr := compareRawRecordPrefix(rec, prefix, desc)
				if cErr != nil {
					return false, cErr
				}
				if cmp != 0 {
					return true, nil
				}
				rowid, idErr := extractRawRecordLastInt64(rec)
				if idErr != nil {
					return false, idErr
				}
				cont, err = fn(rowid)
				if err != nil || !cont {
					return cont, err
				}
			}
			return search(rightChild)

		default:
			return false, fmt.Errorf("%w: unexpected page type 0x%02x in index lookup", ErrCorruptPage, pageType)
		}
	}
	_, err := search(rootPg)
	return err
}

// indexLookupEqual finds all index entries whose leading columns equal prefix and invokes fn(fullKeys, rowid).
func (p *pager) indexLookupEqual(rootPg uint32, prefix []Value, desc []bool, fn func(keys []Value, rowid int64) (bool, error)) error {
	usable := p.usableSize()
	var visited btreeVisitedSet
	var search func(pgno uint32) (bool, error)
	search = func(pgno uint32) (bool, error) {
		if !visited.add(pgno) {
			return false, fmt.Errorf("%w: cycle in index b-tree at page %d", ErrCorruptPage, pgno)
		}
		buf, err := p.readPage(pgno)
		if err != nil {
			return false, err
		}
		if usable > len(buf) {
			return false, fmt.Errorf("%w: usable size %d exceeds page buffer %d", ErrCorruptPage, usable, len(buf))
		}
		hdrOff := pageHeaderOffset(pgno)
		pageType := buf[hdrOff]
		hdrLen, err := btreeHeaderLen(pageType)
		if err != nil {
			return false, fmt.Errorf("page %d: %w", pgno, err)
		}
		ncells := int(binary.BigEndian.Uint16(buf[hdrOff+3 : hdrOff+5]))
		cstart := int(binary.BigEndian.Uint16(buf[hdrOff+5 : hdrOff+7]))
		if cstart == 0 {
			cstart = 65536
		}
		ptrStart := hdrOff + hdrLen
		ptrEnd := ptrStart + ncells*2
		if ptrEnd > usable || ptrEnd > cstart {
			return false, fmt.Errorf("%w: page %d cell pointer array (%d..%d) overlaps content start %d",
				ErrCorruptPage, pgno, ptrStart, ptrEnd, cstart)
		}

		switch pageType {
		case PageTypeLeafIndex:
			for i := 0; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				if off < cstart || off >= usable {
					return false, fmt.Errorf("%w: page %d index cell %d offset %d out of bounds", ErrCorruptPage, pgno, i, off)
				}
			}
			lo, hi := 0, ncells
			for lo < hi {
				mid := int(uint(lo+hi) >> 1)
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*mid : ptrStart+2*mid+2]))
				rec, rErr := p.rawIndexCellPayload(buf, off, usable)
				if rErr != nil {
					return false, rErr
				}
				cmp, cErr := compareRawRecordPrefix(rec, prefix, desc)
				if cErr != nil {
					return false, cErr
				}
				if cmp >= 0 {
					hi = mid
				} else {
					lo = mid + 1
				}
			}
			for i := lo; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				rec, rErr := p.rawIndexCellPayload(buf, off, usable)
				if rErr != nil {
					return false, rErr
				}
				cmp, cErr := compareRawRecordPrefix(rec, prefix, desc)
				if cErr != nil {
					return false, cErr
				}
				if cmp != 0 {
					break
				}
				k, dErr := DecodeRecord(rec)
				if dErr != nil {
					return false, dErr
				}
				rowid := k[len(k)-1].Int64()
				cont, err := fn(k, rowid)
				if err != nil || !cont {
					return cont, err
				}
			}
			return true, nil

		case PageTypeInteriorIndex:
			rightChild := binary.BigEndian.Uint32(buf[hdrOff+8 : hdrOff+12])
			for i := 0; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				if off < cstart || off+4 >= usable {
					return false, fmt.Errorf("%w: page %d interior index cell %d offset %d out of bounds", ErrCorruptPage, pgno, i, off)
				}
			}
			lo, hi := 0, ncells
			for lo < hi {
				mid := int(uint(lo+hi) >> 1)
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*mid : ptrStart+2*mid+2]))
				rec, rErr := p.rawIndexCellPayload(buf, off+4, usable)
				if rErr != nil {
					return false, rErr
				}
				cmp, cErr := compareRawRecordPrefix(rec, prefix, desc)
				if cErr != nil {
					return false, cErr
				}
				if cmp >= 0 {
					hi = mid
				} else {
					lo = mid + 1
				}
			}
			for i := lo; i < ncells; i++ {
				off := int(binary.BigEndian.Uint16(buf[ptrStart+2*i : ptrStart+2*i+2]))
				leftChild := binary.BigEndian.Uint32(buf[off : off+4])
				cont, err := search(leftChild)
				if err != nil || !cont {
					return cont, err
				}
				rec, rErr := p.rawIndexCellPayload(buf, off+4, usable)
				if rErr != nil {
					return false, rErr
				}
				cmp, cErr := compareRawRecordPrefix(rec, prefix, desc)
				if cErr != nil {
					return false, cErr
				}
				if cmp != 0 {
					return true, nil
				}
				k, dErr := DecodeRecord(rec)
				if dErr != nil {
					return false, dErr
				}
				rowid := k[len(k)-1].Int64()
				cont, err = fn(k, rowid)
				if err != nil || !cont {
					return cont, err
				}
			}
			return search(rightChild)

		default:
			return false, fmt.Errorf("%w: unexpected page type 0x%02x in index lookup", ErrCorruptPage, pageType)
		}
	}
	_, err := search(rootPg)
	return err
}

func (p *pager) indexInsert(rootPg uint32, keyCols []Value, rowid int64, unique bool, desc []bool, indexName string) error {
	if unique && len(keyCols) > 0 {
		allNonNull := true
		for _, kv := range keyCols {
			if kv.IsNull() {
				allNonNull = false
				break
			}
		}
		if allNonNull {
			var conflict bool
			err := p.indexLookupEqualRowIDs(rootPg, keyCols, desc, func(existingRowID int64) (bool, error) {
				if existingRowID != rowid {
					conflict = true
					return false, nil
				}
				return true, nil
			})
			if err != nil {
				return err
			}
			if conflict {
				return fmt.Errorf("%w: UNIQUE constraint failed: %s", ErrConstraint, indexName)
			}
		}
	}

	fullKeys := make([]Value, len(keyCols)+1)
	copy(fullKeys, keyCols)
	fullKeys[len(keyCols)] = IntValue(rowid)
	cell, err := p.buildIndexCell(fullKeys)
	if err != nil {
		return err
	}
	_, _, err = p.insertIndexNode(rootPg, true, cell, desc)
	return err
}

func (p *pager) insertIndexNode(pgno uint32, isRoot bool, newCell indexCell, desc []bool) ([]uint32, []indexCell, error) {
	pg, err := p.parseBTreePage(pgno, true)
	if err != nil {
		return nil, nil, err
	}

	switch pg.pageType {
	case PageTypeLeafIndex:
		cells := pg.indexLeaf
		idx := sort.Search(len(cells), func(i int) bool {
			return compareIndexFull(cells[i].keys, newCell.keys, desc) >= 0
		})
		if idx < len(cells) && compareIndexFull(cells[idx].keys, newCell.keys, desc) == 0 {
			if cells[idx].overflowPage != 0 {
				if err := p.freeOverflowChain(cells[idx].overflowPage); err != nil {
					return nil, nil, err
				}
			}
			cells[idx] = newCell
		} else {
			cells = append(cells, indexCell{})
			copy(cells[idx+1:], cells[idx:])
			cells[idx] = newCell
		}

		raws := make([][]byte, len(cells))
		for i := range cells {
			raws[i] = cells[i].rawPayload
		}
		if p.rawCellsFit(pgno, PageTypeLeafIndex, raws) {
			if err := p.writeRawCellsPage(pgno, PageTypeLeafIndex, 0, raws); err != nil {
				return nil, nil, err
			}
			return nil, nil, nil
		}

		// Classic B-Tree split: middle entry promoted into parent interior node.
		mid := len(cells) / 2
		prom := cells[mid]
		leftRaws := raws[:mid]
		rightRaws := raws[mid+1:]

		if isRoot {
			leftPg, err := p.allocPage()
			if err != nil {
				return nil, nil, err
			}
			rightPg, err := p.allocPage()
			if err != nil {
				return nil, nil, err
			}
			if err := p.writeRawCellsPage(leftPg, PageTypeLeafIndex, 0, leftRaws); err != nil {
				return nil, nil, err
			}
			if err := p.writeRawCellsPage(rightPg, PageTypeLeafIndex, 0, rightRaws); err != nil {
				return nil, nil, err
			}
			ic := buildIndexInteriorCell(leftPg, prom)
			if err := p.writeRawCellsPage(pgno, PageTypeInteriorIndex, rightPg, [][]byte{ic.raw}); err != nil {
				return nil, nil, err
			}
			return nil, nil, nil
		}

		rightPg, err := p.allocPage()
		if err != nil {
			return nil, nil, err
		}
		if err := p.writeRawCellsPage(pgno, PageTypeLeafIndex, 0, leftRaws); err != nil {
			return nil, nil, err
		}
		if err := p.writeRawCellsPage(rightPg, PageTypeLeafIndex, 0, rightRaws); err != nil {
			return nil, nil, err
		}
		return []uint32{pgno, rightPg}, []indexCell{prom}, nil

	case PageTypeInteriorIndex:
		icells := pg.indexInterior
		slot := sort.Search(len(icells), func(i int) bool {
			return compareIndexFull(newCell.keys, icells[i].entry.keys, desc) <= 0
		})
		if slot < len(icells) && compareIndexFull(newCell.keys, icells[slot].entry.keys, desc) == 0 {
			if icells[slot].entry.overflowPage != 0 {
				if err := p.freeOverflowChain(icells[slot].entry.overflowPage); err != nil {
					return nil, nil, err
				}
			}
			icells[slot] = buildIndexInteriorCell(icells[slot].leftChild, newCell)
			raws := make([][]byte, len(icells))
			for i := range icells {
				raws[i] = icells[i].raw
			}
			if p.rawCellsFit(pgno, PageTypeInteriorIndex, raws) {
				return nil, nil, p.writeRawCellsPage(pgno, PageTypeInteriorIndex, pg.rightChild, raws)
			}
		} else {
			childPg := pg.rightChild
			if slot < len(icells) {
				childPg = icells[slot].leftChild
			}
			subPages, subProms, err := p.insertIndexNode(childPg, false, newCell, desc)
			if err != nil || len(subPages) == 0 {
				return nil, nil, err
			}

			oldChildren := make([]uint32, len(icells)+1)
			oldEntries := make([]indexCell, len(icells))
			for i, c := range icells {
				oldChildren[i] = c.leftChild
				oldEntries[i] = c.entry
			}
			oldChildren[len(icells)] = pg.rightChild

			newChildren := make([]uint32, 0, len(oldChildren)+len(subPages)-1)
			newChildren = append(newChildren, oldChildren[:slot]...)
			newChildren = append(newChildren, subPages...)
			newChildren = append(newChildren, oldChildren[slot+1:]...)

			newEntries := make([]indexCell, 0, len(oldEntries)+len(subProms))
			newEntries = append(newEntries, oldEntries[:slot]...)
			newEntries = append(newEntries, subProms...)
			newEntries = append(newEntries, oldEntries[slot:]...)

			icells = make([]indexInteriorCell, len(newEntries))
			for i := range newEntries {
				icells[i] = buildIndexInteriorCell(newChildren[i], newEntries[i])
			}
			pg.rightChild = newChildren[len(newChildren)-1]
		}

		raws := make([][]byte, len(icells))
		for i := range icells {
			raws[i] = icells[i].raw
		}
		if p.rawCellsFit(pgno, PageTypeInteriorIndex, raws) {
			return nil, nil, p.writeRawCellsPage(pgno, PageTypeInteriorIndex, pg.rightChild, raws)
		}

		mid := len(icells) / 2
		prom := icells[mid].entry
		leftRaws := raws[:mid]
		leftRight := icells[mid].leftChild
		rightRaws := raws[mid+1:]
		rightRight := pg.rightChild

		if isRoot {
			leftPg, err := p.allocPage()
			if err != nil {
				return nil, nil, err
			}
			rightPg, err := p.allocPage()
			if err != nil {
				return nil, nil, err
			}
			if err := p.writeRawCellsPage(leftPg, PageTypeInteriorIndex, leftRight, leftRaws); err != nil {
				return nil, nil, err
			}
			if err := p.writeRawCellsPage(rightPg, PageTypeInteriorIndex, rightRight, rightRaws); err != nil {
				return nil, nil, err
			}
			rc := buildIndexInteriorCell(leftPg, prom)
			return nil, nil, p.writeRawCellsPage(pgno, PageTypeInteriorIndex, rightPg, [][]byte{rc.raw})
		}

		rightPg, err := p.allocPage()
		if err != nil {
			return nil, nil, err
		}
		if err := p.writeRawCellsPage(pgno, PageTypeInteriorIndex, leftRight, leftRaws); err != nil {
			return nil, nil, err
		}
		if err := p.writeRawCellsPage(rightPg, PageTypeInteriorIndex, rightRight, rightRaws); err != nil {
			return nil, nil, err
		}
		return []uint32{pgno, rightPg}, []indexCell{prom}, nil

	default:
		return nil, nil, fmt.Errorf("%w: unexpected page type 0x%02x in index insert", ErrCorruptPage, pg.pageType)
	}
}

func (p *pager) indexDelete(rootPg uint32, keyCols []Value, rowid int64, desc []bool) (bool, error) {
	target := make([]Value, len(keyCols)+1)
	copy(target, keyCols)
	target[len(keyCols)] = IntValue(rowid)
	deleted, _, _, err := p.deleteIndexNode(rootPg, true, target, desc)
	return deleted, err
}

func (p *pager) popMaxIndexEntry(pgno uint32) (popped indexCell, empty bool, replacementPg uint32, err error) {
	pg, err := p.parseBTreePage(pgno, true)
	if err != nil {
		return indexCell{}, false, 0, err
	}
	if pg.pageType == PageTypeLeafIndex {
		cells := pg.indexLeaf
		last := cells[len(cells)-1]
		cells = cells[:len(cells)-1]
		if len(cells) == 0 {
			return last, true, 0, nil
		}
		raws := make([][]byte, len(cells))
		for i := range cells {
			raws[i] = cells[i].rawPayload
		}
		if err := p.writeRawCellsPage(pgno, PageTypeLeafIndex, 0, raws); err != nil {
			return indexCell{}, false, 0, err
		}
		return last, false, 0, nil
	}

	popped, childEmpty, repPg, err := p.popMaxIndexEntry(pg.rightChild)
	if err != nil {
		return indexCell{}, false, 0, err
	}
	var outRep uint32
	err = p.rebalanceIndexInteriorAfterDelete(pgno, false, pg, len(pg.indexInterior), childEmpty, repPg, descDummy{}, &outRep)
	return popped, false, outRep, err
}

type descDummy struct{}

func (p *pager) rebalanceIndexInteriorAfterDelete(
	pgno uint32,
	isRoot bool,
	pg *parsedBTreePage,
	slot int,
	childEmpty bool,
	repPg uint32,
	_ descDummy,
	outRepPg *uint32,
) error {
	icells := pg.indexInterior
	children := make([]uint32, len(icells)+1)
	entries := make([]indexCell, len(icells))
	for i, c := range icells {
		children[i] = c.leftChild
		entries[i] = c.entry
	}
	children[len(icells)] = pg.rightChild

	if repPg != 0 {
		if err := p.freePage(children[slot]); err != nil {
			return err
		}
		children[slot] = repPg
	} else if childEmpty {
		// Child leaf at children[slot] became empty (0 cells).
		// Push the adjacent divider entry into the adjacent sibling leaf and free children[slot].
		emptyLeaf := children[slot]
		if err := p.freePage(emptyLeaf); err != nil {
			return err
		}
		if slot < len(entries) {
			div := entries[slot]
			rightSib := children[slot+1]
			subPages, subProms, err := p.prependOrAppendLeafIndex(rightSib, div, true)
			if err != nil {
				return err
			}
			children = append(children[:slot], children[slot+1:]...)
			entries = append(entries[:slot], entries[slot+1:]...)
			if len(subPages) > 1 {
				// Splice split sibling back into slot.
				newC := make([]uint32, 0, len(children)+1)
				newC = append(newC, children[:slot]...)
				newC = append(newC, subPages...)
				newC = append(newC, children[slot+1:]...)
				children = newC

				newE := make([]indexCell, 0, len(entries)+1)
				newE = append(newE, entries[:slot]...)
				newE = append(newE, subProms...)
				newE = append(newE, entries[slot:]...)
				entries = newE
			}
		} else {
			div := entries[slot-1]
			leftSib := children[slot-1]
			subPages, subProms, err := p.prependOrAppendLeafIndex(leftSib, div, false)
			if err != nil {
				return err
			}
			children = children[:slot]
			entries = entries[:slot-1]
			if len(subPages) > 1 {
				children[len(children)-1] = subPages[0]
				children = append(children, subPages[1])
				entries = append(entries, subProms[0])
			}
		}
	}

	if len(entries) == 0 {
		soleChild := children[0]
		if isRoot {
			return p.collapseChildIntoRoot(pgno, soleChild)
		}
		if outRepPg != nil {
			*outRepPg = soleChild
		}
		return nil
	}

	raws := make([][]byte, len(entries))
	for i := range entries {
		c := buildIndexInteriorCell(children[i], entries[i])
		raws[i] = c.raw
	}
	return p.writeRawCellsPage(pgno, PageTypeInteriorIndex, children[len(children)-1], raws)
}

func (p *pager) prependOrAppendLeafIndex(sibPg uint32, div indexCell, prepend bool) ([]uint32, []indexCell, error) {
	sib, err := p.parseBTreePage(sibPg, true)
	if err != nil {
		return nil, nil, err
	}
	if sib.pageType != PageTypeLeafIndex {
		// Descend to leftmost or rightmost leaf of sibPg.
		cur := sibPg
		var dummy []bool
		if prepend {
			// Insert div which is strictly smaller than everything in sibPg.
			return p.insertIndexExtreme(cur, div, true, dummy)
		}
		return p.insertIndexExtreme(cur, div, false, dummy)
	}
	cells := sib.indexLeaf
	if prepend {
		cells = append([]indexCell{div}, cells...)
	} else {
		cells = append(cells, div)
	}
	raws := make([][]byte, len(cells))
	for i := range cells {
		raws[i] = cells[i].rawPayload
	}
	if p.rawCellsFit(sibPg, PageTypeLeafIndex, raws) {
		if err := p.writeRawCellsPage(sibPg, PageTypeLeafIndex, 0, raws); err != nil {
			return nil, nil, err
		}
		return []uint32{sibPg}, nil, nil
	}
	mid := len(cells) / 2
	prom := cells[mid]
	rightPg, err := p.allocPage()
	if err != nil {
		return nil, nil, err
	}
	if err := p.writeRawCellsPage(sibPg, PageTypeLeafIndex, 0, raws[:mid]); err != nil {
		return nil, nil, err
	}
	if err := p.writeRawCellsPage(rightPg, PageTypeLeafIndex, 0, raws[mid+1:]); err != nil {
		return nil, nil, err
	}
	return []uint32{sibPg, rightPg}, []indexCell{prom}, nil
}

func (p *pager) insertIndexExtreme(pgno uint32, div indexCell, leftmost bool, _ []bool) ([]uint32, []indexCell, error) {
	pg, err := p.parseBTreePage(pgno, true)
	if err != nil {
		return nil, nil, err
	}
	if pg.pageType == PageTypeLeafIndex {
		return p.prependOrAppendLeafIndex(pgno, div, leftmost)
	}
	icells := pg.indexInterior
	slot := len(icells)
	childPg := pg.rightChild
	if leftmost {
		slot = 0
		childPg = icells[0].leftChild
	}
	subPages, subProms, err := p.insertIndexExtreme(childPg, div, leftmost, nil)
	if err != nil || len(subPages) <= 1 {
		return []uint32{pgno}, nil, err
	}
	oldChildren := make([]uint32, len(icells)+1)
	oldEntries := make([]indexCell, len(icells))
	for i, c := range icells {
		oldChildren[i] = c.leftChild
		oldEntries[i] = c.entry
	}
	oldChildren[len(icells)] = pg.rightChild

	newChildren := make([]uint32, 0, len(oldChildren)+1)
	newChildren = append(newChildren, oldChildren[:slot]...)
	newChildren = append(newChildren, subPages...)
	newChildren = append(newChildren, oldChildren[slot+1:]...)

	newEntries := make([]indexCell, 0, len(oldEntries)+1)
	newEntries = append(newEntries, oldEntries[:slot]...)
	newEntries = append(newEntries, subProms...)
	newEntries = append(newEntries, oldEntries[slot:]...)

	raws := make([][]byte, len(newEntries))
	for i := range newEntries {
		c := buildIndexInteriorCell(newChildren[i], newEntries[i])
		raws[i] = c.raw
	}
	right := newChildren[len(newChildren)-1]
	if p.rawCellsFit(pgno, PageTypeInteriorIndex, raws) {
		return []uint32{pgno}, nil, p.writeRawCellsPage(pgno, PageTypeInteriorIndex, right, raws)
	}
	mid := len(newEntries) / 2
	prom := newEntries[mid]
	rightPg, err := p.allocPage()
	if err != nil {
		return nil, nil, err
	}
	if err := p.writeRawCellsPage(pgno, PageTypeInteriorIndex, newChildren[mid], raws[:mid]); err != nil {
		return nil, nil, err
	}
	if err := p.writeRawCellsPage(rightPg, PageTypeInteriorIndex, right, raws[mid+1:]); err != nil {
		return nil, nil, err
	}
	return []uint32{pgno, rightPg}, []indexCell{prom}, nil
}

func (p *pager) deleteIndexNode(pgno uint32, isRoot bool, target []Value, desc []bool) (deleted bool, empty bool, replacementPg uint32, err error) {
	pg, err := p.parseBTreePage(pgno, true)
	if err != nil {
		return false, false, 0, err
	}

	switch pg.pageType {
	case PageTypeLeafIndex:
		cells := pg.indexLeaf
		idx := sort.Search(len(cells), func(i int) bool {
			return compareIndexFull(cells[i].keys, target, desc) >= 0
		})
		if idx >= len(cells) || compareIndexFull(cells[idx].keys, target, desc) != 0 {
			return false, false, 0, nil
		}
		if cells[idx].overflowPage != 0 {
			if err := p.freeOverflowChain(cells[idx].overflowPage); err != nil {
				return false, false, 0, err
			}
		}
		cells = append(cells[:idx], cells[idx+1:]...)
		if len(cells) == 0 {
			if isRoot {
				return true, false, 0, p.writeRawCellsPage(pgno, PageTypeLeafIndex, 0, nil)
			}
			return true, true, 0, nil
		}
		raws := make([][]byte, len(cells))
		for i := range cells {
			raws[i] = cells[i].rawPayload
		}
		return true, false, 0, p.writeRawCellsPage(pgno, PageTypeLeafIndex, 0, raws)

	case PageTypeInteriorIndex:
		icells := pg.indexInterior
		slot := sort.Search(len(icells), func(i int) bool {
			return compareIndexFull(target, icells[i].entry.keys, desc) <= 0
		})
		if slot < len(icells) && compareIndexFull(target, icells[slot].entry.keys, desc) == 0 {
			// Target sits in interior divider cell: replace with predecessor from leftChild.
			if icells[slot].entry.overflowPage != 0 {
				if err := p.freeOverflowChain(icells[slot].entry.overflowPage); err != nil {
					return false, false, 0, err
				}
			}
			pred, childEmpty, repPg, err := p.popMaxIndexEntry(icells[slot].leftChild)
			if err != nil {
				return false, false, 0, err
			}
			pg.indexInterior[slot] = buildIndexInteriorCell(icells[slot].leftChild, pred)
			var outRep uint32
			if err := p.rebalanceIndexInteriorAfterDelete(pgno, isRoot, pg, slot, childEmpty, repPg, descDummy{}, &outRep); err != nil {
				return false, false, 0, err
			}
			return true, false, outRep, nil
		}

		childPg := pg.rightChild
		if slot < len(icells) {
			childPg = icells[slot].leftChild
		}
		del, childEmpty, repPg, err := p.deleteIndexNode(childPg, false, target, desc)
		if err != nil || !del {
			return false, false, 0, err
		}
		var outRep uint32
		if err := p.rebalanceIndexInteriorAfterDelete(pgno, isRoot, pg, slot, childEmpty, repPg, descDummy{}, &outRep); err != nil {
			return false, false, 0, err
		}
		return true, false, outRep, nil

	default:
		return false, false, 0, fmt.Errorf("%w: unexpected page type 0x%02x in index delete", ErrCorruptPage, pg.pageType)
	}
}

// freeBTree recursively releases every page (and overflow chain) in a table or index B-Tree to the freelist.
func (p *pager) freeBTree(rootPg uint32) error {
	if rootPg <= 1 {
		return nil
	}
	visited := make(map[uint32]bool)
	var walk func(pgno uint32) error
	walk = func(pgno uint32) error {
		if visited[pgno] {
			return fmt.Errorf("%w: cycle freeing b-tree at page %d", ErrCorruptPage, pgno)
		}
		visited[pgno] = true
		pg, err := p.parseBTreePage(pgno, false)
		if err != nil {
			return err
		}
		switch pg.pageType {
		case PageTypeLeafTable:
			for _, c := range pg.tableLeaf {
				if c.overflowPage != 0 {
					if err := p.freeOverflowChain(c.overflowPage); err != nil {
						return err
					}
				}
			}
		case PageTypeInteriorTable:
			for _, c := range pg.tableInterior {
				if err := walk(c.leftChild); err != nil {
					return err
				}
			}
			if err := walk(pg.rightChild); err != nil {
				return err
			}
		case PageTypeLeafIndex:
			for _, c := range pg.indexLeaf {
				if c.overflowPage != 0 {
					if err := p.freeOverflowChain(c.overflowPage); err != nil {
						return err
					}
				}
			}
		case PageTypeInteriorIndex:
			for _, c := range pg.indexInterior {
				if c.entry.overflowPage != 0 {
					if err := p.freeOverflowChain(c.entry.overflowPage); err != nil {
						return err
					}
				}
				if err := walk(c.leftChild); err != nil {
					return err
				}
			}
			if err := walk(pg.rightChild); err != nil {
				return err
			}
		}
		return p.freePage(pgno)
	}
	return walk(rootPg)
}
