package sqlite

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

type jsonNodeKind uint8

const (
	jnNull jsonNodeKind = iota
	jnBool
	jnInt
	jnFloat
	jnString
	jnArray
	jnObject
)

type jsonObjMember struct {
	key string
	val *jsonNode
}

type jsonNode struct {
	kind jsonNodeKind
	bval bool
	i64  int64
	f64  float64
	sval string
	arr  []*jsonNode
	obj  []jsonObjMember
}

func cloneJSONNode(n *jsonNode) *jsonNode {
	if n == nil {
		return nil
	}
	cp := *n
	if n.kind == jnArray {
		cp.arr = make([]*jsonNode, len(n.arr))
		for i, el := range n.arr {
			cp.arr[i] = cloneJSONNode(el)
		}
	} else if n.kind == jnObject {
		cp.obj = make([]jsonObjMember, len(n.obj))
		for i, m := range n.obj {
			cp.obj[i] = jsonObjMember{key: m.key, val: cloneJSONNode(m.val)}
		}
	}
	return &cp
}

func (n *jsonNode) sqliteTypeName() string {
	if n == nil {
		return "null"
	}
	switch n.kind {
	case jnNull:
		return "null"
	case jnBool:
		if n.bval {
			return "true"
		}
		return "false"
	case jnInt:
		return "integer"
	case jnFloat:
		return "real"
	case jnString:
		return "text"
	case jnArray:
		return "array"
	case jnObject:
		return "object"
	default:
		return "null"
	}
}

func parseJSONNode(raw string) (*jsonNode, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !json.Valid([]byte(trimmed)) {
		return nil, fmt.Errorf("%w: malformed JSON", ErrTypeMismatch)
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	node, err := decodeJSONTokenStream(dec)
	if err != nil {
		return nil, fmt.Errorf("%w: malformed JSON: %v", ErrTypeMismatch, err)
	}
	if _, extraErr := dec.Token(); extraErr != io.EOF {
		return nil, fmt.Errorf("%w: malformed JSON: trailing data", ErrTypeMismatch)
	}
	return node, nil
}

func decodeJSONTokenStream(dec *json.Decoder) (*jsonNode, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	return decodeJSONFromToken(dec, tok)
}

func decodeJSONFromToken(dec *json.Decoder, tok json.Token) (*jsonNode, error) {
	switch v := tok.(type) {
	case nil:
		return &jsonNode{kind: jnNull}, nil
	case bool:
		return &jsonNode{kind: jnBool, bval: v}, nil
	case json.Number:
		s := v.String()
		if !strings.ContainsAny(s, ".eE") {
			if iv, err := strconv.ParseInt(s, 10, 64); err == nil {
				return &jsonNode{kind: jnInt, i64: iv}, nil
			}
		}
		fv, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, err
		}
		return &jsonNode{kind: jnFloat, f64: fv}, nil
	case string:
		return &jsonNode{kind: jnString, sval: v}, nil
	case json.Delim:
		switch v {
		case '[':
			var arr []*jsonNode
			for dec.More() {
				el, err := decodeJSONTokenStream(dec)
				if err != nil {
					return nil, err
				}
				arr = append(arr, el)
			}
			endTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			if endTok != json.Delim(']') {
				return nil, fmt.Errorf("expected ']'")
			}
			return &jsonNode{kind: jnArray, arr: arr}, nil
		case '{':
			var obj []jsonObjMember
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				ks, ok := kt.(string)
				if !ok {
					return nil, fmt.Errorf("expected string key")
				}
				val, err := decodeJSONTokenStream(dec)
				if err != nil {
					return nil, err
				}
				obj = append(obj, jsonObjMember{key: ks, val: val})
			}
			endTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			if endTok != json.Delim('}') {
				return nil, fmt.Errorf("expected '}'")
			}
			return &jsonNode{kind: jnObject, obj: obj}, nil
		default:
			return nil, fmt.Errorf("unexpected delimiter %v", v)
		}
	default:
		return nil, fmt.Errorf("unexpected token %T", tok)
	}
}

func marshalJSONNode(n *jsonNode) string {
	var b strings.Builder
	writeJSONNode(&b, n)
	return b.String()
}

func writeJSONNode(b *strings.Builder, n *jsonNode) {
	if n == nil {
		b.WriteString("null")
		return
	}
	switch n.kind {
	case jnNull:
		b.WriteString("null")
	case jnBool:
		if n.bval {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case jnInt:
		b.WriteString(strconv.FormatInt(n.i64, 10))
	case jnFloat:
		if math.IsNaN(n.f64) || math.IsInf(n.f64, 0) {
			b.WriteString("null")
			return
		}
		s := strconv.FormatFloat(n.f64, 'g', -1, 64)
		if !strings.ContainsAny(s, ".eE") {
			s += ".0"
		}
		b.WriteString(s)
	case jnString:
		writeJSONString(b, n.sval)
	case jnArray:
		b.WriteByte('[')
		for i, el := range n.arr {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSONNode(b, el)
		}
		b.WriteByte(']')
	case jnObject:
		b.WriteByte('{')
		for i, m := range n.obj {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSONString(b, m.key)
			b.WriteByte(':')
			writeJSONNode(b, m.val)
		}
		b.WriteByte('}')
	}
}

func writeJSONString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if c < 0x20 {
				b.WriteString(`\u00`)
				const hex = "0123456789abcdef"
				b.WriteByte(hex[c>>4])
				b.WriteByte(hex[c&0x0f])
			} else {
				b.WriteByte(c)
			}
		}
	}
	b.WriteByte('"')
}

