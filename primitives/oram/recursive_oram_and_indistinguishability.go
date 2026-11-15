package oram

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sync"
)

// Version identifies the primitives/oram release version.
const Version = "v0.2.0"

var (
	ErrInvalidORAMKey             = errors.New("oram: master key must be 32 bytes for AES-256-GCM (or nil for random key)")
	ErrInvalidORAMConfig          = errors.New("oram: numBlocks must be positive")
	ErrBucketAuthenticationFailed = errors.New("oram: server bucket AES-256-GCM authentication failed")
	ErrInvalidServerCoordinates   = errors.New("oram: server level or node index out of range")
)

const (
	gcmNonceSize       = 12
	gcmTagSize         = 16
	uninitializedCoord = uint32(0xFFFFFFFF)
)

// ServerPathObservation records what an untrusted storage server observes during one single-level path access.
type ServerPathObservation struct {
	Level          int        `json:"level"`
	Leaf           int        `json:"leaf"`
	PathNodes      []int      `json:"path_nodes"`
	EvictionNonces [][12]byte `json:"eviction_nonces"`
}

// RecursiveAccessTrace summarizes the per-level oblivious paths traversed during a RecursivePathORAM operation.
type RecursiveAccessTrace struct {
	BlockID     int                     `json:"block_id"`
	LevelLeaves []int                   `json:"level_leaves"`
	LevelTraces []ServerPathObservation `json:"level_traces"`
}

// RecursiveORAMStats exposes operational and cryptographic telemetry for RecursivePathORAM.
type RecursiveORAMStats struct {
	RecursionDepth         int    `json:"recursion_depth"`
	ClientPositionMapBytes int    `json:"client_position_map_bytes"`
	StashHighWatermark     int    `json:"stash_high_watermark"`
	TotalBucketEvictions   uint64 `json:"total_bucket_evictions"`
	CurrentStashBlocks     int    `json:"current_stash_blocks"`
}

type encryptedORAMLevel struct {
	levelIdx  int
	heightL   int
	numLeaves int
	numNodes  int
	bucketZ   int
	blockSize int
	maxBlocks int
	aead      cipher.AEAD
	// Untrusted server storage: 1-indexed binary heap of raw AES-256-GCM ciphertexts (nonce || ct || tag).
	serverBuckets [][]byte
	// Trusted client-side stash for this level.
	stash map[int]oramBlock
}

// RecursivePathORAM implements Stefanov et al.'s multi-level recursive Path ORAM with O(1) client root
// position map and authenticated AES-256-GCM server bucket encryption using fresh per-eviction nonces.
type RecursivePathORAM struct {
	mu                     sync.Mutex
	numBlocks              int
	dataBlockSize          int
	bucketZ                int
	posMapRadix            int
	maxClientEntries       int
	rootPosMap             []uint32 // tiny O(1) client-held position map indexing levels[0]
	levels                 []*encryptedORAMLevel
	stashHighWatermark     int
	totalBucketEvictions   uint64
	serverTranscript       []ServerPathObservation
	recordServerTranscript bool
}

func treeHeightForBlocks(maxBlocks int) int {
	targetLeaves := (maxBlocks + 1) / 2
	if targetLeaves < 2 {
		targetLeaves = 2
	}
	h := 1
	for (1 << uint(h)) < targetLeaves {
		h++
	}
	return h
}

func cryptoRandomLeaf(numLeaves int) uint32 {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return binary.BigEndian.Uint32(b[:]) & uint32(numLeaves-1)
}

func bucketAAD(levelIdx, nodeIdx int) [8]byte {
	var aad [8]byte
	binary.BigEndian.PutUint32(aad[0:4], uint32(levelIdx))
	binary.BigEndian.PutUint32(aad[4:8], uint32(nodeIdx))
	return aad
}

func (lvl *encryptedORAMLevel) nodeAtLevel(leaf, depth int) int {
	node := 1
	for d := 0; d < depth; d++ {
		bit := (leaf >> uint(lvl.heightL-1-d)) & 1
		node = (node << 1) | bit
	}
	return node
}

