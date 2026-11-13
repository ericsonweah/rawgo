// Package main demonstrates rawgo-http (github.com/ericsonweah/rawgo/primitives/http) used directly
// in an ordinary Go application without RawGo MVC.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/http"
)

type CreateArticleInput struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

func (in *CreateArticleInput) Normalize() {
	in.Title = strings.TrimSpace(in.Title)
	in.Body = strings.TrimSpace(in.Body)
}

func (in *CreateArticleInput) Validate() error {
	if len(in.Title) < 3 {
		return errors.New("title must be at least 3 characters")
	}
	if in.Body == "" {
		return errors.New("body cannot be empty")
	}
	return nil
}

func BuildShowcaseServer() (*rawhttp.Server, error) {
	srv, err := rawhttp.New(
		rawhttp.WithAddr("127.0.0.1:0"),
		rawhttp.WithTimeouts(5*time.Second, 15*time.Second, 30*time.Second, 60*time.Second, 5*time.Second),
		rawhttp.WithConcurrencyLimits(64, 128, 2*time.Second),
	)
	if err != nil {
		return nil, err
	}

	corsPolicy, err := rawhttp.NewCORSPolicy(rawhttp.CORSConfig{
		AllowedOrigins:   []string{"https://app.rawgo.local"},
		AllowedMethods:   []string{"GET", "POST", "PUT", "DELETE"},
		AllowedHeaders:   []string{"Authorization", "Content-Type", "X-Request-ID"},
		ExposedHeaders:   []string{"X-Request-ID"},
		AllowCredentials: true,
		MaxAge:           10 * time.Minute,
	})
	if err != nil {
		return nil, err
	}

	rt := srv.Router()
	rt.Use(
		rawhttp.RecoveryMiddleware(),
		rawhttp.RequestIDMiddleware(),
		rawhttp.SecurityHeadersMiddleware(),
		corsPolicy.Middleware(),
		rawhttp.CompressionMiddleware(),
	)

	// 1. Health & Readiness
	rt.Get("/healthz", rawhttp.HealthHandler())
	rt.Get("/readyz", rawhttp.ReadinessHandler(srv))

	// 2. Routed JSON API with strict decoding, normalization, validation, and error handling
	api := rt.Group("/api/v1")
	api.Post("/articles", func(w http.ResponseWriter, r *http.Request) {
		input, err := rawhttp.DecodeJSON[CreateArticleInput](w, r, rawhttp.WithMaxJSONBytes(64*1024))
		if err != nil {
			_ = rawhttp.WriteError(w, r, err)
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{
			"id":    101,
			"title": input.Title,
			"body":  input.Body,
		})
	}).Name("articles.create")

	api.Get("/articles/{id:[0-9]+}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := rawhttp.ParamInt(r, "id")
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"id":    id,
			"title": "RawGo HTTP Architecture",
		})
	}).Name("articles.show")

	// 3. Server-rendered HTML with automatic escaping and pre-commit buffering
	pageTmpl := template.Must(template.New("article").Parse(`<!doctype html><html><body><h1>{{.Title}}</h1><p>{{.Summary}}</p></body></html>`))
	rt.Get("/pages/welcome", func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.RenderTemplate(w, http.StatusOK, pageTmpl, map[string]string{
			"Title":   "Welcome to RawGo HTTP",
			"Summary": "Safe HTML output: <script>blocked</script>",
		})
	})

	// 4. Upload and Download workflows
	rt.Post("/files/upload", func(w http.ResponseWriter, r *http.Request) {
		upload, err := rawhttp.ParseMultipartUpload(w, r, rawhttp.UploadConfig{
			MaxTotalBytes:    2 << 20,
			MaxMemoryBytes:   512 << 10,
			MaxFileBytes:     1 << 20,
			MaxFiles:         2,
			MaxFields:        10,
			AllowedMIMETypes: []string{"text/plain"},
		})
		if err != nil {
			_ = rawhttp.WriteError(w, r, err)
			return
		}
		defer upload.Cleanup()

		files := upload.Files["attachment"]
		if len(files) == 0 {
			_ = rawhttp.WriteProblem(w, r, rawhttp.ProblemDetails{
				Status: http.StatusBadRequest,
				Detail: "missing attachment file part",
			})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"filename": files[0].SafeFilename,
			"size":     files[0].Size,
			"mime":     files[0].SniffedMIME,
		})
	})

	rt.Get("/files/download", func(w http.ResponseWriter, r *http.Request) {
		content := strings.NewReader("RawGo HTTP downloadable report contents.\n")
		rawhttp.ServeDownload(w, r, "report-2026.txt", "text/plain; charset=utf-8", time.Now().UTC(), content)
	})

	// 5. Server-Sent Events (SSE)
	rt.Get("/events/stream", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.ServeSSE(w, r, func(stream *rawhttp.SSEStream) error {
			return stream.SendJSON("evt-1", "notification", map[string]string{"status": "connected"})
		})
	})

	// 6. Native http.Handler interoperability
	legacyMux := http.NewServeMux()
	legacyMux.HandleFunc("/status", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("legacy-stdlib-handler-ok"))
	})
	rt.MountStrip("/legacy", legacyMux)

	if err := rt.Validate(); err != nil {
		return nil, err
	}
	return srv, nil
}

func runShowcase() error {
	srv, err := BuildShowcaseServer()
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		_ = srv.Serve(ctx, ln)
	}()
	baseURL := "http://" + ln.Addr().String()

	// 1. Create article via JSON API
	resp, err := http.Post(baseURL+"/api/v1/articles", "application/json", strings.NewReader(`{"title":"  Hello RawGo  ","body":"Zero third-party dependencies."}`))
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("expected 201 Created, got %d", resp.StatusCode)
	}

	// 2. Upload file via Multipart
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", `form-data; name="attachment"; filename="notes.txt"`)
	hdr.Set("Content-Type", "text/plain")
	part, _ := mw.CreatePart(hdr)
	_, _ = part.Write([]byte("hello multipart upload"))
	_ = mw.Close()

	upResp, err := http.Post(baseURL+"/files/upload", mw.FormDataContentType(), &mpBuf)
	if err != nil {
		return err
	}
	upResp.Body.Close()
	if upResp.StatusCode != http.StatusOK {
		return fmt.Errorf("expected 200 on upload, got %d", upResp.StatusCode)
	}

	// 3. Graceful shutdown
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer shutCancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		return err
	}

	fmt.Println("rawgo-http standalone showcase completed all workflows successfully.")
	return nil
}

func main() {
	if err := runShowcase(); err != nil {
		panic(err)
	}
}
