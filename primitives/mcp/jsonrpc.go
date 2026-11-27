package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// JSONRPCVersion is the required JSON-RPC wire protocol version string.
const JSONRPCVersion = "2.0"

// DefaultMaxMessageBytes bounds individual JSON-RPC payloads (4 MiB) when a
// transport or server configuration leaves MaxMessageBytes <= 0.
const DefaultMaxMessageBytes = 4 << 20

// Standard JSON-RPC 2.0 and Model Context Protocol error codes.
const (
	CodeParseError       = -32700
	CodeInvalidRequest   = -32600
	CodeMethodNotFound   = -32601
	CodeInvalidParams    = -32602
	CodeInternalError    = -32603
	CodeResourceNotFound = -32002
	CodeNotInitialized   = -32003
)

// ErrMessageTooLarge indicates a message exceeded MaxMessageBytes.
var ErrMessageTooLarge = errors.New("mcp: message exceeds maximum allowed byte size")

type idKind uint8

const (
	idNone idKind = iota
	idNull
	idString
	idInt
)

// ID represents a JSON-RPC 2.0 request/response identifier (string, integer, or null).
// Fractional numbers, booleans, arrays, and objects are rejected per JSON-RPC 2.0 and MCP.
type ID struct {
	kind idKind
	str  string
	num  int64
}

// StringID constructs a string-valued JSON-RPC ID.
func StringID(s string) ID {
	return ID{kind: idString, str: s}
}

// IntID constructs an integer-valued JSON-RPC ID.
func IntID(n int64) ID {
	return ID{kind: idInt, num: n}
}

// NullID returns an explicit JSON null ID (used only in error responses when the request ID could not be determined).
func NullID() ID {
	return ID{kind: idNull}
}

// IsZero reports whether the ID is unset.
func (id ID) IsZero() bool {
	return id.kind == idNone
}

// IsNull reports whether the ID is an explicit JSON null.
func (id ID) IsNull() bool {
	return id.kind == idNull
}

// IsValidRequestID reports whether id is a valid non-null MCP request ID (string or integer).
func (id ID) IsValidRequestID() bool {
	return id.kind == idString || id.kind == idInt
}

// Key returns a collision-free canonical key for correlating requests and responses.
func (id ID) Key() string {
	switch id.kind {
	case idString:
		return "s:" + id.str
	case idInt:
		return "i:" + strconv.FormatInt(id.num, 10)
	case idNull:
		return "null"
	default:
		return ""
	}
}

// String returns a human-readable representation of the ID.
func (id ID) String() string {
	switch id.kind {
	case idString:
		return id.str
	case idInt:
		return strconv.FormatInt(id.num, 10)
	case idNull:
		return "null"
	default:
		return ""
	}
}

// MarshalJSON encodes the ID as a JSON string, integer, or null.
func (id ID) MarshalJSON() ([]byte, error) {
	switch id.kind {
	case idString:
		return json.Marshal(id.str)
	case idInt:
		return []byte(strconv.FormatInt(id.num, 10)), nil
	case idNull, idNone:
		return []byte("null"), nil
	default:
		return nil, fmt.Errorf("mcp: unsupported id kind %d", id.kind)
	}
}

// UnmarshalJSON decodes a JSON string, exact integer, or null into ID.
func (id *ID) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return errors.New("mcp: empty json-rpc id")
	}
	if bytes.Equal(trimmed, []byte("null")) {
		*id = ID{kind: idNull}
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*id = ID{kind: idString, str: s}
		return nil
	}
	if (trimmed[0] >= '0' && trimmed[0] <= '9') || trimmed[0] == '-' {
		// Reject fractional or exponent notation; JSON-RPC/MCP IDs must be exact integers.
		for _, b := range trimmed {
			if b == '.' || b == 'e' || b == 'E' {
				return errors.New("mcp: fractional json-rpc id is not allowed")
			}
		}
		n, err := strconv.ParseInt(string(trimmed), 10, 64)
		if err != nil {
			return fmt.Errorf("mcp: invalid integer json-rpc id: %w", err)
		}
		*id = ID{kind: idInt, num: n}
		return nil
	}
	return errors.New("mcp: json-rpc id must be string, integer, or null")
}

