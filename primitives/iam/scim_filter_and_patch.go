package iam

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	SchemaSCIMUser         = "urn:ietf:params:scim:schemas:core:2.0:User"
	SchemaSCIMEnterprise   = "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"
	SchemaSCIMGroup        = "urn:ietf:params:scim:schemas:core:2.0:Group"
	SchemaSCIMListResponse = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	SchemaSCIMPatchOp      = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	SchemaSCIMBulkRequest  = "urn:ietf:params:scim:api:messages:2.0:BulkRequest"
	SchemaSCIMBulkResponse = "urn:ietf:params:scim:api:messages:2.0:BulkResponse"
	SchemaSCIMError        = "urn:ietf:params:scim:api:messages:2.0:Error"
)

var (
	ErrSCIMNotFound         = errors.New("iam: SCIM resource not found")
	ErrSCIMConflict         = errors.New("iam: SCIM uniqueness conflict")
	ErrSCIMPrecondition     = errors.New("iam: SCIM ETag precondition failed")
	ErrSCIMInvalidFilter    = errors.New("iam: invalid SCIM 2.0 filter expression")
	ErrSCIMInvalidPatch     = errors.New("iam: invalid SCIM 2.0 PATCH operation")
	ErrSAMLInvalidSignature = errors.New("iam: invalid SAML 2.0 assertion signature")
	ErrSAMLExpiredAssertion = errors.New("iam: SAML 2.0 assertion outside validity window")
	ErrSAMLAudienceMismatch = errors.New("iam: SAML 2.0 audience restriction mismatch")
	ErrSAMLReplayDetected   = errors.New("iam: SAML 2.0 assertion replay detected")
)

// SCIMMeta represents RFC 7643 section 3.1 resource metadata.
type SCIMMeta struct {
	ResourceType string    `json:"resourceType"`
	Created      time.Time `json:"created"`
	LastModified time.Time `json:"lastModified"`
	Location     string    `json:"location,omitempty"`
	Version      string    `json:"version"` // Weak ETag e.g. W/"v1"
}

// SCIMName represents structured user name components.
type SCIMName struct {
	Formatted  string `json:"formatted,omitempty"`
	FamilyName string `json:"familyName,omitempty"`
	GivenName  string `json:"givenName,omitempty"`
}

// SCIMEmail represents a multi-valued email attribute.
type SCIMEmail struct {
	Value   string `json:"value"`
	Type    string `json:"type,omitempty"`
	Primary bool   `json:"primary,omitempty"`
}

// SCIMEnterpriseUser represents the RFC 7643 enterprise user extension.
type SCIMEnterpriseUser struct {
	EmployeeNumber string `json:"employeeNumber,omitempty"`
	CostCenter     string `json:"costCenter,omitempty"`
	Organization   string `json:"organization,omitempty"`
	Division       string `json:"division,omitempty"`
	Department     string `json:"department,omitempty"`
}

// SCIMUser represents an RFC 7643 SCIM 2.0 User resource.
type SCIMUser struct {
	Schemas      []string            `json:"schemas"`
	ID           string              `json:"id"`
	ExternalID   string              `json:"externalId,omitempty"`
	UserName     string              `json:"userName"`
	Name         SCIMName            `json:"name,omitempty"`
	DisplayName  string              `json:"displayName,omitempty"`
	Title        string              `json:"title,omitempty"`
	Active       bool                `json:"active"`
	Emails       []SCIMEmail         `json:"emails,omitempty"`
	Roles        []string            `json:"roles,omitempty"`
	Groups       []string            `json:"groups,omitempty"`
	Enterprise   *SCIMEnterpriseUser `json:"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User,omitempty"`
	CustomAttrs  map[string]string   `json:"customAttrs,omitempty"`
	VersionCount int                 `json:"-"`
	Meta         SCIMMeta            `json:"meta"`
}

