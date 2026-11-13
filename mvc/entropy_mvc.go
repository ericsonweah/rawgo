package mvc

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/entropy"
	"github.com/ericsonweah/rawgo/primitives/wire"
)

// EntropyManager integrates primitives/entropy (rANS, Canonical Huffman & LZ77) and primitives/wire into MVC.
type EntropyManager struct {
	mu                sync.RWMutex
	CompressionsTotal int
}

func (app *App) configureEntropyIntegration() error {
	mgr := &EntropyManager{}
	app.Entropy = mgr

	app.Router.Post("/api/entropy/compress", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Payload string `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Payload == "" {
			req.Payload = strings.Repeat("rawgo-mvc-entropy-rans-canonical-huffman-lz77|", 24)
		}

		raw := []byte(req.Payload)
		shannon := entropy.ComputeShannonEntropy(raw)
		rans := entropy.RANSEncode(raw)
		ransDec, err := entropy.RANSDecode(rans)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		huff := entropy.CanonicalHuffmanEncode(raw)
		huffDec, err := entropy.CanonicalHuffmanDecode(huff)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		lzRans := entropy.RANSEncode(entropy.LZ77Compress(raw))

		wireComp := wire.EncodeCompressedRecord(1, []wire.FieldValue{
			{Tag: 1, Type: wire.TypeUint64, Uint64: uint64(len(raw))},
			{Tag: 2, Type: wire.TypeString, String: req.Payload},
		})
		wireView, err := wire.OpenCompressedZeroCopyView(wireComp)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		wireLen, _ := wireView.GetUint64(1)

		mgr.mu.Lock()
		mgr.CompressionsTotal++
		mgr.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"raw_bytes":       len(raw),
			"shannon_bpb":     shannon,
			"rans_bytes":      len(rans),
			"huffman_bytes":   len(huff),
			"lz77_rans_bytes": len(lzRans),
			"wire_rans_bytes": len(wireComp),
			"wire_decoded_len": wireLen,
			"lossless_ok":     bytes.Equal(raw, ransDec) && bytes.Equal(raw, huffDec),
		})
	}))

	app.Router.Get("/_rawgo/entropy/status", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.mu.RLock()
		total := mgr.CompressionsTotal
		mgr.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"engine":             "rawgo-entropy",
			"compressions_total": total,
		})
	}))

	return nil
}