func (lvl *encryptedORAMLevel) serializeAndEncryptBucket(nodeIdx int, slots []oramBlock) ([]byte, [12]byte, error) {
	slotBytes := 8 + lvl.blockSize
	pt := make([]byte, lvl.bucketZ*slotBytes)
	for s := 0; s < lvl.bucketZ; s++ {
		off := s * slotBytes
		if s < len(slots) {
			binary.BigEndian.PutUint32(pt[off:off+4], uint32(int32(slots[s].id)))
			binary.BigEndian.PutUint32(pt[off+4:off+8], uint32(int32(slots[s].leaf)))
			copy(pt[off+8:off+slotBytes], slots[s].data)
		} else {
			binary.BigEndian.PutUint32(pt[off:off+4], uint32(0xFFFFFFFF)) // id = -1 (dummy)
			binary.BigEndian.PutUint32(pt[off+4:off+8], uint32(0xFFFFFFFF))
		}
	}

	var nonce [gcmNonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, nonce, err
	}
	aad := bucketAAD(lvl.levelIdx, nodeIdx)
	ct := make([]byte, gcmNonceSize, gcmNonceSize+len(pt)+gcmTagSize)
	copy(ct[:gcmNonceSize], nonce[:])
	ct = lvl.aead.Seal(ct, nonce[:], pt, aad[:])
	return ct, nonce, nil
}

func (lvl *encryptedORAMLevel) decryptAndDeserializeBucket(nodeIdx int, raw []byte) ([]oramBlock, error) {
	slotBytes := 8 + lvl.blockSize
	expectedLen := gcmNonceSize + lvl.bucketZ*slotBytes + gcmTagSize
	if len(raw) != expectedLen {
		return nil, ErrBucketAuthenticationFailed
	}
	nonce := raw[:gcmNonceSize]
	aad := bucketAAD(lvl.levelIdx, nodeIdx)
	pt, err := lvl.aead.Open(nil, nonce, raw[gcmNonceSize:], aad[:])
	if err != nil {
		return nil, ErrBucketAuthenticationFailed
	}

	slots := make([]oramBlock, lvl.bucketZ)
	for s := 0; s < lvl.bucketZ; s++ {
		off := s * slotBytes
		id := int(int32(binary.BigEndian.Uint32(pt[off : off+4])))
		leaf := int(int32(binary.BigEndian.Uint32(pt[off+4 : off+8])))
		data := make([]byte, lvl.blockSize)
		copy(data, pt[off+8:off+slotBytes])
		slots[s] = oramBlock{id: id, leaf: leaf, data: data}
	}
	return slots, nil
}