// Error represents a JSON-RPC 2.0 error object and implements the Go error interface.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// NewError creates a new JSON-RPC Error.
func NewError(code int, message string, data ...any) *Error {
	e := &Error{Code: code, Message: message}
	if len(data) > 0 {
		e.Data = data[0]
	}
	return e
}

// Error implements the standard error interface.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("mcp rpc error (%d): %s", e.Code, e.Message)
}

// Request is a JSON-RPC 2.0 request message expecting a Response.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      ID              `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// NewRequest constructs a JSON-RPC 2.0 Request marshaling params if non-nil.
func NewRequest(id ID, method string, params any) (*Request, error) {
	if !id.IsValidRequestID() {
		return nil, errors.New("mcp: request requires a string or integer id")
	}
	if method == "" {
		return nil, errors.New("mcp: request method must not be empty")
	}
	raw, err := marshalOptionalParams(params)
	if err != nil {
		return nil, err
	}
	return &Request{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Method:  method,
		Params:  raw,
	}, nil
}

// Notification is a JSON-RPC 2.0 notification message (no ID, no response).
type Notification struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// NewNotification constructs a JSON-RPC 2.0 Notification marshaling params if non-nil.
func NewNotification(method string, params any) (*Notification, error) {
	if method == "" {
		return nil, errors.New("mcp: notification method must not be empty")
	}
	raw, err := marshalOptionalParams(params)
	if err != nil {
		return nil, err
	}
	return &Notification{
		JSONRPC: JSONRPCVersion,
		Method:  method,
		Params:  raw,
	}, nil
}

// Response is a JSON-RPC 2.0 response message containing either Result or Error.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      ID              `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// MarshalJSON ensures Result is emitted as `{}` or explicit value when Error is nil,
// and never emits both Result and Error simultaneously per JSON-RPC 2.0.
func (r Response) MarshalJSON() ([]byte, error) {
	ver := r.JSONRPC
	if ver == "" {
		ver = JSONRPCVersion
	}
	id := r.ID
	if id.IsZero() {
		id = NullID()
	}
	if r.Error != nil {
		return json.Marshal(struct {
			JSONRPC string `json:"jsonrpc"`
			ID      ID     `json:"id"`
			Error   *Error `json:"error"`
		}{
			JSONRPC: ver,
			ID:      id,
			Error:   r.Error,
		})
	}
	res := r.Result
	if len(res) == 0 {
		res = json.RawMessage("{}")
	}
	return json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      ID              `json:"id"`
		Result  json.RawMessage `json:"result"`
	}{
		JSONRPC: ver,
		ID:      id,
		Result:  res,
	})
}

// NewResultResponse constructs a successful JSON-RPC 2.0 Response.
func NewResultResponse(id ID, result any) (*Response, error) {
	var raw json.RawMessage
	if result == nil {
		raw = json.RawMessage("{}")
	} else if rm, ok := result.(json.RawMessage); ok {
		raw = rm
	} else {
		b, err := json.Marshal(result)
		if err != nil {
			return nil, err
		}
		raw = b
	}
	return &Response{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Result:  raw,
	}, nil
}

// NewErrorResponse constructs a failed JSON-RPC 2.0 Response.
func NewErrorResponse(id ID, rpcErr *Error) *Response {
	if id.IsZero() {
		id = NullID()
	}
	return &Response{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Error:   rpcErr,
	}
}

func marshalOptionalParams(params any) (json.RawMessage, error) {
	if params == nil {
		return nil, nil
	}
	if rm, ok := params.(json.RawMessage); ok {
		if len(rm) == 0 {
			return nil, nil
		}
		return rm, nil
	}
	b, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	return b, nil
}

type decodedKind uint8

const (
	kindInvalid decodedKind = iota
	kindRequest
	kindNotification
	kindResponse
)

type decodedItem struct {
	kind   decodedKind
	req    *Request
	notif  *Notification
	resp   *Response
	errRsp *Response
}

type decodedPayload struct {
	isBatch  bool
	items    []decodedItem
	fatalErr *Response
}

