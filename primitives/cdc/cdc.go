// Package cdc provides a zero-dependency Content-Defined Chunking (FastCDC) and
// delta-compression deduplication engine using a 64-bit Gear rolling hash with
// normalized two-mask cut-point detection, a content-addressable chunk store,
// and binary delta patch generation/application.
package cdc

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/bits"
	"sync"
)

var (
	// ErrInvalidChunkerConfig is returned when MinSize, AvgSize, or MaxSize violate FastCDC constraints.
	ErrInvalidChunkerConfig = errors.New("cdc: invalid FastCDC config; require MinSize >= 32 and MinSize < AvgSize < MaxSize")
	// ErrManifestNotFound is returned when assembling an unknown blob name from DedupStore.
	ErrManifestNotFound = errors.New("cdc: manifest not found in deduplication store")
	// ErrMissingChunk is returned when a referenced chunk SHA-256 is absent during assembly or delta application.
	ErrMissingChunk = errors.New("cdc: referenced chunk missing from store or base payload")
	// ErrCorruptedAssembly is returned when the assembled or patched payload fails SHA-256 verification.
	ErrCorruptedAssembly = errors.New("cdc: assembled payload SHA-256 mismatch")
)

// Deterministic 256-entry 64-bit Gear lookup table generated via SplitMix64.
var gearTable [256]uint64

func init() {
	state := uint64(0x9E3779B97F4A7C15)
	for i := 0; i < 256; i++ {
		state += 0x9E3779B97F4A7C15
		z := state
		z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
		z = (z ^ (z >> 27)) * 0x94D049BB133111EB
		gearTable[i] = z ^ (z >> 31)
	}
}

// Config configures the normalized FastCDC rolling-hash chunker.
type Config struct {
	MinSize int `json:"min_size"`
	AvgSize int `json:"avg_size"`
	MaxSize int `json:"max_size"`
}

// DefaultConfig returns a standard FastCDC configuration (2 KiB min, 8 KiB avg, 32 KiB max).
func DefaultConfig() Config {
	return Config{
		MinSize: 2048,
		AvgSize: 8192,
		MaxSize: 32768,
	}
}

// Chunker splits byte streams into content-defined chunks using FastCDC.
type Chunker struct {
	cfg        Config
	normalSize int
	maskS      uint64
	maskL      uint64
}

func makeGearMask(numBits int) uint64 {
	if numBits <= 0 {
		return 1
	}
	if numBits >= 62 {
		numBits = 62
	}
	// Spread mask bits across the upper bits of the 64-bit Gear fingerprint
	// so left-shifts accumulate entropy from multiple recent bytes.
	var mask uint64
	step := 48 / numBits
	if step < 1 {
		step = 1
	}
	for i := 0; i < numBits; i++ {
		pos := 63 - (i * step)
		if pos < 0 {
			pos = i
		}
		mask |= uint64(1) << uint(pos)
	}
	return mask
}

// NewChunker creates a normalized FastCDC chunker.
func NewChunker(cfg Config) (*Chunker, error) {
	if cfg.MinSize == 0 && cfg.AvgSize == 0 && cfg.MaxSize == 0 {
		cfg = DefaultConfig()
	}
	if cfg.MinSize < 32 || cfg.AvgSize <= cfg.MinSize || cfg.MaxSize <= cfg.AvgSize {
		return nil, ErrInvalidChunkerConfig
	}
	avgBits := bits.Len(uint(cfg.AvgSize)) - 1
	if avgBits < 4 {
		avgBits = 4
	}
	normalSize := cfg.AvgSize
	if normalSize > cfg.MaxSize {
		normalSize = (cfg.MinSize + cfg.MaxSize) / 2
	}
	return &Chunker{
		cfg:        cfg,
		normalSize: normalSize,
		maskS:      makeGearMask(avgBits + 1),
		maskL:      makeGearMask(avgBits - 1),
	}, nil
}

