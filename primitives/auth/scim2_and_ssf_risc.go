package auth

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Version identifies the standalone release version of primitives/auth.
const Version = "v0.13.0"

// ============================================================================
// 1. RFC 7643 / RFC 7644 SCIM 2.0 Constants & Core Resource Schemas
// ============================================================================

const (
	SCIMMediaType = "application/scim+json"

	SCIMSchemaUser                  = "urn:ietf:params:scim:schemas:core:2.0:User"
	SCIMSchemaEnterpriseUser        = "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"
	SCIMSchemaGroup                 = "urn:ietf:params:scim:schemas:core:2.0:Group"
	SCIMSchemaServiceProviderConfig = "urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"
	SCIMSchemaResourceType          = "urn:ietf:params:scim:schemas:core:2.0:ResourceType"
	SCIMSchemaSchema                = "urn:ietf:params:scim:schemas:core:2.0:Schema"

	SCIMSchemaListResponse = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	SCIMSchemaPatchOp      = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	SCIMSchemaBulkRequest  = "urn:ietf:params:scim:api:messages:2.0:BulkRequest"
	SCIMSchemaBulkResponse = "urn:ietf:params:scim:api:messages:2.0:BulkResponse"
	SCIMSchemaError        = "urn:ietf:params:scim:api:messages:2.0:Error"

	defaultSCIMBasePath      = "/scim/v2"
	defaultSCIMMaxPayload    = 1 << 20 // 1 MiB
	defaultSCIMMaxBulkOps    = 1000
	defaultSCIMMaxFilterLen  = 4096
	defaultSCIMMaxFilterNest = 32
)

// SCIMMeta represents RFC 7643 §3.1 common resource metadata.
type SCIMMeta struct {
	ResourceType string `json:"resourceType"`
	Created      string `json:"created"`
	LastModified string `json:"lastModified"`
	Location     string `json:"location"`
	Version      string `json:"version"` // Weak SHA-256 ETag W/"..."
}

// SCIMName represents RFC 7643 §4.1.1 User name components.
type SCIMName struct {
	Formatted       string `json:"formatted,omitempty"`
	FamilyName      string `json:"familyName,omitempty"`
	GivenName       string `json:"givenName,omitempty"`
	MiddleName      string `json:"middleName,omitempty"`
	HonorificPrefix string `json:"honorificPrefix,omitempty"`
	HonorificSuffix string `json:"honorificSuffix,omitempty"`
}

// SCIMMultiValue represents an RFC 7643 §2.4 complex multi-valued attribute (emails, phoneNumbers, roles, entitlements).
type SCIMMultiValue struct {
	Value   string `json:"value"`
	Display string `json:"display,omitempty"`
	Type    string `json:"type,omitempty"`
	Primary bool   `json:"primary,omitempty"`
}

// SCIMAddress represents an RFC 7643 §4.1.2 physical mailing address.
type SCIMAddress struct {
	Formatted     string `json:"formatted,omitempty"`
	StreetAddress string `json:"streetAddress,omitempty"`
	Locality      string `json:"locality,omitempty"`
	Region        string `json:"region,omitempty"`
	PostalCode    string `json:"postalCode,omitempty"`
	Country       string `json:"country,omitempty"`
	Type          string `json:"type,omitempty"`
	Primary       bool   `json:"primary,omitempty"`
}

// SCIMGroupRef represents readOnly group membership projections on a SCIMUser.
type SCIMGroupRef struct {
	Value   string `json:"value"`
	Ref     string `json:"$ref,omitempty"`
	Display string `json:"display,omitempty"`
	Type    string `json:"type,omitempty"`
}

// SCIMEnterpriseUser represents RFC 7643 §4.3 Enterprise User Schema extension attributes.
type SCIMEnterpriseUser struct {
	EmployeeNumber string `json:"employeeNumber,omitempty"`
	CostCenter     string `json:"costCenter,omitempty"`
	Organization   string `json:"organization,omitempty"`
	Division       string `json:"division,omitempty"`
	Department     string `json:"department,omitempty"`
}

// SCIMUser represents an RFC 7643 §4.1 Core User resource.
type SCIMUser struct {
	Schemas           []string            `json:"schemas"`
	ID                string              `json:"id"`
	ExternalID        string              `json:"externalId,omitempty"`
	UserName          string              `json:"userName"`
	Name              SCIMName            `json:"name,omitempty"`
	DisplayName       string              `json:"displayName,omitempty"`
	NickName          string              `json:"nickName,omitempty"`
	ProfileURL        string              `json:"profileUrl,omitempty"`
	Title             string              `json:"title,omitempty"`
	UserType          string              `json:"userType,omitempty"`
	PreferredLanguage string              `json:"preferredLanguage,omitempty"`
	Locale            string              `json:"locale,omitempty"`
	Timezone          string              `json:"timezone,omitempty"`
	Active            bool                `json:"active"`
	Password          string              `json:"password,omitempty"` // returned="never" — stripped on all outbound responses
	Emails            []SCIMMultiValue    `json:"emails,omitempty"`
	PhoneNumbers      []SCIMMultiValue    `json:"phoneNumbers,omitempty"`
	Roles             []SCIMMultiValue    `json:"roles,omitempty"`
	Entitlements      []SCIMMultiValue    `json:"entitlements,omitempty"`
	Addresses         []SCIMAddress       `json:"addresses,omitempty"`
	Groups            []SCIMGroupRef      `json:"groups,omitempty"`
	EnterpriseUser    *SCIMEnterpriseUser `json:"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User,omitempty"`
	Meta              SCIMMeta            `json:"meta"`
}

// SCIMGroupMember represents a member reference inside an RFC 7643 §4.2 SCIMGroup.
type SCIMGroupMember struct {
	Value   string `json:"value"`
	Ref     string `json:"$ref,omitempty"`
	Display string `json:"display,omitempty"`
	Type    string `json:"type,omitempty"`
}

// SCIMGroup represents an RFC 7643 §4.2 Core Group resource.
type SCIMGroup struct {
	Schemas     []string          `json:"schemas"`
	ID          string            `json:"id"`
	ExternalID  string            `json:"externalId,omitempty"`
	DisplayName string            `json:"displayName"`
	Members     []SCIMGroupMember `json:"members,omitempty"`
	Meta        SCIMMeta          `json:"meta"`
}

// SCIMListResponse represents an RFC 7644 §3.4.2 ListResponse container.
type SCIMListResponse struct {
	Schemas      []string `json:"schemas"`
	TotalResults int      `json:"totalResults"`
	StartIndex   int      `json:"startIndex"`
	ItemsPerPage int      `json:"itemsPerPage"`
	Resources    []any    `json:"Resources"`
}

// SCIMErrorResponse represents an RFC 7644 §3.12 Error message (`application/scim+json`).
type SCIMErrorResponse struct {
	Schemas  []string `json:"schemas"`
	ScimType string   `json:"scimType,omitempty"`
	Detail   string   `json:"detail,omitempty"`
	Status   string   `json:"status"`
}

// SCIMPatchOperation represents a single operation inside an RFC 7644 §3.5.2 PatchOp request.
type SCIMPatchOperation struct {
	Op    string `json:"op"`
	Path  string `json:"path,omitempty"`
	Value any    `json:"value,omitempty"`
}

// SCIMPatchRequest represents an RFC 7644 §3.5.2 PatchOp payload.
type SCIMPatchRequest struct {
	Schemas    []string             `json:"schemas"`
	Operations []SCIMPatchOperation `json:"Operations"`
}