// PrimaryEmail returns the user's primary or first email address, falling back to UserName if it contains '@'.
func (u SCIMUser) PrimaryEmail() string {
	for _, e := range u.Emails {
		if e.Primary && strings.TrimSpace(e.Value) != "" {
			return strings.ToLower(strings.TrimSpace(e.Value))
		}
	}
	if len(u.Emails) > 0 && strings.TrimSpace(u.Emails[0].Value) != "" {
		return strings.ToLower(strings.TrimSpace(u.Emails[0].Value))
	}
	if strings.Contains(u.UserName, "@") {
		return strings.ToLower(strings.TrimSpace(u.UserName))
	}
	return ""
}

// SCIMMember represents a member reference inside a SCIMGroup.
type SCIMMember struct {
	Value   string `json:"value"`
	Display string `json:"display,omitempty"`
	Type    string `json:"type,omitempty"`
}

// SCIMGroup represents an RFC 7643 SCIM 2.0 Group resource.
type SCIMGroup struct {
	Schemas      []string     `json:"schemas"`
	ID           string       `json:"id"`
	ExternalID   string       `json:"externalId,omitempty"`
	DisplayName  string       `json:"displayName"`
	Members      []SCIMMember `json:"members,omitempty"`
	VersionCount int          `json:"-"`
	Meta         SCIMMeta     `json:"meta"`
}

// FilterExpr is an AST node for an RFC 7644 section 3.4.2.2 SCIM filter expression.
type FilterExpr interface {
	Eval(attrLookup func(attrPath string) (any, bool)) bool
}

type filterAttrCompare struct {
	AttrPath string
	Op       string // eq, ne, co, sw, ew, pr, gt, ge, lt, le
	Literal  any    // string, float64, bool, nil
}

func (f filterAttrCompare) Eval(lookup func(string) (any, bool)) bool {
	val, ok := lookup(strings.ToLower(strings.TrimSpace(f.AttrPath)))
	op := strings.ToLower(f.Op)
	if op == "pr" {
		if !ok || val == nil {
			return false
		}
		if s, isStr := val.(string); isStr {
			return strings.TrimSpace(s) != ""
		}
		if sl, isSlice := val.([]string); isSlice {
			return len(sl) > 0
		}
		return true
	}
	if !ok || val == nil {
		return op == "ne" && f.Literal != nil
	}
	// Support multi-valued string slice attributes (e.g. emails.value, roles, groups, members.value)
	if sl, isSlice := val.([]string); isSlice {
		if op == "ne" {
			for _, item := range sl {
				if compareSingleValue(item, "eq", f.Literal) {
					return false
				}
			}
			return true
		}
		for _, item := range sl {
			if compareSingleValue(item, op, f.Literal) {
				return true
			}
		}
		return false
	}
	return compareSingleValue(val, op, f.Literal)
}

func compareSingleValue(actual any, op string, expected any) bool {
	switch a := actual.(type) {
	case bool:
		b, ok := expected.(bool)
		if !ok {
			return false
		}
		switch op {
		case "eq":
			return a == b
		case "ne":
			return a != b
		default:
			return false
		}
	case float64:
		b, ok := expected.(float64)
		if !ok {
			return false
		}
		switch op {
		case "eq":
			return a == b
		case "ne":
			return a != b
		case "gt":
			return a > b
		case "ge":
			return a >= b
		case "lt":
			return a < b
		case "le":
			return a <= b
		default:
			return false
		}
	default:
		as := fmt.Sprint(actual)
		bs := fmt.Sprint(expected)
		al := strings.ToLower(as)
		bl := strings.ToLower(bs)
		switch op {
		case "eq":
			return al == bl
		case "ne":
			return al != bl
		case "co":
			return strings.Contains(al, bl)
		case "sw":
			return strings.HasPrefix(al, bl)
		case "ew":
			return strings.HasSuffix(al, bl)
		case "gt":
			return al > bl
		case "ge":
			return al >= bl
		case "lt":
			return al < bl
		case "le":
			return al <= bl
		default:
			return false
		}
	}
}

type filterLogical struct {
	Op    string // "and", "or"
	Left  FilterExpr
	Right FilterExpr
}

func (f filterLogical) Eval(lookup func(string) (any, bool)) bool {
	if f.Op == "and" {
		return f.Left.Eval(lookup) && f.Right.Eval(lookup)
	}
	return f.Left.Eval(lookup) || f.Right.Eval(lookup)
}

type filterNot struct {
	Inner FilterExpr
}

