package lsm

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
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
	// ErrCorruptWAL indicates a WAL record failed CRC32/CRC32C or framing validation.
	ErrCorruptWAL = errors.New("lsm: corrupt write-ahead log record")
	// ErrCorruptSSTable indicates an SSTable file failed magic header, metadata, or block validation.
	ErrCorruptSSTable = errors.New("lsm: corrupt sstable file")
	// ErrCorruptManifest indicates a MANIFEST file failed magic header, framing, or CRC32C validation.
	ErrCorruptManifest = errors.New("lsm: corrupt manifest file")
	// ErrEngineClosed indicates an operation was attempted on a closed LSM engine.
	ErrEngineClosed = errors.New("lsm: storage engine is closed")
	// ErrDirLocked indicates another active Engine holds the exclusive writer lock on Dir.
	ErrDirLocked = errors.New("lsm: directory is locked by another writer")
	// ErrPayloadTooLarge indicates a key or value exceeds Options.MaxKeyBytes or Options.MaxValueBytes.
	ErrPayloadTooLarge = errors.New("lsm: key or value exceeds configured limit")
)

var (
	sstableMagic   = [8]byte{'R', 'G', 'S', 'S', 'T', 1, 0, 0}
	sstableMagicV2 = [8]byte{'R', 'G', 'S', 'S', 'T', 2, 0, 0}
	walMagicV2     = [8]byte{'R', 'G', 'L', 'S', 'M', 'W', 'L', '2'}
	manifestMagic  = [8]byte{'R', 'G', 'L', 'S', 'M', 'M', 'F', 1}

	crc32cTable = crc32.MakeTable(crc32.Castagnoli)

	globalSSTCacheID atomic.Uint64

	inProcessDirLocksMu sync.Mutex
	inProcessDirLocks   = make(map[string]struct{})
)

const (
	sstableV1FooterSize = 68
	sstableV2FooterSize = 88

	defaultMaxKeyBytes        = 64 * 1024        // 64 KiB
	defaultMaxValueBytes      = 64 * 1024 * 1024 // 64 MiB
	defaultBlockCacheCapacity = 256
)

func checksumCRC32C(data []byte) uint32 {
	return crc32.Checksum(data, crc32cTable)
}

func canonicalLockPath(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved), nil
	}
	return filepath.Clean(abs), nil
}

func inProcessClaimDir(dir string) (string, error) {
	canonical, err := canonicalLockPath(dir)
	if err != nil {
		return "", err
	}
	inProcessDirLocksMu.Lock()
	defer inProcessDirLocksMu.Unlock()
	if _, exists := inProcessDirLocks[canonical]; exists {
		return "", ErrDirLocked
	}
	inProcessDirLocks[canonical] = struct{}{}
	return canonical, nil
}

func inProcessReleaseDir(canonical string) {
	if canonical == "" {
		return
	}
	inProcessDirLocksMu.Lock()
	delete(inProcessDirLocks, canonical)
	inProcessDirLocksMu.Unlock()
}

// Bool returns a pointer to v for configuring optional boolean Options fields such as TruncateCorruptTail.
func Bool(v bool) *bool {
	return &v
}

// SyncMode controls when WAL mutations are fsynced to stable storage.
type SyncMode int

const (
	// SyncBatch (default 0) fsyncs the WAL on WriteBatch, explicit Sync(), and Flush/Compaction boundaries.
	SyncBatch SyncMode = iota
	// SyncAlways fsyncs the WAL after every Put, PutWithTTL, Delete, and WriteBatch.
	SyncAlways
	// SyncNone skips automatic WAL fsyncs on mutations, relying on OS page cache unless Sync() is called.
	SyncNone
)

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
	if words == 0 || words > uint64(len(raw)-9)/8 || uint64(len(raw)) != 9+words*8 {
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
// 2. MVCC Skip-List MemTable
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

func cloneEntry(e Entry) Entry {
	var keyCopy []byte
	if e.Key != nil {
		keyCopy = make([]byte, len(e.Key))
		copy(keyCopy, e.Key)
	}
	var valCopy []byte
	if len(e.Value) > 0 {
		valCopy = make([]byte, len(e.Value))
		copy(valCopy, e.Value)
	}
	return Entry{
		Key:               keyCopy,
		Value:             valCopy,
		SeqNum:            e.SeqNum,
		Tombstone:         e.Tombstone,
		ExpiresAtUnixNano: e.ExpiresAtUnixNano,
	}
}

func compareKeySeq(aKey []byte, aSeq uint64, bKey []byte, bSeq uint64) int {
	if cmp := bytes.Compare(aKey, bKey); cmp != 0 {
		return cmp
	}
	if aSeq > bSeq {
		return -1
	}
	if aSeq < bSeq {
		return 1
	}
	return 0
}

type skipNode struct {
	entry Entry
	next  [maxSkipListHeight]*skipNode
	level int
}

// MemTable is a concurrency-safe in-memory ordered MVCC skip-list storing recent mutations before SSTable flush.
// Nodes are ordered by (Key ASC, SeqNum DESC) so point-in-time snapshots can read older versions while pinned.
type MemTable struct {
	mu          sync.RWMutex
	head        *skipNode
	height      int
	count       int
	nodeCount   int
	byteSize    int64
	rngState    uint64
	minSeq      uint64
	maxSeq      uint64
	pinnedCount atomic.Int32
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
		x := m.rngState
		x ^= x >> 12
		x ^= x << 25
		x ^= x >> 27
		m.rngState = x
		if ((x * 0x2545F4914F6CDD1D) & 0x3) != 0 {
			break
		}
		h++
	}
	return h
}

// Put inserts or updates an Entry in the MemTable.
func (m *MemTable) Put(e Entry) {
	keyCopy := make([]byte, len(e.Key))
	copy(keyCopy, e.Key)
	var valCopy []byte
	if len(e.Value) > 0 {
		valCopy = make([]byte, len(e.Value))
		copy(valCopy, e.Value)
	}
	e.Key = keyCopy
	e.Value = valCopy
	m.putOwned(e)
}

// putOwned inserts an Entry whose Key and Value slices are already owned and immutable.
func (m *MemTable) putOwned(e Entry) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.minSeq == 0 || e.SeqNum < m.minSeq {
		m.minSeq = e.SeqNum
	}
	if e.SeqNum > m.maxSeq {
		m.maxSeq = e.SeqNum
	}

	var update [maxSkipListHeight]*skipNode
	curr := m.head
	for i := m.height - 1; i >= 0; i-- {
		for curr.next[i] != nil && compareKeySeq(curr.next[i].entry.Key, curr.next[i].entry.SeqNum, e.Key, e.SeqNum) < 0 {
			curr = curr.next[i]
		}
		update[i] = curr
	}
	target := curr.next[0]

	// Overwrite in-place when no snapshot pins older versions on this MemTable (or exact same SeqNum).
	if target != nil && bytes.Equal(target.entry.Key, e.Key) {
		if e.SeqNum == target.entry.SeqNum || (m.pinnedCount.Load() == 0 && e.SeqNum >= target.entry.SeqNum) {
			m.byteSize += int64(len(e.Value)) - int64(len(target.entry.Value))
			target.entry = e
			return
		}
	}

	keyAlreadyExists := (target != nil && bytes.Equal(target.entry.Key, e.Key)) ||
		(curr != m.head && bytes.Equal(curr.entry.Key, e.Key))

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
	if !keyAlreadyExists {
		m.count++
	}
	m.nodeCount++
	m.byteSize += int64(len(e.Key)+len(e.Value)) + 32
}

// Get looks up the latest version of key in the MemTable.
// The second bool reports whether the key was present in the MemTable (even if Tombstone).
func (m *MemTable) Get(key []byte) (Entry, bool) {
	ent, ok := m.getAt(key, math.MaxUint64)
	if !ok {
		return Entry{}, false
	}
	if key != nil {
		keyCopy := make([]byte, len(key))
		copy(keyCopy, key)
		ent.Key = keyCopy
	}
	return ent, true
}

func (m *MemTable) getAt(key []byte, maxSeq uint64) (Entry, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	curr := m.head
	for i := m.height - 1; i >= 0; i-- {
		for curr.next[i] != nil && compareKeySeq(curr.next[i].entry.Key, curr.next[i].entry.SeqNum, key, maxSeq) < 0 {
			curr = curr.next[i]
		}
	}
	target := curr.next[0]
	if target != nil && bytes.Equal(target.entry.Key, key) && target.entry.SeqNum <= maxSeq {
		ent := target.entry
		ent.Key = nil
		if len(ent.Value) > 0 {
			valCopy := make([]byte, len(ent.Value))
			copy(valCopy, ent.Value)
			ent.Value = valCopy
		} else {
			ent.Value = nil
		}
		return ent, true
	}
	return Entry{}, false
}

// Entries returns the latest version of all keys in sorted key order.
func (m *MemTable) Entries() []Entry {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]Entry, 0, m.count)
	var lastKey []byte
	hasLast := false
	for curr := m.head.next[0]; curr != nil; curr = curr.next[0] {
		if hasLast && bytes.Equal(curr.entry.Key, lastKey) {
			continue
		}
		lastKey = curr.entry.Key
		hasLast = true
		out = append(out, cloneEntry(curr.entry))
	}
	return out
}

// readRangeBatch returns up to limit deduplicated entries with SeqNum <= readSeq in [seekKey, endKey)
// (or strictly > seekKey when afterKey is true), using O(log N) skip-list seeking.
func (m *MemTable) readRangeBatch(seekKey []byte, afterKey bool, endKey []byte, readSeq uint64, limit int) []Entry {
	if limit <= 0 {
		limit = 64
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	curr := m.head
	if len(seekKey) > 0 {
		if afterKey {
			for i := m.height - 1; i >= 0; i-- {
				for curr.next[i] != nil && bytes.Compare(curr.next[i].entry.Key, seekKey) <= 0 {
					curr = curr.next[i]
				}
			}
		} else {
			for i := m.height - 1; i >= 0; i-- {
				for curr.next[i] != nil && compareKeySeq(curr.next[i].entry.Key, curr.next[i].entry.SeqNum, seekKey, readSeq) < 0 {
					curr = curr.next[i]
				}
			}
		}
	}
	node := curr.next[0]

	out := make([]Entry, 0, min(limit, max(1, m.count)))
	for node != nil && len(out) < limit {
		if len(endKey) > 0 && bytes.Compare(node.entry.Key, endKey) >= 0 {
			break
		}
		if node.entry.SeqNum > readSeq {
			node = node.next[0]
			continue
		}
		emittedKey := node.entry.Key
		out = append(out, cloneEntry(node.entry))
		node = node.next[0]
		for node != nil && bytes.Equal(node.entry.Key, emittedKey) {
			node = node.next[0]
		}
	}
	return out
}

// ApproximateSize returns the approximate memory footprint in bytes.
func (m *MemTable) ApproximateSize() int64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.byteSize
}

