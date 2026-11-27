// Domain MVC Composition: Cloud Infrastructure, Edge Shield, Passkeys, OIDC, Canary SLOs, Vault Rotation & Adaptive WAF.
package mvc

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/anomaly"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/feature"
	"github.com/ericsonweah/rawgo/primitives/iam"
	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/pm"
	"github.com/ericsonweah/rawgo/primitives/policy"
	"github.com/ericsonweah/rawgo/primitives/proxy"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	"github.com/ericsonweah/rawgo/primitives/sbom"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/servicemesh"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/storage"
	"github.com/ericsonweah/rawgo/primitives/tsdb"
	"github.com/ericsonweah/rawgo/primitives/vault"
	"github.com/ericsonweah/rawgo/primitives/waf"
)

// MountACMEHTTP01ChallengeRoute mounts an RFC 8555 Section 8.3 HTTP-01 challenge responder
// (`/.well-known/acme-challenge/{token}`) on the MVC application's router using primitives/acme.
func (a *App) MountACMEHTTP01ChallengeRoute(mgr *acme.Manager) {
	if a == nil || a.Router == nil || mgr == nil {
		return
	}
	a.Router.Mount("/.well-known/acme-challenge", mgr.HTTP01Handler(http.NotFoundHandler()))
}

// RegisterS3VerifiedBackupOperations wires reusable AWS SigV4 S3 backup verification, replication,
// and SHA-256-verified retrieval operations onto App using primitives/storage.S3Disk.
func (a *App) RegisterS3VerifiedBackupOperations(name string, disk *storage.S3Disk) {
	if a == nil || disk == nil {
		return
	}
	if name == "" {
		name = "s3_backups"
	}
	if a.Health != nil {
		a.Health.Register(name, func(ctx context.Context) error {
			return disk.VerifyBucketAccess(ctx, "health-probes")
		})
	}
	a.RegisterOperation(name+".verify", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
		pref, _ := input["probe_prefix"].(string)
		if pref == "" {
			pref = "probes"
		}
		if err := disk.VerifyBucketAccess(ctx, pref); err != nil {
			return nil, err
		}
		return map[string]any{"verified": true}, nil
	})
	a.RegisterOperation(name+".replicate", func(ctx context.Context, app *App, input map[string]any) (any, error) {
		vpath, _ := input["path"].(string)
		data, _ := input["data"].([]byte)
		shaHex, _ := input["sha256"].(string)
		info, err := disk.PutVerified(ctx, vpath, data, shaHex)
		if err != nil {
			return nil, err
		}
		if app.Events != nil {
			_ = app.Events.Publish(ctx, event.Event{
				Name:    name + ".replicated",
				Source:  "storage",
				Payload: info,
			})
		}
		return info, nil
	})
	a.RegisterOperation(name+".fetch_verified", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
		vpath, _ := input["path"].(string)
		shaHex, _ := input["sha256"].(string)
		raw, info, err := disk.GetVerified(ctx, vpath, shaHex)
		if err != nil {
			return nil, err
		}
		return map[string]any{"bytes": raw, "info": info}, nil
	})
}

