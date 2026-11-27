package core_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/primitives/config"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
)

func TestAuditCoreCatalogMatchesModuleRequirements(t *testing.T) {
	data, err := os.ReadFile("../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	required := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.HasPrefix(fields[0], "github.com/ericsonweah/rawgo/primitives/") {
			required[fields[0]] = fields[1]
		}
	}
	for _, primitive := range core.CorePrimitives() {
		if version := required[primitive.ModulePath]; primitive.Version != version {
			t.Errorf("%s catalog version %s differs from required version %s", primitive.Name, primitive.Version, version)
		}
	}
}

func TestAuditCoreUsesPublicUploadAndStaticHandlers(t *testing.T) {
	a := auditCore(t, t.TempDir())
	dir := t.TempDir()
	static, err := rawhttp.NewOSStaticServer(dir)
	if err != nil {
		t.Fatal(err)
	}
	a.Router.Mount("/files", http.StripPrefix("/files", static))
	a.Router.Post("/api/upload", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, err := rawhttp.ParseMultipartUpload(w, r, rawhttp.UploadConfig{AllowedMIMETypes: []string{"text/plain"}})
		if err != nil {
			http.Error(w, "invalid upload", 415)
			return
		}
		defer u.Cleanup()
		if len(u.Files["file"]) != 1 {
			http.Error(w, "file required", 400)
			return
		}
		if _, err = u.Files["file"][0].SaveTo(dir, "document.txt"); err != nil {
			http.Error(w, "save failed", 500)
			return
		}
		w.WriteHeader(201)
	}))
	token, err := a.TokenSigner.Sign("uploader", time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		body   string
		status int
	}{{"persisted document", 201}, {"<html><script>alert(1)</script></html>", 415}} {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		header := make(textproto.MIMEHeader)
		header.Set("Content-Disposition", `form-data; name="file"; filename="document.txt"`)
		header.Set("Content-Type", "text/plain")
		part, err := writer.CreatePart(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(part, tc.body); err != nil {
			t.Fatal(err)
		}
		if err = writer.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/api/upload", &body)
		r.Header.Set("Content-Type", writer.FormDataContentType())
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("upload status=%d body=%s", w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, httptest.NewRequest("GET", "/files/document.txt", nil))
	if w.Code != 200 || w.Body.String() != "persisted document" {
		t.Fatalf("retrieval after rejected overwrite: %d %q", w.Code, w.Body.String())
	}
}

func auditCore(t *testing.T, dir string, exts ...core.Extension) *core.App {
	t.Helper()
	cfg := config.New()
	cfg.Set("APP_SECRET", "rawgo-audit-disposable-secret-2026")
	a, err := core.New(core.Options{Config: cfg, DataDir: dir, LogWriter: io.Discard, Extensions: exts})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = a.Shutdown(ctx)
	})
	return a
}

func TestAuditCoreTenantHeaderMustMatchTrustedIdentity(t *testing.T) {
	a := auditCore(t, t.TempDir())
	a.Router.Get("/tenant", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, store.CurrentTenantID(r.Context()))
	}))
	for _, tc := range []struct {
		name, principalTenant, requested string
		status                           int
		body                             string
	}{
		{"spoof", "alpha", "beta", 403, ""},
		{"anonymous", "", "beta", 403, ""},
		{"default-is-a-tenant", "default", "beta", 403, ""},
		{"matching", "alpha", "alpha", 200, "alpha"},
		{"principal-default", "alpha", "", 200, "alpha"},
		{"unscoped", "", "", 200, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/tenant", nil)
			if tc.principalTenant != "" {
				r = r.WithContext(security.WithPrincipal(r.Context(), &security.Principal{ID: "alice", Attributes: map[string]string{"tenant_id": tc.principalTenant}}))
			}
			r.Header.Set("X-Tenant-ID", tc.requested)
			w := httptest.NewRecorder()
			a.Handler().ServeHTTP(w, r)
			if w.Code != tc.status || (tc.status == 200 && w.Body.String() != tc.body) {
				t.Fatalf("status=%d body=%q; want %d %q", w.Code, w.Body.String(), tc.status, tc.body)
			}
		})
	}
}

func TestAuditCoreUnverifiedHeadersDoNotBypassCSRF(t *testing.T) {
	a := auditCore(t, t.TempDir())
	a.Router.Post("/api/write", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	for _, header := range []string{"Authorization", "X-Requested-With"} {
		t.Run(header, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/api/write", nil)
			r.Header.Set(header, "Bearer invalid")
			w := httptest.NewRecorder()
			a.Handler().ServeHTTP(w, r)
			if w.Code != 403 {
				t.Fatalf("unverified %s bypassed CSRF: %d", header, w.Code)
			}
		})
	}
	token, err := a.TokenSigner.Sign("alice", time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/api/write", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	if w.Code != 204 {
		t.Fatalf("verified bearer API request rejected: %d %s", w.Code, w.Body.String())
	}
}

