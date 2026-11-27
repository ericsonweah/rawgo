package mvc

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
	rawtest "github.com/ericsonweah/rawgo/primitives/test"
)

// TestHarness bundles an isolated MVC *App with github.com/ericsonweah/rawgo/primitives/test HTTP clients
// and resource cleanup for full-stack integration tests.
type TestHarness struct {
	TB             testing.TB
	App            *App
	HandlerClient  *rawtest.HTTPClient
	LoopbackClient *rawtest.HTTPClient
	Resources      *rawtest.ResourceStack
}

// NewTestHarness creates an isolated MVC App backed by a temporary directory and returns
// a TestHarness wired with github.com/ericsonweah/rawgo/primitives/test in-process and optional loopback clients.
// All resources (including App.Shutdown) are registered with tb.Cleanup.
func NewTestHarness(tb testing.TB, opts Options, enableLoopback bool) *TestHarness {
	tb.Helper()
	rs := rawtest.NewResourceStack(tb)
	if opts.DataDir == "" {
		opts.DataDir = tb.TempDir()
	}
	if opts.Config == nil {
		opts.Config = config.New()
	}
	if opts.Config.String("APP_SECRET", "") == "" {
		opts.Config.Set("APP_SECRET", "rawgo-mvc-test-harness-secret-key-2026")
	}
	if opts.Config.String("DATA_DIR", "") == "" {
		opts.Config.Set("DATA_DIR", opts.DataDir)
	}

	app, err := New(opts)
	rawtest.RequireNoError(tb, err, "mvc.NewTestHarness failed to initialize App")

	tb.Cleanup(func() {
		_ = app.Shutdown(context.Background())
	})

	h := &TestHarness{
		TB:            tb,
		App:           app,
		HandlerClient: rawtest.NewHandlerClient(tb, app),
		Resources:     rs,
	}
	if enableLoopback {
		h.LoopbackClient = rawtest.NewLoopbackServerClient(tb, app)
	}
	return h
}

// NewTestHTTPClient returns a rawgo-test *rawtest.HTTPClient bound to app in-process.
func (a *App) NewTestHTTPClient(tb testing.TB, opts ...rawtest.HTTPClientOption) *rawtest.HTTPClient {
	tb.Helper()
	return rawtest.NewHandlerClient(tb, a, opts...)
}

// NewTestLoopbackClient returns a rawgo-test *rawtest.HTTPClient bound to app over a real TCP loopback server.
func (a *App) NewTestLoopbackClient(tb testing.TB, opts ...rawtest.HTTPClientOption) *rawtest.HTTPClient {
	tb.Helper()
	return rawtest.NewLoopbackServerClient(tb, a, opts...)
}

// registerTestOperations registers reusable MVC operations exposing rawgo-test report parsing and diff diagnostics.
func (a *App) registerTestOperations() {
	if a == nil {
		return
	}
	a.RegisterOperation("test.parse_json_report", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		rawStream, _ := input["stream"].(string)
		if strings.TrimSpace(rawStream) == "" {
			return nil, errors.New("test.parse_json_report: stream is required")
		}
		exitCode := 0
		if ec, ok := input["exit_code"].(int); ok {
			exitCode = ec
		}
		return rawtest.ParseTestJSONStream(strings.NewReader(rawStream), rawtest.ReportParseOptions{
			ProcessExitCode: exitCode,
		})
	})
}
