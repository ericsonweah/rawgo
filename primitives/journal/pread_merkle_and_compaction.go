package journal

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"sync"
)

// Version is the semantic version of the github.com/ericsonweah/rawgo/primitives/journal module.
const Version = "0.2.0"

var (
	// ErrMerkleVerificationFailed indicates cryptographic Merkle root, inclusion proof,
	// or cross-segment hash-chain verification failed.
	ErrMerkleVerificationFailed = errors.New("journal: merkle cryptographic verification failed")
	// ErrRecordSeqNotFound indicates the requested sequence number does not exist in the segment.
	ErrRecordSeqNotFound = errors.New("journal: sequence number not found in segment")
)

// ============================================================================
// 1. Concurrent io.ReaderAt (pread) Sparse-Indexed Segment Reader
// ============================================================================

type sparseSeqEntry struct {
	seq    uint64
	offset int64
}

// IndexedSegmentReader provides lock-free concurrent random-access and range reads
// over a journal .seg file exclusively via os.File.ReadAt (pread) backed by an
// immutable in-memory sparse (Seq -> FileOffset) binary-search index.
type IndexedSegmentReader struct {
	file        *os.File
	segID       uint64
	baseSeq     uint64
	firstSeq    uint64
	lastSeq     uint64
	recordCount int
	fileSize    int64
	stride      int
	sparse      []sparseSeqEntry
	limits      frameLimits

	closeOnce sync.Once
	closeErr  error
}

// OpenIndexedSegmentReader validates the segment header and builds an immutable sparse
// offset index every stride records (defaulting to 16 when stride <= 0).
// Subsequent ReadRecordAtSeq and ReadRange calls execute concurrently via pread (ReadAt)
// with zero shared seek-offset mutex contention.
func OpenIndexedSegmentReader(segmentPath string, stride int) (*IndexedSegmentReader, error) {
	if stride <= 0 {
		stride = 16
	}
	f, err := os.Open(segmentPath)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	fileSize := st.Size()
	var segHdr [SegmentHeaderSize]byte
	if _, err := f.ReadAt(segHdr[:], 0); err != nil {
		_ = f.Close()
		return nil, err
	}
	_, segID, baseSeq, err := decodeSegmentHeader(segHdr[:])
	if err != nil {
		_ = f.Close()
		return nil, err
	}

	lims := frameLimits{
		maxRecordBytes:  64 << 20,
		maxKeyBytes:     1 << 20,
		maxKindBytes:    4096,
		maxHeadersBytes: 1 << 20,
		maxHeaderCount:  1024,
	}

	var sparse []sparseSeqEntry
	offset := int64(SegmentHeaderSize)
	var firstSeq, lastSeq uint64
	recCount := 0
	var hdrBuf [FrameHeaderSize]byte

	for offset < fileSize {
		rem := fileSize - offset
		readLen := FrameHeaderSize
		if rem < int64(readLen) {
			readLen = int(rem)
		}
		n, rErr := f.ReadAt(hdrBuf[:readLen], offset)
		if rErr != nil && !errors.Is(rErr, io.EOF) {
			_ = f.Close()
			return nil, rErr
		}
		hdr, truncated, pErr := parseAndValidateFrameHeader(hdrBuf[:n], segID, offset, lims)
		if pErr != nil {
			if truncated {
				break
			}
			_ = f.Close()
			return nil, pErr
		}
		totalSize := hdr.totalFrameSize()
		if offset+totalSize > fileSize {
			break
		}
		if recCount == 0 {
			firstSeq = hdr.seq
		}
		lastSeq = hdr.seq
		if recCount%stride == 0 {
			sparse = append(sparse, sparseSeqEntry{seq: hdr.seq, offset: offset})
		}
		recCount++
		offset += totalSize
	}

	return &IndexedSegmentReader{
		file:        f,
		segID:       segID,
		baseSeq:     baseSeq,
		firstSeq:    firstSeq,
		lastSeq:     lastSeq,
		recordCount: recCount,
		fileSize:    offset,
		stride:      stride,
		sparse:      sparse,
		limits:      lims,
	}, nil
}

