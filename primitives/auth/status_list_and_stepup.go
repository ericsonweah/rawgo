package auth

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// IETF OAuth Status List (`draft-ietf-oauth-status-list`) constants.
const (
	StatusListJWTTyp    = "statuslist+jwt"
	StatusListMediaType = "application/statuslist+jwt"

	StatusValid     uint8 = 0
	StatusInvalid   uint8 = 1
	StatusSuspended uint8 = 2

	// MaxStatusListDecompressedBytes strictly bounds zlib decompression via io.LimitReader
	// to prevent zip-bomb memory-exhaustion DoS (1 MiB = 8,388,608 1-bit or 4,194,304 2-bit entries).
	MaxStatusListDecompressedBytes = 1 << 20
	MaxStatusListTokenBytes        = 256 << 10
)

// RFC 9470 OAuth 2.0 Step-Up Authentication Challenge Protocol constants.
const (
	ErrCodeInsufficientUserAuthentication  = "insufficient_user_authentication"
	ErrCodeUnmetAuthenticationRequirements = "unmet_authentication_requirements"

	ACRPhishingResistantHardware = "urn:rawgo:acr:fido2-hardware"
	ACRMultiFactor               = "urn:rawgo:acr:mfa"
	ACRPassword                  = "urn:rawgo:acr:pwd"
)

// ============================================================================
// Capability 2 — IETF OAuth Status List (`status_list+jwt`)
// ============================================================================

// StatusListReference represents a credential's `status.status_list` pointer (`{"idx": N, "uri": "..."}`).
type StatusListReference struct {
	Idx int    `json:"idx"`
	URI string `json:"uri"`
}

// StatusListResolver resolves a StatusListReference (`uri` + `idx`) to its current status value (`0`, `1`, `2`, ...).
type StatusListResolver interface {
	ResolveStatus(ref StatusListReference) (uint8, error)
}

// StatusListResolverFunc adapts an ordinary function to StatusListResolver.
type StatusListResolverFunc func(ref StatusListReference) (uint8, error)

// ResolveStatus implements StatusListResolver.
func (f StatusListResolverFunc) ResolveStatus(ref StatusListReference) (uint8, error) {
	return f(ref)
}

// NewSignedTokenStatusListResolver constructs a StatusListResolver that fetches a signed `statuslist+jwt`
// for `ref.URI`, cryptographically verifies it against `verifyOpts`, and returns the status at `ref.Idx`.
func NewSignedTokenStatusListResolver(
	fetchToken func(uri string) (string, error),
	verifyOpts StatusListVerifyOptions,
) StatusListResolver {
	return StatusListResolverFunc(func(ref StatusListReference) (uint8, error) {
		if fetchToken == nil {
			return 0, ErrInvalidStatusList
		}
		tokStr, err := fetchToken(ref.URI)
		if err != nil {
			return 0, fmt.Errorf("%w: %v", ErrInvalidStatusList, err)
		}
		opts := verifyOpts
		if strings.TrimSpace(opts.ExpectedSubject) == "" {
			opts.ExpectedSubject = strings.TrimSpace(ref.URI)
		}
		verified, err := VerifyStatusListToken(tokStr, opts)
		if err != nil {
			return 0, err
		}
		return verified.StatusList.Get(ref.Idx)
	})
}

// StatusList is a concurrency-safe 1-bit or 2-bit credential status bitset compressed with RFC 1950 zlib.
type StatusList struct {
	mu   sync.RWMutex
	size int
	bits int
	raw  []byte
}

// NewStatusList allocates an all-VALID (`0`) status list of `size` entries with `bits` (`1` or `2`) bits per entry.
func NewStatusList(size int, bits int) (*StatusList, error) {
	if bits != 1 && bits != 2 {
		return nil, fmt.Errorf("%w: bits must be 1 or 2", ErrInvalidStatusList)
	}
	maxEntries := (MaxStatusListDecompressedBytes * 8) / bits
	if size <= 0 || size > maxEntries {
		return nil, fmt.Errorf("%w: size %d out of bounds (1..%d)", ErrInvalidStatusList, size, maxEntries)
	}
	numBytes := (size*bits + 7) / 8
	return &StatusList{
		size: size,
		bits: bits,
		raw:  make([]byte, numBytes),
	}, nil
}

// Size returns the number of status entries addressable in s.
func (s *StatusList) Size() int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.size
}

// Bits returns the bit width per entry (`1` or `2`).
func (s *StatusList) Bits() int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.bits
}

