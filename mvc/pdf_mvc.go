package mvc

import (
	"fmt"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/pdf"
)

func (a *App) configurePDFIntegration(opts *pdf.Options) {
	if opts != nil {
		a.PDFOptions = *opts
	} else {
		a.PDFOptions = pdf.Options{
			Title:           a.Config.String("APP_NAME", "RawGo") + " Document",
			Author:          a.Config.String("APP_NAME", "RawGo"),
			HeaderText:      a.Config.String("APP_NAME", "RawGo"),
			PageSize:        pdf.PageA4,
			Margin:          48.0,
			CompressStreams: true,
		}
	}
}

// NewPDFDocument creates a new PDF 1.7 Document seeded with the application's PDFOptions.
func (a *App) NewPDFDocument(title string) *pdf.Document {
	opts := a.PDFOptions
	if title != "" {
		opts.Title = title
	}
	return pdf.NewDocument(opts)
}

// RenderPDFAttachment compiles doc and sends it as an HTTP `application/pdf` response with SHA-256 verification headers.
func (a *App) RenderPDFAttachment(w http.ResponseWriter, filename string, doc *pdf.Document) error {
	res, err := doc.Render()
	if err != nil {
		return err
	}
	if filename == "" {
		filename = "document.pdf"
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, filename))
	w.Header().Set("X-Content-SHA256", res.SHA256)
	w.Header().Set("X-PDF-Pages", fmt.Sprintf("%d", res.PageCount))
	w.WriteHeader(http.StatusOK)
	_, err = w.Write(res.Bytes)
	return err
}
