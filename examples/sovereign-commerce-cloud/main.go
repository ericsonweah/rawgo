package main

import (
	"context"
	"encoding/json"
	"fmt"
	stdimage "image"
	"image/color"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/feature"
	"github.com/ericsonweah/rawgo/primitives/graphql"
	"github.com/ericsonweah/rawgo/primitives/i18n"
	"github.com/ericsonweah/rawgo/primitives/image"
	"github.com/ericsonweah/rawgo/primitives/payment"
	"github.com/ericsonweah/rawgo/primitives/push"
	"github.com/ericsonweah/rawgo/primitives/pwa"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/view"
)

type catalogProduct struct {
	ID         string `json:"id" db:"id,primary"`
	MerchantID string `json:"merchant_id" db:"merchant_id"`
	Title      string `json:"title" db:"title"`
	PriceCents int    `json:"price_cents" db:"price_cents"`
}

type catalogMerchant struct {
	ID   string `json:"id" db:"id,primary"`
	Name string `json:"name" db:"name"`
}

// CommerceCloudReport summarizes a full verification pass across all 9 Omni-Commerce primitives.
type CommerceCloudReport struct {
	StoreID                  string  `json:"store_id"`
	GraphQLProductsCount     int     `json:"graphql_products_count"`
	DataLoaderBatchCalls     int     `json:"dataloader_batch_calls"`
	PennyExactSplitCents     []int64 `json:"penny_exact_split_cents"`
	HalfEvenFeeCents         int64   `json:"half_even_fee_cents"`
	FeatureRuleVariant       string  `json:"feature_rule_variant"`
	NegotiatedLocale         string  `json:"negotiated_locale"`
	ArabicPluralCategory     string  `json:"arabic_plural_category"`
	FormattedCartMessage     string  `json:"formatted_cart_message"`
	LanczosResizedWidth      int     `json:"lanczos_resized_width"`
	LanczosResizedHeight     int     `json:"lanczos_resized_height"`
	PWAManifestInstallable   bool    `json:"pwa_manifest_installable"`
	VAPIDPublicKeyThumbprint string  `json:"vapid_public_key_thumbprint"`
	ImportMapCSPHash         string  `json:"import_map_csp_hash"`
}

// CommerceCloudPlatform coordinates the 9 RawGo primitives for global omni-commerce & treasury settlement.
type CommerceCloudPlatform struct {
	mu         sync.RWMutex
	storeID    string
	rt         *router.Router
	lastReport CommerceCloudReport
	checkouts  int
}

// NewCommerceCloudPlatform initializes the Global Multi-Region Omni-Commerce & FinTech Treasury Studio.
func NewCommerceCloudPlatform() (*CommerceCloudPlatform, error) {
	cc := &CommerceCloudPlatform{
		storeID: "SOVEREIGN-OMNI-COMMERCE-01",
	}
	if _, err := cc.ExecuteCommerceCycle(context.Background()); err != nil {
		return nil, err
	}
	cc.setupRouter()
	return cc, nil
}