// Set updates the status value at `idx` (`0=VALID, 1=INVALID` for 1-bit; `0=VALID, 1=INVALID, 2=SUSPENDED` for 2-bit).
func (s *StatusList) Set(idx int, status uint8) error {
	if s == nil {
		return ErrInvalidStatusList
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if idx < 0 || idx >= s.size {
		return fmt.Errorf("%w: status index %d out of range (0..%d)", ErrInvalidStatusList, idx, s.size-1)
	}
	maxVal := uint8((1 << s.bits) - 1)
	if status > maxVal {
		return fmt.Errorf("%w: status %d exceeds %d-bit capacity", ErrInvalidStatusList, status, s.bits)
	}

	perByte := 8 / s.bits
	byteIdx := idx / perByte
	shift := uint((idx % perByte) * s.bits)
	mask := maxVal << shift
	s.raw[byteIdx] = (s.raw[byteIdx] &^ mask) | ((status & maxVal) << shift)
	return nil
}

// Get reads the status value at `idx`.
func (s *StatusList) Get(idx int) (uint8, error) {
	if s == nil {
		return 0, ErrInvalidStatusList
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	if idx < 0 || idx >= s.size {
		return 0, fmt.Errorf("%w: status index %d out of range (0..%d)", ErrInvalidStatusList, idx, s.size-1)
	}
	perByte := 8 / s.bits
	byteIdx := idx / perByte
	shift := uint((idx % perByte) * s.bits)
	mask := uint8((1 << s.bits) - 1)
	return (s.raw[byteIdx] >> shift) & mask, nil
}

// EncodeCompressed compresses the bitset with RFC 1950 `compress/zlib` (best compression)
// and encodes it using raw unpadded base64url (`lst` claim format).
func (s *StatusList) EncodeCompressed() (string, error) {
	if s == nil {
		return "", ErrInvalidStatusList
	}
	s.mu.RLock()
	snapshot := bytes.Clone(s.raw)
	s.mu.RUnlock()

	var buf bytes.Buffer
	zw, err := zlib.NewWriterLevel(&buf, zlib.BestCompression)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidStatusList, err)
	}
	if _, err := zw.Write(snapshot); err != nil {
		_ = zw.Close()
		return "", fmt.Errorf("%w: %v", ErrInvalidStatusList, err)
	}
	if err := zw.Close(); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidStatusList, err)
	}
	return base64.RawURLEncoding.EncodeToString(buf.Bytes()), nil
}

// DecodeCompressedStatusList decodes and zlib-decompresses a raw base64url `lst` bitset
// using an `io.LimitReader` strictly bounded at `MaxStatusListDecompressedBytes` to prevent zip-bomb DoS.
func DecodeCompressedStatusList(lst string, bits int) (*StatusList, error) {
	if bits != 1 && bits != 2 {
		return nil, fmt.Errorf("%w: bits must be 1 or 2", ErrInvalidStatusList)
	}
	trimmed := strings.TrimSpace(lst)
	if trimmed == "" || len(trimmed) > MaxStatusListTokenBytes {
		return nil, ErrInvalidStatusList
	}
	compressed, err := base64.RawURLEncoding.DecodeString(trimmed)
	if err != nil || len(compressed) == 0 {
		return nil, ErrInvalidStatusList
	}

	zr, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid zlib stream: %v", ErrInvalidStatusList, err)
	}
	defer zr.Close()

	limited := io.LimitReader(zr, MaxStatusListDecompressedBytes+1)
	decompressed, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("%w: zlib read error: %v", ErrInvalidStatusList, err)
	}
	if len(decompressed) == 0 || len(decompressed) > MaxStatusListDecompressedBytes {
		return nil, fmt.Errorf("%w: decompressed status list exceeds maximum allowed size (%d bytes)", ErrInvalidStatusList, MaxStatusListDecompressedBytes)
	}

	perByte := 8 / bits
	return &StatusList{
		size: len(decompressed) * perByte,
		bits: bits,
		raw:  decompressed,
	}, nil
}

// StatusListTokenOptions configures signing an IETF `statuslist+jwt` compact JWS.
type StatusListTokenOptions struct {
	Subject    string
	Issuer     string
	StatusList *StatusList
	Signer     any
	SigningAlg string
	KeyID      string
	IssuedAt   time.Time
	ExpiresAt  time.Time
	TTLSeconds int64
}

// IssueStatusListToken signs a compact JWS with header `typ: "statuslist+jwt"` and claim
// `status_list: {"bits": bits, "lst": "..."}` per `draft-ietf-oauth-status-list`.
func IssueStatusListToken(opts StatusListTokenOptions) (string, error) {
	sub := strings.TrimSpace(opts.Subject)
	if sub == "" || opts.StatusList == nil || opts.Signer == nil {
		return "", ErrInvalidStatusList
	}
	alg, err := resolveAsymmetricSigningAlg(opts.Signer, opts.SigningAlg)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidStatusList, err)
	}
	lst, err := opts.StatusList.EncodeCompressed()
	if err != nil {
		return "", err
	}

	iat := opts.IssuedAt.UTC()
	if iat.IsZero() {
		iat = time.Now().UTC()
	}

	header := map[string]any{
		"alg": alg,
		"typ": StatusListJWTTyp,
	}
	if kid := strings.TrimSpace(opts.KeyID); kid != "" {
		header["kid"] = kid
	}

	payload := map[string]any{
		"sub": sub,
		"iat": iat.Unix(),
		"status_list": map[string]any{
			"bits": opts.StatusList.Bits(),
			"lst":  lst,
		},
	}
	if iss := strings.TrimSpace(opts.Issuer); iss != "" {
		payload["iss"] = iss
	}
	if !opts.ExpiresAt.IsZero() {
		exp := opts.ExpiresAt.UTC()
		if !exp.After(iat) {
			return "", fmt.Errorf("%w: exp must be after iat", ErrInvalidStatusList)
		}
		payload["exp"] = exp.Unix()
	}
	if opts.TTLSeconds > 0 {
		payload["ttl"] = opts.TTLSeconds
	}

	tok, err := signCompactAsymmetricJWS(header, payload, alg, opts.Signer)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidStatusList, err)
	}
	return tok, nil
}

