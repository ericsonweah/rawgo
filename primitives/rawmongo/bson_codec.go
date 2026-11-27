// Provenance: First-party RawGo BSON 1.1 implementation incorporated from primitives/bson/codec.go
// and maintained independently within github.com/ericsonweah/rawgo/primitives/rawmongo per AGENTS.md.
package rawmongo

import (
	"encoding"
	"encoding/binary"
	"fmt"
	"math"
	"math/big"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Marshaler is implemented by types that serialize themselves as complete BSON 1.1 documents.
type Marshaler interface {
	MarshalBSON() ([]byte, error)
}

// Unmarshaler is implemented by types that deserialize themselves from complete BSON 1.1 documents.
type Unmarshaler interface {
	UnmarshalBSON([]byte) error
}

// ValueMarshaler is implemented by types that serialize themselves as an arbitrary BSON element (type + payload).
type ValueMarshaler interface {
	MarshalBSONValue() (Type, []byte, error)
}

// ValueUnmarshaler is implemented by types that deserialize themselves from an arbitrary BSON element (type + payload).
type ValueUnmarshaler interface {
	UnmarshalBSONValue(Type, []byte) error
}

// EncodeContext carries limits and registry references into custom ValueCodec implementations.
type EncodeContext struct {
	Limits   Limits
	Registry *Registry
	MinSize  bool
}

// DecodeContext carries limits and registry references into custom ValueCodec implementations.
type DecodeContext struct {
	Limits   Limits
	Registry *Registry
	Truncate bool
}

// ValueCodec defines a pluggable custom serializer/deserializer registered on a Registry.
type ValueCodec interface {
	EncodeValue(ctx EncodeContext, val reflect.Value) (Type, []byte, error)
	DecodeValue(ctx DecodeContext, rv RawValue, dst reflect.Value) error
}

// ValueCodecFuncs adapts plain encode/decode functions into a ValueCodec.
type ValueCodecFuncs struct {
	Encode func(ctx EncodeContext, val reflect.Value) (Type, []byte, error)
	Decode func(ctx DecodeContext, rv RawValue, dst reflect.Value) error
}

// EncodeValue implements ValueCodec.
func (f ValueCodecFuncs) EncodeValue(ctx EncodeContext, val reflect.Value) (Type, []byte, error) {
	return f.Encode(ctx, val)
}

// DecodeValue implements ValueCodec.
func (f ValueCodecFuncs) DecodeValue(ctx DecodeContext, rv RawValue, dst reflect.Value) error {
	return f.Decode(ctx, rv, dst)
}

// Registry stores custom ValueCodec registrations keyed by exact Go reflect.Type.
// Registry is safe for concurrent reads and writes across goroutines.
type Registry struct {
	hasCodecs atomic.Bool
	mu        sync.RWMutex
	codecs    map[reflect.Type]ValueCodec
}

// NewRegistry creates an empty, thread-safe custom codec Registry.
func NewRegistry() *Registry {
	return &Registry{
		codecs: make(map[reflect.Type]ValueCodec),
	}
}

// RegisterTypeCodec associates exact Go type t with codec. Panics only if t or codec is nil.
func (r *Registry) RegisterTypeCodec(t reflect.Type, codec ValueCodec) {
	if t == nil || codec == nil {
		panic("bson: RegisterTypeCodec requires non-nil reflect.Type and ValueCodec")
	}
	r.mu.Lock()
	r.codecs[t] = codec
	r.hasCodecs.Store(true)
	r.mu.Unlock()
}

// Lookup returns the registered ValueCodec for t, if any.
func (r *Registry) Lookup(t reflect.Type) (ValueCodec, bool) {
	if r == nil || !r.hasCodecs.Load() {
		return nil, false
	}
	r.mu.RLock()
	c, ok := r.codecs[t]
	r.mu.RUnlock()
	return c, ok
}

// DefaultRegistry is the default codec registry used by package-level Marshal/Unmarshal calls.
var DefaultRegistry = NewRegistry()

var (
	marshalerType       = reflect.TypeFor[Marshaler]()
	unmarshalerType     = reflect.TypeFor[Unmarshaler]()
	valMarshalerType    = reflect.TypeFor[ValueMarshaler]()
	valUnmarshalerType  = reflect.TypeFor[ValueUnmarshaler]()
	textMarshalerType   = reflect.TypeFor[encoding.TextMarshaler]()
	textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()

	timeType       = reflect.TypeFor[time.Time]()
	urlType        = reflect.TypeFor[url.URL]()
	rawType        = reflect.TypeFor[Raw]()
	rawValType     = reflect.TypeFor[RawValue]()
	dType          = reflect.TypeFor[D]()
	eType          = reflect.TypeFor[E]()
	mType          = reflect.TypeFor[M]()
	aType          = reflect.TypeFor[A]()
	oidType        = reflect.TypeFor[ObjectID]()
	dec128Type     = reflect.TypeFor[Decimal128]()
	dateTimeType   = reflect.TypeFor[DateTime]()
	tsType         = reflect.TypeFor[Timestamp]()
	binaryType     = reflect.TypeFor[Binary]()
	uuidType       = reflect.TypeFor[UUID]()
	regexType      = reflect.TypeFor[Regex]()
	jsType         = reflect.TypeFor[JavaScript]()
	cwsType        = reflect.TypeFor[CodeWithScope]()
	symbolType     = reflect.TypeFor[Symbol]()
	dbPtrType      = reflect.TypeFor[DBPointer]()
	undefType      = reflect.TypeFor[Undefined]()
	nullType       = reflect.TypeFor[Null]()
	minKeyType      = reflect.TypeFor[MinKey]()
	maxKeyType      = reflect.TypeFor[MaxKey]()
	byteSliceType   = reflect.TypeFor[[]byte]()
	stringSliceType = reflect.TypeFor[[]string]()
)

// Marshal serializes val into a newly allocated BSON 1.1 document byte slice using
// DefaultLimits() and DefaultRegistry.
//
// Top-level val must represent a document (struct, *struct, D, M, map[string]V, Raw, or Marshaler).
// To serialize standalone scalars or arrays, use MarshalValue.
func Marshal(val any) ([]byte, error) {
	return MarshalWithOptions(val, DefaultLimits(), DefaultRegistry)
}

// MarshalWithOptions serializes val into a BSON 1.1 document using custom Limits and Registry.
func MarshalWithOptions(val any, limits Limits, reg *Registry) ([]byte, error) {
	bp := acquireEncodeBuf()
	out, err := MarshalAppendWithOptions(*bp, val, limits, reg)
	if err != nil {
		*bp = out[:0]
		releaseEncodeBuf(bp)
		return nil, err
	}
	res := make([]byte, len(out))
	copy(res, out)
	*bp = out[:0]
	releaseEncodeBuf(bp)
	return res, nil
}

// MarshalAppend appends the BSON 1.1 document encoding of val onto dst using DefaultLimits() and DefaultRegistry.
func MarshalAppend(dst []byte, val any) ([]byte, error) {
	return MarshalAppendWithOptions(dst, val, DefaultLimits(), DefaultRegistry)
}

var encStatePool = sync.Pool{
	New: func() any {
		return &encState{}
	},
}

func acquireEncState(dst []byte, lim Limits, reg *Registry) *encState {
	enc := encStatePool.Get().(*encState)
	enc.w = newWireWriter(dst, lim)
	enc.lim = lim
	enc.reg = reg
	enc.ptrCount = 0
	return enc
}

func releaseEncState(enc *encState) {
	enc.w.buf = nil
	enc.reg = nil
	enc.ptrCount = 0
	if len(enc.ptrHeap) > 0 {
		clear(enc.ptrHeap)
	}
	encStatePool.Put(enc)
}

// MarshalAppendWithOptions appends the BSON 1.1 document encoding of val onto dst.
func MarshalAppendWithOptions(dst []byte, val any, limits Limits, reg *Registry) ([]byte, error) {
	if val == nil {
		return nil, ErrNonDocumentValue
	}
	if reg == nil {
		reg = DefaultRegistry
	}
	lim := limits.normalized()
	enc := acquireEncState(dst, lim, reg)
	defer releaseEncState(enc)

	// Concrete fast paths avoiding reflection for common dynamic BSON representations.
	switch v := val.(type) {
	case Raw:
		if err := v.ValidateWithLimits(lim); err != nil {
			return nil, err
		}
		enc.w.buf = append(enc.w.buf, v...)
		return enc.w.buf, nil
	case D:
		if err := enc.encodeD(v, 0); err != nil {
			return nil, err
		}
		return enc.w.buf, nil
	case *D:
		if v == nil {
			return nil, ErrNonDocumentValue
		}
		if err := enc.encodeD(*v, 0); err != nil {
			return nil, err
		}
		return enc.w.buf, nil
	case M:
		if v == nil && !lim.NilMapAsEmpty {
			return nil, ErrNonDocumentValue
		}
		if err := enc.encodeStringAnyMap(v, 0); err != nil {
			return nil, err
		}
		return enc.w.buf, nil
	case map[string]any:
		if v == nil && !lim.NilMapAsEmpty {
			return nil, ErrNonDocumentValue
		}
		if err := enc.encodeStringAnyMap(v, 0); err != nil {
			return nil, err
		}
		return enc.w.buf, nil
	case Marshaler:
		rv := reflect.ValueOf(val)
		if rv.Kind() == reflect.Pointer && rv.IsNil() {
			return nil, ErrNonDocumentValue
		}
		b, err := v.MarshalBSON()
		if err != nil {
			return nil, err
		}
		if err := Raw(b).ValidateWithLimits(lim); err != nil {
			return nil, err
		}
		enc.w.buf = append(enc.w.buf, b...)
		return enc.w.buf, nil
	}

	rv := reflect.ValueOf(val)
	if err := enc.encodeRootDocument(rv); err != nil {
		return nil, err
	}
	return enc.w.buf, nil
}

// MarshalValue serializes any Go value (scalar, array, slice, map, struct, or custom type)
// into its BSON 1.1 element Type and wire payload bytes.
func MarshalValue(val any) (Type, []byte, error) {
	return MarshalValueWithOptions(val, DefaultLimits(), DefaultRegistry)
}

// MarshalValueWithOptions serializes any Go value into its BSON Type and wire payload bytes.
func MarshalValueWithOptions(val any, limits Limits, reg *Registry) (Type, []byte, error) {
	if reg == nil {
		reg = DefaultRegistry
	}
	lim := limits.normalized()
	if val == nil {
		return TypeNull, nil, nil
	}
	enc := acquireEncState(nil, lim, reg)
	defer releaseEncState(enc)
	// Write into a temporary element with empty key "", then slice off [1+1:]!
	if err := enc.encodeElement("", reflect.ValueOf(val), 0, lim.DefaultIntsToMinSize); err != nil {
		return 0, nil, err
	}
	if len(enc.w.buf) < 2 {
		return 0, nil, ErrInvalidDocument
	}
	t := Type(enc.w.buf[0])
	payload := make([]byte, len(enc.w.buf)-2)
	copy(payload, enc.w.buf[2:])
	return t, payload, nil
}

type encState struct {
	w        wireWriter
	lim      Limits
	reg      *Registry
	ptrStack [32]uintptr
	ptrHeap  map[uintptr]int
	ptrCount int
}

func (e *encState) pushPtr(rv reflect.Value) error {
	switch rv.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice:
		if rv.IsNil() {
			return nil
		}
		p := rv.Pointer()
		if p == 0 {
			return nil
		}
		if e.ptrCount < len(e.ptrStack) {
			for i := 0; i < e.ptrCount; i++ {
				if e.ptrStack[i] == p {
					return ErrCycleDetected
				}
			}
			e.ptrStack[e.ptrCount] = p
			e.ptrCount++
			return nil
		}
		if e.ptrHeap == nil {
			e.ptrHeap = make(map[uintptr]int, 64)
			for i := 0; i < len(e.ptrStack); i++ {
				e.ptrHeap[e.ptrStack[i]] = 1
			}
		}
		if e.ptrHeap[p] > 0 {
			return ErrCycleDetected
		}
		e.ptrHeap[p]++
		e.ptrCount++
	}
	return nil
}

