package payment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// WebhookResult summarizes the outcome of processing a provider webhook delivery.
type WebhookResult struct {
	EventID           string        `json:"event_id"`
	EventType         string        `json:"event_type"`
	PaymentID         string        `json:"payment_id,omitempty"`
	ResultingStatus   PaymentStatus `json:"resulting_status,omitempty"`
	Duplicate         bool          `json:"duplicate"`
	OutOfOrderIgnored bool          `json:"out_of_order_ignored"`
}

// ProcessWebhook verifies, deduplicates, and applies a raw webhook payload for merchantID.
func (e *Engine) ProcessWebhook(ctx context.Context, merchantID string, rawBody []byte, headers http.Header) (*WebhookResult, error) {
	acct, prov, err := e.resolveMerchantAndProvider(merchantID, "")
	if err != nil {
		e.webhooksRejected.Add(1)
		return nil, err
	}

	ev, err := prov.VerifyAndParseWebhook(acct, rawBody, headers, e.nowFunc())
	if err != nil {
		e.webhooksRejected.Add(1)
		return nil, err
	}
	e.webhooksVerified.Add(1)

	existingEv, getErr := e.store.GetWebhookEvent(ctx, acct.MerchantID, prov.Name(), ev.EventID)
	if getErr == nil && existingEv != nil {
		if existingEv.Status == WebhookProcessed {
			e.webhooksDeduplicated.Add(1)
			return &WebhookResult{
				EventID:   ev.EventID,
				EventType: ev.EventType,
				PaymentID: existingEv.PaymentID,
				Duplicate: true,
			}, nil
		}
	}

	recEv := &WebhookEventRecord{
		ID:           GenerateID("wh"),
		MerchantID:   acct.MerchantID,
		ProviderName: prov.Name(),
		EventID:      ev.EventID,
		EventType:    ev.EventType,
		Status:       WebhookProcessing,
		RawPayload:   append([]byte(nil), rawBody...),
		AttemptCount: 1,
		ReceivedAt:   e.nowFunc().UTC(),
	}
	if existingEv != nil {
		recEv.ID = existingEv.ID
		recEv.AttemptCount = existingEv.AttemptCount + 1
	}
	_ = e.store.SaveWebhookEvent(ctx, recEv)

	res, applyErr := e.applyVerifiedWebhookEvent(ctx, acct, prov, ev)
	if applyErr != nil {
		recEv.Status = WebhookFailed
		recEv.LastError = applyErr.Error()
		_ = e.store.SaveWebhookEvent(ctx, recEv)
		return nil, applyErr
	}

	recEv.PaymentID = res.PaymentID
	recEv.Status = WebhookProcessed
	recEv.LastError = ""
	recEv.ProcessedAt = e.nowFunc().UTC()
	if err := e.store.SaveWebhookEvent(ctx, recEv); err != nil {
		return nil, err
	}
	return res, nil
}

