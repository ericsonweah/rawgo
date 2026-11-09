package lsm

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrKeyNotFound indicates a key does not exist or has been deleted/expired.
	ErrKeyNotFound = errors.New("lsm: key not found")
	// ErrEmptyKey indicates an empty key was supplied.
	ErrEmptyKey = errors.New("lsm: key cannot be empty")
	// ErrCorruptWAL indicates a WAL record failed CRC32 or framing validation.
	ErrCorruptWAL = errors.New("lsm: corrupt write-ahead log record")
	// ErrCorruptSSTable indicates an SSTable file failed magic header or block validation.
	ErrCorruptSSTable = errors.New("lsm: corrupt sstable file")
	// ErrEngineClosed indicates an operation was attempted on a closed LSM engine.
	ErrEngineClosed = errors.New("lsm: storage engine is closed")
)

var sstableMagic = [8]byte{'R', 'G', 'S', 'S', 'T', 1, 0, 0}

// =============================================================================
// 1. 64-Bit Kirsch-Mitzenmacher Bloom Filter
// =============================================================================

// BloomFilter implements a space-efficient probabilistic set membership filter
// using 64-bit Kirsch-Mitzenmacher double hashing: h_i(x) = (h1(x) + i*h2(x)) mod m.
type BloomFilter struct {
	bits    []uint64
	numBits uint64
	k       uint8
}

// NewBloomFilter creates a BloomFilter sized for expectedItems at bitsPerKey (default 10 bits/key, k=7).
func NewBloomFilter(expectedItems int, bitsPerKey int) *BloomFilter {
	if expectedItems < 8 {
		expectedItems = 8
	}
	if bitsPerKey <= 0 {
		bitsPerKey = 10
	}
	totalBits := uint64(expectedItems*bitsPerKey + 63)
	words := (totalBits + 63) / 64
	if words == 0 {
		words = 1
	}
	k := uint8(float64(bitsPerKey) * 0.69) // ln(2) * bitsPerKey
	if k < 2 {
		k = 2
	}
	if k > 16 {
		k = 16
	}
	return &BloomFilter{
		bits:    make([]uint64, words),
		numBits: words * 64,
		k:       k,
	}
}

func kirschMitzenmacherHash64(data []byte) (uint64, uint64) {
	// FNV-1a 64-bit + SplitMix64 secondary mix
	var h1 uint64 = 14695981039346656037
	for _, b := range data {
		h1 ^= uint64(b)
		h1 *= 1099511628211
	}
	z := h1 + 0x9e3779b97f4a7c15
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	h2 := z ^ (z >> 31)
	if h2 == 0 {
		h2 = 0x517cc1b727220a95
	}
	return h1, h2
}

// Add inserts key into the Bloom filter.
func (bf *BloomFilter) Add(key []byte) {
	if bf == nil || bf.numBits == 0 {
		return
	}
	h1, h2 := kirschMitzenmacherHash64(key)
	for i := uint8(0); i < bf.k; i++ {
		bitPos := (h1 + uint64(i)*h2) % bf.numBits
		bf.bits[bitPos/64] |= 1 << (bitPos % 64)
	}
}

// MayContain reports whether key may be in the set. False returns are 100% guaranteed absent.
func (bf *BloomFilter) MayContain(key []byte) bool {
	if bf == nil || bf.numBits == 0 {
		return true
	}
	h1, h2 := kirschMitzenmacherHash64(key)
	for i := uint8(0); i < bf.k; i++ {
		bitPos := (h1 + uint64(i)*h2) % bf.numBits
		if (bf.bits[bitPos/64] & (1 << (bitPos % 64))) == 0 {
			return false
		}
	}
	return true
}

// MarshalBinary serializes the BloomFilter into bytes.
func (bf *BloomFilter) MarshalBinary() []byte {
	if bf == nil {
		return nil
	}
	out := make([]byte, 1+8+len(bf.bits)*8)
	out[0] = bf.k
	binary.LittleEndian.PutUint64(out[1:9], uint64(len(bf.bits)))
	for i, w := range bf.bits {
		binary.LittleEndian.PutUint64(out[9+i*8:9+(i+1)*8], w)
	}
	return out
}

// UnmarshalBloomFilter reconstructs a BloomFilter from binary bytes.
func UnmarshalBloomFilter(raw []byte) (*BloomFilter, error) {
	if len(raw) < 9 {
		return nil, ErrCorruptSSTable
	}
	k := raw[0]
	words := binary.LittleEndian.Uint64(raw[1:9])
	if uint64(len(raw)) != 9+words*8 || words == 0 {
		return nil, ErrCorruptSSTable
	}
	bits := make([]uint64, words)
	for i := uint64(0); i < words; i++ {
		bits[i] = binary.LittleEndian.Uint64(raw[9+i*8 : 9+(i+1)*8])
	}
	return &BloomFilter{
		bits:    bits,
		numBits: words * 64,
		k:       k,
	}, nil
}

// =============================================================================
// 2. Skip-List MemTable
// =============================================================================

const maxSkipListHeight = 16

// Entry represents a versioned key-value mutation or tombstone in the LSM tree.
type Entry struct {
	Key               []byte `json:"key"`
	Value             []byte `json:"value,omitempty"`
	SeqNum            uint64 `json:"seq_num"`
	Tombstone         bool   `json:"tombstone"`
	ExpiresAtUnixNano int64  `json:"expires_at_unix_nano,omitempty"`
}

// IsExpired reports whether the entry has passed its TTL expiration timestamp at nowNano.
func (e Entry) IsExpired(nowNano int64) bool {
	return e.ExpiresAtUnixNano > 0 && nowNano >= e.ExpiresAtUnixNano
}

