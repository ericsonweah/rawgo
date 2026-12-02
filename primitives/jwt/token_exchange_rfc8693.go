package jwt

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// RFC 8693 OAuth 2.0 Token Exchange grant and token type identifiers.
const (
	GrantTypeTokenExchange = "urn:ietf:params:oauth:grant-type:token-exchange"
	TokenTypeAccessToken   = "urn:ietf:params:oauth:token-type:access_token"
	TokenTypeRefreshToken  = "urn:ietf:params:oauth:token-type:refresh_token"
	TokenTypeJWT           = "urn:ietf:params:oauth:token-type:jwt"

	defaultMaxExchangeDepth = 4
)

var (
	// ErrInvalidTokenExchange indicates a malformed or unsupported RFC 8693 Token Exchange request.
	ErrInvalidTokenExchange = errors.New("jwt: invalid token exchange request")
	// ErrUnauthorizedActor indicates the actor identity is not permitted by may_act or policy.
	ErrUnauthorizedActor = errors.New("jwt: actor is not authorized to act for subject")
	// ErrScopeEscalation indicates the token exchange requested scopes broader than the subject token holds.
	ErrScopeEscalation = errors.New("jwt: requested scopes exceed subject token scopes")
	// ErrMaxDelegationDepth indicates the nested RFC 8693 act delegation chain exceeded MaxDelegationDepth.
	ErrMaxDelegationDepth = errors.New("jwt: maximum act delegation chain depth exceeded")
)

// ActorClaim represents an RFC 8693 Section 4.1 "act" (Actor) claim recording
// nested service-to-service or agent delegation provenance without losing the original subject.
type ActorClaim struct {
	Subject  string      `json:"sub"`
	Issuer   string      `json:"iss,omitempty"`
	ClientID string      `json:"client_id,omitempty"`
	Actor    *ActorClaim `json:"act,omitempty"`
}

// Depth returns the number of actors in the nested delegation chain (0 if nil).
func (a *ActorClaim) Depth() int {
	depth := 0
	for cur := a; cur != nil; cur = cur.Actor {
		depth++
		if depth > 64 {
			break
		}
	}
	return depth
}

// MayActClaim represents an RFC 8693 Section 4.2 "may_act" authorization claim
// constraining which actor identities are permitted to exchange the subject token.
type MayActClaim struct {
	Subject         string   `json:"sub,omitempty"`
	ClientID        string   `json:"client_id,omitempty"`
	AllowedSubjects []string `json:"allowed_subs,omitempty"`
}

// Permits reports whether actorSub (and optional clientID) satisfies m in constant time.
func (m *MayActClaim) Permits(actorSub, clientID string) bool {
	if m == nil {
		return true
	}
	actorSub = strings.TrimSpace(actorSub)
	if actorSub == "" {
		return false
	}
	if m.ClientID != "" && !constantTimeStringEqual(m.ClientID, strings.TrimSpace(clientID)) {
		return false
	}
	if m.Subject != "" && constantTimeStringEqual(m.Subject, actorSub) {
		return true
	}
	for _, s := range m.AllowedSubjects {
		if constantTimeStringEqual(s, actorSub) {
			return true
		}
	}
	return false
}

// TokenExchangeRequest specifies the inputs to an RFC 8693 OAuth 2.0 Token Exchange operation.
type TokenExchangeRequest struct {
	SubjectToken       string
	SubjectTokenType   string
	ActorToken         string
	ActorTokenType     string
	ActorSubject       string // Used when actor authenticated directly (e.g. mTLS / client credentials)
	ActorClientID      string
	TargetAudience     []string
	RequestedScopes    []string
	RequestedTTL       time.Duration
	HolderPublicJWK    *JWK   // Optional RFC 7800 / RFC 9449 DPoP cnf.jkt binding on minted token
	MayActForNext      *MayActClaim
	AllowScopeWildcard bool
}

// TokenExchangeResponse contains the attenuated downstream JWT minted by ExchangeToken.
type TokenExchangeResponse struct {
	AccessToken     string `json:"access_token"`
	IssuedTokenType string `json:"issued_token_type"`
	TokenType       string `json:"token_type"`
	ExpiresIn       int64  `json:"expires_in"`
	Scope           string `json:"scope,omitempty"`
	Claims          Claims `json:"-"`
}

