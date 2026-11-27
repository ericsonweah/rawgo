// Package billing implements RawXForge's commercial plan catalog, sandbox subscription
// workflows, signed webhook reconciliation, multi-framework entitlement checks, and
// non-destructive expired-entitlement policy atop primitives/payment.
package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/payment"
)

var (
	ErrUnknownPlan        = errors.New("billing: unknown subscription plan code")
	ErrEntitlementExpired = errors.New("billing: subscription entitlement expired; read, backup download, and offboarding export remain available while new mutations require renewal")
	ErrPlanLimitReached   = errors.New("billing: organization plan limit reached")
	ErrLiveChargeBlocked  = errors.New("billing: live payment charges are disabled in unpublished mode")
)

// PlanSpec defines a versioned RawXForge control-plane subscription tier.
type PlanSpec struct {
	Code               string   `json:"code"`
	Name               string   `json:"name"`
	MonthlyAmountMinor int64    `json:"monthly_amount_minor"`
	IncludedServers    int      `json:"included_servers"`
	IncludedProjects   int      `json:"included_projects"`
	IncludedEnvs       int      `json:"included_environments"`
	FrameworksAllowed  string   `json:"frameworks_allowed"`
	Features           []string `json:"features"`
}

// CommercialCatalog models config/commercial.v1.json.
type CommercialCatalog struct {
	SchemaVersion            string     `json:"schema_version"`
	Product                  string     `json:"product"`
	Vendor                   string     `json:"vendor"`
	Currency                 string     `json:"currency"`
	BillingMode              string     `json:"billing_mode"`
	CustomerCloudCostNote    string     `json:"customer_cloud_cost_note"`
	ExpiredEntitlementPolicy string     `json:"expired_entitlement_policy"`
	GracePeriodHours         int        `json:"grace_period_hours"`
	Plans                    []PlanSpec `json:"plans"`
}

// Service coordinates RawXForge subscription entitlements and sandbox payment flows.
type Service struct {
	mu            sync.RWMutex
	catalog       CommercialCatalog
	payEngine     *payment.Engine
	detProvider   *payment.DeterministicProvider
	webhookSecret []byte
	merchantID    string
}

// Options configures the commercial billing Service.
type Options struct {
	CatalogPath   string
	WebhookSecret []byte
}

// New initializes the commercial Service in strict sandbox mode (zero live charges).
func New(opts Options) (*Service, error) {
	cat, err := loadCatalog(opts.CatalogPath)
	if err != nil {
		return nil, err
	}
	whSecret := opts.WebhookSecret
	if len(whSecret) == 0 {
		whSecret = []byte("whsec_rawxforge_sandbox_default_secret")
	}

	det := payment.NewDeterministicProvider("deterministic")
	merchID := "merch_fpl_rawxforge_sandbox"
	acct := payment.MerchantAccount{
		MerchantID:     merchID,
		TenantID:       "fpl_platform",
		ProviderName:   "deterministic",
		Environment:    payment.EnvSandbox,
		SecretKey:      "sk_test_rawxforge_sandbox_only",
		FeeRateBPS:     290,
		FixedFeeMinor:  30,
		WebhookSecrets: [][]byte{whSecret},
	}

	eng, err := payment.NewEngine(payment.EngineConfig{
		Store:              payment.NewMemoryStore(),
		Providers:          []payment.Provider{det},
		Merchants:          []payment.MerchantAccount{acct},
		AllowedReturnHosts: []string{"localhost", "127.0.0.1"},
	})
	if err != nil {
		return nil, err
	}

	return &Service{
		catalog:       cat,
		payEngine:     eng,
		detProvider:   det,
		webhookSecret: append([]byte(nil), whSecret...),
		merchantID:    merchID,
	}, nil
}