// NewRecursivePathORAM constructs a multi-level recursive Path ORAM hierarchy whose position maps are
// recursively stored inside smaller AES-256-GCM encrypted Path ORAM trees down to an O(1) client root map.
func NewRecursivePathORAM(numBlocks, blockSize, bucketZ, posMapRadix, maxClientEntries int, masterKey []byte) (*RecursivePathORAM, error) {
	if numBlocks <= 0 {
		return nil, ErrInvalidORAMConfig
	}
	if blockSize <= 0 {
		blockSize = 32
	}
	if bucketZ < DefaultBucketSizeZ {
		bucketZ = DefaultBucketSizeZ
	}
	if posMapRadix < 2 {
		posMapRadix = 4
	}
	if maxClientEntries <= 0 {
		maxClientEntries = 8
	}

	var rootKey [32]byte
	switch len(masterKey) {
	case 0:
		if _, err := rand.Read(rootKey[:]); err != nil {
			return nil, err
		}
	case 32:
		copy(rootKey[:], masterKey)
	default:
		return nil, ErrInvalidORAMKey
	}

	// Compute level block counts from data level down until levels[0].maxBlocks <= maxClientEntries.
	revSizes := []int{numBlocks}
	for revSizes[len(revSizes)-1] > maxClientEntries {
		cur := revSizes[len(revSizes)-1]
		next := (cur + posMapRadix - 1) / posMapRadix
		revSizes = append(revSizes, next)
	}
	depth := len(revSizes)
	sizes := make([]int, depth)
	for i := 0; i < depth; i++ {
		sizes[i] = revSizes[depth-1-i]
	}

	posMapBlockBytes := posMapRadix * 4
	levels := make([]*encryptedORAMLevel, depth)
	for lvlIdx := 0; lvlIdx < depth; lvlIdx++ {
		lvlBlocks := sizes[lvlIdx]
		lvlBlockSize := posMapBlockBytes
		if lvlIdx == depth-1 {
			lvlBlockSize = blockSize
		}

		mac := hmac.New(sha256.New, rootKey[:])
		mac.Write([]byte(fmt.Sprintf("rawgo-recursive-oram-aes256gcm-level-%d", lvlIdx)))
		lvlKey := mac.Sum(nil)

		blkCipher, err := aes.NewCipher(lvlKey)
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCM(blkCipher)
		if err != nil {
			return nil, err
		}

		h := treeHeightForBlocks(lvlBlocks)
		numLeaves := 1 << uint(h)
		numNodes := (1 << uint(h+1)) - 1
		lvl := &encryptedORAMLevel{
			levelIdx:      lvlIdx,
			heightL:       h,
			numLeaves:     numLeaves,
			numNodes:      numNodes,
			bucketZ:       bucketZ,
			blockSize:     lvlBlockSize,
			maxBlocks:     lvlBlocks,
			aead:          aead,
			serverBuckets: make([][]byte, numNodes+1),
			stash:         make(map[int]oramBlock),
		}

		// Encrypt all initial dummy buckets on the server so every bucket holds a valid AES-256-GCM ciphertext.
		for node := 1; node <= numNodes; node++ {
			ct, _, err := lvl.serializeAndEncryptBucket(node, nil)
			if err != nil {
				return nil, err
			}
			lvl.serverBuckets[node] = ct
		}
		levels[lvlIdx] = lvl
	}

	// Initialize tiny O(1) client root position map for levels[0].
	rootEntries := levels[0].maxBlocks
	rootPosMap := make([]uint32, rootEntries)
	for i := 0; i < rootEntries; i++ {
		rootPosMap[i] = cryptoRandomLeaf(levels[0].numLeaves)
	}

	return &RecursivePathORAM{
		numBlocks:              numBlocks,
		dataBlockSize:          blockSize,
		bucketZ:                bucketZ,
		posMapRadix:            posMapRadix,
		maxClientEntries:       maxClientEntries,
		rootPosMap:             rootPosMap,
		levels:                 levels,
		recordServerTranscript: true,
	}, nil
}

func (r *RecursivePathORAM) totalStashCountLocked() int {
	total := 0
	for _, lvl := range r.levels {
		total += len(lvl.stash)
	}
	return total
}

func (r *RecursivePathORAM) updateStashWatermarkLocked() {
	cur := r.totalStashCountLocked()
	if cur > r.stashHighWatermark {
		r.stashHighWatermark = cur
	}
}

func encodeUninitializedPosMapBlock(radix int) []byte {
	buf := make([]byte, radix*4)
	for i := 0; i < radix; i++ {
		binary.BigEndian.PutUint32(buf[i*4:(i+1)*4], uninitializedCoord)
	}
	return buf
}