type skipNode struct {
	entry Entry
	next  [maxSkipListHeight]*skipNode
	level int
}

// MemTable is a concurrency-safe in-memory ordered skip-list storing recent mutations before SSTable flush.
type MemTable struct {
	mu       sync.RWMutex
	head     *skipNode
	height   int
	count    int
	byteSize int64
	rngState uint64
	minSeq   uint64
	maxSeq   uint64
}

// NewMemTable creates a new ordered skip-list MemTable.
func NewMemTable() *MemTable {
	return &MemTable{
		head:     &skipNode{level: maxSkipListHeight},
		height:   1,
		rngState: 0x853c49e6748fea9b,
	}
}

func (m *MemTable) randomHeight() int {
	h := 1
	for h < maxSkipListHeight {
		// xorshift64*
		x := m.rngState
		x ^= x >> 12
		x ^= x << 25
		x ^= x >> 27
		m.rngState = x
		if ((x * 0x2545F4914F6CDD1D) & 0x3) != 0 { // p = 1/4
			break
		}
		h++
	}
	return h
}

// Put inserts or updates an Entry in the MemTable.
func (m *MemTable) Put(e Entry) {
	m.mu.Lock()
	defer m.mu.Unlock()

	keyCopy := append([]byte(nil), e.Key...)
	valCopy := append([]byte(nil), e.Value...)
	e.Key = keyCopy
	e.Value = valCopy

	if m.minSeq == 0 || e.SeqNum < m.minSeq {
		m.minSeq = e.SeqNum
	}
	if e.SeqNum > m.maxSeq {
		m.maxSeq = e.SeqNum
	}

	var update [maxSkipListHeight]*skipNode
	curr := m.head
	for i := m.height - 1; i >= 0; i-- {
		for curr.next[i] != nil && bytes.Compare(curr.next[i].entry.Key, keyCopy) < 0 {
			curr = curr.next[i]
		}
		update[i] = curr
	}
	target := curr.next[0]
	if target != nil && bytes.Equal(target.entry.Key, keyCopy) {
		m.byteSize += int64(len(valCopy)) - int64(len(target.entry.Value))
		target.entry = e
		return
	}

	lvl := m.randomHeight()
	if lvl > m.height {
		for i := m.height; i < lvl; i++ {
			update[i] = m.head
		}
		m.height = lvl
	}
	node := &skipNode{
		entry: e,
		level: lvl,
	}
	for i := 0; i < lvl; i++ {
		node.next[i] = update[i].next[i]
		update[i].next[i] = node
	}
	m.count++
	m.byteSize += int64(len(keyCopy)+len(valCopy)) + 32
}

// Get looks up key in the MemTable. The second bool reports whether the key was present in the MemTable (even if Tombstone).
func (m *MemTable) Get(key []byte) (Entry, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	curr := m.head
	for i := m.height - 1; i >= 0; i-- {
		for curr.next[i] != nil && bytes.Compare(curr.next[i].entry.Key, key) < 0 {
			curr = curr.next[i]
		}
	}
	target := curr.next[0]
	if target != nil && bytes.Equal(target.entry.Key, key) {
		return Entry{
			Key:               append([]byte(nil), target.entry.Key...),
			Value:             append([]byte(nil), target.entry.Value...),
			SeqNum:            target.entry.SeqNum,
			Tombstone:         target.entry.Tombstone,
			ExpiresAtUnixNano: target.entry.ExpiresAtUnixNano,
		}, true
	}
	return Entry{}, false
}

// Entries returns all entries in sorted key order.
func (m *MemTable) Entries() []Entry {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]Entry, 0, m.count)
	for curr := m.head.next[0]; curr != nil; curr = curr.next[0] {
		out = append(out, Entry{
			Key:               append([]byte(nil), curr.entry.Key...),
			Value:             append([]byte(nil), curr.entry.Value...),
			SeqNum:            curr.entry.SeqNum,
			Tombstone:         curr.entry.Tombstone,
			ExpiresAtUnixNano: curr.entry.ExpiresAtUnixNano,
		})
	}
	return out
}

// ApproximateSize returns the approximate memory footprint in bytes.
func (m *MemTable) ApproximateSize() int64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.byteSize
}

// Len returns the number of keys in the MemTable.
func (m *MemTable) Len() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.count
}

// =============================================================================
// 3. CRC32-Verified Binary Write-Ahead Log (WAL)
// =============================================================================

func encodeWALRecord(e Entry) []byte {
	var body []byte
	var hdr [17]byte
	binary.LittleEndian.PutUint64(hdr[0:8], e.SeqNum)
	if e.Tombstone {
		hdr[8] = 1
	}
	binary.LittleEndian.PutUint64(hdr[9:17], uint64(e.ExpiresAtUnixNano))
	body = append(body, hdr[:]...)
	body = binary.AppendUvarint(body, uint64(len(e.Key)))
	body = binary.AppendUvarint(body, uint64(len(e.Value)))
	body = append(body, e.Key...)
	body = append(body, e.Value...)

	checksum := crc32.ChecksumIEEE(body)
	frame := make([]byte, 8+len(body))
	binary.LittleEndian.PutUint32(frame[0:4], checksum)
	binary.LittleEndian.PutUint32(frame[4:8], uint32(len(body)))
	copy(frame[8:], body)
	return frame
}