func valueToJSONNode(v Value) (*jsonNode, error) {
	switch v.Kind() {
	case KindNull:
		return &jsonNode{kind: jnNull}, nil
	case KindInt64:
		return &jsonNode{kind: jnInt, i64: v.Int64()}, nil
	case KindFloat64:
		return &jsonNode{kind: jnFloat, f64: v.Float64()}, nil
	case KindText:
		if v.isJSON {
			n, err := parseJSONNode(v.Text())
			if err == nil {
				return n, nil
			}
		}
		return &jsonNode{kind: jnString, sval: v.Text()}, nil
	case KindBlob:
		if n, err := decodeJSONBNode(v.blob); err == nil {
			return n, nil
		}
		return nil, fmt.Errorf("%w: JSON cannot hold BLOB values", ErrTypeMismatch)
	default:
		return &jsonNode{kind: jnNull}, nil
	}
}

// jsonNodeToSQLValue converts a jsonNode to SQLite scalar/JSON Value (used by json_extract and ->>).
func jsonNodeToSQLValue(n *jsonNode) Value {
	if n == nil {
		return NullValue()
	}
	switch n.kind {
	case jnNull:
		return NullValue()
	case jnBool:
		if n.bval {
			return IntValue(1)
		}
		return IntValue(0)
	case jnInt:
		return IntValue(n.i64)
	case jnFloat:
		return FloatValue(n.f64)
	case jnString:
		return TextValue(n.sval)
	case jnArray, jnObject:
		return jsonTextValue(marshalJSONNode(n))
	default:
		return NullValue()
	}
}

// jsonNodeAtomValue returns the `atom` column value for json_each / json_tree
// (scalar value for primitives, NULL for array/object).
func jsonNodeAtomValue(n *jsonNode) Value {
	if n == nil || n.kind == jnArray || n.kind == jnObject {
		return NullValue()
	}
	return jsonNodeToSQLValue(n)
}

// ---------------------------------------------------------------------------
// SQLite JSON Path Parser & Evaluator ($, $.a.b, $."a.b", $[0], $[#-1], $[#])
// ---------------------------------------------------------------------------

type jsonPathStepKind uint8

const (
	jpObjectKey jsonPathStepKind = iota
	jpArrayIndex
	jpArrayFromEnd // $[#-K] where offsetFromEnd = K (>= 1)
	jpArrayAppend  // $[#]
)

type jsonPathStep struct {
	kind          jsonPathStepKind
	key           string
	index         int
	offsetFromEnd int
}

func parseJSONPath(p string) ([]jsonPathStep, error) {
	if p == "" || p[0] != '$' {
		return nil, fmt.Errorf("%w: JSON path error near %q", ErrSyntax, p)
	}
	var steps []jsonPathStep
	i := 1
	for i < len(p) {
		switch p[i] {
		case '.':
			i++
			if i >= len(p) {
				return nil, fmt.Errorf("%w: JSON path error near %q", ErrSyntax, p)
			}
			if p[i] == '"' {
				// Quoted object key: $."foo.bar"
				i++
				var kb strings.Builder
				closed := false
				for i < len(p) {
					c := p[i]
					if c == '"' {
						i++
						closed = true
						break
					}
					if c == '\\' {
						i++
						if i >= len(p) {
							return nil, fmt.Errorf("%w: JSON path bad escape in %q", ErrSyntax, p)
						}
						switch p[i] {
						case '"', '\\', '/':
							kb.WriteByte(p[i])
						case 'b':
							kb.WriteByte('\b')
						case 'f':
							kb.WriteByte('\f')
						case 'n':
							kb.WriteByte('\n')
						case 'r':
							kb.WriteByte('\r')
						case 't':
							kb.WriteByte('\t')
						default:
							kb.WriteByte(p[i])
						}
						i++
						continue
					}
					kb.WriteByte(c)
					i++
				}
				if !closed {
					return nil, fmt.Errorf("%w: unclosed quote in JSON path %q", ErrSyntax, p)
				}
				steps = append(steps, jsonPathStep{kind: jpObjectKey, key: kb.String()})
			} else {
				start := i
				for i < len(p) && p[i] != '.' && p[i] != '[' {
					if p[i] == '"' {
						return nil, fmt.Errorf("%w: unexpected quote in JSON path %q", ErrSyntax, p)
					}
					i++
				}
				if i == start {
					return nil, fmt.Errorf("%w: empty object key in JSON path %q", ErrSyntax, p)
				}
				steps = append(steps, jsonPathStep{kind: jpObjectKey, key: p[start:i]})
			}

		case '[':
			i++
			if i >= len(p) {
				return nil, fmt.Errorf("%w: unclosed '[' in JSON path %q", ErrSyntax, p)
			}
			closeIdx := strings.IndexByte(p[i:], ']')
			if closeIdx < 0 {
				return nil, fmt.Errorf("%w: unclosed '[' in JSON path %q", ErrSyntax, p)
			}
			inside := p[i : i+closeIdx]
			i += closeIdx + 1
			if inside == "#" {
				steps = append(steps, jsonPathStep{kind: jpArrayAppend})
			} else if strings.HasPrefix(inside, "#-") {
				off, err := strconv.Atoi(inside[2:])
				if err != nil || off < 1 {
					return nil, fmt.Errorf("%w: invalid array index %q in JSON path %q", ErrSyntax, inside, p)
				}
				steps = append(steps, jsonPathStep{kind: jpArrayFromEnd, offsetFromEnd: off})
			} else {
				idx, err := strconv.Atoi(inside)
				if err != nil || idx < 0 {
					return nil, fmt.Errorf("%w: invalid array index %q in JSON path %q", ErrSyntax, inside, p)
				}
				steps = append(steps, jsonPathStep{kind: jpArrayIndex, index: idx})
			}

		default:
			return nil, fmt.Errorf("%w: JSON path error near %q", ErrSyntax, p[i:])
		}
	}
	return steps, nil
}

