package hash

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestStreamingMultiHashAndContextCancellation(t *testing.T) {
	payload := bytes.Repeat([]byte("RawGo-Stream-Integrity-Block-"), 2048)

	// Cancelled context must fail immediately
	ctxCancel, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := HashReader(ctxCancel, SHA256, bytes.NewReader(payload)); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// MaxBytes limit must fail with ErrLimitExceeded
	if _, _, err := HashReader(context.Background(), SHA256, bytes.NewReader(payload), Options{MaxBytes: 100}); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("expected ErrLimitExceeded, got %v", err)
	}

	// Single-pass MultiHashReader over SHA256, SHA512, SHA3_256, BLAKE2b_256
	algs := []Algorithm{SHA256, SHA512, SHA3_256, BLAKE2b_256}
	sums, n, err := MultiHashReader(context.Background(), bytes.NewReader(payload), Options{}, algs...)
	if err != nil {
		t.Fatalf("MultiHashReader error: %v", err)
	}
	if n != int64(len(payload)) {
		t.Fatalf("bytes read=%d, want %d", n, len(payload))
	}
	for _, alg := range algs {
		want, err := Sum(alg, payload)
		if err != nil {
			t.Fatalf("Sum(%s) error: %v", alg, err)
		}
		if !sums[alg].Equal(want) {
			t.Fatalf("MultiHashReader(%s) mismatch", alg)
		}
	}

	// HashingReader and HashingWriter
	hr, err := NewHashingReader(bytes.NewReader(payload), SHA256, BLAKE2b_256)
	if err != nil {
		t.Fatalf("NewHashingReader error: %v", err)
	}
	var sink bytes.Buffer
	hw, err := NewHashingWriter(&sink, SHA256, BLAKE2b_256)
	if err != nil {
		t.Fatalf("NewHashingWriter error: %v", err)
	}
	buf := make([]byte, 4096)
	for {
		nr, rerr := hr.Read(buf)
		if nr > 0 {
			_, _ = hw.Write(buf[:nr])
		}
		if rerr != nil {
			break
		}
	}
	if !hr.Digest(SHA256).Equal(sums[SHA256]) || !hw.Digest(BLAKE2b_256).Equal(sums[BLAKE2b_256]) {
		t.Fatalf("HashingReader / HashingWriter digest mismatch")
	}
}

func TestNonCryptographicChecksumsAndMapHasher(t *testing.T) {
	// Standard "123456789" check value for CRC-32 IEEE is 0xcbf43926, CRC-32C (Castagnoli) is 0xe3069283
	data := []byte("123456789")

	cIEEE, err := ChecksumBytes(CRC32IEEE, data)
	if err != nil {
		t.Fatalf("ChecksumBytes(CRC32IEEE) error: %v", err)
	}
	if cIEEE.Uint32() != 0xcbf43926 {
		t.Fatalf("CRC32IEEE('123456789') = 0x%08x, want 0xcbf43926", cIEEE.Uint32())
	}

	cCast, err := ChecksumBytes(CRC32Castagnoli, data)
	if err != nil {
		t.Fatalf("ChecksumBytes(CRC32Castagnoli) error: %v", err)
	}
	if cCast.Uint32() != 0xe3069283 {
		t.Fatalf("CRC32Castagnoli('123456789') = 0x%08x, want 0xe3069283", cCast.Uint32())
	}

	for _, alg := range AllChecksumAlgorithms() {
		cs, err := ChecksumBytes(alg, data)
		if err != nil {
			t.Fatalf("ChecksumBytes(%s) error: %v", alg, err)
		}
		if cs.Algorithm().IsCryptographic() {
			t.Fatalf("%s must report IsCryptographic() == false", alg)
		}
		if err := VerifyChecksum(data, cs); err != nil {
			t.Fatalf("VerifyChecksum(%s) failed: %v", alg, err)
		}
		if err := VerifyChecksum([]byte("tampered"), cs); !errors.Is(err, ErrDigestMismatch) {
			t.Fatalf("expected ErrDigestMismatch for %s, got %v", alg, err)
		}
	}

	mh := NewMapHasher()
	if mh.Sum64(data) != mh.Sum64String("123456789") {
		t.Fatalf("MapHasher.Sum64 != Sum64String")
	}
}