func replayWALFile(path string) ([]Entry, uint64, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	var entries []Entry
	var maxSeq uint64
	offset := 0
	for offset < len(raw) {
		if offset+8 > len(raw) {
			return nil, 0, ErrCorruptWAL
		}
		expectedCRC := binary.LittleEndian.Uint32(raw[offset : offset+4])
		bodyLen := int(binary.LittleEndian.Uint32(raw[offset+4 : offset+8]))
		offset += 8
		if bodyLen < 17 || offset+bodyLen > len(raw) {
			return nil, 0, ErrCorruptWAL
		}
		body := raw[offset : offset+bodyLen]
		offset += bodyLen
		if crc32.ChecksumIEEE(body) != expectedCRC {
			return nil, 0, ErrCorruptWAL
		}
		seq := binary.LittleEndian.Uint64(body[0:8])
		tombstone := body[8] == 1
		expNano := int64(binary.LittleEndian.Uint64(body[9:17]))
		pos := 17
		kLen, n1 := binary.Uvarint(body[pos:])
		if n1 <= 0 {
			return nil, 0, ErrCorruptWAL
		}
		pos += n1
		vLen, n2 := binary.Uvarint(body[pos:])
		if n2 <= 0 {
			return nil, 0, ErrCorruptWAL
		}
		pos += n2
		if pos+int(kLen)+int(vLen) != len(body) {
			return nil, 0, ErrCorruptWAL
		}
		key := append([]byte(nil), body[pos:pos+int(kLen)]...)
		pos += int(kLen)
		val := append([]byte(nil), body[pos:pos+int(vLen)]...)
		if seq > maxSeq {
			maxSeq = seq
		}
		entries = append(entries, Entry{
			Key:               key,
			Value:             val,
			SeqNum:            seq,
			Tombstone:         tombstone,
			ExpiresAtUnixNano: expNano,
		})
	}
	return entries, maxSeq, nil
}

// =============================================================================
// 4. Prefix-Compressed Block-Indexed SSTable with Embedded Bloom Filter
// =============================================================================

type sstableBlockIndexEntry struct {
	FirstKey []byte
	Offset   uint64
	Length   uint64
}

// SSTableMetadata describes an immutable on-disk SSTable file.
type SSTableMetadata struct {
	ID         string `json:"id"`
	Path       string `json:"path"`
	Level      int    `json:"level"`
	EntryCount int    `json:"entry_count"`
	BlockCount int    `json:"block_count"`
	ByteSize   int64  `json:"byte_size"`
	MinKey     string `json:"min_key"`
	MaxKey     string `json:"max_key"`
	MinSeq     uint64 `json:"min_seq"`
	MaxSeq     uint64 `json:"max_seq"`
}

// SSTable represents an immutable sorted string table with prefix-compressed data blocks,
// sparse block index, and embedded 64-bit Kirsch-Mitzenmacher Bloom filter.
type SSTable struct {
	meta   SSTableMetadata
	raw    []byte
	index  []sstableBlockIndexEntry
	bloom  *BloomFilter
	minKey []byte
	maxKey []byte
}

func sharedPrefixLength(a, b []byte) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	return i
}