func (e *Engine) applyVerifiedWebhookEvent(ctx context.Context, acct MerchantAccount, prov Provider, ev *ProviderWebhookEvent) (*WebhookResult, error) {
	var p *PaymentRecord
	var err error
	if ev.LocalPaymentID != "" {
		p, err = e.store.GetPayment(ctx, acct.MerchantID, "", ev.LocalPaymentID)
	}
	if p == nil && ev.ProviderPaymentID != "" {
		p, err = e.store.GetPaymentByProviderID(ctx, acct.MerchantID, prov.Name(), ev.ProviderPaymentID)
	}
	if err != nil || p == nil {
		return nil, fmt.Errorf("%w: webhook references unknown payment (local=%q, provider=%q)",
			ErrNotFound, ev.LocalPaymentID, ev.ProviderPaymentID)
	}

	// Out-of-order protection: do not regress a payment that has already advanced further
	// in the lifecycle (unless it is currently StatusUncertain).
	if p.Status != StatusUncertain && StatusProgressionRank(ev.NewStatus) < StatusProgressionRank(p.Status) {
		return &WebhookResult{
			EventID:           ev.EventID,
			EventType:         ev.EventType,
			PaymentID:         p.ID,
			ResultingStatus:   p.Status,
			OutOfOrderIgnored: true,
		}, nil
	}

	if !CanTransitionPayment(p.Status, ev.NewStatus) {
		return &WebhookResult{
			EventID:           ev.EventID,
			EventType:         ev.EventType,
			PaymentID:         p.ID,
			ResultingStatus:   p.Status,
			OutOfOrderIgnored: true,
		}, nil
	}

	p.Status = ev.NewStatus
	if ev.ProviderPaymentID != "" && p.ProviderPaymentID == "" {
		p.ProviderPaymentID = ev.ProviderPaymentID
	}

	switch ev.NewStatus {
	case StatusAuthorized:
		if ev.Amount.Amount > 0 {
			p.AuthorizedAmount = ev.Amount
		} else if p.AuthorizedAmount.Amount == 0 {
			p.AuthorizedAmount = p.Amount
		}
	case StatusCaptured:
		if p.AuthorizedAmount.Amount == 0 {
			p.AuthorizedAmount = p.Amount
		}
		if ev.Amount.Amount > 0 {
			p.CapturedAmount = ev.Amount
		} else {
			p.CapturedAmount = p.Amount
		}
		e.paymentsCaptured.Add(1)
	case StatusRefunded:
		if ev.Amount.Amount > 0 {
			p.RefundedAmount = ev.Amount
		} else {
			p.RefundedAmount = p.CapturedAmount
		}
		if p.RefundedAmount.Amount < p.CapturedAmount.Amount {
			p.Status = StatusPartiallyRefunded
		}
		e.paymentsRefunded.Add(1)
	case StatusDisputed:
		p.Disputes = append(p.Disputes, DisputeRecord{
			ID:                GenerateID("dp"),
			ProviderDisputeID: ev.EventID,
			Amount:            p.CapturedAmount,
			FeeAmount:         ev.FeeAmount,
			Reason:            ev.Reason,
			Status:            DisputeNeedsResponse,
			OpenedAt:          ev.OccurredAt,
		})
		e.disputesOpened.Add(1)
	case StatusFailed:
		p.LastFailureMessage = ev.Reason
	}

	recomputeNetSettlement(p)
	if err := e.store.SavePayment(ctx, p, p.Version); err != nil {
		return nil, err
	}

	e.emit(PaymentEvent{
		EventType:         "webhook." + ev.EventType,
		MerchantID:        p.MerchantID,
		TenantID:          p.TenantID,
		PaymentID:         p.ID,
		ProviderName:      p.ProviderName,
		ProviderPaymentID: p.ProviderPaymentID,
		Status:            p.Status,
		Amount:            p.Amount,
	})

	return &WebhookResult{
		EventID:         ev.EventID,
		EventType:       ev.EventType,
		PaymentID:       p.ID,
		ResultingStatus: p.Status,
	}, nil
}

// ReplayFailedWebhooks re-evaluates all WebhookFailed events for merchantID and returns
// the count of successfully recovered webhook events.
func (e *Engine) ReplayFailedWebhooks(ctx context.Context, merchantID string) (int, error) {
	acct, prov, err := e.resolveMerchantAndProvider(merchantID, "")
	if err != nil {
		return 0, err
	}
	failedList, err := e.store.ListFailedWebhookEvents(ctx, acct.MerchantID)
	if err != nil {
		return 0, err
	}
	recovered := 0
	for _, recEv := range failedList {
		ev := &ProviderWebhookEvent{}
		_ = json.Unmarshal(recEv.RawPayload, ev)
		if ev.EventID == "" {
			ev.EventID = recEv.EventID
			ev.EventType = recEv.EventType
		}
		res, err := e.applyVerifiedWebhookEvent(ctx, acct, prov, ev)
		if err == nil && res != nil {
			recEv.PaymentID = res.PaymentID
			recEv.Status = WebhookProcessed
			recEv.LastError = ""
			recEv.ProcessedAt = e.nowFunc().UTC()
			_ = e.store.SaveWebhookEvent(ctx, recEv)
			recovered++
		}
	}
	return recovered, nil
}

