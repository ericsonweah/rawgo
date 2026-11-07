package auth

import (
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// OAuth2ProviderConfig configures an OAuth 2.0 + PKCE S256 (and optional OIDC ID Token) SSO provider.
type OAuth2ProviderConfig struct {
	// Name is the canonical lowercase provider slug (e.g. "github", "google", "gitlab", "microsoft").
	Name         string
	DisplayName  string
	ClientID     string
	ClientSecret string
	AuthURL      string
	TokenURL     string
	UserInfoURL  string
	// EmailsURL is an optional secondary endpoint (e.g. GitHub's https://api.github.com/user/emails)
	// queried when UserInfoURL does not return a primary verified email address.
	EmailsURL   string
	RedirectURL string
	Scopes      []string

	// Optional OIDC ID token validation parameters when the provider also issues OIDC ID tokens.
	Issuer       string
	HMACSecret   []byte
	RSAPublicKey *rsa.PublicKey

	// AllowVerifiedEmailAutoLink controls whether a verified external email automatically links
	// to an existing local Account with the same email. Unverified external emails are NEVER auto-linked.
	AllowVerifiedEmailAutoLink bool

	// UserInfoParser optionally overrides built-in JSON profile extraction.
	UserInfoParser func(raw []byte) (*OAuthUserProfile, error)
	HTTPClient     *http.Client
}

// String redacts ClientSecret and HMACSecret when formatting OAuth2ProviderConfig.
func (c OAuth2ProviderConfig) String() string {
	return fmt.Sprintf("OAuth2ProviderConfig{Name:%q, ClientID:%q, ClientSecret:\"[REDACTED]\"}", c.Name, c.ClientID)
}

// GoString redacts secrets when formatting with %#v.
func (c OAuth2ProviderConfig) GoString() string {
	return c.String()
}

// OAuth2ProviderPublicInfo describes a registered OAuth2 provider without secrets.
type OAuth2ProviderPublicInfo struct {
	Name        string   `json:"name"`
	DisplayName string   `json:"display_name"`
	Scopes      []string `json:"scopes"`
}

// OAuthUserProfile holds normalized identity attributes extracted from an OAuth2/OIDC provider.
type OAuthUserProfile struct {
	Provider      string `json:"provider"`
	Subject       string `json:"subject"`
	Email         string `json:"email,omitempty"`
	EmailVerified bool   `json:"email_verified"`
	Username      string `json:"username,omitempty"`
	DisplayName   string `json:"display_name,omitempty"`
	AvatarURL     string `json:"avatar_url,omitempty"`
}

// OAuthLinkRecord stores metadata for a linked external OAuth2/OIDC identity on an Account.
type OAuthLinkRecord struct {
	AccountID               string    `json:"account_id"`
	TenantID                string    `json:"tenant_id"`
	Provider                string    `json:"provider"`
	Subject                 string    `json:"subject"`
	Email                   string    `json:"email,omitempty"`
	Username                string    `json:"username,omitempty"`
	DisplayName             string    `json:"display_name,omitempty"`
	EncryptedTokenMetadata  string    `json:"-"`
	LinkedAt                time.Time `json:"linked_at"`
	LastAuthenticatedAt     time.Time `json:"last_authenticated_at"`
}

// Clone returns a copy of OAuthLinkRecord.
func (r *OAuthLinkRecord) Clone() *OAuthLinkRecord {
	if r == nil {
		return nil
	}
	cp := *r
	return &cp
}

// OAuthLinkStore is an optional capability interface implemented by Store backends (including MemoryStore)
// for rich multi-provider OAuth2/OIDC account linking and unlinking.
type OAuthLinkStore interface {
	SaveOAuthLink(ctx context.Context, rec *OAuthLinkRecord) error
	GetOAuthLinkBySubject(ctx context.Context, tenantID, provider, subject string) (*OAuthLinkRecord, error)
	ListOAuthLinks(ctx context.Context, accountID string) ([]*OAuthLinkRecord, error)
	DeleteOAuthLink(ctx context.Context, accountID, provider string) error
}

func oauthSubjectKey(tenantID, provider, subject string) string {
	return NormalizeTenant(tenantID) + "|" + normalizeProviderSlug(provider) + "|" + strings.TrimSpace(subject)
}

func normalizeProviderSlug(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// SaveOAuthLink persists or updates an OAuthLinkRecord in MemoryStore, enforcing 1:1 subject uniqueness per tenant.
func (s *MemoryStore) SaveOAuthLink(ctx context.Context, rec *OAuthLinkRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if rec == nil || strings.TrimSpace(rec.AccountID) == "" || strings.TrimSpace(rec.Provider) == "" || strings.TrimSpace(rec.Subject) == "" {
		return ErrInvalidCredentials
	}
	key := oauthSubjectKey(rec.TenantID, rec.Provider, rec.Subject)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.oauthLinks == nil {
		s.oauthLinks = make(map[string]*OAuthLinkRecord)
	}
	if existing, ok := s.oauthLinks[key]; ok && existing.AccountID != rec.AccountID {
		return ErrAccountAlreadyExists
	}
	// Replace any prior link for the same (AccountID, Provider).
	prov := normalizeProviderSlug(rec.Provider)
	for k, prev := range s.oauthLinks {
		if prev.AccountID == rec.AccountID && normalizeProviderSlug(prev.Provider) == prov && k != key {
			delete(s.oauthLinks, k)
		}
	}
	cp := rec.Clone()
	cp.TenantID = NormalizeTenant(cp.TenantID)
	cp.Provider = prov
	s.oauthLinks[key] = cp
	return nil
}

// GetOAuthLinkBySubject resolves a linked OAuthLinkRecord by (tenantID, provider, subject).
func (s *MemoryStore) GetOAuthLinkBySubject(ctx context.Context, tenantID, provider, subject string) (*OAuthLinkRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := oauthSubjectKey(tenantID, provider, subject)
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.oauthLinks[key]
	if !ok {
		return nil, ErrAccountNotFound
	}
	return rec.Clone(), nil
}

// ListOAuthLinks returns all OAuth2/OIDC identities linked to accountID sorted by provider name.
func (s *MemoryStore) ListOAuthLinks(ctx context.Context, accountID string) ([]*OAuthLinkRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*OAuthLinkRecord, 0, 4)
	for _, rec := range s.oauthLinks {
		if rec.AccountID == accountID {
			out = append(out, rec.Clone())
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Provider < out[j].Provider
	})
	return out, nil
}

// DeleteOAuthLink removes a provider link from accountID in MemoryStore.
func (s *MemoryStore) DeleteOAuthLink(ctx context.Context, accountID, provider string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	prov := normalizeProviderSlug(provider)
	s.mu.Lock()
	defer s.mu.Unlock()
	found := false
	for k, rec := range s.oauthLinks {
		if rec.AccountID == accountID && rec.Provider == prov {
			delete(s.oauthLinks, k)
			found = true
		}
	}
	if !found {
		return ErrAccountNotFound
	}
	return nil
}

// GitHubOAuth2Preset returns a preconfigured OAuth2ProviderConfig for GitHub OAuth 2.0 + PKCE.
func GitHubOAuth2Preset(clientID, clientSecret, redirectURL string) OAuth2ProviderConfig {
	return OAuth2ProviderConfig{
		Name:         "github",
		DisplayName:  "GitHub",
		ClientID:     clientID,
		ClientSecret: clientSecret,
		AuthURL:      "https://github.com/login/oauth/authorize",
		TokenURL:     "https://github.com/login/oauth/access_token",
		UserInfoURL:  "https://api.github.com/user",
		EmailsURL:    "https://api.github.com/user/emails",
		RedirectURL:  redirectURL,
		Scopes:       []string{"read:user", "user:email"},
	}
}

// GoogleOAuth2Preset returns a preconfigured OAuth2ProviderConfig for Google OAuth 2.0 / OIDC.
func GoogleOAuth2Preset(clientID, clientSecret, redirectURL string) OAuth2ProviderConfig {
	return OAuth2ProviderConfig{
		Name:         "google",
		DisplayName:  "Google",
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Issuer:       "https://accounts.google.com",
		AuthURL:      "https://accounts.google.com/o/oauth2/v2/auth",
		TokenURL:     "https://oauth2.googleapis.com/token",
		UserInfoURL:  "https://openidconnect.googleapis.com/v1/userinfo",
		RedirectURL:  redirectURL,
		Scopes:       []string{"openid", "profile", "email"},
	}
}

// GitLabOAuth2Preset returns a preconfigured OAuth2ProviderConfig for GitLab (cloud or self-hosted).
func GitLabOAuth2Preset(baseURL, clientID, clientSecret, redirectURL string) OAuth2ProviderConfig {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "https://gitlab.com"
	}
	return OAuth2ProviderConfig{
		Name:         "gitlab",
		DisplayName:  "GitLab",
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Issuer:       base,
		AuthURL:      base + "/oauth/authorize",
		TokenURL:     base + "/oauth/token",
		UserInfoURL:  base + "/api/v4/user",
		RedirectURL:  redirectURL,
		Scopes:       []string{"read_user"},
	}
}

