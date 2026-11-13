// Package commerce provides an opt-in FinTech Payments, ISO 32000-1 PDF 1.7 Invoicing,
// BCP 47 / CLDR Internationalization (i18n), and Progressive Feature Flag domain composition pack
// for RawGo's lean Core MVC Kernel (github.com/ericsonweah/rawgo/mvc/core).
package commerce

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/primitives/feature"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/i18n"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/pdf"
	"github.com/ericsonweah/rawgo/primitives/security"
)

// DefaultMerchantID is the default sandbox merchant registered on Pack.Payments.
const DefaultMerchantID = "merch_core_default"

// Options configures the Commerce, Billing, i18n & Feature Flag Extension pack.
type Options struct {
	DefaultLocale     string
	PaymentJournal    string
	PersistentFlags   bool
	FeatureFlagsDir   string
	PDFOptions        *pdf.Options
	AllowedReturnHost []string
}

// InvoiceLine describes a line item on a generated PDF 1.7 invoice.
type InvoiceLine struct {
	Description string
	Quantity    int
	UnitMinor   int64
}

// Pack attaches rawgo-payment, rawgo-pdf, rawgo-i18n, and rawgo-feature onto a core.App instance.
type Pack struct {
	opts       Options
	app        *core.App
	Payments   *payment.Engine
	PDFOptions pdf.Options
	I18n       *i18n.Catalog
	Features   *feature.Engine
}

// New creates an opt-in Commerce Extension pack for core.App.
func New(opts ...Options) *Pack {
	var cfg Options
	if len(opts) > 0 {
		cfg = opts[0]
	}
	return &Pack{opts: cfg}
}

func (p *Pack) Name() string { return "commerce" }

func (p *Pack) Primitives() []core.PrimitiveRef {
	return []core.PrimitiveRef{
		{Name: "payment", ModulePath: "github.com/ericsonweah/rawgo/primitives/payment", Version: "v0.1.0"},
		{Name: "pdf", ModulePath: "github.com/ericsonweah/rawgo/primitives/pdf", Version: "v0.1.0"},
		{Name: "i18n", ModulePath: "github.com/ericsonweah/rawgo/primitives/i18n", Version: "v0.1.0"},
		{Name: "feature", ModulePath: "github.com/ericsonweah/rawgo/primitives/feature", Version: "v0.1.0"},
	}
}