// Len returns the number of unique keys in the MemTable.
func (m *MemTable) Len() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.count
}

// =============================================================================
// 3. Castagnoli CRC32C Binary Write-Ahead Log (WAL v2 + Legacy IEEE v1)
// =============================================================================

func encodeWALRecordBody(dst []byte, e Entry) []byte {
	var hdr [17]byte
	binary.LittleEndian.PutUint64(hdr[0:8], e.SeqNum)
	if e.Tombstone {
		hdr[8] = 1
	}
	binary.LittleEndian.PutUint64(hdr[9:17], uint64(e.ExpiresAtUnixNano))
	dst = append(dst, hdr[:]...)
	dst = binary.AppendUvarint(dst, uint64(len(e.Key)))
	dst = binary.AppendUvarint(dst, uint64(len(e.Value)))
	dst = append(dst, e.Key...)
	dst = append(dst, e.Value...)
	return dst
}

// encodeWALFrameAppend appends a v2 Castagnoli CRC32C WAL frame [CRC32C(4)][BodyLen(4)][Body] onto dst.
func encodeWALFrameAppend(dst []byte, e Entry) []byte {
	start := len(dst)
	dst = append(dst, 0, 0, 0, 0, 0, 0, 0, 0)
	dst = encodeWALRecordBody(dst, e)
	body := dst[start+8:]
	binary.LittleEndian.PutUint32(dst[start:start+4], checksumCRC32C(body))
	binary.LittleEndian.PutUint32(dst[start+4:start+8], uint32(len(body)))
	return dst
}

// encodeWALRecord encodes a v2 Castagnoli CRC32C WAL frame: [CRC32C(4)][BodyLen(4)][Body].
func encodeWALRecord(e Entry) []byte {
	bodyCap := 17 + 2*binary.MaxVarintLen64 + len(e.Key) + len(e.Value)
	return encodeWALFrameAppend(make([]byte, 0, 8+bodyCap), e)
}

func decodeSingleWALFrame(buf []byte, isV2 bool) (Entry, int, bool) {
	if len(buf) < 8 {
		return Entry{}, 0, false
	}
	expectedCRC := binary.LittleEndian.Uint32(buf[0:4])
	bodyLenU32 := binary.LittleEndian.Uint32(buf[4:8])
	if bodyLenU32 < 17 {
		return Entry{}, 0, false
	}
	if uint64(bodyLenU32) > uint64(len(buf)-8) {
		return Entry{}, 0, false
	}
	bodyLen := int(bodyLenU32)
	frameLen := 8 + bodyLen
	body := buf[8:frameLen]

	var actualCRC uint32
	if isV2 {
		actualCRC = checksumCRC32C(body)
	} else {
		actualCRC = crc32.ChecksumIEEE(body)
	}
	if actualCRC != expectedCRC {
		return Entry{}, frameLen, false
	}
	if body[8] > 1 {
		return Entry{}, frameLen, false
	}

	seq := binary.LittleEndian.Uint64(body[0:8])
	tombstone := body[8] == 1
	expNano := int64(binary.LittleEndian.Uint64(body[9:17]))
	pos := 17

	kLen, n1 := binary.Uvarint(body[pos:])
	if n1 <= 0 {
		return Entry{}, frameLen, false
	}
	pos += n1
	vLen, n2 := binary.Uvarint(body[pos:])
	if n2 <= 0 {
		return Entry{}, frameLen, false
	}
	pos += n2
	if kLen > uint64(len(body)-pos) || vLen != uint64(len(body)-pos)-kLen {
		return Entry{}, frameLen, false
	}

	key := make([]byte, int(kLen))
	copy(key, body[pos:pos+int(kLen)])
	pos += int(kLen)

	var val []byte
	if vLen > 0 {
		val = make([]byte, int(vLen))
		copy(val, body[pos:pos+int(vLen)])
	}

	return Entry{
		Key:               key,
		Value:             val,
		SeqNum:            seq,
		Tombstone:         tombstone,
		ExpiresAtUnixNano: expNano,
	}, frameLen, true
}

func hasValidWALFrameAfter(raw []byte, start int, isV2 bool) bool {
	// Minimum valid WAL frame is 8 (frame hdr) + 17 (entry hdr) + 2 (varints) = 27 bytes.
	limit := len(raw) - 27
	for p := start; p <= limit; p++ {
		bodyLenU32 := binary.LittleEndian.Uint32(raw[p+4 : p+8])
		if bodyLenU32 < 17 || uint64(bodyLenU32) > uint64(len(raw)-p-8) {
			continue
		}
		if _, _, ok := decodeSingleWALFrame(raw[p:], isV2); ok {
			return true
		}
	}
	return false
}

type walReplayStats struct {
	entries          []Entry
	maxSeq           uint64
	formatVersion    int // 0=absent/empty, 1=legacy IEEE, 2=RGLSMWL2 Castagnoli
	totalBytes       int64
	tornBytesTrimmed uint64
}

func inspectOrReplayWAL(path string, allowTailTruncate bool, applyTruncate bool) (walReplayStats, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return walReplayStats{}, nil
		}
		return walReplayStats{}, err
	}
	res := walReplayStats{
		totalBytes: int64(len(raw)),
	}
	if len(raw) == 0 {
		return res, nil
	}

	var isV2 bool
	offset := 0
	if len(raw) >= 8 && bytes.Equal(raw[:8], walMagicV2[:]) {
		isV2 = true
		res.formatVersion = 2
		offset = 8
	} else if len(raw) < 8 && bytes.Equal(raw, walMagicV2[:len(raw)]) {
		// Incomplete v2 header right at EOF.
		if !allowTailTruncate {
			return res, ErrCorruptWAL
		}
		res.tornBytesTrimmed = uint64(len(raw))
		if applyTruncate {
			if err := os.Truncate(path, 0); err != nil {
				return res, err
			}
		}
		return res, nil
	} else {
		isV2 = false
		res.formatVersion = 1
		offset = 0
	}

	for offset < len(raw) {
		ent, frameLen, ok := decodeSingleWALFrame(raw[offset:], isV2)
		if !ok {
			// Mid-file corruption check:
			// 1. A complete-length corrupt frame followed by more bytes in the file, OR
			// 2. A corrupted length header followed by at least one valid WAL frame later in the file.
			if (frameLen > 0 && offset+frameLen < len(raw)) || hasValidWALFrameAfter(raw, offset+1, isV2) {
				return res, ErrCorruptWAL
			}
			if !allowTailTruncate {
				return res, ErrCorruptWAL
			}
			res.tornBytesTrimmed = uint64(len(raw) - offset)
			if applyTruncate {
				if err := os.Truncate(path, int64(offset)); err != nil {
					return res, err
				}
			}
			break
		}
		offset += frameLen
		if ent.SeqNum > res.maxSeq {
			res.maxSeq = ent.SeqNum
		}
		res.entries = append(res.entries, ent)
	}
	return res, nil
}