// decodePayload parses a single JSON-RPC 2.0 message or a JSON-RPC 2.0 batch array,
// strictly enforcing maxBytes before decoding.
func decodePayload(raw []byte, maxBytes int) decodedPayload {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxMessageBytes
	}
	if len(raw) > maxBytes {
		return decodedPayload{
			fatalErr: NewErrorResponse(NullID(), NewError(CodeInvalidRequest, ErrMessageTooLarge.Error())),
		}
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return decodedPayload{
			fatalErr: NewErrorResponse(NullID(), NewError(CodeParseError, "empty json-rpc payload")),
		}
	}

	if trimmed[0] == '[' {
		var elements []json.RawMessage
		if err := json.Unmarshal(trimmed, &elements); err != nil {
			return decodedPayload{
				fatalErr: NewErrorResponse(NullID(), NewError(CodeParseError, "invalid json-rpc batch: "+err.Error())),
			}
		}
		if len(elements) == 0 {
			return decodedPayload{
				fatalErr: NewErrorResponse(NullID(), NewError(CodeInvalidRequest, "json-rpc batch must not be empty")),
			}
		}
		items := make([]decodedItem, 0, len(elements))
		for _, elem := range elements {
			items = append(items, decodeSingleObject(elem))
		}
		return decodedPayload{isBatch: true, items: items}
	}

	if trimmed[0] != '{' {
		// Check whether it is even valid JSON to pick ParseError vs InvalidRequest per JSON-RPC 2.0.
		var v any
		if err := json.Unmarshal(trimmed, &v); err != nil {
			return decodedPayload{
				fatalErr: NewErrorResponse(NullID(), NewError(CodeParseError, "invalid json: "+err.Error())),
			}
		}
		return decodedPayload{
			fatalErr: NewErrorResponse(NullID(), NewError(CodeInvalidRequest, "json-rpc message must be an object or batch array")),
		}
	}

	item := decodeSingleObject(trimmed)
	return decodedPayload{isBatch: false, items: []decodedItem{item}}
}