// TokenExchangeOptions configures policy constraints for Manager.ExchangeToken and TokenExchangeHandler.
type TokenExchangeOptions struct {
	MaxDelegationDepth int
	DefaultTTL         time.Duration
	RequireMayAct      bool
	AllowedAudiences   []string
	ActorSource        KeySource
	ActorPolicy        *ValidationPolicy
}

func scopeAllowedByHeld(requested string, held []string, allowWildcard bool) bool {
	req := strings.TrimSpace(requested)
	if req == "" {
		return false
	}
	for _, h := range held {
		if constantTimeStringEqual(h, req) {
			return true
		}
		if allowWildcard && strings.HasSuffix(h, ":*") {
			prefix := h[:len(h)-1] // keep trailing ':'
			if strings.HasPrefix(req, prefix) && len(req) > len(prefix) {
				return true
			}
		}
	}
	return false
}

// ExchangeToken performs an RFC 8693 OAuth 2.0 Token Exchange using m, verifying the upstream
// SubjectToken (and optional ActorToken), enforcing may_act authorization, bounding nested act
// delegation depth, strictly attenuating scopes, capping token lifetime at the upstream subject
// token's exp ceiling, and optionally binding cnf.jkt Proof-of-Possession.
func (m *Manager) ExchangeToken(ctx context.Context, req TokenExchangeRequest, opts ...TokenExchangeOptions) (TokenExchangeResponse, error) {
	if m == nil || m.ring == nil || m.ring.Primary() == nil {
		return TokenExchangeResponse{}, wrapError(ErrInvalidKey, "Manager has no primary signing key")
	}
	var cfg TokenExchangeOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	maxDepth := cfg.MaxDelegationDepth
	if maxDepth <= 0 {
		maxDepth = defaultMaxExchangeDepth
	}
	defaultTTL := cfg.DefaultTTL
	if defaultTTL <= 0 {
		defaultTTL = 5 * time.Minute
	}

	subjTok := strings.TrimSpace(req.SubjectToken)
	if subjTok == "" {
		return TokenExchangeResponse{}, wrapError(ErrInvalidTokenExchange, "subject_token is required")
	}
	if st := strings.TrimSpace(req.SubjectTokenType); st != "" && st != TokenTypeAccessToken && st != TokenTypeJWT {
		return TokenExchangeResponse{}, wrapError(ErrInvalidTokenExchange, "unsupported subject_token_type")
	}

	// 1. Verify upstream SubjectToken (allows any valid audience on m's issuer unless m.audience is set).
	subjPolicy := m.AccessPolicy()
	verifiedSubj, err := VerifyContext[Claims](ctx, subjTok, m.source, subjPolicy)
	if err != nil {
		return TokenExchangeResponse{}, err
	}
	upClaims := verifiedSubj.Claims

	// 2. Resolve and verify Actor identity (either via ActorToken JWT or authenticated ActorSubject).
	var actorSub, actorIss string
	actorClientID := strings.TrimSpace(req.ActorClientID)
	if strings.TrimSpace(req.ActorToken) != "" {
		actSrc := cfg.ActorSource
		if actSrc == nil {
			actSrc = m.source
		}
		var actPol ValidationPolicy
		if cfg.ActorPolicy != nil {
			actPol = *cfg.ActorPolicy
		} else {
			actPol = m.AccessPolicy()
			actPol.Audience = ""
		}
		verifiedAct, aErr := VerifyContext[Claims](ctx, strings.TrimSpace(req.ActorToken), actSrc, actPol)
		if aErr != nil {
			return TokenExchangeResponse{}, aErr
		}
		actorSub = strings.TrimSpace(verifiedAct.Claims.Subject)
		actorIss = strings.TrimSpace(verifiedAct.Claims.Issuer)
	} else {
		actorSub = strings.TrimSpace(req.ActorSubject)
		actorIss = m.issuer
	}
	if actorSub == "" {
		return TokenExchangeResponse{}, wrapError(ErrInvalidTokenExchange, "actor_token or authenticated actor_subject is required")
	}

	// 3. Enforce RFC 8693 §4.2 may_act authorization.
	if cfg.RequireMayAct && upClaims.MayAct == nil {
		return TokenExchangeResponse{}, ErrUnauthorizedActor
	}
	if upClaims.MayAct != nil && !upClaims.MayAct.Permits(actorSub, actorClientID) {
		return TokenExchangeResponse{}, ErrUnauthorizedActor
	}

	// 4. Construct nested RFC 8693 §4.1 act delegation chain and enforce max depth.
	nextAct := &ActorClaim{
		Subject:  actorSub,
		Issuer:   actorIss,
		ClientID: actorClientID,
		Actor:    upClaims.Actor,
	}
	if nextAct.Depth() > maxDepth {
		return TokenExchangeResponse{}, ErrMaxDelegationDepth
	}

	// 5. Enforce strict scope subset attenuation (preventing privilege escalation).
	var outScopes []string
	if len(req.RequestedScopes) == 0 {
		outScopes = append([]string(nil), upClaims.Scopes...)
	} else {
		seen := make(map[string]struct{}, len(req.RequestedScopes))
		for _, rawSc := range req.RequestedScopes {
			for _, sc := range strings.Fields(rawSc) {
				if !scopeAllowedByHeld(sc, upClaims.Scopes, req.AllowScopeWildcard) {
					return TokenExchangeResponse{}, ErrScopeEscalation
				}
				if _, dup := seen[sc]; !dup {
					seen[sc] = struct{}{}
					outScopes = append(outScopes, sc)
				}
			}
		}
	}

	// 6. Validate target audience against AllowedAudiences if configured.
	var outAud ClaimStrings
	for _, a := range req.TargetAudience {
		ta := strings.TrimSpace(a)
		if ta == "" {
			continue
		}
		if len(cfg.AllowedAudiences) > 0 {
			allowed := false
			for _, allow := range cfg.AllowedAudiences {
				if constantTimeStringEqual(allow, ta) {
					allowed = true
					break
				}
			}
			if !allowed {
				return TokenExchangeResponse{}, wrapError(ErrInvalidTokenExchange, "target audience is not permitted")
			}
		}
		outAud = append(outAud, ta)
	}
	if len(outAud) == 0 {
		if m.audience != "" {
			outAud = ClaimStrings{m.audience}
		} else {
			outAud = append(ClaimStrings(nil), upClaims.Audience...)
		}
	}

	// 7. Compute downstream token expiration, strictly capped by upstream subject token exp!
	now := m.nowFn().UTC().Truncate(time.Second)
	ttl := req.RequestedTTL
	if ttl <= 0 {
		ttl = defaultTTL
	}
	exp := now.Add(ttl)
	if upClaims.ExpiresAt != nil && !upClaims.ExpiresAt.Time.IsZero() && exp.After(upClaims.ExpiresAt.Time) {
		exp = upClaims.ExpiresAt.Time
	}
	if !exp.After(now) {
		return TokenExchangeResponse{}, ErrTokenExpired
	}

	jti, err := generateRandomID(16)
	if err != nil {
		return TokenExchangeResponse{}, err
	}

	var cnf *Confirmation
	tokenType := "Bearer"
	if req.HolderPublicJWK != nil {
		jkt, tErr := req.HolderPublicJWK.Thumbprint()
		if tErr != nil {
			return TokenExchangeResponse{}, tErr
		}
		cnf = &Confirmation{JKT: jkt}
		tokenType = "DPoP"
	}

	mintedClaims := Claims{
		RegisteredClaims: RegisteredClaims{
			Issuer:       m.issuer,
			Subject:      upClaims.Subject,
			Audience:     outAud,
			IssuedAt:     NewNumericDate(now),
			NotBefore:    NewNumericDate(now),
			ExpiresAt:    NewNumericDate(exp),
			ID:           jti,
			Purpose:      PurposeAccess,
			Confirmation: cnf,
		},
		Roles:       append([]string(nil), upClaims.Roles...),
		Scopes:      outScopes,
		Permissions: append([]string(nil), upClaims.Permissions...),
		SessionID:   upClaims.SessionID,
		TenantID:    upClaims.TenantID,
		Actor:       nextAct,
		MayAct:      req.MayActForNext,
	}

	signed, err := Sign(mintedClaims, m.ring.Primary())
	if err != nil {
		return TokenExchangeResponse{}, err
	}

	expiresIn := int64(exp.Sub(now).Seconds())
	if expiresIn < 0 {
		expiresIn = 0
	}
	return TokenExchangeResponse{
		AccessToken:     signed,
		IssuedTokenType: TokenTypeAccessToken,
		TokenType:       tokenType,
		ExpiresIn:       expiresIn,
		Scope:           strings.Join(outScopes, " "),
		Claims:          mintedClaims,
	}, nil
}

