// Provenance: First-party RawGo BSON 1.1 implementation incorporated from primitives/bson/extjson.go
// and maintained independently within github.com/ericsonweah/rawgo/primitives/rawmongo per AGENTS.md.
package rawmongo

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	minRelaxedDateMS int64 = 0               // 1970-01-01T00:00:00.000Z
	maxRelaxedDateMS int64 = 253402300799999 // 9999-12-31T23:59:59.999Z
)

// MarshalExtJSON serializes val into MongoDB Extended JSON v2 bytes.
// When canonical is true, Canonical Extended JSON v2 is emitted (preserving exact
// Int32, Int64, Double, and pre/post-1970..9999 DateTime wire types).
// When canonical is false, Relaxed Extended JSON v2 is emitted (native JSON numbers
// for finite Int32/Int64/Double and ISO-8601 UTC strings for 1970–9999 DateTimes).
func MarshalExtJSON(val any, canonical bool) ([]byte, error) {
	raw, err := Marshal(val)
	if err != nil {
		return nil, err
	}
	return Raw(raw).ToExtJSON(canonical)
}

// MarshalExtJSONIndent serializes val into indented MongoDB Extended JSON v2 bytes.
func MarshalExtJSONIndent(val any, canonical bool, prefix, indent string) ([]byte, error) {
	b, err := MarshalExtJSON(val, canonical)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, b, prefix, indent); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// ToExtJSON converts a validated Raw BSON 1.1 document into Extended JSON v2,
// preserving exact document element order and duplicate keys.
func (r Raw) ToExtJSON(canonical bool) ([]byte, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	w := extJSONWriter{
		buf:       make([]byte, 0, len(r)*2),
		canonical: canonical,
	}
	if err := w.writeDoc(r, 0); err != nil {
		return nil, err
	}
	return w.buf, nil
}

// ToExtJSONIndent converts a validated Raw BSON 1.1 document into indented Extended JSON v2.
func (r Raw) ToExtJSONIndent(canonical bool, prefix, indent string) ([]byte, error) {
	b, err := r.ToExtJSON(canonical)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, b, prefix, indent); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

type extJSONWriter struct {
	buf       []byte
	canonical bool
}

func (w *extJSONWriter) writeDoc(doc Raw, depth int) error {
	if depth > DefaultMaxDepth {
		return ErrMaxDepthExceeded
	}
	it := doc.Iter()
	if it.Err() != nil {
		return it.Err()
	}
	w.buf = append(w.buf, '{')
	first := true
	for it.Next() {
		if !first {
			w.buf = append(w.buf, ',')
		}
		first = false
		elem := it.Element()
		w.writeJSONString(elem.Key())
		w.buf = append(w.buf, ':')
		if err := w.writeValue(elem.Value(), depth+1); err != nil {
			return err
		}
	}
	if it.Err() != nil {
		return it.Err()
	}
	w.buf = append(w.buf, '}')
	return nil
}

func (w *extJSONWriter) writeArray(arr Raw, depth int) error {
	if depth > DefaultMaxDepth {
		return ErrMaxDepthExceeded
	}
	it := arr.Iter()
	if it.Err() != nil {
		return it.Err()
	}
	w.buf = append(w.buf, '[')
	first := true
	for it.Next() {
		if !first {
			w.buf = append(w.buf, ',')
		}
		first = false
		if err := w.writeValue(it.Element().Value(), depth+1); err != nil {
			return err
		}
	}
	if it.Err() != nil {
		return it.Err()
	}
	w.buf = append(w.buf, ']')
	return nil
}