// SCIMBulkOperation represents a single operation inside an RFC 7644 §3.7 BulkRequest.
type SCIMBulkOperation struct {
	Method  string          `json:"method"`
	BulkID  string          `json:"bulkId,omitempty"`
	Version string          `json:"version,omitempty"` // Optional If-Match weak ETag
	Path    string          `json:"path"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// SCIMBulkRequest represents an RFC 7644 §3.7 BulkRequest payload.
type SCIMBulkRequest struct {
	Schemas      []string            `json:"schemas"`
	FailOnErrors int                 `json:"failOnErrors,omitempty"`
	Operations   []SCIMBulkOperation `json:"Operations"`
}

// SCIMBulkOperationResult represents a single operation result inside a BulkResponse.
type SCIMBulkOperationResult struct {
	Method   string `json:"method"`
	BulkID   string `json:"bulkId,omitempty"`
	Version  string `json:"version,omitempty"`
	Location string `json:"location,omitempty"`
	Status   string `json:"status"`
	Response any    `json:"response,omitempty"`
}

// SCIMBulkResponse represents an RFC 7644 §3.7 BulkResponse payload.
type SCIMBulkResponse struct {
	Schemas    []string                  `json:"schemas"`
	Operations []SCIMBulkOperationResult `json:"Operations"`
}

// ============================================================================
// 2. Recursive-Descent RFC 7644 §3.4.2.2 Filter AST Parser & Evaluator
// ============================================================================

// SCIMFilterExpr is the AST node interface for RFC 7644 §3.4.2.2 filter expressions.
type SCIMFilterExpr interface {
	scimFilterNode()
}

// SCIMAttrPath represents a parsed RFC 7644 §3.10 attribute path (optional schema URN + attrName + optional subAttr).
type SCIMAttrPath struct {
	SchemaURI string
	AttrName  string
	SubAttr   string
}

type scimLogicalExpr struct {
	Op    string // "and" or "or"
	Left  SCIMFilterExpr
	Right SCIMFilterExpr
}

func (*scimLogicalExpr) scimFilterNode() {}

type scimNotExpr struct {
	Inner SCIMFilterExpr
}

func (*scimNotExpr) scimFilterNode() {}

type scimCompareExpr struct {
	Path  SCIMAttrPath
	Op    string // "eq", "ne", "co", "sw", "ew", "pr", "gt", "ge", "lt", "le"
	Value any    // nil for "pr"
}

func (*scimCompareExpr) scimFilterNode() {}

type scimValuePathExpr struct {
	Attr    SCIMAttrPath
	Filter  SCIMFilterExpr
	SubAttr string // optional trailing `.subAttr` after `]`
}

func (*scimValuePathExpr) scimFilterNode() {}

type scimTokKind int

const (
	scimTokEOF scimTokKind = iota
	scimTokIdent
	scimTokString
	scimTokNumber
	scimTokBool
	scimTokNull
	scimTokLParen
	scimTokRParen
	scimTokLBracket
	scimTokRBracket
)

type scimToken struct {
	kind scimTokKind
	raw  string
	num  float64
	bval bool
}

var scimKnownSchemaPrefixes = []string{
	SCIMSchemaEnterpriseUser,
	SCIMSchemaUser,
	SCIMSchemaGroup,
}

func tokenizeSCIMFilter(input string) ([]scimToken, error) {
	if len(input) > defaultSCIMMaxFilterLen {
		return nil, fmt.Errorf("%w: filter exceeds maximum length (%d)", ErrSCIMInvalidFilter, defaultSCIMMaxFilterLen)
	}
	var tokens []scimToken
	n := len(input)
	i := 0
	for i < n {
		ch := input[i]
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
			i++
			continue
		}
		switch ch {
		case '(':
			tokens = append(tokens, scimToken{kind: scimTokLParen, raw: "("})
			i++
		case ')':
			tokens = append(tokens, scimTokRParenToken())
			i++
		case '[':
			tokens = append(tokens, scimToken{kind: scimTokLBracket, raw: "["})
			i++
		case ']':
			tokens = append(tokens, scimToken{kind: scimTokRBracket, raw: "]"})
			i++
		case '"':
			// Parse JSON string literal using encoding/json for exact RFC 8259 unescaping.
			j := i + 1
			escaped := false
			for j < n {
				c := input[j]
				if escaped {
					escaped = false
					j++
					continue
				}
				if c == '\\' {
					escaped = true
					j++
					continue
				}
				if c == '"' {
					break
				}
				j++
			}
			if j >= n || input[j] != '"' {
				return nil, fmt.Errorf("%w: unterminated string literal", ErrSCIMInvalidFilter)
			}
			var decoded string
			if err := json.Unmarshal([]byte(input[i:j+1]), &decoded); err != nil {
				return nil, fmt.Errorf("%w: invalid string literal: %v", ErrSCIMInvalidFilter, err)
			}
			tokens = append(tokens, scimToken{kind: scimTokString, raw: decoded})
			i = j + 1
		default:
			if ch == '-' || (ch >= '0' && ch <= '9') {
				j := i
				if input[j] == '-' {
					j++
				}
				for j < n && ((input[j] >= '0' && input[j] <= '9') || input[j] == '.' || input[j] == 'e' || input[j] == 'E' || input[j] == '+' || input[j] == '-') {
					if (input[j] == '+' || input[j] == '-') && j > i && input[j-1] != 'e' && input[j-1] != 'E' {
						break
					}
					j++
				}
				numStr := input[i:j]
				f, err := strconv.ParseFloat(numStr, 64)
				if err != nil {
					return nil, fmt.Errorf("%w: invalid numeric literal %q", ErrSCIMInvalidFilter, numStr)
				}
				tokens = append(tokens, scimToken{kind: scimTokNumber, raw: numStr, num: f})
				i = j
				continue
			}

			// Identifier / schema-qualified attribute path
			j := i
			for j < n {
				c := input[j]
				if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '(' || c == ')' || c == '[' || c == ']' || c == '"' {
					break
				}
				j++
			}
			word := input[i:j]
			if word == "" {
				return nil, fmt.Errorf("%w: unexpected character %q", ErrSCIMInvalidFilter, ch)
			}
			lower := strings.ToLower(word)
			switch lower {
			case "true":
				tokens = append(tokens, scimToken{kind: scimTokBool, raw: word, bval: true})
			case "false":
				tokens = append(tokens, scimToken{kind: scimTokBool, raw: word, bval: false})
			case "null":
				tokens = append(tokens, scimToken{kind: scimTokNull, raw: word})
			default:
				tokens = append(tokens, scimToken{kind: scimTokIdent, raw: word})
			}
			i = j
		}
	}
	tokens = append(tokens, scimToken{kind: scimTokEOF})
	return tokens, nil
}

func scimTokRParenToken() scimToken {
	return scimToken{kind: scimTokRParen, raw: ")"}
}

func parseSCIMAttrPathString(raw string) (SCIMAttrPath, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return SCIMAttrPath{}, fmt.Errorf("%w: empty attribute path", ErrSCIMInvalidPath)
	}
	var schemaURI string
	rest := s
	for _, known := range scimKnownSchemaPrefixes {
		if len(s) > len(known)+1 && strings.EqualFold(s[:len(known)], known) && s[len(known)] == ':' {
			schemaURI = known
			rest = s[len(known)+1:]
			break
		}
	}
	if schemaURI == "" && strings.HasPrefix(strings.ToLower(s), "urn:") {
		lastColon := strings.LastIndexByte(s, ':')
		if lastColon <= 4 || lastColon == len(s)-1 {
			return SCIMAttrPath{}, fmt.Errorf("%w: malformed schema URN attribute path %q", ErrSCIMInvalidPath, raw)
		}
		schemaURI = s[:lastColon]
		rest = s[lastColon+1:]
	}

	parts := strings.Split(rest, ".")
	if len(parts) > 2 {
		return SCIMAttrPath{}, fmt.Errorf("%w: attribute path %q exceeds maximum sub-attribute depth", ErrSCIMInvalidPath, raw)
	}
	for _, p := range parts {
		if !isValidSCIMAttrName(p) {
			return SCIMAttrPath{}, fmt.Errorf("%w: invalid attribute identifier %q in %q", ErrSCIMInvalidPath, p, raw)
		}
	}
	out := SCIMAttrPath{
		SchemaURI: schemaURI,
		AttrName:  parts[0],
	}
	if len(parts) == 2 {
		out.SubAttr = parts[1]
	}
	return out, nil
}

func isValidSCIMAttrName(s string) bool {
	if s == "" {
		return false
	}
	if s == "$ref" {
		return true
	}
	for idx, r := range s {
		if idx == 0 {
			if !unicode.IsLetter(r) {
				return false
			}
		} else if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

type scimFilterParser struct {
	tokens []scimToken
	pos    int
	depth  int
}

func (p *scimFilterParser) peek() scimToken {
	if p.pos >= len(p.tokens) {
		return scimToken{kind: scimTokEOF}
	}
	return p.tokens[p.pos]
}

func (p *scimFilterParser) next() scimToken {
	tok := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return tok
}

func (p *scimFilterParser) parseOr() (SCIMFilterExpr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == scimTokIdent && strings.EqualFold(p.peek().raw, "or") {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &scimLogicalExpr{Op: "or", Left: left, Right: right}
	}
	return left, nil
}

func (p *scimFilterParser) parseAnd() (SCIMFilterExpr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == scimTokIdent && strings.EqualFold(p.peek().raw, "and") {
		p.next()
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = &scimLogicalExpr{Op: "and", Left: left, Right: right}
	}
	return left, nil
}

func (p *scimFilterParser) parseUnary() (SCIMFilterExpr, error) {
	if p.depth > defaultSCIMMaxFilterNest {
		return nil, fmt.Errorf("%w: filter nesting exceeds limit (%d)", ErrSCIMInvalidFilter, defaultSCIMMaxFilterNest)
	}
	if p.peek().kind == scimTokIdent && strings.EqualFold(p.peek().raw, "not") {
		p.next()
		p.depth++
		inner, err := p.parseUnary()
		p.depth--
		if err != nil {
			return nil, err
		}
		return &scimNotExpr{Inner: inner}, nil
	}
	return p.parsePrimary()
}

func (p *scimFilterParser) parsePrimary() (SCIMFilterExpr, error) {
	tok := p.peek()
	if tok.kind == scimTokLParen {
		p.next()
		p.depth++
		expr, err := p.parseOr()
		p.depth--
		if err != nil {
			return nil, err
		}
		if p.peek().kind != scimTokRParen {
			return nil, fmt.Errorf("%w: expected ')' but got %q", ErrSCIMInvalidFilter, p.peek().raw)
		}
		p.next()
		return expr, nil
	}

	if tok.kind != scimTokIdent {
		return nil, fmt.Errorf("%w: expected attribute path or '(', got %q", ErrSCIMInvalidFilter, tok.raw)
	}
	attrTok := p.next()
	attrPath, err := parseSCIMAttrPathString(attrTok.raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSCIMInvalidFilter, err)
	}

	// Check for complex multi-valued valuePath filter: `emails[type eq "work" and value ew "@rawgo.dev"]`
	if p.peek().kind == scimTokLBracket {
		if attrPath.SubAttr != "" {
			return nil, fmt.Errorf("%w: valuePath bracket filter cannot follow sub-attribute in %q", ErrSCIMInvalidFilter, attrTok.raw)
		}
		p.next() // consume '['
		p.depth++
		inner, err := p.parseOr()
		p.depth--
		if err != nil {
			return nil, err
		}
		if p.peek().kind != scimTokRBracket {
			return nil, fmt.Errorf("%w: expected ']' closing valuePath filter, got %q", ErrSCIMInvalidFilter, p.peek().raw)
		}
		p.next() // consume ']'

		// Optional `.subAttr` comparison right after `]`, e.g. `emails[type eq "work"].value co "alice"`
		if p.peek().kind == scimTokIdent && strings.HasPrefix(p.peek().raw, ".") {
			subRaw := strings.TrimPrefix(p.next().raw, ".")
			if !isValidSCIMAttrName(subRaw) {
				return nil, fmt.Errorf("%w: invalid trailing sub-attribute %q after valuePath", ErrSCIMInvalidFilter, subRaw)
			}
			cmpExpr, err := p.parseComparisonTail(SCIMAttrPath{AttrName: subRaw})
			if err != nil {
				return nil, err
			}
			return &scimValuePathExpr{
				Attr:   attrPath,
				Filter: &scimLogicalExpr{Op: "and", Left: inner, Right: cmpExpr},
			}, nil
		}
		return &scimValuePathExpr{Attr: attrPath, Filter: inner}, nil
	}

	return p.parseComparisonTail(attrPath)
}

func (p *scimFilterParser) parseComparisonTail(attrPath SCIMAttrPath) (SCIMFilterExpr, error) {
	opTok := p.peek()
	if opTok.kind != scimTokIdent {
		return nil, fmt.Errorf("%w: expected filter operator after %q, got %q", ErrSCIMInvalidFilter, attrPath.AttrName, opTok.raw)
	}
	p.next()
	op := strings.ToLower(opTok.raw)
	if op == "pr" {
		return &scimCompareExpr{Path: attrPath, Op: "pr"}, nil
	}
	switch op {
	case "eq", "ne", "co", "sw", "ew", "gt", "ge", "lt", "le":
	default:
		return nil, fmt.Errorf("%w: unsupported comparison operator %q", ErrSCIMInvalidFilter, opTok.raw)
	}

	valTok := p.next()
	var compVal any
	switch valTok.kind {
	case scimTokString:
		compVal = valTok.raw
	case scimTokNumber:
		compVal = valTok.num
	case scimTokBool:
		compVal = valTok.bval
	case scimTokNull:
		compVal = nil
	default:
		return nil, fmt.Errorf("%w: expected literal value after operator %q, got %q", ErrSCIMInvalidFilter, op, valTok.raw)
	}
	if compVal == nil && op != "eq" && op != "ne" {
		return nil, fmt.Errorf("%w: null literal is only valid with eq or ne", ErrSCIMInvalidFilter)
	}
	if _, isBool := compVal.(bool); isBool && op != "eq" && op != "ne" {
		return nil, fmt.Errorf("%w: boolean literal is only valid with eq or ne", ErrSCIMInvalidFilter)
	}
	return &scimCompareExpr{Path: attrPath, Op: op, Value: compVal}, nil
}

// ParseSCIMFilter parses an RFC 7644 §3.4.2.2 SCIM filter string into a validated AST.
func ParseSCIMFilter(expr string) (SCIMFilterExpr, error) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty filter expression", ErrSCIMInvalidFilter)
	}
	tokens, err := tokenizeSCIMFilter(trimmed)
	if err != nil {
		return nil, err
	}
	parser := &scimFilterParser{tokens: tokens}
	ast, err := parser.parseOr()
	if err != nil {
		return nil, err
	}
	if parser.peek().kind != scimTokEOF {
		return nil, fmt.Errorf("%w: unexpected trailing token %q", ErrSCIMInvalidFilter, parser.peek().raw)
	}
	return ast, nil
}

// EvaluateSCIMFilter evaluates a parsed RFC 7644 §3.4.2.2 SCIMFilterExpr against a JSON-like resource map.
func EvaluateSCIMFilter(expr SCIMFilterExpr, resource map[string]any) bool {
	if expr == nil {
		return true
	}
	switch n := expr.(type) {
	case *scimLogicalExpr:
		if n.Op == "and" {
			return EvaluateSCIMFilter(n.Left, resource) && EvaluateSCIMFilter(n.Right, resource)
		}
		return EvaluateSCIMFilter(n.Left, resource) || EvaluateSCIMFilter(n.Right, resource)

	case *scimNotExpr:
		return !EvaluateSCIMFilter(n.Inner, resource)

	case *scimValuePathExpr:
		vals := scimResolveRawElements(resource, n.Attr)
		for _, v := range vals {
			if elemMap, ok := v.(map[string]any); ok {
				if EvaluateSCIMFilter(n.Filter, elemMap) {
					return true
				}
			}
		}
		return false

	case *scimCompareExpr:
		vals := scimResolvePathValues(resource, n.Path)
		if n.Op == "pr" {
			for _, v := range vals {
				if scimIsPresent(v) {
					return true
				}
			}
			return false
		}
		if n.Op == "ne" {
			if len(vals) == 0 {
				return n.Value != nil
			}
			// For multi-valued or scalar attributes under RFC 7644, `ne` evaluates true iff no value equals n.Value
			// (e.g. `userType ne "Contractor"` is true when userType is absent or != "Contractor").
			for _, v := range vals {
				if scimCompareScalar(v, "eq", n.Value) {
					return false
				}
			}
			return true
		}
		if len(vals) == 0 {
			return n.Op == "eq" && n.Value == nil
		}
		for _, v := range vals {
			if scimCompareScalar(v, n.Op, n.Value) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func scimLookupCaseInsensitive(m map[string]any, key string) (any, bool) {
	if m == nil {
		return nil, false
	}
	if v, ok := m[key]; ok {
		return v, true
	}
	for k, v := range m {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return nil, false
}

func scimResolveRawElements(resource map[string]any, path SCIMAttrPath) []any {
	if resource == nil {
		return nil
	}
	targetMap := resource
	if path.SchemaURI != "" && !strings.EqualFold(path.SchemaURI, SCIMSchemaUser) && !strings.EqualFold(path.SchemaURI, SCIMSchemaGroup) {
		extRaw, ok := scimLookupCaseInsensitive(resource, path.SchemaURI)
		if !ok {
			return nil
		}
		extMap, ok := extRaw.(map[string]any)
		if !ok {
			return nil
		}
		targetMap = extMap
	}
	topVal, ok := scimLookupCaseInsensitive(targetMap, path.AttrName)
	if !ok {
		return nil
	}
	if arr, isArr := topVal.([]any); isArr {
		return arr
	}
	if m, isMap := topVal.(map[string]any); isMap {
		return []any{m}
	}
	return nil
}

func scimResolvePathValues(resource map[string]any, path SCIMAttrPath) []any {
	if resource == nil {
		return nil
	}
	targetMap := resource
	if path.SchemaURI != "" && !strings.EqualFold(path.SchemaURI, SCIMSchemaUser) && !strings.EqualFold(path.SchemaURI, SCIMSchemaGroup) {
		extRaw, ok := scimLookupCaseInsensitive(resource, path.SchemaURI)
		if !ok {
			return nil
		}
		extMap, ok := extRaw.(map[string]any)
		if !ok {
			return nil
		}
		targetMap = extMap
	}

	topVal, ok := scimLookupCaseInsensitive(targetMap, path.AttrName)
	if !ok {
		return nil
	}
	if path.SubAttr == "" {
		if arr, isArr := topVal.([]any); isArr {
			out := make([]any, 0, len(arr))
			for _, item := range arr {
				if itemMap, ok := item.(map[string]any); ok {
					if primVal, hasVal := scimLookupCaseInsensitive(itemMap, "value"); hasVal {
						out = append(out, primVal)
						continue
					}
				}
				out = append(out, item)
			}
			return out
		}
		return []any{topVal}
	}

	switch tv := topVal.(type) {
	case map[string]any:
		if subVal, ok := scimLookupCaseInsensitive(tv, path.SubAttr); ok {
			return []any{subVal}
		}
	case []any:
		var out []any
		for _, item := range tv {
			if itemMap, ok := item.(map[string]any); ok {
				if subVal, ok := scimLookupCaseInsensitive(itemMap, path.SubAttr); ok {
					out = append(out, subVal)
				}
			}
		}
		return out
	}
	return nil
}

func scimIsPresent(v any) bool {
	if v == nil {
		return false
	}
	switch x := v.(type) {
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	default:
		return true
	}
}

func scimToFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func scimCompareScalar(actual any, op string, target any) bool {
	if target == nil {
		return op == "eq" && actual == nil
	}
	if actual == nil {
		return false
	}

	switch want := target.(type) {
	case bool:
		got, ok := actual.(bool)
		return ok && op == "eq" && got == want

	case float64:
		got, ok := scimToFloat64(actual)
		if !ok {
			return false
		}
		switch op {
		case "eq":
			return got == want
		case "gt":
			return got > want
		case "ge":
			return got >= want
		case "lt":
			return got < want
		case "le":
			return got <= want
		default:
			return false
		}

	case string:
		got, ok := actual.(string)
		if !ok {
			return false
		}
		// RFC 7643 string comparisons are caseIgnore by default (except exact/caseExact attributes, where case-insensitive
		// matching for userName, emails, type, etc. is mandated by RFC 7644 §3.4.2.2).
		lg := strings.ToLower(got)
		lw := strings.ToLower(want)
		switch op {
		case "eq":
			return lg == lw
		case "co":
			return strings.Contains(lg, lw)
		case "sw":
			return strings.HasPrefix(lg, lw)
		case "ew":
			return strings.HasSuffix(lg, lw)
		case "gt":
			// Support ISO 8601 / RFC 3339 chronological ordering when both sides parse as timestamps!
			if tg, err1 := time.Parse(time.RFC3339Nano, got); err1 == nil {
				if tw, err2 := time.Parse(time.RFC3339Nano, want); err2 == nil {
					return tg.After(tw)
				}
			}
			return lg > lw
		case "ge":
			if tg, err1 := time.Parse(time.RFC3339Nano, got); err1 == nil {
				if tw, err2 := time.Parse(time.RFC3339Nano, want); err2 == nil {
					return !tg.Before(tw)
				}
			}
			return lg >= lw
		case "lt":
			if tg, err1 := time.Parse(time.RFC3339Nano, got); err1 == nil {
				if tw, err2 := time.Parse(time.RFC3339Nano, want); err2 == nil {
					return tg.Before(tw)
				}
			}
			return lg < lw
		case "le":
			if tg, err1 := time.Parse(time.RFC3339Nano, got); err1 == nil {
				if tw, err2 := time.Parse(time.RFC3339Nano, want); err2 == nil {
					return !tg.After(tw)
				}
			}
			return lg <= lw
		default:
			return false
		}
	}
	return false
}

// ============================================================================
// 3. Atomic RFC 7644 §3.5.2 PatchOp Engine
// ============================================================================

type parsedSCIMPatchTarget struct {
	Attr         SCIMAttrPath
	HasValuePath bool
	ValueFilter  SCIMFilterExpr
	SubAttr      string
}

func parseSCIMPatchPath(raw string) (parsedSCIMPatchTarget, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return parsedSCIMPatchTarget{}, nil
	}
	lbr := strings.IndexByte(trimmed, '[')
	if lbr < 0 {
		ap, err := parseSCIMAttrPathString(trimmed)
		if err != nil {
			return parsedSCIMPatchTarget{}, err
		}
		return parsedSCIMPatchTarget{Attr: ap, SubAttr: ap.SubAttr}, nil
	}
	rbr := strings.LastIndexByte(trimmed, ']')
	if rbr <= lbr {
		return parsedSCIMPatchTarget{}, fmt.Errorf("%w: unmatched '[' in patch path %q", ErrSCIMInvalidPath, raw)
	}
	head := strings.TrimSpace(trimmed[:lbr])
	filterRaw := strings.TrimSpace(trimmed[lbr+1 : rbr])
	tail := strings.TrimSpace(trimmed[rbr+1:])

	ap, err := parseSCIMAttrPathString(head)
	if err != nil || ap.SubAttr != "" {
		return parsedSCIMPatchTarget{}, fmt.Errorf("%w: invalid valuePath attribute %q", ErrSCIMInvalidPath, head)
	}
	fExpr, err := ParseSCIMFilter(filterRaw)
	if err != nil {
		return parsedSCIMPatchTarget{}, err
	}
	var subAttr string
	if tail != "" {
		if !strings.HasPrefix(tail, ".") {
			return parsedSCIMPatchTarget{}, fmt.Errorf("%w: expected '.' after ']' in patch path %q", ErrSCIMInvalidPath, raw)
		}
		subAttr = strings.TrimPrefix(tail, ".")
		if !isValidSCIMAttrName(subAttr) {
			return parsedSCIMPatchTarget{}, fmt.Errorf("%w: invalid sub-attribute %q in patch path", ErrSCIMInvalidPath, subAttr)
		}
	}
	return parsedSCIMPatchTarget{
		Attr:         ap,
		HasValuePath: true,
		ValueFilter:  fExpr,
		SubAttr:      subAttr,
	}, nil
}

func scimIsReadOnlyAttr(attrName string) bool {
	switch strings.ToLower(strings.TrimSpace(attrName)) {
	case "id", "meta", "groups":
		return true
	default:
		return false
	}
}

func scimCanonicalKey(m map[string]any, key string) string {
	for k := range m {
		if strings.EqualFold(k, key) {
			return k
		}
	}
	return key
}

// ApplySCIMPatchOp applies an RFC 7644 §3.5.2 PatchOp request atomically to resourceMap,
// returning a new mutated map or leaving the original completely untouched on any error.
func ApplySCIMPatchOp(resourceMap map[string]any, req SCIMPatchRequest) (map[string]any, error) {
	hasSchema := false
	for _, s := range req.Schemas {
		if s == SCIMSchemaPatchOp {
			hasSchema = true
			break
		}
	}
	if !hasSchema {
		return nil, fmt.Errorf("%w: missing %s schema", ErrSCIMInvalidSyntax, SCIMSchemaPatchOp)
	}
	if len(req.Operations) == 0 {
		return nil, fmt.Errorf("%w: PatchOp Operations must not be empty", ErrSCIMInvalidPatch)
	}

	// Deep-clone via JSON round-trip so all mutations are isolated and atomic.
	rawCopy, err := json.Marshal(resourceMap)
	if err != nil {
		return nil, err
	}
	var working map[string]any
	if err := json.Unmarshal(rawCopy, &working); err != nil {
		return nil, err
	}

	for idx, op := range req.Operations {
		opKind := strings.ToLower(strings.TrimSpace(op.Op))
		if opKind != "add" && opKind != "replace" && opKind != "remove" {
			return nil, fmt.Errorf("%w: Operations[%d] unsupported op %q", ErrSCIMInvalidPatch, idx, op.Op)
		}

		if strings.TrimSpace(op.Path) == "" {
			if opKind == "remove" {
				return nil, fmt.Errorf("%w: Operations[%d] remove requires a path", ErrSCIMInvalidPatch, idx)
			}
			valMap, ok := op.Value.(map[string]any)
			if !ok || len(valMap) == 0 {
				return nil, fmt.Errorf("%w: Operations[%d] %s without path requires object value", ErrSCIMInvalidPatch, idx, opKind)
			}
			for k, v := range valMap {
				if scimIsReadOnlyAttr(k) {
					return nil, fmt.Errorf("%w: Operations[%d] attribute %q is readOnly", ErrSCIMMutability, idx, k)
				}
				ck := scimCanonicalKey(working, k)
				working[ck] = v
			}
			continue
		}

		target, err := parseSCIMPatchPath(op.Path)
		if err != nil {
			return nil, fmt.Errorf("Operations[%d]: %w", idx, err)
		}
		if target.Attr.SchemaURI == "" && scimIsReadOnlyAttr(target.Attr.AttrName) {
			return nil, fmt.Errorf("%w: Operations[%d] attribute %q is readOnly", ErrSCIMMutability, idx, target.Attr.AttrName)
		}

		container := working
		if target.Attr.SchemaURI != "" &&
			!strings.EqualFold(target.Attr.SchemaURI, SCIMSchemaUser) &&
			!strings.EqualFold(target.Attr.SchemaURI, SCIMSchemaGroup) {
			extKey := scimCanonicalKey(working, target.Attr.SchemaURI)
			extObj, ok := working[extKey].(map[string]any)
			if !ok {
				if opKind == "remove" {
					continue
				}
				extObj = make(map[string]any)
				working[extKey] = extObj
			}
			container = extObj
			// Ensure extension URN is listed in schemas
			if schemasRaw, ok := working["schemas"].([]any); ok {
				present := false
				for _, s := range schemasRaw {
					if ss, ok := s.(string); ok && strings.EqualFold(ss, target.Attr.SchemaURI) {
						present = true
						break
					}
				}
				if !present {
					working["schemas"] = append(schemasRaw, target.Attr.SchemaURI)
				}
			}
		}

		attrKey := scimCanonicalKey(container, target.Attr.AttrName)

		if target.HasValuePath {
			rawArr, ok := container[attrKey].([]any)
			if !ok {
				if opKind == "remove" {
					continue
				}
				return nil, fmt.Errorf("%w: Operations[%d] valuePath target %q is missing or not multi-valued",
					ErrSCIMInvalidPatch, idx, target.Attr.AttrName)
			}
			switch opKind {
			case "remove":
				if target.SubAttr == "" {
					filtered := make([]any, 0, len(rawArr))
					for _, elem := range rawArr {
						em, ok := elem.(map[string]any)
						if ok && EvaluateSCIMFilter(target.ValueFilter, em) {
							continue
						}
						filtered = append(filtered, elem)
					}
					container[attrKey] = filtered
				} else {
					for _, elem := range rawArr {
						if em, ok := elem.(map[string]any); ok && EvaluateSCIMFilter(target.ValueFilter, em) {
							subKey := scimCanonicalKey(em, target.SubAttr)
							delete(em, subKey)
						}
					}
				}
			case "replace", "add":
				if op.Value == nil {
					return nil, fmt.Errorf("%w: Operations[%d] %s requires value", ErrSCIMInvalidPatch, idx, opKind)
				}
				matched := 0
				for i, elem := range rawArr {
					em, ok := elem.(map[string]any)
					if !ok || !EvaluateSCIMFilter(target.ValueFilter, em) {
						continue
					}
					matched++
					if target.SubAttr != "" {
						subKey := scimCanonicalKey(em, target.SubAttr)
						em[subKey] = op.Value
					} else if replMap, ok := op.Value.(map[string]any); ok {
						if opKind == "replace" {
							rawArr[i] = replMap
						} else {
							for rk, rv := range replMap {
								em[scimCanonicalKey(em, rk)] = rv
							}
						}
					} else {
						return nil, fmt.Errorf("%w: Operations[%d] expected object value for valuePath %s", ErrSCIMInvalidPatch, idx, opKind)
					}
				}
				if matched == 0 {
					return nil, fmt.Errorf("%w: Operations[%d] noTarget matched valuePath %q", ErrSCIMInvalidPatch, idx, op.Path)
				}
				container[attrKey] = rawArr
			}
			continue
		}

		// Simple or dotted attribute path (`active`, `name.familyName`, `emails`, `members`)
		if target.SubAttr != "" {
			subContainer, ok := container[attrKey].(map[string]any)
			if !ok {
				if opKind == "remove" {
					continue
				}
				subContainer = make(map[string]any)
				container[attrKey] = subContainer
			}
			subKey := scimCanonicalKey(subContainer, target.SubAttr)
			if opKind == "remove" {
				delete(subContainer, subKey)
			} else {
				if op.Value == nil {
					return nil, fmt.Errorf("%w: Operations[%d] %s requires value", ErrSCIMInvalidPatch, idx, opKind)
				}
				subContainer[subKey] = op.Value
			}
			continue
		}

		switch opKind {
		case "remove":
			delete(container, attrKey)
		case "replace":
			if op.Value == nil {
				return nil, fmt.Errorf("%w: Operations[%d] replace requires value", ErrSCIMInvalidPatch, idx)
			}
			container[attrKey] = op.Value
		case "add":
			if op.Value == nil {
				return nil, fmt.Errorf("%w: Operations[%d] add requires value", ErrSCIMInvalidPatch, idx)
			}
			if existingArr, isArr := container[attrKey].([]any); isArr {
				if addArr, ok := op.Value.([]any); ok {
					container[attrKey] = append(existingArr, addArr...)
				} else {
					container[attrKey] = append(existingArr, op.Value)
				}
			} else if existingMap, isMap := container[attrKey].(map[string]any); isMap {
				if addMap, ok := op.Value.(map[string]any); ok {
					for ak, av := range addMap {
						existingMap[scimCanonicalKey(existingMap, ak)] = av
					}
				} else {
					container[attrKey] = op.Value
				}
			} else {
				container[attrKey] = op.Value
			}
		}
	}

	return working, nil
}

// ============================================================================
// 4. OpenID Shared Signals Framework (SSF) & RISC Transmitter/Receiver
// ============================================================================

// SSFDeliveryErr represents an RFC 8935 §2.3 Push Delivery error payload (`400 Bad Request`).
type SSFDeliveryErr struct {
	Err         string `json:"err"`
	Description string `json:"description,omitempty"`
}

// SSFStreamServerConfig configures NewSSFStreamServer.
type SSFStreamServerConfig struct {
	Issuer                   string
	Signer                   any // ed25519.PrivateKey or *ecdsa.PrivateKey; generated automatically (Ed25519) if nil
	KID                      string
	Alg                      string
	VerificationKey          any // Public verification key(s) for inbound Push SETs; defaults to Signer's public key
	ExpectedAudience         string
	StateCache               *CAEPStateCache
	HTTPClient               *http.Client
	MaxQueuedEventsPerStream int
	BearerToken              string
	Now                      func() time.Time
}

type ssfPollWireRequest struct {
	StreamID          string                 `json:"stream_id,omitempty"`
	Ack               []string               `json:"ack,omitempty"`
	SetErrs           map[string]SSFSetError `json:"setErrs,omitempty"`
	MaxEvents         *int                   `json:"maxEvents,omitempty"`
	ReturnImmediately *bool                  `json:"returnImmediately,omitempty"`
}

type ssfQueuedItem struct {
	JTI   string
	Token string
}

type ssfManagedStream struct {
	cfg     CAEPStreamConfig
	pending []ssfQueuedItem
}

// SSFStreamServer implements an OpenID Shared Signals Framework (SSF) 1.0 & RISC 1.0 Transmitter and Receiver
// supporting RFC 8417 Security Event Tokens (`typ: "secevent+jwt"`), RFC 8935 Push Delivery (`POST /ssf/events`),
// and RFC 8936 Poll-Based Delivery (`POST /ssf/poll` with deterministic `ack`, `setErrs`, `maxEvents`, and `returnImmediately`).
type SSFStreamServer struct {
	issuer           string
	signer           any
	kid              string
	alg              string
	verificationKey  any
	publicJWK        map[string]any
	expectedAudience string
	httpClient       *http.Client
	maxQueued        int
	bearerToken      string
	clock            func() time.Time
	replayCache      *DPoPReplayCache

	mu             sync.RWMutex
	stateCache     *CAEPStateCache
	streams        map[string]*ssfManagedStream
	streamOrder    []string
	defaultPoll    []ssfQueuedItem // Default poll queue when polling without an explicit stream_id
	receivedEvents []*VerifiedSecurityEventToken
	setErrors      map[string]SSFSetError
	listeners      []func(*VerifiedSecurityEventToken)
}

var defaultSSFSupportedEvents = []string{
	CAEPEventSessionRevoked,
	CAEPEventTokenClaimsChange,
	CAEPEventCredentialChange,
	CAEPEventAssuranceLevelChange,
	CAEPEventDeviceComplianceChange,
	RISCEventAccountDisabled,
	RISCEventAccountEnabled,
	RISCEventAccountPurged,
	RISCEventCredentialCompromise,
	RISCEventSessionsRevoked,
}

// NewSSFStreamServer constructs a zero-dependency OpenID SSF & RISC Transmitter/Receiver.
func NewSSFStreamServer(cfg SSFStreamServerConfig) (*SSFStreamServer, error) {
	iss := strings.TrimSpace(cfg.Issuer)
	if iss == "" {
		iss = "https://ssf.rawgo.local"
	}
	signer := cfg.Signer
	alg := strings.TrimSpace(cfg.Alg)
	kid := strings.TrimSpace(cfg.KID)
	if signer == nil {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		signer = priv
		alg = "EdDSA"
	} else {
		resolvedAlg, err := resolveAsymmetricSigningAlg(signer, alg)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidSecurityEventToken, err)
		}
		alg = resolvedAlg
	}

	pubJWK, _, err := publicJWKFromSignerOrVerifier(signer, kid)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidSecurityEventToken, err)
	}
	if kid == "" {
		kid, _ = pubJWK["kid"].(string)
	}
	verKey := cfg.VerificationKey
	if verKey == nil {
		verKey = pubJWK
	}

	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 5 * time.Second}
	}
	maxQ := cfg.MaxQueuedEventsPerStream
	if maxQ <= 0 {
		maxQ = 4096
	}
	clk := cfg.Now
	if clk == nil {
		clk = func() time.Time { return time.Now().UTC() }
	}
	sc := cfg.StateCache
	if sc == nil {
		sc = NewCAEPStateCache()
	}

	return &SSFStreamServer{
		issuer:           iss,
		signer:           signer,
		kid:              kid,
		alg:              alg,
		verificationKey:  verKey,
		publicJWK:        pubJWK,
		expectedAudience: strings.TrimSpace(cfg.ExpectedAudience),
		httpClient:       hc,
		maxQueued:        maxQ,
		bearerToken:      strings.TrimSpace(cfg.BearerToken),
		clock:            clk,
		replayCache:      NewDPoPReplayCache(16384),
		stateCache:       sc,
		streams:          make(map[string]*ssfManagedStream),
		setErrors:        make(map[string]SSFSetError),
	}, nil
}

// PublicJWK returns a defensive copy of the transmitter's public JWK for receiver verification.
func (s *SSFStreamServer) PublicJWK() map[string]any {
	return cloneNestedMapAny(s.publicJWK)
}

// StateCache returns the live CAEPStateCache updated by published and received SETs.
func (s *SSFStreamServer) StateCache() *CAEPStateCache {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.stateCache
}

// OnEvent registers a reactive listener invoked synchronously whenever a valid SET is published or received via Push.
func (s *SSFStreamServer) OnEvent(fn func(*VerifiedSecurityEventToken)) {
	if fn == nil {
		return
	}
	s.mu.Lock()
	s.listeners = append(s.listeners, fn)
	s.mu.Unlock()
}

// ReceivedEvents returns all verified SETs received via RFC 8935 Push Delivery (`POST /ssf/events`).
func (s *SSFStreamServer) ReceivedEvents() []*VerifiedSecurityEventToken {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.receivedEvents)
}

// RecordedSetErrors returns a copy of all `setErrs` reported by RFC 8936 poll receivers.
func (s *SSFStreamServer) RecordedSetErrors() map[string]SSFSetError {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]SSFSetError, len(s.setErrors))
	for k, v := range s.setErrors {
		out[k] = v
	}
	return out
}

// SSFIssueRequest specifies an RFC 8417 Security Event Token to sign via SSFStreamServer.IssueSET.
type SSFIssueRequest struct {
	JWTID         string
	Audience      []string
	SubjectID     SETSubjectID
	Subject       string
	Events        map[string]map[string]any
	TransactionID string
	TimeOfEvent   *int64
	IssuedAt      time.Time
}

// IssueSET signs an RFC 8417 `secevent+jwt` using the server's configured asymmetric key,
// strictly omitting `exp` so SETs can never be confused with or replayed as OAuth access tokens.
func (s *SSFStreamServer) IssueSET(req SSFIssueRequest) (token string, jti string, err error) {
	now := req.IssuedAt
	if now.IsZero() {
		now = s.clock().UTC()
	}
	jti = strings.TrimSpace(req.JWTID)
	if jti == "" {
		rnd, rErr := randomHexID(16)
		if rErr != nil {
			return "", "", rErr
		}
		jti = "set_" + rnd
	}
	aud := slices.Clone(req.Audience)
	if len(aud) == 0 {
		if s.expectedAudience != "" {
			aud = []string{s.expectedAudience}
		} else {
			aud = []string{s.issuer}
		}
	}
	tok, err := IssueSecurityEventToken(SETIssueOptions{
		Signer:        s.signer,
		KID:           s.kid,
		Alg:           s.alg,
		Issuer:        s.issuer,
		Audience:      aud,
		JWTID:         jti,
		IssuedAt:      now,
		TimeOfEvent:   req.TimeOfEvent,
		TransactionID: req.TransactionID,
		SubjectID:     req.SubjectID,
		Subject:       req.Subject,
		Events:        req.Events,
		ExpiresAt:     nil, // Never emit exp on SSF SETs per RFC 8417 §2.2
	})
	if err != nil {
		return "", "", err
	}
	return tok, jti, nil
}

// VerifySET verifies a signed RFC 8417 `secevent+jwt`, strictly rejecting `exp` claim confusion,
// OAuth `scope` / OIDC `nonce` claims, wrong `typ`, and replayed `jti` identifiers.
func (s *SSFStreamServer) VerifySET(rawToken string, recordReplay bool) (*VerifiedSecurityEventToken, error) {
	opts := SETVerifyOptions{
		VerificationKey:  s.verificationKey,
		ExpectedIssuer:   s.issuer,
		ExpectedAudience: s.expectedAudience,
		AllowExpClaim:    false,
		Now:              s.clock,
	}
	if recordReplay {
		opts.ReplayCache = s.replayCache
	}
	return VerifySecurityEventToken(rawToken, opts)
}

// CreateStream registers an RFC 8935 Push or RFC 8936 Poll stream on SSFStreamServer.
func (s *SSFStreamServer) CreateStream(req CAEPStreamConfig) (CAEPStreamConfig, error) {
	method := strings.TrimSpace(req.DeliveryMethod)
	endpointURL := strings.TrimSpace(req.EndpointURL)
	authHdr := req.AuthorizationHeader
	if req.Delivery != nil {
		if m := strings.TrimSpace(req.Delivery.Method); m != "" {
			method = m
		}
		if u := strings.TrimSpace(req.Delivery.EndpointURL); u != "" {
			endpointURL = u
		}
		if req.Delivery.AuthorizationHeader != "" {
			authHdr = req.Delivery.AuthorizationHeader
		}
	}
	if method == "" {
		method = SSFDeliveryMethodPoll
	}
	if method != SSFDeliveryMethodPoll && method != SSFDeliveryMethodPush {
		return CAEPStreamConfig{}, fmt.Errorf("%w: unsupported delivery method %q", ErrSSFDeliveryFailed, method)
	}
	if method == SSFDeliveryMethodPush {
		u, err := url.Parse(endpointURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return CAEPStreamConfig{}, fmt.Errorf("%w: push stream requires valid HTTP(S) endpoint_url", ErrSSFDeliveryFailed)
		}
	}

	aud := make([]string, 0, len(req.Audience))
	for _, a := range req.Audience {
		if t := strings.TrimSpace(a); t != "" && !slices.Contains(aud, t) {
			aud = append(aud, t)
		}
	}
	if len(aud) == 0 {
		if s.expectedAudience != "" {
			aud = []string{s.expectedAudience}
		} else {
			aud = []string{s.issuer}
		}
	}

	var delivered []string
	if len(req.EventsRequested) == 0 {
		delivered = slices.Clone(defaultSSFSupportedEvents)
	} else {
		for _, ev := range req.EventsRequested {
			trimmed := strings.TrimSpace(ev)
			if slices.Contains(defaultSSFSupportedEvents, trimmed) && !slices.Contains(delivered, trimmed) {
				delivered = append(delivered, trimmed)
			}
		}
	}

	streamID := strings.TrimSpace(req.StreamID)
	if streamID == "" {
		rnd, err := randomHexID(12)
		if err != nil {
			return CAEPStreamConfig{}, err
		}
		streamID = "ssf_stream_" + rnd
	}
	status := strings.TrimSpace(req.Status)
	if status == "" {
		status = "enabled"
	}

	cfg := CAEPStreamConfig{
		StreamID:            streamID,
		Issuer:              s.issuer,
		Audience:            aud,
		DeliveryMethod:      method,
		EndpointURL:         endpointURL,
		Delivery:            &SSFDeliveryConfig{Method: method, EndpointURL: endpointURL, AuthorizationHeader: authHdr},
		EventsSupported:     slices.Clone(defaultSSFSupportedEvents),
		EventsRequested:     slices.Clone(req.EventsRequested),
		EventsDelivered:     delivered,
		Status:              status,
		AuthorizationHeader: authHdr,
	}

	s.mu.Lock()
	if _, exists := s.streams[streamID]; !exists {
		s.streamOrder = append(s.streamOrder, streamID)
	}
	s.streams[streamID] = &ssfManagedStream{cfg: cfg}
	s.mu.Unlock()

	return cloneStreamConfig(cfg), nil
}

// PublishEvent issues a signed RFC 8417 SET (supporting one or more CAEP/RISC event URIs),
// updates the server's CAEPStateCache, enqueues the SET for RFC 8936 `/ssf/poll` receivers,
// and dispatches RFC 8935 HTTP Push deliveries to any matching push streams.
func (s *SSFStreamServer) PublishEvent(ctx context.Context, req SSFIssueRequest) (*PublishedCAEPEvent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(req.Events) == 0 {
		return nil, fmt.Errorf("%w: at least one event URI is required", ErrInvalidSecurityEventToken)
	}
	now := req.IssuedAt
	if now.IsZero() {
		now = s.clock().UTC()
	}

	enrichedEvents := make(map[string]map[string]any, len(req.Events))
	for uri, body := range req.Events {
		cp := cloneNestedMapAny(body)
		if cp == nil {
			cp = make(map[string]any)
		}
		if _, ok := cp["event_timestamp"]; !ok {
			cp["event_timestamp"] = now.Unix()
		}
		enrichedEvents[uri] = cp
	}

	s.mu.RLock()
	aud := slices.Clone(req.Audience)
	if len(aud) == 0 {
		for _, id := range s.streamOrder {
			st := s.streams[id]
			if st != nil && st.cfg.Status == "enabled" {
				for _, a := range st.cfg.Audience {
					if !slices.Contains(aud, a) {
						aud = append(aud, a)
					}
				}
			}
		}
	}
	s.mu.RUnlock()

	rawSET, jti, err := s.IssueSET(SSFIssueRequest{
		JWTID:         req.JWTID,
		Audience:      aud,
		SubjectID:     req.SubjectID,
		Subject:       req.Subject,
		Events:        enrichedEvents,
		TransactionID: req.TransactionID,
		TimeOfEvent:   req.TimeOfEvent,
		IssuedAt:      now,
	})
	if err != nil {
		return nil, err
	}

	verified, err := VerifySecurityEventToken(rawSET, SETVerifyOptions{
		VerificationKey: s.publicJWK,
		ExpectedIssuer:  s.issuer,
		Now:             s.clock,
	})

	type pushDest struct {
		streamID string
		url      string
		authHdr  string
	}
	var pushDests []pushDest
	var queuedIDs []string
	var stateCache *CAEPStateCache
	var listeners []func(*VerifiedSecurityEventToken)

	s.mu.Lock()
	stateCache = s.stateCache
	listeners = slices.Clone(s.listeners)

	// Always enqueue into defaultPoll so zero-config `/ssf/poll` consumers can poll immediately,
	// as well as into every matching enabled stream!
	if len(s.defaultPoll) >= s.maxQueued {
		s.defaultPoll = s.defaultPoll[1:]
	}
	s.defaultPoll = append(s.defaultPoll, ssfQueuedItem{JTI: jti, Token: rawSET})

	for _, id := range s.streamOrder {
		st := s.streams[id]
		if st == nil || st.cfg.Status != "enabled" {
			continue
		}
		matchesEvent := len(st.cfg.EventsDelivered) == 0
		for evtURI := range enrichedEvents {
			if slices.Contains(st.cfg.EventsDelivered, evtURI) {
				matchesEvent = true
				break
			}
		}
		if !matchesEvent {
			continue
		}
		if st.cfg.DeliveryMethod == SSFDeliveryMethodPush {
			pushDests = append(pushDests, pushDest{
				streamID: st.cfg.StreamID,
				url:      st.cfg.EndpointURL,
				authHdr:  st.cfg.AuthorizationHeader,
			})
		} else {
			if len(st.pending) >= s.maxQueued {
				st.pending = st.pending[1:]
			}
			st.pending = append(st.pending, ssfQueuedItem{JTI: jti, Token: rawSET})
			queuedIDs = append(queuedIDs, st.cfg.StreamID)
		}
	}
	s.mu.Unlock()

	if err == nil && verified != nil {
		if stateCache != nil {
			stateCache.IngestVerifiedSET(verified)
		}
		for _, fn := range listeners {
			fn(verified)
		}
	}

	var pushedIDs []string
	for _, pd := range pushDests {
		if err := s.sendPushSET(ctx, pd.url, pd.authHdr, rawSET); err != nil {
			return nil, err
		}
		pushedIDs = append(pushedIDs, pd.streamID)
	}

	return &PublishedCAEPEvent{
		JWTID:         jti,
		Token:         rawSET,
		QueuedStreams: queuedIDs,
		PushedStreams: pushedIDs,
	}, nil
}

func (s *SSFStreamServer) sendPushSET(ctx context.Context, endpointURL, authHdr, rawSET string) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, strings.NewReader(rawSET))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSSFDeliveryFailed, err)
	}
	httpReq.Header.Set("Content-Type", SecurityEventTokenMediaType)
	httpReq.Header.Set("Accept", "application/json")
	if strings.TrimSpace(authHdr) != "" {
		httpReq.Header.Set("Authorization", authHdr)
	}
	resp, err := s.httpClient.Do(httpReq)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSSFDeliveryFailed, err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: push endpoint returned HTTP %d (%s)", ErrSSFDeliveryFailed, resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}
	return nil
}

// PollEvents processes an RFC 8936 Poll-Based Delivery request (`ack`, `setErrs`, `maxEvents`, `returnImmediately`).
func (s *SSFStreamServer) PollEvents(req SSFPollRequest, explicitZeroMax bool) (*SSFPollResponse, error) {
	ackSet := make(map[string]bool, len(req.Ack)+len(req.SetErrs))
	for _, id := range req.Ack {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			ackSet[trimmed] = true
		}
	}
	for id := range req.SetErrs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			ackSet[trimmed] = true
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for id, setErr := range req.SetErrs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			s.setErrors[trimmed] = setErr
		}
	}

	filterQueue := func(q []ssfQueuedItem) []ssfQueuedItem {
		if len(ackSet) == 0 {
			return q
		}
		out := q[:0]
		for _, item := range q {
			if !ackSet[item.JTI] {
				out = append(out, item)
			}
		}
		return out
	}

	wantStream := strings.TrimSpace(req.StreamID)
	var queue *[]ssfQueuedItem
	if wantStream != "" {
		st, ok := s.streams[wantStream]
		if !ok {
			return nil, ErrSSFStreamNotFound
		}
		st.pending = filterQueue(st.pending)
		queue = &st.pending
	} else {
		s.defaultPoll = filterQueue(s.defaultPoll)
		for _, id := range s.streamOrder {
			if st := s.streams[id]; st != nil && st.cfg.DeliveryMethod == SSFDeliveryMethodPoll {
				st.pending = filterQueue(st.pending)
			}
		}
		queue = &s.defaultPoll
	}

	sets := make(map[string]string)
	if explicitZeroMax {
		return &SSFPollResponse{
			Sets:          sets,
			MoreAvailable: len(*queue) > 0,
		}, nil
	}

	limit := req.MaxEvents
	moreAvailable := false
	for _, item := range *queue {
		if limit > 0 && len(sets) >= limit {
			moreAvailable = true
			break
		}
		sets[item.JTI] = item.Token
	}

	return &SSFPollResponse{
		Sets:          sets,
		MoreAvailable: moreAvailable,
	}, nil
}

func (s *SSFStreamServer) checkBearerAuth(r *http.Request) bool {
	if s.bearerToken == "" {
		return true
	}
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(hdr) <= 7 || !strings.EqualFold(hdr[:7], "Bearer ") {
		return false
	}
	got := strings.TrimSpace(hdr[7:])
	return len(got) == len(s.bearerToken) && subtle.ConstantTimeCompare([]byte(got), []byte(s.bearerToken)) == 1
}

// Handler returns an http.Handler serving OpenID SSF discovery, JWKS, stream management,
// RFC 8935 Push Delivery (`POST /ssf/events`), and RFC 8936 Poll Delivery (`POST /ssf/poll`).
func (s *SSFStreamServer) Handler() http.Handler {
	return s
}

// ServeHTTP dispatches OpenID SSF & RISC HTTP endpoints.
func (s *SSFStreamServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case path == "/.well-known/sse-configuration":
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		writeOAuthJSON(w, http.StatusOK, map[string]any{
			"issuer":                 s.issuer,
			"jwks_uri":               strings.TrimRight(s.issuer, "/") + "/ssf/jwks.json",
			"delivery_methods_supported": []string{SSFDeliveryMethodPush, SSFDeliveryMethodPoll},
			"configuration_endpoint": strings.TrimRight(s.issuer, "/") + "/ssf/streams",
			"events_supported":       defaultSSFSupportedEvents,
		})

	case path == "/ssf/jwks.json":
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		writeOAuthJSON(w, http.StatusOK, map[string]any{
			"keys": []any{s.PublicJWK()},
		})

	case path == "/ssf/events":
		s.handlePushEvents(w, r)

	case path == "/ssf/poll":
		s.handlePollEvents(w, r)

	case path == "/ssf/streams":
		s.handleStreams(w, r)

	default:
		writeOAuthJSON(w, http.StatusNotFound, SSFDeliveryErr{
			Err:         "not_found",
			Description: "unknown SSF endpoint",
		})
	}
}

func (s *SSFStreamServer) handlePushEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !s.checkBearerAuth(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="ssf"`)
		writeOAuthJSON(w, http.StatusUnauthorized, SSFDeliveryErr{
			Err:         "authentication_failed",
			Description: "missing or invalid bearer token",
		})
		return
	}
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	mediaType, _, mErr := mime.ParseMediaType(ct)
	if mErr != nil || !strings.EqualFold(mediaType, SecurityEventTokenMediaType) {
		writeOAuthJSON(w, http.StatusBadRequest, SSFDeliveryErr{
			Err:         "invalid_request",
			Description: "Content-Type must be application/secevent+jwt",
		})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	rawBytes, err := io.ReadAll(r.Body)
	if err != nil || len(bytes.TrimSpace(rawBytes)) == 0 {
		writeOAuthJSON(w, http.StatusBadRequest, SSFDeliveryErr{
			Err:         "invalid_request",
			Description: "empty or oversized secevent+jwt payload",
		})
		return
	}

	verified, err := s.VerifySET(string(rawBytes), true)
	if err != nil {
		errCode := "invalid_request"
		msg := err.Error()
		switch {
		case strings.Contains(msg, "signature"):
			errCode = "authentication_failed"
		case strings.Contains(msg, "iss mismatch"):
			errCode = "invalid_issuer"
		case strings.Contains(msg, "aud mismatch"):
			errCode = "invalid_audience"
		case strings.Contains(msg, "replayed SET jti"):
			errCode = "dup_event"
		}
		writeOAuthJSON(w, http.StatusBadRequest, SSFDeliveryErr{
			Err:         errCode,
			Description: msg,
		})
		return
	}

	s.mu.Lock()
	s.receivedEvents = append(s.receivedEvents, verified)
	stateCache := s.stateCache
	listeners := slices.Clone(s.listeners)
	s.mu.Unlock()

	if stateCache != nil {
		stateCache.IngestVerifiedSET(verified)
	}
	for _, fn := range listeners {
		fn(verified)
	}

	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusAccepted)
}

