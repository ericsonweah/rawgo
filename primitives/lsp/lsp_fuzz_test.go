package lsp

import (
	"bytes"
	"context"
	"testing"
	"unicode/utf8"
)

func FuzzLSPFramingUTF16AndAnalyzers(f *testing.F) {
	f.Add(
		[]byte("Content-Length: 45\r\n\r\n{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"shutdown\"}"),
		"<h1>🚀 {{ route('orders.show') }}</h1>\r\n@if($ok)\n<button data-live-action=\"inc\">+</button>\n@endif",
		"APP_NAME=RawGo\nPORT=8080\nAPI_URL=http://localhost:${PORT}\n",
		12,
	)
	f.Add(
		[]byte("Content-Length: 9999999999\r\n\r\n{}"),
		"aé中🚀🎉\n{!! $raw !!}\n@unknownDir(",
		"MALFORMED_LINE\nDUP=1\nDUP=2\nUNCLOSED=\"abc\n",
		4,
	)

	blade := NewBladeProvider()
	env := NewEnvProvider()
	idx := NewWorkspaceIndex()
	store := NewDocumentStore()

	f.Fuzz(func(t *testing.T, rawWire []byte, sampleText, envText string, offsetHint int) {
		// 1. Fuzz FrameReader with bounded MaxContentLength so adversarial headers never OOM or panic.
		fr := NewFrameReader(bytes.NewReader(rawWire))
		fr.MaxContentLength = 64 * 1024
		fr.MaxHeaderBytes = 2048
		_, _ = fr.ReadFrame()

		// Round-trip FrameWriter -> FrameReader for bounded payloads.
		if len(rawWire) <= 4096 {
			var buf bytes.Buffer
			fw := NewFrameWriter(&buf)
			if err := fw.WriteFrame(rawWire); err != nil {
				t.Fatalf("WriteFrame failed on <=4KiB payload: %v", err)
			}
			got, err := NewFrameReader(&buf).ReadFrame()
			if err != nil {
				t.Fatalf("ReadFrame round-trip failed: %v", err)
			}
			if !bytes.Equal(got, rawWire) {
				t.Fatalf("frame payload mismatch: got %d bytes want %d", len(got), len(rawWire))
			}
		}

		// 2. Fuzz UTF-16 <-> UTF-8 byte offset invariants on valid UTF-8 strings.
		if utf8.ValidString(sampleText) && len(sampleText) <= 16384 {
			if len(sampleText) > 0 {
				off := offsetHint % (len(sampleText) + 1)
				if off < 0 {
					off = -off
				}
				// Snap off to a valid rune start (and not between '\r' and '\n')
				for off < len(sampleText) && !utf8.RuneStart(sampleText[off]) {
					off--
				}
				if off > 0 && off < len(sampleText) && sampleText[off-1] == '\r' && sampleText[off] == '\n' {
					off--
				}
				pos := ByteOffsetToPosition(sampleText, off)
				gotOff, err := PositionToByteOffset(sampleText, pos)
				if err != nil {
					t.Fatalf("PositionToByteOffset(%+v) failed on valid text: %v", pos, err)
				}
				if gotOff != off {
					t.Fatalf("UTF-16 round-trip mismatch for %q: off=%d -> pos=%+v -> gotOff=%d", sampleText, off, pos, gotOff)
				}
			}

			// 3. Fuzz Blade & Go AST analyzers for panic freedom.
			bladeDoc := Document{URI: "file:///fuzz/view.blade.html", LanguageID: "blade", Version: 1, Text: sampleText}
			ac := AnalysisContext{Document: bladeDoc, Index: idx, Store: store}
			_, _ = blade.Analyze(context.Background(), ac)
			pos := ByteOffsetToPosition(sampleText, offsetHint)
			_, _ = blade.Complete(context.Background(), ac, CompletionParams{
				TextDocumentPositionParams: TextDocumentPositionParams{
					TextDocument: TextDocumentIdentifier{URI: bladeDoc.URI},
					Position:     pos,
				},
			})
			_, _ = blade.Hover(context.Background(), ac, HoverParams{
				TextDocumentPositionParams: TextDocumentPositionParams{
					TextDocument: TextDocumentIdentifier{URI: bladeDoc.URI},
					Position:     pos,
				},
			})
			_ = parseGoFileSymbols("file:///fuzz/routes.go", "/fuzz/routes.go", sampleText)
		}

		// 4. Fuzz .env analyzer for panic freedom.
		if utf8.ValidString(envText) && len(envText) <= 16384 {
			envDoc := Document{URI: "file:///fuzz/.env", LanguageID: "dotenv", Version: 1, Text: envText}
			_, _ = env.Analyze(context.Background(), AnalysisContext{Document: envDoc, Index: idx, Store: store})
		}
	})
}
