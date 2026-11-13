package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/mime"
)

// UploadInspectionResponse is returned by the standalone HTTP upload inspection handler.
type UploadInspectionResponse struct {
	Field            string   `json:"field"`
	SanitizedName    string   `json:"sanitized_name"`
	DeclaredType     string   `json:"declared_type"`
	DetectedType     string   `json:"detected_type"`
	ResolvedType     string   `json:"resolved_type"`
	EvidenceStatus   string   `json:"evidence_status"`
	Allowed          bool     `json:"allowed"`
	PayloadSizeBytes int      `json:"payload_size_bytes"`
	Tags             []string `json:"tags,omitempty"`
}

// NewStandaloneMIMEHandler returns an ordinary net/http handler using rawgo-mime directly
// without any RawGo MVC bootstrap or container.
func NewStandaloneMIMEHandler(reg *mime.Registry) http.Handler {
	if reg == nil {
		reg = mime.DefaultRegistry()
	}
	mux := http.NewServeMux()

	// POST /upload: streams multipart/form-data under strict limits, peeks each uploaded file
	// non-destructively via IdentifyReader, enforces upload policy, and negotiates the response format.
	mux.HandleFunc("POST /upload", func(w http.ResponseWriter, r *http.Request) {
		// 1. Negotiate response representation (JSON, Problem+JSON, or plain text)
		offers := []mime.Offer{
			{MediaType: "application/json", Quality: 1.0},
			{MediaType: "application/problem+json", Quality: 0.95},
			{MediaType: "text/plain; charset=utf-8", Quality: 0.8},
		}
		neg, err := mime.NegotiateAccept(r.Header.Get("Accept"), offers)
		if errors.Is(err, mime.ErrNotAcceptable) {
			http.Error(w, err.Error(), http.StatusNotAcceptable)
			return
		} else if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		// 2. Validate request Content-Type is multipart/form-data (415 on mismatch)
		if _, err := mime.ValidateRequestContentType(r, []string{"multipart/form-data"}); err != nil {
			http.Error(w, err.Error(), http.StatusUnsupportedMediaType)
			return
		}

		// 3. Stream multipart/form-data with explicit budgets
		limits := mime.DefaultMultipartLimits()
		limits.MaxTotalBytes = 2 << 20 // 2 MiB
		limits.MaxPartBytes = 1 << 20  // 1 MiB
		limits.MaxParts = 16

		mr, _, err := mime.NewMultipartReaderFromContentType(r.Context(), r.Body, r.Header.Get("Content-Type"), limits)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		defer func() { _ = mr.Close() }()

		var tags []string
		var report *UploadInspectionResponse

		policy := mime.DefaultUploadPolicy(
			"image/png",
			"application/pdf",
			"application/epub+zip",
			"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		)
		policy.Registry = reg

		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}

			if part.FileName() == "" {
				val, err := io.ReadAll(part)
				_ = part.Close()
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				if part.FormName() == "tag" {
					tags = append(tags, string(val))
				}
				continue
			}

			// File upload part: non-destructively peek stream and evaluate policy
			id, replay, err := mime.IdentifyReader(part, mime.IdentifyOptions{
				DeclaredContentType: part.MediaType.Essence(),
				Filename:            part.FileName(),
				Registry:            reg,
			})
			if err != nil {
				_ = part.Close()
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}

			dec, pErr := mime.EvaluatePolicy(id, policy)
			if pErr != nil {
				_ = part.Close()
				w.Header().Set("X-Content-Type-Options", "nosniff")
				http.Error(w, pErr.Error(), http.StatusUnprocessableEntity)
				return
			}

			fullBytes, err := io.ReadAll(replay)
			_ = part.Close()
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}

			report = &UploadInspectionResponse{
				Field:            part.FormName(),
				SanitizedName:    part.FileName(),
				DeclaredType:     part.MediaType.Essence(),
				DetectedType:     id.DetectedType.Essence(),
				ResolvedType:     id.ResolvedType.Essence(),
				EvidenceStatus:   string(id.Status),
				Allowed:          dec.Allowed,
				PayloadSizeBytes: len(fullBytes),
			}
		}

		if report == nil {
			http.Error(w, "missing file upload part", http.StatusBadRequest)
			return
		}
		report.Tags = tags

		_ = mime.WriteNegotiatedHeaders(w, neg.Selected.MediaType, &mime.ContentDisposition{
			Type:     "inline",
			Filename: "inspection-result.json",
		}, true)

		if strings.HasPrefix(neg.SelectedMediaType.Essence(), "text/plain") {
			_, _ = fmt.Fprintf(w, "File=%s Resolved=%s Evidence=%s Size=%d Tags=%v\n",
				report.SanitizedName, report.ResolvedType, report.EvidenceStatus, report.PayloadSizeBytes, report.Tags)
			return
		}
		_ = json.NewEncoder(w).Encode(report)
	})

	return mux
}

