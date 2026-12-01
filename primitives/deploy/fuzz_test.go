package deploy

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildSeedTarGzip(hdrs []tar.Header, bodies [][]byte) []byte {
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	for i := range hdrs {
		h := hdrs[i]
		var body []byte
		if i < len(bodies) {
			body = bodies[i]
		}
		if h.Typeflag == tar.TypeReg || h.Typeflag == tar.TypeRegA {
			h.Size = int64(len(body))
		}
		_ = tw.WriteHeader(&h)
		if len(body) > 0 && (h.Typeflag == tar.TypeReg || h.Typeflag == tar.TypeRegA) {
			_, _ = tw.Write(body)
		}
	}
	_ = tw.Close()

	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write(tarBuf.Bytes())
	_ = gw.Close()
	return gzBuf.Bytes()
}

func FuzzOCILayerTarGzipExtraction(f *testing.F) {
	// Seed 1: valid layer with executable and config
	f.Add(buildSeedTarGzip(
		[]tar.Header{
			{Name: "etc/app.conf", Mode: 0o644, Typeflag: tar.TypeReg},
			{Name: "bin/run.sh", Mode: 0o755, Typeflag: tar.TypeReg},
		},
		[][]byte{[]byte("port=8080\n"), []byte("#!/bin/sh\nexit 0\n")},
	))
	// Seed 2: traversal attempt
	f.Add(buildSeedTarGzip(
		[]tar.Header{{Name: "../../etc/passwd", Mode: 0o644, Typeflag: tar.TypeReg}},
		[][]byte{[]byte("root:x:0:0")},
	))
	// Seed 3: symlink attempt
	f.Add(buildSeedTarGzip(
		[]tar.Header{{Name: "etc/shadow-link", Linkname: "/etc/shadow", Mode: 0o777, Typeflag: tar.TypeSymlink}},
		nil,
	))
	// Seed 4: OCI whiteouts
	f.Add(buildSeedTarGzip(
		[]tar.Header{
			{Name: "etc/.wh..wh..opq", Mode: 0o644, Typeflag: tar.TypeReg},
			{Name: "var/.wh.old.log", Mode: 0o644, Typeflag: tar.TypeReg},
		},
		[][]byte{nil, nil},
	))
	// Seed 5: arbitrary corrupted gzip bytes
	f.Add([]byte{0x1f, 0x8b, 0x08, 0x00, 0xff, 0x00, 0x11, 0x22})

	f.Fuzz(func(t *testing.T, rawBlob []byte) {
		if len(rawBlob) > 128*1024 {
			return
		}
		store, err := NewLayerStore("")
		if err != nil {
			t.Fatalf("NewLayerStore: %v", err)
		}
		// Enforce tight unpacked limits so decompression bombs fail closed rapidly.
		store.SetExtractionQuotas(8*1024, 32*1024, 32)

		digest, err := store.PutBlob(rawBlob)
		if err != nil {
			t.Fatalf("PutBlob: %v", err)
		}

		// 1. Fuzz ExtractLayerToMap
		if m, err := store.ExtractLayerToMap(digest); err == nil {
			var sum int64
			for k, v := range m {
				if k == "" || k == "." || k == ".." || strings.HasPrefix(k, "../") || strings.Contains(k, "\\") {
					t.Fatalf("unsafe extracted map key %q", k)
				}
				sum += int64(len(v))
				if int64(len(v)) > 8*1024 || sum > 32*1024 {
					t.Fatalf("quota bypassed in ExtractLayerToMap: file=%d sum=%d", len(v), sum)
				}
			}
		}

		// 2. Fuzz streaming AssembleRootFS and verify sibling directory stays untouched
		parent := t.TempDir()
		rootDir := filepath.Join(parent, "root")
		siblingCanary := filepath.Join(parent, "root-evil")
		if err := os.MkdirAll(siblingCanary, 0o755); err != nil {
			t.Fatalf("mkdir sibling: %v", err)
		}

		_, _, err = store.BuildManifest("fuzz:latest", OCIImageConfig{}, []OCIDescriptor{{
			MediaType: MediaTypeOCILayerTarGzip,
			Digest:    digest,
			Size:      int64(len(rawBlob)),
		}}, nil)
		if err != nil {
			t.Fatalf("BuildManifest: %v", err)
		}

		_, _ = store.AssembleRootFS("fuzz:latest", rootDir)

		// Sibling directory must remain completely empty.
		entries, err := os.ReadDir(siblingCanary)
		if err != nil {
			t.Fatalf("ReadDir sibling: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("AssembleRootFS escaped into sibling directory %s: %v", siblingCanary, entries)
		}

		// Inside rootDir, zero symlinks or special device nodes may exist.
		if _, statErr := os.Stat(rootDir); statErr == nil {
			_ = filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, wErr error) error {
				if wErr != nil {
					return nil
				}
				if d.Type()&os.ModeSymlink != 0 {
					t.Fatalf("symlink created inside rootfs: %s", p)
				}
				return nil
			})
		}
	})
}
