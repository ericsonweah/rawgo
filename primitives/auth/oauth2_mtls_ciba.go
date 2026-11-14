package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ============================================================================
// RFC 8705: OAuth 2.0 Mutual-TLS Client Authentication & Certificate-Bound Tokens
// ============================================================================

type clientCertCtxKey struct{}
type httpClientAuthMetaKey struct{}

type httpClientAuthMeta struct {
	fromHTTP            bool
	usedBasic           bool
	usedPostSecret      bool
	clientAssertionType string
	clientAssertion     string
	requestTargetURI    string
	clientCert          *x509.Certificate
	peerChain           []*x509.Certificate
	certThumbprint      string
}

// WithClientCertificate attaches a verified or extracted X.509 client leaf certificate to ctx.
func WithClientCertificate(ctx context.Context, cert *x509.Certificate) context.Context {
	return context.WithValue(ctx, clientCertCtxKey{}, cert)
}

// ClientCertificateFromContext retrieves an X.509 client leaf certificate from ctx if present.
func ClientCertificateFromContext(ctx context.Context) (*x509.Certificate, bool) {
	c, ok := ctx.Value(clientCertCtxKey{}).(*x509.Certificate)
	return c, ok && c != nil
}

// ComputeCertThumbprintSHA256 computes the RFC 8705 §3.1 X.509 Certificate SHA-256 Thumbprint
// (`x5t#S256` = base64url-nopad(SHA-256(cert.Raw))). Nil certificates or empty DER bytes are rejected.
func ComputeCertThumbprintSHA256(cert *x509.Certificate) (string, error) {
	if cert == nil || len(cert.Raw) == 0 {
		return "", ErrInvalidClientCertificate
	}
	sum := sha256.Sum256(cert.Raw)
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// MTLSExtractOptions configures how ExtractClientCertificate obtains a caller's X.509 leaf certificate.
type MTLSExtractOptions struct {
	// TrustClientCertHeader enables reverse-proxy client certificate header parsing (RFC 9440 Client-Cert
	// `:base64-der:` or URL-escaped PEM). Secure-by-default: when false (the default), any Client-Cert
	// HTTP header is completely ignored so spoofed headers can never bypass mTLS!
	TrustClientCertHeader bool
	// ClientCertHeader overrides the HTTP header name inspected when TrustClientCertHeader is true
	// (defaults to "Client-Cert").
	ClientCertHeader string
}

// ExtractClientCertificate extracts the caller's X.509 leaf certificate from r.TLS.PeerCertificates[0]
// or, ONLY when opts.TrustClientCertHeader is true, from the configured reverse-proxy header (RFC 9440
// `:base64-der:` or URL-escaped PEM).
func ExtractClientCertificate(r *http.Request, opts MTLSExtractOptions) (*x509.Certificate, error) {
	if r == nil {
		return nil, ErrMTLSRequired
	}
	if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
		leaf := r.TLS.PeerCertificates[0]
		if leaf == nil || len(leaf.Raw) == 0 {
			return nil, ErrInvalidClientCertificate
		}
		return leaf, nil
	}

	if !opts.TrustClientCertHeader {
		return nil, ErrMTLSRequired
	}

	hdrName := strings.TrimSpace(opts.ClientCertHeader)
	if hdrName == "" {
		hdrName = "Client-Cert"
	}
	vals := r.Header.Values(hdrName)
	if len(vals) == 0 {
		return nil, ErrMTLSRequired
	}
	if len(vals) > 1 {
		return nil, ErrInvalidClientCertificate
	}
	raw := strings.TrimSpace(vals[0])
	if raw == "" {
		return nil, ErrMTLSRequired
	}
	if len(raw) > 32768 {
		return nil, ErrInvalidClientCertificate
	}
	return parseClientCertHeaderValue(raw)
}

func parseClientCertHeaderValue(raw string) (*x509.Certificate, error) {
	// 1. RFC 9440 §2.1 Structured Field Byte Sequence: `:<base64-der>:` (optionally followed by `;params` or `, :<chain>:`)
	if strings.HasPrefix(raw, ":") {
		firstMember, _, _ := strings.Cut(raw, ",")
		byteSeq, _, _ := strings.Cut(strings.TrimSpace(firstMember), ";")
		byteSeq = strings.TrimSpace(byteSeq)
		if len(byteSeq) < 3 || !strings.HasPrefix(byteSeq, ":") || !strings.HasSuffix(byteSeq, ":") {
			return nil, ErrInvalidClientCertificate
		}
		b64Body := byteSeq[1 : len(byteSeq)-1]
		if b64Body == "" || strings.ContainsAny(b64Body, " \t\r\n") {
			return nil, ErrInvalidClientCertificate
		}
		der, err := base64.StdEncoding.DecodeString(b64Body)
		if err != nil {
			der, err = base64.RawStdEncoding.DecodeString(b64Body)
			if err != nil {
				return nil, ErrInvalidClientCertificate
			}
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil || len(cert.Raw) == 0 {
			return nil, ErrInvalidClientCertificate
		}
		return cert, nil
	}

	// 2. URL-escaped PEM or raw PEM (`-----BEGIN CERTIFICATE-----...`)
	// Normalize form-style `+` in PEM armor headers before PathUnescape so base64 `+` signs in the body remain intact.
	normalized := strings.ReplaceAll(raw, "BEGIN+CERTIFICATE", "BEGIN CERTIFICATE")
	normalized = strings.ReplaceAll(normalized, "END+CERTIFICATE", "END CERTIFICATE")
	unescaped, err := url.PathUnescape(normalized)
	if err != nil {
		return nil, ErrInvalidClientCertificate
	}
	unescaped = strings.TrimSpace(unescaped)
	if !strings.Contains(unescaped, "-----BEGIN CERTIFICATE-----") {
		return nil, ErrInvalidClientCertificate
	}
	block, _ := pem.Decode([]byte(unescaped))
	if block == nil || block.Type != "CERTIFICATE" || len(block.Bytes) == 0 {
		return nil, ErrInvalidClientCertificate
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || len(cert.Raw) == 0 {
		return nil, ErrInvalidClientCertificate
	}
	return cert, nil
}

// MTLSResourceOptions configures RFC 8705 §3 certificate-bound access token verification on protected HTTP resources.
type MTLSResourceOptions struct {
	OAuth2Server     *OAuth2Server
	ExtractOptions   *MTLSExtractOptions
	RequiredIssuer   string
	RequiredAudience string
	RequiredScopes   []string
	RequireDPoPNonce bool
	TrustForwarded   bool
}

// VerifyMTLSRequest validates an HTTP request carrying an RFC 8705 certificate-bound access token
// (`cnf["x5t#S256"]`), enforcing JWT validity, revocation/epoch state, constant-time TLS leaf certificate
// thumbprint matching, and scope confinement.
func VerifyMTLSRequest(r *http.Request, opts MTLSResourceOptions) (*Principal, *AccessTokenClaims, error) {
	if opts.OAuth2Server == nil {
		return nil, nil, ErrInvalidToken
	}
	return opts.OAuth2Server.VerifyMTLSRequest(r, opts)
}

// MTLSResourceMiddleware enforces RFC 8705 §3 certificate-bound access token proof-of-possession on HTTP resources.
// Missing certificates, mismatched leaf certificates, or unbound Bearer token downgrades fail with 401 Unauthorized
// and `WWW-Authenticate: Bearer error="invalid_token", error_description="..."`.
func MTLSResourceMiddleware(opts MTLSResourceOptions) func(http.Handler) http.Handler {
	if opts.OAuth2Server == nil {
		return func(http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token", error_description="OAuth2Server is not configured"`)
				writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
					"error":             "invalid_token",
					"error_description": ErrInvalidToken.Error(),
				})
			})
		}
	}
	return opts.OAuth2Server.MTLSResourceMiddleware(opts)
}

// VerifyMTLSRequest validates an incoming HTTP request against s using RFC 8705 §3 certificate-bound proof-of-possession.
func (s *OAuth2Server) VerifyMTLSRequest(r *http.Request, opts MTLSResourceOptions) (*Principal, *AccessTokenClaims, error) {
	p, claims, _, _, err := s.verifyMTLSRequestInternal(r, opts)
	if err != nil {
		return nil, nil, err
	}
	return p, claims, nil
}

func (s *OAuth2Server) verifyMTLSRequestInternal(
	r *http.Request,
	opts MTLSResourceOptions,
) (*Principal, *AccessTokenClaims, *x509.Certificate, *DPoPProofClaims, error) {
	if r == nil {
		return nil, nil, nil, nil, ErrInvalidToken
	}
	ctx := r.Context()
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if authz == "" {
		return nil, nil, nil, nil, ErrUnauthenticated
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
		return nil, nil, nil, nil, ErrInvalidToken
	}
	if rawTok == "" {
		return nil, nil, nil, nil, ErrInvalidToken
	}

	p, claims, err := s.VerifyAccessTokenPrincipal(ctx, rawTok, opts.RequiredIssuer, opts.RequiredAudience, nil)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	var dpopProof *DPoPProofClaims
	if isDPoP {
		if claims.Confirmation == nil || claims.Confirmation.JKT == "" {
			return nil, nil, nil, nil, ErrInvalidToken
		}
		requireNonce := opts.RequireDPoPNonce || s.cfg.RequireDPoPNonce
		dpopProof, err = s.VerifyRequestDPoP(r, DPoPVerifyOptions{
			ExpectedAccessToken:   rawTok,
			ExpectedJKT:           claims.Confirmation.JKT,
			RequireNonce:          requireNonce,
			TrustForwardedHeaders: opts.TrustForwarded,
		})
		if err != nil {
			return nil, nil, nil, nil, err
		}
	} else if claims.Confirmation != nil && claims.Confirmation.JKT != "" {
		// RFC 9449 §7.1: DPoP-bound token cannot downgrade to Bearer.
		return nil, nil, nil, nil, ErrInvalidToken
	}

	// RFC 8705 §3: Require non-empty cnf["x5t#S256"] — reject unbound Bearer token downgrade!
	if claims.Confirmation == nil || claims.Confirmation.X5TS256 == "" {
		return nil, nil, nil, nil, fmt.Errorf("%w: access token lacks cnf x5t#S256 confirmation", ErrInvalidToken)
	}

	extractOpts := s.cfg.MTLSExtractOptions
	if opts.ExtractOptions != nil {
		extractOpts = *opts.ExtractOptions
	}
	cert, err := ExtractClientCertificate(r, extractOpts)
	if err != nil || cert == nil {
		if err == nil {
			err = ErrMTLSRequired
		}
		return nil, nil, nil, nil, err
	}

	thumb, err := ComputeCertThumbprintSHA256(cert)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if len(thumb) != len(claims.Confirmation.X5TS256) ||
		subtle.ConstantTimeCompare([]byte(thumb), []byte(claims.Confirmation.X5TS256)) != 1 {
		return nil, nil, nil, nil, ErrCertificateThumbprintMismatch
	}

	confined, scErr := enforceStrictBearerConfinement(p, opts.RequiredScopes)
	if scErr != nil {
		return nil, nil, nil, nil, scErr
	}
	confined.Method = MethodMTLS
	return confined, claims, cert, dpopProof, nil
}