// StatusListVerifyOptions configures verification of a `statuslist+jwt` compact JWS.
type StatusListVerifyOptions struct {
	ExpectedSubject string
	ExpectedIssuer  string
	TrustedKeys     any // Supports crypto.PublicKey, []map[string]any JWKS, map[string]any JWK, JWKSet, *JWKSet
	ResolveKey      func(kid string, alg string) (crypto.PublicKey, error)
	Now             func() time.Time
	ClockSkew       time.Duration
}

// VerifiedStatusListToken holds the verified metadata and decoded StatusList from a `statuslist+jwt`.
type VerifiedStatusListToken struct {
	Subject    string
	Issuer     string
	IssuedAt   time.Time
	ExpiresAt  time.Time
	TTLSeconds int64
	Bits       int
	StatusList *StatusList
	Claims     map[string]any
}

// VerifyStatusListToken verifies the signature, `typ: "statuslist+jwt"` header, temporal bounds,
// and bounded zlib-compressed `status_list` claim of a Status List Token.
func VerifyStatusListToken(tokenStr string, opts StatusListVerifyOptions) (*VerifiedStatusListToken, error) {
	trimmed := strings.TrimSpace(tokenStr)
	if trimmed == "" || len(trimmed) > MaxStatusListTokenBytes {
		return nil, ErrInvalidStatusList
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, ErrInvalidStatusList
	}

	hdrBytes, err1 := base64.RawURLEncoding.DecodeString(parts[0])
	payBytes, err2 := base64.RawURLEncoding.DecodeString(parts[1])
	sigBytes, err3 := base64.RawURLEncoding.DecodeString(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || len(sigBytes) == 0 {
		return nil, ErrInvalidStatusList
	}

	var hdr map[string]any
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return nil, ErrInvalidStatusList
	}
	typStr, _ := hdr["typ"].(string)
	if typStr != StatusListJWTTyp {
		return nil, fmt.Errorf("%w: unexpected typ %q", ErrInvalidStatusList, typStr)
	}
	algStr, _ := hdr["alg"].(string)
	if algStr != "ES256" && algStr != "EdDSA" && algStr != "RS256" {
		return nil, fmt.Errorf("%w: unsupported alg %q", ErrInvalidStatusList, algStr)
	}
	kidStr, _ := hdr["kid"].(string)

	signingInput := []byte(parts[0] + "." + parts[1])
	sigVerified := false
	if opts.TrustedKeys != nil && verifyWithIssuerKeyMaterial(opts.TrustedKeys, algStr, kidStr, signingInput, sigBytes) {
		sigVerified = true
	}
	if !sigVerified && opts.ResolveKey != nil {
		resolvedKey, err := opts.ResolveKey(kidStr, algStr)
		if err == nil && resolvedKey != nil && verifyWithIssuerKeyMaterial(resolvedKey, algStr, kidStr, signingInput, sigBytes) {
			sigVerified = true
		}
	}
	if !sigVerified {
		return nil, ErrInvalidStatusList
	}

	dec := json.NewDecoder(bytes.NewReader(payBytes))
	dec.UseNumber()
	var claims map[string]any
	if err := dec.Decode(&claims); err != nil {
		return nil, ErrInvalidStatusList
	}

	subStr, _ := claims["sub"].(string)
	if strings.TrimSpace(subStr) == "" {
		return nil, ErrInvalidStatusList
	}
	if expSub := strings.TrimSpace(opts.ExpectedSubject); expSub != "" && subStr != expSub {
		return nil, fmt.Errorf("%w: sub mismatch", ErrInvalidStatusList)
	}
	issStr, _ := claims["iss"].(string)
	if expIss := strings.TrimSpace(opts.ExpectedIssuer); expIss != "" && issStr != expIss {
		return nil, fmt.Errorf("%w: iss mismatch", ErrInvalidStatusList)
	}

	iatSec, ok := jsonNumberToInt64(claims["iat"])
	if !ok || iatSec <= 0 {
		return nil, ErrInvalidStatusList
	}
	iatTime := time.Unix(iatSec, 0).UTC()

	now := time.Now().UTC()
	if opts.Now != nil {
		now = opts.Now().UTC()
	}
	skew := opts.ClockSkew
	if skew < 0 {
		skew = 0
	}

	var expTime time.Time
	if rawExp, hasExp := claims["exp"]; hasExp && rawExp != nil {
		expSec, ok := jsonNumberToInt64(rawExp)
		if !ok {
			return nil, ErrInvalidStatusList
		}
		expTime = time.Unix(expSec, 0).UTC()
		if now.Add(-skew).After(expTime) {
			return nil, fmt.Errorf("%w: status list token expired", ErrInvalidStatusList)
		}
	}
	if iatTime.After(now.Add(skew + 60*time.Second)) {
		return nil, ErrInvalidStatusList
	}

	var ttlSec int64
	if rawTTL, hasTTL := claims["ttl"]; hasTTL && rawTTL != nil {
		t, ok := jsonNumberToInt64(rawTTL)
		if !ok || t < 0 {
			return nil, ErrInvalidStatusList
		}
		ttlSec = t
	}

	slObj, ok := claims["status_list"].(map[string]any)
	if !ok || slObj == nil {
		return nil, ErrInvalidStatusList
	}
	bitsInt64, okBits := jsonNumberToInt64(slObj["bits"])
	lstStr, okLst := slObj["lst"].(string)
	if !okBits || !okLst {
		return nil, ErrInvalidStatusList
	}

	sl, err := DecodeCompressedStatusList(lstStr, int(bitsInt64))
	if err != nil {
		return nil, err
	}

	return &VerifiedStatusListToken{
		Subject:    subStr,
		Issuer:     issStr,
		IssuedAt:   iatTime,
		ExpiresAt:  expTime,
		TTLSeconds: ttlSec,
		Bits:       int(bitsInt64),
		StatusList: sl,
		Claims:     claims,
	}, nil
}