// WebhookHandler returns an http.HandlerFunc that enforces a 1 MiB body limit, verifies
// the provider's webhook signature, deduplicates replays, and updates payment state.
func (e *Engine) WebhookHandler(merchantID string) http.HandlerFunc {
	const maxWebhookBody = 1 << 20 // 1 MiB
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxWebhookBody)
		rawBody, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "Payload Too Large or Read Error", http.StatusRequestEntityTooLarge)
			return
		}
		res, err := e.ProcessWebhook(r.Context(), merchantID, rawBody, r.Header)
		if err != nil {
			if errors.Is(err, ErrWebhookVerificationFailed) || errors.Is(err, ErrWebhookReplay) {
				http.Error(w, "Unauthorized: invalid webhook signature", http.StatusUnauthorized)
				return
			}
			http.Error(w, "Webhook Processing Error: "+err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(res)
	}
}

// ValidateCheckoutReturnURL ensures a return or cancel URL is either a safe relative path
// starting with single '/' (not '//' or '/\') or an explicitly allowlisted https:// host.
func ValidateCheckoutReturnURL(rawURL string, allowedHosts ...string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty return URL", ErrInvalidAmount)
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 0x20 || trimmed[i] == 0x7f || trimmed[i] == '\\' {
			return "", fmt.Errorf("%w: illegal character in return URL", ErrInvalidAmount)
		}
	}
	if strings.HasPrefix(trimmed, "/") {
		if strings.HasPrefix(trimmed, "//") {
			return "", fmt.Errorf("%w: scheme-relative open redirect %q is forbidden", ErrInvalidAmount, rawURL)
		}
		return trimmed, nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("%w: invalid return URL %q", ErrInvalidAmount, rawURL)
	}
	hostLower := strings.ToLower(u.Hostname())
	if len(allowedHosts) == 0 {
		if hostLower == "localhost" || hostLower == "127.0.0.1" || strings.HasSuffix(hostLower, ".rawgo.local") {
			return trimmed, nil
		}
		return "", fmt.Errorf("%w: external return URL host %q is not in AllowedReturnHosts", ErrInvalidAmount, hostLower)
	}
	for _, allowed := range allowedHosts {
		if strings.EqualFold(strings.TrimSpace(allowed), hostLower) {
			return trimmed, nil
		}
	}
	return "", fmt.Errorf("%w: return URL host %q is not allowlisted", ErrInvalidAmount, hostLower)
}

// IsReadyForFulfillment reports whether p has been authoritatively captured and is safe for order fulfillment.
// Browser return redirects (?status=success) MUST NEVER fulfill an order unless IsReadyForFulfillment(p) is true!
func IsReadyForFulfillment(p *PaymentRecord) bool {
	if p == nil {
		return false
	}
	if p.Status != StatusCaptured && p.Status != StatusPartiallyCaptured {
		return false
	}
	return p.CapturedAmount.Amount > 0 && p.RefundedAmount.Amount < p.CapturedAmount.Amount
}

// VerifyReturnAndCheckFulfillment looks up a payment upon browser return redirect,
// reconciles with the provider if the payment is still pending/requires_action/uncertain,
// and returns whether the order is authoritatively ready for fulfillment.
func (e *Engine) VerifyReturnAndCheckFulfillment(ctx context.Context, merchantID, tenantID, paymentID string) (bool, *PaymentRecord, error) {
	p, err := e.store.GetPayment(ctx, merchantID, tenantID, paymentID)
	if err != nil {
		return false, nil, err
	}
	if p.Status == StatusRequiresAction || p.Status == StatusPending || p.Status == StatusUncertain {
		_, _ = e.ReconcilePayment(ctx, merchantID, tenantID, paymentID)
		p, err = e.store.GetPayment(ctx, merchantID, tenantID, paymentID)
		if err != nil {
			return false, nil, err
		}
	}
	return IsReadyForFulfillment(p), p, nil
}

