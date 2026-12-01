package admin

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/mail"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/notify"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/pdf"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/vector"
	"github.com/ericsonweah/rawgo/primitives/webrtc"
)

const (
	AdminBookingMerchantID      = "merch_admin_booking"
	AdminLedgerCashAccount      = "1100"
	AdminLedgerDeferredAccount  = "2200"
	AdminLedgerRecognizedRevAcc = "4100"
)

// PackBookingEcosystemBridge satisfies rawadmin.BookingEcosystemBridge for mvc/packs/admin,
// wiring Panel's native V12 Booking & Events OS to payment.Engine, ledger.Engine, pdf.Document,
// mail.MemoryTransport, notify.Dispatcher, and signed time-gated native WebRTC rooms.
type PackBookingEcosystemBridge struct {
	Panel      *rawadmin.Panel
	Payments   *payment.Engine
	MerchantID string
	Ledger     *ledger.Engine
	Mail       *mail.MemoryTransport
	Notify     *notify.Dispatcher
	Secret     []byte
	BaseURL    string

	mu       sync.RWMutex
	rtcRooms map[string]string // roomID -> SDP offer
}

// NewPackBookingEcosystemBridge constructs a zero-goroutine BookingEcosystemBridge for panel.
func NewPackBookingEcosystemBridge(panel *rawadmin.Panel, secret []byte, baseURL string) (*PackBookingEcosystemBridge, error) {
	if len(secret) < 16 {
		secret = []byte("rawgo-admin-v12-booking-secret32")
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "https://admin.rawgo.local"
	}
	payEng, err := payment.NewEngine(payment.EngineConfig{
		Store: payment.NewMemoryStore(),
		Providers: []payment.Provider{
			payment.NewDeterministicProvider("deterministic"),
		},
		Merchants: []payment.MerchantAccount{{
			MerchantID:     AdminBookingMerchantID,
			TenantID:       "default",
			ProviderName:   "deterministic",
			Environment:    payment.EnvSandbox,
			SecretKey:      "sk_test_admin_booking_deterministic",
			FeeRateBPS:     290,
			FixedFeeMinor:  30,
			WebhookSecrets: [][]byte{secret},
		}},
		AllowedReturnHosts: []string{"localhost", "127.0.0.1", "admin.rawgo.local"},
	})
	if err != nil {
		return nil, err
	}
	led := ledger.NewEngine()
	_ = led.RegisterAccount(ledger.AccountSpec{ID: AdminLedgerCashAccount, Name: "Cash & Clearing", Type: ledger.AccountAsset, Currency: "USD"})
	_ = led.RegisterAccount(ledger.AccountSpec{ID: AdminLedgerDeferredAccount, Name: "Deferred Booking Revenue", Type: ledger.AccountLiability, Currency: "USD"})
	_ = led.RegisterAccount(ledger.AccountSpec{ID: AdminLedgerRecognizedRevAcc, Name: "Earned Booking Revenue", Type: ledger.AccountRevenue, Currency: "USD"})

	nd, err := notify.New(notify.Config{
		DefaultChannels:       []string{"in_app"},
		DefaultTimeZone:       "UTC",
		StoreInInboxByDefault: true,
	})
	if err != nil {
		return nil, err
	}
	return &PackBookingEcosystemBridge{
		Panel:      panel,
		Payments:   payEng,
		MerchantID: AdminBookingMerchantID,
		Ledger:     led,
		Mail:       mail.NewMemoryTransport(),
		Notify:     nd,
		Secret:     append([]byte(nil), secret...),
		BaseURL:    strings.TrimRight(baseURL, "/"),
		rtcRooms:   make(map[string]string),
	}, nil
}

// CreateSandboxPayment creates and confirms a sandbox payment on the bridge's payment.Engine for checkout.
func (b *PackBookingEcosystemBridge) CreateSandboxPayment(ctx context.Context, amountMinor int64, currency string, captureManual bool, idemKey string) (*payment.PaymentRecord, error) {
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if cur == "" {
		cur = "USD"
	}
	return b.Payments.CreatePayment(ctx, payment.CreatePaymentInput{
		MerchantID:         b.MerchantID,
		TenantID:           "default",
		PaymentMethodRef:   "pm_tok_admin_booking",
		PaymentMethodType:  payment.MethodCard,
		Amount:             payment.Money{Amount: amountMinor, Currency: payment.Currency(cur)},
		CaptureManual:      captureManual,
		ConfirmImmediately: true,
		Description:        "Admin Booking Checkout",
		IdempotencyKey:     idemKey,
	})
}