func resolveArrayStepIndex(arrLen int, step jsonPathStep) (int, bool) {
	switch step.kind {
	case jpArrayIndex:
		if step.index >= 0 && step.index < arrLen {
			return step.index, true
		}
		return -1, false
	case jpArrayFromEnd:
		idx := arrLen - step.offsetFromEnd
		if idx >= 0 && idx < arrLen {
			return idx, true
		}
		return -1, false
	default:
		return -1, false
	}
}

func lookupJSONPath(root *jsonNode, steps []jsonPathStep) (*jsonNode, bool) {
	cur := root
	for _, st := range steps {
		if cur == nil {
			return nil, false
		}
		switch st.kind {
		case jpObjectKey:
			if cur.kind != jnObject {
				return nil, false
			}
			var found *jsonNode
			for i := range cur.obj {
				if cur.obj[i].key == st.key {
					found = cur.obj[i].val
					break
				}
			}
			if found == nil {
				return nil, false
			}
			cur = found

		case jpArrayIndex, jpArrayFromEnd:
			if cur.kind != jnArray {
				return nil, false
			}
			idx, ok := resolveArrayStepIndex(len(cur.arr), st)
			if !ok {
				return nil, false
			}
			cur = cur.arr[idx]

		case jpArrayAppend:
			return nil, false
		}
	}
	return cur, true
}

// lookupJSONPathWithFullkey also returns the canonical fullkey and immediate key (for json_each / json_tree root_path).
func lookupJSONPathWithFullkey(root *jsonNode, steps []jsonPathStep) (*jsonNode, string, Value, bool) {
	cur := root
	fullkey := "$"
	lastKey := NullValue()
	for _, st := range steps {
		if cur == nil {
			return nil, "", NullValue(), false
		}
		switch st.kind {
		case jpObjectKey:
			if cur.kind != jnObject {
				return nil, "", NullValue(), false
			}
			var found *jsonNode
			for i := range cur.obj {
				if cur.obj[i].key == st.key {
					found = cur.obj[i].val
					break
				}
			}
			if found == nil {
				return nil, "", NullValue(), false
			}
			fullkey = appendJSONFullkeyMember(fullkey, st.key)
			lastKey = TextValue(st.key)
			cur = found

		case jpArrayIndex, jpArrayFromEnd:
			if cur.kind != jnArray {
				return nil, "", NullValue(), false
			}
			idx, ok := resolveArrayStepIndex(len(cur.arr), st)
			if !ok {
				return nil, "", NullValue(), false
			}
			fullkey = fmt.Sprintf("%s[%d]", fullkey, idx)
			lastKey = IntValue(int64(idx))
			cur = cur.arr[idx]

		case jpArrayAppend:
			return nil, "", NullValue(), false
		}
	}
	return cur, fullkey, lastKey, true
}

func appendJSONFullkeyMember(base, key string) string {
	needsQuote := key == ""
	for i := 0; i < len(key) && !needsQuote; i++ {
		c := key[i]
		if c == '.' || c == '"' || c == '[' || c == ']' || c < 0x20 {
			needsQuote = true
		}
	}
	if !needsQuote {
		return base + "." + key
	}
	var b strings.Builder
	b.WriteString(base)
	b.WriteByte('.')
	writeJSONString(&b, key)
	return b.String()
}

type jsonMutateMode uint8

const (
	jMutSet jsonMutateMode = iota
	jMutInsert
	jMutReplace
)

func mutateJSONPath(root *jsonNode, steps []jsonPathStep, newVal *jsonNode, mode jsonMutateMode) *jsonNode {
	if len(steps) == 0 {
		if mode == jMutInsert {
			// Root '$' already exists; json_insert does not overwrite existing values.
			return root
		}
		return cloneJSONNode(newVal)
	}
	mutateJSONStep(root, steps, newVal, mode)
	return root
}

func autoVivifyContainerForNext(next jsonPathStep) (*jsonNode, bool) {
	switch next.kind {
	case jpObjectKey:
		return &jsonNode{kind: jnObject}, true
	case jpArrayAppend:
		return &jsonNode{kind: jnArray}, true
	case jpArrayIndex:
		if next.index == 0 {
			return &jsonNode{kind: jnArray}, true
		}
		return nil, false
	default:
		return nil, false
	}
}

