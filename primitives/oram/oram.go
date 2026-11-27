package oram

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"sync"
)

var (
	ErrInvalidBlockID  = errors.New("oram: block ID out of range")
	ErrInvalidPIRIndex = errors.New("oram: PIR target index out of range")
)

// ============================================================================
// 1. Stefanov Path ORAM (Position Map, Stash & Leaf Re-Randomization)
// ============================================================================

const DefaultBucketSizeZ = 4

type oramBlock struct {
	id   int
	leaf int
	data []byte
}

type oramBucket struct {
	slots []oramBlock // up to Z blocks; id == -1 indicates dummy slot
}

// AccessTrace records the physical leaf path and re-mapped leaf of a Path ORAM operation.
type AccessTrace struct {
	BlockID      int   `json:"block_id"`
	AccessedLeaf int   `json:"accessed_leaf"`
	NewLeaf      int   `json:"new_leaf"`
	PathNodes    []int `json:"path_nodes"`
	StashSize    int   `json:"stash_size"`
}

// PathORAM implements Stefanov et al.'s Path ORAM over a binary tree of height L.
type PathORAM struct {
	mu        sync.Mutex
	heightL   int
	numLeaves int
	bucketZ   int
	blockSize int
	maxBlocks int
	tree      []oramBucket // 1-indexed binary heap layout: 1 .. (2^(L+1) - 1)
	posMap    map[int]int  // blockID -> leaf in [0, numLeaves-1]
	stash     map[int]oramBlock
}

// NewPathORAM constructs a Path ORAM with tree height L (2^L leaves), bucket capacity Z, and fixed blockSize.
func NewPathORAM(heightL, bucketZ, blockSize, maxBlocks int) *PathORAM {
	if heightL <= 0 {
		heightL = 4
	}
	if bucketZ <= 0 {
		bucketZ = DefaultBucketSizeZ
	}
	if blockSize <= 0 {
		blockSize = 32
	}
	numLeaves := 1 << uint(heightL)
	numNodes := (1 << uint(heightL+1)) - 1
	tree := make([]oramBucket, numNodes+1)
	for i := 1; i <= numNodes; i++ {
		slots := make([]oramBlock, bucketZ)
		for s := 0; s < bucketZ; s++ {
			slots[s] = oramBlock{id: -1, leaf: -1, data: make([]byte, blockSize)}
		}
		tree[i] = oramBucket{slots: slots}
	}
	oram := &PathORAM{
		heightL:   heightL,
		numLeaves: numLeaves,
		bucketZ:   bucketZ,
		blockSize: blockSize,
		maxBlocks: maxBlocks,
		tree:      tree,
		posMap:    make(map[int]int, maxBlocks),
		stash:     make(map[int]oramBlock),
	}
	for b := 0; b < maxBlocks; b++ {
		oram.posMap[b] = oram.randomLeaf()
	}
	return oram
}

func (o *PathORAM) randomLeaf() int {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return int(binary.BigEndian.Uint32(b[:])) & (o.numLeaves - 1)
}

// nodeAtLevel returns the 1-indexed tree node along the path from root (level 0) to leaf (level L).
func (o *PathORAM) nodeAtLevel(leaf, level int) int {
	node := 1
	for l := 0; l < level; l++ {
		bit := (leaf >> uint(o.heightL-1-l)) & 1
		node = (node << 1) | bit
	}
	return node
}

// Access executes an oblivious Read (isWrite=false) or Write (isWrite=true) on blockID.
// Every access remaps blockID to a fresh random leaf and rewrites the entire root-to-oldLeaf path.
func (o *PathORAM) Access(isWrite bool, blockID int, newData []byte) ([]byte, AccessTrace, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	if blockID < 0 || blockID >= o.maxBlocks {
		return nil, AccessTrace{}, ErrInvalidBlockID
	}

	oldLeaf, ok := o.posMap[blockID]
	if !ok {
		oldLeaf = o.randomLeaf()
	}
	newLeaf := o.randomLeaf()
	o.posMap[blockID] = newLeaf

	// 1. Read all buckets along path P(oldLeaf) into stash
	pathNodes := make([]int, o.heightL+1)
	for l := 0; l <= o.heightL; l++ {
		nodeIdx := o.nodeAtLevel(oldLeaf, l)
		pathNodes[l] = nodeIdx
		bkt := o.tree[nodeIdx]
		for s := 0; s < o.bucketZ; s++ {
			blk := bkt.slots[s]
			if blk.id != -1 {
				o.stash[blk.id] = blk
				bkt.slots[s] = oramBlock{id: -1, leaf: -1, data: make([]byte, o.blockSize)}
			}
		}
	}

	// 2. Retrieve or initialize target block inside stash
	target, exists := o.stash[blockID]
	if !exists {
		target = oramBlock{
			id:   blockID,
			leaf: newLeaf,
			data: make([]byte, o.blockSize),
		}
	}
	target.leaf = newLeaf
	resultData := make([]byte, o.blockSize)
	copy(resultData, target.data)

	if isWrite {
		padded := make([]byte, o.blockSize)
		copy(padded, newData)
		target.data = padded
		copy(resultData, padded)
	}
	o.stash[blockID] = target

	// 3. Evict blocks from stash back into buckets along P(oldLeaf) from leaf (level L) up to root (level 0)
	for l := o.heightL; l >= 0; l-- {
		nodeIdx := pathNodes[l]
		evicted := make([]oramBlock, 0, o.bucketZ)
		for id, blk := range o.stash {
			if len(evicted) >= o.bucketZ {
				break
			}
			if o.nodeAtLevel(blk.leaf, l) == nodeIdx {
				evicted = append(evicted, blk)
				delete(o.stash, id)
			}
		}
		for s := 0; s < o.bucketZ; s++ {
			if s < len(evicted) {
				o.tree[nodeIdx].slots[s] = evicted[s]
			} else {
				dummy := make([]byte, o.blockSize)
				_, _ = rand.Read(dummy)
				o.tree[nodeIdx].slots[s] = oramBlock{id: -1, leaf: -1, data: dummy}
			}
		}
	}

	return resultData, AccessTrace{
		BlockID:      blockID,
		AccessedLeaf: oldLeaf,
		NewLeaf:      newLeaf,
		PathNodes:    pathNodes,
		StashSize:    len(o.stash),
	}, nil
}

