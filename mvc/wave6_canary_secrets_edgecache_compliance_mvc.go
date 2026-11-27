package mvc

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/vault"
)

// RegisterWave6PlatformOperations composes standalone RawGo primitives/resilience (progressive canary SLO gate),
// primitives/vault (versioned secret rotation with dual-active grace windows), primitives/proxy (EdgeMicrocache),
// and primitives/journal (tamper-evident SHA-256 + Ed25519 audit checkpoints) onto an MVC App.
func (a *App) RegisterWave6PlatformOperations(
	vaultSvc *vault.Vault,
	microcache *proxy.EdgeMicrocache,
) {
	if a == nil {
		return
	}
	a.RegisterOperation("canary_slo.evaluate", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		pol, _ := input["policy"].(resilience.CanarySLOPolicy)
		obs, _ := input["observation"].(resilience.CanaryObservationWindow)
		return resilience.EvaluateCanarySLOGate(pol, obs), nil
	})
	if vaultSvc != nil {
		a.RegisterOperation("vault_secret.rotate_with_grace", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			tenantID, _ := input["tenant_id"].(string)
			relPath, _ := input["path"].(string)
			keyField, _ := input["field"].(string)
			spec, _ := input["spec"].(vault.SecretRotationSpec)
			now, _ := input["now"].(time.Time)
			meta, _, err := vaultSvc.RotateTenantSecretWithGrace(tenantID, tenantID, relPath, keyField, spec, now)
			return meta, err
		})
	}
	if microcache != nil {
		a.RegisterOperation("edge_cache.configure", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			host, _ := input["host"].(string)
			pol, _ := input["policy"].(proxy.EdgeCachePolicy)
			if err := microcache.SetHostPolicy(pol, host); err != nil {
				return nil, err
			}
			return microcache.Metrics(host), nil
		})
		a.RegisterOperation("edge_cache.purge", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			host, _ := input["host"].(string)
			prefix, _ := input["prefix"].(string)
			return microcache.Purge(host, prefix), nil
		})
	}
	a.RegisterOperation("audit_chain.sign_checkpoint", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		entries, _ := input["entries"].([]journal.ChainedAuditEntry)
		keyID, _ := input["key_id"].(string)
		priv, _ := input["private_key"].(ed25519.PrivateKey)
		now, _ := input["now"].(time.Time)
		return journal.SignAuditCheckpointEd25519(tenantID, entries, keyID, priv, now)
	})
}

// WrapWithEdgeMicrocache wraps any http.Handler (such as App) with a standalone proxy.EdgeMicrocache.
func WrapWithEdgeMicrocache(mc *proxy.EdgeMicrocache, h http.Handler) http.Handler {
	if mc == nil {
		return h
	}
	return mc.Wrap(h)
}