func (f filterNot) Eval(lookup func(string) (any, bool)) bool {
	return !f.Inner.Eval(lookup)
}

type scimToken struct {
	kind string // "ident", "string", "number", "lparen", "rparen", "eof"
	text string
}

func tokenizeSCIMFilter(input string) ([]scimToken, error) {
	var tokens []scimToken
	r := []rune(strings.TrimSpace(input))
	i := 0
	for i < len(r) {
		ch := r[i]
		if unicode.IsSpace(ch) {
			i++
			continue
		}
		if ch == '(' {
			tokens = append(tokens, scimToken{kind: "lparen", text: "("})
			i++
			continue
		}
		if ch == ')' {
			tokens = append(tokens, scimToken{kind: "rparen", text: ")"})
			i++
			continue
		}
		if ch == '"' {
			i++
			var sb strings.Builder
			closed := false
			for i < len(r) {
				if r[i] == '\\' && i+1 < len(r) {
					i++
					sb.WriteRune(r[i])
					i++
					continue
				}
				if r[i] == '"' {
					i++
					closed = true
					break
				}
				sb.WriteRune(r[i])
				i++
			}
			if !closed {
				return nil, fmt.Errorf("%w: unterminated string literal", ErrSCIMInvalidFilter)
			}
			tokens = append(tokens, scimToken{kind: "string", text: sb.String()})
			continue
		}
		if unicode.IsDigit(ch) || (ch == '-' && i+1 < len(r) && unicode.IsDigit(r[i+1])) {
			start := i
			i++
			for i < len(r) && (unicode.IsDigit(r[i]) || r[i] == '.') {
				i++
			}
			tokens = append(tokens, scimToken{kind: "number", text: string(r[start:i])})
			continue
		}
		if unicode.IsLetter(ch) || ch == '_' || ch == ':' {
			start := i
			i++
			for i < len(r) && (unicode.IsLetter(r[i]) || unicode.IsDigit(r[i]) || r[i] == '.' || r[i] == '_' || r[i] == '-' || r[i] == ':') {
				i++
			}
			tokens = append(tokens, scimToken{kind: "ident", text: string(r[start:i])})
			continue
		}
		return nil, fmt.Errorf("%w: unexpected character %q", ErrSCIMInvalidFilter, string(ch))
	}
	tokens = append(tokens, scimToken{kind: "eof"})
	return tokens, nil
}

type scimParser struct {
	tokens []scimToken
	pos    int
}

func (p *scimParser) peek() scimToken {
	if p.pos >= len(p.tokens) {
		return scimToken{kind: "eof"}
	}
	return p.tokens[p.pos]
}

func (p *scimParser) next() scimToken {
	tok := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return tok
}

// ParseSCIMFilter parses an RFC 7644 section 3.4.2.2 filter string into an evaluable FilterExpr.
func ParseSCIMFilter(raw string) (FilterExpr, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, fmt.Errorf("%w: empty filter", ErrSCIMInvalidFilter)
	}
	tokens, err := tokenizeSCIMFilter(raw)
	if err != nil {
		return nil, err
	}
	p := &scimParser{tokens: tokens}
	expr, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != "eof" {
		return nil, fmt.Errorf("%w: unexpected trailing token %q", ErrSCIMInvalidFilter, p.peek().text)
	}
	return expr, nil
}

func (p *scimParser) parseOr() (FilterExpr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == "ident" && strings.EqualFold(p.peek().text, "or") {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = filterLogical{Op: "or", Left: left, Right: right}
	}
	return left, nil
}

func (p *scimParser) parseAnd() (FilterExpr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == "ident" && strings.EqualFold(p.peek().text, "and") {
		p.next()
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = filterLogical{Op: "and", Left: left, Right: right}
	}
	return left, nil
}

func (p *scimParser) parseUnary() (FilterExpr, error) {
	if p.peek().kind == "ident" && strings.EqualFold(p.peek().text, "not") {
		p.next()
		inner, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}
		return filterNot{Inner: inner}, nil
	}
	return p.parsePrimary()
}

