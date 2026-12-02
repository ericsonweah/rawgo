package rpc

import (
	"bytes"
	"compress/gzip"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
	"unicode/utf8"
)

// Built-in wire Codec IDs.
const (
	CodecIDJSON   uint8 = 1
	CodecIDBinary uint8 = 2
)

// Canonical HTTP Content-Type values for RawGo-RPC codecs.
const (
	ContentTypeRPCJSON   = "application/vnd.rawgo.rpc+json"
	ContentTypeJSON      = "application/json"
	ContentTypeRPCBinary = "application/vnd.rawgo.rpc+bin"
	ContentTypeOctet     = "application/octet-stream"
)

// Validator may be implemented by request or response structs to enforce domain invariants
// automatically during decoding (request) and before encoding (response).
type Validator interface {
	Validate() error
}

// Codec encodes and decodes RPC request and response payloads.
type Codec interface {
	ID() uint8
	Name() string
	ContentType() string
	Marshal(v any) ([]byte, error)
	Unmarshal(data []byte, v any) error
}

// JSONCodec implements Codec using UTF-8 JSON with trailing-token rejection and optional
// DisallowUnknownFields enforcement.
type JSONCodec struct {
	DisallowUnknownFields bool
}

// NewJSONCodec returns the default additive-compatible JSONCodec (unknown fields ignored
// so minor contract versions can add optional fields without breaking older peers).
func NewJSONCodec() *JSONCodec {
	return &JSONCodec{DisallowUnknownFields: false}
}

// NewStrictJSONCodec returns a JSONCodec that rejects unknown JSON fields.
func NewStrictJSONCodec() *JSONCodec {
	return &JSONCodec{DisallowUnknownFields: true}
}

func (c *JSONCodec) ID() uint8           { return CodecIDJSON }
func (c *JSONCodec) Name() string        { return "json" }
func (c *JSONCodec) ContentType() string { return ContentTypeRPCJSON }

var jsonEncodeBufPool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 256))
	},
}

func (c *JSONCodec) Marshal(v any) ([]byte, error) {
	if v == nil {
		return []byte("null"), nil
	}
	if raw, ok := v.([]byte); ok {
		if len(raw) == 0 {
			return []byte("null"), nil
		}
		if json.Valid(raw) {
			return append([]byte(nil), raw...), nil
		}
	}
	buf := jsonEncodeBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	if err != nil {
		if buf.Cap() <= 64*1024 {
			jsonEncodeBufPool.Put(buf)
		}
		return nil, err
	}
	trimmed := bytes.TrimRight(buf.Bytes(), "\n")
	out := make([]byte, len(trimmed))
	copy(out, trimmed)
	if buf.Cap() <= 64*1024 {
		jsonEncodeBufPool.Put(buf)
	}
	return out, nil
}

func (c *JSONCodec) Unmarshal(data []byte, v any) error {
	if v == nil {
		return nil
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil
	}
	if !utf8.Valid(trimmed) {
		return errors.New("invalid UTF-8 in JSON payload")
	}
	if rawPtr, ok := v.(*[]byte); ok {
		if !json.Valid(trimmed) {
			return errors.New("invalid JSON syntax in raw payload")
		}
		*rawPtr = append([]byte(nil), trimmed...)
		return nil
	}
	if c == nil || !c.DisallowUnknownFields {
		return json.Unmarshal(trimmed, v)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	// Ensure no trailing tokens or concatenated JSON objects exist after the root value.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("unexpected trailing JSON data after root value")
		}
		return fmt.Errorf("trailing data after JSON value: %w", err)
	}
	return nil
}

// BinaryCodec implements Codec for raw []byte, encoding.BinaryMarshaler / BinaryUnmarshaler,
// and deterministic binary/JSON fallback.
type BinaryCodec struct{}

// NewBinaryCodec returns a BinaryCodec instance.
func NewBinaryCodec() *BinaryCodec {
	return &BinaryCodec{}
}

func (c *BinaryCodec) ID() uint8           { return CodecIDBinary }
func (c *BinaryCodec) Name() string        { return "binary" }
func (c *BinaryCodec) ContentType() string { return ContentTypeRPCBinary }

func (c *BinaryCodec) Marshal(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	switch val := v.(type) {
	case []byte:
		return append([]byte(nil), val...), nil
	case *[]byte:
		if val == nil {
			return nil, nil
		}
		return append([]byte(nil), (*val)...), nil
	case encoding.BinaryMarshaler:
		return val.MarshalBinary()
	default:
		return json.Marshal(v)
	}
}

func (c *BinaryCodec) Unmarshal(data []byte, v any) error {
	if v == nil {
		return nil
	}
	switch dst := v.(type) {
	case *[]byte:
		*dst = append([]byte(nil), data...)
		return nil
	case encoding.BinaryUnmarshaler:
		return dst.UnmarshalBinary(data)
	default:
		if len(data) == 0 {
			return nil
		}
		return json.Unmarshal(data, v)
	}
}

// CodecRegistry manages registered Codecs by ID, Name, and HTTP Content-Type.
type CodecRegistry struct {
	mu      sync.RWMutex
	byID    map[uint8]Codec
	byName  map[string]Codec
	byCType map[string]Codec
}