func (w *extJSONWriter) writeValue(rv RawValue, depth int) error {
	switch rv.Type {
	case TypeDouble:
		f, err := rv.Double()
		if err != nil {
			return err
		}
		if math.IsNaN(f) {
			w.buf = append(w.buf, `{"$numberDouble":"NaN"}`...)
			return nil
		}
		if math.IsInf(f, 1) {
			w.buf = append(w.buf, `{"$numberDouble":"Infinity"}`...)
			return nil
		}
		if math.IsInf(f, -1) {
			w.buf = append(w.buf, `{"$numberDouble":"-Infinity"}`...)
			return nil
		}
		s := formatExtJSONDouble(f)
		if w.canonical {
			w.buf = append(w.buf, `{"$numberDouble":"`...)
			w.buf = append(w.buf, s...)
			w.buf = append(w.buf, `"}`...)
		} else {
			w.buf = append(w.buf, s...)
		}
		return nil

	case TypeString:
		s, err := rv.StringValue()
		if err != nil {
			return err
		}
		w.writeJSONString(s)
		return nil

	case TypeEmbeddedDoc:
		return w.writeDoc(Raw(rv.Value), depth)

	case TypeArray:
		return w.writeArray(Raw(rv.Value), depth)

	case TypeBinary:
		bv, err := rv.BinaryView()
		if err != nil {
			return err
		}
		w.buf = append(w.buf, `{"$binary":{"base64":"`...)
		b64Len := base64.StdEncoding.EncodedLen(len(bv.Data))
		off := len(w.buf)
		w.buf = append(w.buf, make([]byte, b64Len)...)
		base64.StdEncoding.Encode(w.buf[off:off+b64Len], bv.Data)
		w.buf = append(w.buf, `","subType":"`...)
		var subHex [2]byte
		hex.Encode(subHex[:], []byte{bv.Subtype})
		w.buf = append(w.buf, subHex[:]...)
		w.buf = append(w.buf, `"}}`...)
		return nil

	case TypeUndefined:
		w.buf = append(w.buf, `{"$undefined":true}`...)
		return nil

	case TypeObjectID:
		id, err := rv.ObjectID()
		if err != nil {
			return err
		}
		w.buf = append(w.buf, `{"$oid":"`...)
		w.buf = append(w.buf, id.Hex()...)
		w.buf = append(w.buf, `"}`...)
		return nil

	case TypeBoolean:
		b, err := rv.Boolean()
		if err != nil {
			return err
		}
		if b {
			w.buf = append(w.buf, "true"...)
		} else {
			w.buf = append(w.buf, "false"...)
		}
		return nil

	case TypeDateTime:
		dt, err := rv.DateTime()
		if err != nil {
			return err
		}
		ms := int64(dt)
		if !w.canonical && ms >= minRelaxedDateMS && ms <= maxRelaxedDateMS {
			t := dt.Time()
			w.buf = append(w.buf, `{"$date":"`...)
			if ms%1000 == 0 {
				w.buf = t.AppendFormat(w.buf, "2006-01-02T15:04:05Z")
			} else {
				w.buf = t.AppendFormat(w.buf, "2006-01-02T15:04:05.000Z")
			}
			w.buf = append(w.buf, `"}`...)
			return nil
		}
		w.buf = append(w.buf, `{"$date":{"$numberLong":"`...)
		w.buf = strconv.AppendInt(w.buf, ms, 10)
		w.buf = append(w.buf, `"}}`...)
		return nil

	case TypeNull:
		w.buf = append(w.buf, "null"...)
		return nil

	case TypeRegex:
		rx, err := rv.Regex()
		if err != nil {
			return err
		}
		w.buf = append(w.buf, `{"$regularExpression":{"pattern":`...)
		w.writeJSONString(rx.Pattern)
		w.buf = append(w.buf, `,"options":`...)
		w.writeJSONString(rx.CanonicalOptions())
		w.buf = append(w.buf, `}}`...)
		return nil

	case TypeDBPointer:
		p, err := rv.DBPointer()
		if err != nil {
			return err
		}
		w.buf = append(w.buf, `{"$dbPointer":{"$ref":`...)
		w.writeJSONString(p.DB)
		w.buf = append(w.buf, `,"$id":{"$oid":"`...)
		w.buf = append(w.buf, p.Pointer.Hex()...)
		w.buf = append(w.buf, `"}}}`...)
		return nil

	case TypeJavaScript:
		js, err := rv.JavaScript()
		if err != nil {
			return err
		}
		w.buf = append(w.buf, `{"$code":`...)
		w.writeJSONString(string(js))
		w.buf = append(w.buf, '}')
		return nil

	case TypeSymbol:
		sym, err := rv.Symbol()
		if err != nil {
			return err
		}
		w.buf = append(w.buf, `{"$symbol":`...)
		w.writeJSONString(string(sym))
		w.buf = append(w.buf, '}')
		return nil

	case TypeCodeWithScope:
		code, scope, err := rv.CodeWithScopeRaw()
		if err != nil {
			return err
		}
		w.buf = append(w.buf, `{"$code":`...)
		w.writeJSONString(code)
		w.buf = append(w.buf, `,"$scope":`...)
		if err := w.writeDoc(scope, depth+1); err != nil {
			return err
		}
		w.buf = append(w.buf, '}')
		return nil

	case TypeInt32:
		v, err := rv.Int32()
		if err != nil {
			return err
		}
		if w.canonical {
			w.buf = append(w.buf, `{"$numberInt":"`...)
			w.buf = strconv.AppendInt(w.buf, int64(v), 10)
			w.buf = append(w.buf, `"}`...)
		} else {
			w.buf = strconv.AppendInt(w.buf, int64(v), 10)
		}
		return nil

	case TypeTimestamp:
		ts, err := rv.Timestamp()
		if err != nil {
			return err
		}
		w.buf = append(w.buf, `{"$timestamp":{"t":`...)
		w.buf = strconv.AppendUint(w.buf, uint64(ts.T), 10)
		w.buf = append(w.buf, `,"i":`...)
		w.buf = strconv.AppendUint(w.buf, uint64(ts.I), 10)
		w.buf = append(w.buf, `}}`...)
		return nil

	case TypeInt64:
		v, err := rv.Int64()
		if err != nil {
			return err
		}
		if w.canonical {
			w.buf = append(w.buf, `{"$numberLong":"`...)
			w.buf = strconv.AppendInt(w.buf, v, 10)
			w.buf = append(w.buf, `"}`...)
		} else {
			w.buf = strconv.AppendInt(w.buf, v, 10)
		}
		return nil

	case TypeDecimal128:
		d, err := rv.Decimal128()
		if err != nil {
			return err
		}
		w.buf = append(w.buf, `{"$numberDecimal":"`...)
		w.buf = append(w.buf, d.String()...)
		w.buf = append(w.buf, `"}`...)
		return nil

	case TypeMinKey:
		w.buf = append(w.buf, `{"$minKey":1}`...)
		return nil

	case TypeMaxKey:
		w.buf = append(w.buf, `{"$maxKey":1}`...)
		return nil

	default:
		return ErrInvalidType
	}
}

