package mime

import (
	"bytes"
	"context"
	"io"
	stdmime "mime"
	"net/http"
	"strings"
	"testing"
)

// ============================================================================
// Fuzz Targets
// ============================================================================

func FuzzParseMediaType(f *testing.F) {
	seeds := []string{
		"text/html; charset=utf-8",
		`application/problem+json; profile="https://example.com/probs/out-of-credit"; charset=utf-8`,
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"multipart/form-data; boundary=---------------------------974767299852498929531610575",
		"text/plain; a=1; a=2",
		"text/plain\r\nX-Injected: 1",
		`application/json; param="escaped\"quote\\here"`,
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		mt, err := ParseMediaType(raw)
		if err != nil {
			return
		}
		if strings.ContainsAny(mt.Essence(), "\r\n\x00 \t") {
			t.Fatalf("parsed MediaType essence contains forbidden char: %q", mt.Essence())
		}
		formatted := mt.String()
		if strings.ContainsAny(formatted, "\r\n\x00") {
			t.Fatalf("formatted MediaType contains CR/LF/NUL: %q", formatted)
		}
		mt2, err := ParseMediaType(formatted)
		if err != nil {
			t.Fatalf("round-trip ParseMediaType(%q) failed: %v", formatted, err)
		}
		if mt2.Essence() != mt.Essence() {
			t.Fatalf("round-trip essence mismatch: %q vs %q", mt2.Essence(), mt.Essence())
		}
	})
}

func FuzzParseContentDisposition(f *testing.F) {
	seeds := []string{
		`attachment; filename="report.pdf"`,
		`attachment; filename="fallback.pdf"; filename*=UTF-8''%E6%97%A5%E6%9C%AC%E8%AA%9E.pdf`,
		`form-data; name="avatar"; filename="photo.png"`,
		`attachment; filename*0*=UTF-8'en'%E6%97%A5%E6%9C%AC; filename*1*=%E8%AA%9E.pdf`,
		`attachment; filename="../../etc/passwd"`,
		`inline; filename="=?UTF-8?B?aGVsbG8udHh0?="`,
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		for _, ctx := range []HeaderContext{ContextHTTPResponse, ContextMultipartFormData, ContextEmailMIME} {
			cd, err := ParseContentDisposition(raw, ctx)
			if err != nil {
				continue
			}
			if cd.SanitizedFilename != "" {
				if strings.ContainsAny(cd.SanitizedFilename, "/\\\r\n\x00") || cd.SanitizedFilename == ".." || strings.HasPrefix(cd.SanitizedFilename, ".") {
					t.Fatalf("unsafe SanitizedFilename produced: %q", cd.SanitizedFilename)
				}
			}
		}
	})
}

func FuzzParseAcceptAndNegotiate(f *testing.F) {
	seeds := []string{
		"text/html, application/xhtml+xml, application/xml;q=0.9, image/webp, */*;q=0.8",
		"application/json;q=0.9, application/problem+json;q=1.0, text/*;q=0",
		"*/*;q=0",
		"text/plain;q=0.500, text/html;level=1;q=0.9",
	}
	offers := []Offer{
		{MediaType: "application/json"},
		{MediaType: "text/html"},
		{MediaType: "text/plain"},
		{MediaType: "application/problem+json"},
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		res, err := NegotiateAccept(raw, offers)
		if err != nil {
			return
		}
		if res.EffectiveQuality <= 0 || res.EffectiveQuality > 1.0 {
			t.Fatalf("negotiated invalid quality %f for %q", res.EffectiveQuality, raw)
		}
	})
}

