package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestV020StructuredToolOutputsValidationAndFallback(t *testing.T) {
	srv := NewServer(ServerConfig{
		Name:    "structured-srv",
		Version: Version,
	})

	outSchema := &Schema{
		Type: "object",
		Properties: map[string]*Schema{
			"status": {Type: "string", Enum: []any{"ok", "degraded"}},
			"score":  {Type: "number", Minimum: Float64(0), Maximum: Float64(1)},
			"items":  {Type: "array", Items: &Schema{Type: "string"}},
		},
		Required:             []string{"status", "score"},
		AdditionalProperties: false,
	}

	err := srv.RegisterTool(Tool{
		Name:         "analyze_cluster",
		Description:  "Returns MCP 2025-06-18 structured telemetry",
		InputSchema:  &Schema{Type: "object", Properties: map[string]*Schema{"mode": {Type: "string"}}},
		OutputSchema: outSchema,
	}, func(_ context.Context, _ *CallContext, args map[string]any) (*CallToolResult, error) {
		mode, _ := args["mode"].(string)
		switch mode {
		case "valid_no_text":
			// Omit Content explicitly: server must auto-populate TextContent JSON fallback!
			return &CallToolResult{
				StructuredContent: map[string]any{
					"status": "ok",
					"score":  0.98,
					"items":  []string{"n1", "n2"},
				},
			}, nil
		case "invalid_enum":
			return &CallToolResult{
				StructuredContent: map[string]any{
					"status": "unknown-enum",
					"score":  0.5,
				},
			}, nil
		case "missing_structured":
			return NewTextResult("plain text without structuredContent"), nil
		case "business_error":
			return NewErrorResult("cluster unreachable"), nil
		default:
			return NewStructuredResult(map[string]any{
				"status": "degraded",
				"score":  0.42,
			})
		}
	})
	if err != nil {
		t.Fatalf("RegisterTool failed: %v", err)
	}

	client, cleanup := startMemoryPair(t, srv, ClientConfig{})
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if got := client.NegotiatedProtocolVersion(); got != ProtocolVersion20250618 {
		t.Fatalf("expected default negotiated protocol version %q, got %q", ProtocolVersion20250618, got)
	}

	tools, err := client.ListAllTools(ctx)
	if err != nil || len(tools) != 1 || tools[0].OutputSchema == nil {
		t.Fatalf("expected outputSchema advertised in tools/list, got %+v err=%v", tools, err)
	}

	// 1. Valid structuredContent with omitted Content -> auto-validated + TextContent fallback populated!
	res, err := client.CallTool(ctx, "analyze_cluster", map[string]any{"mode": "valid_no_text"})
	if err != nil {
		t.Fatalf("valid_no_text CallTool failed: %v", err)
	}
	if res.StructuredContent == nil {
		t.Fatalf("expected non-nil StructuredContent")
	}
	fallbackTxt := FirstText(res)
	if !strings.Contains(fallbackTxt, `"status":"ok"`) {
		t.Fatalf("expected JSON TextContent fallback for backwards compatibility, got %q", fallbackTxt)
	}

	// 2. Invalid structuredContent violating OutputSchema -> rejected before returning CallToolResult!
	if _, err := client.CallTool(ctx, "analyze_cluster", map[string]any{"mode": "invalid_enum"}); err == nil {
		t.Fatalf("expected invalid structuredContent to fail OutputSchema validation")
	} else {
		var rpcErr *Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != CodeInternalError {
			t.Fatalf("expected CodeInternalError on OutputSchema violation, got %v", err)
		}
	}

	// 3. Tool declaring OutputSchema returning nil StructuredContent on non-error -> rejected!
	if _, err := client.CallTool(ctx, "analyze_cluster", map[string]any{"mode": "missing_structured"}); err == nil {
		t.Fatalf("expected missing structuredContent error when OutputSchema is declared")
	}

	// 4. Business error (IsError: true) bypasses OutputSchema validation per MCP 2025-06-18.
	errRes, err := client.CallTool(ctx, "analyze_cluster", map[string]any{"mode": "business_error"})
	if err != nil || !errRes.IsError {
		t.Fatalf("expected IsError=true result without protocol error, got res=%+v err=%v", errRes, err)
	}
}

