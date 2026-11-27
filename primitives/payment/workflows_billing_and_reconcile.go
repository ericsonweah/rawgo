package payment

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// PaymentEvent is emitted to the Engine's optional Observer callback on every state change.
type PaymentEvent struct {
	Timestamp         time.Time         `json:"timestamp"`
	EventType         string            `json:"event_type"`
	MerchantID        string            `json:"merchant_id"`
	TenantID          string            `json:"tenant_id,omitempty"`
	PaymentID         string            `json:"payment_id,omitempty"`
	SubscriptionID    string            `json:"subscription_id,omitempty"`
	InvoiceID         string            `json:"invoice_id,omitempty"`
	ProviderName      string            `json:"provider_name,omitempty"`
	ProviderPaymentID string            `json:"provider_payment_id,omitempty"`
	Status            PaymentStatus     `json:"status,omitempty"`
	Amount            Money             `json:"amount"`
	CorrelationID     string            `json:"correlation_id,omitempty"`
	Metadata          map[string]string `json:"metadata,omitempty"`
}

// EngineMetricsSnapshot captures atomic operational counters for the payment engine.
type EngineMetricsSnapshot struct {
	PaymentsCreated      uint64 `json:"payments_created"`
	PaymentsCaptured     uint64 `json:"payments_captured"`
	PaymentsDeclined     uint64 `json:"payments_declined"`
	PaymentsCanceled     uint64 `json:"payments_canceled"`
	PaymentsRefunded     uint64 `json:"payments_refunded"`
	PaymentsUncertain    uint64 `json:"payments_uncertain"`
	PaymentsReconciled   uint64 `json:"payments_reconciled"`
	IdempotencyHits      uint64 `json:"idempotency_hits"`
	IdempotencyConflicts uint64 `json:"idempotency_conflicts"`
	WebhooksVerified     uint64 `json:"webhooks_verified"`
	WebhooksRejected     uint64 `json:"webhooks_rejected"`
	WebhooksDeduplicated uint64 `json:"webhooks_deduplicated"`
	DisputesOpened       uint64 `json:"disputes_opened"`
	SubscriptionsCreated uint64 `json:"subscriptions_created"`
	InvoicesPaid         uint64 `json:"invoices_paid"`
	InvoicesFailed       uint64 `json:"invoices_failed"`
}

// EngineConfig configures the payment Engine.
type EngineConfig struct {
	Store              Store
	Providers          []Provider
	Merchants          []MerchantAccount
	AllowedReturnHosts []string
	Observer           func(PaymentEvent)
	Now                func() time.Time
}

// Engine orchestrates payment workflows, provider adapters, idempotency, subscriptions,
// webhooks, and reconciliation across isolated merchant/tenant configurations.
type Engine struct {
	store              Store
	mu                 sync.RWMutex
	providers          map[string]Provider
	merchants          map[string]MerchantAccount
	allowedReturnHosts []string
	observer           func(PaymentEvent)
	nowFunc            func() time.Time

	paymentsCreated      atomic.Uint64
	paymentsCaptured     atomic.Uint64
	paymentsDeclined     atomic.Uint64
	paymentsCanceled     atomic.Uint64
	paymentsRefunded     atomic.Uint64
	paymentsUncertain    atomic.Uint64
	paymentsReconciled   atomic.Uint64
	idempotencyHits      atomic.Uint64
	idempotencyConflicts atomic.Uint64
	webhooksVerified     atomic.Uint64
	webhooksRejected     atomic.Uint64
	webhooksDeduplicated atomic.Uint64
	disputesOpened       atomic.Uint64
	subscriptionsCreated atomic.Uint64
	invoicesPaid         atomic.Uint64
	invoicesFailed       atomic.Uint64
}