// MTLSResourceMiddleware returns an http.Handler middleware enforcing RFC 8705 §3 certificate-bound access tokens.
func (s *OAuth2Server) MTLSResourceMiddleware(opts MTLSResourceOptions) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			confined, claims, cert, dpopProof, err := s.verifyMTLSRequestInternal(r, opts)
			if err != nil {
				switch {
				case errors.Is(err, ErrStoreUnavailable):
					writeOAuthJSON(w, http.StatusServiceUnavailable, map[string]string{
						"error":             "temporarily_unavailable",
						"error_description": err.Error(),
					})
				case errors.Is(err, ErrInsufficientScope):
					desc := sanitizeWWWAuthDesc(err.Error())
					w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer error="insufficient_scope", error_description=%q`, desc))
					writeOAuthJSON(w, http.StatusForbidden, map[string]string{
						"error":             "insufficient_scope",
						"error_description": err.Error(),
					})
				case errors.Is(err, ErrDPoPNonceRequired):
					w.Header().Set("DPoP-Nonce", s.NextDPoPNonce())
					w.Header().Set("WWW-Authenticate", `DPoP error="use_dpop_nonce", algs="ES256 RS256"`)
					writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
						"error":             "use_dpop_nonce",
						"error_description": err.Error(),
					})
				default:
					desc := sanitizeWWWAuthDesc(err.Error())
					w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer error="invalid_token", error_description=%q`, desc))
					writeOAuthJSON(w, http.StatusUnauthorized, map[string]string{
						"error":             "invalid_token",
						"error_description": err.Error(),
					})
				}
				return
			}

			ctx := r.Context()
			ctx = WithPrincipal(ctx, confined)
			ctx = WithAccessTokenClaims(ctx, claims)
			ctx = WithClientCertificate(ctx, cert)
			if dpopProof != nil {
				ctx = WithDPoPProof(ctx, dpopProof)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func sanitizeWWWAuthDesc(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x20 && c <= 0x7e && c != '"' && c != '\\' {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// ============================================================================
// Client Metadata Validation & Unified Client Authentication (RFC 6749 / 7523 / 8705)
// ============================================================================

func (s *OAuth2Server) validateAndNormalizeClientConfig(cl *OAuthClientConfig) error {
	if cl == nil {
		return ErrInvalidClientMetadata
	}
	cl.ClientID = strings.TrimSpace(cl.ClientID)
	if cl.ClientID == "" {
		return fmt.Errorf("%w: OAuthClientConfig.ClientID is required", ErrInvalidClientMetadata)
	}
	cl.ClientName = strings.TrimSpace(cl.ClientName)
	cl.TenantID = NormalizeTenant(cl.TenantID)
	cl.TokenEndpointAuthMethod = strings.TrimSpace(cl.TokenEndpointAuthMethod)

	for _, u := range cl.RedirectURIs {
		if err := ValidateOAuthRedirectURI(u); err != nil {
			return err
		}
	}

	cl.TLSClientAuthSubjectDN = strings.TrimSpace(cl.TLSClientAuthSubjectDN)
	cl.TLSClientAuthSANDNS = strings.TrimSpace(cl.TLSClientAuthSANDNS)
	cl.TLSClientAuthSANURI = strings.TrimSpace(cl.TLSClientAuthSANURI)
	cl.TLSClientAuthSANIP = strings.TrimSpace(cl.TLSClientAuthSANIP)
	cl.TLSClientAuthSANEmail = strings.TrimSpace(cl.TLSClientAuthSANEmail)
	cl.ClientCertThumbprintSHA256 = strings.TrimSpace(cl.ClientCertThumbprintSHA256)
	cl.ClientCertPEM = strings.TrimSpace(cl.ClientCertPEM)
	cl.BackchannelTokenDeliveryMode = strings.TrimSpace(cl.BackchannelTokenDeliveryMode)
	cl.BackchannelClientNotificationEndpoint = strings.TrimSpace(cl.BackchannelClientNotificationEndpoint)

	if cl.Public {
		if cl.TokenEndpointAuthMethod != "" && cl.TokenEndpointAuthMethod != "none" {
			return fmt.Errorf("%w: public client cannot use auth method %q", ErrInvalidClientMetadata, cl.TokenEndpointAuthMethod)
		}
		if slices.Contains(cl.AllowedGrantTypes, GrantTypeClientCredentials) || slices.Contains(cl.AllowedGrantTypes, GrantTypeCIBA) {
			return fmt.Errorf("%w: public client cannot use confidential grant", ErrInvalidClientMetadata)
		}
	} else {
		switch cl.TokenEndpointAuthMethod {
		case "", "client_secret_basic", "client_secret_post":
			if strings.TrimSpace(cl.ClientSecretHash) == "" {
				return fmt.Errorf("%w: confidential client %q requires ClientSecretHash", ErrInvalidClientMetadata, cl.ClientID)
			}
		case ClientAuthTLSClientAuth:
			// RFC 8705 §2.1.2: MUST specify EXACTLY ONE of subject_dn, san_dns, san_uri, san_ip, or san_email!
			attrCount := 0
			if cl.TLSClientAuthSubjectDN != "" {
				attrCount++
			}
			if cl.TLSClientAuthSANDNS != "" {
				attrCount++
			}
			if cl.TLSClientAuthSANURI != "" {
				attrCount++
				u, err := url.Parse(cl.TLSClientAuthSANURI)
				if err != nil || u.Scheme == "" {
					return fmt.Errorf("%w: invalid tls_client_auth_san_uri", ErrInvalidClientMetadata)
				}
			}
			if cl.TLSClientAuthSANIP != "" {
				attrCount++
				if net.ParseIP(cl.TLSClientAuthSANIP) == nil {
					return fmt.Errorf("%w: invalid tls_client_auth_san_ip", ErrInvalidClientMetadata)
				}
			}
			if cl.TLSClientAuthSANEmail != "" {
				attrCount++
			}
			if attrCount != 1 {
				return fmt.Errorf("%w: tls_client_auth requires exactly one subject/SAN identifier (got %d)", ErrInvalidClientMetadata, attrCount)
			}
		case ClientAuthSelfSignedTLS:
			if cl.ClientCertPEM != "" {
				cert, err := parseClientCertHeaderValue(cl.ClientCertPEM)
				if err != nil {
					return fmt.Errorf("%w: invalid ClientCertPEM: %v", ErrInvalidClientMetadata, err)
				}
				thumb, err := ComputeCertThumbprintSHA256(cert)
				if err != nil {
					return fmt.Errorf("%w: invalid ClientCertPEM: %v", ErrInvalidClientMetadata, err)
				}
				if cl.ClientCertThumbprintSHA256 != "" && cl.ClientCertThumbprintSHA256 != thumb {
					return fmt.Errorf("%w: ClientCertPEM does not match ClientCertThumbprintSHA256", ErrInvalidClientMetadata)
				}
				cl.ClientCertThumbprintSHA256 = thumb
			}
			if cl.ClientCertThumbprintSHA256 != "" && !isValidJWKThumbprint(cl.ClientCertThumbprintSHA256) {
				return fmt.Errorf("%w: invalid ClientCertThumbprintSHA256", ErrInvalidClientMetadata)
			}
			jwkCertThumbs, err := extractJWKSX5CThumbprints(cl.JWKS)
			if err != nil {
				return fmt.Errorf("%w: %v", ErrInvalidClientMetadata, err)
			}
			if cl.ClientCertThumbprintSHA256 == "" && len(jwkCertThumbs) == 0 {
				return fmt.Errorf("%w: self_signed_tls_client_auth requires ClientCertThumbprintSHA256, ClientCertPEM, or JWKS x5c", ErrInvalidClientMetadata)
			}
		case ClientAuthPrivateKeyJWT:
			if err := validateClientJWKSForAssertion(cl.JWKS); err != nil {
				return fmt.Errorf("%w: %v", ErrInvalidClientMetadata, err)
			}
		default:
			return fmt.Errorf("%w: unsupported token_endpoint_auth_method %q", ErrInvalidClientMetadata, cl.TokenEndpointAuthMethod)
		}
	}

	hasCIBA := slices.Contains(cl.AllowedGrantTypes, GrantTypeCIBA)
	if hasCIBA && cl.BackchannelTokenDeliveryMode == "" {
		cl.BackchannelTokenDeliveryMode = CIBADeliveryPoll
	}
	if cl.BackchannelTokenDeliveryMode != "" {
		switch cl.BackchannelTokenDeliveryMode {
		case CIBADeliveryPoll:
			if cl.BackchannelClientNotificationEndpoint != "" {
				if err := s.validateBackchannelNotificationEndpoint(cl.BackchannelClientNotificationEndpoint); err != nil {
					return err
				}
			}
		case CIBADeliveryPing, CIBADeliveryPush:
			if cl.BackchannelClientNotificationEndpoint == "" {
				return fmt.Errorf("%w: backchannel_client_notification_endpoint required for %s mode", ErrInvalidClientMetadata, cl.BackchannelTokenDeliveryMode)
			}
			if err := s.validateBackchannelNotificationEndpoint(cl.BackchannelClientNotificationEndpoint); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w: unsupported backchannel_token_delivery_mode %q", ErrInvalidClientMetadata, cl.BackchannelTokenDeliveryMode)
		}
	}

	cl.RequestObjectSigningAlg = strings.TrimSpace(cl.RequestObjectSigningAlg)
	switch cl.RequestObjectSigningAlg {
	case "", "ES256", "RS256", "EdDSA":
	default:
		return fmt.Errorf("%w: unsupported request_object_signing_alg %q", ErrInvalidClientMetadata, cl.RequestObjectSigningAlg)
	}

	for _, jwk := range cl.JWKS {
		for _, priv := range forbiddenJWKPrivateMembers {
			if _, exists := jwk[priv]; exists {
				return fmt.Errorf("%w: client JWKS must not contain private key member %q", ErrInvalidClientMetadata, priv)
			}
		}
	}

	if len(cl.AuthorizationDetailsTypes) > 0 {
		dedupTypes := make([]string, 0, len(cl.AuthorizationDetailsTypes))
		for _, rawType := range cl.AuthorizationDetailsTypes {
			trimmed := strings.TrimSpace(rawType)
			if trimmed == "" || !utf8.ValidString(trimmed) {
				return fmt.Errorf("%w: invalid authorization_details_types entry", ErrInvalidClientMetadata)
			}
			for _, r := range trimmed {
				if unicode.IsControl(r) {
					return fmt.Errorf("%w: control character in authorization_details_types", ErrInvalidClientMetadata)
				}
			}
			if !slices.Contains(dedupTypes, trimmed) {
				dedupTypes = append(dedupTypes, trimmed)
			}
		}
		cl.AuthorizationDetailsTypes = dedupTypes
	}

	return nil
}

func (s *OAuth2Server) validateBackchannelNotificationEndpoint(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed != raw {
		return fmt.Errorf("%w: invalid backchannel_client_notification_endpoint", ErrInvalidClientMetadata)
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] <= 0x20 || raw[i] == 0x7f {
			return fmt.Errorf("%w: invalid characters in backchannel_client_notification_endpoint", ErrInvalidClientMetadata)
		}
	}
	if strings.ContainsAny(raw, "*#\\") || strings.Contains(raw, "..") {
		return fmt.Errorf("%w: invalid backchannel_client_notification_endpoint", ErrInvalidClientMetadata)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil || u.Fragment != "" || hasDotDotSegment(u.Path) {
		return fmt.Errorf("%w: invalid backchannel_client_notification_endpoint", ErrInvalidClientMetadata)
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return fmt.Errorf("%w: missing host in backchannel_client_notification_endpoint", ErrInvalidClientMetadata)
	}
	switch scheme {
	case "https":
		return nil
	case "http":
		if (s.cfg.AllowLoopbackRedirect || s.cfg.HTTPClient != nil) && isLoopbackRedirectHost(host) {
			return nil
		}
		return fmt.Errorf("%w: backchannel_client_notification_endpoint must use https", ErrInvalidClientMetadata)
	default:
		return fmt.Errorf("%w: unsupported scheme in backchannel_client_notification_endpoint", ErrInvalidClientMetadata)
	}
}

func extractJWKSX5CThumbprints(jwks []map[string]any) ([]string, error) {
	if len(jwks) == 0 {
		return nil, nil
	}
	var thumbs []string
	for _, jwk := range jwks {
		for _, priv := range forbiddenJWKPrivateMembers {
			if _, exists := jwk[priv]; exists {
				return nil, fmt.Errorf("JWK must not contain private key member %q", priv)
			}
		}
		rawX5C, exists := jwk["x5c"]
		if !exists || rawX5C == nil {
			continue
		}
		var firstB64 string
		switch v := rawX5C.(type) {
		case []string:
			if len(v) > 0 {
				firstB64 = v[0]
			}
		case []any:
			if len(v) > 0 {
				s, ok := v[0].(string)
				if !ok {
					return nil, errors.New("invalid x5c[0] type in JWK")
				}
				firstB64 = s
			}
		default:
			return nil, errors.New("invalid x5c type in JWK")
		}
		if strings.TrimSpace(firstB64) == "" {
			return nil, errors.New("empty x5c[0] in JWK")
		}
		der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(firstB64))
		if err != nil {
			return nil, fmt.Errorf("invalid base64 in JWK x5c[0]: %w", err)
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, fmt.Errorf("invalid X.509 certificate in JWK x5c[0]: %w", err)
		}
		thumb, err := ComputeCertThumbprintSHA256(cert)
		if err != nil {
			return nil, err
		}
		thumbs = append(thumbs, thumb)
	}
	return thumbs, nil
}

func validateClientJWKSForAssertion(jwks []map[string]any) error {
	if len(jwks) == 0 {
		return errors.New("private_key_jwt requires non-empty client JWKS")
	}
	for _, jwk := range jwks {
		if _, err := ComputeJWKThumbprintSHA256(jwk); err != nil {
			return err
		}
	}
	return nil
}

func (s *OAuth2Server) prepareHTTPClientAuth(r *http.Request) (
	ctx context.Context,
	clientID string,
	clientSecret string,
	clientCert *x509.Certificate,
	certThumbprint string,
	err error,
) {
	ctx = r.Context()
	formID := strings.TrimSpace(r.PostForm.Get("client_id"))
	formSecret := r.PostForm.Get("client_secret")
	assertionType := strings.TrimSpace(r.PostForm.Get("client_assertion_type"))
	assertion := strings.TrimSpace(r.PostForm.Get("client_assertion"))

	var meta httpClientAuthMeta
	meta.fromHTTP = true
	meta.clientAssertionType = assertionType
	meta.clientAssertion = assertion
	if targetURI, htuErr := ExtractRequestDPoPHTU(r, false); htuErr == nil {
		meta.requestTargetURI = targetURI
	}

	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authHdr) >= 6 && strings.EqualFold(authHdr[:6], "Basic ") {
		if formSecret != "" || assertion != "" || assertionType != "" {
			// RFC 6749 §2.3: MUST NOT use more than one client authentication mechanism.
			return ctx, "", "", nil, "", ErrInvalidClient
		}
		rawB64 := strings.TrimSpace(authHdr[6:])
		decoded, decErr := base64.StdEncoding.DecodeString(rawB64)
		if decErr != nil {
			return ctx, "", "", nil, "", ErrInvalidClient
		}
		rawID, rawSec, ok := strings.Cut(string(decoded), ":")
		if !ok {
			return ctx, "", "", nil, "", ErrInvalidClient
		}
		decID, err1 := url.QueryUnescape(rawID)
		decSec, err2 := url.QueryUnescape(rawSec)
		if err1 != nil || err2 != nil {
			return ctx, "", "", nil, "", ErrInvalidClient
		}
		if formID != "" && formID != decID {
			return ctx, "", "", nil, "", ErrInvalidClient
		}
		meta.usedBasic = true
		clientID = decID
		clientSecret = decSec
	} else {
		if formSecret != "" && (assertion != "" || assertionType != "") {
			return ctx, "", "", nil, "", ErrInvalidClient
		}
		meta.usedPostSecret = formSecret != ""
		clientID = formID
		clientSecret = formSecret
		if clientID == "" && assertion != "" {
			clientID = peekAssertionIssuerOrSub(assertion)
		}
	}

	cert, certErr := ExtractClientCertificate(r, s.cfg.MTLSExtractOptions)
	if certErr != nil && !errors.Is(certErr, ErrMTLSRequired) {
		return ctx, "", "", nil, "", ErrInvalidClient
	}
	if cert != nil {
		thumb, thumbErr := ComputeCertThumbprintSHA256(cert)
		if thumbErr != nil {
			return ctx, "", "", nil, "", ErrInvalidClient
		}
		clientCert = cert
		certThumbprint = thumb
		meta.clientCert = cert
		meta.certThumbprint = thumb
		if r.TLS != nil && len(r.TLS.PeerCertificates) > 1 {
			meta.peerChain = r.TLS.PeerCertificates[1:]
		}
		ctx = WithClientCertificate(ctx, cert)
	}

	ctx = context.WithValue(ctx, httpClientAuthMetaKey{}, meta)
	return ctx, clientID, clientSecret, clientCert, certThumbprint, nil
}

func peekAssertionIssuerOrSub(rawJWT string) string {
	parts := strings.Split(rawJWT, ".")
	if len(parts) != 3 {
		return ""
	}
	payloadBytes, err := decodeStrictBase64URL(parts[1])
	if err != nil {
		return ""
	}
	var body struct {
		Iss string `json:"iss"`
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(payloadBytes, &body); err != nil {
		return ""
	}
	if strings.TrimSpace(body.Sub) != "" {
		return strings.TrimSpace(body.Sub)
	}
	return strings.TrimSpace(body.Iss)
}

func (s *OAuth2Server) authenticateClient(
	ctx context.Context,
	clientID string,
	clientSecret string,
	explicitCert *x509.Certificate,
	requiredGrant string,
	requireConfidential bool,
) (OAuthClientConfig, error) {
	cl, ok := s.GetClient(clientID)
	if !ok {
		return OAuthClientConfig{}, ErrInvalidClient
	}

	meta, hasMeta := ctx.Value(httpClientAuthMetaKey{}).(httpClientAuthMeta)
	cert := explicitCert
	if cert == nil && hasMeta && meta.clientCert != nil {
		cert = meta.clientCert
	}
	if cert == nil {
		if c, ok := ClientCertificateFromContext(ctx); ok {
			cert = c
		}
	}

	authMethod := cl.TokenEndpointAuthMethod
	if authMethod == "" {
		if cl.Public {
			authMethod = "none"
		} else {
			authMethod = "client_secret"
		}
	}

	switch authMethod {
	case "none":
		if clientSecret != "" || (hasMeta && (meta.usedBasic || meta.usedPostSecret || meta.clientAssertion != "" || meta.clientAssertionType != "")) {
			return OAuthClientConfig{}, ErrInvalidClient
		}
		if requireConfidential {
			if requiredGrant != "" {
				return OAuthClientConfig{}, ErrUnauthorizedClient
			}
			return OAuthClientConfig{}, ErrInvalidClient
		}

	case "client_secret":
		if hasMeta && (meta.clientAssertion != "" || meta.clientAssertionType != "") {
			return OAuthClientConfig{}, ErrInvalidClient
		}
		if !s.verifyClientSecret(ctx, cl, clientSecret) {
			return OAuthClientConfig{}, ErrInvalidClient
		}

	case "client_secret_basic":
		if hasMeta && meta.fromHTTP && (!meta.usedBasic || meta.usedPostSecret || meta.clientAssertion != "" || meta.clientAssertionType != "") {
			return OAuthClientConfig{}, ErrInvalidClient
		}
		if !s.verifyClientSecret(ctx, cl, clientSecret) {
			return OAuthClientConfig{}, ErrInvalidClient
		}

	case "client_secret_post":
		if hasMeta && meta.fromHTTP && (meta.usedBasic || meta.clientAssertion != "" || meta.clientAssertionType != "") {
			return OAuthClientConfig{}, ErrInvalidClient
		}
		if !s.verifyClientSecret(ctx, cl, clientSecret) {
			return OAuthClientConfig{}, ErrInvalidClient
		}

	case ClientAuthTLSClientAuth:
		if clientSecret != "" || (hasMeta && (meta.usedBasic || meta.usedPostSecret || meta.clientAssertion != "" || meta.clientAssertionType != "")) {
			return OAuthClientConfig{}, ErrInvalidClient
		}
		if err := s.verifyPKITLSClientAuth(cl, cert, meta.peerChain); err != nil {
			return OAuthClientConfig{}, ErrInvalidClient
		}

	case ClientAuthSelfSignedTLS:
		if clientSecret != "" || (hasMeta && (meta.usedBasic || meta.usedPostSecret || meta.clientAssertion != "" || meta.clientAssertionType != "")) {
			return OAuthClientConfig{}, ErrInvalidClient
		}
		if err := s.verifySelfSignedTLSClientAuth(cl, cert); err != nil {
			return OAuthClientConfig{}, ErrInvalidClient
		}

	case ClientAuthPrivateKeyJWT:
		if clientSecret != "" || (hasMeta && (meta.usedBasic || meta.usedPostSecret)) {
			return OAuthClientConfig{}, ErrInvalidClient
		}
		if !hasMeta || meta.clientAssertionType != "urn:ietf:params:oauth:client-assertion-type:jwt-bearer" || meta.clientAssertion == "" {
			return OAuthClientConfig{}, ErrInvalidClient
		}
		if err := s.verifyPrivateKeyJWTClientAuth(cl, meta.clientAssertion, meta.requestTargetURI); err != nil {
			return OAuthClientConfig{}, ErrInvalidClient
		}

	default:
		return OAuthClientConfig{}, ErrInvalidClient
	}

	if requireConfidential && cl.Public {
		if requiredGrant != "" {
			return OAuthClientConfig{}, ErrUnauthorizedClient
		}
		return OAuthClientConfig{}, ErrInvalidClient
	}
	if requiredGrant != "" && !slices.Contains(cl.AllowedGrantTypes, requiredGrant) {
		return OAuthClientConfig{}, ErrUnauthorizedClient
	}
	return cl, nil
}

func (s *OAuth2Server) verifyPKITLSClientAuth(cl OAuthClientConfig, cert *x509.Certificate, intermediatesChain []*x509.Certificate) error {
	if cert == nil || len(cert.Raw) == 0 {
		return ErrInvalidClientCertificate
	}
	now := s.now()
	if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return ErrInvalidClientCertificate
	}

	if s.cfg.TrustedClientCAs != nil {
		var intermediates *x509.CertPool
		if len(intermediatesChain) > 0 {
			intermediates = x509.NewCertPool()
			for _, ic := range intermediatesChain {
				if ic != nil {
					intermediates.AddCert(ic)
				}
			}
		}
		verifyOpts := x509.VerifyOptions{
			Roots:         s.cfg.TrustedClientCAs,
			Intermediates: intermediates,
			CurrentTime:   now,
			KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		}
		if _, err := cert.Verify(verifyOpts); err != nil {
			return ErrInvalidClientCertificate
		}
	}

	// Match the single configured RFC 8705 §2.1.2 identifier.
	switch {
	case cl.TLSClientAuthSubjectDN != "":
		if !equalCanonicalDN(cert.Subject.String(), cl.TLSClientAuthSubjectDN) {
			return ErrInvalidClientCertificate
		}
	case cl.TLSClientAuthSANDNS != "":
		want := strings.ToLower(cl.TLSClientAuthSANDNS)
		matched := 0
		for _, dns := range cert.DNSNames {
			cand := strings.ToLower(dns)
			if len(cand) == len(want) && subtle.ConstantTimeCompare([]byte(cand), []byte(want)) == 1 {
				matched = 1
			}
		}
		if matched != 1 {
			return ErrInvalidClientCertificate
		}
	case cl.TLSClientAuthSANURI != "":
		want := cl.TLSClientAuthSANURI
		matched := 0
		for _, u := range cert.URIs {
			if u == nil {
				continue
			}
			cand := u.String()
			if len(cand) == len(want) && subtle.ConstantTimeCompare([]byte(cand), []byte(want)) == 1 {
				matched = 1
			}
		}
		if matched != 1 {
			return ErrInvalidClientCertificate
		}
	case cl.TLSClientAuthSANIP != "":
		wantIP := net.ParseIP(cl.TLSClientAuthSANIP)
		if wantIP == nil {
			return ErrInvalidClientCertificate
		}
		matched := false
		for _, ip := range cert.IPAddresses {
			if ip.Equal(wantIP) {
				matched = true
			}
		}
		if !matched {
			return ErrInvalidClientCertificate
		}
	case cl.TLSClientAuthSANEmail != "":
		want := strings.ToLower(cl.TLSClientAuthSANEmail)
		matched := 0
		for _, em := range cert.EmailAddresses {
			cand := strings.ToLower(em)
			if len(cand) == len(want) && subtle.ConstantTimeCompare([]byte(cand), []byte(want)) == 1 {
				matched = 1
			}
		}
		if matched != 1 {
			return ErrInvalidClientCertificate
		}
	default:
		return ErrInvalidClientCertificate
	}
	return nil
}

func equalCanonicalDN(a, b string) bool {
	na := canonicalizeRFC4514DN(a)
	nb := canonicalizeRFC4514DN(b)
	return len(na) == len(nb) && subtle.ConstantTimeCompare([]byte(na), []byte(nb)) == 1
}

func canonicalizeRFC4514DN(dn string) string {
	// Collapse optional spaces immediately following unescaped RDN separator commas (e.g. "CN=a, O=b" -> "CN=a,O=b").
	var out strings.Builder
	out.Grow(len(dn))
	trimmed := strings.TrimSpace(dn)
	escaped := false
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if escaped {
			out.WriteByte(c)
			escaped = false
			continue
		}
		if c == '\\' {
			out.WriteByte(c)
			escaped = true
			continue
		}
		if c == ',' {
			out.WriteByte(',')
			for i+1 < len(trimmed) && trimmed[i+1] == ' ' {
				i++
			}
			continue
		}
		out.WriteByte(c)
	}
	return out.String()
}

