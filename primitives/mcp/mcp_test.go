package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type searchInput struct {
	Query     string   `json:"query" mcp:"desc=Search query string,required,minLen=2,maxLen=64"`
	SortOrder string   `json:"sortOrder,omitempty" mcp:"desc=Sort direction,enum=asc|desc"`
	Limit     int      `json:"limit,omitempty" mcp:"desc=Maximum rows,min=1,max=100"`
	Tags      []string `json:"tags,omitempty" mcp:"desc=Optional filter tags"`
}

type searchOutput struct {
	Matches []string `json:"matches" mcp:"desc=Matched items,required"`
	Count   int      `json:"count" mcp:"desc=Total count,required"`
	Sort    string   `json:"sort"`
}

func TestNoGoroutinesStartedOnConstruction(t *testing.T) {
	runtime.GC()
	time.Sleep(10 * time.Millisecond)
	before := runtime.NumGoroutine()

	srv := NewServer(ServerConfig{Name: "quiet-srv", Version: "0.1.0"})
	_ = NewHTTPHandler(srv, HTTPConfig{})
	cPipe, sPipe := NewMemoryPipePair()
	_ = cPipe.Close()
	_ = sPipe.Close()

	after := runtime.NumGoroutine()
	if after > before {
		t.Fatalf("constructing Server/HTTPHandler/MemoryPipe leaked goroutines: before=%d after=%d", before, after)
	}
}

