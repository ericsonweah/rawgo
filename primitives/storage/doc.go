// Package storage (rawgo-fs) provides a cohesive, zero-third-party-dependency,
// production-grade filesystem and storage primitive for Go applications and the
// RawGo ecosystem.
//
// Architectural Pillars:
//
//   - Unified Multi-Disk Abstraction & Mount Manager: Disk interface implemented by
//     LocalDisk (root-contained OS filesystem with atomic temp-file writes and
//     configurable symlink containment policy), MemoryDisk (concurrent in-memory store),
//     CASDisk (SHA-256 content-addressable storage with reference counting and O(1)
//     copy/move), S3Disk (native AWS Signature Version 4 HTTP object storage client with
//     configurable retry/backoff and pre-signed GET/PUT URLs), WebDAVDisk (RFC 4918
//     WebDAV client with PROPFIND/PROPPATCH/MKCOL/COPY/MOVE/LOCK/UNLOCK), and
//     MountManager for cross-disk streaming CopyAcross, MoveAcross, and incremental SyncDisk.
//   - RFC 4918 WebDAV Server (WebDAVServer): Exposes any Disk over HTTP/HTTPS with
//     Class 1 & Class 2 locking (OPTIONS, GET, HEAD, PUT, DELETE, MKCOL, COPY, MOVE,
//     PROPFIND Depth 0/1/infinity, PROPPATCH custom dead properties, LOCK, UNLOCK).
//   - Composable Decorator & Topology Pipelines: EncryptedDisk (AES-256-GCM + HKDF-SHA256
//     with normalized virtual path bound as AAD), CompressedDisk (transparent gzip),
//     QuotaDisk (byte, object-count, and single-file size quotas), VersionedDisk
//     (immutable object revision history with restore and retention pruning),
//     ObservedDisk (structured operation telemetry and latency hooks), PrefixDisk
//     (multi-tenant chroot sub-filesystem), ReadOnlyDisk (immutable write guard),
//     TieredDisk (hot L1 cache + cold L2 origin with read-through population), and
//     ReplicatedDisk (primary + multi-replica write fanout, failover reads, and RepairReplica).
//   - Rich Filesystem Operations: Put, PutStream, Get, GetStream, Append, Touch,
//     Chmod, Chtimes, Equal (streaming comparison), Stat, Exists, Missing, Copy, Move,
//     Delete, DeleteMany, DeleteByPrefix, MakeDirectory, DeleteDirectory, ListContents,
//     ListPaginated (cursor pagination), Glob, WalkFiltered, SyncDisk, ApplyLifecyclePolicy,
//     and standard library io/fs.FS compatibility.
//   - Streaming HTTP Delivery & Multipart Uploads: Zero-full-file-buffering HTTP 206
//     Partial Content byte-range streaming (ServeDiskRange, ServeRange), owner-isolated
//     Storage catalog with magic-byte MIME allowlist enforcement, chunked multipart
//     uploads with stale-upload cleanup, HMAC-SHA256 signed upload/download URLs, and
//     Zip-Slip-protected archive packaging/extraction.
//
// Complete Primitive Independence:
//
// This module uses only the Go standard library and contains zero third-party or
// sibling RawGo dependencies. It works identically in standalone Go programs and
// when composed into RawGo MVC.
package storage