func formatExtJSONDouble(f float64) string {
	if f == 0 {
		if math.Signbit(f) {
			return "-0.0"
		}
		return "0.0"
	}
	s := strconv.FormatFloat(f, 'g', -1, 64)
	if !strings.ContainsAny(s, ".eE") {
		s += ".0"
	}
	return s
}

func (w *extJSONWriter) writeJSONString(s string) {
	w.buf = append(w.buf, '"')
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			switch b {
			case '"':
				w.buf = append(w.buf, `\"`...)
			case '\\':
				w.buf = append(w.buf, `\\`...)
			case '\b':
				w.buf = append(w.buf, `\b`...)
			case '\f':
				w.buf = append(w.buf, `\f`...)
			case '\n':
				w.buf = append(w.buf, `\n`...)
			case '\r':
				w.buf = append(w.buf, `\r`...)
			case '\t':
				w.buf = append(w.buf, `\t`...)
			default:
				if b < 0x20 {
					w.buf = append(w.buf, `\u00`...)
					var hx [2]byte
					hex.Encode(hx[:], []byte{b})
					w.buf = append(w.buf, hx[:]...)
				} else {
					w.buf = append(w.buf, b)
				}
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == '\u2028' {
			w.buf = append(w.buf, `\u2028`...)
		} else if r == '\u2029' {
			w.buf = append(w.buf, `\u2029`...)
		} else {
			w.buf = append(w.buf, s[i:i+size]...)
		}
		i += size
	}
	w.buf = append(w.buf, '"')
}

// ============================================================================
// Extended JSON v2 Streaming Order-Preserving Parser
// ============================================================================

// UnmarshalExtJSON parses Canonical or Relaxed MongoDB Extended JSON v2 bytes
// and decodes the resulting BSON document into dst.
// When canonicalOnly is true, bare Relaxed JSON numbers are still accepted per the
// MongoDB Extended JSON v2 parser specification, and strict wrapper validation is enforced.
func UnmarshalExtJSON(data []byte, canonical bool, dst any) error {
	return UnmarshalExtJSONWithOptions(data, canonical, dst, DefaultLimits(), DefaultRegistry)
}

// UnmarshalExtJSONWithOptions parses Extended JSON v2 with custom Limits and Registry.
func UnmarshalExtJSONWithOptions(data []byte, canonical bool, dst any, limits Limits, reg *Registry) error {
	if dst == nil {
		return ErrNilDecodeTarget
	}
	raw, err := ParseExtJSONToRawWithLimits(data, canonical, limits)
	if err != nil {
		return err
	}
	return UnmarshalWithOptions(raw, dst, limits, reg)
}

// ParseExtJSONToRaw parses an Extended JSON v2 document into a Raw BSON 1.1 document,
// preserving exact element order and duplicate keys.
func ParseExtJSONToRaw(data []byte, canonical bool) (Raw, error) {
	return ParseExtJSONToRawWithLimits(data, canonical, DefaultLimits())
}