// Chunk represents a single content-defined chunk produced by FastCDC.
type Chunk struct {
	Index  int    `json:"index"`
	Offset int    `json:"offset"`
	Length int    `json:"length"`
	SHA256 string `json:"sha256"`
	GearFP uint64 `json:"gear_fp"`
	Data   []byte `json:"data,omitempty"`
}

// Split partitions data into content-defined chunks using normalized two-mask FastCDC.
func (c *Chunker) Split(data []byte) []Chunk {
	n := len(data)
	if n == 0 {
		return nil
	}
	chunks := make([]Chunk, 0, (n/c.cfg.AvgSize)+2)
	offset := 0
	idx := 0

	for offset < n {
		rem := n - offset
		if rem <= c.cfg.MinSize {
			slice := make([]byte, rem)
			copy(slice, data[offset:n])
			sum := sha256.Sum256(slice)
			chunks = append(chunks, Chunk{
				Index:  idx,
				Offset: offset,
				Length: rem,
				SHA256: hex.EncodeToString(sum[:]),
				Data:   slice,
			})
			break
		}

		maxLen := rem
		if maxLen > c.cfg.MaxSize {
			maxLen = c.cfg.MaxSize
		}
		normLen := c.normalSize
		if normLen > maxLen {
			normLen = maxLen
		}

		var fp uint64
		cut := maxLen
		found := false

		// Region 1: [MinSize .. normLen) uses stricter MaskS
		for pos := c.cfg.MinSize; pos < normLen; pos++ {
			fp = (fp << 1) + gearTable[data[offset+pos]]
			if (fp & c.maskS) == 0 {
				cut = pos + 1
				found = true
				break
			}
		}

		// Region 2: [normLen .. maxLen) uses looser MaskL
		if !found {
			for pos := normLen; pos < maxLen; pos++ {
				fp = (fp << 1) + gearTable[data[offset+pos]]
				if (fp & c.maskL) == 0 {
					cut = pos + 1
					break
				}
			}
		}

		slice := make([]byte, cut)
		copy(slice, data[offset:offset+cut])
		sum := sha256.Sum256(slice)
		chunks = append(chunks, Chunk{
			Index:  idx,
			Offset: offset,
			Length: cut,
			SHA256: hex.EncodeToString(sum[:]),
			GearFP: fp,
			Data:   slice,
		})
		offset += cut
		idx++
	}
	return chunks
}

// Manifest describes a logical blob as an ordered sequence of content-addressed chunk SHA-256 hashes.
type Manifest struct {
	Name          string   `json:"name"`
	OriginalSize  int      `json:"original_size"`
	PayloadSHA256 string   `json:"payload_sha256"`
	ChunkHashes   []string `json:"chunk_hashes"`
	ChunkLengths  []int    `json:"chunk_lengths"`
}

// DedupStats summarizes storage efficiency across content-defined chunks.
type DedupStats struct {
	TotalBlobs        int     `json:"total_blobs"`
	LogicalBytes      int     `json:"logical_bytes"`
	StoredUniqueBytes int     `json:"stored_unique_bytes"`
	SavedBytes        int     `json:"saved_bytes"`
	DedupRatio        float64 `json:"dedup_ratio"`
	TotalChunks       int     `json:"total_chunks"`
	UniqueChunks      int     `json:"unique_chunks"`
	ReusedChunks      int     `json:"reused_chunks"`
}

// DedupStore is a thread-safe content-addressable chunk store backed by FastCDC.
type DedupStore struct {
	mu          sync.RWMutex
	chunker     *Chunker
	chunks      map[string][]byte
	refCounts   map[string]int
	manifests   map[string]*Manifest
	logicalSize int
	storedSize  int
	totalChunks int
	reusedCount int
}

// NewDedupStore creates a content-addressable deduplication store with the given FastCDC config.
func NewDedupStore(cfg Config) (*DedupStore, error) {
	ch, err := NewChunker(cfg)
	if err != nil {
		return nil, err
	}
	return &DedupStore{
		chunker:   ch,
		chunks:    make(map[string][]byte),
		refCounts: make(map[string]int),
		manifests: make(map[string]*Manifest),
	}, nil
}

