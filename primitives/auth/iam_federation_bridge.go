package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
)

// MethodSAML2 and MethodSCIM identify enterprise SAML 2.0 and SCIM 2.0 provisioning sources.
const (
	MethodSAML2 AuthMethod = "saml2"
	MethodSCIM  AuthMethod = "scim2"
)

// FederatedIdentityClaims represents verified claims from an enterprise SAML 2.0 IdP or SCIM 2.0 directory.
type FederatedIdentityClaims struct {
	TenantID    string            `json:"tenant_id"`
	ProviderKey string            `json:"provider_key"` // e.g. "saml:https://idp.okta.internal|assert-sub" or "scim:usr-123"
	Email       string            `json:"email"`
	Username    string            `json:"username,omitempty"`
	DisplayName string            `json:"display_name,omitempty"`
	Roles       []string          `json:"roles,omitempty"`
	Permissions []string          `json:"permissions,omitempty"`
	Attributes  map[string]string `json:"attributes,omitempty"`
	Active      bool              `json:"active"`
}

// JITProvisioner synchronizes federated SAML 2.0 / OIDC / SCIM 2.0 identities into an auth.IdentityStore.
type JITProvisioner struct {
	store IdentityStore
}

// NewJITProvisioner creates a Just-In-Time (JIT) enterprise identity provisioner backed by store.
func NewJITProvisioner(store IdentityStore) *JITProvisioner {
	return &JITProvisioner{store: store}
}

func randomProvisionID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "acct-fed-" + hex.EncodeToString(b[:])
}

// ProvisionFederatedAccount creates or updates an Account in IdentityStore from FederatedIdentityClaims
// and returns the resulting Account and authenticated Principal. If Active is false, the account is
// immediately disabled and its SecurityEpoch is incremented to invalidate active sessions.
func (jp *JITProvisioner) ProvisionFederatedAccount(ctx context.Context, claims FederatedIdentityClaims, method AuthMethod) (*Account, *Principal, error) {
	if jp == nil || jp.store == nil {
		return nil, nil, errors.New("auth: JITProvisioner store is nil")
	}
	tenantID := NormalizeTenant(claims.TenantID)
	email := NormalizeEmail(claims.Email)
	if email == "" {
		return nil, nil, errors.New("auth: federated claims require a non-empty email")
	}
	now := time.Now().UTC()

	var acct *Account
	var err error
	if strings.TrimSpace(claims.ProviderKey) != "" {
		acct, err = jp.store.GetAccountByExternalID(ctx, tenantID, strings.TrimSpace(claims.ProviderKey))
	}
	if acct == nil || err != nil {
		acct, err = jp.store.GetAccountByEmail(ctx, tenantID, email)
	}

	if acct == nil || err != nil {
		status := StatusActive
		if !claims.Active {
			status = StatusDisabled
		}
		extMap := make(map[string]string)
		if strings.TrimSpace(claims.ProviderKey) != "" {
			extMap[strings.TrimSpace(claims.ProviderKey)] = email
		}
		uname := NormalizeUsername(claims.Username)
		if uname == "" {
			uname = email
		}
		acct = &Account{
			ID:                 randomProvisionID(),
			TenantID:           tenantID,
			Email:              email,
			Username:           uname,
			DisplayName:        strings.TrimSpace(claims.DisplayName),
			SecurityEpoch:      1,
			Status:             status,
			EmailVerified:      true,
			EmailVerifiedAt:    now,
			Roles:              slices.Clone(claims.Roles),
			Permissions:        slices.Clone(claims.Permissions),
			ExternalIdentities: extMap,
			Attributes:         maps.Clone(claims.Attributes),
			LastLoginAt:        now,
			CreatedAt:          now,
			UpdatedAt:          now,
		}
		if err := jp.store.CreateAccount(ctx, acct); err != nil {
			return nil, nil, err
		}
	} else {
		wasActive := acct.Status == StatusActive
		if claims.DisplayName != "" {
			acct.DisplayName = strings.TrimSpace(claims.DisplayName)
		}
		if len(claims.Roles) > 0 {
			acct.Roles = slices.Clone(claims.Roles)
		}
		if len(claims.Permissions) > 0 {
			acct.Permissions = slices.Clone(claims.Permissions)
		}
		if len(claims.Attributes) > 0 {
			if acct.Attributes == nil {
				acct.Attributes = make(map[string]string)
			}
			maps.Copy(acct.Attributes, claims.Attributes)
		}
		if strings.TrimSpace(claims.ProviderKey) != "" {
			if acct.ExternalIdentities == nil {
				acct.ExternalIdentities = make(map[string]string)
			}
			acct.ExternalIdentities[strings.TrimSpace(claims.ProviderKey)] = email
		}
		if !claims.Active {
			acct.Status = StatusDisabled
			if wasActive {
				acct.SecurityEpoch++
			}
		} else {
			acct.Status = StatusActive
			acct.LastLoginAt = now
		}
		acct.UpdatedAt = now
		if err := jp.store.UpdateAccount(ctx, acct); err != nil {
			return nil, nil, err
		}
	}

	if acct.Status != StatusActive {
		return acct, nil, ErrAccountDisabled
	}
	if method == "" {
		method = MethodSAML2
	}
	p := PrincipalFromAccount(acct, method, AssuranceAAL1, now)
	return acct, p, nil
}

// DeprovisionSCIMAccount disables an Account by email and increments its SecurityEpoch to revoke active sessions.
func (jp *JITProvisioner) DeprovisionSCIMAccount(ctx context.Context, tenantID, email string) (*Account, error) {
	if jp == nil || jp.store == nil {
		return nil, errors.New("auth: JITProvisioner store is nil")
	}
	acct, err := jp.store.GetAccountByEmail(ctx, NormalizeTenant(tenantID), NormalizeEmail(email))
	if err != nil {
		return nil, err
	}
	acct.Status = StatusDisabled
	acct.SecurityEpoch++
	acct.UpdatedAt = time.Now().UTC()
	if err := jp.store.UpdateAccount(ctx, acct); err != nil {
		return nil, err
	}
	return acct, nil
}
