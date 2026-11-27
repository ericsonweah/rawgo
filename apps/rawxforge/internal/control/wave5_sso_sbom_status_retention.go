package control

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: Enterprise OIDC / OAuth 2.0 SSO & JIT Role Mapping (primitives/auth)
// ============================================================================

func ssoVaultPath(orgID, ssoConfigID string) string {
	return fmt.Sprintf("sso/%s/%s/client", orgID, ssoConfigID)
}

func normalizeSSOSlug(raw string) string {
	var sb strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			sb.WriteRune(r)
		} else if r == ' ' || r == '.' {
			sb.WriteByte('-')
		}
	}
	return strings.Trim(sb.String(), "-")
}

func (s *Service) getSSOAuthenticator() *auth.Authenticator {
	s.ssoOnce.Do(func() {
		a, _ := auth.NewAuthenticator(auth.Config{
			Store: auth.NewMemoryStore(),
		})
		s.ssoAuthr = a
		s.ssoPendingStates = make(map[string]pendingSSOStateMeta)
	})
	return s.ssoAuthr
}

type pendingSSOStateMeta struct {
	SSOConfigID string
	OrgID       string
	CallbackURL string
	ExpiresAt   time.Time
}

// UpsertOIDCSSOConfigInput configures an organization's OpenID Connect Identity Provider and JIT role mapping.
type UpsertOIDCSSOConfigInput struct {
	OrgID               string            `json:"org_id"`
	SSOConfigID         string            `json:"sso_config_id,omitempty"`
	Slug                string            `json:"slug"`
	DisplayName         string            `json:"display_name"`
	IssuerURL           string            `json:"issuer_url"`
	ClientID            string            `json:"client_id"`
	ClientSecret        string            `json:"client_secret,omitempty"`
	AllowedEmailDomains []string          `json:"allowed_email_domains,omitempty"`
	GroupRoleMap        map[string]string `json:"group_role_map,omitempty"`
	DefaultRole         string            `json:"default_role"`
	AllowEmailAutoLink  bool              `json:"allow_email_auto_link"`
	Enabled             bool              `json:"enabled"`
}

func parseGroupRoleMapText(raw string) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.FieldsFunc(raw, func(r rune) bool { return r == '\n' || r == ',' || r == ';' }) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var k, v string
		var ok bool
		if k, v, ok = strings.Cut(line, "="); !ok {
			k, v, ok = strings.Cut(line, ":")
		}
		if !ok {
			continue
		}
		nk := strings.TrimSpace(k)
		nv := strings.ToLower(strings.TrimSpace(v))
		if nk != "" && RoleRank(nv) > 0 {
			out[nk] = nv
		}
	}
	return out
}

// ConfigureOrgOIDCSSO creates or updates an Enterprise OIDC SSO configuration for an Organization,
// sealing ClientSecret exclusively in Vault.
func (s *Service) ConfigureOrgOIDCSSO(ctx context.Context, actor *domain.User, in UpsertOIDCSSOConfigInput) (domain.OIDCSSOConfigRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleAdmin, "sso.configure")
	if err != nil {
		return domain.OIDCSSOConfigRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.OIDCSSOConfigRecord{}, err
	}
	slug := normalizeSSOSlug(defaultStr(in.Slug, "oidc"))
	if slug == "" {
		return domain.OIDCSSOConfigRecord{}, fmt.Errorf("%w: SSO provider slug is required", ErrInvalidInput)
	}
	issuer := strings.TrimRight(strings.TrimSpace(in.IssuerURL), "/")
	uIss, err := url.Parse(issuer)
	if err != nil || (uIss.Scheme != "https" && uIss.Scheme != "http") || uIss.Host == "" {
		return domain.OIDCSSOConfigRecord{}, fmt.Errorf("%w: valid http(s) issuer_url required", ErrInvalidInput)
	}
	clientID := strings.TrimSpace(in.ClientID)
	if clientID == "" {
		return domain.OIDCSSOConfigRecord{}, fmt.Errorf("%w: client_id is required", ErrInvalidInput)
	}
	defRole := strings.ToLower(strings.TrimSpace(defaultStr(in.DefaultRole, domain.RoleViewer)))
	if RoleRank(defRole) == 0 {
		return domain.OIDCSSOConfigRecord{}, fmt.Errorf("%w: invalid default_role %q", ErrInvalidInput, defRole)
	}

	var cleanDomains []string
	for _, rawD := range in.AllowedEmailDomains {
		for _, part := range strings.FieldsFunc(rawD, func(r rune) bool { return r == ',' || r == ' ' || r == ';' || r == '\n' }) {
			d := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(part)), "@")
			if d != "" && !slices.Contains(cleanDomains, d) {
				cleanDomains = append(cleanDomains, d)
			}
		}
	}
	cleanGroups := make(map[string]string)
	for g, r := range in.GroupRoleMap {
		ng := strings.TrimSpace(g)
		nr := strings.ToLower(strings.TrimSpace(r))
		if ng != "" && RoleRank(nr) > 0 {
			cleanGroups[ng] = nr
		}
	}

	now := time.Now().UTC()
	cfgID := strings.TrimSpace(in.SSOConfigID)
	createdAt := now
	hasSecret := false

	// Reuse existing config if matching ID or (OrgID + Slug)
	for _, existing := range s.ListOrgOIDCSSOConfigs(ctx, org.OrgID) {
		if (cfgID != "" && existing.SSOConfigID == cfgID) || (cfgID == "" && existing.Slug == slug) {
			cfgID = existing.SSOConfigID
			createdAt = existing.CreatedAt
			hasSecret = existing.HasClientSecret
			break
		}
	}
	if cfgID == "" {
		cfgID = genID("sso")
	}

	if secret := strings.TrimSpace(in.ClientSecret); secret != "" {
		if vErr := s.Vault.PutTenantSecret(org.OrgID, org.OrgID, ssoVaultPath(org.OrgID, cfgID), map[string]string{
			"client_secret": secret,
		}); vErr != nil {
			return domain.OIDCSSOConfigRecord{}, vErr
		}
		s.registerRedactionValue(org.OrgID, secret)
		hasSecret = true
	}

	rec := domain.OIDCSSOConfigRecord{
		SSOConfigID:         cfgID,
		OrgID:               org.OrgID,
		OrgSlug:             org.Slug,
		Slug:                slug,
		DisplayName:         defaultStr(strings.TrimSpace(in.DisplayName), strings.ToUpper(slug[:1])+slug[1:]+" Enterprise SSO"),
		IssuerURL:           issuer,
		ClientID:            clientID,
		HasClientSecret:     hasSecret,
		AllowedEmailDomains: cleanDomains,
		GroupRoleMap:        cleanGroups,
		DefaultRole:         defRole,
		AllowEmailAutoLink:  in.AllowEmailAutoLink,
		Enabled:             in.Enabled,
		UpdatedBy:           actor.Email,
		CreatedAt:           createdAt,
		UpdatedAt:           now,
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableSSOConfigs, rec.SSOConfigID, map[string]string{
		"org_id":      rec.OrgID,
		"org_slug":    rec.OrgSlug,
		"slug":        rec.Slug,
		"record_json": string(raw),
	}); err != nil {
		return domain.OIDCSSOConfigRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "sso_config", rec.SSOConfigID, "sso.configure", "allow",
		fmt.Sprintf("configured OIDC SSO %q (%s) enabled=%v default_role=%s", rec.DisplayName, rec.IssuerURL, rec.Enabled, rec.DefaultRole))
	return rec, nil
}

