// Package booking provides RawGo's full-stack Booking, Appointments, Calendars & Events OS
// MVC Extension Pack for github.com/ericsonweah/rawgo/mvc/core.
//
// It composes standalone primitives/booking (backed by pure-Go primitives/sqlite) and bridges
// primitives/admin's V12 Booking Studio with primitives/payment, primitives/ledger, primitives/pdf,
// primitives/webrtc, primitives/mail, primitives/notify, primitives/push, primitives/hungarian,
// primitives/mincostflow, primitives/galeshapley, primitives/search, and primitives/mcp.
package booking

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	rawbooking "github.com/ericsonweah/rawgo/primitives/booking"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/galeshapley"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/hungarian"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/mail"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/mincostflow"
	"github.com/ericsonweah/rawgo/primitives/notify"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/pdf"
	"github.com/ericsonweah/rawgo/primitives/push"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	"github.com/ericsonweah/rawgo/primitives/webrtc"
)

// DefaultMerchantID is the sandbox merchant registered on Pack.Payments.
const DefaultMerchantID = "merch_booking_default"

// Options configures the Booking, Appointments, Calendars & Events OS MVC pack.
type Options struct {
	SQLiteFile         string
	StatePath          string
	Now                func() time.Time
	AdminPanel         *rawadmin.Panel
	Payments           *payment.Engine
	Ledger             *ledger.Engine
	PreferenceProvider notify.PreferenceProvider
	ApplicationOrigin  string // Defaults to "http://localhost:8080"
	SenderEmail        string // Defaults to "calendar@rawgo.local"
}

// RealtimeEvent represents a live SSE / pub-sub event emitted by Pack.
type RealtimeEvent struct {
	Type      string `json:"type"`
	EntityID  string `json:"entity_id,omitempty"`
	ServiceID string `json:"service_id,omitempty"`
	EventID   string `json:"event_id,omitempty"`
	StartUTC  string `json:"start_utc,omitempty"`
}

// AppointmentCheckoutRequest wraps a standalone appointment confirmation with MVC payment settlement.
type AppointmentCheckoutRequest struct {
	PaymentMode string                             `json:"payment_mode,omitempty"`
	PaymentID   string                             `json:"payment_id,omitempty"`
	Booking     rawbooking.ConfirmAppointmentInput `json:"booking"`
}

// AppointmentCheckoutResult returns the confirmed appointment and optional payment reference.
type AppointmentCheckoutResult struct {
	Appointment rawbooking.Appointment `json:"appointment"`
	PaymentID   string                 `json:"payment_id,omitempty"`
}

// TicketCheckoutRequest wraps standalone event ticket confirmation with MVC payment & ledger settlement.
type TicketCheckoutRequest struct {
	PaymentID string                             `json:"payment_id,omitempty"`
	Order     rawbooking.ConfirmTicketOrderInput `json:"order"`
}

// TicketCheckoutResult returns the confirmed ticket order and issued cryptographic tickets.
type TicketCheckoutResult struct {
	Order   rawbooking.TicketOrder    `json:"order"`
	Tickets []rawbooking.TicketIssued `json:"tickets"`
}

// DispatchedLifecycleNotice records an outbound email (.ics), notify, and Web Push fan-out for auditing & tests.
type DispatchedLifecycleNotice struct {
	Event             string                          `json:"event"`
	RecipientEmail    string                          `json:"recipient_email"`
	Subject           string                          `json:"subject"`
	MailMessage       mail.Message                    `json:"-"`
	PushPayload       push.BrowserNotificationPayload `json:"push_payload"`
	HasICS            bool                            `json:"has_ics"`
	ChannelsDelivered []string                        `json:"channels_delivered,omitempty"`
	EmailDelivered    bool                            `json:"email_delivered"`
	WebPushDelivered  bool                            `json:"web_push_delivered"`
	InAppDelivered    bool                            `json:"in_app_delivered"`
	SentAt            time.Time                       `json:"sent_at"`
}

// ReminderSweepResult summarizes an idempotent 24h & 1h reminder dispatch sweep.
type ReminderSweepResult struct {
	Appointments24h int `json:"appointments_24h"`
	Appointments1h  int `json:"appointments_1h"`
	Events24h       int `json:"events_24h"`
	Events1h        int `json:"events_1h"`
	TotalSent       int `json:"total_sent"`
}

// WaitlistSweepResult summarizes an expired waitlist offer sweep and next-in-line promotions.
type WaitlistSweepResult struct {
	ExpiredStandaloneHolds int `json:"expired_standalone_holds"`
	PromotedStandalone     int `json:"promoted_standalone"`
	PromotedAdmin          int `json:"promoted_admin"`
}

// OptimizeScheduleRequest configures conflict-free staff-to-shift or conference session-to-room assignment.
type OptimizeScheduleRequest struct {
	Algorithm  string      `json:"algorithm"` // hungarian | mincostflow | galeshapley
	Workers    []string    `json:"workers"`   // staff or conference sessions
	Targets    []string    `json:"targets"`   // shifts or rooms/time-slots
	CostMatrix [][]float64 `json:"cost_matrix,omitempty"`
}

// OptimizeScheduleResult summarizes optimal conflict-free schedule assignments.
type OptimizeScheduleResult struct {
	Algorithm   string            `json:"algorithm"`
	Assignments map[string]string `json:"assignments"`
	OptimalCost float64           `json:"optimal_cost"`
	Verified    bool              `json:"verified"`
	Diagnostic  string            `json:"diagnostic"`
}

// Pack composes primitives/booking + payment + ledger + PDF 1.7 + WebRTC + notify/mail/push + solvers + MCP.
type Pack struct {
	opts            Options
	app             *core.App
	SQLiteDB        *sql.DB
	SQLStore        *rawbooking.SQLStore
	Engine          *rawbooking.Engine
	AdminPanel      *rawadmin.Panel
	Payments        *payment.Engine
	Ledger          *ledger.Engine
	Notifier        *notify.Dispatcher
	PreferenceStore *notify.MemoryPreferenceStore
	MailTransport   *mail.MemoryTransport
	Search          *search.Engine
	MCPServer       *mcp.Server
	MCPHandler      *mcp.HTTPHandler
	roomSecret      []byte

	mu             sync.Mutex
	notices        []DispatchedLifecycleNotice
	sentDispatches map[string]time.Time
	txSeq          int64
}

var (
	_ core.Extension                  = (*Pack)(nil)
	_ rawadmin.BookingEcosystemBridge = (*Pack)(nil)
)

// New creates an opt-in Booking, Appointments, Calendars & Events OS MVC pack.
func New(opts ...Options) *Pack {
	var cfg Options
	if len(opts) > 0 {
		cfg = opts[0]
	}
	return &Pack{opts: cfg}
}

func (p *Pack) Name() string { return "booking" }

func (p *Pack) Primitives() []core.PrimitiveRef {
	return []core.PrimitiveRef{
		{Name: "booking", ModulePath: "github.com/ericsonweah/rawgo/primitives/booking", Version: "v0.1.0"},
		{Name: "admin", ModulePath: "github.com/ericsonweah/rawgo/primitives/admin", Version: "v0.5.0"},
		{Name: "sqlite", ModulePath: "github.com/ericsonweah/rawgo/primitives/sqlite", Version: "v0.17.1"},
		{Name: "payment", ModulePath: "github.com/ericsonweah/rawgo/primitives/payment", Version: "v0.1.1"},
		{Name: "ledger", ModulePath: "github.com/ericsonweah/rawgo/primitives/ledger", Version: "v0.14.0"},
		{Name: "pdf", ModulePath: "github.com/ericsonweah/rawgo/primitives/pdf", Version: "v0.1.1"},
		{Name: "webrtc", ModulePath: "github.com/ericsonweah/rawgo/primitives/webrtc", Version: "v0.2.0"},
		{Name: "mail", ModulePath: "github.com/ericsonweah/rawgo/primitives/mail", Version: "v0.2.0"},
		{Name: "notify", ModulePath: "github.com/ericsonweah/rawgo/primitives/notify", Version: "v0.2.0"},
		{Name: "push", ModulePath: "github.com/ericsonweah/rawgo/primitives/push", Version: "v0.2.1"},
		{Name: "hungarian", ModulePath: "github.com/ericsonweah/rawgo/primitives/hungarian", Version: "v0.1.0"},
		{Name: "mincostflow", ModulePath: "github.com/ericsonweah/rawgo/primitives/mincostflow", Version: "v0.2.0"},
		{Name: "galeshapley", ModulePath: "github.com/ericsonweah/rawgo/primitives/galeshapley", Version: "v0.1.1"},
		{Name: "search", ModulePath: "github.com/ericsonweah/rawgo/primitives/search", Version: "v0.2.0"},
		{Name: "mcp", ModulePath: "github.com/ericsonweah/rawgo/primitives/mcp", Version: "v0.2.0"},
	}
}

