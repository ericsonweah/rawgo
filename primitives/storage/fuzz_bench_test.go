package storage

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func FuzzNormalizeVirtualPathAndFilename(f *testing.F) {
	seeds := []string{
		"reports/2026/summary.pdf",
		"../etc/passwd",
		"..\\windows\\system32\\cmd.exe",
		"/absolute/path.txt",
		"file\x00null.txt",
		".hidden-dotfile",
		"normal_file-123.txt",
		"a//b///c.txt",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, input string) {
		if cleanV, err := NormalizeVirtualPath(input); err == nil {
			if cleanV == "" || strings.HasPrefix(cleanV, "/") || strings.Contains(cleanV, "..") || strings.Contains(cleanV, `\`) || strings.ContainsRune(cleanV, '\x00') {
				t.Fatalf("NormalizeVirtualPath accepted unsafe path %q -> %q", input, cleanV)
			}
		}
		if cleanName, err := SanitizeFilename(input); err == nil {
			if cleanName == "" || strings.HasPrefix(cleanName, ".") || strings.ContainsAny(cleanName, `/\`) || strings.Contains(cleanName, "..") || strings.ContainsRune(cleanName, '\x00') {
				t.Fatalf("SanitizeFilename accepted unsafe filename %q -> %q", input, cleanName)
			}
		}
	})
}

func FuzzParseByteRange(f *testing.F) {
	seeds := []struct {
		hdr  string
		size int64
	}{
		{"bytes=0-499", 1000},
		{"bytes=500-", 1000},
		{"bytes=-200", 1000},
		{"bytes=999-0", 1000},
		{"bytes=2000-3000", 1000},
		{"invalid", 1000},
	}
	for _, s := range seeds {
		f.Add(s.hdr, s.size)
	}
	f.Fuzz(func(t *testing.T, hdr string, size int64) {
		start, end, err := parseByteRange(hdr, size)
		if err == nil {
			if size <= 0 || start < 0 || end < start || end >= size {
				t.Fatalf("parseByteRange(%q, %d) returned out-of-bounds [%d, %d]", hdr, size, start, end)
			}
		}
	})
}

func FuzzZipExtractSafety(f *testing.F) {
	f.Add("../evil.txt", "payload")
	f.Add("safe/nested/file.txt", "hello world")
	f.Add("/abs/escape.txt", "payload")
	f.Fuzz(func(t *testing.T, entryName, content string) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, err := zw.Create(entryName)
		if err != nil {
			return
		}
		_, _ = w.Write([]byte(content))
		_ = zw.Close()

		md := NewMemoryDisk()
		_, err = ExtractZipArchive(context.Background(), md, bytes.NewReader(buf.Bytes()), int64(buf.Len()), "dest", 1024*1024)
		if err == nil {
			items, _ := md.ListContents(context.Background(), "", true)
			for _, it := range items {
				if !strings.HasPrefix(it.Path, "dest/") || strings.Contains(it.Path, "..") {
					t.Fatalf("ExtractZipArchive wrote outside dest prefix: %q (from %q)", it.Path, entryName)
				}
			}
		}
	})
}

// ============================================================================
// Comparative Benchmarks: rawgo-fs vs Standard Library os
// ============================================================================

func BenchmarkStdlibOSWriteRead4KB(b *testing.B) {
	dir := b.TempDir()
	payload := bytes.Repeat([]byte("A"), 4096)
	target := filepath.Join(dir, "bench.bin")
	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := os.WriteFile(target, payload, 0o600); err != nil {
			b.Fatal(err)
		}
		if _, err := os.ReadFile(target); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLocalDiskPutGet4KB(b *testing.B) {
	ctx := context.Background()
	ld, err := NewLocalDisk(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	payload := bytes.Repeat([]byte("A"), 4096)
	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ld.Put(ctx, "bench/file.bin", payload); err != nil {
			b.Fatal(err)
		}
		if _, err := ld.Get(ctx, "bench/file.bin"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMemoryDiskPutGet4KB(b *testing.B) {
	ctx := context.Background()
	md := NewMemoryDisk()
	payload := bytes.Repeat([]byte("A"), 4096)
	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := md.Put(ctx, "bench/file.bin", payload); err != nil {
			b.Fatal(err)
		}
		if _, err := md.Get(ctx, "bench/file.bin"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCASDiskDeduplicatedPut64KB(b *testing.B) {
	ctx := context.Background()
	cas := NewCASDisk(NewMemoryDisk())
	payload := bytes.Repeat([]byte("D"), 64*1024)
	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := cas.Put(ctx, "dedup/blob.bin", payload); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEncryptedDiskPutGet4KB(b *testing.B) {
	ctx := context.Background()
	key := []byte("0123456789abcdef0123456789abcdef")
	ed, err := NewEncryptedDisk(NewMemoryDisk(), key)
	if err != nil {
		b.Fatal(err)
	}
	payload := bytes.Repeat([]byte("S"), 4096)
	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ed.Put(ctx, "vault/secret.bin", payload); err != nil {
			b.Fatal(err)
		}
		if _, err := ed.Get(ctx, "vault/secret.bin"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkServeDiskRangeStreaming1MBFile(b *testing.B) {
	ctx := context.Background()
	ld, err := NewLocalDisk(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	payload := bytes.Repeat([]byte("V"), 1024*1024) // 1 MiB file on disk
	if _, err := ld.Put(ctx, "video/clip.mp4", payload); err != nil {
		b.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/video/clip.mp4", nil)
	req.Header.Set("Range", "bytes=0-4095") // Request only 4 KiB slice
	b.ReportAllocs()
	b.SetBytes(4096)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		if err := ServeDiskRange(rec, req, ld, "video/clip.mp4"); err != nil {
			b.Fatal(err)
		}
		if rec.Code != http.StatusPartialContent {
			b.Fatalf("expected 206, got %d", rec.Code)
		}
	}
}
