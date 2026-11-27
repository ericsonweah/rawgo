package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// ErrorCode is the stable numeric and symbolic error category for RawGo-RPC.
type ErrorCode uint16

const (
	CodeOK                 ErrorCode = 0
	CodeInvalidArgument    ErrorCode = 1
	CodeUnknownMethod      ErrorCode = 2
	CodeUnsupportedVersion ErrorCode = 3
	CodeUnsupportedCodec   ErrorCode = 4
	CodeUnauthenticated    ErrorCode = 5
	CodePermissionDenied   ErrorCode = 6
	CodeNotFound           ErrorCode = 7
	CodeConflict           ErrorCode = 8
	CodeMessageTooLarge    ErrorCode = 9
	CodeResourceExhausted  ErrorCode = 10
	CodeCanceled           ErrorCode = 11
	CodeDeadlineExceeded   ErrorCode = 12
	CodeProtocolError      ErrorCode = 13
	CodeUnavailable        ErrorCode = 14
	CodeInternal           ErrorCode = 15
)

// String returns the canonical machine-readable symbolic name of the ErrorCode.
func (c ErrorCode) String() string {
	switch c {
	case CodeOK:
		return "OK"
	case CodeInvalidArgument:
		return "INVALID_ARGUMENT"
	case CodeUnknownMethod:
		return "UNKNOWN_METHOD"
	case CodeUnsupportedVersion:
		return "UNSUPPORTED_VERSION"
	case CodeUnsupportedCodec:
		return "UNSUPPORTED_CODEC"
	case CodeUnauthenticated:
		return "UNAUTHENTICATED"
	case CodePermissionDenied:
		return "PERMISSION_DENIED"
	case CodeNotFound:
		return "NOT_FOUND"
	case CodeConflict:
		return "CONFLICT"
	case CodeMessageTooLarge:
		return "MESSAGE_TOO_LARGE"
	case CodeResourceExhausted:
		return "RESOURCE_EXHAUSTED"
	case CodeCanceled:
		return "CANCELED"
	case CodeDeadlineExceeded:
		return "DEADLINE_EXCEEDED"
	case CodeProtocolError:
		return "PROTOCOL_ERROR"
	case CodeUnavailable:
		return "UNAVAILABLE"
	case CodeInternal:
		return "INTERNAL"
	default:
		return fmt.Sprintf("UNKNOWN_CODE_%d", uint16(c))
	}
}

// ParseErrorCode parses a symbolic name (e.g. "INVALID_ARGUMENT") into an ErrorCode.
func ParseErrorCode(s string) (ErrorCode, bool) {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "OK", "0":
		return CodeOK, true
	case "INVALID_ARGUMENT", "1":
		return CodeInvalidArgument, true
	case "UNKNOWN_METHOD", "UNIMPLEMENTED", "2":
		return CodeUnknownMethod, true
	case "UNSUPPORTED_VERSION", "3":
		return CodeUnsupportedVersion, true
	case "UNSUPPORTED_CODEC", "4":
		return CodeUnsupportedCodec, true
	case "UNAUTHENTICATED", "5":
		return CodeUnauthenticated, true
	case "PERMISSION_DENIED", "6":
		return CodePermissionDenied, true
	case "NOT_FOUND", "7":
		return CodeNotFound, true
	case "CONFLICT", "8":
		return CodeConflict, true
	case "MESSAGE_TOO_LARGE", "PAYLOAD_TOO_LARGE", "9":
		return CodeMessageTooLarge, true
	case "RESOURCE_EXHAUSTED", "OVERLOADED", "RATE_LIMITED", "10":
		return CodeResourceExhausted, true
	case "CANCELED", "CANCELLED", "11":
		return CodeCanceled, true
	case "DEADLINE_EXCEEDED", "TIMEOUT", "12":
		return CodeDeadlineExceeded, true
	case "PROTOCOL_ERROR", "13":
		return CodeProtocolError, true
	case "UNAVAILABLE", "14":
		return CodeUnavailable, true
	case "INTERNAL", "15":
		return CodeInternal, true
	default:
		return CodeInternal, false
	}
}