func (p *Pack) Attach(app *core.App) error {
	p.app = app
	ctx := context.Background()

	bookingDir := filepath.Join(app.DataDir, "booking")
	if err := os.MkdirAll(bookingDir, 0o700); err != nil {
		return err
	}
	dbFile := strings.TrimSpace(p.opts.SQLiteFile)
	if dbFile == "" {
		dbFile = filepath.Join(bookingDir, "booking.sqlite")
	}
	if dbFile != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbFile), 0o700); err != nil {
			return err
		}
	}
	sqDB, err := sqlite.Open(dbFile)
	if err != nil {
		return err
	}
	p.SQLiteDB = sqDB

	appSecret := "rawgo-mvc-booking-default-secret"
	if app.Config != nil {
		appSecret = app.Config.String("APP_SECRET", appSecret)
	}
	signKey, err := security.DeriveKey([]byte(appSecret), "rawgo-mvc-booking-hmac", 32)
	if err != nil {
		_ = sqDB.Close()
		return err
	}
	p.roomSecret = signKey

	var backingStore rawbooking.Store
	if strings.TrimSpace(p.opts.StatePath) != "" {
		fs, fErr := rawbooking.NewFileStore(p.opts.StatePath)
		if fErr != nil {
			_ = sqDB.Close()
			return fErr
		}
		backingStore = fs
	} else {
		sqlStore, sErr := rawbooking.NewSQLStore(ctx, sqDB, rawbooking.SQLDialectQuestion, "mvc_booking")
		if sErr != nil {
			_ = sqDB.Close()
			return sErr
		}
		p.SQLStore = sqlStore
		backingStore = sqlStore
	}

	eng, err := rawbooking.NewEngine(rawbooking.EngineConfig{
		Store:         backingStore,
		SigningSecret: signKey,
		Now:           p.opts.Now,
	})
	if err != nil {
		_ = sqDB.Close()
		return err
	}
	p.Engine = eng

	// Payment & Double-Entry Ledger Engines
	if p.opts.Payments != nil {
		p.Payments = p.opts.Payments
	} else {
		pStore, pErr := payment.NewFileJournalStore(filepath.Join(bookingDir, "payments.jsonl"))
		if pErr != nil {
			_ = sqDB.Close()
			return pErr
		}
		payEng, pErr := payment.NewEngine(payment.EngineConfig{
			Store: pStore,
			Providers: []payment.Provider{
				payment.NewDeterministicProvider("deterministic"),
			},
			Merchants: []payment.MerchantAccount{{
				MerchantID:     DefaultMerchantID,
				TenantID:       "default",
				ProviderName:   "deterministic",
				Environment:    payment.EnvSandbox,
				SecretKey:      "sk_test_booking_deterministic",
				WebhookSecrets: [][]byte{signKey},
			}},
			AllowedReturnHosts: []string{"localhost", "127.0.0.1"},
		})
		if pErr != nil {
			_ = sqDB.Close()
			return pErr
		}
		p.Payments = payEng
	}
	if p.opts.Ledger != nil {
		p.Ledger = p.opts.Ledger
	} else {
		p.Ledger = ledger.NewEngine()
	}

	// Notification Dispatcher + Channel Preference Store + Mail Transport + BM25F Search + MCP Server
	if nErr := p.initNotifierAndDispatchLedger(ctx); nErr != nil {
		_ = sqDB.Close()
		return nErr
	}
	p.Search = search.NewMemory(search.Options{
		FieldBoosts: map[string]float64{"title": 3.0, "summary": 1.8, "body": 1.0},
	})

	if p.opts.AdminPanel != nil {
		p.AttachAdminPanel(p.opts.AdminPanel)
	}

	p.MCPServer, p.MCPHandler = p.buildBookingMCPServer()

	// Reusable MVC Domain Operations (callable across HTTP, CLI, and Queue workers)
	app.RegisterOperation("booking.optimize_assignments", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		raw, _ := json.Marshal(input)
		var req OptimizeScheduleRequest
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
		}
		return p.OptimizeScheduleAssignments(req)
	})
	app.RegisterOperation("booking.expire_holds", func(opCtx context.Context, _ *core.App, _ map[string]any) (any, error) {
		nStandalone, _ := p.Engine.ExpireDueHolds(opCtx)
		nAdmin := 0
		if p.AdminPanel != nil {
			nAdmin, _ = p.AdminPanel.ExpireBookingHolds(opCtx, p.nowUTC())
		}
		return map[string]any{"expired_standalone": nStandalone, "expired_admin": nAdmin}, nil
	})
	app.RegisterOperation("booking.send_reminders", func(opCtx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return p.SendDueReminders(opCtx)
	})
	app.RegisterOperation("booking.expire_waitlist_offers", func(opCtx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return p.ExpireWaitlistOffers(opCtx)
	})
	app.RegisterOperation("booking.send_followups", func(opCtx context.Context, _ *core.App, _ map[string]any) (any, error) {
		sent, fErr := p.SendPostAppointmentFollowUps(opCtx)
		return map[string]any{"followups_sent": sent}, fErr
	})

	// Register Queue Worker Handlers & Fenced Idempotent Scheduled Jobs
	if app.Queue != nil {
		app.Queue.Register("booking.expire_holds", func(jobCtx context.Context, _ queue.Job) error {
			_, err := app.ExecuteOperation(jobCtx, "booking.expire_holds", nil)
			return err
		})
		app.Queue.Register("booking.send_reminders", func(jobCtx context.Context, _ queue.Job) error {
			_, err := app.ExecuteOperation(jobCtx, "booking.send_reminders", nil)
			return err
		})
		app.Queue.Register("booking.expire_waitlist_offers", func(jobCtx context.Context, _ queue.Job) error {
			_, err := app.ExecuteOperation(jobCtx, "booking.expire_waitlist_offers", nil)
			return err
		})
		app.Queue.Register("booking.send_followups", func(jobCtx context.Context, _ queue.Job) error {
			_, err := app.ExecuteOperation(jobCtx, "booking.send_followups", nil)
			return err
		})
	}
	if app.Scheduler != nil {
		_ = app.Scheduler.RegisterTask(scheduler.ScheduledTask{
			ID:            "booking.sweep_expired_holds",
			Name:          "booking.sweep_expired_holds",
			TaskName:      "booking.sweep_expired_holds",
			Interval:      time.Minute,
			SkipIfRunning: true,
			OnOneServer:   true,
			Fn: func(sCtx context.Context) error {
				_, err := app.ExecuteOperation(sCtx, "booking.expire_holds", nil)
				return err
			},
		})
		_ = app.Scheduler.RegisterTask(scheduler.ScheduledTask{
			ID:            "booking.dispatch_reminders",
			Name:          "booking.dispatch_reminders",
			TaskName:      "booking.dispatch_reminders",
			Interval:      5 * time.Minute,
			SkipIfRunning: true,
			OnOneServer:   true,
			Fn: func(sCtx context.Context) error {
				_, err := app.ExecuteOperation(sCtx, "booking.send_reminders", nil)
				return err
			},
		})
		_ = app.Scheduler.RegisterTask(scheduler.ScheduledTask{
			ID:            "booking.sweep_waitlist_offers",
			Name:          "booking.sweep_waitlist_offers",
			TaskName:      "booking.sweep_waitlist_offers",
			Interval:      time.Minute,
			SkipIfRunning: true,
			OnOneServer:   true,
			Fn: func(sCtx context.Context) error {
				_, err := app.ExecuteOperation(sCtx, "booking.expire_waitlist_offers", nil)
				return err
			},
		})
		_ = app.Scheduler.RegisterTask(scheduler.ScheduledTask{
			ID:            "booking.dispatch_followups",
			Name:          "booking.dispatch_followups",
			TaskName:      "booking.dispatch_followups",
			Interval:      10 * time.Minute,
			SkipIfRunning: true,
			OnOneServer:   true,
			Fn: func(sCtx context.Context) error {
				_, err := app.ExecuteOperation(sCtx, "booking.send_followups", nil)
				return err
			},
		})
	}

	// Mount Standalone Booking REST/CalDAV/.ics API, OpenAPI 3.1, GraphQL, WebRTC Room Verifier & MCP Endpoints on App.Router
	// Scope CSRF delegation strictly to protocol-authenticated / Fetch-Metadata-hardened endpoints (/api, /mcp, /graphql),
	// keeping /_packs/booking/optimize under core.App's CSRF middleware.
	app.DelegateCSRFForPrefix("/_packs/booking/api")
	app.DelegateCSRFForPrefix("/_packs/booking/mcp")
	app.DelegateCSRFForPrefix("/_packs/booking/graphql")
	standaloneHandler := rejectCrossSiteBrowserMutation(p.Engine.Handler(rawbooking.HandlerOptions{Prefix: "/_packs/booking/api"}))
	app.Router.Mount("/_packs/booking/api", standaloneHandler)
	app.Router.Mount("/_packs/booking/mcp", rejectCrossSiteBrowserMutation(p.MCPHandler))
	gqlHandler := p.GraphQLHandler()
	app.Router.Handle(http.MethodGet, "/_packs/booking/graphql", gqlHandler)
	app.Router.Handle(http.MethodPost, "/_packs/booking/graphql", gqlHandler)
	app.Router.Handle(http.MethodGet, "/_packs/booking/graphql/sdl", gqlHandler)
	app.Router.Handle(http.MethodGet, "/_packs/booking/openapi.json", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		_ = rawhttp.JSON(w, http.StatusOK, p.OpenAPISpec())
	}))
	app.Router.Handle(http.MethodGet, "/_packs/booking/webrtc/{room}", http.HandlerFunc(p.serveSignedWebRTCRoom))
	app.Router.Handle(http.MethodPost, "/_packs/booking/optimize", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req OptimizeScheduleRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		res, oErr := p.OptimizeScheduleAssignments(req)
		if oErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": oErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	}))

	return nil
}

func (p *Pack) nowUTC() time.Time {
	if p != nil && p.opts.Now != nil {
		return p.opts.Now().UTC()
	}
	return time.Now().UTC()
}

