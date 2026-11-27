package control

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/agent"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 1: WebAuthn / Passkey Hardware & Platform Authentication
// ============================================================================

type controlPasskeyStore struct {
	*auth.MemoryStore
	svc *Service
}

func (ps *controlPasskeyStore) GetAccountByID(ctx context.Context, accountID string) (*auth.Account, error) {
	u, err := ps.svc.getUserByID(ctx, strings.TrimSpace(accountID))
	if err != nil || u == nil {
		return nil, auth.ErrAccountNotFound
	}
	return &auth.Account{
		ID:            u.UserID,
		TenantID:      "default",
		Email:         u.Email,
		DisplayName:   u.DisplayName,
		Status:        auth.StatusActive,
		EmailVerified: true,
		SecurityEpoch: int64(max(uint64(1), u.SecurityEpoch)),
		CreatedAt:     u.CreatedAt,
		UpdatedAt:     u.CreatedAt,
	}, nil
}

func (ps *controlPasskeyStore) UpdateAccount(_ context.Context, _ *auth.Account) error {
	return nil
}

func passkeyRecordToDomain(rec *auth.PasskeyRecord) domain.PasskeyCredentialRecord {
	var lastUsed *time.Time
	if !rec.LastUsedAt.IsZero() {
		lu := rec.LastUsedAt.UTC()
		lastUsed = &lu
	}
	return domain.PasskeyCredentialRecord{
		CredentialID:            strings.TrimRight(strings.TrimSpace(rec.CredentialID), "="),
		UserID:                  strings.TrimSpace(rec.AccountID),
		PublicKeyCOSEBase64:     base64.RawURLEncoding.EncodeToString(rec.PublicKeyCOSE),
		COSEAlg:                 rec.COSEAlg,
		SignCount:               rec.SignCount,
		AAGUID:                  rec.AAGUID,
		AttestationFormat:       rec.AttestationFormat,
		AttestationType:         rec.AttestationType,
		ProviderDisplayName:     rec.ProviderDisplayName,
		Label:                   rec.Label,
		Transports:              slices.Clone(rec.Transports),
		AuthenticatorAttachment: rec.AuthenticatorAttachment,
		BackupEligible:          rec.BackupEligible,
		BackupState:             rec.BackupState,
		UserVerifiedOnCreate:    rec.UserVerifiedOnCreate,
		CreatedAt:               rec.CreatedAt.UTC(),
		LastUsedAt:              lastUsed,
	}
}

func domainToPasskeyRecord(d domain.PasskeyCredentialRecord) (*auth.PasskeyRecord, error) {
	coseBytes, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(strings.TrimSpace(d.PublicKeyCOSEBase64), "="))
	if err != nil {
		return nil, err
	}
	var lastUsed time.Time
	if d.LastUsedAt != nil {
		lastUsed = d.LastUsedAt.UTC()
	}
	return &auth.PasskeyRecord{
		CredentialID:            d.CredentialID,
		AccountID:               d.UserID,
		TenantID:                "default",
		PublicKeyCOSE:           coseBytes,
		COSEAlg:                 d.COSEAlg,
		SignCount:               d.SignCount,
		AAGUID:                  d.AAGUID,
		AttestationFormat:       d.AttestationFormat,
		AttestationType:         d.AttestationType,
		ProviderDisplayName:     d.ProviderDisplayName,
		Label:                   d.Label,
		Transports:              slices.Clone(d.Transports),
		AuthenticatorAttachment: d.AuthenticatorAttachment,
		BackupEligible:          d.BackupEligible,
		BackupState:             d.BackupState,
		UserVerifiedOnCreate:    d.UserVerifiedOnCreate,
		CreatedAt:               d.CreatedAt.UTC(),
		LastUsedAt:              lastUsed,
	}, nil
}

func (ps *controlPasskeyStore) SavePasskey(ctx context.Context, rec *auth.PasskeyRecord) error {
	if rec == nil || strings.TrimSpace(rec.CredentialID) == "" || strings.TrimSpace(rec.AccountID) == "" {
		return auth.ErrPasskeyInvalidAttestation
	}
	drec := passkeyRecordToDomain(rec)
	raw, _ := json.Marshal(drec)
	return insertRow(ctx, ps.svc.Core.DB, domain.TablePasskeys, drec.CredentialID, map[string]string{
		"credential_id": drec.CredentialID,
		"user_id":       drec.UserID,
		"record_json":   string(raw),
	})
}

func (ps *controlPasskeyStore) GetPasskeyByCredentialID(ctx context.Context, credentialID string) (*auth.PasskeyRecord, error) {
	norm := strings.TrimRight(strings.TrimSpace(credentialID), "=")
	var found *domain.PasskeyCredentialRecord
	_ = ps.svc.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		r, err := tx.Get(domain.TablePasskeys, norm)
		if err != nil {
			return err
		}
		var d domain.PasskeyCredentialRecord
		if json.Unmarshal([]byte(r.String("record_json")), &d) == nil {
			found = &d
		}
		return nil
	})
	if found == nil {
		return nil, auth.ErrPasskeyUnknownCredential
	}
	return domainToPasskeyRecord(*found)
}

func (ps *controlPasskeyStore) ListAccountPasskeys(ctx context.Context, accountID string) ([]*auth.PasskeyRecord, error) {
	cleanUID := strings.TrimSpace(accountID)
	var out []*auth.PasskeyRecord
	_ = ps.svc.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		recs, err := txAll(tx, domain.TablePasskeys)
		if err != nil {
			return err
		}
		for _, r := range recs {
			if r.String("user_id") != cleanUID {
				continue
			}
			var d domain.PasskeyCredentialRecord
			if json.Unmarshal([]byte(r.String("record_json")), &d) == nil {
				if pk, err := domainToPasskeyRecord(d); err == nil {
					out = append(out, pk)
				}
			}
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CredentialID < out[j].CredentialID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

func (ps *controlPasskeyStore) UpdatePasskeyUsage(ctx context.Context, credentialID string, newSignCount uint32, usedAt time.Time, backupState bool) (*auth.PasskeyRecord, error) {
	norm := strings.TrimRight(strings.TrimSpace(credentialID), "=")
	var updated *auth.PasskeyRecord
	err := ps.svc.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		r, err := tx.Get(domain.TablePasskeys, norm)
		if err != nil {
			return auth.ErrPasskeyUnknownCredential
		}
		var d domain.PasskeyCredentialRecord
		if err := json.Unmarshal([]byte(r.String("record_json")), &d); err != nil {
			return auth.ErrPasskeyInvalidAttestation
		}
		if (d.SignCount > 0 || newSignCount > 0) && newSignCount <= d.SignCount {
			return auth.ErrPasskeyClonedOrReplayed
		}
		d.SignCount = newSignCount
		lu := usedAt.UTC()
		d.LastUsedAt = &lu
		d.BackupState = backupState
		raw, _ := json.Marshal(d)
		if err := txUpsertMap(tx, domain.TablePasskeys, d.CredentialID, map[string]string{
			"credential_id": d.CredentialID,
			"user_id":       d.UserID,
			"record_json":   string(raw),
		}); err != nil {
			return err
		}
		pk, err := domainToPasskeyRecord(d)
		if err != nil {
			return err
		}
		updated = pk
		return nil
	})
	return updated, err
}