// ParseExtJSONToRawWithLimits parses an Extended JSON v2 document into Raw BSON with custom Limits.
func ParseExtJSONToRawWithLimits(data []byte, canonical bool, limits Limits) (Raw, error) {
	lim := limits.normalized()
	if len(data) > lim.MaxDocumentSize*4 {
		return nil, ErrDocumentTooLarge
	}
	if !lim.DisableUTF8Validation && !utf8.Valid(data) {
		return nil, ErrInvalidUTF8
	}

	jdec := json.NewDecoder(bytes.NewReader(data))
	jdec.UseNumber()

	tok, err := jdec.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrExtJSONSyntax, err)
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return nil, fmt.Errorf("%w: top-level Extended JSON document must be a JSON object", ErrExtJSONSyntax)
	}

	p := extJSONParser{
		dec:       jdec,
		lim:       lim,
		canonical: canonical,
		w:         newWireWriter(make([]byte, 0, len(data)), lim),
	}

	entries, err := p.readObjectEntries(0)
	if err != nil {
		return nil, err
	}
	if isReservedExtJSONWrapper(entries) {
		return nil, fmt.Errorf("%w: top-level Extended JSON value must be a document, not a scalar type wrapper", ErrExtJSONSyntax)
	}

	// Ensure no trailing tokens after root JSON object unless AllowTrailingBytes is true.
	if !lim.AllowTrailingBytes {
		if extra, err := jdec.Token(); err != io.EOF {
			return nil, fmt.Errorf("%w: unexpected trailing JSON token %v", ErrTrailingBytes, extra)
		}
	}

	mark := p.w.beginDoc()
	if err := p.emitEntriesAsDocBody(entries, 0); err != nil {
		return nil, err
	}
	if err := p.w.endDoc(mark); err != nil {
		return nil, err
	}
	raw := Raw(p.w.buf)
	if err := raw.ValidateWithLimits(lim); err != nil {
		return nil, err
	}
	return raw, nil
}

type jNodeKind uint8

const (
	jNull jNodeKind = iota
	jBool
	jNumber
	jString
	jArray
	jObject
)

type jEntry struct {
	key string
	val jNode
}

type jNode struct {
	kind    jNodeKind
	boolVal bool
	strVal  string
	numVal  json.Number
	arrVal  []jNode
	objVal  []jEntry
}

type extJSONParser struct {
	dec       *json.Decoder
	lim       Limits
	canonical bool
	w         wireWriter
}

func (p *extJSONParser) readNode(depth int) (jNode, error) {
	if depth > p.lim.MaxDepth+2 {
		return jNode{}, ErrMaxDepthExceeded
	}
	tok, err := p.dec.Token()
	if err != nil {
		return jNode{}, fmt.Errorf("%w: %v", ErrExtJSONSyntax, err)
	}
	return p.tokenToNode(tok, depth)
}

func (p *extJSONParser) tokenToNode(tok json.Token, depth int) (jNode, error) {
	switch v := tok.(type) {
	case nil:
		return jNode{kind: jNull}, nil
	case bool:
		return jNode{kind: jBool, boolVal: v}, nil
	case json.Number:
		return jNode{kind: jNumber, numVal: v}, nil
	case string:
		return jNode{kind: jString, strVal: v}, nil
	case json.Delim:
		switch v {
		case '[':
			var arr []jNode
			for p.dec.More() {
				if len(arr) >= p.lim.MaxElements {
					return jNode{}, ErrMaxElementsExceeded
				}
				child, err := p.readNode(depth + 1)
				if err != nil {
					return jNode{}, err
				}
				arr = append(arr, child)
			}
			endTok, err := p.dec.Token()
			if err != nil || endTok != json.Delim(']') {
				return jNode{}, fmt.Errorf("%w: expected ']'", ErrExtJSONSyntax)
			}
			return jNode{kind: jArray, arrVal: arr}, nil
		case '{':
			entries, err := p.readObjectEntries(depth + 1)
			if err != nil {
				return jNode{}, err
			}
			return jNode{kind: jObject, objVal: entries}, nil
		default:
			return jNode{}, fmt.Errorf("%w: unexpected delimiter %q", ErrExtJSONSyntax, v)
		}
	default:
		return jNode{}, ErrExtJSONSyntax
	}
}

func (p *extJSONParser) readObjectEntries(depth int) ([]jEntry, error) {
	if depth > p.lim.MaxDepth+2 {
		return nil, ErrMaxDepthExceeded
	}
	var entries []jEntry
	for p.dec.More() {
		if len(entries) >= p.lim.MaxElements {
			return nil, ErrMaxElementsExceeded
		}
		kTok, err := p.dec.Token()
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrExtJSONSyntax, err)
		}
		keyStr, ok := kTok.(string)
		if !ok {
			return nil, fmt.Errorf("%w: expected object string key", ErrExtJSONSyntax)
		}
		valNode, err := p.readNode(depth + 1)
		if err != nil {
			return nil, err
		}
		entries = append(entries, jEntry{key: keyStr, val: valNode})
	}
	endTok, err := p.dec.Token()
	if err != nil || endTok != json.Delim('}') {
		return nil, fmt.Errorf("%w: expected '}'", ErrExtJSONSyntax)
	}
	return entries, nil
}