func loadCatalog(path string) (CommercialCatalog, error) {
	if strings.TrimSpace(path) != "" {
		if raw, err := os.ReadFile(path); err == nil {
			var cat CommercialCatalog
			if jerr := json.Unmarshal(raw, &cat); jerr != nil {
				return CommercialCatalog{}, jerr
			}
			return cat, nil
		}
	}
	return CommercialCatalog{
		SchemaVersion:            "rawxforge.commercial/v1",
		Product:                  "RawXForge",
		Vendor:                   "FIRST PRINCIPLE LAB, LLC",
		Currency:                 "USD",
		BillingMode:              "sandbox_only",
		CustomerCloudCostNote:    "RawXForge bills only for control-plane management. Customers pay their chosen cloud/VPS providers directly for server, bandwidth, and storage resources.",
		ExpiredEntitlementPolicy: "read_and_export_only_running_workloads_untouched",
		GracePeriodHours:         72,
		Plans: []PlanSpec{
			{
				Code:               "starter",
				Name:               "Starter",
				MonthlyAmountMinor: 1900,
				IncludedServers:    3,
				IncludedProjects:   5,
				IncludedEnvs:       10,
				FrameworksAllowed:  "all_8_first_principle_frameworks",
				Features:           []string{"All 8 frameworks", "BYOS & DigitalOcean", "Automated TLS & backups", "Full offboarding export"},
			},
			{
				Code:               "growth",
				Name:               "Growth",
				MonthlyAmountMinor: 4900,
				IncludedServers:    15,
				IncludedProjects:   25,
				IncludedEnvs:       60,
				FrameworksAllowed:  "all_8_first_principle_frameworks",
				Features:           []string{"Multi-member RBAC", "Multi-framework projects", "Disposable restore checks"},
			},
			{
				Code:               "scale",
				Name:               "Scale",
				MonthlyAmountMinor: 14900,
				IncludedServers:    100,
				IncludedProjects:   200,
				IncludedEnvs:       500,
				FrameworksAllowed:  "all_8_first_principle_frameworks",
				Features:           []string{"100 servers", "Priority queue leases", "Audit export"},
			},
		},
	}, nil
}

// Catalog returns a copy of the commercial plan catalog and cost-separation notice.
func (s *Service) Catalog() CommercialCatalog {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.catalog
}

// ResolvePlan looks up a PlanSpec by code.
func (s *Service) ResolvePlan(code string) (PlanSpec, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	clean := strings.ToLower(strings.TrimSpace(code))
	for _, p := range s.catalog.Plans {
		if strings.ToLower(p.Code) == clean {
			return p, nil
		}
	}
	return PlanSpec{}, fmt.Errorf("%w: %q", ErrUnknownPlan, code)
}

// CheckMutationEntitlement enforces that expired subscriptions enter read/export-only mode
// without ever stopping or deleting already running customer workloads.
func (s *Service) CheckMutationEntitlement(org domain.Organization, now time.Time) error {
	switch org.EntitlementState {
	case domain.EntitlementActive, domain.EntitlementSandbox:
		return nil
	case domain.EntitlementPastDueGrace:
		if org.GraceUntil != nil && now.After(*org.GraceUntil) {
			return ErrEntitlementExpired
		}
		return nil
	case domain.EntitlementExpiredReadExport:
		return ErrEntitlementExpired
	default:
		return ErrEntitlementExpired
	}
}

// CheckResourceQuota verifies an Organization's current server/project/environment count against its plan.
func (s *Service) CheckResourceQuota(org domain.Organization, kind string, currentCount int) error {
	plan, err := s.ResolvePlan(org.PlanCode)
	if err != nil {
		plan, _ = s.ResolvePlan("starter")
	}
	switch kind {
	case "server":
		if plan.IncludedServers > 0 && currentCount >= plan.IncludedServers {
			return fmt.Errorf("%w: plan %s allows up to %d servers (current: %d)", ErrPlanLimitReached, plan.Name, plan.IncludedServers, currentCount)
		}
	case "project":
		if plan.IncludedProjects > 0 && currentCount >= plan.IncludedProjects {
			return fmt.Errorf("%w: plan %s allows up to %d projects (current: %d)", ErrPlanLimitReached, plan.Name, plan.IncludedProjects, currentCount)
		}
	case "environment":
		if plan.IncludedEnvs > 0 && currentCount >= plan.IncludedEnvs {
			return fmt.Errorf("%w: plan %s allows up to %d environments (current: %d)", ErrPlanLimitReached, plan.Name, plan.IncludedEnvs, currentCount)
		}
	}
	return nil
}

