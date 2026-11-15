package auth

import (
	"bytes"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// OpenID4VP 1.0 & DCQL protocol constants.
const (
	VPResponseType              = "vp_token"
	VPResponseModeDirectPost    = "direct_post"
	VPResponseModeDirectPostJWT = "direct_post.jwt"

	VPRequestObjectTyp      = "oauth-authz-req+jwt"
	VPAuthzRequestObjectTyp = "vp-authz-req+jwt"
	VPResponseJWETyp        = "oauth-authz-resp+jwt"
	VPSelfIssuedAud         = "https://self-issued.me/v2"

	VPSessionStatusPending  = "pending"
	VPSessionStatusVerified = "verified"
	VPSessionStatusRejected = "rejected"
	VPSessionStatusExpired  = "expired"

	maxDCQLCredentials = 32
	maxDCQLClaims      = 64
	maxDCQLPathDepth   = 16
	maxDCQLSets        = 32
)

// ============================================================================
// Digital Credentials Query Language (DCQL — OpenID4VP 1.0 §6)
// ============================================================================

// DCQLCredentialMeta constrains format-specific credential metadata such as SD-JWT VC `vct_values`
// or ISO/IEC 18013-5 `mso_mdoc` `doctype_value`.
type DCQLCredentialMeta struct {
	VCTValues    []string `json:"vct_values,omitempty"`
	DoctypeValue string   `json:"doctype_value,omitempty"`
}

// Clone returns a deep copy of DCQLCredentialMeta.
func (m DCQLCredentialMeta) Clone() DCQLCredentialMeta {
	return DCQLCredentialMeta{
		VCTValues:    slices.Clone(m.VCTValues),
		DoctypeValue: m.DoctypeValue,
	}
}

// DCQLClaimQuery specifies a claim path (`string` keys, non-negative `int` array indices, or `nil`
// array wildcard) and optional allowed primitive `Values` within a DCQLCredentialQuery.
type DCQLClaimQuery struct {
	ID     string `json:"id,omitempty"`
	Path   []any  `json:"path"`
	Values []any  `json:"values,omitempty"`
}

// Clone returns a deep copy of DCQLClaimQuery.
func (c DCQLClaimQuery) Clone() DCQLClaimQuery {
	return DCQLClaimQuery{
		ID:     c.ID,
		Path:   slices.Clone(c.Path),
		Values: slices.Clone(c.Values),
	}
}

// DCQLCredentialQuery requests a single verifiable credential in a DCQLQuery.
type DCQLCredentialQuery struct {
	ID        string             `json:"id"`
	Format    string             `json:"format"`
	Meta      DCQLCredentialMeta `json:"meta,omitempty"`
	Claims    []DCQLClaimQuery   `json:"claims,omitempty"`
	ClaimSets [][]string         `json:"claim_sets,omitempty"`
}

// Clone returns a deep copy of DCQLCredentialQuery.
func (q DCQLCredentialQuery) Clone() DCQLCredentialQuery {
	cp := DCQLCredentialQuery{
		ID:     q.ID,
		Format: q.Format,
		Meta:   q.Meta.Clone(),
	}
	if len(q.Claims) > 0 {
		cp.Claims = make([]DCQLClaimQuery, len(q.Claims))
		for i := range q.Claims {
			cp.Claims[i] = q.Claims[i].Clone()
		}
	}
	if len(q.ClaimSets) > 0 {
		cp.ClaimSets = make([][]string, len(q.ClaimSets))
		for i := range q.ClaimSets {
			cp.ClaimSets[i] = slices.Clone(q.ClaimSets[i])
		}
	}
	return cp
}

// DCQLCredentialSet expresses combinational credential requirements across credential query IDs.
type DCQLCredentialSet struct {
	Options  [][]string `json:"options"`
	Required bool       `json:"required"`
}

// Clone returns a deep copy of DCQLCredentialSet.
func (s DCQLCredentialSet) Clone() DCQLCredentialSet {
	cp := DCQLCredentialSet{
		Required: s.Required,
	}
	if len(s.Options) > 0 {
		cp.Options = make([][]string, len(s.Options))
		for i := range s.Options {
			cp.Options[i] = slices.Clone(s.Options[i])
		}
	}
	return cp
}

// UnmarshalJSON decodes a DCQLCredentialSet, defaulting `required` to true when omitted per OpenID4VP 1.0 §6.2.
func (s *DCQLCredentialSet) UnmarshalJSON(data []byte) error {
	var raw struct {
		Options  [][]string `json:"options"`
		Required *bool      `json:"required"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	req := true
	if raw.Required != nil {
		req = *raw.Required
	}
	s.Options = raw.Options
	s.Required = req
	return nil
}

// DCQLQuery represents an OpenID4VP 1.0 Digital Credentials Query Language query.
type DCQLQuery struct {
	Credentials    []DCQLCredentialQuery `json:"credentials"`
	CredentialSets []DCQLCredentialSet   `json:"credential_sets,omitempty"`
}

// Clone returns a deep copy of DCQLQuery.
func (q DCQLQuery) Clone() DCQLQuery {
	cp := DCQLQuery{}
	if len(q.Credentials) > 0 {
		cp.Credentials = make([]DCQLCredentialQuery, len(q.Credentials))
		for i := range q.Credentials {
			cp.Credentials[i] = q.Credentials[i].Clone()
		}
	}
	if len(q.CredentialSets) > 0 {
		cp.CredentialSets = make([]DCQLCredentialSet, len(q.CredentialSets))
		for i := range q.CredentialSets {
			cp.CredentialSets[i] = q.CredentialSets[i].Clone()
		}
	}
	return cp
}

// Validate validates the DCQLQuery schema, supported credential formats (`dc+sd-jwt`, `vc+sd-jwt`, `mso_mdoc`),
// metadata (`vct_values`, `doctype_value`), claim paths, `claim_sets`, and `credential_sets`.
func (q DCQLQuery) Validate() error {
	return ValidateDCQLQuery(q)
}

// DCQLCredential represents a verified (or candidate) credential evaluated against a DCQLQuery.
type DCQLCredential struct {
	ID      string         `json:"id,omitempty"`
	Format  string         `json:"format"`
	VCT     string         `json:"vct,omitempty"`
	Doctype string         `json:"doctype,omitempty"`
	Claims  map[string]any `json:"claims"`
}

// Clone returns a deep copy of DCQLCredential.
func (c DCQLCredential) Clone() DCQLCredential {
	return DCQLCredential{
		ID:      c.ID,
		Format:  c.Format,
		VCT:     c.VCT,
		Doctype: c.Doctype,
		Claims:  cloneRARMap(c.Claims),
	}
}

// DCQLEvaluationResult contains the matched credentials, extracted claims, and satisfied credential sets
// produced by EvaluateDCQLQuery.
type DCQLEvaluationResult struct {
	Satisfied           bool                      `json:"satisfied"`
	MatchedCredentials  map[string]DCQLCredential `json:"matched_credentials"`
	DisclosedClaimsByID map[string]map[string]any `json:"disclosed_claims_by_id"`
	SatisfiedSets       [][]string                `json:"satisfied_sets,omitempty"`
}

func isValidDCQLIdentifier(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func normalizeDCQLSDJWTFormat(raw string) (string, bool) {
	f := strings.ToLower(strings.TrimSpace(raw))
	f = strings.TrimPrefix(f, "application/")
	if f == SDJWTTypDC || f == SDJWTTypVC {
		return f, true
	}
	return "", false
}

func normalizeDCQLCredentialFormat(raw string) (norm string, isMDOC bool, ok bool) {
	if sdFmt, isSD := normalizeDCQLSDJWTFormat(raw); isSD {
		return sdFmt, false, true
	}
	f := strings.TrimSpace(raw)
	if f == CredentialFormatMSOMDoc {
		return CredentialFormatMSOMDoc, true, true
	}
	return "", false, false
}

type dcqlPathSegKind uint8

const (
	dcqlSegKey dcqlPathSegKind = iota + 1
	dcqlSegIndex
	dcqlSegWildcard
)

type normalizedDCQLPathSeg struct {
	kind  dcqlPathSegKind
	key   string
	index int
}

func normalizeDCQLPath(rawPath []any) ([]normalizedDCQLPathSeg, error) {
	if len(rawPath) == 0 || len(rawPath) > maxDCQLPathDepth {
		return nil, ErrInvalidDCQLQuery
	}
	out := make([]normalizedDCQLPathSeg, 0, len(rawPath))
	for _, seg := range rawPath {
		switch v := seg.(type) {
		case nil:
			out = append(out, normalizedDCQLPathSeg{kind: dcqlSegWildcard})
		case string:
			if v == "" || len(v) > 256 || slices.Contains(forbiddenRARPrototypeKeys, v) {
				return nil, ErrInvalidDCQLQuery
			}
			out = append(out, normalizedDCQLPathSeg{kind: dcqlSegKey, key: v})
		case int:
			if v < 0 || v > 1_000_000 {
				return nil, ErrInvalidDCQLQuery
			}
			out = append(out, normalizedDCQLPathSeg{kind: dcqlSegIndex, index: v})
		case int64:
			if v < 0 || v > 1_000_000 {
				return nil, ErrInvalidDCQLQuery
			}
			out = append(out, normalizedDCQLPathSeg{kind: dcqlSegIndex, index: int(v)})
		case uint:
			if v > 1_000_000 {
				return nil, ErrInvalidDCQLQuery
			}
			out = append(out, normalizedDCQLPathSeg{kind: dcqlSegIndex, index: int(v)})
		case uint64:
			if v > 1_000_000 {
				return nil, ErrInvalidDCQLQuery
			}
			out = append(out, normalizedDCQLPathSeg{kind: dcqlSegIndex, index: int(v)})
		case float64:
			if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v || v < 0 || v > 1_000_000 {
				return nil, ErrInvalidDCQLQuery
			}
			out = append(out, normalizedDCQLPathSeg{kind: dcqlSegIndex, index: int(v)})
		case json.Number:
			idx, err := v.Int64()
			if err != nil || idx < 0 || idx > 1_000_000 {
				return nil, ErrInvalidDCQLQuery
			}
			out = append(out, normalizedDCQLPathSeg{kind: dcqlSegIndex, index: int(idx)})
		default:
			return nil, ErrInvalidDCQLQuery
		}
	}
	return out, nil
}

func isValidDCQLAllowedValue(v any) bool {
	switch x := v.(type) {
	case string, bool, int, int64, uint, uint64:
		return true
	case float64:
		return !math.IsNaN(x) && !math.IsInf(x, 0)
	case json.Number:
		_, err := x.Float64()
		return err == nil
	default:
		return false
	}
}

// ValidateDCQLQuery validates a DCQLQuery schema, checking credential IDs, formats (`dc+sd-jwt`, `vc+sd-jwt`, `mso_mdoc`),
// claim paths, allowed values, `claim_sets`, and `credential_sets`.
func ValidateDCQLQuery(query DCQLQuery) error {
	if len(query.Credentials) == 0 || len(query.Credentials) > maxDCQLCredentials {
		return ErrInvalidDCQLQuery
	}
	if len(query.CredentialSets) > maxDCQLSets {
		return ErrInvalidDCQLQuery
	}

	credIDs := make(map[string]bool, len(query.Credentials))
	for _, cq := range query.Credentials {
		if !isValidDCQLIdentifier(cq.ID) || credIDs[cq.ID] {
			return ErrInvalidDCQLQuery
		}
		_, isMDOC, ok := normalizeDCQLCredentialFormat(cq.Format)
		if !ok {
			return ErrInvalidDCQLQuery
		}
		if isMDOC {
			if len(cq.Meta.VCTValues) > 0 {
				return ErrInvalidDCQLQuery
			}
			if cq.Meta.DoctypeValue != "" && strings.TrimSpace(cq.Meta.DoctypeValue) == "" {
				return ErrInvalidDCQLQuery
			}
		} else {
			if cq.Meta.DoctypeValue != "" {
				return ErrInvalidDCQLQuery
			}
			for _, vct := range cq.Meta.VCTValues {
				if strings.TrimSpace(vct) == "" {
					return ErrInvalidDCQLQuery
				}
			}
		}
		if len(cq.Claims) > maxDCQLClaims {
			return ErrInvalidDCQLQuery
		}
		claimIDs := make(map[string]bool, len(cq.Claims))
		for _, cl := range cq.Claims {
			if cl.ID != "" {
				if !isValidDCQLIdentifier(cl.ID) || claimIDs[cl.ID] {
					return ErrInvalidDCQLQuery
				}
				claimIDs[cl.ID] = true
			} else if len(cq.ClaimSets) > 0 {
				return ErrInvalidDCQLQuery
			}
			if _, err := normalizeDCQLPath(cl.Path); err != nil {
				return err
			}
			for _, av := range cl.Values {
				if !isValidDCQLAllowedValue(av) {
					return ErrInvalidDCQLQuery
				}
			}
		}
		if len(cq.ClaimSets) > maxDCQLSets {
			return ErrInvalidDCQLQuery
		}
		for _, csOpt := range cq.ClaimSets {
			if len(csOpt) == 0 {
				return ErrInvalidDCQLQuery
			}
			for _, cid := range csOpt {
				if !claimIDs[cid] {
					return ErrInvalidDCQLQuery
				}
			}
		}
		credIDs[cq.ID] = true
	}

	for _, cs := range query.CredentialSets {
		if len(cs.Options) == 0 || len(cs.Options) > maxDCQLSets {
			return ErrInvalidDCQLQuery
		}
		for _, opt := range cs.Options {
			if len(opt) == 0 || len(opt) > maxDCQLCredentials {
				return ErrInvalidDCQLQuery
			}
			for _, id := range opt {
				if !credIDs[id] {
					return ErrInvalidDCQLQuery
				}
			}
		}
	}
	return nil
}

// EvaluateDCQLQuery evaluates presented credentials (keyed by DCQL credential query ID) against query.
func EvaluateDCQLQuery(query DCQLQuery, presented map[string]DCQLCredential) (*DCQLEvaluationResult, error) {
	if err := ValidateDCQLQuery(query); err != nil {
		return nil, err
	}

	matchedCreds := make(map[string]DCQLCredential, len(query.Credentials))
	disclosedByID := make(map[string]map[string]any, len(query.Credentials))

	for _, cq := range query.Credentials {
		cred, exists := presented[cq.ID]
		if !exists {
			continue
		}
		extracted, ok := evaluateSingleCredentialQuery(cq, cred)
		if ok {
			cp := cred.Clone()
			if cp.ID == "" {
				cp.ID = cq.ID
			}
			matchedCreds[cq.ID] = cp
			disclosedByID[cq.ID] = extracted
		}
	}

	var satisfiedSets [][]string
	if len(query.CredentialSets) == 0 {
		// Per OpenID4VP 1.0 §6.1: when credential_sets is omitted, ALL credential queries are required.
		allIDs := make([]string, 0, len(query.Credentials))
		for _, cq := range query.Credentials {
			if _, ok := matchedCreds[cq.ID]; !ok {
				return nil, fmt.Errorf("%w: credential query %q not satisfied", ErrDCQLNotSatisfied, cq.ID)
			}
			allIDs = append(allIDs, cq.ID)
		}
		satisfiedSets = append(satisfiedSets, allIDs)
	} else {
		for idx, cs := range query.CredentialSets {
			var matchedOption []string
			for _, opt := range cs.Options {
				allMatched := true
				for _, cid := range opt {
					if _, ok := matchedCreds[cid]; !ok {
						allMatched = false
						break
					}
				}
				if allMatched {
					matchedOption = slices.Clone(opt)
					break
				}
			}
			if matchedOption != nil {
				satisfiedSets = append(satisfiedSets, matchedOption)
			} else if cs.Required {
				return nil, fmt.Errorf("%w: required credential_set[%d] not satisfied", ErrDCQLNotSatisfied, idx)
			}
		}
	}

	return &DCQLEvaluationResult{
		Satisfied:           true,
		MatchedCredentials:  matchedCreds,
		DisclosedClaimsByID: disclosedByID,
		SatisfiedSets:       satisfiedSets,
	}, nil
}

// EvaluateDCQLPresentation aliases EvaluateDCQLQuery for OpenID4VP presentation evaluation callers.
func EvaluateDCQLPresentation(query DCQLQuery, presented map[string]DCQLCredential) (*DCQLEvaluationResult, error) {
	return EvaluateDCQLQuery(query, presented)
}

// MatchDCQLCredentials selects matching credentials from an unordered wallet candidate list for each
// DCQLCredentialQuery in query, then verifies combinational satisfaction via EvaluateDCQLQuery.
func MatchDCQLCredentials(query DCQLQuery, candidates []DCQLCredential) (map[string]DCQLCredential, error) {
	if err := ValidateDCQLQuery(query); err != nil {
		return nil, err
	}
	selected := make(map[string]DCQLCredential, len(query.Credentials))
	for _, cq := range query.Credentials {
		for _, cand := range candidates {
			if _, ok := evaluateSingleCredentialQuery(cq, cand); ok {
				cp := cand.Clone()
				cp.ID = cq.ID
				selected[cq.ID] = cp
				break
			}
		}
	}
	res, err := EvaluateDCQLQuery(query, selected)
	if err != nil {
		return nil, err
	}
	return res.MatchedCredentials, nil
}

func evaluateSingleCredentialQuery(cq DCQLCredentialQuery, cred DCQLCredential) (map[string]any, bool) {
	wantFmt, wantMDOC, ok1 := normalizeDCQLCredentialFormat(cq.Format)
	gotFmt, gotMDOC, ok2 := normalizeDCQLCredentialFormat(cred.Format)
	if !ok1 || !ok2 || wantFmt != gotFmt || wantMDOC != gotMDOC {
		return nil, false
	}

	if wantMDOC {
		doctype := strings.TrimSpace(cred.Doctype)
		if doctype == "" && cred.Claims != nil {
			if rawDT, ok := cred.Claims["doctype"].(string); ok {
				doctype = strings.TrimSpace(rawDT)
			}
		}
		if wantDT := strings.TrimSpace(cq.Meta.DoctypeValue); wantDT != "" {
			if doctype == "" || doctype != wantDT {
				return nil, false
			}
		}
	} else {
		vct := strings.TrimSpace(cred.VCT)
		if vct == "" && cred.Claims != nil {
			if rawVCT, ok := cred.Claims["vct"].(string); ok {
				vct = strings.TrimSpace(rawVCT)
			}
		}
		if len(cq.Meta.VCTValues) > 0 {
			matchedVCT := false
			for _, allowedVCT := range cq.Meta.VCTValues {
				if strings.TrimSpace(allowedVCT) == vct && vct != "" {
					matchedVCT = true
					break
				}
			}
			if !matchedVCT {
				return nil, false
			}
		}
	}

	extracted := make(map[string]any)
	if len(cq.Claims) == 0 {
		if cred.Claims != nil {
			extracted = cloneRARMap(cred.Claims)
		}
		return extracted, true
	}

	if cred.Claims == nil {
		return nil, false
	}

	claimSatisfiedByID := make(map[string]bool, len(cq.Claims))
	claimExtractedByID := make(map[string]struct {
		key string
		val any
	}, len(cq.Claims))

	for i, cl := range cq.Claims {
		segs, err := normalizeDCQLPath(cl.Path)
		if err != nil {
			return nil, false
		}
		resolvedVals := resolveDCQLPathValues(cred.Claims, segs)
		if len(resolvedVals) == 0 {
			if len(cq.ClaimSets) == 0 {
				return nil, false
			}
			continue
		}

		var acceptedVals []any
		if len(cl.Values) > 0 {
			for _, rv := range resolvedVals {
				if matchesAnyDCQLValue(rv, cl.Values) {
					acceptedVals = append(acceptedVals, rv)
				}
			}
			if len(acceptedVals) == 0 {
				if len(cq.ClaimSets) == 0 {
					return nil, false
				}
				continue
			}
		} else {
			acceptedVals = resolvedVals
		}

		var outVal any
		if hasWildcardSegment(segs) {
			outVal = acceptedVals
		} else {
			outVal = acceptedVals[0]
		}
		outKey := formatDCQLClaimPathKey(cl)
		idKey := cl.ID
		if idKey == "" {
			idKey = fmt.Sprintf("#%d", i)
		}
		claimSatisfiedByID[idKey] = true
		claimExtractedByID[idKey] = struct {
			key string
			val any
		}{key: outKey, val: cloneRARValue(outVal)}
	}

	if len(cq.ClaimSets) == 0 {
		for _, entry := range claimExtractedByID {
			extracted[entry.key] = entry.val
		}
		if wantMDOC {
			mergeMDOCNamespaceClaims(extracted, cq.Claims, claimSatisfiedByID, claimExtractedByID)
		}
		return extracted, true
	}

	for _, csOpt := range cq.ClaimSets {
		allOK := true
		for _, cid := range csOpt {
			if !claimSatisfiedByID[cid] {
				allOK = false
				break
			}
		}
		if allOK {
			for _, cid := range csOpt {
				entry := claimExtractedByID[cid]
				extracted[entry.key] = entry.val
			}
			if wantMDOC {
				mergeMDOCNamespaceClaims(extracted, cq.Claims, claimSatisfiedByID, claimExtractedByID)
			}
			return extracted, true
		}
	}
	return nil, false
}

func mergeMDOCNamespaceClaims(
	dst map[string]any,
	claims []DCQLClaimQuery,
	satisfied map[string]bool,
	extractedByID map[string]struct {
		key string
		val any
	},
) {
	for i, cl := range claims {
		if len(cl.Path) != 2 {
			continue
		}
		ns, ok1 := cl.Path[0].(string)
		elemID, ok2 := cl.Path[1].(string)
		if !ok1 || !ok2 || ns == "" || elemID == "" {
			continue
		}
		idKey := cl.ID
		if idKey == "" {
			idKey = fmt.Sprintf("#%d", i)
		}
		if !satisfied[idKey] {
			continue
		}
		nsMap, ok := dst[ns].(map[string]any)
		if !ok {
			nsMap = make(map[string]any)
			dst[ns] = nsMap
		}
		nsMap[elemID] = cloneRARValue(extractedByID[idKey].val)
	}
}

func hasWildcardSegment(segs []normalizedDCQLPathSeg) bool {
	for _, s := range segs {
		if s.kind == dcqlSegWildcard {
			return true
		}
	}
	return false
}

func formatDCQLClaimPathKey(cl DCQLClaimQuery) string {
	if cl.ID != "" {
		return cl.ID
	}
	if len(cl.Path) == 1 {
		if s, ok := cl.Path[0].(string); ok && s != "" {
			return s
		}
	}
	parts := make([]string, 0, len(cl.Path))
	for _, seg := range cl.Path {
		if seg == nil {
			parts = append(parts, "*")
		} else {
			parts = append(parts, fmt.Sprintf("%v", seg))
		}
	}
	return strings.Join(parts, ".")
}

func resolveDCQLPathValues(current any, segs []normalizedDCQLPathSeg) []any {
	if len(segs) == 0 {
		if current == nil {
			return nil
		}
		return []any{current}
	}
	head := segs[0]
	tail := segs[1:]

	switch head.kind {
	case dcqlSegKey:
		obj, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		next, exists := obj[head.key]
		if !exists || next == nil {
			return nil
		}
		return resolveDCQLPathValues(next, tail)

	case dcqlSegIndex:
		arr, ok := current.([]any)
		if !ok || head.index < 0 || head.index >= len(arr) {
			return nil
		}
		next := arr[head.index]
		if next == nil {
			return nil
		}
		return resolveDCQLPathValues(next, tail)

	case dcqlSegWildcard:
		arr, ok := current.([]any)
		if !ok || len(arr) == 0 {
			return nil
		}
		var out []any
		for _, elem := range arr {
			if elem == nil {
				continue
			}
			out = append(out, resolveDCQLPathValues(elem, tail)...)
		}
		return out

	default:
		return nil
	}
}

func matchesAnyDCQLValue(candidate any, allowed []any) bool {
	for _, want := range allowed {
		if dcqlPrimitiveEqual(candidate, want) {
			return true
		}
	}
	return false
}

func dcqlPrimitiveEqual(a, b any) bool {
	if as, okA := a.(string); okA {
		bs, okB := b.(string)
		return okB && as == bs
	}
	if ab, okA := a.(bool); okA {
		bb, okB := b.(bool)
		return okB && ab == bb
	}
	ra, okA := toBigRat(a)
	rb, okB := toBigRat(b)
	if okA && okB {
		return ra.Cmp(rb) == 0
	}
	return false
}

func toBigRat(v any) (*big.Rat, bool) {
	switch n := v.(type) {
	case int:
		return new(big.Rat).SetInt64(int64(n)), true
	case int64:
		return new(big.Rat).SetInt64(n), true
	case uint:
		return new(big.Rat).SetUint64(uint64(n)), true
	case uint64:
		return new(big.Rat).SetUint64(n), true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, false
		}
		return new(big.Rat).SetFloat64(n), true
	case json.Number:
		r, ok := new(big.Rat).SetString(n.String())
		return r, ok
	default:
		return nil, false
	}
}

// ============================================================================
// OpenID4VP 1.0 Verifier Request, Encrypted JWE Response, & Stateful Ceremony
// ============================================================================

// VPClientMetadata carries OpenID4VP `client_metadata` such as the Verifier's public encryption JWKS
// for `response_mode: "direct_post.jwt"`.
type VPClientMetadata struct {
	JWKS                              *JWKSet        `json:"jwks,omitempty"`
	AuthorizationEncryptedResponseAlg string         `json:"authorization_encrypted_response_alg,omitempty"`
	AuthorizationEncryptedResponseEnc string         `json:"authorization_encrypted_response_enc,omitempty"`
	VPFormats                         map[string]any `json:"vp_formats,omitempty"`
}

// Clone returns a deep copy of VPClientMetadata.
func (m *VPClientMetadata) Clone() *VPClientMetadata {
	if m == nil {
		return nil
	}
	cp := &VPClientMetadata{
		AuthorizationEncryptedResponseAlg: m.AuthorizationEncryptedResponseAlg,
		AuthorizationEncryptedResponseEnc: m.AuthorizationEncryptedResponseEnc,
	}
	if m.JWKS != nil {
		keys := make([]map[string]any, len(m.JWKS.Keys))
		for i, k := range m.JWKS.Keys {
			keys[i] = maps.Clone(k)
		}
		cp.JWKS = &JWKSet{Keys: keys}
	}
	if len(m.VPFormats) > 0 {
		cp.VPFormats = cloneRARMap(m.VPFormats)
	}
	return cp
}

// VPAuthorizationRequest represents an OpenID4VP 1.0 Authorization Request (`response_type: "vp_token"`).
type VPAuthorizationRequest struct {
	RequestID      string            `json:"request_id,omitempty"`
	RequestURI     string            `json:"request_uri,omitempty"`
	RequestObject  string            `json:"request,omitempty"`
	ResponseType   string            `json:"response_type"`
	ResponseMode   string            `json:"response_mode"`
	ClientID       string            `json:"client_id"`
	ResponseURI    string            `json:"response_uri"`
	Nonce          string            `json:"nonce"`
	State          string            `json:"state,omitempty"`
	DCQLQuery      DCQLQuery         `json:"dcql_query"`
	ClientMetadata *VPClientMetadata `json:"client_metadata,omitempty"`
	IssuedAt       int64             `json:"iat,omitempty"`
	ExpiresAt      int64             `json:"exp,omitempty"`
}

// Clone returns a deep copy of VPAuthorizationRequest.
func (r *VPAuthorizationRequest) Clone() *VPAuthorizationRequest {
	if r == nil {
		return nil
	}
	cp := *r
	cp.DCQLQuery = r.DCQLQuery.Clone()
	cp.ClientMetadata = r.ClientMetadata.Clone()
	return &cp
}

// VPAuthorizationRequestOptions configures standalone CreateVPAuthorizationRequest generation.
type VPAuthorizationRequestOptions struct {
	RequestID         string
	RequestURI        string
	ClientID          string
	ResponseMode      string
	ResponseURI       string
	Nonce             string
	State             string
	DCQLQuery         DCQLQuery
	EncryptionKeys    []JWEKeyMaterial
	SignRequestObject bool
	RequestObjectTyp  string
	Signer            any
	SignerKID         string
	SignerAlg         string
	TTL               time.Duration
	Now               func() time.Time
}

// CreateVPAuthorizationRequest constructs and validates an OpenID4VP 1.0 `VPAuthorizationRequest`
// (`response_type: "vp_token"`, `response_mode: "direct_post"` or `"direct_post.jwt"`), populating
// `client_metadata.jwks` for `direct_post.jwt` and optionally signing an `oauth-authz-req+jwt` / `vp-authz-req+jwt` JWS.
func CreateVPAuthorizationRequest(opts VPAuthorizationRequestOptions) (*VPAuthorizationRequest, error) {
	clientID := strings.TrimSpace(opts.ClientID)
	if clientID == "" {
		return nil, fmt.Errorf("%w: client_id is required", ErrInvalidVPRequest)
	}
	responseURI := strings.TrimSpace(opts.ResponseURI)
	if err := validateVPResponseURI(responseURI); err != nil {
		return nil, err
	}
	if err := ValidateDCQLQuery(opts.DCQLQuery); err != nil {
		return nil, err
	}

	mode := strings.TrimSpace(opts.ResponseMode)
	if mode == "" {
		mode = VPResponseModeDirectPost
	}
	if mode != VPResponseModeDirectPost && mode != VPResponseModeDirectPostJWT {
		return nil, fmt.Errorf("%w: unsupported response_mode %q", ErrInvalidVPRequest, mode)
	}

	nonce := strings.TrimSpace(opts.Nonce)
	if nonce == "" {
		rnd, err := randomBase64URL(24)
		if err != nil {
			return nil, err
		}
		nonce = "vpn_" + rnd
	} else if len(nonce) < 8 || len(nonce) > 256 || strings.ContainsAny(nonce, " \t\r\n") {
		return nil, fmt.Errorf("%w: invalid nonce", ErrInvalidVPRequest)
	}

	state := strings.TrimSpace(opts.State)
	if state == "" {
		rnd, err := randomBase64URL(24)
		if err != nil {
			return nil, err
		}
		state = "vps_" + rnd
	} else if len(state) > 256 || strings.ContainsAny(state, " \t\r\n") {
		return nil, fmt.Errorf("%w: invalid state", ErrInvalidVPRequest)
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	now := nowFn().UTC()
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	exp := now.Add(ttl)

	var clientMeta *VPClientMetadata
	if mode == VPResponseModeDirectPostJWT {
		if len(opts.EncryptionKeys) == 0 {
			return nil, fmt.Errorf("%w: direct_post.jwt requires verifier JWE encryption keys", ErrInvalidVPRequest)
		}
		var pubJWKs []map[string]any
		var firstAlg string
		for _, km := range opts.EncryptionKeys {
			pubJWK, err := km.PublicJWK()
			if err != nil {
				continue
			}
			if firstAlg == "" {
				if a, ok := pubJWK["alg"].(string); ok && a != "" {
					firstAlg = a
				} else if km.RSAPublicKey != nil || km.RSAPrivateKey != nil {
					firstAlg = JWEAlgRSAOAEP256
				} else {
					firstAlg = JWEAlgECDHESA256KW
				}
			}
			pubJWKs = append(pubJWKs, pubJWK)
		}
		if len(pubJWKs) == 0 {
			return nil, fmt.Errorf("%w: no public encryption JWK available for direct_post.jwt", ErrInvalidVPRequest)
		}
		clientMeta = &VPClientMetadata{
			JWKS:                              &JWKSet{Keys: pubJWKs},
			AuthorizationEncryptedResponseAlg: firstAlg,
			AuthorizationEncryptedResponseEnc: JWEEncA256GCM,
			VPFormats: map[string]any{
				SDJWTTypDC: map[string]any{
					"sd-jwt_alg_values": []string{"ES256", "RS256", "EdDSA"},
					"kb-jwt_alg_values": []string{"ES256", "RS256", "EdDSA"},
				},
				CredentialFormatMSOMDoc: map[string]any{
					"alg": []string{"ES256", "EdDSA"},
				},
			},
		}
	}

	out := &VPAuthorizationRequest{
		RequestID:      strings.TrimSpace(opts.RequestID),
		RequestURI:     strings.TrimSpace(opts.RequestURI),
		ResponseType:   VPResponseType,
		ResponseMode:   mode,
		ClientID:       clientID,
		ResponseURI:    responseURI,
		Nonce:          nonce,
		State:          state,
		DCQLQuery:      opts.DCQLQuery.Clone(),
		ClientMetadata: clientMeta,
		IssuedAt:       now.Unix(),
		ExpiresAt:      exp.Unix(),
	}

	if opts.SignRequestObject || opts.Signer != nil {
		if opts.Signer == nil {
			return nil, fmt.Errorf("%w: SignRequestObject requires Signer", ErrInvalidVPRequest)
		}
		alg, err := resolveAsymmetricSigningAlg(opts.Signer, opts.SignerAlg)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidVPRequest, err)
		}
		reqTyp := strings.TrimSpace(opts.RequestObjectTyp)
		if reqTyp == "" {
			reqTyp = VPRequestObjectTyp
		}
		normTyp := strings.TrimPrefix(strings.ToLower(reqTyp), "application/")
		if normTyp != VPRequestObjectTyp && normTyp != VPAuthzRequestObjectTyp {
			return nil, fmt.Errorf("%w: unsupported VP request object typ %q", ErrInvalidVPRequest, reqTyp)
		}
		jtiRnd, err := randomBase64URL(16)
		if err != nil {
			return nil, err
		}
		hdr := map[string]any{
			"alg": alg,
			"typ": normTyp,
		}
		if kid := strings.TrimSpace(opts.SignerKID); kid != "" {
			hdr["kid"] = kid
		}
		claims := map[string]any{
			"iss":           clientID,
			"aud":           VPSelfIssuedAud,
			"jti":           "vpjti_" + jtiRnd,
			"iat":           out.IssuedAt,
			"exp":           out.ExpiresAt,
			"response_type": out.ResponseType,
			"response_mode": out.ResponseMode,
			"client_id":     out.ClientID,
			"response_uri":  out.ResponseURI,
			"nonce":         out.Nonce,
			"state":         out.State,
			"dcql_query":    out.DCQLQuery,
		}
		if out.ClientMetadata != nil {
			claims["client_metadata"] = out.ClientMetadata
		}
		signedJWS, err := signCompactAsymmetricJWS(hdr, claims, alg, opts.Signer)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidVPRequest, err)
		}
		out.RequestObject = signedJWS
	}

	return out, nil
}

func validateVPResponseURI(raw string) error {
	if raw == "" {
		return fmt.Errorf("%w: response_uri is required", ErrInvalidVPRequest)
	}
	if err := ValidateOAuthRedirectURI(raw); err != nil {
		return fmt.Errorf("%w: invalid response_uri", ErrInvalidVPRequest)
	}
	return nil
}

// VPAuthorizationResponsePayload represents the JSON authorization response payload carried inside
// an OpenID4VP `direct_post.jwt` Compact JWE (`response` parameter).
type VPAuthorizationResponsePayload struct {
	VPToken          any    `json:"vp_token,omitempty"`
	State            string `json:"state,omitempty"`
	Error            string `json:"error,omitempty"`
	ErrorDescription string `json:"error_description,omitempty"`
}

// EncryptVPAuthorizationResponseJWE encrypts an OpenID4VP authorization response (`vp_token` + `state`)
// into a 5-part Compact JWE (`RSA-OAEP-256`, `ECDH-ES`, or `ECDH-ES+A256KW` with `A256GCM`) for `direct_post.jwt`.
func EncryptVPAuthorizationResponseJWE(
	payload VPAuthorizationResponsePayload,
	recipientPub JWEKeyMaterial,
	alg, enc string,
) (string, error) {
	rawJSON, err := json.Marshal(payload)
	if err != nil || len(rawJSON) == 0 || len(rawJSON) > MaxCompactJWEBytes {
		return "", ErrInvalidJWE
	}

	effEnc := strings.TrimSpace(enc)
	if effEnc == "" {
		effEnc = JWEEncA256GCM
	}
	if effEnc != JWEEncA256GCM {
		return "", fmt.Errorf("%w: unsupported JWE content encryption %q", ErrInvalidJWE, effEnc)
	}

	effAlg := strings.TrimSpace(alg)
	if effAlg == "" {
		effAlg = strings.TrimSpace(recipientPub.Alg)
	}
	if effAlg == "" {
		if recipientPub.rsaPublic() != nil {
			effAlg = JWEAlgRSAOAEP256
		} else if recipientPub.ecdhPublic() != nil {
			effAlg = JWEAlgECDHESA256KW
		}
	}
	if recipientPub.Alg != "" && strings.TrimSpace(recipientPub.Alg) != effAlg {
		return "", fmt.Errorf("%w: recipient key pinned to alg %q, got %q", ErrInvalidJWE, recipientPub.Alg, effAlg)
	}

	kid := strings.TrimSpace(recipientPub.KID)
	if kid == "" && effAlg != "dir" {
		if pubJWK, err := recipientPub.PublicJWK(); err == nil {
			kid, _ = pubJWK["kid"].(string)
		}
	}

	hdr := JWEHeader{
		Alg: effAlg,
		Enc: effEnc,
		Kid: kid,
		Typ: VPResponseJWETyp,
	}

	var cek []byte
	var encryptedKey []byte

	switch effAlg {
	case JWEAlgRSAOAEP256:
		rsaPub := recipientPub.rsaPublic()
		if rsaPub == nil || rsaPub.N == nil || rsaPub.N.BitLen() < 2048 || rsaPub.E < 65537 || rsaPub.E%2 == 0 {
			return "", ErrInvalidJWE
		}
		cek = make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, cek); err != nil {
			return "", err
		}
		encryptedKey, err = rsa.EncryptOAEP(sha256.New(), rand.Reader, rsaPub, cek, nil)
		if err != nil {
			return "", ErrInvalidJWE
		}

	case JWEAlgECDHES:
		ecdhPub := recipientPub.ecdhPublic()
		if ecdhPub == nil {
			return "", ErrInvalidJWE
		}
		ephemPriv, err := ecdhPub.Curve().GenerateKey(rand.Reader)
		if err != nil {
			return "", err
		}
		epkJWK, err := ecdhPublicKeyToJWK(ephemPriv.PublicKey())
		if err != nil {
			return "", err
		}
		hdr.EPK = epkJWK
		sharedZ, err := ephemPriv.ECDH(ecdhPub)
		if err != nil || isAllZeroBytes(sharedZ) {
			return "", ErrInvalidJWE
		}
		cek, err = concatKDFSHA256(sharedZ, effEnc, nil, nil, 256)
		if err != nil {
			return "", err
		}

	case JWEAlgECDHESA256KW:
		ecdhPub := recipientPub.ecdhPublic()
		if ecdhPub == nil {
			return "", ErrInvalidJWE
		}
		ephemPriv, err := ecdhPub.Curve().GenerateKey(rand.Reader)
		if err != nil {
			return "", err
		}
		epkJWK, err := ecdhPublicKeyToJWK(ephemPriv.PublicKey())
		if err != nil {
			return "", err
		}
		hdr.EPK = epkJWK
		sharedZ, err := ephemPriv.ECDH(ecdhPub)
		if err != nil || isAllZeroBytes(sharedZ) {
			return "", ErrInvalidJWE
		}
		kek, err := concatKDFSHA256(sharedZ, JWEAlgECDHESA256KW, nil, nil, 256)
		if err != nil {
			return "", err
		}
		cek = make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, cek); err != nil {
			return "", err
		}
		encryptedKey, err = aesKeyWrapRFC3394(kek, cek)
		if err != nil {
			return "", err
		}

	case "dir":
		if len(recipientPub.AllowDirectCEK) != 32 {
			return "", ErrInvalidJWE
		}
		cek = bytes.Clone(recipientPub.AllowDirectCEK)

	default:
		return "", ErrInvalidJWE
	}

	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		return "", ErrInvalidJWE
	}
	protectedB64 := base64.RawURLEncoding.EncodeToString(hdrJSON)

	var iv [12]byte
	if _, err := io.ReadFull(rand.Reader, iv[:]); err != nil {
		return "", err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return "", ErrInvalidJWE
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", ErrInvalidJWE
	}
	sealed := gcm.Seal(nil, iv[:], rawJSON, []byte(protectedB64))
	tagOffset := len(sealed) - gcm.Overhead()

	compact := strings.Join([]string{
		protectedB64,
		base64.RawURLEncoding.EncodeToString(encryptedKey),
		base64.RawURLEncoding.EncodeToString(iv[:]),
		base64.RawURLEncoding.EncodeToString(sealed[:tagOffset]),
		base64.RawURLEncoding.EncodeToString(sealed[tagOffset:]),
	}, ".")
	if len(compact) > MaxCompactJWEBytes {
		return "", ErrInvalidJWE
	}
	return compact, nil
}

// DecryptVPAuthorizationResponseJWE validates and decrypts a 5-part Compact JWE submitted to an
// OpenID4VP `direct_post.jwt` response endpoint, returning the decoded VPAuthorizationResponsePayload.
func DecryptVPAuthorizationResponseJWE(
	compactJWE string,
	serverKeys []JWEKeyMaterial,
) (*VPAuthorizationResponsePayload, JWEHeader, error) {
	payload, hdr, _, err := decryptVPAuthorizationResponseJWEWithThumbprint(compactJWE, serverKeys)
	return payload, hdr, err
}

func decryptVPAuthorizationResponseJWEWithThumbprint(
	compactJWE string,
	serverKeys []JWEKeyMaterial,
) (*VPAuthorizationResponsePayload, JWEHeader, []byte, error) {
	var zeroHdr JWEHeader
	trimmed := strings.TrimSpace(compactJWE)
	if trimmed == "" || len(trimmed) > MaxCompactJWEBytes || strings.ContainsAny(trimmed, " \t\r\n") {
		return nil, zeroHdr, nil, ErrInvalidJWE
	}
	if len(serverKeys) == 0 {
		return nil, zeroHdr, nil, ErrInvalidJWE
	}

	parts := strings.Split(trimmed, ".")
	if len(parts) != 5 || parts[0] == "" || parts[2] == "" || parts[3] == "" || parts[4] == "" {
		return nil, zeroHdr, nil, ErrInvalidJWE
	}

	protectedBytes, err := decodeStrictBase64URL(parts[0])
	if err != nil {
		return nil, zeroHdr, nil, ErrInvalidJWE
	}
	hdr, err := parseStrictJWEHeader(protectedBytes)
	if err != nil || len(hdr.Crit) > 0 || hdr.Enc != JWEEncA256GCM {
		return nil, zeroHdr, nil, ErrInvalidJWE
	}
	if hdr.Typ != "" {
		normTyp := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(hdr.Typ)), "application/")
		if normTyp != VPResponseJWETyp && normTyp != "jwt" && normTyp != "jwe" {
			return nil, zeroHdr, nil, ErrInvalidJWE
		}
	}

	var encryptedKey []byte
	if parts[1] != "" {
		encryptedKey, err = decodeStrictBase64URL(parts[1])
		if err != nil {
			return nil, zeroHdr, nil, ErrInvalidJWE
		}
	}
	iv, err := decodeStrictBase64URL(parts[2])
	if err != nil || len(iv) != 12 {
		return nil, zeroHdr, nil, ErrInvalidJWE
	}
	ciphertext, err := decodeStrictBase64URL(parts[3])
	if err != nil || len(ciphertext) == 0 {
		return nil, zeroHdr, nil, ErrInvalidJWE
	}
	tag, err := decodeStrictBase64URL(parts[4])
	if err != nil || len(tag) != 16 {
		return nil, zeroHdr, nil, ErrInvalidJWE
	}

	var apuBytes, apvBytes []byte
	if hdr.APU != "" {
		apuBytes, err = decodeStrictBase64URL(hdr.APU)
		if err != nil {
			return nil, zeroHdr, nil, ErrInvalidJWE
		}
	}
	if hdr.APV != "" {
		apvBytes, err = decodeStrictBase64URL(hdr.APV)
		if err != nil {
			return nil, zeroHdr, nil, ErrInvalidJWE
		}
	}

	switch hdr.Alg {
	case JWEAlgRSAOAEP256:
		if len(encryptedKey) < 256 || len(encryptedKey) > 1024 || len(hdr.EPK) > 0 {
			return nil, zeroHdr, nil, ErrInvalidJWE
		}
	case JWEAlgECDHES:
		if len(encryptedKey) != 0 || len(hdr.EPK) == 0 {
			return nil, zeroHdr, nil, ErrInvalidJWE
		}
	case JWEAlgECDHESA256KW:
		if len(encryptedKey) != 40 || len(hdr.EPK) == 0 {
			return nil, zeroHdr, nil, ErrInvalidJWE
		}
	case "dir":
		if len(encryptedKey) != 0 || len(hdr.EPK) > 0 {
			return nil, zeroHdr, nil, ErrInvalidJWE
		}
	default:
		return nil, zeroHdr, nil, ErrInvalidJWE
	}

	var ephemPub *ecdh.PublicKey
	if hdr.Alg == JWEAlgECDHES || hdr.Alg == JWEAlgECDHESA256KW {
		ephemPub, err = parseECDHPublicKeyFromJWK(hdr.EPK)
		if err != nil {
			return nil, zeroHdr, nil, ErrInvalidJWE
		}
	}

	aad := []byte(parts[0])
	sealed := make([]byte, len(ciphertext)+len(tag))
	copy(sealed, ciphertext)
	copy(sealed[len(ciphertext):], tag)

	candidates := selectCandidateJWEKeys(serverKeys, hdr.Alg, hdr.Kid, ephemPub)
	for _, keyMat := range candidates {
		cek, decErr := deriveOrUnwrapJWECEK(hdr.Alg, hdr.Enc, keyMat, encryptedKey, ephemPub, apuBytes, apvBytes)
		if decErr != nil || len(cek) != 32 {
			continue
		}
		block, cErr := aes.NewCipher(cek)
		if cErr != nil {
			continue
		}
		gcm, gErr := cipher.NewGCM(block)
		if gErr != nil {
			continue
		}
		plaintext, openErr := gcm.Open(nil, iv, sealed, aad)
		if openErr != nil {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(plaintext))
		dec.UseNumber()
		obj, objErr := decodeStrictRARObject(dec, 1)
		if objErr != nil {
			return nil, zeroHdr, nil, ErrInvalidJWE
		}
		if _, eofErr := dec.Token(); eofErr != io.EOF {
			return nil, zeroHdr, nil, ErrInvalidJWE
		}
		out := &VPAuthorizationResponsePayload{
			VPToken: obj["vp_token"],
		}
		if s, ok := obj["state"].(string); ok {
			out.State = s
		}
		if e, ok := obj["error"].(string); ok {
			out.Error = e
		}
		if ed, ok := obj["error_description"].(string); ok {
			out.ErrorDescription = ed
		}
		var jwkThumbBytes []byte
		if pubJWK, jwkErr := keyMat.PublicJWK(); jwkErr == nil {
			if thumbB64, tErr := ComputeJWKThumbprintSHA256(pubJWK); tErr == nil {
				jwkThumbBytes, _ = base64.RawURLEncoding.DecodeString(thumbB64)
			}
		}
		return out, hdr, jwkThumbBytes, nil
	}

	return nil, zeroHdr, nil, ErrInvalidJWE
}

// ============================================================================
// OAuth2Server Stateful OpenID4VP 1.0 Ceremony & HTTP Endpoints
// ============================================================================

// VPCreateSessionRequest configures `POST /oauth/vp/request` or `OAuth2Server.CreateVPSession`.
type VPCreateSessionRequest struct {
	ClientID          string    `json:"client_id,omitempty"`
	ResponseMode      string    `json:"response_mode,omitempty"`
	ResponseURI       string    `json:"response_uri,omitempty"`
	Nonce             string    `json:"nonce,omitempty"`
	State             string    `json:"state,omitempty"`
	DCQLQuery         DCQLQuery `json:"dcql_query"`
	SignRequestObject bool      `json:"sign_request_object,omitempty"`
	RequestObjectTyp  string    `json:"request_object_typ,omitempty"`
}

// VPResponseSubmission carries wallet response parameters submitted to `POST /oauth/vp/response`.
type VPResponseSubmission struct {
	RequestID  string `json:"request_id,omitempty"`
	VPToken    any    `json:"vp_token,omitempty"`
	State      string `json:"state,omitempty"`
	Response   string `json:"response,omitempty"`
	IsJWE      bool   `json:"-"`
}

// VPVerificationResult stores the lifecycle status and verified credential claims of an OpenID4VP session.
type VPVerificationResult struct {
	RequestID       string                          `json:"request_id"`
	Status          string                          `json:"status"`
	ClientID        string                          `json:"client_id,omitempty"`
	State           string                          `json:"state,omitempty"`
	ResponseMode    string                          `json:"response_mode,omitempty"`
	VerifiedAt      *time.Time                      `json:"verified_at,omitempty"`
	ExpiresAt       time.Time                       `json:"expires_at"`
	Credentials     map[string]*VerifiedSDJWTResult `json:"credentials,omitempty"`
	MDOCCredentials map[string]*VerifiedMDOC        `json:"mdoc_credentials,omitempty"`
	DisclosedClaims map[string]map[string]any       `json:"disclosed_claims,omitempty"`
	SatisfiedSets   [][]string                      `json:"satisfied_sets,omitempty"`
	Error           string                          `json:"error,omitempty"`
}

// Clone returns a deep copy of VPVerificationResult.
func (r *VPVerificationResult) Clone() *VPVerificationResult {
	if r == nil {
		return nil
	}
	cp := *r
	if r.VerifiedAt != nil {
		t := *r.VerifiedAt
		cp.VerifiedAt = &t
	}
	if len(r.Credentials) > 0 {
		cp.Credentials = make(map[string]*VerifiedSDJWTResult, len(r.Credentials))
		for k, v := range r.Credentials {
			if v != nil {
				vc := *v
				vc.Claims = cloneRARMap(v.Claims)
				vc.DisclosedClaimNames = slices.Clone(v.DisclosedClaimNames)
				vc.ConfirmationJWK = maps.Clone(v.ConfirmationJWK)
				if v.Status != nil {
					st := *v.Status
					vc.Status = &st
				}
				cp.Credentials[k] = &vc
			}
		}
	}
	if len(r.MDOCCredentials) > 0 {
		cp.MDOCCredentials = make(map[string]*VerifiedMDOC, len(r.MDOCCredentials))
		for k, v := range r.MDOCCredentials {
			if v != nil {
				mc := *v
				if len(v.NameSpaces) > 0 {
					mc.NameSpaces = make(map[string]map[string]any, len(v.NameSpaces))
					for ns, elems := range v.NameSpaces {
						mc.NameSpaces[ns] = cloneRARMap(elems)
					}
				}
				if len(v.DeviceNameSpaces) > 0 {
					mc.DeviceNameSpaces = make(map[string]map[string]any, len(v.DeviceNameSpaces))
					for ns, elems := range v.DeviceNameSpaces {
						mc.DeviceNameSpaces[ns] = cloneRARMap(elems)
					}
				}
				mc.DeviceKeyJWK = maps.Clone(v.DeviceKeyJWK)
				if v.Status != nil {
					st := *v.Status
					mc.Status = &st
				}
				cp.MDOCCredentials[k] = &mc
			}
		}
	}
	if len(r.DisclosedClaims) > 0 {
		cp.DisclosedClaims = make(map[string]map[string]any, len(r.DisclosedClaims))
		for k, v := range r.DisclosedClaims {
			cp.DisclosedClaims[k] = cloneRARMap(v)
		}
	}
	if len(r.SatisfiedSets) > 0 {
		cp.SatisfiedSets = make([][]string, len(r.SatisfiedSets))
		for i := range r.SatisfiedSets {
			cp.SatisfiedSets[i] = slices.Clone(r.SatisfiedSets[i])
		}
	}
	return &cp
}

type vpSessionRecord struct {
	RequestID string
	StateHash string
	Request   *VPAuthorizationRequest
	Status    string
	Consumed  bool
	CreatedAt time.Time
	ExpiresAt time.Time
	Result    *VPVerificationResult
}

func (s *OAuth2Server) initOpenID4VP() error {
	if s.cfg.VPSessionTTL <= 0 {
		s.cfg.VPSessionTTL = 5 * time.Minute
	}
	if s.cfg.VPMaxSessions <= 0 {
		s.cfg.VPMaxSessions = 4096
	}

	if len(s.cfg.VPResponseEncryptionKeys) > 0 {
		cloned := make([]JWEKeyMaterial, len(s.cfg.VPResponseEncryptionKeys))
		for i, k := range s.cfg.VPResponseEncryptionKeys {
			cp := k.Clone()
			if strings.TrimSpace(cp.Alg) == "dir" {
				if len(cp.AllowDirectCEK) != 32 {
					return ErrInvalidJWE
				}
			} else {
				if cp.RSAPrivateKey == nil && cp.ECDHPrivateKey == nil {
					return ErrInvalidJWE
				}
				if _, err := cp.PublicJWK(); err != nil {
					return err
				}
			}
			cloned[i] = cp
		}
		s.vpEncryptionKeys = cloned
	} else if len(s.cfg.RequestObjectEncryptionKeys) > 0 {
		cloned := make([]JWEKeyMaterial, len(s.cfg.RequestObjectEncryptionKeys))
		for i, k := range s.cfg.RequestObjectEncryptionKeys {
			cloned[i] = k.Clone()
		}
		s.vpEncryptionKeys = cloned
	} else {
		ecdhPriv, err := ecdh.P256().GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		s.vpEncryptionKeys = []JWEKeyMaterial{
			{
				KID:            "vp-enc-p256-1",
				Use:            "enc",
				ECDHPrivateKey: ecdhPriv,
			},
		}
	}

	if s.cfg.VPSigningKey != nil {
		alg, err := resolveAsymmetricSigningAlg(s.cfg.VPSigningKey, s.cfg.VPSigningAlg)
		if err != nil {
			return err
		}
		pubJWK, _, err := publicJWKFromSignerOrVerifier(s.cfg.VPSigningKey, s.cfg.VPSigningKID)
		if err != nil {
			return err
		}
		kid, _ := pubJWK["kid"].(string)
		s.vpSigner = s.cfg.VPSigningKey
		s.vpSigningAlg = alg
		s.vpSigningKID = kid
	} else {
		kid, _ := s.credentialPubJWK["kid"].(string)
		s.vpSigner = s.credentialSigner
		s.vpSigningAlg = s.credentialAlg
		s.vpSigningKID = kid
	}

	return nil
}

// VPEncryptionPublicJWKs returns a copy of the public encryption JWKs advertised by OAuth2Server
// in `client_metadata.jwks` when creating OpenID4VP `direct_post.jwt` verification requests.
func (s *OAuth2Server) VPEncryptionPublicJWKs() []map[string]any {
	var out []map[string]any
	for _, k := range s.vpEncryptionKeys {
		if jwk, err := k.PublicJWK(); err == nil {
			out = append(out, jwk)
		}
	}
	return out
}

// CreateVPSession creates and stores a bounded-TTL OpenID4VP verification session with a cryptographic
// `nonce`, `state`, `request_id`, `request_uri`, and optional signed `oauth-authz-req+jwt` / `vp-authz-req+jwt` Request Object.
func (s *OAuth2Server) CreateVPSession(in VPCreateSessionRequest) (*VPAuthorizationRequest, error) {
	base := strings.TrimRight(s.cfg.Issuer, "/")
	clientID := strings.TrimSpace(in.ClientID)
	if clientID == "" {
		clientID = s.cfg.Issuer
	}
	responseURI := strings.TrimSpace(in.ResponseURI)
	if responseURI == "" {
		responseURI = base + "/oauth/vp/response"
	}

	reqIDRand, err := randomBase64URL(24)
	if err != nil {
		return nil, err
	}
	reqID := "vpreq_" + reqIDRand
	reqURI := base + "/oauth/vp/request?id=" + url.QueryEscape(reqID)

	now := s.now()
	ttl := s.cfg.VPSessionTTL
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}

	vpOpts := VPAuthorizationRequestOptions{
		RequestID:         reqID,
		RequestURI:        reqURI,
		ClientID:          clientID,
		ResponseMode:      in.ResponseMode,
		ResponseURI:       responseURI,
		Nonce:             in.Nonce,
		State:             in.State,
		DCQLQuery:         in.DCQLQuery,
		EncryptionKeys:    s.vpEncryptionKeys,
		SignRequestObject: in.SignRequestObject,
		RequestObjectTyp:  in.RequestObjectTyp,
		TTL:               ttl,
		Now:               func() time.Time { return now },
	}
	if in.SignRequestObject {
		vpOpts.Signer = s.vpSigner
		vpOpts.SignerKID = s.vpSigningKID
		vpOpts.SignerAlg = s.vpSigningAlg
	}

	vpReq, err := CreateVPAuthorizationRequest(vpOpts)
	if err != nil {
		return nil, err
	}

	stateHash := sha256Hex("openid4vp-state:" + vpReq.State)
	expAt := now.Add(ttl)

	s.mu.Lock()
	s.evictVPSessionsLocked(now)
	if _, dup := s.vpIDByStateHash[stateHash]; dup {
		s.mu.Unlock()
		return nil, ErrInvalidVPRequest
	}
	rec := &vpSessionRecord{
		RequestID: reqID,
		StateHash: stateHash,
		Request:   vpReq.Clone(),
		Status:    VPSessionStatusPending,
		Consumed:  false,
		CreatedAt: now,
		ExpiresAt: expAt,
		Result: &VPVerificationResult{
			RequestID:    reqID,
			Status:       VPSessionStatusPending,
			ClientID:     vpReq.ClientID,
			State:        vpReq.State,
			ResponseMode: vpReq.ResponseMode,
			ExpiresAt:    expAt,
		},
	}
	s.vpByID[reqID] = rec
	s.vpIDByStateHash[stateHash] = reqID
	s.vpOrder = append(s.vpOrder, reqID)
	s.mu.Unlock()

	return vpReq, nil
}

func (s *OAuth2Server) evictVPSessionsLocked(now time.Time) {
	maxSess := s.cfg.VPMaxSessions
	if maxSess <= 0 {
		maxSess = 4096
	}
	if len(s.vpByID) < maxSess {
		return
	}
	compacted := s.vpOrder[:0]
	for _, id := range s.vpOrder {
		rec, ok := s.vpByID[id]
		if !ok {
			continue
		}
		if !now.Before(rec.ExpiresAt) {
			delete(s.vpIDByStateHash, rec.StateHash)
			delete(s.vpByID, id)
			continue
		}
		compacted = append(compacted, id)
	}
	s.vpOrder = compacted

	for len(s.vpByID) >= maxSess && len(s.vpOrder) > 0 {
		oldestID := s.vpOrder[0]
		s.vpOrder = s.vpOrder[1:]
		if oldRec, ok := s.vpByID[oldestID]; ok {
			delete(s.vpIDByStateHash, oldRec.StateHash)
			delete(s.vpByID, oldestID)
		}
	}
}

// GetVPRequestObject looks up an active unconsumed OpenID4VP session by requestID.
func (s *OAuth2Server) GetVPRequestObject(requestID string) (*VPAuthorizationRequest, string, error) {
	id := strings.TrimSpace(requestID)
	if id == "" {
		return nil, "", ErrInvalidVPRequest
	}
	now := s.now()

	s.mu.RLock()
	rec, ok := s.vpByID[id]
	if !ok {
		s.mu.RUnlock()
		return nil, "", ErrInvalidVPRequest
	}
	consumed := rec.Consumed
	expired := !now.Before(rec.ExpiresAt)
	reqCopy := rec.Request.Clone()
	s.mu.RUnlock()

	if expired {
		return nil, "", ErrVPSessionExpired
	}
	if consumed {
		return nil, "", ErrVPSessionReplayed
	}
	return reqCopy, reqCopy.RequestObject, nil
}

// SubmitVPResponse verifies an OpenID4VP `direct_post` or `direct_post.jwt` response, atomically consuming
// the single-use VP session, verifying every SD-JWT + `kb+jwt` against trusted issuer keys with strict
// `aud == client_id` and `nonce == request.nonce` binding, and evaluating the session's DCQLQuery.
func (s *OAuth2Server) SubmitVPResponse(in VPResponseSubmission) (*VPVerificationResult, error) {
	now := s.now()

	var rawVPToken any
	var state string
	var jweThumbprintBytes []byte
	usedJWE := false

	if strings.TrimSpace(in.Response) != "" {
		if in.VPToken != nil {
			return nil, fmt.Errorf("%w: conflicting response JWE and plaintext vp_token", ErrInvalidVPRequest)
		}
		decPayload, _, thumbBytes, err := decryptVPAuthorizationResponseJWEWithThumbprint(in.Response, s.vpEncryptionKeys)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidVPRequest, err)
		}
		rawVPToken = decPayload.VPToken
		state = strings.TrimSpace(decPayload.State)
		jweThumbprintBytes = thumbBytes
		usedJWE = true
	} else {
		rawVPToken = in.VPToken
		state = strings.TrimSpace(in.State)
	}

	if state == "" && strings.TrimSpace(in.RequestID) == "" {
		return nil, fmt.Errorf("%w: missing state parameter", ErrInvalidVPRequest)
	}

	s.mu.Lock()
	var rec *vpSessionRecord
	if state != "" {
		stateHash := sha256Hex("openid4vp-state:" + state)
		if id, ok := s.vpIDByStateHash[stateHash]; ok {
			rec = s.vpByID[id]
		}
	} else if reqID := strings.TrimSpace(in.RequestID); reqID != "" {
		rec = s.vpByID[reqID]
	}

	if rec == nil {
		s.mu.Unlock()
		return nil, ErrInvalidVPRequest
	}
	if !now.Before(rec.ExpiresAt) {
		rec.Status = VPSessionStatusExpired
		rec.Result.Status = VPSessionStatusExpired
		s.mu.Unlock()
		return nil, ErrVPSessionExpired
	}
	if rec.Consumed {
		s.mu.Unlock()
		return nil, ErrVPSessionReplayed
	}
	if rec.Request.State != "" && subtle.ConstantTimeCompare([]byte(state), []byte(rec.Request.State)) != 1 {
		s.mu.Unlock()
		return nil, ErrInvalidVPRequest
	}
	// Atomically consume the session BEFORE unlocking so concurrent replays are impossible.
	rec.Consumed = true
	rec.Status = VPSessionStatusRejected
	rec.Result.Status = VPSessionStatusRejected
	reqSnapshot := rec.Request.Clone()
	reqID := rec.RequestID
	expAt := rec.ExpiresAt
	s.mu.Unlock()

	recordRejection := func(verifyErr error) (*VPVerificationResult, error) {
		s.mu.Lock()
		if r, ok := s.vpByID[reqID]; ok {
			r.Status = VPSessionStatusRejected
			r.Result = &VPVerificationResult{
				RequestID:    reqID,
				Status:       VPSessionStatusRejected,
				ClientID:     reqSnapshot.ClientID,
				State:        reqSnapshot.State,
				ResponseMode: reqSnapshot.ResponseMode,
				ExpiresAt:    expAt,
				Error:        verifyErr.Error(),
			}
		}
		s.mu.Unlock()
		return nil, verifyErr
	}

	if reqSnapshot.ResponseMode == VPResponseModeDirectPostJWT && !usedJWE {
		return recordRejection(fmt.Errorf("%w: session requires encrypted direct_post.jwt response", ErrInvalidVPRequest))
	}
	if reqSnapshot.ResponseMode == VPResponseModeDirectPost && usedJWE {
		return recordRejection(fmt.Errorf("%w: unexpected encrypted response for direct_post session", ErrInvalidVPRequest))
	}

	presByQueryID, err := parseVPTokenPresentations(rawVPToken, reqSnapshot.DCQLQuery)
	if err != nil {
		return recordRejection(err)
	}

	verifiedSDJWTs := make(map[string]*VerifiedSDJWTResult, len(presByQueryID))
	verifiedMDOCs := make(map[string]*VerifiedMDOC)
	dcqlCreds := make(map[string]DCQLCredential, len(presByQueryID))
	maxSkew := s.cfg.DPoPMaxClockSkew
	if maxSkew <= 0 {
		maxSkew = 60 * time.Second
	}

	queryByID := make(map[string]DCQLCredentialQuery, len(reqSnapshot.DCQLQuery.Credentials))
	for _, cq := range reqSnapshot.DCQLQuery.Credentials {
		queryByID[cq.ID] = cq
	}
	slResolver := s.StatusListResolver()

	for queryID, rawPres := range presByQueryID {
		cq, hasCQ := queryByID[queryID]
		isMDOCQuery := hasCQ && strings.TrimSpace(cq.Format) == CredentialFormatMSOMDoc
		if isMDOCQuery || (!hasCQ && !strings.Contains(rawPres, "~")) {
			mdocIssuerKeys := s.resolveVPMDOCIssuerPublicKeys()
			if len(mdocIssuerKeys) == 0 {
				return recordRejection(fmt.Errorf("%w: no trusted mdoc issuer keys configured", ErrInvalidVPToken))
			}
			vMDOC, mErr := VerifyMDOCPresentation(rawPres, MDOCVerifyOptions{
				TrustedIssuerKeys:  mdocIssuerKeys,
				ExpectedDocType:    strings.TrimSpace(cq.Meta.DoctypeValue),
				ClientID:           reqSnapshot.ClientID,
				ResponseURI:        reqSnapshot.ResponseURI,
				Nonce:              reqSnapshot.Nonce,
				JWKThumbprint:      jweThumbprintBytes,
				StatusListResolver: slResolver,
				ClockSkew:          maxSkew,
				Now:                func() time.Time { return now },
			})
			if mErr != nil {
				return recordRejection(fmt.Errorf("%w: %w", ErrInvalidVPToken, mErr))
			}
			verifiedMDOCs[queryID] = vMDOC
			claimsMap := make(map[string]any, len(vMDOC.NameSpaces))
			for ns, elems := range vMDOC.NameSpaces {
				claimsMap[ns] = cloneRARMap(elems)
			}
			dcqlCreds[queryID] = DCQLCredential{
				ID:      queryID,
				Format:  CredentialFormatMSOMDoc,
				Doctype: vMDOC.DocType,
				Claims:  claimsMap,
			}
			continue
		}

		sdjwtFmt, fmtErr := extractSDJWTHeaderTyp(rawPres)
		if fmtErr != nil {
			return recordRejection(fmt.Errorf("%w: %w", ErrInvalidVPToken, fmtErr))
		}
		issKeys, expectedIss, keyErr := s.resolveVPIssuerKeyMaterial(rawPres)
		if keyErr != nil {
			return recordRejection(keyErr)
		}

		verified, vErr := VerifySDJWTPresentation(rawPres, issKeys, SDJWTVerifyOptions{
			ExpectedIssuer:     expectedIss,
			RequireKeyBinding:  true,
			ExpectedAudience:   reqSnapshot.ClientID,
			ExpectedNonce:      reqSnapshot.Nonce,
			MaxClockSkew:       maxSkew,
			StatusListResolver: slResolver,
			Now:                func() time.Time { return now },
		})
		if vErr != nil {
			return recordRejection(fmt.Errorf("%w: %w", ErrInvalidVPToken, vErr))
		}
		verifiedSDJWTs[queryID] = verified
		dcqlCreds[queryID] = DCQLCredential{
			ID:     queryID,
			Format: sdjwtFmt,
			VCT:    verified.VerifiableCredentialType,
			Claims: verified.Claims,
		}
	}

	dcqlRes, dcqlErr := EvaluateDCQLQuery(reqSnapshot.DCQLQuery, dcqlCreds)
	if dcqlErr != nil {
		return recordRejection(dcqlErr)
	}

	verifiedAt := now
	finalRes := &VPVerificationResult{
		RequestID:       reqID,
		Status:          VPSessionStatusVerified,
		ClientID:        reqSnapshot.ClientID,
		State:           reqSnapshot.State,
		ResponseMode:    reqSnapshot.ResponseMode,
		VerifiedAt:      &verifiedAt,
		ExpiresAt:       expAt,
		Credentials:     verifiedSDJWTs,
		MDOCCredentials: verifiedMDOCs,
		DisclosedClaims: dcqlRes.DisclosedClaimsByID,
		SatisfiedSets:   dcqlRes.SatisfiedSets,
	}

	s.mu.Lock()
	if r, ok := s.vpByID[reqID]; ok {
		r.Status = VPSessionStatusVerified
		r.Result = finalRes.Clone()
	}
	s.mu.Unlock()

	return finalRes.Clone(), nil
}

func (s *OAuth2Server) resolveVPIssuerKeyMaterial(presentation string) (keys any, expectedIss string, err error) {
	issuerJWT, _, _, splitErr := splitRawSDJWT(presentation)
	if splitErr != nil {
		return nil, "", fmt.Errorf("%w: %w", ErrInvalidVPToken, splitErr)
	}
	iss := peekJWTIssuer(issuerJWT)

	if len(s.cfg.VPTrustedIssuers) > 0 {
		if iss == "" {
			return nil, "", fmt.Errorf("%w: missing SD-JWT issuer", ErrInvalidVPToken)
		}
		km, trusted := s.cfg.VPTrustedIssuers[iss]
		if !trusted || km == nil {
			return nil, "", fmt.Errorf("%w: untrusted credential issuer", ErrInvalidVPToken)
		}
		return km, iss, nil
	}

	if s.cfg.VPTrustedIssuerKeys != nil {
		if iss == s.cfg.Issuer && len(s.credentialPubJWK) > 0 {
			// Allow either configured VPTrustedIssuerKeys or the server's own credential key when iss matches server.
			switch k := s.cfg.VPTrustedIssuerKeys.(type) {
			case []map[string]any:
				combined := make([]map[string]any, 0, len(k)+1)
				combined = append(combined, k...)
				combined = append(combined, maps.Clone(s.credentialPubJWK))
				return combined, "", nil
			case JWKSet:
				combined := make([]map[string]any, 0, len(k.Keys)+1)
				combined = append(combined, k.Keys...)
				combined = append(combined, maps.Clone(s.credentialPubJWK))
				return combined, "", nil
			}
		}
		return s.cfg.VPTrustedIssuerKeys, "", nil
	}

	return s.credentialPubJWK, s.cfg.Issuer, nil
}

func extractSDJWTHeaderTyp(presentation string) (string, error) {
	issuerJWT, _, _, err := splitRawSDJWT(presentation)
	if err != nil {
		return "", err
	}
	parts := strings.Split(issuerJWT, ".")
	if len(parts) != 3 {
		return "", ErrInvalidSDJWT
	}
	hdrBytes, err := decodeStrictBase64URL(parts[0])
	if err != nil {
		return "", ErrInvalidSDJWT
	}
	var hdr struct {
		Typ string `json:"typ"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return "", ErrInvalidSDJWT
	}
	norm, ok := normalizeDCQLSDJWTFormat(hdr.Typ)
	if !ok {
		return "", ErrInvalidSDJWT
	}
	return norm, nil
}

func parseVPTokenPresentations(rawVPToken any, query DCQLQuery) (map[string]string, error) {
	if rawVPToken == nil {
		return nil, fmt.Errorf("%w: missing vp_token", ErrInvalidVPToken)
	}

	out := make(map[string]string, len(query.Credentials))

	switch tok := rawVPToken.(type) {
	case string:
		trimmed := strings.TrimSpace(tok)
		if trimmed == "" {
			return nil, fmt.Errorf("%w: empty vp_token", ErrInvalidVPToken)
		}
		if strings.HasPrefix(trimmed, "{") {
			dec := json.NewDecoder(strings.NewReader(trimmed))
			dec.UseNumber()
			obj, err := decodeStrictRARObject(dec, 1)
			if err != nil {
				return nil, fmt.Errorf("%w: malformed vp_token JSON map", ErrInvalidVPToken)
			}
			if _, err := dec.Token(); err != io.EOF {
				return nil, fmt.Errorf("%w: trailing bytes in vp_token JSON", ErrInvalidVPToken)
			}
			return extractPresentationsFromMap(obj)
		}
		if len(query.Credentials) != 1 {
			return nil, fmt.Errorf("%w: single-string vp_token is only valid when dcql_query has exactly 1 credential query", ErrInvalidVPToken)
		}
		out[query.Credentials[0].ID] = trimmed
		return out, nil

	case map[string]any:
		return extractPresentationsFromMap(tok)

	case map[string]string:
		if len(tok) == 0 || len(tok) > maxDCQLCredentials {
			return nil, ErrInvalidVPToken
		}
		for k, v := range tok {
			if !isValidDCQLIdentifier(k) || strings.TrimSpace(v) == "" {
				return nil, ErrInvalidVPToken
			}
			out[k] = strings.TrimSpace(v)
		}
		return out, nil

	default:
		return nil, ErrInvalidVPToken
	}
}

func extractPresentationsFromMap(obj map[string]any) (map[string]string, error) {
	if len(obj) == 0 || len(obj) > maxDCQLCredentials {
		return nil, ErrInvalidVPToken
	}
	out := make(map[string]string, len(obj))
	for k, v := range obj {
		if !isValidDCQLIdentifier(k) {
			return nil, ErrInvalidVPToken
		}
		switch item := v.(type) {
		case string:
			trimmed := strings.TrimSpace(item)
			if trimmed == "" {
				return nil, ErrInvalidVPToken
			}
			out[k] = trimmed
		case []any:
			if len(item) == 0 {
				return nil, ErrInvalidVPToken
			}
			firstStr, ok := item[0].(string)
			if !ok || strings.TrimSpace(firstStr) == "" {
				return nil, ErrInvalidVPToken
			}
			out[k] = strings.TrimSpace(firstStr)
		default:
			return nil, ErrInvalidVPToken
		}
	}
	return out, nil
}

// GetVPResult retrieves the current status (`pending`, `verified`, `rejected`, `expired`) and
// verified disclosed claims of an OpenID4VP session by requestID.
func (s *OAuth2Server) GetVPResult(requestID string) (*VPVerificationResult, error) {
	id := strings.TrimSpace(requestID)
	if id == "" {
		return nil, ErrInvalidVPRequest
	}
	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.vpByID[id]
	if !ok {
		return nil, ErrInvalidVPRequest
	}
	if rec.Status == VPSessionStatusPending && !now.Before(rec.ExpiresAt) {
		rec.Status = VPSessionStatusExpired
		rec.Result.Status = VPSessionStatusExpired
	}
	return rec.Result.Clone(), nil
}

func (s *OAuth2Server) vpRequestDispatchHandler() http.Handler {
	createH := s.VPRequestCreateHandler()
	getH := s.VPRequestObjectHandler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			createH.ServeHTTP(w, r)
		case http.MethodGet, http.MethodHead:
			getH.ServeHTTP(w, r)
		default:
			w.Header().Set("Allow", "GET, HEAD, POST")
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
}

// VPRequestCreateHandler serves `POST /oauth/vp/request`, creating a stateful bounded-TTL OpenID4VP session.
func (s *OAuth2Server) VPRequestCreateHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		rawBody, err := io.ReadAll(r.Body)
		if err != nil || len(bytes.TrimSpace(rawBody)) == 0 {
			writeOpenID4VPError(w, ErrInvalidVPRequest)
			return
		}
		var req VPCreateSessionRequest
		if err := json.Unmarshal(rawBody, &req); err != nil {
			writeOpenID4VPError(w, ErrInvalidVPRequest)
			return
		}
		created, err := s.CreateVPSession(req)
		if err != nil {
			writeOpenID4VPError(w, err)
			return
		}
		writeOAuthJSON(w, http.StatusCreated, created)
	})
}

