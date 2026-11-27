package auth

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// RFC 9396 & RFC 9101 safety bounds.
const (
	// MaxAuthorizationDetailsBytes bounds serialized RFC 9396 authorization_details JSON payloads (16 KiB).
	MaxAuthorizationDetailsBytes = 16 << 10

	// MaxAuthorizationDetailsItems bounds the number of AuthorizationDetail objects per request/token.
	MaxAuthorizationDetailsItems = 32

	maxRARObjectDepth  = 8
	maxRARKeyBytes     = 128
	maxRARArrayItems   = 128
	maxJARBytes        = 32 << 10
	maxJARLifetimeSec  = 3600
	maxJARIssuedAgeSec = 900
)

var reservedRARFieldNames = []string{
	"type",
	"locations",
	"actions",
	"datatypes",
	"identifier",
	"privileges",
}

var forbiddenRARPrototypeKeys = []string{
	"__proto__",
	"constructor",
	"prototype",
}

// ============================================================================
// RFC 9396: OAuth 2.0 Rich Authorization Requests (RAR — authorization_details)
// ============================================================================

// AuthorizationDetail represents a single RFC 9396 Rich Authorization Request object.
// Standard common data fields (type, locations, actions, datatypes, identifier, privileges)
// are strongly typed, while arbitrary domain-specific top-level JSON members (such as ISO 20022
// instructedAmount, creditorName, currencyPair, or maxSellMinor) round-trip losslessly via Fields.
type AuthorizationDetail struct {
	Type       string         `json:"type"`
	Locations  []string       `json:"locations,omitempty"`
	Actions    []string       `json:"actions,omitempty"`
	DataTypes  []string       `json:"datatypes,omitempty"`
	Identifier string         `json:"identifier,omitempty"`
	Privileges []string       `json:"privileges,omitempty"`
	Fields     map[string]any `json:"-"`
}

// Clone returns a deep copy of AuthorizationDetail, including nested maps and slices in Fields.
func (d AuthorizationDetail) Clone() AuthorizationDetail {
	cp := AuthorizationDetail{
		Type:       d.Type,
		Locations:  slices.Clone(d.Locations),
		Actions:    slices.Clone(d.Actions),
		DataTypes:  slices.Clone(d.DataTypes),
		Identifier: d.Identifier,
		Privileges: slices.Clone(d.Privileges),
	}
	if len(d.Fields) > 0 {
		cp.Fields = cloneRARMap(d.Fields)
	}
	return cp
}

func cloneAuthorizationDetails(in []AuthorizationDetail) []AuthorizationDetail {
	if len(in) == 0 {
		return nil
	}
	out := make([]AuthorizationDetail, len(in))
	for i := range in {
		out[i] = in[i].Clone()
	}
	return out
}

func cloneRARMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneRARValue(v)
	}
	return out
}

func cloneRARValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return cloneRARMap(x)
	case []any:
		cp := make([]any, len(x))
		for i := range x {
			cp[i] = cloneRARValue(x[i])
		}
		return cp
	case []string:
		return slices.Clone(x)
	default:
		return v
	}
}

// MarshalJSON serializes AuthorizationDetail as a flat JSON object merging standard RFC 9396
// common fields alongside custom top-level domain members in Fields.
func (d AuthorizationDetail) MarshalJSON() ([]byte, error) {
	if err := ValidateAuthorizationDetail(d); err != nil {
		return nil, err
	}
	out := make(map[string]any, len(d.Fields)+6)
	for k, v := range d.Fields {
		if slices.Contains(reservedRARFieldNames, k) {
			continue
		}
		out[k] = v
	}
	out["type"] = d.Type
	if len(d.Locations) > 0 {
		out["locations"] = d.Locations
	}
	if len(d.Actions) > 0 {
		out["actions"] = d.Actions
	}
	if len(d.DataTypes) > 0 {
		out["datatypes"] = d.DataTypes
	}
	if d.Identifier != "" {
		out["identifier"] = d.Identifier
	}
	if len(d.Privileges) > 0 {
		out["privileges"] = d.Privileges
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidAuthorizationDetails, err)
	}
	if len(encoded) > MaxAuthorizationDetailsBytes {
		return nil, ErrInvalidAuthorizationDetails
	}
	return encoded, nil
}

// UnmarshalJSON parses a JSON object into AuthorizationDetail, enforcing size/depth caps,
// duplicate-key and prototype/control-key rejection, and lossless custom member preservation.
func (d *AuthorizationDetail) UnmarshalJSON(data []byte) error {
	if d == nil || len(data) == 0 || len(data) > MaxAuthorizationDetailsBytes {
		return ErrInvalidAuthorizationDetails
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	obj, err := decodeStrictRARObject(dec, 1)
	if err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return ErrInvalidAuthorizationDetails
	}
	var parsed AuthorizationDetail
	if err := populateAuthorizationDetailFromMap(obj, &parsed); err != nil {
		return err
	}
	if err := ValidateAuthorizationDetail(parsed); err != nil {
		return err
	}
	*d = parsed
	return nil
}

