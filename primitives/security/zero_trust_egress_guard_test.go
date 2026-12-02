package security

import (
	"context"
	"testing"
)

func TestZeroTrustEgressRegistryAllowlistWildcardAndMetadataBlock(t *testing.T) {
	ctx := context.Background()
	reg := NewZeroTrustEgressRegistry()
	if _, err := reg.SetPolicy(HostEgressFirewallPolicy{
		ScopeID:              "env_prod",
		Enabled:              true,
		Mode:                 "enforce",
		AllowedDomains:       []string{"api.stripe.com", "*.github.com"},
		AllowedPorts:         []int{443},
		DeniedCIDRs:          []string{"198.51.100.0/24"},
		BlockPrivateMetadata: true,
	}); err != nil {
		t.Fatalf("SetPolicy: %v", err)
	}

	okStripe := reg.EvaluateDestination(ctx, "env_prod", "https://api.stripe.com/v1/charges", false)
	if !okStripe.Allowed || okStripe.Action != "allowed" {
		t.Fatalf("expected api.stripe.com:443 allowed, got %+v", okStripe)
	}

	okWild := reg.EvaluateDestination(ctx, "env_prod", "https://uploads.github.com/repos", false)
	if !okWild.Allowed {
		t.Fatalf("expected *.github.com wildcard allowed, got %+v", okWild)
	}

	denyExfil := reg.EvaluateDestination(ctx, "env_prod", "https://evil-exfil.example.net/drop", false)
	if denyExfil.Allowed || denyExfil.MatchedRule != "dns_allowlist_miss" {
		t.Fatalf("expected unlisted domain blocked, got %+v", denyExfil)
	}

	denyMeta := reg.EvaluateDestination(ctx, "env_prod", "http://169.254.169.254:443/latest/meta-data/", false)
	if denyMeta.Allowed || denyMeta.MatchedRule != "cloud_metadata_ssrf" {
		t.Fatalf("expected AWS/cloud metadata IP blocked, got %+v", denyMeta)
	}

	denyMapped := reg.EvaluateDestination(ctx, "env_prod", "https://[::ffff:127.0.0.1]:443/admin", false)
	if denyMapped.Allowed {
		t.Fatalf("expected IPv4-mapped IPv6 loopback blocked, got %+v", denyMapped)
	}

	m := reg.ScopeMetrics("env_prod")
	if m.AllowedCount != 2 || m.BlockedCount != 3 || m.MetadataBlockedCount != 2 {
		t.Fatalf("unexpected egress metrics: %+v", m)
	}
}
