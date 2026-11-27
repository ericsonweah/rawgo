package assets

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math/bits"
	"sync"
)

var assetGearTable [256]uint64

func init() {
	state := uint64(0x9E3779B97F4A7C15)
	for i := 0; i < 256; i++ {
		state += 0x9E3779B97F4A7C15
		z := state
		z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
		z = (z ^ (z >> 27)) * 0x94D049BB133111EB
		assetGearTable[i] = z ^ (z >> 31)
	}
}

func assetGearMask(numBits int) uint64 {
	if numBits <= 0 {
		return 1
	}
	if numBits >= 62 {
		numBits = 62
	}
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

// AssetCDCManifest records the FastCDC content-defined chunks for a fingerprinted asset bundle.
type AssetCDCManifest struct {
	LogicalPath   string   `json:"logical_path"`
	OriginalSize  int      `json:"original_size"`
	PayloadSHA256 string   `json:"payload_sha256"`
	ChunkHashes   []string `json:"chunk_hashes"`
	ReusedChunks  int      `json:"reused_chunks"`
}

// AssetCDCStore deduplicates versioned static asset bundles using FastCDC Gear rolling hashes.
type AssetCDCStore struct {
	mu          sync.RWMutex
	minSize     int
	avgSize     int
	maxSize     int
	maskS       uint64
	maskL       uint64
	chunks      map[string][]byte
	manifests   map[string]*AssetCDCManifest
	logicalSize int
	storedSize  int
}

// NewAssetCDCStore initializes a FastCDC deduplicating store for static asset bundles.
func NewAssetCDCStore(minSize, avgSize, maxSize int) (*AssetCDCStore, error) {
	if minSize < 32 || avgSize <= minSize || maxSize <= avgSize {
		return nil, errors.New("assets/cdc: invalid FastCDC chunk size bounds")
	}
	avgBits := bits.Len(uint(avgSize)) - 1
	if avgBits < 4 {
		avgBits = 4
	}
	return &AssetCDCStore{
		minSize:   minSize,
		avgSize:   avgSize,
		maxSize:   maxSize,
		maskS:     assetGearMask(avgBits + 1),
		maskL:     assetGearMask(avgBits - 1),
		chunks:    make(map[string][]byte),
		manifests: make(map[string]*AssetCDCManifest),
	}, nil
}

// PutBundle splits an asset bundle with FastCDC and stores unique chunks by SHA-256.
func (s *AssetCDCStore) PutBundle(logicalPath string, data []byte) *AssetCDCManifest {
	s.mu.Lock()
	defer s.mu.Unlock()

	n := len(data)
	offset := 0
	var hashes []string
	reused := 0

	for offset < n {
		rem := n - offset
		cut := rem
		if rem > s.minSize {
			maxLen := rem
			if maxLen > s.maxSize {
				maxLen = s.maxSize
			}
			normLen := s.avgSize
			if normLen > maxLen {
				normLen = maxLen
			}
			var fp uint64
			found := false
			cut = maxLen
			for pos := s.minSize; pos < normLen; pos++ {
				fp = (fp << 1) + assetGearTable[data[offset+pos]]
				if (fp & s.maskS) == 0 {
					cut = pos + 1
					found = true
					break
				}
			}
			if !found {
				for pos := normLen; pos < maxLen; pos++ {
					fp = (fp << 1) + assetGearTable[data[offset+pos]]
					if (fp & s.maskL) == 0 {
						cut = pos + 1
						break
					}
				}
			}
		}

		slice := data[offset : offset+cut]
		sum := sha256.Sum256(slice)
		hHex := hex.EncodeToString(sum[:])
		hashes = append(hashes, hHex)
		if _, exists := s.chunks[hHex]; exists {
			reused++
		} else {
			cp := make([]byte, len(slice))
			copy(cp, slice)
			s.chunks[hHex] = cp
			s.storedSize += len(cp)
		}
		offset += cut
	}

	s.logicalSize += n
	fullSum := sha256.Sum256(data)
	m := &AssetCDCManifest{
		LogicalPath:   logicalPath,
		OriginalSize:  n,
		PayloadSHA256: hex.EncodeToString(fullSum[:]),
		ChunkHashes:   hashes,
		ReusedChunks:  reused,
	}
	s.manifests[logicalPath] = m
	return m
}

// GetBundle reassembles a deduplicated asset bundle and verifies its SHA-256 checksum.
func (s *AssetCDCStore) GetBundle(logicalPath string) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	m, ok := s.manifests[logicalPath]
	if !ok {
		return nil, errors.New("assets/cdc: bundle manifest not found")
	}
	var out bytes.Buffer
	out.Grow(m.OriginalSize)
	for _, h := range m.ChunkHashes {
		blk, exists := s.chunks[h]
		if !exists {
			return nil, errors.New("assets/cdc: missing chunk")
		}
		out.Write(blk)
	}
	res := out.Bytes()
	sum := sha256.Sum256(res)
	if hex.EncodeToString(sum[:]) != m.PayloadSHA256 {
		return nil, errors.New("assets/cdc: bundle SHA-256 mismatch")
	}
	return res, nil
}
