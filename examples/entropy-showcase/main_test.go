package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEntropyShowcaseHTTP(t *testing.T) {
	srv := httptest.NewServer(newHandler())
	defer srv.Close()

	payload, _ := json.Marshal(map[string]any{
		"payload": strings.Repeat("rawgo-entropy-rans-huffman-lz77-frame|", 25),
	})
	resp, err := http.Post(srv.URL+"/entropy/compress", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("POST failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	var out struct {
		RawBytes      int  `json:"raw_bytes"`
		RANSBytes     int  `json:"rans_bytes"`
		LZ77RANSBytes int  `json:"lz77_rans_bytes"`
		LosslessOK    bool `json:"lossless_ok"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if !out.LosslessOK || out.RANSBytes >= out.RawBytes || out.LZ77RANSBytes >= out.RANSBytes {
		t.Fatalf("unexpected entropy output: %+v", out)
	}
}