func writeFreshWALV2(walPath string, existing []Entry, syncDisk bool) error {
	tmpPath := walPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(f, 32*1024)
	if _, err := bw.Write(walMagicV2[:]); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	var scratch []byte
	for _, ent := range existing {
		scratch = encodeWALFrameAppend(scratch[:0], ent)
		if _, err := bw.Write(scratch); err != nil {
			_ = f.Close()
			_ = os.Remove(tmpPath)
			return err
		}
	}
	if err := bw.Flush(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if syncDisk {
		if err := f.Sync(); err != nil {
			_ = f.Close()
			_ = os.Remove(tmpPath)
			return err
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, walPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// =============================================================================
// 4. Sharded Bounded LRU Decoded Block Cache
// =============================================================================

type blockCacheKey struct {
	tableID uint64
	blkIdx  uint32
}

type blockCacheNode struct {
	key     blockCacheKey
	entries []Entry
	prev    *blockCacheNode
	next    *blockCacheNode
}

type blockCacheShard struct {
	mu       sync.Mutex
	capacity int
	items    map[blockCacheKey]*blockCacheNode
	root     blockCacheNode // sentinel ring head/tail
}

func (s *blockCacheShard) init(cap int) {
	s.capacity = cap
	s.items = make(map[blockCacheKey]*blockCacheNode, cap)
	s.root.prev = &s.root
	s.root.next = &s.root
}

func (s *blockCacheShard) moveToFront(n *blockCacheNode) {
	n.prev.next = n.next
	n.next.prev = n.prev
	n.next = s.root.next
	n.prev = &s.root
	s.root.next.prev = n
	s.root.next = n
}

func (s *blockCacheShard) pushFront(n *blockCacheNode) {
	n.next = s.root.next
	n.prev = &s.root
	s.root.next.prev = n
	s.root.next = n
}

func (s *blockCacheShard) removeNode(n *blockCacheNode) {
	n.prev.next = n.next
	n.next.prev = n.prev
	n.prev = nil
	n.next = nil
}

func (s *blockCacheShard) get(k blockCacheKey) ([]Entry, bool) {
	if s.capacity <= 0 {
		return nil, false
	}
	s.mu.Lock()
	n, ok := s.items[k]
	if ok {
		s.moveToFront(n)
		ents := n.entries
		s.mu.Unlock()
		return ents, true
	}
	s.mu.Unlock()
	return nil, false
}

func (s *blockCacheShard) put(k blockCacheKey, entries []Entry) {
	if s.capacity <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if n, ok := s.items[k]; ok {
		n.entries = entries
		s.moveToFront(n)
		return
	}
	if len(s.items) >= s.capacity {
		victim := s.root.prev
		if victim != &s.root {
			s.removeNode(victim)
			delete(s.items, victim.key)
		}
	}
	n := &blockCacheNode{
		key:     k,
		entries: entries,
	}
	s.pushFront(n)
	s.items[k] = n
}

func (s *blockCacheShard) evictTable(tableID uint64) {
	if s.capacity <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, n := range s.items {
		if k.tableID == tableID {
			s.removeNode(n)
			delete(s.items, k)
		}
	}
}

type blockCache struct {
	shards []blockCacheShard
}

func newBlockCache(capacity int) *blockCache {
	if capacity <= 0 {
		return nil
	}
	numShards := 1
	if capacity >= 32 {
		numShards = 4
	}
	bc := &blockCache{
		shards: make([]blockCacheShard, numShards),
	}
	base := capacity / numShards
	rem := capacity % numShards
	for i := 0; i < numShards; i++ {
		c := base
		if i < rem {
			c++
		}
		bc.shards[i].init(c)
	}
	return bc
}

func (bc *blockCache) shardFor(k blockCacheKey) *blockCacheShard {
	if len(bc.shards) == 1 {
		return &bc.shards[0]
	}
	h := (k.tableID * 0x9e3779b97f4a7c15) ^ (uint64(k.blkIdx) * 0xbf58476d1ce4e5b9)
	return &bc.shards[(h>>32)%uint64(len(bc.shards))]
}

func (bc *blockCache) get(k blockCacheKey) ([]Entry, bool) {
	if bc == nil {
		return nil, false
	}
	return bc.shardFor(k).get(k)
}

func (bc *blockCache) put(k blockCacheKey, entries []Entry) {
	if bc == nil {
		return
	}
	bc.shardFor(k).put(k, entries)
}

func (bc *blockCache) evictTable(tableID uint64) {
	if bc == nil {
		return
	}
	for i := range bc.shards {
		bc.shards[i].evictTable(tableID)
	}
}

// =============================================================================
// 5. Prefix-Compressed Block-Indexed SSTable (v2 + Backward-Compatible v1)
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
	meta          SSTableMetadata
	formatVersion int
	cacheID       uint64
	file          *os.File
	fileMu        sync.RWMutex
	raw           []byte // optional fallback for in-memory tests if file is nil
	index         []sstableBlockIndexEntry
	bloom         *BloomFilter
	minKey        []byte
	maxKey        []byte
	cache         *blockCache
	refs          atomic.Int32
	deleteOnClose atomic.Bool
	closedOnce    sync.Once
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

type sstableBuilder struct {
	path            string
	tmpPath         string
	id              string
	level           int
	blockKeys       int
	bloom           *BloomFilter
	cache           *blockCache
	file            *os.File
	bw              *bufio.Writer
	offset          uint64
	blockBuf        bytes.Buffer
	blockEntries    int
	blockFirstKey   []byte
	prevBlockKey    []byte
	indexEntries    []sstableBlockIndexEntry
	minKey          []byte
	maxKey          []byte
	minSeq          uint64
	maxSeq          uint64
	entryCount      int
}

func newSSTableBuilder(path, id string, level int, expectedItems int, blockKeys int, bloomBitsPerKey int, cache *blockCache) (*sstableBuilder, error) {
	if blockKeys <= 0 {
		blockKeys = 16
	}
	tmpPath := path + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}
	bw := bufio.NewWriterSize(f, 64*1024)
	if _, err := bw.Write(sstableMagicV2[:]); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return nil, err
	}
	return &sstableBuilder{
		path:      path,
		tmpPath:   tmpPath,
		id:        id,
		level:     level,
		blockKeys: blockKeys,
		bloom:     NewBloomFilter(expectedItems, bloomBitsPerKey),
		cache:     cache,
		file:      f,
		bw:        bw,
		offset:    8,
	}, nil
}

func (b *sstableBuilder) flushCurrentBlock() error {
	if b.blockEntries == 0 {
		return nil
	}
	payload := b.blockBuf.Bytes()
	// Overwrite placeholder 4-byte entry count at start of block payload
	binary.LittleEndian.PutUint32(payload[0:4], uint32(b.blockEntries))

	var crcBytes [4]byte
	binary.LittleEndian.PutUint32(crcBytes[:], checksumCRC32C(payload))

	blockOffset := b.offset
	if _, err := b.bw.Write(payload); err != nil {
		return err
	}
	if _, err := b.bw.Write(crcBytes[:]); err != nil {
		return err
	}
	blkLen := uint64(len(payload) + 4)
	b.offset += blkLen

	b.indexEntries = append(b.indexEntries, sstableBlockIndexEntry{
		FirstKey: b.blockFirstKey,
		Offset:   blockOffset,
		Length:   blkLen,
	})

	b.blockBuf.Reset()
	b.blockEntries = 0
	b.blockFirstKey = nil
	b.prevBlockKey = nil
	return nil
}

func (b *sstableBuilder) Add(e Entry) error {
	if b.blockEntries == 0 {
		var countPlaceholder [4]byte
		b.blockBuf.Write(countPlaceholder[:])
		b.blockFirstKey = make([]byte, len(e.Key))
		copy(b.blockFirstKey, e.Key)
	}

	b.bloom.Add(e.Key)
	if b.entryCount == 0 {
		b.minKey = make([]byte, len(e.Key))
		copy(b.minKey, e.Key)
	}
	b.maxKey = append(b.maxKey[:0], e.Key...)
	if b.minSeq == 0 || e.SeqNum < b.minSeq {
		b.minSeq = e.SeqNum
	}
	if e.SeqNum > b.maxSeq {
		b.maxSeq = e.SeqNum
	}

	shared := sharedPrefixLength(b.prevBlockKey, e.Key)
	unshared := len(e.Key) - shared

	var ubuf [binary.MaxVarintLen64 * 4]byte
	n := binary.PutUvarint(ubuf[0:], uint64(shared))
	n += binary.PutUvarint(ubuf[n:], uint64(unshared))
	n += binary.PutUvarint(ubuf[n:], uint64(len(e.Value)))
	n += binary.PutUvarint(ubuf[n:], e.SeqNum)
	b.blockBuf.Write(ubuf[:n])

	flagByte := byte(0)
	if e.Tombstone {
		flagByte = 1
	}
	b.blockBuf.WriteByte(flagByte)

	var expBytes [8]byte
	binary.LittleEndian.PutUint64(expBytes[:], uint64(e.ExpiresAtUnixNano))
	b.blockBuf.Write(expBytes[:])

	b.blockBuf.Write(e.Key[shared:])
	b.blockBuf.Write(e.Value)

	b.prevBlockKey = append(b.prevBlockKey[:0], e.Key...)
	b.blockEntries++
	b.entryCount++

	if b.blockEntries >= b.blockKeys {
		return b.flushCurrentBlock()
	}
	return nil
}

func (b *sstableBuilder) approximateBytes() int64 {
	return int64(b.offset) + int64(b.blockBuf.Len())
}

func (b *sstableBuilder) Finish() (*SSTable, error) {
	if err := b.flushCurrentBlock(); err != nil {
		b.Abort()
		return nil, err
	}

	// 1. Write sparse block index
	indexOffset := b.offset
	var indexBuf bytes.Buffer
	var idxCount [4]byte
	binary.LittleEndian.PutUint32(idxCount[:], uint32(len(b.indexEntries)))
	indexBuf.Write(idxCount[:])
	for _, ie := range b.indexEntries {
		var ubuf [binary.MaxVarintLen64 * 3]byte
		n := binary.PutUvarint(ubuf[0:], uint64(len(ie.FirstKey)))
		n += binary.PutUvarint(ubuf[n:], ie.Offset)
		n += binary.PutUvarint(ubuf[n:], ie.Length)
		indexBuf.Write(ubuf[:n])
		indexBuf.Write(ie.FirstKey)
	}
	if _, err := b.bw.Write(indexBuf.Bytes()); err != nil {
		b.Abort()
		return nil, err
	}
	indexLen := uint64(indexBuf.Len())
	b.offset += indexLen

	// 2. Write Bloom filter
	bloomOffset := b.offset
	bloomBytes := b.bloom.MarshalBinary()
	if _, err := b.bw.Write(bloomBytes); err != nil {
		b.Abort()
		return nil, err
	}
	bloomLen := uint64(len(bloomBytes))
	b.offset += bloomLen

	// 3. Write v2 key-range metadata section: [MinKeyLen(uvarint)][MaxKeyLen(uvarint)][MinKey][MaxKey][CRC32C(4)]
	metaOffset := b.offset
	var metaBuf bytes.Buffer
	var klenBuf [binary.MaxVarintLen64 * 2]byte
	kn := binary.PutUvarint(klenBuf[0:], uint64(len(b.minKey)))
	kn += binary.PutUvarint(klenBuf[kn:], uint64(len(b.maxKey)))
	metaBuf.Write(klenBuf[:kn])
	metaBuf.Write(b.minKey)
	metaBuf.Write(b.maxKey)
	metaPayload := metaBuf.Bytes()
	var metaCRC [4]byte
	binary.LittleEndian.PutUint32(metaCRC[:], checksumCRC32C(metaPayload))
	if _, err := b.bw.Write(metaPayload); err != nil {
		b.Abort()
		return nil, err
	}
	if _, err := b.bw.Write(metaCRC[:]); err != nil {
		b.Abort()
		return nil, err
	}
	metaLen := uint64(len(metaPayload) + 4)
	b.offset += metaLen

	// 4. Write 88-byte v2 footer:
	// [IndexOff(8)][IndexLen(8)][BloomOff(8)][BloomLen(8)][MetaOff(8)][MetaLen(8)][MinSeq(8)][MaxSeq(8)][EntryCount(8)][Level(4)][FooterCRC32C(4)][MagicV2(8)]
	var footer [sstableV2FooterSize]byte
	binary.LittleEndian.PutUint64(footer[0:8], indexOffset)
	binary.LittleEndian.PutUint64(footer[8:16], indexLen)
	binary.LittleEndian.PutUint64(footer[16:24], bloomOffset)
	binary.LittleEndian.PutUint64(footer[24:32], bloomLen)
	binary.LittleEndian.PutUint64(footer[32:40], metaOffset)
	binary.LittleEndian.PutUint64(footer[40:48], metaLen)
	binary.LittleEndian.PutUint64(footer[48:56], b.minSeq)
	binary.LittleEndian.PutUint64(footer[56:64], b.maxSeq)
	binary.LittleEndian.PutUint64(footer[64:72], uint64(b.entryCount))
	binary.LittleEndian.PutUint32(footer[72:76], uint32(b.level))
	binary.LittleEndian.PutUint32(footer[76:80], checksumCRC32C(footer[0:76]))
	copy(footer[80:88], sstableMagicV2[:])

	if _, err := b.bw.Write(footer[:]); err != nil {
		b.Abort()
		return nil, err
	}
	b.offset += sstableV2FooterSize

	if err := b.bw.Flush(); err != nil {
		b.Abort()
		return nil, err
	}
	if err := b.file.Sync(); err != nil {
		b.Abort()
		return nil, err
	}
	if err := b.file.Close(); err != nil {
		b.file = nil
		b.Abort()
		return nil, err
	}
	b.file = nil

	if err := os.Rename(b.tmpPath, b.path); err != nil {
		_ = os.Remove(b.tmpPath)
		return nil, err
	}

	rf, err := os.Open(b.path)
	if err != nil {
		return nil, err
	}

	minKeyCopy := append([]byte(nil), b.minKey...)
	maxKeyCopy := append([]byte(nil), b.maxKey...)
	sst := &SSTable{
		meta: SSTableMetadata{
			ID:         b.id,
			Path:       b.path,
			Level:      b.level,
			EntryCount: b.entryCount,
			BlockCount: len(b.indexEntries),
			ByteSize:   int64(b.offset),
			MinKey:     string(minKeyCopy),
			MaxKey:     string(maxKeyCopy),
			MinSeq:     b.minSeq,
			MaxSeq:     b.maxSeq,
		},
		formatVersion: 2,
		cacheID:       globalSSTCacheID.Add(1),
		file:          rf,
		index:         b.indexEntries,
		bloom:         b.bloom,
		minKey:        minKeyCopy,
		maxKey:        maxKeyCopy,
		cache:         b.cache,
	}
	sst.refs.Store(1)
	return sst, nil
}

func (b *sstableBuilder) Abort() {
	if b.file != nil {
		_ = b.file.Close()
		b.file = nil
	}
	if b.tmpPath != "" {
		_ = os.Remove(b.tmpPath)
	}
}

func writeSSTable(path string, id string, level int, entries []Entry, blockKeys int, bloomBitsPerKey int, cache *blockCache) (*SSTable, error) {
	builder, err := newSSTableBuilder(path, id, level, len(entries), blockKeys, bloomBitsPerKey, cache)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if err := builder.Add(e); err != nil {
			builder.Abort()
			return nil, err
		}
	}
	return builder.Finish()
}

func parseSparseBlockIndex(idxBytes []byte, maxEnd uint64) ([]sstableBlockIndexEntry, error) {
	if len(idxBytes) < 4 {
		return nil, ErrCorruptSSTable
	}
	blockCount := int(binary.LittleEndian.Uint32(idxBytes[0:4]))
	if blockCount < 0 || blockCount > len(idxBytes) {
		return nil, ErrCorruptSSTable
	}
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
		if kLen > uint64(len(idxBytes)-pos) {
			return nil, ErrCorruptSSTable
		}
		if blkOff < 8 || blkLen < 8 || blkOff > maxEnd || blkLen > maxEnd-blkOff {
			return nil, ErrCorruptSSTable
		}
		fk := make([]byte, int(kLen))
		copy(fk, idxBytes[pos:pos+int(kLen)])
		pos += int(kLen)
		indexEntries = append(indexEntries, sstableBlockIndexEntry{
			FirstKey: fk,
			Offset:   blkOff,
			Length:   blkLen,
		})
	}
	if pos != len(idxBytes) {
		return nil, ErrCorruptSSTable
	}
	return indexEntries, nil
}

