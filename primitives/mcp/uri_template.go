package mcp

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// CompiledURITemplate compiles an RFC 6570 Level 1/2 URI template (such as
// `rawgo://tables/{table}/rows/{id}` or `rawgo://files/{+path}`) for deterministic
// parameter extraction.
type CompiledURITemplate struct {
	raw    string
	re     *regexp.Regexp
	params []string
}

// CompileURITemplate parses and compiles a URI template pattern.
func CompileURITemplate(template string) (*CompiledURITemplate, error) {
	if strings.TrimSpace(template) == "" {
		return nil, errors.New("mcp: uri template must not be empty")
	}

	var pattern strings.Builder
	pattern.WriteByte('^')

	var params []string
	seen := make(map[string]struct{})

	i := 0
	for i < len(template) {
		ch := template[i]
		if ch == '}' {
			return nil, fmt.Errorf("mcp: unmatched '}' in uri template %q at index %d", template, i)
		}
		if ch != '{' {
			// Find next '{' or '}' to quote literal segment.
			next := i + 1
			for next < len(template) && template[next] != '{' && template[next] != '}' {
				next++
			}
			pattern.WriteString(regexp.QuoteMeta(template[i:next]))
			i = next
			continue
		}

		end := strings.IndexByte(template[i+1:], '}')
		if end == -1 {
			return nil, fmt.Errorf("mcp: unclosed '{' in uri template %q at index %d", template, i)
		}
		expr := template[i+1 : i+1+end]
		i = i + 1 + end + 1

		reserved := false
		if strings.HasPrefix(expr, "+") {
			reserved = true
			expr = expr[1:]
		}
		if expr == "" {
			return nil, fmt.Errorf("mcp: empty parameter in uri template %q", template)
		}
		if !isValidTemplateVar(expr) {
			return nil, fmt.Errorf("mcp: invalid parameter name %q in uri template %q", expr, template)
		}
		if _, dup := seen[expr]; dup {
			return nil, fmt.Errorf("mcp: duplicate parameter %q in uri template %q", expr, template)
		}
		seen[expr] = struct{}{}
		params = append(params, expr)

		if reserved {
			pattern.WriteString("(.+)")
		} else {
			pattern.WriteString("([^/?#]+)")
		}
	}

	pattern.WriteByte('$')
	re, err := regexp.Compile(pattern.String())
	if err != nil {
		return nil, fmt.Errorf("mcp: failed to compile uri template %q: %w", template, err)
	}
	return &CompiledURITemplate{
		raw:    template,
		re:     re,
		params: params,
	}, nil
}

func isValidTemplateVar(name string) bool {
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '_' && c != '.' {
			return false
		}
	}
	return true
}

// Template returns the original URI template string.
func (ct *CompiledURITemplate) Template() string {
	if ct == nil {
		return ""
	}
	return ct.raw
}

// Params returns a copy of the parameter names declared in the template.
func (ct *CompiledURITemplate) Params() []string {
	if ct == nil {
		return nil
	}
	out := make([]string, len(ct.params))
	copy(out, ct.params)
	return out
}

// Match attempts to match uri against the compiled template and returns extracted
// percent-decoded parameters if matched.
func (ct *CompiledURITemplate) Match(uri string) (map[string]string, bool) {
	if ct == nil || ct.re == nil {
		return nil, false
	}
	sub := ct.re.FindStringSubmatch(uri)
	if sub == nil {
		return nil, false
	}
	result := make(map[string]string, len(ct.params))
	for idx, name := range ct.params {
		rawVal := sub[idx+1]
		decoded, err := url.PathUnescape(rawVal)
		if err != nil {
			decoded = rawVal
		}
		result[name] = decoded
	}
	return result, true
}