// ListOrgOIDCSSOConfigs returns all OIDC SSO configurations for orgID.
func (s *Service) ListOrgOIDCSSOConfigs(ctx context.Context, orgID string) []domain.OIDCSSOConfigRecord {
	items := queryByOrg[domain.OIDCSSOConfigRecord](ctx, s.Core.DB, domain.TableSSOConfigs, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	return items
}

// DeleteOrgOIDCSSOConfig removes an OIDC SSO configuration and its Vault client secret.
func (s *Service) DeleteOrgOIDCSSOConfig(ctx context.Context, actor *domain.User, orgID, ssoConfigID string) error {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "sso.delete")
	if err != nil {
		return err
	}
	rec, err := getScopedByID[domain.OIDCSSOConfigRecord](ctx, s.Core.DB, domain.TableSSOConfigs, strings.TrimSpace(ssoConfigID), org.OrgID)
	if err != nil {
		return ErrNotFound
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return tx.Delete(domain.TableSSOConfigs, rec.SSOConfigID)
	}); err != nil {
		return err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "sso_config", rec.SSOConfigID, "sso.delete", "allow",
		fmt.Sprintf("deleted OIDC SSO provider %q", rec.DisplayName))
	return nil
}

// PublicSSOProviderSummary exposes non-sensitive SSO login button metadata for /login.
type PublicSSOProviderSummary struct {
	OrgSlug     string `json:"org_slug"`
	Provider    string `json:"provider"`
	DisplayName string `json:"display_name"`
}

// ListAllPublicEnabledSSOProviders returns active SSO login providers across organizations for the sign-in screen.
func (s *Service) ListAllPublicEnabledSSOProviders(ctx context.Context) []PublicSSOProviderSummary {
	var out []PublicSSOProviderSummary
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		rows, err := txAll(tx, domain.TableSSOConfigs)
		if err != nil {
			return err
		}
		for _, r := range rows {
			var cfg domain.OIDCSSOConfigRecord
			if json.Unmarshal([]byte(r.String("record_json")), &cfg) == nil && cfg.Enabled {
				out = append(out, PublicSSOProviderSummary{
					OrgSlug:     cfg.OrgSlug,
					Provider:    cfg.Slug,
					DisplayName: cfg.DisplayName,
				})
			}
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].OrgSlug != out[j].OrgSlug {
			return out[i].OrgSlug < out[j].OrgSlug
		}
		return out[i].Provider < out[j].Provider
	})
	return out
}

func (s *Service) resolveEnabledSSOConfig(ctx context.Context, orgSlugOrID, providerSlug string) (domain.OIDCSSOConfigRecord, error) {
	needleOrg := strings.ToLower(strings.TrimSpace(orgSlugOrID))
	needleProv := normalizeSSOSlug(providerSlug)
	var matched *domain.OIDCSSOConfigRecord
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		rows, err := txAll(tx, domain.TableSSOConfigs)
		if err != nil {
			return err
		}
		for _, r := range rows {
			var cfg domain.OIDCSSOConfigRecord
			if json.Unmarshal([]byte(r.String("record_json")), &cfg) != nil || !cfg.Enabled {
				continue
			}
			if needleOrg != "" && strings.ToLower(cfg.OrgSlug) != needleOrg && strings.ToLower(cfg.OrgID) != needleOrg {
				continue
			}
			if needleProv != "" && cfg.Slug != needleProv {
				continue
			}
			c := cfg
			matched = &c
			return nil
		}
		return nil
	})
	if matched == nil {
		return domain.OIDCSSOConfigRecord{}, ErrNotFound
	}
	return *matched, nil
}

// BeginOrgOIDCSSOLogin discovers the organization's OIDC IdP and returns a PKCE S256 authorization redirect URL.
func (s *Service) BeginOrgOIDCSSOLogin(ctx context.Context, orgSlugOrID, providerSlug, callbackURL, returnURL string) (*auth.OIDCAuthRequest, domain.OIDCSSOConfigRecord, error) {
	cfg, err := s.resolveEnabledSSOConfig(ctx, orgSlugOrID, providerSlug)
	if err != nil {
		return nil, domain.OIDCSSOConfigRecord{}, fmt.Errorf("%w: no enabled Enterprise OIDC SSO provider found for %q", ErrNotFound, orgSlugOrID)
	}
	clientSecret := ""
	if sec, sErr := s.Vault.GetTenantSecret(cfg.OrgID, cfg.OrgID, ssoVaultPath(cfg.OrgID, cfg.SSOConfigID)); sErr == nil {
		clientSecret = sec["client_secret"]
	}
	authr := s.getSSOAuthenticator()
	authReq, _, err := authr.BeginDiscoveredOIDCFlow(ctx, auth.DiscoveredOIDCFlowConfig{
		ProviderName:               "sso:" + cfg.SSOConfigID,
		IssuerURL:                  cfg.IssuerURL,
		ClientID:                   cfg.ClientID,
		ClientSecret:               clientSecret,
		RedirectURL:                callbackURL,
		AllowVerifiedEmailAutoLink: cfg.AllowEmailAutoLink,
	}, cfg.OrgID, defaultStr(returnURL, "/overview"))
	if err != nil {
		return nil, domain.OIDCSSOConfigRecord{}, err
	}

	s.ssoStateMu.Lock()
	now := time.Now().UTC()
	for k, v := range s.ssoPendingStates {
		if now.After(v.ExpiresAt) {
			delete(s.ssoPendingStates, k)
		}
	}
	s.ssoPendingStates[authReq.State] = pendingSSOStateMeta{
		SSOConfigID: cfg.SSOConfigID,
		OrgID:       cfg.OrgID,
		CallbackURL: callbackURL,
		ExpiresAt:   now.Add(10 * time.Minute),
	}
	s.ssoStateMu.Unlock()

	return authReq, cfg, nil
}