func (s *SSFStreamServer) handlePollEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !s.checkBearerAuth(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="ssf"`)
		writeOAuthJSON(w, http.StatusUnauthorized, SSFDeliveryErr{
			Err:         "authentication_failed",
			Description: "missing or invalid bearer token",
		})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		writeOAuthJSON(w, http.StatusBadRequest, SSFDeliveryErr{
			Err:         "invalid_request",
			Description: "failed to read poll body",
		})
		return
	}

	var wire ssfPollWireRequest
	if len(bytes.TrimSpace(rawBody)) > 0 {
		if err := json.Unmarshal(rawBody, &wire); err != nil {
			writeOAuthJSON(w, http.StatusBadRequest, SSFDeliveryErr{
				Err:         "invalid_request",
				Description: "malformed RFC 8936 poll JSON",
			})
			return
		}
	}
	if wire.MaxEvents != nil && *wire.MaxEvents < 0 {
		writeOAuthJSON(w, http.StatusBadRequest, SSFDeliveryErr{
			Err:         "invalid_request",
			Description: "maxEvents must be >= 0",
		})
		return
	}

	streamID := strings.TrimSpace(wire.StreamID)
	if streamID == "" {
		streamID = strings.TrimSpace(r.URL.Query().Get("stream_id"))
	}
	maxEvents := 0
	explicitZero := false
	if wire.MaxEvents != nil {
		maxEvents = *wire.MaxEvents
		explicitZero = (*wire.MaxEvents == 0)
	}

	resp, err := s.PollEvents(SSFPollRequest{
		StreamID:          streamID,
		Ack:               wire.Ack,
		SetErrs:           wire.SetErrs,
		MaxEvents:         maxEvents,
		ReturnImmediately: wire.ReturnImmediately,
	}, explicitZero)
	if err != nil {
		if errors.Is(err, ErrSSFStreamNotFound) {
			writeOAuthJSON(w, http.StatusNotFound, SSFDeliveryErr{
				Err:         "not_found",
				Description: err.Error(),
			})
			return
		}
		writeOAuthJSON(w, http.StatusBadRequest, SSFDeliveryErr{
			Err:         "invalid_request",
			Description: err.Error(),
		})
		return
	}
	writeOAuthJSON(w, http.StatusOK, resp)
}

func (s *SSFStreamServer) handleStreams(w http.ResponseWriter, r *http.Request) {
	if !s.checkBearerAuth(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="ssf"`)
		writeOAuthJSON(w, http.StatusUnauthorized, SSFDeliveryErr{
			Err:         "authentication_failed",
			Description: "missing or invalid bearer token",
		})
		return
	}
	switch r.Method {
	case http.MethodGet:
		if id := strings.TrimSpace(r.URL.Query().Get("stream_id")); id != "" {
			s.mu.RLock()
			st, ok := s.streams[id]
			var cfg CAEPStreamConfig
			if ok {
				cfg = cloneStreamConfig(st.cfg)
			}
			s.mu.RUnlock()
			if !ok {
				writeOAuthJSON(w, http.StatusNotFound, SSFDeliveryErr{Err: "not_found", Description: "stream not found"})
				return
			}
			writeOAuthJSON(w, http.StatusOK, cfg)
			return
		}
		s.mu.RLock()
		list := make([]CAEPStreamConfig, 0, len(s.streamOrder))
		for _, id := range s.streamOrder {
			if st, ok := s.streams[id]; ok {
				list = append(list, cloneStreamConfig(st.cfg))
			}
		}
		s.mu.RUnlock()
		writeOAuthJSON(w, http.StatusOK, list)

	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		var req CAEPStreamConfig
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeOAuthJSON(w, http.StatusBadRequest, SSFDeliveryErr{Err: "invalid_request", Description: err.Error()})
			return
		}
		created, err := s.CreateStream(req)
		if err != nil {
			writeOAuthJSON(w, http.StatusBadRequest, SSFDeliveryErr{Err: "invalid_request", Description: err.Error()})
			return
		}
		writeOAuthJSON(w, http.StatusCreated, created)

	case http.MethodDelete:
		id := strings.TrimSpace(r.URL.Query().Get("stream_id"))
		s.mu.Lock()
		_, existed := s.streams[id]
		if existed {
			delete(s.streams, id)
			s.streamOrder = slices.DeleteFunc(s.streamOrder, func(x string) bool { return x == id })
		}
		s.mu.Unlock()
		if !existed {
			writeOAuthJSON(w, http.StatusNotFound, SSFDeliveryErr{Err: "not_found", Description: "stream not found"})
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// ============================================================================
// 5. RFC 7643 / RFC 7644 SCIM 2.0 Enterprise Provisioning Server (`SCIMServer`)
// ============================================================================

// SCIMServerConfig configures NewSCIMServer.
type SCIMServerConfig struct {
	BasePath       string                      // Default "/scim/v2"
	BaseURL        string                      // Optional absolute base URL for meta.location (e.g. "https://idp.rawgo.dev/scim/v2")
	BearerToken    string                      // Optional constant-time Bearer token guard
	Authorizer     func(r *http.Request) error // Optional custom request authorizer
	MaxOperations  int                         // Bulk maxOperations (default 1000)
	MaxPayloadSize int64                       // Bulk/request maxPayloadSize in bytes (default 1 MiB)
	SSFServer      *SSFStreamServer            // Automatic SSF account-disabled / session-revoked / account-purged emitter
	Now            func() time.Time
}

type scimUserRecord struct {
	user     SCIMUser
	revision uint64
}

type scimGroupRecord struct {
	group    SCIMGroup
	revision uint64
}

// SCIMServer implements a thread-safe RFC 7643 / RFC 7644 SCIM 2.0 Enterprise Provisioning Server
// with weak SHA-256 ETag optimistic concurrency (`If-Match` -> `412 Precondition Failed`),
// recursive-descent Filter AST evaluation, atomic `PatchOp`, `/scim/v2/Bulk` cross-reference execution,
// and automatic OpenID SSF/RISC Security Event Token emission on User deactivation or deletion.
type SCIMServer struct {
	basePath       string
	baseURL        string
	bearerToken    string
	authorizer     func(r *http.Request) error
	maxOperations  int
	maxPayloadSize int64
	clock          func() time.Time

	mu         sync.RWMutex
	ssfServer  *SSFStreamServer
	nextSeq    uint64
	users      map[string]*scimUserRecord
	userOrder  []string
	groups     map[string]*scimGroupRecord
	groupOrder []string
}

// NewSCIMServer constructs a standalone zero-dependency SCIM 2.0 server.
func NewSCIMServer(cfg SCIMServerConfig) *SCIMServer {
	bp := strings.TrimRight(strings.TrimSpace(cfg.BasePath), "/")
	if bp == "" {
		bp = defaultSCIMBasePath
	}
	if !strings.HasPrefix(bp, "/") {
		bp = "/" + bp
	}
	maxOps := cfg.MaxOperations
	if maxOps <= 0 {
		maxOps = defaultSCIMMaxBulkOps
	}
	maxPay := cfg.MaxPayloadSize
	if maxPay <= 0 {
		maxPay = defaultSCIMMaxPayload
	}
	clk := cfg.Now
	if clk == nil {
		clk = func() time.Time { return time.Now().UTC() }
	}
	return &SCIMServer{
		basePath:       bp,
		baseURL:        strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"),
		bearerToken:    strings.TrimSpace(cfg.BearerToken),
		authorizer:     cfg.Authorizer,
		maxOperations:  maxOps,
		maxPayloadSize: maxPay,
		clock:          clk,
		ssfServer:      cfg.SSFServer,
		users:          make(map[string]*scimUserRecord),
		groups:         make(map[string]*scimGroupRecord),
	}
}

// AttachSSFServer wires (or replaces) the OpenID SSFStreamServer that automatically receives
// `account-disabled`, `session-revoked`, and `account-purged` SETs upon SCIM User lifecycle changes.
func (s *SCIMServer) AttachSSFServer(ssf *SSFStreamServer) {
	s.mu.Lock()
	s.ssfServer = ssf
	s.mu.Unlock()
}

// Handler returns the net/http handler for SCIMServer.
func (s *SCIMServer) Handler() http.Handler {
	return s
}

func (s *SCIMServer) resourceLocation(kind, id string) string {
	prefix := s.basePath
	if s.baseURL != "" {
		prefix = s.baseURL
	}
	if id == "" {
		return prefix + "/" + kind
	}
	return prefix + "/" + kind + "/" + url.PathEscape(id)
}

func computeSCIMWeakETag(kind string, rev uint64, payload any) string {
	b, _ := json.Marshal(payload)
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "SCIM|%s|rev=%d|", kind, rev)
	h.Write(b)
	sum := hex.EncodeToString(h.Sum(nil))
	return `W/"` + sum[:32] + `"`
}

