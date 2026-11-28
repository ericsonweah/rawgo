// Package commerce provides an opt-in FinTech Payments, ISO 32000-1 PDF 1.7 Invoicing,
// BCP 47 / CLDR Internationalization (i18n), and Progressive Feature Flag domain composition pack
// for RawGo's lean Core MVC Kernel (github.com/ericsonweah/rawgo/mvc/core).
package commerce

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/primitives/feature"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/i18n"
	"github.com/ericsonweah/rawgo/primitives/ledger"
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

// Pack attaches rawgo-payment, rawgo-ledger, rawgo-sde/mehrotra/evt/copula quant bridges,
// rawgo-pdf, rawgo-i18n, and rawgo-feature onto a core.App instance.
type Pack struct {
	opts       Options
	app        *core.App
	Payments   *payment.Engine
	Ledger     *ledger.Engine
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
		{Name: "payment", ModulePath: "github.com/ericsonweah/rawgo/primitives/payment", Version: "v0.1.1"},
		{Name: "ledger", ModulePath: "github.com/ericsonweah/rawgo/primitives/ledger", Version: "v0.14.0"},
		{Name: "sde", ModulePath: "github.com/ericsonweah/rawgo/primitives/sde", Version: "v0.4.1"},
		{Name: "mehrotra", ModulePath: "github.com/ericsonweah/rawgo/primitives/mehrotra", Version: "v0.4.0"},
		{Name: "fem", ModulePath: "github.com/ericsonweah/rawgo/primitives/fem", Version: "v0.3.0"},
		{Name: "zkp", ModulePath: "github.com/ericsonweah/rawgo/primitives/zkp", Version: "v0.2.1"},
		{Name: "evt", ModulePath: "github.com/ericsonweah/rawgo/primitives/evt", Version: "v0.2.0"},
		{Name: "copula", ModulePath: "github.com/ericsonweah/rawgo/primitives/copula", Version: "v0.2.0"},
		{Name: "ot", ModulePath: "github.com/ericsonweah/rawgo/primitives/ot", Version: "v0.2.0"},
		{Name: "sinkhorn", ModulePath: "github.com/ericsonweah/rawgo/primitives/sinkhorn", Version: "v0.3.1"},
		{Name: "tda", ModulePath: "github.com/ericsonweah/rawgo/primitives/tda", Version: "v0.3.1"},
		{Name: "pdf", ModulePath: "github.com/ericsonweah/rawgo/primitives/pdf", Version: "v0.1.0"},
		{Name: "i18n", ModulePath: "github.com/ericsonweah/rawgo/primitives/i18n", Version: "v0.1.0"},
		{Name: "feature", ModulePath: "github.com/ericsonweah/rawgo/primitives/feature", Version: "v0.1.1"},
		{Name: "dkg", ModulePath: "github.com/ericsonweah/rawgo/primitives/dkg", Version: "v0.2.0"},
		{Name: "mpc", ModulePath: "github.com/ericsonweah/rawgo/primitives/mpc", Version: "v0.2.1"},
		{Name: "fhe", ModulePath: "github.com/ericsonweah/rawgo/primitives/fhe", Version: "v0.2.1"},
		{Name: "ipa", ModulePath: "github.com/ericsonweah/rawgo/primitives/ipa", Version: "v0.2.0"},
		{Name: "orderbook", ModulePath: "github.com/ericsonweah/rawgo/primitives/orderbook", Version: "v0.2.0"},
		{Name: "auction", ModulePath: "github.com/ericsonweah/rawgo/primitives/auction", Version: "v0.2.1"},
		{Name: "privacy", ModulePath: "github.com/ericsonweah/rawgo/primitives/privacy", Version: "v0.2.1"},
		{Name: "mincostflow", ModulePath: "github.com/ericsonweah/rawgo/primitives/mincostflow", Version: "v0.2.0"},
		{Name: "benders", ModulePath: "github.com/ericsonweah/rawgo/primitives/benders", Version: "v0.2.0"},
		{Name: "networksimplex", ModulePath: "github.com/ericsonweah/rawgo/primitives/networksimplex", Version: "v0.2.0"},
		{Name: "admmconvex", ModulePath: "github.com/ericsonweah/rawgo/primitives/admmconvex", Version: "v0.1.0"},
		{Name: "ahujaorlinflow", ModulePath: "github.com/ericsonweah/rawgo/primitives/ahujaorlinflow", Version: "v0.1.0"},
		{Name: "ahujaorlinradix", ModulePath: "github.com/ericsonweah/rawgo/primitives/ahujaorlinradix", Version: "v0.1.0"},
		{Name: "aumanncep", ModulePath: "github.com/ericsonweah/rawgo/primitives/aumanncep", Version: "v0.1.0"},
		{Name: "barahonatardos", ModulePath: "github.com/ericsonweah/rawgo/primitives/barahonatardos", Version: "v0.1.0"},
		{Name: "bendersdecomp", ModulePath: "github.com/ericsonweah/rawgo/primitives/bendersdecomp", Version: "v0.1.0"},
		{Name: "birkhoffvon", ModulePath: "github.com/ericsonweah/rawgo/primitives/birkhoffvon", Version: "v0.1.0"},
		{Name: "blackwell", ModulePath: "github.com/ericsonweah/rawgo/primitives/blackwell", Version: "v0.1.0"},
		{Name: "branchbound", ModulePath: "github.com/ericsonweah/rawgo/primitives/branchbound", Version: "v0.1.0"},
		{Name: "cheriyanflow", ModulePath: "github.com/ericsonweah/rawgo/primitives/cheriyanflow", Version: "v0.1.0"},
		{Name: "cherkasskyblocking", ModulePath: "github.com/ericsonweah/rawgo/primitives/cherkasskyblocking", Version: "v0.1.0"},
		{Name: "cherkasskygoldberg", ModulePath: "github.com/ericsonweah/rawgo/primitives/cherkasskygoldberg", Version: "v0.1.0"},
		{Name: "corecoalition", ModulePath: "github.com/ericsonweah/rawgo/primitives/corecoalition", Version: "v0.1.0"},
		{Name: "cvares", ModulePath: "github.com/ericsonweah/rawgo/primitives/cvares", Version: "v0.1.0"},
		{Name: "dantzigwolfe", ModulePath: "github.com/ericsonweah/rawgo/primitives/dantzigwolfe", Version: "v0.1.0"},
		{Name: "driftpenalty", ModulePath: "github.com/ericsonweah/rawgo/primitives/driftpenalty", Version: "v0.1.0"},
		{Name: "dualaveraging", ModulePath: "github.com/ericsonweah/rawgo/primitives/dualaveraging", Version: "v0.1.0"},
		{Name: "edmondsblossom", ModulePath: "github.com/ericsonweah/rawgo/primitives/edmondsblossom", Version: "v0.1.0"},
		{Name: "edmondskarp", ModulePath: "github.com/ericsonweah/rawgo/primitives/edmondskarp", Version: "v0.1.0"},
		{Name: "ellipsoid", ModulePath: "github.com/ericsonweah/rawgo/primitives/ellipsoid", Version: "v0.1.0"},
		{Name: "farkasdual", ModulePath: "github.com/ericsonweah/rawgo/primitives/farkasdual", Version: "v0.1.0"},
		{Name: "fordfulkerson", ModulePath: "github.com/ericsonweah/rawgo/primitives/fordfulkerson", Version: "v0.1.0"},
		{Name: "frankwolfelp", ModulePath: "github.com/ericsonweah/rawgo/primitives/frankwolfelp", Version: "v0.1.0"},
		{Name: "gabowscaling", ModulePath: "github.com/ericsonweah/rawgo/primitives/gabowscaling", Version: "v0.1.0"},
		{Name: "galeshapley", ModulePath: "github.com/ericsonweah/rawgo/primitives/galeshapley", Version: "v0.1.0"},
		{Name: "goldbergblocking", ModulePath: "github.com/ericsonweah/rawgo/primitives/goldbergblocking", Version: "v0.1.0"},
		{Name: "goldbergrao", ModulePath: "github.com/ericsonweah/rawgo/primitives/goldbergrao", Version: "v0.1.0"},
		{Name: "goldbergtarjan", ModulePath: "github.com/ericsonweah/rawgo/primitives/goldbergtarjan", Version: "v0.1.0"},
		{Name: "goldbergtarjanradix", ModulePath: "github.com/ericsonweah/rawgo/primitives/goldbergtarjanradix", Version: "v0.1.0"},
		{Name: "goldensection", ModulePath: "github.com/ericsonweah/rawgo/primitives/goldensection", Version: "v0.1.0"},
		{Name: "gomorycut", ModulePath: "github.com/ericsonweah/rawgo/primitives/gomorycut", Version: "v0.1.0"},
		{Name: "hungarian", ModulePath: "github.com/ericsonweah/rawgo/primitives/hungarian", Version: "v0.1.0"},
		{Name: "karmarkar", ModulePath: "github.com/ericsonweah/rawgo/primitives/karmarkar", Version: "v0.1.0"},
		{Name: "karzanovflow", ModulePath: "github.com/ericsonweah/rawgo/primitives/karzanovflow", Version: "v0.1.0"},
		{Name: "kellycriterion", ModulePath: "github.com/ericsonweah/rawgo/primitives/kellycriterion", Version: "v0.1.0"},
		{Name: "kingrao", ModulePath: "github.com/ericsonweah/rawgo/primitives/kingrao", Version: "v0.1.0"},
		{Name: "kleincyclecanceling", ModulePath: "github.com/ericsonweah/rawgo/primitives/kleincyclecanceling", Version: "v0.1.0"},
		{Name: "kuhnmunkres", ModulePath: "github.com/ericsonweah/rawgo/primitives/kuhnmunkres", Version: "v0.1.0"},
		{Name: "lagrangiandual", ModulePath: "github.com/ericsonweah/rawgo/primitives/lagrangiandual", Version: "v0.1.0"},
		{Name: "mirrorprox", ModulePath: "github.com/ericsonweah/rawgo/primitives/mirrorprox", Version: "v0.1.0"},
		{Name: "mkmflow", ModulePath: "github.com/ericsonweah/rawgo/primitives/mkmflow", Version: "v0.1.0"},
		{Name: "neldermead", ModulePath: "github.com/ericsonweah/rawgo/primitives/neldermead", Version: "v0.1.0"},
		{Name: "orlinlinmincost", ModulePath: "github.com/ericsonweah/rawgo/primitives/orlinlinmincost", Version: "v0.1.0"},
		{Name: "orlinmaxflow", ModulePath: "github.com/ericsonweah/rawgo/primitives/orlinmaxflow", Version: "v0.1.0"},
		{Name: "orlinscaling", ModulePath: "github.com/ericsonweah/rawgo/primitives/orlinscaling", Version: "v0.1.0"},
		{Name: "outofkilter", ModulePath: "github.com/ericsonweah/rawgo/primitives/outofkilter", Version: "v0.1.0"},
		{Name: "padbergrao", ModulePath: "github.com/ericsonweah/rawgo/primitives/padbergrao", Version: "v0.1.0"},
		{Name: "preflowpush", ModulePath: "github.com/ericsonweah/rawgo/primitives/preflowpush", Version: "v0.1.0"},
		{Name: "proximalgrad", ModulePath: "github.com/ericsonweah/rawgo/primitives/proximalgrad", Version: "v0.1.0"},
		{Name: "shubertpiyavskii", ModulePath: "github.com/ericsonweah/rawgo/primitives/shubertpiyavskii", Version: "v0.1.0"},
		{Name: "simplex", ModulePath: "github.com/ericsonweah/rawgo/primitives/simplex", Version: "v0.1.0"},
		{Name: "sinkhornbary", ModulePath: "github.com/ericsonweah/rawgo/primitives/sinkhornbary", Version: "v0.1.0"},
		{Name: "sleatortarjanflow", ModulePath: "github.com/ericsonweah/rawgo/primitives/sleatortarjanflow", Version: "v0.1.0"},
		{Name: "subgradient", ModulePath: "github.com/ericsonweah/rawgo/primitives/subgradient", Version: "v0.1.0"},
		{Name: "submodular", ModulePath: "github.com/ericsonweah/rawgo/primitives/submodular", Version: "v0.1.0"},
		{Name: "tardosmincost", ModulePath: "github.com/ericsonweah/rawgo/primitives/tardosmincost", Version: "v0.1.0"},
		{Name: "vcgmech", ModulePath: "github.com/ericsonweah/rawgo/primitives/vcgmech", Version: "v0.1.0"},
		{Name: "wassersteindro", ModulePath: "github.com/ericsonweah/rawgo/primitives/wassersteindro", Version: "v0.1.0"},
		{Name: "weintraubcyclecanceling", ModulePath: "github.com/ericsonweah/rawgo/primitives/weintraubcyclecanceling", Version: "v0.1.0"},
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
	p.Ledger = ledger.NewEngine()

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
		if decStr, ok := input["amount_decimal"].(string); ok && strings.TrimSpace(decStr) != "" {
			parsed, pErr := payment.ParseDecimalMoney(decStr, payment.Currency(currencyStr))
			if pErr != nil {
				return nil, pErr
			}
			amountMinor = parsed.Amount
		} else {
			switch v := input["amount"].(type) {
			case int64:
				amountMinor = v
			case int:
				amountMinor = int64(v)
			case float64:
				if v != float64(int64(v)) {
					return nil, fmt.Errorf("commerce: fractional float64 amount %v rejected; supply integer minor units or amount_decimal", v)
				}
				amountMinor = int64(v)
			case string:
				parsed, pErr := payment.ParseDecimalMoney(v, payment.Currency(currencyStr))
				if pErr != nil {
					return nil, pErr
				}
				amountMinor = parsed.Amount
			}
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

	app.Router.Handle(http.MethodPost, "/_packs/commerce/quant/margin-hold", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req QuantMarginHoldRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		res, qErr := EvaluateQuantPortfolioMarginAndPostHold(p.Ledger, req)
		if qErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": qErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	}))

	app.Router.Handle(http.MethodPost, "/_packs/commerce/quant/almgren-chriss", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req AlmgrenChrissLedgerScheduleRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		res, qErr := ExecuteAlmgrenChrissLedgerSchedule(p.Ledger, req)
		if qErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": qErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	}))

	app.Router.Handle(http.MethodPost, "/_packs/commerce/quant/regime-barycenter-hold", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req RegimeBarycenterMarginRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		res, qErr := EvaluateRegimeWassersteinBarycenterMarginHold(p.Ledger, req)
		if qErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": qErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	}))

	app.Router.Handle(http.MethodPost, "/_packs/commerce/quant/topological-regime-hold", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req TopologicalRegimeMarginRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		res, qErr := EvaluateTopologicalCrashRegimeMarginHold(p.Ledger, req)
		if qErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": qErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	}))

	app.Router.Handle(http.MethodPost, "/_packs/commerce/quant/hodge-sos-margin-hold", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req HodgeSOSMarginRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		res, qErr := EvaluateHodgeArbitrageAndSOSMarginHold(p.Ledger, req)
		if qErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": qErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	}))

	app.Router.Handle(http.MethodPost, "/_packs/commerce/quant/sheaf-lasserre-jko-hold", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req SheafLasserreJKOMarginRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		res, qErr := EvaluateSheafLasserreJKOMarginHold(p.Ledger, req)
		if qErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": qErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	}))

	frtbSolvencyHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req FRTBSolvency3DRDERequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		res, qErr := EvaluateFRTBSolvencyAnd3DRDEMargin(p.Ledger, req)
		if qErr != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": qErr.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})
	app.Router.Handle(http.MethodPost, "/_packs/commerce/quant/frtb-solvency-3d-rde", frtbSolvencyHandler)
	app.Router.Handle(http.MethodPost, "/api/quant/frtb-solvency-3d-rde", frtbSolvencyHandler)

	app.RegisterOperation("commerce.quant.pillar1_frost_fhe", func(opCtx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return EvaluateFRTBPillar1FROSTSPDZAndBFVRisk(opCtx)
	})
	pillar1FROSTFHEHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, w6Err := EvaluateFRTBPillar1FROSTSPDZAndBFVRisk(r.Context())
		if w6Err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": w6Err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})
	app.Router.Handle(http.MethodPost, "/_packs/commerce/quant/pillar1-frost-fhe", pillar1FROSTFHEHandler)
	app.Router.Handle(http.MethodPost, "/api/quant/pillar1-frost-fhe", pillar1FROSTFHEHandler)

	app.RegisterOperation("commerce.wave7.orderbook_fba_irrbb_lcr", func(opCtx context.Context, _ *core.App, _ map[string]any) (any, error) {
		return EvaluateOrderBookFBAIRRBBAndLCRSuite(opCtx)
	})
	orderBookFBAIRRBBHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, w7Err := EvaluateOrderBookFBAIRRBBAndLCRSuite(r.Context())
		if w7Err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": w7Err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})
	app.Router.Handle(http.MethodPost, "/_packs/commerce/quant/orderbook-fba-irrbb-lcr", orderBookFBAIRRBBHandler)
	app.Router.Handle(http.MethodPost, "/api/quant/orderbook-fba-irrbb-lcr", orderBookFBAIRRBBHandler)

	app.RegisterOperation("commerce.wave8.sacva_sma_mincostflow_camt053", func(opCtx context.Context, _ *core.App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var req SACVASMAMinCostFlowCamt053Request
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
		}
		return EvaluateSACVASMAMinCostFlowAndCamt053Suite(opCtx, req)
	})
	wave8Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req SACVASMAMinCostFlowCamt053Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		res, w8Err := EvaluateSACVASMAMinCostFlowAndCamt053Suite(r.Context(), req)
		if w8Err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": w8Err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})
	app.Router.Handle(http.MethodPost, "/_packs/commerce/quant/sacva-sma-mincostflow-camt053", wave8Handler)
	app.Router.Handle(http.MethodPost, "/api/quant/sacva-sma-mincostflow-camt053", wave8Handler)

	app.RegisterOperation("commerce.wave9.irb_lev_lex_dvp_benders", func(opCtx context.Context, _ *core.App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var req IRBLEVLEXDvPBendersRequest
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
		}
		return EvaluateIRBLEVLEXDvPAndBendersSuite(opCtx, req)
	})
	wave9Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req IRBLEVLEXDvPBendersRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		res, w9Err := EvaluateIRBLEVLEXDvPAndBendersSuite(r.Context(), req)
		if w9Err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": w9Err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})
	app.Router.Handle(http.MethodPost, "/_packs/commerce/quant/irb-lev-lex-dvp-benders", wave9Handler)
	app.Router.Handle(http.MethodPost, "/api/quant/irb-lev-lex-dvp-benders", wave9Handler)

	app.RegisterOperation("commerce.wave10.securitization_floor_simplex_custody", func(opCtx context.Context, _ *core.App, input map[string]any) (any, error) {
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		var req SecuritizationFloorSimplexCustodyRequest
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
		}
		return EvaluateSecuritizationFloorSimplexAndCustodySuite(opCtx, req)
	})
	wave10Handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req SecuritizationFloorSimplexCustodyRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		res, w10Err := EvaluateSecuritizationFloorSimplexAndCustodySuite(r.Context(), req)
		if w10Err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": w10Err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	})
	app.Router.Handle(http.MethodPost, "/_packs/commerce/quant/securitization-floor-simplex-custody", wave10Handler)
	app.Router.Handle(http.MethodPost, "/api/quant/securitization-floor-simplex-custody", wave10Handler)

	return nil
}

// FormatExactMoney formats an integer minor-unit payment.Money value for display and WinAnsi PDF
// invoices without using floating-point arithmetic, respecting ISO 4217 0-, 2-, and 3-decimal currencies.
func FormatExactMoney(locale string, m payment.Money) string {
	code := payment.Currency(strings.ToUpper(strings.TrimSpace(string(m.Currency))))
	if code == "" {
		code = payment.USD
	}
	m.Currency = code
	dec := m.FormatDecimal()
	neg := strings.HasPrefix(dec, "-")
	if neg {
		dec = dec[1:]
	}

	whole, frac, hasDot := strings.Cut(dec, ".")
	groupSep := ","
	decSep := "."
	lang := strings.ToLower(strings.TrimSpace(locale))
	if idx := strings.IndexAny(lang, "-_"); idx > 0 {
		lang = lang[:idx]
	}
	switch lang {
	case "de", "es", "it", "pt", "nl":
		groupSep = "."
		decSep = ","
	case "fr":
		groupSep = " "
		decSep = ","
	}

	if len(whole) > 3 {
		var b strings.Builder
		rem := len(whole) % 3
		if rem > 0 {
			b.WriteString(whole[:rem])
		}
		for i := rem; i < len(whole); i += 3 {
			if b.Len() > 0 {
				b.WriteString(groupSep)
			}
			b.WriteString(whole[i : i+3])
		}
		whole = b.String()
	}

	numStr := whole
	if hasDot {
		numStr = whole + decSep + frac
	}

	prefix := string(code) + " "
	switch code {
	case payment.USD:
		prefix = "$"
	case payment.GBP:
		prefix = "GBP "
	case payment.EUR:
		prefix = "EUR "
	case payment.JPY:
		prefix = "JPY "
	}
	if lang == "fr" || lang == "de" || lang == "es" {
		out := numStr + " " + string(code)
		if neg {
			return "-" + out
		}
		return out
	}
	if neg {
		return "-" + prefix + numStr
	}
	return prefix + numStr
}

// RenderInvoicePDF generates a localized ISO 32000-1 PDF 1.7 invoice document using exact
// integer minor-unit arithmetic across 0-, 2-, and 3-decimal ISO 4217 currencies.
func (p *Pack) RenderInvoicePDF(invoiceNumber, locale, currency string, lines []InvoiceLine) (pdf.Result, error) {
	if locale == "" {
		locale = p.I18n.DefaultLocale()
	}
	if strings.TrimSpace(currency) == "" {
		currency = "USD"
	}
	cur := payment.Currency(strings.ToUpper(strings.TrimSpace(currency)))
	if _, ok := payment.LookupCurrency(cur); !ok {
		return pdf.Result{}, fmt.Errorf("commerce: unsupported ISO 4217 currency %q", currency)
	}
	opts := p.PDFOptions
	opts.Title = "Invoice " + invoiceNumber
	doc := pdf.NewDocument(opts)
	doc.AddHeading("Invoice "+invoiceNumber, 1)

	rows := make([][]string, 0, len(lines)+1)
	totalMoney, err := payment.ZeroMoney(cur)
	if err != nil {
		return pdf.Result{}, err
	}
	for _, ln := range lines {
		unitMoney := payment.Money{Amount: ln.UnitMinor, Currency: cur}
		lineMoney, mErr := unitMoney.MultiplyInt(int64(ln.Quantity))
		if mErr != nil {
			return pdf.Result{}, mErr
		}
		totalMoney, mErr = totalMoney.Add(lineMoney)
		if mErr != nil {
			return pdf.Result{}, mErr
		}
		rows = append(rows, []string{
			ln.Description,
			fmt.Sprintf("%d", ln.Quantity),
			FormatExactMoney(locale, lineMoney),
		})
	}
	rows = append(rows, []string{
		"TOTAL",
		"",
		FormatExactMoney(locale, totalMoney),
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