func mutateJSONStep(cur *jsonNode, steps []jsonPathStep, newVal *jsonNode, mode jsonMutateMode) {
	if cur == nil || len(steps) == 0 {
		return
	}
	st := steps[0]
	isLeaf := len(steps) == 1

	switch st.kind {
	case jpObjectKey:
		if cur.kind != jnObject {
			return
		}
		idx := -1
		for i := range cur.obj {
			if cur.obj[i].key == st.key {
				idx = i
				break
			}
		}
		if isLeaf {
			if idx >= 0 {
				if mode == jMutSet || mode == jMutReplace {
					cur.obj[idx].val = cloneJSONNode(newVal)
				}
			} else {
				if mode == jMutSet || mode == jMutInsert {
					cur.obj = append(cur.obj, jsonObjMember{key: st.key, val: cloneJSONNode(newVal)})
				}
			}
			return
		}
		if idx >= 0 {
			mutateJSONStep(cur.obj[idx].val, steps[1:], newVal, mode)
			return
		}
		if mode == jMutReplace {
			return
		}
		child, ok := autoVivifyContainerForNext(steps[1])
		if !ok {
			return
		}
		mutateJSONStep(child, steps[1:], newVal, mode)
		cur.obj = append(cur.obj, jsonObjMember{key: st.key, val: child})

	case jpArrayAppend:
		if cur.kind != jnArray || mode == jMutReplace {
			return
		}
		if isLeaf {
			cur.arr = append(cur.arr, cloneJSONNode(newVal))
			return
		}
		child, ok := autoVivifyContainerForNext(steps[1])
		if !ok {
			return
		}
		mutateJSONStep(child, steps[1:], newVal, mode)
		cur.arr = append(cur.arr, child)

	case jpArrayIndex, jpArrayFromEnd:
		if cur.kind != jnArray {
			return
		}
		idx, ok := resolveArrayStepIndex(len(cur.arr), st)
		if isLeaf {
			if ok {
				if mode == jMutSet || mode == jMutReplace {
					cur.arr[idx] = cloneJSONNode(newVal)
				}
			} else if st.kind == jpArrayIndex && st.index == len(cur.arr) && (mode == jMutSet || mode == jMutInsert) {
				cur.arr = append(cur.arr, cloneJSONNode(newVal))
			}
			return
		}
		if ok {
			mutateJSONStep(cur.arr[idx], steps[1:], newVal, mode)
			return
		}
		if st.kind == jpArrayIndex && st.index == len(cur.arr) && mode != jMutReplace {
			child, okViv := autoVivifyContainerForNext(steps[1])
			if okViv {
				mutateJSONStep(child, steps[1:], newVal, mode)
				cur.arr = append(cur.arr, child)
			}
		}
	}
}

func removeJSONPath(root *jsonNode, steps []jsonPathStep) (*jsonNode, bool) {
	if len(steps) == 0 {
		// SQLite json_remove(x, '$') returns NULL.
		return nil, true
	}
	removeJSONStep(root, steps)
	return root, false
}

func removeJSONStep(cur *jsonNode, steps []jsonPathStep) {
	if cur == nil || len(steps) == 0 {
		return
	}
	st := steps[0]
	isLeaf := len(steps) == 1

	switch st.kind {
	case jpObjectKey:
		if cur.kind != jnObject {
			return
		}
		for i := range cur.obj {
			if cur.obj[i].key == st.key {
				if isLeaf {
					cur.obj = append(cur.obj[:i], cur.obj[i+1:]...)
				} else {
					removeJSONStep(cur.obj[i].val, steps[1:])
				}
				return
			}
		}

	case jpArrayIndex, jpArrayFromEnd:
		if cur.kind != jnArray {
			return
		}
		idx, ok := resolveArrayStepIndex(len(cur.arr), st)
		if !ok {
			return
		}
		if isLeaf {
			cur.arr = append(cur.arr[:idx], cur.arr[idx+1:]...)
		} else {
			removeJSONStep(cur.arr[idx], steps[1:])
		}
	}
}

// ---------------------------------------------------------------------------
// Scalar JSON Functions & Operators (-> and ->>)
// ---------------------------------------------------------------------------

// evalJSONArrow implements SQLite 3.38+ `expr -> path` (asSQL=false) and `expr ->> path` (asSQL=true).
func evalJSONArrow(lv, rv Value, asSQL bool) (Value, error) {
	if lv.IsNull() || rv.IsNull() {
		return NullValue(), nil
	}
	if lv.Kind() == KindBlob {
		return evalJSONArrowBlob(lv.blob, rv, asSQL)
	}
	if lv.Kind() != KindText {
		return NullValue(), nil
	}
	root, err := parseJSONNode(lv.Text())
	if err != nil {
		return Value{}, err
	}

	var steps []jsonPathStep
	switch rv.Kind() {
	case KindInt64:
		iv := int(rv.Int64())
		if iv < 0 {
			steps = []jsonPathStep{{kind: jpArrayFromEnd, offsetFromEnd: -iv}}
		} else {
			steps = []jsonPathStep{{kind: jpArrayIndex, index: iv}}
		}
	default:
		rhs := rv.AsString()
		if strings.HasPrefix(rhs, "$") {
			steps, err = parseJSONPath(rhs)
			if err != nil {
				return Value{}, err
			}
		} else {
			steps = []jsonPathStep{{kind: jpObjectKey, key: rhs}}
		}
	}

	target, ok := lookupJSONPath(root, steps)
	if !ok {
		return NullValue(), nil
	}
	if asSQL {
		return jsonNodeToSQLValue(target), nil
	}
	return jsonTextValue(marshalJSONNode(target)), nil
}