func (e *encState) popPtr(rv reflect.Value) {
	switch rv.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice:
		if rv.IsNil() {
			return
		}
		p := rv.Pointer()
		if p == 0 {
			return
		}
		e.ptrCount--
		if e.ptrHeap != nil && e.ptrCount >= len(e.ptrStack)-1 {
			delete(e.ptrHeap, p)
		}
	}
}

func (e *encState) encodeRootDocument(rv reflect.Value) error {
	for rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return ErrNonDocumentValue
		}
		if err := e.pushPtr(rv); err != nil {
			return err
		}
		defer e.popPtr(rv)
		if rv.Type().Implements(marshalerType) {
			b, err := rv.Interface().(Marshaler).MarshalBSON()
			if err != nil {
				return err
			}
			if err := Raw(b).ValidateWithLimits(e.lim); err != nil {
				return err
			}
			e.w.buf = append(e.w.buf, b...)
			return nil
		}
		rv = rv.Elem()
	}

	if rv.Type().Implements(marshalerType) {
		b, err := rv.Interface().(Marshaler).MarshalBSON()
		if err != nil {
			return err
		}
		if err := Raw(b).ValidateWithLimits(e.lim); err != nil {
			return err
		}
		e.w.buf = append(e.w.buf, b...)
		return nil
	}

	if rv.Type() == rawType {
		raw := Raw(rv.Bytes())
		if err := raw.ValidateWithLimits(e.lim); err != nil {
			return err
		}
		e.w.buf = append(e.w.buf, raw...)
		return nil
	}
	if rv.Type() == dType {
		return e.encodeD(rv.Interface().(D), 0)
	}

	switch rv.Kind() {
	case reflect.Struct:
		// Native scalar structs (time.Time, Decimal128, Timestamp, Regex, etc.) are not documents!
		if isScalarStructType(rv.Type()) {
			return ErrNonDocumentValue
		}
		return e.encodeStruct(rv, 0)
	case reflect.Map:
		if rv.IsNil() && !e.lim.NilMapAsEmpty {
			return ErrNonDocumentValue
		}
		if err := e.pushPtr(rv); err != nil {
			return err
		}
		defer e.popPtr(rv)
		return e.encodeMap(rv, 0)
	default:
		return ErrNonDocumentValue
	}
}

func isScalarStructType(t reflect.Type) bool {
	switch t {
	case timeType, dec128Type, tsType, binaryType, regexType, cwsType, dbPtrType, undefType, nullType, minKeyType, maxKeyType, rawValType, urlType:
		return true
	default:
		return false
	}
}

func (e *encState) encodeD(d D, depth int) error {
	if depth > e.lim.MaxDepth {
		return ErrMaxDepthExceeded
	}
	if len(d) > e.lim.MaxElements {
		return ErrMaxElementsExceeded
	}
	mark := e.w.beginDoc()
	var seen map[string]struct{}
	if e.lim.RejectDuplicateKeys && len(d) > 1 {
		seen = make(map[string]struct{}, len(d))
	}
	for _, elem := range d {
		if seen != nil {
			if _, dup := seen[elem.Key]; dup {
				return &EncodeError{Field: elem.Key, Kind: ErrDuplicateKey}
			}
			seen[elem.Key] = struct{}{}
		}
		if err := e.encodeAnyElement(elem.Key, elem.Value, depth+1, e.lim.DefaultIntsToMinSize); err != nil {
			return err
		}
	}
	return e.w.endDoc(mark)
}

func (e *encState) encodeStringAnyMap(m map[string]any, depth int) error {
	if depth > e.lim.MaxDepth {
		return ErrMaxDepthExceeded
	}
	if len(m) > e.lim.MaxElements {
		return ErrMaxElementsExceeded
	}
	if m != nil {
		mv := reflect.ValueOf(m)
		if err := e.pushPtr(mv); err != nil {
			return err
		}
		defer e.popPtr(mv)
	}
	mark := e.w.beginDoc()
	if e.lim.SortMapKeys && len(m) > 1 {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if err := e.encodeAnyElement(k, m[k], depth+1, e.lim.DefaultIntsToMinSize); err != nil {
				return err
			}
		}
	} else {
		for k, v := range m {
			if err := e.encodeAnyElement(k, v, depth+1, e.lim.DefaultIntsToMinSize); err != nil {
				return err
			}
		}
	}
	return e.w.endDoc(mark)
}