func (b *PackBookingEcosystemBridge) VerifyPaymentReady(ctx context.Context, paymentRef string, requiredMinor int64, currency string) (bool, string, error) {
	if requiredMinor <= 0 {
		return true, "no_payment_required", nil
	}
	ref := strings.TrimSpace(paymentRef)
	if ref == "" {
		return false, "payment_ref required for paid booking/ticket", nil
	}
	rec, err := b.Payments.GetPayment(ctx, b.MerchantID, "default", ref)
	if err != nil {
		return false, "payment not found", nil
	}
	if !payment.IsReadyForFulfillment(rec) && rec.Status != payment.StatusAuthorized {
		return false, fmt.Sprintf("payment status %s is not ready for fulfillment", rec.Status), nil
	}
	if strings.TrimSpace(currency) != "" && !strings.EqualFold(string(rec.Amount.Currency), strings.TrimSpace(currency)) {
		return false, "currency_mismatch", nil
	}
	availMinor := rec.CapturedAmount.Amount
	if rec.Status == payment.StatusAuthorized && availMinor == 0 {
		availMinor = rec.AuthorizedAmount.Amount
		if availMinor == 0 {
			availMinor = rec.Amount.Amount
		}
	}
	netMinor := availMinor - rec.RefundedAmount.Amount
	if netMinor < requiredMinor {
		return false, fmt.Sprintf("authorized/captured net %d < required %d", netMinor, requiredMinor), nil
	}
	return true, "ok", nil
}

func (b *PackBookingEcosystemBridge) RecordFinancialPosting(_ context.Context, kind string, refID string, amountMinor int64, currency string, _ map[string]string) error {
	if amountMinor <= 0 || b.Ledger == nil {
		return nil
	}
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if cur == "" {
		cur = "USD"
	}
	cashAcc := AdminLedgerCashAccount
	defAcc := AdminLedgerDeferredAccount
	revAcc := AdminLedgerRecognizedRevAcc
	if cur != "USD" {
		cashAcc += ":" + cur
		defAcc += ":" + cur
		revAcc += ":" + cur
		_ = b.Ledger.RegisterAccount(ledger.AccountSpec{ID: cashAcc, Name: "Cash (" + cur + ")", Type: ledger.AccountAsset, Currency: cur})
		_ = b.Ledger.RegisterAccount(ledger.AccountSpec{ID: defAcc, Name: "Deferred (" + cur + ")", Type: ledger.AccountLiability, Currency: cur})
		_ = b.Ledger.RegisterAccount(ledger.AccountSpec{ID: revAcc, Name: "Earned (" + cur + ")", Type: ledger.AccountRevenue, Currency: cur})
	}

	txID := "tx_" + kind + "_" + refID + "_" + v12RandHex(3)
	var postings []ledger.Posting
	if strings.Contains(kind, "refund") {
		postings = []ledger.Posting{
			{AccountID: defAcc, Type: ledger.EntryDebit, AmountCents: amountMinor, Currency: cur, Memo: kind},
			{AccountID: cashAcc, Type: ledger.EntryCredit, AmountCents: amountMinor, Currency: cur, Memo: kind},
		}
	} else if strings.Contains(kind, "earned") {
		postings = []ledger.Posting{
			{AccountID: defAcc, Type: ledger.EntryDebit, AmountCents: amountMinor, Currency: cur, Memo: kind},
			{AccountID: revAcc, Type: ledger.EntryCredit, AmountCents: amountMinor, Currency: cur, Memo: kind},
		}
	} else {
		postings = []ledger.Posting{
			{AccountID: cashAcc, Type: ledger.EntryDebit, AmountCents: amountMinor, Currency: cur, Memo: kind},
			{AccountID: defAcc, Type: ledger.EntryCredit, AmountCents: amountMinor, Currency: cur, Memo: kind},
		}
	}
	_, err := b.Ledger.CommitTransaction(ledger.Transaction{
		TxID:        txID,
		ExternalRef: refID,
		Description: kind + " " + refID,
		Timestamp:   time.Now().UTC(),
		Postings:    postings,
	})
	return err
}

func (b *PackBookingEcosystemBridge) IssueRefund(ctx context.Context, paymentRef string, refundMinor int64, currency string, reason string) (string, error) {
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if cur == "" {
		cur = "USD"
	}
	rec, err := b.Payments.RefundPayment(ctx, payment.RefundPaymentInput{
		MerchantID:     b.MerchantID,
		TenantID:       "default",
		PaymentID:      paymentRef,
		Amount:         payment.Money{Amount: refundMinor, Currency: payment.Currency(cur)},
		Reason:         reason,
		IdempotencyKey: "rfnd_" + paymentRef + "_" + v12RandHex(4),
	})
	if err != nil {
		return "", err
	}
	return rec.ID, nil
}