// CompleteOrgOIDCSSOCallback verifies the PKCE S256 code + JWKS ID token signature, enforces allowed email domains,
// JIT-provisions or links the User + Organization Membership with mapped RBAC role, and mints a JWT.
func (s *Service) CompleteOrgOIDCSSOCallback(ctx context.Context, stateParam, codeParam string) (*domain.User, domain.Membership, string, string, error) {
	cleanState := strings.TrimSpace(stateParam)
	s.ssoStateMu.Lock()
	meta, ok := s.ssoPendingStates[cleanState]
	delete(s.ssoPendingStates, cleanState)
	s.ssoStateMu.Unlock()
	if !ok || time.Now().UTC().After(meta.ExpiresAt) {
		return nil, domain.Membership{}, "", "", fmt.Errorf("%w: invalid or expired SSO state token", ErrUnauthenticated)
	}

	cfg, err := getScopedByID[domain.OIDCSSOConfigRecord](ctx, s.Core.DB, domain.TableSSOConfigs, meta.SSOConfigID, meta.OrgID)
	if err != nil || !cfg.Enabled {
		return nil, domain.Membership{}, "", "", ErrUnauthenticated
	}
	clientSecret := ""
	if sec, sErr := s.Vault.GetTenantSecret(cfg.OrgID, cfg.OrgID, ssoVaultPath(cfg.OrgID, cfg.SSOConfigID)); sErr == nil {
		clientSecret = sec["client_secret"]
	}

	authr := s.getSSOAuthenticator()
	cbRes, err := authr.CompleteDiscoveredOIDCFlow(ctx, auth.DiscoveredOIDCFlowConfig{
		ProviderName:               "sso:" + cfg.SSOConfigID,
		IssuerURL:                  cfg.IssuerURL,
		ClientID:                   cfg.ClientID,
		ClientSecret:               clientSecret,
		RedirectURL:                meta.CallbackURL,
		AllowVerifiedEmailAutoLink: cfg.AllowEmailAutoLink,
	}, cleanState, codeParam)
	if err != nil {
		s.RecordAudit(ctx, cfg.OrgID, "anonymous", "", "sso_config", cfg.SSOConfigID, "sso.oidc_login", "deny",
			fmt.Sprintf("OIDC callback failed: %v", err))
		return nil, domain.Membership{}, "", "", fmt.Errorf("%w: %v", ErrUnauthenticated, err)
	}

	decision, err := auth.EvaluateOIDCJITRoleMapping(cbRes.Claims, auth.OIDCJITRolePolicy{
		RequireVerifiedEmail: true,
		AllowedEmailDomains:  cfg.AllowedEmailDomains,
		GroupRoleMap:         cfg.GroupRoleMap,
		RolePrecedence:       []string{domain.RoleOwner, domain.RoleAdmin, domain.RoleOperator, domain.RoleBilling, domain.RoleViewer},
		DefaultRole:          cfg.DefaultRole,
	})
	if err != nil {
		s.RecordAudit(ctx, cfg.OrgID, "anonymous", cbRes.Claims.Email, "sso_config", cfg.SSOConfigID, "sso.oidc_login", "deny",
			fmt.Sprintf("OIDC JIT policy rejected %q: %v", cbRes.Claims.Email, err))
		return nil, domain.Membership{}, "", "", fmt.Errorf("%w: %v", ErrCrossTenantDenied, err)
	}

	normEmail := strings.ToLower(strings.TrimSpace(cbRes.Claims.Email))
	user, uErr := s.getUserByEmail(ctx, normEmail)
	if uErr != nil || user == nil {
		// Provision a new federated User with a cryptographically random 32-byte Argon2id password hash
		var rnd [32]byte
		_, _ = rand.Read(rnd[:])
		pwHash, hErr := s.Core.Passwords.Hash(hex.EncodeToString(rnd[:]))
		if hErr != nil {
			return nil, domain.Membership{}, "", "", hErr
		}
		now := time.Now().UTC()
		user = &domain.User{
			UserID:          genID("usr"),
			Email:           normEmail,
			DisplayName:     defaultStr(strings.TrimSpace(cbRes.Claims.Name), normEmail),
			PasswordHash:    pwHash,
			IsPlatformAdmin: false,
			SecurityEpoch:   1,
			CreatedAt:       now,
		}
		uRaw, _ := json.Marshal(user)
		if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			_, ierr := txInsertMap(tx, domain.TableUsers, user.UserID, map[string]string{
				"email":         user.Email,
				"password_hash": user.PasswordHash,
				"record_json":   string(uRaw),
			})
			return ierr
		}); err != nil {
			return nil, domain.Membership{}, "", "", err
		}
	} else if !cfg.AllowEmailAutoLink {
		// Existing local user: permit only if already a member of this org OR AllowEmailAutoLink is true
		if _, mErr := s.getMembership(ctx, cfg.OrgID, user.UserID); mErr != nil {
			return nil, domain.Membership{}, "", "", fmt.Errorf("%w: account %q already exists and auto-link is disabled", ErrCrossTenantDenied, normEmail)
		}
	}

	// Upsert JIT RBAC Membership in cfg.OrgID (never downgrading an existing Owner unless mapped to Owner)
	memID := genID("mem")
	memCreated := time.Now().UTC()
	assignedRole := decision.AssignedRole
	if existingMem, mErr := s.getMembership(ctx, cfg.OrgID, user.UserID); mErr == nil && existingMem.MembershipID != "" {
		memID = existingMem.MembershipID
		memCreated = existingMem.CreatedAt
		if existingMem.Role == domain.RoleOwner {
			assignedRole = domain.RoleOwner
		}
	}
	mem := domain.Membership{
		MembershipID: memID,
		OrgID:        cfg.OrgID,
		UserID:       user.UserID,
		UserEmail:    user.Email,
		Role:         assignedRole,
		CreatedAt:    memCreated,
	}
	memRaw, _ := json.Marshal(mem)
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableMemberships, mem.MembershipID, map[string]string{
			"org_id":      cfg.OrgID,
			"user_id":     user.UserID,
			"role":        mem.Role,
			"record_json": string(memRaw),
		})
	}); err != nil {
		return nil, domain.Membership{}, "", "", err
	}

	jwtTok, err := s.issueUserJWT(user)
	if err != nil {
		return nil, domain.Membership{}, "", "", err
	}
	s.RecordAudit(ctx, cfg.OrgID, user.UserID, user.Email, "sso_config", cfg.SSOConfigID, "sso.oidc_login", "allow",
		fmt.Sprintf("authenticated via Enterprise OIDC (%s) role=%s matched_group=%q", cfg.DisplayName, mem.Role, decision.MatchedGroup))

	retURL := cbRes.ReturnURL
	if retURL == "" {
		retURL = "/overview?org_id=" + cfg.OrgID
	}
	return user, mem, jwtTok, retURL, nil
}

