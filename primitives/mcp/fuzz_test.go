package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"testing"
	"time"
)

type fuzzToolArgs struct {
	Name  string   `json:"name" mcp:"desc=Resource identifier,required,minLen=1,maxLen=32"`
	Mode  string   `json:"mode,omitempty" mcp:"enum=fast|safe|audit"`
	Count int      `json:"count,omitempty" mcp:"min=0,max=1000"`
	Tags  []string `json:"tags,omitempty"`
}

// FuzzProtocol fuzzes JSON-RPC 2.0 single/batch decoding, bounded newline framing,
// MCP content block unmarshaling, URI template compilation/matching, and JSON Schema
// argument validation without panicking or allocating unbounded buffers.
func FuzzProtocol(f *testing.F) {
	f.Add([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`), "rawgo://tables/{table}/rows/{id}", "rawgo://tables/users/rows/42")
	f.Add([]byte(`[{"jsonrpc":"2.0","id":"a","method":"tools/list"},{"jsonrpc":"2.0","method":"notifications/initialized"}]`), "file:///{+path}", "file:///etc/hosts")
	f.Add([]byte(`{"name":"alpha","mode":"safe","count":10,"tags":["a","b"]}`), "rawgo://items/{id}", "rawgo://items/hello%20world")
	f.Add([]byte(`{"type":"text","text":"hello"}`), "{bad", "rawgo://x")
	f.Add([]byte(`[]`), "", "")

	schema, err := DeriveSchema[fuzzToolArgs]()
	if err != nil {
		f.Fatalf("DeriveSchema failed: %v", err)
	}
	stdTmpl, err := CompileURITemplate("rawgo://tables/{table}/rows/{id}")
	if err != nil {
		f.Fatalf("CompileURITemplate failed: %v", err)
	}

	f.Fuzz(func(_ *testing.T, payload []byte, tmplExpr string, candidateURI string) {
		// 1. JSON-RPC 2.0 payload & batch decoder with strict 4 KiB ceiling.
		decoded := decodePayload(payload, 4096)
		if decoded.fatalErr != nil {
			_, _ = json.Marshal(decoded.fatalErr)
		}
		for _, item := range decoded.items {
			if item.resp != nil {
				_, _ = json.Marshal(item.resp)
			}
			if item.errRsp != nil {
				_, _ = json.Marshal(item.errRsp)
			}
		}

		// 2. Bounded line reader framing with 1 KiB ceiling.
		br := bufio.NewReaderSize(bytes.NewReader(payload), 128)
		_, _ = readBoundedLine(br, 1024)

		// 3. Content union decoder & Schema validator.
		_, _ = UnmarshalContent(payload)
		_ = ValidateArguments(schema, json.RawMessage(payload))

		// 4. URI template compiler & matcher.
		_, _ = stdTmpl.Match(candidateURI)
		if len(tmplExpr) <= 256 {
			if ct, err := CompileURITemplate(tmplExpr); err == nil {
				_, _ = ct.Match(candidateURI)
			}
		}
		// 5. Capability token decoder & HMAC-SHA256 verifier against untrusted input.
		if len(payload) <= 4096 {
			if tok, err := DecodeCapabilityToken(string(payload)); err == nil {
				_ = VerifyCapabilityToken([]byte("fuzz-secret"), tok, time.Unix(1_800_000_000, 0))
			}
		}
	})
}