// NewCodecRegistry creates a CodecRegistry pre-populated with JSONCodec and BinaryCodec.
func NewCodecRegistry() *CodecRegistry {
	cr := &CodecRegistry{
		byID:    make(map[uint8]Codec),
		byName:  make(map[string]Codec),
		byCType: make(map[string]Codec),
	}
	_ = cr.Register(NewJSONCodec())
	_ = cr.Register(NewBinaryCodec())
	cr.byCType[ContentTypeJSON] = cr.byID[CodecIDJSON]
	cr.byCType[ContentTypeOctet] = cr.byID[CodecIDBinary]
	return cr
}

// Register adds or replaces a Codec in the registry.
func (cr *CodecRegistry) Register(c Codec) error {
	if c == nil {
		return errors.New("rpc: cannot register nil Codec")
	}
	if c.ID() == 0 || strings.TrimSpace(c.Name()) == "" {
		return errors.New("rpc: Codec must have non-zero ID and non-empty Name")
	}
	cr.mu.Lock()
	defer cr.mu.Unlock()
	cr.byID[c.ID()] = c
	cr.byName[strings.ToLower(strings.TrimSpace(c.Name()))] = c
	if ct := strings.ToLower(strings.TrimSpace(strings.Split(c.ContentType(), ";")[0])); ct != "" {
		cr.byCType[ct] = c
	}
	return nil
}

// ByID resolves a Codec by its wire CodecID.
func (cr *CodecRegistry) ByID(id uint8) (Codec, bool) {
	cr.mu.RLock()
	defer cr.mu.RUnlock()
	c, ok := cr.byID[id]
	return c, ok
}

// ByName resolves a Codec by its logical name (e.g. "json", "binary").
func (cr *CodecRegistry) ByName(name string) (Codec, bool) {
	cr.mu.RLock()
	defer cr.mu.RUnlock()
	c, ok := cr.byName[strings.ToLower(strings.TrimSpace(name))]
	return c, ok
}

// ByContentType resolves a Codec from an HTTP Content-Type header value.
func (cr *CodecRegistry) ByContentType(contentType string) (Codec, bool) {
	base := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	if base == "" {
		return cr.ByID(CodecIDJSON)
	}
	cr.mu.RLock()
	defer cr.mu.RUnlock()
	c, ok := cr.byCType[base]
	return c, ok
}

// CompressGzip compresses data using standard gzip compression.
func CompressGzip(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// DecompressGzipBounded decompresses gzip data while strictly enforcing maxDecompressedBytes
// BEFORE allocating unbounded memory (defending against zip-bomb payloads).
func DecompressGzipBounded(compressed []byte, maxDecompressedBytes int) ([]byte, error) {
	if maxDecompressedBytes <= 0 {
		maxDecompressedBytes = 4 << 20
	}
	zr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, &RPCError{
			Code:    CodeProtocolError,
			Message: "invalid gzip stream: " + err.Error(),
			Cause:   ErrProtocolError,
		}
	}
	defer zr.Close()

	limited := io.LimitReader(zr, int64(maxDecompressedBytes)+1)
	out, err := io.ReadAll(limited)
	if err != nil {
		return nil, &RPCError{
			Code:    CodeProtocolError,
			Message: "corrupt gzip payload: " + err.Error(),
			Cause:   ErrProtocolError,
		}
	}
	if len(out) > maxDecompressedBytes {
		return nil, &RPCError{
			Code:    CodeMessageTooLarge,
			Message: fmt.Sprintf("decompressed payload exceeds limit of %d bytes", maxDecompressedBytes),
			Cause:   ErrMessageTooLarge,
		}
	}
	return out, nil
}

// ValidateContractType inspects a Go type at method registration time (before serving)
// to ensure it does not contain unserializable kinds (chan, func, unsafe.Pointer).
func ValidateContractType(t reflect.Type) error {
	if t == nil {
		return nil
	}
	visited := make(map[reflect.Type]bool)
	return validateTypeRecursive(t, visited)
}

func validateTypeRecursive(t reflect.Type, visited map[reflect.Type]bool) error {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if visited[t] {
		return nil
	}
	visited[t] = true

	switch t.Kind() {
	case reflect.Chan, reflect.Func, reflect.UnsafePointer, reflect.Complex64, reflect.Complex128:
		return fmt.Errorf("%w: unsupported kind %s in type %s", ErrInvalidContractType, t.Kind(), t.String())
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			if tag := f.Tag.Get("json"); tag == "-" {
				continue
			}
			if err := validateTypeRecursive(f.Type, visited); err != nil {
				return err
			}
		}
	case reflect.Slice, reflect.Array:
		return validateTypeRecursive(t.Elem(), visited)
	case reflect.Map:
		if t.Key().Kind() != reflect.String &&
			t.Key().Kind() != reflect.Int && t.Key().Kind() != reflect.Int64 &&
			t.Key().Kind() != reflect.Uint && t.Key().Kind() != reflect.Uint64 {
			return fmt.Errorf("%w: unsupported map key kind %s in %s", ErrInvalidContractType, t.Key().Kind(), t.String())
		}
		return validateTypeRecursive(t.Elem(), visited)
	}
	return nil
}

var validatorType = reflect.TypeFor[Validator]()

func typeImplementsValidator(t reflect.Type) (valImpl bool, ptrImpl bool) {
	if t == nil {
		return false, false
	}
	valImpl = t.Implements(validatorType)
	if t.Kind() != reflect.Pointer && t.Kind() != reflect.Interface {
		ptrImpl = reflect.PointerTo(t).Implements(validatorType)
	}
	return valImpl, ptrImpl
}

func runValidator(v any) error {
	if v == nil {
		return nil
	}
	if val, ok := v.(Validator); ok {
		return val.Validate()
	}
	return nil
}