// lookupAndUpdateLeafLocked recursively resolves blockID's old leaf at levelIdx and atomically updates it to newLeaf.
func (r *RecursivePathORAM) lookupAndUpdateLeafLocked(levelIdx, blockID int, newLeaf uint32, obs *[]ServerPathObservation) (int, error) {
	if levelIdx == 0 {
		old := int(r.rootPosMap[blockID])
		r.rootPosMap[blockID] = newLeaf
		return old, nil
	}

	parentIdx := levelIdx - 1
	childLvl := r.levels[levelIdx]
	parentBlockID := blockID / r.posMapRadix
	slotOffset := (blockID % r.posMapRadix) * 4

	var resolvedOldLeaf int
	err := r.accessLevelInPlaceLocked(parentIdx, parentBlockID, obs, func(existed bool, payload []byte) []byte {
		var buf []byte
		if !existed {
			buf = encodeUninitializedPosMapBlock(r.posMapRadix)
		} else {
			buf = make([]byte, len(payload))
			copy(buf, payload)
		}
		// Lazily populate any uninitialized coordinate slots inside the trusted client stash with uniform leaves.
		for s := 0; s < r.posMapRadix; s++ {
			off := s * 4
			if binary.BigEndian.Uint32(buf[off:off+4]) == uninitializedCoord {
				binary.BigEndian.PutUint32(buf[off:off+4], cryptoRandomLeaf(childLvl.numLeaves))
			}
		}
		resolvedOldLeaf = int(binary.BigEndian.Uint32(buf[slotOffset : slotOffset+4]))
		binary.BigEndian.PutUint32(buf[slotOffset:slotOffset+4], newLeaf)
		return buf
	})
	return resolvedOldLeaf, err
}

func (r *RecursivePathORAM) accessLevelInPlaceLocked(
	levelIdx, blockID int,
	obs *[]ServerPathObservation,
	mutator func(existed bool, current []byte) []byte,
) error {
	lvl := r.levels[levelIdx]
	newLeaf := cryptoRandomLeaf(lvl.numLeaves)
	oldLeaf, err := r.lookupAndUpdateLeafLocked(levelIdx, blockID, newLeaf, obs)
	if err != nil {
		return err
	}

	// 1. Read & authenticate every bucket along path P(oldLeaf) into level's trusted client stash.
	pathNodes := make([]int, lvl.heightL+1)
	for d := 0; d <= lvl.heightL; d++ {
		nodeIdx := lvl.nodeAtLevel(oldLeaf, d)
		pathNodes[d] = nodeIdx
		slots, err := lvl.decryptAndDeserializeBucket(nodeIdx, lvl.serverBuckets[nodeIdx])
		if err != nil {
			return err
		}
		for _, blk := range slots {
			if blk.id != -1 {
				lvl.stash[blk.id] = blk
			}
		}
	}
	r.updateStashWatermarkLocked()

	// 2. Transform target block in client stash and assign its new random leaf.
	target, existed := lvl.stash[blockID]
	if !existed {
		target = oramBlock{
			id:   blockID,
			leaf: int(newLeaf),
			data: make([]byte, lvl.blockSize),
		}
	}
	updatedPayload := mutator(existed, target.data)
	padded := make([]byte, lvl.blockSize)
	copy(padded, updatedPayload)
	target.data = padded
	target.leaf = int(newLeaf)
	lvl.stash[blockID] = target
	r.updateStashWatermarkLocked()

	// 3. Greedily evict blocks from stash back along P(oldLeaf) from leaf (L) up to root (0),
	// re-encrypting every bucket under AES-256-GCM with a fresh random 96-bit nonce.
	evictionNonces := make([][12]byte, lvl.heightL+1)
	for d := lvl.heightL; d >= 0; d-- {
		nodeIdx := pathNodes[d]
		evicted := make([]oramBlock, 0, lvl.bucketZ)
		for id, blk := range lvl.stash {
			if len(evicted) >= lvl.bucketZ {
				break
			}
			if lvl.nodeAtLevel(blk.leaf, d) == nodeIdx {
				evicted = append(evicted, blk)
				delete(lvl.stash, id)
			}
		}
		ct, nonce, err := lvl.serializeAndEncryptBucket(nodeIdx, evicted)
		if err != nil {
			return err
		}
		lvl.serverBuckets[nodeIdx] = ct
		evictionNonces[d] = nonce
		r.totalBucketEvictions++
	}
	r.updateStashWatermarkLocked()

	stepObs := ServerPathObservation{
		Level:          levelIdx,
		Leaf:           oldLeaf,
		PathNodes:      pathNodes,
		EvictionNonces: evictionNonces,
	}
	*obs = append(*obs, stepObs)
	if r.recordServerTranscript {
		r.serverTranscript = append(r.serverTranscript, stepObs)
	}
	return nil
}

