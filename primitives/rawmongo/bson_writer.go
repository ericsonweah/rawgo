// Provenance: First-party RawGo BSON 1.1 implementation incorporated from primitives/bson/writer.go
// and maintained independently within github.com/ericsonweah/rawgo/primitives/rawmongo per AGENTS.md.
package rawmongo

import (
	"encoding/binary"
	"math"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// Precomputed array index strings "0".."1023" so BSON array encoding allocates zero index strings.
var smallIntStrings = func() [1024]string {
	var arr [1024]string
	for i := range arr {
		arr[i] = strconv.Itoa(i)
	}
	return arr
}()

func arrayIndexKey(i int) string {
	if i >= 0 && i < len(smallIntStrings) {
		return smallIntStrings[i]
	}
	return strconv.Itoa(i)
}

var encodeBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, 512)
		return &b
	},
}

func acquireEncodeBuf() *[]byte {
	bp := encodeBufPool.Get().(*[]byte)
	*bp = (*bp)[:0]
	return bp
}

func releaseEncodeBuf(bp *[]byte) {
	if cap(*bp) <= 64*1024 {
		encodeBufPool.Put(bp)
	}
}

// wireWriter appends BSON 1.1 wire bytes in a single pass using backpatched 4-byte length frames.
type wireWriter struct {
	buf          []byte
	maxDocSize   int
	validateUTF8 bool
}

func newWireWriter(dst []byte, lim Limits) wireWriter {
	norm := lim.normalized()
	return wireWriter{
		buf:          dst,
		maxDocSize:   norm.MaxDocumentSize,
		validateUTF8: !norm.DisableUTF8Validation,
	}
}

func (w *wireWriter) beginDoc() int {
	mark := len(w.buf)
	w.buf = append(w.buf, 0, 0, 0, 0)
	return mark
}

func (w *wireWriter) endDoc(mark int) error {
	w.buf = append(w.buf, 0x00)
	docLen := len(w.buf) - mark
	if docLen > w.maxDocSize || docLen > math.MaxInt32 {
		return ErrDocumentTooLarge
	}
	binary.LittleEndian.PutUint32(w.buf[mark:mark+4], uint32(int32(docLen)))
	return nil
}

func (w *wireWriter) writeElemHeader(t Type, key string) error {
	if strings.IndexByte(key, 0) >= 0 {
		return ErrEmbeddedNull
	}
	if w.validateUTF8 && !utf8.ValidString(key) {
		return ErrInvalidUTF8
	}
	w.buf = append(w.buf, byte(t))
	w.buf = append(w.buf, key...)
	w.buf = append(w.buf, 0x00)
	return nil
}

func (w *wireWriter) writeCString(s string) error {
	if strings.IndexByte(s, 0) >= 0 {
		return ErrEmbeddedNull
	}
	if w.validateUTF8 && !utf8.ValidString(s) {
		return ErrInvalidUTF8
	}
	w.buf = append(w.buf, s...)
	w.buf = append(w.buf, 0x00)
	return nil
}

func (w *wireWriter) writeBSONString(s string) error {
	if w.validateUTF8 && !utf8.ValidString(s) {
		return ErrInvalidUTF8
	}
	strWireLen := len(s) + 1
	if strWireLen > w.maxDocSize || strWireLen > math.MaxInt32 {
		return ErrDocumentTooLarge
	}
	var lenBuf [4]byte
	binary.LittleEndian.PutUint32(lenBuf[:], uint32(int32(strWireLen)))
	w.buf = append(w.buf, lenBuf[:]...)
	w.buf = append(w.buf, s...)
	w.buf = append(w.buf, 0x00)
	return nil
}

func (w *wireWriter) writeInt32(v int32) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], uint32(v))
	w.buf = append(w.buf, b[:]...)
}

func (w *wireWriter) writeInt64(v int64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(v))
	w.buf = append(w.buf, b[:]...)
}

func (w *wireWriter) writeDouble(v float64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], math.Float64bits(v))
	w.buf = append(w.buf, b[:]...)
}

func (w *wireWriter) writeBool(v bool) {
	if v {
		w.buf = append(w.buf, 0x01)
	} else {
		w.buf = append(w.buf, 0x00)
	}
}

func (w *wireWriter) writeBinary(sub byte, data []byte) error {
	if sub == SubtypeBinaryOld {
		outer := len(data) + 4
		if outer > w.maxDocSize || outer > math.MaxInt32 {
			return ErrDocumentTooLarge
		}
		w.writeInt32(int32(outer))
		w.buf = append(w.buf, sub)
		w.writeInt32(int32(len(data)))
		w.buf = append(w.buf, data...)
		return nil
	}
	if len(data) > w.maxDocSize || len(data) > math.MaxInt32 {
		return ErrDocumentTooLarge
	}
	w.writeInt32(int32(len(data)))
	w.buf = append(w.buf, sub)
	w.buf = append(w.buf, data...)
	return nil
}

