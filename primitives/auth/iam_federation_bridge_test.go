package auth

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestJITProvisionerFederatedProvisionAndSCIMDeprovisionEpochBump(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	jit := NewJITProvisioner(store)

	acct, principal, err := jit.ProvisionFederatedAccount(ctx, FederatedIdentityClaims{
		TenantID:    "acme-corp",
		ProviderKey: "saml:https://idp.okta.internal|diana",
		Email:       "diana@acme.internal",
		DisplayName: "Diana Prince",
		Roles:       []string{"sre.lead", "security.auditor"},
		Attributes:  map[string]string{"department": "Reliability"},
		Active:      true,
	}, MethodSAML2)
	if err != nil {
		t.Fatalf("ProvisionFederatedAccount: %v", err)
	}
	if acct.SecurityEpoch != 1 || principal == nil || !slices.Contains(principal.Roles, "sre.lead") {
		t.Fatalf("unexpected provisioned account/principal: acct=%+v principal=%+v", acct, principal)
	}

	// Deprovisioning via SCIM must disable the account and bump SecurityEpoch from 1 -> 2
	disabledAcct, err := jit.DeprovisionSCIMAccount(ctx, "acme-corp", "diana@acme.internal")
	if err != nil {
		t.Fatalf("DeprovisionSCIMAccount: %v", err)
	}
	if disabledAcct.Status != StatusDisabled || disabledAcct.SecurityEpoch != 2 {
		t.Fatalf("expected StatusDisabled and SecurityEpoch=2, got status=%q epoch=%d", disabledAcct.Status, disabledAcct.SecurityEpoch)
	}

	// Subsequent federated login while inactive must return ErrAccountDisabled
	_, _, err = jit.ProvisionFederatedAccount(ctx, FederatedIdentityClaims{
		TenantID: "acme-corp",
		Email:    "diana@acme.internal",
		Active:   false,
	}, MethodSCIM)
	if !errors.Is(err, ErrAccountDisabled) {
		t.Fatalf("expected ErrAccountDisabled for inactive SCIM account, got %v", err)
	}
}