func (ps *controlPasskeyStore) RenamePasskey(ctx context.Context, accountID, credentialID, newLabel string) (*auth.PasskeyRecord, error) {
	norm := strings.TrimRight(strings.TrimSpace(credentialID), "=")
	cleanLabel := strings.TrimSpace(newLabel)
	if cleanLabel == "" {
		cleanLabel = "Passkey"
	}
	if len(cleanLabel) > 120 {
		cleanLabel = cleanLabel[:120]
	}
	var updated *auth.PasskeyRecord
	err := ps.svc.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		r, err := tx.Get(domain.TablePasskeys, norm)
		if err != nil {
			return auth.ErrPasskeyUnknownCredential
		}
		var d domain.PasskeyCredentialRecord
		if err := json.Unmarshal([]byte(r.String("record_json")), &d); err != nil {
			return auth.ErrPasskeyUnknownCredential
		}
		if d.UserID != strings.TrimSpace(accountID) {
			return auth.ErrPasskeyUnknownCredential
		}
		d.Label = cleanLabel
		raw, _ := json.Marshal(d)
		if err := txUpsertMap(tx, domain.TablePasskeys, d.CredentialID, map[string]string{
			"credential_id": d.CredentialID,
			"user_id":       d.UserID,
			"record_json":   string(raw),
		}); err != nil {
			return err
		}
		pk, err := domainToPasskeyRecord(d)
		if err != nil {
			return err
		}
		updated = pk
		return nil
	})
	return updated, err
}

func (ps *controlPasskeyStore) DeletePasskey(ctx context.Context, accountID, credentialID string) error {
	norm := strings.TrimRight(strings.TrimSpace(credentialID), "=")
	return ps.svc.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		r, err := tx.Get(domain.TablePasskeys, norm)
		if err != nil {
			return auth.ErrPasskeyUnknownCredential
		}
		var d domain.PasskeyCredentialRecord
		if err := json.Unmarshal([]byte(r.String("record_json")), &d); err != nil || d.UserID != strings.TrimSpace(accountID) {
			return auth.ErrPasskeyUnknownCredential
		}
		return tx.Delete(domain.TablePasskeys, norm)
	})
}

func (s *Service) passkeyAuth() *auth.Authenticator {
	s.passkeyOnce.Do(func() {
		hasher, _ := auth.NewPasswordHasher(auth.PasswordConfig{
			Algorithm:        auth.AlgorithmPBKDF2SHA256,
			PBKDF2Iterations: 10000,
		})
		authr, err := auth.NewAuthenticator(auth.Config{
			Store: &controlPasskeyStore{
				MemoryStore: auth.NewMemoryStore(),
				svc:         s,
			},
			Hasher: hasher,
			WebAuthn: auth.WebAuthnConfig{
				RPID:                    "localhost",
				RPDisplayName:           "RawXForge Control Plane",
				ChallengeTTL:            5 * time.Minute,
				DefaultUserVerification: "preferred",
			},
		})
		if err == nil {
			s.passkeyAuthr = authr
		}
	})
	return s.passkeyAuthr
}