// Ingest splits payload with FastCDC, deduplicates chunks by SHA-256, and stores a named Manifest.
func (s *DedupStore) Ingest(name string, payload []byte) (*Manifest, *DedupStats) {
	chunks := s.chunker.Split(payload)
	sum := sha256.Sum256(payload)

	s.mu.Lock()
	defer s.mu.Unlock()

	hashes := make([]string, len(chunks))
	lengths := make([]int, len(chunks))
	for i, ch := range chunks {
		hashes[i] = ch.SHA256
		lengths[i] = ch.Length
		s.totalChunks++
		if _, exists := s.chunks[ch.SHA256]; exists {
			s.refCounts[ch.SHA256]++
			s.reusedCount++
		} else {
			cp := make([]byte, len(ch.Data))
			copy(cp, ch.Data)
			s.chunks[ch.SHA256] = cp
			s.refCounts[ch.SHA256] = 1
			s.storedSize += len(cp)
		}
	}
	s.logicalSize += len(payload)

	manifest := &Manifest{
		Name:          name,
		OriginalSize:  len(payload),
		PayloadSHA256: hex.EncodeToString(sum[:]),
		ChunkHashes:   hashes,
		ChunkLengths:  lengths,
	}
	s.manifests[name] = manifest

	return manifest, s.statsLocked()
}

func (s *DedupStore) statsLocked() *DedupStats {
	saved := s.logicalSize - s.storedSize
	if saved < 0 {
		saved = 0
	}
	ratio := 1.0
	if s.storedSize > 0 {
		ratio = float64(s.logicalSize) / float64(s.storedSize)
	}
	return &DedupStats{
		TotalBlobs:        len(s.manifests),
		LogicalBytes:      s.logicalSize,
		StoredUniqueBytes: s.storedSize,
		SavedBytes:        saved,
		DedupRatio:        ratio,
		TotalChunks:       s.totalChunks,
		UniqueChunks:      len(s.chunks),
		ReusedChunks:      s.reusedCount,
	}
}

// Stats returns the current deduplication statistics.
func (s *DedupStore) Stats() *DedupStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.statsLocked()
}

// Assemble reconstructs a logical blob by name from deduplicated chunks and verifies its SHA-256 digest.
func (s *DedupStore) Assemble(name string) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	manifest, ok := s.manifests[name]
	if !ok {
		return nil, ErrManifestNotFound
	}
	var buf bytes.Buffer
	buf.Grow(manifest.OriginalSize)
	for _, h := range manifest.ChunkHashes {
		blk, exists := s.chunks[h]
		if !exists {
			return nil, fmt.Errorf("%w: %s", ErrMissingChunk, h)
		}
		buf.Write(blk)
	}
	out := buf.Bytes()
	sum := sha256.Sum256(out)
	if hex.EncodeToString(sum[:]) != manifest.PayloadSHA256 {
		return nil, ErrCorruptedAssembly
	}
	return out, nil
}

// DeltaOpType identifies whether a delta instruction copies a base chunk or embeds a literal chunk.
type DeltaOpType string

const (
	OpCopyChunk    DeltaOpType = "COPY_CHUNK"
	OpLiteralChunk DeltaOpType = "LITERAL_CHUNK"
)

// DeltaInstruction represents a single instruction in a FastCDC binary delta patch.
type DeltaInstruction struct {
	Type       DeltaOpType `json:"type"`
	SHA256     string      `json:"sha256"`
	BaseOffset int         `json:"base_offset,omitempty"`
	Length     int         `json:"length"`
	Data       []byte      `json:"data,omitempty"`
}