// Access performs a full multi-level oblivious Read (isWrite=false) or Write (isWrite=true) on blockID.
func (r *RecursivePathORAM) Access(isWrite bool, blockID int, newData []byte) ([]byte, RecursiveAccessTrace, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if blockID < 0 || blockID >= r.numBlocks {
		return nil, RecursiveAccessTrace{}, ErrInvalidBlockID
	}

	dataLevel := len(r.levels) - 1
	obs := make([]ServerPathObservation, 0, len(r.levels))
	result := make([]byte, r.dataBlockSize)

	err := r.accessLevelInPlaceLocked(dataLevel, blockID, &obs, func(_ bool, current []byte) []byte {
		if isWrite {
			out := make([]byte, r.dataBlockSize)
			copy(out, newData)
			copy(result, out)
			return out
		}
		copy(result, current)
		return current
	})
	if err != nil {
		return nil, RecursiveAccessTrace{}, err
	}

	leaves := make([]int, len(obs))
	for i, o := range obs {
		leaves[i] = o.Leaf
	}
	return result, RecursiveAccessTrace{
		BlockID:     blockID,
		LevelLeaves: leaves,
		LevelTraces: obs,
	}, nil
}

// Read executes an oblivious read of blockID across the recursive Path ORAM hierarchy.
func (r *RecursivePathORAM) Read(blockID int) ([]byte, RecursiveAccessTrace, error) {
	return r.Access(false, blockID, nil)
}

// Write executes an oblivious write of data to blockID across the recursive Path ORAM hierarchy.
func (r *RecursivePathORAM) Write(blockID int, data []byte) (RecursiveAccessTrace, error) {
	_, tr, err := r.Access(true, blockID, data)
	return tr, err
}

// RecursionDepth returns the number of encrypted Path ORAM tree levels on the server.
func (r *RecursivePathORAM) RecursionDepth() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.levels)
}

// ClientPositionMapBytes returns the byte size of the tiny O(1) client-side root position map.
func (r *RecursivePathORAM) ClientPositionMapBytes() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.rootPosMap) * 4
}

// StashHighWatermark returns the peak number of blocks held simultaneously across client stashes.
func (r *RecursivePathORAM) StashHighWatermark() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stashHighWatermark
}

// TotalBucketEvictions returns the cumulative count of AES-256-GCM bucket re-encryptions written to the server.
func (r *RecursivePathORAM) TotalBucketEvictions() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.totalBucketEvictions
}

// Stats returns a snapshot of RecursivePathORAM operational metrics.
func (r *RecursivePathORAM) Stats() RecursiveORAMStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return RecursiveORAMStats{
		RecursionDepth:         len(r.levels),
		ClientPositionMapBytes: len(r.rootPosMap) * 4,
		StashHighWatermark:     r.stashHighWatermark,
		TotalBucketEvictions:   r.totalBucketEvictions,
		CurrentStashBlocks:     r.totalStashCountLocked(),
	}
}

// ServerBucketCiphertext returns a copy of the untrusted server's raw ciphertext for (level, nodeIdx).
func (r *RecursivePathORAM) ServerBucketCiphertext(level, nodeIdx int) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if level < 0 || level >= len(r.levels) {
		return nil, ErrInvalidServerCoordinates
	}
	lvl := r.levels[level]
	if nodeIdx < 1 || nodeIdx > lvl.numNodes {
		return nil, ErrInvalidServerCoordinates
	}
	cp := make([]byte, len(lvl.serverBuckets[nodeIdx]))
	copy(cp, lvl.serverBuckets[nodeIdx])
	return cp, nil
}

// TamperServerBucketByte flips a bit in the untrusted server's ciphertext at (level, nodeIdx, byteOffset)
// to simulate an active storage adversary for authentication testing.
func (r *RecursivePathORAM) TamperServerBucketByte(level, nodeIdx, byteOffset int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if level < 0 || level >= len(r.levels) {
		return ErrInvalidServerCoordinates
	}
	lvl := r.levels[level]
	if nodeIdx < 1 || nodeIdx > lvl.numNodes {
		return ErrInvalidServerCoordinates
	}
	ct := lvl.serverBuckets[nodeIdx]
	if len(ct) == 0 {
		return ErrInvalidServerCoordinates
	}
	idx := ((byteOffset % len(ct)) + len(ct)) % len(ct)
	ct[idx] ^= 0x01
	return nil
}