// RegisterWave4PlatformOperations composes standalone RawGo primitives/auth (Passkey management & WebAuthn),
// primitives/proxy (EdgeShield), primitives/pm (bounded OneShotTask), and primitives/observe
// (SyntheticProbes + bearer-authenticated OpenMetrics) onto an MVC App through their public APIs.
func (a *App) RegisterWave4PlatformOperations(
	authSvc *auth.Authenticator,
	shield *proxy.EdgeShield,
	metricsBearerVerifier func(rawToken string) bool,
) {
	if a == nil {
		return
	}
	if a.Router != nil && a.Metrics != nil {
		a.Router.Handle(http.MethodGet, "/metrics/openmetrics", observe.OpenMetricsHandler(a.Metrics, metricsBearerVerifier))
	}
	if shield != nil {
		a.RegisterOperation("edge_shield.configure", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			host, _ := input["host"].(string)
			pol, _ := input["policy"].(proxy.EdgeShieldPolicy)
			if err := shield.SetHostPolicy(pol, host); err != nil {
				return nil, err
			}
			return shield.Metrics(host), nil
		})
	}
	if authSvc != nil {
		a.RegisterOperation("passkeys.begin_login", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
			cond, _ := input["conditional"].(bool)
			return authSvc.BeginPasskeyLogin(ctx, auth.PasskeyLoginOptions{
				ConditionalMediation: cond,
			})
		})
	}
	a.RegisterOperation("release_task.exec", func(ctx context.Context, app *App, input map[string]any) (any, error) {
		cmdStr, _ := input["command"].(string)
		args, _ := input["args"].([]string)
		workDir, _ := input["working_dir"].(string)
		envMap, _ := input["env"].(map[string]string)
		timeout, _ := input["timeout"].(time.Duration)
		res, err := pm.RunOneShotTask(ctx, pm.OneShotSpec{
			Command:    cmdStr,
			Args:       args,
			WorkingDir: workDir,
			Env:        envMap,
			Timeout:    timeout,
		})
		if err != nil {
			return nil, err
		}
		if app.Events != nil {
			_ = app.Events.Publish(ctx, event.Event{
				Name:    "release_task.completed",
				Source:  "pm",
				Payload: res,
			})
		}
		return res, nil
	})
	a.RegisterOperation("uptime_probe.run", func(ctx context.Context, app *App, input map[string]any) (any, error) {
		target, _ := input["target"].(observe.SyntheticProbeTarget)
		res := observe.RunSyntheticProbe(ctx, target)
		if app.Metrics != nil && target.ID != "" {
			observe.RecordSyntheticProbeMetrics(app.Metrics, target.ID, res)
		}
		return res, nil
	})
}

// WrapWithEdgeShield wraps any http.Handler (such as App) with a standalone proxy.EdgeShield.
func WrapWithEdgeShield(shield *proxy.EdgeShield, h http.Handler) http.Handler {
	if shield == nil {
		return h
	}
	return shield.Wrap(h)
}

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

// RegisterWave7AutonomousGovernance composes standalone RawGo primitives/feature (signed feature flags),
// primitives/policy (change-freeze & 4-eyes quorum guardrails), primitives/discovery (host pool drain & circuit ejection),
// and primitives/tsdb + primitives/anomaly (Gorilla time-series rollups & streaming EWMA/MAD anomaly scoring) onto an MVC App.
func (a *App) RegisterWave7AutonomousGovernance(
	flagsEng *feature.Engine,
	poolCoord *discovery.HostPoolCoordinator,
	tsEng *tsdb.Engine,
) {
	if a == nil {
		return
	}
	if flagsEng != nil {
		a.RegisterOperation("feature_flags.evaluate_batch", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			keys, _ := input["keys"].([]string)
			evalCtx, _ := input["context"].(feature.EvalContext)
			return flagsEng.EvaluateBatch(keys, evalCtx), nil
		})
	}
	a.RegisterOperation("guardrail.evaluate_gate", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		pol, _ := input["policy"].(policy.EnvironmentGuardrailPolicy)
		req, _ := input["request"].(policy.GuardrailGateContext)
		return policy.EvaluateGuardrailGate(pol, req), nil
	})
	if poolCoord != nil {
		a.RegisterOperation("host_pool.select_eligible", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			candidates, _ := input["candidates"].([]string)
			now, _ := input["now"].(time.Time)
			eligible, states := poolCoord.SelectEligibleNodes(candidates, now)
			return map[string]any{
				"eligible": eligible,
				"states":   states,
			}, nil
		})
	}
	a.RegisterOperation("telemetry.evaluate_anomaly", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		metric, _ := input["metric"].(string)
		samples, _ := input["samples"].([]anomaly.MetricSamplePoint)
		zWarn, _ := input["z_warn"].(float64)
		zCrit, _ := input["z_crit"].(float64)
		if tsEng != nil && len(samples) > 0 {
			last := samples[len(samples)-1]
			_ = tsEng.Ingest(metric, map[string]string{"source": "mvc"}, last.Timestamp.UnixMilli(), last.Value)
		}
		return anomaly.EvaluateMetricWindow(metric, samples, zWarn, zCrit), nil
	})
}