// HTTPStatus maps an ErrorCode to its canonical HTTP status code for the HTTP transport mapping.
func (c ErrorCode) HTTPStatus() int {
	switch c {
	case CodeOK:
		return http.StatusOK
	case CodeInvalidArgument:
		return http.StatusBadRequest
	case CodeUnknownMethod:
		return http.StatusNotFound
	case CodeUnsupportedVersion:
		return http.StatusNotAcceptable
	case CodeUnsupportedCodec:
		return http.StatusUnsupportedMediaType
	case CodeUnauthenticated:
		return http.StatusUnauthorized
	case CodePermissionDenied:
		return http.StatusForbidden
	case CodeNotFound:
		return http.StatusNotFound
	case CodeConflict:
		return http.StatusConflict
	case CodeMessageTooLarge:
		return http.StatusRequestEntityTooLarge
	case CodeResourceExhausted:
		return http.StatusTooManyRequests
	case CodeCanceled:
		return 499 // Client Closed Request
	case CodeDeadlineExceeded:
		return http.StatusGatewayTimeout
	case CodeProtocolError:
		return http.StatusBadRequest
	case CodeUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

// ErrorCodeFromHTTPStatus maps an HTTP status code when a response lacks a valid RPC error envelope.
func ErrorCodeFromHTTPStatus(status int) ErrorCode {
	switch status {
	case http.StatusOK, http.StatusCreated, http.StatusAccepted, http.StatusNoContent:
		return CodeOK
	case http.StatusBadRequest:
		return CodeInvalidArgument
	case http.StatusUnauthorized:
		return CodeUnauthenticated
	case http.StatusForbidden:
		return CodePermissionDenied
	case http.StatusNotFound:
		return CodeUnknownMethod
	case http.StatusMethodNotAllowed:
		return CodeProtocolError
	case http.StatusNotAcceptable:
		return CodeUnsupportedVersion
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return CodeDeadlineExceeded
	case http.StatusConflict:
		return CodeConflict
	case http.StatusRequestEntityTooLarge, http.StatusRequestHeaderFieldsTooLarge:
		return CodeMessageTooLarge
	case http.StatusUnsupportedMediaType:
		return CodeUnsupportedCodec
	case http.StatusTooManyRequests:
		return CodeResourceExhausted
	case 499:
		return CodeCanceled
	case http.StatusBadGateway, http.StatusServiceUnavailable:
		return CodeUnavailable
	default:
		return CodeInternal
	}
}

// MarshalJSON encodes ErrorCode as its canonical symbolic string (e.g. "INVALID_ARGUMENT").
func (c ErrorCode) MarshalJSON() ([]byte, error) {
	return json.Marshal(c.String())
}

// UnmarshalJSON decodes ErrorCode from either its symbolic string or uint16 numeric value.
func (c *ErrorCode) UnmarshalJSON(data []byte) error {
	var str string
	if err := json.Unmarshal(data, &str); err == nil {
		if parsed, ok := ParseErrorCode(str); ok {
			*c = parsed
			return nil
		}
		return fmt.Errorf("rpc: unknown error code %q", str)
	}
	var num uint16
	if err := json.Unmarshal(data, &num); err == nil {
		if num <= uint16(CodeInternal) {
			*c = ErrorCode(num)
			return nil
		}
		return fmt.Errorf("rpc: out-of-range numeric error code %d", num)
	}
	return fmt.Errorf("rpc: invalid error code JSON %s", string(data))
}

// CallOutcome classifies the execution certainty of a completed or failed RPC call.
type CallOutcome string

const (
	// OutcomeNotDispatched indicates the call failed before any request bytes were
	// transmitted to the server handler (or the server explicitly rejected the call
	// before admission). The remote handler definitely did not execute.
	OutcomeNotDispatched CallOutcome = "not_dispatched"

	// OutcomeAcknowledged indicates the server returned a complete, protocol-valid
	// RPC response (either a success payload or a deterministic RPC error).
	OutcomeAcknowledged CallOutcome = "acknowledged"

	// OutcomeUncertain indicates request bytes were written (partially or fully) to
	// the transport, or the call was admitted, and then the connection broke, timed
	// out, or was canceled before a response arrived. Whether the remote handler
	// executed or committed side effects is unknown.
	OutcomeUncertain CallOutcome = "uncertain"
)

// Sentinel errors for idiomatic inspection with errors.Is.
var (
	ErrInvalidArgument             = errors.New("rpc: invalid argument")
	ErrUnknownMethod               = errors.New("rpc: unknown service or method")
	ErrUnsupportedVersion          = errors.New("rpc: unsupported contract or wire version")
	ErrUnsupportedCodec            = errors.New("rpc: unsupported codec or content encoding")
	ErrUnauthenticated             = errors.New("rpc: unauthenticated")
	ErrPermissionDenied            = errors.New("rpc: permission denied")
	ErrNotFound                    = errors.New("rpc: resource not found")
	ErrConflict                    = errors.New("rpc: conflict")
	ErrMessageTooLarge             = errors.New("rpc: message or header exceeds size limit")
	ErrResourceExhausted           = errors.New("rpc: resource exhausted or overloaded")
	ErrCanceled                    = errors.New("rpc: call canceled")
	ErrDeadlineExceeded            = errors.New("rpc: call deadline exceeded")
	ErrProtocolError               = errors.New("rpc: wire protocol violation")
	ErrUnavailable                 = errors.New("rpc: service or transport unavailable")
	ErrInternal                    = errors.New("rpc: internal error")
	ErrUncertainOutcome            = errors.New("rpc: uncertain execution outcome after dispatch")
	ErrDuplicateMethod             = errors.New("rpc: duplicate service method version registration")
	ErrInvalidRegistration         = errors.New("rpc: invalid service or method registration")
	ErrInvalidContractType         = errors.New("rpc: unsupported request or response contract type")
	ErrRegistrationFrozen          = errors.New("rpc: registry is frozen and cannot accept new methods")
	ErrServerDraining              = errors.New("rpc: server is draining and rejecting new calls")
	ErrServerClosed                = errors.New("rpc: server is closed")
	ErrClientClosed                = errors.New("rpc: client is closed")
	ErrIdempotencyConflict         = errors.New("rpc: idempotency key reused with conflicting payload")
	ErrIdempotencyInFlight         = errors.New("rpc: duplicate idempotent call already in flight")
	ErrInsecureTransportDisallowed = errors.New("rpc: plaintext transport disallowed in production mode")
	ErrReplayDetected              = errors.New("rpc: request authentication nonce replay detected")
	ErrClockSkewExceeded           = errors.New("rpc: request authentication timestamp outside allowed skew")
	ErrDuplicateMetadataKey        = errors.New("rpc: duplicate metadata key in wire header block")
	ErrInvalidMetadata             = errors.New("rpc: invalid metadata key or value")
	ErrTruncatedFrame              = errors.New("rpc: truncated wire frame")
	ErrCRCMismatch                 = errors.New("rpc: wire frame CRC32C checksum mismatch")
)

func sentinelForCode(code ErrorCode) error {
	switch code {
	case CodeInvalidArgument:
		return ErrInvalidArgument
	case CodeUnknownMethod:
		return ErrUnknownMethod
	case CodeUnsupportedVersion:
		return ErrUnsupportedVersion
	case CodeUnsupportedCodec:
		return ErrUnsupportedCodec
	case CodeUnauthenticated:
		return ErrUnauthenticated
	case CodePermissionDenied:
		return ErrPermissionDenied
	case CodeNotFound:
		return ErrNotFound
	case CodeConflict:
		return ErrConflict
	case CodeMessageTooLarge:
		return ErrMessageTooLarge
	case CodeResourceExhausted:
		return ErrResourceExhausted
	case CodeCanceled:
		return ErrCanceled
	case CodeDeadlineExceeded:
		return ErrDeadlineExceeded
	case CodeProtocolError:
		return ErrProtocolError
	case CodeUnavailable:
		return ErrUnavailable
	case CodeInternal:
		return ErrInternal
	default:
		return nil
	}
}

// WireErrorEnvelope is the canonical JSON wire representation of an RPC error payload
// when FlagError is set in a binary FrameResponse or returned by an HTTP RPC endpoint.
type WireErrorEnvelope struct {
	Code              ErrorCode         `json:"code"`
	CodeNum           uint16            `json:"code_num"`
	Message           string            `json:"message"`
	Service           string            `json:"service,omitempty"`
	Method            string            `json:"method,omitempty"`
	Version           string            `json:"version,omitempty"`
	CorrelationID     string            `json:"correlation_id,omitempty"`
	Outcome           CallOutcome       `json:"outcome,omitempty"`
	RetryableHint     bool              `json:"retryable_hint,omitempty"`
	RetryAfterMillis  int64             `json:"retry_after_ms,omitempty"`
	SupportedVersions []string          `json:"supported_versions,omitempty"`
	Details           map[string]string `json:"details,omitempty"`
}

// RPCError is the structured Go error returned by client invocations and producible by
// server handlers and interceptors. It supports errors.Is and errors.As.
type RPCError struct {
	Code              ErrorCode
	Message           string
	Service           string
	Method            string
	Version           string
	CallID            uint64
	CorrelationID     string
	Outcome           CallOutcome
	RetryableHint     bool
	RetryAfter        time.Duration
	SupportedVersions []string
	Details           map[string]string
	Cause             error
}

// Error returns a formatted, human-readable description of the RPCError.
func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	var target string
	if e.Service != "" && e.Method != "" {
		target = e.Service + "/" + e.Method
		if e.Version != "" {
			target += "@" + e.Version
		}
	} else if e.Service != "" {
		target = e.Service
	}
	outcomeStr := ""
	if e.Outcome != "" {
		outcomeStr = " (" + string(e.Outcome) + ")"
	}
	if target != "" {
		return fmt.Sprintf("rpc [%s] %s%s: %s", target, e.Code.String(), outcomeStr, e.Message)
	}
	return fmt.Sprintf("rpc %s%s: %s", e.Code.String(), outcomeStr, e.Message)
}

// Unwrap returns the underlying Cause error.
func (e *RPCError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// Is enables errors.Is matching against category sentinels, context errors, and ErrUncertainOutcome.
func (e *RPCError) Is(target error) bool {
	if e == nil || target == nil {
		return false
	}
	if target == ErrUncertainOutcome && e.Outcome == OutcomeUncertain {
		return true
	}
	if s := sentinelForCode(e.Code); s != nil && target == s {
		return true
	}
	if e.Code == CodeCanceled && target == context.Canceled {
		return true
	}
	if e.Code == CodeDeadlineExceeded && target == context.DeadlineExceeded {
		return true
	}
	return false
}

// ToWireEnvelope converts an RPCError into a safe WireErrorEnvelope.
func (e *RPCError) ToWireEnvelope() WireErrorEnvelope {
	if e == nil {
		return WireErrorEnvelope{Code: CodeOK, CodeNum: uint16(CodeOK)}
	}
	var details map[string]string
	if len(e.Details) > 0 {
		details = make(map[string]string, len(e.Details))
		for k, v := range e.Details {
			if IsSensitiveMetadataKey(k) {
				details[k] = "[REDACTED]"
			} else {
				details[k] = v
			}
		}
	}
	var supVers []string
	if len(e.SupportedVersions) > 0 {
		supVers = append([]string(nil), e.SupportedVersions...)
	}
	return WireErrorEnvelope{
		Code:              e.Code,
		CodeNum:           uint16(e.Code),
		Message:           e.Message,
		Service:           e.Service,
		Method:            e.Method,
		Version:           e.Version,
		CorrelationID:     e.CorrelationID,
		Outcome:           e.Outcome,
		RetryableHint:     e.RetryableHint,
		RetryAfterMillis:  e.RetryAfter.Milliseconds(),
		SupportedVersions: supVers,
		Details:           details,
	}
}

// ErrorFromWireEnvelope reconstructs an *RPCError from a WireErrorEnvelope.
func ErrorFromWireEnvelope(env WireErrorEnvelope, callID uint64) *RPCError {
	code := env.Code
	if code == CodeOK && env.CodeNum != 0 && env.CodeNum <= uint16(CodeInternal) {
		code = ErrorCode(env.CodeNum)
	}
	if code == CodeOK {
		code = CodeInternal
	}
	outcome := env.Outcome
	if outcome == "" {
		outcome = OutcomeAcknowledged
	}
	var cause error
	if detailReason := env.Details["reason"]; detailReason == "idempotency_conflict" {
		cause = ErrIdempotencyConflict
	} else if detailReason == "idempotency_in_flight" {
		cause = ErrIdempotencyInFlight
	} else if detailReason == "stale_epoch" {
		cause = ErrStaleEpoch
	}
	return &RPCError{
		Code:              code,
		Message:           env.Message,
		Service:           env.Service,
		Method:            env.Method,
		Version:           env.Version,
		CallID:            callID,
		CorrelationID:     env.CorrelationID,
		Outcome:           outcome,
		RetryableHint:     env.RetryableHint,
		RetryAfter:        time.Duration(env.RetryAfterMillis) * time.Millisecond,
		SupportedVersions: env.SupportedVersions,
		Details:           env.Details,
		Cause:             cause,
	}
}

// NewError creates a new *RPCError with the specified code and message.
func NewError(code ErrorCode, message string) *RPCError {
	return &RPCError{
		Code:    code,
		Message: message,
	}
}

// NewErrorf creates a new *RPCError with a formatted message.
func NewErrorf(code ErrorCode, format string, args ...any) *RPCError {
	return &RPCError{
		Code:    code,
		Message: fmt.Sprintf(format, args...),
	}
}

// WrapError wraps a cause error into an *RPCError with the specified code and message.
func WrapError(code ErrorCode, message string, cause error) *RPCError {
	return &RPCError{
		Code:    code,
		Message: message,
		Cause:   cause,
	}
}

// WithDetails attaches a copy of details to the RPCError and returns it.
func (e *RPCError) WithDetails(details map[string]string) *RPCError {
	if e == nil {
		return nil
	}
	if len(details) == 0 {
		return e
	}
	if e.Details == nil {
		e.Details = make(map[string]string, len(details))
	}
	for k, v := range details {
		e.Details[k] = v
	}
	return e
}

// WithRetryable sets the advisory RetryableHint and optional RetryAfter backoff duration.
func (e *RPCError) WithRetryable(retryable bool, retryAfter time.Duration) *RPCError {
	if e == nil {
		return nil
	}
	e.RetryableHint = retryable
	e.RetryAfter = retryAfter
	return e
}

// WithOutcome sets the CallOutcome on the RPCError.
func (e *RPCError) WithOutcome(outcome CallOutcome) *RPCError {
	if e == nil {
		return nil
	}
	e.Outcome = outcome
	return e
}

// CodeOf extracts the ErrorCode from err. Returns CodeOK if err is nil, or CodeInternal if unclassified.
func CodeOf(err error) ErrorCode {
	if err == nil {
		return CodeOK
	}
	var re *RPCError
	if errors.As(err, &re) {
		return re.Code
	}
	switch {
	case errors.Is(err, ErrInvalidArgument):
		return CodeInvalidArgument
	case errors.Is(err, ErrUnknownMethod):
		return CodeUnknownMethod
	case errors.Is(err, ErrUnsupportedVersion):
		return CodeUnsupportedVersion
	case errors.Is(err, ErrUnsupportedCodec):
		return CodeUnsupportedCodec
	case errors.Is(err, ErrUnauthenticated), errors.Is(err, ErrClockSkewExceeded):
		return CodeUnauthenticated
	case errors.Is(err, ErrPermissionDenied), errors.Is(err, ErrReplayDetected):
		return CodePermissionDenied
	case errors.Is(err, ErrNotFound):
		return CodeNotFound
	case errors.Is(err, ErrConflict), errors.Is(err, ErrIdempotencyConflict), errors.Is(err, ErrIdempotencyInFlight):
		return CodeConflict
	case errors.Is(err, ErrMessageTooLarge):
		return CodeMessageTooLarge
	case errors.Is(err, ErrResourceExhausted):
		return CodeResourceExhausted
	case errors.Is(err, ErrDeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		return CodeDeadlineExceeded
	case errors.Is(err, ErrCanceled), errors.Is(err, context.Canceled):
		return CodeCanceled
	case errors.Is(err, ErrProtocolError), errors.Is(err, ErrTruncatedFrame), errors.Is(err, ErrCRCMismatch), errors.Is(err, ErrDuplicateMetadataKey), errors.Is(err, ErrInvalidMetadata):
		return CodeProtocolError
	case errors.Is(err, ErrUnavailable), errors.Is(err, ErrServerDraining), errors.Is(err, ErrServerClosed), errors.Is(err, ErrClientClosed):
		return CodeUnavailable
	default:
		return CodeInternal
	}
}

// OutcomeOf returns the CallOutcome recorded on err, or OutcomeUnknown if not present.
func OutcomeOf(err error) CallOutcome {
	if err == nil {
		return OutcomeAcknowledged
	}
	var re *RPCError
	if errors.As(err, &re) && re.Outcome != "" {
		return re.Outcome
	}
	if errors.Is(err, ErrUncertainOutcome) {
		return OutcomeUncertain
	}
	return ""
}

// IsUncertainOutcome reports whether err represents a call whose remote execution outcome is unknown.
func IsUncertainOutcome(err error) bool {
	return OutcomeOf(err) == OutcomeUncertain || errors.Is(err, ErrUncertainOutcome)
}

// IsNotDispatched reports whether err represents a call guaranteed not to have executed on the server.
func IsNotDispatched(err error) bool {
	return OutcomeOf(err) == OutcomeNotDispatched
}

// IsAcknowledged reports whether err (or nil) represents a call with an acknowledged server response.
func IsAcknowledged(err error) bool {
	return OutcomeOf(err) == OutcomeAcknowledged
}

// ClassifyServerError normalizes an error returned by a server handler or interceptor into
// a wire-safe *RPCError. Internal handler errors are scrubbed unless exposeInternal is true.
func ClassifyServerError(err error, service, method, version, corrID string, callID uint64, exposeInternal bool) *RPCError {
	if err == nil {
		return nil
	}
	var re *RPCError
	if errors.As(err, &re) {
		cp := *re
		if cp.Service == "" {
			cp.Service = service
		}
		if cp.Method == "" {
			cp.Method = method
		}
		if cp.Version == "" {
			cp.Version = version
		}
		if cp.CallID == 0 {
			cp.CallID = callID
		}
		if cp.CorrelationID == "" {
			cp.CorrelationID = corrID
		}
		if cp.Outcome == "" {
			cp.Outcome = OutcomeAcknowledged
		}
		return &cp
	}

	code := CodeOf(err)
	msg := err.Error()
	retryable := false
	switch code {
	case CodeDeadlineExceeded:
		msg = "rpc handler deadline exceeded"
	case CodeCanceled:
		msg = "rpc call canceled"
	case CodeResourceExhausted:
		retryable = true
	case CodeUnavailable:
		retryable = true
	case CodeInternal:
		if !exposeInternal {
			msg = "internal rpc server error"
		}
	}
	return &RPCError{
		Code:          code,
		Message:       msg,
		Service:       service,
		Method:        method,
		Version:       version,
		CallID:        callID,
		CorrelationID: corrID,
		Outcome:       OutcomeAcknowledged,
		RetryableHint: retryable,
		Cause:         err,
	}
}