func rejectCrossSiteBrowserMutation(next http.Handler) http.Handler {
	if next == nil {
		return http.NotFoundHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
				_ = rawhttp.JSON(w, http.StatusForbidden, map[string]any{"error": "cross-site mutation blocked by Fetch Metadata policy"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// AttachAdminPanel wires Pack as the BookingEcosystemBridge on panel and mirrors realtime SSE events onto app.Events.
func (p *Pack) AttachAdminPanel(panel *rawadmin.Panel) {
	if p == nil || panel == nil {
		return
	}
	p.AdminPanel = panel
	panel.SetBookingBridge(p)
	panel.OnRealtimeEvent(func(ev rawadmin.AdminRealtimeEvent) {
		if ev.Topic == "booking" && p.app != nil && p.app.Events != nil {
			_ = p.app.Events.Publish(context.Background(), event.Event{
				Name:    "booking.realtime",
				Source:  "mvc/packs/booking",
				Payload: map[string]any{"message": ev.Message, "tenant_id": ev.TenantID},
			})
		}
	})
}

// InitializeStandalone initializes Pack without requiring a full core.App (used by CLI tools & isolated workers).
func (p *Pack) InitializeStandalone(dataDir, secret string) error {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	signKey, err := security.DeriveKey([]byte(firstStr(secret, "rawgo-standalone-booking")), "rawgo-mvc-booking-hmac", 32)
	if err != nil {
		return err
	}
	p.roomSecret = signKey

	var st rawbooking.Store
	if strings.TrimSpace(p.opts.StatePath) != "" {
		fs, fErr := rawbooking.NewFileStore(p.opts.StatePath)
		if fErr != nil {
			return fErr
		}
		st = fs
	} else {
		sqDB, oErr := sqlite.Open(filepath.Join(dataDir, "booking.sqlite"))
		if oErr != nil {
			return oErr
		}
		p.SQLiteDB = sqDB
		sqlSt, sErr := rawbooking.NewSQLStore(context.Background(), sqDB, rawbooking.SQLDialectQuestion, "mvc_booking")
		if sErr != nil {
			return sErr
		}
		p.SQLStore = sqlSt
		st = sqlSt
	}
	eng, err := rawbooking.NewEngine(rawbooking.EngineConfig{
		Store:         st,
		SigningSecret: signKey,
		Now:           p.opts.Now,
	})
	if err != nil {
		return err
	}
	p.Engine = eng

	pStore, err := payment.NewFileJournalStore(filepath.Join(dataDir, "payments.jsonl"))
	if err != nil {
		return err
	}
	payEng, err := payment.NewEngine(payment.EngineConfig{
		Store:     pStore,
		Providers: []payment.Provider{payment.NewDeterministicProvider("deterministic")},
		Merchants: []payment.MerchantAccount{{
			MerchantID: DefaultMerchantID, TenantID: "default", ProviderName: "deterministic",
			Environment: payment.EnvSandbox, SecretKey: "sk_test_booking", WebhookSecrets: [][]byte{signKey},
		}},
		AllowedReturnHosts: []string{"localhost", "127.0.0.1"},
	})
	if err != nil {
		return err
	}
	p.Payments = payEng
	p.Ledger = ledger.NewEngine()
	if err := p.initNotifierAndDispatchLedger(context.Background()); err != nil {
		return err
	}
	p.Search = search.NewMemory(search.Options{FieldBoosts: map[string]float64{"title": 3.0, "summary": 1.8, "body": 1.0}})
	p.MCPServer, p.MCPHandler = p.buildBookingMCPServer()
	return nil
}

// BroadcastRealtimeEvent publishes a live booking state-change onto core.App.Events when attached.
func (p *Pack) BroadcastRealtimeEvent(ev RealtimeEvent) {
	if p != nil && p.app != nil && p.app.Events != nil {
		_ = p.app.Events.Publish(context.Background(), event.Event{
			Name:   "booking." + ev.Type,
			Source: "mvc/packs/booking",
			Payload: map[string]any{
				"entity_id":  ev.EntityID,
				"service_id": ev.ServiceID,
				"event_id":   ev.EventID,
				"start_utc":  ev.StartUTC,
			},
		})
	}
}

// SweepExpiredHoldsAndNotify sweeps expired holds on standalone Engine + AdminPanel.
func (p *Pack) SweepExpiredHoldsAndNotify(ctx context.Context) (int, error) {
	total := 0
	if p.Engine != nil {
		n, err := p.Engine.ExpireDueHolds(ctx)
		if err != nil {
			return 0, err
		}
		total += n
	}
	if p.AdminPanel != nil {
		n, _ := p.AdminPanel.ExpireBookingHolds(ctx, p.nowUTC())
		total += n
	}
	return total, nil
}

// CheckoutAppointment confirms a standalone Engine appointment with payment & double-entry ledger settlement.
func (p *Pack) CheckoutAppointment(ctx context.Context, req AppointmentCheckoutRequest) (AppointmentCheckoutResult, error) {
	payID := strings.TrimSpace(firstStr(req.PaymentID, req.Booking.PaymentID))
	if payID != "" && p.Payments != nil {
		rec, pErr := p.Payments.GetPayment(ctx, DefaultMerchantID, "default", payID)
		if pErr != nil {
			return AppointmentCheckoutResult{}, fmt.Errorf("booking/payment: %w", pErr)
		}
		if !payment.IsReadyForFulfillment(rec) && rec.Status != payment.StatusAuthorized {
			return AppointmentCheckoutResult{}, fmt.Errorf("booking/payment: status %s is not ready for fulfillment", rec.Status)
		}
		req.Booking.PaymentID = payID
		if req.Booking.PaidMinor <= 0 && payment.IsReadyForFulfillment(rec) {
			req.Booking.PaidMinor = max(0, rec.CapturedAmount.Amount-rec.RefundedAmount.Amount)
		}
	}
	appt, err := p.Engine.ConfirmAppointment(ctx, req.Booking)
	if err != nil {
		return AppointmentCheckoutResult{}, err
	}
	if appt.PaidMinor > 0 {
		_ = p.RecordFinancialPosting(ctx, "appointment_payment", appt.ID, min(appt.PaidMinor, appt.TotalMinor), appt.Currency, nil)
	}
	p.BroadcastRealtimeEvent(RealtimeEvent{Type: "appointment.confirmed", EntityID: appt.ID, ServiceID: appt.ServiceID, StartUTC: appt.StartUTC.Format(time.RFC3339)})
	return AppointmentCheckoutResult{Appointment: appt, PaymentID: appt.PaymentID}, nil
}

// CancelAppointmentWithSettlement cancels a standalone Engine appointment, issues a provider refund if settled, and posts refund ledger entries.
func (p *Pack) CancelAppointmentWithSettlement(ctx context.Context, _ string, appointmentID string) (rawbooking.CancelAppointmentResult, int64, string, error) {
	res, err := p.Engine.CancelAppointment(ctx, appointmentID)
	if err != nil {
		return rawbooking.CancelAppointmentResult{}, 0, "", err
	}
	var refundID string
	if res.RefundMinor > 0 {
		if res.Appointment.PaymentID != "" && p.Payments != nil {
			rID, rErr := p.IssueRefund(ctx, res.Appointment.PaymentID, res.RefundMinor, res.Appointment.Currency, "appointment_cancelled")
			if rErr != nil {
				return rawbooking.CancelAppointmentResult{}, 0, "", rErr
			}
			refundID = rID
		}
		_ = p.RecordFinancialPosting(ctx, "appointment_refund", res.Appointment.ID, res.RefundMinor, res.Appointment.Currency, nil)
	}
	return res, res.RefundMinor, refundID, nil
}

// CheckoutEventTickets confirms a standalone Engine ticket order and posts balanced double-entry ledger entries for settled payments.
func (p *Pack) CheckoutEventTickets(ctx context.Context, req TicketCheckoutRequest) (TicketCheckoutResult, error) {
	payID := strings.TrimSpace(firstStr(req.PaymentID, req.Order.PaymentID))
	if payID != "" && p.Payments != nil {
		rec, pErr := p.Payments.GetPayment(ctx, DefaultMerchantID, "default", payID)
		if pErr != nil {
			return TicketCheckoutResult{}, fmt.Errorf("booking/payment: %w", pErr)
		}
		if !payment.IsReadyForFulfillment(rec) {
			return TicketCheckoutResult{}, fmt.Errorf("booking/payment: status %s is not captured", rec.Status)
		}
		req.Order.PaymentID = payID
		if req.Order.PaidMinor <= 0 {
			req.Order.PaidMinor = max(0, rec.CapturedAmount.Amount-rec.RefundedAmount.Amount)
		}
	}
	ord, tkts, err := p.Engine.ConfirmTicketOrder(ctx, req.Order)
	if err != nil {
		return TicketCheckoutResult{}, err
	}
	if ord.PaidMinor > 0 {
		_ = p.RecordFinancialPosting(ctx, "ticket_order_payment", ord.ID, min(ord.PaidMinor, ord.TotalMinor), ord.Currency, map[string]string{"event_id": ord.EventID})
	}
	p.BroadcastRealtimeEvent(RealtimeEvent{Type: "tickets.purchased", EntityID: ord.ID, EventID: ord.EventID})
	return TicketCheckoutResult{Order: ord, Tickets: tkts}, nil
}

// ScanCheckInWithBroadcast scans a standalone Engine QR ticket and broadcasts a realtime door event.
func (p *Pack) ScanCheckInWithBroadcast(ctx context.Context, req rawbooking.CheckInRequest) (rawbooking.CheckInScanResult, error) {
	res, err := p.Engine.ScanCheckIn(ctx, req)
	if err == nil && res.Valid {
		p.BroadcastRealtimeEvent(RealtimeEvent{Type: "ticket.checked_in", EntityID: firstStr(res.TicketID, res.AppointmentID), EventID: req.ExpectedEvent})
	}
	return res, err
}

// RenderEventTicketBadgePDF renders an ISO 32000-1 PDF 1.7 badge for a ticket in Pack.Engine.
func (p *Pack) RenderEventTicketBadgePDF(ctx context.Context, ticketID string) (pdf.Result, error) {
	snap, err := p.Engine.Snapshot(ctx)
	if err != nil {
		return pdf.Result{}, err
	}
	tkt, ok := snap.Tickets[ticketID]
	if !ok {
		return pdf.Result{}, errors.New("booking: ticket not found")
	}
	ev := snap.Events[tkt.EventID]
	return p.RenderEventTicketPDF(ev.Title, tkt.AttendeeName, tkt.TierName, tkt.SeatID, tkt.OccurrenceKey, tkt.Code, tkt.QRToken)
}

func (p *Pack) Start(_ context.Context) error { return nil }

func (p *Pack) Shutdown(_ context.Context) error {
	if p.SQLiteDB != nil {
		return p.SQLiteDB.Close()
	}
	return nil
}

// ---------------------------------------------------------------------------
// Payments, Fulfillment Gate & Double-Entry Ledger Bridge
// ---------------------------------------------------------------------------

// CreateBookingPayment creates a captured (or authorized hold) payment record on Pack.Payments.
func (p *Pack) CreateBookingPayment(ctx context.Context, amountMinor int64, currency string, captureImmediately bool, idempotencyKey, description string) (*payment.PaymentRecord, error) {
	cur := payment.Currency(strings.ToUpper(strings.TrimSpace(currency)))
	if cur == "" {
		cur = payment.USD
	}
	rec, err := p.Payments.CreatePayment(ctx, payment.CreatePaymentInput{
		MerchantID:         DefaultMerchantID,
		TenantID:           "default",
		PaymentMethodRef:   "pm_tok_booking_card",
		PaymentMethodType:  payment.MethodCard,
		Amount:             payment.Money{Amount: amountMinor, Currency: cur},
		ConfirmImmediately: true,
		CaptureManual:      !captureImmediately,
		Description:        description,
		IdempotencyKey:     idempotencyKey,
	})
	return rec, err
}

func (p *Pack) VerifyPaymentReady(ctx context.Context, paymentRef string, requiredMinor int64, currency string) (bool, string, error) {
	if requiredMinor <= 0 {
		return true, "no_payment_required", nil
	}
	ref := strings.TrimSpace(paymentRef)
	if ref == "" {
		return false, "missing_payment_ref", nil
	}
	rec, err := p.Payments.GetPayment(ctx, DefaultMerchantID, "default", ref)
	if err != nil {
		return false, "payment_not_found", nil
	}
	if !payment.IsReadyForFulfillment(rec) {
		return false, fmt.Sprintf("payment_status_%s_not_captured", rec.Status), nil
	}
	if (rec.CapturedAmount.Amount - rec.RefundedAmount.Amount) < requiredMinor {
		return false, "captured_amount_below_required_deposit", nil
	}
	if currency != "" && !strings.EqualFold(string(rec.Amount.Currency), currency) {
		return false, "currency_mismatch", nil
	}
	return true, "settled", nil
}

func (p *Pack) RecordFinancialPosting(_ context.Context, kind string, refID string, amountMinor int64, currency string, meta map[string]string) error {
	if amountMinor <= 0 || p.Ledger == nil {
		return nil
	}
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if cur == "" {
		cur = "USD"
	}
	p.mu.Lock()
	p.txSeq++
	seq := p.txSeq
	p.mu.Unlock()

	debitAcc := "asset:cash:" + cur
	creditAcc := "liability:deferred_booking_revenue:" + cur
	if strings.Contains(kind, "refund") {
		debitAcc = "contra_revenue:booking_refunds:" + cur
		creditAcc = "asset:cash:" + cur
	} else if kind == "revenue_recognition" {
		debitAcc = "liability:deferred_booking_revenue:" + cur
		creditAcc = "revenue:recognized_booking:" + cur
	}

	_, err := p.Ledger.CommitTransaction(ledger.Transaction{
		TxID:           fmt.Sprintf("bktx_%s_%d", refID, seq),
		IdempotencyKey: fmt.Sprintf("bkidem_%s_%s_%d", kind, refID, amountMinor),
		ExternalRef:    refID,
		Description:    fmt.Sprintf("Booking %s (%s)", kind, refID),
		Metadata:       meta,
		Postings: []ledger.Posting{
			{AccountID: debitAcc, Type: ledger.EntryDebit, AmountCents: amountMinor, AmountMinor: amountMinor, Currency: cur, Memo: kind},
			{AccountID: creditAcc, Type: ledger.EntryCredit, AmountCents: amountMinor, AmountMinor: amountMinor, Currency: cur, Memo: kind},
		},
	})
	return err
}

func (p *Pack) IssueRefund(ctx context.Context, paymentRef string, refundMinor int64, currency string, reason string) (string, error) {
	if refundMinor <= 0 || strings.TrimSpace(paymentRef) == "" {
		return "", nil
	}
	cur := payment.Currency(strings.ToUpper(strings.TrimSpace(currency)))
	if cur == "" {
		cur = payment.USD
	}
	rec, err := p.Payments.RefundPayment(ctx, payment.RefundPaymentInput{
		MerchantID:     DefaultMerchantID,
		TenantID:       "default",
		PaymentID:      paymentRef,
		Amount:         payment.Money{Amount: refundMinor, Currency: cur},
		Reason:         reason,
		IdempotencyKey: fmt.Sprintf("refund_%s_%d", paymentRef, refundMinor),
	})
	if err != nil {
		return "", err
	}
	return rec.ID, nil
}

// ---------------------------------------------------------------------------
// Signed Time-Gated Native WebRTC Virtual Rooms
// ---------------------------------------------------------------------------

func (p *Pack) signRoomToken(roomID, role string, startUTC, endUTC time.Time) string {
	payload := fmt.Sprintf("%s|%s|%d|%d", roomID, role, startUTC.UTC().Unix(), endUTC.UTC().Unix())
	mac := hmac.New(sha256.New, p.roomSecret)
	_, _ = mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil)[:16])
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + sig
}

func (p *Pack) VerifySignedVirtualRoomToken(token string, nowUTC time.Time) (roomID, role string, err error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 2 {
		return "", "", errors.New("booking/webrtc: malformed virtual room token")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", "", err
	}
	mac := hmac.New(sha256.New, p.roomSecret)
	_, _ = mac.Write(raw)
	wantSig := hex.EncodeToString(mac.Sum(nil)[:16])
	if !hmac.Equal([]byte(parts[1]), []byte(wantSig)) {
		return "", "", errors.New("booking/webrtc: invalid virtual room HMAC")
	}
	segs := strings.Split(string(raw), "|")
	if len(segs) != 4 {
		return "", "", errors.New("booking/webrtc: invalid token claims")
	}
	var startUnix, endUnix int64
	_, _ = fmt.Sscanf(segs[2], "%d", &startUnix)
	_, _ = fmt.Sscanf(segs[3], "%d", &endUnix)
	// Allow joining 15 minutes early through 30 minutes after scheduled end
	if nowUTC.IsZero() {
		nowUTC = time.Now().UTC()
	}
	u := nowUTC.UTC().Unix()
	if u < startUnix-900 || u > endUnix+1800 {
		return "", "", errors.New("booking/webrtc: virtual room is outside active time gate")
	}
	return segs[0], segs[1], nil
}

func (p *Pack) ProvisionVirtualRoom(_ context.Context, refID, _ string, startUTC, endUTC time.Time) (string, string, error) {
	roomID := "rm_" + refID
	guestTok := p.signRoomToken(roomID, "guest", startUTC, endUTC)
	hostTok := p.signRoomToken(roomID, "host", startUTC, endUTC)
	return "/_packs/booking/webrtc/" + roomID + "?token=" + guestTok,
		"/_packs/booking/webrtc/" + roomID + "?token=" + hostTok,
		nil
}

func (p *Pack) serveSignedWebRTCRoom(w http.ResponseWriter, r *http.Request) {
	wantRoom := strings.TrimSpace(r.PathValue("room"))
	if wantRoom == "" {
		if idx := strings.LastIndex(r.URL.Path, "/"); idx >= 0 && idx+1 < len(r.URL.Path) {
			wantRoom = strings.TrimSpace(r.URL.Path[idx+1:])
		}
	}
	tok := r.URL.Query().Get("token")
	roomID, role, err := p.VerifySignedVirtualRoomToken(tok, p.nowUTC())
	if err != nil {
		_ = rawhttp.JSON(w, http.StatusForbidden, map[string]any{"error": err.Error()})
		return
	}
	if wantRoom != "" && roomID != wantRoom {
		_ = rawhttp.JSON(w, http.StatusForbidden, map[string]any{"error": "booking/webrtc: virtual room token does not match requested room"})
		return
	}
	// Generate RFC 5389 STUN Binding verification packet via primitives/webrtc
	var txID [12]byte
	copy(txID[:], []byte("rawgoroom123"))
	stunPkt := webrtc.EncodeSTUNBindingRequest(txID)
	decoded, _ := webrtc.DecodeSTUNMessage(stunPkt)
	_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
		"room_id":             roomID,
		"role":                role,
		"stun_fingerprint_ok": decoded.FingerprintOK,
		"status":              "ready",
	})
}