// ResolveWebAuthnRPID determines the authoritative Relying Party ID on the server
// so client code always reads rpId from server options/responses rather than window.location.hostname.
func ResolveWebAuthnRPID(r *http.Request) string {
	if envRP := strings.ToLower(strings.TrimSpace(os.Getenv("RAWXFORGE_WEBAUTHN_RP_ID"))); envRP != "" {
		return envRP
	}
	if r == nil {
		return "localhost"
	}
	host := strings.TrimSpace(r.Host)
	if sh, _, err := net.SplitHostPort(host); err == nil {
		host = sh
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host == "" {
		return "localhost"
	}
	return host
}

// BeginUserPasskeyRegistration generates W3C WebAuthn PublicKeyCredentialCreationOptionsJSON for actor.
func (s *Service) BeginUserPasskeyRegistration(ctx context.Context, actor *domain.User, rpID, label string, promotion bool) (*auth.PublicKeyCredentialCreationOptionsJSON, error) {
	if actor == nil || actor.UserID == "" {
		return nil, ErrUnauthenticated
	}
	return s.passkeyAuth().BeginPasskeyRegistration(ctx, actor.UserID, auth.PasskeyRegistrationOptions{
		RPID:      rpID,
		Label:     label,
		Promotion: promotion,
	})
}

// FinishUserPasskeyRegistration verifies attestation and persists a new PasskeyCredentialRecord for actor.
func (s *Service) FinishUserPasskeyRegistration(ctx context.Context, actor *domain.User, orgID string, credentialJSON []byte, label string) (*auth.PasskeyRecord, error) {
	if actor == nil || actor.UserID == "" {
		return nil, ErrUnauthenticated
	}
	rec, err := s.passkeyAuth().FinishPasskeyRegistration(ctx, actor.UserID, credentialJSON, label)
	if err != nil {
		s.RecordAudit(ctx, defaultStr(orgID, "platform"), actor.UserID, actor.Email, "user", actor.UserID, "auth.passkey_register", "deny", err.Error())
		return nil, err
	}
	s.RecordAudit(ctx, defaultStr(orgID, "platform"), actor.UserID, actor.Email, "user", actor.UserID, "auth.passkey_register", "allow",
		fmt.Sprintf("registered passkey %q (%s)", rec.Label, rec.ProviderDisplayName))
	return rec, nil
}

// BeginUserPasskeyLogin generates discoverable-credential WebAuthn request options for Conditional UI or button sign-in.
func (s *Service) BeginUserPasskeyLogin(ctx context.Context, rpID string, conditional bool) (*auth.PublicKeyCredentialRequestOptionsJSON, error) {
	return s.passkeyAuth().BeginPasskeyLogin(ctx, auth.PasskeyLoginOptions{
		RPID:                 rpID,
		ConditionalMediation: conditional,
	})
}

// FinishUserPasskeyLogin verifies a WebAuthn assertion and resolves the authenticated domain.User.
func (s *Service) FinishUserPasskeyLogin(ctx context.Context, credentialJSON []byte, clientIP, userAgent string) (*domain.User, error) {
	res, err := s.passkeyAuth().FinishPasskeyLogin(ctx, credentialJSON, clientIP, userAgent, false)
	if err != nil {
		return nil, err
	}
	u, err := s.getUserByID(ctx, res.Account.ID)
	if err != nil || u == nil {
		return nil, auth.ErrPasskeyUnknownCredential
	}
	u.LastLoginAt = time.Now().UTC()
	_ = s.persistUserRecord(ctx, u)
	s.RecordAudit(ctx, "platform", u.UserID, u.Email, "user", u.UserID, "auth.passkey_login", "allow", "signed in with FIDO2/WebAuthn passkey")
	return u, nil
}

// ListUserPasskeysManagement returns the Signal-API-ready passkey management payload for actor.
func (s *Service) ListUserPasskeysManagement(ctx context.Context, actor *domain.User, rpID string) (auth.PasskeyManagementPayloadJSON, error) {
	if actor == nil || actor.UserID == "" {
		return auth.PasskeyManagementPayloadJSON{}, ErrUnauthenticated
	}
	pks, err := s.passkeyAuth().ListPasskeys(ctx, actor.UserID)
	if err != nil {
		return auth.PasskeyManagementPayloadJSON{}, err
	}
	return auth.FormatPasskeyManagementList(rpID, actor.UserID, pks), nil
}

// RenameUserPasskey updates the custom label of a passkey owned by actor.
func (s *Service) RenameUserPasskey(ctx context.Context, actor *domain.User, orgID, credentialID, newLabel string) (*auth.PasskeyRecord, error) {
	if actor == nil || actor.UserID == "" {
		return nil, ErrUnauthenticated
	}
	ps := &controlPasskeyStore{MemoryStore: auth.NewMemoryStore(), svc: s}
	rec, err := ps.RenamePasskey(ctx, actor.UserID, credentialID, newLabel)
	if err != nil {
		return nil, err
	}
	s.RecordAudit(ctx, defaultStr(orgID, "platform"), actor.UserID, actor.Email, "user", actor.UserID, "auth.passkey_rename", "allow",
		fmt.Sprintf("renamed passkey to %q", rec.Label))
	return rec, nil
}

// DeleteUserPasskey deletes a passkey owned by actor.
func (s *Service) DeleteUserPasskey(ctx context.Context, actor *domain.User, orgID, credentialID string) error {
	if actor == nil || actor.UserID == "" {
		return ErrUnauthenticated
	}
	ps := &controlPasskeyStore{MemoryStore: auth.NewMemoryStore(), svc: s}
	if err := ps.DeletePasskey(ctx, actor.UserID, credentialID); err != nil {
		return err
	}
	s.RecordAudit(ctx, defaultStr(orgID, "platform"), actor.UserID, actor.Email, "user", actor.UserID, "auth.passkey_delete", "allow",
		fmt.Sprintf("deleted passkey %s", credentialID))
	return nil
}

// UpdateUserProfileDetails updates actor's DisplayName (and optionally email if unchanged/available)
// and returns the Signal API synchronization fields (rpId, unpadded Base64URL userId, name, displayName).
func (s *Service) UpdateUserProfileDetails(ctx context.Context, actor *domain.User, orgID, displayName, rpID string) (map[string]any, error) {
	if actor == nil || actor.UserID == "" {
		return nil, ErrUnauthenticated
	}
	cleanDisplay := strings.TrimSpace(displayName)
	if cleanDisplay == "" {
		return nil, fmt.Errorf("%w: display_name is required", ErrInvalidInput)
	}
	u, err := s.getUserByID(ctx, actor.UserID)
	if err != nil || u == nil {
		return nil, ErrNotFound
	}
	u.DisplayName = cleanDisplay
	if err := s.persistUserRecord(ctx, u); err != nil {
		return nil, err
	}
	s.RecordAudit(ctx, defaultStr(orgID, "platform"), u.UserID, u.Email, "user", u.UserID, "auth.profile_update", "allow",
		fmt.Sprintf("updated display name to %q", cleanDisplay))
	return map[string]any{
		"rpId":        defaultStr(strings.ToLower(strings.TrimSpace(rpID)), "localhost"),
		"userId":      base64.RawURLEncoding.EncodeToString([]byte(u.UserID)),
		"name":        u.Email,
		"displayName": u.DisplayName,
	}, nil
}

// ============================================================================
// Pillar 2: Customer-Host Edge Shield & L4 TCP/UDP Stream Forwarding
// ============================================================================

// ConfigureEdgeShieldInput specifies HTTP Edge Shield settings for an Environment.
type ConfigureEdgeShieldInput struct {
	OrgID                       string   `json:"org_id"`
	EnvID                       string   `json:"env_id"`
	Enabled                     bool     `json:"enabled"`
	RequestsPerSec              float64  `json:"requests_per_sec"`
	Burst                       int      `json:"burst"`
	AllowedCIDRs                []string `json:"allowed_cidrs,omitempty"`
	DeniedCIDRs                 []string `json:"denied_cidrs,omitempty"`
	MaxBodyBytes                int64    `json:"max_body_bytes,omitempty"`
	BlockSQLiXSS                bool     `json:"block_sqli_xss"`
	MaintenanceMode             bool     `json:"maintenance_mode,omitempty"`
	MaintenanceTitle            string   `json:"maintenance_title,omitempty"`
	MaintenanceMessage          string   `json:"maintenance_message,omitempty"`
	MaintenanceRetryAfterSec    int      `json:"maintenance_retry_after_sec,omitempty"`
	MaintenanceBypassCIDRs      []string `json:"maintenance_bypass_cidrs,omitempty"`
	MaintenanceStatusURL        string   `json:"maintenance_status_url,omitempty"`
	PreserveExistingMaintenance bool     `json:"preserve_existing_maintenance,omitempty"`
}

func cleanCIDRSlice(raw []string) []string {
	var out []string
	for _, item := range raw {
		for _, part := range strings.FieldsFunc(item, func(r rune) bool { return r == ',' || r == '\n' || r == ';' || r == ' ' }) {
			if c := strings.TrimSpace(part); c != "" {
				out = append(out, c)
			}
		}
	}
	return out
}

// ConfigureEnvironmentEdgeShield validates and pushes HTTP Edge Shield policies across all cluster hosts for EnvID.
func (s *Service) ConfigureEnvironmentEdgeShield(ctx context.Context, actor *domain.User, in ConfigureEdgeShieldInput) (domain.EdgeShieldPolicyRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "edge_shield.configure")
	if err != nil {
		return domain.EdgeShieldPolicyRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.EdgeShieldPolicyRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.EdgeShieldPolicyRecord{}, ErrNotFound
	}

	allowCIDRs := cleanCIDRSlice(in.AllowedCIDRs)
	denyCIDRs := cleanCIDRSlice(in.DeniedCIDRs)
	maintBypassCIDRs := cleanCIDRSlice(in.MaintenanceBypassCIDRs)
	if in.PreserveExistingMaintenance {
		if prev, perr := getScopedByID[domain.EdgeShieldPolicyRecord](ctx, s.Core.DB, domain.TableEdgePolicies, env.EnvID, org.OrgID); perr == nil {
			in.MaintenanceMode = prev.MaintenanceMode
			in.MaintenanceTitle = prev.MaintenanceTitle
			in.MaintenanceMessage = prev.MaintenanceMessage
			in.MaintenanceRetryAfterSec = prev.MaintenanceRetryAfterSec
			maintBypassCIDRs = prev.MaintenanceBypassCIDRs
			in.MaintenanceStatusURL = prev.MaintenanceStatusURL
		}
	}
	if in.MaintenanceMode && in.MaintenanceStatusURL == "" {
		if sp, serr := getScopedByID[domain.StatusPageConfigRecord](ctx, s.Core.DB, domain.TableStatusPages, org.OrgID, org.OrgID); serr == nil && sp.Enabled {
			in.MaintenanceStatusURL = "/status/" + org.Slug
		}
	}

	var domains []string
	if env.Domain != "" {
		domains = append(domains, env.Domain)
	}
	for _, tlsRec := range queryByOrg[domain.DomainTLSRecord](ctx, s.Core.DB, domain.TableDomainsTLS, org.OrgID) {
		if tlsRec.EnvID == env.EnvID && tlsRec.Domain != "" {
			domains = append(domains, tlsRec.Domain)
		}
	}

	var agg agent.ConfigureEdgeShieldResp
	for _, srvID := range env.EffectiveServerIDs() {
		srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
		if serr != nil || srv.State != domain.ServerOnline {
			continue
		}
		rpcCli, derr := s.dialServerAgent(ctx, org.OrgID, srv)
		if derr != nil {
			return domain.EdgeShieldPolicyRecord{}, derr
		}
		var resp agent.ConfigureEdgeShieldResp
		callErr := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "ConfigureEdgeShield", agent.ConfigureEdgeShieldReq{
			EnvID:                    env.EnvID,
			Domains:                  domains,
			Enabled:                  in.Enabled,
			RequestsPerSec:           in.RequestsPerSec,
			Burst:                    in.Burst,
			AllowedCIDRs:             allowCIDRs,
			DeniedCIDRs:              denyCIDRs,
			MaxBodyBytes:             in.MaxBodyBytes,
			BlockSQLiXSS:             in.BlockSQLiXSS,
			MaintenanceMode:          in.MaintenanceMode,
			MaintenanceTitle:         in.MaintenanceTitle,
			MaintenanceMessage:       in.MaintenanceMessage,
			MaintenanceRetryAfterSec: in.MaintenanceRetryAfterSec,
			MaintenanceBypassCIDRs:   maintBypassCIDRs,
			MaintenanceStatusURL:     in.MaintenanceStatusURL,
		}, &resp, rpc.CallOptions{
			Version:        agent.AgentContractV2,
			Idempotent:     true,
			IdempotencyKey: fmt.Sprintf("edge-shield:%s:%d", env.EnvID, time.Now().UnixNano()),
		})
		_ = rpcCli.Close()
		if callErr != nil {
			return domain.EdgeShieldPolicyRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, callErr)
		}
		agg.AllowedTotal += resp.AllowedTotal
		agg.RateLimitedTotal += resp.RateLimitedTotal
		agg.CIDRBlockedTotal += resp.CIDRBlockedTotal
		agg.OversizedBodyTotal += resp.OversizedBodyTotal
		agg.WAFBlockedTotal += resp.WAFBlockedTotal
		agg.MaintenanceServedTotal += resp.MaintenanceServedTotal
		agg.MaintenanceBypassedTotal += resp.MaintenanceBypassedTotal
	}

	rec := domain.EdgeShieldPolicyRecord{
		EnvID:                    env.EnvID,
		OrgID:                    org.OrgID,
		Enabled:                  in.Enabled,
		RequestsPerSec:           in.RequestsPerSec,
		Burst:                    in.Burst,
		AllowedCIDRs:             allowCIDRs,
		DeniedCIDRs:              denyCIDRs,
		MaxBodyBytes:             in.MaxBodyBytes,
		BlockSQLiXSS:             in.BlockSQLiXSS,
		MaintenanceMode:          in.MaintenanceMode,
		MaintenanceTitle:         in.MaintenanceTitle,
		MaintenanceMessage:       in.MaintenanceMessage,
		MaintenanceRetryAfterSec: in.MaintenanceRetryAfterSec,
		MaintenanceBypassCIDRs:   maintBypassCIDRs,
		MaintenanceStatusURL:     in.MaintenanceStatusURL,
		AllowedTotal:             agg.AllowedTotal,
		RateLimitedTotal:         agg.RateLimitedTotal,
		CIDRBlockedTotal:         agg.CIDRBlockedTotal,
		OversizedBodyTotal       : agg.OversizedBodyTotal,
		WAFBlockedTotal:          agg.WAFBlockedTotal,
		MaintenanceServedTotal:   agg.MaintenanceServedTotal,
		MaintenanceBypassedTotal: agg.MaintenanceBypassedTotal,
		UpdatedBy:                actor.Email,
		UpdatedAt:                time.Now().UTC(),
	}
	raw, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableEdgePolicies, rec.EnvID, map[string]string{
		"env_id":      rec.EnvID,
		"org_id":      rec.OrgID,
		"record_json": string(raw),
	}); err != nil {
		return domain.EdgeShieldPolicyRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "edge_shield.configure", "allow",
		fmt.Sprintf("configured edge shield enabled=%v rps=%.1f burst=%d waf=%v", rec.Enabled, rec.RequestsPerSec, rec.Burst, rec.BlockSQLiXSS))
	return rec, nil
}