// MicrosoftEntraOAuth2Preset returns a preconfigured OAuth2ProviderConfig for Microsoft Entra ID / Azure AD.
func MicrosoftEntraOAuth2Preset(entraTenant, clientID, clientSecret, redirectURL string) OAuth2ProviderConfig {
	t := strings.TrimSpace(entraTenant)
	if t == "" {
		t = "common"
	}
	return OAuth2ProviderConfig{
		Name:         "microsoft",
		DisplayName:  "Microsoft",
		ClientID:     clientID,
		ClientSecret: clientSecret,
		AuthURL:      "https://login.microsoftonline.com/" + t + "/oauth2/v2.0/authorize",
		TokenURL:     "https://login.microsoftonline.com/" + t + "/oauth2/v2.0/token",
		UserInfoURL:  "https://graph.microsoft.com/oidc/userinfo",
		RedirectURL:  redirectURL,
		Scopes:       []string{"openid", "profile", "email"},
	}
}

// RegisterOAuth2Provider registers or replaces an OAuth 2.0 + PKCE provider on Authenticator.
func (a *Authenticator) RegisterOAuth2Provider(cfg OAuth2ProviderConfig) error {
	slug := normalizeProviderSlug(cfg.Name)
	if slug == "" || strings.TrimSpace(cfg.ClientID) == "" || strings.TrimSpace(cfg.AuthURL) == "" || strings.TrimSpace(cfg.TokenURL) == "" {
		return ErrOAuthProviderNotConfigured
	}
	cfg.Name = slug
	if strings.TrimSpace(cfg.DisplayName) == "" {
		cfg.DisplayName = strings.ToUpper(slug[:1]) + slug[1:]
	}
	cfg.Scopes = slices.Clone(cfg.Scopes)
	a.oauthMu.Lock()
	if a.oauthProviders == nil {
		a.oauthProviders = make(map[string]OAuth2ProviderConfig)
	}
	a.oauthProviders[slug] = cfg
	a.oauthMu.Unlock()
	return nil
}