func decodeSingleObject(raw []byte) decodedItem {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return decodedItem{
			kind:   kindInvalid,
			errRsp: NewErrorResponse(NullID(), NewError(CodeInvalidRequest, "empty batch item")),
		}
	}
	if trimmed[0] != '{' {
		var v any
		if err := json.Unmarshal(trimmed, &v); err != nil {
			return decodedItem{
				kind:   kindInvalid,
				errRsp: NewErrorResponse(NullID(), NewError(CodeParseError, "invalid json: "+err.Error())),
			}
		}
		return decodedItem{
			kind:   kindInvalid,
			errRsp: NewErrorResponse(NullID(), NewError(CodeInvalidRequest, "json-rpc message must be an object")),
		}
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return decodedItem{
			kind:   kindInvalid,
			errRsp: NewErrorResponse(NullID(), NewError(CodeParseError, "invalid json object: "+err.Error())),
		}
	}

	// Parse ID early if present so any Invalid Request error preserves it when valid.
	var parsedID ID
	rawID, hasID := fields["id"]
	if hasID {
		if err := json.Unmarshal(rawID, &parsedID); err != nil {
			return decodedItem{
				kind:   kindInvalid,
				errRsp: NewErrorResponse(NullID(), NewError(CodeInvalidRequest, err.Error())),
			}
		}
	}

	rawVer, hasVer := fields["jsonrpc"]
	if !hasVer {
		return decodedItem{
			kind:   kindInvalid,
			errRsp: NewErrorResponse(parsedID, NewError(CodeInvalidRequest, "missing jsonrpc field")),
		}
	}
	var ver string
	if err := json.Unmarshal(rawVer, &ver); err != nil || ver != JSONRPCVersion {
		return decodedItem{
			kind:   kindInvalid,
			errRsp: NewErrorResponse(parsedID, NewError(CodeInvalidRequest, "jsonrpc version must be \"2.0\"")),
		}
	}

	rawMethod, hasMethod := fields["method"]
	rawResult, hasResult := fields["result"]
	rawErr, hasErr := fields["error"]

	if hasMethod && (hasResult || hasErr) {
		return decodedItem{
			kind:   kindInvalid,
			errRsp: NewErrorResponse(parsedID, NewError(CodeInvalidRequest, "message cannot contain both method and result/error")),
		}
	}

	if hasMethod {
		var method string
		if err := json.Unmarshal(rawMethod, &method); err != nil || method == "" {
			return decodedItem{
				kind:   kindInvalid,
				errRsp: NewErrorResponse(parsedID, NewError(CodeInvalidRequest, "method must be a non-empty string")),
			}
		}
		rawParams, hasParams := fields["params"]
		if hasParams && len(bytes.TrimSpace(rawParams)) > 0 {
			pt := bytes.TrimSpace(rawParams)
			if pt[0] != '{' && pt[0] != '[' && !bytes.Equal(pt, []byte("null")) {
				return decodedItem{
					kind:   kindInvalid,
					errRsp: NewErrorResponse(parsedID, NewError(CodeInvalidRequest, "params must be structured object or array")),
				}
			}
			if bytes.Equal(pt, []byte("null")) {
				rawParams = nil
			}
		}
		if !hasID {
			return decodedItem{
				kind: kindNotification,
				notif: &Notification{
					JSONRPC: JSONRPCVersion,
					Method:  method,
					Params:  rawParams,
				},
			}
		}
		if !parsedID.IsValidRequestID() {
			return decodedItem{
				kind:   kindInvalid,
				errRsp: NewErrorResponse(NullID(), NewError(CodeInvalidRequest, "request id must not be null")),
			}
		}
		return decodedItem{
			kind: kindRequest,
			req: &Request{
				JSONRPC: JSONRPCVersion,
				ID:      parsedID,
				Method:  method,
				Params:  rawParams,
			},
		}
	}

	if hasResult || hasErr {
		if !hasID {
			return decodedItem{
				kind:   kindInvalid,
				errRsp: NewErrorResponse(NullID(), NewError(CodeInvalidRequest, "response must contain an id")),
			}
		}
		if hasResult && hasErr {
			return decodedItem{
				kind:   kindInvalid,
				errRsp: NewErrorResponse(parsedID, NewError(CodeInvalidRequest, "response cannot contain both result and error")),
			}
		}
		resp := &Response{
			JSONRPC: JSONRPCVersion,
			ID:      parsedID,
		}
		if hasErr {
			var rpcErr Error
			if err := json.Unmarshal(rawErr, &rpcErr); err != nil {
				return decodedItem{
					kind:   kindInvalid,
					errRsp: NewErrorResponse(parsedID, NewError(CodeInvalidRequest, "invalid error object: "+err.Error())),
				}
			}
			resp.Error = &rpcErr
		} else {
			resp.Result = rawResult
		}
		return decodedItem{
			kind: kindResponse,
			resp: resp,
		}
	}

	return decodedItem{
		kind:   kindInvalid,
		errRsp: NewErrorResponse(parsedID, NewError(CodeInvalidRequest, "json-rpc object missing method, result, or error")),
	}
}

// readBoundedLine reads one '\n'-delimited frame from br without allowing
// unbounded allocation when a frame exceeds maxBytes.
func readBoundedLine(br *bufio.Reader, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxMessageBytes
	}
	var buf []byte
	exceeded := false
	for {
		chunk, err := br.ReadSlice('\n')
		if !exceeded {
			if len(buf)+len(chunk) > maxBytes+2 { // +2 allows trailing \r\n within bound
				exceeded = true
				buf = nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if exceeded {
					return nil, ErrMessageTooLarge
				}
				if len(buf) > 0 {
					trimmed := bytes.TrimRight(buf, "\r\n")
					if len(trimmed) > maxBytes {
						return nil, ErrMessageTooLarge
					}
					return trimmed, nil
				}
			}
			return nil, err
		}
		if exceeded {
			return nil, ErrMessageTooLarge
		}
		trimmed := bytes.TrimRight(buf, "\r\n")
		if len(trimmed) > maxBytes {
			return nil, ErrMessageTooLarge
		}
		return trimmed, nil
	}
}