func (s *OAuth2Server) verifySelfSignedTLSClientAuth(cl OAuthClientConfig, cert *x509.Certificate) error {
	if cert == nil || len(cert.Raw) == 0 {
		return ErrInvalidClientCertificate
	}
	now := s.now()
	if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return ErrInvalidClientCertificate
	}
	thumb, err := ComputeCertThumbprintSHA256(cert)
	if err != nil {
		return err
	}

	matched := 0
	if cl.ClientCertThumbprintSHA256 != "" {
		if len(thumb) == len(cl.ClientCertThumbprintSHA256) &&
			subtle.ConstantTimeCompare([]byte(thumb), []byte(cl.ClientCertThumbprintSHA256)) == 1 {
			matched = 1
		}
	}
	if jwkThumbs, jwkErr := extractJWKSX5CThumbprints(cl.JWKS); jwkErr == nil {
		for _, jt := range jwkThumbs {
			if len(thumb) == len(jt) && subtle.ConstantTimeCompare([]byte(thumb), []byte(jt)) == 1 {
				matched = 1
			}
		}
	}
	if matched != 1 {
		return ErrInvalidClientCertificate
	}
	return nil
}

func (s *OAuth2Server) verifyPrivateKeyJWTClientAuth(cl OAuthClientConfig, rawAssertion, requestTargetURI string) error {
	if len(rawAssertion) > 16384 || strings.ContainsAny(rawAssertion, " \t\r\n") {
		return ErrInvalidClient
	}
	parts := strings.Split(rawAssertion, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return ErrInvalidClient
	}
	hdrBytes, err := decodeStrictBase64URL(parts[0])
	if err != nil {
		return ErrInvalidClient
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return ErrInvalidClient
	}
	if hdr.Alg != "ES256" && hdr.Alg != "RS256" && hdr.Alg != "EdDSA" {
		return ErrInvalidClient
	}

	sigBytes, err := decodeStrictBase64URL(parts[2])
	if err != nil || len(sigBytes) == 0 {
		return ErrInvalidClient
	}
	signingInput := []byte(parts[0] + "." + parts[1])

	sigOK := false
	for _, jwk := range cl.JWKS {
		if hdr.Kid != "" {
			if kid, _ := jwk["kid"].(string); kid != "" && kid != hdr.Kid {
				continue
			}
		}
		if verifyDPoPSignature(hdr.Alg, jwk, signingInput, sigBytes) == nil {
			sigOK = true
			break
		}
	}
	if !sigOK {
		return ErrInvalidClient
	}

	payloadBytes, err := decodeStrictBase64URL(parts[1])
	if err != nil {
		return ErrInvalidClient
	}
	var rawClaims map[string]any
	if err := json.Unmarshal(payloadBytes, &rawClaims); err != nil {
		return ErrInvalidClient
	}
	iss, _ := rawClaims["iss"].(string)
	sub, _ := rawClaims["sub"].(string)
	jti, _ := rawClaims["jti"].(string)
	if subtle.ConstantTimeCompare([]byte(iss), []byte(cl.ClientID)) != 1 ||
		subtle.ConstantTimeCompare([]byte(sub), []byte(cl.ClientID)) != 1 ||
		jti == "" || len(jti) > 512 {
		return ErrInvalidClient
	}

	expUnix, okExp := jsonInt64(rawClaims["exp"])
	if !okExp {
		return ErrInvalidClient
	}
	now := s.now()
	if now.Unix() >= expUnix || expUnix-now.Unix() > 3600 {
		return ErrInvalidClient
	}
	if nbfUnix, okNbf := jsonInt64(rawClaims["nbf"]); okNbf && now.Add(s.cfg.DPoPMaxClockSkew).Unix() < nbfUnix {
		return ErrInvalidClient
	}

	// Validate audience against issuer, token endpoint, or current endpoint HTU.
	var audList []string
	switch av := rawClaims["aud"].(type) {
	case string:
		audList = []string{av}
	case []any:
		for _, item := range av {
			if as, ok := item.(string); ok {
				audList = append(audList, as)
			}
		}
	}
	base := strings.TrimRight(s.cfg.Issuer, "/")
	validTargets := []string{s.cfg.Issuer, base, base + "/oauth/token"}
	if requestTargetURI != "" {
		validTargets = append(validTargets, requestTargetURI)
	}
	audOK := false
	for _, cand := range audList {
		if slices.Contains(validTargets, cand) {
			audOK = true
			break
		}
	}
	if !audOK {
		return ErrInvalidClient
	}

	if !s.clientAssertionReplay.CheckAndRecord(cl.ClientID+":"+jti, now, time.Unix(expUnix, 0).UTC().Add(time.Minute)) {
		return ErrInvalidClient
	}
	return nil
}

func jsonInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	default:
		return 0, false
	}
}

func (s *OAuth2Server) extractPresentedCertThumbprint(
	ctx context.Context,
	explicitCert *x509.Certificate,
	explicitThumb string,
) (string, error) {
	if explicitCert != nil {
		return ComputeCertThumbprintSHA256(explicitCert)
	}
	if trimmed := strings.TrimSpace(explicitThumb); trimmed != "" {
		if !isValidJWKThumbprint(trimmed) {
			return "", ErrInvalidClientCertificate
		}
		return trimmed, nil
	}
	if meta, ok := ctx.Value(httpClientAuthMetaKey{}).(httpClientAuthMeta); ok && meta.certThumbprint != "" {
		return meta.certThumbprint, nil
	}
	if cert, ok := ClientCertificateFromContext(ctx); ok && cert != nil {
		return ComputeCertThumbprintSHA256(cert)
	}
	return "", nil
}

func (s *OAuth2Server) resolveTokenCertThumbprint(
	ctx context.Context,
	cl OAuthClientConfig,
	explicitCert *x509.Certificate,
	explicitThumb string,
) (string, error) {
	presented, err := s.extractPresentedCertThumbprint(ctx, explicitCert, explicitThumb)
	if err != nil {
		return "", err
	}
	isMTLSClient := cl.TokenEndpointAuthMethod == ClientAuthTLSClientAuth || cl.TokenEndpointAuthMethod == ClientAuthSelfSignedTLS
	if cl.TLSClientCertificateBoundAccessTokens && presented == "" {
		return "", ErrInvalidClient
	}
	if presented != "" && (cl.TLSClientCertificateBoundAccessTokens || s.cfg.TLSClientCertificateBoundAccessTokens || isMTLSClient) {
		return presented, nil
	}
	return "", nil
}

// ============================================================================
// OpenID Connect CIBA Core 1.0 (Client-Initiated Backchannel Authentication)
// ============================================================================

type cibaAuthStatus uint8

const (
	cibaStatusPending cibaAuthStatus = iota
	cibaStatusApproved
	cibaStatusDenied
)

type cibaAuthRecord struct {
	AuthReqID               string
	AuthReqHash             string
	FamilyID                string
	ClientID                string
	AccountID               string
	TenantID                string
	SecurityEpoch           int64
	DeliveryMode            string
	NotificationEndpoint    string
	ClientNotificationToken string
	RequestedScopes         []string
	ApprovedScopes          []string
	RequestedAuthDetails    []AuthorizationDetail
	ApprovedAuthDetails     []AuthorizationDetail
	Audience                []string
	BindingMessage          string
	UserCode                string
	DPoPJKT                 string
	CertThumbprint          string
	Status                  cibaAuthStatus
	PingNotified            bool
	PollInterval            time.Duration
	LastPolledAt            time.Time
	IssuedAt                time.Time
	ExpiresAt               time.Time
	ApprovedAt              time.Time
	DeniedAt                time.Time
	Consumed                bool
	ConsumedAt              time.Time
}

