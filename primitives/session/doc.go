// Package session provides a production-grade, 100% zero-third-party-dependency
// HTTP session management system (`rawgo-session`) built exclusively on the Go
// standard library.
//
// Core Capabilities:
//   - Complete Session Lifecycle: lazy or explicit creation, reading/writing
//     primitives and generic structs (GetTyped/SetTyped/PullTyped/RememberTyped),
//     one-time flash messages and PRG form input bags, Clear, Regenerate
//     (preserving or clearing pre-auth state while keeping original CreatedAt),
//     Reset (starting a brand-new unauthenticated session), and Destroy/Invalidate.
//   - Strict Expiration & Activity Renewal: server-enforced IdleTimeout and
//     hard AbsoluteLifetime ceilings (activity renewal never extends past the
//     initial CreatedAt + AbsoluteLifetime deadline), with configurable
//     TouchInterval to avoid redundant store writes on read-only requests.
//   - Hardened Cookie & Security Boundaries: 256-bit (32-byte / 64-hex-char)
//     crypto/rand opaque session identifiers signed with HMAC-SHA256 (with
//     PreviousSecrets rotation and transparent re-signing), or stateless
//     AES-256-GCM encrypted cookies (with HKDF-SHA256 key derivation and
//     cookie-name AAD binding). Defaults to HttpOnly=true, SameSite=Lax, Path="/",
//     host-only Domain, and explicit trusted-proxy IP extraction.
//   - Session-Bound CSRF Protection: BREACH-resistant masked session CSRF tokens
//     (Session.CSRFToken, Session.VerifyCSRFToken, Manager.CSRFMiddleware) that
//     automatically rotate across session regeneration.
//   - Concurrency & Anti-Resurrection Guarantees: monotonic session versioning
//     and revocation tombstones ensure that stale in-flight requests cannot
//     resurrect a session after Destroy, Regenerate, or bulk user revocation.
//   - Storage Backends: bounded 32-shard MemoryStore (with LRU eviction),
//     cross-process coherent FileStore (atomic temp-file rename + disk stat
//     verification), and KVStore (supporting both KVBackend and ContextKVBackend).
package session