func (e *encState) encodeAnyElement(key string, val any, depth int, minSize bool) error {
	if depth > e.lim.MaxDepth {
		return ErrMaxDepthExceeded
	}
	switch v := val.(type) {
	case nil:
		return e.w.writeElemHeader(TypeNull, key)
	case Null:
		return e.w.writeElemHeader(TypeNull, key)
	case Undefined:
		return e.w.writeElemHeader(TypeUndefined, key)
	case MinKey:
		return e.w.writeElemHeader(TypeMinKey, key)
	case MaxKey:
		return e.w.writeElemHeader(TypeMaxKey, key)
	case string:
		if err := e.w.writeElemHeader(TypeString, key); err != nil {
			return err
		}
		return e.w.writeBSONString(v)
	case bool:
		if err := e.w.writeElemHeader(TypeBoolean, key); err != nil {
			return err
		}
		e.w.writeBool(v)
		return nil
	case int32:
		if err := e.w.writeElemHeader(TypeInt32, key); err != nil {
			return err
		}
		e.w.writeInt32(v)
		return nil
	case int64:
		if minSize && v >= math.MinInt32 && v <= math.MaxInt32 {
			if err := e.w.writeElemHeader(TypeInt32, key); err != nil {
				return err
			}
			e.w.writeInt32(int32(v))
			return nil
		}
		if err := e.w.writeElemHeader(TypeInt64, key); err != nil {
			return err
		}
		e.w.writeInt64(v)
		return nil
	case int:
		return e.encodeAnyElement(key, int64(v), depth, minSize)
	case float64:
		if err := e.w.writeElemHeader(TypeDouble, key); err != nil {
			return err
		}
		e.w.writeDouble(v)
		return nil
	case float32:
		if err := e.w.writeElemHeader(TypeDouble, key); err != nil {
			return err
		}
		e.w.writeDouble(float64(v))
		return nil
	case ObjectID:
		if err := e.w.writeElemHeader(TypeObjectID, key); err != nil {
			return err
		}
		e.w.writeObjectID(v)
		return nil
	case Decimal128:
		if err := e.w.writeElemHeader(TypeDecimal128, key); err != nil {
			return err
		}
		e.w.writeDecimal128(v)
		return nil
	case DateTime:
		if err := e.w.writeElemHeader(TypeDateTime, key); err != nil {
			return err
		}
		e.w.writeInt64(int64(v))
		return nil
	case time.Time:
		dt, err := NewDateTimeFromTime(v)
		if err != nil {
			return err
		}
		if err := e.w.writeElemHeader(TypeDateTime, key); err != nil {
			return err
		}
		e.w.writeInt64(int64(dt))
		return nil
	case Timestamp:
		if err := e.w.writeElemHeader(TypeTimestamp, key); err != nil {
			return err
		}
		e.w.writeTimestamp(v)
		return nil
	case Binary:
		if err := e.w.writeElemHeader(TypeBinary, key); err != nil {
			return err
		}
		return e.w.writeBinary(v.Subtype, v.Data)
	case UUID:
		if err := e.w.writeElemHeader(TypeBinary, key); err != nil {
			return err
		}
		return e.w.writeBinary(SubtypeUUID, v[:])
	case []byte:
		if v == nil && !e.lim.NilByteSliceAsEmpty {
			return e.w.writeElemHeader(TypeNull, key)
		}
		if err := e.w.writeElemHeader(TypeBinary, key); err != nil {
			return err
		}
		return e.w.writeBinary(SubtypeGeneric, v)
	case Regex:
		if err := e.w.writeElemHeader(TypeRegex, key); err != nil {
			return err
		}
		return e.w.writeRegex(v)
	case JavaScript:
		if err := e.w.writeElemHeader(TypeJavaScript, key); err != nil {
			return err
		}
		return e.w.writeBSONString(string(v))
	case Symbol:
		if err := e.w.writeElemHeader(TypeSymbol, key); err != nil {
			return err
		}
		return e.w.writeBSONString(string(v))
	case DBPointer:
		if err := e.w.writeElemHeader(TypeDBPointer, key); err != nil {
			return err
		}
		if err := e.w.writeBSONString(v.DB); err != nil {
			return err
		}
		e.w.writeObjectID(v.Pointer)
		return nil
	case CodeWithScope:
		return e.encodeCodeWithScope(key, v, depth)
	case RawValue:
		if !v.Type.IsValid() {
			return ErrInvalidType
		}
		if err := e.w.writeElemHeader(v.Type, key); err != nil {
			return err
		}
		e.w.buf = append(e.w.buf, v.Value...)
		return nil
	case Raw:
		if v == nil {
			return e.w.writeElemHeader(TypeNull, key)
		}
		if err := v.ValidateWithLimits(e.lim); err != nil {
			return err
		}
		if err := e.w.writeElemHeader(TypeEmbeddedDoc, key); err != nil {
			return err
		}
		e.w.buf = append(e.w.buf, v...)
		return nil
	case D:
		if v == nil && !e.lim.NilSliceAsEmpty {
			// Note: D is an ordered document; nil D encodes as empty document {} unless explicitly nil?
			// In MongoDB BSON, D(nil) inside a field encodes as empty document {} or Null:
			// encoding D{} as empty document and D(nil) as Null (unless NilSliceAsEmpty/NilMapAsEmpty) is predictable.
			if !e.lim.NilMapAsEmpty {
				return e.w.writeElemHeader(TypeNull, key)
			}
		}
		if err := e.w.writeElemHeader(TypeEmbeddedDoc, key); err != nil {
			return err
		}
		return e.encodeD(v, depth)
	case M:
		if v == nil && !e.lim.NilMapAsEmpty {
			return e.w.writeElemHeader(TypeNull, key)
		}
		if err := e.w.writeElemHeader(TypeEmbeddedDoc, key); err != nil {
			return err
		}
		return e.encodeStringAnyMap(v, depth)
	case map[string]any:
		if v == nil && !e.lim.NilMapAsEmpty {
			return e.w.writeElemHeader(TypeNull, key)
		}
		if err := e.w.writeElemHeader(TypeEmbeddedDoc, key); err != nil {
			return err
		}
		return e.encodeStringAnyMap(v, depth)
	case A:
		if v == nil && !e.lim.NilSliceAsEmpty {
			return e.w.writeElemHeader(TypeNull, key)
		}
		return e.encodeAnySlice(key, v, depth, minSize)
	case []any:
		if v == nil && !e.lim.NilSliceAsEmpty {
			return e.w.writeElemHeader(TypeNull, key)
		}
		return e.encodeAnySlice(key, v, depth, minSize)
	default:
		return e.encodeElement(key, reflect.ValueOf(val), depth, minSize)
	}
}

func (e *encState) encodeCodeWithScope(key string, v CodeWithScope, depth int) error {
	if err := e.w.writeElemHeader(TypeCodeWithScope, key); err != nil {
		return err
	}
	cwsMark := len(e.w.buf)
	e.w.buf = append(e.w.buf, 0, 0, 0, 0)
	if err := e.w.writeBSONString(v.Code); err != nil {
		return err
	}
	if err := e.encodeD(v.Scope, depth+1); err != nil {
		return err
	}
	cwsLen := len(e.w.buf) - cwsMark
	if cwsLen > e.lim.MaxDocumentSize || cwsLen > math.MaxInt32 {
		return ErrDocumentTooLarge
	}
	binary.LittleEndian.PutUint32(e.w.buf[cwsMark:cwsMark+4], uint32(int32(cwsLen)))
	return nil
}

func (e *encState) encodeAnySlice(key string, items []any, depth int, minSize bool) error {
	if depth > e.lim.MaxDepth {
		return ErrMaxDepthExceeded
	}
	if len(items) > e.lim.MaxElements {
		return ErrMaxElementsExceeded
	}
	if items != nil {
		sv := reflect.ValueOf(items)
		if err := e.pushPtr(sv); err != nil {
			return err
		}
		defer e.popPtr(sv)
	}
	if err := e.w.writeElemHeader(TypeArray, key); err != nil {
		return err
	}
	mark := e.w.beginDoc()
	for i, item := range items {
		if err := e.encodeAnyElement(arrayIndexKey(i), item, depth+1, minSize); err != nil {
			return err
		}
	}
	return e.w.endDoc(mark)
}