func validSectionRange(offset, length, limit uint64) bool {
	return offset >= 8 && length <= limit && offset <= limit-length
}

// openSSTable opens a v2 or legacy v1 SSTable in O(1) metadata reads without calling decodeAllEntries().
func openSSTable(path string, id string, cache *blockCache) (*SSTable, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	fileSize := st.Size()
	if fileSize < 8+sstableV1FooterSize {
		_ = f.Close()
		return nil, ErrCorruptSSTable
	}

	var hdrMagic [8]byte
	if _, err := f.ReadAt(hdrMagic[:], 0); err != nil {
		_ = f.Close()
		return nil, ErrCorruptSSTable
	}
	var tailMagic [8]byte
	if _, err := f.ReadAt(tailMagic[:], fileSize-8); err != nil {
		_ = f.Close()
		return nil, ErrCorruptSSTable
	}

	switch {
	case bytes.Equal(hdrMagic[:], sstableMagicV2[:]) && bytes.Equal(tailMagic[:], sstableMagicV2[:]):
		if fileSize < 8+sstableV2FooterSize {
			_ = f.Close()
			return nil, ErrCorruptSSTable
		}
		var footer [sstableV2FooterSize]byte
		if _, err := f.ReadAt(footer[:], fileSize-sstableV2FooterSize); err != nil {
			_ = f.Close()
			return nil, ErrCorruptSSTable
		}
		if checksumCRC32C(footer[0:76]) != binary.LittleEndian.Uint32(footer[76:80]) {
			_ = f.Close()
			return nil, ErrCorruptSSTable
		}

		indexOffset := binary.LittleEndian.Uint64(footer[0:8])
		indexLen := binary.LittleEndian.Uint64(footer[8:16])
		bloomOffset := binary.LittleEndian.Uint64(footer[16:24])
		bloomLen := binary.LittleEndian.Uint64(footer[24:32])
		metaOffset := binary.LittleEndian.Uint64(footer[32:40])
		metaLen := binary.LittleEndian.Uint64(footer[40:48])
		minSeq := binary.LittleEndian.Uint64(footer[48:56])
		maxSeq := binary.LittleEndian.Uint64(footer[56:64])
		entryCount := int(binary.LittleEndian.Uint64(footer[64:72]))
		level := int(binary.LittleEndian.Uint32(footer[72:76]))

		dataLimit := uint64(fileSize - sstableV2FooterSize)
		if !validSectionRange(indexOffset, indexLen, dataLimit) ||
			!validSectionRange(bloomOffset, bloomLen, dataLimit) ||
			!validSectionRange(metaOffset, metaLen, dataLimit) ||
			metaLen < 6 {
			_ = f.Close()
			return nil, ErrCorruptSSTable
		}

		idxBytes := make([]byte, int(indexLen))
		if _, err := f.ReadAt(idxBytes, int64(indexOffset)); err != nil {
			_ = f.Close()
			return nil, ErrCorruptSSTable
		}
		indexEntries, err := parseSparseBlockIndex(idxBytes, indexOffset)
		if err != nil {
			_ = f.Close()
			return nil, err
		}

		bloomBytes := make([]byte, int(bloomLen))
		if _, err := f.ReadAt(bloomBytes, int64(bloomOffset)); err != nil {
			_ = f.Close()
			return nil, ErrCorruptSSTable
		}
		bloom, err := UnmarshalBloomFilter(bloomBytes)
		if err != nil {
			_ = f.Close()
			return nil, err
		}

		metaBytes := make([]byte, int(metaLen))
		if _, err := f.ReadAt(metaBytes, int64(metaOffset)); err != nil {
			_ = f.Close()
			return nil, ErrCorruptSSTable
		}
		metaPayload := metaBytes[:len(metaBytes)-4]
		if checksumCRC32C(metaPayload) != binary.LittleEndian.Uint32(metaBytes[len(metaBytes)-4:]) {
			_ = f.Close()
			return nil, ErrCorruptSSTable
		}
		mpos := 0
		minKLen, n1 := binary.Uvarint(metaPayload[mpos:])
		if n1 <= 0 {
			_ = f.Close()
			return nil, ErrCorruptSSTable
		}
		mpos += n1
		maxKLen, n2 := binary.Uvarint(metaPayload[mpos:])
		if n2 <= 0 {
			_ = f.Close()
			return nil, ErrCorruptSSTable
		}
		mpos += n2
		if minKLen > uint64(len(metaPayload)-mpos) || maxKLen != uint64(len(metaPayload)-mpos)-minKLen {
			_ = f.Close()
			return nil, ErrCorruptSSTable
		}
		var minKey, maxKey []byte
		if minKLen > 0 {
			minKey = make([]byte, int(minKLen))
			copy(minKey, metaPayload[mpos:mpos+int(minKLen)])
			mpos += int(minKLen)
		}
		if maxKLen > 0 {
			maxKey = make([]byte, int(maxKLen))
			copy(maxKey, metaPayload[mpos:mpos+int(maxKLen)])
		}

		sst := &SSTable{
			meta: SSTableMetadata{
				ID:         id,
				Path:       path,
				Level:      level,
				EntryCount: entryCount,
				BlockCount: len(indexEntries),
				ByteSize:   fileSize,
				MinKey:     string(minKey),
				MaxKey:     string(maxKey),
				MinSeq:     minSeq,
				MaxSeq:     maxSeq,
			},
			formatVersion: 2,
			cacheID:       globalSSTCacheID.Add(1),
			file:          f,
			index:         indexEntries,
			bloom:         bloom,
			minKey:        minKey,
			maxKey:        maxKey,
			cache:         cache,
		}
		sst.refs.Store(1)
		return sst, nil

	case bytes.Equal(hdrMagic[:], sstableMagic[:]) && bytes.Equal(tailMagic[:], sstableMagic[:]):
		var footer [sstableV1FooterSize]byte
		if _, err := f.ReadAt(footer[:], fileSize-sstableV1FooterSize); err != nil {
			_ = f.Close()
			return nil, ErrCorruptSSTable
		}
		indexOffset := binary.LittleEndian.Uint64(footer[0:8])
		indexLen := binary.LittleEndian.Uint64(footer[8:16])
		bloomOffset := binary.LittleEndian.Uint64(footer[16:24])
		bloomLen := binary.LittleEndian.Uint64(footer[24:32])
		minSeq := binary.LittleEndian.Uint64(footer[32:40])
		maxSeq := binary.LittleEndian.Uint64(footer[40:48])
		entryCount := int(binary.LittleEndian.Uint64(footer[48:56]))
		level := int(binary.LittleEndian.Uint32(footer[56:60]))

		dataLimit := uint64(fileSize - sstableV1FooterSize)
		if !validSectionRange(indexOffset, indexLen, dataLimit) ||
			!validSectionRange(bloomOffset, bloomLen, dataLimit) {
			_ = f.Close()
			return nil, ErrCorruptSSTable
		}

		idxBytes := make([]byte, int(indexLen))
		if _, err := f.ReadAt(idxBytes, int64(indexOffset)); err != nil {
			_ = f.Close()
			return nil, ErrCorruptSSTable
		}
		indexEntries, err := parseSparseBlockIndex(idxBytes, indexOffset)
		if err != nil {
			_ = f.Close()
			return nil, err
		}

		bloomBytes := make([]byte, int(bloomLen))
		if _, err := f.ReadAt(bloomBytes, int64(bloomOffset)); err != nil {
			_ = f.Close()
			return nil, ErrCorruptSSTable
		}
		bloom, err := UnmarshalBloomFilter(bloomBytes)
		if err != nil {
			_ = f.Close()
			return nil, err
		}

		sst := &SSTable{
			meta: SSTableMetadata{
				ID:         id,
				Path:       path,
				Level:      level,
				EntryCount: entryCount,
				BlockCount: len(indexEntries),
				ByteSize:   fileSize,
				MinSeq:     minSeq,
				MaxSeq:     maxSeq,
			},
			formatVersion: 1,
			cacheID:       globalSSTCacheID.Add(1),
			file:          f,
			index:         indexEntries,
			bloom:         bloom,
			cache:         cache,
		}
		sst.refs.Store(1)
		// Legacy v1 footer lacked MinKey/MaxKey: derive MinKey from index[0].FirstKey
		// and MaxKey from only the single final block (O(1) single-block read, not decodeAllEntries).
		if len(indexEntries) > 0 {
			sst.minKey = append([]byte(nil), indexEntries[0].FirstKey...)
			lastBlk, err := sst.decodeBlock(indexEntries[len(indexEntries)-1])
			if err != nil {
				_ = f.Close()
				return nil, err
			}
			if len(lastBlk) > 0 {
				sst.maxKey = append([]byte(nil), lastBlk[len(lastBlk)-1].Key...)
			}
			sst.meta.MinKey = string(sst.minKey)
			sst.meta.MaxKey = string(sst.maxKey)
		}
		return sst, nil

	default:
		_ = f.Close()
		return nil, ErrCorruptSSTable
	}
}

