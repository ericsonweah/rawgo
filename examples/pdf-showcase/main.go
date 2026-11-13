package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/pdf"
)

func buildInvoiceDocument(invoiceID, customer string) *pdf.Document {
	doc := pdf.NewDocument(pdf.Options{
		Title:           "Invoice " + invoiceID,
		Author:          "RawGo Billing Service",
		Subject:         "Enterprise Subscription Invoice",
		HeaderText:      "RAWGO ENTERPRISE BILLING — ISO 32000-1 PDF 1.7",
		FooterText:      "Thank you for building with RawGo",
		PageSize:        pdf.PageA4,
		Margin:          48.0,
		CompressStreams: true,
	})
	doc.AddHeading("INVOICE "+invoiceID, 1)
	doc.AddParagraph("Billed To: " + customer)
	doc.AddHorizontalRule()
	doc.AddHeading("Line Items", 2)
	doc.AddTable(
		[]string{"SKU", "Description", "Qty", "Amount"},
		[][]string{
			{"RG-CORE", "RawGo Zero-Dependency Platform", "1", "$2,400.00"},
			{"RG-PDF", "PDF 1.7 Document Engine", "1", "$600.00"},
			{"TOTAL", "Balance Due (USD)", "", "$3,000.00"},
		},
	)
	return doc
}

func newHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /invoice.pdf", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		if id == "" {
			id = "INV-2026-001"
		}
		customer := r.URL.Query().Get("customer")
		if customer == "" {
			customer = "Acme Autonomous Systems"
		}
		doc := buildInvoiceDocument(id, customer)
		res, err := doc.Render()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("X-Content-SHA256", res.SHA256)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(res.Bytes)
	})
	mux.HandleFunc("GET /inspect", func(w http.ResponseWriter, r *http.Request) {
		doc := buildInvoiceDocument("INV-2026-001", "Acme Autonomous Systems")
		res, err := doc.Render()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		insp, err := pdf.InspectPDF(res.Bytes)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sha256":     res.SHA256,
			"byte_size":  res.ByteSize,
			"inspection": insp,
		})
	})
	return mux
}

func main() {
	addr := ":8124"
	if v := os.Getenv("PORT"); v != "" {
		addr = ":" + v
	}
	fmt.Printf("pdf-showcase listening on %s\n", addr)
	log.Fatal(http.ListenAndServe(addr, newHandler()))
}