// ---------------------------------------------------------------------------
// ISO 32000-1 PDF 1.7 Event Tickets (with Embedded QR PNG) & Tax Invoices
// ---------------------------------------------------------------------------

// RenderEventTicketPDF builds a downloadable ISO 32000-1 PDF 1.7 Event Ticket with an embedded PNG QR code.
func (p *Pack) RenderEventTicketPDF(eventTitle, attendeeName, tierName, seatID, occKey, verificationCode, qrToken string) (pdf.Result, error) {
	qrPNG, err := rawadmin.RenderBookingQRCodePNG(qrToken, 5)
	if err != nil {
		return pdf.Result{}, err
	}
	doc := pdf.NewDocument(pdf.Options{
		Title:           "Event Ticket — " + eventTitle,
		Author:          "RawGo Events OS",
		Subject:         "Cryptographic Event Ticket " + verificationCode,
		HeaderText:      "RawGo Verified Event Pass",
		FooterText:      "Present QR code at Check-In Desk · Anti-Passback Protected",
		PageSize:        pdf.PageA4,
		Margin:          48.0,
		CompressStreams: true,
	})
	doc.AddHeading(eventTitle, 1)
	doc.AddParagraph("Attendee: " + attendeeName)
	doc.AddHorizontalRule()
	doc.AddTable(
		[]string{"Tier", "Seat", "Occurrence", "Verification"},
		[][]string{{tierName, firstStr(seatID, "GA"), occKey, verificationCode}},
	)
	if err := doc.AddImageBytes(qrPNG, 150, 150); err != nil {
		return pdf.Result{}, err
	}
	return doc.Render()
}

