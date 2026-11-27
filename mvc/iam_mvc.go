package mvc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/iam"
)

// IAMManager integrates `github.com/ericsonweah/rawgo/primitives/iam` (SCIM 2.0 Provisioning, SAML 2.0 Federation,
// OpenID Federation 1.0, OAuth 2.0 Client Attestation & JIT Role Mapping) with `App.Auth` (`auth.JITProvisioner`) and `App.Router`.
type IAMManager struct {
	app                 *App
	Directory           *iam.SCIMDirectory
	SAMLProvider        *iam.SAMLServiceProvider
	FederationServer    *iam.FederationAuthorityServer
	FederationPublicJWK iam.FederationJWK
	AttestationVerifier *iam.ClientAttestationVerifier
	JITProvisioner      *auth.JITProvisioner
	SAMLSigningKey      ed25519.PrivateKey
}

func (a *App) configureIAMIntegration(secretBytes []byte) error {
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	dir := iam.NewSCIMDirectory("/scim/v2")
	jit := auth.NewJITProvisioner(a.Auth.Store())

	// Automatically synchronize SCIM 2.0 user creations, updates, and deactivations into App.Auth!
	dir.OnLifecycleEvent(func(event string, u *iam.SCIMUser, _ *iam.SCIMGroup) {
		if u == nil {
			return
		}
		email := u.PrimaryEmail()
		if email == "" {
			email = u.UserName
		}
		ctx := context.Background()
		switch event {
		case "user.created", "user.updated":
			_, _, _ = jit.ProvisionFederatedAccount(ctx, auth.FederatedIdentityClaims{
				TenantID:    "default",
				ProviderKey: "scim:" + u.ID,
				Email:       email,
				Username:    u.UserName,
				DisplayName: u.DisplayName,
				Roles:       u.Roles,
				Active:      u.Active,
			}, auth.MethodSCIM)
		case "user.deactivated", "user.deleted":
			_, _ = jit.DeprovisionSCIMAccount(ctx, "default", email)
		}
	})

	sp := iam.NewSAMLServiceProvider(
		"https://rawgo.local/saml/metadata",
		"https://rawgo.local/api/iam/saml/acs",
		nil,
		secretBytes,
		edPub,
	)

	fedEntityID := strings.TrimSpace(a.Config.String("FEDERATION_ENTITY_ID", "https://rawgo.local"))
	fedJWK, err := iam.NewFederationJWKFromEd25519("rawgo-fed-root-1", edPub)
	if err != nil {
		return err
	}
	fedSrv, err := iam.NewFederationAuthorityServer(fedEntityID, "rawgo-fed-root-1", edPriv, fedJWK, nil)
	if err != nil {
		return err
	}
	attestVerifier := iam.NewClientAttestationVerifier(iam.ClientAttestationVerifierConfig{
		AuthorizationServerIssuer: fedEntityID,
	})

	mgr := &IAMManager{
		app:                 a,
		Directory:           dir,
		SAMLProvider:        sp,
		FederationServer:    fedSrv,
		FederationPublicJWK: fedJWK,
		AttestationVerifier: attestVerifier,
		JITProvisioner:      jit,
		SAMLSigningKey:      edPriv,
	}
	a.IAM = mgr
	mgr.registerRoutesAndOperations()
	return nil
}