// BackchannelAuthRequest holds parameters for OpenID CIBA POST /oauth/bc-authorize (including Signed CIBA JAR & RFC 9396 RAR).
type BackchannelAuthRequest struct {
	ClientID                string
	ClientSecret            string
	ClientCertificate       *x509.Certificate
	Scopes                  []string
	Audience                string
	LoginHint               string
	IDTokenHint             string
	LoginHintToken          string
	BindingMessage          string
	UserCode                string
	ClientNotificationToken string
	RequestedExpiry         int64
	ACRValues               string
	DPoPJKT                 string
	CertThumbprint          string
	RequestObject           string
	AuthorizationDetails    []AuthorizationDetail
}

// String redacts secrets, hints, user codes, and notification tokens when formatting BackchannelAuthRequest.
func (r BackchannelAuthRequest) String() string {
	return fmt.Sprintf("BackchannelAuthRequest{ClientID:%q, Scopes:%v, Secrets:\"[REDACTED]\"}", r.ClientID, r.Scopes)
}

// GoString redacts secrets when formatting with %#v.
func (r BackchannelAuthRequest) GoString() string {
	return r.String()
}

// BackchannelAuthResponse represents an OpenID CIBA Core 1.0 §7.3 200 OK authentication response.
type BackchannelAuthResponse struct {
	AuthReqID string `json:"auth_req_id"`
	ExpiresIn int64  `json:"expires_in"`
	Interval  int64  `json:"interval"`
}

// String redacts AuthReqID when logging BackchannelAuthResponse.
func (r BackchannelAuthResponse) String() string {
	return fmt.Sprintf("BackchannelAuthResponse{ExpiresIn:%d, Interval:%d, AuthReqID:\"[REDACTED]\"}", r.ExpiresIn, r.Interval)
}

// GoString redacts AuthReqID when formatting with %#v.
func (r BackchannelAuthResponse) GoString() string {
	return r.String()
}

// CIBAPushTokenDelivery represents an OpenID CIBA Core 1.0 §10.3.1 / RFC 9396 §7 successful push-mode callback payload.
type CIBAPushTokenDelivery struct {
	AuthReqID            string                `json:"auth_req_id"`
	AccessToken          string                `json:"access_token"`
	TokenType            string                `json:"token_type"`
	ExpiresIn            int64                 `json:"expires_in"`
	RefreshToken         string                `json:"refresh_token,omitempty"`
	IDToken              string                `json:"id_token,omitempty"`
	Scope                string                `json:"scope,omitempty"`
	AuthorizationDetails []AuthorizationDetail `json:"authorization_details,omitempty"`
}

// String redacts tokens when logging CIBAPushTokenDelivery.
func (d CIBAPushTokenDelivery) String() string {
	return fmt.Sprintf("CIBAPushTokenDelivery{TokenType:%q, ExpiresIn:%d, Tokens:\"[REDACTED]\"}", d.TokenType, d.ExpiresIn)
}

// GoString redacts tokens when formatting with %#v.
func (d CIBAPushTokenDelivery) GoString() string {
	return d.String()
}

// IssueLoginHintToken mints a signed, time-bounded `login_hint_token` JWT for OpenID CIBA requests.
func (s *OAuth2Server) IssueLoginHintToken(subject string, ttl time.Duration) (string, error) {
	sub := strings.TrimSpace(subject)
	if sub == "" {
		return "", ErrInvalidBackchannelRequest
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	now := s.now()
	headerJSON := []byte(`{"alg":"HS256","typ":"login_hint+jwt"}`)
	payloadJSON, err := json.Marshal(map[string]any{
		"iss": s.cfg.Issuer,
		"sub": sub,
		"iat": now.Unix(),
		"exp": now.Add(ttl).Unix(),
	})
	if err != nil {
		return "", err
	}
	return s.signRawHS256Segments(headerJSON, payloadJSON), nil
}

func (s *OAuth2Server) signRawHS256Segments(headerJSON, payloadJSON []byte) string {
	hEnc := base64.RawURLEncoding.EncodeToString(headerJSON)
	pEnc := base64.RawURLEncoding.EncodeToString(payloadJSON)
	signingInput := hEnc + "." + pEnc
	sum := hmacSHA256(s.signingKey, signingInput)
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sum)
}

func hmacSHA256(key []byte, data string) []byte {
	// Inline standard library HMAC-SHA256 helper reusing oauth2_server's signingKey.
	const blockSize = 64
	var k [blockSize]byte
	if len(key) > blockSize {
		kh := sha256.Sum256(key)
		copy(k[:], kh[:])
	} else {
		copy(k[:], key)
	}
	var ipad, opad [blockSize]byte
	for i := 0; i < blockSize; i++ {
		ipad[i] = k[i] ^ 0x36
		opad[i] = k[i] ^ 0x5c
	}
	inner := sha256.New()
	_, _ = inner.Write(ipad[:])
	_, _ = inner.Write([]byte(data))
	innerSum := inner.Sum(nil)

	outer := sha256.New()
	_, _ = outer.Write(opad[:])
	_, _ = outer.Write(innerSum)
	return outer.Sum(nil)
}

func (s *OAuth2Server) verifySignedServerJWT(rawJWT string, expectedTyp string) (map[string]any, error) {
	if rawJWT == "" || len(rawJWT) > 16384 || strings.ContainsAny(rawJWT, " \t\r\n") {
		return nil, ErrInvalidBackchannelRequest
	}
	parts := strings.Split(rawJWT, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, ErrInvalidBackchannelRequest
	}
	hdrBytes, err := decodeStrictBase64URL(parts[0])
	if err != nil {
		return nil, ErrInvalidBackchannelRequest
	}
	var hdr struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return nil, ErrInvalidBackchannelRequest
	}
	if hdr.Alg != "HS256" || (expectedTyp != "" && hdr.Typ != expectedTyp) {
		return nil, ErrInvalidBackchannelRequest
	}
	sigBytes, err := decodeStrictBase64URL(parts[2])
	if err != nil {
		return nil, ErrInvalidBackchannelRequest
	}
	expectedSig := hmacSHA256(s.signingKey, parts[0]+"."+parts[1])
	if len(sigBytes) != len(expectedSig) || subtle.ConstantTimeCompare(sigBytes, expectedSig) != 1 {
		return nil, ErrInvalidBackchannelRequest
	}
	payloadBytes, err := decodeStrictBase64URL(parts[1])
	if err != nil {
		return nil, ErrInvalidBackchannelRequest
	}
	var claims map[string]any
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, ErrInvalidBackchannelRequest
	}
	iss, _ := claims["iss"].(string)
	if len(iss) != len(s.cfg.Issuer) || subtle.ConstantTimeCompare([]byte(iss), []byte(s.cfg.Issuer)) != 1 {
		return nil, ErrInvalidBackchannelRequest
	}
	return claims, nil
}