func checkSCIMIfMatch(ifMatchHeader, currentETag string) bool {
	hdr := strings.TrimSpace(ifMatchHeader)
	if hdr == "" || hdr == "*" {
		return true
	}
	norm := func(tag string) string {
		t := strings.TrimSpace(tag)
		if strings.HasPrefix(t, "W/") || strings.HasPrefix(t, "w/") {
			t = strings.TrimSpace(t[2:])
		}
		return t
	}
	want := norm(currentETag)
	for _, part := range strings.Split(hdr, ",") {
		if norm(part) == want {
			return true
		}
	}
	return false
}

func writeSCIMJSON(w http.ResponseWriter, status int, etag, location string, body any) {
	w.Header().Set("Content-Type", SCIMMediaType)
	w.Header().Set("Cache-Control", "no-store")
	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	if location != "" {
		w.Header().Set("Location", location)
	}
	w.WriteHeader(status)
	if body != nil && status != http.StatusNoContent {
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(body)
	}
}

func writeSCIMError(w http.ResponseWriter, status int, scimType, detail string) {
	writeSCIMJSON(w, status, "", "", SCIMErrorResponse{
		Schemas:  []string{SCIMSchemaError},
		ScimType: scimType,
		Detail:   detail,
		Status:   strconv.Itoa(status),
	})
}