// ExecuteCommerceCycle runs an end-to-end verification across all 9 Omni-Commerce primitives.
func (cc *CommerceCloudPlatform) ExecuteCommerceCycle(ctx context.Context) (CommerceCloudReport, error) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	cc.checkouts++

	// 1. GraphQL AST Engine with N+1 Coalescing DataLoader (primitives/graphql)
	merchants := map[string]catalogMerchant{
		"m-1": {ID: "m-1", Name: "Sovereign Hardware Labs"},
		"m-2": {ID: "m-2", Name: "Quantum Optics Guild"},
	}
	products := []catalogProduct{
		{ID: "sku-01", MerchantID: "m-1", Title: "HSM Enclave Card", PriceCents: 49900},
		{ID: "sku-02", MerchantID: "m-2", Title: "Photonic Transceiver", PriceCents: 89900},
		{ID: "sku-03", MerchantID: "m-1", Title: "FIPS Security Key", PriceCents: 12900},
	}

	merchantType := graphql.StructToObjectType[catalogMerchant]("Merchant", nil)
	productType := graphql.StructToObjectType[catalogProduct]("Product", graphql.FieldMap{
		"merchant": {
			Type: merchantType,
			Resolve: func(rctx context.Context, p graphql.ResolveParams) (any, error) {
				prod := p.Source.(catalogProduct)
				if loader, ok := graphql.GetLoader[string, catalogMerchant](rctx, "merchantByID"); ok {
					return loader.Load(rctx, prod.MerchantID)
				}
				return merchants[prod.MerchantID], nil
			},
		},
	})

	var activeLoader *graphql.DataLoader[string, catalogMerchant]
	var dlMu sync.Mutex

	queryType := graphql.NewObject(graphql.ObjectConfig{
		Name: "Query",
		Fields: graphql.FieldMap{
			"products": {
				Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(productType))),
				Resolve: func(_ context.Context, _ graphql.ResolveParams) (any, error) {
					return products, nil
				},
			},
		},
	})

	schema, err := graphql.NewSchema(graphql.SchemaConfig{
		Query:    queryType,
		MaxDepth: 5,
		LoaderFactory: func(_ context.Context) *graphql.LoaderRegistry {
			reg := graphql.NewLoaderRegistry()
			dl := graphql.NewDataLoader(func(_ context.Context, keys []string) (map[string]catalogMerchant, error) {
				out := make(map[string]catalogMerchant, len(keys))
				for _, k := range keys {
					out[k] = merchants[k]
				}
				return out, nil
			}, graphql.DataLoaderOptions{})
			dlMu.Lock()
			activeLoader = dl
			dlMu.Unlock()
			reg.Register("merchantByID", dl)
			return reg
		},
	})
	if err != nil {
		return CommerceCloudReport{}, fmt.Errorf("graphql schema: %w", err)
	}

	gqlResp := schema.Execute(ctx, graphql.Request{
		Query: `query { products { id title price_cents merchant { id name } } }`,
	})
	if gqlResp.HasErrors() {
		return CommerceCloudReport{}, fmt.Errorf("graphql execute: %v", gqlResp.Errors)
	}
	dataMap := gqlResp.Data.(map[string]any)
	prodList := dataMap["products"].([]any)
	dlMu.Lock()
	batchCalls := int(activeLoader.BatchCalls())
	dlMu.Unlock()

	// 2. Exact Minor-Unit Money Allocation & Banker's Rounding (primitives/payment)
	oneDollar := payment.Money{Amount: 100, Currency: payment.USD}
	splits, err := oneDollar.Allocate([]int64{1, 1, 1})
	if err != nil {
		return CommerceCloudReport{}, fmt.Errorf("money allocate: %w", err)
	}
	splitCents := []int64{splits[0].Amount, splits[1].Amount, splits[2].Amount}
	feeMoney, err := (payment.Money{Amount: 1015, Currency: payment.USD}).MultiplyBasisPoints(1000, payment.RoundHalfEven)
	if err != nil {
		return CommerceCloudReport{}, fmt.Errorf("money bps: %w", err)
	}

	// 3. Deterministic Feature Rollout, SemVer & CIDR Targeting (primitives/feature)
	featEng := feature.NewMemory()
	_ = featEng.Upsert(feature.Flag{
		Key:                "one-click-passkey-checkout",
		Enabled:            true,
		RolloutBasisPoints: 5000,
		Rules: []feature.TargetingRule{
			{
				ID:           "vip-enterprise",
				ServeEnabled: true,
				ServeVariant: "instant-settle-v2",
				Conditions: []feature.Condition{
					{Attribute: "tier", Operator: feature.OpIn, Values: []string{"vip", "enterprise"}},
					{Attribute: "app_version", Operator: feature.OpSemVerGTE, Values: []string{"3.0.0"}},
				},
			},
		},
	})
	evalRes := featEng.Evaluate("one-click-passkey-checkout", feature.EvalContext{
		SubjectKey: "merchant-vip-01",
		Attributes: map[string]string{"tier": "vip", "app_version": "3.2.0"},
	})

	// 4. BCP 47 Negotiation, CLDR 6-Form Arabic Plurals & ICU MessageFormat (primitives/i18n)
	supported := []string{"en-US", "fr-CA", "ar-EG", "ja-JP"}
	negotiated := i18n.NegotiateAcceptLanguage("de-DE, fr-CA;q=0.9, en;q=0.8", supported, "en-US")
	arPlural := string(i18n.SelectCardinalPlural("ar-EG", 2))
	cat := i18n.NewCatalog("en-US")
	_ = cat.SetMessages("fr-CA", map[string]string{
		"cart.summary": "{count, plural, =0 {Panier vide} one {Vous avez # article} other {Vous avez # articles}}",
	})
	cartMsg, err := cat.Format("fr-CA", "cart.summary", map[string]any{"count": 3})
	if err != nil {
		return CommerceCloudReport{}, fmt.Errorf("i18n format: %w", err)
	}

	// 5. High-Precision Lanczos-3 Image Resampling Pipeline (primitives/image)
	srcImg := stdimage.NewNRGBA(stdimage.Rect(0, 0, 120, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 120; x++ {
			srcImg.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 2), G: uint8(y * 3), B: 180, A: 255})
		}
	}
	fittedImg, err := image.Fit(srcImg, 50, 50, image.FilterLanczos3)
	if err != nil {
		return CommerceCloudReport{}, fmt.Errorf("image fit lanczos3: %w", err)
	}

	// 6. Progressive Web App Manifest Installability Audit & RFC 8292 VAPID Keys (primitives/pwa, primitives/push)
	normManifest, err := pwa.NormalizeAndDefaultManifest(pwa.Manifest{
		Name:       "RawGo Sovereign Omni-Commerce",
		ShortName:  "OmniStore",
		Scope:      "/stores/",
		StartURL:   "/stores/flagship/graphql-catalog",
		Display:    pwa.DisplayStandalone,
		ThemeColor: "#0f172a",
	}, "/stores/", "/_pwa")
	if err != nil {
		return CommerceCloudReport{}, fmt.Errorf("pwa manifest: %w", err)
	}
	pwaAudit := pwa.AuditInstallability(normManifest)

	vapidKey, err := push.GenerateVAPIDKey()
	if err != nil {
		return CommerceCloudReport{}, fmt.Errorf("vapid generate: %w", err)
	}

	report := CommerceCloudReport{
		StoreID:                  cc.storeID,
		GraphQLProductsCount:     len(prodList),
		DataLoaderBatchCalls:     batchCalls,
		PennyExactSplitCents:     splitCents,
		HalfEvenFeeCents:         feeMoney.Amount,
		FeatureRuleVariant:       evalRes.Variant,
		NegotiatedLocale:         negotiated,
		ArabicPluralCategory:     arPlural,
		FormattedCartMessage:     cartMsg,
		LanczosResizedWidth:      fittedImg.Bounds().Dx(),
		LanczosResizedHeight:     fittedImg.Bounds().Dy(),
		PWAManifestInstallable:   pwaAudit.Valid && pwaAudit.Has192Icon && pwaAudit.Has512Icon,
		VAPIDPublicKeyThumbprint: vapidKey.KeyID(),
		ImportMapCSPHash:         view.FrontendImportMapCSPHash("/_frontend"),
	}
	cc.lastReport = report
	return report, nil
}