// SegmentID returns the decoded segment ID.
func (r *IndexedSegmentReader) SegmentID() uint64 { return r.segID }

// RecordCount returns the total number of valid framed records indexed in this segment.
func (r *IndexedSegmentReader) RecordCount() int { return r.recordCount }

// Close closes the underlying read-only file descriptor.
func (r *IndexedSegmentReader) Close() error {
	r.closeOnce.Do(func() {
		r.closeErr = r.file.Close()
	})
	return r.closeErr
}

func (r *IndexedSegmentReader) readFrameAt(offset int64) (Record, int64, error) {
	var hdrRaw [FrameHeaderSize]byte
	if _, err := r.file.ReadAt(hdrRaw[:], offset); err != nil {
		return Record{}, 0, err
	}
	hdr, _, err := parseAndValidateFrameHeader(hdrRaw[:], r.segID, offset, r.limits)
	if err != nil {
		return Record{}, 0, err
	}
	bodySize := int(hdr.bodyAndTrailerSize())
	bodyBuf := make([]byte, bodySize)
	if _, err := r.file.ReadAt(bodyBuf, offset+FrameHeaderSize); err != nil {
		return Record{}, 0, err
	}
	rec, err := decodeRecordFromFrame(hdrRaw[:], hdr, bodyBuf, r.segID, offset, r.limits.maxHeaderCount, true)
	if err != nil {
		return Record{}, 0, err
	}
	return rec, offset + hdr.totalFrameSize(), nil
}

func (r *IndexedSegmentReader) startOffsetForSeq(targetSeq uint64) (int64, bool) {
	if r.recordCount == 0 || targetSeq < r.firstSeq || targetSeq > r.lastSeq {
		return 0, false
	}
	idx := sort.Search(len(r.sparse), func(i int) bool {
		return r.sparse[i].seq > targetSeq
	}) - 1
	if idx < 0 {
		idx = 0
	}
	return r.sparse[idx].offset, true
}

// ReadRecordAtSeq locates targetSeq in O(log(N/stride) + stride) via binary search + pread.
// Safe for unrestricted concurrent invocation across goroutines.
func (r *IndexedSegmentReader) ReadRecordAtSeq(targetSeq uint64) (Record, error) {
	offset, ok := r.startOffsetForSeq(targetSeq)
	if !ok {
		return Record{}, ErrRecordSeqNotFound
	}
	for offset < r.fileSize {
		rec, nextOff, err := r.readFrameAt(offset)
		if err != nil {
			return Record{}, err
		}
		if rec.Seq == targetSeq {
			return rec, nil
		}
		if rec.Seq > targetSeq {
			break
		}
		offset = nextOff
	}
	return Record{}, ErrRecordSeqNotFound
}

// ReadRange reads all records with Seq in [startSeq, endSeq] inclusively via pread.
func (r *IndexedSegmentReader) ReadRange(startSeq, endSeq uint64) ([]Record, error) {
	if r.recordCount == 0 || endSeq < startSeq || endSeq < r.firstSeq || startSeq > r.lastSeq {
		return nil, nil
	}
	if startSeq < r.firstSeq {
		startSeq = r.firstSeq
	}
	offset, ok := r.startOffsetForSeq(startSeq)
	if !ok {
		return nil, nil
	}
	var out []Record
	for offset < r.fileSize {
		rec, nextOff, err := r.readFrameAt(offset)
		if err != nil {
			return nil, err
		}
		if rec.Seq > endSeq {
			break
		}
		if rec.Seq >= startSeq {
			out = append(out, rec)
		}
		offset = nextOff
	}
	return out, nil
}

// ============================================================================
// 2. RFC 9162-Style SHA-256 Merkle Segment Sealing & Cross-Segment Audit Chain
// ============================================================================

// MerkleInclusionProof proves a specific Record belongs to a SegmentMerkleSeal.
type MerkleInclusionProof struct {
	LeafIndex int        `json:"leaf_index"`
	TreeSize  int        `json:"tree_size"`
	AuditPath [][32]byte `json:"audit_path"`
}