// writeSSTable builds a prefix-compressed SSTable file with a sparse block index and Bloom filter.
func writeSSTable(path string, id string, level int, entries []Entry, blockKeys int, bloomBitsPerKey int) (*SSTable, error) {
	if blockKeys <= 0 {
		blockKeys = 16
	}
	bloom := NewBloomFilter(len(entries), bloomBitsPerKey)
	var buf bytes.Buffer
	// 8-byte magic header at start
	buf.Write(sstableMagic[:])

	var indexEntries []sstableBlockIndexEntry
	var minSeq, maxSeq uint64
	var minKey, maxKey []byte

	for i := 0; i < len(entries); i += blockKeys {
		end := i + blockKeys
		if end > len(entries) {
			end = len(entries)
		}
		chunk := entries[i:end]
		blockOffset := uint64(buf.Len())

		var blockBuf bytes.Buffer
		var countHdr [4]byte
		binary.LittleEndian.PutUint32(countHdr[:], uint32(len(chunk)))
		blockBuf.Write(countHdr[:])

		var prevKey []byte
		for _, e := range chunk {
			bloom.Add(e.Key)
			if minKey == nil || bytes.Compare(e.Key, minKey) < 0 {
				minKey = append([]byte(nil), e.Key...)
			}
			if maxKey == nil || bytes.Compare(e.Key, maxKey) > 0 {
				maxKey = append([]byte(nil), e.Key...)
			}
			if minSeq == 0 || e.SeqNum < minSeq {
				minSeq = e.SeqNum
			}
			if e.SeqNum > maxSeq {
				maxSeq = e.SeqNum
			}

			shared := sharedPrefixLength(prevKey, e.Key)
			unshared := len(e.Key) - shared

			var ubuf [binary.MaxVarintLen64 * 4]byte
			n := binary.PutUvarint(ubuf[0:], uint64(shared))
			n += binary.PutUvarint(ubuf[n:], uint64(unshared))
			n += binary.PutUvarint(ubuf[n:], uint64(len(e.Value)))
			n += binary.PutUvarint(ubuf[n:], e.SeqNum)
			blockBuf.Write(ubuf[:n])

			flagByte := byte(0)
			if e.Tombstone {
				flagByte = 1
			}
			blockBuf.WriteByte(flagByte)

			var expBytes [8]byte
			binary.LittleEndian.PutUint64(expBytes[:], uint64(e.ExpiresAtUnixNano))
			blockBuf.Write(expBytes[:])

			blockBuf.Write(e.Key[shared:])
			blockBuf.Write(e.Value)
			prevKey = e.Key
		}

		blockBytes := blockBuf.Bytes()
		var crcBytes [4]byte
		binary.LittleEndian.PutUint32(crcBytes[:], crc32.ChecksumIEEE(blockBytes))
		buf.Write(blockBytes)
		buf.Write(crcBytes[:])

		indexEntries = append(indexEntries, sstableBlockIndexEntry{
			FirstKey: append([]byte(nil), chunk[0].Key...),
			Offset:   blockOffset,
			Length:   uint64(len(blockBytes) + 4),
		})
	}

	// Write sparse block index
	indexOffset := uint64(buf.Len())
	var indexBuf bytes.Buffer
	var idxCount [4]byte
	binary.LittleEndian.PutUint32(idxCount[:], uint32(len(indexEntries)))
	indexBuf.Write(idxCount[:])
	for _, ie := range indexEntries {
		var ubuf [binary.MaxVarintLen64 * 3]byte
		n := binary.PutUvarint(ubuf[0:], uint64(len(ie.FirstKey)))
		n += binary.PutUvarint(ubuf[n:], ie.Offset)
		n += binary.PutUvarint(ubuf[n:], ie.Length)
		indexBuf.Write(ubuf[:n])
		indexBuf.Write(ie.FirstKey)
	}
	buf.Write(indexBuf.Bytes())
	indexLen := uint64(indexBuf.Len())

	// Write Bloom filter
	bloomOffset := uint64(buf.Len())
	bloomBytes := bloom.MarshalBinary()
	buf.Write(bloomBytes)
	bloomLen := uint64(len(bloomBytes))

	// Write 68-byte footer:
	// [IndexOffset(8)][IndexLen(8)][BloomOffset(8)][BloomLen(8)][MinSeq(8)][MaxSeq(8)][EntryCount(8)][Level(4)][Magic(8)]
	var footer [68]byte
	binary.LittleEndian.PutUint64(footer[0:8], indexOffset)
	binary.LittleEndian.PutUint64(footer[8:16], indexLen)
	binary.LittleEndian.PutUint64(footer[16:24], bloomOffset)
	binary.LittleEndian.PutUint64(footer[24:32], bloomLen)
	binary.LittleEndian.PutUint64(footer[32:40], minSeq)
	binary.LittleEndian.PutUint64(footer[40:48], maxSeq)
	binary.LittleEndian.PutUint64(footer[48:56], uint64(len(entries)))
	binary.LittleEndian.PutUint32(footer[56:60], uint32(level))
	copy(footer[60:68], sstableMagic[:])
	buf.Write(footer[:])

	finalBytes := buf.Bytes()
	if err := os.WriteFile(path, finalBytes, 0o644); err != nil {
		return nil, err
	}

	return &SSTable{
		meta: SSTableMetadata{
			ID:         id,
			Path:       path,
			Level:      level,
			EntryCount: len(entries),
			BlockCount: len(indexEntries),
			ByteSize:   int64(len(finalBytes)),
			MinKey:     string(minKey),
			MaxKey:     string(maxKey),
			MinSeq:     minSeq,
			MaxSeq:     maxSeq,
		},
		raw:    finalBytes,
		index:  indexEntries,
		bloom:  bloom,
		minKey: minKey,
		maxKey: maxKey,
	}, nil
}

func openSSTable(path string, id string) (*SSTable, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(raw) < 76 {
		return nil, ErrCorruptSSTable
	}
	if !bytes.Equal(raw[:8], sstableMagic[:]) || !bytes.Equal(raw[len(raw)-8:], sstableMagic[:]) {
		return nil, ErrCorruptSSTable
	}
	footer := raw[len(raw)-68:]
	indexOffset := binary.LittleEndian.Uint64(footer[0:8])
	indexLen := binary.LittleEndian.Uint64(footer[8:16])
	bloomOffset := binary.LittleEndian.Uint64(footer[16:24])
	bloomLen := binary.LittleEndian.Uint64(footer[24:32])
	minSeq := binary.LittleEndian.Uint64(footer[32:40])
	maxSeq := binary.LittleEndian.Uint64(footer[40:48])
	entryCount := int(binary.LittleEndian.Uint64(footer[48:56]))
	level := int(binary.LittleEndian.Uint32(footer[56:60]))

	if indexOffset+indexLen > uint64(len(raw)-68) || bloomOffset+bloomLen > uint64(len(raw)-68) {
		return nil, ErrCorruptSSTable
	}

	idxBytes := raw[indexOffset : indexOffset+indexLen]
	if len(idxBytes) < 4 {
		return nil, ErrCorruptSSTable
	}
	blockCount := int(binary.LittleEndian.Uint32(idxBytes[0:4]))
	pos := 4
	indexEntries := make([]sstableBlockIndexEntry, 0, blockCount)
	for i := 0; i < blockCount; i++ {
		kLen, n1 := binary.Uvarint(idxBytes[pos:])
		if n1 <= 0 {
			return nil, ErrCorruptSSTable
		}
		pos += n1
		blkOff, n2 := binary.Uvarint(idxBytes[pos:])
		if n2 <= 0 {
			return nil, ErrCorruptSSTable
		}
		pos += n2
		blkLen, n3 := binary.Uvarint(idxBytes[pos:])
		if n3 <= 0 {
			return nil, ErrCorruptSSTable
		}
		pos += n3
		if pos+int(kLen) > len(idxBytes) {
			return nil, ErrCorruptSSTable
		}
		fk := append([]byte(nil), idxBytes[pos:pos+int(kLen)]...)
		pos += int(kLen)
		indexEntries = append(indexEntries, sstableBlockIndexEntry{
			FirstKey: fk,
			Offset:   blkOff,
			Length:   blkLen,
		})
	}

	bloom, err := UnmarshalBloomFilter(raw[bloomOffset : bloomOffset+bloomLen])
	if err != nil {
		return nil, err
	}

	sst := &SSTable{
		meta: SSTableMetadata{
			ID:         id,
			Path:       path,
			Level:      level,
			EntryCount: entryCount,
			BlockCount: blockCount,
			ByteSize:   int64(len(raw)),
			MinSeq:     minSeq,
			MaxSeq:     maxSeq,
		},
		raw:   raw,
		index: indexEntries,
		bloom: bloom,
	}
	allEntries, err := sst.decodeAllEntries()
	if err != nil {
		return nil, err
	}
	if len(allEntries) > 0 {
		sst.minKey = append([]byte(nil), allEntries[0].Key...)
		sst.maxKey = append([]byte(nil), allEntries[len(allEntries)-1].Key...)
		sst.meta.MinKey = string(sst.minKey)
		sst.meta.MaxKey = string(sst.maxKey)
	}
	return sst, nil
}

