# `rawgo-fs` (`github.com/ericsonweah/rawgo/primitives/storage`) — Security Model & Guarantees

## 1. Lexical & Physical Path Containment (`ErrPathTraversal`)

- [`NormalizeVirtualPath`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go) and [`SanitizeFilename`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/storage.go) reject empty paths, leading/trailing slashes, backslashes (`\`), null bytes (`\x00`), ASCII control characters (`< 32` or `127`), hidden dot-segments (`.env`, `.git`), and any `..` traversal substring before touching the filesystem.
- [`LocalDisk.resolveOSPath`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go) additionally verifies `filepath.Rel(ld.rootDir, osPath)` never begins with `..`.

## 2. Symbolic Link Escape Protection (`SymlinkPolicy` & `ErrSymlinkEscape`)

- By default, [`LocalDisk`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go) enforces **`SymlinkDeny`**, inspecting every existing path segment from `rootDir` to the target path using `os.Lstat` and rejecting any symbolic link with `ErrSymlinkEscape` (which wraps `ErrPathTraversal`).
- When [`SymlinkAllowContained`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go) is explicitly enabled via `ld.SetSymlinkPolicy(storage.SymlinkAllowContained)`, symbolic links are resolved via `filepath.EvalSymlinks` and permitted **only** if the canonical target remains strictly inside `realRootDir`.

## 3. Envelope Encryption with Path-Bound AAD (`EncryptedDisk`)

- [`EncryptedDisk`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go) derives a 256-bit key via RFC 5869 `HKDF-SHA256` (`crypto/hkdf`) and encrypts each object with a fresh 96-bit `crypto/rand` nonce under `AES-256-GCM`.
- The normalized virtual path (`cleanV`) is passed as Additional Authenticated Data (`AAD`) to `aead.Seal` and `aead.Open`, preventing an attacker with write access to the backing store from swapping ciphertexts between two paths undetected.

## 4. Upload Validation, Streaming Size Enforcement & Zip-Slip Protection

- [`Storage.Put`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/storage.go) sniffs the first 512 magic bytes (`http.DetectContentType`) against an explicit MIME allowlist and aborts uploads the instant `totalWritten > maxFileSize`, removing temporary files immediately.
- [`SignedUploadHandler`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/storage.go) enforces constant-time `hmac.Equal` verification on HMAC-SHA256 upload grants and streams request bodies through a bounded reader without buffering full uploads in memory.
- [`ExtractZipArchive`](file:///Users/ericsonweah/sites/projects/GoLang/RawGo/primitives/storage/fs.go) validates every archive entry path through `NormalizeVirtualPath` (blocking Zip-Slip `../` entries) and enforces a cumulative decompressed byte cap (`maxTotalBytes`) to prevent decompression bombs.
