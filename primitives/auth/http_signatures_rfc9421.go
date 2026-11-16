package auth

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RFC 9421 HTTP Message Signature algorithm registry identifiers (§6.2.2).
const (
	HTTPSigAlgEd25519         = "ed25519"
	HTTPSigAlgECDSAP256SHA256 = "ecdsa-p256-sha256"
	HTTPSigAlgRSAPSSSHA512    = "rsa-pss-sha512"
	HTTPSigAlgRSAV15SHA256    = "rsa-v1_5-sha256"
	HTTPSigAlgHMACSHA256      = "hmac-sha256"

	defaultHTTPSigLabel        = "sig1"
	defaultMaxDigestBodyBytes  = 1 << 20 // 1 MiB
	defaultNonceCacheMax       = 16384
	defaultNonceCacheTTL       = 10 * time.Minute
	maxHTTPSignatureHeaderSize = 16 << 10
)

// ComputeContentDigestSHA256 computes an RFC 9530 Content-Digest header value
// formatted as an RFC 8941 byte sequence dictionary member: "sha-256=:<base64>:".
func ComputeContentDigestSHA256(body []byte) string {
	sum := sha256.Sum256(body)
	return "sha-256=:" + base64.StdEncoding.EncodeToString(sum[:]) + ":"
}

// VerifyContentDigestSHA256 validates the HTTP request's RFC 9530 Content-Digest sha-256 value
// against the request body (up to maxBodyBytes) in constant time and restores r.Body via
// io.NopCloser(bytes.NewReader(raw)) so downstream handlers can read the body normally.
func VerifyContentDigestSHA256(r *http.Request, maxBodyBytes int64) ([]byte, error) {
	if r == nil {
		return nil, ErrInvalidContentDigest
	}
	if maxBodyBytes <= 0 {
		maxBodyBytes = defaultMaxDigestBodyBytes
	}

	headerVals := r.Header.Values("Content-Digest")
	if len(headerVals) == 0 {
		return nil, ErrInvalidContentDigest
	}
	for _, hv := range headerVals {
		if containsForbiddenFieldChars(hv) || len(hv) > maxHTTPSignatureHeaderSize {
			return nil, ErrInvalidContentDigest
		}
	}
	expectedDigest, err := parseContentDigestSHA256Header(strings.Join(headerVals, ", "))
	if err != nil {
		return nil, err
	}

	var raw []byte
	if r.Body != nil && r.Body != http.NoBody {
		origBody := r.Body
		limited := io.LimitReader(origBody, maxBodyBytes+1)
		readBytes, readErr := io.ReadAll(limited)
		_ = origBody.Close()
		// Always restore what was read even if validation fails.
		r.Body = io.NopCloser(bytes.NewReader(readBytes))
		if readErr != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidContentDigest, readErr)
		}
		if int64(len(readBytes)) > maxBodyBytes {
			return nil, fmt.Errorf("%w: body exceeds %d bytes", ErrInvalidContentDigest, maxBodyBytes)
		}
		raw = readBytes
	} else {
		raw = []byte{}
		r.Body = io.NopCloser(bytes.NewReader(raw))
	}

	actual := sha256.Sum256(raw)
	if subtle.ConstantTimeCompare(expectedDigest, actual[:]) != 1 {
		return nil, ErrInvalidContentDigest
	}

	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(raw)), nil
	}
	return bytes.Clone(raw), nil
}

func parseContentDigestSHA256Header(rawDict string) ([]byte, error) {
	members, err := splitRFC8941TopLevelComma(rawDict)
	if err != nil || len(members) == 0 {
		return nil, ErrInvalidContentDigest
	}
	var found []byte
	seenKeys := make(map[string]struct{}, len(members))
	for _, m := range members {
		m = trimHTTPOWS(m)
		eq := strings.IndexByte(m, '=')
		if eq <= 0 {
			return nil, ErrInvalidContentDigest
		}
		key := m[:eq]
		if !isValidRFC8941Key(key) {
			return nil, ErrInvalidContentDigest
		}
		if _, dup := seenKeys[key]; dup {
			return nil, ErrInvalidContentDigest
		}
		seenKeys[key] = struct{}{}

		valPart := m[eq+1:]
		// Strip optional RFC 8941 member parameters (;param=...) after closing ':'.
		if !strings.HasPrefix(valPart, ":") {
			continue
		}
		endColon := strings.IndexByte(valPart[1:], ':')
		if endColon < 0 {
			return nil, ErrInvalidContentDigest
		}
		b64 := valPart[1 : 1+endColon]
		rest := trimHTTPOWS(valPart[1+endColon+1:])
		if rest != "" && !strings.HasPrefix(rest, ";") {
			return nil, ErrInvalidContentDigest
		}
		if key == "sha-256" {
			decoded, decErr := decodeStrictStdBase64(b64)
			if decErr != nil || len(decoded) != sha256.Size {
				return nil, ErrInvalidContentDigest
			}
			found = decoded
		}
	}
	if len(found) != sha256.Size {
		return nil, ErrInvalidContentDigest
	}
	return found, nil
}

type rfc9421ParamKind uint8

const (
	paramKindInt rfc9421ParamKind = iota + 1
	paramKindString
	paramKindToken
	paramKindBool
)

type rfc9421ParamKV struct {
	key    string
	kind   rfc9421ParamKind
	intVal int64
	strVal string
	boolV  bool
}

// RFC9421SignatureParams defines the covered components and signature metadata parameters
// serialized into "@signature-params" and Signature-Input per RFC 9421 §2.3.
type RFC9421SignatureParams struct {
	Label      string
	Components []string
	Created    int64
	Expires    int64
	KeyID      string
	Alg        string
	Nonce      string
	Tag        string
	// Status optionally supplies the 3-digit HTTP response status code when "@status" is covered.
	Status int

	hasCreated bool
	hasExpires bool
	rawParams  []rfc9421ParamKV
}