func setupFeatureServer(t *testing.T, pageSize int) (*Server, *atomic.Int64) {
	t.Helper()
	var typedCalls atomic.Int64

	srv := NewServer(ServerConfig{
		Name:         "rawgo-test-mcp",
		Version:      "2.1.0",
		Instructions: "Use typed search, templated table rows, and sampling tools.",
		PageSize:     pageSize,
	})

	err := RegisterTypedTool(srv, ToolSpec{
		Name:        "search_docs",
		Description: "Searches indexed RawGo documentation",
		Annotations: &ToolAnnotations{
			Title:           "Search Docs",
			ReadOnlyHint:    Bool(true),
			DestructiveHint: Bool(false),
			IdempotentHint:  Bool(true),
			OpenWorldHint:   Bool(false),
		},
	}, func(_ context.Context, _ *CallContext, in searchInput) (searchOutput, error) {
		typedCalls.Add(1)
		if in.Query == "explode" {
			return searchOutput{}, errors.New("backend index temporarily unavailable")
		}
		sortDir := in.SortOrder
		if sortDir == "" {
			sortDir = "asc"
		}
		matches := []string{
			fmt.Sprintf("%s:result-1", in.Query),
			fmt.Sprintf("%s:result-2", in.Query),
		}
		if in.Limit == 1 {
			matches = matches[:1]
		}
		return searchOutput{
			Matches: matches,
			Count:   len(matches),
			Sort:    sortDir,
		}, nil
	})
	if err != nil {
		t.Fatalf("RegisterTypedTool failed: %v", err)
	}

	// Dynamic map-based tool returning rich content blocks (text + image + embedded resource).
	err = srv.RegisterTool(Tool{
		Name:        "inspect_bundle",
		Description: "Returns multimodal text, image, and embedded resource blocks",
		InputSchema: &Schema{
			Type: "object",
			Properties: map[string]*Schema{
				"target": {Type: "string", Description: "Bundle identifier"},
			},
			Required: []string{"target"},
		},
	}, func(_ context.Context, cc *CallContext, args map[string]any) (*CallToolResult, error) {
		target, _ := args["target"].(string)
		principal := "anonymous"
		if cc.AuthInfo() != nil && cc.AuthInfo().Principal != "" {
			principal = cc.AuthInfo().Principal
		}
		return &CallToolResult{
			Content: []Content{
				TextContent{Text: fmt.Sprintf("bundle=%s principal=%s", target, principal)},
				ImageContent{Data: "iVBORw0KGgo=", MIMEType: "image/png"},
				EmbeddedResource{
					Resource: ResourceContents{
						URI:      "rawgo://bundles/" + target,
						MIMEType: "application/json",
						Text:     fmt.Sprintf(`{"bundle":%q}`, target),
					},
				},
			},
		}, nil
	})
	if err != nil {
		t.Fatalf("RegisterTool failed: %v", err)
	}

	// Bidirectional tool exercising ReportProgress, ListRoots, and CreateMessage (sampling).
	err = RegisterTypedTool(srv, ToolSpec{
		Name:        "agent_summarize",
		Description: "Summarizes workspace roots using client sampling and progress updates",
	}, func(ctx context.Context, cc *CallContext, in struct {
		Topic string `json:"topic" mcp:"desc=Topic to summarize,required"`
	}) (string, error) {
		if err := cc.ReportProgress(1, 3, "discovering client roots"); err != nil {
			return "", err
		}
		roots, err := cc.ListRoots(ctx)
		if err != nil {
			return "", err
		}
		if err := cc.ReportProgress(2, 3, "requesting client LLM sampling"); err != nil {
			return "", err
		}
		sampleRes, err := cc.CreateMessage(ctx, SamplingRequest{
			SystemPrompt: "Summarize concisely.",
			MaxTokens:    128,
			Messages: []SamplingMessage{
				{
					Role:    "user",
					Content: TextContent{Text: fmt.Sprintf("Topic=%s Roots=%d", in.Topic, len(roots))},
				},
			},
		})
		if err != nil {
			return "", err
		}
		if err := cc.ReportProgress(3, 3, "completed"); err != nil {
			return "", err
		}
		sampledTxt, _ := sampleRes.Content.(TextContent)
		return fmt.Sprintf("roots=%d model=%s summary=%s", len(roots), sampleRes.Model, sampledTxt.Text), nil
	})
	if err != nil {
		t.Fatalf("RegisterTypedTool agent_summarize failed: %v", err)
	}

	// Static resource + dynamic URI-templated resource.
	err = srv.RegisterResource(Resource{
		URI:         "rawgo://system/status",
		Name:        "System Status",
		Description: "Health status snapshot",
		MIMEType:    "application/json",
	}, func(_ context.Context, _ *CallContext, uri string) ([]ResourceContents, error) {
		return []ResourceContents{
			{URI: uri, MIMEType: "application/json", Text: `{"healthy":true}`},
		}, nil
	})
	if err != nil {
		t.Fatalf("RegisterResource failed: %v", err)
	}

	err = srv.RegisterResourceTemplate(ResourceTemplate{
		URITemplate: "rawgo://tables/{table}/rows/{id}",
		Name:        "Table Row",
		Description: "Fetches a single row by table and primary key",
		MIMEType:    "application/json",
	}, func(_ context.Context, _ *CallContext, uri string, params map[string]string) ([]ResourceContents, error) {
		if params["id"] == "missing" {
			return nil, fmt.Errorf("%w: row %s", ErrResourceNotFound, uri)
		}
		payload := fmt.Sprintf(`{"table":%q,"id":%q}`, params["table"], params["id"])
		return []ResourceContents{
			{URI: uri, MIMEType: "application/json", Text: payload},
		}, nil
	})
	if err != nil {
		t.Fatalf("RegisterResourceTemplate failed: %v", err)
	}

	// Prompt with required argument validation.
	err = srv.RegisterPrompt(Prompt{
		Name:        "code_review",
		Description: "Generates a structured Go code review prompt",
		Arguments: []PromptArgument{
			{Name: "package", Description: "Go package name", Required: true},
			{Name: "focus", Description: "Optional review focus", Required: false},
		},
	}, func(_ context.Context, _ *CallContext, args map[string]string) (*GetPromptResult, error) {
		focus := args["focus"]
		if focus == "" {
			focus = "concurrency and error handling"
		}
		return &GetPromptResult{
			Description: "Code review for " + args["package"],
			Messages: []PromptMessage{
				{
					Role:    "user",
					Content: TextContent{Text: fmt.Sprintf("Review package %s focusing on %s.", args["package"], focus)},
				},
			},
		}, nil
	})
	if err != nil {
		t.Fatalf("RegisterPrompt failed: %v", err)
	}

	return srv, &typedCalls
}

func startMemoryPair(t *testing.T, srv *Server, ccfg ClientConfig) (*Client, func()) {
	t.Helper()
	clientEnd, serverEnd := NewMemoryPipePair()
	srvCtx, srvCancel := context.WithCancel(context.Background())
	srvDone := make(chan error, 1)
	go func() {
		srvDone <- ServeIO(srvCtx, srv, serverEnd, serverEnd)
	}()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()
	client, err := DialIO(dialCtx, clientEnd, clientEnd, ccfg)
	if err != nil {
		srvCancel()
		_ = clientEnd.Close()
		_ = serverEnd.Close()
		t.Fatalf("DialIO over MemoryPipe failed: %v", err)
	}

	cleanup := func() {
		_ = client.Close()
		_ = clientEnd.Close()
		_ = serverEnd.Close()
		srvCancel()
		select {
		case <-srvDone:
		case <-time.After(3 * time.Second):
			t.Errorf("ServeIO did not shut down within timeout")
		}
	}
	return client, cleanup
}