func TestDirectoryManifestSymlinkSafetyAndVerification(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	if err := os.MkdirAll(filepath.Join(tmpDir, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	fileA := filepath.Join(tmpDir, "alpha.txt")
	fileB := filepath.Join(tmpDir, "sub", "beta.txt")
	if err := os.WriteFile(fileA, []byte("alpha-content\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("beta-content\n"), 0644); err != nil {
		t.Fatal(err)
	}

	manifest1, err := GenerateManifest(ctx, tmpDir, WalkOptions{Algorithm: SHA256})
	if err != nil {
		t.Fatalf("GenerateManifest error: %v", err)
	}
	manifest2, err := GenerateManifest(ctx, tmpDir, WalkOptions{Algorithm: SHA256})
	if err != nil {
		t.Fatalf("GenerateManifest 2 error: %v", err)
	}
	if !manifest1.TreeDigest.Equal(manifest2.TreeDigest) {
		t.Fatalf("TreeDigest is not deterministic across runs")
	}

	// Verify clean directory
	report, err := manifest1.VerifyDir(ctx, tmpDir, true)
	if err != nil || !report.Clean() || len(report.Verified) != 2 {
		t.Fatalf("VerifyDir failed on clean directory: err=%v, report=%+v", err, report)
	}

	// FormatChecksums -> ParseChecksumManifest round-trip
	txt := manifest1.FormatChecksums()
	parsedManifest, err := ParseChecksumManifest(SHA256, txt)
	if err != nil {
		t.Fatalf("ParseChecksumManifest error: %v", err)
	}
	if _, err := parsedManifest.VerifyDir(ctx, tmpDir, true); err != nil {
		t.Fatalf("VerifyDir from parsed checksum manifest failed: %v", err)
	}

	// Reject path traversal in ParseChecksumManifest
	malicious := manifest1.Entries[0].Digest.Hex() + "  ../../etc/passwd\n"
	if _, err := ParseChecksumManifest(SHA256, malicious); !errors.Is(err, ErrPathTraversal) {
		t.Fatalf("expected ErrPathTraversal on '../' manifest entry, got %v", err)
	}

	// Detect modified file & unexpected file
	if err := os.WriteFile(fileB, []byte("tampered-beta-content\n"), 0644); err != nil {
		t.Fatal(err)
	}
	extraFile := filepath.Join(tmpDir, "unexpected.txt")
	if err := os.WriteFile(extraFile, []byte("rogue\n"), 0644); err != nil {
		t.Fatal(err)
	}

	badReport, err := manifest1.VerifyDir(ctx, tmpDir, true)
	if !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch on modified/extra dir, got %v", err)
	}
	if len(badReport.Modified) != 1 || badReport.Modified[0] != "sub/beta.txt" {
		t.Fatalf("expected sub/beta.txt in Modified, got %+v", badReport.Modified)
	}
	if len(badReport.Unexpected) != 1 || badReport.Unexpected[0] != "unexpected.txt" {
		t.Fatalf("expected unexpected.txt in Unexpected, got %+v", badReport.Unexpected)
	}
	_ = os.Remove(extraFile)

	// Symlink policy tests
	outsideFile := filepath.Join(t.TempDir(), "outside.txt")
	_ = os.WriteFile(outsideFile, []byte("secret"), 0644)
	symlinkEscape := filepath.Join(tmpDir, "escape-link")
	if err := os.Symlink(outsideFile, symlinkEscape); err == nil {
		// 1. Default SymlinkReject must fail with ErrSymlinkDisallowed
		if _, err := GenerateManifest(ctx, tmpDir); !errors.Is(err, ErrSymlinkDisallowed) {
			t.Fatalf("expected ErrSymlinkDisallowed with SymlinkReject, got %v", err)
		}
		// 2. SymlinkIgnore must skip the symlink cleanly
		if _, err := GenerateManifest(ctx, tmpDir, WalkOptions{SymlinkPolicy: SymlinkIgnore}); err != nil {
			t.Fatalf("expected SymlinkIgnore to succeed, got %v", err)
		}
		// 3. SymlinkFollowFiles must reject a symlink that escapes rootDir with ErrPathTraversal!
		if _, err := GenerateManifest(ctx, tmpDir, WalkOptions{SymlinkPolicy: SymlinkFollowFiles}); !errors.Is(err, ErrPathTraversal) {
			t.Fatalf("expected ErrPathTraversal when symlink escapes rootDir, got %v", err)
		}
	}

	// Test abstract fs.FS (fstest.MapFS)
	memFS := fstest.MapFS{
		"alpha.txt":    &fstest.MapFile{Data: []byte("alpha-content\n"), Mode: 0644},
		"sub/beta.txt": &fstest.MapFile{Data: []byte("beta-content\n"), Mode: 0644},
	}
	fsManifest, err := GenerateManifestFS(ctx, memFS, WalkOptions{Algorithm: SHA256})
	if err != nil {
		t.Fatalf("GenerateManifestFS error: %v", err)
	}
	if !fsManifest.TreeDigest.Equal(manifest1.TreeDigest) {
		t.Fatalf("GenerateManifestFS TreeDigest (%s) != disk GenerateManifest TreeDigest (%s)",
			fsManifest.TreeDigest, manifest1.TreeDigest)
	}
	if _, err := fsManifest.VerifyFS(ctx, memFS, true); err != nil {
		t.Fatalf("VerifyFS failed: %v", err)
	}
	if !strings.Contains(fsManifest.FormatPrefixed(), "sha256:") {
		t.Fatalf("FormatPrefixed missing sha256: prefix")
	}
}