func isReservedExtJSONWrapper(entries []jEntry) bool {
	if len(entries) == 0 {
		return false
	}
	for _, e := range entries {
		switch e.key {
		case "$oid", "$symbol", "$numberInt", "$numberLong", "$numberDouble", "$numberDecimal",
			"$binary", "$uuid", "$code", "$scope", "$timestamp", "$regularExpression",
			"$dbPointer", "$date", "$minKey", "$maxKey", "$undefined":
			return true
		}
	}
	return false
}

func (p *extJSONParser) emitEntriesAsDocBody(entries []jEntry, depth int) error {
	if depth > p.lim.MaxDepth {
		return ErrMaxDepthExceeded
	}
	for _, entry := range entries {
		if err := p.emitElement(entry.key, entry.val, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func (p *extJSONParser) emitElement(key string, node jNode, depth int) error {
	if depth > p.lim.MaxDepth {
		return ErrMaxDepthExceeded
	}
	switch node.kind {
	case jNull:
		return p.w.writeElemHeader(TypeNull, key)

	case jBool:
		if err := p.w.writeElemHeader(TypeBoolean, key); err != nil {
			return err
		}
		p.w.writeBool(node.boolVal)
		return nil

	case jString:
		if err := p.w.writeElemHeader(TypeString, key); err != nil {
			return err
		}
		return p.w.writeBSONString(node.strVal)

	case jNumber:
		rawNum := string(node.numVal)
		if !strings.ContainsAny(rawNum, ".eE") {
			if i32, err := strconv.ParseInt(rawNum, 10, 32); err == nil {
				if err := p.w.writeElemHeader(TypeInt32, key); err != nil {
					return err
				}
				p.w.writeInt32(int32(i32))
				return nil
			}
			if i64, err := strconv.ParseInt(rawNum, 10, 64); err == nil {
				if err := p.w.writeElemHeader(TypeInt64, key); err != nil {
					return err
				}
				p.w.writeInt64(i64)
				return nil
			}
		}
		f64, err := strconv.ParseFloat(rawNum, 64)
		if err != nil {
			return fmt.Errorf("%w: invalid number %q: %v", ErrExtJSONSyntax, rawNum, err)
		}
		if err := p.w.writeElemHeader(TypeDouble, key); err != nil {
			return err
		}
		p.w.writeDouble(f64)
		return nil

	case jArray:
		if err := p.w.writeElemHeader(TypeArray, key); err != nil {
			return err
		}
		mark := p.w.beginDoc()
		for i, item := range node.arrVal {
			if err := p.emitElement(arrayIndexKey(i), item, depth+1); err != nil {
				return err
			}
		}
		return p.w.endDoc(mark)

	case jObject:
		if isReservedExtJSONWrapper(node.objVal) {
			return p.emitWrapperElement(key, node.objVal, depth)
		}
		if err := p.w.writeElemHeader(TypeEmbeddedDoc, key); err != nil {
			return err
		}
		mark := p.w.beginDoc()
		if err := p.emitEntriesAsDocBody(node.objVal, depth); err != nil {
			return err
		}
		return p.w.endDoc(mark)

	default:
		return ErrExtJSONSyntax
	}
}

func (p *extJSONParser) emitWrapperElement(key string, entries []jEntry, depth int) error {
	// $code / $scope may have 1 or 2 keys; all other v2 wrappers have exactly 1 outer key.
	if len(entries) == 2 {
		var codeNode, scopeNode *jNode
		for i := range entries {
			switch entries[i].key {
			case "$code":
				codeNode = &entries[i].val
			case "$scope":
				scopeNode = &entries[i].val
			default:
				return fmt.Errorf("%w: unexpected key %q in Extended JSON type wrapper", ErrExtJSONSyntax, entries[i].key)
			}
		}
		if codeNode == nil || scopeNode == nil || codeNode.kind != jString || scopeNode.kind != jObject {
			return fmt.Errorf("%w: invalid $code/$scope wrapper", ErrExtJSONSyntax)
		}
		if isReservedExtJSONWrapper(scopeNode.objVal) {
			return fmt.Errorf("%w: $scope must be a regular document, not a scalar wrapper", ErrExtJSONSyntax)
		}
		if err := p.w.writeElemHeader(TypeCodeWithScope, key); err != nil {
			return err
		}
		cwsMark := len(p.w.buf)
		p.w.buf = append(p.w.buf, 0, 0, 0, 0)
		if err := p.w.writeBSONString(codeNode.strVal); err != nil {
			return err
		}
		docMark := p.w.beginDoc()
		if err := p.emitEntriesAsDocBody(scopeNode.objVal, depth+1); err != nil {
			return err
		}
		if err := p.w.endDoc(docMark); err != nil {
			return err
		}
		cwsLen := len(p.w.buf) - cwsMark
		p.w.buf[cwsMark] = byte(cwsLen)
		p.w.buf[cwsMark+1] = byte(cwsLen >> 8)
		p.w.buf[cwsMark+2] = byte(cwsLen >> 16)
		p.w.buf[cwsMark+3] = byte(cwsLen >> 24)
		return nil
	}

	if len(entries) != 1 {
		return fmt.Errorf("%w: Extended JSON type wrapper must not contain extra keys", ErrExtJSONSyntax)
	}

	wKey := entries[0].key
	wVal := entries[0].val

	switch wKey {
	case "$oid":
		if wVal.kind != jString {
			return fmt.Errorf("%w: $oid must be a string", ErrExtJSONSyntax)
		}
		id, err := ObjectIDFromHex(wVal.strVal)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrExtJSONSyntax, err)
		}
		if err := p.w.writeElemHeader(TypeObjectID, key); err != nil {
			return err
		}
		p.w.writeObjectID(id)
		return nil

	case "$symbol":
		if wVal.kind != jString {
			return fmt.Errorf("%w: $symbol must be a string", ErrExtJSONSyntax)
		}
		if err := p.w.writeElemHeader(TypeSymbol, key); err != nil {
			return err
		}
		return p.w.writeBSONString(wVal.strVal)

	case "$numberInt":
		if wVal.kind != jString {
			return fmt.Errorf("%w: $numberInt must be a string", ErrExtJSONSyntax)
		}
		v, err := strconv.ParseInt(wVal.strVal, 10, 32)
		if err != nil {
			return fmt.Errorf("%w: invalid $numberInt %q: %v", ErrExtJSONSyntax, wVal.strVal, err)
		}
		if err := p.w.writeElemHeader(TypeInt32, key); err != nil {
			return err
		}
		p.w.writeInt32(int32(v))
		return nil

	case "$numberLong":
		if wVal.kind != jString {
			return fmt.Errorf("%w: $numberLong must be a string", ErrExtJSONSyntax)
		}
		v, err := strconv.ParseInt(wVal.strVal, 10, 64)
		if err != nil {
			return fmt.Errorf("%w: invalid $numberLong %q: %v", ErrExtJSONSyntax, wVal.strVal, err)
		}
		if err := p.w.writeElemHeader(TypeInt64, key); err != nil {
			return err
		}
		p.w.writeInt64(v)
		return nil

	case "$numberDouble":
		if wVal.kind != jString {
			return fmt.Errorf("%w: $numberDouble must be a string", ErrExtJSONSyntax)
		}
		var f float64
		switch wVal.strVal {
		case "Infinity", "+Infinity":
			f = math.Inf(1)
		case "-Infinity":
			f = math.Inf(-1)
		case "NaN":
			f = math.NaN()
		default:
			if strings.EqualFold(wVal.strVal, "inf") || strings.EqualFold(wVal.strVal, "+inf") || strings.EqualFold(wVal.strVal, "-inf") || strings.EqualFold(wVal.strVal, "nan") {
				return fmt.Errorf("%w: $numberDouble non-finite token must be exact Infinity, -Infinity, or NaN", ErrExtJSONSyntax)
			}
			var err error
			f, err = strconv.ParseFloat(wVal.strVal, 64)
			if err != nil {
				return fmt.Errorf("%w: invalid $numberDouble %q: %v", ErrExtJSONSyntax, wVal.strVal, err)
			}
		}
		if err := p.w.writeElemHeader(TypeDouble, key); err != nil {
			return err
		}
		p.w.writeDouble(f)
		return nil

	case "$numberDecimal":
		if wVal.kind != jString {
			return fmt.Errorf("%w: $numberDecimal must be a string", ErrExtJSONSyntax)
		}
		d, err := ParseDecimal128(wVal.strVal)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrExtJSONSyntax, err)
		}
		if err := p.w.writeElemHeader(TypeDecimal128, key); err != nil {
			return err
		}
		p.w.writeDecimal128(d)
		return nil

	case "$binary":
		if wVal.kind != jObject || len(wVal.objVal) != 2 {
			return fmt.Errorf("%w: $binary must be an object with base64 and subType fields", ErrExtJSONSyntax)
		}
		var b64Str, subStr string
		var hasB64, hasSub bool
		for _, subE := range wVal.objVal {
			switch subE.key {
			case "base64":
				if subE.val.kind != jString || hasB64 {
					return fmt.Errorf("%w: invalid $binary.base64", ErrExtJSONSyntax)
				}
				b64Str = subE.val.strVal
				hasB64 = true
			case "subType":
				if subE.val.kind != jString || hasSub {
					return fmt.Errorf("%w: invalid $binary.subType", ErrExtJSONSyntax)
				}
				subStr = subE.val.strVal
				hasSub = true
			default:
				return fmt.Errorf("%w: unknown $binary key %q", ErrExtJSONSyntax, subE.key)
			}
		}
		if !hasB64 || !hasSub {
			return fmt.Errorf("%w: $binary requires both base64 and subType", ErrExtJSONSyntax)
		}
		if len(subStr) == 1 {
			subStr = "0" + subStr
		}
		if len(subStr) != 2 {
			return fmt.Errorf("%w: $binary.subType must be 1 or 2 hex digits", ErrExtJSONSyntax)
		}
		subBytes, err := hex.DecodeString(subStr)
		if err != nil {
			return fmt.Errorf("%w: invalid $binary.subType hex: %v", ErrExtJSONSyntax, err)
		}
		decoded, err := base64.StdEncoding.DecodeString(b64Str)
		if err != nil {
			return fmt.Errorf("%w: invalid $binary.base64: %v", ErrExtJSONSyntax, err)
		}
		if len(decoded) > p.lim.MaxAllocationBytes {
			return ErrAllocationLimitExceeded
		}
		if err := p.w.writeElemHeader(TypeBinary, key); err != nil {
			return err
		}
		return p.w.writeBinary(subBytes[0], decoded)

	case "$uuid":
		if wVal.kind != jString {
			return fmt.Errorf("%w: $uuid must be a string", ErrExtJSONSyntax)
		}
		u, err := ParseUUID(wVal.strVal)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrExtJSONSyntax, err)
		}
		if err := p.w.writeElemHeader(TypeBinary, key); err != nil {
			return err
		}
		return p.w.writeBinary(SubtypeUUID, u[:])

	case "$code":
		if wVal.kind != jString {
			return fmt.Errorf("%w: $code must be a string", ErrExtJSONSyntax)
		}
		if err := p.w.writeElemHeader(TypeJavaScript, key); err != nil {
			return err
		}
		return p.w.writeBSONString(wVal.strVal)

	case "$timestamp":
		if wVal.kind != jObject || len(wVal.objVal) != 2 {
			return fmt.Errorf("%w: $timestamp must be an object with t and i fields", ErrExtJSONSyntax)
		}
		var tVal, iVal uint32
		var hasT, hasI bool
		for _, subE := range wVal.objVal {
			switch subE.key {
			case "t":
				if subE.val.kind != jNumber || hasT {
					return fmt.Errorf("%w: invalid $timestamp.t", ErrExtJSONSyntax)
				}
				u, err := strconv.ParseUint(string(subE.val.numVal), 10, 32)
				if err != nil {
					return fmt.Errorf("%w: invalid $timestamp.t: %v", ErrExtJSONSyntax, err)
				}
				tVal = uint32(u)
				hasT = true
			case "i":
				if subE.val.kind != jNumber || hasI {
					return fmt.Errorf("%w: invalid $timestamp.i", ErrExtJSONSyntax)
				}
				u, err := strconv.ParseUint(string(subE.val.numVal), 10, 32)
				if err != nil {
					return fmt.Errorf("%w: invalid $timestamp.i: %v", ErrExtJSONSyntax, err)
				}
				iVal = uint32(u)
				hasI = true
			default:
				return fmt.Errorf("%w: unknown $timestamp key %q", ErrExtJSONSyntax, subE.key)
			}
		}
		if !hasT || !hasI {
			return fmt.Errorf("%w: $timestamp requires both t and i", ErrExtJSONSyntax)
		}
		if err := p.w.writeElemHeader(TypeTimestamp, key); err != nil {
			return err
		}
		p.w.writeTimestamp(Timestamp{T: tVal, I: iVal})
		return nil

	case "$regularExpression":
		if wVal.kind != jObject || len(wVal.objVal) != 2 {
			return fmt.Errorf("%w: $regularExpression must have pattern and options", ErrExtJSONSyntax)
		}
		var pat, opts string
		var hasPat, hasOpts bool
		for _, subE := range wVal.objVal {
			switch subE.key {
			case "pattern":
				if subE.val.kind != jString || hasPat {
					return fmt.Errorf("%w: invalid $regularExpression.pattern", ErrExtJSONSyntax)
				}
				pat = subE.val.strVal
				hasPat = true
			case "options":
				if subE.val.kind != jString || hasOpts {
					return fmt.Errorf("%w: invalid $regularExpression.options", ErrExtJSONSyntax)
				}
				opts = subE.val.strVal
				hasOpts = true
			default:
				return fmt.Errorf("%w: unknown $regularExpression key %q", ErrExtJSONSyntax, subE.key)
			}
		}
		if !hasPat || !hasOpts {
			return fmt.Errorf("%w: $regularExpression requires both pattern and options", ErrExtJSONSyntax)
		}
		rx := Regex{Pattern: pat, Options: opts}
		if err := rx.Validate(); err != nil {
			return err
		}
		if err := p.w.writeElemHeader(TypeRegex, key); err != nil {
			return err
		}
		return p.w.writeRegex(rx)

	case "$dbPointer":
		if wVal.kind != jObject || len(wVal.objVal) != 2 {
			return fmt.Errorf("%w: $dbPointer must have $ref and $id", ErrExtJSONSyntax)
		}
		var refStr string
		var oid ObjectID
		var hasRef, hasID bool
		for _, subE := range wVal.objVal {
			switch subE.key {
			case "$ref":
				if subE.val.kind != jString || hasRef {
					return fmt.Errorf("%w: invalid $dbPointer.$ref", ErrExtJSONSyntax)
				}
				refStr = subE.val.strVal
				hasRef = true
			case "$id":
				if subE.val.kind != jObject || len(subE.val.objVal) != 1 || subE.val.objVal[0].key != "$oid" || subE.val.objVal[0].val.kind != jString || hasID {
					return fmt.Errorf("%w: invalid $dbPointer.$id", ErrExtJSONSyntax)
				}
				var err error
				oid, err = ObjectIDFromHex(subE.val.objVal[0].val.strVal)
				if err != nil {
					return fmt.Errorf("%w: %v", ErrExtJSONSyntax, err)
				}
				hasID = true
			default:
				return fmt.Errorf("%w: unknown $dbPointer key %q", ErrExtJSONSyntax, subE.key)
			}
		}
		if !hasRef || !hasID {
			return fmt.Errorf("%w: $dbPointer requires both $ref and $id", ErrExtJSONSyntax)
		}
		if err := p.w.writeElemHeader(TypeDBPointer, key); err != nil {
			return err
		}
		if err := p.w.writeBSONString(refStr); err != nil {
			return err
		}
		p.w.writeObjectID(oid)
		return nil

	case "$date":
		ms, err := parseExtJSONDate(wVal)
		if err != nil {
			return err
		}
		if err := p.w.writeElemHeader(TypeDateTime, key); err != nil {
			return err
		}
		p.w.writeInt64(ms)
		return nil

	case "$minKey":
		if wVal.kind != jNumber || string(wVal.numVal) != "1" {
			return fmt.Errorf("%w: $minKey value must be integer 1", ErrExtJSONSyntax)
		}
		return p.w.writeElemHeader(TypeMinKey, key)

	case "$maxKey":
		if wVal.kind != jNumber || string(wVal.numVal) != "1" {
			return fmt.Errorf("%w: $maxKey value must be integer 1", ErrExtJSONSyntax)
		}
		return p.w.writeElemHeader(TypeMaxKey, key)

	case "$undefined":
		if wVal.kind != jBool || !wVal.boolVal {
			return fmt.Errorf("%w: $undefined value must be boolean true", ErrExtJSONSyntax)
		}
		return p.w.writeElemHeader(TypeUndefined, key)

	default:
		return fmt.Errorf("%w: invalid Extended JSON wrapper key %q", ErrExtJSONSyntax, wKey)
	}
}