func (s *SSTable) decodeBlock(ie sstableBlockIndexEntry) ([]Entry, error) {
	if ie.Offset+ie.Length > uint64(len(s.raw)) || ie.Length < 8 {
		return nil, ErrCorruptSSTable
	}
	blockWithCRC := s.raw[ie.Offset : ie.Offset+ie.Length]
	payload := blockWithCRC[:len(blockWithCRC)-4]
	expectedCRC := binary.LittleEndian.Uint32(blockWithCRC[len(blockWithCRC)-4:])
	if crc32.ChecksumIEEE(payload) != expectedCRC {
		return nil, ErrCorruptSSTable
	}

	count := int(binary.LittleEndian.Uint32(payload[0:4]))
	pos := 4
	out := make([]Entry, 0, count)
	var prevKey []byte
	for i := 0; i < count; i++ {
		shared, n1 := binary.Uvarint(payload[pos:])
		if n1 <= 0 {
			return nil, ErrCorruptSSTable
		}
		pos += n1
		unshared, n2 := binary.Uvarint(payload[pos:])
		if n2 <= 0 {
			return nil, ErrCorruptSSTable
		}
		pos += n2
		valLen, n3 := binary.Uvarint(payload[pos:])
		if n3 <= 0 {
			return nil, ErrCorruptSSTable
		}
		pos += n3
		seq, n4 := binary.Uvarint(payload[pos:])
		if n4 <= 0 {
			return nil, ErrCorruptSSTable
		}
		pos += n4
		if pos+9+int(unshared)+int(valLen) > len(payload) || int(shared) > len(prevKey) {
			return nil, ErrCorruptSSTable
		}
		tombstone := payload[pos] == 1
		pos++
		expNano := int64(binary.LittleEndian.Uint64(payload[pos : pos+8]))
		pos += 8

		fullKey := make([]byte, int(shared)+int(unshared))
		copy(fullKey[:int(shared)], prevKey[:int(shared)])
		copy(fullKey[int(shared):], payload[pos:pos+int(unshared)])
		pos += int(unshared)

		val := append([]byte(nil), payload[pos:pos+int(valLen)]...)
		pos += int(valLen)

		prevKey = fullKey
		out = append(out, Entry{
			Key:               fullKey,
			Value:             val,
			SeqNum:            seq,
			Tombstone:         tombstone,
			ExpiresAtUnixNano: expNano,
		})
	}
	return out, nil
}

// Get searches the SSTable for key using the Bloom filter and sparse block index.
// The second boolean reports whether the Bloom filter rejected the lookup before touching any data blocks.
func (s *SSTable) Get(key []byte) (Entry, bool, bool, error) {
	if len(s.minKey) > 0 && (bytes.Compare(key, s.minKey) < 0 || bytes.Compare(key, s.maxKey) > 0) {
		return Entry{}, false, true, nil
	}
	if !s.bloom.MayContain(key) {
		return Entry{}, false, true, nil
	}
	if len(s.index) == 0 {
		return Entry{}, false, false, nil
	}
	// Binary search sparse index for largest FirstKey <= key
	blkIdx := sort.Search(len(s.index), func(i int) bool {
		return bytes.Compare(s.index[i].FirstKey, key) > 0
	}) - 1
	if blkIdx < 0 {
		return Entry{}, false, false, nil
	}
	entries, err := s.decodeBlock(s.index[blkIdx])
	if err != nil {
		return Entry{}, false, false, err
	}
	idx := sort.Search(len(entries), func(i int) bool {
		return bytes.Compare(entries[i].Key, key) >= 0
	})
	if idx < len(entries) && bytes.Equal(entries[idx].Key, key) {
		return entries[idx], true, false, nil
	}
	return Entry{}, false, false, nil
}

func (s *SSTable) decodeAllEntries() ([]Entry, error) {
	out := make([]Entry, 0, s.meta.EntryCount)
	for _, ie := range s.index {
		blk, err := s.decodeBlock(ie)
		if err != nil {
			return nil, err
		}
		out = append(out, blk...)
	}
	return out, nil
}

// =============================================================================
// 5. LSM-Tree Storage Engine with Leveled Compaction & Range Iterators
// =============================================================================

// Options configures the LSM-Tree storage engine.
type Options struct {
	Dir                        string `json:"dir"`
	MemTableFlushThreshold     int64  `json:"memtable_flush_threshold"`
	BlockKeys                  int    `json:"block_keys"`
	BloomBitsPerKey            int    `json:"bloom_bits_per_key"`
	L0CompactionTrigger        int    `json:"l0_compaction_trigger"`
	MaxLevels                  int    `json:"max_levels"`
	LevelMultiplier            int    `json:"level_multiplier"`
}

