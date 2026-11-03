package dotenv

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

type bindingState uint8

const (
	nodeUnresolved bindingState = iota
	nodeResolving
	nodeResolved
)

type bindingNode struct {
	key            string
	rawVal         string
	resolvedVal    string
	source         SourceKind
	file           string
	line           int
	col            int
	quote          quoteKind
	exported       bool
	needsExpand    bool
	overridden     bool
	overrodeSource string
	protectedByEnv bool
	prevIdx        int
	state          bindingState
	resolvedDepth  int
}

type resolver struct {
	nodes                 []bindingNode
	index                 map[string]int
	topIndices            []int
	processLookup         func(string) (string, bool)
	allowProcessEnvLookup bool
	mode                  ParseMode
	unresolvedPolicy      UnresolvedPolicy
	allowUnbracedVars     bool
	preserveCRLF          bool
	allowDotsInKeys       bool
	allowHyphensInKeys    bool
	allowLeadingDigits    bool
	maxDepth              int
	maxValueBytes         int
	stack                 []string
	diagnostics           []Diagnostic
}

func (r *resolver) resolveAll() error {
	for _, idx := range r.topIndices {
		if _, err := r.resolveNode(&r.nodes[idx], 0); err != nil {
			return err
		}
	}
	return nil
}

func (r *resolver) resolveNode(node *bindingNode, depth int) (string, error) {
	if node.state == nodeResolved {
		if depth+node.resolvedDepth > r.maxDepth {
			return "", &ResolutionError{
				File:   node.file,
				Line:   node.line,
				Key:    node.key,
				Chain:  append([]string(nil), r.stack...),
				Code:   ErrMaxDepthExceeded,
				Reason: fmt.Sprintf("variable expansion exceeded maximum depth of %d", r.maxDepth),
			}
		}
		return node.resolvedVal, nil
	}
	if !node.needsExpand {
		if len(node.rawVal) > r.maxValueBytes {
			return "", &ResolutionError{
				File:   node.file,
				Line:   node.line,
				Key:    node.key,
				Code:   ErrInputTooLarge,
				Reason: fmt.Sprintf("value length %d exceeds maximum %d bytes", len(node.rawVal), r.maxValueBytes),
			}
		}
		node.resolvedVal = node.rawVal
		node.resolvedDepth = 0
		node.state = nodeResolved
		return node.resolvedVal, nil
	}

	if depth > r.maxDepth {
		return "", &ResolutionError{
			File:   node.file,
			Line:   node.line,
			Key:    node.key,
			Chain:  append([]string(nil), r.stack...),
			Code:   ErrMaxDepthExceeded,
			Reason: fmt.Sprintf("variable expansion exceeded maximum depth of %d", r.maxDepth),
		}
	}

	if node.state == nodeResolving {
		chain := buildCycleChain(r.stack, node.key)
		return "", &ResolutionError{
			File:      node.file,
			Line:      node.line,
			Key:       node.key,
			Reference: node.key,
			Chain:     chain,
			Code:      ErrCircularReference,
			Reason:    "circular variable reference detected",
		}
	}

	node.state = nodeResolving
	r.stack = append(r.stack, node.key)
	val, err := r.evalTemplate(node.rawVal, node.quote, node, depth+1, false)
	r.stack = r.stack[:len(r.stack)-1]
	if err != nil {
		node.state = nodeUnresolved
		return "", err
	}

	node.resolvedVal = val
	node.state = nodeResolved
	return val, nil
}

