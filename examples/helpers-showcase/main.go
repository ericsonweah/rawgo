package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/ericsonweah/rawgo/primitives/helpers"
)

// InvoiceSummaryRequest represents input to the standalone helpers showcase.
type InvoiceSummaryRequest struct {
	CustomerName  string    `json:"customer_name"`
	CustomerEmail string    `json:"customer_email"`
	CommandLine   string    `json:"command_line"`
	WebhookURL    string    `json:"webhook_url"`
	Filename      string    `json:"filename"`
	IssueDate     string    `json:"issue_date"`
	NetTermsDays  int       `json:"net_terms_days"`
	LineItemCents []int64   `json:"line_item_cents"`
	LatenciesMS   []float64 `json:"latencies_ms"`
	OldTags       []string  `json:"old_tags"`
	NewTags       []string  `json:"new_tags"`
}

// NewShowcaseServer constructs a standalone net/http server demonstrating rawgo-helpers
// without RawGo MVC or any third-party dependency.
func NewShowcaseServer() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("POST /api/invoice-report", func(w http.ResponseWriter, r *http.Request) {
		var req InvoiceSummaryRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		// 1. Overflow-checked integer summation of line items
		var totalCents int64
		for _, c := range req.LineItemCents {
			next, err := helpers.CheckedAddInt64(totalCents, c)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			totalCents = next
		}

		// 2. Statistical summary of latencies
		var stats helpers.StatsSummary
		if len(req.LatenciesMS) > 0 {
			var err error
			stats, err = helpers.SummarizeNumbers(req.LatenciesMS)
			if err != nil {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
		}

		// 3. Business-day due date calculation
		issueTime, err := time.Parse("2006-01-02", helpers.DefaultIfZero(req.IssueDate, "2026-11-06"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		dueBusinessDate := helpers.AddBusinessDays(issueTime, helpers.Clamp(req.NetTermsDays, 1, 90))

		// 4. Quote-aware command tokenization & URL redaction
		tokens, err := helpers.TokenizeQuoted(req.CommandLine)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var redactedWebhook string
		if req.WebhookURL != "" {
			if ub, err := helpers.ParseURLBuilder(req.WebhookURL); err == nil {
				redactedWebhook = ub.RedactedString()
			}
		}

		// 5. Safe path & filename sanitization + slice diffing
		safeFile := helpers.SanitizeFilename(req.Filename, '_')
		safeStoragePath, _ := helpers.SafeJoinPath("/var/data/invoices", safeFile)
		tagDiff := helpers.DiffSlices(req.OldTags, req.NewTags)

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"customer_slug":      helpers.ToSlug(req.CustomerName),
			"customer_email":     helpers.MaskEmail(req.CustomerEmail),
			"total_cents":        totalCents,
			"total_formatted":    helpers.FormatThousands(totalCents, ','),
			"latency_stats":      stats,
			"due_business_date":  dueBusinessDate.Format("2006-01-02"),
			"quarter_end":        helpers.EndOfQuarter(issueTime).Format("2006-01-02"),
			"tokens":             tokens,
			"redacted_webhook":   redactedWebhook,
			"safe_filename":      safeFile,
			"safe_storage_path":  safeStoragePath,
			"tag_diff":           tagDiff,
		})
	})

	return mux
}

func main() {
	addr := ":8097"
	if envPort := os.Getenv("PORT"); envPort != "" {
		addr = ":" + envPort
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           NewShowcaseServer(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	fmt.Printf("rawgo-helpers standalone showcase listening on %s\n", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}
