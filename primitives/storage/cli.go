package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

type cliSelfTestReport struct {
	OK            bool   `json:"ok"`
	Primitive     string `json:"primitive"`
	Command       string `json:"command"`
	LocalDiskOK   bool   `json:"local_disk_ok"`
	CASDedupOK    bool   `json:"cas_dedup_ok"`
	ReedSolomonOK bool   `json:"reed_solomon_ok"`
	S3VerifiedOK  bool   `json:"s3_verified_ok"`
	SavedBytes    int64  `json:"saved_bytes"`
	DurationMs    int64  `json:"duration_ms"`
	Error         string `json:"error,omitempty"`
}

// RunCLI executes the standalone static CLI for primitives/storage without booting MVC.
// Exit codes: 0 = ok, 1 = runtime/self-test error, 2 = invalid usage.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		writeStorageUsage(stderr)
		return 2
	}

	switch args[0] {
	case "help", "-h", "--help":
		writeStorageUsage(stdout)
		return 0
	case "version", "--version":
		_, _ = fmt.Fprintln(stdout, "rawgo-storage v1.0.0")
		return 0
	case "self-test":
		jsonOut := false
		for _, a := range args[1:] {
			switch a {
			case "--json":
				jsonOut = true
			case "-h", "--help":
				writeStorageUsage(stdout)
				return 0
			default:
				_, _ = fmt.Fprintf(stderr, "rawgo-storage self-test: unknown flag %q\n", a)
				writeStorageUsage(stderr)
				return 2
			}
		}
		return runStorageSelfTest(ctx, jsonOut, stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "rawgo-storage: unknown subcommand %q\n", args[0])
		writeStorageUsage(stderr)
		return 2
	}
}

func writeStorageUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: rawgo-storage <command> [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Commands:")
	_, _ = fmt.Fprintln(w, "  self-test [--json]   Verify LocalDisk, CASDisk deduplication, Reed-Solomon + Checksum, and S3Disk")
	_, _ = fmt.Fprintln(w, "  version              Print CLI version")
	_, _ = fmt.Fprintln(w, "  help                 Show this help text")
}

func runStorageSelfTest(ctx context.Context, jsonOut bool, stdout, stderr io.Writer) int {
	start := time.Now()
	report := cliSelfTestReport{
		Primitive: "storage",
		Command:   "self-test",
	}

	fail := func(err error) int {
		report.OK = false
		report.DurationMs = time.Since(start).Milliseconds()
		if err != nil {
			report.Error = err.Error()
		}
		if jsonOut {
			raw, _ := json.Marshal(report)
			_, _ = fmt.Fprintln(stdout, string(raw))
		} else {
			_, _ = fmt.Fprintf(stderr, "FAIL storage self-test: %v\n", err)
		}
		return 1
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-storage-selftest-*")
	if err != nil {
		return fail(fmt.Errorf("MkdirTemp: %w", err))
	}
	defer os.RemoveAll(tmpDir)

	// 1. LocalDisk put/stream/checksum verification.
	ld, err := NewLocalDisk(filepath.Join(tmpDir, "local"))
	if err != nil {
		return fail(fmt.Errorf("NewLocalDisk: %w", err))
	}
	sample := []byte("rawgo-storage-local-integrity-payload-2026")
	wantSum := sha256.Sum256(sample)
	wantHex := hex.EncodeToString(wantSum[:])
	if _, err := ld.Put(ctx, "docs/readme.txt", sample); err != nil {
		return fail(fmt.Errorf("LocalDisk.Put: %w", err))
	}
	gotHex, err := ld.Checksum(ctx, "docs/readme.txt")
	if err != nil || gotHex != wantHex {
		return fail(fmt.Errorf("LocalDisk.Checksum mismatch: got=%q want=%q err=%v", gotHex, wantHex, err))
	}
	report.LocalDiskOK = true

	// 2. CASDisk deduplicated put/get verification.
	casBacking, err := NewLocalDisk(filepath.Join(tmpDir, "cas"))
	if err != nil {
		return fail(fmt.Errorf("NewLocalDisk(cas): %w", err))
	}
	cas := NewCASDisk(casBacking)
	dedupPayload := bytes.Repeat([]byte("content-addressed-chunk-"), 32)
	if _, err := cas.Put(ctx, "snapshots/v1.bin", dedupPayload); err != nil {
		return fail(fmt.Errorf("CASDisk.Put(v1): %w", err))
	}
	if _, err := cas.Put(ctx, "snapshots/v2.bin", dedupPayload); err != nil {
		return fail(fmt.Errorf("CASDisk.Put(v2): %w", err))
	}
	gotCAS, err := cas.Get(ctx, "snapshots/v2.bin")
	stats := cas.Stats()
	if err != nil || !bytes.Equal(gotCAS, dedupPayload) || stats.UniqueBlobs != 1 || stats.SavedBytes <= 0 {
		return fail(fmt.Errorf("CASDisk dedup check failed: err=%v stats=%+v", err, stats))
	}
	report.CASDedupOK = true
	report.SavedBytes = stats.SavedBytes

	// 3. Reed-Solomon bit-rot scrub and heal verification.
	rs, err := NewReedSolomonBlockScrubber(8)
	if err != nil {
		return fail(fmt.Errorf("NewReedSolomonBlockScrubber: %w", err))
	}
	sealed, err := rs.SealBlock(sample)
	if err != nil {
		return fail(fmt.Errorf("SealBlock: %w", err))
	}
	sealed[3] ^= 0xFF
	sealed[11] ^= 0x5A
	healed, _, err := rs.ScrubAndHeal(sealed)
	if err != nil || !bytes.Equal(healed, sample) {
		return fail(fmt.Errorf("ReedSolomon ScrubAndHeal failed: err=%v", err))
	}
	report.ReedSolomonOK = true

	// 4. S3Disk SigV4 PutVerified + single-GET GetVerified against in-process httptest S3 mock.
	s3Srv := NewTestS3Server("AKIA_CLI_SELFTEST", "SECRET_CLI_SIGV4_SELFTEST_KEY", "us-east-1")
	defer s3Srv.Close()

	s3Disk, err := NewS3Disk(S3Config{
		Endpoint:        s3Srv.Server.URL,
		Region:          "us-east-1",
		Bucket:          "selftest-bucket",
		AccessKeyID:     "AKIA_CLI_SELFTEST",
		SecretAccessKey: "SECRET_CLI_SIGV4_SELFTEST_KEY",
	})
	if err != nil {
		return fail(fmt.Errorf("NewS3Disk: %w", err))
	}
	if _, err := s3Disk.PutVerified(ctx, "objects/probe.bin", sample, wantHex); err != nil {
		return fail(fmt.Errorf("S3Disk.PutVerified: %w", err))
	}
	s3Got, _, err := s3Disk.GetVerified(ctx, "objects/probe.bin", wantHex)
	if err != nil || !bytes.Equal(s3Got, sample) {
		return fail(fmt.Errorf("S3Disk.GetVerified: err=%v", err))
	}
	report.S3VerifiedOK = true
	report.OK = true
	report.DurationMs = time.Since(start).Milliseconds()

	if jsonOut {
		raw, _ := json.Marshal(report)
		_, _ = fmt.Fprintln(stdout, string(raw))
	} else {
		_, _ = fmt.Fprintf(stdout, "OK storage self-test (local=ok, cas_saved=%dB, reedsolomon=ok, s3=ok, %dms)\n",
			report.SavedBytes, report.DurationMs)
	}
	return 0
}