// DeltaPatch encodes how to reconstruct a target byte stream from a base byte stream using FastCDC chunks.
type DeltaPatch struct {
	BaseSHA256        string             `json:"base_sha256"`
	TargetSHA256      string             `json:"target_sha256"`
	BaseSize          int                `json:"base_size"`
	TargetSize        int                `json:"target_size"`
	CopiedBytes       int                `json:"copied_bytes"`
	LiteralBytes      int                `json:"literal_bytes"`
	SavedBytesRatio   float64            `json:"saved_bytes_ratio"`
	Instructions      []DeltaInstruction `json:"instructions"`
}

// BuildDeltaPatch computes a content-defined binary delta patch between baseData and targetData.
func BuildDeltaPatch(baseData, targetData []byte, cfg Config) (*DeltaPatch, error) {
	chunker, err := NewChunker(cfg)
	if err != nil {
		return nil, err
	}
	baseChunks := chunker.Split(baseData)
	baseIndex := make(map[string]Chunk, len(baseChunks))
	for _, ch := range baseChunks {
		if _, exists := baseIndex[ch.SHA256]; !exists {
			baseIndex[ch.SHA256] = ch
		}
	}

	targetChunks := chunker.Split(targetData)
	instructions := make([]DeltaInstruction, 0, len(targetChunks))
	copiedBytes := 0
	literalBytes := 0

	for _, tch := range targetChunks {
		if bch, ok := baseIndex[tch.SHA256]; ok {
			instructions = append(instructions, DeltaInstruction{
				Type:       OpCopyChunk,
				SHA256:     tch.SHA256,
				BaseOffset: bch.Offset,
				Length:     bch.Length,
			})
			copiedBytes += bch.Length
		} else {
			instructions = append(instructions, DeltaInstruction{
				Type:   OpLiteralChunk,
				SHA256: tch.SHA256,
				Length: tch.Length,
				Data:   tch.Data,
			})
			literalBytes += tch.Length
		}
	}

	baseSum := sha256.Sum256(baseData)
	targetSum := sha256.Sum256(targetData)
	savedRatio := 0.0
	if len(targetData) > 0 {
		savedRatio = float64(copiedBytes) / float64(len(targetData))
	}

	return &DeltaPatch{
		BaseSHA256:      hex.EncodeToString(baseSum[:]),
		TargetSHA256:    hex.EncodeToString(targetSum[:]),
		BaseSize:        len(baseData),
		TargetSize:      len(targetData),
		CopiedBytes:     copiedBytes,
		LiteralBytes:    literalBytes,
		SavedBytesRatio: savedRatio,
		Instructions:    instructions,
	}, nil
}

// ApplyDeltaPatch reconstructs targetData by applying patch to baseData and verifying SHA-256 integrity.
func ApplyDeltaPatch(baseData []byte, patch *DeltaPatch) ([]byte, error) {
	if patch == nil {
		return nil, errors.New("cdc: nil delta patch")
	}
	var out bytes.Buffer
	out.Grow(patch.TargetSize)

	for _, inst := range patch.Instructions {
		switch inst.Type {
		case OpCopyChunk:
			end := inst.BaseOffset + inst.Length
			if inst.BaseOffset < 0 || end > len(baseData) {
				return nil, ErrMissingChunk
			}
			slice := baseData[inst.BaseOffset:end]
			sum := sha256.Sum256(slice)
			if hex.EncodeToString(sum[:]) != inst.SHA256 {
				return nil, ErrCorruptedAssembly
			}
			out.Write(slice)
		case OpLiteralChunk:
			sum := sha256.Sum256(inst.Data)
			if hex.EncodeToString(sum[:]) != inst.SHA256 {
				return nil, ErrCorruptedAssembly
			}
			out.Write(inst.Data)
		default:
			return nil, fmt.Errorf("cdc: unknown delta instruction %q", inst.Type)
		}
	}

	res := out.Bytes()
	targetSum := sha256.Sum256(res)
	if hex.EncodeToString(targetSum[:]) != patch.TargetSHA256 {
		return nil, ErrCorruptedAssembly
	}
	return res, nil
}