func (cc *CommerceCloudPlatform) setupRouter() {
	rt := router.New()

	rt.Get("/api/commerce/status", func(w http.ResponseWriter, r *http.Request) {
		cc.mu.RLock()
		rep := cc.lastReport
		cc.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	rt.Get("/stores/:storeId/:panel", func(w http.ResponseWriter, r *http.Request) {
		storeID := router.Param(r, "storeId")
		panel := router.Param(r, "panel")
		cc.mu.RLock()
		rep := cc.lastReport
		cc.mu.RUnlock()

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!doctype html><html><head>%s</head><body><section data-store=%q data-panel=%q><h1>Omni-Commerce [%s]</h1><p>Products: %d | Locale: %s (%s) | PWA Valid: %v</p></section></body></html>`,
			view.FrontendImportMap("/_frontend"), storeID, panel, panel,
			rep.GraphQLProductsCount, rep.NegotiatedLocale, rep.FormattedCartMessage, rep.PWAManifestInstallable)
	})

	rt.MustCompile()
	cc.rt = rt
}

// Handler returns the compiled Radix-Trie HTTP router for the Global Omni-Commerce platform.
func (cc *CommerceCloudPlatform) Handler() http.Handler {
	return cc.rt
}

func main() {
	cc, err := NewCommerceCloudPlatform()
	if err != nil {
		panic(err)
	}
	r := cc.lastReport
	fmt.Printf("=== RawGo Global Multi-Region Omni-Commerce, GraphQL & Treasury Cloud (%s) ===\n", r.StoreID)
	fmt.Printf("[GraphQL/Pay] Products=%d (DataLoader BatchCalls=%d) | Split=$1.00->%v cents | HalfEven=%d cents\n",
		r.GraphQLProductsCount, r.DataLoaderBatchCalls, r.PennyExactSplitCents, r.HalfEvenFeeCents)
	fmt.Printf("[Feature/i18n] Variant=%q | Locale=%s (%q, ar-EG(2)=%s)\n",
		r.FeatureRuleVariant, r.NegotiatedLocale, r.FormattedCartMessage, r.ArabicPluralCategory)
	fmt.Printf("[Image/PWA]   Lanczos3=%dx%d | PWA Installable=%v | VAPID KeyID=%s\n",
		r.LanczosResizedWidth, r.LanczosResizedHeight, r.PWAManifestInstallable, r.VAPIDPublicKeyThumbprint)
}
