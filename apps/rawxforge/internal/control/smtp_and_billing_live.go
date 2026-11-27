package control

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/primitives/mail"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/store"
)

// ============================================================================
// Pillar 3A: Outbound SMTP & Transactional Security/Operations Notifications
// ============================================================================

// ConfigureOutboundSMTPInput configures outbound SMTP or local outbox capture for an Organization.
type ConfigureOutboundSMTPInput struct {
	OrgID                string `json:"org_id"`
	Enabled              bool   `json:"enabled"`
	Mode                 string `json:"mode"`       // "capture", "smtp"
	Host                 string `json:"host"`       // e.g., "smtp.postmarkapp.com" or "127.0.0.1"
	Port                 int    `json:"port"`       // e.g., 587, 465, 2525
	TLSPolicy            string `json:"tls_policy"` // "starttls_required", "implicit_tls", "local_plain"
	Username             string `json:"username"`
	Password             string `json:"password"`
	FromAddress          string `json:"from_address"`
	FromName             string `json:"from_name"`
	AllowInsecureTestTLS bool   `json:"allow_insecure_test_tls,omitempty"`
}

// ConfigureOutboundSMTP validates and seals an Organization's outbound SMTP configuration inside Vault.
func (s *Service) ConfigureOutboundSMTP(ctx context.Context, actor *domain.User, in ConfigureOutboundSMTPInput) (domain.OutboundSMTPConfig, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, in.OrgID, domain.RoleAdmin, "smtp.configure")
	if err != nil {
		return domain.OutboundSMTPConfig{}, err
	}

	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode == "" {
		mode = "capture"
	}
	if mode != "capture" && mode != "smtp" {
		return domain.OutboundSMTPConfig{}, fmt.Errorf("%w: mode must be \"capture\" or \"smtp\"", ErrInvalidInput)
	}

	tlsPolicy := strings.ToLower(strings.TrimSpace(in.TLSPolicy))
	if tlsPolicy == "" {
		tlsPolicy = "starttls_required"
	}
	if tlsPolicy != "starttls_required" && tlsPolicy != "implicit_tls" && tlsPolicy != "local_plain" {
		return domain.OutboundSMTPConfig{}, fmt.Errorf("%w: unsupported tls_policy %q", ErrInvalidInput, in.TLSPolicy)
	}

	host := strings.TrimSpace(in.Host)
	port := in.Port
	if port <= 0 {
		if tlsPolicy == "implicit_tls" {
			port = 465
		} else {
			port = 587
		}
	}

	if mode == "smtp" {
		if host == "" || port <= 0 || port > 65535 {
			return domain.OutboundSMTPConfig{}, fmt.Errorf("%w: valid SMTP host and port are required when mode=smtp", ErrInvalidInput)
		}
		if tlsPolicy == "local_plain" && !isLoopbackHost(host) {
			return domain.OutboundSMTPConfig{}, fmt.Errorf("%w: local_plain TLS policy is restricted to loopback (127.0.0.1 / localhost)", ErrInvalidInput)
		}
		if in.AllowInsecureTestTLS && !s.AllowLocalFixtures && !isLoopbackHost(host) {
			return domain.OutboundSMTPConfig{}, fmt.Errorf("%w: self-signed test TLS verification skip is restricted to local fixtures", ErrInvalidInput)
		}
	}

	fromAddr := strings.TrimSpace(in.FromAddress)
	if fromAddr == "" {
		fromAddr = defaultStr(org.BillingEmail, "noreply@rawxforge.local")
	}
	fromName := defaultStr(strings.TrimSpace(in.FromName), org.Name+" Control Plane")

	vaultPath := "orgs/" + org.OrgID + "/smtp"
	existing, _ := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, vaultPath)
	password := strings.TrimSpace(in.Password)
	if password == "" && existing != nil {
		password = existing["password"]
	}

	now := time.Now().UTC()
	payload := map[string]string{
		"enabled":                 strconv.FormatBool(in.Enabled),
		"mode":                    mode,
		"host":                    host,
		"port":                    strconv.Itoa(port),
		"tls_policy":              tlsPolicy,
		"username":                strings.TrimSpace(in.Username),
		"password":                password,
		"from_address":            fromAddr,
		"from_name":               fromName,
		"allow_insecure_test_tls": strconv.FormatBool(in.AllowInsecureTestTLS),
		"updated_at":              now.Format(time.RFC3339),
	}
	if existing != nil {
		if existing["last_tested_at"] != "" {
			payload["last_tested_at"] = existing["last_tested_at"]
		}
		if existing["last_test_status"] != "" {
			payload["last_test_status"] = existing["last_test_status"]
		}
	}

	if err := s.Vault.PutTenantSecret(org.OrgID, org.OrgID, vaultPath, payload); err != nil {
		return domain.OutboundSMTPConfig{}, err
	}
	if password != "" {
		s.registerRedactionValue(org.OrgID, password)
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "smtp", org.OrgID, "smtp.configure", "allow",
		fmt.Sprintf("configured outbound mail mode=%s host=%s:%d tls=%s", mode, defaultStr(host, "local-capture"), port, tlsPolicy))
	return s.GetOutboundSMTPConfig(ctx, org.OrgID), nil
}