// ============================================================================
// Pillar 2: Release SBOM & Signed SLSA v1.0 Provenance Gate (primitives/sbom)
// ============================================================================

// ConfigureEnvSupplyChainPolicy toggles HostAgent supply-chain SBOM + SLSA DSSE enforcement on an Environment.
func (s *Service) ConfigureEnvSupplyChainPolicy(ctx context.Context, actor *domain.User, orgID, envID string, requireSignedSBOM, requireZeroThirdParty bool) (domain.Environment, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "env.supply_chain_policy")
	if err != nil {
		return domain.Environment{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.Environment{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(envID), org.OrgID)
	if err != nil {
		return domain.Environment{}, ErrNotFound
	}
	env.RequireSignedSBOM = requireSignedSBOM
	env.RequireZeroThirdPartySBOM = requireZeroThirdParty
	env.UpdatedAt = time.Now().UTC()
	s.persistEnvironmentRecord(ctx, env)
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "env.supply_chain_policy", "allow",
		fmt.Sprintf("updated supply-chain gate require_signed_sbom=%v require_zero_third_party=%v", requireSignedSBOM, requireZeroThirdParty))
	return env, nil
}

func sha256HexBytesControl(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (s *Service) generateAndPersistReleaseAttestation(
	ctx context.Context,
	orgID, envID, releaseID, artifactID, manifestDigest, sourceDir, serviceName, versionStr, sourceCommit, invocationID string,
) (domain.ReleaseAttestationRecord, *sbom.DSSEEnvelope, *sbom.Inventory, error) {
	manifestHex := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(manifestDigest)), "sha256:")
	digests := map[string]string{
		"oci-manifest": manifestHex,
	}
	curPub, curPriv := s.currentBuilderKeypair()
	keyID := "rawxforge-ed25519"
	if len(curPub) >= 8 {
		keyID = hex.EncodeToString(curPub[:8])
	}
	bundle, err := sbom.BuildReleaseAttestationBundle(
		sourceDir,
		serviceName,
		versionStr,
		"github.com/ericsonweah/rawgo/",
		digests,
		"https://rawgo.dev/rawxforge/build/v1",
		"rawxforge-control-plane",
		invocationID,
		sourceCommit,
		keyID,
		curPriv,
	)
	if err != nil {
		return domain.ReleaseAttestationRecord{}, nil, nil, err
	}
	invRaw, _ := json.Marshal(bundle.Inventory)
	rec := domain.ReleaseAttestationRecord{
		ReleaseID:        releaseID,
		ArtifactID:       artifactID,
		OrgID:            orgID,
		EnvID:            envID,
		ManifestDigest:   manifestDigest,
		BuilderID:        "rawxforge-control-plane",
		InvocationID:     invocationID,
		SourceCommit:     sourceCommit,
		BuilderPubKeyHex: hex.EncodeToString(curPub),
		ComponentCount:   len(bundle.Inventory.Components),
		ZeroThirdPartyOK: bundle.ZeroThirdPartyOK,
		VerifiedOnHost:   false,
		CycloneDXSHA256:  sha256HexBytesControl(bundle.CycloneDXJSON),
		SPDXSHA256:       sha256HexBytesControl(bundle.SPDXJSON),
		InventoryJSON:    string(invRaw),
		CycloneDXJSON:    string(bundle.CycloneDXJSON),
		SPDXJSON:         string(bundle.SPDXJSON),
		DSSEEnvelopeJSON: string(bundle.DSSEEnvelopeJSON),
		CreatedAt:        time.Now().UTC(),
	}
	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableReleaseAttestations, rec.ReleaseID, map[string]string{
		"org_id":      rec.OrgID,
		"env_id":      rec.EnvID,
		"artifact_id": rec.ArtifactID,
		"record_json": string(raw),
	})
	envCopy := bundle.DSSEEnvelope
	invCopy := bundle.Inventory
	return rec, &envCopy, &invCopy, nil
}

func (s *Service) markReleaseAttestationHostVerified(ctx context.Context, orgID, releaseID string) {
	rec, err := getScopedByID[domain.ReleaseAttestationRecord](ctx, s.Core.DB, domain.TableReleaseAttestations, releaseID, orgID)
	if err != nil {
		return
	}
	rec.VerifiedOnHost = true
	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableReleaseAttestations, rec.ReleaseID, map[string]string{
		"org_id":      rec.OrgID,
		"env_id":      rec.EnvID,
		"artifact_id": rec.ArtifactID,
		"record_json": string(raw),
	})
}

// ListOrgReleaseAttestations lists all release SBOM + SLSA provenance records for orgID.
func (s *Service) ListOrgReleaseAttestations(ctx context.Context, orgID string) []domain.ReleaseAttestationRecord {
	items := queryByOrg[domain.ReleaseAttestationRecord](ctx, s.Core.DB, domain.TableReleaseAttestations, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	return items
}

// GetArtifact fetches an immutable OCI Artifact record scoped to orgID.
func (s *Service) GetArtifact(ctx context.Context, orgID, artifactID string) (domain.Artifact, error) {
	return getScopedByID[domain.Artifact](ctx, s.Core.DB, domain.TableArtifacts, strings.TrimSpace(artifactID), orgID)
}

// GetReleaseAttestation fetches and re-verifies the SBOM + SLSA v1.0 DSSE attestation for releaseID.
func (s *Service) GetReleaseAttestation(ctx context.Context, actor *domain.User, orgID, releaseID string) (domain.ReleaseAttestationRecord, sbom.AdmissionVerdict, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleViewer, "release.sbom_read")
	if err != nil {
		return domain.ReleaseAttestationRecord{}, sbom.AdmissionVerdict{}, err
	}
	rec, err := getScopedByID[domain.ReleaseAttestationRecord](ctx, s.Core.DB, domain.TableReleaseAttestations, strings.TrimSpace(releaseID), org.OrgID)
	if err != nil {
		return domain.ReleaseAttestationRecord{}, sbom.AdmissionVerdict{}, ErrNotFound
	}
	var dsseEnv sbom.DSSEEnvelope
	var inv sbom.Inventory
	_ = json.Unmarshal([]byte(rec.DSSEEnvelopeJSON), &dsseEnv)
	_ = json.Unmarshal([]byte(rec.InventoryJSON), &inv)
	manifestHex := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(rec.ManifestDigest)), "sha256:")
	var (
		verdict sbom.AdmissionVerdict
		vErr    error
	)
	for _, pub := range s.TrustedBuilderPublicKeys() {
		verdict, vErr = sbom.VerifyReleaseAdmission(sbom.AdmissionPolicy{
			TrustedPublicKey:          pub,
			AllowedBuilders:           []string{"rawxforge-control-plane"},
			RequireZeroThirdPartyDeps: false,
		}, dsseEnv, inv, map[string]string{"oci-manifest": manifestHex})
		if vErr == nil && verdict.Admitted {
			return rec, verdict, nil
		}
	}
	if vErr == nil {
		vErr = fmt.Errorf("%w: release attestation rejected under active builder trust-root set", ErrInvalidInput)
	}
	return rec, sbom.AdmissionVerdict{}, vErr
}