// NewEngine validates cfg and constructs a payment Engine without starting background goroutines or opening sockets.
func NewEngine(cfg EngineConfig) (*Engine, error) {
	st := cfg.Store
	if st == nil {
		st = NewMemoryStore()
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	e := &Engine{
		store:              st,
		providers:          make(map[string]Provider),
		merchants:          make(map[string]MerchantAccount),
		allowedReturnHosts: append([]string(nil), cfg.AllowedReturnHosts...),
		observer:           cfg.Observer,
		nowFunc:            nowFn,
	}
	for _, p := range cfg.Providers {
		if err := e.RegisterProvider(p); err != nil {
			return nil, err
		}
	}
	for _, m := range cfg.Merchants {
		if err := e.RegisterMerchant(m); err != nil {
			return nil, err
		}
	}
	return e, nil
}

// Store returns the Engine's underlying Store.
func (e *Engine) Store() Store {
	return e.store
}

// RegisterProvider registers a Provider implementation on the Engine.
func (e *Engine) RegisterProvider(p Provider) error {
	if p == nil || strings.TrimSpace(p.Name()) == "" {
		return errors.New("payment: provider cannot be nil or have empty name")
	}
	e.mu.Lock()
	e.providers[strings.ToLower(strings.TrimSpace(p.Name()))] = p
	e.mu.Unlock()
	return nil
}

// RegisterMerchant validates and registers a MerchantAccount on the Engine.
func (e *Engine) RegisterMerchant(acct MerchantAccount) error {
	if err := acct.Validate(); err != nil {
		return err
	}
	acct.ProviderName = strings.ToLower(strings.TrimSpace(acct.ProviderName))
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.providers[acct.ProviderName]; !ok {
		return fmt.Errorf("%w: provider %q is not registered on Engine", ErrUnsupportedOperation, acct.ProviderName)
	}
	e.merchants[acct.MerchantID] = acct
	return nil
}

func (e *Engine) resolveMerchantAndProvider(merchantID, tenantID string) (MerchantAccount, Provider, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	acct, ok := e.merchants[merchantID]
	if !ok {
		return MerchantAccount{}, nil, fmt.Errorf("%w: unknown merchant %q", ErrTenantMismatch, merchantID)
	}
	if acct.TenantID != "" && tenantID != "" && acct.TenantID != tenantID {
		return MerchantAccount{}, nil, fmt.Errorf("%w: merchant %q belongs to tenant %q, not %q", ErrTenantMismatch, merchantID, acct.TenantID, tenantID)
	}
	prov, ok := e.providers[acct.ProviderName]
	if !ok {
		return MerchantAccount{}, nil, fmt.Errorf("%w: provider %q not found", ErrUnsupportedOperation, acct.ProviderName)
	}
	return acct, prov, nil
}

// MetricsSnapshot returns a point-in-time snapshot of the Engine's operational counters.
func (e *Engine) MetricsSnapshot() EngineMetricsSnapshot {
	return EngineMetricsSnapshot{
		PaymentsCreated:      e.paymentsCreated.Load(),
		PaymentsCaptured:     e.paymentsCaptured.Load(),
		PaymentsDeclined:     e.paymentsDeclined.Load(),
		PaymentsCanceled:     e.paymentsCanceled.Load(),
		PaymentsRefunded:     e.paymentsRefunded.Load(),
		PaymentsUncertain:    e.paymentsUncertain.Load(),
		PaymentsReconciled:   e.paymentsReconciled.Load(),
		IdempotencyHits:      e.idempotencyHits.Load(),
		IdempotencyConflicts: e.idempotencyConflicts.Load(),
		WebhooksVerified:     e.webhooksVerified.Load(),
		WebhooksRejected:     e.webhooksRejected.Load(),
		WebhooksDeduplicated: e.webhooksDeduplicated.Load(),
		DisputesOpened:       e.disputesOpened.Load(),
		SubscriptionsCreated: e.subscriptionsCreated.Load(),
		InvoicesPaid:         e.invoicesPaid.Load(),
		InvoicesFailed:       e.invoicesFailed.Load(),
	}
}

func (e *Engine) emit(ev PaymentEvent) {
	if e.observer == nil {
		return
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = e.nowFunc().UTC()
	}
	ev.Metadata = RedactMetadata(ev.Metadata)
	defer func() { _ = recover() }()
	e.observer(ev)
}

func computeFingerprint(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte("|"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// CreateCustomerInput contains parameters for creating a Customer profile.
type CreateCustomerInput struct {
	MerchantID string
	TenantID   string
	ExternalID string
	Email      string
	Name       string
	Phone      string
	Metadata   map[string]string
}

// CreateCustomer creates and stores a Customer record.
func (e *Engine) CreateCustomer(ctx context.Context, in CreateCustomerInput) (*Customer, error) {
	acct, _, err := e.resolveMerchantAndProvider(in.MerchantID, in.TenantID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Email) == "" {
		return nil, fmt.Errorf("%w: customer email is required", ErrInvalidAmount)
	}
	if err := ValidateNoRawCardData("", in.Metadata); err != nil {
		return nil, err
	}
	tenant := in.TenantID
	if tenant == "" {
		tenant = acct.TenantID
	}
	c := &Customer{
		ID:         GenerateID("cus"),
		MerchantID: acct.MerchantID,
		TenantID:   tenant,
		ExternalID: strings.TrimSpace(in.ExternalID),
		Email:      strings.TrimSpace(in.Email),
		Name:       strings.TrimSpace(in.Name),
		Phone:      strings.TrimSpace(in.Phone),
		Metadata:   RedactMetadata(in.Metadata),
		CreatedAt:  e.nowFunc().UTC(),
		UpdatedAt:  e.nowFunc().UTC(),
	}
	if err := e.store.SaveCustomer(ctx, c); err != nil {
		return nil, err
	}
	return c, nil
}

// AttachPaymentMethodInput contains parameters for attaching a tokenized payment method to a Customer.
type AttachPaymentMethodInput struct {
	MerchantID        string
	TenantID          string
	CustomerID        string
	ProviderMethodRef string
	Type              PaymentMethodType
	Brand             string
	Last4             string
	ExpMonth          int
	ExpYear           int
	Reusable          bool
	SetAsDefault      bool
	Metadata          map[string]string
}

// AttachPaymentMethod validates that ProviderMethodRef is a token (never a raw PAN/CVV)
// and associates it with the Customer.
func (e *Engine) AttachPaymentMethod(ctx context.Context, in AttachPaymentMethodInput) (*PaymentMethodRecord, error) {
	acct, prov, err := e.resolveMerchantAndProvider(in.MerchantID, in.TenantID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.ProviderMethodRef) == "" {
		return nil, fmt.Errorf("%w: ProviderMethodRef token is required", ErrInvalidAmount)
	}
	if err := ValidateNoRawCardData(in.ProviderMethodRef, in.Metadata); err != nil {
		return nil, err
	}
	if !prov.Capabilities().SupportsMethod(in.Type) {
		return nil, fmt.Errorf("%w: provider %s does not support method type %s", ErrUnsupportedOperation, prov.Name(), in.Type)
	}
	cust, err := e.store.GetCustomer(ctx, acct.MerchantID, in.TenantID, in.CustomerID)
	if err != nil {
		return nil, err
	}
	pm := &PaymentMethodRecord{
		ID:                GenerateID("pm"),
		MerchantID:        acct.MerchantID,
		TenantID:          cust.TenantID,
		CustomerID:        cust.ID,
		ProviderName:      prov.Name(),
		ProviderMethodRef: strings.TrimSpace(in.ProviderMethodRef),
		Type:              in.Type,
		Brand:             strings.TrimSpace(in.Brand),
		Last4:             strings.TrimSpace(in.Last4),
		ExpMonth:          in.ExpMonth,
		ExpYear:           in.ExpYear,
		Reusable:          in.Reusable,
		Metadata:          RedactMetadata(in.Metadata),
		CreatedAt:         e.nowFunc().UTC(),
	}
	if err := e.store.SavePaymentMethod(ctx, pm); err != nil {
		return nil, err
	}
	if in.SetAsDefault || cust.DefaultPaymentMethodID == "" {
		cust.DefaultPaymentMethodID = pm.ID
		_ = e.store.SaveCustomer(ctx, cust)
	}
	return pm, nil
}

// CreatePaymentInput specifies parameters for creating a payment or checkout session.
type CreatePaymentInput struct {
	MerchantID         string
	TenantID           string
	CustomerID         string
	PaymentMethodID    string
	PaymentMethodRef   string
	PaymentMethodType  PaymentMethodType
	Amount             Money
	LineItems          []LineItem
	Discount           Money
	Shipping           Money
	ExchangeRate       *ExchangeRate
	CaptureManual      bool
	ConfirmImmediately bool
	Description        string
	ReturnURL          string
	CancelURL          string
	IdempotencyKey     string
	CorrelationID      string
	Metadata           map[string]string
}

// CreatePayment executes a full server-validated, idempotency-protected payment creation workflow.
func (e *Engine) CreatePayment(ctx context.Context, in CreatePaymentInput) (*PaymentRecord, error) {
	acct, prov, err := e.resolveMerchantAndProvider(in.MerchantID, in.TenantID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.IdempotencyKey) == "" {
		return nil, fmt.Errorf("%w: IdempotencyKey is required for CreatePayment", ErrIdempotencyConflict)
	}
	if err := ValidateNoRawCardData(in.PaymentMethodRef, in.Metadata); err != nil {
		return nil, err
	}
	if in.ReturnURL != "" {
		if _, err := ValidateCheckoutReturnURL(in.ReturnURL, e.allowedReturnHosts...); err != nil {
			return nil, err
		}
	}
	if in.CancelURL != "" {
		if _, err := ValidateCheckoutReturnURL(in.CancelURL, e.allowedReturnHosts...); err != nil {
			return nil, err
		}
	}

	tenant := in.TenantID
	if tenant == "" {
		tenant = acct.TenantID
	}

	// 1. Server-side price calculation from LineItems if provided
	var breakdown *OrderBreakdown
	chargeAmount := in.Amount
	if len(in.LineItems) > 0 {
		cur := in.Amount.Currency
		if cur == "" {
			cur = in.LineItems[0].UnitPrice.Currency
		}
		bd, err := CalculateOrderTotal(cur, in.LineItems, in.Discount, in.Shipping, RoundHalfEven)
		if err != nil {
			return nil, err
		}
		breakdown = &bd
		if in.Amount.Amount == 0 {
			chargeAmount = bd.Total
		} else if in.Amount.Amount != bd.Total.Amount || in.Amount.Currency != bd.Total.Currency {
			return nil, fmt.Errorf("%w: submitted Amount (%s) does not match server-calculated LineItems total (%s)",
				ErrInvalidAmount, in.Amount, bd.Total)
		}
	}

	// 2. Explicit currency conversion if ExchangeRate is provided
	var convTrace *ConversionTrace
	if in.ExchangeRate != nil {
		converted, trace, err := ConvertMoney(chargeAmount, *in.ExchangeRate, RoundHalfEven, e.nowFunc())
		if err != nil {
			return nil, err
		}
		chargeAmount = converted
		convTrace = &trace
	}

	if err := chargeAmount.ValidatePositiveCharge(); err != nil {
		return nil, err
	}

	// 3. Resolve stored PaymentMethodRecord if PaymentMethodID is provided
	methodType := in.PaymentMethodType
	methodRef := strings.TrimSpace(in.PaymentMethodRef)
	if in.PaymentMethodID != "" {
		pm, err := e.store.GetPaymentMethod(ctx, acct.MerchantID, tenant, in.PaymentMethodID)
		if err != nil {
			return nil, err
		}
		if in.CustomerID != "" && pm.CustomerID != in.CustomerID {
			return nil, fmt.Errorf("%w: payment method %s does not belong to customer %s", ErrTenantMismatch, pm.ID, in.CustomerID)
		}
		methodType = pm.Type
		methodRef = pm.ProviderMethodRef
	}
	if methodType == "" {
		methodType = MethodCard
	}

	caps := prov.Capabilities()
	if !caps.SupportsCurrency(chargeAmount.Currency) {
		return nil, fmt.Errorf("%w: provider %s does not support currency %s", ErrUnsupportedOperation, prov.Name(), chargeAmount.Currency)
	}
	if !caps.SupportsMethod(methodType) {
		return nil, fmt.Errorf("%w: provider %s does not support payment method %s", ErrUnsupportedOperation, prov.Name(), methodType)
	}
	if in.CaptureManual && !caps.SupportsManualCapture {
		return nil, fmt.Errorf("%w: provider %s does not support manual capture", ErrUnsupportedOperation, prov.Name())
	}

	// 4. Scoped idempotency reservation & payload fingerprinting
	scopedKey := fmt.Sprintf("%s:%s:create_payment:%s", acct.MerchantID, tenant, strings.TrimSpace(in.IdempotencyKey))
	reqHash := computeFingerprint(
		acct.MerchantID,
		tenant,
		in.CustomerID,
		string(methodType),
		methodRef,
		chargeAmount.String(),
		fmt.Sprintf("manual=%v,confirm=%v", in.CaptureManual, in.ConfirmImmediately),
		in.Description,
	)

	existingIdem, existed, err := e.store.ReserveIdempotency(ctx, IdempotencyRecord{
		ScopedKey:   scopedKey,
		MerchantID:  acct.MerchantID,
		TenantID:    tenant,
		Operation:   "create_payment",
		Key:         strings.TrimSpace(in.IdempotencyKey),
		RequestHash: reqHash,
	})
	if err != nil {
		if errors.Is(err, ErrIdempotencyConflict) {
			e.idempotencyConflicts.Add(1)
		}
		return nil, err
	}
	if existed {
		e.idempotencyHits.Add(1)
		if existingIdem.State == IdemInProgress || existingIdem.State == IdemUncertain {
			return nil, ErrIdempotencyInProgress
		}
		if len(existingIdem.ResponseJSON) > 0 {
			var cached PaymentRecord
			if err := json.Unmarshal(existingIdem.ResponseJSON, &cached); err == nil {
				return &cached, nil
			}
		}
		if existingIdem.ResourceID != "" {
			return e.store.GetPayment(ctx, acct.MerchantID, tenant, existingIdem.ResourceID)
		}
	}

	// 5. Persist pre-flight StatusCreated PaymentRecord BEFORE calling external provider
	zeroCur := Money{Amount: 0, Currency: chargeAmount.Currency}
	now := e.nowFunc().UTC()
	rec := &PaymentRecord{
		ID:                  GenerateID("pay"),
		MerchantID:          acct.MerchantID,
		TenantID:            tenant,
		ProviderName:        prov.Name(),
		Environment:         acct.Environment,
		CustomerID:          in.CustomerID,
		PaymentMethodID:     in.PaymentMethodID,
		PaymentMethodType:   methodType,
		Status:              StatusCreated,
		CaptureManual:       in.CaptureManual,
		Amount:              chargeAmount,
		AuthorizedAmount:    zeroCur,
		CapturedAmount:      zeroCur,
		RefundedAmount:      zeroCur,
		FeeAmount:           zeroCur,
		NetSettlementAmount: zeroCur,
		Conversion:          convTrace,
		LineItems:           append([]LineItem(nil), in.LineItems...),
		OrderBreakdown:      breakdown,
		Description:         in.Description,
		ReturnURL:           in.ReturnURL,
		CancelURL:           in.CancelURL,
		IdempotencyKey:      strings.TrimSpace(in.IdempotencyKey),
		CorrelationID:       in.CorrelationID,
		Metadata:            RedactMetadata(in.Metadata),
		CreatedAt:           now,
		UpdatedAt:           now,
		ExpiresAt:           now.Add(24 * time.Hour),
	}
	if err := e.store.SavePayment(ctx, rec, 0); err != nil {
		_ = e.store.DeleteIdempotency(ctx, scopedKey)
		return nil, err
	}
	// Record ResourceID on the in-progress idempotency lock so crash recovery links them
	_ = e.store.CompleteIdempotency(ctx, scopedKey, IdemInProgress, rec.ID, nil)

	// 6. Execute provider charge/intent call
	provResp, provErr := prov.CreatePayment(ctx, acct, ProviderChargeRequest{
		LocalPaymentID:     rec.ID,
		Amount:             chargeAmount,
		CaptureManual:      in.CaptureManual,
		ConfirmImmediately: in.ConfirmImmediately,
		PaymentMethodType:  methodType,
		PaymentMethodRef:   methodRef,
		CustomerRef:        in.CustomerID,
		Description:        in.Description,
		ReturnURL:          in.ReturnURL,
		CancelURL:          in.CancelURL,
		IdempotencyKey:     rec.IdempotencyKey,
		CorrelationID:      in.CorrelationID,
		Metadata:           rec.Metadata,
	})

	if provErr != nil {
		if IsUncertainOutcome(provErr) {
			rec.Status = StatusUncertain
			rec.UncertainReason = provErr.Error()
			_ = e.store.SavePayment(ctx, rec, rec.Version)
			_ = e.store.CompleteIdempotency(ctx, scopedKey, IdemUncertain, rec.ID, nil)
			e.paymentsUncertain.Add(1)
			e.emit(PaymentEvent{
				EventType:     "payment.uncertain",
				MerchantID:    rec.MerchantID,
				TenantID:      rec.TenantID,
				PaymentID:     rec.ID,
				ProviderName:  rec.ProviderName,
				Status:        StatusUncertain,
				Amount:        rec.Amount,
				CorrelationID: rec.CorrelationID,
			})
			return cloneViaJSON(rec), provErr
		}

		rec.Status = StatusFailed
		var pe *PaymentError
		if errors.As(provErr, &pe) {
			rec.LastFailureCode = pe.Code
			rec.LastFailureMessage = pe.Message
			rec.ProviderRequestID = pe.ProviderRequestID
		} else {
			rec.LastFailureMessage = provErr.Error()
		}
		_ = e.store.SavePayment(ctx, rec, rec.Version)
		b, _ := json.Marshal(rec)
		_ = e.store.CompleteIdempotency(ctx, scopedKey, IdemCompleted, rec.ID, b)
		e.paymentsDeclined.Add(1)
		return cloneViaJSON(rec), provErr
	}

	rec.ProviderPaymentID = provResp.ProviderPaymentID
	rec.ProviderRequestID = provResp.ProviderRequestID
	rec.Status = provResp.Status
	rec.AuthorizedAmount = provResp.AuthorizedAmount
	rec.CapturedAmount = provResp.CapturedAmount
	rec.FeeAmount = provResp.FeeAmount
	rec.CheckoutURL = provResp.CheckoutURL
	rec.ClientNextAction = provResp.ClientNextAction
	recomputeNetSettlement(rec)

	if rec.Status == StatusCaptured && rec.CapturedAmount.Amount > 0 {
		rec.Captures = append(rec.Captures, CaptureRecord{
			ID:                GenerateID("cap"),
			ProviderCaptureID: provResp.ProviderPaymentID + "_auto",
			Amount:            rec.CapturedAmount,
			IdempotencyKey:    rec.IdempotencyKey,
			CapturedAt:        e.nowFunc().UTC(),
		})
		e.paymentsCaptured.Add(1)
	}

	if err := e.store.SavePayment(ctx, rec, rec.Version); err != nil {
		// Remote provider succeeded, but local save failed! Mark uncertain in memory/caller
		return cloneViaJSON(rec), fmt.Errorf("%w: provider succeeded (%s) but local persistence failed: %v", ErrUncertainOutcome, provResp.ProviderPaymentID, err)
	}
	b, _ := json.Marshal(rec)
	_ = e.store.CompleteIdempotency(ctx, scopedKey, IdemCompleted, rec.ID, b)
	e.paymentsCreated.Add(1)
	e.emit(PaymentEvent{
		EventType:         "payment." + string(rec.Status),
		MerchantID:        rec.MerchantID,
		TenantID:          rec.TenantID,
		PaymentID:         rec.ID,
		ProviderName:      rec.ProviderName,
		ProviderPaymentID: rec.ProviderPaymentID,
		Status:            rec.Status,
		Amount:            rec.Amount,
		CorrelationID:     rec.CorrelationID,
	})
	return cloneViaJSON(rec), nil
}

func recomputeNetSettlement(p *PaymentRecord) {
	netAmt := p.CapturedAmount.Amount - p.RefundedAmount.Amount - p.FeeAmount.Amount
	p.NetSettlementAmount = Money{
		Amount:   netAmt,
		Currency: p.Amount.Currency,
	}
}

// ConfirmPaymentInput specifies parameters for confirming a payment that requires action or confirmation.
type ConfirmPaymentInput struct {
	MerchantID       string
	TenantID         string
	PaymentID        string
	PaymentMethodRef string
	IdempotencyKey   string
}

// ConfirmPayment confirms a created or requires_action payment with the provider.
func (e *Engine) ConfirmPayment(ctx context.Context, in ConfirmPaymentInput) (*PaymentRecord, error) {
	acct, prov, err := e.resolveMerchantAndProvider(in.MerchantID, in.TenantID)
	if err != nil {
		return nil, err
	}
	p, err := e.store.GetPayment(ctx, acct.MerchantID, in.TenantID, in.PaymentID)
	if err != nil {
		return nil, err
	}
	if p.Status == StatusCaptured {
		return p, nil
	}
	if !CanTransitionPayment(p.Status, StatusCaptured) && !CanTransitionPayment(p.Status, StatusAuthorized) {
		return nil, fmt.Errorf("%w: cannot confirm payment in state %s", ErrInvalidStateTransition, p.Status)
	}
	resp, err := prov.ConfirmPayment(ctx, acct, p.ProviderPaymentID, in.PaymentMethodRef, in.IdempotencyKey)
	if err != nil {
		if IsUncertainOutcome(err) {
			p.Status = StatusUncertain
			p.UncertainReason = err.Error()
			_ = e.store.SavePayment(ctx, p, p.Version)
			e.paymentsUncertain.Add(1)
		}
		return nil, err
	}
	p.Status = resp.Status
	if resp.AuthorizedAmount.Amount > 0 {
		p.AuthorizedAmount = resp.AuthorizedAmount
	} else if p.Status == StatusAuthorized || p.Status == StatusCaptured {
		p.AuthorizedAmount = p.Amount
	}
	if resp.CapturedAmount.Amount > 0 {
		p.CapturedAmount = resp.CapturedAmount
	} else if p.Status == StatusCaptured {
		p.CapturedAmount = p.Amount
	}
	recomputeNetSettlement(p)
	if err := e.store.SavePayment(ctx, p, p.Version); err != nil {
		return nil, err
	}
	return p, nil
}

// CapturePaymentInput specifies parameters for full or partial capture of an authorized payment.
type CapturePaymentInput struct {
	MerchantID     string
	TenantID       string
	PaymentID      string
	Amount         Money // If Amount.Amount == 0, captures the full remaining authorized balance
	IdempotencyKey string
}

// CapturePayment captures all or part of an authorized (or partially captured) payment.
func (e *Engine) CapturePayment(ctx context.Context, in CapturePaymentInput) (*PaymentRecord, error) {
	acct, prov, err := e.resolveMerchantAndProvider(in.MerchantID, in.TenantID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.IdempotencyKey) == "" {
		return nil, fmt.Errorf("%w: IdempotencyKey is required for CapturePayment", ErrIdempotencyConflict)
	}
	p, err := e.store.GetPayment(ctx, acct.MerchantID, in.TenantID, in.PaymentID)
	if err != nil {
		return nil, err
	}

	remainingAuth := p.AuthorizedAmount.Amount - p.CapturedAmount.Amount
	captureAmt := in.Amount
	if captureAmt.Amount == 0 {
		captureAmt = Money{Amount: remainingAuth, Currency: p.Amount.Currency}
	}
	if err := ensureSameCurrency(captureAmt.Currency, p.Amount.Currency); err != nil {
		return nil, err
	}
	if captureAmt.Amount <= 0 {
		return nil, fmt.Errorf("%w: capture amount must be > 0", ErrInvalidAmount)
	}

	scopedKey := fmt.Sprintf("%s:%s:capture:%s:%s", acct.MerchantID, p.TenantID, p.ID, strings.TrimSpace(in.IdempotencyKey))
	reqHash := computeFingerprint(p.ID, captureAmt.String())
	existingIdem, existed, err := e.store.ReserveIdempotency(ctx, IdempotencyRecord{
		ScopedKey:   scopedKey,
		MerchantID:  acct.MerchantID,
		TenantID:    p.TenantID,
		Operation:   "capture_payment",
		Key:         strings.TrimSpace(in.IdempotencyKey),
		RequestHash: reqHash,
		ResourceID:  p.ID,
	})
	if err != nil {
		if errors.Is(err, ErrIdempotencyConflict) {
			e.idempotencyConflicts.Add(1)
		}
		return nil, err
	}
	if existed {
		e.idempotencyHits.Add(1)
		if existingIdem.State == IdemInProgress || existingIdem.State == IdemUncertain {
			return nil, ErrIdempotencyInProgress
		}
		if len(existingIdem.ResponseJSON) > 0 {
			var cached PaymentRecord
			if err := json.Unmarshal(existingIdem.ResponseJSON, &cached); err == nil {
				return &cached, nil
			}
		}
	}

	if p.Status != StatusAuthorized && p.Status != StatusPartiallyCaptured {
		_ = e.store.DeleteIdempotency(ctx, scopedKey)
		return nil, fmt.Errorf("%w: cannot capture payment in status %s", ErrInvalidStateTransition, p.Status)
	}
	if captureAmt.Amount > remainingAuth {
		_ = e.store.DeleteIdempotency(ctx, scopedKey)
		return nil, fmt.Errorf("%w: requested capture %s exceeds remaining authorized %d %s",
			ErrCaptureExceedsAuthorized, captureAmt, remainingAuth, p.Amount.Currency)
	}
	if captureAmt.Amount < remainingAuth && !prov.Capabilities().SupportsPartialCapture {
		_ = e.store.DeleteIdempotency(ctx, scopedKey)
		return nil, fmt.Errorf("%w: provider %s does not support partial capture", ErrUnsupportedOperation, prov.Name())
	}

	capResp, err := prov.CapturePayment(ctx, acct, p.ProviderPaymentID, captureAmt, in.IdempotencyKey)
	if err != nil {
		if IsUncertainOutcome(err) {
			p.Status = StatusUncertain
			p.UncertainReason = err.Error()
			_ = e.store.SavePayment(ctx, p, p.Version)
			_ = e.store.CompleteIdempotency(ctx, scopedKey, IdemUncertain, p.ID, nil)
			e.paymentsUncertain.Add(1)
			return nil, err
		}
		_ = e.store.DeleteIdempotency(ctx, scopedKey)
		return nil, err
	}

	p.CapturedAmount.Amount += captureAmt.Amount
	if p.CapturedAmount.Amount < p.AuthorizedAmount.Amount {
		p.Status = StatusPartiallyCaptured
	} else {
		p.Status = StatusCaptured
	}
	p.Captures = append(p.Captures, CaptureRecord{
		ID:                GenerateID("cap"),
		ProviderCaptureID: capResp.ProviderCaptureID,
		Amount:            captureAmt,
		IdempotencyKey:    in.IdempotencyKey,
		CapturedAt:        e.nowFunc().UTC(),
	})
	recomputeNetSettlement(p)
	if err := e.store.SavePayment(ctx, p, p.Version); err != nil {
		return nil, err
	}
	b, _ := json.Marshal(p)
	_ = e.store.CompleteIdempotency(ctx, scopedKey, IdemCompleted, p.ID, b)
	e.paymentsCaptured.Add(1)
	e.emit(PaymentEvent{
		EventType:         "payment.captured",
		MerchantID:        p.MerchantID,
		TenantID:          p.TenantID,
		PaymentID:         p.ID,
		ProviderName:      p.ProviderName,
		ProviderPaymentID: p.ProviderPaymentID,
		Status:            p.Status,
		Amount:            captureAmt,
	})
	return p, nil
}

// CancelPaymentInput specifies parameters for canceling/voiding an uncaptured payment.
type CancelPaymentInput struct {
	MerchantID     string
	TenantID       string
	PaymentID      string
	IdempotencyKey string
}

// CancelPayment voids an uncaptured authorization or cancels a created/requires_action payment.
func (e *Engine) CancelPayment(ctx context.Context, in CancelPaymentInput) (*PaymentRecord, error) {
	acct, prov, err := e.resolveMerchantAndProvider(in.MerchantID, in.TenantID)
	if err != nil {
		return nil, err
	}
	p, err := e.store.GetPayment(ctx, acct.MerchantID, in.TenantID, in.PaymentID)
	if err != nil {
		return nil, err
	}
	if p.Status == StatusCanceled {
		return p, nil
	}
	if !CanTransitionPayment(p.Status, StatusCanceled) {
		return nil, fmt.Errorf("%w: cannot cancel payment in status %s", ErrInvalidStateTransition, p.Status)
	}
	if p.ProviderPaymentID != "" {
		if _, err := prov.CancelPayment(ctx, acct, p.ProviderPaymentID, in.IdempotencyKey); err != nil {
			return nil, err
		}
	}
	p.Status = StatusCanceled
	if err := e.store.SavePayment(ctx, p, p.Version); err != nil {
		return nil, err
	}
	e.paymentsCanceled.Add(1)
	return p, nil
}

// ExpirePayment transitions an abandoned created/requires_action/authorized payment to StatusExpired.
func (e *Engine) ExpirePayment(ctx context.Context, merchantID, tenantID, paymentID string) (*PaymentRecord, error) {
	p, err := e.store.GetPayment(ctx, merchantID, tenantID, paymentID)
	if err != nil {
		return nil, err
	}
	if !CanTransitionPayment(p.Status, StatusExpired) {
		return nil, fmt.Errorf("%w: cannot expire payment in status %s", ErrInvalidStateTransition, p.Status)
	}
	p.Status = StatusExpired
	if err := e.store.SavePayment(ctx, p, p.Version); err != nil {
		return nil, err
	}
	return p, nil
}

// RefundPaymentInput specifies parameters for a full or partial refund.
type RefundPaymentInput struct {
	MerchantID     string
	TenantID       string
	PaymentID      string
	Amount         Money // If Amount.Amount == 0, refunds the full remaining captured balance
	Reason         string
	IdempotencyKey string
}

// RefundPayment executes a full or partial refund against a captured payment, enforcing cumulative refund limits.
func (e *Engine) RefundPayment(ctx context.Context, in RefundPaymentInput) (*PaymentRecord, error) {
	acct, prov, err := e.resolveMerchantAndProvider(in.MerchantID, in.TenantID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.IdempotencyKey) == "" {
		return nil, fmt.Errorf("%w: IdempotencyKey is required for RefundPayment", ErrIdempotencyConflict)
	}
	p, err := e.store.GetPayment(ctx, acct.MerchantID, in.TenantID, in.PaymentID)
	if err != nil {
		return nil, err
	}

	refundable := p.CapturedAmount.Amount - p.RefundedAmount.Amount
	refundAmt := in.Amount
	if refundAmt.Amount == 0 {
		refundAmt = Money{Amount: refundable, Currency: p.Amount.Currency}
	}
	if err := ensureSameCurrency(refundAmt.Currency, p.Amount.Currency); err != nil {
		return nil, err
	}
	if refundAmt.Amount <= 0 {
		return nil, fmt.Errorf("%w: refund amount must be > 0", ErrInvalidAmount)
	}

	scopedKey := fmt.Sprintf("%s:%s:refund:%s:%s", acct.MerchantID, p.TenantID, p.ID, strings.TrimSpace(in.IdempotencyKey))
	reqHash := computeFingerprint(p.ID, refundAmt.String(), in.Reason)
	existingIdem, existed, err := e.store.ReserveIdempotency(ctx, IdempotencyRecord{
		ScopedKey:   scopedKey,
		MerchantID:  acct.MerchantID,
		TenantID:    p.TenantID,
		Operation:   "refund_payment",
		Key:         strings.TrimSpace(in.IdempotencyKey),
		RequestHash: reqHash,
		ResourceID:  p.ID,
	})
	if err != nil {
		if errors.Is(err, ErrIdempotencyConflict) {
			e.idempotencyConflicts.Add(1)
		}
		return nil, err
	}
	if existed {
		e.idempotencyHits.Add(1)
		if existingIdem.State == IdemInProgress || existingIdem.State == IdemUncertain {
			return nil, ErrIdempotencyInProgress
		}
		if len(existingIdem.ResponseJSON) > 0 {
			var cached PaymentRecord
			if err := json.Unmarshal(existingIdem.ResponseJSON, &cached); err == nil {
				return &cached, nil
			}
		}
	}

	if p.Status != StatusCaptured && p.Status != StatusPartiallyCaptured && p.Status != StatusPartiallyRefunded {
		_ = e.store.DeleteIdempotency(ctx, scopedKey)
		return nil, fmt.Errorf("%w: cannot refund payment in status %s", ErrInvalidStateTransition, p.Status)
	}
	if refundAmt.Amount > refundable {
		_ = e.store.DeleteIdempotency(ctx, scopedKey)
		return nil, fmt.Errorf("%w: requested refund %s exceeds remaining refundable %d %s",
			ErrRefundExceedsCaptured, refundAmt, refundable, p.Amount.Currency)
	}
	if refundAmt.Amount < refundable && !prov.Capabilities().SupportsPartialRefund {
		_ = e.store.DeleteIdempotency(ctx, scopedKey)
		return nil, fmt.Errorf("%w: provider %s does not support partial refund", ErrUnsupportedOperation, prov.Name())
	}

	refResp, err := prov.RefundPayment(ctx, acct, p.ProviderPaymentID, refundAmt, in.Reason, in.IdempotencyKey)
	if err != nil {
		if IsUncertainOutcome(err) {
			p.Status = StatusUncertain
			p.UncertainReason = err.Error()
			_ = e.store.SavePayment(ctx, p, p.Version)
			_ = e.store.CompleteIdempotency(ctx, scopedKey, IdemUncertain, p.ID, nil)
			e.paymentsUncertain.Add(1)
			return nil, err
		}
		_ = e.store.DeleteIdempotency(ctx, scopedKey)
		return nil, err
	}

	p.RefundedAmount.Amount += refundAmt.Amount
	if p.RefundedAmount.Amount < p.CapturedAmount.Amount {
		p.Status = StatusPartiallyRefunded
	} else {
		p.Status = StatusRefunded
	}
	p.Refunds = append(p.Refunds, RefundRecord{
		ID:               GenerateID("re"),
		ProviderRefundID: refResp.ProviderRefundID,
		Amount:           refundAmt,
		Reason:           in.Reason,
		Status:           refResp.RefundStatus,
		IdempotencyKey:   in.IdempotencyKey,
		CreatedAt:        e.nowFunc().UTC(),
	})
	recomputeNetSettlement(p)
	if err := e.store.SavePayment(ctx, p, p.Version); err != nil {
		return nil, err
	}
	b, _ := json.Marshal(p)
	_ = e.store.CompleteIdempotency(ctx, scopedKey, IdemCompleted, p.ID, b)
	e.paymentsRefunded.Add(1)
	e.emit(PaymentEvent{
		EventType:         "payment.refunded",
		MerchantID:        p.MerchantID,
		TenantID:          p.TenantID,
		PaymentID:         p.ID,
		ProviderName:      p.ProviderName,
		ProviderPaymentID: p.ProviderPaymentID,
		Status:            p.Status,
		Amount:            refundAmt,
	})
	return p, nil
}

// GetPayment retrieves a PaymentRecord while enforcing merchant and tenant isolation.
func (e *Engine) GetPayment(ctx context.Context, merchantID, tenantID, paymentID string) (*PaymentRecord, error) {
	return e.store.GetPayment(ctx, merchantID, tenantID, paymentID)
}

// SearchPayments queries transaction history with merchant/tenant/status/currency/metadata filtering.
func (e *Engine) SearchPayments(ctx context.Context, filter PaymentFilter) ([]*PaymentRecord, error) {
	return e.store.SearchPayments(ctx, filter)
}

// ============================================================================
// Subscriptions, Recurring Billing, Trials, Proration & Failed-Payment Recovery
// ============================================================================

// CreatePlan registers a recurring billing Plan for a merchant.
func (e *Engine) CreatePlan(ctx context.Context, plan Plan) error {
	if _, _, err := e.resolveMerchantAndProvider(plan.MerchantID, ""); err != nil {
		return err
	}
	if strings.TrimSpace(plan.ID) == "" {
		return errors.New("payment: Plan.ID is required")
	}
	if err := plan.Amount.ValidatePositiveCharge(); err != nil {
		return err
	}
	if plan.Interval != IntervalWeek && plan.Interval != IntervalMonth && plan.Interval != IntervalYear {
		return fmt.Errorf("%w: unsupported BillingInterval %q", ErrInvalidAmount, plan.Interval)
	}
	return e.store.SavePlan(ctx, plan)
}

func addBillingInterval(t time.Time, interval BillingInterval) time.Time {
	switch interval {
	case IntervalWeek:
		return t.AddDate(0, 0, 7)
	case IntervalYear:
		return t.AddDate(1, 0, 0)
	default:
		return t.AddDate(0, 1, 0)
	}
}

// CreateSubscriptionInput configures a customer's enrollment into a recurring Plan.
type CreateSubscriptionInput struct {
	MerchantID      string
	TenantID        string
	CustomerID      string
	PlanID          string
	PaymentMethodID string
	IdempotencyKey  string
}

// CreateSubscription enrolls a customer into a recurring Plan, starting in SubTrialing (if Plan.TrialDays > 0)
// or immediately invoicing and charging the first billing period.
func (e *Engine) CreateSubscription(ctx context.Context, in CreateSubscriptionInput) (*Subscription, *Invoice, error) {
	acct, _, err := e.resolveMerchantAndProvider(in.MerchantID, in.TenantID)
	if err != nil {
		return nil, nil, err
	}
	cust, err := e.store.GetCustomer(ctx, acct.MerchantID, in.TenantID, in.CustomerID)
	if err != nil {
		return nil, nil, err
	}
	plan, err := e.store.GetPlan(ctx, acct.MerchantID, in.PlanID)
	if err != nil {
		return nil, nil, err
	}
	pmID := in.PaymentMethodID
	if pmID == "" {
		pmID = cust.DefaultPaymentMethodID
	}
	if pmID == "" {
		return nil, nil, fmt.Errorf("%w: subscription requires a reusable PaymentMethodID", ErrInvalidAmount)
	}
	pm, err := e.store.GetPaymentMethod(ctx, acct.MerchantID, cust.TenantID, pmID)
	if err != nil {
		return nil, nil, err
	}
	if !pm.Reusable {
		return nil, nil, fmt.Errorf("%w: payment method %s is not marked Reusable for recurring billing", ErrUnsupportedOperation, pm.ID)
	}

	now := e.nowFunc().UTC()
	sub := &Subscription{
		ID:                 GenerateID("sub"),
		MerchantID:         acct.MerchantID,
		TenantID:           cust.TenantID,
		CustomerID:         cust.ID,
		PlanID:             plan.ID,
		PaymentMethodID:    pm.ID,
		CurrentPeriodStart: now,
		CurrentPeriodEnd:   addBillingInterval(now, plan.Interval),
		CreatedAt:          now,
		UpdatedAt:          now,
	}

	if plan.TrialDays > 0 {
		sub.Status = SubTrialing
		sub.TrialEnd = now.AddDate(0, 0, plan.TrialDays)
		sub.CurrentPeriodEnd = sub.TrialEnd
		if err := e.store.SaveSubscription(ctx, sub); err != nil {
			return nil, nil, err
		}
		e.subscriptionsCreated.Add(1)
		return sub, nil, nil
	}

	sub.Status = SubActive
	if err := e.store.SaveSubscription(ctx, sub); err != nil {
		return nil, nil, err
	}
	e.subscriptionsCreated.Add(1)

	inv, _, err := e.ProcessBillingCycle(ctx, acct.MerchantID, cust.TenantID, sub.ID, now)
	updatedSub, _ := e.store.GetSubscription(ctx, acct.MerchantID, cust.TenantID, sub.ID)
	if updatedSub != nil {
		sub = updatedSub
	}
	return sub, inv, err
}

// ChangePlanInput configures an mid-cycle upgrade or downgrade with exact integer proration.
type ChangePlanInput struct {
	MerchantID     string
	TenantID       string
	SubscriptionID string
	NewPlanID      string
	AsOf           time.Time
	IdempotencyKey string
}

// ChangeSubscriptionPlan switches a subscription to NewPlanID and generates an immediate prorated
// invoice (or credit) based on the exact fraction of remaining seconds in the current billing period.
func (e *Engine) ChangeSubscriptionPlan(ctx context.Context, in ChangePlanInput) (*Subscription, *Invoice, error) {
	acct, _, err := e.resolveMerchantAndProvider(in.MerchantID, in.TenantID)
	if err != nil {
		return nil, nil, err
	}
	sub, err := e.store.GetSubscription(ctx, acct.MerchantID, in.TenantID, in.SubscriptionID)
	if err != nil {
		return nil, nil, err
	}
	oldPlan, err := e.store.GetPlan(ctx, acct.MerchantID, sub.PlanID)
	if err != nil {
		return nil, nil, err
	}
	newPlan, err := e.store.GetPlan(ctx, acct.MerchantID, in.NewPlanID)
	if err != nil {
		return nil, nil, err
	}
	if err := ensureSameCurrency(oldPlan.Amount.Currency, newPlan.Amount.Currency); err != nil {
		return nil, nil, err
	}

	asOf := in.AsOf
	if asOf.IsZero() {
		asOf = e.nowFunc().UTC()
	}
	totalPeriodSec := int64(sub.CurrentPeriodEnd.Sub(sub.CurrentPeriodStart).Seconds())
	remainingSec := int64(sub.CurrentPeriodEnd.Sub(asOf).Seconds())
	if totalPeriodSec <= 0 {
		totalPeriodSec = 1
	}
	if remainingSec < 0 {
		remainingSec = 0
	}
	if remainingSec > totalPeriodSec {
		remainingSec = totalPeriodSec
	}

	diffMinor := newPlan.Amount.Amount - oldPlan.Amount.Amount
	proratedMinor, err := divideBigRational(diffMinor, remainingSec, totalPeriodSec, RoundHalfEven)
	if err != nil {
		return nil, nil, err
	}
	prorationMoney := Money{Amount: proratedMinor, Currency: newPlan.Amount.Currency}

	sub.PlanID = newPlan.ID
	if err := e.store.SaveSubscription(ctx, sub); err != nil {
		return nil, nil, err
	}

	inv := &Invoice{
		ID:             GenerateID("inv"),
		MerchantID:     sub.MerchantID,
		TenantID:       sub.TenantID,
		CustomerID:     sub.CustomerID,
		SubscriptionID: sub.ID,
		AmountDue:      prorationMoney,
		AmountPaid:     Money{Amount: 0, Currency: newPlan.Amount.Currency},
		ProrationDelta: prorationMoney,
		Status:         InvoiceOpen,
		Description:    fmt.Sprintf("Plan change %s -> %s proration", oldPlan.ID, newPlan.ID),
		CreatedAt:      asOf,
		UpdatedAt:      asOf,
	}

	if prorationMoney.Amount <= 0 {
		inv.Status = InvoicePaid
		_ = e.store.SaveInvoice(ctx, inv)
		return sub, inv, nil
	}

	if err := e.store.SaveInvoice(ctx, inv); err != nil {
		return nil, nil, err
	}
	idem := in.IdempotencyKey
	if idem == "" {
		idem = "plan_change_" + inv.ID
	}
	pay, err := e.CreatePayment(ctx, CreatePaymentInput{
		MerchantID:         sub.MerchantID,
		TenantID:           sub.TenantID,
		CustomerID:         sub.CustomerID,
		PaymentMethodID:    sub.PaymentMethodID,
		Amount:             prorationMoney,
		ConfirmImmediately: true,
		Description:        inv.Description,
		IdempotencyKey:     idem,
	})
	if err != nil {
		inv.AttemptCount++
		_ = e.store.SaveInvoice(ctx, inv)
		return sub, inv, err
	}
	inv.PaymentID = pay.ID
	inv.AmountPaid = pay.CapturedAmount
	inv.Status = InvoicePaid
	inv.AttemptCount = 1
	_ = e.store.SaveInvoice(ctx, inv)
	e.invoicesPaid.Add(1)
	return sub, inv, nil
}

// ProcessBillingCycle generates an Invoice for a Subscription and attempts payment collection.
// If payment is declined, the Subscription transitions to SubPastDue with a scheduled retry.
func (e *Engine) ProcessBillingCycle(ctx context.Context, merchantID, tenantID, subID string, asOf time.Time) (*Invoice, *PaymentRecord, error) {
	acct, _, err := e.resolveMerchantAndProvider(merchantID, tenantID)
	if err != nil {
		return nil, nil, err
	}
	sub, err := e.store.GetSubscription(ctx, acct.MerchantID, tenantID, subID)
	if err != nil {
		return nil, nil, err
	}
	plan, err := e.store.GetPlan(ctx, acct.MerchantID, sub.PlanID)
	if err != nil {
		return nil, nil, err
	}
	if asOf.IsZero() {
		asOf = e.nowFunc().UTC()
	}

	inv := &Invoice{
		ID:             GenerateID("inv"),
		MerchantID:     sub.MerchantID,
		TenantID:       sub.TenantID,
		CustomerID:     sub.CustomerID,
		SubscriptionID: sub.ID,
		AmountDue:      plan.Amount,
		AmountPaid:     Money{Amount: 0, Currency: plan.Amount.Currency},
		ProrationDelta: Money{Amount: 0, Currency: plan.Amount.Currency},
		Status:         InvoiceOpen,
		AttemptCount:   1,
		Description:    fmt.Sprintf("Subscription %s (%s)", plan.Name, plan.Interval),
		CreatedAt:      asOf,
		UpdatedAt:      asOf,
	}
	if err := e.store.SaveInvoice(ctx, inv); err != nil {
		return nil, nil, err
	}

	pay, payErr := e.CreatePayment(ctx, CreatePaymentInput{
		MerchantID:         sub.MerchantID,
		TenantID:           sub.TenantID,
		CustomerID:         sub.CustomerID,
		PaymentMethodID:    sub.PaymentMethodID,
		Amount:             plan.Amount,
		ConfirmImmediately: true,
		Description:        inv.Description,
		IdempotencyKey:     "cycle_" + inv.ID + "_attempt_1",
	})
	if pay != nil {
		inv.PaymentID = pay.ID
	}
	if payErr != nil {
		sub.Status = SubPastDue
		sub.FailedAttemptCount++
		sub.NextRetryAt = asOf.Add(24 * time.Hour)
		_ = e.store.SaveSubscription(ctx, sub)
		_ = e.store.SaveInvoice(ctx, inv)
		e.invoicesFailed.Add(1)
		return inv, pay, payErr
	}

	inv.Status = InvoicePaid
	inv.AmountPaid = pay.CapturedAmount
	_ = e.store.SaveInvoice(ctx, inv)

	sub.Status = SubActive
	sub.FailedAttemptCount = 0
	sub.NextRetryAt = time.Time{}
	sub.CurrentPeriodStart = asOf
	sub.CurrentPeriodEnd = addBillingInterval(asOf, plan.Interval)
	_ = e.store.SaveSubscription(ctx, sub)
	e.invoicesPaid.Add(1)
	return inv, pay, nil
}

// RetryInvoicePayment attempts to collect an open/past-due Invoice using an updated PaymentMethodID
// and recovers the Subscription to SubActive upon success.
func (e *Engine) RetryInvoicePayment(ctx context.Context, merchantID, tenantID, invoiceID, newPaymentMethodID, idempotencyKey string) (*Invoice, *PaymentRecord, error) {
	acct, _, err := e.resolveMerchantAndProvider(merchantID, tenantID)
	if err != nil {
		return nil, nil, err
	}
	inv, err := e.store.GetInvoice(ctx, acct.MerchantID, tenantID, invoiceID)
	if err != nil {
		return nil, nil, err
	}
	if inv.Status == InvoicePaid {
		p, _ := e.store.GetPayment(ctx, acct.MerchantID, tenantID, inv.PaymentID)
		return inv, p, nil
	}
	sub, err := e.store.GetSubscription(ctx, acct.MerchantID, tenantID, inv.SubscriptionID)
	if err != nil {
		return nil, nil, err
	}
	if newPaymentMethodID != "" {
		sub.PaymentMethodID = newPaymentMethodID
		_ = e.store.SaveSubscription(ctx, sub)
	}
	inv.AttemptCount++
	if idempotencyKey == "" {
		idempotencyKey = fmt.Sprintf("retry_%s_attempt_%d", inv.ID, inv.AttemptCount)
	}

	pay, payErr := e.CreatePayment(ctx, CreatePaymentInput{
		MerchantID:         sub.MerchantID,
		TenantID:           sub.TenantID,
		CustomerID:         sub.CustomerID,
		PaymentMethodID:    sub.PaymentMethodID,
		Amount:             inv.AmountDue,
		ConfirmImmediately: true,
		Description:        inv.Description + " (recovery)",
		IdempotencyKey:     idempotencyKey,
	})
	if pay != nil {
		inv.PaymentID = pay.ID
	}
	if payErr != nil {
		sub.FailedAttemptCount++
		_ = e.store.SaveSubscription(ctx, sub)
		_ = e.store.SaveInvoice(ctx, inv)
		e.invoicesFailed.Add(1)
		return inv, pay, payErr
	}

	inv.Status = InvoicePaid
	inv.AmountPaid = pay.CapturedAmount
	_ = e.store.SaveInvoice(ctx, inv)

	sub.Status = SubActive
	sub.FailedAttemptCount = 0
	sub.NextRetryAt = time.Time{}
	_ = e.store.SaveSubscription(ctx, sub)
	e.invoicesPaid.Add(1)
	return inv, pay, nil
}

// ============================================================================
// Disputes, Chargebacks & Authoritative State Reconciliation
// ============================================================================

// OpenDisputeInput records a chargeback/dispute against a captured payment.
type OpenDisputeInput struct {
	MerchantID        string
	TenantID          string
	PaymentID         string
	ProviderDisputeID string
	Amount            Money
	FeeAmount         Money
	Reason            string
}

// OpenDispute transitions a payment to StatusDisputed and records the dispute and chargeback fee.
func (e *Engine) OpenDispute(ctx context.Context, in OpenDisputeInput) (*PaymentRecord, error) {
	p, err := e.store.GetPayment(ctx, in.MerchantID, in.TenantID, in.PaymentID)
	if err != nil {
		return nil, err
	}
	if !CanTransitionPayment(p.Status, StatusDisputed) {
		return nil, fmt.Errorf("%w: cannot open dispute on payment in status %s", ErrInvalidStateTransition, p.Status)
	}
	dispAmt := in.Amount
	if dispAmt.Amount == 0 {
		dispAmt = p.CapturedAmount
	}
	if in.FeeAmount.Currency == "" {
		in.FeeAmount.Currency = p.Amount.Currency
	}
	p.Status = StatusDisputed
	p.FeeAmount.Amount += in.FeeAmount.Amount
	p.Disputes = append(p.Disputes, DisputeRecord{
		ID:                GenerateID("dp"),
		ProviderDisputeID: in.ProviderDisputeID,
		Amount:            dispAmt,
		FeeAmount:         in.FeeAmount,
		Reason:            in.Reason,
		Status:            DisputeNeedsResponse,
		OpenedAt:          e.nowFunc().UTC(),
	})
	recomputeNetSettlement(p)
	if err := e.store.SavePayment(ctx, p, p.Version); err != nil {
		return nil, err
	}
	e.disputesOpened.Add(1)
	return p, nil
}

// ResolveDisputeInput records the outcome (won or lost) of an active dispute.
type ResolveDisputeInput struct {
	MerchantID    string
	TenantID      string
	PaymentID     string
	DisputeID     string
	Outcome       DisputeStatus // DisputeWon or DisputeLost
	EvidenceNotes string
}

// ResolveDispute updates the dispute record and transitions the payment back to StatusCaptured (if won)
// or StatusRefunded (if lost).
func (e *Engine) ResolveDispute(ctx context.Context, in ResolveDisputeInput) (*PaymentRecord, error) {
	p, err := e.store.GetPayment(ctx, in.MerchantID, in.TenantID, in.PaymentID)
	if err != nil {
		return nil, err
	}
	found := false
	for i := range p.Disputes {
		if p.Disputes[i].ID == in.DisputeID || p.Disputes[i].ProviderDisputeID == in.DisputeID {
			p.Disputes[i].Status = in.Outcome
			p.Disputes[i].EvidenceNotes = in.EvidenceNotes
			p.Disputes[i].ResolvedAt = e.nowFunc().UTC()
			found = true
			if in.Outcome == DisputeLost {
				p.RefundedAmount = p.CapturedAmount
				p.Status = StatusRefunded
			} else if in.Outcome == DisputeWon {
				if p.RefundedAmount.Amount > 0 {
					p.Status = StatusPartiallyRefunded
				} else {
					p.Status = StatusCaptured
				}
			}
			break
		}
	}
	if !found {
		return nil, ErrNotFound
	}
	recomputeNetSettlement(p)
	if err := e.store.SavePayment(ctx, p, p.Version); err != nil {
		return nil, err
	}
	return p, nil
}

// ReconciliationReport summarizes the comparison and healing between local Store state and Provider state.
type ReconciliationReport struct {
	PaymentID         string        `json:"payment_id"`
	ProviderPaymentID string        `json:"provider_payment_id"`
	PreviousStatus    PaymentStatus `json:"previous_status"`
	ReconciledStatus  PaymentStatus `json:"reconciled_status"`
	DiscrepancyFound  bool          `json:"discrepancy_found"`
	Healed            bool          `json:"healed"`
	Notes             string        `json:"notes,omitempty"`
	ReconciledAt      time.Time     `json:"reconciled_at"`
}

// ReconcilePayment queries the provider for the authoritative state of paymentID,
// heals StatusUncertain or out-of-sync local records, and updates idempotency state.
func (e *Engine) ReconcilePayment(ctx context.Context, merchantID, tenantID, paymentID string) (*ReconciliationReport, error) {
	acct, prov, err := e.resolveMerchantAndProvider(merchantID, tenantID)
	if err != nil {
		return nil, err
	}
	p, err := e.store.GetPayment(ctx, acct.MerchantID, tenantID, paymentID)
	if err != nil {
		return nil, err
	}

	lookupKey := p.ProviderPaymentID
	if lookupKey == "" {
		lookupKey = p.IdempotencyKey
	}
	remote, fetchErr := prov.FetchPayment(ctx, acct, lookupKey)
	report := &ReconciliationReport{
		PaymentID:         p.ID,
		ProviderPaymentID: p.ProviderPaymentID,
		PreviousStatus:    p.Status,
		ReconciledStatus:  p.Status,
		ReconciledAt:      e.nowFunc().UTC(),
	}

	if fetchErr != nil {
		if errors.Is(fetchErr, ErrNotFound) && p.Status == StatusUncertain {
			// Provider never received the charge before network drop; safe to mark StatusFailed
			p.Status = StatusFailed
			p.UncertainReason = "reconciled_not_found_at_provider"
			_ = e.store.SavePayment(ctx, p, p.Version)
			scopedKey := fmt.Sprintf("%s:%s:create_payment:%s", acct.MerchantID, p.TenantID, p.IdempotencyKey)
			_ = e.store.DeleteIdempotency(ctx, scopedKey)
			report.ReconciledStatus = StatusFailed
			report.DiscrepancyFound = true
			report.Healed = true
			report.Notes = "operation never reached provider; marked failed and released idempotency lock"
			e.paymentsReconciled.Add(1)
			return report, nil
		}
		return nil, fetchErr
	}

	discrepancy := p.Status != remote.Status ||
		p.CapturedAmount.Amount != remote.CapturedAmount.Amount ||
		p.RefundedAmount.Amount != remote.RefundedAmount.Amount ||
		p.ProviderPaymentID == ""

	if discrepancy {
		report.DiscrepancyFound = true
		p.ProviderPaymentID = remote.ProviderPaymentID
		p.Status = remote.Status
		p.AuthorizedAmount = remote.AuthorizedAmount
		p.CapturedAmount = remote.CapturedAmount
		if remote.RefundedAmount.Amount > p.RefundedAmount.Amount {
			p.RefundedAmount = remote.RefundedAmount
		}
		if remote.FeeAmount.Amount > 0 {
			p.FeeAmount = remote.FeeAmount
		}
		p.UncertainReason = ""
		recomputeNetSettlement(p)
		if err := e.store.SavePayment(ctx, p, p.Version); err != nil {
			return nil, err
		}
		scopedKey := fmt.Sprintf("%s:%s:create_payment:%s", acct.MerchantID, p.TenantID, p.IdempotencyKey)
		b, _ := json.Marshal(p)
		_ = e.store.CompleteIdempotency(ctx, scopedKey, IdemCompleted, p.ID, b)
		report.ProviderPaymentID = p.ProviderPaymentID
		report.ReconciledStatus = p.Status
		report.Healed = true
		report.Notes = fmt.Sprintf("healed status %s -> %s", report.PreviousStatus, p.Status)
		e.paymentsReconciled.Add(1)
	}
	return report, nil
}

// ReconcileUncertainPayments scans all StatusUncertain payments for merchantID and reconciles them against the provider.
func (e *Engine) ReconcileUncertainPayments(ctx context.Context, merchantID string) ([]*ReconciliationReport, error) {
	uncertainList, err := e.store.SearchPayments(ctx, PaymentFilter{
		MerchantID: merchantID,
		Status:     StatusUncertain,
	})
	if err != nil {
		return nil, err
	}
	var reports []*ReconciliationReport
	for _, p := range uncertainList {
		rep, err := e.ReconcilePayment(ctx, p.MerchantID, p.TenantID, p.ID)
		if err != nil {
			return reports, err
		}
		reports = append(reports, rep)
	}
	return reports, nil
}