func TestV020BidirectionalElicitationSamplingAndRootsAcrossAllTransports(t *testing.T) {
	approvalSchema := &Schema{
		Type: "object",
		Properties: map[string]*Schema{
			"environment": {Type: "string", Enum: []any{"staging", "prod"}},
			"replicas":    {Type: "integer", Minimum: Float64(1), Maximum: Float64(16)},
			"confirm":     {Type: "boolean"},
		},
		Required:             []string{"environment", "replicas", "confirm"},
		AdditionalProperties: false,
	}

	buildServer := func(t *testing.T) *Server {
		t.Helper()
		srv := NewServer(ServerConfig{Name: "elicit-srv", Version: Version})
		err := RegisterTypedTool(srv, ToolSpec{
			Name:        "deploy_workflow",
			Description: "Interactive deployment using elicitation/create, roots/list, and sampling/createMessage",
		}, func(ctx context.Context, _ *CallContext, in struct {
			Scenario string `json:"scenario" mcp:"required"`
		}) (map[string]any, error) {
			// Exercise package-level context helpers (Elicit, ListRoots, CreateSamplingMessage).
			roots, err := ListRoots(ctx)
			if err != nil {
				return nil, err
			}
			elicitRes, err := Elicit(ctx, ElicitationRequest{
				Message:         "Approve deployment parameters:" + in.Scenario,
				RequestedSchema: approvalSchema,
			})
			if err != nil {
				return nil, err
			}
			if elicitRes.Action != ElicitationAccept {
				return map[string]any{
					"action": string(elicitRes.Action),
					"roots":  len(roots),
				}, nil
			}
			sampled, err := CreateSamplingMessage(ctx, SamplingRequest{
				MaxTokens: 64,
				Messages: []SamplingMessage{
					{
						Role:    "user",
						Content: TextContent{Text: fmt.Sprintf("env=%v replicas=%v", elicitRes.Content["environment"], elicitRes.Content["replicas"])},
					},
				},
			})
			if err != nil {
				return nil, err
			}
			txt, _ := sampled.Content.(TextContent)
			return map[string]any{
				"action":  string(elicitRes.Action),
				"roots":   len(roots),
				"summary": txt.Text,
			}, nil
		})
		if err != nil {
			t.Fatalf("RegisterTypedTool failed: %v", err)
		}
		return srv
	}

	makeClientHandlers := func() (ElicitationHandler, SamplingHandler, []Root) {
		elicitFn := func(_ context.Context, req ElicitationRequest) (*ElicitationResult, error) {
			switch {
			case strings.HasSuffix(req.Message, ":accept"):
				return &ElicitationResult{
					Action: ElicitationAccept,
					Content: map[string]any{
						"environment": "staging",
						"replicas":    3,
						"confirm":     true,
					},
				}, nil
			case strings.HasSuffix(req.Message, ":decline"):
				return &ElicitationResult{Action: ElicitationDecline}, nil
			case strings.HasSuffix(req.Message, ":cancel"):
				return &ElicitationResult{Action: ElicitationCancel}, nil
			case strings.HasSuffix(req.Message, ":bad_schema"):
				return &ElicitationResult{
					Action: ElicitationAccept,
					Content: map[string]any{
						"environment": "invalid-env",
						"replicas":    999,
					},
				}, nil
			default:
				return &ElicitationResult{Action: ElicitationCancel}, nil
			}
		}
		sampleFn := func(_ context.Context, req SamplingRequest) (*SamplingResult, error) {
			tc, _ := req.Messages[0].Content.(TextContent)
			return &SamplingResult{
				Role:    "assistant",
				Model:   "rawgo-agent-v020",
				Content: TextContent{Text: "plan(" + tc.Text + ")"},
			}, nil
		}
		roots := []Root{{URI: "file:///workspace/svc", Name: "svc"}}
		return elicitFn, sampleFn, roots
	}

	verifyScenarios := func(t *testing.T, srv *Server, client *Client) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		// 1. Accept conforming to RequestedSchema + ListRoots + CreateSamplingMessage.
		accOut, err := CallTypedTool[map[string]any](ctx, client, "deploy_workflow", map[string]any{"scenario": "accept"})
		if err != nil {
			t.Fatalf("accept scenario failed: %v", err)
		}
		if accOut["action"] != "accept" || accOut["summary"] != "plan(env=staging replicas=3)" {
			t.Fatalf("unexpected accept output: %+v", accOut)
		}

		// 2. Decline response.
		decOut, err := CallTypedTool[map[string]any](ctx, client, "deploy_workflow", map[string]any{"scenario": "decline"})
		if err != nil || decOut["action"] != "decline" {
			t.Fatalf("decline scenario failed: out=%+v err=%v", decOut, err)
		}

		// 3. Cancel response.
		canOut, err := CallTypedTool[map[string]any](ctx, client, "deploy_workflow", map[string]any{"scenario": "cancel"})
		if err != nil || canOut["action"] != "cancel" {
			t.Fatalf("cancel scenario failed: out=%+v err=%v", canOut, err)
		}

		// 4. Schema-violating accept content must be rejected!
		errRes, err := client.CallTool(ctx, "deploy_workflow", map[string]any{"scenario": "bad_schema"})
		if err == nil && (errRes == nil || !errRes.IsError) {
			t.Fatalf("expected bad_schema elicitation accept to fail validation, got %+v", errRes)
		}

		// 5. Out-of-band server-initiated ElicitSession, ListSessionRoots & CreateSessionSamplingMessage!
		sids := srv.ActiveSessionIDs()
		if len(sids) != 1 {
			t.Fatalf("expected 1 active session, got %v", sids)
		}
		oobRes, err := srv.ElicitSession(ctx, sids[0], ElicitationRequest{
			Message:         "Out-of-band prompt:accept",
			RequestedSchema: approvalSchema,
		})
		if err != nil || oobRes.Action != ElicitationAccept || oobRes.Content["environment"] != "staging" {
			t.Fatalf("ElicitSession failed: res=%+v err=%v", oobRes, err)
		}
		oobRoots, err := srv.ListSessionRoots(ctx, sids[0])
		if err != nil || len(oobRoots) != 1 {
			t.Fatalf("ListSessionRoots failed: roots=%+v err=%v", oobRoots, err)
		}
		oobSample, err := srv.CreateSessionSamplingMessage(ctx, sids[0], SamplingRequest{
			MaxTokens: 32,
			Messages:  []SamplingMessage{{Role: "user", Content: TextContent{Text: "oob"}}},
		})
		if err != nil || oobSample == nil {
			t.Fatalf("CreateSessionSamplingMessage failed: %v", err)
		}
	}

	t.Run("MemoryPipe", func(t *testing.T) {
		srv := buildServer(t)
		elicitFn, sampleFn, roots := makeClientHandlers()
		client, cleanup := startMemoryPair(t, srv, ClientConfig{
			ElicitationHandler: elicitFn,
			SamplingHandler:    sampleFn,
			Roots:              roots,
		})
		defer cleanup()
		verifyScenarios(t, srv, client)
	})

	t.Run("StdioOSStylePipes", func(t *testing.T) {
		srv := buildServer(t)
		elicitFn, sampleFn, roots := makeClientHandlers()
		cToSR, cToSW := io.Pipe()
		sToCR, sToCW := io.Pipe()

		srvCtx, srvCancel := context.WithCancel(context.Background())
		srvDone := make(chan error, 1)
		go func() {
			srvDone <- ServeIO(srvCtx, srv, cToSR, sToCW)
		}()

		client, err := DialIO(context.Background(), sToCR, cToSW, ClientConfig{
			ElicitationHandler: elicitFn,
			SamplingHandler:    sampleFn,
			Roots:              roots,
		})
		if err != nil {
			srvCancel()
			_ = cToSR.Close()
			_ = cToSW.Close()
			_ = sToCR.Close()
			_ = sToCW.Close()
			t.Fatalf("DialIO over io.Pipe failed: %v", err)
		}
		defer func() {
			_ = client.Close()
			_ = cToSW.Close()
			_ = sToCW.Close()
			_ = cToSR.Close()
			_ = sToCR.Close()
			srvCancel()
			<-srvDone
		}()

		verifyScenarios(t, srv, client)
	})

	t.Run("StreamableHTTP_SSE", func(t *testing.T) {
		srv := buildServer(t)
		elicitFn, sampleFn, roots := makeClientHandlers()
		handler := NewHTTPHandler(srv, HTTPConfig{})
		httpSrv := httptest.NewServer(handler)
		defer func() {
			_ = handler.Close()
			httpSrv.Close()
		}()

		client, err := DialHTTP(context.Background(), httpSrv.URL, HTTPClientConfig{
			ElicitationHandler: elicitFn,
			SamplingHandler:    sampleFn,
			Roots:              roots,
		})
		if err != nil {
			t.Fatalf("DialHTTP failed: %v", err)
		}
		defer client.Close()

		verifyScenarios(t, srv, client)
	})

	// Also verify server-side validation catches a rogue wire client returning invalid schema on accept!
	t.Run("ServerRejectsUntrustedWireInvalidAcceptPayload", func(t *testing.T) {
		_, err := decodeAndValidateElicitationResult(approvalSchema, []byte(`{"action":"accept","content":{"environment":"prod","replicas":"not-an-int","confirm":true}}`))
		if !errors.Is(err, ErrInvalidElicitationResponse) {
			t.Fatalf("expected ErrInvalidElicitationResponse, got %v", err)
		}
		_, err = decodeAndValidateElicitationResult(approvalSchema, []byte(`{"action":"bogus"}`))
		if !errors.Is(err, ErrInvalidElicitationResponse) {
			t.Fatalf("expected ErrInvalidElicitationResponse on bogus action, got %v", err)
		}
	})
}