// SerializeSignatureParams formats the RFC 9421 inner list and parameters value
// (used for both the "@signature-params" signature base line and "Signature-Input: <label>=<value>").
func (p RFC9421SignatureParams) SerializeSignatureParams() (string, error) {
	seen := make(map[string]struct{}, len(p.Components))
	quotedItems := make([]string, 0, len(p.Components))
	for _, comp := range p.Components {
		if err := validateRFC9421ComponentIdentifier(comp); err != nil {
			return "", err
		}
		if _, dup := seen[comp]; dup {
			return "", fmt.Errorf("%w: duplicate covered component %q", ErrInvalidHTTPSignature, comp)
		}
		seen[comp] = struct{}{}
		quotedItems = append(quotedItems, `"`+comp+`"`)
	}

	var b strings.Builder
	b.WriteByte('(')
	b.WriteString(strings.Join(quotedItems, " "))
	b.WriteByte(')')

	if len(p.rawParams) > 0 {
		for _, kv := range p.rawParams {
			if !isValidRFC8941Key(kv.key) {
				return "", ErrInvalidHTTPSignature
			}
			b.WriteByte(';')
			b.WriteString(kv.key)
			switch kv.kind {
			case paramKindInt:
				b.WriteByte('=')
				b.WriteString(strconv.FormatInt(kv.intVal, 10))
			case paramKindString:
				escaped, err := formatRFC8941String(kv.strVal)
				if err != nil {
					return "", err
				}
				b.WriteByte('=')
				b.WriteString(escaped)
			case paramKindToken:
				if !isValidHTTPToken(kv.strVal) {
					return "", ErrInvalidHTTPSignature
				}
				b.WriteByte('=')
				b.WriteString(kv.strVal)
			case paramKindBool:
				if !kv.boolV {
					b.WriteString("=?0")
				}
			default:
				return "", ErrInvalidHTTPSignature
			}
		}
		return b.String(), nil
	}

	if p.hasCreated || p.Created > 0 {
		if p.Created < 0 {
			return "", ErrInvalidHTTPSignature
		}
		b.WriteString(";created=")
		b.WriteString(strconv.FormatInt(p.Created, 10))
	}
	if p.hasExpires || p.Expires > 0 {
		if p.Expires < 0 {
			return "", ErrInvalidHTTPSignature
		}
		b.WriteString(";expires=")
		b.WriteString(strconv.FormatInt(p.Expires, 10))
	}
	if p.KeyID != "" {
		escaped, err := formatRFC8941String(p.KeyID)
		if err != nil {
			return "", err
		}
		b.WriteString(";keyid=")
		b.WriteString(escaped)
	}
	if p.Alg != "" {
		escaped, err := formatRFC8941String(p.Alg)
		if err != nil {
			return "", err
		}
		b.WriteString(";alg=")
		b.WriteString(escaped)
	}
	if p.Nonce != "" {
		escaped, err := formatRFC8941String(p.Nonce)
		if err != nil {
			return "", err
		}
		b.WriteString(";nonce=")
		b.WriteString(escaped)
	}
	if p.Tag != "" {
		escaped, err := formatRFC8941String(p.Tag)
		if err != nil {
			return "", err
		}
		b.WriteString(";tag=")
		b.WriteString(escaped)
	}
	return b.String(), nil
}

// BuildRFC9421SignatureBase constructs the canonical signature base string per RFC 9421 §2.5.
// Supported derived components: @method, @target-uri, @authority, @scheme, @request-target,
// @path, @query, and @status, plus lowercased HTTP field names joined per RFC 9421 §2.1.
func BuildRFC9421SignatureBase(r *http.Request, params RFC9421SignatureParams) (string, error) {
	if r == nil {
		return "", ErrInvalidHTTPSignature
	}
	sigParamsVal, err := params.SerializeSignatureParams()
	if err != nil {
		return "", err
	}

	var lines []string
	if len(params.Components) > 0 {
		lines = make([]string, 0, len(params.Components)+1)
	} else {
		lines = make([]string, 0, 1)
	}

	for _, comp := range params.Components {
		val, compErr := resolveRFC9421ComponentValue(r, comp, params.Status)
		if compErr != nil {
			return "", compErr
		}
		if containsForbiddenFieldChars(val) {
			return "", fmt.Errorf("%w: newline or NUL injection in component %q", ErrInvalidHTTPSignature, comp)
		}
		lines = append(lines, `"`+comp+`": `+val)
	}

	lines = append(lines, `"@signature-params": `+sigParamsVal)
	return strings.Join(lines, "\n"), nil
}

func resolveRFC9421ComponentValue(r *http.Request, comp string, explicitStatus int) (string, error) {
	if strings.HasPrefix(comp, "@") {
		switch comp {
		case "@method":
			m := strings.ToUpper(strings.TrimSpace(r.Method))
			if m == "" {
				m = http.MethodGet
			}
			if !isValidHTTPToken(m) {
				return "", ErrInvalidHTTPSignature
			}
			return m, nil

		case "@scheme":
			return resolveRequestScheme(r)

		case "@authority":
			scheme, err := resolveRequestScheme(r)
			if err != nil {
				return "", err
			}
			return resolveRequestAuthority(r, scheme)

		case "@path":
			return resolveRequestPath(r)

		case "@query":
			if r.URL == nil {
				return "?", nil
			}
			if containsForbiddenFieldChars(r.URL.RawQuery) {
				return "", ErrInvalidHTTPSignature
			}
			return "?" + r.URL.RawQuery, nil

		case "@request-target":
			p, err := resolveRequestPath(r)
			if err != nil {
				return "", err
			}
			if r.URL != nil && (r.URL.RawQuery != "" || r.URL.ForceQuery) {
				if containsForbiddenFieldChars(r.URL.RawQuery) {
					return "", ErrInvalidHTTPSignature
				}
				return p + "?" + r.URL.RawQuery, nil
			}
			return p, nil

		case "@target-uri":
			scheme, err := resolveRequestScheme(r)
			if err != nil {
				return "", err
			}
			auth, err := resolveRequestAuthority(r, scheme)
			if err != nil {
				return "", err
			}
			reqTarget, err := resolveRFC9421ComponentValue(r, "@request-target", explicitStatus)
			if err != nil {
				return "", err
			}
			return scheme + "://" + auth + reqTarget, nil

		case "@status":
			code := explicitStatus
			if code == 0 && r.Response != nil {
				code = r.Response.StatusCode
			}
			if code < 100 || code > 599 {
				return "", fmt.Errorf("%w: @status requires valid 3-digit HTTP status code", ErrInvalidHTTPSignature)
			}
			return strconv.Itoa(code), nil

		default:
			return "", fmt.Errorf("%w: unsupported derived component %q", ErrInvalidHTTPSignature, comp)
		}
	}

	var rawVals []string
	if comp == "host" {
		rawVals = r.Header.Values("Host")
		if len(rawVals) == 0 && strings.TrimSpace(r.Host) != "" {
			rawVals = []string{r.Host}
		}
	} else {
		rawVals = r.Header.Values(comp)
	}
	if len(rawVals) == 0 {
		return "", fmt.Errorf("%w: header component %q not present on request", ErrHTTPSignatureMissingComponent, comp)
	}

	cleaned := make([]string, 0, len(rawVals))
	for _, v := range rawVals {
		if containsForbiddenFieldChars(v) {
			return "", fmt.Errorf("%w: forbidden CR/LF/NUL in header %q", ErrInvalidHTTPSignature, comp)
		}
		cleaned = append(cleaned, trimHTTPOWS(v))
	}
	return strings.Join(cleaned, ", "), nil
}