func evalJSONScalarFunc(ec *evalContext, fc *FuncCallExpr) (Value, error) {
	switch fc.Name {
	case "JSON":
		if len(fc.Args) != 1 {
			return Value{}, fmt.Errorf("%w: json() expects 1 argument", ErrSyntax)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil {
			return Value{}, err
		}
		if v.IsNull() {
			return NullValue(), nil
		}
		if v.Kind() == KindBlob {
			txt, err := DecodeJSONB(v.blob)
			if err != nil {
				return Value{}, err
			}
			return jsonTextValue(txt), nil
		}
		if v.Kind() != KindText {
			return Value{}, fmt.Errorf("%w: json() argument must be JSON text", ErrTypeMismatch)
		}
		node, err := parseJSONNode(v.Text())
		if err != nil {
			return Value{}, err
		}
		return jsonTextValue(marshalJSONNode(node)), nil

	case "JSON_VALID":
		return evalJSONValidWithFlags(ec, fc)

	case "JSON_TYPE":
		if len(fc.Args) < 1 || len(fc.Args) > 2 {
			return Value{}, fmt.Errorf("%w: json_type() expects 1 or 2 arguments", ErrSyntax)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil {
			return Value{}, err
		}
		if v.IsNull() {
			return NullValue(), nil
		}
		if v.Kind() == KindBlob {
			if len(fc.Args) == 1 {
				hdrLen, elemType, payloadLen, ok := readJSONBHeader(v.blob)
				if !ok || hdrLen+payloadLen != len(v.blob) {
					return Value{}, fmt.Errorf("%w: malformed JSONB", ErrTypeMismatch)
				}
				return TextValue(jsonbTypeString(elemType)), nil
			}
			pv, err := evalExpr(ec, fc.Args[1])
			if err != nil {
				return Value{}, err
			}
			if pv.IsNull() {
				return NullValue(), nil
			}
			steps, err := parseJSONPath(pv.AsString())
			if err != nil {
				return Value{}, err
			}
			elem, found, err := lookupJSONBPath(v.blob, steps)
			if err != nil {
				return Value{}, err
			}
			if !found {
				return NullValue(), nil
			}
			_, elemType, _, ok := readJSONBHeader(elem)
			if !ok {
				return Value{}, fmt.Errorf("%w: malformed JSONB", ErrTypeMismatch)
			}
			return TextValue(jsonbTypeString(elemType)), nil
		}
		if v.Kind() != KindText {
			return Value{}, fmt.Errorf("%w: malformed JSON", ErrTypeMismatch)
		}
		root, err := parseJSONNode(v.Text())
		if err != nil {
			return Value{}, err
		}
		if len(fc.Args) == 1 {
			return TextValue(root.sqliteTypeName()), nil
		}
		pv, err := evalExpr(ec, fc.Args[1])
		if err != nil {
			return Value{}, err
		}
		if pv.IsNull() {
			return NullValue(), nil
		}
		steps, err := parseJSONPath(pv.AsString())
		if err != nil {
			return Value{}, err
		}
		target, ok := lookupJSONPath(root, steps)
		if !ok {
			return NullValue(), nil
		}
		return TextValue(target.sqliteTypeName()), nil

	case "JSON_EXTRACT":
		if len(fc.Args) < 2 {
			return Value{}, fmt.Errorf("%w: json_extract() requires at least 2 arguments", ErrSyntax)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil {
			return Value{}, err
		}
		if v.IsNull() {
			return NullValue(), nil
		}
		if v.Kind() == KindBlob {
			if len(fc.Args) == 2 {
				pv, err := evalExpr(ec, fc.Args[1])
				if err != nil {
					return Value{}, err
				}
				if pv.IsNull() {
					return NullValue(), nil
				}
				steps, err := parseJSONPath(pv.AsString())
				if err != nil {
					return Value{}, err
				}
				elem, found, err := lookupJSONBPath(v.blob, steps)
				if err != nil {
					return Value{}, err
				}
				if !found {
					return NullValue(), nil
				}
				return jsonbElemToSQLValue(elem, false)
			}
			var arrPayload []byte
			for _, pa := range fc.Args[1:] {
				pv, err := evalExpr(ec, pa)
				if err != nil {
					return Value{}, err
				}
				if pv.IsNull() {
					return NullValue(), nil
				}
				steps, err := parseJSONPath(pv.AsString())
				if err != nil {
					return Value{}, err
				}
				elem, found, err := lookupJSONBPath(v.blob, steps)
				if err != nil {
					return Value{}, err
				}
				if !found {
					arrPayload = appendJSONBHeader(arrPayload, jsonbNull, 0)
				} else {
					arrPayload = append(arrPayload, elem...)
				}
			}
			arrBlob := appendJSONBHeader(make([]byte, 0, 9+len(arrPayload)), jsonbArray, len(arrPayload))
			arrBlob = append(arrBlob, arrPayload...)
			txt, err := DecodeJSONB(arrBlob)
			if err != nil {
				return Value{}, err
			}
			return jsonTextValue(txt), nil
		}
		if v.Kind() != KindText {
			return Value{}, fmt.Errorf("%w: malformed JSON", ErrTypeMismatch)
		}
		root, err := parseJSONNode(v.Text())
		if err != nil {
			return Value{}, err
		}
		if len(fc.Args) == 2 {
			pv, err := evalExpr(ec, fc.Args[1])
			if err != nil {
				return Value{}, err
			}
			if pv.IsNull() {
				return NullValue(), nil
			}
			steps, err := parseJSONPath(pv.AsString())
			if err != nil {
				return Value{}, err
			}
			target, ok := lookupJSONPath(root, steps)
			if !ok {
				return NullValue(), nil
			}
			return jsonNodeToSQLValue(target), nil
		}
		outArr := make([]*jsonNode, 0, len(fc.Args)-1)
		for _, pa := range fc.Args[1:] {
			pv, err := evalExpr(ec, pa)
			if err != nil {
				return Value{}, err
			}
			if pv.IsNull() {
				return NullValue(), nil
			}
			steps, err := parseJSONPath(pv.AsString())
			if err != nil {
				return Value{}, err
			}
			target, ok := lookupJSONPath(root, steps)
			if !ok {
				outArr = append(outArr, &jsonNode{kind: jnNull})
			} else {
				outArr = append(outArr, target)
			}
		}
		return jsonTextValue(marshalJSONNode(&jsonNode{kind: jnArray, arr: outArr})), nil

	case "JSON_ARRAY":
		arr := make([]*jsonNode, len(fc.Args))
		for i, a := range fc.Args {
			v, err := evalExpr(ec, a)
			if err != nil {
				return Value{}, err
			}
			jn, err := valueToJSONNode(v)
			if err != nil {
				return Value{}, err
			}
			arr[i] = jn
		}
		return jsonTextValue(marshalJSONNode(&jsonNode{kind: jnArray, arr: arr})), nil

	case "JSON_OBJECT":
		if len(fc.Args)%2 != 0 {
			return Value{}, fmt.Errorf("%w: json_object() requires an even number of arguments", ErrSyntax)
		}
		obj := make([]jsonObjMember, 0, len(fc.Args)/2)
		for i := 0; i < len(fc.Args); i += 2 {
			kv, err := evalExpr(ec, fc.Args[i])
			if err != nil {
				return Value{}, err
			}
			if kv.IsNull() || kv.Kind() == KindBlob {
				return Value{}, fmt.Errorf("%w: json_object() labels must be TEXT", ErrTypeMismatch)
			}
			vv, err := evalExpr(ec, fc.Args[i+1])
			if err != nil {
				return Value{}, err
			}
			jn, err := valueToJSONNode(vv)
			if err != nil {
				return Value{}, err
			}
			obj = append(obj, jsonObjMember{key: kv.AsString(), val: jn})
		}
		return jsonTextValue(marshalJSONNode(&jsonNode{kind: jnObject, obj: obj})), nil

	case "JSON_ARRAY_LENGTH":
		if len(fc.Args) < 1 || len(fc.Args) > 2 {
			return Value{}, fmt.Errorf("%w: json_array_length() expects 1 or 2 arguments", ErrSyntax)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil {
			return Value{}, err
		}
		if v.IsNull() {
			return NullValue(), nil
		}
		if v.Kind() == KindBlob {
			elem := v.blob
			if len(fc.Args) == 2 {
				pv, err := evalExpr(ec, fc.Args[1])
				if err != nil {
					return Value{}, err
				}
				if pv.IsNull() {
					return NullValue(), nil
				}
				steps, err := parseJSONPath(pv.AsString())
				if err != nil {
					return Value{}, err
				}
				var found bool
				elem, found, err = lookupJSONBPath(v.blob, steps)
				if err != nil {
					return Value{}, err
				}
				if !found {
					return IntValue(0), nil
				}
			}
			hdrLen, elemType, payloadLen, ok := readJSONBHeader(elem)
			if !ok || hdrLen+payloadLen != len(elem) {
				return Value{}, fmt.Errorf("%w: malformed JSONB", ErrTypeMismatch)
			}
			if elemType != jsonbArray {
				return IntValue(0), nil
			}
			payload := elem[hdrLen : hdrLen+payloadLen]
			pos := 0
			count := int64(0)
			for pos < len(payload) {
				cHdr, _, cLen, ok := readJSONBHeader(payload[pos:])
				if !ok {
					return Value{}, fmt.Errorf("%w: malformed JSONB array", ErrTypeMismatch)
				}
				count++
				pos += cHdr + cLen
			}
			return IntValue(count), nil
		}
		if v.Kind() != KindText {
			return Value{}, fmt.Errorf("%w: malformed JSON", ErrTypeMismatch)
		}
		root, err := parseJSONNode(v.Text())
		if err != nil {
			return Value{}, err
		}
		target := root
		if len(fc.Args) == 2 {
			pv, err := evalExpr(ec, fc.Args[1])
			if err != nil {
				return Value{}, err
			}
			if pv.IsNull() {
				return NullValue(), nil
			}
			steps, err := parseJSONPath(pv.AsString())
			if err != nil {
				return Value{}, err
			}
			var ok bool
			target, ok = lookupJSONPath(root, steps)
			if !ok {
				return IntValue(0), nil
			}
		}
		if target.kind != jnArray {
			return IntValue(0), nil
		}
		return IntValue(int64(len(target.arr))), nil

	case "JSON_QUOTE":
		if len(fc.Args) != 1 {
			return Value{}, fmt.Errorf("%w: json_quote() expects 1 argument", ErrSyntax)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil {
			return Value{}, err
		}
		jn, err := valueToJSONNode(v)
		if err != nil {
			return Value{}, err
		}
		return jsonTextValue(marshalJSONNode(jn)), nil

	case "JSON_SET", "JSON_INSERT", "JSON_REPLACE":
		if len(fc.Args) < 1 || (len(fc.Args)-1)%2 != 0 {
			return Value{}, fmt.Errorf("%w: %s() requires a JSON document followed by path/value pairs", ErrSyntax, strings.ToLower(fc.Name))
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil {
			return Value{}, err
		}
		if v.IsNull() {
			return NullValue(), nil
		}
		root, err := parseAnyJSONInputToNode(v)
		if err != nil {
			return Value{}, err
		}
		mode := jMutSet
		if fc.Name == "JSON_INSERT" {
			mode = jMutInsert
		} else if fc.Name == "JSON_REPLACE" {
			mode = jMutReplace
		}
		for i := 1; i < len(fc.Args); i += 2 {
			pv, err := evalExpr(ec, fc.Args[i])
			if err != nil {
				return Value{}, err
			}
			if pv.IsNull() {
				return Value{}, fmt.Errorf("%w: JSON path cannot be NULL", ErrSyntax)
			}
			steps, err := parseJSONPath(pv.AsString())
			if err != nil {
				return Value{}, err
			}
			vv, err := evalExpr(ec, fc.Args[i+1])
			if err != nil {
				return Value{}, err
			}
			jn, err := valueToJSONNode(vv)
			if err != nil {
				return Value{}, err
			}
			root = mutateJSONPath(root, steps, jn, mode)
		}
		return jsonTextValue(marshalJSONNode(root)), nil

	case "JSON_REMOVE":
		if len(fc.Args) < 1 {
			return Value{}, fmt.Errorf("%w: json_remove() requires at least 1 argument", ErrSyntax)
		}
		v, err := evalExpr(ec, fc.Args[0])
		if err != nil {
			return Value{}, err
		}
		if v.IsNull() {
			return NullValue(), nil
		}
		root, err := parseAnyJSONInputToNode(v)
		if err != nil {
			return Value{}, err
		}
		for i := 1; i < len(fc.Args); i++ {
			pv, err := evalExpr(ec, fc.Args[i])
			if err != nil {
				return Value{}, err
			}
			if pv.IsNull() {
				return Value{}, fmt.Errorf("%w: JSON path cannot be NULL", ErrSyntax)
			}
			steps, err := parseJSONPath(pv.AsString())
			if err != nil {
				return Value{}, err
			}
			var removedRoot bool
			root, removedRoot = removeJSONPath(root, steps)
			if removedRoot {
				return NullValue(), nil
			}
		}
		return jsonTextValue(marshalJSONNode(root)), nil
	}

	return Value{}, fmt.Errorf("%w: unknown JSON function %s", ErrSyntax, fc.Name)
}

// ---------------------------------------------------------------------------
// JSON Aggregate Functions (json_group_array, json_group_object)
// ---------------------------------------------------------------------------

func evalJSONGroupArray(subEC *evalContext, fc *FuncCallExpr, rows []*evalRow) (Value, error) {
	if len(fc.Args) != 1 {
		return Value{}, fmt.Errorf("%w: json_group_array() expects 1 argument", ErrSyntax)
	}
	var rawVals []Value
	arr := make([]*jsonNode, 0, len(rows))
	for _, r := range rows {
		subEC.row = r
		v, err := evalExpr(subEC, fc.Args[0])
		if err != nil {
			return Value{}, err
		}
		if fc.Distinct {
			dup := false
			for _, ex := range rawVals {
				if (ex.IsNull() && v.IsNull()) || (!ex.IsNull() && !v.IsNull() && CompareValues(ex, v) == 0 && ex.isJSON == v.isJSON) {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
			rawVals = append(rawVals, v)
		}
		jn, err := valueToJSONNode(v)
		if err != nil {
			return Value{}, err
		}
		arr = append(arr, jn)
	}
	return jsonTextValue(marshalJSONNode(&jsonNode{kind: jnArray, arr: arr})), nil
}

func evalJSONGroupObject(subEC *evalContext, fc *FuncCallExpr, rows []*evalRow) (Value, error) {
	if len(fc.Args) != 2 {
		return Value{}, fmt.Errorf("%w: json_group_object() expects 2 arguments", ErrSyntax)
	}
	obj := make([]jsonObjMember, 0, len(rows))
	for _, r := range rows {
		subEC.row = r
		kv, err := evalExpr(subEC, fc.Args[0])
		if err != nil {
			return Value{}, err
		}
		if kv.IsNull() {
			continue
		}
		if kv.Kind() == KindBlob {
			return Value{}, fmt.Errorf("%w: json_group_object() labels must be TEXT", ErrTypeMismatch)
		}
		vv, err := evalExpr(subEC, fc.Args[1])
		if err != nil {
			return Value{}, err
		}
		jn, err := valueToJSONNode(vv)
		if err != nil {
			return Value{}, err
		}
		obj = append(obj, jsonObjMember{key: kv.AsString(), val: jn})
	}
	return jsonTextValue(marshalJSONNode(&jsonNode{kind: jnObject, obj: obj})), nil
}

// ---------------------------------------------------------------------------
// Table-Valued Functions: json_each(json [, root]) & json_tree(json [, root])
// ---------------------------------------------------------------------------

var jsonTableFuncColNames = []string{"key", "value", "type", "atom", "id", "parent", "fullkey", "path"}

var jsonTableFuncColIndex = map[string]int{
	"key":     0,
	"value":   1,
	"type":    2,
	"atom":    3,
	"id":      4,
	"parent":  5,
	"fullkey": 6,
	"path":    7,
}

func isJSONTableFuncName(name string) bool {
	return strings.EqualFold(name, "json_each") || strings.EqualFold(name, "json_tree")
}

func jsonTableFuncBinding(ref TableRef) tableBinding {
	tblName := strings.ToLower(ref.Name)
	return tableBinding{
		tableName: tblName,
		alias:     ref.Alias,
		colNames:  jsonTableFuncColNames,
		colIndex:  jsonTableFuncColIndex,
	}
}

// evalJSONTableFuncRows evaluates json_each(doc [, root_path]) or json_tree(doc [, root_path])
// against the current outer evaluation context (enabling lateral correlated column references).
func evalJSONTableFuncRows(outerEC *evalContext, ref TableRef) ([]rowSlice, error) {
	isTree := strings.EqualFold(ref.Name, "json_tree")
	if !isTree && !strings.EqualFold(ref.Name, "json_each") {
		return nil, fmt.Errorf("%w: no such table-valued function: %s", ErrNoSuchTable, ref.Name)
	}
	if len(ref.TableFuncArgs) < 1 || len(ref.TableFuncArgs) > 2 {
		return nil, fmt.Errorf("%w: %s() expects 1 or 2 arguments", ErrSyntax, strings.ToLower(ref.Name))
	}

	docVal, err := evalExpr(outerEC, ref.TableFuncArgs[0])
	if err != nil {
		return nil, err
	}
	if docVal.IsNull() {
		return nil, nil
	}
	rootNode, err := parseAnyJSONInputToNode(docVal)
	if err != nil {
		return nil, err
	}

	target := rootNode
	targetFullkey := "$"
	targetKey := NullValue()

	if len(ref.TableFuncArgs) == 2 {
		pv, err := evalExpr(outerEC, ref.TableFuncArgs[1])
		if err != nil {
			return nil, err
		}
		if pv.IsNull() {
			return nil, nil
		}
		steps, err := parseJSONPath(pv.AsString())
		if err != nil {
			return nil, err
		}
		var ok bool
		target, targetFullkey, targetKey, ok = lookupJSONPathWithFullkey(rootNode, steps)
		if !ok {
			return nil, nil
		}
	}

	var out []rowSlice
	nextID := int64(1)

	makeRow := func(key Value, node *jsonNode, id int64, parent Value, fullkey, path string) rowSlice {
		return rowSlice{
			rowid:    id,
			hasRowID: true,
			values: []Value{
				key,                              // 0: key
				jsonNodeToSQLValue(node),         // 1: value
				TextValue(node.sqliteTypeName()), // 2: type
				jsonNodeAtomValue(node),          // 3: atom
				IntValue(id),                     // 4: id
				parent,                           // 5: parent
				TextValue(fullkey),               // 6: fullkey
				TextValue(path),                  // 7: path
			},
		}
	}

	if !isTree {
		// json_each: immediate children if array/object; single row if scalar.
		switch target.kind {
		case jnArray:
			for i, el := range target.arr {
				id := nextID
				nextID++
				fk := fmt.Sprintf("%s[%d]", targetFullkey, i)
				out = append(out, makeRow(IntValue(int64(i)), el, id, NullValue(), fk, targetFullkey))
			}
		case jnObject:
			for _, m := range target.obj {
				id := nextID
				nextID++
				fk := appendJSONFullkeyMember(targetFullkey, m.key)
				out = append(out, makeRow(TextValue(m.key), m.val, id, NullValue(), fk, targetFullkey))
			}
		default:
			out = append(out, makeRow(targetKey, target, nextID, NullValue(), targetFullkey, "$"))
		}
		return out, nil
	}

	// json_tree: pre-order recursive traversal starting at target.
	var walk func(node *jsonNode, key Value, parent Value, fullkey, path string)
	walk = func(node *jsonNode, key Value, parent Value, fullkey, path string) {
		myID := nextID
		nextID++
		out = append(out, makeRow(key, node, myID, parent, fullkey, path))
		switch node.kind {
		case jnArray:
			for i, el := range node.arr {
				fk := fmt.Sprintf("%s[%d]", fullkey, i)
				walk(el, IntValue(int64(i)), IntValue(myID), fk, fullkey)
			}
		case jnObject:
			for _, m := range node.obj {
				fk := appendJSONFullkeyMember(fullkey, m.key)
				walk(m.val, TextValue(m.key), IntValue(myID), fk, fullkey)
			}
		}
	}

	rootPathCol := "$"
	if targetFullkey != "$" {
		// Parent path of targetFullkey (or "$" when top-level child of '$')
		rootPathCol = parentPathOfFullkey(targetFullkey)
	}
	walk(target, targetKey, NullValue(), targetFullkey, rootPathCol)
	return out, nil
}

func parentPathOfFullkey(fullkey string) string {
	if fullkey == "$" {
		return "$"
	}
	// Strip last `[N]` or `.key` / `."key"`
	if strings.HasSuffix(fullkey, "]") {
		if idx := strings.LastIndexByte(fullkey, '['); idx >= 1 {
			return fullkey[:idx]
		}
	}
	if strings.HasSuffix(fullkey, "\"") {
		// Scan backwards to opening quote preceded by '.'
		i := len(fullkey) - 2
		for i >= 1 {
			if fullkey[i] == '"' {
				bs := 0
				for j := i - 1; j >= 0 && fullkey[j] == '\\'; j-- {
					bs++
				}
				if bs%2 == 0 && i >= 1 && fullkey[i-1] == '.' {
					return fullkey[:i-1]
				}
			}
			i--
		}
	}
	if idx := strings.LastIndexByte(fullkey, '.'); idx >= 1 {
		return fullkey[:idx]
	}
	return "$"
}