func (o Options) withDefaults() Options {
	if o.MemTableFlushThreshold <= 0 {
		o.MemTableFlushThreshold = 64 * 1024 // 64 KiB default
	}
	if o.BlockKeys <= 0 {
		o.BlockKeys = 16
	}
	if o.BloomBitsPerKey <= 0 {
		o.BloomBitsPerKey = 10
	}
	if o.L0CompactionTrigger <= 0 {
		o.L0CompactionTrigger = 4
	}
	if o.MaxLevels <= 0 {
		o.MaxLevels = 4
	}
	if o.LevelMultiplier <= 0 {
		o.LevelMultiplier = 4
	}
	return o
}

// Stats reports operational telemetry for the LSM-Tree engine.
type Stats struct {
	ActiveMemTableKeys   int                 `json:"active_memtable_keys"`
	ActiveMemTableBytes  int64               `json:"active_memtable_bytes"`
	SeqNum               uint64              `json:"seq_num"`
	FlushesTotal         uint64              `json:"flushes_total"`
	CompactionsTotal     uint64              `json:"compactions_total"`
	BloomFilterSavedOps  uint64              `json:"bloom_filter_saved_ops"`
	SSTableBlockReads    uint64              `json:"sstable_block_reads"`
	Levels               [][]SSTableMetadata `json:"levels"`
}

// BatchOp represents a single Put or Delete inside an atomic WriteBatch.
type BatchOp struct {
	Key       []byte
	Value     []byte
	Delete    bool
	TTL       time.Duration
}

// Engine is a zero-dependency LSM-Tree & SSTable storage engine.
type Engine struct {
	mu               sync.RWMutex
	opts             Options
	mem              *MemTable
	walFile          *os.File
	walPath          string
	levels           [][]*SSTable
	seq              atomic.Uint64
	sstSeq           atomic.Uint64
	flushesTotal     atomic.Uint64
	compactionsTotal atomic.Uint64
	bloomSavedOps    atomic.Uint64
	blockReads       atomic.Uint64
	closed           bool
}