func buildSampleEPUB() []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	_, _ = io.WriteString(w, "application/epub+zip")
	w2, _ := zw.CreateHeader(&zip.FileHeader{Name: "META-INF/container.xml", Method: zip.Store})
	_, _ = io.WriteString(w2, "<container/>")
	_ = zw.Close()
	return buf.Bytes()
}

func main() {
	handler := NewStandaloneMIMEHandler(nil)

	// 1. Demonstrate multipart upload with EPUB container refinement and Accept negotiation
	var reqBody bytes.Buffer
	mw, _ := mime.NewMultipartWriter(&reqBody, "showcase-boundary-01")
	_ = mw.WriteField("tag", "handbook")
	_ = mw.WriteField("tag", "2026")
	fw, _ := mw.CreateFormFile("document", "rawgo-manual.epub", "application/epub+zip")
	_, _ = fw.Write(buildSampleEPUB())
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/upload", &reqBody)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "text/html;q=0, application/json;q=0.95, */*;q=0.5")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	fmt.Printf("[Upload Showcase] Status=%d Content-Type=%s Vary=%s\nBody=%s",
		rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Vary"), rec.Body.String())

	// 2. Demonstrate nested MIME message composition & reading
	env, err := mime.ComposeEnvelopeBody(mime.EnvelopeBody{
		TextBody:       "Welcome to RawGo MIME standalone showcase.",
		HTMLBody:       `<html><body><p>Welcome to <strong>RawGo MIME</strong>!</p><img src="cid:badge@rawgo.local"></body></html>`,
		BoundaryPrefix: "showcase-mime",
		InlineParts: []mime.AttachmentSpec{
			{
				Filename:  "badge.png",
				MediaType: "image/png",
				ContentID: "badge@rawgo.local",
				Inline:    true,
				Body:      []byte("\x89PNG\r\n\x1a\ninline-png-bytes"),
			},
		},
		Attachments: []mime.AttachmentSpec{
			{
				Filename:  "प्रस्ताव-2026.pdf",
				MediaType: "application/pdf",
				Body:      []byte("%PDF-1.7\nsample-pdf\n"),
			},
		},
	})
	if err != nil {
		panic(err)
	}
	var mimeWire bytes.Buffer
	hdr, err := mime.WriteMIMEBody(context.Background(), &mimeWire, env)
	if err != nil {
		panic(err)
	}
	parsed, err := mime.ReadMIMEBody(context.Background(), &mimeWire, hdr.Get("Content-Type"), hdr.Get("Content-Transfer-Encoding"))
	if err != nil {
		panic(err)
	}
	fmt.Printf("[MIME Envelope] Alternatives=%d InlineCID=%v Attachment=%s (%d bytes)\n",
		len(parsed.Alternatives),
		parsed.InlineByContentID["badge@rawgo.local"] != nil,
		parsed.Attachments[0].Filename(),
		len(parsed.Attachments[0].Body),
	)
}