func (e *encState) encodeElement(key string, rv reflect.Value, depth int, minSize bool) error {
	if depth > e.lim.MaxDepth {
		return ErrMaxDepthExceeded
	}
	if !rv.IsValid() {
		return e.w.writeElemHeader(TypeNull, key)
	}

	// Custom codec lookup on exact type before pointer dereferencing.
	if codec, ok := e.reg.Lookup(rv.Type()); ok {
		t, payload, err := codec.EncodeValue(EncodeContext{Limits: e.lim, Registry: e.reg, MinSize: minSize}, rv)
		if err != nil {
			return err
		}
		if err := e.w.writeElemHeader(t, key); err != nil {
			return err
		}
		e.w.buf = append(e.w.buf, payload...)
		return nil
	}

	// Unwrap interfaces & pointers while checking custom ValueMarshaler/Marshaler interfaces.
	for rv.Kind() == reflect.Interface || rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return e.w.writeElemHeader(TypeNull, key)
		}
		if err := e.pushPtr(rv); err != nil {
			return err
		}
		defer e.popPtr(rv)

		if codec, ok := e.reg.Lookup(rv.Type()); ok {
			t, payload, err := codec.EncodeValue(EncodeContext{Limits: e.lim, Registry: e.reg, MinSize: minSize}, rv)
			if err != nil {
				return err
			}
			if err := e.w.writeElemHeader(t, key); err != nil {
				return err
			}
			e.w.buf = append(e.w.buf, payload...)
			return nil
		}
		if rv.Type().Implements(valMarshalerType) {
			t, payload, err := rv.Interface().(ValueMarshaler).MarshalBSONValue()
			if err != nil {
				return err
			}
			if err := e.w.writeElemHeader(t, key); err != nil {
				return err
			}
			e.w.buf = append(e.w.buf, payload...)
			return nil
		}
		if rv.Type().Implements(marshalerType) {
			docBytes, err := rv.Interface().(Marshaler).MarshalBSON()
			if err != nil {
				return err
			}
			if err := Raw(docBytes).ValidateWithLimits(e.lim); err != nil {
				return err
			}
			if err := e.w.writeElemHeader(TypeEmbeddedDoc, key); err != nil {
				return err
			}
			e.w.buf = append(e.w.buf, docBytes...)
			return nil
		}
		rv = rv.Elem()
	}

	rt := rv.Type()
	if codec, ok := e.reg.Lookup(rt); ok {
		t, payload, err := codec.EncodeValue(EncodeContext{Limits: e.lim, Registry: e.reg, MinSize: minSize}, rv)
		if err != nil {
			return err
		}
		if err := e.w.writeElemHeader(t, key); err != nil {
			return err
		}
		e.w.buf = append(e.w.buf, payload...)
		return nil
	}

	// Native BSON concrete types MUST precede generic ValueMarshaler / TextMarshaler checks.
	switch rt {
	case oidType:
		if err := e.w.writeElemHeader(TypeObjectID, key); err != nil {
			return err
		}
		e.w.writeObjectID(rv.Interface().(ObjectID))
		return nil
	case dec128Type:
		if err := e.w.writeElemHeader(TypeDecimal128, key); err != nil {
			return err
		}
		e.w.writeDecimal128(rv.Interface().(Decimal128))
		return nil
	case dateTimeType:
		if err := e.w.writeElemHeader(TypeDateTime, key); err != nil {
			return err
		}
		e.w.writeInt64(rv.Int())
		return nil
	case timeType:
		dt, err := NewDateTimeFromTime(rv.Interface().(time.Time))
		if err != nil {
			return err
		}
		if err := e.w.writeElemHeader(TypeDateTime, key); err != nil {
			return err
		}
		e.w.writeInt64(int64(dt))
		return nil
	case tsType:
		if err := e.w.writeElemHeader(TypeTimestamp, key); err != nil {
			return err
		}
		e.w.writeTimestamp(rv.Interface().(Timestamp))
		return nil
	case binaryType:
		b := rv.Interface().(Binary)
		if err := e.w.writeElemHeader(TypeBinary, key); err != nil {
			return err
		}
		return e.w.writeBinary(b.Subtype, b.Data)
	case uuidType:
		u := rv.Interface().(UUID)
		if err := e.w.writeElemHeader(TypeBinary, key); err != nil {
			return err
		}
		return e.w.writeBinary(SubtypeUUID, u[:])
	case regexType:
		if err := e.w.writeElemHeader(TypeRegex, key); err != nil {
			return err
		}
		return e.w.writeRegex(rv.Interface().(Regex))
	case jsType:
		if err := e.w.writeElemHeader(TypeJavaScript, key); err != nil {
			return err
		}
		return e.w.writeBSONString(rv.String())
	case symbolType:
		if err := e.w.writeElemHeader(TypeSymbol, key); err != nil {
			return err
		}
		return e.w.writeBSONString(rv.String())
	case dbPtrType:
		p := rv.Interface().(DBPointer)
		if err := e.w.writeElemHeader(TypeDBPointer, key); err != nil {
			return err
		}
		if err := e.w.writeBSONString(p.DB); err != nil {
			return err
		}
		e.w.writeObjectID(p.Pointer)
		return nil
	case cwsType:
		return e.encodeCodeWithScope(key, rv.Interface().(CodeWithScope), depth)
	case undefType:
		return e.w.writeElemHeader(TypeUndefined, key)
	case nullType:
		return e.w.writeElemHeader(TypeNull, key)
	case minKeyType:
		return e.w.writeElemHeader(TypeMinKey, key)
	case maxKeyType:
		return e.w.writeElemHeader(TypeMaxKey, key)
	case rawValType:
		rawV := rv.Interface().(RawValue)
		if !rawV.Type.IsValid() {
			return ErrInvalidType
		}
		if err := e.w.writeElemHeader(rawV.Type, key); err != nil {
			return err
		}
		e.w.buf = append(e.w.buf, rawV.Value...)
		return nil
	case rawType:
		if rv.IsNil() {
			return e.w.writeElemHeader(TypeNull, key)
		}
		rawDoc := Raw(rv.Bytes())
		if err := rawDoc.ValidateWithLimits(e.lim); err != nil {
			return err
		}
		if err := e.w.writeElemHeader(TypeEmbeddedDoc, key); err != nil {
			return err
		}
		e.w.buf = append(e.w.buf, rawDoc...)
		return nil
	case dType:
		if rv.IsNil() && !e.lim.NilMapAsEmpty {
			return e.w.writeElemHeader(TypeNull, key)
		}
		if err := e.w.writeElemHeader(TypeEmbeddedDoc, key); err != nil {
			return err
		}
		return e.encodeD(rv.Interface().(D), depth)
	case urlType:
		u := rv.Interface().(url.URL)
		if err := e.w.writeElemHeader(TypeString, key); err != nil {
			return err
		}
		return e.w.writeBSONString(u.String())
	}

	if rt.PkgPath() != "" {
		if rt.Implements(valMarshalerType) {
			t, payload, err := rv.Interface().(ValueMarshaler).MarshalBSONValue()
			if err != nil {
				return err
			}
			if err := e.w.writeElemHeader(t, key); err != nil {
				return err
			}
			e.w.buf = append(e.w.buf, payload...)
			return nil
		}
		if rt.Implements(marshalerType) {
			docBytes, err := rv.Interface().(Marshaler).MarshalBSON()
			if err != nil {
				return err
			}
			if err := Raw(docBytes).ValidateWithLimits(e.lim); err != nil {
				return err
			}
			if err := e.w.writeElemHeader(TypeEmbeddedDoc, key); err != nil {
				return err
			}
			e.w.buf = append(e.w.buf, docBytes...)
			return nil
		}
		if rt.Implements(textMarshalerType) {
			txt, err := rv.Interface().(encoding.TextMarshaler).MarshalText()
			if err != nil {
				return err
			}
			if err := e.w.writeElemHeader(TypeString, key); err != nil {
				return err
			}
			return e.w.writeBSONString(string(txt))
		}
	}

	switch rv.Kind() {
	case reflect.Bool:
		if err := e.w.writeElemHeader(TypeBoolean, key); err != nil {
			return err
		}
		e.w.writeBool(rv.Bool())
		return nil

	case reflect.Int8, reflect.Int16, reflect.Int32:
		if err := e.w.writeElemHeader(TypeInt32, key); err != nil {
			return err
		}
		e.w.writeInt32(int32(rv.Int()))
		return nil

	case reflect.Int, reflect.Int64:
		iv := rv.Int()
		if minSize && iv >= math.MinInt32 && iv <= math.MaxInt32 {
			if err := e.w.writeElemHeader(TypeInt32, key); err != nil {
				return err
			}
			e.w.writeInt32(int32(iv))
			return nil
		}
		if err := e.w.writeElemHeader(TypeInt64, key); err != nil {
			return err
		}
		e.w.writeInt64(iv)
		return nil

	case reflect.Uint8, reflect.Uint16:
		if err := e.w.writeElemHeader(TypeInt32, key); err != nil {
			return err
		}
		e.w.writeInt32(int32(rv.Uint()))
		return nil

	case reflect.Uint, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		uv := rv.Uint()
		if uv > math.MaxInt64 {
			return &EncodeError{Field: key, GoType: rt, Kind: ErrIntegerOverflow, Detail: "uint64 exceeds math.MaxInt64"}
		}
		if minSize && uv <= math.MaxInt32 {
			if err := e.w.writeElemHeader(TypeInt32, key); err != nil {
				return err
			}
			e.w.writeInt32(int32(uv))
			return nil
		}
		if err := e.w.writeElemHeader(TypeInt64, key); err != nil {
			return err
		}
		e.w.writeInt64(int64(uv))
		return nil

	case reflect.Float32, reflect.Float64:
		if err := e.w.writeElemHeader(TypeDouble, key); err != nil {
			return err
		}
		e.w.writeDouble(rv.Float())
		return nil

	case reflect.String:
		if err := e.w.writeElemHeader(TypeString, key); err != nil {
			return err
		}
		return e.w.writeBSONString(rv.String())

	case reflect.Slice:
		if rt.Elem().Kind() == reflect.Uint8 {
			if rv.IsNil() && !e.lim.NilByteSliceAsEmpty {
				return e.w.writeElemHeader(TypeNull, key)
			}
			if err := e.w.writeElemHeader(TypeBinary, key); err != nil {
				return err
			}
			return e.w.writeBinary(SubtypeGeneric, rv.Bytes())
		}
		if rv.IsNil() && !e.lim.NilSliceAsEmpty {
			return e.w.writeElemHeader(TypeNull, key)
		}
		if err := e.pushPtr(rv); err != nil {
			return err
		}
		defer e.popPtr(rv)
		return e.encodeReflectArray(key, rv, depth, minSize)

	case reflect.Array:
		if rt.Elem().Kind() == reflect.Uint8 {
			b := make([]byte, rv.Len())
			reflect.Copy(reflect.ValueOf(b), rv)
			if err := e.w.writeElemHeader(TypeBinary, key); err != nil {
				return err
			}
			return e.w.writeBinary(SubtypeGeneric, b)
		}
		return e.encodeReflectArray(key, rv, depth, minSize)

	case reflect.Map:
		if rv.IsNil() && !e.lim.NilMapAsEmpty {
			return e.w.writeElemHeader(TypeNull, key)
		}
		if err := e.pushPtr(rv); err != nil {
			return err
		}
		defer e.popPtr(rv)
		if err := e.w.writeElemHeader(TypeEmbeddedDoc, key); err != nil {
			return err
		}
		return e.encodeMap(rv, depth)

	case reflect.Struct:
		if err := e.w.writeElemHeader(TypeEmbeddedDoc, key); err != nil {
			return err
		}
		return e.encodeStruct(rv, depth)

	default:
		return &EncodeError{Field: key, GoType: rt, Kind: ErrTypeMismatch}
	}
}

