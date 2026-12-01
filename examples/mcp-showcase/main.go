package main

import (
	"context"
	"fmt"
	"net/http/httptest"
	"time"

	"github.com/ericsonweah/rawgo/primitives/mcp"
)

type OrderLookupInput struct {
	OrderID string `json:"orderId" mcp:"desc=Order identifier,required,minLen=3"`
}

type OrderLookupOutput struct {
	OrderID string `json:"orderId" mcp:"required"`
	Status  string `json:"status" mcp:"required"`
	Total   int    `json:"total" mcp:"required"`
}

func runDemo() (string, string, string, error) {
	return runDemoWithProtocol(mcp.LatestProtocolVersion)
}

func runDemoWithProtocol(protocolVersion string) (string, string, string, error) {
	srv := mcp.NewServer(mcp.ServerConfig{
		Name:                    "rawgo-commerce-mcp",
		Version:                 "1.0.0",
		MaxBatchSize:            32,
		MaxConcurrentBatchCalls: 8,
	})

	if err := mcp.RegisterTypedTool(srv, mcp.ToolSpec{
		Name:        "lookup_order",
		Description: "Fetches order status and total cents by OrderID",
	}, func(ctx context.Context, cc *mcp.CallContext, in OrderLookupInput) (OrderLookupOutput, error) {
		_ = cc.ReportProgress(1, 2, "loading order record")
		sample, err := cc.CreateMessage(ctx, mcp.SamplingRequest{
			MaxTokens: 64,
			Messages: []mcp.SamplingMessage{{
				Role:    "user",
				Content: mcp.TextContent{Text: "Summarize order " + in.OrderID},
			}},
		})
		status := "paid"
		if err == nil && sample != nil {
			if txt, ok := sample.Content.(mcp.TextContent); ok && txt.Text != "" {
				status = txt.Text
			}
		}
		return OrderLookupOutput{
			OrderID: in.OrderID,
			Status:  status,
			Total:   4900,
		}, nil
	}); err != nil {
		return "", "", "", err
	}

	if err := srv.RegisterResourceTemplate(mcp.ResourceTemplate{
		URITemplate: "db://orders/{id}",
		Name:        "Order Record",
		MIMEType:    "application/json",
	}, func(_ context.Context, _ *mcp.CallContext, uri string, vars map[string]string) ([]mcp.ResourceContents, error) {
		return []mcp.ResourceContents{{
			URI:      uri,
			MIMEType: "application/json",
			Text:     fmt.Sprintf(`{"id":%q,"currency":"USD"}`, vars["id"]),
		}}, nil
	}); err != nil {
		return "", "", "", err
	}

	const apiToken = "mcp-showcase-secret-token"
	handler := mcp.NewHTTPHandler(srv, mcp.HTTPConfig{
		AllowedOrigins:     []string{"https://studio.rawgo.local"},
		Authenticator:      mcp.BearerTokenAuthenticator(apiToken, "agent-runner"),
		SessionIdleTimeout: 5 * time.Minute,
	})
	defer handler.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stopReaper := handler.StartIdleReaper(ctx, time.Minute)
	defer stopReaper()

	httpSrv := httptest.NewServer(handler)
	defer httpSrv.Close()

	client, err := mcp.DialHTTP(ctx, httpSrv.URL, mcp.HTTPClientConfig{
		ProtocolVersion: protocolVersion,
		ClientInfo:      mcp.Implementation{Name: "showcase-client", Version: "1.0.0"},
		BearerToken: apiToken,
		Origin:          "https://studio.rawgo.local",
		SamplingHandler: func(_ context.Context, _ mcp.SamplingRequest) (*mcp.SamplingResult, error) {
			return &mcp.SamplingResult{
				Role:    "assistant",
				Model:   "rawgo-local-sampler",
				Content: mcp.TextContent{Text: "verified-paid"},
			}, nil
		},
	})
	if err != nil {
		return "", "", "", err
	}
	defer client.Close()

	out, err := mcp.CallTypedTool[OrderLookupOutput](ctx, client, "lookup_order", OrderLookupInput{OrderID: "ORD-900"})
	if err != nil {
		return "", "", "", err
	}

	resContents, err := client.ReadResource(ctx, "db://orders/ORD-900")
	if err != nil {
		return "", "", "", fmt.Errorf("ReadResource failed: %w", err)
	}
	if len(resContents) == 0 {
		return "", "", "", fmt.Errorf("ReadResource returned no contents")
	}

	return client.NegotiatedProtocolVersion(), out.Status, resContents[0].Text, nil
}

func main() {
	protoVer, status, resJSON, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("mcp-showcase protocol=%s status=%s resource=%s\n", protoVer, status, resJSON)
}