func TestFullFeatureSurfaceOverMemoryPipe(t *testing.T) {
	srv, typedCalls := setupFeatureServer(t, 2)

	var toolsChangedCount atomic.Int32
	var updatedMu sync.Mutex
	var updatedURIs []string

	client, cleanup := startMemoryPair(t, srv, ClientConfig{
		ClientInfo:      Implementation{Name: "test-suite", Version: "1.0.0"},
		ProtocolVersion: ProtocolVersion20250326,
		Roots: []Root{
			{URI: "file:///workspace/app", Name: "app"},
			{URI: "file:///workspace/docs", Name: "docs"},
		},
		SamplingHandler: func(_ context.Context, req SamplingRequest) (*SamplingResult, error) {
			if len(req.Messages) == 0 {
				return nil, errors.New("expected sampling messages")
			}
			inTxt, _ := req.Messages[0].Content.(TextContent)
			return &SamplingResult{
				Role:       "assistant",
				Model:      "rawgo-local-7b",
				StopReason: "endTurn",
				Content:    TextContent{Text: "sampled(" + inTxt.Text + ")"},
			}, nil
		},
		OnToolsChanged: func() {
			toolsChangedCount.Add(1)
		},
		OnResourceUpdated: func(uri string) {
			updatedMu.Lock()
			updatedURIs = append(updatedURIs, uri)
			updatedMu.Unlock()
		},
	})
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if got := client.NegotiatedProtocolVersion(); got != ProtocolVersion20250326 {
		t.Fatalf("negotiated version = %q, want %q", got, ProtocolVersion20250326)
	}
	if got := client.ServerInfo().Name; got != "rawgo-test-mcp" {
		t.Fatalf("server name = %q, want rawgo-test-mcp", got)
	}
	if err := client.Ping(ctx); err != nil {
		t.Fatalf("Ping failed: %v", err)
	}

	// Pagination across tools/list (3 tools with PageSize=2 -> 2 pages).
	page1, err := client.ListTools(ctx, "")
	if err != nil {
		t.Fatalf("ListTools page1 failed: %v", err)
	}
	if len(page1.Tools) != 2 || page1.NextCursor == "" {
		t.Fatalf("expected 2 tools and non-empty nextCursor, got %d cursor=%q", len(page1.Tools), page1.NextCursor)
	}
	allTools, err := client.ListAllTools(ctx)
	if err != nil {
		t.Fatalf("ListAllTools failed: %v", err)
	}
	if len(allTools) != 3 {
		t.Fatalf("ListAllTools len = %d, want 3", len(allTools))
	}
	if allTools[0].Annotations == nil || !allTools[0].Annotations.IsReadOnly() || allTools[0].Annotations.IsDestructive() {
		t.Fatalf("ToolAnnotations not preserved on search_docs: %+v", allTools[0].Annotations)
	}
	if allTools[0].InputSchema == nil || allTools[0].InputSchema.Type != "object" {
		t.Fatalf("search_docs missing derived object inputSchema")
	}

	// Invalid cursor must return CodeInvalidParams (-32602).
	if _, err := client.ListTools(ctx, "not-a-valid-cursor!!!"); err == nil {
		t.Fatalf("expected invalid cursor error")
	} else {
		var rpcErr *Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != CodeInvalidParams {
			t.Fatalf("expected CodeInvalidParams for corrupt cursor, got %v", err)
		}
	}

	// Schema validation BEFORE invoking typed handler:
	// 1. Missing required "query"
	if _, err := client.CallTool(ctx, "search_docs", map[string]any{"limit": 5}); err == nil {
		t.Fatalf("expected missing required field error")
	} else {
		var rpcErr *Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != CodeInvalidParams {
			t.Fatalf("expected CodeInvalidParams, got %v", err)
		}
	}
	// 2. Invalid enum value
	if _, err := client.CallTool(ctx, "search_docs", map[string]any{"query": "router", "sortOrder": "random"}); err == nil {
		t.Fatalf("expected invalid enum error")
	}
	// 3. Fractional number for integer field
	if _, err := client.CallTool(ctx, "search_docs", json.RawMessage(`{"query":"router","limit":2.5}`)); err == nil {
		t.Fatalf("expected integer type validation error")
	}
	if got := typedCalls.Load(); got != 0 {
		t.Fatalf("typed tool handler must not run when schema validation fails; ran %d times", got)
	}

	// Valid typed tool invocation.
	typedOut, err := CallTypedTool[searchOutput](ctx, client, "search_docs", searchInput{
		Query:     "context",
		SortOrder: "desc",
		Limit:     1,
	})
	if err != nil {
		t.Fatalf("CallTypedTool failed: %v", err)
	}
	if typedOut.Count != 1 || typedOut.Sort != "desc" || typedOut.Matches[0] != "context:result-1" {
		t.Fatalf("unexpected typedOut: %+v", typedOut)
	}
	if got := typedCalls.Load(); got != 1 {
		t.Fatalf("typedCalls = %d, want 1", got)
	}

	// Handler execution error surfaces as CallToolResult{IsError: true}.
	errRes, err := client.CallTool(ctx, "search_docs", searchInput{Query: "explode"})
	if err != nil {
		t.Fatalf("CallTool business error should return IsError result, got protocol err: %v", err)
	}
	if !errRes.IsError || !strings.Contains(FirstText(errRes), "unavailable") {
		t.Fatalf("expected IsError=true result, got %+v", errRes)
	}

	// Dynamic multimodal tool.
	bundleRes, err := client.CallTool(ctx, "inspect_bundle", map[string]any{"target": "core"})
	if err != nil {
		t.Fatalf("inspect_bundle failed: %v", err)
	}
	if len(bundleRes.Content) != 3 {
		t.Fatalf("expected 3 content blocks, got %d", len(bundleRes.Content))
	}
	if _, ok := bundleRes.Content[1].(ImageContent); !ok {
		t.Fatalf("block 1 expected ImageContent, got %T", bundleRes.Content[1])
	}
	if er, ok := bundleRes.Content[2].(EmbeddedResource); !ok || er.Resource.URI != "rawgo://bundles/core" {
		t.Fatalf("block 2 expected EmbeddedResource, got %#v", bundleRes.Content[2])
	}

	// Bidirectional sampling + roots + progress notifications.
	var progressEvents []ProgressNotification
	var progMu sync.Mutex
	sumRes, err := client.CallToolWithOptions(ctx, CallToolOptions{
		Name:      "agent_summarize",
		Arguments: map[string]any{"topic": "mcp"},
		OnProgress: func(pn ProgressNotification) {
			progMu.Lock()
			progressEvents = append(progressEvents, pn)
			progMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("agent_summarize failed: %v", err)
	}
	wantSummary := "roots=2 model=rawgo-local-7b summary=sampled(Topic=mcp Roots=2)"
	if got := FirstText(sumRes); got != wantSummary {
		t.Fatalf("agent_summarize = %q, want %q", got, wantSummary)
	}
	progMu.Lock()
	numProg := len(progressEvents)
	progMu.Unlock()
	if numProg != 3 {
		t.Fatalf("expected 3 progress notifications, got %d", numProg)
	}

	// Update client roots dynamically and verify server observes 3 roots.
	if err := client.SetRoots(ctx, []Root{
		{URI: "file:///a"},
		{URI: "file:///b"},
		{URI: "file:///c"},
	}); err != nil {
		t.Fatalf("SetRoots failed: %v", err)
	}
	sumRes2, err := client.CallTool(ctx, "agent_summarize", map[string]any{"topic": "updated"})
	if err != nil {
		t.Fatalf("agent_summarize after SetRoots failed: %v", err)
	}
	if !strings.Contains(FirstText(sumRes2), "roots=3") {
		t.Fatalf("expected roots=3 after SetRoots, got %q", FirstText(sumRes2))
	}

	// Static resource + URI-templated resource (with percent-encoding!) + CodeResourceNotFound (-32002).
	statContents, err := client.ReadResource(ctx, "rawgo://system/status")
	if err != nil || len(statContents) != 1 || statContents[0].Text != `{"healthy":true}` {
		t.Fatalf("ReadResource static failed: %v %+v", err, statContents)
	}
	tmplList, err := client.ListAllResourceTemplates(ctx)
	if err != nil || len(tmplList) != 1 || tmplList[0].URITemplate != "rawgo://tables/{table}/rows/{id}" {
		t.Fatalf("ListAllResourceTemplates failed: %v %+v", err, tmplList)
	}
	rowContents, err := client.ReadResource(ctx, "rawgo://tables/audit%20logs/rows/42")
	if err != nil || len(rowContents) != 1 {
		t.Fatalf("ReadResource templated failed: %v", err)
	}
	if rowContents[0].Text != `{"table":"audit logs","id":"42"}` {
		t.Fatalf("templated extraction mismatch: %s", rowContents[0].Text)
	}
	if _, err := client.ReadResource(ctx, "rawgo://tables/users/rows/missing"); err == nil {
		t.Fatalf("expected CodeResourceNotFound on missing row")
	} else {
		var rpcErr *Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != CodeResourceNotFound {
			t.Fatalf("expected CodeResourceNotFound (-32002), got %v", err)
		}
	}
	if _, err := client.ReadResource(ctx, "rawgo://unknown/thing"); err == nil {
		t.Fatalf("expected CodeResourceNotFound on unmatched URI")
	} else {
		var rpcErr *Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != CodeResourceNotFound {
			t.Fatalf("expected CodeResourceNotFound (-32002), got %v", err)
		}
	}

	// Resource subscriptions + NotifyResourceUpdated + NotifyToolsChanged.
	targetURI := "rawgo://system/status"
	if err := client.SubscribeResource(ctx, targetURI); err != nil {
		t.Fatalf("SubscribeResource failed: %v", err)
	}
	srv.NotifyResourceUpdated(targetURI)
	srv.NotifyResourceUpdated("rawgo://unsubscribed/other")
	srv.NotifyToolsChanged()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		updatedMu.Lock()
		n := len(updatedURIs)
		updatedMu.Unlock()
		if n >= 1 && toolsChangedCount.Load() >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	updatedMu.Lock()
	gotURIs := append([]string(nil), updatedURIs...)
	updatedMu.Unlock()
	if len(gotURIs) != 1 || gotURIs[0] != targetURI {
		t.Fatalf("expected only subscribed URI %q, got %v", targetURI, gotURIs)
	}
	if toolsChangedCount.Load() != 1 {
		t.Fatalf("expected toolsChangedCount=1, got %d", toolsChangedCount.Load())
	}
	if err := client.UnsubscribeResource(ctx, targetURI); err != nil {
		t.Fatalf("UnsubscribeResource failed: %v", err)
	}

	// Prompts list & required argument validation.
	prompts, err := client.ListAllPrompts(ctx)
	if err != nil || len(prompts) != 1 || prompts[0].Name != "code_review" {
		t.Fatalf("ListAllPrompts failed: %v %+v", err, prompts)
	}
	if _, err := client.GetPrompt(ctx, "code_review", map[string]string{}); err == nil {
		t.Fatalf("expected missing required prompt argument error")
	} else {
		var rpcErr *Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != CodeInvalidParams {
			t.Fatalf("expected CodeInvalidParams on missing prompt arg, got %v", err)
		}
	}
	pr, err := client.GetPrompt(ctx, "code_review", map[string]string{"package": "rawgo/mcp"})
	if err != nil || len(pr.Messages) != 1 {
		t.Fatalf("GetPrompt failed: %v %+v", err, pr)
	}
	msgTxt, _ := pr.Messages[0].Content.(TextContent)
	if !strings.Contains(msgTxt.Text, "rawgo/mcp") {
		t.Fatalf("unexpected prompt message: %q", msgTxt.Text)
	}
}

func TestProtocolVersionNegotiationAndInitializeGuard(t *testing.T) {
	srv := NewServer(ServerConfig{Name: "guard-srv", Version: "1.0.0"})
	_ = srv.RegisterTool(Tool{Name: "noop"}, func(_ context.Context, _ *CallContext, _ map[string]any) (*CallToolResult, error) {
		return NewTextResult("ok"), nil
	})

	// 1. Negotiate 2024-11-05 explicitly.
	c2024, cleanup2024 := startMemoryPair(t, srv, ClientConfig{
		ProtocolVersion: ProtocolVersion20241105,
	})
	if got := c2024.NegotiatedProtocolVersion(); got != ProtocolVersion20241105 {
		t.Fatalf("expected negotiated 2024-11-05, got %q", got)
	}
	cleanup2024()

	// 2. SkipHandshake client attempting operational call before initialize must be rejected,
	// while Ping before initialize must succeed!
	cRaw, cleanupRaw := startMemoryPair(t, srv, ClientConfig{
		SkipHandshake: true,
	})
	defer cleanupRaw()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := cRaw.Ping(ctx); err != nil {
		t.Fatalf("Ping before initialize should succeed, got: %v", err)
	}
	if _, err := cRaw.ListTools(ctx, ""); err == nil {
		t.Fatalf("ListTools before initialize must fail")
	} else {
		var rpcErr *Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != CodeNotInitialized {
			t.Fatalf("expected CodeNotInitialized (%d), got %v", CodeNotInitialized, err)
		}
	}
	// Now complete handshake and confirm ListTools works.
	if _, err := cRaw.Handshake(ctx); err != nil {
		t.Fatalf("Handshake failed: %v", err)
	}
	if _, err := cRaw.ListTools(ctx, ""); err != nil {
		t.Fatalf("ListTools after Handshake failed: %v", err)
	}
}

func TestJSONRPCBatchErrorsAndBoundedSize(t *testing.T) {
	srv := NewServer(ServerConfig{
		Name:               "wire-srv",
		Version:            "1.0.0",
		MaxMessageBytes:    512,
		AllowUninitialized: true,
	})
	_ = srv.RegisterTool(Tool{Name: "echo"}, func(_ context.Context, _ *CallContext, args map[string]any) (*CallToolResult, error) {
		v, _ := args["msg"].(string)
		return NewTextResult(v), nil
	})

	var outBuf bytes.Buffer
	lines := strings.Join([]string{
		`{bad json`,
		`[]`,
		`{"jsonrpc":"1.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":1.5,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":null,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":"unknown/method"}`,
		`[{"jsonrpc":"2.0","method":"notifications/initialized"},{"jsonrpc":"2.0","id":"b1","method":"tools/call","params":{"name":"echo","arguments":{"msg":"hi"}}},{"jsonrpc":"2.0","id":"b2","method":"nope"}]`,
		`{"jsonrpc":"2.0","id":99,"method":"tools/call","params":{"name":"echo","arguments":{"msg":"` + strings.Repeat("x", 600) + `"}}}`,
	}, "\n") + "\n"

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := ServeIO(ctx, srv, strings.NewReader(lines), &outBuf); err != nil {
		t.Fatalf("ServeIO failed: %v", err)
	}

	respLines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	if len(respLines) != 8 {
		t.Fatalf("expected 8 response frames, got %d:\n%s", len(respLines), outBuf.String())
	}

	codeCounts := make(map[int]int)
	batchFound := false
	for idx, rawLine := range respLines {
		trimmed := strings.TrimSpace(rawLine)
		if strings.HasPrefix(trimmed, "[") {
			var batchResp []Response
			if err := json.Unmarshal([]byte(trimmed), &batchResp); err != nil {
				t.Fatalf("batch frame %d unmarshal failed: %v", idx, err)
			}
			if len(batchResp) != 2 {
				t.Fatalf("expected 2 batch responses, got %d", len(batchResp))
			}
			batchFound = true
			continue
		}
		var r Response
		if err := json.Unmarshal([]byte(trimmed), &r); err != nil {
			t.Fatalf("frame %d unmarshal failed: %v (%s)", idx, err, trimmed)
		}
		if r.Error == nil {
			t.Fatalf("frame %d expected error response, got %+v", idx, r)
		}
		codeCounts[r.Error.Code]++
	}
	if !batchFound {
		t.Fatal("expected JSON-RPC batch response array frame")
	}
	if codeCounts[CodeParseError] != 1 {
		t.Fatalf("expected 1 CodeParseError, got %d (%v)", codeCounts[CodeParseError], codeCounts)
	}
	if codeCounts[CodeInvalidRequest] != 5 {
		t.Fatalf("expected 5 CodeInvalidRequest frames, got %d (%v)", codeCounts[CodeInvalidRequest], codeCounts)
	}
	if codeCounts[CodeMethodNotFound] != 1 {
		t.Fatalf("expected 1 CodeMethodNotFound, got %d (%v)", codeCounts[CodeMethodNotFound], codeCounts)
	}
}

func TestRealContextCancellationOverIOAndHTTP(t *testing.T) {
	runCancelTest := func(t *testing.T, mode string) {
		started := make(chan struct{})
		cancelledInHandler := make(chan error, 1)

		srv := NewServer(ServerConfig{Name: "cancel-srv", Version: "1.0.0"})
		err := RegisterTypedTool(srv, ToolSpec{
			Name: "slow_op",
		}, func(ctx context.Context, _ *CallContext, _ struct{}) (string, error) {
			close(started)
			<-ctx.Done()
			cancelledInHandler <- ctx.Err()
			return "", ctx.Err()
		})
		if err != nil {
			t.Fatal(err)
		}

		var client *Client
		var cleanup func()
		if mode == "io" {
			client, cleanup = startMemoryPair(t, srv, ClientConfig{})
		} else {
			mcpHandler := NewHTTPHandler(srv, HTTPConfig{ForceSSE: true})
			httpSrv := httptest.NewServer(mcpHandler)
			c, err := DialHTTP(context.Background(), httpSrv.URL, HTTPClientConfig{})
			if err != nil {
				httpSrv.Close()
				t.Fatalf("DialHTTP failed: %v", err)
			}
			client = c
			cleanup = func() {
				_ = client.Close()
				_ = mcpHandler.Close()
				httpSrv.Close()
			}
		}
		defer cleanup()

		callCtx, callCancel := context.WithCancel(context.Background())
		doneCall := make(chan error, 1)
		go func() {
			_, cErr := client.CallTool(callCtx, "slow_op", struct{}{})
			doneCall <- cErr
		}()

		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatalf("[%s] tool handler never started", mode)
		}

		callCancel()

		select {
		case hErr := <-cancelledInHandler:
			if !errors.Is(hErr, context.Canceled) {
				t.Fatalf("[%s] handler ctx.Err() = %v, want context.Canceled", mode, hErr)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("[%s] server handler context was not cancelled by notifications/cancelled", mode)
		}

		select {
		case cErr := <-doneCall:
			if !errors.Is(cErr, context.Canceled) {
				t.Fatalf("[%s] client CallTool err = %v, want context.Canceled", mode, cErr)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("[%s] client CallTool did not return after cancel", mode)
		}
	}

	t.Run("MemoryPipe_Stdio", func(t *testing.T) { runCancelTest(t, "io") })
	t.Run("StreamableHTTP_SSE", func(t *testing.T) { runCancelTest(t, "http") })
}

func TestStreamableHTTPTransportAndSecurityBoundaries(t *testing.T) {
	srv, _ := setupFeatureServer(t, 0)

	const secretToken = "rawgo-secret-token-2026"
	mcpHandler := NewHTTPHandler(srv, HTTPConfig{
		AllowedOrigins:  []string{"https://console.rawgo.local"},
		Authenticator:   BearerTokenAuthenticator(secretToken, "operator-alice"),
		MaxMessageBytes: 64 * 1024,
	})
	httpSrv := httptest.NewServer(mcpHandler)
	defer func() {
		_ = mcpHandler.Close()
		httpSrv.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Missing Bearer token -> 401 Unauthorized.
	if _, err := DialHTTP(ctx, httpSrv.URL, HTTPClientConfig{}); err == nil {
		t.Fatalf("expected 401 Unauthorized when BearerToken is missing")
	} else {
		var httpErr *HTTPError
		if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 HTTPError, got %v", err)
		}
	}

	// 2. Wrong Bearer token -> 401 Unauthorized.
	if _, err := DialHTTP(ctx, httpSrv.URL, HTTPClientConfig{BearerToken: "wrong"}); err == nil {
		t.Fatalf("expected 401 Unauthorized when BearerToken is invalid")
	}

	// 3. Cross-Origin Browser Attack -> 403 Forbidden.
	if _, err := DialHTTP(ctx, httpSrv.URL, HTTPClientConfig{
		BearerToken: secretToken,
		Origin:      "https://evil-attacker.example",
	}); err == nil {
		t.Fatalf("expected 403 Forbidden for untrusted Origin")
	} else {
		var httpErr *HTTPError
		if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 HTTPError for untrusted Origin, got %v", err)
		}
	}

	// 4. Sandboxed null Origin -> 403 Forbidden.
	if _, err := DialHTTP(ctx, httpSrv.URL, HTTPClientConfig{
		BearerToken: secretToken,
		Origin:      "null",
	}); err == nil {
		t.Fatalf("expected 403 Forbidden for null Origin")
	}

	// 5. DNS-Rebinding Attack (forged non-loopback Host header) -> 403 Forbidden.
	rebindReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, httpSrv.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	rebindReq.Host = "rebind.attacker.evil:8080"
	rebindReq.Header.Set("Authorization", "Bearer "+secretToken)
	rebindResp, err := http.DefaultClient.Do(rebindReq)
	if err != nil {
		t.Fatalf("DNS rebinding test HTTP call failed: %v", err)
	}
	_ = rebindResp.Body.Close()
	if rebindResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on DNS-rebinding Host header, got %d", rebindResp.StatusCode)
	}

	// 6. Authenticated + allowlisted Origin client: full bidirectional SSE + server push + DELETE session!
	var pushedToolsChanged atomic.Int32
	var pushedResource atomic.Value

	client, err := DialHTTP(ctx, httpSrv.URL, HTTPClientConfig{
		ClientInfo:  Implementation{Name: "http-agent", Version: "1.0.0"},
		BearerToken: secretToken,
		Origin:      "https://console.rawgo.local",
		Roots:       []Root{{URI: "file:///srv/project", Name: "project"}},
		SamplingHandler: func(_ context.Context, req SamplingRequest) (*SamplingResult, error) {
			txt, _ := req.Messages[0].Content.(TextContent)
			return &SamplingResult{
				Role:    "assistant",
				Model:   "rawgo-http-llm",
				Content: TextContent{Text: "http-sampled:" + txt.Text},
			}, nil
		},
		OnToolsChanged: func() {
			pushedToolsChanged.Add(1)
		},
		OnResourceUpdated: func(uri string) {
			pushedResource.Store(uri)
		},
	})
	if err != nil {
		t.Fatalf("DialHTTP with valid token & origin failed: %v", err)
	}

	sid := client.SessionID()
	if len(sid) < 32 {
		t.Fatalf("expected cryptographic Mcp-Session-Id, got %q", sid)
	}

	// Non-streaming POST (application/json response) + verified AuthInfo principal!
	bundleRes, err := client.CallTool(ctx, "inspect_bundle", map[string]any{"target": "http"})
	if err != nil {
		t.Fatalf("inspect_bundle over HTTP failed: %v", err)
	}
	if got := FirstText(bundleRes); !strings.Contains(got, "principal=operator-alice") {
		t.Fatalf("expected principal=operator-alice in tool CallContext, got %q", got)
	}

	// Streaming POST upgrading automatically to text/event-stream for progress + bidirectional sampling + roots!
	var httpProgress []float64
	var hpMu sync.Mutex
	sumRes, err := client.CallToolWithOptions(ctx, CallToolOptions{
		Name:      "agent_summarize",
		Arguments: map[string]any{"topic": "http-sse"},
		OnProgress: func(pn ProgressNotification) {
			hpMu.Lock()
			httpProgress = append(httpProgress, pn.Progress)
			hpMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("agent_summarize over Streamable HTTP SSE failed: %v", err)
	}
	if got := FirstText(sumRes); got != "roots=1 model=rawgo-http-llm summary=http-sampled:Topic=http-sse Roots=1" {
		t.Fatalf("unexpected HTTP sampling summary: %q", got)
	}
	hpMu.Lock()
	gotProgCount := len(httpProgress)
	hpMu.Unlock()
	if gotProgCount != 3 {
		t.Fatalf("expected 3 SSE progress events over HTTP POST, got %d", gotProgCount)
	}

	// Server-initiated push over GET text/event-stream.
	if err := client.SubscribeResource(ctx, "rawgo://system/status"); err != nil {
		t.Fatalf("SubscribeResource over HTTP failed: %v", err)
	}
	srv.NotifyToolsChanged()
	srv.NotifyResourceUpdated("rawgo://system/status")

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if pushedToolsChanged.Load() >= 1 && pushedResource.Load() == "rawgo://system/status" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pushedToolsChanged.Load() < 1 || pushedResource.Load() != "rawgo://system/status" {
		t.Fatalf("GET SSE push notifications did not arrive: toolsChanged=%d resource=%v", pushedToolsChanged.Load(), pushedResource.Load())
	}

	// Close client (which sends DELETE Mcp-Session-Id) and verify session is terminated (404 Not Found).
	if err := client.Close(); err != nil {
		t.Fatalf("client.Close failed: %v", err)
	}

	postAfterDelete, _ := http.NewRequestWithContext(ctx, http.MethodPost, httpSrv.URL, strings.NewReader(`{"jsonrpc":"2.0","id":9,"method":"ping"}`))
	postAfterDelete.Header.Set("Content-Type", "application/json")
	postAfterDelete.Header.Set("Authorization", "Bearer "+secretToken)
	postAfterDelete.Header.Set("Origin", "https://console.rawgo.local")
	postAfterDelete.Header.Set(HeaderSessionID, sid)
	delCheckResp, err := http.DefaultClient.Do(postAfterDelete)
	if err != nil {
		t.Fatalf("post-DELETE check failed: %v", err)
	}
	_, _ = io.Copy(io.Discard, delCheckResp.Body)
	_ = delCheckResp.Body.Close()
	if delCheckResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 Not Found when reusing terminated Mcp-Session-Id, got %d", delCheckResp.StatusCode)
	}
}

func TestConcurrentMultiplexedCallsRaceSafe(t *testing.T) {
	srv, _ := setupFeatureServer(t, 0)
	client, cleanup := startMemoryPair(t, srv, ClientConfig{
		Roots: []Root{{URI: "file:///concurrent"}},
		SamplingHandler: func(_ context.Context, req SamplingRequest) (*SamplingResult, error) {
			txt, _ := req.Messages[0].Content.(TextContent)
			return &SamplingResult{
				Role:    "assistant",
				Model:   "race-model",
				Content: TextContent{Text: txt.Text},
			}, nil
		},
	})
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	const workers = 16
	var wg sync.WaitGroup
	errCh := make(chan error, workers*3)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			q := fmt.Sprintf("item-%d", id)
			out, err := CallTypedTool[searchOutput](ctx, client, "search_docs", searchInput{
				Query: q,
				Limit: 2,
			})
			if err != nil {
				errCh <- err
				return
			}
			if out.Count != 2 || !strings.HasPrefix(out.Matches[0], q+":") {
				errCh <- fmt.Errorf("mismatched multiplexed response for %s: %+v", q, out)
			}

			rc, err := client.ReadResource(ctx, fmt.Sprintf("rawgo://tables/orders/rows/%d", id))
			if err != nil || len(rc) != 1 {
				errCh <- fmt.Errorf("ReadResource %d failed: %v", id, err)
				return
			}

			_, err = client.CallToolWithOptions(ctx, CallToolOptions{
				Name:      "agent_summarize",
				Arguments: map[string]any{"topic": q},
				OnProgress: func(_ ProgressNotification) {
				},
			})
			if err != nil {
				errCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent worker error: %v", err)
	}
}
