package session

import (
	"errors"
	"fmt"
)

// Sentinel errors returned by rawgo-session operations. Error messages never
// include raw session IDs, cookie payloads, or cryptographic secrets.
var (
	// ErrSessionNotFound indicates the session does not exist or has expired.
	ErrSessionNotFound = errors.New("session: not found or expired")

	// ErrInvalidSessionID indicates a malformed, oversized, or tampered session credential.
	ErrInvalidSessionID = errors.New("session: invalid session identifier")

	// ErrSessionRevoked indicates an attempt to save or use a session ID that has
	// been invalidated by logout, regeneration, or administrative revocation.
	ErrSessionRevoked = errors.New("session: session has been revoked or invalidated")

	// ErrSessionEpochRevoked indicates a session was rejected because its stamped
	// UserSecurityEpoch is older than the user's current monotonic SecurityEpoch
	// (e.g. after a password reset or credential-compromise fleet invalidation).
	ErrSessionEpochRevoked = fmt.Errorf("%w: security epoch revoked", ErrSessionRevoked)

	// ErrSessionConflict indicates a concurrent modification conflict when using
	// ConcurrencyStrictVersion.
	ErrSessionConflict = errors.New("session: concurrent modification conflict")

	// ErrSessionTooLarge indicates the session payload or key count exceeds
	// configured resource limits (MaxSessionBytes or MaxKeys).
	ErrSessionTooLarge = errors.New("session: session payload or key count exceeds limit")

	// ErrSessionFingerprintMismatch indicates the request User-Agent or client IP
	// prefix did not match the fingerprint bound to the session.
	ErrSessionFingerprintMismatch = errors.New("session: client fingerprint mismatch")

	// ErrCookieTooLarge indicates an encrypted stateless session cookie exceeds
	// the 4096-byte RFC 6265 browser budget.
	ErrCookieTooLarge = errors.New("session: encrypted cookie payload exceeds 4096 bytes")

	// ErrRecentAuthRequired indicates step-up re-authentication is required for a
	// sensitive operation.
	ErrRecentAuthRequired = errors.New("session: recent authentication required")

	// ErrHeaderAlreadyWritten indicates a cookie-emitting session transition
	// (creation, regeneration, destruction, or stateless update) was attempted
	// after HTTP response headers were already sent.
	ErrHeaderAlreadyWritten = errors.New("session: cannot emit Set-Cookie after HTTP response headers have been written")

	// ErrStoreUnavailable indicates the backing storage returned an I/O or
	// connectivity failure distinct from an absent session.
	ErrStoreUnavailable = errors.New("session: backing store unavailable or failed")

	// ErrInvalidCSRFToken indicates a missing or invalid session-bound CSRF token.
	ErrInvalidCSRFToken = errors.New("session: invalid or missing CSRF token")

	// ErrUnsupportedValue indicates a value could not be serialized into the session.
	ErrUnsupportedValue = errors.New("session: unsupported or unserializable session value")
)