// GetOutboundSMTPConfig returns the non-secret outbound SMTP configuration for orgID.
func (s *Service) GetOutboundSMTPConfig(_ context.Context, orgID string) domain.OutboundSMTPConfig {
	cfg := domain.OutboundSMTPConfig{
		OrgID:       orgID,
		Enabled:     true,
		Mode:        "capture",
		Port:        587,
		TLSPolicy:   "starttls_required",
		FromAddress: "noreply@rawxforge.local",
		FromName:    "RawXForge Control Plane",
	}
	sec, err := s.Vault.GetTenantSecret(orgID, orgID, "orgs/"+orgID+"/smtp")
	if err != nil || len(sec) == 0 {
		return cfg
	}
	cfg.Enabled = sec["enabled"] == "true"
	cfg.Mode = defaultStr(sec["mode"], "capture")
	cfg.Host = sec["host"]
	if p, perr := strconv.Atoi(sec["port"]); perr == nil && p > 0 {
		cfg.Port = p
	}
	cfg.TLSPolicy = defaultStr(sec["tls_policy"], "starttls_required")
	cfg.Username = sec["username"]
	cfg.FromAddress = defaultStr(sec["from_address"], cfg.FromAddress)
	cfg.FromName = defaultStr(sec["from_name"], cfg.FromName)
	cfg.HasPassword = sec["password"] != ""
	cfg.LastTestStatus = sec["last_test_status"]
	if ts, terr := time.Parse(time.RFC3339, sec["last_tested_at"]); terr == nil {
		cfg.LastTestedAt = &ts
	}
	if up, uerr := time.Parse(time.RFC3339, sec["updated_at"]); uerr == nil {
		cfg.UpdatedAt = up
	}
	return cfg
}

// SendTestSMTPEmail dispatches a live test notification using the Organization's configured mail transport.
func (s *Service) SendTestSMTPEmail(ctx context.Context, actor *domain.User, orgID, recipientEmail string) (domain.OutboundEmailRecord, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleAdmin, "smtp.test")
	if err != nil {
		return domain.OutboundEmailRecord{}, err
	}
	to := strings.TrimSpace(recipientEmail)
	if to == "" {
		to = defaultStr(actor.Email, org.BillingEmail)
	}
	rec, sendErr := s.DispatchTransactionalEmail(
		ctx,
		org.OrgID,
		"smtp.test",
		to,
		fmt.Sprintf("[RawXForge] Outbound SMTP Verification for %s", org.Name),
		fmt.Sprintf("Outbound transactional mail is verified for organization %s (%s).", org.Name, org.OrgID),
	)

	vaultPath := "orgs/" + org.OrgID + "/smtp"
	if sec, gerr := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, vaultPath); gerr == nil && len(sec) > 0 {
		sec["last_tested_at"] = time.Now().UTC().Format(time.RFC3339)
		if sendErr != nil {
			sec["last_test_status"] = "failed: " + s.scrubKnownSecrets(org.OrgID, "", sendErr.Error())
		} else {
			sec["last_test_status"] = rec.Status + " (" + rec.DeliveryMode + ")"
		}
		_ = s.Vault.PutTenantSecret(org.OrgID, org.OrgID, vaultPath, sec)
	}
	if sendErr != nil {
		return rec, sendErr
	}
	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "smtp", rec.EmailID, "smtp.test", "allow",
		fmt.Sprintf("verified outbound mail delivery to %s (%s)", to, rec.DeliveryMode))
	return rec, nil
}

