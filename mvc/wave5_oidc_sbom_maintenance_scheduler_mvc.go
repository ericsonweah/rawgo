package mvc

import (
	"context"
	"crypto/ed25519"
	"time"

	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
)

// RegisterWave5PlatformOperations composes standalone RawGo primitives/auth (OIDC discovery & JIT role mapping),
// primitives/sbom (release SBOM + DSSE SLSA v1.0 admission verification), primitives/proxy (EdgeShield maintenance curtain),
// and primitives/scheduler (deterministic retention pruning) onto an MVC App through their public APIs.
func (a *App) RegisterWave5PlatformOperations(
	authSvc *auth.Authenticator,
	shield *proxy.EdgeShield,
) {
	if a == nil {
		return
	}
	if authSvc != nil {
		a.RegisterOperation("oidc_sso.begin", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
			cfg, _ := input["config"].(auth.DiscoveredOIDCFlowConfig)
			tenantID, _ := input["tenant_id"].(string)
			returnURL, _ := input["return_url"].(string)
			req, _, err := authSvc.BeginDiscoveredOIDCFlow(ctx, cfg, tenantID, returnURL)
			return req, err
		})
		a.RegisterOperation("oidc_sso.evaluate_jit", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			claims, _ := input["claims"].(*auth.OIDCEnterpriseClaims)
			pol, _ := input["policy"].(auth.OIDCJITRolePolicy)
			return auth.EvaluateOIDCJITRoleMapping(claims, pol)
		})
	}
	a.RegisterOperation("sbom.verify_admission", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		pub, _ := input["trusted_public_key"].(ed25519.PublicKey)
		builders, _ := input["allowed_builders"].([]string)
		requireZero, _ := input["require_zero_third_party"].(bool)
		env, _ := input["dsse_envelope"].(sbom.DSSEEnvelope)
		inv, _ := input["inventory"].(sbom.Inventory)
		digests, _ := input["artifact_digests"].(map[string]string)
		return sbom.VerifyReleaseAdmission(sbom.AdmissionPolicy{
			TrustedPublicKey:          pub,
			AllowedBuilders:           builders,
			RequireZeroThirdPartyDeps: requireZero,
		}, env, inv, digests)
	})
	if shield != nil {
		a.RegisterOperation("maintenance_curtain.configure", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			host, _ := input["host"].(string)
			pol, _ := input["policy"].(proxy.EdgeShieldPolicy)
			if err := shield.SetHostPolicy(pol, host); err != nil {
				return nil, err
			}
			return shield.Metrics(host), nil
		})
	}
	a.RegisterOperation("retention.evaluate", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		now, _ := input["now"].(time.Time)
		candidates, _ := input["candidates"].([]scheduler.RetentionCandidate)
		pol, _ := input["policy"].(scheduler.RetentionPolicy)
		return scheduler.EvaluateRetentionPolicy(now, candidates, pol), nil
	})
}