// Open opens or initializes an LSM-Tree storage engine in opts.Dir.
func Open(opts Options) (*Engine, error) {
	opts = opts.withDefaults()
	if strings.TrimSpace(opts.Dir) == "" {
		return nil, errors.New("lsm: directory path is required")
	}
	if err := os.MkdirAll(opts.Dir, 0o755); err != nil {
		return nil, err
	}

	eng := &Engine{
		opts:    opts,
		mem:     NewMemTable(),
		walPath: filepath.Join(opts.Dir, "wal.log"),
		levels:  make([][]*SSTable, opts.MaxLevels),
	}

	// Discover existing SSTable files (`sst_L<level>_<seq>.sst`)
	entries, err := os.ReadDir(opts.Dir)
	if err != nil {
		return nil, err
	}
	var sstFiles []string
	for _, de := range entries {
		if !de.IsDir() && strings.HasSuffix(de.Name(), ".sst") {
			sstFiles = append(sstFiles, de.Name())
		}
	}
	sort.Strings(sstFiles)
	var maxSeq uint64
	for _, name := range sstFiles {
		full := filepath.Join(opts.Dir, name)
		id := strings.TrimSuffix(name, ".sst")
		sst, err := openSSTable(full, id)
		if err != nil {
			return nil, err
		}
		lvl := sst.meta.Level
		if lvl < 0 {
			lvl = 0
		}
		if lvl >= len(eng.levels) {
			lvl = len(eng.levels) - 1
		}
		eng.levels[lvl] = append(eng.levels[lvl], sst)
		if sst.meta.MaxSeq > maxSeq {
			maxSeq = sst.meta.MaxSeq
		}
		eng.sstSeq.Add(1)
	}
	// Sort L0 newest-first (by MaxSeq descending) and L1+ by MinKey ascending
	eng.sortLevelTablesLocked()

	// Replay WAL into MemTable
	walEntries, walMaxSeq, err := replayWALFile(eng.walPath)
	if err != nil {
		return nil, err
	}
	if walMaxSeq > maxSeq {
		maxSeq = walMaxSeq
	}
	for _, e := range walEntries {
		eng.mem.Put(e)
	}
	eng.seq.Store(maxSeq)

	wf, err := os.OpenFile(eng.walPath, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	eng.walFile = wf
	return eng, nil
}

func (e *Engine) sortLevelTablesLocked() {
	if len(e.levels) == 0 {
		return
	}
	sort.Slice(e.levels[0], func(i, j int) bool {
		return e.levels[0][i].meta.MaxSeq > e.levels[0][j].meta.MaxSeq
	})
	for lvl := 1; lvl < len(e.levels); lvl++ {
		sort.Slice(e.levels[lvl], func(i, j int) bool {
			return bytes.Compare(e.levels[lvl][i].minKey, e.levels[lvl][j].minKey) < 0
		})
	}
}

// Put writes a key-value entry to the WAL and MemTable, triggering an SSTable flush if threshold is reached.
func (e *Engine) Put(key, value []byte) error {
	return e.PutWithTTL(key, value, 0)
}

// PutWithTTL writes a key-value entry with an optional TTL duration.
func (e *Engine) PutWithTTL(key, value []byte, ttl time.Duration) error {
	if len(key) == 0 {
		return ErrEmptyKey
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrEngineClosed
	}

	seq := e.seq.Add(1)
	var expNano int64
	if ttl > 0 {
		expNano = time.Now().Add(ttl).UnixNano()
	}
	ent := Entry{
		Key:               append([]byte(nil), key...),
		Value:             append([]byte(nil), value...),
		SeqNum:            seq,
		Tombstone:         false,
		ExpiresAtUnixNano: expNano,
	}
	if err := e.appendWALLocked(ent); err != nil {
		return err
	}
	e.mem.Put(ent)

	if e.mem.ApproximateSize() >= e.opts.MemTableFlushThreshold {
		return e.flushLocked()
	}
	return nil
}

// Delete writes a tombstone marker for key to the WAL and MemTable.
func (e *Engine) Delete(key []byte) error {
	if len(key) == 0 {
		return ErrEmptyKey
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrEngineClosed
	}

	seq := e.seq.Add(1)
	ent := Entry{
		Key:       append([]byte(nil), key...),
		SeqNum:    seq,
		Tombstone: true,
	}
	if err := e.appendWALLocked(ent); err != nil {
		return err
	}
	e.mem.Put(ent)

	if e.mem.ApproximateSize() >= e.opts.MemTableFlushThreshold {
		return e.flushLocked()
	}
	return nil
}

// WriteBatch applies a batch of Put and Delete operations atomically.
func (e *Engine) WriteBatch(ops []BatchOp) error {
	if len(ops) == 0 {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrEngineClosed
	}

	now := time.Now()
	var walBuf bytes.Buffer
	entries := make([]Entry, 0, len(ops))
	for _, op := range ops {
		if len(op.Key) == 0 {
			return ErrEmptyKey
		}
		seq := e.seq.Add(1)
		var expNano int64
		if op.TTL > 0 && !op.Delete {
			expNano = now.Add(op.TTL).UnixNano()
		}
		ent := Entry{
			Key:               append([]byte(nil), op.Key...),
			Value:             append([]byte(nil), op.Value...),
			SeqNum:            seq,
			Tombstone:         op.Delete,
			ExpiresAtUnixNano: expNano,
		}
		walBuf.Write(encodeWALRecord(ent))
		entries = append(entries, ent)
	}
	if _, err := e.walFile.Write(walBuf.Bytes()); err != nil {
		return err
	}
	for _, ent := range entries {
		e.mem.Put(ent)
	}
	if e.mem.ApproximateSize() >= e.opts.MemTableFlushThreshold {
		return e.flushLocked()
	}
	return nil
}

func (e *Engine) appendWALLocked(ent Entry) error {
	frame := encodeWALRecord(ent)
	_, err := e.walFile.Write(frame)
	return err
}

// Get retrieves the latest non-deleted, non-expired value for key across MemTable and L0..Ln SSTables.
func (e *Engine) Get(key []byte) ([]byte, bool, error) {
	if len(key) == 0 {
		return nil, false, ErrEmptyKey
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed {
		return nil, false, ErrEngineClosed
	}

	nowNano := time.Now().UnixNano()
	if ent, ok := e.mem.Get(key); ok {
		if ent.Tombstone || ent.IsExpired(nowNano) {
			return nil, false, nil
		}
		return ent.Value, true, nil
	}

	// Search L0 newest-first, then L1..Ln
	for _, lvlTables := range e.levels {
		for _, sst := range lvlTables {
			ent, found, bloomSkipped, err := sst.Get(key)
			if err != nil {
				return nil, false, err
			}
			if bloomSkipped {
				e.bloomSavedOps.Add(1)
				continue
			}
			e.blockReads.Add(1)
			if found {
				if ent.Tombstone || ent.IsExpired(nowNano) {
					return nil, false, nil
				}
				return append([]byte(nil), ent.Value...), true, nil
			}
		}
	}
	return nil, false, nil
}

// Flush forces the active MemTable to flush into a new L0 SSTable and resets the WAL.
func (e *Engine) Flush() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrEngineClosed
	}
	return e.flushLocked()
}