func resolveRequestScheme(r *http.Request) (string, error) {
	scheme := ""
	if r.URL != nil {
		scheme = strings.ToLower(strings.TrimSpace(r.URL.Scheme))
	}
	if scheme == "" {
		if r.TLS != nil {
			scheme = "https"
		} else {
			scheme = "http"
		}
	}
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("%w: unsupported @scheme %q", ErrInvalidHTTPSignature, scheme)
	}
	return scheme, nil
}

func resolveRequestAuthority(r *http.Request, scheme string) (string, error) {
	rawHost := strings.TrimSpace(r.Host)
	if rawHost == "" && r.URL != nil {
		rawHost = strings.TrimSpace(r.URL.Host)
	}
	if rawHost == "" {
		rawHost = strings.TrimSpace(r.Header.Get("Host"))
	}
	if rawHost == "" || containsForbiddenFieldChars(rawHost) || strings.ContainsAny(rawHost, " \t/@\\") {
		return "", fmt.Errorf("%w: missing or invalid @authority", ErrInvalidHTTPSignature)
	}

	host, port, splitErr := net.SplitHostPort(rawHost)
	if splitErr == nil {
		if host == "" {
			return "", ErrInvalidHTTPSignature
		}
		normHost := strings.ToLower(host)
		if strings.Contains(normHost, ":") && !strings.HasPrefix(normHost, "[") {
			normHost = "[" + normHost + "]"
		}
		if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") || port == "" {
			return normHost, nil
		}
		portNum, convErr := strconv.Atoi(port)
		if convErr != nil || portNum < 1 || portNum > 65535 {
			return "", ErrInvalidHTTPSignature
		}
		return normHost + ":" + port, nil
	}
	return strings.ToLower(rawHost), nil
}

func resolveRequestPath(r *http.Request) (string, error) {
	if r.URL == nil {
		return "/", nil
	}
	p := r.URL.EscapedPath()
	if p == "" {
		p = "/"
	}
	if !strings.HasPrefix(p, "/") || containsForbiddenFieldChars(p) {
		return "", ErrInvalidHTTPSignature
	}
	return p, nil
}

// SignRFC9421SignatureBase signs a canonical RFC 9421 signature base string with alg and privateKey.
// For "ecdsa-p256-sha256", it produces the exact 64-byte fixed-width raw r || s signature per RFC 9421 §3.3.3.
func SignRFC9421SignatureBase(signatureBase, alg string, privateKey any) ([]byte, error) {
	baseBytes := []byte(signatureBase)
	switch alg {
	case HTTPSigAlgEd25519:
		priv, ok := privateKey.(ed25519.PrivateKey)
		if !ok || len(priv) != ed25519.PrivateKeySize {
			return nil, fmt.Errorf("%w: ed25519 requires ed25519.PrivateKey", ErrInvalidHTTPSignature)
		}
		return ed25519.Sign(priv, baseBytes), nil

	case HTTPSigAlgECDSAP256SHA256:
		priv, ok := privateKey.(*ecdsa.PrivateKey)
		if !ok || priv == nil || priv.Curve != elliptic.P256() {
			return nil, fmt.Errorf("%w: ecdsa-p256-sha256 requires P-256 *ecdsa.PrivateKey", ErrInvalidHTTPSignature)
		}
		sum := sha256.Sum256(baseBytes)
		rInt, sInt, err := ecdsa.Sign(rand.Reader, priv, sum[:])
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidHTTPSignature, err)
		}
		rawRS := make([]byte, 64)
		rInt.FillBytes(rawRS[0:32])
		sInt.FillBytes(rawRS[32:64])
		return rawRS, nil

	case HTTPSigAlgRSAPSSSHA512:
		priv, ok := privateKey.(*rsa.PrivateKey)
		if !ok || priv == nil || priv.N == nil || priv.N.BitLen() < 2048 {
			return nil, fmt.Errorf("%w: rsa-pss-sha512 requires >= 2048-bit *rsa.PrivateKey", ErrInvalidHTTPSignature)
		}
		sum := sha512.Sum512(baseBytes)
		sig, err := rsa.SignPSS(rand.Reader, priv, crypto.SHA512, sum[:], &rsa.PSSOptions{
			SaltLength: 64,
			Hash:       crypto.SHA512,
		})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidHTTPSignature, err)
		}
		return sig, nil

	case HTTPSigAlgRSAV15SHA256:
		priv, ok := privateKey.(*rsa.PrivateKey)
		if !ok || priv == nil || priv.N == nil || priv.N.BitLen() < 2048 {
			return nil, fmt.Errorf("%w: rsa-v1_5-sha256 requires >= 2048-bit *rsa.PrivateKey", ErrInvalidHTTPSignature)
		}
		sum := sha256.Sum256(baseBytes)
		sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidHTTPSignature, err)
		}
		return sig, nil

	case HTTPSigAlgHMACSHA256:
		secret, ok := privateKey.([]byte)
		if !ok || len(secret) == 0 {
			return nil, fmt.Errorf("%w: hmac-sha256 requires non-empty []byte shared secret", ErrInvalidHTTPSignature)
		}
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write(baseBytes)
		return mac.Sum(nil), nil

	case HTTPSigAlgMLDSA65Ed25519:
		kp, ok := privateKey.(*CompositePQKeyPair)
		if !ok || kp == nil {
			return nil, fmt.Errorf("%w: mldsa65-ed25519 requires *CompositePQKeyPair", ErrInvalidHTTPSignature)
		}
		sig, err := pqCompSignInput(kp, baseBytes, CompositePQHTTPSigContext, false)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidHTTPSignature, err)
		}
		return sig, nil

	default:
		return nil, fmt.Errorf("%w: unsupported RFC 9421 algorithm %q", ErrInvalidHTTPSignature, alg)
	}
}