// ============================================================================
// Pillar 3: Edge Maintenance Curtain & Public Status Pages (/status/:org_slug)
// ============================================================================

// SetMaintenanceModeInput configures per-environment HTTP 503 maintenance mode with operator CIDR bypass.
type SetMaintenanceModeInput struct {
	OrgID         string   `json:"org_id"`
	EnvID         string   `json:"env_id"`
	Enabled       bool     `json:"enabled"`
	Title         string   `json:"title,omitempty"`
	Message       string   `json:"message,omitempty"`
	RetryAfterSec int      `json:"retry_after_sec,omitempty"`
	BypassCIDRs   []string `json:"bypass_cidrs,omitempty"`
	StatusURL     string   `json:"status_url,omitempty"`
}

// SetEnvironmentMaintenanceMode toggles live EdgeShield maintenance mode across all hosts serving EnvID
// while preserving any existing WAF / rate-limiting rules on that environment.
func (s *Service) SetEnvironmentMaintenanceMode(ctx context.Context, actor *domain.User, in SetMaintenanceModeInput) (domain.EdgeShieldPolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "maintenance.configure")
	if err != nil {
		return domain.EdgeShieldPolicyRecord{}, err
	}
	prev, _ := getScopedByID[domain.EdgeShieldPolicyRecord](ctx, s.Core.DB, domain.TableEdgePolicies, strings.TrimSpace(in.EnvID), org.OrgID)
	retrySec := in.RetryAfterSec
	if retrySec <= 0 {
		if prev.MaintenanceRetryAfterSec > 0 {
			retrySec = prev.MaintenanceRetryAfterSec
		} else {
			retrySec = 60
		}
	}
	rec, err := s.ConfigureEnvironmentEdgeShield(ctx, actor, ConfigureEdgeShieldInput{
		OrgID:                    org.OrgID,
		EnvID:                    in.EnvID,
		Enabled:                  prev.Enabled,
		RequestsPerSec:           prev.RequestsPerSec,
		Burst:                    prev.Burst,
		AllowedCIDRs:             prev.AllowedCIDRs,
		DeniedCIDRs:              prev.DeniedCIDRs,
		MaxBodyBytes:             prev.MaxBodyBytes,
		BlockSQLiXSS:             prev.BlockSQLiXSS,
		MaintenanceMode:          in.Enabled,
		MaintenanceTitle:         defaultStr(strings.TrimSpace(in.Title), prev.MaintenanceTitle),
		MaintenanceMessage:       defaultStr(strings.TrimSpace(in.Message), prev.MaintenanceMessage),
		MaintenanceRetryAfterSec: retrySec,
		MaintenanceBypassCIDRs:   in.BypassCIDRs,
		MaintenanceStatusURL:     strings.TrimSpace(in.StatusURL),
	})
	if err != nil {
		return domain.EdgeShieldPolicyRecord{}, err
	}
	action := "maintenance.disable"
	if in.Enabled {
		action = "maintenance.enable"
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", rec.EnvID, action, "allow",
		fmt.Sprintf("maintenance_mode=%v retry_after=%ds bypass_cidrs=%v", rec.MaintenanceMode, rec.MaintenanceRetryAfterSec, rec.MaintenanceBypassCIDRs))
	return rec, nil
}

// UpsertStatusPageConfigInput configures the organization's optional public /status/:org_slug status page.
type UpsertStatusPageConfigInput struct {
	OrgID              string `json:"org_id"`
	Enabled            bool   `json:"enabled"`
	Title              string `json:"title"`
	Subtitle           string `json:"subtitle,omitempty"`
	SupportURL         string `json:"support_url,omitempty"`
	ShowProbeLatency   bool   `json:"show_probe_latency"`
	CustomAnnouncement string `json:"custom_announcement,omitempty"`
	IncidentState      string `json:"incident_state,omitempty"`
}

// ConfigureOrgStatusPage saves public status page preferences for an Organization.
func (s *Service) ConfigureOrgStatusPage(ctx context.Context, actor *domain.User, in UpsertStatusPageConfigInput) (domain.StatusPageConfigRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleAdmin, "status_page.configure")
	if err != nil {
		return domain.StatusPageConfigRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.StatusPageConfigRecord{}, err
	}
	inc := strings.ToLower(strings.TrimSpace(in.IncidentState))
	switch inc {
	case "", "operational", "degraded", "maintenance", "outage":
	default:
		return domain.StatusPageConfigRecord{}, fmt.Errorf("%w: invalid incident_state %q", ErrInvalidInput, in.IncidentState)
	}
	rec := domain.StatusPageConfigRecord{
		OrgID:              org.OrgID,
		OrgSlug:            org.Slug,
		Enabled:            in.Enabled,
		Title:              defaultStr(strings.TrimSpace(in.Title), org.Name+" System Status"),
		Subtitle:           strings.TrimSpace(in.Subtitle),
		SupportURL:         strings.TrimSpace(in.SupportURL),
		ShowProbeLatency:   in.ShowProbeLatency,
		CustomAnnouncement: strings.TrimSpace(in.CustomAnnouncement),
		IncidentState:      inc,
		UpdatedBy:          actor.Email,
		UpdatedAt:          time.Now().UTC(),
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableStatusPages, rec.OrgID, map[string]string{
		"org_id":      rec.OrgID,
		"org_slug":    rec.OrgSlug,
		"record_json": string(raw),
	}); err != nil {
		return domain.StatusPageConfigRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "status_page", org.OrgID, "status_page.configure", "allow",
		fmt.Sprintf("configured public status page /status/%s enabled=%v state=%s", org.Slug, rec.Enabled, defaultStr(rec.IncidentState, "auto")))
	return rec, nil
}

// GetOrgStatusPageConfig returns the organization's status page settings (or sensible defaults when unconfigured).
func (s *Service) GetOrgStatusPageConfig(ctx context.Context, orgID string) domain.StatusPageConfigRecord {
	if rec, err := getScopedByID[domain.StatusPageConfigRecord](ctx, s.Core.DB, domain.TableStatusPages, orgID, orgID); err == nil {
		return rec
	}
	orgName := "Organization"
	orgSlug := orgID
	if org, err := s.getOrgRaw(ctx, orgID); err == nil {
		orgName = org.Name
		orgSlug = org.Slug
	}
	return domain.StatusPageConfigRecord{
		OrgID:            orgID,
		OrgSlug:          orgSlug,
		Enabled:          false,
		Title:            orgName + " System Status",
		ShowProbeLatency: true,
	}
}