func (b *PackBookingEcosystemBridge) ProvisionVirtualRoom(_ context.Context, refID, title string, startUTC, endUTC time.Time) (string, string, error) {
	roomID := "rtc_" + v12RandHex(6)
	ufrag := "rg" + v12RandHex(3)
	pwd := v12RandHex(12)
	cand := webrtc.Candidate{
		Foundation: "1", Component: 1, Protocol: "udp",
		Priority: webrtc.ComputeCandidatePriority(webrtc.CandidateHost, 65535, 1),
		Address:  "127.0.0.1", Port: 50000, Type: webrtc.CandidateHost,
	}
	_ = webrtc.NewICELiteAgent(ufrag, pwd, []webrtc.Candidate{cand}, nil)
	sdp := webrtc.FormatSDP(webrtc.SessionDescription{
		Type: "offer", SessionID: roomID, ICEUfrag: ufrag, ICEPwd: pwd, Setup: "actpass", SCTPPort: 5000, Candidates: []webrtc.Candidate{cand},
	})
	b.mu.Lock()
	b.rtcRooms[roomID] = sdp
	b.mu.Unlock()

	openUnix := startUTC.Add(-15 * time.Minute).UTC().Unix()
	closeUnix := endUTC.Add(30 * time.Minute).UTC().Unix()
	sign := func(role string) string {
		raw := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%s|%s|%s|%d|%d", roomID, refID, role, openUnix, closeUnix)))
		mac := hmac.New(sha256.New, b.Secret)
		mac.Write([]byte(raw))
		return raw + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:16])
	}
	_ = title
	guestURL := fmt.Sprintf("%s/_packs/admin/webrtc/room/%s?token=%s", b.BaseURL, roomID, sign("guest"))
	hostURL := fmt.Sprintf("%s/_packs/admin/webrtc/room/%s?token=%s", b.BaseURL, roomID, sign("host"))
	return guestURL, hostURL, nil
}

func (b *PackBookingEcosystemBridge) RenderTicketOrInvoicePDF(_ context.Context, kind string, id string) ([]byte, error) {
	doc := pdf.NewDocument(pdf.Options{
		Title:           "RawGo " + strings.ToUpper(kind) + " " + id,
		Author:          "RawGo Booking & Events Studio",
		HeaderText:      "RawGo Booking & Events OS",
		PageSize:        pdf.PageA4,
		Margin:          44.0,
		CompressStreams: true,
	})
	if kind == "ticket" && b.Panel != nil {
		if tkt, ev, ok := b.Panel.GetBookingTicketWithEvent(id); ok {
			doc.AddHeading(ev.Title+" — Ticket Badge", 1)
			doc.AddParagraph(fmt.Sprintf("Code: %s  |  Attendee: %s <%s>", tkt.VerificationCode, tkt.AttendeeName, tkt.AttendeeEmail))
			doc.AddTable([]string{"Field", "Value"}, [][]string{
				{"Tier", tkt.TierName},
				{"Seat", firstNonEmptyAdminV12(tkt.SeatID, "General Admission")},
			})
			if qrPNG, err := rawadmin.RenderBookingQRCodePNG(tkt.QRToken, 5); err == nil {
				_ = doc.AddImageBytes(qrPNG, 120, 120)
			}
			res, err := doc.Render()
			if err != nil {
				return nil, err
			}
			return res.Bytes, nil
		}
	}
	if kind == "invoice" && b.Panel != nil {
		if appt, isAppt, ord, isOrd := b.Panel.GetBookingAppointmentOrOrder(id); isAppt || isOrd {
			if isAppt {
				doc.AddHeading("Tax Receipt / Invoice — "+appt.Reference, 1)
				doc.AddParagraph(fmt.Sprintf("Customer: %s <%s>", appt.CustomerName, appt.CustomerEmail))
				doc.AddTable([]string{"Service", "Start (UTC)", "Total", "Paid", "Refunded", "Status"}, [][]string{{
					appt.ServiceTitle,
					appt.StartUTC.UTC().Format("2006-01-02 15:04"),
					fmt.Sprintf("%d %s", appt.TotalMinor, appt.Currency),
					fmt.Sprintf("%d %s", appt.PaidMinor, appt.Currency),
					fmt.Sprintf("%d %s", appt.RefundedMinor, appt.Currency),
					appt.Status,
				}})
			} else {
				doc.AddHeading("Tax Receipt / Invoice — "+ord.Reference, 1)
				doc.AddParagraph(fmt.Sprintf("Buyer: %s <%s>", ord.BuyerName, ord.BuyerEmail))
				doc.AddTable([]string{"Event", "Occurrence", "Total", "Paid", "Refunded", "Status"}, [][]string{{
					ord.EventTitle,
					ord.OccurrenceKey,
					fmt.Sprintf("%d %s", ord.TotalMinor, ord.Currency),
					fmt.Sprintf("%d %s", ord.PaidMinor, ord.Currency),
					fmt.Sprintf("%d %s", ord.RefundedMinor, ord.Currency),
					ord.Status,
				}})
			}
			res, err := doc.Render()
			if err != nil {
				return nil, err
			}
			return res.Bytes, nil
		}
	}
	doc.AddHeading("Booking Document "+id, 1)
	doc.AddParagraph("Document Kind: " + kind)
	res, err := doc.Render()
	if err != nil {
		return nil, err
	}
	return res.Bytes, nil
}

