package mvc

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
)

// AccessSubjectFromContext resolves an access.Subject from ctx using the following precedence:
//  1. Explicit access.Subject attached via access.WithSubject.
//  2. Authenticated *auth.Principal from rawgo-auth (preserving TenantID, Roles, Permissions, Scopes,
//     API-key scope constraints, AssuranceLevel, and Metadata).
//  3. Authenticated *security.Principal from rawgo-security.
//  4. Active authenticated session UserID from rawgo-session.
func AccessSubjectFromContext(ctx context.Context) (access.Subject, bool) {
	if ctx == nil {
		return access.Subject{}, false
	}
	if subj, ok := access.SubjectFromContext(ctx); ok {
		return subj, true
	}
	if ap, ok := auth.PrincipalFromContext(ctx); ok && ap != nil && strings.TrimSpace(ap.AccountID) != "" {
		attrs := make(map[string]string, len(ap.Attributes)+3)
		if ap.Attributes != nil {
			maps.Copy(attrs, ap.Attributes)
		}
		if ap.Assurance != "" {
			attrs["assurance"] = string(ap.Assurance)
		}
		if ap.Method != "" {
			attrs["auth_method"] = string(ap.Method)
		}
		if ap.Email != "" {
			attrs["email"] = ap.Email
		}
		return access.Subject{
			ID:                ap.AccountID,
			TenantID:          access.NormalizeTenant(ap.TenantID),
			Roles:             slices.Clone(ap.Roles),
			Permissions:       slices.Clone(ap.Permissions),
			Scopes:            slices.Clone(ap.Scopes),
			ConstrainByScopes: ap.Method == auth.MethodAPIKey && len(ap.Scopes) > 0,
			Attributes:        attrs,
		}, true
	}
	if sp, ok := security.PrincipalFromContext(ctx); ok && sp != nil && strings.TrimSpace(sp.ID) != "" {
		attrs := make(map[string]string, 2)
		if sp.Username != "" {
			attrs["username"] = sp.Username
		}
		if sp.Email != "" {
			attrs["email"] = sp.Email
		}
		return access.Subject{
			ID:         sp.ID,
			TenantID:   access.DefaultTenantID,
			Roles:      slices.Clone(sp.Roles),
			Attributes: attrs,
		}, true
	}
	if sess := session.FromContext(ctx); sess != nil && strings.TrimSpace(sess.UserID()) != "" {
		return access.Subject{
			ID:       strings.TrimSpace(sess.UserID()),
			TenantID: access.DefaultTenantID,
		}, true
	}
	return access.Subject{}, false
}

// AccessSubject extracts the resolved access.Subject from r.Context().
func (app *App) AccessSubject(r *http.Request) (access.Subject, bool) {
	if r == nil {
		return access.Subject{}, false
	}
	return AccessSubjectFromContext(r.Context())
}

// EvaluateAccess evaluates whether the Subject in ctx is permitted to perform action on res.
func (app *App) EvaluateAccess(ctx context.Context, action string, res access.Resource) access.Decision {
	subj, _ := AccessSubjectFromContext(ctx)
	return app.Access.Evaluate(ctx, access.Request{
		Subject:  subj,
		Action:   action,
		Resource: res,
		TenantID: res.TenantID,
		Scope:    res.Scope,
	})
}

// CanAccess reports whether the Subject in ctx is permitted to perform action on res.
func (app *App) CanAccess(ctx context.Context, action string, res access.Resource) bool {
	return app.EvaluateAccess(ctx, action, res).Allowed
}

// AuthorizeAccess returns nil if the Subject in ctx is permitted to perform action on res,
// or a descriptive sentinel error from rawgo-access when denied.
func (app *App) AuthorizeAccess(ctx context.Context, action string, res access.Resource) error {
	subj, _ := AccessSubjectFromContext(ctx)
	return app.Access.Authorize(ctx, access.Request{
		Subject:  subj,
		Action:   action,
		Resource: res,
		TenantID: res.TenantID,
		Scope:    res.Scope,
	})
}