// CheckCredentialStatusRef resolves `ref` via `resolver` and enforces active status:
//   - `StatusValid` (`0`)     -> returns `(0, nil)`
//   - `StatusInvalid` (`1`)   -> returns `(1, ErrCredentialRevoked)`
//   - `StatusSuspended` (`2`) -> returns `(2, ErrCredentialSuspended)`
func CheckCredentialStatusRef(ref StatusListReference, resolver StatusListResolver) (uint8, error) {
	if ref.Idx < 0 || strings.TrimSpace(ref.URI) == "" || resolver == nil {
		return 0, ErrInvalidStatusList
	}
	st, err := resolver.ResolveStatus(StatusListReference{
		Idx: ref.Idx,
		URI: strings.TrimSpace(ref.URI),
	})
	if err != nil {
		return 0, err
	}
	switch st {
	case StatusValid:
		return StatusValid, nil
	case StatusInvalid:
		return StatusInvalid, ErrCredentialRevoked
	case StatusSuspended:
		return StatusSuspended, ErrCredentialSuspended
	default:
		return st, fmt.Errorf("%w: non-active credential status %d", ErrInvalidStatusList, st)
	}
}

func parseStatusListClaimMap(raw any) (*StatusListReference, error) {
	if raw == nil {
		return nil, nil
	}
	stMap, ok := raw.(map[string]any)
	if !ok {
		return nil, ErrInvalidStatusList
	}
	slRaw, hasSL := stMap["status_list"]
	if !hasSL || slRaw == nil {
		return nil, nil
	}
	slMap, ok := slRaw.(map[string]any)
	if !ok {
		return nil, ErrInvalidStatusList
	}
	idxInt, okIdx := jsonNumberToInt64(slMap["idx"])
	uriStr, okURI := slMap["uri"].(string)
	if !okIdx || !okURI || idxInt < 0 || strings.TrimSpace(uriStr) == "" {
		return nil, ErrInvalidStatusList
	}
	return &StatusListReference{
		Idx: int(idxInt),
		URI: strings.TrimSpace(uriStr),
	}, nil
}

func jsonNumberToInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case float64:
		if math.Trunc(n) != n || n > float64(math.MaxInt64) || n < float64(math.MinInt64) {
			return 0, false
		}
		return int64(n), true
	case int64:
		return n, true
	case int:
		return int64(n), true
	case uint64:
		if n <= math.MaxInt64 {
			return int64(n), true
		}
		return 0, false
	default:
		return 0, false
	}
}

// ============================================================================
// OAuth2Server Status List Registry & HTTP Endpoint (`GET /oauth/statuslist/{id}`)
// ============================================================================

type registeredStatusList struct {
	id         string
	uri        string
	list       *StatusList
	ttlSeconds int64
}

// RegisterStatusList creates and registers a named StatusList on s, returning the list and its canonical URI
// (`{issuer}/oauth/statuslist/{id}`).
func (s *OAuth2Server) RegisterStatusList(id string, size int, bits int) (*StatusList, string, error) {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" || strings.Contains(cleanID, "/") || strings.Contains(cleanID, "..") {
		return nil, "", ErrInvalidStatusList
	}
	sl, err := NewStatusList(size, bits)
	if err != nil {
		return nil, "", err
	}
	uri := strings.TrimRight(s.cfg.Issuer, "/") + "/oauth/statuslist/" + cleanID
	ttl := int64(300)
	if s.cfg.StatusListTTL > 0 {
		ttl = int64(s.cfg.StatusListTTL / time.Second)
		if ttl <= 0 {
			ttl = 60
		}
	}

	s.mu.Lock()
	if s.statusLists == nil {
		s.statusLists = make(map[string]*registeredStatusList)
	}
	s.statusLists[cleanID] = &registeredStatusList{
		id:         cleanID,
		uri:        uri,
		list:       sl,
		ttlSeconds: ttl,
	}
	s.mu.Unlock()
	return sl, uri, nil
}