func (e *encState) encodeReflectArray(key string, rv reflect.Value, depth int, minSize bool) error {
	n := rv.Len()
	if n > e.lim.MaxElements {
		return ErrMaxElementsExceeded
	}
	if err := e.w.writeElemHeader(TypeArray, key); err != nil {
		return err
	}
	mark := e.w.beginDoc()
	for i := 0; i < n; i++ {
		if err := e.encodeElement(arrayIndexKey(i), rv.Index(i), depth+1, minSize); err != nil {
			return err
		}
	}
	return e.w.endDoc(mark)
}

func (e *encState) encodeMap(rv reflect.Value, depth int) error {
	if depth > e.lim.MaxDepth {
		return ErrMaxDepthExceeded
	}
	if rv.Type().Key().Kind() != reflect.String {
		if !rv.Type().Key().Implements(textMarshalerType) {
			return &EncodeError{GoType: rv.Type(), Kind: ErrTypeMismatch, Detail: "BSON document maps require string or encoding.TextMarshaler keys"}
		}
	}
	if rv.Len() > e.lim.MaxElements {
		return ErrMaxElementsExceeded
	}
	mark := e.w.beginDoc()
	if rv.IsNil() {
		return e.w.endDoc(mark)
	}

	type kvPair struct {
		key string
		val reflect.Value
	}
	if e.lim.SortMapKeys && rv.Len() > 1 {
		pairs := make([]kvPair, 0, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			kStr, err := mapKeyToString(iter.Key())
			if err != nil {
				return err
			}
			pairs = append(pairs, kvPair{key: kStr, val: iter.Value()})
		}
		sort.Slice(pairs, func(i, j int) bool { return pairs[i].key < pairs[j].key })
		for _, p := range pairs {
			if err := e.encodeElement(p.key, p.val, depth+1, e.lim.DefaultIntsToMinSize); err != nil {
				return err
			}
		}
	} else {
		iter := rv.MapRange()
		for iter.Next() {
			kStr, err := mapKeyToString(iter.Key())
			if err != nil {
				return err
			}
			if err := e.encodeElement(kStr, iter.Value(), depth+1, e.lim.DefaultIntsToMinSize); err != nil {
				return err
			}
		}
	}
	return e.w.endDoc(mark)
}

func mapKeyToString(kv reflect.Value) (string, error) {
	if kv.Kind() == reflect.String {
		return kv.String(), nil
	}
	b, err := kv.Interface().(encoding.TextMarshaler).MarshalText()
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (e *encState) encodeStruct(rv reflect.Value, depth int) error {
	if depth > e.lim.MaxDepth {
		return ErrMaxDepthExceeded
	}
	plan, err := getStructPlan(rv.Type())
	if err != nil {
		return err
	}
	mark := e.w.beginDoc()
	for i := range plan.fields {
		fp := &plan.fields[i]
		if (fp.flags & flagSkipMarshal) != 0 {
			continue
		}
		fv, ok := fieldByIndexRead(rv, fp.index)
		if !ok {
			continue
		}
		if shouldOmitField(fv, fp) {
			continue
		}
		minSize := e.lim.DefaultIntsToMinSize || (fp.flags&flagMinSize) != 0
		if err := e.encodeElement(fp.name, fv, depth+1, minSize); err != nil {
			return err
		}
	}

	if plan.inlineMapIdx != nil {
		mv, ok := fieldByIndexRead(rv, plan.inlineMapIdx)
		if ok && !mv.IsNil() {
			iter := mv.MapRange()
			var inlineKeys []string
			var inlineMap map[string]reflect.Value
			if e.lim.SortMapKeys && mv.Len() > 1 {
				inlineMap = make(map[string]reflect.Value, mv.Len())
				for iter.Next() {
					k := iter.Key().String()
					if _, clash := plan.byExactName[k]; clash {
						return &EncodeError{Field: k, GoType: rv.Type(), Kind: ErrDuplicateKey, Detail: "inline map key collides with struct field"}
					}
					inlineKeys = append(inlineKeys, k)
					inlineMap[k] = iter.Value()
				}
				sort.Strings(inlineKeys)
				for _, k := range inlineKeys {
					if err := e.encodeElement(k, inlineMap[k], depth+1, e.lim.DefaultIntsToMinSize); err != nil {
						return err
					}
				}
			} else {
				for iter.Next() {
					k := iter.Key().String()
					if _, clash := plan.byExactName[k]; clash {
						return &EncodeError{Field: k, GoType: rv.Type(), Kind: ErrDuplicateKey, Detail: "inline map key collides with struct field"}
					}
					if err := e.encodeElement(k, iter.Value(), depth+1, e.lim.DefaultIntsToMinSize); err != nil {
						return err
					}
				}
			}
		}
	}
	return e.w.endDoc(mark)
}

// ============================================================================
// Decoding Engine (Unmarshal, UnmarshalWithLimits, UnmarshalValue)
// ============================================================================

// Unmarshal validates data against DefaultLimits() and decodes the root BSON 1.1
// document into dst using DefaultRegistry.
//
// dst must be a non-nil pointer to a struct, D, M, map[string]V, Raw, any, or Unmarshaler.
func Unmarshal(data []byte, dst any) error {
	return UnmarshalWithOptions(data, dst, DefaultLimits(), DefaultRegistry)
}

// UnmarshalWithLimits validates and decodes data into dst using custom Limits and DefaultRegistry.
func UnmarshalWithLimits(data []byte, dst any, limits Limits) error {
	return UnmarshalWithOptions(data, dst, limits, DefaultRegistry)
}

// UnmarshalWithOptions validates and decodes data into dst using custom Limits and Registry.
func UnmarshalWithOptions(data []byte, dst any, limits Limits, reg *Registry) error {
	if dst == nil {
		return ErrNilDecodeTarget
	}
	if reg == nil {
		reg = DefaultRegistry
	}
	lim := limits.normalized()

	docLen, err := validateDocumentAt(data, 0, 0, &lim)
	if err != nil {
		return err
	}
	if !lim.AllowTrailingBytes && docLen != len(data) {
		return &WireError{Offset: docLen, Kind: ErrTrailingBytes}
	}
	docBytes := data[:docLen]

	dec := decState{
		lim: lim,
		reg: reg,
	}

	// Concrete fast paths for dynamic representations.
	switch target := dst.(type) {
	case *Raw:
		if target == nil {
			return ErrNilDecodeTarget
		}
		cp := make(Raw, len(docBytes))
		copy(cp, docBytes)
		*target = cp
		return nil
	case *D:
		if target == nil {
			return ErrNilDecodeTarget
		}
		d, err := dec.decodeToD(Raw(docBytes), 0)
		if err != nil {
			return err
		}
		*target = d
		return nil
	case *M:
		if target == nil {
			return ErrNilDecodeTarget
		}
		m, err := dec.decodeToM(Raw(docBytes), 0)
		if err != nil {
			return err
		}
		*target = m
		return nil
	case *map[string]any:
		if target == nil {
			return ErrNilDecodeTarget
		}
		m, err := dec.decodeToM(Raw(docBytes), 0)
		if err != nil {
			return err
		}
		*target = map[string]any(m)
		return nil
	case Unmarshaler:
		rv := reflect.ValueOf(dst)
		if rv.Kind() == reflect.Pointer && rv.IsNil() {
			return ErrNilDecodeTarget
		}
		return target.UnmarshalBSON(docBytes)
	}

	rv := reflect.ValueOf(dst)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return ErrNilDecodeTarget
	}

	elem := rv.Elem()
	if elem.Kind() == reflect.Interface && elem.NumMethod() == 0 {
		d, err := dec.decodeToD(Raw(docBytes), 0)
		if err != nil {
			return err
		}
		elem.Set(reflect.ValueOf(d))
		return nil
	}

	return dec.decodeDocumentIntoValue(Raw(docBytes), elem, 0)
}

// UnmarshalValue decodes an individual BSON value (Type + wire payload bytes) into dst.
func UnmarshalValue(t Type, data []byte, dst any) error {
	return UnmarshalValueWithOptions(t, data, dst, DefaultLimits(), DefaultRegistry)
}

// UnmarshalValueWithOptions decodes an individual BSON value into dst using custom Limits and Registry.
func UnmarshalValueWithOptions(t Type, data []byte, dst any, limits Limits, reg *Registry) error {
	if dst == nil {
		return ErrNilDecodeTarget
	}
	if reg == nil {
		reg = DefaultRegistry
	}
	lim := limits.normalized()
	if !t.IsValid() {
		return ErrInvalidType
	}
	valLen, err := validateValueAt(data, 0, len(data), t, 0, &lim, nil)
	if err != nil {
		return err
	}
	if !lim.AllowTrailingBytes && valLen != len(data) {
		return &WireError{Offset: valLen, Type: t, Kind: ErrTrailingBytes}
	}

	rv := reflect.ValueOf(dst)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return ErrNilDecodeTarget
	}
	dec := decState{lim: lim, reg: reg}
	return dec.decodeValueInto(RawValue{Type: t, Value: data[:valLen]}, rv.Elem(), 0, lim.AllowTruncatingDoubles, "")
}