// SwapServerBuckets swaps two valid ciphertexts on the server to test AAD node-binding rejection.
func (r *RecursivePathORAM) SwapServerBuckets(level, nodeA, nodeB int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if level < 0 || level >= len(r.levels) {
		return ErrInvalidServerCoordinates
	}
	lvl := r.levels[level]
	if nodeA < 1 || nodeA > lvl.numNodes || nodeB < 1 || nodeB > lvl.numNodes {
		return ErrInvalidServerCoordinates
	}
	lvl.serverBuckets[nodeA], lvl.serverBuckets[nodeB] = lvl.serverBuckets[nodeB], lvl.serverBuckets[nodeA]
	return nil
}

// ============================================================================
// Statistical Access-Pattern Indistinguishability Audit
// ============================================================================

// IndistinguishabilityAuditReport summarizes empirical statistical distance and leakage checks
// between a hot-key workload (block 0 x trials) and a sequential scan workload (0..N-1).
type IndistinguishabilityAuditReport struct {
	NumBlocks              int     `json:"num_blocks"`
	DataTreeLeaves         int     `json:"data_tree_leaves"`
	TrialsPerWorkload      int     `json:"trials_per_workload"`
	HotKeyLeafCounts       []int   `json:"hot_key_leaf_counts"`
	SequentialLeafCounts   []int   `json:"sequential_leaf_counts"`
	TotalVariationDistance float64 `json:"total_variation_distance"`
	HotKeyVsUniformTVD     float64 `json:"hot_key_vs_uniform_tvd"`
	SequentialVsUniformTVD float64 `json:"sequential_vs_uniform_tvd"`
	UnprotectedBaselineTVD float64 `json:"unprotected_baseline_tvd"`
	ChiSquaredStat         float64 `json:"chi_squared_stat"`
	DegreesOfFreedom       int     `json:"degrees_of_freedom"`
	TVDThreshold           float64 `json:"tvd_threshold"`
	PlaintextLeakMatches   int     `json:"plaintext_leak_matches"`
	NonceCollisions        int     `json:"nonce_collisions"`
	Indistinguishable      bool    `json:"indistinguishable"`
}

func scanServerForLeakage(r *RecursivePathORAM, markers [][]byte) (leaks int, nonceCollisions int) {
	seenNonces := make(map[[12]byte]struct{})
	for _, obs := range r.serverTranscript {
		for _, n := range obs.EvictionNonces {
			if _, exists := seenNonces[n]; exists {
				nonceCollisions++
			}
			seenNonces[n] = struct{}{}
		}
	}
	for _, lvl := range r.levels {
		for node := 1; node <= lvl.numNodes; node++ {
			ct := lvl.serverBuckets[node]
			for _, m := range markers {
				if len(m) > 0 && bytes.Contains(ct, m) {
					leaks++
				}
			}
		}
	}
	return leaks, nonceCollisions
}

