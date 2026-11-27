package billing_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/billing"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/payment"
)

func TestCommercialQuotasGraceWindowAndIdempotentSandbox(t *testing.T) {
	svc, err := billing.New(billing.Options{
		CatalogPath: "../../config/commercial.v1.json",
	})
	if err != nil {
		t.Fatalf("billing.New: %v", err)
	}

	if _, err := svc.ResolvePlan("nonexistent-tier"); !errors.Is(err, billing.ErrUnknownPlan) {
		t.Fatalf("expected ErrUnknownPlan, got %v", err)
	}

	starter, err := svc.ResolvePlan("starter")
	if err != nil || starter.FrameworksAllowed != "all_8_first_principle_frameworks" {
		t.Fatalf("unexpected starter plan: %+v err=%v", starter, err)
	}

	now := time.Now().UTC()
	future := now.Add(2 * time.Hour)
	past := now.Add(-2 * time.Hour)

	orgGraceActive := domain.Organization{
		OrgID:            "org_grace_ok",
		PlanCode:         "starter",
		EntitlementState: domain.EntitlementPastDueGrace,
		GraceUntil:       &future,
	}
	if err := svc.CheckMutationEntitlement(orgGraceActive, now); err != nil {
		t.Fatalf("expected past-due org within grace window to allow mutations, got %v", err)
	}

	orgGraceElapsed := domain.Organization{
		OrgID:            "org_grace_expired",
		PlanCode:         "starter",
		EntitlementState: domain.EntitlementPastDueGrace,
		GraceUntil:       &past,
	}
	if err := svc.CheckMutationEntitlement(orgGraceElapsed, now); !errors.Is(err, billing.ErrEntitlementExpired) {
		t.Fatalf("expected elapsed grace window to return ErrEntitlementExpired, got %v", err)
	}

	if err := svc.CheckResourceQuota(orgGraceActive, "server", starter.IncludedServers); !errors.Is(err, billing.ErrPlanLimitReached) {
		t.Fatalf("expected ErrPlanLimitReached at IncludedServers boundary (%d), got %v", starter.IncludedServers, err)
	}
	if err := svc.CheckResourceQuota(orgGraceActive, "server", starter.IncludedServers-1); err != nil {
		t.Fatalf("expected quota below boundary to pass, got %v", err)
	}

	// Idempotent subscription charges must return identical PaymentRecord ID
	ctx := context.Background()
	_, pay1, err := svc.SubscribeSandbox(ctx, orgGraceActive, "starter", "pm_tok_visa", "idem-sub-edge-1")
	if err != nil {
		t.Fatalf("SubscribeSandbox 1: %v", err)
	}
	_, pay2, err := svc.SubscribeSandbox(ctx, orgGraceActive, "starter", "pm_tok_visa", "idem-sub-edge-1")
	if err != nil || pay2.ID != pay1.ID {
		t.Fatalf("expected idempotent payment replay (%s), got %+v err=%v", pay1.ID, pay2, err)
	}

	if _, _, err := svc.SubscribeSandbox(ctx, orgGraceActive, "starter", "4242424242424242", "idem-pan"); !errors.Is(err, payment.ErrPanOrCvvForbidden) {
		t.Fatalf("expected Luhn PAN rejection, got %v", err)
	}
}