type decState struct {
	lim Limits
	reg *Registry
}

func (d *decState) decodeToD(raw Raw, depth int) (D, error) {
	if depth > d.lim.MaxDepth {
		return nil, ErrMaxDepthExceeded
	}
	it := raw.Iter()
	if it.Err() != nil {
		return nil, it.Err()
	}
	out := make(D, 0, 8)
	for it.Next() {
		elem := it.Element()
		val, err := d.rawValueToAny(elem.Value(), depth+1, true)
		if err != nil {
			return nil, err
		}
		out = append(out, E{Key: elem.Key(), Value: val})
	}
	if it.Err() != nil {
		return nil, it.Err()
	}
	return out, nil
}

func (d *decState) decodeToM(raw Raw, depth int) (M, error) {
	if depth > d.lim.MaxDepth {
		return nil, ErrMaxDepthExceeded
	}
	it := raw.Iter()
	if it.Err() != nil {
		return nil, it.Err()
	}
	out := make(M, 8)
	for it.Next() {
		elem := it.Element()
		val, err := d.rawValueToAny(elem.Value(), depth+1, false)
		if err != nil {
			return nil, err
		}
		out[elem.Key()] = val
	}
	if it.Err() != nil {
		return nil, it.Err()
	}
	return out, nil
}

func (d *decState) rawValueToAny(rv RawValue, depth int, orderedDocs bool) (any, error) {
	if depth > d.lim.MaxDepth {
		return nil, ErrMaxDepthExceeded
	}
	switch rv.Type {
	case TypeDouble:
		return rv.Double()
	case TypeString:
		return rv.StringValue()
	case TypeEmbeddedDoc:
		if orderedDocs {
			return d.decodeToD(Raw(rv.Value), depth)
		}
		return d.decodeToM(Raw(rv.Value), depth)
	case TypeArray:
		it := Raw(rv.Value).Iter()
		if it.Err() != nil {
			return nil, it.Err()
		}
		arr := make(A, 0, 4)
		for it.Next() {
			v, err := d.rawValueToAny(it.Element().Value(), depth+1, orderedDocs)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		if it.Err() != nil {
			return nil, it.Err()
		}
		return arr, nil
	case TypeBinary:
		return rv.Binary()
	case TypeUndefined:
		return Undefined{}, nil
	case TypeObjectID:
		return rv.ObjectID()
	case TypeBoolean:
		return rv.Boolean()
	case TypeDateTime:
		return rv.DateTime()
	case TypeNull:
		return nil, nil
	case TypeRegex:
		return rv.Regex()
	case TypeDBPointer:
		return rv.DBPointer()
	case TypeJavaScript:
		return rv.JavaScript()
	case TypeSymbol:
		return rv.Symbol()
	case TypeCodeWithScope:
		code, scopeRaw, err := rv.CodeWithScopeRaw()
		if err != nil {
			return nil, err
		}
		scopeD, err := d.decodeToD(scopeRaw, depth+1)
		if err != nil {
			return nil, err
		}
		return CodeWithScope{Code: code, Scope: scopeD}, nil
	case TypeInt32:
		return rv.Int32()
	case TypeTimestamp:
		return rv.Timestamp()
	case TypeInt64:
		return rv.Int64()
	case TypeDecimal128:
		return rv.Decimal128()
	case TypeMinKey:
		return MinKey{}, nil
	case TypeMaxKey:
		return MaxKey{}, nil
	default:
		return nil, ErrInvalidType
	}
}

func (d *decState) decodeDocumentIntoValue(raw Raw, dst reflect.Value, depth int) error {
	if depth > d.lim.MaxDepth {
		return ErrMaxDepthExceeded
	}
	for dst.Kind() == reflect.Pointer {
		if dst.Type().Implements(unmarshalerType) {
			if dst.IsNil() {
				dst.Set(reflect.New(dst.Type().Elem()))
			}
			return dst.Interface().(Unmarshaler).UnmarshalBSON(raw)
		}
		if dst.IsNil() {
			dst.Set(reflect.New(dst.Type().Elem()))
		}
		dst = dst.Elem()
	}

	if dst.CanAddr() && dst.Addr().Type().Implements(unmarshalerType) {
		return dst.Addr().Interface().(Unmarshaler).UnmarshalBSON(raw)
	}

	switch dst.Type() {
	case rawType:
		cp := make(Raw, len(raw))
		copy(cp, raw)
		dst.Set(reflect.ValueOf(cp))
		return nil
	case dType:
		docD, err := d.decodeToD(raw, depth)
		if err != nil {
			return err
		}
		dst.Set(reflect.ValueOf(docD))
		return nil
	case mType:
		docM, err := d.decodeToM(raw, depth)
		if err != nil {
			return err
		}
		dst.Set(reflect.ValueOf(docM))
		return nil
	}

	switch dst.Kind() {
	case reflect.Struct:
		if isScalarStructType(dst.Type()) {
			return &DecodeError{BSONType: TypeEmbeddedDoc, GoType: dst.Type(), Kind: ErrNonDocumentValue}
		}
		return d.decodeIntoStruct(raw, dst, depth)
	case reflect.Map:
		return d.decodeIntoMap(raw, dst, depth)
	case reflect.Interface:
		if dst.NumMethod() == 0 {
			docD, err := d.decodeToD(raw, depth)
			if err != nil {
				return err
			}
			dst.Set(reflect.ValueOf(docD))
			return nil
		}
		return &DecodeError{BSONType: TypeEmbeddedDoc, GoType: dst.Type(), Kind: ErrTypeMismatch}
	default:
		return &DecodeError{BSONType: TypeEmbeddedDoc, GoType: dst.Type(), Kind: ErrNonDocumentValue}
	}
}

func (d *decState) decodeIntoStruct(raw Raw, dst reflect.Value, depth int) error {
	if d.lim.ZeroStructsOnDecode {
		dst.SetZero()
	}
	plan, err := getStructPlan(dst.Type())
	if err != nil {
		return err
	}

	var inlineMap reflect.Value
	if plan.inlineMapIdx != nil {
		inlineMap = fieldByIndexAlloc(dst, plan.inlineMapIdx)
		if inlineMap.IsNil() {
			inlineMap.Set(reflect.MakeMap(plan.inlineMapTyp))
		}
	}

	it := raw.Iter()
	if it.Err() != nil {
		return it.Err()
	}
	for it.Next() {
		elem := it.Element()
		kb := elem.KeyBytes()
		fp := plan.byExactName[string(kb)]
		if fp == nil {
			fp = plan.byLowerName[strings.ToLower(string(kb))]
		}
		if fp != nil {
			fv := fieldByIndexAlloc(dst, fp.index)
			trunc := d.lim.AllowTruncatingDoubles || (fp.flags&flagTruncate) != 0
			if err := d.decodeValueInto(elem.Value(), fv, depth+1, trunc, fp.name); err != nil {
				return err
			}
			continue
		}
		keyStr := string(kb)
		if inlineMap.IsValid() {
			valElem := reflect.New(plan.inlineMapTyp.Elem()).Elem()
			if err := d.decodeValueInto(elem.Value(), valElem, depth+1, d.lim.AllowTruncatingDoubles, keyStr); err != nil {
				return err
			}
			inlineMap.SetMapIndex(reflect.ValueOf(keyStr), valElem)
			continue
		}
		if d.lim.RejectUnknownFields {
			return &DecodeError{
				Field:    keyStr,
				BSONType: elem.Type(),
				GoType:   dst.Type(),
				Kind:     ErrTypeMismatch,
				Detail:   "unknown BSON field",
			}
		}
	}
	return it.Err()
}

func (d *decState) decodeIntoMap(raw Raw, dst reflect.Value, depth int) error {
	kt := dst.Type().Key()
	if kt.Kind() != reflect.String && ! reflect.PointerTo(kt).Implements(textUnmarshalerType) {
		return &DecodeError{BSONType: TypeEmbeddedDoc, GoType: dst.Type(), Kind: ErrTypeMismatch, Detail: "map key must be string or implement encoding.TextUnmarshaler"}
	}
	if dst.IsNil() {
		dst.Set(reflect.MakeMap(dst.Type()))
	}
	vt := dst.Type().Elem()
	it := raw.Iter()
	if it.Err() != nil {
		return it.Err()
	}
	for it.Next() {
		elem := it.Element()
		var keyVal reflect.Value
		if kt.Kind() == reflect.String {
			keyVal = reflect.New(kt).Elem()
			keyVal.SetString(elem.Key())
		} else {
			kp := reflect.New(kt)
			if err := kp.Interface().(encoding.TextUnmarshaler).UnmarshalText(elem.KeyBytes()); err != nil {
				return err
			}
			keyVal = kp.Elem()
		}
		valElem := reflect.New(vt).Elem()
		if err := d.decodeValueInto(elem.Value(), valElem, depth+1, d.lim.AllowTruncatingDoubles, elem.Key()); err != nil {
			return err
		}
		dst.SetMapIndex(keyVal, valElem)
	}
	return it.Err()
}

func (d *decState) decodeValueInto(rv RawValue, dst reflect.Value, depth int, trunc bool, fieldName string) error {
	if depth > d.lim.MaxDepth {
		return ErrMaxDepthExceeded
	}

	// Custom codec check on exact destination type or pointer-to-type.
	if codec, ok := d.reg.Lookup(dst.Type()); ok {
		return codec.DecodeValue(DecodeContext{Limits: d.lim, Registry: d.reg, Truncate: trunc}, rv, dst)
	}

	// Handle Null / Undefined early for pointer/slice/map/interface targets unless custom ValueUnmarshaler overrides.
	if rv.Type == TypeNull || rv.Type == TypeUndefined {
		if dst.Type().PkgPath() != "" && dst.CanAddr() && dst.Addr().Type().Implements(valUnmarshalerType) {
			return dst.Addr().Interface().(ValueUnmarshaler).UnmarshalBSONValue(rv.Type, rv.Value)
		}
		switch dst.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Map, reflect.Interface:
			dst.SetZero()
			return nil
		}
		if dst.Type() == nullType || dst.Type() == undefType {
			dst.SetZero()
			return nil
		}
		if dst.Type() == rawValType {
			dst.Set(reflect.ValueOf(rv.Clone()))
			return nil
		}
		// Null into value scalar leaves zero value (matching Go encoding/json & MongoDB BSON behavior).
		dst.SetZero()
		return nil
	}

	// Unwrap pointers, checking custom ValueUnmarshaler / Unmarshaler along the way.
	for dst.Kind() == reflect.Pointer {
		if codec, ok := d.reg.Lookup(dst.Type()); ok {
			if dst.IsNil() {
				dst.Set(reflect.New(dst.Type().Elem()))
			}
			return codec.DecodeValue(DecodeContext{Limits: d.lim, Registry: d.reg, Truncate: trunc}, rv, dst)
		}
		if dst.Type().Implements(valUnmarshalerType) {
			if dst.IsNil() {
				dst.Set(reflect.New(dst.Type().Elem()))
			}
			return dst.Interface().(ValueUnmarshaler).UnmarshalBSONValue(rv.Type, rv.Value)
		}
		if rv.Type == TypeEmbeddedDoc && dst.Type().Implements(unmarshalerType) {
			if dst.IsNil() {
				dst.Set(reflect.New(dst.Type().Elem()))
			}
			return dst.Interface().(Unmarshaler).UnmarshalBSON(rv.Value)
		}
		if dst.IsNil() {
			dst.Set(reflect.New(dst.Type().Elem()))
		}
		dst = dst.Elem()
	}

	if codec, ok := d.reg.Lookup(dst.Type()); ok {
		return codec.DecodeValue(DecodeContext{Limits: d.lim, Registry: d.reg, Truncate: trunc}, rv, dst)
	}

	dt := dst.Type()

	// Native concrete BSON types precede generic TextUnmarshaler.
	switch dt {
	case rawValType:
		dst.Set(reflect.ValueOf(rv.Clone()))
		return nil
	case rawType:
		if rv.Type != TypeEmbeddedDoc && rv.Type != TypeArray {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: ErrTypeMismatch}
		}
		cp := make(Raw, len(rv.Value))
		copy(cp, rv.Value)
		dst.Set(reflect.ValueOf(cp))
		return nil
	case oidType:
		id, err := rv.ObjectID()
		if err != nil {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
		}
		dst.Set(reflect.ValueOf(id))
		return nil
	case dec128Type:
		switch rv.Type {
		case TypeDecimal128:
			dec, err := rv.Decimal128()
			if err != nil {
				return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
			}
			dst.Set(reflect.ValueOf(dec))
			return nil
		case TypeInt32:
			v, _ := rv.Int32()
			dst.Set(reflect.ValueOf(Decimal128FromInt64(int64(v))))
			return nil
		case TypeInt64:
			v, _ := rv.Int64()
			dst.Set(reflect.ValueOf(Decimal128FromInt64(v)))
			return nil
		default:
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: ErrTypeMismatch}
		}
	case dateTimeType:
		val, err := rv.DateTime()
		if err != nil {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
		}
		dst.SetInt(int64(val))
		return nil
	case timeType:
		switch rv.Type {
		case TypeDateTime:
			tm, err := rv.Time()
			if err != nil {
				return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
			}
			dst.Set(reflect.ValueOf(tm))
			return nil
		case TypeString:
			s, err := rv.StringValue()
			if err != nil {
				return err
			}
			tm, err := time.Parse(time.RFC3339Nano, s)
			if err != nil {
				return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: ErrTypeMismatch, Detail: err.Error()}
			}
			dst.Set(reflect.ValueOf(tm.UTC()))
			return nil
		default:
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: ErrTypeMismatch}
		}
	case tsType:
		ts, err := rv.Timestamp()
		if err != nil {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
		}
		dst.Set(reflect.ValueOf(ts))
		return nil
	case binaryType:
		b, err := rv.Binary()
		if err != nil {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
		}
		dst.Set(reflect.ValueOf(b))
		return nil
	case uuidType:
		if rv.Type == TypeString {
			s, err := rv.StringValue()
			if err != nil {
				return err
			}
			u, err := ParseUUID(s)
			if err != nil {
				return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
			}
			dst.Set(reflect.ValueOf(u))
			return nil
		}
		bv, err := rv.BinaryView()
		if err != nil {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
		}
		u, err := bv.ToUUID()
		if err != nil {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
		}
		dst.Set(reflect.ValueOf(u))
		return nil
	case regexType:
		rx, err := rv.Regex()
		if err != nil {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
		}
		dst.Set(reflect.ValueOf(rx))
		return nil
	case jsType:
		js, err := rv.JavaScript()
		if err != nil {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
		}
		dst.SetString(string(js))
		return nil
	case symbolType:
		sym, err := rv.Symbol()
		if err != nil {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
		}
		dst.SetString(string(sym))
		return nil
	case dbPtrType:
		p, err := rv.DBPointer()
		if err != nil {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
		}
		dst.Set(reflect.ValueOf(p))
		return nil
	case cwsType:
		code, scopeRaw, err := rv.CodeWithScopeRaw()
		if err != nil {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
		}
		scopeD, err := d.decodeToD(scopeRaw, depth+1)
		if err != nil {
			return err
		}
		dst.Set(reflect.ValueOf(CodeWithScope{Code: code, Scope: scopeD}))
		return nil
	case minKeyType:
		if rv.Type != TypeMinKey {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: ErrTypeMismatch}
		}
		dst.SetZero()
		return nil
	case maxKeyType:
		if rv.Type != TypeMaxKey {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: ErrTypeMismatch}
		}
		dst.SetZero()
		return nil
	case dType:
		if rv.Type != TypeEmbeddedDoc {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: ErrTypeMismatch}
		}
		docD, err := d.decodeToD(Raw(rv.Value), depth)
		if err != nil {
			return err
		}
		dst.Set(reflect.ValueOf(docD))
		return nil
	case urlType:
		s, err := rv.StringValue()
		if err != nil {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
		}
		parsed, err := url.Parse(s)
		if err != nil {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: ErrTypeMismatch, Detail: err.Error()}
		}
		dst.Set(reflect.ValueOf(*parsed))
		return nil
	}

	if dt.PkgPath() != "" && dst.CanAddr() {
		addr := dst.Addr()
		if addr.Type().Implements(valUnmarshalerType) {
			return addr.Interface().(ValueUnmarshaler).UnmarshalBSONValue(rv.Type, rv.Value)
		}
		if rv.Type == TypeEmbeddedDoc && addr.Type().Implements(unmarshalerType) {
			return addr.Interface().(Unmarshaler).UnmarshalBSON(rv.Value)
		}
		if rv.Type == TypeString && addr.Type().Implements(textUnmarshalerType) {
			sb, err := rv.StringBytes()
			if err != nil {
				return err
			}
			return addr.Interface().(encoding.TextUnmarshaler).UnmarshalText(sb)
		}
	}

	switch dst.Kind() {
	case reflect.Interface:
		if dst.NumMethod() != 0 {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: ErrTypeMismatch}
		}
		anyVal, err := d.rawValueToAny(rv, depth, true)
		if err != nil {
			return err
		}
		if anyVal == nil {
			dst.SetZero()
		} else {
			dst.Set(reflect.ValueOf(anyVal))
		}
		return nil

	case reflect.Bool:
		b, err := rv.Boolean()
		if err != nil {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
		}
		dst.SetBool(b)
		return nil

	case reflect.String:
		switch rv.Type {
		case TypeString:
			s, err := rv.StringValue()
			if err != nil {
				return err
			}
			dst.SetString(s)
			return nil
		case TypeSymbol:
			sym, err := rv.Symbol()
			if err != nil {
				return err
			}
			dst.SetString(string(sym))
			return nil
		case TypeJavaScript:
			js, err := rv.JavaScript()
			if err != nil {
				return err
			}
			dst.SetString(string(js))
			return nil
		default:
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: ErrTypeMismatch}
		}

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		iv, err := decodeSignedInt(rv, dst.Kind(), trunc)
		if err != nil {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
		}
		dst.SetInt(iv)
		return nil

	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		uv, err := decodeUnsignedInt(rv, dst.Kind(), trunc)
		if err != nil {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
		}
		dst.SetUint(uv)
		return nil

	case reflect.Float32, reflect.Float64:
		fv, err := decodeFloat(rv, dst.Kind())
		if err != nil {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
		}
		dst.SetFloat(fv)
		return nil

	case reflect.Slice:
		if dt.Elem().Kind() == reflect.Uint8 {
			switch rv.Type {
			case TypeBinary:
				b, err := rv.Binary()
				if err != nil {
					return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
				}
				if b.Data == nil {
					b.Data = []byte{}
				}
				dst.SetBytes(b.Data)
				return nil
			case TypeString:
				sb, err := rv.StringBytes()
				if err != nil {
					return err
				}
				cp := make([]byte, len(sb))
				copy(cp, sb)
				dst.SetBytes(cp)
				return nil
			default:
				return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: ErrTypeMismatch}
			}
		}
		if rv.Type != TypeArray {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: ErrTypeMismatch}
		}
		it := Raw(rv.Value).Iter()
		if it.Err() != nil {
			return it.Err()
		}
		// Fast path for []string avoiding per-element reflect.New boxing and eager path string concatenation.
		if dt == stringSliceType {
			out := make([]string, 0, 4)
			for it.Next() {
				ev := it.Element().Value()
				if ev.Type == TypeNull || ev.Type == TypeUndefined {
					out = append(out, "")
					continue
				}
				s, err := ev.StringValue()
				if err != nil {
					return &DecodeError{Field: fieldName + "." + it.Element().Key(), BSONType: ev.Type, GoType: dt.Elem(), Kind: err}
				}
				out = append(out, s)
			}
			if it.Err() != nil {
				return it.Err()
			}
			dst.Set(reflect.ValueOf(out))
			return nil
		}
		slice := reflect.MakeSlice(dt, 0, 4)
		idx := 0
		for it.Next() {
			elem := it.Element()
			if idx >= slice.Cap() {
				newCap := slice.Cap() * 2
				if newCap < 4 {
					newCap = 4
				}
				grown := reflect.MakeSlice(dt, idx+1, newCap)
				reflect.Copy(grown, slice)
				slice = grown
			} else {
				slice = slice.Slice(0, idx+1)
			}
			if err := d.decodeValueInto(elem.Value(), slice.Index(idx), depth+1, trunc, fieldName); err != nil {
				return err
			}
			idx++
		}
		if it.Err() != nil {
			return it.Err()
		}
		dst.Set(slice)
		return nil

	case reflect.Array:
		if dt.Elem().Kind() == reflect.Uint8 {
			bv, err := rv.BinaryView()
			if err != nil {
				return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: err}
			}
			if len(bv.Data) != dst.Len() {
				return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: ErrTypeMismatch, Detail: fmt.Sprintf("expected %d bytes, got %d", dst.Len(), len(bv.Data))}
			}
			reflect.Copy(dst, reflect.ValueOf(bv.Data))
			return nil
		}
		if rv.Type != TypeArray {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: ErrTypeMismatch}
		}
		it := Raw(rv.Value).Iter()
		if it.Err() != nil {
			return it.Err()
		}
		idx := 0
		dst.SetZero()
		for it.Next() {
			if idx >= dst.Len() {
				return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: ErrIndexOutOfBounds, Detail: "BSON array length exceeds fixed Go array capacity"}
			}
			elem := it.Element()
			if err := d.decodeValueInto(elem.Value(), dst.Index(idx), depth+1, trunc, fieldName+"."+elem.Key()); err != nil {
				return err
			}
			idx++
		}
		return it.Err()

	case reflect.Map:
		if rv.Type != TypeEmbeddedDoc {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: ErrTypeMismatch}
		}
		return d.decodeIntoMap(Raw(rv.Value), dst, depth)

	case reflect.Struct:
		if rv.Type != TypeEmbeddedDoc {
			return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: ErrTypeMismatch}
		}
		return d.decodeIntoStruct(Raw(rv.Value), dst, depth)

	default:
		return &DecodeError{Field: fieldName, BSONType: rv.Type, GoType: dt, Kind: ErrTypeMismatch}
	}
}