func (p *Pack) Attach(app *core.App) error {
	p.app = app

	journalPath := strings.TrimSpace(p.opts.PaymentJournal)
	if journalPath == "" {
		journalPath = filepath.Join(app.DataDir, "commerce", "payments.jsonl")
	}
	if err := os.MkdirAll(filepath.Dir(journalPath), 0o755); err != nil {
		return err
	}
	store, err := payment.NewFileJournalStore(journalPath)
	if err != nil {
		return err
	}

	secret := app.Config.String("APP_SECRET", "rawgo-core-commerce-default-secret")
	whKey, err := security.DeriveKey([]byte(secret), "rawgo-core-commerce-webhook", 32)
	if err != nil {
		whKey = []byte("rawgo-core-commerce-fallback-key")
	}
	hosts := p.opts.AllowedReturnHost
	if len(hosts) == 0 {
		hosts = []string{"localhost", "127.0.0.1", "shop.rawgo.local"}
	}
	payEng, err := payment.NewEngine(payment.EngineConfig{
		Store: store,
		Providers: []payment.Provider{
			payment.NewDeterministicProvider("deterministic"),
			payment.NewStripeProvider(payment.StripeProviderOptions{}),
			payment.NewPayPalProvider(payment.PayPalProviderOptions{}),
		},
		Merchants: []payment.MerchantAccount{{
			MerchantID:     DefaultMerchantID,
			TenantID:       "default",
			ProviderName:   "deterministic",
			Environment:    payment.EnvSandbox,
			SecretKey:      "sk_test_core_commerce_deterministic",
			FeeRateBPS:     290,
			FixedFeeMinor:  30,
			WebhookSecrets: [][]byte{whKey},
		}},
		AllowedReturnHosts: hosts,
		Observer: func(_ payment.PaymentEvent) {
			if app.Metrics != nil {
				app.Metrics.Counter("rawgo_core_commerce_payment_events_total").Inc()
			}
		},
	})
	if err != nil {
		return err
	}
	p.Payments = payEng

	appName := app.Config.String("APP_NAME", "RawGo Core")
	if p.opts.PDFOptions != nil {
		p.PDFOptions = *p.opts.PDFOptions
	} else {
		p.PDFOptions = pdf.Options{
			Title:           appName + " Invoice",
			Author:          appName,
			HeaderText:      appName,
			PageSize:        pdf.PageA4,
			Margin:          48.0,
			CompressStreams: true,
		}
	}

	defLoc := strings.TrimSpace(p.opts.DefaultLocale)
	if defLoc == "" {
		defLoc = "en-US"
	}
	p.I18n = i18n.NewCatalog(defLoc)

	if p.opts.PersistentFlags {
		flagDir := strings.TrimSpace(p.opts.FeatureFlagsDir)
		if flagDir == "" {
			flagDir = filepath.Join(app.DataDir, "commerce", "features")
		}
		fe, fErr := feature.Open(flagDir)
		if fErr != nil {
			return fErr
		}
		p.Features = fe
	} else {
		p.Features = feature.NewMemory()
	}

	app.RegisterOperation("commerce.feature.evaluate", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		key, _ := input["flag_key"].(string)
		subj, _ := input["subject_key"].(string)
		return p.Features.Evaluate(key, feature.EvalContext{SubjectKey: subj}), nil
	})

	app.RegisterOperation("commerce.payment.create", func(opCtx context.Context, _ *core.App, input map[string]any) (any, error) {
		merchantID, _ := input["merchant_id"].(string)
		if strings.TrimSpace(merchantID) == "" {
			merchantID = DefaultMerchantID
		}
		tenantID, _ := input["tenant_id"].(string)
		if strings.TrimSpace(tenantID) == "" {
			tenantID = "default"
		}
		currencyStr, _ := input["currency"].(string)
		if strings.TrimSpace(currencyStr) == "" {
			currencyStr = "USD"
		}
		var amountMinor int64
		switch v := input["amount"].(type) {
		case int64:
			amountMinor = v
		case int:
			amountMinor = int64(v)
		case float64:
			amountMinor = int64(v)
		}
		methodRef, _ := input["payment_method_ref"].(string)
		if strings.TrimSpace(methodRef) == "" {
			methodRef = "pm_tok_core_default"
		}
		idemKey, _ := input["idempotency_key"].(string)
		desc, _ := input["description"].(string)
		return p.Payments.CreatePayment(opCtx, payment.CreatePaymentInput{
			MerchantID:         merchantID,
			TenantID:           tenantID,
			PaymentMethodRef:   methodRef,
			PaymentMethodType:  payment.MethodCard,
			Amount:             payment.Money{Amount: amountMinor, Currency: payment.Currency(currencyStr)},
			ConfirmImmediately: true,
			Description:        desc,
			IdempotencyKey:     idemKey,
		})
	})

	app.RegisterOperation("commerce.i18n.translate", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		loc, _ := input["locale"].(string)
		if loc == "" {
			loc = p.I18n.DefaultLocale()
		}
		key, _ := input["key"].(string)
		args, _ := input["args"].(map[string]any)
		msg, tErr := p.I18n.Format(loc, key, args)
		if tErr != nil {
			return nil, tErr
		}
		return map[string]any{"locale": loc, "key": key, "text": msg}, nil
	})

	app.Router.Handle(http.MethodGet, "/_packs/commerce/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"pack":             "commerce",
			"default_merchant": DefaultMerchantID,
			"default_locale":   p.I18n.DefaultLocale(),
			"feature_flags":    len(p.Features.ListKeys()),
		})
	}))

	app.Router.Handle(http.MethodGet, "/_packs/commerce/i18n/bundle", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loc := strings.TrimSpace(r.URL.Query().Get("locale"))
		if loc == "" {
			loc = p.I18n.DefaultLocale()
		}
		raw, bErr := p.I18n.MarshalBrowserBundleJSON(loc)
		if bErr != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": bErr.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	}))

	return nil
}

// RenderInvoicePDF generates a localized ISO 32000-1 PDF 1.7 invoice document.
func (p *Pack) RenderInvoicePDF(invoiceNumber, locale, currency string, lines []InvoiceLine) (pdf.Result, error) {
	if locale == "" {
		locale = p.I18n.DefaultLocale()
	}
	if currency == "" {
		currency = "USD"
	}
	opts := p.PDFOptions
	opts.Title = "Invoice " + invoiceNumber
	doc := pdf.NewDocument(opts)
	doc.AddHeading("Invoice "+invoiceNumber, 1)

	rows := make([][]string, 0, len(lines)+1)
	var totalMinor int64
	for _, ln := range lines {
		lineTotal := int64(ln.Quantity) * ln.UnitMinor
		totalMinor += lineTotal
		rows = append(rows, []string{
			ln.Description,
			fmt.Sprintf("%d", ln.Quantity),
			i18n.FormatCurrency(locale, float64(lineTotal)/100.0, currency),
		})
	}
	rows = append(rows, []string{
		"TOTAL",
		"",
		i18n.FormatCurrency(locale, float64(totalMinor)/100.0, currency),
	})
	doc.AddTable([]string{"Item", "Qty", "Amount"}, rows)
	return doc.Render()
}

func (p *Pack) Start(_ context.Context) error { return nil }

func (p *Pack) Shutdown(_ context.Context) error {
	if p.Features != nil {
		return p.Features.Close()
	}
	return nil
}