func (p *Pack) RenderTicketOrInvoicePDF(ctx context.Context, kind string, id string) ([]byte, error) {
	if kind == "ticket" {
		if p.AdminPanel != nil {
			if tkt, ev, ok := p.AdminPanel.GetBookingTicketWithEvent(id); ok {
				res, err := p.RenderEventTicketPDF(ev.Title, tkt.AttendeeName, tkt.TierName, tkt.SeatID, tkt.OccurrenceKey, tkt.VerificationCode, tkt.QRToken)
				if err != nil {
					return nil, err
				}
				return res.Bytes, nil
			}
		}
		if p.Engine != nil {
			if snap, err := p.Engine.Snapshot(ctx); err == nil {
				if tkt, ok := snap.Tickets[id]; ok {
					ev := snap.Events[tkt.EventID]
					res, rErr := p.RenderEventTicketPDF(ev.Title, tkt.AttendeeName, tkt.TierName, tkt.SeatID, tkt.OccurrenceKey, tkt.Code, tkt.QRToken)
					if rErr != nil {
						return nil, rErr
					}
					return res.Bytes, nil
				}
			}
		}
	}

	if kind == "invoice" {
		doc := pdf.NewDocument(pdf.Options{
			Title:           "Tax Receipt / Invoice " + id,
			Author:          "RawGo Booking & Events OS",
			Subject:         "Booking Financial Receipt " + id,
			HeaderText:      "RawGo Official Tax Receipt & Invoice",
			FooterText:      "Retain this receipt for your accounting & tax records",
			PageSize:        pdf.PageA4,
			Margin:          44.0,
			CompressStreams: true,
		})
		if p.AdminPanel != nil {
			if appt, isAppt, ord, isOrd := p.AdminPanel.GetBookingAppointmentOrOrder(id); isAppt || isOrd {
				if isAppt {
					doc.AddHeading("Tax Receipt / Invoice — "+appt.Reference, 1)
					doc.AddParagraph(fmt.Sprintf("Customer: %s <%s>", appt.CustomerName, appt.CustomerEmail))
					doc.AddHorizontalRule()
					doc.AddTable([]string{"Service", "Scheduled (UTC)", "Total", "Paid", "Refunded", "Status"}, [][]string{{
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
					doc.AddHorizontalRule()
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
		if p.Engine != nil {
			if snap, err := p.Engine.Snapshot(ctx); err == nil {
				if appt, ok := snap.Appointments[id]; ok {
					svc := snap.Services[appt.ServiceID]
					doc.AddHeading("Tax Receipt / Invoice — "+appt.Reference, 1)
					doc.AddParagraph(fmt.Sprintf("Customer: %s <%s>", appt.CustomerName, appt.CustomerEmail))
					doc.AddHorizontalRule()
					doc.AddTable([]string{"Service", "Scheduled (UTC)", "Total", "Paid", "Refunded", "Status"}, [][]string{{
						firstStr(svc.Name, appt.ServiceID),
						appt.StartUTC.UTC().Format("2006-01-02 15:04"),
						fmt.Sprintf("%d %s", appt.TotalMinor, appt.Currency),
						fmt.Sprintf("%d %s", appt.PaidMinor, appt.Currency),
						fmt.Sprintf("%d %s", appt.RefundedMinor, appt.Currency),
						appt.Status,
					}})
					res, rErr := doc.Render()
					if rErr != nil {
						return nil, rErr
					}
					return res.Bytes, nil
				}
				if ord, ok := snap.TicketOrders[id]; ok {
					ev := snap.Events[ord.EventID]
					doc.AddHeading("Tax Receipt / Invoice — "+ord.Reference, 1)
					doc.AddParagraph(fmt.Sprintf("Buyer: %s <%s>", ord.BuyerName, ord.BuyerEmail))
					doc.AddHorizontalRule()
					doc.AddTable([]string{"Event", "Occurrence", "Total", "Paid", "Refunded", "Status"}, [][]string{{
						firstStr(ev.Title, ord.EventID),
						ord.OccurrenceKey,
						fmt.Sprintf("%d %s", ord.TotalMinor, ord.Currency),
						fmt.Sprintf("%d %s", ord.PaidMinor, ord.Currency),
						fmt.Sprintf("%d %s", ord.RefundedMinor, ord.Currency),
						ord.Status,
					}})
					res, rErr := doc.Render()
					if rErr != nil {
						return nil, rErr
					}
					return res.Bytes, nil
				}
			}
		}
		doc.AddHeading("Tax Receipt / Invoice — "+id, 1)
		res, err := doc.Render()
		if err != nil {
			return nil, err
		}
		return res.Bytes, nil
	}

	doc := pdf.NewDocument(pdf.Options{Title: "Booking Document " + id, PageSize: pdf.PageA4, CompressStreams: true})
	doc.AddHeading("Booking Document "+id, 1)
	res, err := doc.Render()
	if err != nil {
		return nil, err
	}
	return res.Bytes, nil
}

// ---------------------------------------------------------------------------
// Mail (.ics Invite Attachment), Notify Preferences & Web Push Lifecycle Fan-Out
// + Fenced Idempotent Reminders (24h, 1h), Waitlist Offer Sweep & Follow-Ups
// ---------------------------------------------------------------------------

func (p *Pack) initNotifierAndDispatchLedger(ctx context.Context) error {
	p.mu.Lock()
	if p.sentDispatches == nil {
		p.sentDispatches = make(map[string]time.Time)
	}
	p.mu.Unlock()

	p.PreferenceStore = notify.NewMemoryPreferenceStore()
	prefProvider := p.opts.PreferenceProvider
	if prefProvider == nil {
		prefProvider = p.PreferenceStore
	}
	p.MailTransport = mail.NewMemoryTransport()

	nCfg := notify.DefaultConfig()
	nCfg.DefaultChannels = []string{"email", "web_push", "in_app"}
	nCfg.DefaultTimeZone = "UTC"
	nCfg.StoreInInboxByDefault = true
	nCfg.PreferenceProvider = prefProvider

	nd, err := notify.New(nCfg)
	if err != nil {
		return err
	}
	_ = nd.ReplaceHandler(notify.ChannelConfig{
		Name:    "email",
		Enabled: true,
		Handler: notify.HandlerFunc{
			ChannelName: "email",
			Fn: func(_ context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				return notify.HandlerResult{ProviderMessageID: "mail_" + env.NotificationID}, nil
			},
		},
	})
	_ = nd.ReplaceHandler(notify.ChannelConfig{
		Name:    "web_push",
		Enabled: true,
		Handler: notify.HandlerFunc{
			ChannelName: "web_push",
			Fn: func(_ context.Context, env notify.DeliveryEnvelope) (notify.HandlerResult, error) {
				return notify.HandlerResult{ProviderMessageID: "push_" + env.NotificationID}, nil
			},
		},
	})
	p.Notifier = nd

	if p.SQLiteDB != nil {
		const ddl = `CREATE TABLE IF NOT EXISTS mvc_booking_lifecycle_dispatches (
			dedup_key TEXT PRIMARY KEY,
			kind TEXT NOT NULL,
			entity_id TEXT NOT NULL,
			recipient_email TEXT NOT NULL,
			sent_at_utc TEXT NOT NULL
		)`
		if _, dbErr := p.SQLiteDB.ExecContext(ctx, ddl); dbErr != nil {
			return dbErr
		}
	}
	return nil
}

func (p *Pack) claimLifecycleDispatch(ctx context.Context, dedupKey, kind, entityID, recipientEmail string) bool {
	dedupKey = strings.TrimSpace(dedupKey)
	if dedupKey == "" {
		return false
	}
	now := p.nowUTC()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sentDispatches == nil {
		p.sentDispatches = make(map[string]time.Time)
	}
	if _, exists := p.sentDispatches[dedupKey]; exists {
		return false
	}
	if p.SQLiteDB != nil {
		var existing string
		qErr := p.SQLiteDB.QueryRowContext(ctx,
			"SELECT dedup_key FROM mvc_booking_lifecycle_dispatches WHERE dedup_key = ?",
			dedupKey,
		).Scan(&existing)
		if qErr == nil {
			p.sentDispatches[dedupKey] = now
			return false
		}
		if _, insErr := p.SQLiteDB.ExecContext(ctx,
			"INSERT INTO mvc_booking_lifecycle_dispatches (dedup_key, kind, entity_id, recipient_email, sent_at_utc) VALUES (?, ?, ?, ?, ?)",
			dedupKey, kind, entityID, strings.ToLower(strings.TrimSpace(recipientEmail)), now.Format(time.RFC3339Nano),
		); insErr != nil {
			p.sentDispatches[dedupKey] = now
			return false
		}
	}
	p.sentDispatches[dedupKey] = now
	return true
}

func (p *Pack) releaseLifecycleDispatch(ctx context.Context, dedupKey string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.sentDispatches, dedupKey)
	if p.SQLiteDB != nil {
		_, _ = p.SQLiteDB.ExecContext(ctx, "DELETE FROM mvc_booking_lifecycle_dispatches WHERE dedup_key = ?", dedupKey)
	}
}

func (p *Pack) dispatchLifecycleWithReport(ctx context.Context, eventName, recipientEmail, recipientName, subject, textBody string, icsAttachment []byte) (bool, error) {
	recipientEmail = strings.TrimSpace(recipientEmail)
	if recipientEmail == "" {
		return false, nil
	}
	normRecipient := strings.ToLower(recipientEmail)
	sender := strings.TrimSpace(p.opts.SenderEmail)
	if sender == "" {
		sender = "calendar@rawgo.local"
	}
	origin := strings.TrimSpace(p.opts.ApplicationOrigin)
	if origin == "" {
		origin = "http://localhost:8080"
	}

	msg := mail.Message{
		From:     sender,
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
			ContentType: fmt.Sprintf("text/calendar; charset=utf-8; method=%s", method),
			Data:        icsAttachment,
		}}
	}

	safeID := "bk_" + strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, eventName)
	pushNotif := push.NewBrowserNotificationPayload(safeID, subject, textBody, "/events")
	_ = pushNotif.Validate(origin, []string{"/events", "/portal"})

	var (
		channelsDelivered []string
		emailDelivered    bool
		webPushDelivered  bool
		inAppDelivered    bool
	)
	if p.Notifier != nil {
		rep, err := p.Notifier.Send(ctx, notify.Request{
			RecipientID:      normRecipient,
			RecipientAddress: recipientEmail,
			TimeZone:         "UTC",
			Category:         "booking." + eventName,
			Title:            subject,
			Body:             textBody,
			Metadata:         map[string]string{"recipient_name": recipientName, "event": eventName},
		})
		if err != nil {
			return false, err
		}
		for _, rRep := range rep.Recipients {
			for _, out := range rRep.Outcomes {
				if out.Outcome != notify.OutcomeAccepted && out.Outcome != notify.OutcomeConfirmed {
					continue
				}
				switch out.Channel {
				case "email":
					if !emailDelivered {
						emailDelivered = true
						channelsDelivered = append(channelsDelivered, "email")
					}
				case "web_push":
					if !webPushDelivered {
						webPushDelivered = true
						channelsDelivered = append(channelsDelivered, "web_push")
					}
				case "in_app":
					if !inAppDelivered {
						inAppDelivered = true
						channelsDelivered = append(channelsDelivered, "in_app")
					}
				}
			}
		}
	} else {
		emailDelivered = true
		webPushDelivered = true
		inAppDelivered = true
		channelsDelivered = []string{"email", "web_push", "in_app"}
	}

	if emailDelivered && p.MailTransport != nil {
		if _, err := p.MailTransport.SendMessage(ctx, &msg); err != nil {
			return false, err
		}
	}

	if len(channelsDelivered) == 0 {
		return false, nil
	}

	p.mu.Lock()
	p.notices = append(p.notices, DispatchedLifecycleNotice{
		Event:             eventName,
		RecipientEmail:    recipientEmail,
		Subject:           subject,
		MailMessage:       msg,
		PushPayload:       pushNotif,
		HasICS:            len(icsAttachment) > 0,
		ChannelsDelivered: channelsDelivered,
		EmailDelivered:    emailDelivered,
		WebPushDelivered:  webPushDelivered,
		InAppDelivered:    inAppDelivered,
		SentAt:            p.nowUTC(),
	})
	p.mu.Unlock()
	return true, nil
}

func (p *Pack) DispatchLifecycleNotification(ctx context.Context, eventName, recipientEmail, recipientName, subject, textBody string, icsAttachment []byte) error {
	_, err := p.dispatchLifecycleWithReport(ctx, eventName, recipientEmail, recipientName, subject, textBody, icsAttachment)
	return err
}

// DispatchedNotices returns a snapshot of lifecycle notifications sent through Pack.
func (p *Pack) DispatchedNotices() []DispatchedLifecycleNotice {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]DispatchedLifecycleNotice, len(p.notices))
	copy(out, p.notices)
	return out
}

func classifyReminderWindow(nowUTC, startUTC time.Time) (string, time.Duration, int, bool) {
	lead := startUTC.Sub(nowUTC)
	if lead <= 0 || lead > 24*time.Hour {
		return "", 0, 0, false
	}
	if lead <= time.Hour {
		return "1h", time.Hour, 60, true
	}
	return "24h", 24 * time.Hour, 1440, true
}