// PublicEnvironmentStatus represents sanitized public status for a single Environment.
type PublicEnvironmentStatus struct {
	Name               string `json:"name"`
	Kind               string `json:"kind"`
	State              string `json:"state"` // "operational", "maintenance", "degraded"
	MaintenanceMode    bool   `json:"maintenance_mode"`
	MaintenanceMessage string `json:"maintenance_message,omitempty"`
}

// PublicProbeStatus represents sanitized synthetic probe health on a public status page.
type PublicProbeStatus struct {
	Name            string     `json:"name"`
	Kind            string     `json:"kind"`
	Healthy         bool       `json:"healthy"`
	LatencyMS       float64    `json:"latency_ms,omitempty"`
	TLSExpiringSoon bool       `json:"tls_expiring_soon,omitempty"`
	LastCheckedAt   *time.Time `json:"last_checked_at,omitempty"`
}

// PublicStatusTimelineEvent represents a public-safe release or maintenance event.
type PublicStatusTimelineEvent struct {
	Summary   string    `json:"summary"`
	Category  string    `json:"category"`
	Timestamp time.Time `json:"timestamp"`
}

// PublicStatusSummary is the complete zero-secret payload backing GET /status/:org_slug and /status/:org_slug/summary.json.
type PublicStatusSummary struct {
	OrgSlug            string                      `json:"org_slug"`
	Title              string                      `json:"title"`
	Subtitle           string                      `json:"subtitle,omitempty"`
	SupportURL         string                      `json:"support_url,omitempty"`
	OverallState       string                      `json:"overall_state"` // "operational", "maintenance", "degraded", "outage"
	OverallLabel       string                      `json:"overall_label"`
	CustomAnnouncement string                      `json:"custom_announcement,omitempty"`
	ShowProbeLatency   bool                        `json:"show_probe_latency"`
	Environments       []PublicEnvironmentStatus   `json:"environments"`
	Probes             []PublicProbeStatus         `json:"probes"`
	Timeline           []PublicStatusTimelineEvent `json:"timeline"`
	GeneratedAt        time.Time                   `json:"generated_at"`
}

// BuildPublicStatusSummary computes the live public status summary for orgSlug when enabled (returning ErrNotFound if disabled).
func (s *Service) BuildPublicStatusSummary(ctx context.Context, orgSlug string) (PublicStatusSummary, error) {
	needle := strings.ToLower(strings.TrimSpace(orgSlug))
	var cfg *domain.StatusPageConfigRecord
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		rows, err := txAll(tx, domain.TableStatusPages)
		if err != nil {
			return err
		}
		for _, r := range rows {
			var c domain.StatusPageConfigRecord
			if json.Unmarshal([]byte(r.String("record_json")), &c) == nil && strings.ToLower(c.OrgSlug) == needle && c.Enabled {
				cp := c
				cfg = &cp
				return nil
			}
		}
		return nil
	})
	if cfg == nil {
		return PublicStatusSummary{}, ErrNotFound
	}

	shieldByEnv := make(map[string]domain.EdgeShieldPolicyRecord)
	for _, sp := range s.ListOrgEdgeShieldPolicies(ctx, cfg.OrgID) {
		shieldByEnv[sp.EnvID] = sp
	}

	envs := queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, cfg.OrgID)
	sort.Slice(envs, func(i, j int) bool { return envs[i].Name < envs[j].Name })

	anyMaint := false
	anyDegraded := false
	pubEnvs := make([]PublicEnvironmentStatus, 0, len(envs))
	for _, e := range envs {
		if e.PullRequestNumber > 0 {
			continue // Omit ephemeral PR preview environments from public status page
		}
		sh := shieldByEnv[e.EnvID]
		st := "operational"
		if sh.MaintenanceMode {
			st = "maintenance"
			anyMaint = true
		} else if e.ObservedState == "degraded" || e.ObservedState == "drifted" {
			st = "degraded"
			anyDegraded = true
		}
		pubEnvs = append(pubEnvs, PublicEnvironmentStatus{
			Name:               e.Name,
			Kind:               e.Kind,
			State:              st,
			MaintenanceMode:    sh.MaintenanceMode,
			MaintenanceMessage: sh.MaintenanceMessage,
		})
	}

	probes := s.ListOrgUptimeProbes(ctx, cfg.OrgID)
	var pubProbes []PublicProbeStatus
	for _, p := range probes {
		if !p.Enabled {
			continue
		}
		inMaint := (p.EnvID != "" && shieldByEnv[p.EnvID].MaintenanceMode) || (anyMaint && p.LastStatusCode == 503)
		healthy := p.LastHealthy || p.LastCheckedAt == nil
		if !healthy && !inMaint {
			anyDegraded = true
		}
		lat := 0.0
		if cfg.ShowProbeLatency {
			lat = p.LastLatencyMS
		}
		pubProbes = append(pubProbes, PublicProbeStatus{
			Name:            p.Name,
			Kind:            strings.ToUpper(p.Kind),
			Healthy:         healthy || inMaint,
			LatencyMS:       lat,
			TLSExpiringSoon: p.TLSExpiringSoon,
			LastCheckedAt:   p.LastCheckedAt,
		})
	}

	overall := cfg.IncidentState
	if overall == "" {
		switch {
		case anyDegraded:
			overall = "degraded"
		case anyMaint:
			overall = "maintenance"
		default:
			overall = "operational"
		}
	}
	label := "All Systems Operational"
	switch overall {
	case "maintenance":
		label = "Scheduled Maintenance in Progress"
	case "degraded":
		label = "Degraded Service Performance"
	case "outage":
		label = "Major Service Disruption"
	}

	var timeline []PublicStatusTimelineEvent
	for _, ev := range queryByOrg[domain.AuditEventRecord](ctx, s.Core.DB, domain.TableAuditEvents, cfg.OrgID) {
		switch ev.Action {
		case "maintenance.enable":
			timeline = append(timeline, PublicStatusTimelineEvent{
				Summary:   "Scheduled maintenance window started",
				Category:  "maintenance",
				Timestamp: ev.CreatedAt,
			})
		case "maintenance.disable":
			timeline = append(timeline, PublicStatusTimelineEvent{
				Summary:   "Scheduled maintenance window completed",
				Category:  "operational",
				Timestamp: ev.CreatedAt,
			})
		case "release.deploy", "release.rollback":
			if ev.Outcome == "allow" {
				timeline = append(timeline, PublicStatusTimelineEvent{
					Summary:   "Verified production release cutover completed",
					Category:  "release",
					Timestamp: ev.CreatedAt,
				})
			}
		}
	}
	sort.Slice(timeline, func(i, j int) bool { return timeline[i].Timestamp.After(timeline[j].Timestamp) })
	if len(timeline) > 10 {
		timeline = timeline[:10]
	}

	return PublicStatusSummary{
		OrgSlug:            cfg.OrgSlug,
		Title:              cfg.Title,
		Subtitle:           cfg.Subtitle,
		SupportURL:         cfg.SupportURL,
		OverallState:       overall,
		OverallLabel:       label,
		CustomAnnouncement: cfg.CustomAnnouncement,
		ShowProbeLatency:   cfg.ShowProbeLatency,
		Environments:       pubEnvs,
		Probes:             pubProbes,
		Timeline:           timeline,
		GeneratedAt:        time.Now().UTC(),
	}, nil
}