// ListOrgEdgeShieldPolicies lists all configured Edge Shield policies for orgID.
func (s *Service) ListOrgEdgeShieldPolicies(ctx context.Context, orgID string) []domain.EdgeShieldPolicyRecord {
	items := queryByOrg[domain.EdgeShieldPolicyRecord](ctx, s.Core.DB, domain.TableEdgePolicies, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	return items
}

// UpsertL4StreamRouteInput configures a TCP or UDP stream forwarding listener on a customer host.
type UpsertL4StreamRouteInput struct {
	OrgID      string `json:"org_id"`
	EnvID      string `json:"env_id"`
	ServerID   string `json:"server_id,omitempty"`
	Name       string `json:"name"`
	Protocol   string `json:"protocol"`    // "tcp", "udp"
	ListenAddr string `json:"listen_addr"` // e.g. "127.0.0.1:0" or "0.0.0.0:19000"
	TargetAddr string `json:"target_addr"` // Optional explicit host:port
}

// UpsertL4StreamRoute binds a live TCP or UDP stream forwarding listener on the target customer host.
func (s *Service) UpsertL4StreamRoute(ctx context.Context, actor *domain.User, in UpsertL4StreamRouteInput) (domain.L4StreamRouteRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "l4_route.upsert")
	if err != nil {
		return domain.L4StreamRouteRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.L4StreamRouteRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.L4StreamRouteRecord{}, ErrNotFound
	}
	proto := strings.ToLower(strings.TrimSpace(in.Protocol))
	if proto != "tcp" && proto != "udp" {
		return domain.L4StreamRouteRecord{}, fmt.Errorf("%w: protocol must be \"tcp\" or \"udp\"", ErrInvalidInput)
	}
	srvID := strings.TrimSpace(in.ServerID)
	if srvID == "" {
		srvID = env.ServerID
	}
	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, srvID, org.OrgID)
	if err != nil {
		return domain.L4StreamRouteRecord{}, ErrNotFound
	}
	rpcCli, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return domain.L4StreamRouteRecord{}, err
	}
	defer func() { _ = rpcCli.Close() }()

	routeID := genID("l4r")
	listenAddr := defaultStr(strings.TrimSpace(in.ListenAddr), "127.0.0.1:0")
	var resp agent.UpsertL4RouteResp
	if err := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "UpsertL4Route", agent.UpsertL4RouteReq{
		RouteID:    routeID,
		EnvID:      env.EnvID,
		Protocol:   proto,
		ListenAddr: listenAddr,
		TargetAddr: strings.TrimSpace(in.TargetAddr),
	}, &resp, rpc.CallOptions{
		Version:        agent.AgentContractV2,
		Idempotent:     true,
		IdempotencyKey: "l4-upsert:" + routeID,
	}); err != nil {
		return domain.L4StreamRouteRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	bound := normalizeEdgeAddrForRPC(srv.RPCAddr, resp.BoundAddr)
	rec := domain.L4StreamRouteRecord{
		RouteID:    routeID,
		OrgID:      org.OrgID,
		EnvID:      env.EnvID,
		ServerID:   srv.ServerID,
		Name:       defaultStr(strings.TrimSpace(in.Name), strings.ToUpper(proto)+" Stream"),
		Protocol:   proto,
		ListenAddr: listenAddr,
		BoundAddr:  bound,
		TargetAddr: resp.TargetAddr,
		Status:     "active",
		CreatedBy:  actor.Email,
		CreatedAt:  time.Now().UTC(),
	}
	raw, _ := json.Marshal(rec)
	if err := insertRow(ctx, s.Core.DB, domain.TableL4Routes, rec.RouteID, map[string]string{
		"org_id":      rec.OrgID,
		"env_id":      rec.EnvID,
		"server_id":   rec.ServerID,
		"record_json": string(raw),
	}); err != nil {
		return domain.L4StreamRouteRecord{}, err
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "l4_route.upsert", "allow",
		fmt.Sprintf("bound %s stream %s -> %s", strings.ToUpper(proto), bound, resp.TargetAddr))
	return rec, nil
}