// VerifyRFC9421SignatureBase verifies sigBytes over signatureBase using alg and verificationKey.
// For "ecdsa-p256-sha256", it strictly enforces the 64-byte raw r || s encoding per RFC 9421 §3.3.3.
func VerifyRFC9421SignatureBase(signatureBase, alg string, verificationKey any, sigBytes []byte) error {
	if len(sigBytes) == 0 {
		return ErrInvalidHTTPSignature
	}
	baseBytes := []byte(signatureBase)

	switch alg {
	case HTTPSigAlgEd25519:
		pub, ok := extractEd25519VerifyKey(verificationKey)
		if !ok {
			return ErrInvalidHTTPSignature
		}
		if len(sigBytes) != ed25519.SignatureSize || !ed25519.Verify(pub, baseBytes, sigBytes) {
			return ErrInvalidHTTPSignature
		}
		return nil

	case HTTPSigAlgECDSAP256SHA256:
		pub, ok := extractECDSAP256VerifyKey(verificationKey)
		if !ok || len(sigBytes) != 64 {
			return ErrInvalidHTTPSignature
		}
		rInt := new(big.Int).SetBytes(sigBytes[0:32])
		sInt := new(big.Int).SetBytes(sigBytes[32:64])
		if rInt.Sign() <= 0 || sInt.Sign() <= 0 {
			return ErrInvalidHTTPSignature
		}
		sum := sha256.Sum256(baseBytes)
		if !ecdsa.Verify(pub, sum[:], rInt, sInt) {
			return ErrInvalidHTTPSignature
		}
		return nil

	case HTTPSigAlgRSAPSSSHA512:
		pub, ok := extractRSAVerifyKey(verificationKey)
		if !ok {
			return ErrInvalidHTTPSignature
		}
		sum := sha512.Sum512(baseBytes)
		if err := rsa.VerifyPSS(pub, crypto.SHA512, sum[:], sigBytes, &rsa.PSSOptions{
			SaltLength: 64,
			Hash:       crypto.SHA512,
		}); err != nil {
			return ErrInvalidHTTPSignature
		}
		return nil

	case HTTPSigAlgRSAV15SHA256:
		pub, ok := extractRSAVerifyKey(verificationKey)
		if !ok {
			return ErrInvalidHTTPSignature
		}
		sum := sha256.Sum256(baseBytes)
		if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sigBytes); err != nil {
			return ErrInvalidHTTPSignature
		}
		return nil

	case HTTPSigAlgHMACSHA256:
		secret, ok := verificationKey.([]byte)
		if !ok || len(secret) == 0 || len(sigBytes) != sha256.Size {
			return ErrInvalidHTTPSignature
		}
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write(baseBytes)
		expected := mac.Sum(nil)
		if !hmac.Equal(expected, sigBytes) {
			return ErrInvalidHTTPSignature
		}
		return nil

	case HTTPSigAlgMLDSA65Ed25519:
		provider, ok := verificationKey.(CompositePQPublicKeyProvider)
		if !ok || provider == nil || provider.CompositePublicKey() == nil {
			return ErrInvalidHTTPSignature
		}
		if err := pqCompVerifyInput(provider.CompositePublicKey(), baseBytes, sigBytes, CompositePQHTTPSigContext); err != nil {
			return ErrInvalidHTTPSignature
		}
		return nil

	default:
		return ErrInvalidHTTPSignature
	}
}

func extractEd25519VerifyKey(k any) (ed25519.PublicKey, bool) {
	switch v := k.(type) {
	case ed25519.PublicKey:
		return v, len(v) == ed25519.PublicKeySize
	case ed25519.PrivateKey:
		if len(v) != ed25519.PrivateKeySize {
			return nil, false
		}
		pub, ok := v.Public().(ed25519.PublicKey)
		return pub, ok
	default:
		return nil, false
	}
}

func extractECDSAP256VerifyKey(k any) (*ecdsa.PublicKey, bool) {
	switch v := k.(type) {
	case *ecdsa.PublicKey:
		return v, v != nil && v.Curve == elliptic.P256()
	case *ecdsa.PrivateKey:
		if v == nil || v.Curve != elliptic.P256() {
			return nil, false
		}
		return &v.PublicKey, true
	default:
		return nil, false
	}
}

func extractRSAVerifyKey(k any) (*rsa.PublicKey, bool) {
	switch v := k.(type) {
	case *rsa.PublicKey:
		return v, v != nil && v.N != nil && v.N.BitLen() >= 2048
	case *rsa.PrivateKey:
		if v == nil || v.N == nil || v.N.BitLen() < 2048 {
			return nil, false
		}
		return &v.PublicKey, true
	default:
		return nil, false
	}
}

func inferRFC9421AlgFromKey(privateKey any) string {
	switch v := privateKey.(type) {
	case ed25519.PrivateKey:
		return HTTPSigAlgEd25519
	case *ecdsa.PrivateKey:
		if v != nil && v.Curve == elliptic.P256() {
			return HTTPSigAlgECDSAP256SHA256
		}
	case *rsa.PrivateKey:
		return HTTPSigAlgRSAPSSSHA512
	case []byte:
		return HTTPSigAlgHMACSHA256
	case *CompositePQKeyPair:
		return HTTPSigAlgMLDSA65Ed25519
	}
	return ""
}

// HTTPSignatureSignOptions configures SignHTTPRequest.
type HTTPSignatureSignOptions struct {
	Label                string
	KeyID                string
	Alg                  string
	PrivateKey           any
	Components           []string
	IncludeContentDigest bool
	Created              time.Time
	Expires              time.Time
	TTL                  time.Duration
	Nonce                string
	GenerateNonce        bool
	Tag                  string
	Now                  func() time.Time
}

// SignHTTPRequest computes Content-Digest (when a body is present or requested), builds the
// RFC 9421 signature base, and writes Signature-Input and Signature headers onto r.
func SignHTTPRequest(r *http.Request, opts HTTPSignatureSignOptions) error {
	if r == nil {
		return ErrInvalidHTTPSignature
	}
	if r.Header == nil {
		r.Header = make(http.Header)
	}
	label := strings.TrimSpace(opts.Label)
	if label == "" {
		label = defaultHTTPSigLabel
	}
	if !isValidRFC8941Key(label) {
		return fmt.Errorf("%w: invalid signature label %q", ErrInvalidHTTPSignature, label)
	}

	alg := strings.TrimSpace(opts.Alg)
	if alg == "" {
		alg = inferRFC9421AlgFromKey(opts.PrivateKey)
	}
	if alg == "" {
		return fmt.Errorf("%w: missing RFC 9421 signing algorithm", ErrInvalidHTTPSignature)
	}

	components := make([]string, 0, len(opts.Components)+1)
	for _, c := range opts.Components {
		components = append(components, strings.ToLower(strings.TrimSpace(c)))
	}

	hasBody := r.Body != nil && r.Body != http.NoBody
	coversDigest := slices.Contains(components, "content-digest")
	needDigest := opts.IncludeContentDigest || coversDigest || hasBody

	if needDigest && r.Header.Get("Content-Digest") == "" {
		var bodyBytes []byte
		if hasBody {
			orig := r.Body
			readBytes, err := io.ReadAll(orig)
			_ = orig.Close()
			if err != nil {
				return fmt.Errorf("%w: reading request body: %v", ErrInvalidContentDigest, err)
			}
			bodyBytes = readBytes
			r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			r.ContentLength = int64(len(bodyBytes))
			r.GetBody = func() (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(bodyBytes)), nil
			}
		}
		r.Header.Set("Content-Digest", ComputeContentDigestSHA256(bodyBytes))
	}

	if len(components) == 0 {
		components = []string{"@method", "@target-uri"}
		if needDigest {
			components = append(components, "content-digest")
		}
	} else if opts.IncludeContentDigest && !coversDigest {
		components = append(components, "content-digest")
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	createdTime := opts.Created
	if createdTime.IsZero() {
		createdTime = nowFn()
	}
	expiresTime := opts.Expires
	if expiresTime.IsZero() && opts.TTL > 0 {
		expiresTime = createdTime.Add(opts.TTL)
	}

	nonce := opts.Nonce
	if nonce == "" && opts.GenerateNonce {
		generated, err := randomBase64URL(16)
		if err != nil {
			return err
		}
		nonce = generated
	}

	params := RFC9421SignatureParams{
		Label:      label,
		Components: components,
		Created:    createdTime.Unix(),
		KeyID:      opts.KeyID,
		Alg:        alg,
		Nonce:      nonce,
		Tag:        opts.Tag,
		hasCreated: true,
	}
	if !expiresTime.IsZero() {
		params.Expires = expiresTime.Unix()
		params.hasExpires = true
	}

	sigInputVal, err := params.SerializeSignatureParams()
	if err != nil {
		return err
	}
	sigBase, err := BuildRFC9421SignatureBase(r, params)
	if err != nil {
		return err
	}
	sigBytes, err := SignRFC9421SignatureBase(sigBase, alg, opts.PrivateKey)
	if err != nil {
		return err
	}
	sigHeaderVal := label + "=:" + base64.StdEncoding.EncodeToString(sigBytes) + ":"
	inputHeaderVal := label + "=" + sigInputVal

	setOrReplaceDictionaryHeader(r.Header, "Signature-Input", label, inputHeaderVal)
	setOrReplaceDictionaryHeader(r.Header, "Signature", label, sigHeaderVal)
	return nil
}

