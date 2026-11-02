# `rawgo.local/primitives/storage`

Standalone, zero-dependency root-contained file storage and upload processor primitive for Go.

## Capabilities

- **Containment & Path Traversal Protection**: Rejects `..`, directory separators, hidden dot-files, and control characters (`ErrPathTraversal`).
- **Content Sniffing & Size Bounds**: Sniffs magic bytes via `http.DetectContentType` against an explicit MIME allowlist (`ErrDisallowedMIMEType`) and enforces `MaxFileSize` (`ErrFileTooLarge`).
- **Atomic Writes & Cleanup**: Streams to temporary files while computing SHA-256 digests and removes temp files immediately on interrupted transfers or errors.
- **Owner & Role Authorization**: `OpenForUser` and `DeleteForUser` enforce ownership checks (`ErrAccessDenied`).

## Isolated Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
```