// SegmentMerkleSeal cryptographically seals all records in a segment and chains
// segments sequentially via PrevChainHash -> ChainHash.
type SegmentMerkleSeal struct {
	SegmentID     uint64   `json:"segment_id"`
	FirstSeq      uint64   `json:"first_seq"`
	LastSeq       uint64   `json:"last_seq"`
	RecordCount   int      `json:"record_count"`
	MerkleRoot    [32]byte `json:"merkle_root"`
	PrevChainHash [32]byte `json:"prev_chain_hash"`
	ChainHash     [32]byte `json:"chain_hash"`

	leaves [][32]byte
}

// MerkleRootHex returns the hex-encoded 32-byte Merkle root.
func (s SegmentMerkleSeal) MerkleRootHex() string {
	return hex.EncodeToString(s.MerkleRoot[:])
}

// ChainHashHex returns the hex-encoded 32-byte cumulative segment chain hash.
func (s SegmentMerkleSeal) ChainHashHex() string {
	return hex.EncodeToString(s.ChainHash[:])
}

func computeRecordMerkleLeaf(rec Record) [32]byte {
	payloadDigest := sha256.Sum256(rec.Payload)
	keyDigest := sha256.Sum256(rec.Key)
	h := sha256.New()
	_, _ = h.Write([]byte{0x00}) // RFC 9162 leaf domain separator
	var meta [12]byte
	binary.BigEndian.PutUint64(meta[0:8], rec.Seq)
	binary.BigEndian.PutUint32(meta[8:12], rec.CRC)
	_, _ = h.Write(meta[:])
	_, _ = h.Write([]byte(rec.Kind))
	_, _ = h.Write([]byte{0x00})
	_, _ = h.Write(keyDigest[:])
	_, _ = h.Write(payloadDigest[:])
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func hashMerkleInternal(left, right [32]byte) [32]byte {
	var buf [65]byte
	buf[0] = 0x01 // RFC 9162 interior node domain separator
	copy(buf[1:33], left[:])
	copy(buf[33:65], right[:])
	return sha256.Sum256(buf[:])
}

func computeRFC9162Root(leaves [][32]byte) [32]byte {
	n := len(leaves)
	if n == 0 {
		return sha256.Sum256([]byte("rawgo.journal.merkle.empty.v1"))
	}
	if n == 1 {
		return leaves[0]
	}
	// Largest power of two strictly less than n (RFC 9162 §2.1.1)
	k := 1
	for (k << 1) < n {
		k <<= 1
	}
	left := computeRFC9162Root(leaves[:k])
	right := computeRFC9162Root(leaves[k:])
	return hashMerkleInternal(left, right)
}

func computeRFC9162AuditPath(leaves [][32]byte, idx int) [][32]byte {
	n := len(leaves)
	if n <= 1 {
		return nil
	}
	k := 1
	for (k << 1) < n {
		k <<= 1
	}
	if idx < k {
		sub := computeRFC9162AuditPath(leaves[:k], idx)
		sibling := computeRFC9162Root(leaves[k:])
		return append(sub, sibling)
	}
	sub := computeRFC9162AuditPath(leaves[k:], idx-k)
	sibling := computeRFC9162Root(leaves[:k])
	return append(sub, sibling)
}

func computeSegmentChainHash(segID, firstSeq, lastSeq uint64, recCount int, merkleRoot, prevChain [32]byte) [32]byte {
	h := sha256.New()
	_, _ = h.Write([]byte("rawgo.journal.chain.v1:"))
	var nums [32]byte
	binary.BigEndian.PutUint64(nums[0:8], segID)
	binary.BigEndian.PutUint64(nums[8:16], firstSeq)
	binary.BigEndian.PutUint64(nums[16:24], lastSeq)
	binary.BigEndian.PutUint64(nums[24:32], uint64(recCount))
	_, _ = h.Write(nums[:])
	_, _ = h.Write(prevChain[:])
	_, _ = h.Write(merkleRoot[:])
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// SealSegmentMerkle computes an RFC 9162 domain-separated SHA-256 Merkle seal over records
// and chains it onto prevChainHash.
func SealSegmentMerkle(segmentID uint64, records []Record, prevChainHash [32]byte) SegmentMerkleSeal {
	leaves := make([][32]byte, len(records))
	var firstSeq, lastSeq uint64
	for i, r := range records {
		if i == 0 {
			firstSeq = r.Seq
		}
		lastSeq = r.Seq
		leaves[i] = computeRecordMerkleLeaf(r)
	}
	root := computeRFC9162Root(leaves)
	chain := computeSegmentChainHash(segmentID, firstSeq, lastSeq, len(records), root, prevChainHash)
	return SegmentMerkleSeal{
		SegmentID:     segmentID,
		FirstSeq:      firstSeq,
		LastSeq:       lastSeq,
		RecordCount:   len(records),
		MerkleRoot:    root,
		PrevChainHash: prevChainHash,
		ChainHash:     chain,
		leaves:        leaves,
	}
}

// InclusionProof builds a logarithmic O(log N) Merkle inclusion proof for record index leafIdx.
func (s SegmentMerkleSeal) InclusionProof(leafIdx int) (MerkleInclusionProof, error) {
	if leafIdx < 0 || leafIdx >= len(s.leaves) {
		return MerkleInclusionProof{}, fmt.Errorf("%w: leaf index %d out of bounds [0, %d)", ErrMerkleVerificationFailed, leafIdx, len(s.leaves))
	}
	return MerkleInclusionProof{
		LeafIndex: leafIdx,
		TreeSize:  len(s.leaves),
		AuditPath: computeRFC9162AuditPath(s.leaves, leafIdx),
	}, nil
}

// VerifyRecordInclusionProof cryptographically verifies that rec belongs to expectedRoot at proof.LeafIndex.
func VerifyRecordInclusionProof(rec Record, proof MerkleInclusionProof, expectedRoot [32]byte) error {
	if proof.TreeSize <= 0 || proof.LeafIndex < 0 || proof.LeafIndex >= proof.TreeSize {
		return fmt.Errorf("%w: invalid proof bounds", ErrMerkleVerificationFailed)
	}
	root, ok := reconstructRFC9162Root(computeRecordMerkleLeaf(rec), proof.LeafIndex, proof.TreeSize, proof.AuditPath)
	if !ok || root != expectedRoot {
		return fmt.Errorf("%w: inclusion proof root mismatch", ErrMerkleVerificationFailed)
	}
	return nil
}

func reconstructRFC9162Root(leaf [32]byte, idx, n int, path [][32]byte) ([32]byte, bool) {
	if n == 1 {
		return leaf, len(path) == 0 && idx == 0
	}
	if len(path) == 0 {
		return [32]byte{}, false
	}
	k := 1
	for (k << 1) < n {
		k <<= 1
	}
	last := path[len(path)-1]
	rest := path[:len(path)-1]
	if idx < k {
		left, ok := reconstructRFC9162Root(leaf, idx, k, rest)
		if !ok {
			return [32]byte{}, false
		}
		return hashMerkleInternal(left, last), true
	}
	right, ok := reconstructRFC9162Root(leaf, idx-k, n-k, rest)
	if !ok {
		return [32]byte{}, false
	}
	return hashMerkleInternal(last, right), true
}

// VerifySegmentMerkleChain verifies sequential ChainHash linkage and monotonically
// non-overlapping sequence intervals across sealed segments.
func VerifySegmentMerkleChain(seals []SegmentMerkleSeal) error {
	var prev [32]byte
	var prevLastSeq uint64
	for i, s := range seals {
		if s.PrevChainHash != prev {
			return fmt.Errorf("%w: segment %d prev_chain_hash mismatch", ErrMerkleVerificationFailed, s.SegmentID)
		}
		expectedChain := computeSegmentChainHash(s.SegmentID, s.FirstSeq, s.LastSeq, s.RecordCount, s.MerkleRoot, s.PrevChainHash)
		if s.ChainHash != expectedChain {
			return fmt.Errorf("%w: segment %d chain_hash tampered", ErrMerkleVerificationFailed, s.SegmentID)
		}
		if i > 0 && s.RecordCount > 0 && prevLastSeq > 0 && s.FirstSeq <= prevLastSeq {
			return fmt.Errorf("%w: non-monotonic segment sequence %d <= %d", ErrMerkleVerificationFailed, s.FirstSeq, prevLastSeq)
		}
		if s.RecordCount > 0 {
			prevLastSeq = s.LastSeq
		}
		prev = s.ChainHash
	}
	return nil
}

// ============================================================================
// 3. Key-Compacting Log Cleaner (CompactKeyedRecords)
// ============================================================================

// CompactionOptions configures log-structured key compaction across journal records.
type CompactionOptions struct {
	// TombstoneHeader specifies the record Header key marking a logical delete (defaults to "_tombstone" == "true", or empty Payload when DropEmptyPayloadAsTombstone is true).
	TombstoneHeader string
	// DropEmptyPayloadAsTombstone treats keyed records with len(Payload) == 0 as tombstones.
	DropEmptyPayloadAsTombstone bool
	// TombstoneRetentionHorizonSeq retains tombstones whose Seq >= TombstoneRetentionHorizonSeq
	// so downstream replicas catching up past that watermark still observe deletions.
	TombstoneRetentionHorizonSeq uint64
	// PreserveUnkeyed retains records with len(Key) == 0 verbatim (defaults to true).
	PreserveUnkeyed bool
}

// CompactionStats summarizes space and record reclamation from CompactKeyedRecords.
type CompactionStats struct {
	InputRecords      int `json:"input_records"`
	OutputRecords     int `json:"output_records"`
	SupersededDropped int `json:"superseded_dropped"`
	TombstonesPurged  int `json:"tombstones_purged"`
}

func isTombstoneRecord(r Record, opts CompactionOptions) bool {
	hdrKey := opts.TombstoneHeader
	if hdrKey == "" {
		hdrKey = "_tombstone"
	}
	if len(r.Headers) > 0 && r.Headers[hdrKey] == "true" {
		return true
	}
	if opts.DropEmptyPayloadAsTombstone && len(r.Key) > 0 && len(r.Payload) == 0 {
		return true
	}
	return false
}

// CompactKeyedRecords performs deterministic Kafka-style log compaction over records:
// for every distinct non-empty Record.Key, only the record with the highest Seq is kept
// (and tombstones older than TombstoneRetentionHorizonSeq are purged), preserving strict
// ascending Seq order across surviving records.
func CompactKeyedRecords(records []Record, opts CompactionOptions) ([]Record, CompactionStats) {
	stats := CompactionStats{InputRecords: len(records)}
	if len(records) == 0 {
		return nil, stats
	}

	latestIdxByKey := make(map[string]int, len(records))
	for i, r := range records {
		if len(r.Key) == 0 {
			continue
		}
		k := string(r.Key)
		if prevIdx, exists := latestIdxByKey[k]; !exists || r.Seq >= records[prevIdx].Seq {
			latestIdxByKey[k] = i
		}
	}

	out := make([]Record, 0, len(latestIdxByKey)+8)
	for i, r := range records {
		if len(r.Key) == 0 {
			if opts.PreserveUnkeyed {
				out = append(out, r.Clone())
			} else {
				stats.SupersededDropped++
			}
			continue
		}
		if latestIdxByKey[string(r.Key)] != i {
			stats.SupersededDropped++
			continue
		}
		if isTombstoneRecord(r, opts) && r.Seq < opts.TombstoneRetentionHorizonSeq {
			stats.TombstonesPurged++
			continue
		}
		if !bytes.Equal(r.Key, r.Key) {
			continue
		}
		out = append(out, r.Clone())
	}
	stats.OutputRecords = len(out)
	return out, stats
}
