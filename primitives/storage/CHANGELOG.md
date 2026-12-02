# Changelog — `github.com/ericsonweah/rawgo/primitives/storage` (`rawgo-fs`)

## `v0.4.0` (2026-12-02)

### Added
- Standalone static `CGO_ENABLED=0` CLI (`cmd/rawgo-storage`, `RunCLI`) with `self-test [--json]` including an in-process S3 mock.

### Fixed
- `S3Disk.GetVerified` performs a single streaming `GET` (previously downloaded each object twice).
- `S3Disk.GetStream` and `CompressedDisk.GetStream` stream directly instead of buffering whole objects in memory.
- `SymlinkDeny` is now enforced by `LocalDisk.FS()` and `LocalDisk.ListContents`.
- Removed the two import-time `func init()` GF(2^8) table builders (`erasure_raid.go`, `reedsolomon_scrub.go`); both now share compile-time `gf256Exp`/`gf256Log` literals (`gf256_tables.go`), proven bit-identical by `TestGF256TablesMatchGenerator`.

### Changed
- `LocalDisk.Checksum` uses a pooled 32 KiB buffer with `io.CopyBuffer`.
- Renamed `v040_s3_verified_and_vhost*.go` -> `s3_sigv4_and_vhost*.go`.

## `v0.3.0` (2026-11-07)

### Added
- **RFC 4918 WebDAV Server (`WebDAVServer`)**: Exposes any `storage.Disk` (`LocalDisk`, `MemoryDisk`, `CASDisk`, `S3Disk`, `EncryptedDisk`, `TieredDisk`, etc.) as an RFC 4918 Class 1 & Class 2 WebDAV `http.Handler` supporting `OPTIONS` (`DAV: 1, 2`), `PROPFIND` (`Depth: 0`, `1`, `infinity`), `PROPPATCH` (`<D:set>` and `<D:remove>` dead properties), `MKCOL`, `GET`, `HEAD`, `PUT`, `DELETE`, `COPY`, `MOVE` (`Destination` & `Overwrite: T|F`), and `LOCK` / `UNLOCK` (`opaquelocktoken:...` lease manager with `If` / `Lock-Token` enforcement).
- **RFC 4918 WebDAV Client (`WebDAVDisk`)**: Implements `storage.Disk` and `io/fs.FS` over HTTP/HTTPS WebDAV endpoints with Basic/Bearer authentication, automatic parent collection creation (`MKCOL`), `PROPFIND` XML multistatus parsing, server-side `COPY`/`MOVE`, `PropPatch`, and Class 2 `Lock`/`Unlock`/`PutLocked`.
- **Composite Topology Drivers**:
  - `PrefixDisk` (`NewPrefixDisk`): Multi-tenant chroot wrapper isolating callers under a virtual subpath on any underlying `Disk`.
  - `ReadOnlyDisk` (`NewReadOnlyDisk`): Immutable write guard rejecting all mutating operations with `ErrReadOnlyDisk`.
  - `TieredDisk` (`NewTieredDisk`): Two-tier L1 hot cache + L2 cold origin storage with `ReadThroughPopulate`, `WriteThrough`, `EvictFromHot`, and `TieredStats`.
  - `ReplicatedDisk` (`NewReplicatedDisk`): Multi-backend write replication across a primary `Disk` and $N$ replicas with `ReadFallbackToReplicas`, `RepairReplica`, and `ReplicatedStats`.

## `v0.2.0` (2026-11-03)

### Added
- **Symbolic Link Containment Policy (`SymlinkPolicy`)**: `LocalDisk` now defaults to `SymlinkDeny` (rejecting any symlink along a virtual path with `ErrSymlinkEscape`) and supports `SymlinkAllowContained` (allowing symlinks whose `filepath.EvalSymlinks` target stays within `rootDir`).
- **Extended Filesystem Operations**: `Append` (`AppendableDisk`), `Touch`, `(*LocalDisk).Chmod` (stripping world-writable bits), `(*LocalDisk).Chtimes`, `Equal` (streaming 32 KiB file equality check), `ReadLines`, and `TempFile`.
- **Rich Traversal, Cursor Pagination & Synchronization**: `WalkFiltered` (`WalkFilter`), `Glob`, `ListPaginated` (`ListPageOptions`, `ListPageResult`), `DeleteMany`, `DeleteByPrefix`, and `SyncDisk` (`SyncOptions`, `SyncReport`).
- **Storage Quotas (`QuotaDisk`)**: Enforces `MaxBytes`, `MaxObjects`, and `MaxSingleFileBytes` (`ErrQuotaExceeded`) and exposes `Usage()`.
- **Object Versioning (`VersionedDisk`)**: Retains historical revisions on create/overwrite/delete with `ListVersions`, `GetVersion`, `RestoreVersion`, and `PruneVersions`.
- **Lifecycle, Retention & Temp Cleanup**: `ApplyLifecyclePolicy` (`MaxAge` TTL expiration and oldest-first `MaxTotalBytes` eviction), `(*Storage).CleanupAbandonedMultipart`, and `(*LocalDisk).CleanupStaleTempFiles`.
- **Progress Streaming, Observability & Health**: `NewProgressReader`, `ObservedDisk` (`OperationEvent`, `DiskMetricsSnapshot`), and `HealthCheck`.
- **S3 Retries & Presigned PUT**: `S3Config` now supports `MaxRetries` and `RetryBaseDelay` for transient HTTP `429`/`5xx` errors, plus `(*S3Disk).PresignPutURL`.

### Performance & Security Fixes
- `ServeDiskRange` now seeks and streams byte ranges directly from `io.ReadSeeker` streams (`LocalDisk` `*os.File` and `MemoryDisk`) using a pooled `32 KiB` buffer without reading entire files into memory.
- `SignedUploadHandler` now streams uploads directly through a bounded reader into `Storage.Put` instead of buffering the entire request body with `io.ReadAll`.
- `LocalDisk.Move` now executes an atomic `os.Rename` before falling back to copy-and-delete.
- `NormalizeVirtualPath` now rejects any path containing `..` anywhere in the string (discovered via `FuzzNormalizeVirtualPathAndFilename`).

## `v0.1.0`
- Initial multi-disk virtual filesystem (`LocalDisk`, `MemoryDisk`, `CASDisk`, `EncryptedDisk`, `CompressedDisk`, `S3Disk`, `MountManager`, `Storage`, multipart uploads, and ZIP archive helpers).