// UpdateCredentialStatus updates the status entry (`StatusValid`, `StatusInvalid`, or `StatusSuspended`)
// at `idx` inside the registered status list `id`.
func (s *OAuth2Server) UpdateCredentialStatus(id string, idx int, status uint8) error {
	cleanID := strings.TrimSpace(id)
	s.mu.RLock()
	entry := s.statusLists[cleanID]
	s.mu.RUnlock()
	if entry == nil {
		return fmt.Errorf("%w: unknown status list %q", ErrInvalidStatusList, cleanID)
	}
	return entry.list.Set(idx, status)
}

// GetStatusList returns the registered StatusList and canonical URI for `id` if registered.
func (s *OAuth2Server) GetStatusList(id string) (*StatusList, string, bool) {
	cleanID := strings.TrimSpace(id)
	s.mu.RLock()
	entry := s.statusLists[cleanID]
	s.mu.RUnlock()
	if entry == nil {
		return nil, "", false
	}
	return entry.list, entry.uri, true
}

// StatusListResolver returns a StatusListResolver backed by s's registered status lists
// (falling back to `s.cfg.StatusListResolver` for external status list URIs when configured).
func (s *OAuth2Server) StatusListResolver() StatusListResolver {
	return StatusListResolverFunc(func(ref StatusListReference) (uint8, error) {
		targetURI := strings.TrimSpace(ref.URI)
		prefix := strings.TrimRight(s.cfg.Issuer, "/") + "/oauth/statuslist/"
		if strings.HasPrefix(targetURI, prefix) {
			listID := strings.TrimPrefix(targetURI, prefix)
			s.mu.RLock()
			entry := s.statusLists[listID]
			s.mu.RUnlock()
			if entry == nil {
				return 0, ErrInvalidStatusList
			}
			return entry.list.Get(ref.Idx)
		}
		if s.cfg.StatusListResolver != nil {
			return s.cfg.StatusListResolver.ResolveStatus(ref)
		}
		return 0, ErrInvalidStatusList
	})
}

// StatusListHandler serves `GET /oauth/statuslist/{id}` with `Content-Type: application/statuslist+jwt`
// and `Cache-Control: public, max-age=...`.
func (s *OAuth2Server) StatusListHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeOAuthJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "invalid_request"})
			return
		}
		path := strings.TrimSpace(r.URL.Path)
		const marker = "/oauth/statuslist/"
		var listID string
		if idx := strings.Index(path, marker); idx >= 0 {
			listID = strings.Trim(path[idx+len(marker):], "/")
		} else {
			listID = strings.Trim(path, "/")
		}
		if listID == "" || strings.Contains(listID, "/") {
			writeOAuthJSON(w, http.StatusNotFound, map[string]string{
				"error":             "not_found",
				"error_description": "status list not found",
			})
			return
		}

		s.mu.RLock()
		entry := s.statusLists[listID]
		s.mu.RUnlock()
		if entry == nil {
			writeOAuthJSON(w, http.StatusNotFound, map[string]string{
				"error":             "not_found",
				"error_description": "status list not found",
			})
			return
		}

		now := s.now()
		kid, _ := s.credentialPubJWK["kid"].(string)
		ttl := entry.ttlSeconds
		if ttl <= 0 {
			ttl = 300
		}
		jwtStr, err := IssueStatusListToken(StatusListTokenOptions{
			Subject:    entry.uri,
			Issuer:     s.cfg.Issuer,
			StatusList: entry.list,
			Signer:     s.credentialSigner,
			SigningAlg: s.credentialAlg,
			KeyID:      kid,
			IssuedAt:   now,
			ExpiresAt:  now.Add(time.Duration(ttl) * time.Second * 2),
			TTLSeconds: ttl,
		})
		if err != nil {
			writeOAuthJSON(w, http.StatusInternalServerError, map[string]string{
				"error":             "server_error",
				"error_description": "failed to sign statuslist+jwt",
			})
			return
		}

		w.Header().Set("Content-Type", StatusListMediaType)
		w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d", ttl))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, jwtStr)
	})
}

// ============================================================================
// Capability 3 — RFC 9470 OAuth 2.0 Step-Up Authentication Challenge Protocol
// ============================================================================

// StepUpTokenInfo represents the authenticated token attributes inspected by StepUpAuthMiddleware.
type StepUpTokenInfo struct {
	Subject  string
	ClientID string
	ACR      string
	AuthTime time.Time
	Scopes   []string
	Claims   *AccessTokenClaims
}