func (b *PackBookingEcosystemBridge) DispatchLifecycleNotification(ctx context.Context, eventName string, recipientEmail, recipientName, subject, textBody string, icsAttachment []byte) error {
	if strings.TrimSpace(recipientEmail) == "" {
		return nil
	}
	msg := &mail.Message{
		From:     "bookings@rawgo.local",
		To:       []string{recipientEmail},
		Subject:  subject,
		TextBody: textBody,
	}
	if len(icsAttachment) > 0 {
		method := "REQUEST"
		if strings.Contains(string(icsAttachment), "METHOD:CANCEL") {
			method = "CANCEL"
		}
		msg.Attachments = []mail.Attachment{{
			Filename:    "invite.ics",
			ContentType: fmt.Sprintf("text/calendar; method=%s; charset=UTF-8", method),
			Data:        icsAttachment,
		}}
	}
	if b.Mail != nil {
		_, _ = b.Mail.SendMessage(ctx, msg)
	}
	if b.Notify != nil {
		_, _ = b.Notify.Dispatch(ctx, notify.Notification{
			ID:          "ntf_" + v12RandHex(6),
			RecipientID: strings.ToLower(strings.TrimSpace(recipientEmail)),
			TimeZone:    "UTC",
			Title:       subject,
			Body:        textBody,
			Category:    "booking." + eventName,
			Channels:    []string{"in_app"},
			Metadata:    map[string]string{"recipient_name": recipientName},
		})
	}
	return nil
}

// IndexBookingCatalogForSearch indexes published V12 Booking Events and Services into Pack.Search and Pack.Vectors.
func (p *Pack) IndexBookingCatalogForSearch(ctx context.Context, tenantID string) (int, error) {
	if p.Panel == nil || p.Search == nil {
		return 0, nil
	}
	var docs []search.Document
	for _, ev := range p.Panel.ListBookingEvents(tenantID) {
		if ev.Status != "published" {
			continue
		}
		docID := "event:" + ev.ID
		docs = append(docs, search.Document{
			ID: docID,
			Fields: map[string]string{
				"title":   ev.Title,
				"summary": ev.Summary,
				"body":    ev.Title + " " + ev.Summary + " " + ev.Description,
			},
			Facets: map[string][]string{
				"type":   {"booking_event"},
				"format": {ev.Format},
			},
			Stored: map[string]any{
				"kind":         "booking_event",
				"content_id":   ev.ID,
				"content_type": "booking_event",
				"title":        ev.Title,
				"slug":         ev.Slug,
				"url":          "/events/" + ev.Slug,
			},
		})
		if p.Vectors != nil {
			_ = p.Vectors.Upsert(vector.Record{
				ID:     docID,
				Vector: DeterministicTextEmbed32(ev.Title + " " + ev.Summary),
				Metadata: map[string]string{
					"tenant_id": tenantID,
					"title":     ev.Title,
					"slug":      ev.Slug,
				},
			})
		}
	}
	for _, svc := range p.Panel.ListBookingServices(tenantID) {
		if !svc.Active {
			continue
		}
		docs = append(docs, search.Document{
			ID: "service:" + svc.ID,
			Fields: map[string]string{
				"title":   svc.Title,
				"summary": svc.Description,
				"body":    svc.Title + " " + svc.Description,
			},
			Facets: map[string][]string{"type": {"booking_service"}},
			Stored: map[string]any{
				"kind":         "booking_service",
				"content_id":   svc.ID,
				"content_type": "booking_service",
				"title":        svc.Title,
				"slug":         svc.Slug,
			},
		})
	}
	if len(docs) > 0 {
		if err := p.Search.BatchIndex(ctx, docs); err != nil {
			return 0, err
		}
	}
	return len(docs), nil
}

