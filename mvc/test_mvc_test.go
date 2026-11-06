package mvc_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"rawgo.local/mvc"
	"rawgo.local/mvc/testkit"
	rawtest "rawgo.local/primitives/test"
)

func TestMVCTestPrimitiveIntegrationAndBackwardCompat(t *testing.T) {
	harness := mvc.NewTestHarness(t, mvc.Options{}, true)
	app := harness.App

	app.Router.Get("/test-demo/ping", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"mode":"mvc"}`))
	})

	// 1. Direct rawgo.local/primitives/test HandlerClient and LoopbackClient via TestHarness
	resInProc := harness.HandlerClient.GetJSON("/test-demo/ping").RequireStatus(http.StatusOK)
	rawtest.RequireTrue(t, resInProc.AssertJSONPath("ok", true))
	rawtest.RequireTrue(t, resInProc.AssertJSONPath("mode", "mvc"))

	resLoopback := harness.LoopbackClient.GetJSON("/test-demo/ping").RequireStatus(http.StatusOK)
	rawtest.RequireTrue(t, resLoopback.AssertJSONPath("ok", true))

	// 2. Backward-compatible mvc/testkit.Client delegates to the same rawgo-test HTTPClient
	legacyClient := testkit.NewClient(t, app)
	rawtest.RequireNotNil(t, legacyClient.Underlying())
	legacyRes := legacyClient.GetJSON("/test-demo/ping")
	rawtest.RequireEqual(t, legacyRes.Code, http.StatusOK)
	rawtest.RequireTrue(t, legacyRes.Raw.AssertJSONPath("mode", "mvc"))

	// 3. Reusable MVC operation test.parse_json_report
	stream := strings.Join([]string{
		`{"Action":"start","Package":"rawgo.local/mvc"}`,
		`{"Action":"run","Package":"rawgo.local/mvc","Test":"TestSample"}`,
		`{"Action":"pass","Package":"rawgo.local/mvc","Test":"TestSample","Elapsed":0.002}`,
		`{"Action":"pass","Package":"rawgo.local/mvc","Elapsed":0.003}`,
	}, "\n")
	opOut, err := app.ExecuteOperation(context.Background(), "test.parse_json_report", map[string]any{
		"stream":    stream,
		"exit_code": 0,
	})
	rawtest.RequireNoError(t, err)
	rep, ok := opOut.(*rawtest.SuiteReport)
	rawtest.RequireTrue(t, ok)
	rawtest.RequireTrue(t, rep.OverallPassed)
	rawtest.RequireEqual(t, rep.PassedTests, 1)
}