func setOrReplaceDictionaryHeader(h http.Header, headerName, label, memberExpr string) {
	existing := h.Values(headerName)
	if len(existing) == 0 {
		h.Set(headerName, memberExpr)
		return
	}
	joined := strings.Join(existing, ", ")
	parts, err := splitRFC8941TopLevelComma(joined)
	if err != nil {
		h.Set(headerName, memberExpr)
		return
	}
	kept := make([]string, 0, len(parts)+1)
	replaced := false
	for _, p := range parts {
		trimmed := trimHTTPOWS(p)
		if strings.HasPrefix(trimmed, label+"=") {
			kept = append(kept, memberExpr)
			replaced = true
		} else if trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	if !replaced {
		kept = append(kept, memberExpr)
	}
	h.Set(headerName, strings.Join(kept, ", "))
}

// HTTPSignatureNonceCache provides bounded, thread-safe anti-replay tracking for RFC 9421 signature nonces.
type HTTPSignatureNonceCache struct {
	mu         sync.Mutex
	maxEntries int
	defaultTTL time.Duration
	entries    map[string]time.Time
	order      []string
}

// NewHTTPSignatureNonceCache creates a bounded nonce replay cache.
func NewHTTPSignatureNonceCache(maxEntries int, defaultTTL time.Duration) *HTTPSignatureNonceCache {
	if maxEntries <= 0 {
		maxEntries = defaultNonceCacheMax
	}
	if defaultTTL <= 0 {
		defaultTTL = defaultNonceCacheTTL
	}
	return &HTTPSignatureNonceCache{
		maxEntries: maxEntries,
		defaultTTL: defaultTTL,
		entries:    make(map[string]time.Time),
	}
}

// CheckAndRecord records (keyScope, nonce) until expiresAt (or now+defaultTTL when expiresAt is zero)
// and returns ErrHTTPSignatureReplayed if an unexpired entry already exists.
func (c *HTTPSignatureNonceCache) CheckAndRecord(keyScope, nonce string, expiresAt, now time.Time) error {
	if c == nil || nonce == "" {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if expiresAt.IsZero() || !expiresAt.After(now) {
		expiresAt = now.Add(c.defaultTTL)
	}
	cacheKey := sha256Hex("httpsig-nonce:" + keyScope + ":" + nonce)

	c.mu.Lock()
	defer c.mu.Unlock()

	if existingExp, exists := c.entries[cacheKey]; exists {
		if now.Before(existingExp) {
			return ErrHTTPSignatureReplayed
		}
		delete(c.entries, cacheKey)
	}

	if len(c.entries) >= c.maxEntries {
		c.evictLocked(now)
	}
	c.entries[cacheKey] = expiresAt
	c.order = append(c.order, cacheKey)
	return nil
}

func (c *HTTPSignatureNonceCache) evictLocked(now time.Time) {
	kept := c.order[:0]
	for _, k := range c.order {
		exp, ok := c.entries[k]
		if !ok {
			continue
		}
		if !now.Before(exp) {
			delete(c.entries, k)
			continue
		}
		kept = append(kept, k)
	}
	c.order = kept

	for len(c.entries) >= c.maxEntries && len(c.order) > 0 {
		oldest := c.order[0]
		c.order = c.order[1:]
		delete(c.entries, oldest)
	}
}

// HTTPSignatureKeyResolver dynamically resolves a verification key for (keyID, alg).
type HTTPSignatureKeyResolver func(ctx context.Context, keyID, alg string) (any, error)

// HTTPSignatureVerifyOptions configures VerifyHTTPRequestSignature and HTTPSignatureMiddleware.
type HTTPSignatureVerifyOptions struct {
	Label                string
	VerificationKeys     map[string]any
	PublicKey            any
	KeyResolver          HTTPSignatureKeyResolver
	AllowedAlgorithms    []string
	RequiredComponents   []string
	RequireContentDigest bool
	RequireNonce         bool
	RequireExpires       bool
	MaxBodyBytes         int64
	MaxAge               time.Duration
	ClockSkew            time.Duration
	NonceCache           *HTTPSignatureNonceCache
	Now                  func() time.Time
}

// VerifiedHTTPSignature contains the verified metadata and covered components of an RFC 9421 request signature.
type VerifiedHTTPSignature struct {
	Label                 string
	KeyID                 string
	Alg                   string
	Components            []string
	Created               time.Time
	Expires               time.Time
	Nonce                 string
	Tag                   string
	ContentDigestVerified bool
	SignatureBase         string
}

// VerifyHTTPRequestSignature parses Signature-Input and Signature, validates timestamps, mandatory
// components, Content-Digest (while preserving r.Body), cryptographic signature, and nonce replay state.
func VerifyHTTPRequestSignature(r *http.Request, opts HTTPSignatureVerifyOptions) (*VerifiedHTTPSignature, error) {
	if r == nil {
		return nil, ErrInvalidHTTPSignature
	}
	sigInputVals := r.Header.Values("Signature-Input")
	sigVals := r.Header.Values("Signature")
	if len(sigInputVals) == 0 || len(sigVals) == 0 {
		return nil, ErrInvalidHTTPSignature
	}
	for _, v := range sigInputVals {
		if containsForbiddenFieldChars(v) || len(v) > maxHTTPSignatureHeaderSize {
			return nil, ErrInvalidHTTPSignature
		}
	}
	for _, v := range sigVals {
		if containsForbiddenFieldChars(v) || len(v) > maxHTTPSignatureHeaderSize {
			return nil, ErrInvalidHTTPSignature
		}
	}

	parsedInputs, inputOrder, err := parseSignatureInputDictionary(strings.Join(sigInputVals, ", "))
	if err != nil {
		return nil, err
	}
	parsedSigs, err := parseSignatureByteSequenceDictionary(strings.Join(sigVals, ", "))
	if err != nil {
		return nil, err
	}

	var targetLabel string
	if strings.TrimSpace(opts.Label) != "" {
		targetLabel = strings.TrimSpace(opts.Label)
	} else {
		for _, lbl := range inputOrder {
			if _, ok := parsedSigs[lbl]; ok {
				targetLabel = lbl
				break
			}
		}
	}
	if targetLabel == "" {
		return nil, ErrInvalidHTTPSignature
	}

	params, hasInput := parsedInputs[targetLabel]
	sigBytes, hasSig := parsedSigs[targetLabel]
	if !hasInput || !hasSig {
		return nil, ErrInvalidHTTPSignature
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	now := nowFn()
	skew := max(opts.ClockSkew, 0)

	if params.hasCreated {
		createdTime := time.Unix(params.Created, 0).UTC()
		if skew == 0 {
			if params.Created > now.Unix() {
				return nil, ErrHTTPSignatureExpired
			}
		} else if createdTime.After(now.Add(skew)) {
			return nil, ErrHTTPSignatureExpired
		}
		if opts.MaxAge > 0 && now.Sub(createdTime) > opts.MaxAge+skew {
			return nil, ErrHTTPSignatureExpired
		}
	} else if opts.MaxAge > 0 {
		return nil, ErrHTTPSignatureExpired
	}

	if params.hasExpires {
		expiresTime := time.Unix(params.Expires, 0).UTC()
		if params.hasCreated && params.Expires < params.Created {
			return nil, ErrHTTPSignatureExpired
		}
		if now.After(expiresTime.Add(skew)) {
			return nil, ErrHTTPSignatureExpired
		}
	} else if opts.RequireExpires {
		return nil, ErrHTTPSignatureExpired
	}

	if opts.RequireNonce && params.Nonce == "" {
		return nil, ErrHTTPSignatureMissingComponent
	}

	for _, reqComp := range opts.RequiredComponents {
		normReq := strings.ToLower(strings.TrimSpace(reqComp))
		if normReq != "" && !slices.Contains(params.Components, normReq) {
			return nil, fmt.Errorf("%w: missing required component %q", ErrHTTPSignatureMissingComponent, normReq)
		}
	}

	coversContentDigest := slices.Contains(params.Components, "content-digest")
	if opts.RequireContentDigest && !coversContentDigest {
		return nil, fmt.Errorf("%w: missing required component \"content-digest\"", ErrHTTPSignatureMissingComponent)
	}

	contentDigestVerified := false
	if coversContentDigest || opts.RequireContentDigest {
		if _, err := VerifyContentDigestSHA256(r, opts.MaxBodyBytes); err != nil {
			return nil, err
		}
		contentDigestVerified = true
	}

	verifyKey, resolvedAlg, err := resolveHTTPSignatureVerifyKey(r.Context(), params, opts)
	if err != nil {
		return nil, err
	}
	if len(opts.AllowedAlgorithms) > 0 && !slices.Contains(opts.AllowedAlgorithms, resolvedAlg) {
		return nil, fmt.Errorf("%w: algorithm %q not permitted", ErrInvalidHTTPSignature, resolvedAlg)
	}

	sigBase, err := BuildRFC9421SignatureBase(r, params)
	if err != nil {
		return nil, err
	}
	if err := VerifyRFC9421SignatureBase(sigBase, resolvedAlg, verifyKey, sigBytes); err != nil {
		return nil, err
	}

	if opts.NonceCache != nil && params.Nonce != "" {
		var replayExp time.Time
		if params.hasExpires {
			replayExp = time.Unix(params.Expires, 0).UTC().Add(skew)
		} else if opts.MaxAge > 0 {
			replayExp = now.Add(opts.MaxAge + skew)
		}
		if err := opts.NonceCache.CheckAndRecord(params.KeyID, params.Nonce, replayExp, now); err != nil {
			return nil, err
		}
	}

	out := &VerifiedHTTPSignature{
		Label:                 targetLabel,
		KeyID:                 params.KeyID,
		Alg:                   resolvedAlg,
		Components:            slices.Clone(params.Components),
		Nonce:                 params.Nonce,
		Tag:                   params.Tag,
		ContentDigestVerified: contentDigestVerified,
		SignatureBase:         sigBase,
	}
	if params.hasCreated {
		out.Created = time.Unix(params.Created, 0).UTC()
	}
	if params.hasExpires {
		out.Expires = time.Unix(params.Expires, 0).UTC()
	}
	return out, nil
}

func resolveHTTPSignatureVerifyKey(ctx context.Context, params RFC9421SignatureParams, opts HTTPSignatureVerifyOptions) (any, string, error) {
	var key any
	if opts.KeyResolver != nil {
		resolved, err := opts.KeyResolver(ctx, params.KeyID, params.Alg)
		if err != nil || resolved == nil {
			return nil, "", ErrInvalidHTTPSignature
		}
		key = resolved
	} else if len(opts.VerificationKeys) > 0 {
		if params.KeyID == "" {
			return nil, "", ErrInvalidHTTPSignature
		}
		k, ok := opts.VerificationKeys[params.KeyID]
		if !ok || k == nil {
			return nil, "", ErrInvalidHTTPSignature
		}
		key = k
	} else if opts.PublicKey != nil {
		key = opts.PublicKey
	} else {
		return nil, "", ErrInvalidHTTPSignature
	}

	alg := params.Alg
	if alg == "" {
		switch key.(type) {
		case ed25519.PublicKey, ed25519.PrivateKey:
			alg = HTTPSigAlgEd25519
		case *ecdsa.PublicKey, *ecdsa.PrivateKey:
			alg = HTTPSigAlgECDSAP256SHA256
		case *rsa.PublicKey, *rsa.PrivateKey:
			alg = HTTPSigAlgRSAPSSSHA512
		case []byte:
			alg = HTTPSigAlgHMACSHA256
		case CompositePQPublicKeyProvider:
			alg = HTTPSigAlgMLDSA65Ed25519
		}
	}
	if alg == "" {
		return nil, "", ErrInvalidHTTPSignature
	}
	return key, alg, nil
}

type httpSignatureContextKey struct{}

// WithHTTPSignature attaches a VerifiedHTTPSignature to ctx.
func WithHTTPSignature(ctx context.Context, sig *VerifiedHTTPSignature) context.Context {
	return context.WithValue(ctx, httpSignatureContextKey{}, sig)
}

// HTTPSignatureFromContext retrieves a VerifiedHTTPSignature previously verified by HTTPSignatureMiddleware.
func HTTPSignatureFromContext(ctx context.Context) (*VerifiedHTTPSignature, bool) {
	if ctx == nil {
		return nil, false
	}
	sig, ok := ctx.Value(httpSignatureContextKey{}).(*VerifiedHTTPSignature)
	return sig, ok && sig != nil
}

// HTTPSignatureMiddleware verifies incoming RFC 9421 HTTP Message Signatures and attaches
// *VerifiedHTTPSignature to r.Context() (retrievable via HTTPSignatureFromContext).
func HTTPSignatureMiddleware(opts HTTPSignatureVerifyOptions) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			verified, err := VerifyHTTPRequestSignature(r, opts)
			if err != nil {
				writeAuthError(w, r, http.StatusUnauthorized, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(WithHTTPSignature(r.Context(), verified)))
		})
	}
}