// ParseAuthorizationDetailsJSON parses and validates an RFC 9396 authorization_details JSON array string,
// enforcing <= 16 KiB byte size, 1..32 array items, non-empty type, and prototype/control key rejection.
func ParseAuthorizationDetailsJSON(raw string) ([]AuthorizationDetail, error) {
	if len(raw) == 0 || len(raw) > MaxAuthorizationDetailsBytes || strings.TrimSpace(raw) == "" {
		return nil, ErrInvalidAuthorizationDetails
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()

	tok, err := dec.Token()
	if err != nil {
		return nil, ErrInvalidAuthorizationDetails
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '[' {
		return nil, ErrInvalidAuthorizationDetails
	}

	var details []AuthorizationDetail
	for dec.More() {
		if len(details) >= MaxAuthorizationDetailsItems {
			return nil, ErrInvalidAuthorizationDetails
		}
		obj, err := decodeStrictRARObject(dec, 1)
		if err != nil {
			return nil, err
		}
		var d AuthorizationDetail
		if err := populateAuthorizationDetailFromMap(obj, &d); err != nil {
			return nil, err
		}
		if err := ValidateAuthorizationDetail(d); err != nil {
			return nil, err
		}
		details = append(details, d)
	}

	endTok, err := dec.Token()
	if err != nil {
		return nil, ErrInvalidAuthorizationDetails
	}
	if endDelim, ok := endTok.(json.Delim); !ok || endDelim != ']' {
		return nil, ErrInvalidAuthorizationDetails
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, ErrInvalidAuthorizationDetails
	}
	if len(details) == 0 {
		return nil, ErrInvalidAuthorizationDetails
	}
	return details, nil
}

// ValidateAuthorizationDetail validates the structural invariants of a single AuthorizationDetail.
func ValidateAuthorizationDetail(d AuthorizationDetail) error {
	if err := validateRARCleanIdentifier(d.Type, 256, true); err != nil {
		return err
	}
	if d.Identifier != "" {
		if err := validateRARCleanString(d.Identifier, 512, false); err != nil {
			return err
		}
	}
	for _, list := range [][]string{d.Locations, d.Actions, d.DataTypes, d.Privileges} {
		if len(list) > maxRARArrayItems {
			return ErrInvalidAuthorizationDetails
		}
		for _, item := range list {
			if err := validateRARCleanIdentifier(item, 512, true); err != nil {
				return err
			}
		}
	}
	if len(d.Fields) > 0 {
		if err := validateRARMap(d.Fields, 1); err != nil {
			return err
		}
	}
	return nil
}

func validateRARCleanIdentifier(s string, maxLen int, requireTrimmed bool) error {
	if s == "" || len(s) > maxLen || !utf8.ValidString(s) {
		return ErrInvalidAuthorizationDetails
	}
	if requireTrimmed && strings.TrimSpace(s) != s {
		return ErrInvalidAuthorizationDetails
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return ErrInvalidAuthorizationDetails
		}
	}
	return nil
}

func validateRARCleanString(s string, maxLen int, allowEmpty bool) error {
	if (!allowEmpty && s == "") || len(s) > maxLen || !utf8.ValidString(s) {
		return ErrInvalidAuthorizationDetails
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return ErrInvalidAuthorizationDetails
		}
	}
	return nil
}

func isValidRARKey(k string) bool {
	if k == "" || len(k) > maxRARKeyBytes || !utf8.ValidString(k) {
		return false
	}
	if slices.Contains(forbiddenRARPrototypeKeys, k) {
		return false
	}
	for _, r := range k {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validateRARMap(m map[string]any, depth int) error {
	if depth > maxRARObjectDepth || len(m) > maxRARArrayItems {
		return ErrInvalidAuthorizationDetails
	}
	for k, v := range m {
		if !isValidRARKey(k) {
			return ErrInvalidAuthorizationDetails
		}
		if err := validateRARAnyValue(v, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func validateRARAnyValue(v any, depth int) error {
	if depth > maxRARObjectDepth+1 {
		return ErrInvalidAuthorizationDetails
	}
	switch x := v.(type) {
	case nil, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return nil
	case float32:
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return ErrInvalidAuthorizationDetails
		}
		return nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return ErrInvalidAuthorizationDetails
		}
		return nil
	case json.Number:
		f, err := x.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return ErrInvalidAuthorizationDetails
		}
		return nil
	case string:
		if len(x) > MaxAuthorizationDetailsBytes || !utf8.ValidString(x) || strings.ContainsRune(x, '\x00') {
			return ErrInvalidAuthorizationDetails
		}
		return nil
	case []string:
		if len(x) > maxRARArrayItems {
			return ErrInvalidAuthorizationDetails
		}
		for _, item := range x {
			if err := validateRARAnyValue(item, depth+1); err != nil {
				return err
			}
		}
		return nil
	case []any:
		if len(x) > maxRARArrayItems {
			return ErrInvalidAuthorizationDetails
		}
		for _, item := range x {
			if err := validateRARAnyValue(item, depth+1); err != nil {
				return err
			}
		}
		return nil
	case map[string]any:
		return validateRARMap(x, depth)
	case map[string]string:
		if len(x) > maxRARArrayItems {
			return ErrInvalidAuthorizationDetails
		}
		for k, sv := range x {
			if !isValidRARKey(k) {
				return ErrInvalidAuthorizationDetails
			}
			if err := validateRARAnyValue(sv, depth+1); err != nil {
				return err
			}
		}
		return nil
	default:
		// Support simple user structs/maps if JSON-serializable within bounds and clean of forbidden keys.
		b, err := json.Marshal(v)
		if err != nil || len(b) > MaxAuthorizationDetailsBytes {
			return ErrInvalidAuthorizationDetails
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		_, err = decodeStrictRARValue(dec, depth)
		return err
	}
}

func decodeStrictRARObject(dec *json.Decoder, depth int) (map[string]any, error) {
	if depth > maxRARObjectDepth {
		return nil, ErrInvalidAuthorizationDetails
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, ErrInvalidAuthorizationDetails
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return nil, ErrInvalidAuthorizationDetails
	}

	out := make(map[string]any)
	for dec.More() {
		if len(out) >= maxRARArrayItems {
			return nil, ErrInvalidAuthorizationDetails
		}
		keyTok, err := dec.Token()
		if err != nil {
			return nil, ErrInvalidAuthorizationDetails
		}
		key, ok := keyTok.(string)
		if !ok || !isValidRARKey(key) {
			return nil, ErrInvalidAuthorizationDetails
		}
		// Reject duplicate JSON object keys to eliminate parser differential attacks.
		if _, exists := out[key]; exists {
			return nil, ErrInvalidAuthorizationDetails
		}
		val, err := decodeStrictRARValue(dec, depth+1)
		if err != nil {
			return nil, err
		}
		out[key] = val
	}

	endTok, err := dec.Token()
	if err != nil {
		return nil, ErrInvalidAuthorizationDetails
	}
	if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
		return nil, ErrInvalidAuthorizationDetails
	}
	return out, nil
}

func decodeStrictRARValue(dec *json.Decoder, depth int) (any, error) {
	if depth > maxRARObjectDepth+1 {
		return nil, ErrInvalidAuthorizationDetails
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, ErrInvalidAuthorizationDetails
	}
	switch v := tok.(type) {
	case json.Delim:
		switch v {
		case '{':
			out := make(map[string]any)
			for dec.More() {
				if len(out) >= maxRARArrayItems {
					return nil, ErrInvalidAuthorizationDetails
				}
				keyTok, err := dec.Token()
				if err != nil {
					return nil, ErrInvalidAuthorizationDetails
				}
				key, ok := keyTok.(string)
				if !ok || !isValidRARKey(key) {
					return nil, ErrInvalidAuthorizationDetails
				}
				if _, exists := out[key]; exists {
					return nil, ErrInvalidAuthorizationDetails
				}
				elem, err := decodeStrictRARValue(dec, depth+1)
				if err != nil {
					return nil, err
				}
				out[key] = elem
			}
			endTok, err := dec.Token()
			if err != nil {
				return nil, ErrInvalidAuthorizationDetails
			}
			if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
				return nil, ErrInvalidAuthorizationDetails
			}
			return out, nil
		case '[':
			var arr []any
			for dec.More() {
				if len(arr) >= maxRARArrayItems {
					return nil, ErrInvalidAuthorizationDetails
				}
				elem, err := decodeStrictRARValue(dec, depth+1)
				if err != nil {
					return nil, err
				}
				arr = append(arr, elem)
			}
			endTok, err := dec.Token()
			if err != nil {
				return nil, ErrInvalidAuthorizationDetails
			}
			if endDelim, ok := endTok.(json.Delim); !ok || endDelim != ']' {
				return nil, ErrInvalidAuthorizationDetails
			}
			if arr == nil {
				arr = []any{}
			}
			return arr, nil
		default:
			return nil, ErrInvalidAuthorizationDetails
		}
	case string:
		if len(v) > MaxAuthorizationDetailsBytes || !utf8.ValidString(v) || strings.ContainsRune(v, '\x00') {
			return nil, ErrInvalidAuthorizationDetails
		}
		return v, nil
	case json.Number:
		if i, err := v.Int64(); err == nil && int64(float64(i)) != i {
			return v, nil
		}
		f, err := v.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, ErrInvalidAuthorizationDetails
		}
		return f, nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, ErrInvalidAuthorizationDetails
		}
		return v, nil
	case bool, nil:
		return v, nil
	default:
		return nil, ErrInvalidAuthorizationDetails
	}
}

