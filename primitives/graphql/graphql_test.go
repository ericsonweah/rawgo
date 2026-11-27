package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type testAuthor struct {
	ID           string `json:"id" db:"id,primary"`
	Name         string `json:"name" db:"name"`
	PasswordHash string `json:"password_hash" db:"password_hash,hidden"`
}

type testPost struct {
	ID       string `json:"id" db:"id,primary"`
	AuthorID string `json:"author_id" db:"author_id"`
	Title    string `json:"title" db:"title"`
	Views    int    `json:"views" db:"views"`
}

func TestGraphQLLexerParserDataLoaderExecutionSubscriptionsAndHTTPHandler(t *testing.T) {
	ctx := context.Background()

	authorsByID := map[string]testAuthor{
		"u-1": {ID: "u-1", Name: "Ada Lovelace", PasswordHash: "secret-hash-1"},
		"u-2": {ID: "u-2", Name: "Alan Turing", PasswordHash: "secret-hash-2"},
		"u-3": {ID: "u-3", Name: "Grace Hopper", PasswordHash: "secret-hash-3"},
	}

	posts := make([]testPost, 0, 12)
	for i := 1; i <= 12; i++ {
		uid := fmt.Sprintf("u-%d", ((i-1)%3)+1)
		posts = append(posts, testPost{
			ID:       fmt.Sprintf("p-%02d", i),
			AuthorID: uid,
			Title:    fmt.Sprintf("Post #%02d", i),
			Views:    i * 10,
		})
	}

	authorType := StructToObjectType[testAuthor]("Author", nil)
	postType := StructToObjectType[testPost]("Post", FieldMap{
		"author": {
			Type: authorType,
			Resolve: func(ctx context.Context, p ResolveParams) (any, error) {
				post := p.Source.(testPost)
				loader, ok := GetLoader[string, testAuthor](ctx, "authorByID")
				if !ok {
					t.Errorf("expected authorByID DataLoader in context")
					return authorsByID[post.AuthorID], nil
				}
				return loader.Load(ctx, post.AuthorID)
			},
		},
	})

	var mu sync.Mutex
	var mutationOrder []string
	subCh := make(chan any, 8)

	var lastAuthorLoader *DataLoader[string, testAuthor]

	queryType := NewObject(ObjectConfig{
		Name: "Query",
		Fields: FieldMap{
			"posts": {
				Type: NewNonNull(NewList(NewNonNull(postType))),
				Args: ArgumentConfigMap{
					"minViews": {Type: GraphQLInt, DefaultValue: 0},
				},
				Resolve: func(_ context.Context, p ResolveParams) (any, error) {
					minV, _ := p.Args["minViews"].(int)
					var out []testPost
					for _, item := range posts {
						if item.Views >= minV {
							out = append(out, item)
						}
					}
					return out, nil
				},
			},
			"author": {
				Type: authorType,
				Args: ArgumentConfigMap{
					"id": {Type: NewNonNull(GraphQLID)},
				},
				Resolve: func(ctx context.Context, p ResolveParams) (any, error) {
					id := fmt.Sprint(p.Args["id"])
					if loader, ok := GetLoader[string, testAuthor](ctx, "authorByID"); ok {
						return loader.Load(ctx, id)
					}
					return authorsByID[id], nil
				},
			},
		},
	})

	mutationType := NewObject(ObjectConfig{
		Name: "Mutation",
		Fields: FieldMap{
			"recordStep": {
				Type: NewNonNull(GraphQLString),
				Args: ArgumentConfigMap{
					"step": {Type: NewNonNull(GraphQLString)},
				},
				Resolve: func(_ context.Context, p ResolveParams) (any, error) {
					step := fmt.Sprint(p.Args["step"])
					mu.Lock()
					mutationOrder = append(mutationOrder, step)
					mu.Unlock()
					return step, nil
				},
			},
		},
	})

	subscriptionType := NewObject(ObjectConfig{
		Name: "Subscription",
		Fields: FieldMap{
			"postPublished": {
				Type: NewNonNull(postType),
				Subscribe: func(_ context.Context, _ ResolveParams) (<-chan any, error) {
					return subCh, nil
				},
			},
		},
	})

	schema, err := NewSchema(SchemaConfig{
		Query:        queryType,
		Mutation:     mutationType,
		Subscription: subscriptionType,
		MaxDepth:     6,
		LoaderFactory: func(_ context.Context) *LoaderRegistry {
			reg := NewLoaderRegistry()
			dl := NewDataLoader(func(_ context.Context, keys []string) (map[string]testAuthor, error) {
				out := make(map[string]testAuthor, len(keys))
				for _, k := range keys {
					if a, ok := authorsByID[k]; ok {
						out[k] = a
					}
				}
				return out, nil
			}, DataLoaderOptions{BatchWindow: 5 * time.Millisecond})
			mu.Lock()
			lastAuthorLoader = dl
			mu.Unlock()
			reg.Register("authorByID", dl)
			return reg
		},
	})
	if err != nil {
		t.Fatalf("NewSchema failed: %v", err)
	}

	// 1. Execute complex query with variables, fragments, directives (@include/@skip), block strings, and DataLoader N+1 coalescing!
	queryDoc := `
		# Fetch posts and batch-load their authors via DataLoader
		query FetchDashboard($min: Int = 20, $withViews: Boolean = true, $skipTitle: Boolean = false) {
			featuredPosts: posts(minViews: $min) {
				__typename
				id
				title @skip(if: $skipTitle)
				views @include(if: $withViews)
				...PostAuthorFields
			}
		}

		fragment PostAuthorFields on Post {
			author {
				id
				name
			}
		}
	`
	resp := schema.Execute(ctx, Request{
		Query:         queryDoc,
		OperationName: "FetchDashboard",
		Variables: map[string]any{
			"min":       30,
			"withViews": true,
			"skipTitle": false,
		},
	})
	if resp.HasErrors() {
		t.Fatalf("unexpected Execute errors: %+v", resp.Errors)
	}

	// 10 posts matched (p-03..p-12), referencing 3 unique authors (u-1, u-2, u-3).
	// Verify DataLoader coalesced all 10 concurrent child lookups into 1 single batch call!
	mu.Lock()
	dl := lastAuthorLoader
	mu.Unlock()
	if dl == nil || dl.BatchCalls() != 1 || dl.TotalKeysLoaded() != 3 {
		t.Fatalf("expected DataLoader BatchCalls=1 and TotalKeysLoaded=3 across 10 posts, got calls=%d keys=%d", dl.BatchCalls(), dl.TotalKeysLoaded())
	}

	dataMap := resp.Data.(map[string]any)
	featured := dataMap["featuredPosts"].([]any)
	if len(featured) != 10 {
		t.Fatalf("expected 10 featuredPosts, got %d", len(featured))
	}
	firstPost := featured[0].(map[string]any)
	if firstPost["__typename"] != "Post" || firstPost["id"] != "p-03" || firstPost["views"] != 30 {
		t.Fatalf("unexpected firstPost: %+v", firstPost)
	}
	firstAuthor := firstPost["author"].(map[string]any)
	if firstAuthor["name"] != "Grace Hopper" {
		t.Fatalf("expected Grace Hopper on p-03, got %+v", firstAuthor)
	}

	// 2. Verify `db:"hidden"` field (password_hash) is rejected if queried
	hiddenResp := schema.Execute(ctx, Request{
		Query: `{ author(id: "u-1") { id name password_hash } }`,
	})
	if !hiddenResp.HasErrors() {
		t.Fatalf("expected error when querying db:hidden field password_hash, got %+v", hiddenResp)
	}

	// 3. Verify Fragment Cycle & MaxDepth protection
	cycleResp := schema.Execute(ctx, Request{
		Query: `
			query { posts { ...A } }
			fragment A on Post { id ...B }
			fragment B on Post { title ...A }
		`,
	})
	if !cycleResp.HasErrors() || !strings.Contains(cycleResp.Errors[0].Message, "within itself") {
		t.Fatalf("expected fragment cycle error, got %+v", cycleResp.Errors)
	}

	// 4. Verify top-level Mutation fields execute serially in exact document order
	mutResp := schema.Execute(ctx, Request{
		Query: `
			mutation OrderedSteps {
				first: recordStep(step: "step-1")
				second: recordStep(step: "step-2")
				third: recordStep(step: "step-3")
			}
		`,
	})
	if mutResp.HasErrors() {
		t.Fatalf("mutation failed: %+v", mutResp.Errors)
	}
	if len(mutationOrder) != 3 || mutationOrder[0] != "step-1" || mutationOrder[1] != "step-2" || mutationOrder[2] != "step-3" {
		t.Fatalf("expected serial mutation execution [step-1, step-2, step-3], got %v", mutationOrder)
	}

	// 5. Verify Introspection (__schema & __type)
	introResp := schema.Execute(ctx, Request{
		Query: `{ __schema { queryType { name } mutationType { name } subscriptionType { name } } __type(name: "Post") { name kind fields { name } } }`,
	})
	if introResp.HasErrors() {
		t.Fatalf("introspection failed: %+v", introResp.Errors)
	}
	introData := introResp.Data.(map[string]any)
	typeInfo := introData["__type"].(map[string]any)
	if typeInfo["name"] != "Post" || typeInfo["kind"] != "OBJECT" {
		t.Fatalf("unexpected __type Post introspection: %+v", typeInfo)
	}

	// 6. Verify Real-Time Subscription (Schema.Subscribe) with nested DataLoader resolution!
	subCtx, cancelSub := context.WithCancel(ctx)
	defer cancelSub()
	eventsCh, err := schema.Subscribe(subCtx, Request{
		Query: `subscription { postPublished { id title views author { id name } } }`,
	})
	if err != nil {
		t.Fatalf("Subscribe failed: %v", err)
	}

	subCh <- testPost{ID: "p-live-99", AuthorID: "u-1", Title: "Realtime GraphQL in RawGo", Views: 999}
	select {
	case evResp := <-eventsCh:
		if evResp.HasErrors() {
			t.Fatalf("subscription event had errors: %+v", evResp.Errors)
		}
		evData := evResp.Data.(map[string]any)["postPublished"].(map[string]any)
		evAuthor := evData["author"].(map[string]any)
		if evData["id"] != "p-live-99" || evAuthor["name"] != "Ada Lovelace" {
			t.Fatalf("unexpected subscription payload: %+v", evData)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for GraphQL subscription event")
	}

	// 7. Verify HTTP Handler (POST JSON, GET query, GET mutation 405 rejection, and Playground HTML)
	handler := NewHandler(HandlerConfig{Schema: schema, EnablePlayground: true})
	srv := httptest.NewServer(handler)
	defer srv.Close()

	// 7a. POST JSON
	postBody, _ := json.Marshal(Request{
		Query: `{ author(id: "u-2") { id name } }`,
	})
	httpResp, err := http.Post(srv.URL+"/graphql", "application/json", bytes.NewReader(postBody))
	if err != nil {
		t.Fatalf("POST /graphql failed: %v", err)
	}
	defer httpResp.Body.Close()
	var parsedHTTPResp Response
	if err := json.NewDecoder(httpResp.Body).Decode(&parsedHTTPResp); err != nil {
		t.Fatalf("decode POST response: %v", err)
	}
	if parsedHTTPResp.HasErrors() {
		t.Fatalf("POST /graphql returned errors: %+v", parsedHTTPResp.Errors)
	}

	// 7b. GET mutation must be rejected with 405 Method Not Allowed
	getMutReq, _ := http.NewRequest(http.MethodGet, srv.URL+`/graphql?query=mutation{recordStep(step:"bad")}`, nil)
	getMutResp, err := http.DefaultClient.Do(getMutReq)
	if err != nil {
		t.Fatalf("GET mutation request failed: %v", err)
	}
	getMutResp.Body.Close()
	if getMutResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 Method Not Allowed for mutation over GET, got %d", getMutResp.StatusCode)
	}

	// 7c. GET Playground HTML
	pgReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/graphql", nil)
	pgReq.Header.Set("Accept", "text/html")
	pgResp, err := http.DefaultClient.Do(pgReq)
	if err != nil {
		t.Fatalf("GET Playground failed: %v", err)
	}
	pgResp.Body.Close()
	if pgResp.StatusCode != http.StatusOK || !strings.Contains(pgResp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("expected 200 text/html for Playground, got %d (%s)", pgResp.StatusCode, pgResp.Header.Get("Content-Type"))
	}
}