func (s *SSTable) incRef() {
	s.refs.Add(1)
}

func (s *SSTable) decRef() {
	if s.refs.Add(-1) <= 0 {
		s.forceCleanup()
	}
}

func (s *SSTable) forceCleanup() {
	s.closedOnce.Do(func() {
		if s.cache != nil {
			s.cache.evictTable(s.cacheID)
		}
		s.fileMu.Lock()
		if s.file != nil {
			_ = s.file.Close()
			s.file = nil
		}
		s.fileMu.Unlock()
		if s.deleteOnClose.Load() && s.meta.Path != "" {
			_ = os.Remove(s.meta.Path)
		}
	})
}

func (s *SSTable) readBlockBytes(ie sstableBlockIndexEntry) ([]byte, error) {
	if ie.Length < 8 {
		return nil, ErrCorruptSSTable
	}
	if s.raw != nil {
		if ie.Offset > uint64(len(s.raw)) || ie.Length > uint64(len(s.raw))-ie.Offset {
			return nil, ErrCorruptSSTable
		}
		return s.raw[ie.Offset : ie.Offset+ie.Length], nil
	}
	s.fileMu.RLock()
	defer s.fileMu.RUnlock()
	if s.file == nil {
		return nil, ErrEngineClosed
	}
	buf := make([]byte, int(ie.Length))
	n, err := s.file.ReadAt(buf, int64(ie.Offset))
	if err != nil {
		if errors.Is(err, io.EOF) && n < len(buf) {
			return nil, ErrCorruptSSTable
		}
		return nil, err
	}
	return buf, nil
}

func (s *SSTable) decodeBlock(ie sstableBlockIndexEntry) ([]Entry, error) {
	blockWithCRC, err := s.readBlockBytes(ie)
	if err != nil {
		return nil, err
	}
	payload := blockWithCRC[:len(blockWithCRC)-4]
	expectedCRC := binary.LittleEndian.Uint32(blockWithCRC[len(blockWithCRC)-4:])
	var actualCRC uint32
	if s.formatVersion >= 2 {
		actualCRC = checksumCRC32C(payload)
	} else {
		actualCRC = crc32.ChecksumIEEE(payload)
	}
	if actualCRC != expectedCRC {
		return nil, ErrCorruptSSTable
	}

	count := int(binary.LittleEndian.Uint32(payload[0:4]))
	if count < 0 || count > len(payload) {
		return nil, ErrCorruptSSTable
	}
	pos := 4
	out := make([]Entry, count)

	// Single contiguous byte slab per decoded block to minimize heap allocations and GC pressure.
	slab := make([]byte, 0, len(payload)+count*16)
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
		if shared > uint64(len(prevKey)) ||
			uint64(len(payload)-pos) < 9 ||
			unshared > uint64(len(payload)-pos-9) ||
			valLen > uint64(len(payload)-pos-9)-unshared {
			return nil, ErrCorruptSSTable
		}
		tombstone := payload[pos] == 1
		pos++
		expNano := int64(binary.LittleEndian.Uint64(payload[pos : pos+8]))
		pos += 8

		kStart := len(slab)
		slab = append(slab, prevKey[:int(shared)]...)
		slab = append(slab, payload[pos:pos+int(unshared)]...)
		pos += int(unshared)
		kEnd := len(slab)
		fullKey := slab[kStart:kEnd:kEnd]

		var val []byte
		if valLen > 0 {
			vStart := len(slab)
			slab = append(slab, payload[pos:pos+int(valLen)]...)
			vEnd := len(slab)
			val = slab[vStart:vEnd:vEnd]
			pos += int(valLen)
		}

		prevKey = fullKey
		out[i] = Entry{
			Key:               fullKey,
			Value:             val,
			SeqNum:            seq,
			Tombstone:         tombstone,
			ExpiresAtUnixNano: expNano,
		}
	}
	if pos != len(payload) {
		return nil, ErrCorruptSSTable
	}
	return out, nil
}

func (s *SSTable) getDecodedBlock(blkIdx int, useCache bool) ([]Entry, bool, error) {
	if blkIdx < 0 || blkIdx >= len(s.index) {
		return nil, false, ErrCorruptSSTable
	}
	ck := blockCacheKey{tableID: s.cacheID, blkIdx: uint32(blkIdx)}
	if useCache && s.cache != nil {
		if cached, ok := s.cache.get(ck); ok {
			return cached, true, nil
		}
	}
	decoded, err := s.decodeBlock(s.index[blkIdx])
	if err != nil {
		return nil, false, err
	}
	if useCache && s.cache != nil {
		s.cache.put(ck, decoded)
	}
	return decoded, false, nil
}