// SendDueReminders dispatches idempotent 24h and 1h reminders (with RFC 5545 .ics attachments
// and notify channel preference + Web Push support) for upcoming appointments and event occurrences.
func (p *Pack) SendDueReminders(ctx context.Context) (ReminderSweepResult, error) {
	now := p.nowUTC()
	sender := firstStr(p.opts.SenderEmail, "calendar@rawgo.local")
	var res ReminderSweepResult

	// 1. Standalone Engine Appointments & Events
	if p.Engine != nil {
		snap, err := p.Engine.Snapshot(ctx)
		if err != nil {
			return res, err
		}
		for _, appt := range snap.Appointments {
			switch appt.Status {
			case "confirmed", "rescheduled", "checked_in":
			default:
				continue
			}
			if strings.TrimSpace(appt.CustomerEmail) == "" {
				continue
			}
			bucket, trigDur, _, ok := classifyReminderWindow(now, appt.StartUTC)
			if !ok {
				continue
			}
			dedupKey := fmt.Sprintf("rem:%s:engine:appt:%s:%d", bucket, appt.ID, appt.StartUTC.UTC().Unix())
			if !p.claimLifecycleDispatch(ctx, dedupKey, "appointment.reminder."+bucket, appt.ID, appt.CustomerEmail) {
				continue
			}
			svc := snap.Services[appt.ServiceID]
			svcTitle := firstStr(svc.Name, "Scheduled Appointment")
			locLabel := appt.VirtualRoomURL
			if locLabel == "" && appt.LocationID != "" {
				locLabel = snap.Locations[appt.LocationID].Name
			}
			icsBytes := rawbooking.SerializeICS(rawbooking.ICSCalendar{
				ProdID:  "-//RawGo//Booking & Events OS//EN",
				Method:  rawbooking.ICSMethodRequest,
				CalName: svcTitle,
				Events: []rawbooking.ICSEvent{{
					UID:            appt.ID + "@rawgo.local",
					Sequence:       appt.Sequence,
					DTStamp:        now,
					StartUTC:       appt.StartUTC,
					EndUTC:         appt.EndUTC,
					TimeZone:       firstStr(appt.CustomerTimeZone, "UTC"),
					Summary:        svcTitle,
					Description:    fmt.Sprintf("Reminder (%s): %s (%s)", bucket, svcTitle, appt.Reference),
					Location:       locLabel,
					Status:         "CONFIRMED",
					OrganizerEmail: sender,
					Attendees:      []rawbooking.ICSAttendee{{Name: appt.CustomerName, Email: appt.CustomerEmail, PartStat: "ACCEPTED"}},
					Alarms:         []rawbooking.ICSAlarm{{TriggerBefore: trigDur, Description: svcTitle}},
				}},
			})
			subj := fmt.Sprintf("Reminder (%s): %s — %s", bucket, svcTitle, appt.Reference)
			body := fmt.Sprintf("Hi %s,\n\nYour %s appointment (%s) begins at %s UTC.",
				firstStr(appt.CustomerName, "there"), svcTitle, appt.Reference, appt.StartUTC.UTC().Format(time.RFC3339))
			delivered, dErr := p.dispatchLifecycleWithReport(ctx, "appointment.reminder."+bucket, appt.CustomerEmail, appt.CustomerName, subj, body, icsBytes)
			if dErr != nil {
				p.releaseLifecycleDispatch(ctx, dedupKey)
				return res, dErr
			}
			if delivered {
				if bucket == "1h" {
					res.Appointments1h++
				} else {
					res.Appointments24h++
				}
				res.TotalSent++
			}
		}

		// Upcoming standalone events (orders + going RSVPs)
		type engineOccMatch struct {
			ev  rawbooking.Event
			occ rawbooking.ExpandedOccurrence
		}
		upcomingByEvent := make(map[string][]rawbooking.ExpandedOccurrence)
		for _, ev := range snap.Events {
			if ev.Status != "published" {
				continue
			}
			occs, oErr := rawbooking.ExpandRecurrenceWindow(ev.Series, now, now.Add(24*time.Hour+time.Minute), 64)
			if oErr == nil && len(occs) > 0 {
				upcomingByEvent[ev.ID] = occs
			}
		}
		resolveEngineOcc := func(eventID, occKey string) (engineOccMatch, bool) {
			occs := upcomingByEvent[eventID]
			if len(occs) == 0 {
				return engineOccMatch{}, false
			}
			ev := snap.Events[eventID]
			for _, o := range occs {
				if occKey == "" || o.OccurrenceKey == occKey {
					return engineOccMatch{ev: ev, occ: o}, true
				}
			}
			return engineOccMatch{}, false
		}
		sendEngineEventReminder := func(ev rawbooking.Event, occ rawbooking.ExpandedOccurrence, email, name string) error {
			email = strings.TrimSpace(email)
			if email == "" {
				return nil
			}
			bucket, trigDur, _, ok := classifyReminderWindow(now, occ.StartUTC)
			if !ok {
				return nil
			}
			dedupKey := fmt.Sprintf("rem:%s:engine:event:%s:%s:%s", bucket, ev.ID, occ.OccurrenceKey, strings.ToLower(email))
			if !p.claimLifecycleDispatch(ctx, dedupKey, "event.reminder."+bucket, ev.ID, email) {
				return nil
			}
			title := firstStr(occ.TitleOverride, ev.Title)
			icsBytes := rawbooking.SerializeICS(rawbooking.ICSCalendar{
				ProdID:  "-//RawGo//Booking & Events OS//EN",
				Method:  rawbooking.ICSMethodRequest,
				CalName: title,
				Events: []rawbooking.ICSEvent{{
					UID:            fmt.Sprintf("%s-%s@rawgo.local", ev.ID, occ.OccurrenceKey),
					DTStamp:        now,
					StartUTC:       occ.StartUTC,
					EndUTC:         occ.EndUTC,
					TimeZone:       firstStr(occ.TimeZone, "UTC"),
					Summary:        title,
					Description:    fmt.Sprintf("Event Reminder (%s): %s", bucket, title),
					Location:       ev.VirtualMeetingURL,
					Status:         "CONFIRMED",
					OrganizerEmail: sender,
					Attendees:      []rawbooking.ICSAttendee{{Name: name, Email: email, PartStat: "ACCEPTED"}},
					Alarms:         []rawbooking.ICSAlarm{{TriggerBefore: trigDur, Description: title}},
				}},
			})
			subj := fmt.Sprintf("Event Reminder (%s): %s", bucket, title)
			body := fmt.Sprintf("Hi %s,\n\n%s starts at %s UTC.", firstStr(name, "there"), title, occ.StartUTC.UTC().Format(time.RFC3339))
			delivered, dErr := p.dispatchLifecycleWithReport(ctx, "event.reminder."+bucket, email, name, subj, body, icsBytes)
			if dErr != nil {
				p.releaseLifecycleDispatch(ctx, dedupKey)
				return dErr
			}
			if delivered {
				if bucket == "1h" {
					res.Events1h++
				} else {
					res.Events24h++
				}
				res.TotalSent++
			}
			return nil
		}
		for _, ord := range snap.TicketOrders {
			if ord.Status != "confirmed" {
				continue
			}
			if m, ok := resolveEngineOcc(ord.EventID, ord.OccurrenceKey); ok {
				if err := sendEngineEventReminder(m.ev, m.occ, ord.BuyerEmail, ord.BuyerName); err != nil {
					return res, err
				}
			}
		}
		for _, rsvp := range snap.RSVPs {
			if rsvp.Response != "going" {
				continue
			}
			if m, ok := resolveEngineOcc(rsvp.EventID, rsvp.OccurrenceKey); ok {
				if err := sendEngineEventReminder(m.ev, m.occ, rsvp.AttendeeEmail, rsvp.AttendeeName); err != nil {
					return res, err
				}
			}
		}
	}

	// 2. V12 AdminPanel Appointments & Events
	if p.AdminPanel != nil {
		for _, appt := range p.AdminPanel.ListBookingAppointments("") {
			switch appt.Status {
			case "confirmed", "rescheduled":
			default:
				continue
			}
			if strings.TrimSpace(appt.CustomerEmail) == "" {
				continue
			}
			bucket, _, alarmMins, ok := classifyReminderWindow(now, appt.StartUTC)
			if !ok {
				continue
			}
			dedupKey := fmt.Sprintf("rem:%s:admin:appt:%s:%d", bucket, appt.ID, appt.StartUTC.UTC().Unix())
			if !p.claimLifecycleDispatch(ctx, dedupKey, "appointment.reminder."+bucket, appt.ID, appt.CustomerEmail) {
				continue
			}
			svcTitle := firstStr(appt.ServiceTitle, "Scheduled Appointment")
			icsBytes := rawadmin.SerializeBookingICS(rawadmin.BookingICSCalendar{
				Method:   "REQUEST",
				CalName:  svcTitle,
				TimeZone: firstStr(appt.CustomerTimeZone, "UTC"),
				Events: []rawadmin.BookingICSEvent{{
					UID:            appt.ID + "@rawgo.local",
					Sequence:       appt.Version,
					StartUTC:       appt.StartUTC,
					EndUTC:         appt.EndUTC,
					TimeZone:       firstStr(appt.CustomerTimeZone, "UTC"),
					Summary:        svcTitle,
					Description:    fmt.Sprintf("Reminder (%s): %s (%s)", bucket, svcTitle, appt.Reference),
					Location:       appt.VirtualJoinURL,
					Status:         "CONFIRMED",
					OrganizerEmail: sender,
					AttendeeEmail:  appt.CustomerEmail,
					AttendeeName:   appt.CustomerName,
					PartStat:       "ACCEPTED",
					AlarmMinutes:   alarmMins,
				}},
			})
			subj := fmt.Sprintf("Reminder (%s): %s — %s", bucket, svcTitle, appt.Reference)
			body := fmt.Sprintf("Hi %s,\n\nYour %s appointment (%s) begins at %s UTC.",
				firstStr(appt.CustomerName, "there"), svcTitle, appt.Reference, appt.StartUTC.UTC().Format(time.RFC3339))
			delivered, dErr := p.dispatchLifecycleWithReport(ctx, "appointment.reminder."+bucket, appt.CustomerEmail, appt.CustomerName, subj, body, icsBytes)
			if dErr != nil {
				p.releaseLifecycleDispatch(ctx, dedupKey)
				return res, dErr
			}
			if delivered {
				if bucket == "1h" {
					res.Appointments1h++
				} else {
					res.Appointments24h++
				}
				res.TotalSent++
			}
		}

		type adminOccMatch struct {
			ev  rawadmin.BookingEventSeries
			occ rawadmin.BookingExpandedOccurrence
		}
		adminEvents := p.AdminPanel.ListBookingEvents("")
		evByID := make(map[string]rawadmin.BookingEventSeries, len(adminEvents))
		adminUpcoming := make(map[string][]rawadmin.BookingExpandedOccurrence)
		for _, ev := range adminEvents {
			evByID[ev.ID] = ev
			if ev.Status != "published" {
				continue
			}
			occs, oErr := rawadmin.ExpandBookingRecurrenceWindow(ev.Recurrence, now, now.Add(24*time.Hour+time.Minute), 64)
			if oErr == nil && len(occs) > 0 {
				adminUpcoming[ev.ID] = occs
			}
		}
		resolveAdminOcc := func(eventID, occKey string) (adminOccMatch, bool) {
			occs := adminUpcoming[eventID]
			if len(occs) == 0 {
				return adminOccMatch{}, false
			}
			ev := evByID[eventID]
			for _, o := range occs {
				if occKey == "" || o.OccurrenceKey == occKey {
					return adminOccMatch{ev: ev, occ: o}, true
				}
			}
			return adminOccMatch{}, false
		}
		sendAdminEventReminder := func(ev rawadmin.BookingEventSeries, occ rawadmin.BookingExpandedOccurrence, email, name string) error {
			email = strings.TrimSpace(email)
			if email == "" {
				return nil
			}
			bucket, _, alarmMins, ok := classifyReminderWindow(now, occ.StartUTC)
			if !ok {
				return nil
			}
			dedupKey := fmt.Sprintf("rem:%s:admin:event:%s:%s:%s", bucket, ev.ID, occ.OccurrenceKey, strings.ToLower(email))
			if !p.claimLifecycleDispatch(ctx, dedupKey, "event.reminder."+bucket, ev.ID, email) {
				return nil
			}
			title := firstStr(occ.TitleOverride, ev.Title)
			icsBytes := rawadmin.SerializeBookingICS(rawadmin.BookingICSCalendar{
				Method:   "REQUEST",
				CalName:  title,
				TimeZone: firstStr(occ.TimeZone, "UTC"),
				Events: []rawadmin.BookingICSEvent{{
					UID:            fmt.Sprintf("%s-%s@rawgo.local", ev.ID, occ.OccurrenceKey),
					StartUTC:       occ.StartUTC,
					EndUTC:         occ.EndUTC,
					TimeZone:       firstStr(occ.TimeZone, "UTC"),
					Summary:        title,
					Description:    fmt.Sprintf("Event Reminder (%s): %s", bucket, title),
					Location:       ev.VirtualRoomURL,
					Status:         "CONFIRMED",
					OrganizerEmail: firstStr(ev.OrganizerEmail, sender),
					AttendeeEmail:  email,
					AttendeeName:   name,
					PartStat:       "ACCEPTED",
					AlarmMinutes:   alarmMins,
				}},
			})
			subj := fmt.Sprintf("Event Reminder (%s): %s", bucket, title)
			body := fmt.Sprintf("Hi %s,\n\n%s starts at %s UTC.", firstStr(name, "there"), title, occ.StartUTC.UTC().Format(time.RFC3339))
			delivered, dErr := p.dispatchLifecycleWithReport(ctx, "event.reminder."+bucket, email, name, subj, body, icsBytes)
			if dErr != nil {
				p.releaseLifecycleDispatch(ctx, dedupKey)
				return dErr
			}
			if delivered {
				if bucket == "1h" {
					res.Events1h++
				} else {
					res.Events24h++
				}
				res.TotalSent++
			}
			return nil
		}
		for _, ord := range p.AdminPanel.ListBookingOrders("") {
			if ord.Status != "confirmed" {
				continue
			}
			if m, ok := resolveAdminOcc(ord.EventID, ord.OccurrenceKey); ok {
				if err := sendAdminEventReminder(m.ev, m.occ, ord.BuyerEmail, ord.BuyerName); err != nil {
					return res, err
				}
			}
		}
		for _, rsvp := range p.AdminPanel.ListBookingRSVPs("") {
			if rsvp.Response != "going" {
				continue
			}
			if m, ok := resolveAdminOcc(rsvp.EventID, rsvp.OccurrenceKey); ok {
				if err := sendAdminEventReminder(m.ev, m.occ, rsvp.AttendeeEmail, rsvp.AttendeeName); err != nil {
					return res, err
				}
			}
		}
	}

	return res, nil
}