// VPRequestObjectHandler serves `GET /oauth/vp/request?id=<request_id>`, returning either
// `application/oauth-authz-req+jwt` when signed or `application/json` when unsigned.
func (s *OAuth2Server) VPRequestObjectHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		vpReq, signedJWS, err := s.GetVPRequestObject(id)
		if err != nil {
			writeOpenID4VPError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		if signedJWS != "" {
			w.Header().Set("Content-Type", "application/oauth-authz-req+jwt")
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write([]byte(signedJWS))
			}
			return
		}
		writeOAuthJSON(w, http.StatusOK, vpReq)
	})
}

// VPResponseHandler serves `POST /oauth/vp/response` (`direct_post` and `direct_post.jwt`).
func (s *OAuth2Server) VPResponseHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 128<<10)

		var sub VPResponseSubmission
		sub.RequestID = strings.TrimSpace(r.URL.Query().Get("id"))

		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if strings.HasPrefix(ct, "application/json") {
			rawBody, err := io.ReadAll(r.Body)
			if err != nil || len(bytes.TrimSpace(rawBody)) == 0 {
				writeOpenID4VPError(w, ErrInvalidVPRequest)
				return
			}
			dec := json.NewDecoder(bytes.NewReader(rawBody))
			dec.UseNumber()
			obj, err := decodeStrictRARObject(dec, 1)
			if err != nil {
				writeOpenID4VPError(w, ErrInvalidVPRequest)
				return
			}
			if _, err := dec.Token(); err != io.EOF {
				writeOpenID4VPError(w, ErrInvalidVPRequest)
				return
			}
			sub.VPToken = obj["vp_token"]
			if st, ok := obj["state"].(string); ok {
				sub.State = st
			}
			if respJWE, ok := obj["response"].(string); ok {
				sub.Response = respJWE
			}
			if rid, ok := obj["request_id"].(string); ok && sub.RequestID == "" {
				sub.RequestID = rid
			}
		} else {
			if err := r.ParseForm(); err != nil {
				writeOpenID4VPError(w, ErrInvalidVPRequest)
				return
			}
			if len(r.PostForm["response"]) > 1 || len(r.PostForm["vp_token"]) > 1 || len(r.PostForm["state"]) > 1 {
				writeOpenID4VPError(w, ErrInvalidVPRequest)
				return
			}
			if rawResp := strings.TrimSpace(r.PostForm.Get("response")); rawResp != "" {
				sub.Response = rawResp
			}
			if rawVP := strings.TrimSpace(r.PostForm.Get("vp_token")); rawVP != "" {
				sub.VPToken = rawVP
			}
			sub.State = r.PostForm.Get("state")
		}

		res, err := s.SubmitVPResponse(sub)
		if err != nil {
			writeOpenID4VPError(w, err)
			return
		}
		writeOAuthJSON(w, http.StatusOK, map[string]any{
			"request_id": res.RequestID,
			"status":     res.Status,
		})
	})
}