func populateAuthorizationDetailFromMap(obj map[string]any, dst *AuthorizationDetail) error {
	rawType, hasType := obj["type"]
	if !hasType {
		return ErrInvalidAuthorizationDetails
	}
	typeStr, ok := rawType.(string)
	if !ok {
		return ErrInvalidAuthorizationDetails
	}
	dst.Type = typeStr

	if v, exists := obj["identifier"]; exists && v != nil {
		s, ok := v.(string)
		if !ok {
			return ErrInvalidAuthorizationDetails
		}
		dst.Identifier = s
	}
	var err error
	if dst.Locations, err = extractRARStringSlice(obj, "locations"); err != nil {
		return err
	}
	if dst.Actions, err = extractRARStringSlice(obj, "actions"); err != nil {
		return err
	}
	if dst.DataTypes, err = extractRARStringSlice(obj, "datatypes"); err != nil {
		return err
	}
	if dst.Privileges, err = extractRARStringSlice(obj, "privileges"); err != nil {
		return err
	}

	for k, v := range obj {
		if slices.Contains(reservedRARFieldNames, k) {
			continue
		}
		if dst.Fields == nil {
			dst.Fields = make(map[string]any)
		}
		dst.Fields[k] = v
	}
	return nil
}

func extractRARStringSlice(obj map[string]any, key string) ([]string, error) {
	raw, exists := obj[key]
	if !exists || raw == nil {
		return nil, nil
	}
	switch arr := raw.(type) {
	case []string:
		return slices.Clone(arr), nil
	case []any:
		if len(arr) == 0 {
			return nil, nil
		}
		out := make([]string, len(arr))
		for i, elem := range arr {
			s, ok := elem.(string)
			if !ok {
				return nil, ErrInvalidAuthorizationDetails
			}
			out[i] = s
		}
		return out, nil
	default:
		return nil, ErrInvalidAuthorizationDetails
	}
}

func parseAuthorizationDetailsClaim(raw any) ([]AuthorizationDetail, error) {
	switch v := raw.(type) {
	case string:
		return ParseAuthorizationDetailsJSON(v)
	case []any:
		if len(v) == 0 || len(v) > MaxAuthorizationDetailsItems {
			return nil, ErrInvalidAuthorizationDetails
		}
		out := make([]AuthorizationDetail, 0, len(v))
		for _, item := range v {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, ErrInvalidAuthorizationDetails
			}
			var d AuthorizationDetail
			if err := populateAuthorizationDetailFromMap(cloneRARMap(m), &d); err != nil {
				return nil, err
			}
			if err := ValidateAuthorizationDetail(d); err != nil {
				return nil, err
			}
			out = append(out, d)
		}
		encoded, err := json.Marshal(out)
		if err != nil || len(encoded) > MaxAuthorizationDetailsBytes {
			return nil, ErrInvalidAuthorizationDetails
		}
		return out, nil
	default:
		return nil, ErrInvalidAuthorizationDetails
	}
}

func (s *OAuth2Server) validateAuthorizationDetailsForClient(
	details []AuthorizationDetail,
	cl OAuthClientConfig,
) ([]AuthorizationDetail, error) {
	if len(details) == 0 {
		return nil, nil
	}
	if len(details) > MaxAuthorizationDetailsItems {
		return nil, ErrInvalidAuthorizationDetails
	}
	out := make([]AuthorizationDetail, len(details))
	for i, d := range details {
		if err := ValidateAuthorizationDetail(d); err != nil {
			return nil, err
		}
		if len(s.cfg.AuthorizationDetailsTypesSupported) > 0 &&
			!slices.Contains(s.cfg.AuthorizationDetailsTypesSupported, d.Type) {
			return nil, ErrInvalidAuthorizationDetails
		}
		if len(cl.AuthorizationDetailsTypes) > 0 &&
			!slices.Contains(cl.AuthorizationDetailsTypes, d.Type) {
			return nil, ErrInvalidAuthorizationDetails
		}
		if s.cfg.AuthorizationDetailValidator != nil {
			if err := s.cfg.AuthorizationDetailValidator(d); err != nil {
				if errors.Is(err, ErrInvalidAuthorizationDetails) {
					return nil, err
				}
				return nil, fmt.Errorf("%w: %v", ErrInvalidAuthorizationDetails, err)
			}
		}
		out[i] = d.Clone()
	}
	encoded, err := json.Marshal(out)
	if err != nil || len(encoded) > MaxAuthorizationDetailsBytes {
		return nil, ErrInvalidAuthorizationDetails
	}
	return out, nil
}

