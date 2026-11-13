package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	"github.com/ericsonweah/rawgo/primitives/storage"
)

// ShowcaseReport summarizes the end-to-end execution of the standalone rawgo-fs showcase.
type ShowcaseReport struct {
	LocalDiskFiles      int                         `json:"local_disk_files"`
	CASUniqueBlobs      int                         `json:"cas_unique_blobs"`
	EncryptedRoundTrip  bool                        `json:"encrypted_round_trip"`
	QuotaUsedBytes      int64                       `json:"quota_used_bytes"`
	RetainedVersions    int                         `json:"retained_versions"`
	SyncedCopied        int                         `json:"synced_copied"`
	HTTPRangeStatusCode int                         `json:"http_range_status_code"`
	S3PresignedVerified bool                        `json:"s3_presigned_verified"`
	WebDAVVerified      bool                        `json:"webdav_verified"`
	TieredHotHits       uint64                      `json:"tiered_hot_hits"`
	ReplicatedWrites    uint64                      `json:"replicated_writes"`
	ObservedOps         uint64                      `json:"observed_ops"`
	Metrics             storage.DiskMetricsSnapshot `json:"metrics"`
}

func runShowcase(rootDir string) (ShowcaseReport, error) {
	ctx := context.Background()

	// 1. LocalDisk wrapped with ObservedDisk + QuotaDisk + VersionedDisk
	rawLocal, err := storage.NewLocalDisk(filepath.Join(rootDir, "local"))
	if err != nil {
		return ShowcaseReport{}, err
	}
	observedLocal, err := storage.NewObservedDisk(rawLocal, "local", nil)
	if err != nil {
		return ShowcaseReport{}, err
	}
	quotaLocal, err := storage.NewQuotaDisk(observedLocal, storage.QuotaLimits{
		MaxBytes:           10 * 1024 * 1024,
		MaxObjects:         100,
		MaxSingleFileBytes: 2 * 1024 * 1024,
	})
	if err != nil {
		return ShowcaseReport{}, err
	}
	versionedLocal, err := storage.NewVersionedDisk(quotaLocal, 5)
	if err != nil {
		return ShowcaseReport{}, err
	}

	// Write 2 versions of a document and 1 media asset
	if _, err := versionedLocal.Put(ctx, "docs/architecture.md", []byte("# RawGo FS v1\nInitial draft.")); err != nil {
		return ShowcaseReport{}, err
	}
	if _, err := versionedLocal.Put(ctx, "docs/architecture.md", []byte("# RawGo FS v2\nProduction storage architecture.")); err != nil {
		return ShowcaseReport{}, err
	}
	if _, err := versionedLocal.Put(ctx, "media/clip.bin", bytes.Repeat([]byte("RAWGO-VIDEO-CHUNK-"), 256)); err != nil {
		return ShowcaseReport{}, err
	}

	versions, err := versionedLocal.ListVersions(ctx, "docs/architecture.md")
	if err != nil {
		return ShowcaseReport{}, err
	}
	usage, err := quotaLocal.Usage(ctx)
	if err != nil {
		return ShowcaseReport{}, err
	}

	// 2. CASDisk deduplication + EncryptedDisk envelope encryption
	casDisk := storage.NewCASDisk(storage.NewMemoryDisk())
	dupPayload := bytes.Repeat([]byte("deduplicated-block-"), 128)
	if _, err := casDisk.Put(ctx, "backups/day1.bin", dupPayload); err != nil {
		return ShowcaseReport{}, err
	}
	if _, err := casDisk.Put(ctx, "backups/day2.bin", dupPayload); err != nil {
		return ShowcaseReport{}, err
	}

	encDisk, err := storage.NewEncryptedDisk(storage.NewMemoryDisk(), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		return ShowcaseReport{}, err
	}
	if _, err := encDisk.Put(ctx, "secrets/master.key", []byte("zero-dependency-aes-256-gcm")); err != nil {
		return ShowcaseReport{}, err
	}
	decPlain, err := encDisk.Get(ctx, "secrets/master.key")
	if err != nil {
		return ShowcaseReport{}, err
	}

	// 3. Incremental SyncDisk from LocalDisk to MemoryDisk mirror
	mirrorDisk := storage.NewMemoryDisk()
	syncRep, err := storage.SyncDisk(ctx, versionedLocal, "", mirrorDisk, "mirror", storage.SyncOptions{DeleteExtraneous: true})
	if err != nil {
		return ShowcaseReport{}, err
	}

	// 4. HTTP 206 Partial Content byte-range streaming without full-file buffering
	req := httptest.NewRequest(http.MethodGet, "/media/clip.bin", nil)
	req.Header.Set("Range", "bytes=0-63")
	rec := httptest.NewRecorder()
	if err := storage.ServeDiskRange(rec, req, rawLocal, "media/clip.bin"); err != nil {
		return ShowcaseReport{}, err
	}

	// 5. Native AWS SigV4 S3Disk + TestS3Server + Presigned GET
	s3Srv := storage.NewTestS3Server("AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "us-east-1")
	defer s3Srv.Close()
	s3Disk, err := storage.NewS3Disk(storage.S3Config{
		Endpoint:        s3Srv.Server.URL,
		Region:          "us-east-1",
		Bucket:          "showcase-bucket",
		AccessKeyID:     "AKIAIOSFODNN7EXAMPLE",
		SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		MaxRetries:      2,
	})
	if err != nil {
		return ShowcaseReport{}, err
	}
	if _, err := s3Disk.Put(ctx, "exports/report.json", []byte(`{"status":"ok"}`)); err != nil {
		return ShowcaseReport{}, err
	}
	presignedURL, err := s3Disk.PresignGetURL("exports/report.json", 5*time.Minute)
	if err != nil {
		return ShowcaseReport{}, err
	}
	resp, err := http.Get(presignedURL)
	if err != nil {
		return ShowcaseReport{}, err
	}
	_ = resp.Body.Close()

	// 6. RFC 4918 WebDAVServer + WebDAVDisk + PrefixDisk + TieredDisk + ReplicatedDisk
	davBacking := storage.NewMemoryDisk()
	davSrv, err := storage.NewWebDAVServer(davBacking, storage.WebDAVServerOptions{Prefix: "/dav"})
	if err != nil {
		return ShowcaseReport{}, err
	}
	davTS := httptest.NewServer(davSrv)
	defer davTS.Close()

	davDisk, err := storage.NewWebDAVDisk(storage.WebDAVConfig{Endpoint: davTS.URL + "/dav"})
	if err != nil {
		return ShowcaseReport{}, err
	}
	tenantDav, err := storage.NewPrefixDisk(davDisk, "tenants/acme")
	if err != nil {
		return ShowcaseReport{}, err
	}
	tieredDisk, err := storage.NewTieredDisk(storage.NewMemoryDisk(), tenantDav, storage.TieredOptions{
		ReadThroughPopulate: true,
		WriteThrough:        true,
	})
	if err != nil {
		return ShowcaseReport{}, err
	}
	if _, err := tieredDisk.Put(ctx, "contracts/msa.txt", []byte("Master Services Agreement v1")); err != nil {
		return ShowcaseReport{}, err
	}
	davOut, err := tieredDisk.Get(ctx, "contracts/msa.txt")
	if err != nil {
		return ShowcaseReport{}, err
	}

	replicatedDisk, err := storage.NewReplicatedDisk(storage.NewMemoryDisk(), []storage.Disk{storage.NewMemoryDisk(), storage.NewMemoryDisk()}, storage.ReplicatedOptions{
		RequireAllReplicasOnWrite: true,
		ReadFallbackToReplicas:    true,
	})
	if err != nil {
		return ShowcaseReport{}, err
	}
	if _, err := replicatedDisk.Put(ctx, "audit/entry-1.json", []byte(`{"seq":1}`)); err != nil {
		return ShowcaseReport{}, err
	}

	snap := observedLocal.MetricsSnapshot()
	return ShowcaseReport{
		LocalDiskFiles:      usage.ObjectCount,
		CASUniqueBlobs:      casDisk.UniqueBlobCount(),
		EncryptedRoundTrip:  string(decPlain) == "zero-dependency-aes-256-gcm",
		QuotaUsedBytes:      usage.UsedBytes,
		RetainedVersions:    len(versions),
		SyncedCopied:        syncRep.Copied,
		HTTPRangeStatusCode: rec.Code,
		S3PresignedVerified: resp.StatusCode == http.StatusOK,
		WebDAVVerified:      string(davOut) == "Master Services Agreement v1",
		TieredHotHits:       tieredDisk.Stats().HotHits,
		ReplicatedWrites:    replicatedDisk.Stats().ReplicaWrites,
		ObservedOps:         snap.TotalOps,
		Metrics:             snap,
	}, nil
}

func main() {
	dirFlag := flag.String("dir", "", "optional directory for LocalDisk storage")
	flag.Parse()

	workDir := *dirFlag
	if workDir == "" {
		tmp, err := os.MkdirTemp("", "rawgo-fs-showcase-*")
		if err != nil {
			fmt.Fprintf(os.Stderr, "failed to create temp dir: %v\n", err)
			os.Exit(1)
		}
		defer os.RemoveAll(tmp)
		workDir = tmp
	}

	report, err := runShowcase(workDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(report)
}