// RegisterWave8AutonomousRuntime composes standalone RawGo primitives/proxy (shadow/dark-traffic diff mirroring),
// primitives/scheduler (leased single-runner cron jobs), primitives/servicemesh (SPIFFE mTLS workload SVIDs),
// and primitives/payment (FinOps showback ledgers & burn-rate quota alerts) onto an MVC App.
func (a *App) RegisterWave8AutonomousRuntime(
	shadowReg *proxy.HostShadowDiffRegistry,
	cronDisp *scheduler.LeasedCronDispatcher,
) {
	if a == nil {
		return
	}
	if shadowReg != nil {
		a.RegisterOperation("shadow_mirror.metrics", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			host, _ := input["host"].(string)
			return shadowReg.HostMetrics(host), nil
		})
	}
	if cronDisp != nil {
		a.RegisterOperation("workload_cron.preview_and_claim", func(ctx context.Context, _ *App, input map[string]any) (any, error) {
			jobID, _ := input["job_id"].(string)
			expr, _ := input["expression"].(string)
			tz, _ := input["time_zone"].(string)
			after, _ := input["after"].(time.Time)
			runs, canon, err := scheduler.ValidateAndPreviewCron(expr, tz, after, 3)
			if err != nil {
				return nil, err
			}
			var tok scheduler.LeaseToken
			var claimed bool
			if len(runs) > 0 && jobID != "" {
				tok, claimed, err = cronDisp.ClaimSlot(ctx, jobID, runs[0], 30*time.Second)
				if err != nil {
					return nil, err
				}
			}
			return map[string]any{
				"canonical_expr": canon,
				"next_runs":      runs,
				"claimed":        claimed,
				"fencing_token":  tok.FencingToken,
			}, nil
		})
	}
	a.RegisterOperation("mesh_identity.issue_svid", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		ca, _ := input["ca"].(servicemesh.MeshTrustCA)
		envID, _ := input["env_id"].(string)
		svcSlug, _ := input["service_slug"].(string)
		ttl, _ := input["ttl"].(time.Duration)
		now, _ := input["now"].(time.Time)
		return servicemesh.IssueWorkloadSVID(ca, envID, svcSlug, ttl, now)
	})
	a.RegisterOperation("finops.evaluate_burn", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["budget"].(payment.FinOpsBudgetSpec)
		rates, _ := input["rates"].(payment.FinOpsRateCard)
		usage, _ := input["usage"].([]payment.FinOpsUsageRecord)
		now, _ := input["now"].(time.Time)
		return payment.EvaluateFinOpsBurn(spec, rates, usage, now), nil
	})
}

// RegisterWave9DefenseAndGovernanceRuntime composes standalone RawGo primitives/waf (OWASP-core edge WAF),
// primitives/resilience (adaptive circuit breakers, bulkheads & outlier ejection),
// primitives/sql (pre-cutover schema migration checksum & hazard gate), and
// primitives/iam (Just-In-Time ephemeral privilege leases) onto an MVC App.
func (a *App) RegisterWave9DefenseAndGovernanceRuntime(
	wafReg *waf.HostWAFRegistry,
	resReg *resilience.HostResilienceRegistry,
) {
	if a == nil {
		return
	}
	if wafReg != nil {
		a.RegisterOperation("edge_waf.metrics", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			host, _ := input["host"].(string)
			return wafReg.HostMetrics(host), nil
		})
	}
	if resReg != nil {
		a.RegisterOperation("edge_resilience.metrics", func(_ context.Context, _ *App, input map[string]any) (any, error) {
			host, _ := input["host"].(string)
			return resReg.HostMetrics(host), nil
		})
	}
	a.RegisterOperation("schema_migration.evaluate_gate", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		specs, _ := input["specs"].([]rawsql.SchemaMigrationSpec)
		applied, _ := input["applied"].([]rawsql.AppliedMigrationRecord)
		return rawsql.EvaluatePreCutoverMigrationGate(specs, applied), nil
	})
	a.RegisterOperation("iam_jit.issue_and_verify", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		spec, _ := input["spec"].(iam.JITGrantSpec)
		secret, _ := input["secret"].([]byte)
		approver, _ := input["approver"].(string)
		now, _ := input["now"].(time.Time)
		lease, err := iam.NewJITGrant(spec, secret, now)
		if err != nil {
			return nil, err
		}
		if lease.Status == "pending_approval" && approver != "" {
			lease, err = iam.ApproveAndMintJITLease(lease, approver, secret, now)
			if err != nil {
				return nil, err
			}
		}
		if lease.Token != "" {
			if _, err := iam.VerifyJITCapabilityToken(lease.Token, secret, nil, now); err != nil {
				return nil, err
			}
		}
		return lease, nil
	})
}