func parseExtJSONDate(node jNode) (int64, error) {
	switch node.kind {
	case jObject:
		if len(node.objVal) != 1 || node.objVal[0].key != "$numberLong" || node.objVal[0].val.kind != jString {
			return 0, fmt.Errorf("%w: $date object must contain single $numberLong string", ErrExtJSONSyntax)
		}
		ms, err := strconv.ParseInt(node.objVal[0].val.strVal, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%w: invalid $date.$numberLong: %v", ErrExtJSONSyntax, err)
		}
		return ms, nil

	case jString:
		layouts := []string{
			time.RFC3339Nano,
			"2006-01-02T15:04:05.999999999-0700",
			"2006-01-02T15:04:05-0700",
			"20060102T150405Z",
			"20060102T150405.999Z",
		}
		for _, layout := range layouts {
			if tm, err := time.Parse(layout, node.strVal); err == nil {
				dt, err := NewDateTimeFromTime(tm)
				if err != nil {
					return 0, err
				}
				return int64(dt), nil
			}
		}
		return 0, fmt.Errorf("%w: invalid ISO-8601 $date string %q", ErrExtJSONSyntax, node.strVal)

	default:
		return 0, fmt.Errorf("%w: $date must be ISO-8601 string or {$numberLong} object", ErrExtJSONSyntax)
	}
}
