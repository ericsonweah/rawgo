package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/mvc/packs/protocol"
	"github.com/ericsonweah/rawgo/primitives/config"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
)

func cmdWebhooks(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "sign", "webhook-sign":
			return rawhttp.RunCLI(append([]string{"webhook-sign"}, args[1:]...), stdout, stderr)
		case "verify", "webhook-verify":
			return rawhttp.RunCLI(append([]string{"webhook-verify"}, args[1:]...), stdout, stderr)
		case "self-test":
			return runMVCWebhooksAndReliableHTTPSelfTest(args[1:], stdout, stderr)
		}
	}

	fs := flag.NewFlagSet("webhooks", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run end-to-end Standard Webhooks, WAL Idempotency-Key & TUS 1.0.0 self-test")
	jsonOut := fs.Bool("json", false, "Emit JSON self-test summary")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *selfTest {
		var forward []string
		if *jsonOut {
			forward = append(forward, "--json")
		}
		return runMVCWebhooksAndReliableHTTPSelfTest(forward, stdout, stderr)
	}

	fmt.Fprintln(stderr, `Usage:
  rawgo webhooks --self-test [--json]
  rawgo webhooks sign --secret <whsec_...> [--id <msg_...>] [--payload <json>] [--json]
  rawgo webhooks verify --secret <whsec_...> --id <msg_...> --timestamp <sec> --signature <sig> --payload <json>`)
	return 2
}

func runMVCWebhooksAndReliableHTTPSelfTest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("webhooks self-test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "Emit JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	tmpDir, err := os.MkdirTemp("", "rawgo-webhooks-selftest-*")
	if err != nil {
		fmt.Fprintf(stderr, "rawgo webhooks: temp dir failed: %v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	whSecret := "whsec_" + base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	pack := protocol.New(protocol.Options{
		WebhookSecrets:       []string{whSecret},
		WebhookAllowLoopback: true,
	})
	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-webhooks-selftest")
	cfg.Set("APP_SECRET", "rawgo-webhooks-selftest-secret-0123456789")

	app, err := core.New(core.Options{
		Config:     cfg,
		DataDir:    tmpDir,
		Extensions: []core.Extension{pack},
	})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo webhooks: core.New failed: %v\n", err)
		return 1
	}
	defer func() { _ = app.Shutdown(context.Background()) }()
	app.DelegateCSRFForPrefix("/v1/")

	// 1. Idempotency-Key check
	calls := 0
	app.Router.Handle(http.MethodPost, "/v1/payments", pack.IdempotencyMiddleware(true)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]int{"calls": calls})
	})))
	for i := 0; i < 2; i++ {
		r := httptest.NewRequest(http.MethodPost, "/v1/payments", strings.NewReader(`{"cents":2500}`))
		r.Header.Set(rawhttp.HeaderIdempotencyKey, "idem-cli-test")
		rr := httptest.NewRecorder()
		app.Handler().ServeHTTP(rr, r)
		if rr.Code != http.StatusCreated {
			fmt.Fprintf(stderr, "rawgo webhooks: idempotency status %d\n", rr.Code)
			return 1
		}
	}
	if calls != 1 {
		fmt.Fprintf(stderr, "rawgo webhooks: expected 1 execution, got %d\n", calls)
		return 1
	}

	// 2. Standard Webhooks loopback delivery + signature verification
	verifier, _ := rawhttp.NewWebhookVerifier(rawhttp.WebhookVerifierConfig{Secrets: []string{whSecret}})
	app.Router.Handle(http.MethodPost, "/v1/hook", verifier.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()

	delivOut, err := app.ExecuteOperation(context.Background(), "protocol.webhooks.deliver", map[string]any{
		"id":         "msg_selftest_99",
		"target_url": srv.URL + "/v1/hook",
		"payload":    `{"status":"paid"}`,
	})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo webhooks: deliver error: %v\n", err)
		return 1
	}
	delivRes := delivOut.(rawhttp.WebhookDeliveryResult)
	if !delivRes.Delivered {
		fmt.Fprintf(stderr, "rawgo webhooks: delivery failed: %+v\n", delivRes)
		return 1
	}

	// 3. TUS 1.0.0 resumable upload check
	data := []byte("selftest-tus-stream")
	reqCreate := httptest.NewRequest(http.MethodPost, "/_packs/protocol/uploads", nil)
	reqCreate.Header.Set(rawhttp.HeaderTusResumable, rawhttp.TusProtocolVersion)
	reqCreate.Header.Set(rawhttp.HeaderUploadLength, strconv.Itoa(len(data)))
	recCreate := httptest.NewRecorder()
	app.Handler().ServeHTTP(recCreate, reqCreate)
	loc := recCreate.Header().Get("Location")
	sum := sha256.Sum256(data)
	reqPatch := httptest.NewRequest(http.MethodPatch, loc, bytes.NewReader(data))
	reqPatch.Header.Set(rawhttp.HeaderTusResumable, rawhttp.TusProtocolVersion)
	reqPatch.Header.Set("Content-Type", rawhttp.MediaTypeTusOffsetStream)
	reqPatch.Header.Set(rawhttp.HeaderUploadOffset, "0")
	reqPatch.Header.Set(rawhttp.HeaderUploadChecksum, "sha256 "+base64.StdEncoding.EncodeToString(sum[:]))
	recPatch := httptest.NewRecorder()
	app.Handler().ServeHTTP(recPatch, reqPatch)
	if recPatch.Code != http.StatusNoContent {
		fmt.Fprintf(stderr, "rawgo webhooks: TUS PATCH failed with %d\n", recPatch.Code)
		return 1
	}

	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"ok":                        true,
			"idempotency_wal_verified":  true,
			"standard_webhooks_verified": true,
			"tus_1_0_0_verified":        true,
			"tus_uploaded_bytes":        len(data),
		})
		return 0
	}
	fmt.Fprintf(stdout, "rawgo webhooks self-test: PASS (Standard Webhooks v1, WAL Idempotency-Key, TUS %s)\n", rawhttp.TusProtocolVersion)
	return 0
}