func decodeSignedInt(rv RawValue, kind reflect.Kind, trunc bool) (int64, error) {
	var v int64
	switch rv.Type {
	case TypeInt32:
		i32, err := rv.Int32()
		if err != nil {
			return 0, err
		}
		v = int64(i32)
	case TypeInt64:
		i64, err := rv.Int64()
		if err != nil {
			return 0, err
		}
		v = i64
	case TypeDouble:
		f, err := rv.Double()
		if err != nil {
			return 0, err
		}
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, ErrIntegerOverflow
		}
		if !trunc && math.Trunc(f) != f {
			return 0, ErrIntegerOverflow
		}
		tf := math.Trunc(f)
		if tf < float64(math.MinInt64) || tf >= 9223372036854775808.0 {
			return 0, ErrIntegerOverflow
		}
		v = int64(tf)
	default:
		return 0, ErrTypeMismatch
	}

	switch kind {
	case reflect.Int8:
		if v < math.MinInt8 || v > math.MaxInt8 {
			return 0, ErrIntegerOverflow
		}
	case reflect.Int16:
		if v < math.MinInt16 || v > math.MaxInt16 {
			return 0, ErrIntegerOverflow
		}
	case reflect.Int32:
		if v < math.MinInt32 || v > math.MaxInt32 {
			return 0, ErrIntegerOverflow
		}
	case reflect.Int:
		if strconvIntSize == 32 && (v < math.MinInt32 || v > math.MaxInt32) {
			return 0, ErrIntegerOverflow
		}
	}
	return v, nil
}

