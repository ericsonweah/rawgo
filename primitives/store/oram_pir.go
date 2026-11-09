package store

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"sync"
)

// ObliviousPIRResult summarizes a 2-Server Private Information Retrieval and SSE lookup inside primitives/store.
type ObliviousPIRResult struct {
	TargetIndex    int      `json:"target_index"`
	RecoveredBlock string   `json:"recovered_block"`
	SSEMatchedDocs []string `json:"sse_matched_docs"`
}

// ObliviousStoreVault provides 2-Server XOR Private Information Retrieval and HMAC-Trapdoor SSE over store records.
type ObliviousStoreVault struct {
	mu        sync.RWMutex
	masterKey []byte
	blocks    [][]byte
	sseIndex  map[string][]string
}

// NewObliviousStoreVault initializes a PIR and SSE vault inside primitives/store.
func NewObliviousStoreVault(masterKey []byte, records []string) *ObliviousStoreVault {
	maxLen := 16
	for _, r := range records {
		if len(r) > maxLen {
			maxLen = len(r)
		}
	}
	blocks := make([][]byte, len(records))
	for i, r := range records {
		b := make([]byte, maxLen)
		copy(b, []byte(r))
		blocks[i] = b
	}
	return &ObliviousStoreVault{
		masterKey: append([]byte(nil), masterKey...),
		blocks:    blocks,
		sseIndex:  make(map[string][]string),
	}
}

func (v *ObliviousStoreVault) trapdoor(keyword string) string {
	h := hmac.New(sha256.New, v.masterKey)
	h.Write([]byte("store-sse:" + keyword))
	return hex.EncodeToString(h.Sum(nil))
}

// IndexDocumentKeyword indexes docID under an HMAC-SHA256 trapdoor for keyword.
func (v *ObliviousStoreVault) IndexDocumentKeyword(keyword, docID string) string {
	v.mu.Lock()
	defer v.mu.Unlock()
	td := v.trapdoor(keyword)
	v.sseIndex[td] = append(v.sseIndex[td], docID)
	return td
}

// RetrievePrivateRecordAndSSE performs a 2-server XOR PIR read of targetIdx and an SSE trapdoor lookup for keyword.
func (v *ObliviousStoreVault) RetrievePrivateRecordAndSSE(targetIdx int, keyword string) ObliviousPIRResult {
	v.mu.RLock()
	defer v.mu.RUnlock()

	if targetIdx < 0 || targetIdx >= len(v.blocks) {
		return ObliviousPIRResult{}
	}
	n := len(v.blocks)
	blockSize := len(v.blocks[0])
	rnd := make([]byte, n)
	_, _ = rand.Read(rnd)

	resp0 := make([]byte, blockSize)
	resp1 := make([]byte, blockSize)
	for i := 0; i < n; i++ {
		q0 := (rnd[i] & 1) == 1
		q1 := q0
		if i == targetIdx {
			q1 = !q0
		}
		if q0 {
			for b := 0; b < blockSize; b++ {
				resp0[b] ^= v.blocks[i][b]
			}
		}
		if q1 {
			for b := 0; b < blockSize; b++ {
				resp1[b] ^= v.blocks[i][b]
			}
		}
	}
	rec := make([]byte, blockSize)
	for b := 0; b < blockSize; b++ {
		rec[b] = resp0[b] ^ resp1[b]
	}
	// Trim trailing zero padding
	end := blockSize
	for end > 0 && rec[end-1] == 0 {
		end--
	}
	td := v.trapdoor(keyword)
	docs := append([]string(nil), v.sseIndex[td]...)
	return ObliviousPIRResult{
		TargetIndex:    targetIdx,
		RecoveredBlock: string(rec[:end]),
		SSEMatchedDocs: docs,
	}
}