func (r *resolver) lookupVariable(refKey string, owner *bindingNode, depth int) (string, bool, error) {
	if depth > r.maxDepth {
		return "", false, &ResolutionError{
			File:      owner.file,
			Line:      owner.line,
			Key:       owner.key,
			Reference: refKey,
			Chain:     append(append([]string(nil), r.stack...), refKey),
			Code:      ErrMaxDepthExceeded,
			Reason:    fmt.Sprintf("variable expansion exceeded maximum depth of %d", r.maxDepth),
		}
	}

	targetIdx, hasTarget := r.index[refKey]
	if hasTarget {
		target := &r.nodes[targetIdx]
		// Support idiomatic self-extension across layers (e.g., PATH=${PATH}:./bin)
		// when a lower-precedence layer or OS process environment defines the base value.
		if target == owner {
			if owner.prevIdx >= 0 {
				prevNode := &r.nodes[owner.prevIdx]
				v, err := r.resolveNode(prevNode, depth)
				if err != nil {
					return "", false, err
				}
				if d := prevNode.resolvedDepth + 1; d > owner.resolvedDepth {
					owner.resolvedDepth = d
				}
				return v, true, nil
			}
			if r.allowProcessEnvLookup && r.processLookup != nil {
				if osVal, ok := r.processLookup(refKey); ok {
					if len(osVal) > r.maxValueBytes {
						return "", false, &ResolutionError{
							File:      owner.file,
							Line:      owner.line,
							Key:       owner.key,
							Reference: refKey,
							Code:      ErrInputTooLarge,
							Reason:    fmt.Sprintf("referenced process variable %q exceeds maximum %d bytes", refKey, r.maxValueBytes),
						}
					}
					return osVal, true, nil
				}
			}
			chain := buildCycleChain(r.stack, refKey)
			return "", false, &ResolutionError{
				File:      owner.file,
				Line:      owner.line,
				Key:       owner.key,
				Reference: refKey,
				Chain:     chain,
				Code:      ErrCircularReference,
				Reason:    "self-referencing variable has no prior layer or process-environment definition",
			}
		}

		if target.state == nodeResolving {
			chain := buildCycleChain(r.stack, refKey)
			return "", false, &ResolutionError{
				File:      owner.file,
				Line:      owner.line,
				Key:       owner.key,
				Reference: refKey,
				Chain:     chain,
				Code:      ErrCircularReference,
				Reason:    "circular variable reference detected",
			}
		}

		v, err := r.resolveNode(target, depth)
		if err != nil {
			return "", false, err
		}
		if d := target.resolvedDepth + 1; d > owner.resolvedDepth {
			owner.resolvedDepth = d
		}
		if owner.resolvedDepth > r.maxDepth {
			return "", false, &ResolutionError{
				File:      owner.file,
				Line:      owner.line,
				Key:       owner.key,
				Reference: refKey,
				Chain:     append(append([]string(nil), r.stack...), refKey),
				Code:      ErrMaxDepthExceeded,
				Reason:    fmt.Sprintf("variable expansion exceeded maximum depth of %d", r.maxDepth),
			}
		}
		return v, true, nil
	}

	// Fallback to OS process environment when enabled.
	if r.allowProcessEnvLookup && r.processLookup != nil {
		if osVal, ok := r.processLookup(refKey); ok {
			if len(osVal) > r.maxValueBytes {
				return "", false, &ResolutionError{
					File:      owner.file,
					Line:      owner.line,
					Key:       owner.key,
					Reference: refKey,
					Code:      ErrInputTooLarge,
					Reason:    fmt.Sprintf("referenced process variable %q exceeds maximum %d bytes", refKey, r.maxValueBytes),
				}
			}
			return osVal, true, nil
		}
	}

	return "", false, nil
}