const strconvIntSize = 32 << (^uint(0) >> 63)

func decodeUnsignedInt(rv RawValue, kind reflect.Kind, trunc bool) (uint64, error) {
	var v int64
	switch rv.Type {
	case TypeInt32:
		i32, err := rv.Int32()
		if err != nil {
			return 0, err
		}
		v = int64(i32)
	case TypeInt64:
		i64, err := rv.Int64()
		if err != nil {
			return 0, err
		}
		v = i64
	case TypeDouble:
		f, err := rv.Double()
		if err != nil {
			return 0, err
		}
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, ErrIntegerOverflow
		}
		if !trunc && math.Trunc(f) != f {
			return 0, ErrIntegerOverflow
		}
		tf := math.Trunc(f)
		if tf < 0 || tf >= 18446744073709551616.0 {
			return 0, ErrIntegerOverflow
		}
		uv := uint64(tf)
		return checkUnsignedBounds(uv, kind)
	default:
		return 0, ErrTypeMismatch
	}
	if v < 0 {
		return 0, ErrIntegerOverflow
	}
	return checkUnsignedBounds(uint64(v), kind)
}

func checkUnsignedBounds(uv uint64, kind reflect.Kind) (uint64, error) {
	switch kind {
	case reflect.Uint8:
		if uv > math.MaxUint8 {
			return 0, ErrIntegerOverflow
		}
	case reflect.Uint16:
		if uv > math.MaxUint16 {
			return 0, ErrIntegerOverflow
		}
	case reflect.Uint32:
		if uv > math.MaxUint32 {
			return 0, ErrIntegerOverflow
		}
	case reflect.Uint:
		if strconvIntSize == 32 && uv > math.MaxUint32 {
			return 0, ErrIntegerOverflow
		}
	}
	return uv, nil
}

func decodeFloat(rv RawValue, kind reflect.Kind) (float64, error) {
	var f float64
	switch rv.Type {
	case TypeDouble:
		var err error
		f, err = rv.Double()
		if err != nil {
			return 0, err
		}
	case TypeInt32:
		i32, err := rv.Int32()
		if err != nil {
			return 0, err
		}
		f = float64(i32)
	case TypeInt64:
		i64, err := rv.Int64()
		if err != nil {
			return 0, err
		}
		f = float64(i64)
	case TypeDecimal128:
		dec, err := rv.Decimal128()
		if err != nil {
			return 0, err
		}
		if dec.IsNaN() {
			f = math.NaN()
		} else if inf := dec.IsInf(); inf != 0 {
			f = math.Inf(inf)
		} else {
			var parseErr error
			f, parseErr = parseFloatFromDecimal128(dec)
			if parseErr != nil {
				return 0, parseErr
			}
		}
	default:
		return 0, ErrTypeMismatch
	}

	if kind == reflect.Float32 && !math.IsNaN(f) && !math.IsInf(f, 0) {
		if math.Abs(f) > math.MaxFloat32 {
			return 0, ErrIntegerOverflow
		}
	}
	return f, nil
}

func parseFloatFromDecimal128(d Decimal128) (float64, error) {
	bf, _, err := big.ParseFloat(d.String(), 10, 64, big.ToNearestEven)
	if err != nil {
		return 0, ErrIntegerOverflow
	}
	f, _ := bf.Float64()
	if math.IsInf(f, 0) {
		return 0, ErrIntegerOverflow
	}
	return f, nil
}