func (p *scimParser) parsePrimary() (FilterExpr, error) {
	tok := p.peek()
	if tok.kind == "lparen" {
		p.next()
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if p.peek().kind != "rparen" {
			return nil, fmt.Errorf("%w: expected closing ')'", ErrSCIMInvalidFilter)
		}
		p.next()
		return inner, nil
	}
	if tok.kind != "ident" {
		return nil, fmt.Errorf("%w: expected attribute path, got %q", ErrSCIMInvalidFilter, tok.text)
	}
	attrPath := p.next().text
	opTok := p.next()
	if opTok.kind != "ident" {
		return nil, fmt.Errorf("%w: expected operator after %q", ErrSCIMInvalidFilter, attrPath)
	}
	op := strings.ToLower(opTok.text)
	if op == "pr" {
		return filterAttrCompare{AttrPath: attrPath, Op: "pr"}, nil
	}
	switch op {
	case "eq", "ne", "co", "sw", "ew", "gt", "ge", "lt", "le":
	default:
		return nil, fmt.Errorf("%w: unsupported operator %q", ErrSCIMInvalidFilter, opTok.text)
	}
	valTok := p.next()
	switch valTok.kind {
	case "string":
		return filterAttrCompare{AttrPath: attrPath, Op: op, Literal: valTok.text}, nil
	case "number":
		num, err := strconv.ParseFloat(valTok.text, 64)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid number %q", ErrSCIMInvalidFilter, valTok.text)
		}
		return filterAttrCompare{AttrPath: attrPath, Op: op, Literal: num}, nil
	case "ident":
		switch strings.ToLower(valTok.text) {
		case "true":
			return filterAttrCompare{AttrPath: attrPath, Op: op, Literal: true}, nil
		case "false":
			return filterAttrCompare{AttrPath: attrPath, Op: op, Literal: false}, nil
		case "null":
			return filterAttrCompare{AttrPath: attrPath, Op: op, Literal: nil}, nil
		default:
			return nil, fmt.Errorf("%w: invalid literal %q", ErrSCIMInvalidFilter, valTok.text)
		}
	default:
		return nil, fmt.Errorf("%w: expected literal value after operator %q", ErrSCIMInvalidFilter, op)
	}
}

// MatchSCIMUser evaluates a FilterExpr against a SCIMUser.
func MatchSCIMUser(expr FilterExpr, u SCIMUser) bool {
	if expr == nil {
		return true
	}
	return expr.Eval(func(attr string) (any, bool) {
		switch attr {
		case "id":
			return u.ID, true
		case "externalid":
			return u.ExternalID, true
		case "username":
			return u.UserName, true
		case "displayname":
			return u.DisplayName, true
		case "title":
			return u.Title, true
		case "active":
			return u.Active, true
		case "name.givenname":
			return u.Name.GivenName, true
		case "name.familyname":
			return u.Name.FamilyName, true
		case "name.formatted":
			return u.Name.Formatted, true
		case "emails", "emails.value":
			out := make([]string, 0, len(u.Emails))
			for _, e := range u.Emails {
				out = append(out, e.Value)
			}
			return out, true
		case "roles", "roles.value":
			return u.Roles, true
		case "groups", "groups.value":
			return u.Groups, true
		case "department", "urn:ietf:params:scim:schemas:extension:enterprise:2.0:user:department":
			if u.Enterprise != nil {
				return u.Enterprise.Department, true
			}
			return "", false
		case "costcenter", "urn:ietf:params:scim:schemas:extension:enterprise:2.0:user:costcenter":
			if u.Enterprise != nil {
				return u.Enterprise.CostCenter, true
			}
			return "", false
		default:
			if u.CustomAttrs != nil {
				if v, ok := u.CustomAttrs[attr]; ok {
					return v, true
				}
			}
			return nil, false
		}
	})
}

// MatchSCIMGroup evaluates a FilterExpr against a SCIMGroup.
func MatchSCIMGroup(expr FilterExpr, g SCIMGroup) bool {
	if expr == nil {
		return true
	}
	return expr.Eval(func(attr string) (any, bool) {
		switch attr {
		case "id":
			return g.ID, true
		case "externalid":
			return g.ExternalID, true
		case "displayname":
			return g.DisplayName, true
		case "members", "members.value":
			out := make([]string, 0, len(g.Members))
			for _, m := range g.Members {
				out = append(out, m.Value)
			}
			return out, true
		default:
			return nil, false
		}
	})
}

