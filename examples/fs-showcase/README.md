# `examples/fs-showcase` — Standalone `rawgo-fs` (`github.com/ericsonweah/rawgo/primitives/storage`) Showcase

Demonstrates `rawgo-fs` (`github.com/ericsonweah/rawgo/primitives/storage` `v0.3.0`) in a plain Go application **without** importing `github.com/ericsonweah/rawgo/mvc` or any other RawGo primitive:

1. **Composable Disk Pipeline**: `LocalDisk` wrapped in `ObservedDisk` -> `QuotaDisk` -> `VersionedDisk`.
2. **CAS Deduplication & Envelope Encryption**: `CASDisk` (SHA-256 content-addressable storage) and `EncryptedDisk` (`AES-256-GCM` + `HKDF-SHA256` with path `AAD`).
3. **Incremental Cross-Disk Synchronization**: `SyncDisk` mirroring objects from `LocalDisk` to `MemoryDisk`.
4. **Zero-Buffering HTTP `206 Partial Content` Streaming**: `ServeDiskRange` seeking and streaming a 64-byte slice directly from disk.
5. **Native AWS Signature Version 4 (`S3Disk`)**: Uploading and verifying a presigned GET download against `TestS3Server`.
6. **RFC 4918 WebDAV Server & Client + Composite Topologies**: `WebDAVServer` + `WebDAVDisk` wrapped in `PrefixDisk` (`tenants/acme`) + `TieredDisk` (hot L1 cache + cold L2 WebDAV origin) + `ReplicatedDisk` (primary + 2 replicas).

## Verification

```sh
cd examples/fs-showcase
GOWORK=off go test -v ./...
GOWORK=off go run .
```