// DispatchTransactionalEmail constructs an RFC 5322 multipart message via primitives/mail and delivers it
// over ESMTP (STARTTLS / Implicit TLS) when configured, or captures it in the local transactional outbox.
func (s *Service) DispatchTransactionalEmail(ctx context.Context, orgID, category, toEmail, subject, bodyText string) (domain.OutboundEmailRecord, error) {
	toEmail = strings.TrimSpace(toEmail)
	if toEmail == "" || strings.TrimSpace(orgID) == "" {
		return domain.OutboundEmailRecord{}, ErrInvalidInput
	}

	cfg := s.GetOutboundSMTPConfig(ctx, orgID)
	sec, _ := s.Vault.GetTenantSecret(orgID, orgID, "orgs/"+orgID+"/smtp")
	fromHeader := cfg.FromAddress
	if cfg.FromName != "" && !strings.Contains(cfg.FromAddress, "<") {
		fromHeader = fmt.Sprintf("%s <%s>", cfg.FromName, cfg.FromAddress)
	}

	msg := &mail.Message{
		From:             fromHeader,
		To:               []string{toEmail},
		Subject:          subject,
		TextBody:         bodyText,
		HTMLBody:         fmt.Sprintf("<div style=\"font-family:system-ui,sans-serif;line-height:1.5;color:#0f172a\"><p>%s</p><hr style=\"border:0;border-top:1px solid #e2e8f0\"/><p style=\"font-size:12px;color:#64748b\">RawXForge Control Plane &middot; Customer-Controlled Infrastructure</p></div>", html.EscapeString(bodyText)),
		AutoGenerateText: true,
	}

	now := time.Now().UTC()
	rec := domain.OutboundEmailRecord{
		EmailID:      genID("eml"),
		OrgID:        orgID,
		Category:     category,
		ToAddress:    toEmail,
		Subject:      subject,
		DeliveryMode: "capture",
		Status:       "captured",
		CreatedAt:    now,
	}

	var sendErr error
	if cfg.Enabled && cfg.Mode == "smtp" && cfg.Host != "" {
		rec.DeliveryMode = "smtp"
		var tlsMode mail.TLSMode
		switch cfg.TLSPolicy {
		case "implicit_tls":
			tlsMode = mail.TLSModeImplicit
		case "local_plain":
			tlsMode = mail.TLSModeNone
		default:
			tlsMode = mail.TLSModeStartTLSRequired
		}
		var tlsCfg *tls.Config
		if sec != nil && sec["allow_insecure_test_tls"] == "true" && (s.AllowLocalFixtures || isLoopbackHost(cfg.Host)) {
			tlsCfg = &tls.Config{
				ServerName:         cfg.Host,
				MinVersion:         tls.VersionTLS12,
				InsecureSkipVerify: true,
			}
		}

		smtpCli := mail.NewSMTPClient(mail.SMTPOptions{
			Addr:              fmt.Sprintf("%s:%d", cfg.Host, cfg.Port),
			Username:          cfg.Username,
			Password:          sec["password"],
			TLSMode:           tlsMode,
			TLSConfig:         tlsCfg,
			AllowInsecureAuth: cfg.TLSPolicy == "local_plain" && isLoopbackHost(cfg.Host),
			Timeout:           8 * time.Second,
		})
		defer func() { _ = smtpCli.Close() }()

		receipt, err := smtpCli.SendMessage(ctx, msg)
		if err != nil {
			rec.Status = "failed"
			rec.SMTPResponse = s.scrubKnownSecrets(orgID, "", err.Error())
			sendErr = err
		} else {
			rec.Status = string(receipt.Status)
			rec.MessageID = receipt.MessageID
			rec.SMTPResponse = receipt.ServerResponse
		}
	} else {
		mem := mail.NewMemoryTransport()
		receipt, err := mem.SendMessage(ctx, msg)
		if err != nil {
			rec.Status = "failed"
			rec.SMTPResponse = err.Error()
			sendErr = err
		} else {
			rec.Status = "captured"
			rec.MessageID = receipt.MessageID
			rec.SMTPResponse = receipt.ServerResponse
		}
	}

	rawJSON, _ := json.Marshal(rec)
	_ = s.Core.DB.WithTx(context.Background(), func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableOutboundEmails, rec.EmailID, map[string]string{
			"org_id":      rec.OrgID,
			"category":    rec.Category,
			"record_json": string(rawJSON),
		})
	})
	return rec, sendErr
}

