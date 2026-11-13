# `github.com/ericsonweah/rawgo/primitives/storage` (`rawgo-fs` `v0.3.0`)

`rawgo-fs` (`package storage`) is RawGo's zero-third-party-dependency, production-grade filesystem and storage primitive. It works identically in standalone Go applications and when composed into RawGo MVC (`mvc.App.Storage`).

## Architectural Pillars

1. **Unified Multi-Disk Abstraction & `MountManager`**:
   - [`Disk`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go): Unified 17-method contract (`Put`, `PutStream`, `Get`, `GetStream`, `Exists`, `Missing`, `Stat`, `Copy`, `Move`, `Delete`, `MakeDirectory`, `DeleteDirectory`, `ListContents`, `Checksum`, `Size`, `LastModified`, `GetVisibility`, `SetVisibility`, `FS() fs.FS`).
   - [`LocalDisk`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go): Root-contained OS directory storage with atomic temp-file-and-rename writes, atomic `Move` (`os.Rename`), pooled `32 KiB` I/O buffers, and configurable symbolic link containment policy (`SymlinkDeny` default vs `SymlinkAllowContained`).
   - [`MemoryDisk`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go): Thread-safe concurrent in-memory storage returning `io.ReadSeeker`-capable streams.
   - [`CASDisk`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go): Content-Addressable Storage keyed by SHA-256 (`cas/<prefix>/<sha256>.blob`) with reference-counted deduplication and `O(1)` metadata-only `Copy` / `Move`.
   - [`S3Disk`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go) & [`TestS3Server`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go): Native AWS Signature Version 4 (`AWS4-HMAC-SHA256`) object storage client with configurable exponential backoff retries (`MaxRetries`, `RetryBaseDelay`), `PresignGetURL`, and `PresignPutURL`.
   - [`WebDAVDisk`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/webdav.go) & [`WebDAVServer`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/webdav.go): Full RFC 4918 Class 1 & Class 2 WebDAV server (`http.Handler` exposing any `Disk` over `OPTIONS`, `PROPFIND`, `PROPPATCH`, `MKCOL`, `GET`, `HEAD`, `PUT`, `DELETE`, `COPY`, `MOVE`, `LOCK`, `UNLOCK`) and `WebDAVDisk` client implementing `Disk` + `fs.FS` with `Lock`/`Unlock`/`PutLocked`/`PropPatch`.
   - [`MountManager`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go): Named disk registry supporting streaming `CopyAcross`, `MoveAcross`, and incremental `SyncDisk` across `LocalDisk`, `S3Disk`, `WebDAVDisk`, `CASDisk`, and composite disks.

2. **Composable Decorator & Topology Pipelines**:
   - [`EncryptedDisk`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go): Transparent `AES-256-GCM` + `HKDF-SHA256` envelope encryption binding the normalized virtual path as AEAD Additional Authenticated Data (`AAD`) to prevent cross-path ciphertext substitution.
   - [`CompressedDisk`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go): Transparent `compress/gzip` compression decorator.
   - [`QuotaDisk`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go): Enforces `MaxBytes`, `MaxObjects`, and `MaxSingleFileBytes` (`ErrQuotaExceeded`) and reports real-time `DiskUsage`.
   - [`VersionedDisk`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go): Retains immutable point-in-time revisions on create/overwrite/delete with `ListVersions`, `GetVersion`, `RestoreVersion`, and `PruneVersions`.
   - [`ObservedDisk`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go): Emits structured `OperationEvent` telemetry and maintains atomic `DiskMetricsSnapshot` counters.
   - [`PrefixDisk`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/topology.go): Multi-tenant chroot wrapper isolating operations under a virtual directory prefix on any underlying `Disk`.
   - [`ReadOnlyDisk`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/topology.go): Immutable write guard rejecting all mutating operations with `ErrReadOnlyDisk`.
   - [`TieredDisk`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/topology.go): Two-tier L1 hot cache + L2 cold origin storage with `ReadThroughPopulate`, `WriteThrough`, `EvictFromHot`, and `TieredStats`.
   - [`ReplicatedDisk`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/topology.go): Primary + multi-replica write fanout with `ReadFallbackToReplicas`, `RepairReplica`, and `ReplicatedStats`.

3. **Extended Filesystem Operations, Traversal, Pagination & Lifecycle**:
   - [`Append`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go), [`Touch`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go), [`(*LocalDisk).Chmod`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go), [`(*LocalDisk).Chtimes`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go), [`Equal`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go) (bounded 32 KiB streaming file comparison), [`ReadLines`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go), and [`TempFile`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go).
   - [`WalkFiltered`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go), [`Glob`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go), [`ListPaginated`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go) (cursor-based pagination), [`DeleteMany`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go), [`DeleteByPrefix`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go), and [`SyncDisk`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go).
   - [`ApplyLifecyclePolicy`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go) (TTL expiration + oldest-first capacity eviction), [`(*Storage).CleanupAbandonedMultipart`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go), and [`(*LocalDisk).CleanupStaleTempFiles`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/advanced_fs.go).

4. **Streaming HTTP Delivery, Multipart Uploads & ZIP Packaging**:
   - [`ServeDiskRange`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go) & [`ServeRange`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go): RFC 9110 `Range: bytes=start-end` (`206 Partial Content`, `416 Range Not Satisfiable`, `ETag` / `304 Not Modified`) streaming directly via `io.ReadSeeker` without loading full files into RAM.
   - [`Storage`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/storage.go): Owner-isolated uploads, magic-byte MIME allowlist validation, chunked multipart uploads (`InitiateMultipartUpload`, `UploadPart`, `CompleteMultipartUpload`, `AbortMultipartUpload`), and HMAC-SHA256 signed upload/download URLs (`SignUploadURL`, `SignedUploadHandler`, `SignDownloadURL`).
   - [`WriteZipArchive`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go) & [`ExtractZipArchive`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go): Zip-Slip and decompression-bomb protected ZIP archiving.

## Standalone Quick Start

```go
package main

import (
	"context"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/storage"
)

func main() {
	ctx := context.Background()
	disk, _ := storage.NewQuotaDisk(storage.NewMemoryDisk(), storage.QuotaLimits{
		MaxBytes:   10 << 20,
		MaxObjects: 100,
	})
	info, _ := disk.Put(ctx, "reports/2026/q4.txt", []byte("Q4 revenue summary"))
	fmt.Println(info.Path, info.Size, info.SHA256)
}
```

## Isolated Verification

```sh
cd primitives/storage
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off go test -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -bench=. -benchmem ./...
```