// SCIMPatchOperation represents a single operation in an RFC 7644 section 3.5.2 PatchOp request.
type SCIMPatchOperation struct {
	Op    string          `json:"op"`
	Path  string          `json:"path,omitempty"`
	Value json.RawMessage `json:"value,omitempty"`
}

// SCIMPatchRequest represents an RFC 7644 PatchOp payload.
type SCIMPatchRequest struct {
	Schemas    []string             `json:"schemas"`
	Operations []SCIMPatchOperation `json:"Operations"`
}

// ApplyUserPatch applies an RFC 7644 SCIMPatchRequest to a SCIMUser.
func ApplyUserPatch(u *SCIMUser, req SCIMPatchRequest) error {
	if u == nil {
		return ErrSCIMInvalidPatch
	}
	if len(req.Operations) == 0 {
		return fmt.Errorf("%w: Operations array must not be empty", ErrSCIMInvalidPatch)
	}
	for _, op := range req.Operations {
		verb := strings.ToLower(strings.TrimSpace(op.Op))
		path := strings.TrimSpace(op.Path)
		switch verb {
		case "add", "replace":
			if err := applyUserAddOrReplace(u, verb, path, op.Value); err != nil {
				return err
			}
		case "remove":
			if err := applyUserRemove(u, path); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w: unsupported patch op %q", ErrSCIMInvalidPatch, op.Op)
		}
	}
	return nil
}

func applyUserAddOrReplace(u *SCIMUser, verb, path string, raw json.RawMessage) error {
	if path == "" {
		// Object-level merge
		var patchMap map[string]any
		if err := json.Unmarshal(raw, &patchMap); err != nil {
			return fmt.Errorf("%w: %v", ErrSCIMInvalidPatch, err)
		}
		for k, v := range patchMap {
			subRaw, _ := json.Marshal(v)
			if err := applyUserAddOrReplace(u, verb, k, subRaw); err != nil {
				return err
			}
		}
		return nil
	}
	switch strings.ToLower(path) {
	case "active":
		var b bool
		if err := json.Unmarshal(raw, &b); err != nil {
			return fmt.Errorf("%w: invalid boolean for active", ErrSCIMInvalidPatch)
		}
		u.Active = b
	case "username":
		var s string
		if err := json.Unmarshal(raw, &s); err != nil || strings.TrimSpace(s) == "" {
			return fmt.Errorf("%w: invalid userName", ErrSCIMInvalidPatch)
		}
		u.UserName = strings.TrimSpace(s)
	case "displayname":
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return fmt.Errorf("%w: invalid displayName", ErrSCIMInvalidPatch)
		}
		u.DisplayName = s
	case "title":
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return fmt.Errorf("%w: invalid title", ErrSCIMInvalidPatch)
		}
		u.Title = s
	case "name.givenname":
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return ErrSCIMInvalidPatch
		}
		u.Name.GivenName = s
	case "name.familyname":
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return ErrSCIMInvalidPatch
		}
		u.Name.FamilyName = s
	case "roles":
		var roles []string
		if err := json.Unmarshal(raw, &roles); err != nil {
			var single string
			if err2 := json.Unmarshal(raw, &single); err2 != nil {
				return ErrSCIMInvalidPatch
			}
			roles = []string{single}
		}
		if verb == "replace" {
			u.Roles = roles
		} else {
			for _, r := range roles {
				if !slices.Contains(u.Roles, r) {
					u.Roles = append(u.Roles, r)
				}
			}
		}
	case "emails":
		var emails []SCIMEmail
		if err := json.Unmarshal(raw, &emails); err != nil {
			return ErrSCIMInvalidPatch
		}
		if verb == "replace" {
			u.Emails = emails
		} else {
			u.Emails = append(u.Emails, emails...)
		}
	case "department", "urn:ietf:params:scim:schemas:extension:enterprise:2.0:user:department":
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return ErrSCIMInvalidPatch
		}
		if u.Enterprise == nil {
			u.Enterprise = &SCIMEnterpriseUser{}
		}
		u.Enterprise.Department = s
	default:
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			if u.CustomAttrs == nil {
				u.CustomAttrs = make(map[string]string)
			}
			u.CustomAttrs[strings.ToLower(path)] = s
			return nil
		}
		return fmt.Errorf("%w: unsupported user patch path %q", ErrSCIMInvalidPatch, path)
	}
	return nil
}

