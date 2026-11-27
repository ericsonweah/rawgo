package mvc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/cicd"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/security"
)

func TestMVCCICDIntegrationPipelineDeploymentsAndDashboard(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "RawGo CICD MVC Test",
		"APP_SECRET": "mvc-cicd-integration-secret-key-32bytes",
		"DATA_DIR":   t.TempDir(),
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	app, err := mvc.New(mvc.Options{
		Config: cfg,
		PrincipalResolver: func(ctx context.Context, userID string) (*security.Principal, error) {
			return &security.Principal{ID: userID, Username: "ops-admin", Roles: []string{"admin"}}, nil
		},
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.Shutdown(ctx)

	// 1. Register action and execute pipeline through app.TriggerPipeline
	app.CICD.RegisterAction("verify_code", func(ctx context.Context, tc *cicd.TaskExecutionContext) error {
		tc.Logf("Verified commit=%s with secret=%s", tc.Params["commit"], tc.Env["CI_TOKEN"])
		return nil
	})
	spec := cicd.PipelineSpec{
		ID:   "mvc-ci-verify",
		Name: "MVC CI Verify",
		Tasks: []cicd.TaskSpec{
			{ID: "verify", Action: "verify_code"},
		},
	}

	run, err := app.TriggerPipeline(ctx, spec, cicd.RunOptions{
		RunID:     "mvc-run-1",
		Branch:    "main",
		CommitSHA: "f00d1234",
		Params:    map[string]string{"commit": "f00d1234"},
		Secrets:   map[string]string{"CI_TOKEN": "secret_ci_token_val"},
	})
	if err != nil || run.Status != cicd.StatusSucceeded {
		t.Fatalf("TriggerPipeline failed: err=%v, run=%+v", err, run)
	}
	if strings.Contains(run.TaskResults["verify"].Output, "secret_ci_token_val") {
		t.Fatalf("CI_TOKEN leaked in task output: %s", run.TaskResults["verify"].Output)
	}

	// 2. Execute reusable operation "cicd.deploy"
	depRes, err := app.ExecuteOperation(ctx, "cicd.deploy", map[string]any{
		"environment": "staging",
		"version":     "v2.1.0",
		"strategy":    cicd.StrategyCanary,
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(cicd.deploy): %v", err)
	}
	relRec := depRes.(*cicd.ReleaseRecord)
	if relRec.Status != cicd.StatusSucceeded || app.CICD.Deployments.ActiveVersion("staging") != "v2.1.0" {
		t.Fatalf("unexpected deployment record: %+v", relRec)
	}

	// 3. Verify authenticated GET /_cicd route on app.Router
	tok, err := app.TokenSigner.Sign("admin-1", time.Hour, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/_cicd", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "mvc-run-1") {
		t.Fatalf("GET /_cicd status=%d body=%s", rec.Code, rec.Body.String())
	}
}