func (s *SSTable) getInternal(key []byte) (ent Entry, found bool, bloomSkipped bool, cacheHit bool, err error) {
	if len(s.minKey) > 0 && (bytes.Compare(key, s.minKey) < 0 || bytes.Compare(key, s.maxKey) > 0) {
		return Entry{}, false, true, false, nil
	}
	if !s.bloom.MayContain(key) {
		return Entry{}, false, true, false, nil
	}
	if len(s.index) == 0 {
		return Entry{}, false, false, false, nil
	}
	// Inline binary search on sparse index for largest FirstKey <= key.
	lo, hi := 0, len(s.index)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if bytes.Compare(s.index[mid].FirstKey, key) > 0 {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	blkIdx := lo - 1
	if blkIdx < 0 {
		return Entry{}, false, false, false, nil
	}
	entries, hit, err := s.getDecodedBlock(blkIdx, true)
	if err != nil {
		return Entry{}, false, false, false, err
	}
	lo, hi = 0, len(entries)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if bytes.Compare(entries[mid].Key, key) >= 0 {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	if lo < len(entries) && bytes.Equal(entries[lo].Key, key) {
		return entries[lo], true, false, hit, nil
	}
	return Entry{}, false, false, hit, nil
}

// Get searches the SSTable for key using the Bloom filter, sparse block index, and block cache.
// The second boolean reports whether the Bloom filter/range check rejected the lookup before touching any data blocks.
func (s *SSTable) Get(key []byte) (Entry, bool, bool, error) {
	ent, found, bloomSkipped, _, err := s.getInternal(key)
	if err != nil || !found {
		return Entry{}, false, bloomSkipped, err
	}
	return cloneEntry(ent), true, false, nil
}

func (s *SSTable) verifyAllBlocks() error {
	totalEntries := 0
	for _, ie := range s.index {
		blk, err := s.decodeBlock(ie)
		if err != nil {
			return err
		}
		totalEntries += len(blk)
	}
	if totalEntries != s.meta.EntryCount {
		return ErrCorruptSSTable
	}
	return nil
}

// =============================================================================
// 6. Crash-Safe MANIFEST Log
// =============================================================================

type manifestTableEntry struct {
	Level int
	ID    string
}

type manifestState struct {
	Generation uint64
	NextSSTSeq uint64
	MaxSeq     uint64
	Tables     []manifestTableEntry
}

func writeManifestAtomic(dir string, st manifestState, syncDisk bool) error {
	var buf bytes.Buffer
	buf.Write(manifestMagic[:])

	var hdr [28]byte
	binary.LittleEndian.PutUint64(hdr[0:8], st.Generation)
	binary.LittleEndian.PutUint64(hdr[8:16], st.NextSSTSeq)
	binary.LittleEndian.PutUint64(hdr[16:24], st.MaxSeq)
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(len(st.Tables)))
	buf.Write(hdr[:])

	for _, t := range st.Tables {
		var th [6]byte
		binary.LittleEndian.PutUint32(th[0:4], uint32(t.Level))
		binary.LittleEndian.PutUint16(th[4:6], uint16(len(t.ID)))
		buf.Write(th[:])
		buf.WriteString(t.ID)
	}

	payload := buf.Bytes()
	var crc [4]byte
	binary.LittleEndian.PutUint32(crc[:], checksumCRC32C(payload))
	buf.Write(crc[:])

	manifestPath := filepath.Join(dir, "MANIFEST")
	tmpPath := manifestPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if syncDisk {
		if err := f.Sync(); err != nil {
			_ = f.Close()
			_ = os.Remove(tmpPath)
			return err
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, manifestPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if syncDisk {
		syncDir(dir)
	}
	return nil
}

func readManifestFile(manifestPath string) (manifestState, error) {
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return manifestState{}, err
	}
	// 8 (magic) + 28 (hdr) + 4 (crc) = 40 minimum bytes
	if len(raw) < 40 {
		return manifestState{}, ErrCorruptManifest
	}
	if !bytes.Equal(raw[:8], manifestMagic[:]) {
		return manifestState{}, ErrCorruptManifest
	}
	payload := raw[:len(raw)-4]
	expectedCRC := binary.LittleEndian.Uint32(raw[len(raw)-4:])
	if checksumCRC32C(payload) != expectedCRC {
		return manifestState{}, ErrCorruptManifest
	}

	st := manifestState{
		Generation: binary.LittleEndian.Uint64(payload[8:16]),
		NextSSTSeq: binary.LittleEndian.Uint64(payload[16:24]),
		MaxSeq:     binary.LittleEndian.Uint64(payload[24:32]),
	}
	count := int(binary.LittleEndian.Uint32(payload[32:36]))
	pos := 36
	if count < 0 || count > (len(payload)-pos)/6 {
		return manifestState{}, ErrCorruptManifest
	}
	st.Tables = make([]manifestTableEntry, 0, count)
	for i := 0; i < count; i++ {
		if pos+6 > len(payload) {
			return manifestState{}, ErrCorruptManifest
		}
		lvl := int(binary.LittleEndian.Uint32(payload[pos : pos+4]))
		idLen := int(binary.LittleEndian.Uint16(payload[pos+4 : pos+6]))
		pos += 6
		if idLen == 0 || pos+idLen > len(payload) || lvl < 0 {
			return manifestState{}, ErrCorruptManifest
		}
		id := string(payload[pos : pos+idLen])
		pos += idLen
		st.Tables = append(st.Tables, manifestTableEntry{
			Level: lvl,
			ID:    id,
		})
	}
	if pos != len(payload) {
		return manifestState{}, ErrCorruptManifest
	}
	return st, nil
}

func parseSSTSeqSuffix(id string) uint64 {
	idx := strings.LastIndexByte(id, '_')
	if idx < 0 || idx+1 >= len(id) {
		return 0
	}
	v, err := strconv.ParseUint(id[idx+1:], 10, 64)
	if err != nil {
		return 0
	}
	return v
}

// =============================================================================
// 7. LSM-Tree Storage Engine with Leveled Compaction
// =============================================================================

// Options configures the LSM-Tree storage engine.
type Options struct {
	Dir                    string   `json:"dir"`
	MemTableFlushThreshold int64    `json:"memtable_flush_threshold"`
	BlockKeys              int      `json:"block_keys"`
	BloomBitsPerKey        int      `json:"bloom_bits_per_key"`
	L0CompactionTrigger    int      `json:"l0_compaction_trigger"`
	MaxLevels              int      `json:"max_levels"`
	LevelMultiplier        int      `json:"level_multiplier"`
	SyncMode               SyncMode `json:"sync_mode"`
	TruncateCorruptTail    *bool    `json:"truncate_corrupt_tail,omitempty"`
	MaxKeyBytes            int      `json:"max_key_bytes"`
	MaxValueBytes          int      `json:"max_value_bytes"`
	BlockCacheCapacity     int      `json:"block_cache_capacity"`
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
	if o.MaxLevels < 2 {
		if o.MaxLevels <= 0 {
			o.MaxLevels = 4
		} else {
			o.MaxLevels = 2
		}
	}
	if o.LevelMultiplier <= 1 {
		o.LevelMultiplier = 4
	}
	if o.MaxKeyBytes <= 0 {
		o.MaxKeyBytes = defaultMaxKeyBytes
	}
	if o.MaxValueBytes <= 0 {
		o.MaxValueBytes = defaultMaxValueBytes
	}
	if o.BlockCacheCapacity == 0 {
		o.BlockCacheCapacity = defaultBlockCacheCapacity
	}
	return o
}

func (o Options) truncateTailEnabled() bool {
	if o.TruncateCorruptTail == nil {
		return true
	}
	return *o.TruncateCorruptTail
}

// Stats reports operational telemetry for the LSM-Tree engine.
type Stats struct {
	ActiveMemTableKeys  int                 `json:"active_memtable_keys"`
	ActiveMemTableBytes int64               `json:"active_memtable_bytes"`
	SeqNum              uint64              `json:"seq_num"`
	FlushesTotal        uint64              `json:"flushes_total"`
	CompactionsTotal    uint64              `json:"compactions_total"`
	BloomFilterSavedOps uint64              `json:"bloom_filter_saved_ops"`
	SSTableBlockReads   uint64              `json:"sstable_block_reads"`
	BlockCacheHits      uint64              `json:"block_cache_hits"`
	BlockCacheMisses    uint64              `json:"block_cache_misses"`
	WALTornBytesTrimmed uint64              `json:"wal_torn_bytes_trimmed"`
	WALSyncsTotal       uint64              `json:"wal_syncs_total"`
	ManifestGeneration  uint64              `json:"manifest_generation"`
	Levels              [][]SSTableMetadata `json:"levels"`
}

// BatchOp represents a single Put or Delete inside an atomic WriteBatch.
type BatchOp struct {
	Key    []byte
	Value  []byte
	Delete bool
	TTL    time.Duration
}

// Engine is a zero-dependency LSM-Tree & SSTable storage engine.
type Engine struct {
	mu               sync.RWMutex
	opts             Options
	dirLock          *dirLock
	mem              *MemTable
	walFile          *os.File
	walPath          string
	walScratch       []byte
	blockCache       *blockCache
	levels           [][]*SSTable
	obsoleteTables   []*SSTable
	seq              atomic.Uint64
	sstSeq           atomic.Uint64
	manifestGen      atomic.Uint64
	flushesTotal     atomic.Uint64
	compactionsTotal atomic.Uint64
	bloomSavedOps    atomic.Uint64
	blockReads       atomic.Uint64
	blockCacheHits   atomic.Uint64
	blockCacheMisses atomic.Uint64
	walTornTrimmed   atomic.Uint64
	walSyncsTotal    atomic.Uint64
	closedAtomic     atomic.Bool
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

	lock, err := acquireDirLock(opts.Dir)
	if err != nil {
		return nil, err
	}

	eng := &Engine{
		opts:       opts,
		dirLock:    lock,
		mem:        NewMemTable(),
		walPath:    filepath.Join(opts.Dir, "wal.log"),
		blockCache: newBlockCache(opts.BlockCacheCapacity),
		levels:     make([][]*SSTable, opts.MaxLevels),
	}

	openSucceeded := false
	defer func() {
		if !openSucceeded {
			for _, lvl := range eng.levels {
				for _, sst := range lvl {
					sst.forceCleanup()
				}
			}
			if eng.walFile != nil {
				_ = eng.walFile.Close()
			}
			_ = lock.Release()
		}
	}()

	entries, err := os.ReadDir(opts.Dir)
	if err != nil {
		return nil, err
	}

	// 1. Clean up orphaned temporary files (*.sst.tmp, MANIFEST.tmp, wal.log.tmp)
	var diskSSTFiles []string
	hasManifest := false
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		switch {
		case strings.HasSuffix(name, ".sst.tmp"), name == "MANIFEST.tmp", name == "wal.log.tmp":
			_ = os.Remove(filepath.Join(opts.Dir, name))
		case name == "MANIFEST":
			hasManifest = true
		case strings.HasSuffix(name, ".sst"):
			diskSSTFiles = append(diskSSTFiles, name)
		}
	}
	sort.Strings(diskSSTFiles)

	var maxSeq uint64
	var maxSSTSeq uint64
	manifestPath := filepath.Join(opts.Dir, "MANIFEST")

	if hasManifest {
		mf, err := readManifestFile(manifestPath)
		if err != nil {
			return nil, err
		}
		eng.manifestGen.Store(mf.Generation)
		maxSSTSeq = mf.NextSSTSeq
		maxSeq = mf.MaxSeq

		committedNames := make(map[string]struct{}, len(mf.Tables))
		for _, te := range mf.Tables {
			for te.Level >= len(eng.levels) {
				eng.levels = append(eng.levels, nil)
			}
			fileName := te.ID + ".sst"
			committedNames[fileName] = struct{}{}
			fullPath := filepath.Join(opts.Dir, fileName)
			sst, err := openSSTable(fullPath, te.ID, eng.blockCache)
			if err != nil {
				return nil, err
			}
			sst.meta.Level = te.Level
			eng.levels[te.Level] = append(eng.levels[te.Level], sst)
			if sst.meta.MaxSeq > maxSeq {
				maxSeq = sst.meta.MaxSeq
			}
			if seqSuffix := parseSSTSeqSuffix(te.ID); seqSuffix > maxSSTSeq {
				maxSSTSeq = seqSuffix
			}
		}

		// Garbage-collect uncommitted/orphaned .sst files not present in MANIFEST
		for _, diskName := range diskSSTFiles {
			if _, ok := committedNames[diskName]; !ok {
				if seqSuffix := parseSSTSeqSuffix(strings.TrimSuffix(diskName, ".sst")); seqSuffix > maxSSTSeq {
					maxSSTSeq = seqSuffix
				}
				_ = os.Remove(filepath.Join(opts.Dir, diskName))
			}
		}
	} else {
		// Legacy v0.1.0 fallback (or brand-new directory without MANIFEST)
		for _, name := range diskSSTFiles {
			fullPath := filepath.Join(opts.Dir, name)
			id := strings.TrimSuffix(name, ".sst")
			sst, err := openSSTable(fullPath, id, eng.blockCache)
			if err != nil {
				return nil, err
			}
			lvl := sst.meta.Level
			if lvl < 0 {
				lvl = 0
			}
			for lvl >= len(eng.levels) {
				eng.levels = append(eng.levels, nil)
			}
			eng.levels[lvl] = append(eng.levels[lvl], sst)
			if sst.meta.MaxSeq > maxSeq {
				maxSeq = sst.meta.MaxSeq
			}
			maxSSTSeq++
			if seqSuffix := parseSSTSeqSuffix(id); seqSuffix > maxSSTSeq {
				maxSSTSeq = seqSuffix
			}
		}
	}

	eng.sstSeq.Store(maxSSTSeq)
	eng.sortLevelTablesLocked()

	// 2. Replay WAL (v2 Castagnoli or legacy v1 IEEE) with torn-tail recovery
	walRes, err := inspectOrReplayWAL(eng.walPath, opts.truncateTailEnabled(), true)
	if err != nil {
		return nil, err
	}
	if walRes.tornBytesTrimmed > 0 {
		eng.walTornTrimmed.Add(walRes.tornBytesTrimmed)
	}
	if walRes.maxSeq > maxSeq {
		maxSeq = walRes.maxSeq
	}
	for _, e := range walRes.entries {
		eng.mem.putOwned(e)
	}
	eng.seq.Store(maxSeq)

	// If legacy directory had SSTables without MANIFEST, persist initial MANIFEST now.
	if !hasManifest && len(diskSSTFiles) > 0 {
		if err := eng.persistManifestLocked(); err != nil {
			return nil, err
		}
	}

	// Ensure active wal.log has a valid v2 magic header (upgrading legacy v1 WAL atomically if needed).
	if walRes.formatVersion != 2 {
		if err := writeFreshWALV2(eng.walPath, walRes.entries, opts.SyncMode != SyncNone); err != nil {
			return nil, err
		}
	}

	wf, err := os.OpenFile(eng.walPath, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	eng.walFile = wf
	openSucceeded = true
	return eng, nil
}

func (e *Engine) persistManifestLocked() error {
	var tables []manifestTableEntry
	for lvl, lvlTables := range e.levels {
		for _, sst := range lvlTables {
			tables = append(tables, manifestTableEntry{
				Level: lvl,
				ID:    sst.meta.ID,
			})
		}
	}
	gen := e.manifestGen.Add(1)
	return writeManifestAtomic(e.opts.Dir, manifestState{
		Generation: gen,
		NextSSTSeq: e.sstSeq.Load(),
		MaxSeq:     e.seq.Load(),
		Tables:     tables,
	}, e.opts.SyncMode != SyncNone)
}

func (e *Engine) sortLevelTablesLocked() {
	if len(e.levels) == 0 {
		return
	}
	sort.Slice(e.levels[0], func(i, j int) bool {
		if e.levels[0][i].meta.MaxSeq != e.levels[0][j].meta.MaxSeq {
			return e.levels[0][i].meta.MaxSeq > e.levels[0][j].meta.MaxSeq
		}
		return e.levels[0][i].meta.ID > e.levels[0][j].meta.ID
	})
	for lvl := 1; lvl < len(e.levels); lvl++ {
		sort.Slice(e.levels[lvl], func(i, j int) bool {
			return bytes.Compare(e.levels[lvl][i].minKey, e.levels[lvl][j].minKey) < 0
		})
	}
}

func (e *Engine) validateMutation(key, value []byte, isDelete bool) error {
	if len(key) == 0 {
		return ErrEmptyKey
	}
	if e.opts.MaxKeyBytes > 0 && len(key) > e.opts.MaxKeyBytes {
		return ErrPayloadTooLarge
	}
	if !isDelete && e.opts.MaxValueBytes > 0 && len(value) > e.opts.MaxValueBytes {
		return ErrPayloadTooLarge
	}
	return nil
}

// Sync flushes the active write-ahead log file to stable storage (fsync).
func (e *Engine) Sync() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrEngineClosed
	}
	return e.syncWALLocked()
}