// NarrowAuthorizationDetails enforces RFC 9396 §6 subset narrowing of requested authorization_details
// against the resource owner's consented authorization_details:
//   - Every requested detail must match a consented detail with identical Type, Identifier, and domain Fields,
//     while Actions, Locations, DataTypes, and Privileges must be subsets of the consented detail.
//   - If requested is empty, a deep copy of consented is returned.
func NarrowAuthorizationDetails(requested, consented []AuthorizationDetail) ([]AuthorizationDetail, error) {
	if len(requested) == 0 {
		return cloneAuthorizationDetails(consented), nil
	}
	if len(consented) == 0 || len(requested) > MaxAuthorizationDetailsItems {
		return nil, ErrInvalidAuthorizationDetails
	}
	narrowed := make([]AuthorizationDetail, 0, len(requested))
	for _, reqD := range requested {
		if err := ValidateAuthorizationDetail(reqD); err != nil {
			return nil, err
		}
		var matched AuthorizationDetail
		found := false
		for _, grantD := range consented {
			if candidate, ok := matchSubsetAuthorizationDetail(reqD, grantD); ok {
				matched = candidate
				found = true
				break
			}
		}
		if !found {
			return nil, ErrInvalidAuthorizationDetails
		}
		narrowed = append(narrowed, matched)
	}
	return narrowed, nil
}

// ValidateAndNarrowAuthorizationDetails validates requested against server/client RAR policies and narrows
// it against consented per RFC 9396 §6.
func (s *OAuth2Server) ValidateAndNarrowAuthorizationDetails(
	requested, consented []AuthorizationDetail,
	cl OAuthClientConfig,
) ([]AuthorizationDetail, error) {
	if len(requested) == 0 {
		return cloneAuthorizationDetails(consented), nil
	}
	validated, err := s.validateAuthorizationDetailsForClient(requested, cl)
	if err != nil {
		return nil, err
	}
	return NarrowAuthorizationDetails(validated, consented)
}

func matchSubsetAuthorizationDetail(reqD, grantD AuthorizationDetail) (AuthorizationDetail, bool) {
	if reqD.Type != grantD.Type {
		return AuthorizationDetail{}, false
	}
	if reqD.Identifier != grantD.Identifier {
		return AuthorizationDetail{}, false
	}
	if !isStringSliceSubset(reqD.Actions, grantD.Actions) {
		return AuthorizationDetail{}, false
	}
	if !isStringSliceSubset(reqD.Locations, grantD.Locations) {
		return AuthorizationDetail{}, false
	}
	if !isStringSliceSubset(reqD.DataTypes, grantD.DataTypes) {
		return AuthorizationDetail{}, false
	}
	if !isStringSliceSubset(reqD.Privileges, grantD.Privileges) {
		return AuthorizationDetail{}, false
	}
	if !equalCanonicalRARFields(reqD.Fields, grantD.Fields) {
		return AuthorizationDetail{}, false
	}

	out := reqD.Clone()
	// Preserve resource location confinement when the consented grant constrained Locations
	// and the narrowing request omitted Locations.
	if len(grantD.Locations) > 0 && len(out.Locations) == 0 {
		out.Locations = slices.Clone(grantD.Locations)
	}
	return out, true
}

func isStringSliceSubset(sub, super []string) bool {
	for _, item := range sub {
		if !slices.Contains(super, item) {
			return false
		}
	}
	return true
}

func equalAuthorizationDetailsSlice(a, b []AuthorizationDetail) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Type != b[i].Type ||
			a[i].Identifier != b[i].Identifier ||
			!slices.Equal(a[i].Actions, b[i].Actions) ||
			!slices.Equal(a[i].Locations, b[i].Locations) ||
			!slices.Equal(a[i].DataTypes, b[i].DataTypes) ||
			!slices.Equal(a[i].Privileges, b[i].Privileges) ||
			!equalCanonicalRARFields(a[i].Fields, b[i].Fields) {
			return false
		}
	}
	return true
}

func equalCanonicalRARFields(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || !equalCanonicalRARValue(va, vb) {
			return false
		}
	}
	return true
}

func equalCanonicalRARValue(a, b any) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if ia, okIntA := toRARInt64(a); okIntA {
		if ib, okIntB := toRARInt64(b); okIntB {
			return ia == ib
		}
	}
	if fa, okA := toRARFloat64(a); okA {
		fb, okB := toRARFloat64(b)
		return okB && fa == fb
	}
	switch xa := a.(type) {
	case string:
		xb, ok := b.(string)
		return ok && xa == xb
	case bool:
		xb, ok := b.(bool)
		return ok && xa == xb
	case map[string]any:
		if xb, ok := b.(map[string]any); ok {
			return equalCanonicalRARFields(xa, xb)
		}
	case []any:
		if xb, ok := b.([]any); ok {
			if len(xa) != len(xb) {
				return false
			}
			for i := range xa {
				if !equalCanonicalRARValue(xa[i], xb[i]) {
					return false
				}
			}
			return true
		}
	}

	// Fallback for typed Go maps/slices (e.g., map[string]string vs map[string]any).
	ba, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	decA := json.NewDecoder(bytes.NewReader(ba))
	decA.UseNumber()
	na, errA := decodeStrictRARValue(decA, 1)
	decB := json.NewDecoder(bytes.NewReader(bb))
	decB.UseNumber()
	nb, errB := decodeStrictRARValue(decB, 1)
	if errA != nil || errB != nil {
		return false
	}
	return equalCanonicalRARValue(na, nb)
}

func toRARFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int8:
		return float64(n), true
	case int16:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint8:
		return float64(n), true
	case uint16:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func toRARInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int8:
		return int64(n), true
	case int16:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case uint:
		if uint64(n) > math.MaxInt64 {
			return 0, false
		}
		return int64(n), true
	case uint8:
		return int64(n), true
	case uint16:
		return int64(n), true
	case uint32:
		return int64(n), true
	case uint64:
		if n > math.MaxInt64 {
			return 0, false
		}
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	default:
		return 0, false
	}
}

