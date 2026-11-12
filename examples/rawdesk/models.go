package main

// LoginInput validates interactive workspace sign-in credentials.
type LoginInput struct {
	Email    string `json:"email" validate:"required,email"`
	Password string `json:"password" validate:"required,min=8"`
}

// CreateTicketInput validates a new support or incident ticket submission.
type CreateTicketInput struct {
	Title       string `json:"title" validate:"required,min=6,max=140"`
	Severity    string `json:"severity" validate:"required,oneof=low medium high critical"`
	Component   string `json:"component" validate:"required,min=2,max=48"`
	Description string `json:"description" validate:"required,min=12,max=4000"`
}

// CreateArticleInput validates a new Knowledge Base runbook article.
type CreateArticleInput struct {
	Code     string `json:"code" validate:"required,min=4,max=24"`
	Title    string `json:"title" validate:"required,min=6,max=140"`
	Category string `json:"category" validate:"required,min=2,max=48"`
	Tags     string `json:"tags" validate:"required,min=2,max=160"`
	Summary  string `json:"summary" validate:"required,min=10,max=320"`
	Body     string `json:"body" validate:"required,min=20,max=8000"`
}

// SearchKBInput validates a hybrid BM25F + HNSW vector search query.
type SearchKBInput struct {
	Query    string `json:"query" validate:"required,min=2,max=200"`
	Category string `json:"category,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

// TicketRecord represents a persisted SQLite issue ticket with AI triage enrichment.
type TicketRecord struct {
	ID              int64  `json:"id" db:"id"`
	Code            string `json:"code" db:"code"`
	Title           string `json:"title" db:"title"`
	Severity        string `json:"severity" db:"severity"`
	Status          string `json:"status" db:"status"`
	Component       string `json:"component" db:"component"`
	Description     string `json:"description" db:"description"`
	ReporterEmail   string `json:"reporter_email" db:"reporter_email"`
	SuggestedKBCode string `json:"suggested_kb_code,omitempty" db:"suggested_kb_code"`
	RecommendedPrio string `json:"recommended_prio,omitempty" db:"recommended_prio"`
	AISummary       string `json:"ai_summary,omitempty" db:"ai_summary"`
	CreatedAt       string `json:"created_at" db:"created_at"`
	UpdatedAt       string `json:"updated_at" db:"updated_at"`
}

// ArticleRecord represents a persisted SQLite Knowledge Base runbook indexed in BM25F + HNSW.
type ArticleRecord struct {
	ID        int64  `json:"id" db:"id"`
	Code      string `json:"code" db:"code"`
	Title     string `json:"title" db:"title"`
	Category  string `json:"category" db:"category"`
	Tags      string `json:"tags" db:"tags"`
	Summary   string `json:"summary" db:"summary"`
	Body      string `json:"body" db:"body"`
	CreatedAt string `json:"created_at" db:"created_at"`
}

// HybridKBHit represents a Reciprocal Rank Fusion (BM25F + HNSW Cosine) Knowledge Base result.
type HybridKBHit struct {
	Code         string  `json:"code"`
	Title        string  `json:"title"`
	Category     string  `json:"category"`
	Tags         string  `json:"tags"`
	Summary      string  `json:"summary"`
	Highlight    string  `json:"highlight,omitempty"`
	RRFScore     float64 `json:"rrf_score"`
	LexicalScore float64 `json:"lexical_score"`
	VectorScore  float64 `json:"vector_score"`
	LexicalRank  int     `json:"lexical_rank"`
	VectorRank   int     `json:"vector_rank"`
}

// AuditEventRecord represents an immutable SQLite audit log entry.
type AuditEventRecord struct {
	ID        int64  `json:"id" db:"id"`
	Actor     string `json:"actor" db:"actor"`
	Action    string `json:"action" db:"action"`
	Target    string `json:"target" db:"target"`
	Detail    string `json:"detail" db:"detail"`
	CreatedAt string `json:"created_at" db:"created_at"`
}

// DeskStats summarizes live operational counts across SQLite, Search, Vector, and Core MVC.
type DeskStats struct {
	AppName          string   `json:"app_name"`
	Kernel           string   `json:"kernel"`
	ActivePrimitives int      `json:"active_primitives"`
	Extensions       []string `json:"extensions"`
	OpenTickets      int      `json:"open_tickets"`
	TriagedTickets   int      `json:"triaged_tickets"`
	ResolvedTickets  int      `json:"resolved_tickets"`
	KBArticles       int      `json:"kb_articles"`
	SearchDocs       int      `json:"search_docs"`
	VectorCount      int      `json:"vector_count"`
	AuditEvents      int      `json:"audit_events"`
	HTTP3Addr        string   `json:"http3_addr,omitempty"`
}

// LiveDeskEvent is broadcast over SSE (/events/stream) and HTTP/3 WebTransport (/wt/live).
type LiveDeskEvent struct {
	Kind      string `json:"kind"`
	Code      string `json:"code"`
	Status    string `json:"status,omitempty"`
	Summary   string `json:"summary,omitempty"`
	KBCode    string `json:"kb_code,omitempty"`
	Timestamp string `json:"timestamp"`
}