// ListOutboundEmails returns newest-first outbound transactional email records for orgID.
func (s *Service) ListOutboundEmails(ctx context.Context, orgID string) []domain.OutboundEmailRecord {
	items := queryByOrg[domain.OutboundEmailRecord](ctx, s.Core.DB, domain.TableOutboundEmails, orgID)
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	return items
}

// ============================================================================
// Pillar 3B: Live Billing Webhook Adapters (Stripe & LemonSqueezy Mode Gates)
// ============================================================================

// ConfigureBillingGateway updates the Organization's subscription webhook adapter ("deterministic",
// "stripe", or "lemonsqueezy") and explicit "sandbox" vs "live" mode gate.
func (s *Service) ConfigureBillingGateway(
	ctx context.Context,
	actor *domain.User,
	orgID, provider, mode, webhookSecret string,
) (domain.BillingGatewayConfig, error) {
	org, _, err := s.AuthorizeOrg(ctx, actor, orgID, domain.RoleOwner, "billing.gateway_configure")
	if err != nil {
		return domain.BillingGatewayConfig{}, err
	}

	prov := strings.ToLower(strings.TrimSpace(provider))
	if prov == "" {
		prov = "deterministic"
	}
	if prov != "deterministic" && prov != "stripe" && prov != "lemonsqueezy" {
		return domain.BillingGatewayConfig{}, fmt.Errorf("%w: provider must be deterministic, stripe, or lemonsqueezy", ErrInvalidInput)
	}

	gwMode := strings.ToLower(strings.TrimSpace(mode))
	if gwMode == "" {
		gwMode = "sandbox"
	}
	if gwMode != "sandbox" && gwMode != "live" {
		return domain.BillingGatewayConfig{}, fmt.Errorf("%w: mode must be sandbox or live", ErrInvalidInput)
	}
	if gwMode == "live" && !actor.IsPlatformAdmin {
		return domain.BillingGatewayConfig{}, fmt.Errorf("%w: enabling live billing webhook mode requires platform administrator privilege", ErrInsufficientRole)
	}

	vaultPath := "orgs/" + org.OrgID + "/billing_gateway"
	existing, _ := s.Vault.GetTenantSecret(org.OrgID, org.OrgID, vaultPath)
	secret := strings.TrimSpace(webhookSecret)
	if secret == "" && existing != nil {
		secret = existing["webhook_secret"]
	}
	if (prov != "deterministic" || gwMode == "live") && len(secret) < 12 {
		return domain.BillingGatewayConfig{}, fmt.Errorf("%w: webhook signing secret (min 12 chars) is required for %s (%s mode)", ErrInvalidInput, prov, gwMode)
	}

	now := time.Now().UTC()
	payload := map[string]string{
		"provider":       prov,
		"mode":           gwMode,
		"webhook_secret": secret,
		"updated_by":     actor.Email,
		"updated_at":     now.Format(time.RFC3339),
	}
	if existing != nil && existing["webhook_secret"] != "" && existing["webhook_secret"] != secret {
		payload["prev_webhook_secret"] = existing["webhook_secret"]
	}

	if err := s.Vault.PutTenantSecret(org.OrgID, org.OrgID, vaultPath, payload); err != nil {
		return domain.BillingGatewayConfig{}, err
	}
	if secret != "" {
		s.registerRedactionValue(org.OrgID, secret)
	}

	s.RecordAudit(ctx, org.OrgID, actor.UserID, actor.Email, "billing", org.OrgID, "billing.gateway_configure", "allow",
		fmt.Sprintf("configured billing webhook adapter provider=%s mode=%s", prov, gwMode))
	return s.GetBillingGatewayConfig(ctx, org.OrgID), nil
}