// ============================================================================
// Pillar 4: Automated Backup Retention, S3 Pruning & Scheduler (primitives/scheduler)
// ============================================================================

// ConfigureBackupRetentionPolicyInput configures automated snapshot schedules and local + S3 retention pruning.
type ConfigureBackupRetentionPolicyInput struct {
	OrgID                   string `json:"org_id"`
	Enabled                 bool   `json:"enabled"`
	KeepLastN               int    `json:"keep_last_n"`
	MaxAgeDays              int    `json:"max_age_days"`
	MinHealthyKeep          int    `json:"min_healthy_keep"`
	PruneS3Replicas         bool   `json:"prune_s3_replicas"`
	AutoBackupIntervalHours int    `json:"auto_backup_interval_hours"`
	AutoRenewTLS            bool   `json:"auto_renew_tls"`
	AutoProbeSweep          bool   `json:"auto_probe_sweep"`
}

// ConfigureBackupRetentionPolicy validates and stores an organization's backup lifecycle & recurring sweep policy.
func (s *Service) ConfigureBackupRetentionPolicy(ctx context.Context, actor *domain.User, in ConfigureBackupRetentionPolicyInput) (domain.BackupRetentionPolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleAdmin, "retention.configure")
	if err != nil {
		return domain.BackupRetentionPolicyRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.BackupRetentionPolicyRecord{}, err
	}
	keepN := in.KeepLastN
	if keepN <= 0 {
		keepN = 7
	}
	minHealthy := in.MinHealthyKeep
	if minHealthy <= 0 {
		minHealthy = 1
	}
	maxAgeDays := max(0, in.MaxAgeDays)
	autoHours := max(0, in.AutoBackupIntervalHours)

	prev := s.GetBackupRetentionPolicy(ctx, org.OrgID)
	rec := domain.BackupRetentionPolicyRecord{
		OrgID:                   org.OrgID,
		Enabled:                 in.Enabled,
		KeepLastN:               keepN,
		MaxAgeDays:              maxAgeDays,
		MinHealthyKeep:          minHealthy,
		PruneS3Replicas:         in.PruneS3Replicas,
		AutoBackupIntervalHours: autoHours,
		AutoRenewTLS:            in.AutoRenewTLS,
		AutoProbeSweep:          in.AutoProbeSweep,
		LastSweepAt:             prev.LastSweepAt,
		LastPrunedCount:         prev.LastPrunedCount,
		LastPrunedS3Count:       prev.LastPrunedS3Count,
		LastReclaimedBytes:      prev.LastReclaimedBytes,
		LastAutoBackupsCreated:  prev.LastAutoBackupsCreated,
		LastSweepSummary:        prev.LastSweepSummary,
		UpdatedBy:               actor.Email,
		UpdatedAt:               time.Now().UTC(),
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableRetentionPolicies, rec.OrgID, map[string]string{
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.BackupRetentionPolicyRecord{}, err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "retention_policy", org.OrgID, "retention.configure", "allow",
		fmt.Sprintf("configured retention enabled=%v keep_last=%d max_age_days=%d prune_s3=%v", rec.Enabled, rec.KeepLastN, rec.MaxAgeDays, rec.PruneS3Replicas))
	return rec, nil
}

// GetBackupRetentionPolicy returns the organization's retention policy (or sensible defaults when unconfigured).
func (s *Service) GetBackupRetentionPolicy(ctx context.Context, orgID string) domain.BackupRetentionPolicyRecord {
	if rec, err := getScopedByID[domain.BackupRetentionPolicyRecord](ctx, s.Core.DB, domain.TableRetentionPolicies, orgID, orgID); err == nil {
		return rec
	}
	return domain.BackupRetentionPolicyRecord{
		OrgID:                   orgID,
		Enabled:                 false,
		KeepLastN:               7,
		MaxAgeDays:              30,
		MinHealthyKeep:          1,
		PruneS3Replicas:         true,
		AutoBackupIntervalHours: 24,
		AutoRenewTLS:            true,
		AutoProbeSweep:          true,
	}
}

// RetentionSweepReport summarizes an immediate or scheduled backup snapshot, pruning, TLS, and probe sweep.
type RetentionSweepReport struct {
	OrgID              string                        `json:"org_id"`
	AutoBackupsCreated int                           `json:"auto_backups_created"`
	LocalPrunedCount   int                           `json:"local_pruned_count"`
	S3PrunedCount      int                           `json:"s3_pruned_count"`
	ReclaimedBytes     int64                         `json:"reclaimed_bytes"`
	KeptCount          int                           `json:"kept_count"`
	TLSRenewedCount    int                           `json:"tls_renewed_count"`
	ProbesCheckedCount int                           `json:"probes_checked_count"`
	Decisions          []scheduler.RetentionDecision `json:"decisions"`
	Summary            string                        `json:"summary"`
}

