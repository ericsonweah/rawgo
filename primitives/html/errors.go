package html

import (
	"errors"
	"fmt"
)

// ErrorCode classifies structural, security, and resource-limit failures during HTML construction or rendering.
type ErrorCode string

const (
	CodeInvalidTagName          ErrorCode = "invalid_tag_name"
	CodeInvalidAttrName         ErrorCode = "invalid_attr_name"
	CodeVoidElementChildren     ErrorCode = "void_element_children"
	CodeUnsafeURLScheme         ErrorCode = "unsafe_url_scheme"
	CodeInlineEventBlocked      ErrorCode = "inline_event_blocked"
	CodeUnsafeStyleAttribute    ErrorCode = "unsafe_style_attribute"
	CodeUnsafeAttribute         ErrorCode = "unsafe_attribute"
	CodeUntrustedScriptContent  ErrorCode = "untrusted_script_content"
	CodeScriptBreakout          ErrorCode = "script_breakout"
	CodeUntrustedStyleContent   ErrorCode = "untrusted_style_content"
	CodeStyleBreakout           ErrorCode = "style_breakout"
	CodeInvalidComment          ErrorCode = "invalid_comment"
	CodeForeignContentViolation ErrorCode = "foreign_content_violation"
	CodeFragmentContextMismatch ErrorCode = "fragment_context_mismatch"
	CodeInvalidUTF8             ErrorCode = "invalid_utf8"
	CodeMaxDepthExceeded        ErrorCode = "max_depth_exceeded"
	CodeMaxOutputExceeded       ErrorCode = "max_output_exceeded"
	CodeMaxAttributesExceeded   ErrorCode = "max_attributes_exceeded"
	CodeMaxChildrenExceeded     ErrorCode = "max_children_exceeded"
	CodeWriteFailed             ErrorCode = "write_failed"
	CodeResponseCommitted       ErrorCode = "response_committed"
	CodeTemplateError           ErrorCode = "template_error"
)

// Sentinel errors returned by rawgo-html.
var (
	ErrInvalidTagName          = errors.New("html: invalid or disallowed tag name")
	ErrInvalidAttrName         = errors.New("html: invalid or disallowed attribute name")
	ErrVoidElementChildren     = errors.New("html: void element cannot have child nodes")
	ErrUnsafeURLScheme         = errors.New("html: unsafe or disallowed URL scheme")
	ErrInlineEventBlocked      = errors.New("html: inline event handler attribute (on*) is blocked by policy")
	ErrUnsafeStyleAttribute    = errors.New("html: unsafe CSS construct in style attribute")
	ErrUnsafeAttribute         = errors.New("html: unsafe or restricted attribute")
	ErrUntrustedScriptContent  = errors.New("html: raw text inside <script> requires JSONScript or TrustedScript")
	ErrScriptBreakout          = errors.New("html: script content contains forbidden </script or <!-- sequence")
	ErrUntrustedStyleContent   = errors.New("html: raw text inside <style> requires TrustedStyle")
	ErrStyleBreakout           = errors.New("html: style content contains forbidden </style, @import, or expression sequence")
	ErrInvalidComment          = errors.New("html: comment contains forbidden HTML5 comment sequence")
	ErrForeignContentViolation = errors.New("html: disallowed element or attribute inside foreign SVG/MathML context")
	ErrFragmentContextMismatch = errors.New("html: element requires a specific parent fragment insertion context")
	ErrInvalidUTF8             = errors.New("html: input contains invalid UTF-8 byte sequence")
	ErrMaxDepthExceeded        = errors.New("html: element nesting depth exceeds configured limit")
	ErrMaxOutputExceeded       = errors.New("html: rendered output size exceeds configured limit")
	ErrMaxAttributesExceeded   = errors.New("html: element attribute count exceeds configured limit")
	ErrMaxChildrenExceeded     = errors.New("html: element child count exceeds configured limit")
	ErrResponseCommitted       = errors.New("html: HTTP response has already been committed")
)

// RenderError provides structured diagnostic context for a rendering or validation failure.
type RenderError struct {
	Code      ErrorCode
	Path      string
	Tag       string
	Attribute string
	Message   string
	Cause     error
}

// Error implements the error interface.
func (e *RenderError) Error() string {
	if e == nil {
		return "<nil>"
	}
	loc := e.Path
	if loc == "" && e.Tag != "" {
		loc = "<" + e.Tag + ">"
	}
	if e.Attribute != "" {
		if loc != "" {
			loc += "[" + e.Attribute + "]"
		} else {
			loc = "[" + e.Attribute + "]"
		}
	}
	if loc != "" && e.Message != "" {
		return fmt.Sprintf("html [%s] at %s: %s", e.Code, loc, e.Message)
	}
	if e.Message != "" {
		return fmt.Sprintf("html [%s]: %s", e.Code, e.Message)
	}
	if e.Cause != nil {
		return fmt.Sprintf("html [%s]: %v", e.Code, e.Cause)
	}
	return fmt.Sprintf("html [%s]", e.Code)
}

// Unwrap returns the underlying sentinel or I/O error.
func (e *RenderError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func newRenderError(code ErrorCode, cause error, path, tag, attr, msg string) *RenderError {
	return &RenderError{
		Code:      code,
		Path:      path,
		Tag:       tag,
		Attribute: attr,
		Message:   msg,
		Cause:     cause,
	}
}