// RegisterV12BookingMCPTools registers structured V12 scheduling & event tools onto srv.
func RegisterV12BookingMCPTools(srv *mcp.Server, panel *rawadmin.Panel) {
	if srv == nil || panel == nil {
		return
	}

	_ = srv.RegisterTool(mcp.Tool{
		Name:        "admin.booking.search_available_slots",
		Description: "Search timezone-accurate bookable appointment slots in the Admin Booking & Events Studio.",
		InputSchema: &mcp.Schema{
			Type:     "object",
			Required: []string{"service_id"},
			Properties: map[string]*mcp.Schema{
				"service_id":       {Type: "string"},
				"visitor_timezone": {Type: "string"},
				"start_utc":        {Type: "string"},
				"end_utc":          {Type: "string"},
			},
		},
	}, func(_ context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		svcID, _ := args["service_id"].(string)
		tz, _ := args["visitor_timezone"].(string)
		if tz == "" {
			tz = "UTC"
		}
		now := time.Now().UTC()
		ws, we := now, now.AddDate(0, 0, 14)
		if s, _ := args["start_utc"].(string); s != "" {
			if parsed, err := time.Parse(time.RFC3339, s); err == nil {
				ws = parsed
			}
		}
		if s, _ := args["end_utc"].(string); s != "" {
			if parsed, err := time.Parse(time.RFC3339, s); err == nil {
				we = parsed
			}
		}
		slots, err := panel.SearchBookingAvailableSlots(rawadmin.BookingAvailabilityQuery{
			ServiceID:       svcID,
			VisitorTimeZone: tz,
			WindowStartUTC:  ws,
			WindowEndUTC:    we,
			NowUTC:          now,
		})
		if err != nil {
			return mcp.NewErrorResult(err.Error()), nil
		}
		return mcp.NewStructuredResult(map[string]any{"slots": slots, "count": len(slots)})
	})

	_ = srv.RegisterTool(mcp.Tool{
		Name:        "admin.booking.list_upcoming_events",
		Description: "List published V12 single & recurring events from Admin Studio.",
		InputSchema: &mcp.Schema{Type: "object"},
	}, func(_ context.Context, _ *mcp.CallContext, _ map[string]any) (*mcp.CallToolResult, error) {
		var pub []rawadmin.BookingEventSeries
		for _, ev := range panel.ListBookingEvents("") {
			if ev.Status == "published" {
				pub = append(pub, ev)
			}
		}
		return mcp.NewStructuredResult(map[string]any{"events": pub, "count": len(pub)})
	})

	_ = srv.RegisterTool(mcp.Tool{
		Name:        "admin.booking.create_booking_hold",
		Description: "Create a bounded-TTL atomic slot hold on an Admin Studio BookingService.",
		InputSchema: &mcp.Schema{
			Type:     "object",
			Required: []string{"service_id", "start_utc", "customer_email"},
			Properties: map[string]*mcp.Schema{
				"service_id":      {Type: "string"},
				"start_utc":       {Type: "string"},
				"customer_email":  {Type: "string"},
				"idempotency_key": {Type: "string"},
			},
		},
	}, func(ctx context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		st, err := time.Parse(time.RFC3339, fmt.Sprint(args["start_utc"]))
		if err != nil {
			return mcp.NewErrorResult("invalid start_utc RFC3339"), nil
		}
		idem, _ := args["idempotency_key"].(string)
		hold, err := panel.CreateBookingSlotHold(ctx, "", idem, fmt.Sprint(args["service_id"]), "1_on_1", "", fmt.Sprint(args["customer_email"]), st, nil, 10*time.Minute)
		if err != nil {
			return mcp.NewErrorResult(err.Error()), nil
		}
		return mcp.NewStructuredResult(hold)
	})
}

func firstNonEmptyAdminV12(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func v12RandHex(n int) string {
	var b [12]byte
	if n <= 0 || n > len(b) {
		n = 4
	}
	_, _ = rand.Read(b[:n])
	return hex.EncodeToString(b[:n])
}
