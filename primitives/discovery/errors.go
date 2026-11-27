package discovery

import (
	"errors"
	"fmt"
	"net/http"
)

// ErrorCode classifies discovery control-plane and resolution failures.
type ErrorCode string

const (
	CodeInvalidInput         ErrorCode = "invalid_input"
	CodeNotFound             ErrorCode = "not_found"
	CodeNoEligibleEndpoints  ErrorCode = "no_eligible_endpoints"
	CodeAlreadyRegistered    ErrorCode = "already_registered"
	CodeOwnershipConflict    ErrorCode = "ownership_conflict"
	CodeStaleGeneration      ErrorCode = "stale_generation"
	CodeStaleLease           ErrorCode = "stale_lease"
	CodeLeaseExpired         ErrorCode = "lease_expired"
	CodeCursorExpired        ErrorCode = "cursor_expired"
	CodeRegistryRestarted    ErrorCode = "registry_restarted"
	CodeWatchLagged          ErrorCode = "watch_lagged"
	CodeUnauthorized         ErrorCode = "unauthorized"
	CodeForbidden            ErrorCode = "forbidden"
	CodeResourceExhausted    ErrorCode = "resource_exhausted"
	CodeAuthorityUnavailable ErrorCode = "authority_unavailable"
	CodeStaleDataExpired     ErrorCode = "stale_data_expired"
	CodeProbeBlocked         ErrorCode = "probe_blocked"
	CodeClosed               ErrorCode = "closed"
	CodePersistenceFailure   ErrorCode = "persistence_failure"
)

// Sentinel errors for errors.Is classification.
var (
	ErrInvalidInput         = errors.New("discovery: invalid input")
	ErrNotFound             = errors.New("discovery: registration not found")
	ErrNoEligibleEndpoints  = errors.New("discovery: no eligible endpoints")
	ErrAlreadyRegistered    = errors.New("discovery: instance already registered")
	ErrOwnershipConflict    = errors.New("discovery: registration ownership conflict")
	ErrStaleGeneration      = errors.New("discovery: stale registration generation")
	ErrStaleLease           = errors.New("discovery: stale or mismatched lease token")
	ErrLeaseExpired         = errors.New("discovery: lease has expired and cannot be renewed")
	ErrCursorExpired        = errors.New("discovery: watch revision cursor expired; resynchronization required")
	ErrRegistryRestarted    = errors.New("discovery: registry authority restarted or epoch changed; resynchronization required")
	ErrWatchLagged          = errors.New("discovery: watcher lagged behind buffer capacity; resynchronization required")
	ErrUnauthorized         = errors.New("discovery: unauthenticated or invalid credentials")
	ErrForbidden            = errors.New("discovery: operation forbidden by authorization policy")
	ErrResourceExhausted    = errors.New("discovery: registry resource limit or capacity exceeded")
	ErrAuthorityUnavailable = errors.New("discovery: discovery authority unavailable")
	ErrStaleDataExpired     = errors.New("discovery: cached discovery data expired while authority unavailable")
	ErrProbeBlocked         = errors.New("discovery: probe destination blocked by security policy")
	ErrClosed               = errors.New("discovery: component is closed")
	ErrPersistenceFailure   = errors.New("discovery: persistence operation failed")
	ErrStoreLocked          = errors.New("discovery: persistence directory is locked")
)

