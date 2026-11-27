package mvc

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
	rawmime "github.com/ericsonweah/rawgo/primitives/mime"
)

func TestMIMEMVC_CompositionParityAndOperations(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGoMIMETest")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")

	app, err := New(Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	t.Cleanup(func() {
		_ = app.Shutdown(context.Background())
	})

	// 1. Verify github.com/ericsonweah/rawgo/primitives/mime is recorded in IntegratedPrimitives()
	foundMIME := false
	for _, p := range IntegratedPrimitives() {
		if p.Name == "mime" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/mime" && p.Version == rawmime.Version {
			foundMIME = true
			break
		}
	}
	if !foundMIME {
		t.Fatalf("expected github.com/ericsonweah/rawgo/primitives/mime in IntegratedPrimitives()")
	}

	// 2. Verify app.MIMERegistry is isolated from rawmime.DefaultRegistry()
	if err := app.MIMERegistry.Register(rawmime.MetadataEntry{
		Essence:    "application/vnd.rawgo.mvc-manifest+json",
		Extensions: []string{".rgmvc"},
		Category:   rawmime.CategoryData,
	}); err != nil {
		t.Fatalf("MIMERegistry.Register failed: %v", err)
	}
	if _, _, ok := rawmime.DefaultRegistry().LookupExtension(".rgmvc"); ok {
		t.Fatalf("app.MIMERegistry custom registration leaked into rawmime.DefaultRegistry()")
	}

	// 3. Verify HTTP controller negotiation via app.NegotiateResponse
	offers := []rawmime.Offer{
		{MediaType: "text/html; charset=utf-8"},
		{MediaType: "application/json"},
		{MediaType: "application/problem+json"},
	}
	req := httptest.NewRequest(http.MethodGet, "/api/reports", nil)
	req.Header.Set("Accept", "text/html;q=0, application/json;q=0.9, application/problem+json;q=0.95, */*;q=0.5")
	rec := httptest.NewRecorder()
	negRes, err := app.NegotiateResponse(rec, req, offers, &rawmime.ContentDisposition{
		Type:     "inline",
		Filename: "report.problem.json",
	})
	if err != nil {
		t.Fatalf("app.NegotiateResponse failed: %v", err)
	}
	if negRes.SelectedMediaType.Essence() != "application/problem+json" {
		t.Fatalf("expected application/problem+json, got %s", negRes.SelectedMediaType.Essence())
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(rec.Header().Get("Vary"), "Accept") {
		t.Fatalf("expected nosniff and Vary: Accept headers, got %+v", rec.Header())
	}

	// 4. Verify non-destructive upload inspection & spoof rejection via app.InspectAndAuthorizeUpload
	pngBytes := []byte("\x89PNG\r\n\x1a\nmvc-upload-bytes")
	id, dec, replay, err := app.InspectAndAuthorizeUpload(bytes.NewReader(pngBytes), "badge.png", "image/png", "image/png")
	if err != nil || !dec.Allowed || id.ResolvedType.Essence() != "image/png" {
		t.Fatalf("InspectAndAuthorizeUpload valid PNG failed: id=%+v dec=%+v err=%v", id, dec, err)
	}
	replayed, _ := io.ReadAll(replay)
	if !bytes.Equal(replayed, pngBytes) {
		t.Fatalf("replay bytes mismatch")
	}

	// Disguised ELF upload claiming to be image/png must be rejected with ErrTypeConflict
	_, _, _, err = app.InspectAndAuthorizeUpload(bytes.NewReader([]byte("\x7fELF\x02\x01\x01\x00bad")), "badge.png", "image/png", "image/png")
	if !errors.Is(err, rawmime.ErrTypeConflict) {
		t.Fatalf("expected ErrTypeConflict for disguised ELF upload, got %v", err)
	}

	// 5. Verify reusable MVC operations ("mime.identify", "mime.negotiate", "mime.compose_envelope")
	opID, err := app.ExecuteOperation(context.Background(), "mime.identify", map[string]any{
		"content":       `{"ok":true}`,
		"declared_type": "application/vnd.rawgo.mvc-manifest+json",
		"filename":      "manifest.rgmvc",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation mime.identify failed: %v", err)
	}
	idVal := opID.(rawmime.IdentificationResult)
	if idVal.FilenameType == nil || idVal.FilenameType.Essence() != "application/vnd.rawgo.mvc-manifest+json" {
		t.Fatalf("expected custom .rgmvc extension resolved in mime.identify operation, got %+v", idVal)
	}

	opEnv, err := app.ExecuteOperation(context.Background(), "mime.compose_envelope", map[string]any{
		"text":            "MVC plain text",
		"html":            "<p>MVC HTML</p>",
		"boundary_prefix": "mvc-op",
	})
	if err != nil {
		t.Fatalf("ExecuteOperation mime.compose_envelope failed: %v", err)
	}
	envMap := opEnv.(map[string]string)
	parsedBody, err := rawmime.ReadMIMEBody(context.Background(), strings.NewReader(envMap["body"]), envMap["content_type"], envMap["content_transfer_encoding"])
	if err != nil || parsedBody.TextBody != "MVC plain text" || parsedBody.HTMLBody != "<p>MVC HTML</p>" {
		t.Fatalf("unexpected parsed MIME body from MVC operation: %+v err=%v", parsedBody, err)
	}
}