// VPResultHandler serves `GET /oauth/vp/result?id=<request_id>`.
func (s *OAuth2Server) VPResultHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		res, err := s.GetVPResult(id)
		if err != nil {
			status := http.StatusBadRequest
			if id != "" && errors.Is(err, ErrInvalidVPRequest) {
				status = http.StatusNotFound
			}
			writeOAuthJSON(w, status, map[string]string{
				"error":             "invalid_request",
				"error_description": err.Error(),
			})
			return
		}
		writeOAuthJSON(w, http.StatusOK, res)
	})
}

func (s *OAuth2Server) resolveVPMDOCIssuerPublicKeys() []crypto.PublicKey {
	var out []crypto.PublicKey
	appendMaterial := func(mat any) {
		if mat == nil {
			return
		}
		switch k := mat.(type) {
		case *ecdsa.PublicKey:
			if k != nil {
				out = append(out, k)
			}
		case *ecdsa.PrivateKey:
			if k != nil {
				out = append(out, &k.PublicKey)
			}
		case ed25519.PublicKey:
			if len(k) == ed25519.PublicKeySize {
				out = append(out, k)
			}
		case ed25519.PrivateKey:
			if len(k) == ed25519.PrivateKeySize {
				if pub, ok := k.Public().(ed25519.PublicKey); ok {
					out = append(out, pub)
				}
			}
		case []crypto.PublicKey:
			for _, pk := range k {
				if pk != nil {
					out = append(out, pk)
				}
			}
		case map[string]any:
			if pub, err := parseJWKToPublicKey(k); err == nil && pub != nil {
				out = append(out, pub)
			}
		case []map[string]any:
			for _, jwk := range k {
				if pub, err := parseJWKToPublicKey(jwk); err == nil && pub != nil {
					out = append(out, pub)
				}
			}
		case JWKSet:
			for _, jwk := range k.Keys {
				if pub, err := parseJWKToPublicKey(jwk); err == nil && pub != nil {
					out = append(out, pub)
				}
			}
		case *JWKSet:
			if k != nil {
				for _, jwk := range k.Keys {
					if pub, err := parseJWKToPublicKey(jwk); err == nil && pub != nil {
						out = append(out, pub)
					}
				}
			}
		}
	}

	appendMaterial(s.cfg.VPTrustedIssuerKeys)
	for _, km := range s.cfg.VPTrustedIssuers {
		appendMaterial(km)
	}
	if len(out) == 0 || s.cfg.VPTrustedIssuers == nil {
		appendMaterial(s.credentialSigner)
		appendMaterial(s.credentialPubJWK)
	}
	return out
}

func writeOpenID4VPError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	code := "invalid_request"
	switch {
	case errors.Is(err, ErrInvalidDCQLQuery):
		code = "invalid_dcql_query"
	case errors.Is(err, ErrDCQLNotSatisfied), errors.Is(err, ErrInvalidVPToken), errors.Is(err, ErrInvalidSDJWT),
		errors.Is(err, ErrInvalidKeyBinding), errors.Is(err, ErrInvalidMDOC),
		errors.Is(err, ErrCredentialRevoked), errors.Is(err, ErrCredentialSuspended):
		code = "vp_formats_not_supported_or_invalid_vp_token"
		if errors.Is(err, ErrDCQLNotSatisfied) || errors.Is(err, ErrInvalidVPToken) ||
			errors.Is(err, ErrCredentialRevoked) || errors.Is(err, ErrCredentialSuspended) {
			code = "invalid_vp_token"
		}
	case errors.Is(err, ErrVPSessionExpired):
		code = "expired_request_uri"
	case errors.Is(err, ErrVPSessionReplayed):
		code = "invalid_request_uri"
	}
	writeOAuthJSON(w, status, map[string]string{
		"error":             code,
		"error_description": err.Error(),
	})
}