func (r *resolver) evalTemplate(raw string, quote quoteKind, owner *bindingNode, depth int, inBracedOperand bool) (string, error) {
	if depth > r.maxDepth {
		return "", &ResolutionError{
			File:   owner.file,
			Line:   owner.line,
			Key:    owner.key,
			Chain:  append([]string(nil), r.stack...),
			Code:   ErrMaxDepthExceeded,
			Reason: fmt.Sprintf("variable expansion exceeded maximum depth of %d", r.maxDepth),
		}
	}

	var b strings.Builder
	initCap := len(raw)
	if initCap > 4096 {
		initCap = 4096
	}
	b.Grow(initCap)

	writeBounded := func(s string) error {
		if b.Len()+len(s) > r.maxValueBytes {
			return &ResolutionError{
				File:   owner.file,
				Line:   owner.line,
				Key:    owner.key,
				Code:   ErrInputTooLarge,
				Reason: fmt.Sprintf("expanded value exceeds maximum %d bytes", r.maxValueBytes),
			}
		}
		b.WriteString(s)
		return nil
	}
	writeByteBounded := func(c byte) error {
		if b.Len()+1 > r.maxValueBytes {
			return &ResolutionError{
				File:   owner.file,
				Line:   owner.line,
				Key:    owner.key,
				Code:   ErrInputTooLarge,
				Reason: fmt.Sprintf("expanded value exceeds maximum %d bytes", r.maxValueBytes),
			}
		}
		b.WriteByte(c)
		return nil
	}

	n := len(raw)
	for i := 0; i < n; {
		ch := raw[i]

		// Normalize CRLF in double-quoted strings when PreserveCRLF is false
		if ch == '\r' && quote == quoteDouble && !r.preserveCRLF && i+1 < n && raw[i+1] == '\n' {
			if err := writeByteBounded('\n'); err != nil {
				return "", err
			}
			i += 2
			continue
		}

		// Handle escapes according to quote context
		if ch == '\\' {
			if quote == quoteDouble {
				i++
				if i >= n {
					if err := writeByteBounded('\\'); err != nil {
						return "", err
					}
					break
				}
				esc := raw[i]
				switch esc {
				case 'n':
					if err := writeByteBounded('\n'); err != nil {
						return "", err
					}
					i++
				case 'r':
					if err := writeByteBounded('\r'); err != nil {
						return "", err
					}
					i++
				case 't':
					if err := writeByteBounded('\t'); err != nil {
						return "", err
					}
					i++
				case '"', '\'', '\\', '$', '}':
					if err := writeByteBounded(esc); err != nil {
						return "", err
					}
					i++
				case 'a':
					if err := writeByteBounded('\a'); err != nil {
						return "", err
					}
					i++
				case 'b':
					if err := writeByteBounded('\b'); err != nil {
						return "", err
					}
					i++
				case 'f':
					if err := writeByteBounded('\f'); err != nil {
						return "", err
					}
					i++
				case 'v':
					if err := writeByteBounded('\v'); err != nil {
						return "", err
					}
					i++
				case '\n':
					i++
				case '\r':
					if i+1 < n && raw[i+1] == '\n' {
						i += 2
					} else {
						i++
					}
				case 'u':
					if i+4 < n && isHexLen(raw[i+1:i+5]) {
						v, _ := strconv.ParseUint(raw[i+1:i+5], 16, 32)
						rn := rune(v)
						if !utf8.ValidRune(rn) {
							rn = utf8.RuneError
						}
						if err := writeBounded(string(rn)); err != nil {
							return "", err
						}
						i += 5
					} else {
						if err := writeByteBounded('u'); err != nil {
							return "", err
						}
						i++
					}
				case 'U':
					if i+8 < n && isHexLen(raw[i+1:i+9]) {
						v, _ := strconv.ParseUint(raw[i+1:i+9], 16, 32)
						rn := rune(v)
						if !utf8.ValidRune(rn) {
							rn = utf8.RuneError
						}
						if err := writeBounded(string(rn)); err != nil {
							return "", err
						}
						i += 9
					} else {
						if err := writeByteBounded('U'); err != nil {
							return "", err
						}
						i++
					}
				default:
					if err := writeByteBounded(esc); err != nil {
						return "", err
					}
					i++
				}
				continue
			}

			// Unquoted escape context: \#, \$, \<space>, \<tab>, and \} inside ${...:-...\}...}
			if i+1 < n {
				next := raw[i+1]
				if next == '#' || next == '$' || next == ' ' || next == '\t' || (inBracedOperand && next == '}') {
					if err := writeByteBounded(next); err != nil {
						return "", err
					}
					i += 2
					continue
				}
			}
			if err := writeByteBounded('\\'); err != nil {
				return "", err
			}
			i++
			continue
		}

		// Variable expansion
		if ch == '$' {
			if i+1 < n && raw[i+1] == '{' {
				expanded, nextIdx, err := r.evalBraced(raw, i+2, quote, owner, depth)
				if err != nil {
					return "", err
				}
				if err := writeBounded(expanded); err != nil {
					return "", err
				}
				i = nextIdx
				continue
			}

			if i+1 < n && isIdentStart(raw[i+1], r.allowLeadingDigits) {
				if !r.allowUnbracedVars {
					if r.mode == ModeStrict {
						return "", &ResolutionError{
							File:   owner.file,
							Line:   owner.line,
							Key:    owner.key,
							Code:   ErrSyntax,
							Reason: "unbraced '$VAR' expansion is disabled; use '${VAR}' or escape literal '$' as '\\$'",
						}
					}
					if err := writeByteBounded('$'); err != nil {
						return "", err
					}
					i++
					continue
				}

				end := i + 2
				for end < n && isIdentContinueASCII(raw[end]) {
					end++
				}
				refName := raw[i+1 : end]
				val, present, err := r.lookupVariable(refName, owner, depth)
				if err != nil {
					return "", err
				}
				if !present {
					resolvedMissing, err := r.handleMissing(refName, "$"+refName, owner)
					if err != nil {
						return "", err
					}
					val = resolvedMissing
				}
				if err := writeBounded(val); err != nil {
					return "", err
				}
				i = end
				continue
			}

			// Bare '$' not starting '${...}' or '$VAR'
			if r.mode == ModeStrict {
				return "", &ResolutionError{
					File:   owner.file,
					Line:   owner.line,
					Key:    owner.key,
					Code:   ErrSyntax,
					Reason: "unescaped '$' must be followed by '{VAR}' or variable name; escape literal '$' as '\\$'",
				}
			}
			if err := writeByteBounded('$'); err != nil {
				return "", err
			}
			i++
			continue
		}

		if err := writeByteBounded(ch); err != nil {
			return "", err
		}
		i++
	}

	return b.String(), nil
}