// OAuth2Providers returns public metadata for all registered OAuth2 providers sorted by name.
func (a *Authenticator) OAuth2Providers() []OAuth2ProviderPublicInfo {
	a.oauthMu.RLock()
	defer a.oauthMu.RUnlock()
	out := make([]OAuth2ProviderPublicInfo, 0, len(a.oauthProviders))
	for _, p := range a.oauthProviders {
		out = append(out, OAuth2ProviderPublicInfo{
			Name:        p.Name,
			DisplayName: p.DisplayName,
			Scopes:      slices.Clone(p.Scopes),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

func (a *Authenticator) getOAuth2Provider(name string) (OAuth2ProviderConfig, error) {
	slug := normalizeProviderSlug(name)
	a.oauthMu.RLock()
	cfg, ok := a.oauthProviders[slug]
	a.oauthMu.RUnlock()
	if !ok {
		return OAuth2ProviderConfig{}, ErrOAuthProviderNotConfigured
	}
	return cfg, nil
}

// OAuth2BeginInput configures an authorization request for either SSO login or authenticated account linking.
type OAuth2BeginInput struct {
	Provider      string
	TenantID      string
	ReturnURL     string
	RedirectURI   string // Optional override when registered RedirectURL is dynamic per local port
	LinkAccountID string // When non-empty, binds the state to link the external identity to LinkAccountID
}

// OAuth2AuthRequest holds the authorization redirect URL and single-use PKCE/state metadata.
type OAuth2AuthRequest struct {
	Provider         string `json:"provider"`
	AuthorizationURL string `json:"authorization_url"`
	State            string `json:"state"`
	CodeVerifier     string `json:"-"`
}

// OAuth2CallbackResult holds the outcome of CompleteOAuth2Flow.
type OAuth2CallbackResult struct {
	Mode        string           `json:"mode"` // "login" or "link"
	LoginResult *LoginResult     `json:"login_result,omitempty"`
	Link        *OAuthLinkRecord `json:"link,omitempty"`
	ReturnURL   string           `json:"return_url"`
}

// BeginOAuth2Flow initiates an RFC 6749 + RFC 7636 PKCE (S256) authorization flow for a registered provider.
func (a *Authenticator) BeginOAuth2Flow(ctx context.Context, in OAuth2BeginInput) (*OAuth2AuthRequest, error) {
	cfg, err := a.getOAuth2Provider(in.Provider)
	if err != nil {
		return nil, err
	}
	safeReturn, err := ValidateReturnURL(in.ReturnURL, a.cfg.AllowedRedirectHosts...)
	if err != nil {
		return nil, err
	}
	redirectURI := strings.TrimSpace(in.RedirectURI)
	if redirectURI == "" {
		redirectURI = cfg.RedirectURL
	}

	mode := "login"
	acctID := strings.TrimSpace(in.LinkAccountID)
	tenantID := NormalizeTenant(in.TenantID)
	if acctID != "" {
		mode = "link"
		acct, err := a.cfg.Store.GetAccountByID(ctx, acctID)
		if err != nil {
			return nil, err
		}
		tenantID = acct.TenantID
	}

	codeVerifier, err := randomBase64URL(32)
	if err != nil {
		return nil, err
	}
	nonce, err := randomBase64URL(24)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(codeVerifier))
	codeChallenge := base64.RawURLEncoding.EncodeToString(sum[:])

	meta := map[string]string{
		"provider":      cfg.Name,
		"mode":          mode,
		"code_verifier": codeVerifier,
		"nonce":         nonce,
		"return_url":    safeReturn,
		"redirect_uri":  redirectURI,
	}
	stateToken, err := a.issueChallenge(ctx, PurposeOAuthState, acctID, tenantID, cfg.Name, 10*time.Minute, meta)
	if err != nil {
		return nil, err
	}

	u, err := url.Parse(cfg.AuthURL)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", cfg.ClientID)
	if redirectURI != "" {
		q.Set("redirect_uri", redirectURI)
	}
	if len(cfg.Scopes) > 0 {
		q.Set("scope", strings.Join(cfg.Scopes, " "))
	}
	q.Set("state", stateToken)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	if cfg.Issuer != "" || slices.Contains(cfg.Scopes, "openid") {
		q.Set("nonce", nonce)
	}
	u.RawQuery = q.Encode()

	return &OAuth2AuthRequest{
		Provider:         cfg.Name,
		AuthorizationURL: u.String(),
		State:            stateToken,
		CodeVerifier:     codeVerifier,
	}, nil
}

// CompleteOAuth2Flow atomically consumes the PurposeOAuthState challenge, exchanges the authorization
// code with PKCE code_verifier, resolves the normalized provider profile, and completes either
// federated SSO login or authenticated account linking.
func (a *Authenticator) CompleteOAuth2Flow(ctx context.Context, providerName, stateParam, codeParam string) (*OAuth2CallbackResult, error) {
	cfg, err := a.getOAuth2Provider(providerName)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(codeParam) == "" {
		return nil, ErrInvalidCredentials
	}

	now := a.now()
	stateHash := sha256Hex("challenge:" + strings.TrimSpace(stateParam))
	rec, err := a.cfg.Store.ConsumeChallenge(ctx, PurposeOAuthState, stateHash, now)
	if err != nil {
		return nil, ErrOIDCStateMismatch
	}
	if rec.Metadata["provider"] != cfg.Name {
		return nil, ErrOIDCStateMismatch
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", strings.TrimSpace(codeParam))
	form.Set("client_id", cfg.ClientID)
	if cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	if ru := rec.Metadata["redirect_uri"]; ru != "" {
		form.Set("redirect_uri", ru)
	}
	form.Set("code_verifier", rec.Metadata["code_verifier"])

	tokenReq, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokenReq.Header.Set("Accept", "application/json")

	tokenResp, err := httpClient.Do(tokenReq)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrOAuthExchangeFailed, err)
	}
	defer tokenResp.Body.Close()
	tokenBody, err := io.ReadAll(io.LimitReader(tokenResp.Body, 1<<20))
	if err != nil || tokenResp.StatusCode != http.StatusOK {
		return nil, ErrOAuthExchangeFailed
	}

	var tokens struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		Scope        string `json:"scope"`
		IDToken      string `json:"id_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(tokenBody, &tokens); err != nil {
		return nil, ErrOAuthExchangeFailed
	}
	if tokens.AccessToken == "" && tokens.IDToken == "" {
		return nil, ErrOAuthExchangeFailed
	}

	profile, err := a.resolveOAuthProfile(ctx, httpClient, cfg, tokens.AccessToken, tokens.IDToken, rec.Metadata["nonce"], now)
	if err != nil {
		return nil, err
	}

	encryptedMeta, _ := a.cipher.Encrypt([]byte(fmt.Sprintf(`{"scope":%q,"expires_in":%d}`, tokens.Scope, tokens.ExpiresIn)), cfg.Name+"|"+profile.Subject)

	if rec.Metadata["mode"] == "link" && rec.AccountID != "" {
		link, err := a.linkProfileToAccount(ctx, rec.AccountID, cfg, profile, encryptedMeta, now)
		if err != nil {
			return nil, err
		}
		return &OAuth2CallbackResult{
			Mode:      "link",
			Link:      link,
			ReturnURL: rec.Metadata["return_url"],
		}, nil
	}

	acct, link, err := a.resolveOrProvisionOAuthAccount(ctx, cfg, rec.TenantID, profile, encryptedMeta, now)
	if err != nil {
		return nil, err
	}
	if err := checkAccountEligibility(acct, now, false); err != nil {
		return nil, err
	}
	p := PrincipalFromAccount(acct, MethodOAuth2, AssuranceAAL1, now)
	return &OAuth2CallbackResult{
		Mode: "login",
		LoginResult: &LoginResult{
			Stage:     StageAuthenticated,
			Principal: p,
			Account:   acct.Clone(),
		},
		Link:      link,
		ReturnURL: rec.Metadata["return_url"],
	}, nil
}

func (a *Authenticator) resolveOAuthProfile(ctx context.Context, httpClient *http.Client, cfg OAuth2ProviderConfig, accessToken, idToken, expectedNonce string, now time.Time) (*OAuthUserProfile, error) {
	var profile *OAuthUserProfile

	// 1. Validate OIDC ID Token if present and cryptographic keys + Issuer are configured.
	if idToken != "" && cfg.Issuer != "" && (len(cfg.HMACSecret) > 0 || cfg.RSAPublicKey != nil) {
		oidcCfg := OIDCProviderConfig{
			ProviderName: cfg.Name,
			Issuer:       cfg.Issuer,
			ClientID:     cfg.ClientID,
			HMACSecret:   cfg.HMACSecret,
			RSAPublicKey: cfg.RSAPublicKey,
		}
		claims, err := verifyOIDCIDToken(idToken, oidcCfg, expectedNonce, now)
		if err != nil {
			return nil, err
		}
		profile = &OAuthUserProfile{
			Provider:      cfg.Name,
			Subject:       claims.Subject,
			Email:         NormalizeEmail(claims.Email),
			EmailVerified: claims.EmailVerified,
			DisplayName:   strings.TrimSpace(claims.Name),
		}
	}

	// 2. Fetch UserInfo JSON endpoint when configured and accessToken is available.
	if cfg.UserInfoURL != "" && accessToken != "" {
		uReq, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.UserInfoURL, nil)
		if err != nil {
			return nil, err
		}
		uReq.Header.Set("Authorization", "Bearer "+accessToken)
		uReq.Header.Set("Accept", "application/json")
		uReq.Header.Set("User-Agent", "RawGo-Auth/0.3")

		uResp, err := httpClient.Do(uReq)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrOAuthExchangeFailed, err)
		}
		defer uResp.Body.Close()
		uBody, err := io.ReadAll(io.LimitReader(uResp.Body, 1<<20))
		if err != nil || uResp.StatusCode != http.StatusOK {
			return nil, ErrOAuthExchangeFailed
		}

		var parsed *OAuthUserProfile
		if cfg.UserInfoParser != nil {
			parsed, err = cfg.UserInfoParser(uBody)
		} else {
			parsed, err = parseStandardUserInfoJSON(cfg.Name, uBody)
		}
		if err != nil {
			return nil, err
		}
		if profile == nil {
			profile = parsed
		} else {
			if profile.Email == "" {
				profile.Email = parsed.Email
				profile.EmailVerified = parsed.EmailVerified
			}
			if profile.Username == "" {
				profile.Username = parsed.Username
			}
			if profile.DisplayName == "" {
				profile.DisplayName = parsed.DisplayName
			}
			if profile.AvatarURL == "" {
				profile.AvatarURL = parsed.AvatarURL
			}
		}
	}

	if profile == nil || strings.TrimSpace(profile.Subject) == "" {
		return nil, ErrOAuthExchangeFailed
	}

	// 3. Optional secondary verified-emails endpoint (e.g. GitHub /user/emails when profile email is private).
	if (profile.Email == "" || !profile.EmailVerified) && cfg.EmailsURL != "" && accessToken != "" {
		if email, verified, ok := fetchPrimaryVerifiedEmail(ctx, httpClient, cfg.EmailsURL, accessToken); ok {
			profile.Email = email
			profile.EmailVerified = verified
		}
	}

	profile.Provider = cfg.Name
	profile.Email = NormalizeEmail(profile.Email)
	return profile, nil
}

func parseStandardUserInfoJSON(provider string, raw []byte) (*OAuthUserProfile, error) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, ErrOAuthExchangeFailed
	}
	sub := firstStringOrInt(m, "sub", "id", "uid")
	if sub == "" {
		return nil, ErrOAuthExchangeFailed
	}
	email := NormalizeEmail(firstStringOrInt(m, "email", "mail", "userPrincipalName"))
	username := strings.TrimSpace(firstStringOrInt(m, "preferred_username", "login", "username"))
	displayName := strings.TrimSpace(firstStringOrInt(m, "name", "display_name", "global_name"))
	avatar := strings.TrimSpace(firstStringOrInt(m, "picture", "avatar_url"))

	verified := false
	switch v := m["email_verified"].(type) {
	case bool:
		verified = v
	case string:
		verified = strings.EqualFold(v, "true")
	}
	if !verified {
		if v, ok := m["verified_email"].(bool); ok && v {
			verified = true
		}
		// GitLab /api/v4/user sets confirmed_at when the primary email is verified.
		if ca := firstStringOrInt(m, "confirmed_at"); ca != "" && email != "" {
			verified = true
		}
	}

	return &OAuthUserProfile{
		Provider:      provider,
		Subject:       sub,
		Email:         email,
		EmailVerified: verified,
		Username:      username,
		DisplayName:   displayName,
		AvatarURL:     avatar,
	}, nil
}

func firstStringOrInt(m map[string]any, keys ...string) string {
	for _, k := range keys {
		val, exists := m[k]
		if !exists || val == nil {
			continue
		}
		switch v := val.(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		case float64:
			return strconv.FormatInt(int64(v), 10)
		case json.Number:
			return v.String()
		}
	}
	return ""
}

func fetchPrimaryVerifiedEmail(ctx context.Context, httpClient *http.Client, emailsURL, accessToken string) (string, bool, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, emailsURL, nil)
	if err != nil {
		return "", false, false
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "RawGo-Auth/0.3")

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", false, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<19))
	if err != nil {
		return "", false, false
	}
	var entries []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := json.Unmarshal(body, &entries); err != nil {
		return "", false, false
	}
	for _, e := range entries {
		if e.Primary && e.Verified && strings.TrimSpace(e.Email) != "" {
			return NormalizeEmail(e.Email), true, true
		}
	}
	for _, e := range entries {
		if e.Verified && strings.TrimSpace(e.Email) != "" {
			return NormalizeEmail(e.Email), true, true
		}
	}
	return "", false, false
}

func (a *Authenticator) linkProfileToAccount(ctx context.Context, accountID string, cfg OAuth2ProviderConfig, profile *OAuthUserProfile, encryptedMeta string, now time.Time) (*OAuthLinkRecord, error) {
	acct, err := a.cfg.Store.GetAccountByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	extKey := cfg.Name + "|" + profile.Subject
	if existing, err := a.cfg.Store.GetAccountByExternalID(ctx, acct.TenantID, extKey); err == nil && existing.ID != acct.ID {
		return nil, ErrAccountAlreadyExists
	}

	if acct.ExternalIdentities == nil {
		acct.ExternalIdentities = make(map[string]string)
	}
	// Remove any older subject for the same provider on this account.
	for k := range acct.ExternalIdentities {
		if strings.HasPrefix(k, cfg.Name+"|") && k != extKey {
			delete(acct.ExternalIdentities, k)
		}
	}
	acct.ExternalIdentities[extKey] = now.Format(time.RFC3339)
	acct.UpdatedAt = now
	if err := a.cfg.Store.UpdateAccount(ctx, acct); err != nil {
		return nil, err
	}

	link := &OAuthLinkRecord{
		AccountID:              acct.ID,
		TenantID:               acct.TenantID,
		Provider:               cfg.Name,
		Subject:                profile.Subject,
		Email:                  profile.Email,
		Username:               profile.Username,
		DisplayName:            profile.DisplayName,
		EncryptedTokenMetadata: encryptedMeta,
		LinkedAt:               now,
		LastAuthenticatedAt:    now,
	}
	if ls, ok := a.cfg.Store.(OAuthLinkStore); ok {
		if err := ls.SaveOAuthLink(ctx, link); err != nil {
			return nil, err
		}
	}
	return link, nil
}

func (a *Authenticator) resolveOrProvisionOAuthAccount(ctx context.Context, cfg OAuth2ProviderConfig, tenantID string, profile *OAuthUserProfile, encryptedMeta string, now time.Time) (*Account, *OAuthLinkRecord, error) {
	normTenant := NormalizeTenant(tenantID)
	extKey := cfg.Name + "|" + profile.Subject

	// 1. Check OAuthLinkStore or Account.ExternalIdentities first.
	if ls, ok := a.cfg.Store.(OAuthLinkStore); ok {
		if existingLink, err := ls.GetOAuthLinkBySubject(ctx, normTenant, cfg.Name, profile.Subject); err == nil {
			acct, err := a.cfg.Store.GetAccountByID(ctx, existingLink.AccountID)
			if err != nil {
				return nil, nil, err
			}
			acct.LastLoginAt = now
			acct.UpdatedAt = now
			_ = a.cfg.Store.UpdateAccount(ctx, acct)
			existingLink.LastAuthenticatedAt = now
			existingLink.EncryptedTokenMetadata = encryptedMeta
			_ = ls.SaveOAuthLink(ctx, existingLink)
			return acct, existingLink, nil
		}
	}
	if acct, err := a.cfg.Store.GetAccountByExternalID(ctx, normTenant, extKey); err == nil {
		acct.LastLoginAt = now
		acct.UpdatedAt = now
		_ = a.cfg.Store.UpdateAccount(ctx, acct)
		link := &OAuthLinkRecord{
			AccountID:              acct.ID,
			TenantID:               acct.TenantID,
			Provider:               cfg.Name,
			Subject:                profile.Subject,
			Email:                  profile.Email,
			Username:               profile.Username,
			DisplayName:            profile.DisplayName,
			EncryptedTokenMetadata: encryptedMeta,
			LinkedAt:               now,
			LastAuthenticatedAt:    now,
		}
		if ls, ok := a.cfg.Store.(OAuthLinkStore); ok {
			_ = ls.SaveOAuthLink(ctx, link)
		}
		return acct, link, nil
	} else if !errors.Is(err, ErrAccountNotFound) {
		return nil, nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}

	// 2. Check email collision: ONLY auto-link if external email is verified AND policy permits.
	if profile.Email != "" {
		existing, err := a.cfg.Store.GetAccountByEmail(ctx, normTenant, profile.Email)
		if err == nil {
			if !profile.EmailVerified || !cfg.AllowVerifiedEmailAutoLink {
				return nil, nil, ErrAccountAlreadyExists
			}
			link, err := a.linkProfileToAccount(ctx, existing.ID, cfg, profile, encryptedMeta, now)
			if err != nil {
				return nil, nil, err
			}
			updated, err := a.cfg.Store.GetAccountByID(ctx, existing.ID)
			if err != nil {
				return nil, nil, err
			}
			updated.EmailVerified = true
			updated.LastLoginAt = now
			updated.UpdatedAt = now
			_ = a.cfg.Store.UpdateAccount(ctx, updated)
			return updated, link, nil
		} else if !errors.Is(err, ErrAccountNotFound) {
			return nil, nil, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
	}

	// 3. Provision a new federated Account.
	newID, err := randomHexID(16)
	if err != nil {
		return nil, nil, err
	}
	acct := &Account{
		ID:            newID,
		TenantID:      normTenant,
		Email:         profile.Email,
		DisplayName:   profile.DisplayName,
		SecurityEpoch: 1,
		Status:        StatusActive,
		EmailVerified: profile.EmailVerified,
		ExternalIdentities: map[string]string{
			extKey: now.Format(time.RFC3339),
		},
		LastLoginAt: now,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := a.cfg.Store.CreateAccount(ctx, acct); err != nil {
		return nil, nil, err
	}
	link := &OAuthLinkRecord{
		AccountID:              acct.ID,
		TenantID:               acct.TenantID,
		Provider:               cfg.Name,
		Subject:                profile.Subject,
		Email:                  profile.Email,
		Username:               profile.Username,
		DisplayName:            profile.DisplayName,
		EncryptedTokenMetadata: encryptedMeta,
		LinkedAt:               now,
		LastAuthenticatedAt:    now,
	}
	if ls, ok := a.cfg.Store.(OAuthLinkStore); ok {
		_ = ls.SaveOAuthLink(ctx, link)
	}
	return acct, link, nil
}

// ListOAuthLinks returns all external OAuth2/OIDC identities linked to accountID.
func (a *Authenticator) ListOAuthLinks(ctx context.Context, accountID string) ([]*OAuthLinkRecord, error) {
	acctID := strings.TrimSpace(accountID)
	if ls, ok := a.cfg.Store.(OAuthLinkStore); ok {
		return ls.ListOAuthLinks(ctx, acctID)
	}
	acct, err := a.cfg.Store.GetAccountByID(ctx, acctID)
	if err != nil {
		return nil, err
	}
	out := make([]*OAuthLinkRecord, 0, len(acct.ExternalIdentities))
	for k := range acct.ExternalIdentities {
		prov, sub, _ := strings.Cut(k, "|")
		out = append(out, &OAuthLinkRecord{
			AccountID: acct.ID,
			TenantID:  acct.TenantID,
			Provider:  prov,
			Subject:   sub,
		})
	}
	return out, nil
}

// UnlinkOAuthIdentity detaches providerName from accountID after verifying that removing it will
// not leave the account with zero authentication factors.
func (a *Authenticator) UnlinkOAuthIdentity(ctx context.Context, accountID, providerName string) error {
	acctID := strings.TrimSpace(accountID)
	prov := normalizeProviderSlug(providerName)
	acct, err := a.cfg.Store.GetAccountByID(ctx, acctID)
	if err != nil {
		return err
	}
	if err := a.ensureCanRemoveFactor(ctx, acct, 0, -1); err != nil {
		return err
	}

	removedFromAcct := false
	for k := range acct.ExternalIdentities {
		if strings.HasPrefix(strings.ToLower(k), prov+"|") {
			delete(acct.ExternalIdentities, k)
			removedFromAcct = true
		}
	}
	if removedFromAcct {
		acct.UpdatedAt = a.now()
		if err := a.cfg.Store.UpdateAccount(ctx, acct); err != nil {
			return err
		}
	}
	if ls, ok := a.cfg.Store.(OAuthLinkStore); ok {
		if err := ls.DeleteOAuthLink(ctx, acctID, prov); err != nil && !removedFromAcct {
			return err
		}
		return nil
	}
	if !removedFromAcct {
		return ErrAccountNotFound
	}
	return nil
}

func (a *Authenticator) mountOAuthRoutes(mux *http.ServeMux, base string, opts HTTPAuthHandlerOptions) {
	mux.HandleFunc("GET "+base+"/oauth/providers", func(w http.ResponseWriter, r *http.Request) {
		writePasskeyJSON(w, http.StatusOK, map[string]any{
			"providers": a.OAuth2Providers(),
		})
	})

	mux.HandleFunc("GET "+base+"/oauth/{provider}/start", func(w http.ResponseWriter, r *http.Request) {
		linkAccountID := ""
		if r.URL.Query().Get("mode") == "link" {
			p, ok := PrincipalFromContext(r.Context())
			if !ok || p == nil {
				writePasskeyJSON(w, http.StatusUnauthorized, map[string]any{"error": ErrUnauthenticated.Error()})
				return
			}
			linkAccountID = p.AccountID
		}
		authReq, err := a.BeginOAuth2Flow(r.Context(), OAuth2BeginInput{
			Provider:      r.PathValue("provider"),
			TenantID:      r.URL.Query().Get("tenant_id"),
			ReturnURL:     r.URL.Query().Get("return_to"),
			LinkAccountID: linkAccountID,
		})
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, ErrOAuthProviderNotConfigured) {
				status = http.StatusNotFound
			}
			writePasskeyJSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		if r.URL.Query().Get("format") == "json" || strings.Contains(r.Header.Get("Accept"), "application/json") {
			writePasskeyJSON(w, http.StatusOK, authReq)
			return
		}
		http.Redirect(w, r, authReq.AuthorizationURL, http.StatusFound)
	})

	mux.HandleFunc("GET "+base+"/oauth/{provider}/callback", func(w http.ResponseWriter, r *http.Request) {
		res, err := a.CompleteOAuth2Flow(r.Context(), r.PathValue("provider"), r.URL.Query().Get("state"), r.URL.Query().Get("code"))
		if err != nil {
			status := http.StatusUnauthorized
			if errors.Is(err, ErrAccountAlreadyExists) {
				status = http.StatusConflict
			} else if errors.Is(err, ErrOAuthProviderNotConfigured) {
				status = http.StatusNotFound
			}
			writePasskeyJSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		if res.Mode == "login" && res.LoginResult != nil && res.LoginResult.Principal != nil && opts.SessionBridge != nil {
			if err := opts.SessionBridge.EstablishSession(w, r, res.LoginResult.Principal); err != nil {
				writePasskeyJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
		}
		if r.URL.Query().Get("format") == "json" || strings.Contains(r.Header.Get("Accept"), "application/json") {
			writePasskeyJSON(w, http.StatusOK, res)
			return
		}
		target := res.ReturnURL
		if target == "" {
			target = "/"
		}
		http.Redirect(w, r, target, http.StatusFound)
	})

	mux.HandleFunc("GET "+base+"/oauth/links", func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFromContext(r.Context())
		if !ok || p == nil {
			writePasskeyJSON(w, http.StatusUnauthorized, map[string]any{"error": ErrUnauthenticated.Error()})
			return
		}
		links, err := a.ListOAuthLinks(r.Context(), p.AccountID)
		if err != nil {
			writePasskeyJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writePasskeyJSON(w, http.StatusOK, map[string]any{"links": links})
	})

	mux.HandleFunc("DELETE "+base+"/oauth/links/{provider}", func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFromContext(r.Context())
		if !ok || p == nil {
			writePasskeyJSON(w, http.StatusUnauthorized, map[string]any{"error": ErrUnauthenticated.Error()})
			return
		}
		if err := a.UnlinkOAuthIdentity(r.Context(), p.AccountID, r.PathValue("provider")); err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, ErrCannotRemoveLastAuthFactor) {
				status = http.StatusConflict
			} else if errors.Is(err, ErrAccountNotFound) {
				status = http.StatusNotFound
			}
			writePasskeyJSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		writePasskeyJSON(w, http.StatusOK, map[string]any{"unlinked": true})
	})
}