// AuditORAMIndistinguishability executes a skewed hot-key workload (reading block 0 `trials` times)
// against a sequential scan workload (`0..N-1` cycled `trials` times) on RecursivePathORAM, computing
// the two-sample Chi-Squared statistic and Total Variation Distance (TVD) over server-observed leaf paths
// while verifying zero plaintext/block-ID leakage and zero GCM nonce reuse.
func AuditORAMIndistinguishability(numBlocks, trials int, tvdThreshold float64) (*IndistinguishabilityAuditReport, error) {
	if numBlocks <= 0 {
		numBlocks = 32
	}
	if trials <= 0 {
		trials = 1000
	}
	if tvdThreshold <= 0 {
		tvdThreshold = 0.20
	}

	const blockSize = 32
	oramHot, err := NewRecursivePathORAM(numBlocks, blockSize, DefaultBucketSizeZ, 4, 4, nil)
	if err != nil {
		return nil, err
	}
	oramSeq, err := NewRecursivePathORAM(numBlocks, blockSize, DefaultBucketSizeZ, 4, 4, nil)
	if err != nil {
		return nil, err
	}

	markers := make([][]byte, numBlocks)
	for b := 0; b < numBlocks; b++ {
		secret := []byte(fmt.Sprintf("RAWGO_SECRET_BLOCK_%06d_PAYLOAD", b))[:blockSize]
		markers[b] = secret
		if _, err := oramHot.Write(b, secret); err != nil {
			return nil, err
		}
		if _, err := oramSeq.Write(b, secret); err != nil {
			return nil, err
		}
	}

	// Reset server transcripts after warm-up population so only the target read workloads are compared.
	oramHot.serverTranscript = nil
	oramSeq.serverTranscript = nil

	dataLevel := len(oramHot.levels) - 1
	numLeaves := oramHot.levels[dataLevel].numLeaves
	hotCounts := make([]int, numLeaves)
	seqCounts := make([]int, numLeaves)

	// Workload 1: Highly skewed hot-key read (block 0 read `trials` times)
	for t := 0; t < trials; t++ {
		got, tr, err := oramHot.Read(0)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(got, markers[0]) {
			return nil, errors.New("oram: hot-key read payload mismatch during audit")
		}
		hotCounts[tr.LevelLeaves[dataLevel]]++
	}

	// Workload 2: Sequential scan read (0 .. numBlocks-1 repeated across `trials` operations)
	for t := 0; t < trials; t++ {
		blk := t % numBlocks
		got, tr, err := oramSeq.Read(blk)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(got, markers[blk]) {
			return nil, errors.New("oram: sequential scan payload mismatch during audit")
		}
		seqCounts[tr.LevelLeaves[dataLevel]]++
	}

	// Compute Total Variation Distance (TVD) and two-sample Pearson Chi-Squared over leaf distributions
	var tvd, hotUniformTVD, seqUniformTVD, chiSq float64
	uniformP := 1.0 / float64(numLeaves)
	fTrials := float64(trials)

	for i := 0; i < numLeaves; i++ {
		p := float64(hotCounts[i]) / fTrials
		q := float64(seqCounts[i]) / fTrials
		tvd += 0.5 * math.Abs(p-q)
		hotUniformTVD += 0.5 * math.Abs(p-uniformP)
		seqUniformTVD += 0.5 * math.Abs(q-uniformP)

		sumCounts := float64(hotCounts[i] + seqCounts[i])
		if sumCounts > 0 {
			diff := float64(hotCounts[i] - seqCounts[i])
			chiSq += (diff * diff) / sumCounts
		}
	}

	// Unprotected direct-mapped baseline puts 100% of hot-key reads on 1 leaf vs 1/numLeaves uniform scan.
	unprotectedTVD := 1.0 - uniformP

	leaksHot, collHot := scanServerForLeakage(oramHot, markers)
	leaksSeq, collSeq := scanServerForLeakage(oramSeq, markers)
	totalLeaks := leaksHot + leaksSeq
	totalCollisions := collHot + collSeq

	return &IndistinguishabilityAuditReport{
		NumBlocks:              numBlocks,
		DataTreeLeaves:         numLeaves,
		TrialsPerWorkload:      trials,
		HotKeyLeafCounts:       hotCounts,
		SequentialLeafCounts:   seqCounts,
		TotalVariationDistance: tvd,
		HotKeyVsUniformTVD:     hotUniformTVD,
		SequentialVsUniformTVD: seqUniformTVD,
		UnprotectedBaselineTVD: unprotectedTVD,
		ChiSquaredStat:         chiSq,
		DegreesOfFreedom:       numLeaves - 1,
		TVDThreshold:           tvdThreshold,
		PlaintextLeakMatches:   totalLeaks,
		NonceCollisions:        totalCollisions,
		Indistinguishable:      tvd < tvdThreshold && totalLeaks == 0 && totalCollisions == 0,
	}, nil
}