func applyUserRemove(u *SCIMUser, path string) error {
	if path == "" {
		return fmt.Errorf("%w: remove operation requires path", ErrSCIMInvalidPatch)
	}
	lower := strings.ToLower(path)
	if strings.HasPrefix(lower, "roles[value eq ") && strings.HasSuffix(path, "]") {
		target := extractBracketQuotedValue(path)
		filtered := u.Roles[:0]
		for _, r := range u.Roles {
			if !strings.EqualFold(r, target) {
				filtered = append(filtered, r)
			}
		}
		u.Roles = filtered
		return nil
	}
	switch lower {
	case "title":
		u.Title = ""
	case "displayname":
		u.DisplayName = ""
	case "roles":
		u.Roles = nil
	default:
		if u.CustomAttrs != nil {
			delete(u.CustomAttrs, lower)
		}
	}
	return nil
}

// ApplyGroupPatch applies an RFC 7644 SCIMPatchRequest to a SCIMGroup (including members[value eq "..."] removal).
func ApplyGroupPatch(g *SCIMGroup, req SCIMPatchRequest) error {
	if g == nil || len(req.Operations) == 0 {
		return ErrSCIMInvalidPatch
	}
	for _, op := range req.Operations {
		verb := strings.ToLower(strings.TrimSpace(op.Op))
		path := strings.TrimSpace(op.Path)
		lowerPath := strings.ToLower(path)
		switch verb {
		case "add", "replace":
			if lowerPath == "displayname" {
				var s string
				if err := json.Unmarshal(op.Value, &s); err != nil || strings.TrimSpace(s) == "" {
					return ErrSCIMInvalidPatch
				}
				g.DisplayName = strings.TrimSpace(s)
				continue
			}
			if lowerPath == "members" || lowerPath == "" {
				var members []SCIMMember
				if err := json.Unmarshal(op.Value, &members); err != nil {
					var wrapper struct {
						DisplayName string       `json:"displayName"`
						Members     []SCIMMember `json:"members"`
					}
					if err2 := json.Unmarshal(op.Value, &wrapper); err2 != nil {
						return ErrSCIMInvalidPatch
					}
					if wrapper.DisplayName != "" {
						g.DisplayName = wrapper.DisplayName
					}
					members = wrapper.Members
				}
				if verb == "replace" && lowerPath == "members" {
					g.Members = members
				} else {
					for _, m := range members {
						exists := false
						for _, cur := range g.Members {
							if cur.Value == m.Value {
								exists = true
								break
							}
						}
						if !exists && strings.TrimSpace(m.Value) != "" {
							g.Members = append(g.Members, m)
						}
					}
				}
				continue
			}
			return fmt.Errorf("%w: unsupported group patch path %q", ErrSCIMInvalidPatch, path)
		case "remove":
			if lowerPath == "members" {
				g.Members = nil
				continue
			}
			if strings.HasPrefix(lowerPath, "members[value eq ") && strings.HasSuffix(path, "]") {
				target := extractBracketQuotedValue(path)
				kept := make([]SCIMMember, 0, len(g.Members))
				for _, m := range g.Members {
					if m.Value != target {
						kept = append(kept, m)
					}
				}
				g.Members = kept
				continue
			}
			return fmt.Errorf("%w: unsupported group remove path %q", ErrSCIMInvalidPatch, path)
		default:
			return fmt.Errorf("%w: unsupported group patch op %q", ErrSCIMInvalidPatch, op.Op)
		}
	}
	return nil
}

func extractBracketQuotedValue(path string) string {
	firstQuote := strings.IndexByte(path, '"')
	lastQuote := strings.LastIndexByte(path, '"')
	if firstQuote >= 0 && lastQuote > firstQuote {
		return path[firstQuote+1 : lastQuote]
	}
	return ""
}
