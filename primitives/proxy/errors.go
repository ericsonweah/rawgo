package proxy

import (
	"errors"
	"fmt"
)

// ErrorCode classifies proxy configuration, routing, selection, admission,
// security, and lifecycle failures.
type ErrorCode string

const (
	CodeInvalidConfig      ErrorCode = "invalid_config"
	CodeRouteConflict      ErrorCode = "route_conflict"
	CodeRouteNotFound      ErrorCode = "route_not_found"
	CodePoolNotFound       ErrorCode = "pool_not_found"
	CodeBackendNotFound    ErrorCode = "backend_not_found"
	CodeNoEligibleBackend  ErrorCode = "no_eligible_backend"
	CodeLocalOverload      ErrorCode = "local_overload"
	CodeBackendOverload    ErrorCode = "backend_overload"
	CodePolicyRejected     ErrorCode = "policy_rejected"
	CodeDestinationBlocked ErrorCode = "destination_blocked"
	CodeUpstreamFailure    ErrorCode = "upstream_failure"
	CodeUpstreamTimeout    ErrorCode = "upstream_timeout"
	CodeClientCanceled     ErrorCode = "client_canceled"
	CodeProxyDraining      ErrorCode = "proxy_draining"
	CodeProxyClosed        ErrorCode = "proxy_closed"
)

// Sentinel errors for errors.Is checks by consuming applications.
var (
	ErrInvalidConfig      = errors.New("proxy: invalid configuration")
	ErrRouteConflict      = errors.New("proxy: conflicting route definition")
	ErrRouteNotFound      = errors.New("proxy: no matching route")
	ErrPoolNotFound       = errors.New("proxy: backend pool not found")
	ErrBackendNotFound    = errors.New("proxy: backend not found")
	ErrNoEligibleBackend  = errors.New("proxy: no eligible backend available")
	ErrLocalOverload      = errors.New("proxy: admission limit exceeded")
	ErrBackendOverload    = errors.New("proxy: backend in-flight limit exceeded")
	ErrPolicyRejected     = errors.New("proxy: request rejected by policy")
	ErrDestinationBlocked = errors.New("proxy: destination blocked by security policy")
	ErrUpstreamFailure    = errors.New("proxy: upstream transport failure")
	ErrUpstreamTimeout    = errors.New("proxy: upstream request timed out")
	ErrClientCanceled     = errors.New("proxy: client canceled request")
	ErrProxyDraining      = errors.New("proxy: proxy is draining or shutting down")
	ErrProxyClosed        = errors.New("proxy: proxy is closed")
)

// Error is a structured error returned by proxy configuration, management, and forwarding APIs.
type Error struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
	RouteID string    `json:"route_id,omitempty"`
	Pool    string    `json:"pool,omitempty"`
	Backend string    `json:"backend,omitempty"`
	Cause   error     `json:"-"`
}

// Error implements the error interface.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	prefix := "proxy [" + string(e.Code) + "]"
	if e.RouteID != "" {
		prefix += " route=" + e.RouteID
	}
	if e.Pool != "" {
		prefix += " pool=" + e.Pool
	}
	if e.Backend != "" {
		prefix += " backend=" + e.Backend
	}
	if e.Cause != nil && e.Message != "" {
		return fmt.Sprintf("%s: %s: %v", prefix, e.Message, e.Cause)
	}
	if e.Message != "" {
		return fmt.Sprintf("%s: %s", prefix, e.Message)
	}
	if e.Cause != nil {
		return fmt.Sprintf("%s: %v", prefix, e.Cause)
	}
	return prefix
}

// Unwrap returns the underlying sentinel or root cause error.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func newError(code ErrorCode, sentinel error, msg string) *Error {
	return &Error{
		Code:    code,
		Message: msg,
		Cause:   sentinel,
	}
}

func wrapError(code ErrorCode, sentinel error, msg string, cause error) *Error {
	joined := sentinel
	if cause != nil && !errors.Is(cause, sentinel) {
		joined = fmt.Errorf("%w: %w", sentinel, cause)
	}
	return &Error{
		Code:    code,
		Message: msg,
		Cause:   joined,
	}
}

// Outcome classifies the final result of a proxied HTTP request for operational visibility.
type Outcome string

const (
	// OutcomeSuccess indicates an upstream 1xx/2xx/3xx response (including completed 101 upgrades).
	OutcomeSuccess Outcome = "success"
	// OutcomeUpstreamHTTPStatus indicates the upstream responded with an HTTP 4xx/5xx status code.
	OutcomeUpstreamHTTPStatus Outcome = "upstream_http_status"
	// OutcomeUpstreamFailure indicates a network dial, TLS handshake, reset, or wire framing error talking to upstream.
	OutcomeUpstreamFailure Outcome = "upstream_failure"
	// OutcomeTimeout indicates a dial, response-header, idle-stream, or total-request deadline expired.
	OutcomeTimeout Outcome = "timeout"
	// OutcomeClientDisconnect indicates the downstream client closed the connection or canceled the request context.
	OutcomeClientDisconnect Outcome = "client_disconnect"
	// OutcomeNoEligibleBackend indicates no healthy, non-draining backend with available capacity existed in the pool.
	OutcomeNoEligibleBackend Outcome = "no_eligible_backend"
	// OutcomeLocalOverload indicates the proxy's global active-request or admission-queue limit was reached, or the proxy is draining.
	OutcomeLocalOverload Outcome = "local_overload"
	// OutcomePolicyRejected indicates the request was rejected by security, method, host, path, destination, or selector policy.
	OutcomePolicyRejected Outcome = "policy_rejected"
	// OutcomeRouteNotFound indicates no configured route matched the incoming request.
	OutcomeRouteNotFound Outcome = "route_not_found"
)