// DeleteL4StreamRoute closes and deletes a managed L4 TCP/UDP route.
func (s *Service) DeleteL4StreamRoute(ctx context.Context, actor *domain.User, orgID, routeID string) error {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "l4_route.delete")
	if err != nil {
		return err
	}
	rec, err := getScopedByID[domain.L4StreamRouteRecord](ctx, s.Core.DB, domain.TableL4Routes, strings.TrimSpace(routeID), org.OrgID)
	if err != nil {
		return ErrNotFound
	}
	if srv, serr := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, rec.ServerID, org.OrgID); serr == nil && srv.State == domain.ServerOnline {
		if rpcCli, derr := s.dialServerAgent(ctx, org.OrgID, srv); derr == nil {
			var resp agent.RemoveL4RouteResp
			_ = invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "RemoveL4Route", agent.RemoveL4RouteReq{
				RouteID: rec.RouteID,
			}, &resp, rpc.CallOptions{
				Version:        agent.AgentContractV2,
				Idempotent:     true,
				IdempotencyKey: "l4-remove:" + rec.RouteID,
			})
			_ = rpcCli.Close()
		}
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return tx.Delete(domain.TableL4Routes, rec.RouteID)
	}); err != nil {
		return err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", rec.EnvID, "l4_route.delete", "allow",
		fmt.Sprintf("removed %s stream %s", strings.ToUpper(rec.Protocol), rec.BoundAddr))
	return nil
}

