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

// IAMManager integrates `github.com/ericsonweah/rawgo/primitives/iam` (SCIM 2.0 Provisioning, SAML 2.0 Federation & JIT Role Mapping)
// with `App.Auth` (`auth.JITProvisioner`) and `App.Router`.
type IAMManager struct {
	app            *App
	Directory      *iam.SCIMDirectory
	SAMLProvider   *iam.SAMLServiceProvider
	JITProvisioner *auth.JITProvisioner
	SAMLSigningKey ed25519.PrivateKey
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

	mgr := &IAMManager{
		app:            a,
		Directory:      dir,
		SAMLProvider:   sp,
		JITProvisioner: jit,
		SAMLSigningKey: edPriv,
	}
	a.IAM = mgr
	mgr.registerRoutesAndOperations()
	return nil
}

func (m *IAMManager) registerRoutesAndOperations() {
	if m.app == nil || m.app.Router == nil {
		return
	}
	rawSCIMHandler := m.Directory.Handler()
	scimHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !m.app.requireSystemAdminIfConfigured(w, r, "iam.scim.manage") {
			return
		}
		rawSCIMHandler.ServeHTTP(w, r)
	})

	// Mount RFC 7644 SCIM 2.0 endpoints
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete} {
		m.app.Router.Handle(method, "/scim/v2/ServiceProviderConfig", scimHandler)
		m.app.Router.Handle(method, "/scim/v2/Users", scimHandler)
		m.app.Router.Handle(method, "/scim/v2/Users/:id", scimHandler)
		m.app.Router.Handle(method, "/scim/v2/Groups", scimHandler)
		m.app.Router.Handle(method, "/scim/v2/Groups/:id", scimHandler)
		m.app.Router.Handle(method, "/scim/v2/Bulk", scimHandler)
	}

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
			"engine":      "rawgo-iam-scim2-saml2-jit",
			"scim_users":  users.TotalResults,
			"scim_groups": groups.TotalResults,
			"saml_entity": m.SAMLProvider.EntityID,
		})
	})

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