// GetBillingGatewayConfig returns the non-secret BillingGatewayConfig for orgID.
func (s *Service) GetBillingGatewayConfig(_ context.Context, orgID string) domain.BillingGatewayConfig {
	cfg := domain.BillingGatewayConfig{
		OrgID:               orgID,
		Provider:            "deterministic",
		Mode:                "sandbox",
		WebhookEndpointPath: "/webhooks/billing?org_id=" + orgID,
	}
	sec, err := s.Vault.GetTenantSecret(orgID, orgID, "orgs/"+orgID+"/billing_gateway")
	if err != nil || len(sec) == 0 {
		return cfg
	}
	cfg.Provider = defaultStr(sec["provider"], "deterministic")
	cfg.Mode = defaultStr(sec["mode"], "sandbox")
	cfg.HasWebhookSecret = sec["webhook_secret"] != ""
	cfg.UpdatedBy = sec["updated_by"]
	if up, uerr := time.Parse(time.RFC3339, sec["updated_at"]); uerr == nil {
		cfg.UpdatedAt = up
	}
	return cfg
}

// HandleBillingWebhookForOrg verifies Stripe ("Stripe-Signature: t=...,v1=..."), LemonSqueezy ("X-Signature"),
// or Deterministic subscription webhooks via primitives/payment, enforces the Organization's sandbox vs live
// mode gate, deduplicates EventIDs, and syncs Organization + SubscriptionRecord entitlements.
func (s *Service) HandleBillingWebhookForOrg(ctx context.Context, orgIDHint string, rawBody []byte, headers http.Header) (domain.BillingEventRecord, error) {
	targetOrgID := strings.TrimSpace(orgIDHint)
	if targetOrgID == "" {
		targetOrgID = extractWebhookTenantHint(rawBody)
	}

	var secrets [][]byte
	prov := ""
	payEnv := payment.EnvSandbox

	if targetOrgID != "" && targetOrgID != "platform" {
		gwCfg := s.GetBillingGatewayConfig(ctx, targetOrgID)
		prov = gwCfg.Provider
		if gwCfg.Mode == "live" {
			payEnv = payment.EnvLive
		}
		if sec, err := s.Vault.GetTenantSecret(targetOrgID, targetOrgID, "orgs/"+targetOrgID+"/billing_gateway"); err == nil {
			if sec["webhook_secret"] != "" {
				secrets = append(secrets, []byte(sec["webhook_secret"]))
			}
			if sec["prev_webhook_secret"] != "" {
				secrets = append(secrets, []byte(sec["prev_webhook_secret"]))
			}
		}
	}
	// Preserve platform-default sandbox webhook secret when no per-org custom secret is configured
	if len(secrets) == 0 && payEnv == payment.EnvSandbox {
		secrets = append(secrets, s.Billing.DefaultWebhookSecret())
	}

	// Auto-detect Stripe vs LemonSqueezy header if org still had default "deterministic" provider in sandbox
	if prov == "deterministic" {
		if headers.Get("X-Signature") != "" && headers.Get("Stripe-Signature") == "" {
			prov = "lemonsqueezy"
		} else if headers.Get("Stripe-Signature") != "" && bytesContainsKey(rawBody, `"object"`) && bytesContainsKey(rawBody, `"livemode"`) {
			prov = "stripe"
		}
	}

	now := time.Now().UTC()
	ev, err := payment.VerifyAndParseSubscriptionWebhook(prov, payEnv, rawBody, headers, secrets, 5*time.Minute, now)
	if err != nil {
		auditOrg := defaultStr(targetOrgID, "platform")
		reason := "forged billing webhook HMAC rejected"
		if errors.Is(err, payment.ErrEnvironmentMismatch) {
			reason = "billing webhook mode-gate mismatch rejected: " + err.Error()
		}
		s.RecordAudit(ctx, auditOrg, "billing-webhook", "", "billing", "webhook", "billing.webhook", "deny", reason)
		return domain.BillingEventRecord{}, err
	}

	orgID := defaultStr(ev.TenantID, defaultStr(targetOrgID, "platform"))

	// Idempotent EventID deduplication
	var existing domain.BillingEventRecord
	dup := false
	_ = s.Core.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		if rec, gerr := tx.Get(domain.TableBillingEvents, ev.EventID); gerr == nil {
			if json.Unmarshal([]byte(rec.String("record_json")), &existing) == nil {
				dup = true
			}
		}
		return nil
	})
	if dup {
		existing.Duplicate = true
		return existing, nil
	}

	outcome := "verified"
	if org, oerr := s.getOrgRaw(ctx, orgID); oerr == nil {
		switch ev.State {
		case payment.SubStateActive, payment.SubStateTrialing:
			if ev.LiveMode {
				org.EntitlementState = domain.EntitlementActive
				outcome = "entitlement_live_active"
			} else {
				org.EntitlementState = domain.EntitlementSandbox
				outcome = "entitlement_active"
			}
			org.GraceUntil = nil
			if ev.PlanCode != "" {
				if _, perr := s.Billing.ResolvePlan(ev.PlanCode); perr == nil {
					org.PlanCode = strings.ToLower(ev.PlanCode)
				}
			}
		case payment.SubStatePastDue:
			org.EntitlementState = domain.EntitlementPastDueGrace
			grace := now.Add(72 * time.Hour)
			org.GraceUntil = &grace
			outcome = "entitlement_grace_period"
		case payment.SubStateCanceled, payment.SubStateExpired:
			org.EntitlementState = domain.EntitlementExpiredReadExport
			outcome = "entitlement_expired_read_export_only"
		}
		org.UpdatedAt = now
		oRaw, _ := json.Marshal(org)
		_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableOrgs, org.OrgID, map[string]string{
				"slug":        org.Slug,
				"record_json": string(oRaw),
			})
		})

		periodEnd := ev.CurrentPeriodEnd
		if periodEnd.IsZero() {
			periodEnd = now.Add(30 * 24 * time.Hour)
		}
		subRec := domain.SubscriptionRecord{
			SubscriptionID:     "sub_" + org.OrgID,
			OrgID:              org.OrgID,
			PlanCode:           org.PlanCode,
			Provider:           ev.ProviderName,
			ExternalSubID:      ev.ExternalSubscriptionID,
			Status:             org.EntitlementState,
			Currency:           defaultStr(string(ev.Amount.Currency), "USD"),
			MonthlyAmountMinor: ev.Amount.Amount,
			CurrentPeriodStart: now,
			CurrentPeriodEnd:   periodEnd,
			CancelAtPeriodEnd:  ev.CancelAtPeriodEnd,
			CreatedAt:          now,
			UpdatedAt:          now,
		}
		subRaw, _ := json.Marshal(subRec)
		_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
			return txUpsertMap(tx, domain.TableSubscriptions, subRec.SubscriptionID, map[string]string{
				"org_id":      org.OrgID,
				"status":      string(subRec.Status),
				"record_json": string(subRaw),
			})
		})
	}

	evRec := domain.BillingEventRecord{
		EventID:      ev.EventID,
		OrgID:        orgID,
		Provider:     ev.ProviderName,
		EventType:    ev.EventType,
		AmountMinor:  ev.Amount.Amount,
		Currency:     defaultStr(string(ev.Amount.Currency), "USD"),
		VerifiedHMAC: true,
		Outcome:      outcome,
		ProcessedAt:  now,
	}
	eRaw, _ := json.Marshal(evRec)
	_ = s.Core.DB.WithTx(ctx, func(tx *store.Tx) error {
		return txUpsertMap(tx, domain.TableBillingEvents, evRec.EventID, map[string]string{
			"org_id":      orgID,
			"provider":    evRec.Provider,
			"record_json": string(eRaw),
		})
	})
	s.RecordAudit(ctx, orgID, "billing-webhook", "", "billing", evRec.EventID, "billing.webhook", "allow",
		fmt.Sprintf("processed %s webhook %s -> %s", ev.ProviderName, ev.EventType, outcome))
	return evRec, nil
}

func extractWebhookTenantHint(rawBody []byte) string {
	var probe struct {
		OrgID    string `json:"org_id"`
		TenantID string `json:"tenant_id"`
		Meta     struct {
			CustomData map[string]string `json:"custom_data"`
		} `json:"meta"`
		Data struct {
			Object struct {
				Metadata map[string]string `json:"metadata"`
			} `json:"object"`
		} `json:"data"`
	}
	if json.Unmarshal(rawBody, &probe) != nil {
		return ""
	}
	for _, cand := range []string{
		probe.OrgID,
		probe.TenantID,
		probe.Meta.CustomData["org_id"],
		probe.Meta.CustomData["tenant_id"],
		probe.Data.Object.Metadata["org_id"],
		probe.Data.Object.Metadata["tenant_id"],
	} {
		if strings.TrimSpace(cand) != "" {
			return strings.TrimSpace(cand)
		}
	}
	return ""
}

func bytesContainsKey(raw []byte, substr string) bool {
	return strings.Contains(string(raw), substr)
}