// ExpireWaitlistOffers sweeps expired Priority Claim Hold Tokens across standalone Engine and
// V12 AdminPanel, advancing offers in FIFO order to the next person on the waitlist.
func (p *Pack) ExpireWaitlistOffers(ctx context.Context) (WaitlistSweepResult, error) {
	now := p.nowUTC()
	var res WaitlistSweepResult

	if p.Engine != nil {
		beforeOffered := make(map[string]string)
		if preSnap, preErr := p.Engine.Snapshot(ctx); preErr == nil {
			for _, wl := range preSnap.Waitlist {
				if wl.Status == "offered" && wl.OfferHoldID != "" {
					beforeOffered[wl.ID] = wl.OfferHoldID
				}
			}
		}
		expiredN, err := p.Engine.ExpireDueHolds(ctx)
		if err != nil {
			return res, err
		}
		res.ExpiredStandaloneHolds = expiredN
		snap, sErr := p.Engine.Snapshot(ctx)
		if sErr == nil {
			for _, wl := range snap.Waitlist {
				if wl.Status != "offered" || wl.OfferHoldID == "" {
					continue
				}
				if beforeOffered[wl.ID] != wl.OfferHoldID {
					res.PromotedStandalone++
				}
				if strings.TrimSpace(wl.CustomerEmail) == "" {
					continue
				}
				dedupKey := fmt.Sprintf("waitlist_offer:engine:%s:%s", wl.ID, wl.OfferHoldID)
				if !p.claimLifecycleDispatch(ctx, dedupKey, "waitlist.offered", wl.ID, wl.CustomerEmail) {
					continue
				}
				targetTitle := firstStr(snap.Events[wl.EventID].Title, snap.Services[wl.ServiceID].Name)
				targetTitle = firstStr(targetTitle, "Waitlist Spot")
				expStr := ""
				if wl.OfferExpiresAtUTC != nil {
					expStr = wl.OfferExpiresAtUTC.UTC().Format(time.RFC3339)
				}
				subj := "Priority Waitlist Offer Available — " + targetTitle
				body := fmt.Sprintf("Hi %s,\n\nA spot opened for %s! Claim with priority hold %s (token: %s) before %s.",
					firstStr(wl.CustomerName, "there"), targetTitle, wl.OfferHoldID, wl.OfferClaimToken, expStr)
				if _, dErr := p.dispatchLifecycleWithReport(ctx, "waitlist.offered", wl.CustomerEmail, wl.CustomerName, subj, body, nil); dErr != nil {
					p.releaseLifecycleDispatch(ctx, dedupKey)
					return res, dErr
				}
			}
		}
	}

	if p.AdminPanel != nil {
		promoted, err := p.AdminPanel.ExpireBookingWaitlistOffers(ctx, now)
		if err != nil {
			return res, err
		}
		res.PromotedAdmin = len(promoted)
	}

	return res, nil
}

// SendPostAppointmentFollowUps sends idempotent post-appointment review / follow-up messages
// after completed appointments across standalone Engine and V12 AdminPanel.
func (p *Pack) SendPostAppointmentFollowUps(ctx context.Context) (int, error) {
	now := p.nowUTC()
	const maxFollowUpWindow = 14 * 24 * time.Hour
	sent := 0

	if p.Engine != nil {
		snap, err := p.Engine.Snapshot(ctx)
		if err != nil {
			return sent, err
		}
		for _, appt := range snap.Appointments {
			switch appt.Status {
			case "confirmed", "checked_in", "completed":
			default:
				continue
			}
			if appt.EndUTC.IsZero() || now.Before(appt.EndUTC) || now.Sub(appt.EndUTC) > maxFollowUpWindow {
				continue
			}
			if strings.TrimSpace(appt.CustomerEmail) == "" {
				continue
			}
			dedupKey := fmt.Sprintf("followup:engine:appt:%s", appt.ID)
			if !p.claimLifecycleDispatch(ctx, dedupKey, "appointment.followup", appt.ID, appt.CustomerEmail) {
				continue
			}
			svcTitle := firstStr(snap.Services[appt.ServiceID].Name, "Appointment")
			subj := fmt.Sprintf("Thank you for visiting — %s (%s)", svcTitle, appt.Reference)
			body := fmt.Sprintf("Hi %s,\n\nThank you for attending your %s session (%s). Reply or visit your portal to share a review or schedule a follow-up.",
				firstStr(appt.CustomerName, "there"), svcTitle, appt.Reference)
			delivered, dErr := p.dispatchLifecycleWithReport(ctx, "appointment.followup", appt.CustomerEmail, appt.CustomerName, subj, body, nil)
			if dErr != nil {
				p.releaseLifecycleDispatch(ctx, dedupKey)
				return sent, dErr
			}
			if delivered {
				sent++
			}
		}
	}

	if p.AdminPanel != nil {
		for _, appt := range p.AdminPanel.ListBookingAppointments("") {
			switch appt.Status {
			case "confirmed", "rescheduled", "completed":
			default:
				continue
			}
			if appt.EndUTC.IsZero() || now.Before(appt.EndUTC) || now.Sub(appt.EndUTC) > maxFollowUpWindow {
				continue
			}
			if strings.TrimSpace(appt.CustomerEmail) == "" {
				continue
			}
			dedupKey := fmt.Sprintf("followup:admin:appt:%s", appt.ID)
			if !p.claimLifecycleDispatch(ctx, dedupKey, "appointment.followup", appt.ID, appt.CustomerEmail) {
				continue
			}
			svcTitle := firstStr(appt.ServiceTitle, "Appointment")
			subj := fmt.Sprintf("Thank you for visiting — %s (%s)", svcTitle, appt.Reference)
			body := fmt.Sprintf("Hi %s,\n\nThank you for attending your %s session (%s). Visit your portal to leave feedback or schedule your next visit.",
				firstStr(appt.CustomerName, "there"), svcTitle, appt.Reference)
			delivered, dErr := p.dispatchLifecycleWithReport(ctx, "appointment.followup", appt.CustomerEmail, appt.CustomerName, subj, body, nil)
			if dErr != nil {
				p.releaseLifecycleDispatch(ctx, dedupKey)
				return sent, dErr
			}
			if delivered {
				sent++
			}
		}
	}

	return sent, nil
}

// ---------------------------------------------------------------------------
// Combinatorial Staff-Shift & Conference Session-to-Room Optimizer
// (primitives/hungarian + primitives/mincostflow + primitives/galeshapley)
// ---------------------------------------------------------------------------

const maxOptimizeMatrixDim = 128

