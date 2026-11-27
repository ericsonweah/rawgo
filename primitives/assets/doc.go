// Package assets provides a zero-dependency, deployment-friendly static and
// built asset subsystem for Go applications and RawGo MVC.
//
// It covers five integrated responsibilities using only the Go standard library:
//
//  1. Safe Source Confinement & Serving: Serves assets from local OS directories
//     (with canonical root resolution, segment-by-segment symlink rejection,
//     and open-file inode/regular-file verification) and embedded or custom
//     io/fs.FS trees under an explicit URL prefix.
//  2. Reproducible Asset Preparation & Manifests: Hashes, rewrites browser
//     references (ES module static/dynamic imports and CSS @import/url()),
//     generates deterministic precompressed representations (.gz, .zz), and
//     publishes versioned manifests (rawgo-assets.v1) with source-mutation
//     detection and managed-directory ownership markers.
//  3. Distinct Content Identifiers: Strictly separates content fingerprints
//     (immutable URL tokens), HTTP entity tags (representation-specific strong
//     validators such as "<hash>" vs "<hash>-gzip"), Subresource Integrity
//     digests (W3C SRI sha256/sha384 over decoded bytes), and ReleaseIDs
//     (aggregate snapshot digests).
//  4. RFC 9110 / RFC 9111 HTTP Protocol Semantics: Evaluates Accept-Encoding
//     quality values, Vary preservation, conditional request precedence
//     (If-Match, If-Unmodified-Since, If-None-Match, If-Modified-Since),
//     If-Range, and bounded single/multi-part byte ranges across identity and
//     precompressed representations.
//  5. Predictable Deployments, Retention & Rollback: Publishes assets before
//     switching manifest pointers, swaps in-memory ReleaseSnapshots atomically
//     without disrupting in-flight requests, retains prior fingerprinted assets
//     across rolling deploys, and verifies on-disk integrity before rollback.
//
// Importing this package never starts background goroutines, opens files, or
// mutates global state. All resources are owned by explicit Source, Server,
// and Resolver instances.
package assets