// ============================================================================
// RFC 9101: JWT-Secured Authorization Requests (JAR — request Object)
// ============================================================================

// AuthorizationRequestClaims holds the cryptographically verified claims extracted from an RFC 9101
// (or OpenID CIBA §7.1.1) signed authorization request JWT (`request`).
type AuthorizationRequestClaims struct {
	Issuer                  string                `json:"iss,omitempty"`
	Audience                []string              `json:"aud,omitempty"`
	ClientID                string                `json:"client_id,omitempty"`
	ResponseType            string                `json:"response_type,omitempty"`
	RedirectURI             string                `json:"redirect_uri,omitempty"`
	Scope                   string                `json:"scope,omitempty"`
	State                   string                `json:"state,omitempty"`
	Nonce                   string                `json:"nonce,omitempty"`
	CodeChallenge           string                `json:"code_challenge,omitempty"`
	CodeChallengeMethod     string                `json:"code_challenge_method,omitempty"`
	AuthorizationDetails    []AuthorizationDetail `json:"authorization_details,omitempty"`
	LoginHint               string                `json:"login_hint,omitempty"`
	IDTokenHint             string                `json:"id_token_hint,omitempty"`
	LoginHintToken          string                `json:"login_hint_token,omitempty"`
	BindingMessage          string                `json:"binding_message,omitempty"`
	UserCode                string                `json:"user_code,omitempty"`
	ClientNotificationToken string                `json:"client_notification_token,omitempty"`
	RequestedExpiry         int64                 `json:"requested_expiry,omitempty"`
	ACRValues               string                `json:"acr_values,omitempty"`
	MaxAge                  int64                 `json:"max_age,omitempty"`
	DPoPJKT                 string                `json:"dpop_jkt,omitempty"`
	JTI                     string                `json:"jti,omitempty"`
	IssuedAt                int64                 `json:"iat,omitempty"`
	ExpiresAt               int64                 `json:"exp,omitempty"`

	resourceAudience   string
	hasRequestedExpiry bool
	hasMaxAge          bool
}

// MaxAgeValue returns the validated `max_age` seconds claim and whether it was explicitly present in the JAR JWT.
func (c AuthorizationRequestClaims) MaxAgeValue() (int64, bool) {
	return c.MaxAge, c.hasMaxAge
}

// String redacts sensitive hints and notification tokens when formatting AuthorizationRequestClaims.
func (c AuthorizationRequestClaims) String() string {
	return fmt.Sprintf("AuthorizationRequestClaims{Issuer:%q, ClientID:%q, Scope:%q, ExpiresAt:%d}", c.Issuer, c.ClientID, c.Scope, c.ExpiresAt)
}

// GoString redacts sensitive hints and notification tokens when formatting with %#v.
func (c AuthorizationRequestClaims) GoString() string {
	return c.String()
}