func (r *resolver) evalBraced(raw string, start int, quote quoteKind, owner *bindingNode, depth int) (string, int, error) {
	n := len(raw)
	nameEnd := start
	for nameEnd < n {
		c := raw[nameEnd]
		if c == '}' || c == ':' || (c == '-' && !r.allowHyphensInKeys) || c == '+' || c == '?' {
			break
		}
		nameEnd++
	}

	if nameEnd >= n {
		return "", n, &ResolutionError{
			File:   owner.file,
			Line:   owner.line,
			Key:    owner.key,
			Code:   ErrSyntax,
			Reason: "unterminated '${...}' variable expansion",
		}
	}

	refName := raw[start:nameEnd]
	if refName == "" || !r.isValidRefKey(refName) {
		return "", nameEnd, &ResolutionError{
			File:      owner.file,
			Line:      owner.line,
			Key:       owner.key,
			Reference: refName,
			Code:      ErrSyntax,
			Reason:    "invalid variable identifier inside '${...}' expansion",
		}
	}

	// Simple ${VAR}
	if raw[nameEnd] == '}' {
		val, present, err := r.lookupVariable(refName, owner, depth)
		if err != nil {
			return "", nameEnd + 1, err
		}
		if !present {
			missingVal, err := r.handleMissing(refName, "${"+refName+"}", owner)
			if err != nil {
				return "", nameEnd + 1, err
			}
			val = missingVal
		}
		return val, nameEnd + 1, nil
	}

	// Parse parameter operator: :-, -, :+, +, :?, ?
	opStart := nameEnd
	colon := false
	if raw[opStart] == ':' {
		colon = true
		opStart++
		if opStart >= n {
			return "", n, &ResolutionError{
				File:      owner.file,
				Line:      owner.line,
				Key:       owner.key,
				Reference: refName,
				Code:      ErrSyntax,
				Reason:    "incomplete ':' operator in '${...}' expansion",
			}
		}
	}

	op := raw[opStart]
	if op != '-' && op != '+' && op != '?' {
		return "", opStart, &ResolutionError{
			File:      owner.file,
			Line:      owner.line,
			Key:       owner.key,
			Reference: refName,
			Code:      ErrSyntax,
			Reason:    fmt.Sprintf("unsupported parameter expansion operator %q in '${%s...}'", op, refName),
		}
	}

	operandStart := opStart + 1
	closeIdx, ok := findMatchingBrace(raw, operandStart, quote)
	if !ok {
		return "", n, &ResolutionError{
			File:      owner.file,
			Line:      owner.line,
			Key:       owner.key,
			Reference: refName,
			Code:      ErrSyntax,
			Reason:    "unterminated '${...}' parameter expansion",
		}
	}
	operandRaw := raw[operandStart:closeIdx]

	val, present, err := r.lookupVariable(refName, owner, depth)
	if err != nil {
		return "", closeIdx + 1, err
	}

	switch op {
	case '-':
		// :- uses fallback if unset OR empty; - uses fallback only if unset.
		useFallback := !present || (colon && val == "")
		if useFallback {
			fb, err := r.evalTemplate(operandRaw, quote, owner, depth+1, true)
			return fb, closeIdx + 1, err
		}
		return val, closeIdx + 1, nil

	case '+':
		// :+ uses alternate if set AND non-empty; + uses alternate if set (even if empty).
		useAlt := present && (!colon || val != "")
		if useAlt {
			alt, err := r.evalTemplate(operandRaw, quote, owner, depth+1, true)
			return alt, closeIdx + 1, err
		}
		return "", closeIdx + 1, nil

	case '?':
		// :? fails if unset OR empty; ? fails if unset.
		fail := !present || (colon && val == "")
		if fail {
			msg, err := r.evalTemplate(operandRaw, quote, owner, depth+1, true)
			if err != nil {
				msg = operandRaw
			}
			msg = sanitizeDiagnosticToken(strings.TrimSpace(msg), 256)
			code := ErrUnresolvedVariable
			defaultMsg := "required variable is not defined"
			if colon {
				code = ErrRequiredVariableEmpty
				defaultMsg = "required variable is unset or empty"
			}
			if msg == "" {
				msg = defaultMsg
			}
			return "", closeIdx + 1, &ResolutionError{
				File:      owner.file,
				Line:      owner.line,
				Key:       owner.key,
				Reference: refName,
				Code:      code,
				Reason:    msg,
			}
		}
		return val, closeIdx + 1, nil
	}

	return "", closeIdx + 1, nil
}