func (e *Engine) syncWALLocked() error {
	if e.walFile == nil {
		return nil
	}
	if err := e.walFile.Sync(); err != nil {
		return err
	}
	e.walSyncsTotal.Add(1)
	return nil
}

// Put writes a key-value entry to the WAL and MemTable, triggering an SSTable flush if threshold is reached.
func (e *Engine) Put(key, value []byte) error {
	return e.PutWithTTL(key, value, 0)
}

// PutWithTTL writes a key-value entry with an optional TTL duration.
func (e *Engine) PutWithTTL(key, value []byte, ttl time.Duration) error {
	if err := e.validateMutation(key, value, false); err != nil {
		return err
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
	keyCopy := make([]byte, len(key))
	copy(keyCopy, key)
	var valCopy []byte
	if len(value) > 0 {
		valCopy = make([]byte, len(value))
		copy(valCopy, value)
	}
	ent := Entry{
		Key:               keyCopy,
		Value:             valCopy,
		SeqNum:            seq,
		Tombstone:         false,
		ExpiresAtUnixNano: expNano,
	}
	if err := e.appendWALLocked(ent, e.opts.SyncMode == SyncAlways); err != nil {
		return err
	}
	e.mem.putOwned(ent)

	if e.mem.ApproximateSize() >= e.opts.MemTableFlushThreshold {
		return e.flushLocked()
	}
	return nil
}

// Delete writes a tombstone marker for key to the WAL and MemTable.
func (e *Engine) Delete(key []byte) error {
	if err := e.validateMutation(key, nil, true); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrEngineClosed
	}

	seq := e.seq.Add(1)
	keyCopy := make([]byte, len(key))
	copy(keyCopy, key)
	ent := Entry{
		Key:       keyCopy,
		SeqNum:    seq,
		Tombstone: true,
	}
	if err := e.appendWALLocked(ent, e.opts.SyncMode == SyncAlways); err != nil {
		return err
	}
	e.mem.putOwned(ent)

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
	for _, op := range ops {
		if err := e.validateMutation(op.Key, op.Value, op.Delete); err != nil {
			return err
		}
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrEngineClosed
	}

	now := time.Now()
	e.walScratch = e.walScratch[:0]
	entries := make([]Entry, len(ops))
	for i, op := range ops {
		seq := e.seq.Add(1)
		var expNano int64
		if op.TTL > 0 && !op.Delete {
			expNano = now.Add(op.TTL).UnixNano()
		}
		keyCopy := make([]byte, len(op.Key))
		copy(keyCopy, op.Key)
		var valCopy []byte
		if !op.Delete && len(op.Value) > 0 {
			valCopy = make([]byte, len(op.Value))
			copy(valCopy, op.Value)
		}
		ent := Entry{
			Key:               keyCopy,
			Value:             valCopy,
			SeqNum:            seq,
			Tombstone:         op.Delete,
			ExpiresAtUnixNano: expNano,
		}
		e.walScratch = encodeWALFrameAppend(e.walScratch, ent)
		entries[i] = ent
	}
	_, writeErr := e.walFile.Write(e.walScratch)
	if cap(e.walScratch) > 1<<20 {
		e.walScratch = nil
	}
	if writeErr != nil {
		return writeErr
	}
	if e.opts.SyncMode == SyncBatch || e.opts.SyncMode == SyncAlways {
		if err := e.syncWALLocked(); err != nil {
			return err
		}
	}
	for _, ent := range entries {
		e.mem.putOwned(ent)
	}
	if e.mem.ApproximateSize() >= e.opts.MemTableFlushThreshold {
		return e.flushLocked()
	}
	return nil
}

func (e *Engine) appendWALLocked(ent Entry, syncNow bool) error {
	e.walScratch = encodeWALFrameAppend(e.walScratch[:0], ent)
	_, writeErr := e.walFile.Write(e.walScratch)
	if cap(e.walScratch) > 1<<20 {
		e.walScratch = nil
	}
	if writeErr != nil {
		return writeErr
	}
	if syncNow {
		return e.syncWALLocked()
	}
	return nil
}

func (e *Engine) recordSSTableLookupStats(bloomSkipped, cacheHit bool) {
	if bloomSkipped {
		e.bloomSavedOps.Add(1)
		return
	}
	if cacheHit {
		e.blockCacheHits.Add(1)
	} else {
		e.blockCacheMisses.Add(1)
		e.blockReads.Add(1)
	}
}

func (e *Engine) getFromView(key []byte, readSeq uint64, nowNano int64, mem *MemTable, levels [][]*SSTable) ([]byte, bool, error) {
	if ent, ok := mem.getAt(key, readSeq); ok {
		if ent.Tombstone || ent.IsExpired(nowNano) {
			return nil, false, nil
		}
		return ent.Value, true, nil
	}

	for lvlIdx, lvlTables := range levels {
		if len(lvlTables) == 0 {
			continue
		}
		if lvlIdx == 0 {
			// L0 tables may have overlapping key ranges; inspect newest-first.
			for _, sst := range lvlTables {
				ent, found, bloomSkipped, cacheHit, err := sst.getInternal(key)
				if err != nil {
					return nil, false, err
				}
				e.recordSSTableLookupStats(bloomSkipped, cacheHit)
				if found && ent.SeqNum <= readSeq {
					if ent.Tombstone || ent.IsExpired(nowNano) {
						return nil, false, nil
					}
					valCopy := make([]byte, len(ent.Value))
					copy(valCopy, ent.Value)
					return valCopy, true, nil
				}
			}
			continue
		}

		// L1+ tables have disjoint sorted key intervals [minKey, maxKey]; inline binary search in O(log T).
		lo, hi := 0, len(lvlTables)
		for lo < hi {
			mid := int(uint(lo+hi) >> 1)
			if len(lvlTables[mid].maxKey) > 0 && bytes.Compare(lvlTables[mid].maxKey, key) >= 0 {
				hi = mid
			} else {
				lo = mid + 1
			}
		}
		if lo >= len(lvlTables) {
			continue
		}
		sst := lvlTables[lo]
		if len(sst.minKey) > 0 && bytes.Compare(key, sst.minKey) < 0 {
			e.bloomSavedOps.Add(1)
			continue
		}
		ent, found, bloomSkipped, cacheHit, err := sst.getInternal(key)
		if err != nil {
			return nil, false, err
		}
		e.recordSSTableLookupStats(bloomSkipped, cacheHit)
		if found && ent.SeqNum <= readSeq {
			if ent.Tombstone || ent.IsExpired(nowNano) {
				return nil, false, nil
			}
			valCopy := make([]byte, len(ent.Value))
			copy(valCopy, ent.Value)
			return valCopy, true, nil
		}
	}
	return nil, false, nil
}

