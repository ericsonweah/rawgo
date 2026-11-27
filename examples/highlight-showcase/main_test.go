package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/highlight"
)

func TestShowcaseEndToEnd(t *testing.T) {
	h, err := NewShowcaseHighlighter()
	if err != nil {
		t.Fatalf("NewShowcaseHighlighter failed: %v", err)
	}
	srv := httptest.NewServer(NewDocServer(h))
	defer srv.Close()

	// 1. Verify main documentation page & strict CSP
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	csp := resp.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-inline") {
		t.Fatalf("expected strict CSP without unsafe-inline, got %q", csp)
	}
	htmlBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	htmlStr := string(htmlBytes)

	// Verify highlighted blocks and neutralized XSS payload
	if !strings.Contains(htmlStr, `class="rg-code__line rg-code__line--highlighted"`) {
		t.Errorf("expected highlighted line markup in showcase output")
	}
	if strings.Contains(htmlStr, `<script>alert("xss")</script>`) {
		t.Fatalf("unescaped XSS payload found in showcase page!")
	}
	if !strings.Contains(htmlStr, `<span class="rg-hl-punc">&lt;</span><span class="rg-hl-tag">script</span><span class="rg-hl-punc">&gt;</span>`) {
		t.Errorf("expected escaped and tokenized script tag in showcase page")
	}

	// 2. Verify CSS & JS assets
	cssResp, err := http.Get(srv.URL + "/assets/highlight.css")
	if err != nil || cssResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /assets/highlight.css failed: %v", err)
	}
	_ = cssResp.Body.Close()

	jsResp, err := http.Get(srv.URL + "/assets/highlight.js")
	if err != nil || jsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /assets/highlight.js failed: %v", err)
	}
	_ = jsResp.Body.Close()

	// 3. Verify JSON token stream endpoint
	tokResp, err := http.Get(srv.URL + "/api/tokenize?lang=go&src=package+main")
	if err != nil || tokResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/tokenize failed: %v", err)
	}
	defer tokResp.Body.Close()
	var tokResult highlight.TokenizeResult
	if err := json.NewDecoder(tokResp.Body).Decode(&tokResult); err != nil {
		t.Fatalf("decode TokenizeResult failed: %v", err)
	}
	if tokResult.Language != "go" || len(tokResult.Tokens) == 0 {
		t.Fatalf("unexpected TokenizeResult: %+v", tokResult)
	}
}