// Error is a structured discovery error carrying a machine-readable ErrorCode,
// sentinel cause, HTTP status mapping, and retryability indicator.
type Error struct {
	Code      ErrorCode `json:"code"`
	Message   string    `json:"message"`
	Retryable bool      `json:"retryable,omitempty"`
	RegistryID string   `json:"registry_id,omitempty"`
	Epoch     uint64    `json:"epoch,omitempty"`
	Revision  uint64    `json:"revision,omitempty"`
	Cause     error     `json:"-"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return fmt.Sprintf("discovery [%s]: %s", e.Code, e.Message)
	}
	if e.Cause != nil {
		return fmt.Sprintf("discovery [%s]: %v", e.Code, e.Cause)
	}
	return fmt.Sprintf("discovery [%s]", e.Code)
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	if e.Cause != nil {
		return e.Cause
	}
	return sentinelForCode(e.Code)
}

// Is supports errors.Is matching against both *Error and package sentinel errors.
func (e *Error) Is(target error) bool {
	if e == nil {
		return target == nil
	}
	if target == e.Cause {
		return true
	}
	s := sentinelForCode(e.Code)
	return s != nil && errors.Is(s, target)
}

func newError(code ErrorCode, msg string, cause error) *Error {
	if cause == nil {
		cause = sentinelForCode(code)
	}
	return &Error{
		Code:      code,
		Message:   msg,
		Retryable: isRetryableCode(code),
		Cause:     cause,
	}
}

func sentinelForCode(code ErrorCode) error {
	switch code {
	case CodeInvalidInput:
		return ErrInvalidInput
	case CodeNotFound:
		return ErrNotFound
	case CodeNoEligibleEndpoints:
		return ErrNoEligibleEndpoints
	case CodeAlreadyRegistered:
		return ErrAlreadyRegistered
	case CodeOwnershipConflict:
		return ErrOwnershipConflict
	case CodeStaleGeneration:
		return ErrStaleGeneration
	case CodeStaleLease:
		return ErrStaleLease
	case CodeLeaseExpired:
		return ErrLeaseExpired
	case CodeCursorExpired:
		return ErrCursorExpired
	case CodeRegistryRestarted:
		return ErrRegistryRestarted
	case CodeWatchLagged:
		return ErrWatchLagged
	case CodeUnauthorized:
		return ErrUnauthorized
	case CodeForbidden:
		return ErrForbidden
	case CodeResourceExhausted:
		return ErrResourceExhausted
	case CodeAuthorityUnavailable:
		return ErrAuthorityUnavailable
	case CodeStaleDataExpired:
		return ErrStaleDataExpired
	case CodeProbeBlocked:
		return ErrProbeBlocked
	case CodeClosed:
		return ErrClosed
	case CodePersistenceFailure:
		return ErrPersistenceFailure
	default:
		return nil
	}
}

func isRetryableCode(code ErrorCode) bool {
	switch code {
	case CodeAuthorityUnavailable, CodeResourceExhausted:
		return true
	default:
		return false
	}
}

// HTTPStatusForError maps a discovery error to an idiomatic HTTP status code.
func HTTPStatusForError(err error) int {
	if err == nil {
		return http.StatusOK
	}
	var derr *Error
	if errors.As(err, &derr) {
		switch derr.Code {
		case CodeInvalidInput:
			return http.StatusBadRequest
		case CodeUnauthorized:
			return http.StatusUnauthorized
		case CodeForbidden, CodeOwnershipConflict, CodeProbeBlocked:
			return http.StatusForbidden
		case CodeNotFound, CodeNoEligibleEndpoints:
			return http.StatusNotFound
		case CodeAlreadyRegistered, CodeStaleGeneration, CodeStaleLease, CodeLeaseExpired, CodeCursorExpired, CodeRegistryRestarted:
			return http.StatusConflict
		case CodeResourceExhausted, CodeWatchLagged:
			return http.StatusTooManyRequests
		case CodeClosed, CodeAuthorityUnavailable, CodeStaleDataExpired, CodePersistenceFailure:
			return http.StatusServiceUnavailable
		}
	}
	switch {
	case errors.Is(err, ErrInvalidInput):
		return http.StatusBadRequest
	case errors.Is(err, ErrUnauthorized):
		return http.StatusUnauthorized
	case errors.Is(err, ErrForbidden), errors.Is(err, ErrOwnershipConflict), errors.Is(err, ErrProbeBlocked):
		return http.StatusForbidden
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrNoEligibleEndpoints):
		return http.StatusNotFound
	case errors.Is(err, ErrAlreadyRegistered), errors.Is(err, ErrStaleGeneration), errors.Is(err, ErrStaleLease), errors.Is(err, ErrLeaseExpired), errors.Is(err, ErrCursorExpired), errors.Is(err, ErrRegistryRestarted):
		return http.StatusConflict
	case errors.Is(err, ErrResourceExhausted), errors.Is(err, ErrWatchLagged):
		return http.StatusTooManyRequests
	default:
		return http.StatusServiceUnavailable
	}
}