// StepUpTokenInspector extracts and validates a bearer/DPoP access token from r, returning its StepUpTokenInfo.
// `*OAuth2Server` implements StepUpTokenInspector directly.
type StepUpTokenInspector interface {
	InspectStepUpToken(r *http.Request) (*StepUpTokenInfo, error)
}

// StepUpTokenInspectorFunc adapts a function to StepUpTokenInspector.
type StepUpTokenInspectorFunc func(r *http.Request) (*StepUpTokenInfo, error)

// InspectStepUpToken implements StepUpTokenInspector.
func (f StepUpTokenInspectorFunc) InspectStepUpToken(r *http.Request) (*StepUpTokenInfo, error) {
	return f(r)
}

// StepUpPolicy defines the RFC 9470 authentication context class reference (`acr_values`)
// and authentication freshness (`max_age`) requirements for a protected resource.
type StepUpPolicy struct {
	RequiredACRValues []string
	RequiredACRs      []string
	MaxAge            time.Duration
	Realm             string
	Scope             string
	Now               func() time.Time
}

func (p StepUpPolicy) effectiveRequiredACRs() []string {
	if len(p.RequiredACRValues) == 0 && len(p.RequiredACRs) == 0 {
		return nil
	}
	out := make([]string, 0, len(p.RequiredACRValues)+len(p.RequiredACRs))
	for _, raw := range p.RequiredACRValues {
		if trimmed := strings.TrimSpace(raw); trimmed != "" && !slices.Contains(out, trimmed) {
			out = append(out, trimmed)
		}
	}
	for _, raw := range p.RequiredACRs {
		if trimmed := strings.TrimSpace(raw); trimmed != "" && !slices.Contains(out, trimmed) {
			out = append(out, trimmed)
		}
	}
	return out
}

// StepUpChallenge represents a parsed RFC 9470 `WWW-Authenticate` `insufficient_user_authentication` challenge.
type StepUpChallenge struct {
	Scheme           string   `json:"scheme"`
	Realm            string   `json:"realm,omitempty"`
	Error            string   `json:"error"`
	ErrorDescription string   `json:"error_description,omitempty"`
	ACRValues        []string `json:"acr_values,omitempty"`
	MaxAge           *int64   `json:"max_age,omitempty"`
	Scope            string   `json:"scope,omitempty"`
}

type stepUpTokenCtxKey struct{}

// WithStepUpToken attaches verified StepUpTokenInfo to ctx.
func WithStepUpToken(ctx context.Context, info *StepUpTokenInfo) context.Context {
	return context.WithValue(ctx, stepUpTokenCtxKey{}, info)
}

// StepUpTokenFromContext retrieves StepUpTokenInfo previously attached by StepUpAuthMiddleware.
func StepUpTokenFromContext(ctx context.Context) (*StepUpTokenInfo, bool) {
	v, ok := ctx.Value(stepUpTokenCtxKey{}).(*StepUpTokenInfo)
	return v, ok && v != nil
}

// InspectStepUpToken implements StepUpTokenInspector on *OAuth2Server, validating incoming
// Bearer or DPoP access tokens (including DPoP jkt and mTLS x5t#S256 PoP bindings) and returning
// their `(ACR, AuthTime, Scopes)` attributes.
func (s *OAuth2Server) InspectStepUpToken(r *http.Request) (*StepUpTokenInfo, error) {
	if s == nil || r == nil {
		return nil, ErrInvalidToken
	}
	if existing, ok := AccessTokenClaimsFromContext(r.Context()); ok && existing != nil {
		return stepUpInfoFromClaims(existing), nil
	}

	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if authz == "" {
		return nil, ErrInvalidToken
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
		return nil, ErrInvalidToken
	}
	if rawTok == "" {
		return nil, ErrInvalidToken
	}

	claims, err := s.VerifyAccessToken(r.Context(), rawTok, "", "", nil)
	if err != nil {
		return nil, err
	}

	if isDPoP {
		if claims.Confirmation == nil || claims.Confirmation.JKT == "" {
			return nil, ErrInvalidToken
		}
		if _, err := s.VerifyRequestDPoP(r, DPoPVerifyOptions{
			ExpectedAccessToken: rawTok,
			ExpectedJKT:         claims.Confirmation.JKT,
			RequireNonce:        s.cfg.RequireDPoPNonce,
		}); err != nil {
			return nil, err
		}
	} else if claims.Confirmation != nil && claims.Confirmation.JKT != "" {
		return nil, ErrInvalidToken
	}

	if claims.Confirmation != nil && claims.Confirmation.X5TS256 != "" {
		cert, certErr := ExtractClientCertificate(r, s.cfg.MTLSExtractOptions)
		if certErr != nil || cert == nil {
			return nil, ErrInvalidToken
		}
		thumb, thumbErr := ComputeCertThumbprintSHA256(cert)
		if thumbErr != nil || len(thumb) != len(claims.Confirmation.X5TS256) ||
			subtle.ConstantTimeCompare([]byte(thumb), []byte(claims.Confirmation.X5TS256)) != 1 {
			return nil, ErrInvalidToken
		}
	}

	return stepUpInfoFromClaims(claims), nil
}