// ListOrgL4StreamRoutes returns all L4 TCP/UDP stream routes for orgID.
func (s *Service) ListOrgL4StreamRoutes(ctx context.Context, orgID string) []domain.L4StreamRouteRecord {
	items := queryByOrg[domain.L4StreamRouteRecord](ctx, s.Core.DB, domain.TableL4Routes, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	return items
}

// ============================================================================
// Pillar 3: Audited One-Off Release Tasks
// ============================================================================

// RunReleaseTaskInput configures an RBAC-audited, timeout-bounded one-off release command.
type RunReleaseTaskInput struct {
	OrgID      string   `json:"org_id"`
	EnvID      string   `json:"env_id"`
	Command    string   `json:"command"`
	Args       []string `json:"args,omitempty"`
	TimeoutSec int      `json:"timeout_sec,omitempty"`
}

// ParseTaskArgsLine splits whitespace-separated CLI/UI argument tokens safely (supporting single/double quotes).
func ParseTaskArgsLine(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	var args []string
	var cur strings.Builder
	var quote rune
	inToken := false
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			inToken = true
		case r == ' ' || r == '\t':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args
}

// RunOneOffReleaseTask executes an audited one-off command inside an environment's active release directory
// with decrypted Vault secrets injected in memory only and scrubbed from output/audit logs.
func (s *Service) RunOneOffReleaseTask(ctx context.Context, actor *domain.User, in RunReleaseTaskInput) (domain.ReleaseTaskRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "release_task.run")
	if err != nil {
		return domain.ReleaseTaskRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.ReleaseTaskRecord{}, err
	}
	env, err := getScopedByID[domain.Environment](ctx, s.Core.DB, domain.TableEnvironments, strings.TrimSpace(in.EnvID), org.OrgID)
	if err != nil {
		return domain.ReleaseTaskRecord{}, ErrNotFound
	}
	cmdBin := strings.TrimSpace(in.Command)
	if cmdBin == "" {
		return domain.ReleaseTaskRecord{}, fmt.Errorf("%w: command executable is required", ErrInvalidInput)
	}
	tokens := append([]string{cmdBin}, in.Args...)
	if err := profiles.ValidateCommandTokens(tokens); err != nil {
		return domain.ReleaseTaskRecord{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	srv, err := getScopedByID[domain.Server](ctx, s.Core.DB, domain.TableServers, env.ServerID, org.OrgID)
	if err != nil {
		return domain.ReleaseTaskRecord{}, ErrNotFound
	}
	rpcCli, err := s.dialServerAgent(ctx, org.OrgID, srv)
	if err != nil {
		return domain.ReleaseTaskRecord{}, err
	}
	defer func() { _ = rpcCli.Close() }()

	timeoutSec := in.TimeoutSec
	if timeoutSec <= 0 || timeoutSec > 60 {
		timeoutSec = 30
	}
	taskExecID := genID("tsk")
	mergedEnv, secretKeys := s.assembleRuntimeEnvAndSecrets(ctx, org.OrgID, env)

	s.Events.Publish(SSEEvent{
		OrgID: org.OrgID,
		Type:  "release.task",
		Payload: map[string]any{
			"task_exec_id": taskExecID,
			"env_id":       env.EnvID,
			"command":      cmdBin,
			"status":       "running",
		},
	})

	var resp agent.RunReleaseTaskResp
	if err := invokeAgentRPC(ctx, rpcCli, agent.AgentServiceName, "RunReleaseTask", agent.RunReleaseTaskReq{
		EnvID:       env.EnvID,
		TaskExecID:  taskExecID,
		Command:     cmdBin,
		Args:        in.Args,
		EnvVars:     mergedEnv,
		SecretKeys:  secretKeys,
		TimeoutSec:  timeoutSec,
		AllowRoot:   env.AllowRootFixture,
		RuntimeUser: env.RuntimeUser,
	}, &resp, rpc.CallOptions{
		Version:    agent.AgentContractV2,
		Idempotent: false,
	}); err != nil {
		return domain.ReleaseTaskRecord{}, err
	}

	scrubbedOut := s.scrubKnownSecrets(org.OrgID, env.EnvID, resp.Output)
	now := time.Now().UTC()
	status := "succeeded"
	if resp.TimedOut {
		status = "timed_out"
	} else if resp.ExitCode != 0 {
		status = "failed"
	}

	rec := domain.ReleaseTaskRecord{
		TaskExecID:       taskExecID,
		OrgID:            org.OrgID,
		EnvID:            env.EnvID,
		ServerID:         srv.ServerID,
		ReleaseID:        defaultStr(resp.ReleaseID, env.ActiveReleaseID),
		Command:          cmdBin,
		Args:             slices.Clone(in.Args),
		TimeoutSec:       timeoutSec,
		Status:           status,
		ExitCode:         resp.ExitCode,
		TimedOut:         resp.TimedOut,
		Truncated:        resp.Truncated,
		DurationMS:       resp.DurationMS,
		Output:           scrubbedOut,
		TriggeredBy:      actor.UserID,
		TriggeredByEmail: actor.Email,
		CreatedAt:        now,
		CompletedAt:      &now,
	}
	raw, _ := json.Marshal(rec)
	if err := insertRow(ctx, s.Core.DB, domain.TableReleaseTasks, rec.TaskExecID, map[string]string{
		"org_id":      rec.OrgID,
		"env_id":      rec.EnvID,
		"status":      rec.Status,
		"record_json": string(raw),
	}); err != nil {
		return domain.ReleaseTaskRecord{}, err
	}

	s.Events.Publish(SSEEvent{
		OrgID: org.OrgID,
		Type:  "release.task",
		Payload: map[string]any{
			"task_exec_id": rec.TaskExecID,
			"env_id":       rec.EnvID,
			"command":      rec.Command,
			"status":       rec.Status,
			"exit_code":    rec.ExitCode,
			"duration_ms":  rec.DurationMS,
		},
	})
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "environment", env.EnvID, "release_task.run", "allow",
		fmt.Sprintf("executed one-off task %q -> %s (exit=%d, %d ms)", cmdBin, status, rec.ExitCode, rec.DurationMS))
	return rec, nil
}

// ListOrgReleaseTasks lists recent one-off release tasks for orgID.
func (s *Service) ListOrgReleaseTasks(ctx context.Context, orgID string) []domain.ReleaseTaskRecord {
	items := queryByOrg[domain.ReleaseTaskRecord](ctx, s.Core.DB, domain.TableReleaseTasks, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	return items
}

// ============================================================================
// Pillar 4: Synthetic Uptime & TLS-Expiry Probes + Scoped OpenMetrics Exporter
// ============================================================================

// CreateUptimeProbeInput configures a new synthetic HTTP, HTTPS, or TCP uptime probe.
type CreateUptimeProbeInput struct {
	OrgID             string `json:"org_id"`
	EnvID             string `json:"env_id,omitempty"`
	Name              string `json:"name"`
	Kind              string `json:"kind"` // "http", "https", "tcp"
	Target            string `json:"target"`
	ServerName        string `json:"server_name,omitempty"`
	ExpectedStatusMin int    `json:"expected_status_min,omitempty"`
	ExpectedStatusMax int    `json:"expected_status_max,omitempty"`
	ExpectSubstring   string `json:"expect_substring,omitempty"`
	TLSWarnDays       int    `json:"tls_warn_days,omitempty"`
}

// CreateUptimeProbe validates, persists, and executes an immediate baseline check for a synthetic probe.
func (s *Service) CreateUptimeProbe(ctx context.Context, actor *domain.User, in CreateUptimeProbeInput) (domain.UptimeProbeRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleOperator, "probe.create")
	if err != nil {
		return domain.UptimeProbeRecord{}, err
	}
	if err := s.Billing.CheckMutationEntitlement(org, time.Now().UTC()); err != nil {
		return domain.UptimeProbeRecord{}, err
	}
	name := strings.TrimSpace(in.Name)
	target := strings.TrimSpace(in.Target)
	if name == "" || target == "" {
		return domain.UptimeProbeRecord{}, fmt.Errorf("%w: probe name and target are required", ErrInvalidInput)
	}
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	if kind == "" {
		if strings.HasPrefix(strings.ToLower(target), "https://") {
			kind = "https"
		} else if strings.HasPrefix(strings.ToLower(target), "http://") {
			kind = "http"
		} else {
			kind = "tcp"
		}
	}
	if kind != "http" && kind != "https" && kind != "tcp" {
		return domain.UptimeProbeRecord{}, fmt.Errorf("%w: kind must be http, https, or tcp", ErrInvalidInput)
	}
	minSt := in.ExpectedStatusMin
	maxSt := in.ExpectedStatusMax
	if minSt <= 0 {
		minSt = 200
	}
	if maxSt <= 0 {
		maxSt = 399
	}
	warnDays := in.TLSWarnDays
	if warnDays <= 0 {
		warnDays = 14
	}

	rec := domain.UptimeProbeRecord{
		ProbeID:           genID("prb"),
		OrgID:             org.OrgID,
		EnvID:             strings.TrimSpace(in.EnvID),
		Name:              name,
		Kind:              kind,
		Target:            target,
		ServerName:        strings.TrimSpace(in.ServerName),
		ExpectedStatusMin: minSt,
		ExpectedStatusMax: maxSt,
		ExpectSubstring:   strings.TrimSpace(in.ExpectSubstring),
		TLSWarnDays:       warnDays,
		Enabled:           true,
		CreatedBy:         actor.Email,
		CreatedAt:         time.Now().UTC(),
	}
	rec = s.executeAndPersistSingleProbe(ctx, org, rec)
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "probe", rec.ProbeID, "probe.create", "allow",
		fmt.Sprintf("created %s probe %q (%s) -> healthy=%v", strings.ToUpper(rec.Kind), rec.Name, rec.Target, rec.LastHealthy))
	return rec, nil
}