func (e *Engine) flushLocked() error {
	entries := e.mem.Entries()
	if len(entries) == 0 {
		return nil
	}
	sstID := fmt.Sprintf("sst_L0_%06d", e.sstSeq.Add(1))
	sstPath := filepath.Join(e.opts.Dir, sstID+".sst")
	sst, err := writeSSTable(sstPath, sstID, 0, entries, e.opts.BlockKeys, e.opts.BloomBitsPerKey)
	if err != nil {
		return err
	}
	e.levels[0] = append([]*SSTable{sst}, e.levels[0]...)
	e.mem = NewMemTable()
	e.flushesTotal.Add(1)

	// Truncate and reset WAL
	if e.walFile != nil {
		_ = e.walFile.Close()
	}
	wf, err := os.OpenFile(e.walPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	e.walFile = wf

	if len(e.levels[0]) >= e.opts.L0CompactionTrigger {
		return e.compactLevelLocked(0)
	}
	return nil
}

// CompactAll runs leveled compaction across all levels from L0 to MaxLevels-2.
func (e *Engine) CompactAll() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrEngineClosed
	}
	if e.mem.Len() > 0 {
		if err := e.flushLocked(); err != nil {
			return err
		}
	}
	for lvl := 0; lvl < len(e.levels)-1; lvl++ {
		if len(e.levels[lvl]) > 0 {
			if err := e.compactLevelLocked(lvl); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *Engine) compactLevelLocked(level int) error {
	if level < 0 || level >= len(e.levels)-1 || len(e.levels[level]) == 0 {
		return nil
	}
	nextLevel := level + 1
	dropTombstones := nextLevel == len(e.levels)-1

	var allLists [][]Entry
	oldTables := append([]*SSTable(nil), e.levels[level]...)
	oldNextTables := append([]*SSTable(nil), e.levels[nextLevel]...)

	for _, t := range oldTables {
		ents, err := t.decodeAllEntries()
		if err != nil {
			return err
		}
		allLists = append(allLists, ents)
	}
	for _, t := range oldNextTables {
		ents, err := t.decodeAllEntries()
		if err != nil {
			return err
		}
		allLists = append(allLists, ents)
	}

	merged := kWayMergeEntries(allLists, dropTombstones, time.Now().UnixNano())

	var newNextTables []*SSTable
	if len(merged) > 0 {
		sstID := fmt.Sprintf("sst_L%d_%06d", nextLevel, e.sstSeq.Add(1))
		sstPath := filepath.Join(e.opts.Dir, sstID+".sst")
		sst, err := writeSSTable(sstPath, sstID, nextLevel, merged, e.opts.BlockKeys, e.opts.BloomBitsPerKey)
		if err != nil {
			return err
		}
		newNextTables = append(newNextTables, sst)
	}

	e.levels[level] = nil
	e.levels[nextLevel] = newNextTables
	e.compactionsTotal.Add(1)

	for _, t := range oldTables {
		_ = os.Remove(t.meta.Path)
	}
	for _, t := range oldNextTables {
		_ = os.Remove(t.meta.Path)
	}
	return nil
}

// kWayMergeEntries merges multiple sorted Entry slices, keeping only the highest SeqNum per key
// and optionally pruning tombstones and expired entries.
func kWayMergeEntries(lists [][]Entry, dropTombstones bool, nowNano int64) []Entry {
	var flat []Entry
	for _, l := range lists {
		flat = append(flat, l...)
	}
	if len(flat) == 0 {
		return nil
	}
	sort.Slice(flat, func(i, j int) bool {
		cmp := bytes.Compare(flat[i].Key, flat[j].Key)
		if cmp != 0 {
			return cmp < 0
		}
		return flat[i].SeqNum > flat[j].SeqNum // highest sequence number first
	})

	deduped := make([]Entry, 0, len(flat))
	var lastKey []byte
	for i, ent := range flat {
		if i > 0 && bytes.Equal(ent.Key, lastKey) {
			continue
		}
		lastKey = ent.Key
		if ent.IsExpired(nowNano) {
			if !dropTombstones {
				ent.Tombstone = true
				ent.Value = nil
				deduped = append(deduped, ent)
			}
			continue
		}
		if ent.Tombstone && dropTombstones {
			continue
		}
		deduped = append(deduped, ent)
	}
	return deduped
}

// Scan returns all live entries with keys in [startKey, endKey) in ascending lexicographical order.
// If endKey is nil/empty, scans to the end of the keyspace. If limit > 0, returns at most limit entries.
func (e *Engine) Scan(startKey, endKey []byte, limit int) ([]Entry, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed {
		return nil, ErrEngineClosed
	}

	var lists [][]Entry
	lists = append(lists, e.mem.Entries())
	for _, lvlTables := range e.levels {
		for _, sst := range lvlTables {
			if len(endKey) > 0 && len(sst.minKey) > 0 && bytes.Compare(sst.minKey, endKey) >= 0 {
				continue
			}
			if len(startKey) > 0 && len(sst.maxKey) > 0 && bytes.Compare(sst.maxKey, startKey) < 0 {
				continue
			}
			ents, err := sst.decodeAllEntries()
			if err != nil {
				return nil, err
			}
			lists = append(lists, ents)
		}
	}

	merged := kWayMergeEntries(lists, true, time.Now().UnixNano())
	var out []Entry
	for _, ent := range merged {
		if len(startKey) > 0 && bytes.Compare(ent.Key, startKey) < 0 {
			continue
		}
		if len(endKey) > 0 && bytes.Compare(ent.Key, endKey) >= 0 {
			break
		}
		out = append(out, ent)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// ScanPrefix returns all live entries whose key starts with prefix.
func (e *Engine) ScanPrefix(prefix []byte, limit int) ([]Entry, error) {
	var endKey []byte
	if len(prefix) > 0 {
		endKey = prefixSuccessor(prefix)
	}
	return e.Scan(prefix, endKey, limit)
}

func prefixSuccessor(prefix []byte) []byte {
	out := append([]byte(nil), prefix...)
	for i := len(out) - 1; i >= 0; i-- {
		if out[i] < 0xff {
			out[i]++
			return out[:i+1]
		}
	}
	return nil
}

// Stats returns operational telemetry for the LSM-Tree storage engine.
func (e *Engine) Stats() Stats {
	e.mu.RLock()
	defer e.mu.RUnlock()

	levelsMeta := make([][]SSTableMetadata, len(e.levels))
	for i, lvl := range e.levels {
		levelsMeta[i] = make([]SSTableMetadata, len(lvl))
		for j, sst := range lvl {
			levelsMeta[i][j] = sst.meta
		}
	}
	return Stats{
		ActiveMemTableKeys:  e.mem.Len(),
		ActiveMemTableBytes: e.mem.ApproximateSize(),
		SeqNum:              e.seq.Load(),
		FlushesTotal:        e.flushesTotal.Load(),
		CompactionsTotal:    e.compactionsTotal.Load(),
		BloomFilterSavedOps: e.bloomSavedOps.Load(),
		SSTableBlockReads:   e.blockReads.Load(),
		Levels:              levelsMeta,
	}
}

// Close flushes WAL file descriptors and closes the LSM engine.
func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	e.closed = true
	if e.walFile != nil {
		err := e.walFile.Close()
		e.walFile = nil
		return err
	}
	return nil
}

var _ io.Closer = (*Engine)(nil)