// ============================================================================
// 2. Information-Theoretic Two-Server XOR Private Information Retrieval (PIR)
// ============================================================================

// GenerateTwoServerPIRQueries generates two random boolean query vectors (q0, q1) of length numBlocks
// whose XOR equals the unit vector e_{targetIdx}. Neither server alone learns anything about targetIdx.
func GenerateTwoServerPIRQueries(numBlocks, targetIdx int) ([]bool, []bool, error) {
	if numBlocks <= 0 || targetIdx < 0 || targetIdx >= numBlocks {
		return nil, nil, ErrInvalidPIRIndex
	}
	byteLen := (numBlocks + 7) / 8
	rnd := make([]byte, byteLen)
	_, _ = rand.Read(rnd)

	q0 := make([]bool, numBlocks)
	q1 := make([]bool, numBlocks)
	for i := 0; i < numBlocks; i++ {
		bit := ((rnd[i/8] >> uint(i%8)) & 1) == 1
		q0[i] = bit
		if i == targetIdx {
			q1[i] = !bit
		} else {
			q1[i] = bit
		}
	}
	return q0, q1, nil
}

// AnswerPIRQuery computes a PIR server's XOR response over db for queryBits.
func AnswerPIRQuery(db [][]byte, queryBits []bool) []byte {
	if len(db) == 0 {
		return nil
	}
	blockSize := len(db[0])
	resp := make([]byte, blockSize)
	for i, include := range queryBits {
		if include && i < len(db) {
			for b := 0; b < blockSize && b < len(db[i]); b++ {
				resp[b] ^= db[i][b]
			}
		}
	}
	return resp
}

// ReconstructPIRBlock XORs the two PIR server responses to recover db[targetIdx].
func ReconstructPIRBlock(resp0, resp1 []byte) []byte {
	n := len(resp0)
	if len(resp1) < n {
		n = len(resp1)
	}
	out := make([]byte, n)
	for i := 0; i < n; i++ {
		out[i] = resp0[i] ^ resp1[i]
	}
	return out
}

// ============================================================================
// 3. Curtmola HMAC-Trapdoor Searchable Symmetric Encryption (SSE)
// ============================================================================

// SSETrapdoor is a deterministic HMAC-derived token for a single keyword.
type SSETrapdoor struct {
	TokenHex string `json:"token_hex"`
	MaskKey  []byte `json:"mask_key"`
}

// SSEIndex stores encrypted posting lists keyed only by opaque trapdoor tokens.
type SSEIndex struct {
	mu       sync.RWMutex
	postings map[string][][]byte // tokenHex -> masked docID ciphertexts
}

// NewSSEIndex creates an untrusted server-side Searchable Symmetric Encryption index.
func NewSSEIndex() *SSEIndex {
	return &SSEIndex{
		postings: make(map[string][][]byte),
	}
}

// DeriveSSETrapdoor computes the search token and stream-mask key for keyword under masterKey.
func DeriveSSETrapdoor(masterKey []byte, keyword string) SSETrapdoor {
	hToken := hmac.New(sha256.New, masterKey)
	hToken.Write([]byte("sse-token:" + keyword))
	tokenHex := hex.EncodeToString(hToken.Sum(nil))

	hMask := hmac.New(sha256.New, masterKey)
	hMask.Write([]byte("sse-mask:" + keyword))
	maskKey := hMask.Sum(nil)

	return SSETrapdoor{
		TokenHex: tokenHex,
		MaskKey:  maskKey,
	}
}

func xorMaskDocID(maskKey []byte, nonce uint64, payload []byte) []byte {
	h := hmac.New(sha256.New, maskKey)
	var nb [8]byte
	binary.BigEndian.PutUint64(nb[:], nonce)
	h.Write(nb[:])
	pad := h.Sum(nil)
	out := make([]byte, len(payload))
	for i := range payload {
		out[i] = payload[i] ^ pad[i%len(pad)]
	}
	return out
}

// AddEncryptedPosting encrypts docID under trapdoor and appends it to the opaque server index.
func (idx *SSEIndex) AddEncryptedPosting(trapdoor SSETrapdoor, docID string) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	list := idx.postings[trapdoor.TokenHex]
	nonce := uint64(len(list))
	ct := xorMaskDocID(trapdoor.MaskKey, nonce, []byte(docID))
	idx.postings[trapdoor.TokenHex] = append(list, ct)
}

// SearchTrapdoor queries the opaque server postings using trapdoor and decrypts matching document IDs.
func (idx *SSEIndex) SearchTrapdoor(trapdoor SSETrapdoor) []string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	list := idx.postings[trapdoor.TokenHex]
	out := make([]string, len(list))
	for i, ct := range list {
		pt := xorMaskDocID(trapdoor.MaskKey, uint64(i), ct)
		out[i] = string(pt)
	}
	return out
}