func stepUpInfoFromClaims(claims *AccessTokenClaims) *StepUpTokenInfo {
	var authTime time.Time
	if claims.AuthTime > 0 {
		authTime = time.Unix(claims.AuthTime, 0).UTC()
	}
	return &StepUpTokenInfo{
		Subject:  claims.Subject,
		ClientID: claims.ClientID,
		ACR:      claims.ACR,
		AuthTime: authTime,
		Scopes:   slices.Clone(claims.Scopes),
		Claims:   claims,
	}
}

// StepUpMiddleware returns an http.Handler middleware adapter bound to s and policy.
func (s *OAuth2Server) StepUpMiddleware(policy StepUpPolicy) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return StepUpAuthMiddleware(s, policy, next)
	}
}

// StepUpAuthMiddleware enforces RFC 9470 OAuth 2.0 Step-Up Authentication Policy:
//   - Missing or invalid token -> `401 Unauthorized` with `WWW-Authenticate: Bearer error="invalid_token"`
//   - Token `ACR` not in `policy.RequiredACRValues` or `now - AuthTime > policy.MaxAge` -> `401 Unauthorized`
//     with RFC 9470 `WWW-Authenticate: Bearer realm="...", error="insufficient_user_authentication", acr_values="...", max_age=...`
func StepUpAuthMiddleware(verifier StepUpTokenInspector, policy StepUpPolicy, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if verifier == nil {
			writeStepUpInvalidToken(w, policy.Realm)
			return
		}

		info, err := verifier.InspectStepUpToken(r)
		if err != nil || info == nil {
			if errors.Is(err, ErrStoreUnavailable) {
				writeOAuthJSON(w, http.StatusServiceUnavailable, map[string]string{
					"error":             "temporarily_unavailable",
					"error_description": err.Error(),
				})
				return
			}
			writeStepUpInvalidToken(w, policy.Realm)
			return
		}

		now := time.Now().UTC()
		if policy.Now != nil {
			now = policy.Now().UTC()
		} else if srv, ok := verifier.(*OAuth2Server); ok && srv != nil {
			now = srv.now()
		}

		requiredACRs := policy.effectiveRequiredACRs()
		var failureReason string
		if len(requiredACRs) > 0 {
			matchedACR := false
			for _, reqACR := range requiredACRs {
				if trimmed := strings.TrimSpace(reqACR); trimmed != "" && info.ACR == trimmed {
					matchedACR = true
					break
				}
			}
			if !matchedACR {
				failureReason = "higher authentication context class (acr) required"
			}
		}

		if failureReason == "" && policy.MaxAge > 0 {
			if info.AuthTime.IsZero() || now.Sub(info.AuthTime) > policy.MaxAge {
				failureReason = "recent user re-authentication required (max_age exceeded)"
			}
		}

		if failureReason != "" {
			hdr := FormatWWWAuthenticateStepUp(policy, failureReason)
			w.Header().Set("WWW-Authenticate", hdr)
			body := map[string]any{
				"error":             ErrCodeInsufficientUserAuthentication,
				"error_description": failureReason,
			}
			if len(requiredACRs) > 0 {
				body["acr_values"] = strings.Join(requiredACRs, " ")
			}
			if policy.MaxAge > 0 {
				body["max_age"] = int64(policy.MaxAge / time.Second)
			}
			writeOAuthJSON(w, http.StatusUnauthorized, body)
			return
		}

		if reqScopes := strings.Fields(policy.Scope); len(reqScopes) > 0 {
			for _, sc := range reqScopes {
				if !slices.Contains(info.Scopes, sc) {
					var parts []string
					if realm := sanitizeAuthHeaderParam(policy.Realm); realm != "" {
						parts = append(parts, fmt.Sprintf(`realm="%s"`, realm))
					}
					parts = append(parts, `error="insufficient_scope"`)
					parts = append(parts, fmt.Sprintf(`scope="%s"`, sanitizeAuthHeaderParam(strings.Join(reqScopes, " "))))
					w.Header().Set("WWW-Authenticate", "Bearer "+strings.Join(parts, ", "))
					writeOAuthJSON(w, http.StatusForbidden, map[string]string{
						"error":             "insufficient_scope",
						"error_description": "access token lacks required scope",
					})
					return
				}
			}
		}

		ctx := WithStepUpToken(r.Context(), info)
		if info.Claims != nil {
			ctx = WithAccessTokenClaims(ctx, info.Claims)
		}
		if next != nil {
			next.ServeHTTP(w, r.WithContext(ctx))
		}
	})
}