func (s *Service) buildOrgProbeRootPool(ctx context.Context, orgID string) *x509.CertPool {
	var pool *x509.CertPool
	s.acmeCAMu.RLock()
	curCA := s.localACMECA
	retiredRoots := append([]*x509.Certificate(nil), s.retiredACMERoots...)
	s.acmeCAMu.RUnlock()
	if curCA != nil {
		pool = curCA.RootPool().Clone()
		for _, rt := range retiredRoots {
			if rt != nil {
				pool.AddCert(rt)
			}
		}
	} else if sysPool, err := x509.SystemCertPool(); err == nil && sysPool != nil {
		pool = sysPool
	} else {
		pool = x509.NewCertPool()
	}
	for _, srv := range queryByOrg[domain.Server](ctx, s.Core.DB, domain.TableServers, orgID) {
		if srv.TLSCertPEM != "" {
			_ = pool.AppendCertsFromPEM([]byte(srv.TLSCertPEM))
		}
	}
	for _, dt := range queryByOrg[domain.DomainTLSRecord](ctx, s.Core.DB, domain.TableDomainsTLS, orgID) {
		if dt.CertPEM != "" {
			_ = pool.AppendCertsFromPEM([]byte(dt.CertPEM))
		}
	}
	return pool
}

func (s *Service) executeAndPersistSingleProbe(ctx context.Context, org domain.Organization, rec domain.UptimeProbeRecord) domain.UptimeProbeRecord {
	res := observe.RunSyntheticProbe(ctx, observe.SyntheticProbeTarget{
		ID:                rec.ProbeID,
		Kind:              rec.Kind,
		Target:            rec.Target,
		ServerName:        rec.ServerName,
		ExpectedStatusMin: rec.ExpectedStatusMin,
		ExpectedStatusMax: rec.ExpectedStatusMax,
		ExpectSubstring:   rec.ExpectSubstring,
		TLSWarnDays:       rec.TLSWarnDays,
		Timeout:           5 * time.Second,
		RootCAs:           s.buildOrgProbeRootPool(ctx, org.OrgID),
	})
	if s.Core != nil && s.Core.Metrics != nil {
		observe.RecordSyntheticProbeMetrics(s.Core.Metrics, rec.ProbeID, res)
	}

	checkedAt := res.CheckedAt.UTC()
	prevHealthy := rec.LastCheckedAt == nil || rec.LastHealthy
	rec.LastCheckedAt = &checkedAt
	rec.LastHealthy = res.Healthy
	rec.LastStatusCode = res.StatusCode
	rec.LastLatencyMS = res.LatencyMS
	rec.TLSObserved = res.TLSObserved
	rec.TLSExpiresInDays = res.TLSExpiresInDays
	rec.TLSExpiringSoon = res.TLSExpiringSoon
	rec.LastFailureReason = res.FailureReason
	s.ingestOrgTelemetryPoint(org.OrgID, "probe", rec.ProbeID, rec.Name, "probe_latency_ms", res.LatencyMS, time.Now().UTC())
	if res.Healthy {
		rec.ConsecutiveFailures = 0
	} else {
		rec.ConsecutiveFailures++
	}

	raw, _ := json.Marshal(rec)
	_ = upsertRow(ctx, s.Core.DB, domain.TableUptimeProbes, rec.ProbeID, map[string]string{
		"org_id":      rec.OrgID,
		"env_id":      rec.EnvID,
		"record_json": string(raw),
	})

	if (!res.Healthy && (prevHealthy || rec.ConsecutiveFailures == 1)) || res.TLSExpiringSoon {
		eventType := "environment.unhealthy"
		subject := fmt.Sprintf("[RawXForge Alert] Probe %s failed (%s)", rec.Name, rec.Target)
		summary := res.FailureReason
		if res.Healthy && res.TLSExpiringSoon {
			eventType = "tls.expiring_soon"
			subject = fmt.Sprintf("[RawXForge Alert] TLS certificate expiring in %.1f days (%s)", res.TLSExpiresInDays, rec.Name)
			summary = fmt.Sprintf("TLS leaf certificate expires on %s (%.1f days remaining)", res.TLSNotAfter.Format(time.RFC3339), res.TLSExpiresInDays)
		}
		s.DispatchAlertWebhooks(ctx, org.OrgID, eventType, map[string]any{
			"probe_id":            rec.ProbeID,
			"probe_name":          rec.Name,
			"target":              rec.Target,
			"healthy":             rec.LastHealthy,
			"status_code":         rec.LastStatusCode,
			"latency_ms":          rec.LastLatencyMS,
			"tls_expires_in_days": rec.TLSExpiresInDays,
			"tls_expiring_soon":   rec.TLSExpiringSoon,
			"reason":              summary,
		})
		if strings.TrimSpace(org.BillingEmail) != "" {
			_, _ = s.DispatchTransactionalEmail(ctx, org.OrgID, "ops.alert", org.BillingEmail, subject, summary)
		}
	}
	return rec
}

// RunOrgUptimeProbes executes an immediate check sweep across all enabled synthetic probes in orgID.
func (s *Service) RunOrgUptimeProbes(ctx context.Context, actor *domain.User, orgID string) ([]domain.UptimeProbeRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "probe.run_all")
	if err != nil {
		return nil, err
	}
	probes := s.ListOrgUptimeProbes(ctx, org.OrgID)
	out := make([]domain.UptimeProbeRecord, 0, len(probes))
	for _, p := range probes {
		if !p.Enabled {
			out = append(out, p)
			continue
		}
		out = append(out, s.executeAndPersistSingleProbe(ctx, org, p))
	}
	return out, nil
}