func (s *SCIMServer) authorize(r *http.Request) (int, string) {
	if s.bearerToken != "" {
		hdr := strings.TrimSpace(r.Header.Get("Authorization"))
		if len(hdr) <= 7 || !strings.EqualFold(hdr[:7], "Bearer ") {
			return http.StatusUnauthorized, "missing SCIM Bearer authorization header"
		}
		got := strings.TrimSpace(hdr[7:])
		if len(got) != len(s.bearerToken) || subtle.ConstantTimeCompare([]byte(got), []byte(s.bearerToken)) != 1 {
			return http.StatusUnauthorized, "invalid SCIM Bearer token"
		}
	}
	if s.authorizer != nil {
		if err := s.authorizer(r); err != nil {
			if errors.Is(err, ErrForbidden) {
				return http.StatusForbidden, err.Error()
			}
			return http.StatusUnauthorized, err.Error()
		}
	}
	return 0, ""
}

// ServeHTTP dispatches all RFC 7644 SCIM 2.0 discovery, User, Group, and Bulk endpoints.
func (s *SCIMServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if code, msg := s.authorize(r); code != 0 {
		if code == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Bearer realm="scim"`)
		}
		writeSCIMError(w, code, "", msg)
		return
	}

	rawPath := r.URL.Path
	if !strings.HasPrefix(rawPath, s.basePath) {
		writeSCIMError(w, http.StatusNotFound, "", "unknown SCIM base path")
		return
	}
	rel := strings.TrimPrefix(rawPath, s.basePath)
	rel = "/" + strings.Trim(rel, "/")

	switch {
	case rel == "/ServiceProviderConfig":
		s.handleServiceProviderConfig(w, r)
	case rel == "/Schemas" || strings.HasPrefix(rel, "/Schemas/"):
		s.handleSchemas(w, r, strings.TrimPrefix(rel, "/Schemas"))
	case rel == "/ResourceTypes" || strings.HasPrefix(rel, "/ResourceTypes/"):
		s.handleResourceTypes(w, r, strings.TrimPrefix(rel, "/ResourceTypes"))
	case rel == "/Users" || strings.HasPrefix(rel, "/Users/"):
		idPart := strings.Trim(strings.TrimPrefix(rel, "/Users"), "/")
		s.handleUsers(w, r, idPart)
	case rel == "/Groups" || strings.HasPrefix(rel, "/Groups/"):
		idPart := strings.Trim(strings.TrimPrefix(rel, "/Groups"), "/")
		s.handleGroups(w, r, idPart)
	case rel == "/Bulk":
		s.handleBulk(w, r)
	default:
		writeSCIMError(w, http.StatusNotFound, "", "SCIM endpoint not found")
	}
}

func (s *SCIMServer) handleServiceProviderConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeSCIMError(w, http.StatusMethodNotAllowed, "", "ServiceProviderConfig only supports GET")
		return
	}
	nowStr := s.clock().UTC().Format(time.RFC3339)
	doc := map[string]any{
		"schemas":          []string{SCIMSchemaServiceProviderConfig},
		"documentationUri": "https://datatracker.ietf.org/doc/html/rfc7644",
		"patch":            map[string]any{"supported": true},
		"bulk": map[string]any{
			"supported":      true,
			"maxOperations":  s.maxOperations,
			"maxPayloadSize": s.maxPayloadSize,
		},
		"filter": map[string]any{
			"supported":  true,
			"maxResults": 1000,
		},
		"changePassword": map[string]any{"supported": true},
		"sort":           map[string]any{"supported": true},
		"etag":           map[string]any{"supported": true},
		"authenticationSchemes": []map[string]any{
			{
				"type":        "oauthbearertoken",
				"name":        "OAuth Bearer Token",
				"description": "Authentication scheme using the OAuth Bearer Token Standard",
				"specUri":     "https://datatracker.ietf.org/doc/html/rfc6750",
				"primary":     true,
			},
		},
		"meta": SCIMMeta{
			ResourceType: "ServiceProviderConfig",
			Created:      nowStr,
			LastModified: nowStr,
			Location:     s.resourceLocation("ServiceProviderConfig", ""),
			Version:      `W/"spc-v1"`,
		},
	}
	writeSCIMJSON(w, http.StatusOK, `W/"spc-v1"`, s.resourceLocation("ServiceProviderConfig", ""), doc)
}

func (s *SCIMServer) scimSchemasCatalog() []map[string]any {
	return []map[string]any{
		{
			"schemas":     []string{SCIMSchemaSchema},
			"id":          SCIMSchemaUser,
			"name":        "User",
			"description": "RFC 7643 §4.1 User Account",
			"attributes": []map[string]any{
				{"name": "userName", "type": "string", "multiValued": false, "required": true, "caseExact": false, "mutability": "readWrite", "returned": "default", "uniqueness": "server"},
				{"name": "name", "type": "complex", "multiValued": false, "required": false, "mutability": "readWrite", "returned": "default"},
				{"name": "displayName", "type": "string", "multiValued": false, "required": false, "mutability": "readWrite", "returned": "default"},
				{"name": "active", "type": "boolean", "multiValued": false, "required": false, "mutability": "readWrite", "returned": "default"},
				{"name": "emails", "type": "complex", "multiValued": true, "required": false, "mutability": "readWrite", "returned": "default"},
				{"name": "roles", "type": "complex", "multiValued": true, "required": false, "mutability": "readWrite", "returned": "default"},
				{"name": "groups", "type": "complex", "multiValued": true, "required": false, "mutability": "readOnly", "returned": "default"},
			},
			"meta": map[string]any{
				"resourceType": "Schema",
				"location":     s.resourceLocation("Schemas", SCIMSchemaUser),
			},
		},
		{
			"schemas":     []string{SCIMSchemaSchema},
			"id":          SCIMSchemaEnterpriseUser,
			"name":        "EnterpriseUser",
			"description": "RFC 7643 §4.3 Enterprise User",
			"attributes": []map[string]any{
				{"name": "employeeNumber", "type": "string", "multiValued": false, "required": false, "mutability": "readWrite", "returned": "default"},
				{"name": "department", "type": "string", "multiValued": false, "required": false, "mutability": "readWrite", "returned": "default"},
				{"name": "organization", "type": "string", "multiValued": false, "required": false, "mutability": "readWrite", "returned": "default"},
			},
			"meta": map[string]any{
				"resourceType": "Schema",
				"location":     s.resourceLocation("Schemas", SCIMSchemaEnterpriseUser),
			},
		},
		{
			"schemas":     []string{SCIMSchemaSchema},
			"id":          SCIMSchemaGroup,
			"name":        "Group",
			"description": "RFC 7643 §4.2 Group",
			"attributes": []map[string]any{
				{"name": "displayName", "type": "string", "multiValued": false, "required": true, "mutability": "readWrite", "returned": "default"},
				{"name": "members", "type": "complex", "multiValued": true, "required": false, "mutability": "readWrite", "returned": "default"},
			},
			"meta": map[string]any{
				"resourceType": "Schema",
				"location":     s.resourceLocation("Schemas", SCIMSchemaGroup),
			},
		},
	}
}

func (s *SCIMServer) handleSchemas(w http.ResponseWriter, r *http.Request, sub string) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeSCIMError(w, http.StatusMethodNotAllowed, "", "Schemas only supports GET")
		return
	}
	catalog := s.scimSchemasCatalog()
	id := strings.Trim(sub, "/")
	if decoded, err := url.PathUnescape(id); err == nil {
		id = decoded
	}
	if id == "" {
		res := make([]any, len(catalog))
		for i, c := range catalog {
			res[i] = c
		}
		writeSCIMJSON(w, http.StatusOK, "", "", SCIMListResponse{
			Schemas:      []string{SCIMSchemaListResponse},
			TotalResults: len(res),
			StartIndex:   1,
			ItemsPerPage: len(res),
			Resources:    res,
		})
		return
	}
	for _, c := range catalog {
		if c["id"] == id {
			writeSCIMJSON(w, http.StatusOK, "", s.resourceLocation("Schemas", id), c)
			return
		}
	}
	writeSCIMError(w, http.StatusNotFound, "", "schema not found")
}

func (s *SCIMServer) handleResourceTypes(w http.ResponseWriter, r *http.Request, sub string) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeSCIMError(w, http.StatusMethodNotAllowed, "", "ResourceTypes only supports GET")
		return
	}
	types := []map[string]any{
		{
			"schemas":     []string{SCIMSchemaResourceType},
			"id":          "User",
			"name":        "User",
			"endpoint":    "/Users",
			"description": "User Account",
			"schema":      SCIMSchemaUser,
			"schemaExtensions": []map[string]any{
				{"schema": SCIMSchemaEnterpriseUser, "required": false},
			},
			"meta": map[string]any{
				"resourceType": "ResourceType",
				"location":     s.resourceLocation("ResourceTypes", "User"),
			},
		},
		{
			"schemas":     []string{SCIMSchemaResourceType},
			"id":          "Group",
			"name":        "Group",
			"endpoint":    "/Groups",
			"description": "Group",
			"schema":      SCIMSchemaGroup,
			"meta": map[string]any{
				"resourceType": "ResourceType",
				"location":     s.resourceLocation("ResourceTypes", "Group"),
			},
		},
	}
	id := strings.Trim(sub, "/")
	if id == "" {
		res := []any{types[0], types[1]}
		writeSCIMJSON(w, http.StatusOK, "", "", SCIMListResponse{
			Schemas:      []string{SCIMSchemaListResponse},
			TotalResults: len(res),
			StartIndex:   1,
			ItemsPerPage: len(res),
			Resources:    res,
		})
		return
	}
	for _, rt := range types {
		if strings.EqualFold(rt["id"].(string), id) {
			writeSCIMJSON(w, http.StatusOK, "", s.resourceLocation("ResourceTypes", rt["id"].(string)), rt)
			return
		}
	}
	writeSCIMError(w, http.StatusNotFound, "", "resourceType not found")
}

func decodeSCIMUserInput(rawBytes []byte, defaultActive bool) (SCIMUser, error) {
	var rawMap map[string]any
	dec := json.NewDecoder(bytes.NewReader(rawBytes))
	if err := dec.Decode(&rawMap); err != nil {
		return SCIMUser{}, fmt.Errorf("%w: %v", ErrSCIMInvalidSyntax, err)
	}
	var u SCIMUser
	if err := json.Unmarshal(rawBytes, &u); err != nil {
		return SCIMUser{}, fmt.Errorf("%w: %v", ErrSCIMInvalidSyntax, err)
	}
	if _, hasActive := scimLookupCaseInsensitive(rawMap, "active"); !hasActive {
		u.Active = defaultActive
	}
	u.UserName = strings.TrimSpace(u.UserName)
	if u.UserName == "" {
		return SCIMUser{}, fmt.Errorf("%w: userName is required", ErrSCIMInvalidSyntax)
	}
	schemas := []string{SCIMSchemaUser}
	if u.EnterpriseUser != nil {
		schemas = append(schemas, SCIMSchemaEnterpriseUser)
	}
	u.Schemas = schemas
	u.Password = "" // Never persist or echo cleartext password in SCIMUser projection
	return u, nil
}

func (s *SCIMServer) projectUserLocked(rec *scimUserRecord) SCIMUser {
	cp := rec.user
	cp.Schemas = slices.Clone(rec.user.Schemas)
	cp.Emails = slices.Clone(rec.user.Emails)
	cp.PhoneNumbers = slices.Clone(rec.user.PhoneNumbers)
	cp.Roles = slices.Clone(rec.user.Roles)
	cp.Entitlements = slices.Clone(rec.user.Entitlements)
	cp.Addresses = slices.Clone(rec.user.Addresses)
	if rec.user.EnterpriseUser != nil {
		eu := *rec.user.EnterpriseUser
		cp.EnterpriseUser = &eu
	}
	cp.Password = ""

	var groupRefs []SCIMGroupRef
	for _, gid := range s.groupOrder {
		grec := s.groups[gid]
		if grec == nil {
			continue
		}
		for _, m := range grec.group.Members {
			if m.Value == cp.ID {
				groupRefs = append(groupRefs, SCIMGroupRef{
					Value:   grec.group.ID,
					Ref:     s.resourceLocation("Groups", grec.group.ID),
					Display: grec.group.DisplayName,
					Type:    "direct",
				})
				break
			}
		}
	}
	cp.Groups = groupRefs
	return cp
}

func scimStructToMap(v any) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func (s *SCIMServer) emitUserSSFSignal(ctx context.Context, u SCIMUser, purged bool) {
	s.mu.RLock()
	ssf := s.ssfServer
	s.mu.RUnlock()
	if ssf == nil {
		return
	}

	scimURI := s.resourceLocation("Users", u.ID)
	var primaryEmail string
	for _, em := range u.Emails {
		if em.Primary && strings.TrimSpace(em.Value) != "" {
			primaryEmail = strings.TrimSpace(em.Value)
			break
		}
	}
	if primaryEmail == "" && len(u.Emails) > 0 {
		primaryEmail = strings.TrimSpace(u.Emails[0].Value)
	}

	reasonAdmin := map[string]any{"en": "SCIM 2.0 enterprise deprovisioning"}
	events := map[string]map[string]any{
		RISCEventAccountDisabled: {
			"reason":     "scim_deprovisioned",
			"userName":   u.UserName,
			"scim_id":    u.ID,
			"email":      primaryEmail,
			"reason_admin": reasonAdmin,
		},
		CAEPEventSessionRevoked: {
			"initiating_entity": "admin",
			"reason_admin":      reasonAdmin,
			"userName":          u.UserName,
			"scim_id":           u.ID,
		},
	}
	if purged {
		events[RISCEventAccountPurged] = map[string]any{
			"initiating_entity": "admin",
			"userName":          u.UserName,
			"scim_id":           u.ID,
		}
	}

	_, _ = ssf.PublishEvent(ctx, SSFIssueRequest{
		SubjectID: SETSubjectID{
			Format: "scim",
			URI:    scimURI,
			ID:     u.ID,
		},
		Subject: u.ID,
		Events:  events,
	})
}

type scimInternalOpResult struct {
	status   int
	etag     string
	location string
	id       string
	body     any
}

func (s *SCIMServer) createUserInternal(ctx context.Context, rawBody []byte) scimInternalOpResult {
	u, err := decodeSCIMUserInput(rawBody, true)
	if err != nil {
		return scimInternalOpResult{
			status: http.StatusBadRequest,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "invalidSyntax", Detail: err.Error(), Status: "400"},
		}
	}

	nowStr := s.clock().UTC().Format(time.RFC3339Nano)

	s.mu.Lock()
	for _, existing := range s.users {
		if strings.EqualFold(existing.user.UserName, u.UserName) {
			s.mu.Unlock()
			return scimInternalOpResult{
				status: http.StatusConflict,
				body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "uniqueness", Detail: "userName already exists", Status: "409"},
			}
		}
	}
	s.nextSeq++
	rnd, _ := randomHexID(8)
	u.ID = fmt.Sprintf("scim_usr_%d_%s", s.nextSeq, rnd)
	loc := s.resourceLocation("Users", u.ID)
	u.Meta = SCIMMeta{
		ResourceType: "User",
		Created:      nowStr,
		LastModified: nowStr,
		Location:     loc,
	}
	u.Meta.Version = computeSCIMWeakETag("User", 1, u)
	rec := &scimUserRecord{user: u, revision: 1}
	s.users[u.ID] = rec
	s.userOrder = append(s.userOrder, u.ID)
	projected := s.projectUserLocked(rec)
	s.mu.Unlock()

	if !projected.Active {
		s.emitUserSSFSignal(ctx, projected, false)
	}

	return scimInternalOpResult{
		status:   http.StatusCreated,
		etag:     projected.Meta.Version,
		location: loc,
		id:       projected.ID,
		body:     projected,
	}
}

func (s *SCIMServer) replaceUserInternal(ctx context.Context, id, ifMatch string, rawBody []byte) scimInternalOpResult {
	incoming, err := decodeSCIMUserInput(rawBody, true)
	if err != nil {
		return scimInternalOpResult{
			status: http.StatusBadRequest,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "invalidSyntax", Detail: err.Error(), Status: "400"},
		}
	}

	s.mu.Lock()
	rec, ok := s.users[id]
	if !ok {
		s.mu.Unlock()
		return scimInternalOpResult{
			status: http.StatusNotFound,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, Detail: ErrSCIMNotFound.Error(), Status: "404"},
		}
	}
	if !checkSCIMIfMatch(ifMatch, rec.user.Meta.Version) {
		s.mu.Unlock()
		return scimInternalOpResult{
			status: http.StatusPreconditionFailed,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, Detail: ErrSCIMPreconditionFailed.Error(), Status: "412"},
		}
	}
	for otherID, other := range s.users {
		if otherID != id && strings.EqualFold(other.user.UserName, incoming.UserName) {
			s.mu.Unlock()
			return scimInternalOpResult{
				status: http.StatusConflict,
				body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "uniqueness", Detail: "userName already exists", Status: "409"},
			}
		}
	}

	wasActive := rec.user.Active
	nowStr := s.clock().UTC().Format(time.RFC3339Nano)
	incoming.ID = id
	incoming.Meta = SCIMMeta{
		ResourceType: "User",
		Created:      rec.user.Meta.Created,
		LastModified: nowStr,
		Location:     rec.user.Meta.Location,
	}
	rec.revision++
	incoming.Meta.Version = computeSCIMWeakETag("User", rec.revision, incoming)
	rec.user = incoming
	projected := s.projectUserLocked(rec)
	s.mu.Unlock()

	if wasActive && !projected.Active {
		s.emitUserSSFSignal(ctx, projected, false)
	}

	return scimInternalOpResult{
		status:   http.StatusOK,
		etag:     projected.Meta.Version,
		location: projected.Meta.Location,
		id:       projected.ID,
		body:     projected,
	}
}

func (s *SCIMServer) patchUserInternal(ctx context.Context, id, ifMatch string, rawBody []byte) scimInternalOpResult {
	var patchReq SCIMPatchRequest
	if err := json.Unmarshal(rawBody, &patchReq); err != nil {
		return scimInternalOpResult{
			status: http.StatusBadRequest,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "invalidSyntax", Detail: err.Error(), Status: "400"},
		}
	}

	s.mu.Lock()
	rec, ok := s.users[id]
	if !ok {
		s.mu.Unlock()
		return scimInternalOpResult{
			status: http.StatusNotFound,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, Detail: ErrSCIMNotFound.Error(), Status: "404"},
		}
	}
	if !checkSCIMIfMatch(ifMatch, rec.user.Meta.Version) {
		s.mu.Unlock()
		return scimInternalOpResult{
			status: http.StatusPreconditionFailed,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, Detail: ErrSCIMPreconditionFailed.Error(), Status: "412"},
		}
	}

	origMap, err := scimStructToMap(rec.user)
	if err != nil {
		s.mu.Unlock()
		return scimInternalOpResult{
			status: http.StatusInternalServerError,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, Detail: err.Error(), Status: "500"},
		}
	}

	mutatedMap, err := ApplySCIMPatchOp(origMap, patchReq)
	if err != nil {
		s.mu.Unlock()
		scimType := "invalidValue"
		switch {
		case errors.Is(err, ErrSCIMMutability):
			scimType = "mutability"
		case errors.Is(err, ErrSCIMInvalidPath):
			scimType = "invalidPath"
		case errors.Is(err, ErrSCIMInvalidSyntax):
			scimType = "invalidSyntax"
		case strings.Contains(err.Error(), "noTarget"):
			scimType = "noTarget"
		}
		return scimInternalOpResult{
			status: http.StatusBadRequest,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: scimType, Detail: err.Error(), Status: "400"},
		}
	}

	mutatedBytes, err := json.Marshal(mutatedMap)
	if err != nil {
		s.mu.Unlock()
		return scimInternalOpResult{
			status: http.StatusBadRequest,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "invalidValue", Detail: err.Error(), Status: "400"},
		}
	}
	updated, err := decodeSCIMUserInput(mutatedBytes, rec.user.Active)
	if err != nil {
		s.mu.Unlock()
		return scimInternalOpResult{
			status: http.StatusBadRequest,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "invalidValue", Detail: err.Error(), Status: "400"},
		}
	}

	for otherID, other := range s.users {
		if otherID != id && strings.EqualFold(other.user.UserName, updated.UserName) {
			s.mu.Unlock()
			return scimInternalOpResult{
				status: http.StatusConflict,
				body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "uniqueness", Detail: "userName already exists", Status: "409"},
			}
		}
	}

	wasActive := rec.user.Active
	nowStr := s.clock().UTC().Format(time.RFC3339Nano)
	updated.ID = id
	updated.Meta = SCIMMeta{
		ResourceType: "User",
		Created:      rec.user.Meta.Created,
		LastModified: nowStr,
		Location:     rec.user.Meta.Location,
	}
	rec.revision++
	updated.Meta.Version = computeSCIMWeakETag("User", rec.revision, updated)
	rec.user = updated
	projected := s.projectUserLocked(rec)
	s.mu.Unlock()

	if wasActive && !projected.Active {
		s.emitUserSSFSignal(ctx, projected, false)
	}

	return scimInternalOpResult{
		status:   http.StatusOK,
		etag:     projected.Meta.Version,
		location: projected.Meta.Location,
		id:       projected.ID,
		body:     projected,
	}
}

func (s *SCIMServer) deleteUserInternal(ctx context.Context, id, ifMatch string) scimInternalOpResult {
	s.mu.Lock()
	rec, ok := s.users[id]
	if !ok {
		s.mu.Unlock()
		return scimInternalOpResult{
			status: http.StatusNotFound,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, Detail: ErrSCIMNotFound.Error(), Status: "404"},
		}
	}
	if !checkSCIMIfMatch(ifMatch, rec.user.Meta.Version) {
		s.mu.Unlock()
		return scimInternalOpResult{
			status: http.StatusPreconditionFailed,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, Detail: ErrSCIMPreconditionFailed.Error(), Status: "412"},
		}
	}
	deletedUser := s.projectUserLocked(rec)
	delete(s.users, id)
	s.userOrder = slices.DeleteFunc(s.userOrder, func(x string) bool { return x == id })

	// Cleanly remove deleted user from any group memberships
	for _, grec := range s.groups {
		if grec == nil {
			continue
		}
		origLen := len(grec.group.Members)
		grec.group.Members = slices.DeleteFunc(grec.group.Members, func(m SCIMGroupMember) bool {
			return m.Value == id
		})
		if len(grec.group.Members) != origLen {
			grec.revision++
			grec.group.Meta.LastModified = s.clock().UTC().Format(time.RFC3339Nano)
			grec.group.Meta.Version = computeSCIMWeakETag("Group", grec.revision, grec.group)
		}
	}
	s.mu.Unlock()

	s.emitUserSSFSignal(ctx, deletedUser, true)
	return scimInternalOpResult{status: http.StatusNoContent}
}

func scimFilterSortPaginate(resources []map[string]any, rawObjs []any, q url.Values) (SCIMListResponse, error) {
	var filterAST SCIMFilterExpr
	if rawFilter := strings.TrimSpace(q.Get("filter")); rawFilter != "" {
		var err error
		filterAST, err = ParseSCIMFilter(rawFilter)
		if err != nil {
			return SCIMListResponse{}, err
		}
	}

	type pair struct {
		m   map[string]any
		obj any
	}
	matched := make([]pair, 0, len(resources))
	for i, m := range resources {
		if EvaluateSCIMFilter(filterAST, m) {
			matched = append(matched, pair{m: m, obj: rawObjs[i]})
		}
	}

	if sortBy := strings.TrimSpace(q.Get("sortBy")); sortBy != "" {
		sortPath, err := parseSCIMAttrPathString(sortBy)
		if err != nil {
			return SCIMListResponse{}, err
		}
		desc := strings.EqualFold(strings.TrimSpace(q.Get("sortOrder")), "descending")
		sort.SliceStable(matched, func(i, j int) bool {
			vi := scimFirstSortKey(scimResolvePathValues(matched[i].m, sortPath))
			vj := scimFirstSortKey(scimResolvePathValues(matched[j].m, sortPath))
			if desc {
				return vi > vj
			}
			return vi < vj
		})
	}

	total := len(matched)
	startIndex := 1
	if rawStart := strings.TrimSpace(q.Get("startIndex")); rawStart != "" {
		if v, err := strconv.Atoi(rawStart); err == nil && v >= 1 {
			startIndex = v
		}
	}
	count := total
	if rawCount := strings.TrimSpace(q.Get("count")); rawCount != "" {
		if v, err := strconv.Atoi(rawCount); err == nil {
			if v < 0 {
				v = 0
			}
			count = v
		}
	}

	var page []any
	offset := startIndex - 1
	if offset < total && count > 0 {
		end := offset + count
		if end > total {
			end = total
		}
		page = make([]any, 0, end-offset)
		for _, p := range matched[offset:end] {
			page = append(page, p.obj)
		}
	} else {
		page = []any{}
	}

	return SCIMListResponse{
		Schemas:      []string{SCIMSchemaListResponse},
		TotalResults: total,
		StartIndex:   startIndex,
		ItemsPerPage: len(page),
		Resources:    page,
	}, nil
}

func scimFirstSortKey(vals []any) string {
	if len(vals) == 0 || vals[0] == nil {
		return "\xff"
	}
	switch v := vals[0].(type) {
	case string:
		return strings.ToLower(v)
	case float64:
		return fmt.Sprintf("%020.6f", v)
	case bool:
		if v {
			return "1"
		}
		return "0"
	default:
		return fmt.Sprint(v)
	}
}

func (s *SCIMServer) handleUsers(w http.ResponseWriter, r *http.Request, id string) {
	if id != "" {
		if unesc, err := url.PathUnescape(id); err == nil {
			id = unesc
		}
	}
	if id == "" {
		switch r.Method {
		case http.MethodGet:
			s.mu.RLock()
			maps := make([]map[string]any, 0, len(s.userOrder))
			objs := make([]any, 0, len(s.userOrder))
			for _, uid := range s.userOrder {
				if rec, ok := s.users[uid]; ok {
					proj := s.projectUserLocked(rec)
					m, _ := scimStructToMap(proj)
					maps = append(maps, m)
					objs = append(objs, proj)
				}
			}
			s.mu.RUnlock()

			listResp, err := scimFilterSortPaginate(maps, objs, r.URL.Query())
			if err != nil {
				writeSCIMError(w, http.StatusBadRequest, "invalidFilter", err.Error())
				return
			}
			writeSCIMJSON(w, http.StatusOK, "", "", listResp)

		case http.MethodPost:
			r.Body = http.MaxBytesReader(w, r.Body, s.maxPayloadSize)
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				writeSCIMError(w, http.StatusRequestEntityTooLarge, "tooMany", "payload too large")
				return
			}
			res := s.createUserInternal(r.Context(), raw)
			writeSCIMJSON(w, res.status, res.etag, res.location, res.body)

		default:
			w.Header().Set("Allow", "GET, POST")
			writeSCIMError(w, http.StatusMethodNotAllowed, "", "unsupported method on /Users")
		}
		return
	}

	switch r.Method {
	case http.MethodGet:
		s.mu.RLock()
		rec, ok := s.users[id]
		var proj SCIMUser
		if ok {
			proj = s.projectUserLocked(rec)
		}
		s.mu.RUnlock()
		if !ok {
			writeSCIMError(w, http.StatusNotFound, "", ErrSCIMNotFound.Error())
			return
		}
		writeSCIMJSON(w, http.StatusOK, proj.Meta.Version, proj.Meta.Location, proj)

	case http.MethodPut:
		r.Body = http.MaxBytesReader(w, r.Body, s.maxPayloadSize)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			writeSCIMError(w, http.StatusRequestEntityTooLarge, "tooMany", "payload too large")
			return
		}
		res := s.replaceUserInternal(r.Context(), id, r.Header.Get("If-Match"), raw)
		writeSCIMJSON(w, res.status, res.etag, res.location, res.body)

	case http.MethodPatch:
		r.Body = http.MaxBytesReader(w, r.Body, s.maxPayloadSize)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			writeSCIMError(w, http.StatusRequestEntityTooLarge, "tooMany", "payload too large")
			return
		}
		res := s.patchUserInternal(r.Context(), id, r.Header.Get("If-Match"), raw)
		writeSCIMJSON(w, res.status, res.etag, res.location, res.body)

	case http.MethodDelete:
		res := s.deleteUserInternal(r.Context(), id, r.Header.Get("If-Match"))
		writeSCIMJSON(w, res.status, "", "", res.body)

	default:
		w.Header().Set("Allow", "GET, PUT, PATCH, DELETE")
		writeSCIMError(w, http.StatusMethodNotAllowed, "", "unsupported method on /Users/{id}")
	}
}

func decodeSCIMGroupInput(rawBytes []byte) (SCIMGroup, error) {
	var g SCIMGroup
	if err := json.Unmarshal(rawBytes, &g); err != nil {
		return SCIMGroup{}, fmt.Errorf("%w: %v", ErrSCIMInvalidSyntax, err)
	}
	g.DisplayName = strings.TrimSpace(g.DisplayName)
	if g.DisplayName == "" {
		return SCIMGroup{}, fmt.Errorf("%w: displayName is required", ErrSCIMInvalidSyntax)
	}
	g.Schemas = []string{SCIMSchemaGroup}
	return g, nil
}

func (s *SCIMServer) createGroupInternal(rawBody []byte) scimInternalOpResult {
	g, err := decodeSCIMGroupInput(rawBody)
	if err != nil {
		return scimInternalOpResult{
			status: http.StatusBadRequest,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "invalidSyntax", Detail: err.Error(), Status: "400"},
		}
	}
	nowStr := s.clock().UTC().Format(time.RFC3339Nano)

	s.mu.Lock()
	for _, existing := range s.groups {
		if strings.EqualFold(existing.group.DisplayName, g.DisplayName) {
			s.mu.Unlock()
			return scimInternalOpResult{
				status: http.StatusConflict,
				body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "uniqueness", Detail: "displayName already exists", Status: "409"},
			}
		}
	}
	s.nextSeq++
	rnd, _ := randomHexID(8)
	g.ID = fmt.Sprintf("scim_grp_%d_%s", s.nextSeq, rnd)
	for i := range g.Members {
		if g.Members[i].Ref == "" && g.Members[i].Value != "" {
			g.Members[i].Ref = s.resourceLocation("Users", g.Members[i].Value)
		}
	}
	loc := s.resourceLocation("Groups", g.ID)
	g.Meta = SCIMMeta{
		ResourceType: "Group",
		Created:      nowStr,
		LastModified: nowStr,
		Location:     loc,
	}
	g.Meta.Version = computeSCIMWeakETag("Group", 1, g)
	s.groups[g.ID] = &scimGroupRecord{group: g, revision: 1}
	s.groupOrder = append(s.groupOrder, g.ID)
	cp := g
	cp.Members = slices.Clone(g.Members)
	s.mu.Unlock()

	return scimInternalOpResult{
		status:   http.StatusCreated,
		etag:     cp.Meta.Version,
		location: loc,
		id:       cp.ID,
		body:     cp,
	}
}

func (s *SCIMServer) replaceGroupInternal(id, ifMatch string, rawBody []byte) scimInternalOpResult {
	incoming, err := decodeSCIMGroupInput(rawBody)
	if err != nil {
		return scimInternalOpResult{
			status: http.StatusBadRequest,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "invalidSyntax", Detail: err.Error(), Status: "400"},
		}
	}

	s.mu.Lock()
	rec, ok := s.groups[id]
	if !ok {
		s.mu.Unlock()
		return scimInternalOpResult{
			status: http.StatusNotFound,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, Detail: ErrSCIMNotFound.Error(), Status: "404"},
		}
	}
	if !checkSCIMIfMatch(ifMatch, rec.group.Meta.Version) {
		s.mu.Unlock()
		return scimInternalOpResult{
			status: http.StatusPreconditionFailed,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, Detail: ErrSCIMPreconditionFailed.Error(), Status: "412"},
		}
	}
	for otherID, other := range s.groups {
		if otherID != id && strings.EqualFold(other.group.DisplayName, incoming.DisplayName) {
			s.mu.Unlock()
			return scimInternalOpResult{
				status: http.StatusConflict,
				body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "uniqueness", Detail: "displayName already exists", Status: "409"},
			}
		}
	}
	nowStr := s.clock().UTC().Format(time.RFC3339Nano)
	incoming.ID = id
	for i := range incoming.Members {
		if incoming.Members[i].Ref == "" && incoming.Members[i].Value != "" {
			incoming.Members[i].Ref = s.resourceLocation("Users", incoming.Members[i].Value)
		}
	}
	incoming.Meta = SCIMMeta{
		ResourceType: "Group",
		Created:      rec.group.Meta.Created,
		LastModified: nowStr,
		Location:     rec.group.Meta.Location,
	}
	rec.revision++
	incoming.Meta.Version = computeSCIMWeakETag("Group", rec.revision, incoming)
	rec.group = incoming
	cp := incoming
	cp.Members = slices.Clone(incoming.Members)
	s.mu.Unlock()

	return scimInternalOpResult{
		status:   http.StatusOK,
		etag:     cp.Meta.Version,
		location: cp.Meta.Location,
		id:       cp.ID,
		body:     cp,
	}
}

func (s *SCIMServer) patchGroupInternal(id, ifMatch string, rawBody []byte) scimInternalOpResult {
	var patchReq SCIMPatchRequest
	if err := json.Unmarshal(rawBody, &patchReq); err != nil {
		return scimInternalOpResult{
			status: http.StatusBadRequest,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "invalidSyntax", Detail: err.Error(), Status: "400"},
		}
	}

	s.mu.Lock()
	rec, ok := s.groups[id]
	if !ok {
		s.mu.Unlock()
		return scimInternalOpResult{
			status: http.StatusNotFound,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, Detail: ErrSCIMNotFound.Error(), Status: "404"},
		}
	}
	if !checkSCIMIfMatch(ifMatch, rec.group.Meta.Version) {
		s.mu.Unlock()
		return scimInternalOpResult{
			status: http.StatusPreconditionFailed,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, Detail: ErrSCIMPreconditionFailed.Error(), Status: "412"},
		}
	}

	origMap, _ := scimStructToMap(rec.group)
	mutatedMap, err := ApplySCIMPatchOp(origMap, patchReq)
	if err != nil {
		s.mu.Unlock()
		return scimInternalOpResult{
			status: http.StatusBadRequest,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "invalidValue", Detail: err.Error(), Status: "400"},
		}
	}
	mutatedBytes, _ := json.Marshal(mutatedMap)
	updated, err := decodeSCIMGroupInput(mutatedBytes)
	if err != nil {
		s.mu.Unlock()
		return scimInternalOpResult{
			status: http.StatusBadRequest,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "invalidValue", Detail: err.Error(), Status: "400"},
		}
	}
	for otherID, other := range s.groups {
		if otherID != id && strings.EqualFold(other.group.DisplayName, updated.DisplayName) {
			s.mu.Unlock()
			return scimInternalOpResult{
				status: http.StatusConflict,
				body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "uniqueness", Detail: "displayName already exists", Status: "409"},
			}
		}
	}
	nowStr := s.clock().UTC().Format(time.RFC3339Nano)
	updated.ID = id
	for i := range updated.Members {
		if updated.Members[i].Ref == "" && updated.Members[i].Value != "" {
			updated.Members[i].Ref = s.resourceLocation("Users", updated.Members[i].Value)
		}
	}
	updated.Meta = SCIMMeta{
		ResourceType: "Group",
		Created:      rec.group.Meta.Created,
		LastModified: nowStr,
		Location:     rec.group.Meta.Location,
	}
	rec.revision++
	updated.Meta.Version = computeSCIMWeakETag("Group", rec.revision, updated)
	rec.group = updated
	cp := updated
	cp.Members = slices.Clone(updated.Members)
	s.mu.Unlock()

	return scimInternalOpResult{
		status:   http.StatusOK,
		etag:     cp.Meta.Version,
		location: cp.Meta.Location,
		id:       cp.ID,
		body:     cp,
	}
}

func (s *SCIMServer) deleteGroupInternal(id, ifMatch string) scimInternalOpResult {
	s.mu.Lock()
	rec, ok := s.groups[id]
	if !ok {
		s.mu.Unlock()
		return scimInternalOpResult{
			status: http.StatusNotFound,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, Detail: ErrSCIMNotFound.Error(), Status: "404"},
		}
	}
	if !checkSCIMIfMatch(ifMatch, rec.group.Meta.Version) {
		s.mu.Unlock()
		return scimInternalOpResult{
			status: http.StatusPreconditionFailed,
			body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, Detail: ErrSCIMPreconditionFailed.Error(), Status: "412"},
		}
	}
	delete(s.groups, id)
	s.groupOrder = slices.DeleteFunc(s.groupOrder, func(x string) bool { return x == id })
	s.mu.Unlock()

	return scimInternalOpResult{status: http.StatusNoContent}
}

func (s *SCIMServer) handleGroups(w http.ResponseWriter, r *http.Request, id string) {
	if id != "" {
		if unesc, err := url.PathUnescape(id); err == nil {
			id = unesc
		}
	}
	if id == "" {
		switch r.Method {
		case http.MethodGet:
			s.mu.RLock()
			maps := make([]map[string]any, 0, len(s.groupOrder))
			objs := make([]any, 0, len(s.groupOrder))
			for _, gid := range s.groupOrder {
				if rec, ok := s.groups[gid]; ok {
					cp := rec.group
					cp.Schemas = slices.Clone(rec.group.Schemas)
					cp.Members = slices.Clone(rec.group.Members)
					m, _ := scimStructToMap(cp)
					maps = append(maps, m)
					objs = append(objs, cp)
				}
			}
			s.mu.RUnlock()

			listResp, err := scimFilterSortPaginate(maps, objs, r.URL.Query())
			if err != nil {
				writeSCIMError(w, http.StatusBadRequest, "invalidFilter", err.Error())
				return
			}
			writeSCIMJSON(w, http.StatusOK, "", "", listResp)

		case http.MethodPost:
			r.Body = http.MaxBytesReader(w, r.Body, s.maxPayloadSize)
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				writeSCIMError(w, http.StatusRequestEntityTooLarge, "tooMany", "payload too large")
				return
			}
			res := s.createGroupInternal(raw)
			writeSCIMJSON(w, res.status, res.etag, res.location, res.body)

		default:
			w.Header().Set("Allow", "GET, POST")
			writeSCIMError(w, http.StatusMethodNotAllowed, "", "unsupported method on /Groups")
		}
		return
	}

	switch r.Method {
	case http.MethodGet:
		s.mu.RLock()
		rec, ok := s.groups[id]
		var cp SCIMGroup
		if ok {
			cp = rec.group
			cp.Schemas = slices.Clone(rec.group.Schemas)
			cp.Members = slices.Clone(rec.group.Members)
		}
		s.mu.RUnlock()
		if !ok {
			writeSCIMError(w, http.StatusNotFound, "", ErrSCIMNotFound.Error())
			return
		}
		writeSCIMJSON(w, http.StatusOK, cp.Meta.Version, cp.Meta.Location, cp)

	case http.MethodPut:
		r.Body = http.MaxBytesReader(w, r.Body, s.maxPayloadSize)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			writeSCIMError(w, http.StatusRequestEntityTooLarge, "tooMany", "payload too large")
			return
		}
		res := s.replaceGroupInternal(id, r.Header.Get("If-Match"), raw)
		writeSCIMJSON(w, res.status, res.etag, res.location, res.body)

	case http.MethodPatch:
		r.Body = http.MaxBytesReader(w, r.Body, s.maxPayloadSize)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			writeSCIMError(w, http.StatusRequestEntityTooLarge, "tooMany", "payload too large")
			return
		}
		res := s.patchGroupInternal(id, r.Header.Get("If-Match"), raw)
		writeSCIMJSON(w, res.status, res.etag, res.location, res.body)

	case http.MethodDelete:
		res := s.deleteGroupInternal(id, r.Header.Get("If-Match"))
		writeSCIMJSON(w, res.status, "", "", res.body)

	default:
		w.Header().Set("Allow", "GET, PUT, PATCH, DELETE")
		writeSCIMError(w, http.StatusMethodNotAllowed, "", "unsupported method on /Groups/{id}")
	}
}

func resolveSCIMBulkReferencesInString(s string, bulkIDs map[string]string) (string, string) {
	const prefix = "bulkId:"
	idx := strings.Index(s, prefix)
	if idx < 0 {
		return s, ""
	}
	var out strings.Builder
	cur := 0
	for cur < len(s) {
		pos := strings.Index(s[cur:], prefix)
		if pos < 0 {
			out.WriteString(s[cur:])
			break
		}
		pos += cur
		out.WriteString(s[cur:pos])
		refStart := pos + len(prefix)
		refEnd := refStart
		for refEnd < len(s) {
			c := s[refEnd]
			if c == '/' || c == '"' || c == ' ' || c == ']' || c == ')' || c == '?' || c == '&' {
				break
			}
			refEnd++
		}
		refKey := s[refStart:refEnd]
		resolved, ok := bulkIDs[refKey]
		if !ok {
			return "", refKey
		}
		out.WriteString(resolved)
		cur = refEnd
	}
	return out.String(), ""
}

func resolveSCIMBulkReferencesInJSON(raw json.RawMessage, bulkIDs map[string]string) ([]byte, string, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return raw, "", nil
	}
	var root any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, "", err
	}
	var walk func(v any) (any, string)
	walk = func(v any) (any, string) {
		switch x := v.(type) {
		case string:
			res, missing := resolveSCIMBulkReferencesInString(x, bulkIDs)
			if missing != "" {
				return nil, missing
			}
			return res, ""
		case []any:
			out := make([]any, len(x))
			for i, item := range x {
				rv, missing := walk(item)
				if missing != "" {
					return nil, missing
				}
				out[i] = rv
			}
			return out, ""
		case map[string]any:
			out := make(map[string]any, len(x))
			for k, item := range x {
				rv, missing := walk(item)
				if missing != "" {
					return nil, missing
				}
				out[k] = rv
			}
			return out, ""
		default:
			return v, ""
		}
	}
	resolved, missing := walk(root)
	if missing != "" {
		return nil, missing, nil
	}
	b, err := json.Marshal(resolved)
	return b, "", err
}

func (s *SCIMServer) handleBulk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeSCIMError(w, http.StatusMethodNotAllowed, "", "Bulk only supports POST")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.maxPayloadSize)
	rawBytes, err := io.ReadAll(r.Body)
	if err != nil {
		writeSCIMError(w, http.StatusRequestEntityTooLarge, "tooMany", ErrSCIMTooMany.Error())
		return
	}
	var bulkReq SCIMBulkRequest
	if err := json.Unmarshal(rawBytes, &bulkReq); err != nil {
		writeSCIMError(w, http.StatusBadRequest, "invalidSyntax", err.Error())
		return
	}
	hasSchema := false
	for _, sc := range bulkReq.Schemas {
		if sc == SCIMSchemaBulkRequest {
			hasSchema = true
			break
		}
	}
	if !hasSchema {
		writeSCIMError(w, http.StatusBadRequest, "invalidSyntax", "missing BulkRequest schema")
		return
	}
	if len(bulkReq.Operations) > s.maxOperations {
		writeSCIMError(w, http.StatusRequestEntityTooLarge, "tooMany", ErrSCIMTooMany.Error())
		return
	}

	bulkIDMap := make(map[string]string, len(bulkReq.Operations))
	results := make([]SCIMBulkOperationResult, 0, len(bulkReq.Operations))
	errCount := 0

	for _, op := range bulkReq.Operations {
		method := strings.ToUpper(strings.TrimSpace(op.Method))
		if method == http.MethodPost && strings.TrimSpace(op.BulkID) == "" {
			res := SCIMBulkOperationResult{
				Method: method,
				Status: "400",
				Response: SCIMErrorResponse{
					Schemas:  []string{SCIMSchemaError},
					ScimType: "invalidSyntax",
					Detail:   "POST operation in BulkRequest requires bulkId",
					Status:   "400",
				},
			}
			results = append(results, res)
			errCount++
			if bulkReq.FailOnErrors > 0 && errCount >= bulkReq.FailOnErrors {
				break
			}
			continue
		}

		resolvedPath, missingPathRef := resolveSCIMBulkReferencesInString(strings.TrimSpace(op.Path), bulkIDMap)
		if missingPathRef != "" {
			results = append(results, SCIMBulkOperationResult{
				Method: method,
				BulkID: op.BulkID,
				Status: "400",
				Response: SCIMErrorResponse{
					Schemas:  []string{SCIMSchemaError},
					ScimType: "invalidValue",
					Detail:   fmt.Sprintf("unresolved bulkId:%s in path", missingPathRef),
					Status:   "400",
				},
			})
			errCount++
			if bulkReq.FailOnErrors > 0 && errCount >= bulkReq.FailOnErrors {
				break
			}
			continue
		}

		resolvedData, missingDataRef, jErr := resolveSCIMBulkReferencesInJSON(op.Data, bulkIDMap)
		if jErr != nil || missingDataRef != "" {
			detail := "invalid JSON data in bulk operation"
			if missingDataRef != "" {
				detail = fmt.Sprintf("unresolved bulkId:%s in data", missingDataRef)
			}
			results = append(results, SCIMBulkOperationResult{
				Method: method,
				BulkID: op.BulkID,
				Status: "400",
				Response: SCIMErrorResponse{
					Schemas:  []string{SCIMSchemaError},
					ScimType: "invalidValue",
					Detail:   detail,
					Status:   "400",
				},
			})
			errCount++
			if bulkReq.FailOnErrors > 0 && errCount >= bulkReq.FailOnErrors {
				break
			}
			continue
		}

		rel := strings.TrimPrefix(resolvedPath, s.basePath)
		rel = "/" + strings.Trim(rel, "/")

		var execRes scimInternalOpResult
		switch {
		case rel == "/Users" && method == http.MethodPost:
			execRes = s.createUserInternal(r.Context(), resolvedData)
		case strings.HasPrefix(rel, "/Users/"):
			uid := strings.Trim(strings.TrimPrefix(rel, "/Users/"), "/")
			switch method {
			case http.MethodPut:
				execRes = s.replaceUserInternal(r.Context(), uid, op.Version, resolvedData)
			case http.MethodPatch:
				execRes = s.patchUserInternal(r.Context(), uid, op.Version, resolvedData)
			case http.MethodDelete:
				execRes = s.deleteUserInternal(r.Context(), uid, op.Version)
			default:
				execRes = scimInternalOpResult{
					status: http.StatusBadRequest,
					body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "invalidSyntax", Detail: "unsupported bulk method on /Users/{id}", Status: "400"},
				}
			}
		case rel == "/Groups" && method == http.MethodPost:
			execRes = s.createGroupInternal(resolvedData)
		case strings.HasPrefix(rel, "/Groups/"):
			gid := strings.Trim(strings.TrimPrefix(rel, "/Groups/"), "/")
			switch method {
			case http.MethodPut:
				execRes = s.replaceGroupInternal(gid, op.Version, resolvedData)
			case http.MethodPatch:
				execRes = s.patchGroupInternal(gid, op.Version, resolvedData)
			case http.MethodDelete:
				execRes = s.deleteGroupInternal(gid, op.Version)
			default:
				execRes = scimInternalOpResult{
					status: http.StatusBadRequest,
					body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "invalidSyntax", Detail: "unsupported bulk method on /Groups/{id}", Status: "400"},
				}
			}
		default:
			execRes = scimInternalOpResult{
				status: http.StatusBadRequest,
				body:   SCIMErrorResponse{Schemas: []string{SCIMSchemaError}, ScimType: "invalidPath", Detail: "unsupported bulk path: " + resolvedPath, Status: "400"},
			}
		}

		if execRes.status >= 200 && execRes.status < 300 && op.BulkID != "" && execRes.id != "" {
			bulkIDMap[op.BulkID] = execRes.id
		}

		opOut := SCIMBulkOperationResult{
			Method:   method,
			BulkID:   op.BulkID,
			Version:  execRes.etag,
			Location: execRes.location,
			Status:   strconv.Itoa(execRes.status),
		}
		if execRes.status >= 400 {
			opOut.Response = execRes.body
			errCount++
		}
		results = append(results, opOut)
		if bulkReq.FailOnErrors > 0 && errCount >= bulkReq.FailOnErrors {
			break
		}
	}

	writeSCIMJSON(w, http.StatusOK, "", "", SCIMBulkResponse{
		Schemas:    []string{SCIMSchemaBulkResponse},
		Operations: results,
	})
}