func writeStepUpInvalidToken(w http.ResponseWriter, realm string) {
	var parts []string
	if cleanRealm := sanitizeAuthHeaderParam(realm); cleanRealm != "" {
		parts = append(parts, fmt.Sprintf(`realm="%s"`, cleanRealm))
	}
	parts = append(parts, `error="invalid_token"`, `error_description="missing, expired, or invalid access token"`)
	w.Header().Set("WWW-Authenticate", "Bearer "+strings.Join(parts, ", "))
	writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
		"error":             "invalid_token",
		"error_description": "missing, expired, or invalid access token",
	})
}

// FormatWWWAuthenticateStepUp formats an RFC 9470 §3 `WWW-Authenticate: Bearer ...` challenge header.
func FormatWWWAuthenticateStepUp(policy StepUpPolicy, description string) string {
	var params []string
	if realm := sanitizeAuthHeaderParam(policy.Realm); realm != "" {
		params = append(params, fmt.Sprintf(`realm="%s"`, realm))
	}
	params = append(params, fmt.Sprintf(`error="%s"`, ErrCodeInsufficientUserAuthentication))
	if desc := sanitizeAuthHeaderParam(description); desc != "" {
		params = append(params, fmt.Sprintf(`error_description="%s"`, desc))
	}
	var acrs []string
	for _, a := range policy.effectiveRequiredACRs() {
		if trimmed := sanitizeAuthHeaderParam(a); trimmed != "" {
			acrs = append(acrs, trimmed)
		}
	}
	if len(acrs) > 0 {
		params = append(params, fmt.Sprintf(`acr_values="%s"`, strings.Join(acrs, " ")))
	}
	if policy.MaxAge > 0 {
		sec := int64(policy.MaxAge / time.Second)
		if sec <= 0 {
			sec = 1
		}
		params = append(params, fmt.Sprintf("max_age=%d", sec))
	}
	if sc := sanitizeAuthHeaderParam(strings.Join(strings.Fields(policy.Scope), " ")); sc != "" {
		params = append(params, fmt.Sprintf(`scope="%s"`, sc))
	}
	return "Bearer " + strings.Join(params, ", ")
}

func sanitizeAuthHeaderParam(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch < 0x20 || ch == 0x7f || ch == '"' || ch == '\\' {
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

// ParseWWWAuthenticateStepUp parses an HTTP `WWW-Authenticate` header and returns `(challenge, true)`
// when it represents an RFC 9470 `insufficient_user_authentication` challenge.
func ParseWWWAuthenticateStepUp(header string) (*StepUpChallenge, bool) {
	trimmed := strings.TrimSpace(header)
	if trimmed == "" {
		return nil, false
	}
	spaceIdx := strings.IndexByte(trimmed, ' ')
	if spaceIdx <= 0 {
		return nil, false
	}
	scheme := strings.TrimSpace(trimmed[:spaceIdx])
	if !strings.EqualFold(scheme, "Bearer") && !strings.EqualFold(scheme, "DPoP") {
		return nil, false
	}
	rest := strings.TrimSpace(trimmed[spaceIdx+1:])
	params := parseAuthHeaderParams(rest)
	errCode := params["error"]
	if errCode != ErrCodeInsufficientUserAuthentication {
		return nil, false
	}

	ch := &StepUpChallenge{
		Scheme:           scheme,
		Realm:            params["realm"],
		Error:            errCode,
		ErrorDescription: params["error_description"],
		Scope:            params["scope"],
	}
	if acrRaw := strings.TrimSpace(params["acr_values"]); acrRaw != "" {
		ch.ACRValues = strings.Fields(acrRaw)
	}
	if maxAgeRaw, hasMaxAge := params["max_age"]; hasMaxAge && strings.TrimSpace(maxAgeRaw) != "" {
		sec, err := strconv.ParseInt(strings.TrimSpace(maxAgeRaw), 10, 64)
		if err != nil || sec < 0 {
			return nil, false
		}
		ch.MaxAge = &sec
	}
	return ch, true
}

func parseAuthHeaderParams(s string) map[string]string {
	out := make(map[string]string)
	i := 0
	n := len(s)
	for i < n {
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == ',') {
			i++
		}
		if i >= n {
			break
		}
		keyStart := i
		for i < n && s[i] != '=' && s[i] != ',' && s[i] != ' ' && s[i] != '\t' {
			i++
		}
		key := strings.ToLower(strings.TrimSpace(s[keyStart:i]))
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= n || s[i] != '=' {
			for i < n && s[i] != ',' {
				i++
			}
			continue
		}
		i++ // consume '='
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		var val string
		if s[i] == '"' {
			i++ // opening quote
			var sb strings.Builder
			for i < n {
				if s[i] == '\\' && i+1 < n {
					i++
					sb.WriteByte(s[i])
					i++
					continue
				}
				if s[i] == '"' {
					i++
					break
				}
				sb.WriteByte(s[i])
				i++
			}
			val = sb.String()
		} else {
			valStart := i
			for i < n && s[i] != ',' && s[i] != ' ' && s[i] != '\t' {
				i++
			}
			val = s[valStart:i]
		}
		if key != "" {
			out[key] = val
		}
		for i < n && s[i] != ',' {
			i++
		}
	}
	return out
}