// TokenExchangeHandler returns a standard net/http handler implementing RFC 8693 §2.1 & §2.2
// over both application/x-www-form-urlencoded and application/json POST bodies.
func (m *Manager) TokenExchangeHandler(opts ...TokenExchangeOptions) http.Handler {
	var cfg TokenExchangeOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	writeOAuthErr := func(w http.ResponseWriter, status int, code, desc string) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"error":             code,
			"error_description": desc,
		})
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeOAuthErr(w, http.StatusMethodNotAllowed, "invalid_request", "POST method required")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)

		var exReq TokenExchangeRequest
		var grantType string
		ct := strings.ToLower(r.Header.Get("Content-Type"))
		if strings.Contains(ct, "application/json") {
			var body struct {
				GrantType        string   `json:"grant_type"`
				SubjectToken     string   `json:"subject_token"`
				SubjectTokenType string   `json:"subject_token_type"`
				ActorToken       string   `json:"actor_token"`
				ActorTokenType   string   `json:"actor_token_type"`
				Audience         []string `json:"audience"`
				Scope            string   `json:"scope"`
				HolderPublicJWK  *JWK     `json:"holder_public_jwk,omitempty"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeOAuthErr(w, http.StatusBadRequest, "invalid_request", err.Error())
				return
			}
			grantType = body.GrantType
			exReq = TokenExchangeRequest{
				SubjectToken:     body.SubjectToken,
				SubjectTokenType: body.SubjectTokenType,
				ActorToken:       body.ActorToken,
				ActorTokenType:   body.ActorTokenType,
				TargetAudience:   body.Audience,
				HolderPublicJWK:  body.HolderPublicJWK,
			}
			if strings.TrimSpace(body.Scope) != "" {
				exReq.RequestedScopes = strings.Fields(body.Scope)
			}
		} else {
			if err := r.ParseForm(); err != nil {
				writeOAuthErr(w, http.StatusBadRequest, "invalid_request", err.Error())
				return
			}
			grantType = r.PostFormValue("grant_type")
			exReq = TokenExchangeRequest{
				SubjectToken:     r.PostFormValue("subject_token"),
				SubjectTokenType: r.PostFormValue("subject_token_type"),
				ActorToken:       r.PostFormValue("actor_token"),
				ActorTokenType:   r.PostFormValue("actor_token_type"),
				TargetAudience:   r.PostForm["audience"],
			}
			if sc := strings.TrimSpace(r.PostFormValue("scope")); sc != "" {
				exReq.RequestedScopes = strings.Fields(sc)
			}
		}

		if grantType != GrantTypeTokenExchange {
			writeOAuthErr(w, http.StatusBadRequest, "unsupported_grant_type", "expected urn:ietf:params:oauth:grant-type:token-exchange")
			return
		}

		resp, err := m.ExchangeToken(r.Context(), exReq, cfg)
		if err != nil {
			switch {
			case errors.Is(err, ErrScopeEscalation):
				writeOAuthErr(w, http.StatusBadRequest, "invalid_scope", err.Error())
			case errors.Is(err, ErrUnauthorizedActor), errors.Is(err, ErrMaxDelegationDepth):
				writeOAuthErr(w, http.StatusForbidden, "invalid_grant", err.Error())
			case errors.Is(err, ErrInvalidTokenExchange):
				writeOAuthErr(w, http.StatusBadRequest, "invalid_request", err.Error())
			default:
				writeOAuthErr(w, http.StatusUnauthorized, "invalid_grant", err.Error())
			}
			return
		}

		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
	})
}