// StartBackchannelAuth initiates an OpenID Connect CIBA Core 1.0 authentication request (`POST /oauth/bc-authorize`),
// supporting Signed CIBA Authentication Requests (RFC 9101 JAR `request` JWT) and RFC 9396 Rich Authorization Requests (`authorization_details`).
func (s *OAuth2Server) StartBackchannelAuth(ctx context.Context, req BackchannelAuthRequest) (*BackchannelAuthResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	rawRequestObj := strings.TrimSpace(req.RequestObject)
	if rawRequestObj != "" {
		if s.cfg.DisableRequestObject {
			return nil, ErrRequestNotSupported
		}
		if cid := strings.TrimSpace(req.ClientID); cid != "" {
			if iss := s.peekRequestObjectIssuer(rawRequestObj); iss != "" && subtle.ConstantTimeCompare([]byte(iss), []byte(cid)) != 1 {
				return nil, ErrInvalidRequestObject
			}
		} else if req.ClientCertificate != nil {
			req.ClientID = s.peekRequestObjectIssuer(rawRequestObj)
		} else {
			return nil, ErrInvalidRequestObject
		}
	}

	cl, err := s.authenticateClient(ctx, req.ClientID, req.ClientSecret, req.ClientCertificate, GrantTypeCIBA, true)
	if err != nil {
		return nil, err
	}

	requireSigned := s.cfg.RequireSignedRequestObject || s.cfg.RequireEncryptedRequestObject || cl.RequireSignedRequestObject
	if rawRequestObj != "" {
		jarClaims, err := s.VerifyAuthorizationRequestObject(rawRequestObj, cl.ClientID)
		if err != nil {
			return nil, err
		}
		if jarClaims.DPoPJKT != "" && strings.TrimSpace(req.DPoPJKT) != "" &&
			subtle.ConstantTimeCompare([]byte(jarClaims.DPoPJKT), []byte(strings.TrimSpace(req.DPoPJKT))) != 1 {
			return nil, ErrInvalidDPoPProof
		}

		if requireSigned {
			req.Scopes = nil
			if strings.TrimSpace(jarClaims.Scope) != "" {
				req.Scopes = strings.Fields(jarClaims.Scope)
			}
			req.Audience = jarClaims.resourceAudience
			req.LoginHint = jarClaims.LoginHint
			req.IDTokenHint = jarClaims.IDTokenHint
			req.LoginHintToken = jarClaims.LoginHintToken
			req.BindingMessage = jarClaims.BindingMessage
			req.UserCode = jarClaims.UserCode
			req.ClientNotificationToken = jarClaims.ClientNotificationToken
			req.RequestedExpiry = 0
			if jarClaims.hasRequestedExpiry {
				req.RequestedExpiry = jarClaims.RequestedExpiry
			}
			req.ACRValues = jarClaims.ACRValues
			if jarClaims.DPoPJKT != "" {
				req.DPoPJKT = jarClaims.DPoPJKT
			}
			req.AuthorizationDetails = jarClaims.AuthorizationDetails
		} else {
			if strings.TrimSpace(jarClaims.Scope) != "" {
				req.Scopes = strings.Fields(jarClaims.Scope)
			}
			if jarClaims.resourceAudience != "" {
				req.Audience = jarClaims.resourceAudience
			}
			if jarClaims.LoginHint != "" {
				req.LoginHint = jarClaims.LoginHint
			}
			if jarClaims.IDTokenHint != "" {
				req.IDTokenHint = jarClaims.IDTokenHint
			}
			if jarClaims.LoginHintToken != "" {
				req.LoginHintToken = jarClaims.LoginHintToken
			}
			if jarClaims.BindingMessage != "" {
				req.BindingMessage = jarClaims.BindingMessage
			}
			if jarClaims.UserCode != "" {
				req.UserCode = jarClaims.UserCode
			}
			if jarClaims.ClientNotificationToken != "" {
				req.ClientNotificationToken = jarClaims.ClientNotificationToken
			}
			if jarClaims.hasRequestedExpiry {
				req.RequestedExpiry = jarClaims.RequestedExpiry
			}
			if jarClaims.ACRValues != "" {
				req.ACRValues = jarClaims.ACRValues
			}
			if jarClaims.DPoPJKT != "" {
				req.DPoPJKT = jarClaims.DPoPJKT
			}
			if len(jarClaims.AuthorizationDetails) > 0 {
				req.AuthorizationDetails = jarClaims.AuthorizationDetails
			}
		}
	} else if requireSigned {
		return nil, ErrInvalidRequestObject
	}

	effectiveCertThumb, err := s.resolveTokenCertThumbprint(ctx, cl, req.ClientCertificate, req.CertThumbprint)
	if err != nil {
		return nil, err
	}
	reqJKT := strings.TrimSpace(req.DPoPJKT)
	if reqJKT != "" && !isValidJWKThumbprint(reqJKT) {
		return nil, ErrInvalidDPoPProof
	}
	if cl.RequireDPoP && reqJKT == "" && cl.BackchannelTokenDeliveryMode == CIBADeliveryPush {
		return nil, ErrDPoPRequired
	}

	// Validate scope: CIBA requires non-empty allowed scopes (typically including "openid").
	if len(req.Scopes) == 0 {
		return nil, ErrInvalidScope
	}
	scopes, err := validateRequestedScopes(req.Scopes, cl.AllowedScopes)
	if err != nil || len(scopes) == 0 {
		return nil, ErrInvalidScope
	}
	audiences, err := s.resolveAudiences(req.Audience, cl)
	if err != nil {
		return nil, err
	}
	authDetails, err := s.validateAuthorizationDetailsForClient(req.AuthorizationDetails, cl)
	if err != nil {
		return nil, err
	}

	// Validate binding_message (optional, max 128 runes, zero control characters).
	bindingMsg := req.BindingMessage
	if bindingMsg != "" {
		if !utf8.ValidString(bindingMsg) || utf8.RuneCountInString(bindingMsg) > 128 {
			return nil, ErrInvalidBindingMessage
		}
		for _, r := range bindingMsg {
			if unicode.IsControl(r) {
				return nil, ErrInvalidBindingMessage
			}
		}
	}

	// Validate user_code (required when client.BackchannelUserCodeParameter is true).
	userCode := strings.TrimSpace(req.UserCode)
	if cl.BackchannelUserCodeParameter && userCode == "" {
		return nil, ErrMissingUserCode
	}
	if req.UserCode != "" {
		if userCode == "" || !utf8.ValidString(userCode) || len(userCode) > 128 {
			return nil, ErrInvalidUserCode
		}
		for _, r := range userCode {
			if unicode.IsControl(r) {
				return nil, ErrInvalidUserCode
			}
		}
	}

	// Validate delivery mode & client_notification_token.
	deliveryMode := cl.BackchannelTokenDeliveryMode
	if deliveryMode == "" {
		deliveryMode = CIBADeliveryPoll
	}
	notifTok := req.ClientNotificationToken
	switch deliveryMode {
	case CIBADeliveryPoll:
		if notifTok != "" {
			return nil, fmt.Errorf("%w: client_notification_token is not permitted in poll mode", ErrInvalidBackchannelRequest)
		}
	case CIBADeliveryPing, CIBADeliveryPush:
		if !isValidClientNotificationToken(notifTok) {
			return nil, fmt.Errorf("%w: valid client_notification_token (min 20 chars, no whitespace) is required for %s mode", ErrInvalidBackchannelRequest, deliveryMode)
		}
		if cl.BackchannelClientNotificationEndpoint == "" {
			return nil, fmt.Errorf("%w: client lacks backchannel_client_notification_endpoint", ErrInvalidBackchannelRequest)
		}
	default:
		return nil, ErrInvalidBackchannelRequest
	}

	// Validate requested_expiry (if negative -> invalid_request; clamp positive values to CIBAMaxExpiry).
	now := s.now()
	ttl := s.cfg.CIBAAuthReqTTL
	if req.RequestedExpiry < 0 {
		return nil, fmt.Errorf("%w: requested_expiry must be positive", ErrInvalidBackchannelRequest)
	}
	if req.RequestedExpiry > 0 {
		requestedTTL := time.Duration(req.RequestedExpiry) * time.Second
		if requestedTTL > s.cfg.CIBAMaxExpiry {
			requestedTTL = s.cfg.CIBAMaxExpiry
		}
		if requestedTTL < time.Second {
			requestedTTL = time.Second
		}
		ttl = requestedTTL
	}

	// Validate EXACTLY ONE hint among login_hint, id_token_hint, or login_hint_token!
	loginHint := strings.TrimSpace(req.LoginHint)
	idTokenHint := strings.TrimSpace(req.IDTokenHint)
	loginHintTok := strings.TrimSpace(req.LoginHintToken)
	hintCount := 0
	if loginHint != "" {
		hintCount++
	}
	if idTokenHint != "" {
		hintCount++
	}
	if loginHintTok != "" {
		hintCount++
	}
	if hintCount != 1 {
		return nil, fmt.Errorf("%w: exactly one of login_hint, id_token_hint, or login_hint_token is required", ErrInvalidBackchannelRequest)
	}

	acct, err := s.resolveCIBAHintAccount(ctx, NormalizeTenant(cl.TenantID), loginHint, idTokenHint, loginHintTok, now)
	if err != nil {
		return nil, err
	}

	rawRand, err := randomBase64URL(32)
	if err != nil {
		return nil, err
	}
	authReqID := "rgo_ciba_" + rawRand
	reqHash := sha256Hex("oauth2-ciba:" + authReqID)
	familyID, err := randomHexID(16)
	if err != nil {
		return nil, err
	}

	exp := now.Add(ttl)
	tenantID := NormalizeTenant(acct.TenantID)
	if tenantID == "default" && cl.TenantID != "" {
		tenantID = NormalizeTenant(cl.TenantID)
	}
	epoch := acct.SecurityEpoch
	if epoch <= 0 {
		epoch = 1
	}

	rec := &cibaAuthRecord{
		AuthReqID:               authReqID,
		AuthReqHash:             reqHash,
		FamilyID:                "fam_" + familyID,
		ClientID:                cl.ClientID,
		AccountID:               acct.ID,
		TenantID:                tenantID,
		SecurityEpoch:           epoch,
		DeliveryMode:            deliveryMode,
		NotificationEndpoint:    cl.BackchannelClientNotificationEndpoint,
		ClientNotificationToken: notifTok,
		RequestedScopes:         scopes,
		RequestedAuthDetails:    authDetails,
		Audience:                audiences,
		BindingMessage:          bindingMsg,
		UserCode:                userCode,
		DPoPJKT:                 reqJKT,
		CertThumbprint:          effectiveCertThumb,
		Status:                  cibaStatusPending,
		PollInterval:            s.cfg.CIBAPollInterval,
		IssuedAt:                now,
		ExpiresAt:               exp,
	}

	s.mu.Lock()
	s.evictCIBALocked(now)
	s.cibaByHash[reqHash] = rec
	s.cibaOrder = append(s.cibaOrder, reqHash)
	s.mu.Unlock()

	intervalSec := int64(s.cfg.CIBAPollInterval.Seconds())
	if intervalSec < 1 {
		intervalSec = 1
	}
	return &BackchannelAuthResponse{
		AuthReqID: authReqID,
		ExpiresIn: int64(ttl.Seconds()),
		Interval:  intervalSec,
	}, nil
}

func isValidClientNotificationToken(tok string) bool {
	if len(tok) < 20 || len(tok) > 1024 {
		return false
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		// Printable non-whitespace ASCII (`!`..`~`, 0x21..0x7e) per RFC 6750 / CIBA Core §7.1.
		if c <= 0x20 || c >= 0x7f {
			return false
		}
	}
	return true
}