func TestAuditCoreShutdownWaitHonorsContext(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	ext := &auditExtension{start: func(context.Context) error { close(entered); <-release; return nil }}
	a := auditCore(t, t.TempDir(), ext)
	done := make(chan error, 1)
	go func() { done <- a.Start(context.Background()) }()
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := a.Shutdown(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("shutdown during startup: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := a.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := a.Start(context.Background()); err == nil {
		t.Fatal("stopped app restarted")
	}
	if err := a.Use(&auditExtension{}); err == nil {
		t.Fatal("extension attached after shutdown")
	}
}

func TestAuditCoreDrainsOperationsBeforeClosingExtensions(t *testing.T) {
	entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	finished, extensionClosed := make(chan struct{}), make(chan struct{})
	ext := &auditExtension{
		start: func(context.Context) error { return nil },
		stop: func(context.Context) error {
			select {
			case <-finished:
			default:
				t.Error("extension closed while its operation was still running")
			}
			close(extensionClosed)
			return nil
		},
	}
	a := auditCore(t, t.TempDir(), ext)
	a.RegisterOperation("audit.block", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		close(entered)
		<-ctx.Done()
		close(canceled)
		<-release
		close(finished)
		return nil, ctx.Err()
	})
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Queue.Enqueue(context.Background(), queue.Job{Type: "core.operation", Payload: map[string]string{"operation": "audit.block"}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not start")
	}
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		done <- a.Shutdown(ctx)
	}()
	<-canceled
	select {
	case <-extensionClosed:
		t.Error("shutdown released a service before draining its consumer")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAuditCoreInitializesExtensionsBeforeConsumingQueuedWork(t *testing.T) {
	initializing, allowStart, executed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var ready atomic.Bool
	a := auditCore(t, t.TempDir(), &auditExtension{start: func(context.Context) error {
		close(initializing)
		<-allowStart
		ready.Store(true)
		return nil
	}})
	a.RegisterOperation("audit.startup", func(context.Context, *core.App, map[string]any) (any, error) {
		if !ready.Load() {
			t.Error("queued operation ran before extension initialization")
		}
		close(executed)
		return nil, nil
	})
	if _, err := a.Queue.Enqueue(context.Background(), queue.Job{Type: "core.operation", Payload: map[string]string{"operation": "audit.startup"}}); err != nil {
		t.Fatal(err)
	}
	started := make(chan error, 1)
	go func() { started <- a.Start(context.Background()) }()
	<-initializing
	select {
	case <-executed:
		t.Error("consumer started before its resource provider")
	case <-time.After(20 * time.Millisecond):
	}
	close(allowStart)
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	select {
	case <-executed:
	case <-time.After(3 * time.Second):
		t.Fatal("queued work did not run after startup")
	}
}

type auditExtension struct {
	attach func(*core.App) error
	start  func(context.Context) error
	stop   func(context.Context) error
}

func (*auditExtension) Name() string                    { return "audit" }
func (*auditExtension) Primitives() []core.PrimitiveRef { return nil }
func (e *auditExtension) Attach(a *core.App) error {
	if e.attach != nil {
		return e.attach(a)
	}
	return nil
}
func (e *auditExtension) Start(ctx context.Context) error { return e.start(ctx) }
func (e *auditExtension) Shutdown(ctx context.Context) error {
	if e.stop != nil {
		return e.stop(ctx)
	}
	return nil
}

func TestAuditCoreFailedAttachIsTerminalAndCleansPartialExtension(t *testing.T) {
	dir := t.TempDir()
	a := auditCore(t, dir)
	want, cleanupErr := errors.New("attach failed"), errors.New("attach cleanup report")
	var cleaned atomic.Int32
	err := a.Use(&auditExtension{
		attach: func(*core.App) error { return want },
		stop: func(ctx context.Context) error {
			cleaned.Add(1)
			if ctx.Err() != nil {
				t.Error("canceled attachment cleanup")
			}
			return cleanupErr
		},
	})
	if !errors.Is(err, want) || !errors.Is(err, cleanupErr) || cleaned.Load() != 1 {
		t.Fatalf("lost attach failure or cleanup: err=%v cleanup calls=%d", err, cleaned.Load())
	}
	if err := a.Start(context.Background()); err == nil {
		t.Fatal("partially attached application started")
	}
	if err := a.DB.Ping(context.Background()); err == nil {
		t.Fatal("store remains open after failed attachment")
	}
	_ = auditCore(t, dir)
}

func TestAuditCoreFailedStartReleasesResources(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	want := errors.New("extension failed after partial initialization")
	cleanupErr := errors.New("extension cleanup report")
	var stopped atomic.Int32
	ext := &auditExtension{
		start: func(context.Context) error { cancel(); return want },
		stop: func(ctx context.Context) error {
			stopped.Add(1)
			if ctx.Err() != nil {
				t.Error("rollback received canceled context")
			}
			return cleanupErr
		},
	}
	a := auditCore(t, dir, ext)
	err := a.Start(ctx)
	if !errors.Is(err, want) {
		t.Fatalf("lost startup error: %v", err)
	}
	if stopped.Load() != 1 {
		t.Errorf("failed extension cleanup calls=%d", stopped.Load())
	}
	if !errors.Is(err, cleanupErr) {
		t.Errorf("lost rollback error: %v", err)
	}
	if err := a.DB.Ping(context.Background()); err == nil {
		t.Error("store remains open after failed startup")
	}
	// Opening another app on the same directory proves both DB and queue locks were released.
	if stopped.Load() == 1 {
		_ = auditCore(t, dir)
	}
}

func TestAuditCoreSerializesStartup(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var calls atomic.Int32
	ext := &auditExtension{start: func(context.Context) error { calls.Add(1); entered <- struct{}{}; <-release; return nil }}
	a := auditCore(t, t.TempDir(), ext)
	done := make(chan error, 2)
	go func() { done <- a.Start(context.Background()) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("first startup stalled")
	}
	go func() { done <- a.Start(context.Background()) }()
	select {
	case <-entered:
		t.Error("concurrent Start entered extension twice")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("startup did not complete")
		}
	}
	if calls.Load() != 1 {
		t.Errorf("startup calls=%d", calls.Load())
	}
}
