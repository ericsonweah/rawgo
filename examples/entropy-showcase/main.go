package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/entropy"
)

type compressRequest struct {
	Payload string `json:"payload"`
}

func newHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/entropy/compress", func(w http.ResponseWriter, r *http.Request) {
		var req compressRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		raw := []byte(req.Payload)
		shannon := entropy.ComputeShannonEntropy(raw)
		rans := entropy.RANSEncode(raw)
		ransBack, err := entropy.RANSDecode(rans)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		huff := entropy.CanonicalHuffmanEncode(raw)
		huffBack, err := entropy.CanonicalHuffmanDecode(huff)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		lz := entropy.RANSEncode(entropy.LZ77Compress(raw))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"raw_bytes":      len(raw),
			"shannon_bpb":    shannon,
			"rans_bytes":     len(rans),
			"huffman_bytes":  len(huff),
			"lz77_rans_bytes": len(lz),
			"lossless_ok":    bytes.Equal(raw, ransBack) && bytes.Equal(raw, huffBack),
		})
	})
	return mux
}

func main() {
	raw := bytes.Repeat([]byte("rawgo-rans-canonical-huffman-lz77|"), 20)
	rans := entropy.RANSEncode(raw)
	fmt.Fprintf(os.Stdout, "Raw=%d rANS=%d\n", len(raw), len(rans))
}