func (s *OAuth2Server) resolveCIBAHintAccount(
	ctx context.Context,
	tenantID string,
	loginHint, idTokenHint, loginHintTok string,
	now time.Time,
) (*Account, error) {
	if s.cfg.Store == nil {
		return nil, ErrUnknownUserID
	}
	tenant := NormalizeTenant(tenantID)

	var acct *Account
	switch {
	case loginHint != "":
		var err error
		if strings.Contains(loginHint, "@") {
			acct, err = s.cfg.Store.GetAccountByEmail(ctx, tenant, NormalizeEmail(loginHint))
			if errors.Is(err, ErrAccountNotFound) {
				acct, err = s.cfg.Store.GetAccountByUsername(ctx, tenant, NormalizeUsername(loginHint))
			}
		} else {
			acct, err = s.cfg.Store.GetAccountByUsername(ctx, tenant, NormalizeUsername(loginHint))
			if errors.Is(err, ErrAccountNotFound) {
				acct, err = s.cfg.Store.GetAccountByEmail(ctx, tenant, NormalizeEmail(loginHint))
			}
		}
		if err != nil {
			if errors.Is(err, ErrAccountNotFound) {
				return nil, ErrUnknownUserID
			}
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}

	case idTokenHint != "":
		claims, err := s.verifySignedServerJWT(idTokenHint, "JWT")
		if err != nil {
			return nil, ErrInvalidBackchannelRequest
		}
		sub, _ := claims["sub"].(string)
		if strings.TrimSpace(sub) == "" {
			return nil, ErrUnknownUserID
		}
		acct, err = s.cfg.Store.GetAccountByID(ctx, strings.TrimSpace(sub))
		if err != nil {
			if errors.Is(err, ErrAccountNotFound) {
				return nil, ErrUnknownUserID
			}
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}

	case loginHintTok != "":
		claims, err := s.verifySignedServerJWT(loginHintTok, "login_hint+jwt")
		if err != nil {
			return nil, ErrInvalidBackchannelRequest
		}
		expUnix, okExp := jsonInt64(claims["exp"])
		if !okExp {
			return nil, ErrInvalidBackchannelRequest
		}
		if now.Unix() >= expUnix {
			return nil, ErrExpiredLoginHintToken
		}
		sub, _ := claims["sub"].(string)
		sub = strings.TrimSpace(sub)
		if sub == "" {
			return nil, ErrUnknownUserID
		}
		acct, err = s.cfg.Store.GetAccountByID(ctx, sub)
		if errors.Is(err, ErrAccountNotFound) {
			if strings.Contains(sub, "@") {
				acct, err = s.cfg.Store.GetAccountByEmail(ctx, tenant, NormalizeEmail(sub))
			} else {
				acct, err = s.cfg.Store.GetAccountByUsername(ctx, tenant, NormalizeUsername(sub))
			}
		}
		if err != nil {
			if errors.Is(err, ErrAccountNotFound) {
				return nil, ErrUnknownUserID
			}
			return nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
	}

	if acct == nil {
		return nil, ErrUnknownUserID
	}
	if err := checkAccountEligibility(acct, now, s.cfg.RequireEmailVerified); err != nil {
		return nil, ErrUnknownUserID
	}
	return acct, nil
}

func (s *OAuth2Server) evictCIBALocked(now time.Time) {
	if len(s.cibaByHash) < s.cfg.CIBAMaxPending {
		return
	}
	compacted := s.cibaOrder[:0]
	for _, h := range s.cibaOrder {
		rec, ok := s.cibaByHash[h]
		if !ok {
			continue
		}
		if rec.Consumed || !now.Before(rec.ExpiresAt) {
			delete(s.cibaByHash, h)
			continue
		}
		compacted = append(compacted, h)
	}
	s.cibaOrder = compacted

	for len(s.cibaByHash) >= s.cfg.CIBAMaxPending && len(s.cibaOrder) > 0 {
		oldest := s.cibaOrder[0]
		s.cibaOrder = s.cibaOrder[1:]
		delete(s.cibaByHash, oldest)
	}
}

// BackchannelAuthorizeHandler returns an http.Handler for OpenID CIBA POST /oauth/bc-authorize.
func (s *OAuth2Server) BackchannelAuthorizeHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
		if err := r.ParseForm(); err != nil {
			writeOAuthTokenError(w, ErrInvalidBackchannelRequest)
			return
		}
		ctx, clientID, clientSecret, clientCert, certThumbprint, err := s.prepareHTTPClientAuth(r)
		if err != nil {
			writeOAuthTokenError(w, err)
			return
		}

		// Reject duplicate parameters in HTTP form per CIBA Core §7.1 / RFC 9101 / RFC 9396.
		if len(r.PostForm["request"]) > 1 {
			writeOAuthTokenError(w, ErrInvalidRequestObject)
			return
		}
		if len(r.PostForm["authorization_details"]) > 1 {
			writeOAuthTokenError(w, ErrInvalidAuthorizationDetails)
			return
		}
		for _, param := range []string{"scope", "login_hint", "id_token_hint", "login_hint_token", "binding_message", "user_code", "client_notification_token", "requested_expiry"} {
			if vals := r.PostForm[param]; len(vals) > 1 {
				writeOAuthTokenError(w, ErrInvalidBackchannelRequest)
				return
			}
		}

		var requestedExpiry int64
		if rawExp := strings.TrimSpace(r.PostForm.Get("requested_expiry")); rawExp != "" {
			parsed, pErr := strconv.ParseInt(rawExp, 10, 64)
			if pErr != nil || parsed <= 0 {
				writeOAuthTokenError(w, ErrInvalidBackchannelRequest)
				return
			}
			requestedExpiry = parsed
		}

		var dpopJKT string
		if len(r.Header.Values("DPoP")) > 0 {
			proofClaims, dpopErr := s.VerifyRequestDPoP(r, DPoPVerifyOptions{
				RequireNonce: s.cfg.RequireDPoPNonce,
			})
			if dpopErr != nil {
				if errors.Is(dpopErr, ErrDPoPNonceRequired) {
					w.Header().Set("DPoP-Nonce", s.NextDPoPNonce())
				}
				writeOAuthTokenError(w, dpopErr)
				return
			}
			dpopJKT = proofClaims.JKT
			if s.cfg.RequireDPoPNonce {
				w.Header().Set("DPoP-Nonce", s.NextDPoPNonce())
			}
		}

		var authDetails []AuthorizationDetail
		if rawAD, hasAD := r.PostForm["authorization_details"]; hasAD {
			parsedAD, adErr := ParseAuthorizationDetailsJSON(rawAD[0])
			if adErr != nil {
				writeOAuthTokenError(w, adErr)
				return
			}
			authDetails = parsedAD
		}

		var scopes []string
		if rawScope := strings.TrimSpace(r.PostForm.Get("scope")); rawScope != "" {
			scopes = strings.Fields(rawScope)
		}

		res, err := s.StartBackchannelAuth(ctx, BackchannelAuthRequest{
			ClientID:                clientID,
			ClientSecret:            clientSecret,
			ClientCertificate:       clientCert,
			Scopes:                  scopes,
			Audience:                r.PostForm.Get("audience"),
			LoginHint:               r.PostForm.Get("login_hint"),
			IDTokenHint:             r.PostForm.Get("id_token_hint"),
			LoginHintToken:          r.PostForm.Get("login_hint_token"),
			BindingMessage:          r.PostForm.Get("binding_message"),
			UserCode:                r.PostForm.Get("user_code"),
			ClientNotificationToken: r.PostForm.Get("client_notification_token"),
			RequestedExpiry:         requestedExpiry,
			ACRValues:               r.PostForm.Get("acr_values"),
			DPoPJKT:                 dpopJKT,
			CertThumbprint:          certThumbprint,
			RequestObject:           r.PostForm.Get("request"),
			AuthorizationDetails:    authDetails,
		})
		if err != nil {
			writeOAuthTokenError(w, err)
			return
		}
		writeOAuthJSON(w, http.StatusOK, res)
	})
}

