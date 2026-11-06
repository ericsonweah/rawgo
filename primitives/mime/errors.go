package mime

import (
	"errors"
	"fmt"
)

// Version is the semantic version of rawgo-mime.
const Version = "v0.1.0"

// Sentinel errors for errors.Is classification.
var (
	ErrInvalidMediaType        = errors.New("mime: invalid media type syntax")
	ErrInvalidParameter        = errors.New("mime: invalid media type parameter")
	ErrDuplicateParameter      = errors.New("mime: duplicate media type parameter")
	ErrUnknownMediaType        = errors.New("mime: unknown media type")
	ErrHeaderInjection         = errors.New("mime: header value contains CR, LF, NUL, or forbidden control character")
	ErrInvalidDisposition      = errors.New("mime: invalid Content-Disposition header")
	ErrUnsafeFilename          = errors.New("mime: unsafe or empty filename")
	ErrUnsupportedCharset      = errors.New("mime: unsupported character set")
	ErrInvalidEncodedWord      = errors.New("mime: invalid RFC 2047 encoded-word")
	ErrInvalidAcceptHeader     = errors.New("mime: malformed Accept header")
	ErrNotAcceptable           = errors.New("mime: no representation matches Accept header (406)")
	ErrUnsupportedMediaType    = errors.New("mime: unsupported request Content-Type (415)")
	ErrPolicyRejected          = errors.New("mime: content rejected by security policy")
	ErrTypeConflict            = errors.New("mime: declared, filename, and detected media types conflict")
	ErrInvalidBoundary         = errors.New("mime: invalid multipart boundary")
	ErrMultipartMalformed      = errors.New("mime: malformed multipart stream")
	ErrMultipartTruncated      = errors.New("mime: unexpected EOF in multipart stream")
	ErrMaxPartsExceeded        = errors.New("mime: multipart part count limit exceeded")
	ErrMaxDepthExceeded        = errors.New("mime: multipart nesting depth limit exceeded")
	ErrMaxHeaderBytesExceeded  = errors.New("mime: multipart header size or count limit exceeded")
	ErrMaxPartBytesExceeded    = errors.New("mime: multipart part byte limit exceeded")
	ErrMaxTotalBytesExceeded   = errors.New("mime: total input byte limit exceeded")
	ErrMaxDecodedBytesExceeded = errors.New("mime: cumulative decoded byte limit exceeded")
	ErrInvalidTransferEncoding = errors.New("mime: unsupported or invalid Content-Transfer-Encoding")
	ErrTransferDecodeFailed    = errors.New("mime: failed to decode Content-Transfer-Encoding payload")
)

// ErrorCode provides a machine-readable classification code on *Error.
type ErrorCode string

const (
	CodeInvalidMediaType        ErrorCode = "INVALID_MEDIA_TYPE"
	CodeInvalidParameter        ErrorCode = "INVALID_PARAMETER"
	CodeDuplicateParameter      ErrorCode = "DUPLICATE_PARAMETER"
	CodeUnknownMediaType        ErrorCode = "UNKNOWN_MEDIA_TYPE"
	CodeHeaderInjection         ErrorCode = "HEADER_INJECTION"
	CodeInvalidDisposition      ErrorCode = "INVALID_DISPOSITION"
	CodeUnsafeFilename          ErrorCode = "UNSAFE_FILENAME"
	CodeUnsupportedCharset      ErrorCode = "UNSUPPORTED_CHARSET"
	CodeInvalidEncodedWord      ErrorCode = "INVALID_ENCODED_WORD"
	CodeInvalidAcceptHeader     ErrorCode = "INVALID_ACCEPT_HEADER"
	CodeNotAcceptable           ErrorCode = "NOT_ACCEPTABLE"
	CodeUnsupportedMediaType    ErrorCode = "UNSUPPORTED_MEDIA_TYPE"
	CodePolicyRejected          ErrorCode = "POLICY_REJECTED"
	CodeTypeConflict            ErrorCode = "TYPE_CONFLICT"
	CodeInvalidBoundary         ErrorCode = "INVALID_BOUNDARY"
	CodeMultipartMalformed      ErrorCode = "MULTIPART_MALFORMED"
	CodeMultipartTruncated      ErrorCode = "MULTIPART_TRUNCATED"
	CodeMaxPartsExceeded        ErrorCode = "MAX_PARTS_EXCEEDED"
	CodeMaxDepthExceeded        ErrorCode = "MAX_DEPTH_EXCEEDED"
	CodeMaxHeaderBytesExceeded  ErrorCode = "MAX_HEADER_BYTES_EXCEEDED"
	CodeMaxPartBytesExceeded    ErrorCode = "MAX_PART_BYTES_EXCEEDED"
	CodeMaxTotalBytesExceeded   ErrorCode = "MAX_TOTAL_BYTES_EXCEEDED"
	CodeMaxDecodedBytesExceeded ErrorCode = "MAX_DECODED_BYTES_EXCEEDED"
	CodeInvalidTransferEncoding ErrorCode = "INVALID_TRANSFER_ENCODING"
	CodeTransferDecodeFailed    ErrorCode = "TRANSFER_DECODE_FAILED"
)

// Error is the structured diagnostic error returned by rawgo-mime operations.
// It supports both errors.Is (against sentinel errors) and errors.As.
type Error struct {
	Code    ErrorCode
	Op      string
	Header  string
	Detail  string
	Wrapped error
}

func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Header != "" {
		return fmt.Sprintf("mime [%s] %s (%s): %s", e.Code, e.Op, e.Header, e.Detail)
	}
	return fmt.Sprintf("mime [%s] %s: %s", e.Code, e.Op, e.Detail)
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Wrapped
}

func newError(code ErrorCode, sentinel error, op, header, detail string) error {
	if detail == "" && sentinel != nil {
		detail = sentinel.Error()
	}
	return &Error{
		Code:    code,
		Op:      op,
		Header:  header,
		Detail:  detail,
		Wrapped: sentinel,
	}
}