// Get retrieves the latest non-deleted, non-expired value for key across MemTable and L0..Ln SSTables.
// Returned value slices are safe defensive copies isolated from the internal block cache.
func (e *Engine) Get(key []byte) ([]byte, bool, error) {
	if len(key) == 0 {
		return nil, false, ErrEmptyKey
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed {
		return nil, false, ErrEngineClosed
	}
	return e.getFromView(key, math.MaxUint64, time.Now().UnixNano(), e.mem, e.levels)
}

// Flush forces the active MemTable to flush into a new L0 SSTable, commits MANIFEST, and resets the WAL.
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
	sst, err := writeSSTable(sstPath, sstID, 0, entries, e.opts.BlockKeys, e.opts.BloomBitsPerKey, e.blockCache)
	if err != nil {
		return err
	}

	// Install table in L0 and commit MANIFEST BEFORE rotating WAL.
	prevL0 := e.levels[0]
	e.levels[0] = append([]*SSTable{sst}, prevL0...)
	if err := e.persistManifestLocked(); err != nil {
		e.levels[0] = prevL0
		sst.deleteOnClose.Store(true)
		sst.decRef()
		return err
	}

	e.mem = NewMemTable()
	e.flushesTotal.Add(1)

	// Rotate WAL atomically to fresh RGLSMWL2 header.
	if e.walFile != nil {
		_ = e.walFile.Close()
		e.walFile = nil
	}
	if err := writeFreshWALV2(e.walPath, nil, e.opts.SyncMode != SyncNone); err != nil {
		return err
	}
	wf, err := os.OpenFile(e.walPath, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	e.walFile = wf

	if len(e.levels[0]) >= e.opts.L0CompactionTrigger {
		return e.compactCascadingLocked()
	}
	return nil
}

func (e *Engine) levelMaxBytes(level int) int64 {
	base := int64(e.opts.L0CompactionTrigger) * e.opts.MemTableFlushThreshold
	if base < 256*1024 {
		base = 256 * 1024
	}
	mult := int64(e.opts.LevelMultiplier)
	target := base
	for i := 1; i < level; i++ {
		if target > math.MaxInt64/mult {
			return math.MaxInt64
		}
		target *= mult
	}
	return target
}

func (e *Engine) targetOutputTableBytes(level int) int64 {
	base := e.opts.MemTableFlushThreshold * 2
	if base < 64*1024 {
		base = 64 * 1024
	}
	mult := int64(e.opts.LevelMultiplier)
	target := base
	for i := 1; i < level; i++ {
		if target > 64*1024*1024 {
			break
		}
		target *= mult
	}
	return target
}

func levelTotalBytes(tables []*SSTable) int64 {
	var total int64
	for _, t := range tables {
		total += t.meta.ByteSize
	}
	return total
}

func (e *Engine) compactCascadingLocked() error {
	if len(e.levels[0]) >= e.opts.L0CompactionTrigger {
		if err := e.compactLevelLocked(0, false); err != nil {
			return err
		}
	}
	for lvl := 1; lvl < len(e.levels)-1; lvl++ {
		for levelTotalBytes(e.levels[lvl]) > e.levelMaxBytes(lvl) {
			if err := e.compactLevelLocked(lvl, true); err != nil {
				return err
			}
		}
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
			if err := e.compactLevelLocked(lvl, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *Engine) keyMayExistInDeeperLevelsLocked(key []byte, afterLevel int) bool {
	for d := afterLevel + 1; d < len(e.levels); d++ {
		tables := e.levels[d]
		if len(tables) == 0 {
			continue
		}
		idx := sort.Search(len(tables), func(i int) bool {
			return len(tables[i].maxKey) > 0 && bytes.Compare(tables[i].maxKey, key) >= 0
		})
		if idx < len(tables) && (len(tables[idx].minKey) == 0 || bytes.Compare(tables[idx].minKey, key) <= 0) {
			return true
		}
	}
	return false
}

func (e *Engine) retireTablesLocked(retired []*SSTable) {
	// Prune already cleaned-up obsolete tables first
	aliveObsolete := e.obsoleteTables[:0]
	for _, ot := range e.obsoleteTables {
		if ot.refs.Load() > 0 {
			aliveObsolete = append(aliveObsolete, ot)
		}
	}
	e.obsoleteTables = aliveObsolete

	for _, t := range retired {
		t.deleteOnClose.Store(true)
		if t.refs.Load() > 1 {
			e.obsoleteTables = append(e.obsoleteTables, t)
		}
		t.decRef()
	}
}

// compactLevelLocked performs streaming min-heap k-way merge compaction from level -> level+1,
// selecting only overlapping tables in level+1 and committing atomically via MANIFEST.
func (e *Engine) compactLevelLocked(level int, singleTable bool) error {
	if level < 0 || level >= len(e.levels)-1 || len(e.levels[level]) == 0 {
		return nil
	}
	nextLevel := level + 1

	var selectedCurr []*SSTable
	var remainingCurr []*SSTable
	if level == 0 || !singleTable {
		selectedCurr = append(selectedCurr, e.levels[level]...)
	} else {
		// Pick oldest-sequence table in L1+ for incremental size-bounded compaction
		pickIdx := 0
		for i := 1; i < len(e.levels[level]); i++ {
			if e.levels[level][i].meta.MinSeq < e.levels[level][pickIdx].meta.MinSeq {
				pickIdx = i
			}
		}
		selectedCurr = []*SSTable{e.levels[level][pickIdx]}
		remainingCurr = append(remainingCurr, e.levels[level][:pickIdx]...)
		remainingCurr = append(remainingCurr, e.levels[level][pickIdx+1:]...)
	}

	var compMinKey, compMaxKey []byte
	for _, t := range selectedCurr {
		if len(t.minKey) > 0 && (compMinKey == nil || bytes.Compare(t.minKey, compMinKey) < 0) {
			compMinKey = t.minKey
		}
		if len(t.maxKey) > 0 && (compMaxKey == nil || bytes.Compare(t.maxKey, compMaxKey) > 0) {
			compMaxKey = t.maxKey
		}
	}

	var overlappingNext []*SSTable
	var untouchedNext []*SSTable
	for _, t := range e.levels[nextLevel] {
		overlaps := true
		if len(compMinKey) > 0 && len(t.maxKey) > 0 && bytes.Compare(t.maxKey, compMinKey) < 0 {
			overlaps = false
		}
		if len(compMaxKey) > 0 && len(t.minKey) > 0 && bytes.Compare(t.minKey, compMaxKey) > 0 {
			overlaps = false
		}
		if overlaps {
			overlappingNext = append(overlappingNext, t)
		} else {
			untouchedNext = append(untouchedNext, t)
		}
	}

	// Build streaming block-by-block cursors (useCache=false so compaction scans do not evict hot point-lookup blocks)
	var heap mergeCursorHeap
	expectedEntries := 0
	sourceOrder := 0
	for _, t := range selectedCurr {
		expectedEntries += t.meta.EntryCount
		cur, err := newSSTBlockCursor(t, nil, nil, false, sourceOrder)
		if err != nil {
			return err
		}
		sourceOrder++
		if cur.valid {
			heap = append(heap, cur)
		}
	}
	for _, t := range overlappingNext {
		expectedEntries += t.meta.EntryCount
		cur, err := newSSTBlockCursor(t, nil, nil, false, sourceOrder)
		if err != nil {
			return err
		}
		sourceOrder++
		if cur.valid {
			heap = append(heap, cur)
		}
	}
	heapInit(heap)

	nowNano := time.Now().UnixNano()
	maxSplitBytes := e.targetOutputTableBytes(nextLevel)
	var newOutputTables []*SSTable
	var currentBuilder *sstableBuilder

	cleanupFailedCompaction := func() {
		if currentBuilder != nil {
			currentBuilder.Abort()
		}
		for _, nt := range newOutputTables {
			nt.deleteOnClose.Store(true)
			nt.decRef()
		}
	}

	var keyScratch []byte
	for len(heap) > 0 {
		top := heap[0]
		winner := cloneEntry(top.curr)
		keyScratch = append(keyScratch[:0], winner.Key...)

		// Advance all cursors positioned at winner.Key (deduplicating lower SeqNum versions)
		for len(heap) > 0 && bytes.Equal(heap[0].curr.Key, keyScratch) {
			if err := advanceTopCursor(&heap); err != nil {
				cleanupFailedCompaction()
				return err
			}
		}

		dropTombstone := !e.keyMayExistInDeeperLevelsLocked(winner.Key, nextLevel)
		if winner.IsExpired(nowNano) {
			if dropTombstone {
				continue
			}
			winner.Tombstone = true
			winner.Value = nil
		} else if winner.Tombstone && dropTombstone {
			continue
		}

		if currentBuilder == nil {
			sstID := fmt.Sprintf("sst_L%d_%06d", nextLevel, e.sstSeq.Add(1))
			sstPath := filepath.Join(e.opts.Dir, sstID+".sst")
			var err error
			currentBuilder, err = newSSTableBuilder(sstPath, sstID, nextLevel, max(16, expectedEntries), e.opts.BlockKeys, e.opts.BloomBitsPerKey, e.blockCache)
			if err != nil {
				cleanupFailedCompaction()
				return err
			}
		}

		if err := currentBuilder.Add(winner); err != nil {
			cleanupFailedCompaction()
			return err
		}

		if currentBuilder.approximateBytes() >= maxSplitBytes {
			sst, err := currentBuilder.Finish()
			currentBuilder = nil
			if err != nil {
				cleanupFailedCompaction()
				return err
			}
			newOutputTables = append(newOutputTables, sst)
		}
	}

	if currentBuilder != nil {
		sst, err := currentBuilder.Finish()
		currentBuilder = nil
		if err != nil {
			cleanupFailedCompaction()
			return err
		}
		newOutputTables = append(newOutputTables, sst)
	}

	combinedNext := make([]*SSTable, 0, len(untouchedNext)+len(newOutputTables))
	combinedNext = append(combinedNext, untouchedNext...)
	combinedNext = append(combinedNext, newOutputTables...)
	sort.Slice(combinedNext, func(i, j int) bool {
		return bytes.Compare(combinedNext[i].minKey, combinedNext[j].minKey) < 0
	})

	prevLevelTables := e.levels[level]
	prevNextTables := e.levels[nextLevel]
	e.levels[level] = remainingCurr
	e.levels[nextLevel] = combinedNext

	// Atomic commit via MANIFEST before unlinking retired SSTables
	if err := e.persistManifestLocked(); err != nil {
		e.levels[level] = prevLevelTables
		e.levels[nextLevel] = prevNextTables
		cleanupFailedCompaction()
		return err
	}

	e.compactionsTotal.Add(1)
	e.retireTablesLocked(selectedCurr)
	e.retireTablesLocked(overlappingNext)
	return nil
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
		BlockCacheHits:      e.blockCacheHits.Load(),
		BlockCacheMisses:    e.blockCacheMisses.Load(),
		WALTornBytesTrimmed: e.walTornTrimmed.Load(),
		WALSyncsTotal:       e.walSyncsTotal.Load(),
		ManifestGeneration:  e.manifestGen.Load(),
		Levels:              levelsMeta,
	}
}

// Close flushes/closes WAL file descriptors, closes open SSTable handles, and releases the directory writer lock.
func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	e.closed = true
	e.closedAtomic.Store(true)

	var firstErr error
	if e.walFile != nil {
		if e.opts.SyncMode != SyncNone {
			_ = e.walFile.Sync()
		}
		if err := e.walFile.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		e.walFile = nil
	}

	for _, lvl := range e.levels {
		for _, sst := range lvl {
			sst.forceCleanup()
		}
	}
	for _, sst := range e.obsoleteTables {
		sst.forceCleanup()
	}
	e.obsoleteTables = nil

	if e.dirLock != nil {
		if err := e.dirLock.Release(); err != nil && firstErr == nil {
			firstErr = err
		}
		e.dirLock = nil
	}
	return firstErr
}

var _ io.Closer = (*Engine)(nil)