func (w *wireWriter) writeObjectID(id ObjectID) {
	w.buf = append(w.buf, id[:]...)
}

func (w *wireWriter) writeDecimal128(d Decimal128) {
	wb := d.WireBytes()
	w.buf = append(w.buf, wb[:]...)
}

func (w *wireWriter) writeTimestamp(ts Timestamp) {
	var b [8]byte
	binary.LittleEndian.PutUint32(b[0:4], ts.I)
	binary.LittleEndian.PutUint32(b[4:8], ts.T)
	w.buf = append(w.buf, b[:]...)
}

func (w *wireWriter) writeRegex(rx Regex) error {
	if err := w.writeCString(rx.Pattern); err != nil {
		return err
	}
	return w.writeCString(rx.CanonicalOptions())
}

// RawBuilder constructs BSON 1.1 documents directly into a caller-supplied or pooled
// byte slice without reflection overhead.
type RawBuilder struct {
	w          wireWriter
	frameStack [16]frameState
	frames     []frameState
	err        error
}

type frameState struct {
	mark    int
	isArray bool
	arrIdx  int
}

// NewRawBuilder creates a single-pass RawBuilder appending to dst (which may be nil).
func NewRawBuilder(dst []byte) *RawBuilder {
	rb := &RawBuilder{}
	rb.Reset(dst)
	return rb
}

// Reset prepares rb to construct a new root BSON document appending onto dst with zero allocations.
func (rb *RawBuilder) Reset(dst []byte) *RawBuilder {
	rb.w = newWireWriter(dst, DefaultLimits())
	rb.frames = rb.frameStack[:0]
	rb.err = nil
	mark := rb.w.beginDoc()
	rb.frames = append(rb.frames, frameState{mark: mark})
	return rb
}

func (rb *RawBuilder) nextKey(key string) (string, bool) {
	if rb.err != nil {
		return "", false
	}
	if len(rb.frames) == 0 {
		rb.err = ErrInvalidDocument
		return "", false
	}
	top := &rb.frames[len(rb.frames)-1]
	if top.isArray {
		k := arrayIndexKey(top.arrIdx)
		top.arrIdx++
		return k, true
	}
	return key, true
}

// AppendString appends a UTF-8 string element (key is ignored when inside an array frame).
func (rb *RawBuilder) AppendString(key, val string) *RawBuilder {
	k, ok := rb.nextKey(key)
	if !ok {
		return rb
	}
	if err := rb.w.writeElemHeader(TypeString, k); err != nil {
		rb.err = err
		return rb
	}
	rb.err = rb.w.writeBSONString(val)
	return rb
}

// AppendInt32 appends a 32-bit integer element.
func (rb *RawBuilder) AppendInt32(key string, val int32) *RawBuilder {
	k, ok := rb.nextKey(key)
	if !ok {
		return rb
	}
	if err := rb.w.writeElemHeader(TypeInt32, k); err != nil {
		rb.err = err
		return rb
	}
	rb.w.writeInt32(val)
	return rb
}

// AppendInt64 appends a 64-bit integer element.
func (rb *RawBuilder) AppendInt64(key string, val int64) *RawBuilder {
	k, ok := rb.nextKey(key)
	if !ok {
		return rb
	}
	if err := rb.w.writeElemHeader(TypeInt64, k); err != nil {
		rb.err = err
		return rb
	}
	rb.w.writeInt64(val)
	return rb
}

// AppendDouble appends an IEEE 754 float64 element.
func (rb *RawBuilder) AppendDouble(key string, val float64) *RawBuilder {
	k, ok := rb.nextKey(key)
	if !ok {
		return rb
	}
	if err := rb.w.writeElemHeader(TypeDouble, k); err != nil {
		rb.err = err
		return rb
	}
	rb.w.writeDouble(val)
	return rb
}

// AppendBool appends a boolean element.
func (rb *RawBuilder) AppendBool(key string, val bool) *RawBuilder {
	k, ok := rb.nextKey(key)
	if !ok {
		return rb
	}
	if err := rb.w.writeElemHeader(TypeBoolean, k); err != nil {
		rb.err = err
		return rb
	}
	rb.w.writeBool(val)
	return rb
}

// AppendObjectID appends a 12-byte ObjectID element.
func (rb *RawBuilder) AppendObjectID(key string, id ObjectID) *RawBuilder {
	k, ok := rb.nextKey(key)
	if !ok {
		return rb
	}
	if err := rb.w.writeElemHeader(TypeObjectID, k); err != nil {
		rb.err = err
		return rb
	}
	rb.w.writeObjectID(id)
	return rb
}

