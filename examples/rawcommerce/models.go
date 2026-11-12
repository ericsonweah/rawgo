package main

const (
	DemoMerchantEmail = "merchant@rawcommerce.local"
	DemoMerchantPass  = "merchant-admin-2026"
	DemoBuyerEmail    = "buyer@rawcommerce.local"
	DemoBuyerPass     = "buyer-shop-2026"

	FlagVIPInstantRebate = "vip-instant-rebate"
)

// LoginInput validates interactive storefront and merchant console sign-in credentials.
type LoginInput struct {
	Email    string `json:"email" validate:"required,email"`
	Password string `json:"password" validate:"required,min=8"`
}

// CreateProductInput validates a merchant catalog SKU creation request.
type CreateProductInput struct {
	SKU         string `json:"sku" validate:"required,min=3,max=32"`
	Title       string `json:"title" validate:"required,min=4,max=140"`
	Category    string `json:"category" validate:"required,min=2,max=48"`
	Description string `json:"description" validate:"required,min=10,max=2000"`
	PriceMinor  int64  `json:"price_minor" validate:"required,min=50"`
	Currency    string `json:"currency" validate:"required,oneof=USD EUR GBP"`
	StockQty    int    `json:"stock_qty" validate:"min=0,max=100000"`
}

// SearchCatalogInput validates an FTS5 full-text catalog search query.
type SearchCatalogInput struct {
	Query string `json:"query,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// CheckoutOrderInput validates a multi-currency order checkout submission.
type CheckoutOrderInput struct {
	SKU              string `json:"sku" validate:"required,min=3,max=32"`
	Qty              int    `json:"qty" validate:"required,min=1,max=1000"`
	Currency         string `json:"currency" validate:"required,oneof=USD EUR GBP"`
	BuyerEmail       string `json:"buyer_email" validate:"required,email"`
	Locale           string `json:"locale" validate:"required,oneof=en-US fr-FR es-ES"`
	PaymentMethodRef string `json:"payment_method_ref,omitempty"`
	IdempotencyKey   string `json:"idempotency_key,omitempty"`
}

// OrderActionInput validates a fulfillment or refund state transition on an existing order.
type OrderActionInput struct {
	Code   string `json:"code" validate:"required,min=4,max=32"`
	Reason string `json:"reason,omitempty"`
}

// ToggleFlagInput validates an admin feature flag rollout toggle.
type ToggleFlagInput struct {
	Key     string `json:"key" validate:"required,min=3,max=64"`
	Enabled bool   `json:"enabled"`
}

// ProductRecord represents an inventory item stored in SQLite products and indexed in catalog_fts.
type ProductRecord struct {
	ID             int64  `json:"id" db:"id"`
	SKU            string `json:"sku" db:"sku"`
	Title          string `json:"title" db:"title"`
	Category       string `json:"category" db:"category"`
	Description    string `json:"description" db:"description"`
	PriceMinor     int64  `json:"price_minor" db:"price_minor"`
	Currency       string `json:"currency" db:"currency"`
	StockQty       int    `json:"stock_qty" db:"stock_qty"`
	FormattedPrice string `json:"formatted_price,omitempty"`
}

// CatalogSearchHit represents a ranked SQLite FTS5 catalog search hit with bm25 score and snippet.
type CatalogSearchHit struct {
	ID             int64   `json:"id"`
	SKU            string  `json:"sku"`
	Title          string  `json:"title"`
	Category       string  `json:"category"`
	Description    string  `json:"description"`
	PriceMinor     int64   `json:"price_minor"`
	Currency       string  `json:"currency"`
	StockQty       int     `json:"stock_qty"`
	BM25Score      float64 `json:"bm25_score"`
	Snippet        string  `json:"snippet"`
	FormattedPrice string  `json:"formatted_price,omitempty"`
}

// OrderRecord represents a captured multi-currency customer order persisted in SQLite orders.
type OrderRecord struct {
	ID                int64  `json:"id" db:"id"`
	Code              string `json:"code" db:"code"`
	BuyerEmail        string `json:"buyer_email" db:"buyer_email"`
	SKU               string `json:"sku" db:"sku"`
	Qty               int    `json:"qty" db:"qty"`
	UnitMinor         int64  `json:"unit_minor" db:"unit_minor"`
	DiscountMinor     int64  `json:"discount_minor" db:"discount_minor"`
	TotalMinor        int64  `json:"total_minor" db:"total_minor"`
	Currency          string `json:"currency" db:"currency"`
	PaymentID         string `json:"payment_id" db:"payment_id"`
	Status            string `json:"status" db:"status"`
	Locale            string `json:"locale" db:"locale"`
	CreatedAt         string `json:"created_at" db:"created_at"`
	FormattedTotal    string `json:"formatted_total,omitempty"`
	FormattedDiscount string `json:"formatted_discount,omitempty"`
}

// LedgerAuditRecord represents an immutable ledger audit entry written automatically by SQLite triggers.
type LedgerAuditRecord struct {
	ID              int64  `json:"id" db:"id"`
	OrderCode       string `json:"order_code" db:"order_code"`
	EventType       string `json:"event_type" db:"event_type"`
	AmountMinor     int64  `json:"amount_minor" db:"amount_minor"`
	Currency        string `json:"currency" db:"currency"`
	CreatedAt       string `json:"created_at" db:"created_at"`
	FormattedAmount string `json:"formatted_amount,omitempty"`
}

// SettlementArchiveSummary summarizes a cross-database ATTACH DATABASE settlement reconciliation run.
type SettlementArchiveSummary struct {
	ArchivePath     string   `json:"archive_path"`
	ArchivedCount   int      `json:"archived_count"`
	ReconciledCount int      `json:"reconciled_count"`
	OrderCodes      []string `json:"order_codes"`
	ArchivedAt      string   `json:"archived_at"`
}

// CommerceStats summarizes live operational counts across SQLite, Commerce, Observability, AI, and Core MVC.
type CommerceStats struct {
	AppName          string   `json:"app_name"`
	Kernel           string   `json:"kernel"`
	ActivePrimitives int      `json:"active_primitives"`
	Extensions       []string `json:"extensions"`
	ProductsCount    int      `json:"products_count"`
	PaidOrders       int      `json:"paid_orders"`
	FulfilledOrders  int      `json:"fulfilled_orders"`
	RefundedOrders   int      `json:"refunded_orders"`
	LedgerEvents     int      `json:"ledger_events"`
	GrossVolumeMinor int64    `json:"gross_volume_minor"`
	VIPRebateEnabled bool     `json:"vip_rebate_enabled"`
	StoredSpans      int      `json:"stored_spans"`
	WAFBlockedEvents int      `json:"waf_blocked_events"`
}

// LiveCommerceEvent is broadcast over Server-Sent Events (/events/stream) when orders or archives mutate.
type LiveCommerceEvent struct {
	Kind        string `json:"kind"`
	OrderCode   string `json:"order_code,omitempty"`
	Status      string `json:"status,omitempty"`
	TotalMinor  int64  `json:"total_minor,omitempty"`
	Currency    string `json:"currency,omitempty"`
	Summary     string `json:"summary,omitempty"`
	Timestamp   string `json:"timestamp"`
}
