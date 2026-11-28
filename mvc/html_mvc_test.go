package mvc_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/html"
)

func TestHTMLMVCIntegration(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo HTML MVC Test")
	cfg.Set("APP_ENV", "test")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}

	// 1. Verify rawgo-html is listed in IntegratedPrimitives()
	found := false
	for _, p := range mvc.IntegratedPrimitives() {
		if p.Name == "html" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/html" && p.Version == "v0.1.1" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("github.com/ericsonweah/rawgo/primitives/html v0.1.0 not found in mvc.IntegratedPrimitives()")
	}

	// 2. Verify app.RenderHTML + CSRFHiddenInput + View Template {{ renderHTML ... }} interoperability
	if err := app.Views.RegisterPage("mvc_html_page", `<div class="mvc-view">{{ renderHTML .Widget }}</div>`); err != nil {
		t.Fatalf("RegisterPage failed: %v", err)
	}

	app.Router.Get("/html-doc", func(w http.ResponseWriter, r *http.Request) {
		doc := html.Document(
			html.DocumentConfig{
				Lang:  "en",
				Title: "MVC HTML Page",
			},
			html.Main(
				html.H1(html.Text("Composed via RawGo MVC")),
				html.Form(
					html.Method("POST"),
					html.Action("/submit"),
					app.CSRFHiddenInput(r),
					html.FormField(html.FieldConfig{
						Name:     "project",
						Label:    "Project Name",
						Required: true,
					}),
				),
			),
		)
		if err := app.RenderHTML(w, r, http.StatusOK, doc); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})

	app.Router.Get("/html-view-bridge", func(w http.ResponseWriter, r *http.Request) {
		widget := html.AlertBanner("warning", "Maintenance Window", "Scheduled upgrade at 02:00 UTC.")
		_ = app.Views.Render(w, r, http.StatusOK, "mvc_html_page", map[string]any{
			"Widget": widget,
		})
	})

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/html-doc")
	if err != nil {
		t.Fatalf("GET /html-doc failed: %v", err)
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(resp.Body)
	body := string(bodyBytes)
	if !strings.Contains(body, "<h1>Composed via RawGo MVC</h1>") || !strings.Contains(body, `name="_csrf"`) {
		t.Fatalf("unexpected /html-doc response:\n%s", body)
	}

	bridgeResp, err := http.Get(srv.URL + "/html-view-bridge")
	if err != nil {
		t.Fatalf("GET /html-view-bridge failed: %v", err)
	}
	defer bridgeResp.Body.Close()
	bridgeBytes, _ := io.ReadAll(bridgeResp.Body)
	bridgeBody := string(bridgeBytes)
	if !strings.Contains(bridgeBody, `<div class="mvc-view"><div class="alert alert-warning" role="alert">`) {
		t.Fatalf("unexpected /html-view-bridge response:\n%s", bridgeBody)
	}

	// 3. Verify reusable MVC operations ("html.sanitize_fragment" & "html.render_alert")
	sanitizedAny, err := app.ExecuteOperation(context.Background(), "html.sanitize_fragment", map[string]any{
		"html": `<p>Clean <b>HTML</b><script>evil()</script></p>`,
	})
	if err != nil {
		t.Fatalf("ExecuteOperation html.sanitize_fragment failed: %v", err)
	}
	if sanitizedAny.(string) != `<p>Clean <b>HTML</b></p>` {
		t.Fatalf("unexpected sanitized output: %v", sanitizedAny)
	}
}