// ApproveBackchannelAuth records consumption-device user approval for authReqID:
//   - In `poll` mode: marks the request approved for subsequent `/oauth/token` exchange.
//   - In `ping` mode: marks the request approved and POSTs `{"auth_req_id":"..."}` with `Authorization: Bearer <client_notification_token>`.
//   - In `push` mode: mints the tokens immediately, consumes authReqID, and POSTs the full token payload to BackchannelClientNotificationEndpoint.
func (s *OAuth2Server) ApproveBackchannelAuth(ctx context.Context, authReqID string, approvedScopes []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	trimmedID := strings.TrimSpace(authReqID)
	if trimmedID == "" {
		return ErrInvalidGrant
	}
	reqHash := sha256Hex("oauth2-ciba:" + trimmedID)
	now := s.now()

	s.mu.RLock()
	peekRec, exists := s.cibaByHash[reqHash]
	var peekAcctID string
	if exists {
		peekAcctID = peekRec.AccountID
	}
	s.mu.RUnlock()
	if !exists {
		return ErrInvalidGrant
	}

	if p, ok := PrincipalFromContext(ctx); ok && p != nil && p.AccountID != "" {
		if subtle.ConstantTimeCompare([]byte(p.AccountID), []byte(peekAcctID)) != 1 {
			return ErrAccessDenied
		}
	}

	var liveAcct *Account
	var liveEpoch int64
	var liveUsername string
	if s.cfg.Store != nil && peekAcctID != "" {
		acct, err := s.cfg.Store.GetAccountByID(ctx, peekAcctID)
		if err != nil {
			if errors.Is(err, ErrAccountNotFound) {
				return err
			}
			return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		if err := checkAccountEligibility(acct, now, s.cfg.RequireEmailVerified); err != nil {
			return err
		}
		liveAcct = acct
		liveEpoch = acct.SecurityEpoch
		liveUsername = acct.Username
		if liveUsername == "" {
			liveUsername = acct.Email
		}
	}

	var callbackEndpoint, callbackToken, deliveryMode string
	var pushPayload *CIBAPushTokenDelivery

	s.mu.Lock()
	rec, ok := s.cibaByHash[reqHash]
	if !ok || rec.Consumed {
		s.mu.Unlock()
		return ErrInvalidGrant
	}
	if !now.Before(rec.ExpiresAt) {
		rec.Consumed = true
		rec.ConsumedAt = now
		s.mu.Unlock()
		return ErrBackchannelAuthExpired
	}
	if rec.Status != cibaStatusPending {
		s.mu.Unlock()
		return ErrInvalidGrant
	}
	cl, clOK := s.clients[rec.ClientID]
	if !clOK {
		s.mu.Unlock()
		return ErrInvalidClient
	}

	finalScopes := slices.Clone(rec.RequestedScopes)
	if len(approvedScopes) > 0 {
		validated, err := validateRequestedScopes(approvedScopes, rec.RequestedScopes)
		if err != nil {
			s.mu.Unlock()
			return err
		}
		finalScopes = validated
	}

	epoch := rec.SecurityEpoch
	if liveEpoch > 0 {
		epoch = liveEpoch
	}
	rec.SecurityEpoch = epoch
	rec.ApprovedScopes = finalScopes
	rec.ApprovedAuthDetails = cloneAuthorizationDetails(rec.RequestedAuthDetails)
	rec.Status = cibaStatusApproved
	rec.ApprovedAt = now

	deliveryMode = rec.DeliveryMode
	callbackEndpoint = rec.NotificationEndpoint
	callbackToken = rec.ClientNotificationToken

	switch deliveryMode {
	case CIBADeliveryPing:
		rec.PingNotified = true
	case CIBADeliveryPush:
		// CIBA Core §10.3: Mint tokens immediately and consume auth_req_id so /oauth/token cannot redeem it.
		rec.Consumed = true
		rec.ConsumedAt = now

		tokResp, err := s.mintCIBATokensLocked(cl, rec, finalScopes, rec.ApprovedAuthDetails, liveAcct, liveUsername, epoch, rec.DPoPJKT, rec.CertThumbprint, now)
		if err != nil {
			s.mu.Unlock()
			return err
		}
		pushPayload = &CIBAPushTokenDelivery{
			AuthReqID:            rec.AuthReqID,
			AccessToken:          tokResp.AccessToken,
			TokenType:            tokResp.TokenType,
			ExpiresIn:            tokResp.ExpiresIn,
			RefreshToken:         tokResp.RefreshToken,
			IDToken:              tokResp.IDToken,
			Scope:                tokResp.Scope,
			AuthorizationDetails: cloneAuthorizationDetails(tokResp.AuthorizationDetails),
		}
	}
	s.mu.Unlock()

	switch deliveryMode {
	case CIBADeliveryPing:
		return s.postCIBANotification(ctx, callbackEndpoint, callbackToken, map[string]string{
			"auth_req_id": trimmedID,
		})
	case CIBADeliveryPush:
		return s.postCIBANotification(ctx, callbackEndpoint, callbackToken, pushPayload)
	default:
		return nil
	}
}

// DenyBackchannelAuth marks a pending OpenID CIBA auth_req_id as denied by the user (`access_denied`).
// In `ping` mode it notifies BackchannelClientNotificationEndpoint with `{"auth_req_id":"..."}`;
// in `push` mode it pushes `{"auth_req_id":"...","error":"access_denied"}` directly to BackchannelClientNotificationEndpoint.
func (s *OAuth2Server) DenyBackchannelAuth(ctx context.Context, authReqID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	trimmedID := strings.TrimSpace(authReqID)
	if trimmedID == "" {
		return ErrInvalidGrant
	}
	reqHash := sha256Hex("oauth2-ciba:" + trimmedID)
	now := s.now()

	s.mu.Lock()
	rec, ok := s.cibaByHash[reqHash]
	if !ok || rec.Consumed {
		s.mu.Unlock()
		return ErrInvalidGrant
	}
	if p, hasP := PrincipalFromContext(ctx); hasP && p != nil && p.AccountID != "" {
		if subtle.ConstantTimeCompare([]byte(p.AccountID), []byte(rec.AccountID)) != 1 {
			s.mu.Unlock()
			return ErrAccessDenied
		}
	}
	if !now.Before(rec.ExpiresAt) {
		rec.Consumed = true
		rec.ConsumedAt = now
		s.mu.Unlock()
		return ErrBackchannelAuthExpired
	}
	if rec.Status != cibaStatusPending {
		s.mu.Unlock()
		return ErrInvalidGrant
	}

	rec.Status = cibaStatusDenied
	rec.DeniedAt = now
	deliveryMode := rec.DeliveryMode
	callbackEndpoint := rec.NotificationEndpoint
	callbackToken := rec.ClientNotificationToken
	if deliveryMode == CIBADeliveryPing {
		rec.PingNotified = true
	} else if deliveryMode == CIBADeliveryPush {
		rec.Consumed = true
		rec.ConsumedAt = now
	}
	s.mu.Unlock()

	switch deliveryMode {
	case CIBADeliveryPing:
		return s.postCIBANotification(ctx, callbackEndpoint, callbackToken, map[string]string{
			"auth_req_id": trimmedID,
		})
	case CIBADeliveryPush:
		return s.postCIBANotification(ctx, callbackEndpoint, callbackToken, map[string]string{
			"auth_req_id":       trimmedID,
			"error":             "access_denied",
			"error_description": ErrAccessDenied.Error(),
		})
	default:
		return nil
	}
}

func (s *OAuth2Server) postCIBANotification(ctx context.Context, endpoint, bearerToken string, payload any) error {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	timeout := s.cfg.CIBACallbackTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	cbCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(cbCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Authorization", "Bearer "+bearerToken)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	client := s.cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("auth: CIBA client notification delivery failed: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("auth: CIBA client notification endpoint returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// BackchannelVerificationHandler handles POST /oauth/ciba/verify for an authenticated consumption-device Principal
// approving or denying a pending CIBA auth_req_id.
func (s *OAuth2Server) BackchannelVerificationHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		p, ok := PrincipalFromContext(r.Context())
		if !ok || p == nil || p.AccountID == "" {
			writeAuthError(w, r, http.StatusUnauthorized, ErrUnauthenticated)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)

		var authReqID, action, rawScope string
		if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
			var body struct {
				AuthReqID string `json:"auth_req_id"`
				Action    string `json:"action"`
				Scope     string `json:"scope"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeOAuthTokenError(w, ErrInvalidGrant)
				return
			}
			authReqID = body.AuthReqID
			action = body.Action
			rawScope = body.Scope
		} else {
			if err := r.ParseForm(); err != nil {
				writeOAuthTokenError(w, ErrInvalidGrant)
				return
			}
			authReqID = r.PostForm.Get("auth_req_id")
			action = r.PostForm.Get("action")
			rawScope = r.PostForm.Get("scope")
		}

		switch strings.ToLower(strings.TrimSpace(action)) {
		case "deny":
			if err := s.DenyBackchannelAuth(r.Context(), authReqID); err != nil {
				if errors.Is(err, ErrAccessDenied) {
					writeAuthError(w, r, http.StatusForbidden, err)
					return
				}
				writeOAuthTokenError(w, err)
				return
			}
			writeOAuthJSON(w, http.StatusOK, map[string]string{"status": "denied"})
		case "", "approve":
			var approvedScopes []string
			if strings.TrimSpace(rawScope) != "" {
				approvedScopes = strings.Fields(rawScope)
			}
			if err := s.ApproveBackchannelAuth(r.Context(), authReqID, approvedScopes); err != nil {
				if errors.Is(err, ErrAccessDenied) {
					writeAuthError(w, r, http.StatusForbidden, err)
					return
				}
				writeOAuthTokenError(w, err)
				return
			}
			writeOAuthJSON(w, http.StatusOK, map[string]string{"status": "approved"})
		default:
			writeOAuthTokenError(w, ErrInvalidGrant)
		}
	})
}

func (s *OAuth2Server) exchangeCIBA(ctx context.Context, req TokenExchangeRequest) (*TokenResponse, error) {
	now := s.now()
	cl, err := s.authenticateClient(ctx, req.ClientID, req.ClientSecret, req.ClientCertificate, GrantTypeCIBA, true)
	if err != nil {
		return nil, err
	}

	// OpenID CIBA Core 1.0 §10.1: Clients registered for `push` mode MUST NOT poll `/oauth/token`!
	if cl.BackchannelTokenDeliveryMode == CIBADeliveryPush {
		return nil, ErrUnauthorizedClient
	}

	effectiveCertThumb, err := s.resolveTokenCertThumbprint(ctx, cl, req.ClientCertificate, req.CertThumbprint)
	if err != nil {
		return nil, err
	}
	reqJKT := strings.TrimSpace(req.DPoPJKT)
	if reqJKT != "" && !isValidJWKThumbprint(reqJKT) {
		return nil, ErrInvalidDPoPProof
	}
	if cl.RequireDPoP && reqJKT == "" {
		return nil, ErrDPoPRequired
	}

	rawAuthReqID := strings.TrimSpace(req.AuthReqID)
	if rawAuthReqID == "" {
		return nil, ErrInvalidBackchannelRequest
	}
	reqHash := sha256Hex("oauth2-ciba:" + rawAuthReqID)

	s.mu.RLock()
	peekRec, exists := s.cibaByHash[reqHash]
	var peekAcctID string
	var peekStatus cibaAuthStatus
	if exists {
		peekAcctID = peekRec.AccountID
		peekStatus = peekRec.Status
	}
	s.mu.RUnlock()

	var liveAcct *Account
	var liveEpoch int64
	var liveUsername string
	if exists && peekStatus == cibaStatusApproved && s.cfg.Store != nil && peekAcctID != "" {
		acct, err := s.cfg.Store.GetAccountByID(ctx, peekAcctID)
		if err != nil {
			return nil, ErrInvalidGrant
		}
		if err := checkAccountEligibility(acct, now, s.cfg.RequireEmailVerified); err != nil {
			return nil, ErrInvalidGrant
		}
		liveAcct = acct
		liveEpoch = acct.SecurityEpoch
		liveUsername = acct.Username
		if liveUsername == "" {
			liveUsername = acct.Email
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.cibaByHash[reqHash]
	if !ok || rec.Consumed {
		return nil, ErrInvalidGrant
	}
	if subtle.ConstantTimeCompare([]byte(rec.ClientID), []byte(cl.ClientID)) != 1 {
		return nil, ErrInvalidGrant
	}
	if rec.DeliveryMode == CIBADeliveryPush {
		return nil, ErrUnauthorizedClient
	}
	if !now.Before(rec.ExpiresAt) {
		rec.Consumed = true
		rec.ConsumedAt = now
		return nil, ErrBackchannelAuthExpired
	}

	// In `poll` mode (or while still pending in `ping` mode), enforce polling interval and +5s slow_down escalation per CIBA Core §11.
	enforceInterval := rec.DeliveryMode == CIBADeliveryPoll || !rec.PingNotified
	if enforceInterval && !rec.LastPolledAt.IsZero() && now.Sub(rec.LastPolledAt) < rec.PollInterval {
		rec.PollInterval += 5 * time.Second
		rec.LastPolledAt = now
		return nil, ErrSlowDown
	}

	if rec.Status == cibaStatusDenied {
		rec.Consumed = true
		rec.ConsumedAt = now
		return nil, ErrAccessDenied
	}
	if rec.Status == cibaStatusPending {
		rec.LastPolledAt = now
		return nil, ErrAuthorizationPending
	}

	consentedDetails := rec.ApprovedAuthDetails
	if len(consentedDetails) == 0 && len(rec.RequestedAuthDetails) > 0 {
		consentedDetails = rec.RequestedAuthDetails
	}
	authDetails, err := s.ValidateAndNarrowAuthorizationDetails(req.AuthorizationDetails, consentedDetails, cl)
	if err != nil {
		return nil, err
	}

	// Single-use burn of auth_req_id so any replay fails with invalid_grant!
	rec.Consumed = true
	rec.ConsumedAt = now

	if s.cfg.Store != nil && rec.AccountID != "" && liveEpoch != rec.SecurityEpoch {
		return nil, ErrInvalidGrant
	}
	if rec.CertThumbprint != "" && effectiveCertThumb != "" &&
		subtle.ConstantTimeCompare([]byte(rec.CertThumbprint), []byte(effectiveCertThumb)) != 1 {
		return nil, ErrInvalidGrant
	}
	if effectiveCertThumb == "" {
		effectiveCertThumb = rec.CertThumbprint
	}
	if rec.DPoPJKT != "" {
		if reqJKT != "" && subtle.ConstantTimeCompare([]byte(rec.DPoPJKT), []byte(reqJKT)) != 1 {
			return nil, ErrInvalidDPoPProof
		}
		if reqJKT == "" {
			reqJKT = rec.DPoPJKT
		}
	}

	scopes := slices.Clone(rec.ApprovedScopes)
	if len(scopes) == 0 {
		scopes = slices.Clone(rec.RequestedScopes)
	}
	epoch := rec.SecurityEpoch
	if liveEpoch > 0 {
		epoch = liveEpoch
	}

	return s.mintCIBATokensLocked(cl, rec, scopes, authDetails, liveAcct, liveUsername, epoch, reqJKT, effectiveCertThumb, now)
}

func (s *OAuth2Server) mintCIBATokensLocked(
	cl OAuthClientConfig,
	rec *cibaAuthRecord,
	scopes []string,
	authDetails []AuthorizationDetail,
	liveAcct *Account,
	liveUsername string,
	epoch int64,
	dpopJKT string,
	certThumbprint string,
	now time.Time,
) (*TokenResponse, error) {
	audiences := slices.Clone(rec.Audience)
	rawAccess, err := s.mintAccessTokenWithConfirmationsAndRARLocked(
		GrantTypeCIBA,
		rec.FamilyID,
		cl.ClientID,
		rec.AccountID,
		liveUsername,
		rec.TenantID,
		audiences,
		scopes,
		authDetails,
		epoch,
		dpopJKT,
		certThumbprint,
		now,
	)
	if err != nil {
		return nil, err
	}

	var rawRefresh string
	if slices.Contains(scopes, "offline_access") || slices.Contains(cl.AllowedGrantTypes, GrantTypeRefreshToken) {
		rawRefresh, err = s.mintRefreshTokenWithConfirmationsAndRARLocked(
			rec.FamilyID,
			cl.ClientID,
			rec.AccountID,
			rec.TenantID,
			audiences,
			scopes,
			authDetails,
			epoch,
			dpopJKT,
			certThumbprint,
			now,
		)
		if err != nil {
			return nil, err
		}
	}

	var rawIDToken string
	if slices.Contains(scopes, "openid") && rec.AccountID != "" {
		rawIDToken, err = s.signOIDCIDTokenExt(
			cl.ClientID,
			rec.AccountID,
			rec.TenantID,
			"",
			scopes,
			rawAccess,
			liveAcct,
			now,
			oidcIDTokenOptions{
				CertThumbprint:  certThumbprint,
				DPoPJKT:         dpopJKT,
				AuthReqID:       rec.AuthReqID,
				RawRefreshToken: rawRefresh,
			},
		)
		if err != nil {
			return nil, err
		}
	}

	tokType := "Bearer"
	if dpopJKT != "" {
		tokType = "DPoP"
	}
	return &TokenResponse{
		AccessToken:          rawAccess,
		TokenType:            tokType,
		ExpiresIn:            int64(s.cfg.AccessTokenTTL.Seconds()),
		RefreshToken:         rawRefresh,
		IDToken:              rawIDToken,
		Scope:                strings.Join(scopes, " "),
		AuthorizationDetails: cloneAuthorizationDetails(authDetails),
	}, nil
}
