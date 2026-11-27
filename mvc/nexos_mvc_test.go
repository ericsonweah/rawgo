package mvc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/nexosjs"
)

func TestMVCNexosJSIntegration(t *testing.T) {
	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "nexos-mvc-test",
		"APP_SECRET": "nexos-mvc-secret-canary-value-12345",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	if app.Nexos == nil {
		t.Fatal("expected app.Nexos to be initialized")
	}

	// Verify nexosjs is listed in IntegratedPrimitives()
	found := false
	for _, p := range mvc.IntegratedPrimitives() {
		if p.Name == "nexosjs" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/nexosjs" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected nexosjs in mvc.IntegratedPrimitives()")
	}

	// 1. Exercise reusable operation nexos.render
	renderOut, err := app.ExecuteOperation(context.Background(), "nexos.render", map[string]any{"path": "/_nexos/app"})
	if err != nil {
		t.Fatalf("nexos.render operation failed: %v", err)
	}
	docRes, ok := renderOut.(*nexosjs.RenderDocumentResult)
	if !ok || docRes.Status != http.StatusOK || !strings.Contains(docRes.HTML, "nexos-mvc-test") {
		t.Fatalf("unexpected nexos.render output: %+v", renderOut)
	}

	// 2. Exercise HTTP routes /_nexos/app, /_nexos/static, /_nexos/stream, /_nexos/client, /_nexos/studio
	ts := httptest.NewServer(app.Router)
	defer ts.Close()

	studioTok, err := app.TokenSigner.Sign("nexos-operator", 3600*1e9, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}

	for _, tc := range []struct {
		path   string
		substr string
		auth   bool
	}{
		{"/_nexos/app", `data-nexos-island="mvc-status-island"`, false},
		{"/_nexos/static", `data-nexos-static="true"`, false},
		{"/_nexos/stream", `data-nexos-stream-chunk="chunk-1"`, false},
		{"/_nexos/client", `data-nexos-client-root="true"`, false},
		{"/_nexos/studio?area=overview", `"kind":"nexos.aggregate-studio"`, true},
	} {
		req, err := http.NewRequest(http.MethodGet, ts.URL+tc.path, nil)
		if err != nil {
			t.Fatalf("NewRequest %s failed: %v", tc.path, err)
		}
		if tc.auth {
			req.Header.Set("Authorization", "Bearer "+studioTok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s failed: %v", tc.path, err)
		}
		var b strings.Builder
		buf := make([]byte, 4096)
		for {
			n, rErr := resp.Body.Read(buf)
			if n > 0 {
				b.Write(buf[:n])
			}
			if rErr != nil {
				break
			}
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(b.String(), tc.substr) {
			t.Fatalf("GET %s status=%d, expected substring %q in body:\n%s", tc.path, resp.StatusCode, tc.substr, b.String())
		}
	}

	// 3. Exercise nexos.recovery.advance and nexos.release.evaluate operations
	recOut, err := app.ExecuteOperation(context.Background(), "nexos.recovery.advance", map[string]any{
		"epoch":  "r1-49-mvc-rewound",
		"reason": "mvc-test-rewind",
	})
	if err != nil {
		t.Fatalf("nexos.recovery.advance failed: %v", err)
	}
	recMap, _ := recOut.(map[string]any)
	gen, _ := recMap["generation"].(nexosjs.RecoveryGeneration)
	if gen.Epoch != "r1-49-mvc-rewound" {
		t.Fatalf("expected epoch r1-49-mvc-rewound, got %+v", gen)
	}

	relOut, err := app.ExecuteOperation(context.Background(), "nexos.release.evaluate", nil)
	if err != nil {
		t.Fatalf("nexos.release.evaluate failed: %v", err)
	}
	relMap, _ := relOut.(map[string]any)
	tech, _ := relMap["technical"].(map[string]any)
	if tech["status"] != "PRIVATE_RC_READY" {
		t.Fatalf("expected technical status PRIVATE_RC_READY, got %+v", tech)
	}
}