// AppendDecimal128 appends a 128-bit Decimal128 element.
func (rb *RawBuilder) AppendDecimal128(key string, d Decimal128) *RawBuilder {
	k, ok := rb.nextKey(key)
	if !ok {
		return rb
	}
	if err := rb.w.writeElemHeader(TypeDecimal128, k); err != nil {
		rb.err = err
		return rb
	}
	rb.w.writeDecimal128(d)
	return rb
}

// AppendDateTime appends a UTC DateTime element.
func (rb *RawBuilder) AppendDateTime(key string, dt DateTime) *RawBuilder {
	k, ok := rb.nextKey(key)
	if !ok {
		return rb
	}
	if err := rb.w.writeElemHeader(TypeDateTime, k); err != nil {
		rb.err = err
		return rb
	}
	rb.w.writeInt64(int64(dt))
	return rb
}

// AppendBinary appends a Binary element with explicit subtype.
func (rb *RawBuilder) AppendBinary(key string, sub byte, data []byte) *RawBuilder {
	k, ok := rb.nextKey(key)
	if !ok {
		return rb
	}
	if err := rb.w.writeElemHeader(TypeBinary, k); err != nil {
		rb.err = err
		return rb
	}
	rb.err = rb.w.writeBinary(sub, data)
	return rb
}

// AppendNull appends a BSON Null (0x0A) element.
func (rb *RawBuilder) AppendNull(key string) *RawBuilder {
	k, ok := rb.nextKey(key)
	if !ok {
		return rb
	}
	rb.err = rb.w.writeElemHeader(TypeNull, k)
	return rb
}

// BeginDocument opens a nested embedded document frame. Close it with EndDocument.
func (rb *RawBuilder) BeginDocument(key string) *RawBuilder {
	k, ok := rb.nextKey(key)
	if !ok {
		return rb
	}
	if len(rb.frames) >= DefaultMaxDepth {
		rb.err = ErrMaxDepthExceeded
		return rb
	}
	if err := rb.w.writeElemHeader(TypeEmbeddedDoc, k); err != nil {
		rb.err = err
		return rb
	}
	mark := rb.w.beginDoc()
	rb.frames = append(rb.frames, frameState{mark: mark})
	return rb
}

// EndDocument closes the most recently opened embedded document frame.
func (rb *RawBuilder) EndDocument() *RawBuilder {
	if rb.err != nil {
		return rb
	}
	if len(rb.frames) <= 1 || rb.frames[len(rb.frames)-1].isArray {
		rb.err = ErrInvalidDocument
		return rb
	}
	top := rb.frames[len(rb.frames)-1]
	rb.frames = rb.frames[:len(rb.frames)-1]
	rb.err = rb.w.endDoc(top.mark)
	return rb
}

// BeginArray opens a nested BSON array frame. Subsequent Append* calls ignore their key parameter
// and emit sequential "0", "1", ... keys automatically. Close it with EndArray.
func (rb *RawBuilder) BeginArray(key string) *RawBuilder {
	k, ok := rb.nextKey(key)
	if !ok {
		return rb
	}
	if len(rb.frames) >= DefaultMaxDepth {
		rb.err = ErrMaxDepthExceeded
		return rb
	}
	if err := rb.w.writeElemHeader(TypeArray, k); err != nil {
		rb.err = err
		return rb
	}
	mark := rb.w.beginDoc()
	rb.frames = append(rb.frames, frameState{mark: mark, isArray: true})
	return rb
}

// EndArray closes the most recently opened BSON array frame.
func (rb *RawBuilder) EndArray() *RawBuilder {
	if rb.err != nil {
		return rb
	}
	if len(rb.frames) <= 1 || !rb.frames[len(rb.frames)-1].isArray {
		rb.err = ErrInvalidDocument
		return rb
	}
	top := rb.frames[len(rb.frames)-1]
	rb.frames = rb.frames[:len(rb.frames)-1]
	rb.err = rb.w.endDoc(top.mark)
	return rb
}

// Finish closes the root document frame and returns the finalized Raw BSON bytes.
func (rb *RawBuilder) Finish() (Raw, error) {
	if rb.err != nil {
		return nil, rb.err
	}
	if len(rb.frames) != 1 || rb.frames[0].isArray {
		return nil, ErrInvalidDocument
	}
	if err := rb.w.endDoc(rb.frames[0].mark); err != nil {
		return nil, err
	}
	rb.frames = rb.frames[:0]
	return Raw(rb.w.buf), nil
}