type blockingWriter struct {
	unblock chan struct{}
}

func (bw *blockingWriter) Write(p []byte) (int, error) {
	<-bw.unblock
	return len(p), io.ErrClosedPipe
}

func TestV020LiveResourceSubscriptionsBoundedNonBlockingAndTeardown(t *testing.T) {
	runtime.GC()
	time.Sleep(15 * time.Millisecond)
	baseGoroutines := runtime.NumGoroutine()

	srv := NewServer(ServerConfig{
		Name:                 "sub-srv",
		Version:              Version,
		SubscriberBufferSize: 4,
	})
	_ = srv.RegisterResource(Resource{
		URI:      "rawgo://metrics/cpu",
		Name:     "CPU Metrics",
		MIMEType: "application/json",
	}, func(_ context.Context, _ *CallContext, uri string) ([]ResourceContents, error) {
		return []ResourceContents{{URI: uri, Text: `{"cpu":0.42}`}}, nil
	})
	_ = srv.RegisterResource(Resource{
		URI:      "rawgo://metrics/mem",
		Name:     "Memory Metrics",
		MIMEType: "application/json",
	}, func(_ context.Context, _ *CallContext, uri string) ([]ResourceContents, error) {
		return []ResourceContents{{URI: uri, Text: `{"mem":0.61}`}}, nil
	})

	localCh, unsubLocal := srv.Subscriptions().Watch(8)
	defer unsubLocal()

	var updatedCount atomic.Int32
	var listChangedCount atomic.Int32

	client, cleanup := startMemoryPair(t, srv, ClientConfig{
		OnResourceUpdated: func(uri string) {
			if uri == "rawgo://metrics/cpu" {
				updatedCount.Add(1)
			}
		},
		OnResourcesChanged: func() {
			listChangedCount.Add(1)
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.SubscribeResource(ctx, "rawgo://metrics/cpu"); err != nil {
		cleanup()
		t.Fatalf("SubscribeResource failed: %v", err)
	}
	if got := srv.ResourceSubscriberCount("rawgo://metrics/cpu"); got != 1 {
		cleanup()
		t.Fatalf("SubscriberCount = %d, want 1", got)
	}

	// Register a stalled synthetic session with buffer size 4 and a blocked writer to prove
	// NotifyResourceUpdated NEVER blocks even when a subscriber stalls completely!
	bw := &blockingWriter{unblock: make(chan struct{})}
	stalledSess := newServerSession(srv, "stalled-sess", func(_ ID, rawJSON []byte) error {
		_, err := bw.Write(rawJSON)
		return err
	})
	stalledSess.initialized = true
	srv.registerSession(stalledSess)
	srv.Subscriptions().subscribeSession(stalledSess, "rawgo://metrics/cpu")

	start := time.Now()
	for i := 0; i < 32; i++ {
		srv.NotifyResourceUpdated("rawgo://metrics/cpu")
	}
	if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
		close(bw.unblock)
		srv.unregisterSession("stalled-sess")
		cleanup()
		t.Fatalf("NotifyResourceUpdated blocked on stalled subscriber (%v)", elapsed)
	}
	if srv.Subscriptions().DroppedCount() == 0 {
		close(bw.unblock)
		srv.unregisterSession("stalled-sess")
		cleanup()
		t.Fatalf("expected non-zero DroppedCount when stalled subscriber queue overflows")
	}

	// Wait for healthy client's pump goroutine to finish draining its 4-slot test buffer
	// from the 32-item burst while stalledSess remains permanently blocked.
	drainDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(drainDeadline) {
		before := updatedCount.Load()
		time.Sleep(15 * time.Millisecond)
		after := updatedCount.Load()
		if after > 0 && after == before {
			break
		}
	}

	// Unregister resource triggers notifications/resources/list_changed.
	if !srv.UnregisterResource("rawgo://metrics/mem") {
		t.Fatalf("expected UnregisterResource to return true")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if updatedCount.Load() >= 1 && listChangedCount.Load() >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if updatedCount.Load() < 1 || listChangedCount.Load() < 1 {
		close(bw.unblock)
		srv.unregisterSession("stalled-sess")
		cleanup()
		t.Fatalf("expected live resource update and list_changed notifications, got updated=%d changed=%d", updatedCount.Load(), listChangedCount.Load())
	}

	select {
	case ev := <-localCh:
		if ev.Method != NotificationResourceUpdated || ev.URI != "rawgo://metrics/cpu" {
			t.Fatalf("unexpected local event: %+v", ev)
		}
	default:
		t.Fatalf("expected local Watch channel to receive ResourceEvent")
	}

	// Teardown both stalled session and client session and verify clean registry & goroutine cleanup.
	close(bw.unblock)
	srv.unregisterSession("stalled-sess")
	cleanup()

	if got := srv.ResourceSubscriberCount("rawgo://metrics/cpu"); got != 0 {
		t.Fatalf("expected 0 subscribers after session teardown, got %d", got)
	}
	if uris := srv.Subscriptions().SubscribedURIs(); len(uris) != 0 {
		t.Fatalf("expected empty SubscribedURIs after teardown, got %v", uris)
	}

	time.Sleep(30 * time.Millisecond)
	runtime.GC()
	if after := runtime.NumGoroutine(); after > baseGoroutines+2 {
		t.Fatalf("goroutine leak after subscription teardown: before=%d after=%d", baseGoroutines, after)
	}
}

func TestV020CapabilityTokenAttenuationAndSandboxEnforcement(t *testing.T) {
	secret := []byte("rawgo-mcp-v020-capability-hmac-secret-key")
	fixedNow := time.Unix(1_800_000_000, 0)
	var currentUnix atomic.Int64
	currentUnix.Store(fixedNow.Unix())
	clockFn := func() time.Time {
		return time.Unix(currentUnix.Load(), 0)
	}

	srv := NewServer(ServerConfig{Name: "sandbox-srv", Version: Version})
	guard := WithCapabilityGuard(srv, secret, WithCapabilityClock(clockFn))

	for _, toolName := range []string{"read_doc", "search_index", "drop_database"} {
		tn := toolName
		_ = srv.RegisterTool(Tool{Name: tn}, func(_ context.Context, _ *CallContext, _ map[string]any) (*CallToolResult, error) {
			return NewTextResult("ok:" + tn), nil
		})
	}
	for _, uri := range []string{"rawgo://docs/public/intro.md", "rawgo://docs/internal/plan.md", "rawgo://secrets/keys.json"} {
		u := uri
		_ = srv.RegisterResource(Resource{URI: u, Name: u}, func(_ context.Context, _ *CallContext, target string) ([]ResourceContents, error) {
			return []ResourceContents{{URI: target, Text: "data:" + target}}, nil
		})
	}

	rootTok, err := NewCapabilityToken(secret, CapabilityToken{
		Principal:                  "agent-orchestrator",
		IssuedAtUnix:               fixedNow.Unix(),
		ExpiresAtUnix:              fixedNow.Unix() + 600,
		AllowedTools:               []string{"read_doc", "search_index"},
		AllowedResourceURIPrefixes: []string{"rawgo://docs/"},
		MaxCalls:                   4,
	})
	if err != nil {
		t.Fatalf("NewCapabilityToken failed: %v", err)
	}

	// Verify privilege escalation attempts are strictly rejected on EVERY dimension!
	escalationCases := []struct {
		name string
		spec CapabilityToken
	}{
		{
			name: "widen_tool",
			spec: CapabilityToken{
				ExpiresAtUnix:              rootTok.ExpiresAtUnix,
				AllowedTools:               []string{"read_doc", "drop_database"},
				AllowedResourceURIPrefixes: []string{"rawgo://docs/"},
				MaxCalls:                   2,
			},
		},
		{
			name: "wildcard_tool_escalation",
			spec: CapabilityToken{
				ExpiresAtUnix:              rootTok.ExpiresAtUnix,
				AllowedTools:               []string{"*"},
				AllowedResourceURIPrefixes: []string{"rawgo://docs/"},
				MaxCalls:                   2,
			},
		},
		{
			name: "widen_resource_prefix",
			spec: CapabilityToken{
				ExpiresAtUnix:              rootTok.ExpiresAtUnix,
				AllowedTools:               []string{"read_doc"},
				AllowedResourceURIPrefixes: []string{"rawgo://secrets/"},
				MaxCalls:                   2,
			},
		},
		{
			name: "dotdot_traversal_prefix",
			spec: CapabilityToken{
				ExpiresAtUnix:              rootTok.ExpiresAtUnix,
				AllowedTools:               []string{"read_doc"},
				AllowedResourceURIPrefixes: []string{"rawgo://docs/../secrets/"},
				MaxCalls:                   2,
			},
		},
		{
			name: "increase_max_calls",
			spec: CapabilityToken{
				ExpiresAtUnix:              rootTok.ExpiresAtUnix,
				AllowedTools:               []string{"read_doc"},
				AllowedResourceURIPrefixes: []string{"rawgo://docs/public/"},
				MaxCalls:                   5,
			},
		},
		{
			name: "extend_expiration",
			spec: CapabilityToken{
				ExpiresAtUnix:              rootTok.ExpiresAtUnix + 1,
				AllowedTools:               []string{"read_doc"},
				AllowedResourceURIPrefixes: []string{"rawgo://docs/public/"},
				MaxCalls:                   2,
			},
		},
	}
	for _, tc := range escalationCases {
		if _, err := AttenuateCapabilityToken(secret, rootTok, tc.spec); !errors.Is(err, ErrCapabilityEscalation) {
			t.Fatalf("[%s] expected ErrCapabilityEscalation, got %v", tc.name, err)
		}
	}

	// Valid narrowed delegation token for worker subagent.
	childTok, err := AttenuateCapabilityToken(secret, rootTok, CapabilityToken{
		Principal:                  "worker-reader",
		IssuedAtUnix:               fixedNow.Unix(),
		ExpiresAtUnix:              fixedNow.Unix() + 120,
		AllowedTools:               []string{"read_doc"},
		AllowedResourceURIPrefixes: []string{"rawgo://docs/public/"},
		MaxCalls:                   2,
	})
	if err != nil {
		t.Fatalf("AttenuateCapabilityToken valid child failed: %v", err)
	}

	// Tampering with payload invalidates HMAC-SHA256 signature.
	forged := *childTok
	forged.AllowedTools = []string{"read_doc", "drop_database"}
	if err := VerifyCapabilityToken(secret, &forged, fixedNow); !errors.Is(err, ErrCapabilityInvalidSignature) {
		t.Fatalf("expected ErrCapabilityInvalidSignature on tampered token, got %v", err)
	}

	client, cleanup := startMemoryPair(t, srv, ClientConfig{})
	defer cleanup()

	baseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Missing token rejected.
	if _, err := client.CallTool(baseCtx, "read_doc", nil); err == nil {
		t.Fatalf("expected missing capability token rejection")
	}

	childCtx := WithCapabilityToken(baseCtx, childTok)

	// 2. tools/list filters down to childTok.AllowedTools ("read_doc" only).
	visibleTools, err := client.ListAllTools(childCtx)
	if err != nil || len(visibleTools) != 1 || visibleTools[0].Name != "read_doc" {
		t.Fatalf("expected tools/list attenuated to [read_doc], got %+v err=%v", visibleTools, err)
	}

	// 3. Disallowed tool ("search_index" was on rootTok, NOT on childTok!) is denied.
	if _, err := client.CallTool(childCtx, "search_index", nil); err == nil {
		t.Fatalf("expected attenuated-out tool search_index to be denied")
	}

	// 4. Allowed resource prefix succeeds; sibling/parent prefix and '..' traversal are denied.
	if _, err := client.ReadResource(childCtx, "rawgo://docs/public/intro.md"); err != nil {
		t.Fatalf("expected allowed resource read to succeed, got %v", err)
	}
	if _, err := client.ReadResource(childCtx, "rawgo://docs/internal/plan.md"); err == nil {
		t.Fatalf("expected internal resource outside narrowed prefix to be denied")
	}
	if _, err := client.ReadResource(childCtx, "rawgo://docs/public/../../secrets/keys.json"); err == nil {
		t.Fatalf("expected path traversal URI to be denied")
	}

	// 5. MaxCalls enforcement on childTok (limit = 2) AND ancestor lineage enforcement on rootTok (limit = 4)!
	for i := 0; i < 2; i++ {
		if _, err := client.CallTool(childCtx, "read_doc", nil); err != nil {
			t.Fatalf("child call %d failed unexpectedly: %v", i+1, err)
		}
	}
	if _, err := client.CallTool(childCtx, "read_doc", nil); err == nil {
		t.Fatalf("expected 3rd call on childTok (MaxCalls=2) to be rejected")
	}

	// Mint a second child token with MaxCalls=3 from rootTok (which has MaxCalls=4 and already used 2 via childTok!).
	childTok2, err := AttenuateCapabilityToken(secret, rootTok, CapabilityToken{
		ExpiresAtUnix:              fixedNow.Unix() + 120,
		AllowedTools:               []string{"read_doc"},
		AllowedResourceURIPrefixes: []string{"rawgo://docs/public/"},
		MaxCalls:                   3,
	})
	if err != nil {
		t.Fatalf("AttenuateCapabilityToken childTok2 failed: %v", err)
	}
	childCtx2 := WithCapabilityToken(baseCtx, childTok2)
	// Only 2 calls remain on rootTok's lineage budget (4 - 2 = 2)!
	for i := 0; i < 2; i++ {
		if _, err := client.CallTool(childCtx2, "read_doc", nil); err != nil {
			t.Fatalf("childTok2 call %d failed: %v", i+1, err)
		}
	}
	if _, err := client.CallTool(childCtx2, "read_doc", nil); err == nil {
		t.Fatalf("expected root lineage MaxCalls=4 budget to reject 5th cumulative call across child tokens!")
	}
	if got := guard.CallCount(rootTok.TokenID); got != 4 {
		t.Fatalf("expected rootTok CallCount=4, got %d", got)
	}

	// 6. Expiration enforcement + HTTP CapabilityAuthenticator integration.
	httpTok, err := NewCapabilityToken(secret, CapabilityToken{
		Principal:                  "http-sandbox-client",
		ExpiresAtUnix:              fixedNow.Unix() + 60,
		AllowedTools:               []string{"read_doc"},
		AllowedResourceURIPrefixes: []string{"rawgo://docs/public/"},
		MaxCalls:                   10,
	})
	if err != nil {
		t.Fatal(err)
	}
	encodedHTTPTok, _ := httpTok.Encode()
	httpHandler := NewHTTPHandler(srv, HTTPConfig{
		Authenticator: CapabilityAuthenticator(secret, clockFn),
	})
	httpSrv := httptest.NewServer(httpHandler)
	defer func() {
		_ = httpHandler.Close()
		httpSrv.Close()
	}()

	httpClient, err := DialHTTP(baseCtx, httpSrv.URL, HTTPClientConfig{
		BearerToken: encodedHTTPTok,
	})
	if err != nil {
		t.Fatalf("DialHTTP with Bearer CapabilityToken failed: %v", err)
	}
	defer httpClient.Close()

	if _, err := httpClient.CallTool(baseCtx, "read_doc", nil); err != nil {
		t.Fatalf("HTTP CallTool with valid Bearer CapabilityToken failed: %v", err)
	}

	// Advance clock past ExpiresAtUnix -> denied!
	currentUnix.Store(fixedNow.Unix() + 120)
	if _, err := httpClient.CallTool(baseCtx, "read_doc", nil); err == nil {
		t.Fatalf("expected expired CapabilityToken to be rejected")
	}
}

func BenchmarkMCPCapabilityVerifyAndAuthorize(b *testing.B) {
	secret := []byte("bench-mcp-capability-secret-key-2026")
	now := time.Unix(1_800_000_000, 0)
	srv := NewServer(ServerConfig{Name: "bench-cap", Version: Version})
	guard := WithCapabilityGuard(srv, secret, WithCapabilityClock(func() time.Time { return now }))

	root, _ := NewCapabilityToken(secret, CapabilityToken{
		Principal:                  "bench",
		IssuedAtUnix:               now.Unix(),
		ExpiresAtUnix:              now.Unix() + 3600,
		AllowedTools:               []string{"read_doc", "search"},
		AllowedResourceURIPrefixes: []string{"rawgo://docs/"},
		MaxCalls:                   1_000_000_000,
	})
	child, _ := AttenuateCapabilityToken(secret, root, CapabilityToken{
		IssuedAtUnix:               now.Unix(),
		ExpiresAtUnix:              now.Unix() + 1800,
		AllowedTools:               []string{"read_doc"},
		AllowedResourceURIPrefixes: []string{"rawgo://docs/public/"},
		MaxCalls:                   1_000_000_000,
	})
	encoded, _ := child.Encode()
	cc := &CallContext{capabilityToken: encoded}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if rpcErr := guard.authorizeToolCall(cc, "read_doc"); rpcErr != nil {
			b.Fatal(rpcErr)
		}
	}
}

func BenchmarkMCPElicitationAndStructuredToolRoundTrip(b *testing.B) {
	srv := NewServer(ServerConfig{Name: "bench-elicit", Version: Version})
	reqSchema := &Schema{
		Type: "object",
		Properties: map[string]*Schema{
			"approved": {Type: "boolean"},
		},
		Required: []string{"approved"},
	}
	_ = RegisterTypedTool(srv, ToolSpec{Name: "confirm_op"}, func(ctx context.Context, cc *CallContext, _ struct{}) (struct {
		Approved bool `json:"approved" mcp:"required"`
	}, error) {
		res, err := cc.Elicit(ctx, ElicitationRequest{
			Message:         "Confirm?",
			RequestedSchema: reqSchema,
		})
		if err != nil {
			return struct {
				Approved bool `json:"approved" mcp:"required"`
			}{}, err
		}
		ok, _ := res.Content["approved"].(bool)
		return struct {
			Approved bool `json:"approved" mcp:"required"`
		}{Approved: ok}, nil
	})

	cEnd, sEnd := NewMemoryPipePair()
	srvCtx, srvCancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = ServeIO(srvCtx, srv, sEnd, sEnd)
	}()
	client, err := DialIO(context.Background(), cEnd, cEnd, ClientConfig{
		ElicitationHandler: func(_ context.Context, _ ElicitationRequest) (*ElicitationResult, error) {
			return &ElicitationResult{
				Action:  ElicitationAccept,
				Content: map[string]any{"approved": true},
			}, nil
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	defer func() {
		_ = client.Close()
		_ = cEnd.Close()
		_ = sEnd.Close()
		srvCancel()
		wg.Wait()
	}()

	ctx := context.Background()
	rawArgs := json.RawMessage(`{}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := client.CallTool(ctx, "confirm_op", rawArgs)
		if err != nil || res.IsError {
			b.Fatalf("CallTool failed: err=%v res=%+v", err, res)
		}
	}
}

func TestCapabilityRevocationCascadeBoundedTrackerBulkheadAndCLI(t *testing.T) {
	secret := []byte("mcp-revocation-and-tracker-secret-2026")
	var nowUnix atomic.Int64
	nowUnix.Store(1_800_000_000)
	clockFn := func() time.Time { return time.Unix(nowUnix.Load(), 0) }

	gate := make(chan struct{})
	srv := NewServer(ServerConfig{
		Name:                   "cap-hardened-srv",
		Version:                Version,
		MaxConcurrentToolCalls: 1,
		FailFastOnToolBulkhead: true,
		DefaultToolTimeout:     80 * time.Millisecond,
	})
	guard := WithCapabilityGuard(srv, secret, WithCapabilityClock(clockFn), WithMaxTrackedTokens(3))

	_ = srv.RegisterTool(Tool{Name: "fast_echo"}, func(_ context.Context, _ *CallContext, _ map[string]any) (*CallToolResult, error) {
		return NewTextResult("ok"), nil
	})
	_ = srv.RegisterTool(Tool{Name: "block_op"}, func(ctx context.Context, _ *CallContext, _ map[string]any) (*CallToolResult, error) {
		select {
		case <-gate:
			return NewTextResult("unblocked"), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})

	client, cleanup := startMemoryPair(t, srv, ClientConfig{})
	defer cleanup()
	ctx := context.Background()

	// 1. Bounded tracker: 3 active tokens fill maxTracked=3; 4th active token gets CodeServerBusy (never resets budgets!).
	for i := 0; i < 3; i++ {
		tok, err := NewCapabilityToken(secret, CapabilityToken{
			IssuedAtUnix:  nowUnix.Load(),
			ExpiresAtUnix: nowUnix.Load() + 30,
			AllowedTools:  []string{"fast_echo"},
			MaxCalls:      2,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.CallTool(WithCapabilityToken(ctx, tok), "fast_echo", nil); err != nil {
			t.Fatalf("active token %d failed: %v", i, err)
		}
	}
	fourthTok, _ := NewCapabilityToken(secret, CapabilityToken{
		IssuedAtUnix:  nowUnix.Load(),
		ExpiresAtUnix: nowUnix.Load() + 30,
		AllowedTools:  []string{"fast_echo"},
		MaxCalls:      2,
	})
	_, fourthErr := client.CallTool(WithCapabilityToken(ctx, fourthTok), "fast_echo", nil)
	var rpcErr *Error
	if !errors.As(fourthErr, &rpcErr) || rpcErr.Code != CodeServerBusy {
		t.Fatalf("expected CodeServerBusy when active tokens exceed MaxTrackedTokens, got %v", fourthErr)
	}

	// Advance clock past first 3 tokens' expiry -> automatic sweep frees tracker slots!
	nowUnix.Add(60)
	if got := guard.TrackedTokenCount(); got != 0 {
		t.Fatalf("expected TrackedTokenCount()=0 after expiry sweep, got %d", got)
	}

	// 2. Lineage revocation cascade (root -> child -> grandchild) + DefaultToolTimeout + Bulkhead.
	rootTok, _ := NewCapabilityToken(secret, CapabilityToken{
		IssuedAtUnix:  nowUnix.Load(),
		ExpiresAtUnix: nowUnix.Load() + 300,
		AllowedTools:  []string{"fast_echo", "block_op"},
		MaxCalls:      10,
	})
	childTok, _ := AttenuateCapabilityToken(secret, rootTok, CapabilityToken{
		IssuedAtUnix:  nowUnix.Load(),
		ExpiresAtUnix: nowUnix.Load() + 200,
		AllowedTools:  []string{"fast_echo", "block_op"},
		MaxCalls:      6,
	})
	grandchildTok, _ := AttenuateCapabilityToken(secret, childTok, CapabilityToken{
		IssuedAtUnix:  nowUnix.Load(),
		ExpiresAtUnix: nowUnix.Load() + 100,
		AllowedTools:  []string{"fast_echo"},
		MaxCalls:      3,
	})

	// DefaultToolTimeout (80ms) cancels hung handler automatically, while concurrent call hits bulkhead.
	errCh := make(chan error, 1)
	go func() {
		_, bErr := client.CallTool(WithCapabilityToken(ctx, rootTok), "block_op", nil)
		errCh <- bErr
	}()
	deadline := time.Now().Add(time.Second)
	for srv.InFlightToolCalls() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	_, busyErr := client.CallTool(WithCapabilityToken(ctx, grandchildTok), "fast_echo", nil)
	if !errors.As(busyErr, &rpcErr) || rpcErr.Code != CodeServerBusy {
		t.Fatalf("expected CodeServerBusy from concurrent tool bulkhead, got %v", busyErr)
	}
	timeoutErr := <-errCh
	close(gate)
	if timeoutErr == nil {
		t.Fatalf("expected DefaultToolTimeout to cancel hung block_op")
	}

	// Grandchild succeeds once bulkhead clears, then fails immediately when ancestor rootTok is revoked!
	if _, err := client.CallTool(WithCapabilityToken(ctx, grandchildTok), "fast_echo", nil); err != nil {
		t.Fatalf("expected grandchild fast_echo to succeed before revocation: %v", err)
	}
	guard.RevokeToken(rootTok.TokenID)
	if !guard.IsRevoked(rootTok.TokenID) {
		t.Fatalf("expected rootTok to report IsRevoked=true")
	}
	if _, err := client.CallTool(WithCapabilityToken(ctx, grandchildTok), "fast_echo", nil); err == nil || !bytes.Contains([]byte(err.Error()), []byte(ErrCapabilityRevoked.Error())) {
		t.Fatalf("expected grandchild token to be rejected via root lineage revocation, got %v", err)
	}

	// 3. CLI mint-token -> attenuate-token -> inspect-token -> self-test (--json).
	var outBuf, errBuf bytes.Buffer
	if code := RunCLI(ctx, []string{
		"mint-token", "--secret", "cli-secret-xyz", "--principal", "lead-agent",
		"--tools", "rag_search,write_note", "--resources", "rawgo://kb/", "--max-calls", "8", "--ttl", "10m", "--json",
	}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("mint-token failed code=%d stderr=%s", code, errBuf.String())
	}
	var minted CLITokenOutput
	if err := json.Unmarshal(outBuf.Bytes(), &minted); err != nil || minted.Encoded == "" {
		t.Fatalf("decode mint-token JSON failed: %v", err)
	}

	outBuf.Reset()
	errBuf.Reset()
	if code := RunCLI(ctx, []string{
		"attenuate-token", "--secret", "cli-secret-xyz", "--parent", minted.Encoded,
		"--principal", "sub-agent", "--tools", "rag_search", "--max-calls", "3", "--json",
	}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("attenuate-token failed code=%d stderr=%s", code, errBuf.String())
	}
	var childCLI CLITokenOutput
	if err := json.Unmarshal(outBuf.Bytes(), &childCLI); err != nil || len(childCLI.Lineage) != 1 {
		t.Fatalf("decode attenuate-token JSON failed: %v out=%+v", err, childCLI)
	}

	outBuf.Reset()
	errBuf.Reset()
	if code := RunCLI(ctx, []string{
		"inspect-token", "--secret", "cli-secret-xyz", "--token", childCLI.Encoded, "--json",
	}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("inspect-token valid failed code=%d stderr=%s", code, errBuf.String())
	}
	var inspected CLIInspectOutput
	if err := json.Unmarshal(outBuf.Bytes(), &inspected); err != nil || !inspected.SignatureValid || inspected.Expired {
		t.Fatalf("unexpected inspect-token result: %+v err=%v", inspected, err)
	}

	// Wrong secret fails verification with exit code 1.
	outBuf.Reset()
	errBuf.Reset()
	if code := RunCLI(ctx, []string{
		"inspect-token", "--secret", "wrong-secret", "--token", childCLI.Encoded, "--json",
	}, &outBuf, &errBuf); code != 1 {
		t.Fatalf("expected inspect-token with wrong secret to return exit code 1, got %d", code)
	}

	outBuf.Reset()
	errBuf.Reset()
	if code := RunCLI(ctx, []string{"self-test", "--json"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("self-test failed code=%d stderr=%s", code, errBuf.String())
	}
	var selfRep CLISelfTestReport
	if err := json.Unmarshal(outBuf.Bytes(), &selfRep); err != nil || selfRep.Status != "ok" || !selfRep.LineageRevocationOK || !selfRep.BulkheadRejectedOK {
		t.Fatalf("unexpected self-test report: %+v err=%v", selfRep, err)
	}
}
