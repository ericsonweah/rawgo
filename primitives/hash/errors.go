package hash

import (
	"errors"
	"fmt"
)

// Sentinel errors returned by rawgo-hash operations.
var (
	// ErrUnsupportedAlgorithm indicates an unknown or unsupported hash algorithm identifier.
	ErrUnsupportedAlgorithm = errors.New("hash: unsupported algorithm")

	// ErrLegacyAlgorithmDisabled indicates a weak/legacy algorithm (MD5 or SHA-1) was
	// requested without explicitly enabling AllowLegacy in Options.
	ErrLegacyAlgorithmDisabled = errors.New("hash: legacy algorithm (MD5/SHA-1) is disabled by default; set Options.AllowLegacy=true for non-security compatibility")

	// ErrDigestMismatch indicates a computed digest or MAC did not match the expected value.
	ErrDigestMismatch = errors.New("hash: digest verification mismatch")

	// ErrInvalidDigestFormat indicates a formatted digest string (prefixed, hex, base64, or SRI) is malformed.
	ErrInvalidDigestFormat = errors.New("hash: invalid encoded digest format")

	// ErrInvalidOutputLength indicates an invalid output length for an extendable-output function (XOF) or KDF.
	ErrInvalidOutputLength = errors.New("hash: invalid output byte length")

	// ErrInvalidKeyLength indicates a cryptographic key or salt is empty, too short, or exceeds algorithm bounds.
	ErrInvalidKeyLength = errors.New("hash: invalid key or salt length")

	// ErrEmptyPassword indicates an empty password was supplied when non-empty passwords are required.
	ErrEmptyPassword = errors.New("hash: password cannot be empty")

	// ErrPasswordTooLong indicates a password exceeds the configured maximum byte length (DoS protection).
	ErrPasswordTooLong = errors.New("hash: password exceeds maximum allowed byte length")

	// ErrInvalidPasswordHash indicates a stored password hash string is malformed or uses unsupported parameters.
	ErrInvalidPasswordHash = errors.New("hash: malformed or unsupported password hash")

	// ErrUnsafeWorkFactor indicates password hashing or KDF work factors fall outside safe minimum/maximum bounds.
	ErrUnsafeWorkFactor = errors.New("hash: work factor parameters outside safe bounds")

	// ErrWebhookSignatureInvalid indicates a webhook signature header is missing, malformed, or failed MAC verification.
	ErrWebhookSignatureInvalid = errors.New("hash: invalid webhook signature")

	// ErrWebhookExpired indicates a webhook timestamp is outside the allowed replay-protection tolerance window.
	ErrWebhookExpired = errors.New("hash: webhook timestamp outside tolerance window")

	// ErrSymlinkDisallowed indicates a symbolic link was encountered when SymlinkPolicy is SymlinkReject.
	ErrSymlinkDisallowed = errors.New("hash: symbolic link encountered under SymlinkReject policy")

	// ErrPathTraversal indicates a manifest or directory path attempted to escape the root directory.
	ErrPathTraversal = errors.New("hash: relative path escapes root directory")

	// ErrLimitExceeded indicates a stream, file, or directory exceeded configured byte or file count limits.
	ErrLimitExceeded = errors.New("hash: input size or file count limit exceeded")
)

// VerificationError provides structured context when a digest, file, or manifest verification fails.
type VerificationError struct {
	Target    string
	Algorithm string
	Reason    string
	Err       error
}

func (e *VerificationError) Error() string {
	if e.Target != "" {
		return fmt.Sprintf("hash: verification failed for %q (%s): %s", e.Target, e.Algorithm, e.Reason)
	}
	return fmt.Sprintf("hash: verification failed (%s): %s", e.Algorithm, e.Reason)
}

func (e *VerificationError) Unwrap() error {
	if e.Err != nil {
		return e.Err
	}
	return ErrDigestMismatch
}