// RequireAccess returns HTTP middleware that bridges MVC's authenticated identity into
// rawgo-access and enforces that the caller is authorized for action on the extracted Resource.
func (app *App) RequireAccess(action string, resourceExtractor func(r *http.Request) (access.Resource, error)) func(http.Handler) http.Handler {
	bridge := access.SubjectMiddleware(func(r *http.Request) (access.Subject, bool) {
		return AccessSubjectFromContext(r.Context())
	})
	guard := access.RequireActionMiddleware(app.Access, action, resourceExtractor)
	return func(next http.Handler) http.Handler {
		return bridge(guard(next))
	}
}

// RequireAccessAdmin returns HTTP middleware protecting administrative policy/role endpoints.
func (app *App) RequireAccessAdmin(adminAction string) func(http.Handler) http.Handler {
	bridge := access.SubjectMiddleware(func(r *http.Request) (access.Subject, bool) {
		return AccessSubjectFromContext(r.Context())
	})
	guard := access.RequireAdminMiddleware(app.Access, adminAction)
	return func(next http.Handler) http.Handler {
		return bridge(guard(next))
	}
}

// ExecuteAuthorizedOperation enforces rawgo-access authorization for action on res before
// executing the named MVC business operation. This guarantees identical authorization semantics
// whether invoked from an HTTP controller, a CLI command, or a background queue worker.
func (app *App) ExecuteAuthorizedOperation(ctx context.Context, name, action string, res access.Resource, input map[string]any) (any, error) {
	subj, _ := AccessSubjectFromContext(ctx)
	var out any
	err := app.AccessGuard.Execute(ctx, access.Request{
		Subject:  subj,
		Action:   action,
		Resource: res,
		TenantID: res.TenantID,
		Scope:    res.Scope,
	}, func(execCtx context.Context, _ access.Decision) error {
		var opErr error
		out, opErr = app.ExecuteOperation(execCtx, name, input)
		return opErr
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RegisterAccessCaveat registers a typed parameterized Zanzibar CaveatDefinition on app.Access.
func (app *App) RegisterAccessCaveat(def access.CaveatDefinition) error {
	if app == nil || app.Access == nil {
		return access.ErrInvalidInput
	}
	return app.Access.RegisterCaveat(def)
}

// EvaluateAccessWithEnv evaluates whether the Subject in ctx is permitted to perform action on res
// under the supplied runtime caveat environment attributes.
func (app *App) EvaluateAccessWithEnv(ctx context.Context, action string, res access.Resource, env map[string]any) access.Decision {
	subj, _ := AccessSubjectFromContext(ctx)
	return app.Access.Evaluate(ctx, access.Request{
		Subject:     subj,
		Action:      action,
		Resource:    res,
		TenantID:    res.TenantID,
		Scope:       res.Scope,
		Environment: env,
	})
}

// LookupAccessibleResources executes a reverse Zanzibar LookupResources query for the Subject in ctx.
func (app *App) LookupAccessibleResources(ctx context.Context, action, resourceType string, env map[string]any, limit int, cursor string) (access.LookupResourcesPage, error) {
	subj, _ := AccessSubjectFromContext(ctx)
	return app.Access.LookupResources(ctx, access.LookupResourcesRequest{
		TenantID:     subj.TenantID,
		Subject:      subj,
		Action:       action,
		ResourceType: resourceType,
		Context:      env,
		Limit:        limit,
		Cursor:       cursor,
	})
}

// LookupResourceSubjects executes a reverse Zanzibar LookupSubjects query for res and relation.
func (app *App) LookupResourceSubjects(ctx context.Context, res access.Resource, relation, subjectType string, env map[string]any) (access.LookupSubjectsResult, error) {
	return app.Access.LookupSubjects(ctx, access.LookupSubjectsRequest{
		TenantID:    res.TenantID,
		Resource:    res,
		Relation:    relation,
		SubjectType: subjectType,
		Context:     env,
	})
}