func (m *IAMManager) registerRoutesAndOperations() {
	if m.app == nil || m.app.Router == nil {
		return
	}
	// Note: RFC 7643 / RFC 7644 `/scim/v2/*` (`Users`, `Groups`, `Bulk`, `ServiceProviderConfig`,
	// `Schemas`, `ResourceTypes`) is authoritatively mounted via `app.SCIM` (`*auth.SCIMServer`)
	// in `configureIncrement11AndWave6Integration`, which enforces weak SHA-256 ETags (`412`),
	// emits OpenID SSF/RISC Security Event Tokens into `app.SSF`, and synchronizes user lifecycle
	// mutations into `m.Directory` (evaluating `AddRoleMappingRule` + JIT provisioning into `app.Auth`).

	// Mount SAML 2.0 Assertion Consumer Service (ACS) with JIT provisioning into App.Auth
	m.app.Router.Post("/api/iam/saml/acs", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			XML      string `json:"xml"`
			TenantID string `json:"tenant_id,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		validated, err := m.SAMLProvider.ValidateSAMLResponse([]byte(req.XML), time.Now().UTC())
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnauthorized, map[string]any{"error": err.Error()})
			return
		}
		acct, principal, err := m.JITProvisioner.ProvisionFederatedAccount(r.Context(), auth.FederatedIdentityClaims{
			TenantID:    req.TenantID,
			ProviderKey: "saml:" + validated.Issuer + "|" + validated.SubjectEmail,
			Email:       validated.SubjectEmail,
			DisplayName: validated.SubjectEmail,
			Roles:       validated.GrantedRoles,
			Active:      true,
		}, auth.MethodSAML2)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusForbidden, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"saml_principal": validated,
			"account_id":     acct.ID,
			"security_epoch": acct.SecurityEpoch,
			"roles":          principal.Roles,
		})
	})

	// Mount Directory Sync Reconciler endpoint
	m.app.Router.Post("/api/iam/reconcile", func(w http.ResponseWriter, r *http.Request) {
		if !m.app.requireSystemAdminIfConfigured(w, r, "iam.scim.manage") {
			return
		}
		var req struct {
			Snapshot          []iam.ExternalDirectoryUser `json:"snapshot"`
			DeactivateMissing bool                        `json:"deactivate_missing"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		res, err := m.Directory.ReconcileDirectorySnapshot(req.Snapshot, req.DeactivateMissing)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})

	m.app.Router.Get("/_rawgo/iam/status", func(w http.ResponseWriter, r *http.Request) {
		users, _ := m.Directory.QueryUsers("", 1, 1000)
		groups, _ := m.Directory.QueryGroups("", 1, 1000)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"engine":                          "rawgo-iam-v0.2.0-scim2-saml2-oidfed1-attestation",
			"scim_users":                      users.TotalResults,
			"scim_groups":                     groups.TotalResults,
			"saml_entity":                     m.SAMLProvider.EntityID,
			"openid_federation_supported":     true,
			"oauth_client_attestation_ready":  m.AttestationVerifier != nil,
		})
	})

	if m.FederationServer != nil {
		fedHandler := m.FederationServer.Handler()
		for _, fedPath := range []string{
			"/.well-known/openid-federation",
			"/federation/fetch",
			"/federation/list",
			"/federation/resolve",
			"/federation/trust_mark_status",
		} {
			m.app.Router.Get(fedPath, func(w http.ResponseWriter, r *http.Request) {
				fedHandler.ServeHTTP(w, r)
			})
		}
	}

	if m.AttestationVerifier != nil {
		m.app.Router.Get("/api/iam/attestation/challenge", func(w http.ResponseWriter, _ *http.Request) {
			chal := m.AttestationVerifier.IssueChallenge()
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "challenge": chal})
		})
		m.app.Router.Post("/api/iam/attestation/verify", func(w http.ResponseWriter, r *http.Request) {
			chal := strings.TrimSpace(r.URL.Query().Get("challenge"))
			verified, err := m.AttestationVerifier.VerifyHeaders(r.Header, chal)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "verified": verified})
		})
	}

	m.app.RegisterOperation("iam.directory.reconcile", func(_ context.Context, _ *App, inMap map[string]any) (any, error) {
		rawSnap, _ := json.Marshal(inMap["snapshot"])
		var snap []iam.ExternalDirectoryUser
		_ = json.Unmarshal(rawSnap, &snap)
		deact, _ := inMap["deactivate_missing"].(bool)
		res, err := m.Directory.ReconcileDirectorySnapshot(snap, deact)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"created_users":     res.CreatedUsers,
			"updated_users":     res.UpdatedUsers,
			"deactivated_users": res.DeactivatedUsers,
			"digest_sha256":     strings.TrimSpace(res.DigestSHA256),
		}, nil
	})
}
