package mvc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/graphql"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

type gqlAuthor struct {
	ID        string `json:"id" db:"id,primary"`
	Name      string `json:"name" db:"name,required"`
	Email     string `json:"email" db:"email,required,unique"`
	APISecret string `json:"api_secret" db:"api_secret,hidden"`
}

func (gqlAuthor) TableName() string { return "gql_authors" }

type gqlArticle struct {
	ID       string `json:"id" db:"id,primary"`
	AuthorID string `json:"author_id" db:"author_id,required,index"`
	Title    string `json:"title" db:"title,required"`
	Body     string `json:"body" db:"body,required"`
	Views    int    `json:"views" db:"views,default=0"`
}

func (gqlArticle) TableName() string { return "gql_articles" }

func TestMVCGraphQLEngineDataLoaderEloquentAndMultiprotocolWS_TCP_UDP(t *testing.T) {
	// 1. Verify github.com/ericsonweah/rawgo/primitives/graphql is listed in mvc.IntegratedPrimitives()
	foundPrimitive := false
	for _, p := range mvc.IntegratedPrimitives() {
		if p.Name == "graphql" && p.ModulePath == "github.com/ericsonweah/rawgo/primitives/graphql" && p.Version == "v0.3.0" {
			foundPrimitive = true
			break
		}
	}
	if !foundPrimitive {
		t.Fatalf("expected github.com/ericsonweah/rawgo/primitives/graphql v0.3.0 in mvc.IntegratedPrimitives()")
	}

	ctx := context.Background()
	cfg, err := config.Load(config.WithMap(map[string]string{
		"APP_NAME":     "MVCGraphQLTest",
		"APP_ENV":      "testing",
		"APP_SECRET":   "super-secret-mvc-graphql-key-32b!",
		"DATA_DIR":     t.TempDir(),
		"UNIFIED_ADDR": "127.0.0.1:0",
	}))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	app, err := mvc.New(mvc.Options{
		Config:                  cfg,
		EnablePersistentSearch:  true,
		EnablePersistentVectors: true,
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	if err := mvc.AutoMigrate[gqlAuthor](ctx, app); err != nil {
		t.Fatalf("AutoMigrate gqlAuthor: %v", err)
	}
	if err := mvc.AutoMigrate[gqlArticle](ctx, app); err != nil {
		t.Fatalf("AutoMigrate gqlArticle: %v", err)
	}

	// Keep Hybrid RAG synchronized with gqlArticle
	unsubRAG := mvc.ObserveHybridRAG[gqlArticle](app)
	defer unsubRAG()

	// 2. Register N+1 Batching DataLoaders & Eloquent Models on app.GraphQL
	mvc.RegisterGraphQLBelongsToLoader[gqlAuthor](app, "authorByID", "id")
	mvc.RegisterGraphQLHasManyLoader[gqlArticle](app, "articlesByAuthorID", "author_id")

	authorObjType := mvc.RegisterGraphQLModel[gqlAuthor](app, mvc.GraphQLModelConfig[gqlAuthor]{
		TypeName: "Author",
		Singular: "author",
		Plural:   "authors",
	})

	articleObjType := mvc.RegisterGraphQLModel[gqlArticle](app, mvc.GraphQLModelConfig[gqlArticle]{
		TypeName: "Article",
		Singular: "article",
		Plural:   "articles",
		Fields: graphql.FieldMap{
			"author": {
				Type: authorObjType,
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					art := p.Source.(gqlArticle)
					loader, ok := graphql.GetLoader[string, gqlAuthor](ctx, "authorByID")
					if !ok {
						return nil, fmt.Errorf("missing authorByID loader")
					}
					return loader.Load(ctx, art.AuthorID)
				},
			},
		},
	})

	authorObjType.AddField("articles", &graphql.FieldDefinition{
		Name: "articles",
		Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(articleObjType))),
		Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
			au := p.Source.(gqlAuthor)
			loader, ok := graphql.GetLoader[string, []gqlArticle](ctx, "articlesByAuthorID")
			if !ok {
				return nil, fmt.Errorf("missing articlesByAuthorID loader")
			}
			items, err := loader.Load(ctx, au.ID)
			if err != nil {
				return nil, err
			}
			if items == nil {
				return []gqlArticle{}, nil
			}
			return items, nil
		},
	})

	// Seed 3 authors and 9 articles
	for i := 1; i <= 3; i++ {
		au := gqlAuthor{
			ID:        fmt.Sprintf("au-%d", i),
			Name:      fmt.Sprintf("Author %d", i),
			Email:     fmt.Sprintf("author%d@rawgo.dev", i),
			APISecret: fmt.Sprintf("top-secret-%d", i),
		}
		if err := mvc.Model[gqlAuthor](app).Create(ctx, &au); err != nil {
			t.Fatalf("Create author %d: %v", i, err)
		}
	}
	for i := 1; i <= 9; i++ {
		auID := fmt.Sprintf("au-%d", ((i-1)%3)+1)
		art := gqlArticle{
			ID:       fmt.Sprintf("art-%02d", i),
			AuthorID: auID,
			Title:    fmt.Sprintf("GraphQL Multiprotocol Engine Part %d", i),
			Body:     fmt.Sprintf("Zero-dependency recursive descent AST parser and N+1 DataLoader batching #%d.", i),
			Views:    i * 100,
		}
		if err := mvc.Model[gqlArticle](app).Create(ctx, &art); err != nil {
			t.Fatalf("Create article %d: %v", i, err)
		}
	}

	// 3. Execute GraphQL query resolving all 9 articles + their authors and verify DataLoader N+1 elimination (1 batch call for 3 unique authors!)
	qResp := app.GraphQL.Execute(ctx, graphql.Request{
		Query: `
			query ListArticles {
				articles(orderBy: "id", orderDesc: false) {
					id
					title
					views
					author {
						id
						name
						email
					}
				}
			}
		`,
	})
	if qResp.HasErrors() {
		t.Fatalf("ListArticles query failed: %+v", qResp.Errors)
	}
	batchCalls, totalKeys, _ := app.GraphQL.LastLoaderStats("authorByID")
	if batchCalls != 1 || totalKeys != 3 {
		t.Fatalf("expected authorByID DataLoader batchCalls=1 and totalKeys=3 across 9 articles, got calls=%d keys=%d", batchCalls, totalKeys)
	}

	// Verify db:"hidden" field (api_secret) is omitted from the Author GraphQL schema
	hiddenResp := app.GraphQL.Execute(ctx, graphql.Request{
		Query: `{ author(id: "au-1") { id name api_secret } }`,
	})
	if !hiddenResp.HasErrors() {
		t.Fatalf("expected GraphQL error when selecting db:hidden field api_secret, got %+v", hiddenResp)
	}

	// 4. Start Unified Server and verify HTTP, WebSocket, TCP, and UDP GraphQL Execution + Real-Time Subscriptions on the SAME host:port!
	if err := app.UnifiedServer.Start(ctx); err != nil {
		t.Fatalf("UnifiedServer.Start: %v", err)
	}
	addr := app.UnifiedServer.Addr()

	// 4a. HTTP POST /graphql on UnifiedServer
	httpReqBody, _ := json.Marshal(graphql.Request{
		Query: `{ ragSearch(query: "recursive descent AST parser DataLoader", topK: 2) }`,
	})
	httpRes, err := http.Post("http://"+addr+"/graphql", "application/json", bytes.NewReader(httpReqBody))
	if err != nil {
		t.Fatalf("HTTP POST /graphql failed: %v", err)
	}
	defer httpRes.Body.Close()
	var httpGQLResp graphql.Response
	if err := json.NewDecoder(httpRes.Body).Decode(&httpGQLResp); err != nil {
		t.Fatalf("decode HTTP GraphQL response: %v", err)
	}
	if httpGQLResp.HasErrors() {
		t.Fatalf("HTTP GraphQL ragSearch returned errors: %+v", httpGQLResp.Errors)
	}

	// 4b. WebSocket ("graphql.execute" & "graphql.subscribe")
	uniWS, err := rawunified.DialWS(ctx, "ws://"+addr+"/ws", rawunified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS failed: %v", err)
	}
	defer uniWS.Close(rawunified.CloseNormalClosure, "done")

	wsSubEvents := make(chan mvc.GraphQLSubscriptionEvent, 8)
	uniWS.On("graphql.next", func(c *rawunified.WSContext) error {
		var ev mvc.GraphQLSubscriptionEvent
		if err := c.Bind(&ev); err == nil {
			wsSubEvents <- ev
		}
		return nil
	})

	if _, err := uniWS.Call(ctx, "graphql.subscribe", mvc.GraphQLSubscriptionRequest{
		SubscriptionID: "ws-art-events",
		Query:          `subscription { articleEvents(stage: "created") }`,
	}); err != nil {
		t.Fatalf("WS graphql.subscribe failed: %v", err)
	}

	// 4c. TCP ("GRAPHQL.EXECUTE" & "GRAPHQL.SUBSCRIBE")
	tcpSubEvents := make(chan mvc.GraphQLSubscriptionEvent, 8)
	tcpCfg := rawunified.DefaultTCPClientConfig(addr)
	tcpCfg.PushHandler = func(env *rawunified.TCPEnvelope) {
		if strings.HasPrefix(env.Route, "graphql.next.") {
			var ev mvc.GraphQLSubscriptionEvent
			if json.Unmarshal(env.Payload, &ev) == nil {
				tcpSubEvents <- ev
			}
		}
	}
	tcpClient, err := rawunified.NewTCPClient(tcpCfg)
	if err != nil {
		t.Fatalf("NewTCPClient failed: %v", err)
	}
	defer tcpClient.Close()

	var tcpSubAck map[string]any
	if _, err := tcpClient.CallJSON(ctx, "GRAPHQL.SUBSCRIBE", mvc.GraphQLSubscriptionRequest{
		SubscriptionID: "tcp-art-events",
		Query:          `subscription { articleEvents(stage: "created") }`,
	}, &tcpSubAck); err != nil {
		t.Fatalf("TCP GRAPHQL.SUBSCRIBE failed: %v", err)
	}

	// 4d. UDP ("GRAPHQL.EXECUTE" & "GRAPHQL.SUBSCRIBE")
	udpSubEvents := make(chan mvc.GraphQLSubscriptionEvent, 8)
	udpCfg := rawunified.DefaultUDPClientConfig(addr)
	udpCfg.PushHandler = func(env *rawunified.UDPEnvelope) {
		if strings.HasPrefix(env.Route, "graphql.next.") {
			var ev mvc.GraphQLSubscriptionEvent
			if json.Unmarshal(env.Payload, &ev) == nil {
				udpSubEvents <- ev
			}
		}
	}
	udpClient, err := rawunified.NewUDPClient(udpCfg)
	if err != nil {
		t.Fatalf("NewUDPClient failed: %v", err)
	}
	defer udpClient.Close()

	var udpSubAck map[string]any
	if _, err := udpClient.CallJSON(ctx, "GRAPHQL.SUBSCRIBE", mvc.GraphQLSubscriptionRequest{
		SubscriptionID: "udp-art-events",
		Query:          `subscription { articleEvents(stage: "created") }`,
	}, &udpSubAck); err != nil {
		t.Fatalf("UDP GRAPHQL.SUBSCRIBE failed: %v", err)
	}

	// 5. Execute a GraphQL Mutation over TCP ("GRAPHQL.EXECUTE") to create art-10 ->
	//    Verify WS, TCP, and UDP GraphQL subscriptions all receive the real-time "graphql.next" event!
	var tcpMutResp graphql.Response
	if _, err := tcpClient.CallJSON(ctx, "GRAPHQL.EXECUTE", graphql.Request{
		Query: `
			mutation CreateNewArticle($in: JSON!) {
				createArticle(input: $in) {
					id
					title
					author {
						id
						name
					}
				}
			}
		`,
		Variables: map[string]any{
			"in": map[string]any{
				"id":        "art-10",
				"author_id": "au-1",
				"title":     "Live Multiprotocol GraphQL Subscription Event",
				"body":      "Created via TCP GRAPHQL.EXECUTE and broadcast to WS, TCP, and UDP subscriptions.",
				"views":     1000,
			},
		},
	}, &tcpMutResp); err != nil {
		t.Fatalf("TCP GRAPHQL.EXECUTE mutation failed: %v", err)
	}
	if tcpMutResp.HasErrors() {
		t.Fatalf("TCP GRAPHQL.EXECUTE mutation returned errors: %+v", tcpMutResp.Errors)
	}

	for _, entry := range []struct {
		proto string
		ch    <-chan mvc.GraphQLSubscriptionEvent
	}{
		{"WebSocket", wsSubEvents},
		{"TCP", tcpSubEvents},
		{"UDP", udpSubEvents},
	} {
		select {
		case ev := <-entry.ch:
			if ev.Result.HasErrors() {
				t.Fatalf("%s subscription event had errors: %+v", entry.proto, ev.Result.Errors)
			}
			dataMap, _ := ev.Result.Data.(map[string]any)
			artEvent, _ := dataMap["articleEvents"].(map[string]any)
			if artEvent["model_id"] != "art-10" || artEvent["stage"] != "created" {
				t.Fatalf("%s received unexpected articleEvents payload: %+v", entry.proto, artEvent)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s timed out waiting for GraphQL subscription event after createArticle mutation", entry.proto)
		}
	}

	// 6. Execute a GraphQL Query over UDP ("GRAPHQL.EXECUTE") to fetch the newly created art-10!
	var udpQueryResp graphql.Response
	if _, err := udpClient.CallJSON(ctx, "GRAPHQL.EXECUTE", graphql.Request{
		Query: `{ article(id: "art-10") { id title views author { id name } } }`,
	}, &udpQueryResp); err != nil {
		t.Fatalf("UDP GRAPHQL.EXECUTE query failed: %v", err)
	}
	if udpQueryResp.HasErrors() {
		t.Fatalf("UDP GRAPHQL.EXECUTE query returned errors: %+v", udpQueryResp.Errors)
	}
	udpArtData, _ := udpQueryResp.Data.(map[string]any)["article"].(map[string]any)
	if udpArtData["id"] != "art-10" || udpArtData["title"] != "Live Multiprotocol GraphQL Subscription Event" {
		t.Fatalf("unexpected UDP GraphQL article query data: %+v", udpArtData)
	}
}