func FuzzIdentifyBytes(f *testing.F) {
	f.Add([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0})
	f.Add([]byte("PK\x03\x04\x14\x00\x00\x00\x00\x00mimetypeapplication/epub+zip"))
	f.Add([]byte("<!DOCTYPE html><html><body>hello</body></html>"))
	f.Add([]byte(`{"status":"ok","count":42}`))

	f.Fuzz(func(t *testing.T, data []byte) {
		res, err := IdentifyBytes(data, IdentifyOptions{
			DeclaredContentType: "application/octet-stream",
			Filename:            "sample.bin",
			MaxScanBytes:        4096,
		})
		if err != nil {
			return
		}
		if res.DetectedType.IsZero() {
			t.Fatalf("IdentifyBytes returned zero DetectedType")
		}
		_, _ = EvaluatePolicy(res, DefaultUploadPolicy("image/png", "application/json", "application/epub+zip"))
	})
}

func FuzzMultipartAndMIMEBody(f *testing.F) {
	seed := "--b\r\nContent-Disposition: form-data; name=\"a\"\r\n\r\nval\r\n--b--\r\n"
	f.Add([]byte(seed))
	f.Fuzz(func(t *testing.T, wire []byte) {
		lim := DefaultMultipartLimits()
		lim.MaxTotalBytes = 16384
		lim.MaxPartBytes = 4096
		lim.MaxDecodedBytes = 4096
		lim.MaxParts = 8
		lim.MaxNestedDepth = 2
		mr, err := NewMultipartReader(context.Background(), bytes.NewReader(wire), "b", lim)
		if err != nil {
			return
		}
		defer func() { _ = mr.Close() }()
		for {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			_, _ = io.ReadAll(p)
			_ = p.Close()
		}
	})
}

// ============================================================================
// Benchmarks (RawGo MIME vs Standard Library Baselines)
// ============================================================================

func BenchmarkParseMediaType_RawGo(b *testing.B) {
	input := `application/vnd.api+json; charset="utf-8"; profile="https://example.com/schema"; version=2`
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := ParseMediaType(input)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkParseMediaType_Stdlib(b *testing.B) {
	input := `application/vnd.api+json; charset="utf-8"; profile="https://example.com/schema"; version=2`
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _, err := stdmime.ParseMediaType(input)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLookupExtension_CompoundAndSingle(b *testing.B) {
	reg := DefaultRegistry()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _, _ = reg.LookupExtension("archive-2026.tar.gz")
		_, _, _ = reg.LookupExtension("document.pdf")
	}
}

func BenchmarkIdentifyBytes_PNG(b *testing.B) {
	payload := append([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}, make([]byte, 1024)...)
	opts := IdentifyOptions{DeclaredContentType: "image/png", Filename: "icon.png"}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = IdentifyBytes(payload, opts)
	}
}

func BenchmarkIdentifyBytes_StdlibDetectContentType(b *testing.B) {
	payload := append([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}, make([]byte, 1024)...)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = http.DetectContentType(payload)
	}
}

func BenchmarkNegotiateAccept(b *testing.B) {
	header := "text/html, application/xhtml+xml, application/xml;q=0.9, application/problem+json;q=0.95, */*;q=0.8"
	offers := []Offer{
		{MediaType: "application/json"},
		{MediaType: "application/problem+json"},
		{MediaType: "text/html"},
		{MediaType: "text/plain"},
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := NegotiateAccept(header, offers)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMultipartStream_RoundTrip(b *testing.B) {
	var wire bytes.Buffer
	mw, _ := NewMultipartWriter(&wire, "bench-boundary-01")
	_ = mw.WriteField("title", "Quarterly Architecture Review")
	_ = mw.WriteField("tag", "go")
	fw, _ := mw.CreateFormFile("document", "summary.txt", "text/plain")
	_, _ = fw.Write(bytes.Repeat([]byte("hello multipart world\n"), 32))
	_ = mw.Close()
	payload := wire.Bytes()

	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		mr, err := NewMultipartReader(context.Background(), bytes.NewReader(payload), "bench-boundary-01")
		if err != nil {
			b.Fatal(err)
		}
		for {
			p, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				b.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, p)
			_ = p.Close()
		}
		_ = mr.Close()
	}
}