// DeleteUptimeProbe removes a synthetic uptime probe.
func (s *Service) DeleteUptimeProbe(ctx context.Context, actor *domain.User, orgID, probeID string) error {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOperator, "probe.delete")
	if err != nil {
		return err
	}
	rec, err := getScopedByID[domain.UptimeProbeRecord](ctx, s.Core.DB, domain.TableUptimeProbes, strings.TrimSpace(probeID), org.OrgID)
	if err != nil {
		return ErrNotFound
	}
	if err := s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return tx.Delete(domain.TableUptimeProbes, rec.ProbeID)
	}); err != nil {
		return err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "probe", rec.ProbeID, "probe.delete", "allow",
		fmt.Sprintf("deleted synthetic probe %q", rec.Name))
	return nil
}

// ListOrgUptimeProbes returns all synthetic uptime probes configured for orgID.
func (s *Service) ListOrgUptimeProbes(ctx context.Context, orgID string) []domain.UptimeProbeRecord {
	items := queryByOrg[domain.UptimeProbeRecord](ctx, s.Core.DB, domain.TableUptimeProbes, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	return items
}

// MintMetricsScrapeToken creates a read-only Bearer token ("rfm_<id>_<secret>") authorized ONLY to scrape /metrics/openmetrics.
func (s *Service) MintMetricsScrapeToken(ctx context.Context, actor *domain.User, orgID, name string) (domain.MetricsScrapeTokenRecord, string, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "metrics_token.mint")
	if err != nil {
		return domain.MetricsScrapeTokenRecord{}, "", err
	}
	cleanName := defaultStr(strings.TrimSpace(name), "Prometheus Scraper")
	tokID := genID("mtk")
	var secretBytes [20]byte
	_, _ = rand.Read(secretBytes[:])
	rawToken := "rfm_" + strings.TrimPrefix(tokID, "mtk_") + "_" + hex.EncodeToString(secretBytes[:])
	sum := sha256.Sum256([]byte(rawToken))
	sumHex := hex.EncodeToString(sum[:])

	rec := domain.MetricsScrapeTokenRecord{
		TokenID:     tokID,
		OrgID:       org.OrgID,
		Name:        cleanName,
		TokenPrefix: rawToken[:min(14, len(rawToken))],
		TokenSHA256: sumHex,
		CreatedBy:   actor.Email,
		CreatedAt:   time.Now().UTC(),
	}
	rawJSON, _ := json.Marshal(rec)
	if err := insertRow(ctx, s.Core.DB, domain.TableMetricsTokens, rec.TokenID, map[string]string{
		"org_id":       rec.OrgID,
		"token_sha256": rec.TokenSHA256,
		"record_json":  string(rawJSON),
	}); err != nil {
		return domain.MetricsScrapeTokenRecord{}, "", err
	}
	s.registerRedactionValue(org.OrgID, rawToken)
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "metrics_token", rec.TokenID, "metrics_token.mint", "allow",
		fmt.Sprintf("minted OpenMetrics scrape token %q (%s...)", rec.Name, rec.TokenPrefix))
	return rec, rawToken, nil
}

// RevokeMetricsScrapeToken revokes a Prometheus / OpenMetrics bearer token immediately.
func (s *Service) RevokeMetricsScrapeToken(ctx context.Context, actor *domain.User, orgID, tokenID string) error {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "metrics_token.revoke")
	if err != nil {
		return err
	}
	rec, err := getScopedByID[domain.MetricsScrapeTokenRecord](ctx, s.Core.DB, domain.TableMetricsTokens, strings.TrimSpace(tokenID), org.OrgID)
	if err != nil {
		return ErrNotFound
	}
	now := time.Now().UTC()
	rec.RevokedAt = &now
	rawJSON, _ := json.Marshal(rec)
	if err := upsertRow(ctx, s.Core.DB, domain.TableMetricsTokens, rec.TokenID, map[string]string{
		"org_id":       rec.OrgID,
		"token_sha256": rec.TokenSHA256,
		"record_json":  string(rawJSON),
	}); err != nil {
		return err
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "metrics_token", rec.TokenID, "metrics_token.revoke", "allow",
		fmt.Sprintf("revoked OpenMetrics scrape token %q", rec.Name))
	return nil
}

// ListOrgMetricsScrapeTokens returns all OpenMetrics scrape tokens for orgID.
func (s *Service) ListOrgMetricsScrapeTokens(ctx context.Context, orgID string) []domain.MetricsScrapeTokenRecord {
	items := queryByOrg[domain.MetricsScrapeTokenRecord](ctx, s.Core.DB, domain.TableMetricsTokens, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	return items
}

// VerifyMetricsBearerToken checks rawToken in constant time against active rfm_ tokens in store.DB.
func (s *Service) VerifyMetricsBearerToken(rawToken string) bool {
	tok := strings.TrimSpace(rawToken)
	if !strings.HasPrefix(tok, "rfm_") || s.Core == nil || s.Core.DB == nil {
		return false
	}
	sum := sha256.Sum256([]byte(tok))
	gotHex := hex.EncodeToString(sum[:])

	var matchedRec *domain.MetricsScrapeTokenRecord
	_ = s.Core.DB.WithReadTx(context.Background(), func(tx *store.Tx) error {
		recs, err := txAll(tx, domain.TableMetricsTokens)
		if err != nil {
			return err
		}
		matched := 0
		for _, r := range recs {
			var m domain.MetricsScrapeTokenRecord
			if json.Unmarshal([]byte(r.String("record_json")), &m) != nil || m.RevokedAt != nil {
				continue
			}
			if m.GraceExpiresAt != nil && time.Now().UTC().After(*m.GraceExpiresAt) {
				continue
			}
			if len(m.TokenSHA256) == len(gotHex) && subtle.ConstantTimeCompare([]byte(m.TokenSHA256), []byte(gotHex)) == 1 {
				matched = 1
				cp := m
				matchedRec = &cp
			}
		}
		_ = matched
		return nil
	})
	if matchedRec == nil {
		return false
	}
	now := time.Now().UTC()
	matchedRec.LastScrapedAt = &now
	if rawJSON, err := json.Marshal(matchedRec); err == nil {
		_ = upsertRow(context.Background(), s.Core.DB, domain.TableMetricsTokens, matchedRec.TokenID, map[string]string{
			"org_id":       matchedRec.OrgID,
			"token_sha256": matchedRec.TokenSHA256,
			"record_json":  string(rawJSON),
		})
	}
	return true
}

// OpenMetricsHTTPHandler returns the bearer-authenticated OpenMetrics 1.0 / Prometheus 0.0.4 handler.
func (s *Service) OpenMetricsHTTPHandler() http.Handler {
	return observe.OpenMetricsHandler(s.Core.Metrics, s.VerifyMetricsBearerToken)
}

func isPasskeyNotFoundError(err error) bool {
	return errors.Is(err, auth.ErrPasskeyUnknownCredential) || errors.Is(err, auth.ErrAccountNotFound)
}
