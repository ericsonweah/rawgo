package mvc

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/http"
)

func (app *App) configureHTTPIntegration() error {
	addr := app.Config.String("HTTP_ADDR", "127.0.0.1:8080")
	maxUpload, _ := app.Config.Int("MAX_UPLOAD_BYTES", 5<<20)

	cfg := rawhttp.DefaultServerConfig()
	cfg.Addr = addr
	cfg.MaxBodyBytes = int64(maxUpload)

	srv, err := rawhttp.NewServer(cfg, app.Router)
	if err != nil {
		return err
	}

	srv.Metrics().SetHook(func(route string, status int, dur time.Duration, bytesIn, bytesOut int64) {
		app.Metrics.Counter("rawgo_http_server_requests_total").Inc()
		if status >= 500 {
			app.Metrics.Counter("rawgo_http_server_errors_total").Inc()
		}
		_ = app.Events.Publish(context.Background(), event.Event{
			Name:   "http.request.completed",
			Source: "http",
			Metadata: map[string]any{
				"route":       route,
				"status":      status,
				"duration_ms": float64(dur.Microseconds()) / 1000.0,
				"bytes_in":    bytesIn,
				"bytes_out":   bytesOut,
			},
		})
	})

	app.HTTPServer = srv

	app.Router.Get("/api/http/protocols", func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"protocols": rawhttp.ProtocolSupportMatrix(),
		})
	}).Name("http.protocols")

	app.Router.Get("/api/http/metrics", func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, app.HTTPServer.Metrics().Snapshot())
	}).Name("http.metrics")

	return nil
}

// NewHTTPServer constructs a standalone *rawhttp.Server wired to app.Router with optional overrides.
func (app *App) NewHTTPServer(opts ...rawhttp.ServerOption) (*rawhttp.Server, error) {
	cfg := app.HTTPServer.Config()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return rawhttp.NewServer(cfg, app.Router)
}

// BindJSON decodes a JSON request body into dst using rawgo-http's strict decoder.
func (app *App) BindJSON(w http.ResponseWriter, r *http.Request, dst any, opts ...rawhttp.JSONDecodeOption) error {
	return rawhttp.BindJSON(w, r, dst, opts...)
}

// WriteJSON serializes v into a pre-committed buffer and writes the JSON response via rawgo-http.
func (app *App) WriteJSON(w http.ResponseWriter, status int, v any) error {
	return rawhttp.JSON(w, status, v)
}

// WriteProblem writes an RFC 9457 ProblemDetails error response via rawgo-http.
func (app *App) WriteProblem(w http.ResponseWriter, r *http.Request, p rawhttp.ProblemDetails) error {
	return rawhttp.WriteProblem(w, r, p)
}

// WriteHTTPError maps err into a structured RFC 9457 ProblemDetails response via rawgo-http.
func (app *App) WriteHTTPError(w http.ResponseWriter, r *http.Request, err error) error {
	return rawhttp.WriteError(w, r, err)
}

// CORSMiddleware validates cfg and returns a rawgo-http CORS middleware.
func (app *App) CORSMiddleware(cfg rawhttp.CORSConfig) (func(http.Handler) http.Handler, error) {
	policy, err := rawhttp.NewCORSPolicy(cfg)
	if err != nil {
		return nil, err
	}
	return policy.Middleware(), nil
}

// ParseMultipartUpload parses and validates a multipart form upload using rawgo-http.
func (app *App) ParseMultipartUpload(w http.ResponseWriter, r *http.Request, cfg ...rawhttp.UploadConfig) (*rawhttp.MultipartUpload, error) {
	return rawhttp.ParseMultipartUpload(w, r, cfg...)
}

// ServeDownload streams content as a sanitized attachment download using rawgo-http.
func (app *App) ServeDownload(w http.ResponseWriter, r *http.Request, filename, contentType string, modTime time.Time, content io.ReadSeeker) {
	rawhttp.ServeDownload(w, r, filename, contentType, modTime, content)
}