func parseSignatureInputDictionary(raw string) (map[string]RFC9421SignatureParams, []string, error) {
	members, err := splitRFC8941TopLevelComma(raw)
	if err != nil || len(members) == 0 {
		return nil, nil, ErrInvalidHTTPSignature
	}
	out := make(map[string]RFC9421SignatureParams, len(members))
	order := make([]string, 0, len(members))

	for _, m := range members {
		m = trimHTTPOWS(m)
		eq := strings.IndexByte(m, '=')
		if eq <= 0 {
			return nil, nil, ErrInvalidHTTPSignature
		}
		label := m[:eq]
		if !isValidRFC8941Key(label) {
			return nil, nil, ErrInvalidHTTPSignature
		}
		if _, dup := out[label]; dup {
			return nil, nil, ErrInvalidHTTPSignature
		}
		parsed, err := parseSingleSignatureParams(label, trimHTTPOWS(m[eq+1:]))
		if err != nil {
			return nil, nil, err
		}
		out[label] = parsed
		order = append(order, label)
	}
	return out, order, nil
}

func parseSingleSignatureParams(label, val string) (RFC9421SignatureParams, error) {
	var zero RFC9421SignatureParams
	if !strings.HasPrefix(val, "(") {
		return zero, ErrInvalidHTTPSignature
	}
	i := 1
	var comps []string
	seenComps := make(map[string]struct{})
	for i < len(val) {
		for i < len(val) && val[i] == ' ' {
			i++
		}
		if i >= len(val) {
			return zero, ErrInvalidHTTPSignature
		}
		if val[i] == ')' {
			i++
			break
		}
		if val[i] != '"' {
			return zero, ErrInvalidHTTPSignature
		}
		strVal, nextIdx, err := consumeRFC8941QuotedString(val, i)
		if err != nil {
			return zero, ErrInvalidHTTPSignature
		}
		if err := validateRFC9421ComponentIdentifier(strVal); err != nil {
			return zero, err
		}
		if _, dup := seenComps[strVal]; dup {
			return zero, ErrInvalidHTTPSignature
		}
		seenComps[strVal] = struct{}{}
		comps = append(comps, strVal)
		i = nextIdx
		if i < len(val) && val[i] != ' ' && val[i] != ')' {
			return zero, ErrInvalidHTTPSignature
		}
	}
	if i == 0 || val[i-1] != ')' {
		return zero, ErrInvalidHTTPSignature
	}

	res := RFC9421SignatureParams{
		Label:      label,
		Components: comps,
	}
	seenParams := make(map[string]struct{})
	for i < len(val) {
		for i < len(val) && (val[i] == ' ' || val[i] == '\t') {
			i++
		}
		if i >= len(val) {
			break
		}
		if val[i] != ';' {
			return zero, ErrInvalidHTTPSignature
		}
		i++
		for i < len(val) && (val[i] == ' ' || val[i] == '\t') {
			i++
		}
		keyStart := i
		for i < len(val) && val[i] != '=' && val[i] != ';' && val[i] != ' ' && val[i] != '\t' {
			i++
		}
		paramKey := val[keyStart:i]
		if !isValidRFC8941Key(paramKey) {
			return zero, ErrInvalidHTTPSignature
		}
		if _, dup := seenParams[paramKey]; dup {
			return zero, ErrInvalidHTTPSignature
		}
		seenParams[paramKey] = struct{}{}

		if i >= len(val) || val[i] != '=' {
			res.rawParams = append(res.rawParams, rfc9421ParamKV{key: paramKey, kind: paramKindBool, boolV: true})
			continue
		}
		i++ // consume '='
		if i >= len(val) {
			return zero, ErrInvalidHTTPSignature
		}

		if val[i] == '"' {
			s, nextIdx, err := consumeRFC8941QuotedString(val, i)
			if err != nil {
				return zero, ErrInvalidHTTPSignature
			}
			i = nextIdx
			res.rawParams = append(res.rawParams, rfc9421ParamKV{key: paramKey, kind: paramKindString, strVal: s})
			switch paramKey {
			case "keyid":
				res.KeyID = s
			case "alg":
				res.Alg = s
			case "nonce":
				res.Nonce = s
			case "tag":
				res.Tag = s
			case "created", "expires":
				return zero, ErrInvalidHTTPSignature
			}
		} else if val[i] == '?' {
			if i+2 > len(val) || (val[i+1] != '0' && val[i+1] != '1') {
				return zero, ErrInvalidHTTPSignature
			}
			bVal := val[i+1] == '1'
			i += 2
			res.rawParams = append(res.rawParams, rfc9421ParamKV{key: paramKey, kind: paramKindBool, boolV: bVal})
		} else if val[i] == '-' || (val[i] >= '0' && val[i] <= '9') {
			numStart := i
			if val[i] == '-' {
				i++
			}
			for i < len(val) && val[i] >= '0' && val[i] <= '9' {
				i++
			}
			n, err := strconv.ParseInt(val[numStart:i], 10, 64)
			if err != nil {
				return zero, ErrInvalidHTTPSignature
			}
			res.rawParams = append(res.rawParams, rfc9421ParamKV{key: paramKey, kind: paramKindInt, intVal: n})
			switch paramKey {
			case "created":
				if n < 0 {
					return zero, ErrInvalidHTTPSignature
				}
				res.Created = n
				res.hasCreated = true
			case "expires":
				if n < 0 {
					return zero, ErrInvalidHTTPSignature
				}
				res.Expires = n
				res.hasExpires = true
			case "keyid", "alg", "nonce", "tag":
				return zero, ErrInvalidHTTPSignature
			}
		} else {
			tokStart := i
			for i < len(val) && val[i] != ';' && val[i] != ' ' && val[i] != '\t' {
				i++
			}
			tok := val[tokStart:i]
			if !isValidHTTPToken(tok) {
				return zero, ErrInvalidHTTPSignature
			}
			if paramKey == "created" || paramKey == "expires" || paramKey == "keyid" || paramKey == "alg" || paramKey == "nonce" || paramKey == "tag" {
				return zero, ErrInvalidHTTPSignature
			}
			res.rawParams = append(res.rawParams, rfc9421ParamKV{key: paramKey, kind: paramKindToken, strVal: tok})
		}
	}
	return res, nil
}