// RenderCheckoutHTML writes a self-contained, accessible server-rendered HTML/CSS/vanilla-JS checkout page
// for a PaymentRecord without any external frontend dependencies or third-party scripts.
func RenderCheckoutHTML(w http.ResponseWriter, p *PaymentRecord, confirmActionURL, csrfToken string) error {
	if p == nil {
		return errors.New("payment: cannot render nil PaymentRecord")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	var rows strings.Builder
	for _, item := range p.LineItems {
		lineTotal, _ := item.UnitPrice.MultiplyInt(item.Quantity)
		fmt.Fprintf(&rows, `<tr><td>%s</td><td>%d</td><td>%s</td><td>%s</td></tr>`,
			html.EscapeString(item.Name),
			item.Quantity,
			html.EscapeString(item.UnitPrice.String()),
			html.EscapeString(lineTotal.String()),
		)
	}
	if rows.Len() == 0 {
		fmt.Fprintf(&rows, `<tr><td>%s</td><td>1</td><td>%s</td><td>%s</td></tr>`,
			html.EscapeString(p.Description),
			html.EscapeString(p.Amount.String()),
			html.EscapeString(p.Amount.String()),
		)
	}

	fulfillmentBanner := `<p role="status" aria-live="polite" class="badge pending">Awaiting Verified Provider Settlement — Do Not Fulfill Yet</p>`
	if IsReadyForFulfillment(p) {
		fulfillmentBanner = `<p role="status" aria-live="polite" class="badge captured">Authoritatively Captured — Safe to Fulfill Order</p>`
	}

	page := fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Checkout — %s</title>
<style>
  :root { color-scheme: light dark; font-family: system-ui, -apple-system, sans-serif; }
  body { max-width: 680px; margin: 2rem auto; padding: 0 1rem; line-height: 1.5; }
  table { width: 100%%; border-collapse: collapse; margin: 1rem 0; font-variant-numeric: tabular-nums; }
  th, td { text-align: left; padding: 0.6rem; border-bottom: 1px solid #ccc; }
  .total { font-size: 1.25rem; font-weight: 700; font-variant-numeric: tabular-nums; }
  .badge { padding: 0.5rem 0.75rem; border-radius: 6px; font-weight: 600; }
  .badge.captured { background: #d1fae5; color: #065f46; }
  .badge.pending { background: #fef3c7; color: #92400e; }
  button { padding: 0.75rem 1.25rem; font-size: 1rem; font-weight: 600; cursor: pointer; border-radius: 6px; border: none; background: #2563eb; color: #fff; }
</style>
</head>
<body>
<main aria-labelledby="checkout-heading">
  <h1 id="checkout-heading">Order Checkout</h1>
  %s
  <p>Payment ID: <code>%s</code> | Status: <strong>%s</strong></p>
  <table aria-label="Order Line Items">
    <thead><tr><th>Item</th><th>Qty</th><th>Unit Price</th><th>Line Total</th></tr></thead>
    <tbody>%s</tbody>
  </table>
  <p class="total">Total Payable: %s</p>
  <form method="POST" action="%s" id="rawgo-checkout-form">
    <input type="hidden" name="_csrf" value="%s">
    <input type="hidden" name="payment_id" value="%s">
    <button type="submit" id="rawgo-pay-btn">Confirm Payment (%s)</button>
  </form>
</main>
<script>
  (function(){
    var f = document.getElementById("rawgo-checkout-form");
    var b = document.getElementById("rawgo-pay-btn");
    if (f && b) {
      f.addEventListener("submit", function(){
        b.setAttribute("disabled", "disabled");
        b.textContent = "Processing...";
      });
    }
  })();
</script>
</body>
</html>`,
		html.EscapeString(p.ID),
		fulfillmentBanner,
		html.EscapeString(p.ID),
		html.EscapeString(string(p.Status)),
		rows.String(),
		html.EscapeString(p.Amount.String()),
		html.EscapeString(confirmActionURL),
		html.EscapeString(csrfToken),
		html.EscapeString(p.ID),
		html.EscapeString(p.Amount.String()),
	)

	_, err := io.WriteString(w, page)
	return err
}