func (p *Pack) OptimizeScheduleAssignments(req OptimizeScheduleRequest) (OptimizeScheduleResult, error) {
	if len(req.Workers) > maxOptimizeMatrixDim || len(req.Targets) > maxOptimizeMatrixDim || len(req.CostMatrix) > maxOptimizeMatrixDim {
		return OptimizeScheduleResult{}, fmt.Errorf("booking/optimize: dimensions exceed maximum (%d)", maxOptimizeMatrixDim)
	}
	alg := strings.ToLower(strings.TrimSpace(req.Algorithm))
	if alg == "" {
		alg = "hungarian"
	}
	workers := req.Workers
	if len(workers) < 2 {
		workers = []string{"Dr. Vance", "Dr. Lin", "Dr. Patel"}
	}
	targets := req.Targets
	if len(targets) < len(workers) {
		targets = make([]string, len(workers))
		for i := range workers {
			targets[i] = fmt.Sprintf("Room-Slot-%d", i+1)
		}
	}

	switch alg {
	case "galeshapley":
		var wPrefs []galeshapley.WorkloadPreference
		for _, w := range workers {
			wPrefs = append(wPrefs, galeshapley.WorkloadPreference{WorkloadID: w, PreferredHosts: targets})
		}
		var hPrefs []galeshapley.HostPoolPreference
		for _, t := range targets {
			hPrefs = append(hPrefs, galeshapley.HostPoolPreference{HostPoolID: t, Capacity: 1, PreferredWorkloads: workers})
		}
		rep, err := galeshapley.SolveCapacitatedStableMatching(galeshapley.StableMatchingSpec{
			ClusterMarketName: "booking-session-room-da",
			Workloads:         wPrefs,
			HostPools:         hPrefs,
		})
		if err != nil {
			return OptimizeScheduleResult{}, err
		}
		assign := make(map[string]string, len(rep.Placements))
		for _, pl := range rep.Placements {
			if pl.Matched {
				assign[pl.WorkloadID] = pl.AssignedHost
			}
		}
		return OptimizeScheduleResult{
			Algorithm:   "galeshapley",
			Assignments: assign,
			Verified:    rep.PairwiseStableVerified,
			Diagnostic:  rep.Diagnostic,
		}, nil

	case "mincostflow":
		// Source = 0, Workers = 1..W, Targets = W+1..W+T, Sink = W+T+1
		wN, tN := len(workers), len(targets)
		sink := 1 + wN + tN
		var arcs []mincostflow.Arc
		for i := 0; i < wN; i++ {
			arcs = append(arcs, mincostflow.Arc{From: 0, To: 1 + i, Capacity: 1, Cost: 0})
			for j := 0; j < tN; j++ {
				cost := int64(10 + ((i*7 + j*3) % 15))
				if i < len(req.CostMatrix) && j < len(req.CostMatrix[i]) {
					cost = int64(req.CostMatrix[i][j])
				}
				arcs = append(arcs, mincostflow.Arc{From: 1 + i, To: 1 + wN + j, Capacity: 1, Cost: cost})
			}
		}
		for j := 0; j < tN; j++ {
			arcs = append(arcs, mincostflow.Arc{From: 1 + wN + j, To: sink, Capacity: 1, Cost: 0})
		}
		flowRes, err := mincostflow.SolveMinCostMaxFlow(mincostflow.FlowRequest{
			NumNodes: sink + 1, Source: 0, Sink: sink, TargetFlow: int64(wN), Arcs: arcs,
		})
		if err != nil {
			return OptimizeScheduleResult{}, err
		}
		assign := make(map[string]string)
		for _, fa := range flowRes.ArcFlows {
			if fa.Flow > 0 && fa.From >= 1 && fa.From <= wN && fa.To >= 1+wN && fa.To < sink {
				assign[workers[fa.From-1]] = targets[fa.To-(1+wN)]
			}
		}
		return OptimizeScheduleResult{
			Algorithm:   "mincostflow",
			Assignments: assign,
			OptimalCost: float64(flowRes.MinCost),
			Verified:    flowRes.FlowConservationVerified && flowRes.ComplementarySlacknessVerified,
			Diagnostic:  fmt.Sprintf("MinCostMaxFlow assigned %d/%d shifts (min_cost=%d)", flowRes.MaxFlow, wN, flowRes.MinCost),
		}, nil

	default: // hungarian
		n := len(workers)
		sqTargets := targets[:n]
		costs := make([][]float64, n)
		for i := 0; i < n; i++ {
			costs[i] = make([]float64, n)
			for j := 0; j < n; j++ {
				if i < len(req.CostMatrix) && j < len(req.CostMatrix[i]) {
					costs[i][j] = req.CostMatrix[i][j]
				} else {
					costs[i][j] = float64(10 + ((i*5 + j*11) % 20))
				}
			}
		}
		rep, err := hungarian.SolveHungarianAssignment(hungarian.HungarianSpec{
			ClusterName:   "booking-shift-assignment",
			WorkerNames:   workers,
			SocketNames:   sqTargets,
			CostMatrix:    costs,
			SLACostBudget: 1e6,
		})
		if err != nil {
			return OptimizeScheduleResult{}, err
		}
		assign := make(map[string]string, len(rep.MatchedPairs))
		for _, mp := range rep.MatchedPairs {
			assign[mp.WorkerName] = mp.AssignedSocket
		}
		return OptimizeScheduleResult{
			Algorithm:   "hungarian",
			Assignments: assign,
			OptimalCost: rep.OptimalPrimalCost,
			Verified:    rep.BijectionVerified && rep.StrongDualityZeroGapVerified,
			Diagnostic:  rep.Diagnostic,
		}, nil
	}
}

// ---------------------------------------------------------------------------
// Model Context Protocol (MCP) AI Scheduling & Check-In Tools
// ---------------------------------------------------------------------------

func (p *Pack) buildBookingMCPServer() (*mcp.Server, *mcp.HTTPHandler) {
	srv := mcp.NewServer(mcp.ServerConfig{Name: "rawgo-booking-mcp", Version: "1.0.0"})
	RegisterBookingMCPTools(srv, p)
	p.registerAdminPanelMCPTools(srv)
	return srv, mcp.NewHTTPHandler(srv, mcp.HTTPConfig{DisableDNSRebindingProtection: true})
}

func (p *Pack) registerAdminPanelMCPTools(srv *mcp.Server) {
	if srv == nil {
		return
	}
	_ = srv.RegisterTool(mcp.Tool{
		Name:        "booking.availability.search",
		Description: "Search available multi-provider & multi-resource appointment slots in an authoritative IANA timezone.",
		InputSchema: &mcp.Schema{
			Type: "object",
			Properties: map[string]*mcp.Schema{
				"service_id": {Type: "string"},
				"timezone":   {Type: "string"},
			},
			Required: []string{"service_id"},
		},
	}, func(_ context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		svcID, _ := args["service_id"].(string)
		tz, _ := args["timezone"].(string)
		if tz == "" {
			tz = "UTC"
		}
		if p.AdminPanel != nil {
			slots, err := p.AdminPanel.SearchBookingAvailableSlots(rawadmin.BookingAvailabilityQuery{
				ServiceID: svcID, VisitorTimeZone: tz,
			})
			if err != nil {
				return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{mcp.TextContent{Text: err.Error()}}}, nil
			}
			raw, _ := json.Marshal(map[string]any{"slots": slots})
			return mcp.NewTextResult(string(raw)), nil
		}
		return mcp.NewTextResult(`{"slots":[]}`), nil
	})

	_ = srv.RegisterTool(mcp.Tool{
		Name:        "booking.hold.create",
		Description: "Create an atomic bounded-TTL slot hold with an Idempotency-Key.",
		InputSchema: &mcp.Schema{
			Type: "object",
			Properties: map[string]*mcp.Schema{
				"service_id":      {Type: "string"},
				"start_utc":       {Type: "string"},
				"customer_email":  {Type: "string"},
				"idempotency_key": {Type: "string"},
			},
			Required: []string{"service_id", "start_utc"},
		},
	}, func(ctx context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		if p.AdminPanel == nil {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{mcp.TextContent{Text: "admin panel not attached"}}}, nil
		}
		svcID, _ := args["service_id"].(string)
		sStr, _ := args["start_utc"].(string)
		email, _ := args["customer_email"].(string)
		idem, _ := args["idempotency_key"].(string)
		sUTC, err := time.Parse(time.RFC3339, sStr)
		if err != nil {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{mcp.TextContent{Text: err.Error()}}}, nil
		}
		h, err := p.AdminPanel.CreateBookingSlotHold(ctx, "", idem, svcID, "1_on_1", "", email, sUTC, nil, 10*time.Minute)
		if err != nil {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{mcp.TextContent{Text: err.Error()}}}, nil
		}
		raw, _ := json.Marshal(h)
		return mcp.NewTextResult(string(raw)), nil
	})

	_ = srv.RegisterTool(mcp.Tool{
		Name:        "booking.appointment.confirm",
		Description: "Confirm an appointment from a valid bounded-TTL hold.",
		InputSchema: &mcp.Schema{
			Type: "object",
			Properties: map[string]*mcp.Schema{
				"hold_id":           {Type: "string"},
				"customer_name":     {Type: "string"},
				"customer_email":    {Type: "string"},
				"customer_timezone": {Type: "string"},
			},
			Required: []string{"hold_id", "customer_name", "customer_email"},
		},
	}, func(ctx context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		if p.AdminPanel == nil {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{mcp.TextContent{Text: "admin panel not attached"}}}, nil
		}
		holdID, _ := args["hold_id"].(string)
		name, _ := args["customer_name"].(string)
		email, _ := args["customer_email"].(string)
		tz, _ := args["customer_timezone"].(string)
		if tz == "" {
			tz = "UTC"
		}
		appt, err := p.AdminPanel.ConfirmBookingAppointment(ctx, rawadmin.ConfirmAppointmentInput{
			HoldID: holdID, CustomerName: name, CustomerEmail: email, CustomerTimeZone: tz,
		})
		if err != nil {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{mcp.TextContent{Text: err.Error()}}}, nil
		}
		raw, _ := json.Marshal(appt)
		return mcp.NewTextResult(string(raw)), nil
	})

	_ = srv.RegisterTool(mcp.Tool{
		Name:        "booking.events.list",
		Description: "List published Event Series & RFC 5545 recurrence schedules.",
		InputSchema: &mcp.Schema{Type: "object"},
	}, func(_ context.Context, _ *mcp.CallContext, _ map[string]any) (*mcp.CallToolResult, error) {
		if p.AdminPanel != nil {
			raw, _ := json.Marshal(map[string]any{"events": p.AdminPanel.ListBookingEvents("")})
			return mcp.NewTextResult(string(raw)), nil
		}
		return mcp.NewTextResult(`{"events":[]}`), nil
	})

	_ = srv.RegisterTool(mcp.Tool{
		Name:        "booking.tickets.checkin",
		Description: "Verify and check in a signed QR ticket token or verification code with anti-passback.",
		InputSchema: &mcp.Schema{
			Type: "object",
			Properties: map[string]*mcp.Schema{
				"token": {Type: "string"},
			},
			Required: []string{"token"},
		},
	}, func(ctx context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		tok, _ := args["token"].(string)
		if p.AdminPanel == nil {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{mcp.TextContent{Text: "admin panel not attached"}}}, nil
		}
		sys := &rawadmin.Principal{ID: "mcp-checkin", IsSuperAdmin: true}
		tkt, err := p.AdminPanel.CheckInBookingTicket(ctx, sys, tok)
		if err != nil {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{mcp.TextContent{Text: err.Error()}}}, nil
		}
		raw, _ := json.Marshal(tkt)
		return mcp.NewTextResult(string(raw)), nil
	})
}

func firstStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