func parseSignatureByteSequenceDictionary(raw string) (map[string][]byte, error) {
	members, err := splitRFC8941TopLevelComma(raw)
	if err != nil || len(members) == 0 {
		return nil, ErrInvalidHTTPSignature
	}
	out := make(map[string][]byte, len(members))
	for _, m := range members {
		m = trimHTTPOWS(m)
		eq := strings.IndexByte(m, '=')
		if eq <= 0 {
			return nil, ErrInvalidHTTPSignature
		}
		label := m[:eq]
		if !isValidRFC8941Key(label) {
			return nil, ErrInvalidHTTPSignature
		}
		if _, dup := out[label]; dup {
			return nil, ErrInvalidHTTPSignature
		}
		valPart := trimHTTPOWS(m[eq+1:])
		if !strings.HasPrefix(valPart, ":") {
			return nil, ErrInvalidHTTPSignature
		}
		endColon := strings.IndexByte(valPart[1:], ':')
		if endColon < 0 {
			return nil, ErrInvalidHTTPSignature
		}
		b64 := valPart[1 : 1+endColon]
		rest := trimHTTPOWS(valPart[1+endColon+1:])
		if rest != "" && !strings.HasPrefix(rest, ";") {
			return nil, ErrInvalidHTTPSignature
		}
		decoded, decErr := decodeStrictStdBase64(b64)
		if decErr != nil || len(decoded) == 0 {
			return nil, ErrInvalidHTTPSignature
		}
		out[label] = decoded
	}
	return out, nil
}