func (r *resolver) handleMissing(refName, rawToken string, owner *bindingNode) (string, error) {
	switch r.unresolvedPolicy {
	case UnresolvedEmpty:
		r.diagnostics = append(r.diagnostics, Diagnostic{
			Severity: SeverityWarning,
			Code:     DiagUnresolvedDefaulted,
			File:     owner.file,
			Line:     owner.line,
			Column:   owner.col,
			Key:      owner.key,
			Message:  fmt.Sprintf("unresolved variable %q substituted with empty string", refName),
		})
		return "", nil
	case UnresolvedKeepLiteral:
		return rawToken, nil
	default: // UnresolvedError
		return "", &ResolutionError{
			File:      owner.file,
			Line:      owner.line,
			Key:       owner.key,
			Reference: refName,
			Code:      ErrUnresolvedVariable,
			Reason:    fmt.Sprintf("unresolved variable %q (define it or use '${%s:-default}')", refName, refName),
		}
	}
}

func (r *resolver) isValidRefKey(key string) bool {
	cfg := parseConfig{
		allowDotsInKeys:          r.allowDotsInKeys,
		allowHyphensInKeys:       r.allowHyphensInKeys,
		allowLeadingDigitsInKeys: r.allowLeadingDigits,
	}
	return validateKey(key, cfg) == -1
}

func findMatchingBrace(raw string, start int, quote quoteKind) (int, bool) {
	depth := 1
	n := len(raw)
	for i := start; i < n; {
		c := raw[i]
		if c == '\\' && i+1 < n {
			next := raw[i+1]
			if quote == quoteDouble || next == '}' || next == '$' || next == '#' || next == ' ' || next == '\t' {
				i += 2
				continue
			}
		}
		if c == '$' && i+1 < n && raw[i+1] == '{' {
			depth++
			i += 2
			continue
		}
		if c == '}' {
			depth--
			if depth == 0 {
				return i, true
			}
		}
		i++
	}
	return n, false
}

func isIdentStart(c byte, allowDigits bool) bool {
	if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_' {
		return true
	}
	return allowDigits && c >= '0' && c <= '9'
}

func isIdentContinueASCII(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_'
}

func buildCycleChain(stack []string, target string) []string {
	startIdx := 0
	for i, k := range stack {
		if k == target {
			startIdx = i
			break
		}
	}
	chain := make([]string, 0, len(stack)-startIdx+1)
	chain = append(chain, stack[startIdx:]...)
	chain = append(chain, target)
	return chain
}