// VerifyAuthorizationRequestObject verifies an RFC 9101 / FAPI 2.0 / OpenID CIBA signed `request` JWT
// (or 5-part JWE-encrypted `JWS-in-JWE` request object decrypted via `RequestObjectEncryptionKeys`)
// against the client's registered asymmetric JWKS (`ES256`, `RS256`, or `EdDSA`), enforcing `iss == client_id`,
// `aud` containing the server's `Issuer`, `exp`/`nbf`/`iat` freshness, bounded `jti` single-use replay
// protection, nested `request`/`request_uri` prohibition, and RFC 9396 `authorization_details` validation.
func (s *OAuth2Server) VerifyAuthorizationRequestObject(rawJWT string, expectedClientID string) (*AuthorizationRequestClaims, error) {
	if s.cfg.DisableRequestObject {
		return nil, ErrRequestNotSupported
	}
	trimmed := strings.TrimSpace(rawJWT)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
		return nil, ErrInvalidRequestObject
	}
	if strings.Count(trimmed, ".") == 4 {
		innerJWS, _, err := DecryptJARRequestObject(trimmed, s.cfg.RequestObjectEncryptionKeys)
		if err != nil {
			return nil, err
		}
		trimmed = innerJWS
	} else if s.cfg.RequireEncryptedRequestObject {
		return nil, ErrInvalidRequestObject
	}
	if len(trimmed) > maxJARBytes {
		return nil, ErrInvalidRequestObject
	}

	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, ErrInvalidRequestObject
	}

	hdrBytes, err := decodeStrictBase64URL(parts[0])
	if err != nil {
		return nil, ErrInvalidRequestObject
	}
	var hdr struct {
		Alg  string   `json:"alg"`
		Typ  string   `json:"typ"`
		Kid  string   `json:"kid"`
		Crit []string `json:"crit"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return nil, ErrInvalidRequestObject
	}
	if len(hdr.Crit) > 0 {
		return nil, ErrInvalidRequestObject
	}
	// FAPI 2.0 / RFC 9101 / RFC 8037: Reject "none" and symmetric HS* algorithms; require asymmetric ES256, RS256, or EdDSA.
	if hdr.Alg != "ES256" && hdr.Alg != "RS256" && hdr.Alg != "EdDSA" {
		return nil, ErrInvalidRequestObject
	}
	if !isAllowedJARTyp(hdr.Typ) {
		return nil, ErrInvalidRequestObject
	}

	payloadBytes, err := decodeStrictBase64URL(parts[1])
	if err != nil {
		return nil, ErrInvalidRequestObject
	}
	rawClaims, err := decodeStrictJARClaimsMap(payloadBytes)
	if err != nil {
		return nil, err
	}

	// RFC 9101 §4 / §10.1: Nested "request" or "request_uri" claims MUST NOT be present.
	if _, hasReq := rawClaims["request"]; hasReq {
		return nil, ErrInvalidRequestObject
	}
	if _, hasReqURI := rawClaims["request_uri"]; hasReqURI {
		return nil, ErrInvalidRequestObject
	}

	iss, okIss := rawClaims["iss"].(string)
	iss = strings.TrimSpace(iss)
	if !okIss || iss == "" {
		return nil, ErrInvalidRequestObject
	}
	if rawCID, hasCID := rawClaims["client_id"]; hasCID {
		cidStr, okCID := rawCID.(string)
		if !okCID || len(cidStr) != len(iss) || subtle.ConstantTimeCompare([]byte(cidStr), []byte(iss)) != 1 {
			return nil, ErrInvalidRequestObject
		}
	}
	if wantCID := strings.TrimSpace(expectedClientID); wantCID != "" {
		if len(iss) != len(wantCID) || subtle.ConstantTimeCompare([]byte(iss), []byte(wantCID)) != 1 {
			return nil, ErrInvalidRequestObject
		}
	}

	cl, ok := s.GetClient(iss)
	if !ok || len(cl.JWKS) == 0 {
		return nil, ErrInvalidRequestObject
	}
	if cl.RequestObjectSigningAlg != "" && hdr.Alg != cl.RequestObjectSigningAlg {
		return nil, ErrInvalidRequestObject
	}

	sigBytes, err := decodeStrictBase64URL(parts[2])
	if err != nil || len(sigBytes) == 0 {
		return nil, ErrInvalidRequestObject
	}
	signingInput := []byte(parts[0] + "." + parts[1])
	if !verifyClientJWKSSignature(cl.JWKS, hdr.Alg, hdr.Kid, signingInput, sigBytes) {
		return nil, ErrInvalidRequestObject
	}

	audList, okAud := parseJARStringOrArrayClaim(rawClaims["aud"])
	if !okAud || len(audList) == 0 {
		return nil, ErrInvalidRequestObject
	}
	audMatched := false
	for _, cand := range audList {
		if len(cand) == len(s.cfg.Issuer) && subtle.ConstantTimeCompare([]byte(cand), []byte(s.cfg.Issuer)) == 1 {
			audMatched = true
			break
		}
	}
	if !audMatched {
		return nil, ErrInvalidRequestObject
	}

	now := s.now()
	maxSkew := s.cfg.DPoPMaxClockSkew
	if maxSkew <= 0 {
		maxSkew = 60 * time.Second
	}
	skewSec := int64(maxSkew.Seconds())

	expUnix, okExp := jsonInt64(rawClaims["exp"])
	if !okExp || now.Unix() >= expUnix || expUnix-now.Unix() > maxJARLifetimeSec+skewSec {
		return nil, ErrInvalidRequestObject
	}

	if rawNbf, hasNbf := rawClaims["nbf"]; hasNbf {
		nbfUnix, okNbf := jsonInt64(rawNbf)
		if !okNbf || nbfUnix > now.Unix()+skewSec {
			return nil, ErrInvalidRequestObject
		}
	}

	var iatUnix int64
	if rawIat, hasIat := rawClaims["iat"]; hasIat {
		parsedIat, okIat := jsonInt64(rawIat)
		if !okIat || parsedIat <= 0 || parsedIat > now.Unix()+skewSec || now.Unix()-parsedIat > maxJARIssuedAgeSec || expUnix < parsedIat || expUnix-parsedIat > maxJARLifetimeSec {
			return nil, ErrInvalidRequestObject
		}
		iatUnix = parsedIat
	} else if expUnix-now.Unix() > maxJARLifetimeSec {
		return nil, ErrInvalidRequestObject
	}

	var jti string
	if rawJTI, hasJTI := rawClaims["jti"]; hasJTI {
		jtiStr, okJTI := rawJTI.(string)
		if !okJTI || strings.TrimSpace(jtiStr) == "" || len(jtiStr) > 512 {
			return nil, ErrInvalidRequestObject
		}
		jti = jtiStr
		replayExp := time.Unix(expUnix+skewSec, 0).UTC()
		if !s.jarReplayCache.CheckAndRecord(cl.ClientID+":"+jti, now, replayExp) {
			return nil, ErrInvalidRequestObject
		}
	}

	out := &AuthorizationRequestClaims{
		Issuer:    iss,
		Audience:  audList,
		ClientID:  iss,
		JTI:       jti,
		IssuedAt:  iatUnix,
		ExpiresAt: expUnix,
	}

	stringFields := []struct {
		key string
		dst *string
	}{
		{"response_type", &out.ResponseType},
		{"redirect_uri", &out.RedirectURI},
		{"scope", &out.Scope},
		{"state", &out.State},
		{"nonce", &out.Nonce},
		{"code_challenge", &out.CodeChallenge},
		{"code_challenge_method", &out.CodeChallengeMethod},
		{"login_hint", &out.LoginHint},
		{"id_token_hint", &out.IDTokenHint},
		{"login_hint_token", &out.LoginHintToken},
		{"binding_message", &out.BindingMessage},
		{"user_code", &out.UserCode},
		{"client_notification_token", &out.ClientNotificationToken},
		{"acr_values", &out.ACRValues},
		{"dpop_jkt", &out.DPoPJKT},
		{"audience", &out.resourceAudience},
	}
	for _, sf := range stringFields {
		if rawVal, exists := rawClaims[sf.key]; exists && rawVal != nil {
			sVal, ok := rawVal.(string)
			if !ok {
				return nil, ErrInvalidRequestObject
			}
			*sf.dst = sVal
		}
	}

	if rawReqExp, exists := rawClaims["requested_expiry"]; exists && rawReqExp != nil {
		reqExp, ok := jsonInt64(rawReqExp)
		if !ok {
			return nil, ErrInvalidRequestObject
		}
		out.RequestedExpiry = reqExp
		out.hasRequestedExpiry = true
	}

	if rawMaxAge, exists := rawClaims["max_age"]; exists && rawMaxAge != nil {
		maxAgeSec, ok := jsonInt64(rawMaxAge)
		if !ok || maxAgeSec < 0 {
			return nil, ErrInvalidRequestObject
		}
		out.MaxAge = maxAgeSec
		out.hasMaxAge = true
	}

	if rawAD, exists := rawClaims["authorization_details"]; exists && rawAD != nil {
		parsedAD, err := parseAuthorizationDetailsClaim(rawAD)
		if err != nil {
			return nil, err
		}
		validatedAD, err := s.validateAuthorizationDetailsForClient(parsedAD, cl)
		if err != nil {
			return nil, err
		}
		out.AuthorizationDetails = validatedAD
	}

	return out, nil
}

func isAllowedJARTyp(rawTyp string) bool {
	typ := strings.ToLower(strings.TrimSpace(rawTyp))
	typ = strings.TrimPrefix(typ, "application/")
	switch typ {
	case "", "oauth-authz-req+jwt", "jwt":
		return true
	default:
		return false
	}
}

func decodeStrictJARClaimsMap(payload []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.UseNumber()

	tok, err := dec.Token()
	if err != nil {
		return nil, ErrInvalidRequestObject
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, ErrInvalidRequestObject
	}

	out := make(map[string]any)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, ErrInvalidRequestObject
		}
		key, ok := keyTok.(string)
		if !ok || key == "" || len(key) > maxRARKeyBytes || !utf8.ValidString(key) || slices.Contains(forbiddenRARPrototypeKeys, key) {
			return nil, ErrInvalidRequestObject
		}
		if _, dup := out[key]; dup {
			return nil, ErrInvalidRequestObject
		}
		if key == "authorization_details" {
			val, err := decodeStrictRARValue(dec, 0)
			if err != nil {
				return nil, ErrInvalidAuthorizationDetails
			}
			out[key] = val
			continue
		}
		var val any
		if err := dec.Decode(&val); err != nil {
			return nil, ErrInvalidRequestObject
		}
		out[key] = val
	}

	endTok, err := dec.Token()
	if err != nil {
		return nil, ErrInvalidRequestObject
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
		return nil, ErrInvalidRequestObject
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, ErrInvalidRequestObject
	}
	return out, nil
}

func parseJARStringOrArrayClaim(raw any) ([]string, bool) {
	switch v := raw.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return nil, false
		}
		return []string{trimmed}, true
	case []any:
		if len(v) == 0 || len(v) > 32 {
			return nil, false
		}
		out := make([]string, 0, len(v))
		for _, elem := range v {
			s, ok := elem.(string)
			s = strings.TrimSpace(s)
			if !ok || s == "" {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	default:
		return nil, false
	}
}

func verifyClientJWKSSignature(jwks []map[string]any, alg, kid string, signingInput, sigBytes []byte) bool {
	if len(jwks) == 0 {
		return false
	}
	expectedKty := "EC"
	switch alg {
	case "RS256":
		expectedKty = "RSA"
	case "EdDSA":
		expectedKty = "OKP"
	}

	hasAnyKid := false
	hasMatchingKid := false
	if kid != "" {
		for _, jwk := range jwks {
			if jwkKid, _ := jwk["kid"].(string); jwkKid != "" {
				hasAnyKid = true
				if jwkKid == kid {
					hasMatchingKid = true
				}
			}
		}
		if hasAnyKid && !hasMatchingKid {
			return false
		}
	}

	for _, jwk := range jwks {
		if len(jwk) == 0 {
			continue
		}
		for _, priv := range forbiddenJWKPrivateMembers {
			if _, exists := jwk[priv]; exists {
				return false
			}
		}
		if kty, _ := jwk["kty"].(string); kty != expectedKty {
			continue
		}
		if jwkUse, _ := jwk["use"].(string); jwkUse != "" && jwkUse != "sig" {
			continue
		}
		if jwkAlg, _ := jwk["alg"].(string); jwkAlg != "" && jwkAlg != alg {
			continue
		}
		if kid != "" && hasMatchingKid {
			if jwkKid, _ := jwk["kid"].(string); jwkKid != kid {
				continue
			}
		}
		if verifyDPoPSignature(alg, jwk, signingInput, sigBytes) == nil {
			return true
		}
	}
	return false
}

func peekJWTIssuer(rawJWT string) string {
	parts := strings.Split(strings.TrimSpace(rawJWT), ".")
	if len(parts) != 3 {
		return ""
	}
	payloadBytes, err := decodeStrictBase64URL(parts[1])
	if err != nil {
		return ""
	}
	var body struct {
		Iss string `json:"iss"`
	}
	if err := json.Unmarshal(payloadBytes, &body); err != nil {
		return ""
	}
	return strings.TrimSpace(body.Iss)
}

// ============================================================================
// Resource Server Enforcement (HasAuthorizationDetail & Middleware)
// ============================================================================

type matchedAuthorizationDetailCtxKey struct{}

// WithAuthorizationDetail attaches a matched RFC 9396 AuthorizationDetail to ctx.
func WithAuthorizationDetail(ctx context.Context, detail AuthorizationDetail) context.Context {
	return context.WithValue(ctx, matchedAuthorizationDetailCtxKey{}, detail.Clone())
}

// AuthorizationDetailFromContext retrieves a matched RFC 9396 AuthorizationDetail from ctx if present.
func AuthorizationDetailFromContext(ctx context.Context) (AuthorizationDetail, bool) {
	d, ok := ctx.Value(matchedAuthorizationDetailCtxKey{}).(AuthorizationDetail)
	if !ok {
		return AuthorizationDetail{}, false
	}
	return d.Clone(), true
}

// HasAuthorizationDetail reports whether claims contains an RFC 9396 AuthorizationDetail matching
// detailType and (when requiredAction is non-empty) containing requiredAction in Actions.
func HasAuthorizationDetail(claims *AccessTokenClaims, detailType string, requiredAction string) (AuthorizationDetail, bool) {
	wantType := strings.TrimSpace(detailType)
	if claims == nil || wantType == "" {
		return AuthorizationDetail{}, false
	}
	wantAction := strings.TrimSpace(requiredAction)
	for _, d := range claims.AuthorizationDetails {
		if d.Type != wantType {
			continue
		}
		if wantAction != "" && !slices.Contains(d.Actions, wantAction) {
			continue
		}
		return d.Clone(), true
	}
	return AuthorizationDetail{}, false
}

// RequireAuthorizationDetailMiddleware returns an http.Handler middleware enforcing that the caller's
// verified OAuth 2.0 access token holds an RFC 9396 AuthorizationDetail matching detailType and requiredAction.
// If upstream middleware has not already attached AccessTokenClaims to r.Context(), s verifies the incoming
// Bearer or DPoP access token (including DPoP jkt and mTLS x5t#S256 proof-of-possession bindings) first.
func (s *OAuth2Server) RequireAuthorizationDetailMiddleware(detailType string, requiredAction string) func(http.Handler) http.Handler {
	return RequireAuthorizationDetailMiddleware(s, detailType, requiredAction)
}

// RequireAuthorizationDetailMiddleware enforces that the request's verified AccessTokenClaims contains
// an RFC 9396 AuthorizationDetail matching detailType and requiredAction, returning HTTP 403 Forbidden
// (`insufficient_scope`) when the token lacks a matching detail.
func RequireAuthorizationDetailMiddleware(srv *OAuth2Server, detailType string, requiredAction string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			claims, hasClaims := AccessTokenClaimsFromContext(ctx)

			if !hasClaims || claims == nil {
				if srv == nil {
					w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
					writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
						"error":             "invalid_token",
						"error_description": ErrUnauthenticated.Error(),
					})
					return
				}
				verifiedCtx, verifiedClaims, ok := srv.authenticateResourceRequestForRAR(w, r)
				if !ok {
					return
				}
				ctx = verifiedCtx
				claims = verifiedClaims
			}

			matched, ok := HasAuthorizationDetail(claims, detailType, requiredAction)
			if !ok {
				scheme := "Bearer"
				if authz := strings.TrimSpace(r.Header.Get("Authorization")); len(authz) >= 5 && strings.EqualFold(authz[:5], "DPoP ") {
					scheme = "DPoP"
				}
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(`%s error="insufficient_scope", error_description="token lacks required authorization_details"`, scheme))
				writeOAuthJSON(w, http.StatusForbidden, map[string]string{
					"error":             "insufficient_scope",
					"error_description": "auth: access token lacks required authorization_details",
				})
				return
			}

			ctx = WithAuthorizationDetail(ctx, matched)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func (s *OAuth2Server) authenticateResourceRequestForRAR(
	w http.ResponseWriter,
	r *http.Request,
) (context.Context, *AccessTokenClaims, bool) {
	ctx := r.Context()
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if authz == "" {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
			"error":             "invalid_token",
			"error_description": ErrUnauthenticated.Error(),
		})
		return ctx, nil, false
	}

	var rawTok string
	var isDPoP bool
	switch {
	case len(authz) >= 7 && strings.EqualFold(authz[:7], "Bearer "):
		rawTok = strings.TrimSpace(authz[7:])
	case len(authz) >= 5 && strings.EqualFold(authz[:5], "DPoP "):
		rawTok = strings.TrimSpace(authz[5:])
		isDPoP = true
	default:
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_request"`)
		writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
			"error":             "invalid_request",
			"error_description": "unsupported Authorization scheme",
		})
		return ctx, nil, false
	}
	if rawTok == "" {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
			"error":             "invalid_token",
			"error_description": ErrInvalidToken.Error(),
		})
		return ctx, nil, false
	}

	p, claims, err := s.VerifyAccessTokenPrincipal(ctx, rawTok, "", "", nil)
	if err != nil {
		if errors.Is(err, ErrStoreUnavailable) {
			writeOAuthJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error":             "temporarily_unavailable",
				"error_description": err.Error(),
			})
			return ctx, nil, false
		}
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
			"error":             "invalid_token",
			"error_description": ErrInvalidToken.Error(),
		})
		return ctx, nil, false
	}

	var isMTLSPoP bool
	if isDPoP {
		if claims.Confirmation == nil || claims.Confirmation.JKT == "" {
			w.Header().Set("WWW-Authenticate", `DPoP error="invalid_token", algs="ES256 RS256"`)
			writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
				"error":             "invalid_token",
				"error_description": ErrInvalidToken.Error(),
			})
			return ctx, nil, false
		}
		proof, dpopErr := s.VerifyRequestDPoP(r, DPoPVerifyOptions{
			ExpectedAccessToken: rawTok,
			ExpectedJKT:         claims.Confirmation.JKT,
			RequireNonce:        s.cfg.RequireDPoPNonce,
		})
		if dpopErr != nil {
			if errors.Is(dpopErr, ErrDPoPNonceRequired) {
				w.Header().Set("DPoP-Nonce", s.NextDPoPNonce())
				w.Header().Set("WWW-Authenticate", `DPoP error="use_dpop_nonce", algs="ES256 RS256"`)
				writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
					"error":             "use_dpop_nonce",
					"error_description": dpopErr.Error(),
				})
				return ctx, nil, false
			}
			w.Header().Set("WWW-Authenticate", `DPoP error="invalid_dpop_proof", algs="ES256 RS256"`)
			writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
				"error":             "invalid_dpop_proof",
				"error_description": dpopErr.Error(),
			})
			return ctx, nil, false
		}
		if s.cfg.RequireDPoPNonce {
			w.Header().Set("DPoP-Nonce", s.NextDPoPNonce())
		}
		ctx = WithDPoPProof(ctx, proof)
	} else if claims.Confirmation != nil && claims.Confirmation.JKT != "" {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token", error_description="DPoP-bound token cannot be used with Bearer scheme"`)
		writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
			"error":             "invalid_token",
			"error_description": "auth: DPoP-bound access token cannot be presented as Bearer",
		})
		return ctx, nil, false
	}

	if claims.Confirmation != nil && claims.Confirmation.X5TS256 != "" {
		cert, certErr := ExtractClientCertificate(r, s.cfg.MTLSExtractOptions)
		if certErr != nil || cert == nil {
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token", error_description="client certificate required"`)
			writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
				"error":             "invalid_token",
				"error_description": ErrMTLSRequired.Error(),
			})
			return ctx, nil, false
		}
		thumb, thumbErr := ComputeCertThumbprintSHA256(cert)
		if thumbErr != nil || len(thumb) != len(claims.Confirmation.X5TS256) ||
			subtle.ConstantTimeCompare([]byte(thumb), []byte(claims.Confirmation.X5TS256)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token", error_description="client certificate thumbprint mismatch"`)
			writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
				"error":             "invalid_token",
				"error_description": ErrCertificateThumbprintMismatch.Error(),
			})
			return ctx, nil, false
		}
		isMTLSPoP = true
		ctx = WithClientCertificate(ctx, cert)
	}

	confined, scErr := enforceStrictBearerConfinement(p, nil)
	if scErr != nil {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
			"error":             "invalid_token",
			"error_description": scErr.Error(),
		})
		return ctx, nil, false
	}
	if isDPoP {
		confined.Method = MethodDPoP
	} else if isMTLSPoP {
		confined.Method = MethodMTLS
	}
	ctx = WithPrincipal(ctx, confined)
	ctx = WithAccessTokenClaims(ctx, claims)
	return ctx, claims, true
}