func splitRFC8941TopLevelComma(s string) ([]string, error) {
	var parts []string
	inQuotes := false
	inBytes := false
	inParens := false
	start := 0

	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inQuotes {
			if ch == '\\' {
				i++
				if i >= len(s) {
					return nil, errors.New("unterminated escape")
				}
				continue
			}
			if ch == '"' {
				inQuotes = false
			}
			continue
		}
		if inBytes {
			if ch == ':' {
				inBytes = false
			}
			continue
		}
		switch ch {
		case '"':
			inQuotes = true
		case ':':
			inBytes = true
		case '(':
			if inParens {
				return nil, errors.New("nested inner list")
			}
			inParens = true
		case ')':
			if !inParens {
				return nil, errors.New("unmatched paren")
			}
			inParens = false
		case ',':
			if !inParens {
				part := trimHTTPOWS(s[start:i])
				if part == "" {
					return nil, errors.New("empty dictionary member")
				}
				parts = append(parts, part)
				start = i + 1
			}
		}
	}
	if inQuotes || inBytes || inParens {
		return nil, errors.New("unterminated structured field")
	}
	tail := trimHTTPOWS(s[start:])
	if tail != "" {
		parts = append(parts, tail)
	}
	return parts, nil
}

func consumeRFC8941QuotedString(s string, start int) (string, int, error) {
	if start >= len(s) || s[start] != '"' {
		return "", 0, ErrInvalidHTTPSignature
	}
	var b strings.Builder
	for i := start + 1; i < len(s); i++ {
		ch := s[i]
		if ch == '\\' {
			i++
			if i >= len(s) || (s[i] != '"' && s[i] != '\\') {
				return "", 0, ErrInvalidHTTPSignature
			}
			b.WriteByte(s[i])
			continue
		}
		if ch == '"' {
			return b.String(), i + 1, nil
		}
		if ch < 0x20 || ch > 0x7e {
			return "", 0, ErrInvalidHTTPSignature
		}
		b.WriteByte(ch)
	}
	return "", 0, ErrInvalidHTTPSignature
}

func formatRFC8941String(s string) (string, error) {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch < 0x20 || ch > 0x7e {
			return "", fmt.Errorf("%w: invalid character in RFC 8941 string", ErrInvalidHTTPSignature)
		}
		if ch == '"' || ch == '\\' {
			b.WriteByte('\\')
		}
		b.WriteByte(ch)
	}
	b.WriteByte('"')
	return b.String(), nil
}

func validateRFC9421ComponentIdentifier(comp string) error {
	if comp == "" || containsForbiddenFieldChars(comp) {
		return ErrInvalidHTTPSignature
	}
	if strings.HasPrefix(comp, "@") {
		switch comp {
		case "@method", "@target-uri", "@authority", "@scheme", "@request-target", "@path", "@query", "@status":
			return nil
		default:
			return fmt.Errorf("%w: unsupported derived component %q", ErrInvalidHTTPSignature, comp)
		}
	}
	// RFC 9421 §2.1: HTTP field component names MUST be lowercase HTTP tokens.
	for i := 0; i < len(comp); i++ {
		ch := comp[i]
		if ch >= 'A' && ch <= 'Z' {
			return fmt.Errorf("%w: HTTP field component %q must be lowercase", ErrInvalidHTTPSignature, comp)
		}
		if !isHTTPTokenByte(ch) {
			return fmt.Errorf("%w: invalid HTTP field component %q", ErrInvalidHTTPSignature, comp)
		}
	}
	return nil
}

func isValidRFC8941Key(k string) bool {
	if len(k) == 0 || len(k) > 64 {
		return false
	}
	c0 := k[0]
	if (c0 < 'a' || c0 > 'z') && c0 != '*' {
		return false
	}
	for i := 1; i < len(k); i++ {
		c := k[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.' || c == '*' {
			continue
		}
		return false
	}
	return true
}

func isValidHTTPToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isHTTPTokenByte(s[i]) {
			return false
		}
	}
	return true
}

func isHTTPTokenByte(b byte) bool {
	if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') {
		return true
	}
	switch b {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	default:
		return false
	}
}

func containsForbiddenFieldChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '\r' || s[i] == '\n' || s[i] == 0x00 {
			return true
		}
	}
	return false
}

func trimHTTPOWS(s string) string {
	start := 0
	for start < len(s) && (s[start] == ' ' || s[start] == '\t') {
		start++
	}
	end := len(s)
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t') {
		end--
	}
	return s[start:end]
}

func decodeStrictStdBase64(s string) ([]byte, error) {
	if strings.ContainsAny(s, " \t\r\n") {
		return nil, errors.New("whitespace in base64")
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '+' || c == '/' || c == '=' {
			continue
		}
		return nil, errors.New("non-std base64 char")
	}
	return base64.StdEncoding.DecodeString(s)
}