// SubscribeSandbox executes an idempotent sandbox subscription charge via primitives/payment
// (never touching live payment rails) and returns the updated SubscriptionRecord.
func (s *Service) SubscribeSandbox(ctx context.Context, org domain.Organization, planCode, paymentMethodToken, idempotencyKey string) (domain.SubscriptionRecord, *payment.PaymentRecord, error) {
	plan, err := s.ResolvePlan(planCode)
	if err != nil {
		return domain.SubscriptionRecord{}, nil, err
	}
	tok := strings.TrimSpace(paymentMethodToken)
	if tok == "" {
		tok = "pm_tok_sandbox_visa_4242"
	}
	if err := payment.ValidateNoRawCardData(tok, nil); err != nil {
		return domain.SubscriptionRecord{}, nil, err
	}
	idem := strings.TrimSpace(idempotencyKey)
	if idem == "" {
		idem = fmt.Sprintf("sub_%s_%s_%d", org.OrgID, plan.Code, time.Now().UTC().Unix())
	}

	payRec, err := s.payEngine.CreatePayment(ctx, payment.CreatePaymentInput{
		MerchantID:         s.merchantID,
		TenantID:           "fpl_platform",
		PaymentMethodRef:   tok,
		PaymentMethodType:  payment.MethodCard,
		Amount:             payment.MustMoney(plan.MonthlyAmountMinor, payment.USD),
		CaptureManual:      false,
		ConfirmImmediately: true,
		IdempotencyKey:     idem,
		Metadata: map[string]string{
			"org_id":    org.OrgID,
			"plan_code": plan.Code,
		},
	})
	if err != nil {
		return domain.SubscriptionRecord{}, nil, err
	}

	now := time.Now().UTC()
	sub := domain.SubscriptionRecord{
		SubscriptionID:     "sub_" + org.OrgID,
		OrgID:              org.OrgID,
		PlanCode:           plan.Code,
		Provider:           "deterministic",
		ExternalSubID:      "dsub_" + org.OrgID + "_" + plan.Code,
		ExternalPaymentID:  payRec.ID,
		Status:             domain.EntitlementSandbox,
		Currency:           "USD",
		MonthlyAmountMinor: plan.MonthlyAmountMinor,
		CurrentPeriodStart: now,
		CurrentPeriodEnd:   now.Add(30 * 24 * time.Hour),
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	return sub, payRec, nil
}

// VerifyWebhookHeader verifies a billing webhook HMAC-SHA256 header in constant time.
func (s *Service) VerifyWebhookHeader(sigHeader string, rawBody []byte, now time.Time) error {
	return payment.VerifyHMACWebhookHeader(sigHeader, rawBody, [][]byte{s.webhookSecret}, 5*time.Minute, now)
}

// SignSandboxWebhook signs a test webhook payload using the configured sandbox webhook secret.
func (s *Service) SignSandboxWebhook(rawBody []byte, ts time.Time) string {
	return payment.ComputeHMACWebhookHeader(s.webhookSecret, ts, rawBody)
}

// DefaultWebhookSecret returns a copy of the configured default sandbox webhook secret.
func (s *Service) DefaultWebhookSecret() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]byte(nil), s.webhookSecret...)
}

// ProcessPaymentEngineWebhook delegates payment-level webhook verification & deduplication to payment.Engine.
func (s *Service) ProcessPaymentEngineWebhook(ctx context.Context, rawBody []byte, headers http.Header) (*payment.WebhookResult, error) {
	return s.payEngine.ProcessWebhook(ctx, s.merchantID, rawBody, headers)
}

// ReconcileUncertain reconciles any uncertain sandbox payment outcomes against the provider.
func (s *Service) ReconcileUncertain(ctx context.Context) (int, error) {
	recs, err := s.payEngine.ReconcileUncertainPayments(ctx, s.merchantID)
	return len(recs), err
}