// RunOrgRetentionAndMaintenanceSweep executes due environment snapshots, evaluates primitives/scheduler retention
// pruning across local archives and S3 replicas (preserving MinHealthyKeep >= 1), and optionally runs TLS + probe sweeps.
func (s *Service) RunOrgRetentionAndMaintenanceSweep(ctx context.Context, actor *domain.User, orgID string, forceAutoBackup bool) (RetentionSweepReport, error) {
	var effectiveActor *domain.User
	if actor != nil {
		org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "retention.run")
		if err != nil {
			return RetentionSweepReport{}, err
		}
		if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
			return RetentionSweepReport{}, err
		}
		effectiveActor = actor
	} else {
		effectiveActor = s.findOrgOwnerUser(ctx, orgID)
		if effectiveActor == nil {
			return RetentionSweepReport{}, ErrNotFound
		}
	}

	pol := s.GetBackupRetentionPolicy(ctx, orgID)
	now := time.Now().UTC()
	report := RetentionSweepReport{OrgID: orgID}

	// 1. Optional automated backups for running environments with active releases
	if forceAutoBackup || (pol.Enabled && pol.AutoBackupIntervalHours > 0) {
		existingBackups := queryByOrg[domain.BackupRecord](ctx, s.Core.DB, domain.TableBackups, orgID)
		latestByEnv := make(map[string]time.Time)
		for _, bk := range existingBackups {
			if bk.CreatedAt.After(latestByEnv[bk.EnvID]) {
				latestByEnv[bk.EnvID] = bk.CreatedAt
			}
		}
		interval := time.Duration(max(1, pol.AutoBackupIntervalHours)) * time.Hour
		for _, env := range queryByOrg[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, orgID) {
			if env.ActiveReleaseID == "" || env.DesiredState == "stopped" {
				continue
			}
			lastAt := latestByEnv[env.EnvID]
			if forceAutoBackup || lastAt.IsZero() || now.Sub(lastAt) >= interval {
				if _, bErr := s.CreateVerifiedBackup(ctx, effectiveActor, orgID, env.EnvID); bErr == nil {
					report.AutoBackupsCreated++
				}
			}
		}
	}

	// 2. Deterministic retention pruning across local backup archives & S3 replicas
	allBackups := queryByOrg[domain.BackupRecord](ctx, s.Core.DB, domain.TableBackups, orgID)
	byID := make(map[string]domain.BackupRecord, len(allBackups))
	candidates := make([]scheduler.RetentionCandidate, 0, len(allBackups))
	for _, bk := range allBackups {
		byID[bk.BackupID] = bk
		candidates = append(candidates, scheduler.RetentionCandidate{
			ID:        bk.BackupID,
			Scope:     defaultStr(bk.EnvID, "org"),
			CreatedAt: bk.CreatedAt,
			Healthy:   bk.IntegrityVerified,
			Pinned:    strings.Contains(strings.ToLower(bk.Notes), "[pinned]"),
			SizeBytes: bk.SizeBytes,
		})
	}

	var maxAge time.Duration
	if pol.MaxAgeDays > 0 {
		maxAge = time.Duration(pol.MaxAgeDays) * 24 * time.Hour
	}
	plan := scheduler.EvaluateRetentionPolicy(now, candidates, scheduler.RetentionPolicy{
		KeepLastN:      pol.KeepLastN,
		MaxAge:         maxAge,
		MinHealthyKeep: max(1, pol.MinHealthyKeep),
		ProtectPinned:  true,
	})
	report.KeptCount = len(plan.Kept)
	report.Decisions = plan.Decisions

	s3Cfg := s.GetS3BackupTargetConfig(ctx, orgID)
	s3Disk, s3Err := s.openOrgS3Disk(orgID, s3Cfg)

	for _, pruned := range plan.Prune {
		bk, exists := byID[pruned.ID]
		if !exists {
			continue
		}
		if bk.ArchivePath != "" {
			_ = os.Remove(bk.ArchivePath)
		}
		if pol.PruneS3Replicas && bk.S3ObjectKey != "" && s3Cfg.Enabled && s3Err == nil && s3Disk != nil {
			if dErr := s3Disk.Delete(ctx, bk.S3ObjectKey); dErr == nil {
				report.S3PrunedCount++
			}
		}
		if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return tx.Delete(domain.TableBackups, bk.BackupID)
		}); err == nil {
			report.LocalPrunedCount++
			report.ReclaimedBytes += max(int64(0), bk.SizeBytes)
		}
	}

	// 3. Optional ACME renewal & synthetic probe sweeps
	if pol.AutoRenewTLS {
		if renewed, rErr := s.RenewDueDomainTLS(ctx, effectiveActor, orgID, 30*24*time.Hour); rErr == nil {
			report.TLSRenewedCount = len(renewed)
		}
	}
	if pol.AutoProbeSweep {
		if checked, pErr := s.RunOrgUptimeProbes(ctx, effectiveActor, orgID); pErr == nil {
			report.ProbesCheckedCount = len(checked)
		}
	}

	report.Summary = fmt.Sprintf("kept=%d pruned_local=%d pruned_s3=%d reclaimed_bytes=%d auto_backups=%d tls_renewed=%d probes=%d",
		report.KeptCount, report.LocalPrunedCount, report.S3PrunedCount, report.ReclaimedBytes,
		report.AutoBackupsCreated, report.TLSRenewedCount, report.ProbesCheckedCount)

	pol.LastSweepAt = &now
	pol.LastPrunedCount = report.LocalPrunedCount
	pol.LastPrunedS3Count = report.S3PrunedCount
	pol.LastReclaimedBytes = report.ReclaimedBytes
	pol.LastAutoBackupsCreated = report.AutoBackupsCreated
	pol.LastSweepSummary = report.Summary
	pol.UpdatedAt = now
	polRaw, _ := json.Marshal(pol)
	_ = upsertRow(ctx, s.Core.DB, domain.TableRetentionPolicies, orgID, map[string]string{
		"org_id":      orgID,
		"record_json": string(polRaw),
	})

	s.RecordAudit(ctx, orgID, effectiveActor.UserID, effectiveActor.Email, "retention_policy", orgID, "retention.sweep", "allow", report.Summary)
	return report, nil
}

func (s *Service) initMaintenanceScheduler() (*scheduler.Scheduler, error) {
	sched, err := scheduler.New(scheduler.Options{
		DefaultTimeZone: "UTC",
		TickResolution:  500 * time.Millisecond,
		DefaultTimeout:  2 * time.Minute,
	})
	if err != nil {
		return nil, err
	}
	_, err = sched.Register(scheduler.Definition{
		ID:            "rawxforge.platform_maintenance_sweep",
		Name:          "Platform ACME TLS, Uptime Probe & Backup Retention Sweep",
		Kind:          scheduler.KindFixedRate,
		Interval:      15 * time.Minute,
		OverlapPolicy: scheduler.OverlapSkip,
		MisfirePolicy: scheduler.MisfireCoalesce,
		Handler: func(ctx context.Context, _ scheduler.ExecutionContext) error {
			s.runScheduledPlatformSweep(ctx)
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	return sched, nil
}

func (s *Service) runScheduledPlatformSweep(ctx context.Context) {
	s.runBackgroundACMERenewalSweep(ctx)
	s.runDueSecretRotationsAndCanaryGates(ctx)
	s.runDueWorkloadCronsAndMeshRotations(ctx)
	var orgIDs []string
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		rows, err := txAll(tx, domain.TableRetentionPolicies)
		if err != nil {
			return err
		}
		for _, r := range rows {
			var p domain.BackupRetentionPolicyRecord
			if json.Unmarshal([]byte(r.String("record_json")), &p) == nil && p.Enabled {
				orgIDs = append(orgIDs, p.OrgID)
			}
		}
		return nil
	})
	for _, orgID := range orgIDs {
		_, _ = s.RunOrgRetentionAndMaintenanceSweep(ctx, nil, orgID, false)
	}
}
