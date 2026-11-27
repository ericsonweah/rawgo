package graphql

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func buildV02TestSchema(tb testing.TB, slowGate <-chan struct{}) *Schema {
	tb.Helper()

	analyticsType := NewObject(ObjectConfig{
		Name: "Analytics",
		Fields: FieldMap{
			"impressions": {Type: NewNonNull(GraphQLInt)},
			"ctr":         {Type: NewNonNull(GraphQLFloat)},
		},
	})

	authorType := NewObject(ObjectConfig{
		Name: "Author",
		Fields: FieldMap{
			"id":   {Type: NewNonNull(GraphQLID)},
			"name": {Type: NewNonNull(GraphQLString)},
			"bio": {
				Type: GraphQLString,
				Resolve: func(ctx context.Context, p ResolveParams) (any, error) {
					if slowGate != nil {
						select {
						case <-slowGate:
						case <-ctx.Done():
							return nil, ctx.Err()
						}
					}
					src := p.Source.(map[string]any)
					return fmt.Sprintf("Detailed biography for %v", src["name"]), nil
				},
			},
		},
	})

	postType := NewObject(ObjectConfig{
		Name: "Post",
		Fields: FieldMap{
			"id":     {Type: NewNonNull(GraphQLID)},
			"title":  {Type: NewNonNull(GraphQLString)},
			"author": {Type: authorType},
			"analytics": {
				Type: analyticsType,
				Resolve: func(ctx context.Context, _ ResolveParams) (any, error) {
					if slowGate != nil {
						select {
						case <-slowGate:
						case <-ctx.Done():
							return nil, ctx.Err()
						}
					}
					return map[string]any{"impressions": 12500, "ctr": 0.084}, nil
				},
			},
		},
	})

	queryType := NewObject(ObjectConfig{
		Name: "Query",
		Fields: FieldMap{
			"post": {
				Type: postType,
				Args: ArgumentConfigMap{
					"id": {Type: NewNonNull(GraphQLID)},
				},
				Resolve: func(_ context.Context, p ResolveParams) (any, error) {
					id := fmt.Sprint(p.Args["id"])
					return map[string]any{
						"id":     id,
						"title":  "Zero-Dependency GraphQL v0.2",
						"author": map[string]any{"id": "u-1", "name": "Ada Lovelace"},
					}, nil
				},
			},
			"posts": {
				Type: NewNonNull(NewList(NewNonNull(postType))),
				Args: ArgumentConfigMap{
					"first": {Type: GraphQLInt, DefaultValue: 5},
					"limit": {Type: GraphQLInt},
				},
				Resolve: func(_ context.Context, p ResolveParams) (any, error) {
					n := 2
					if f, ok := p.Args["first"].(int); ok && f > 0 && f <= 10 {
						n = f
					}
					out := make([]map[string]any, n)
					for i := 0; i < n; i++ {
						out[i] = map[string]any{
							"id":     fmt.Sprintf("p-%d", i+1),
							"title":  fmt.Sprintf("Post %d", i+1),
							"author": map[string]any{"id": "u-1", "name": "Ada Lovelace"},
						}
					}
					return out, nil
				},
			},
		},
	})

	s, err := NewSchema(SchemaConfig{
		Query:    queryType,
		MaxDepth: 12,
	})
	if err != nil {
		tb.Fatalf("NewSchema failed: %v", err)
	}
	return s
}

func TestAnalyzeQuerySecurityDepthAliasesDirectivesRootFieldsComplexityAndCycles(t *testing.T) {
	schema := buildV02TestSchema(t, nil)

	query := `
		query Feed($count: Int = 10) {
			recent: posts(first: $count) {
				id
				title
				...PostExtra
				... on Post {
					analytics {
						impressions
					}
				}
			}
		}

		fragment PostExtra on Post {
			author {
				id
				name
			}
		}
	`
	policy := QuerySecurityPolicy{
		MaxDepth:           5,
		MaxAliases:         4,
		MaxDirectives:      4,
		MaxRootFields:      3,
		MaxComplexity:      200,
		DefaultFieldWeight: 1,
		FieldWeights: map[string]int{
			"Query.posts":    3,
			"Post.analytics": 5,
		},
	}

	// Expected cost calculation:
	// - author { id(1) + name(1) } => base(1) + 2 = 3
	// - analytics { impressions(1) } => base(5) + 1 = 6
	// - posts subfields: id(1) + title(1) + author(3) + analytics(6) = 11
	// - Query.posts(first: 10): 10 * (base(3) + 11) = 140
	rep, err := AnalyzeQuerySecurity(schema, query, "Feed", nil, policy)
	if err != nil {
		t.Fatalf("expected valid query to pass policy, got err=%v (rep=%+v)", err, rep)
	}
	if rep.Depth != 3 || rep.Aliases != 1 || rep.RootFields != 1 || rep.Complexity != 140 {
		t.Fatalf("unexpected security report: %+v", rep)
	}

	// 1. Exceed MaxComplexity via variable multiplier ($count = 50 => cost = 700 > 200)
	_, err = AnalyzeQuerySecurity(schema, query, "Feed", map[string]any{"count": 50}, policy)
	if err == nil || !strings.Contains(err.Error(), "MaxComplexity") {
		t.Fatalf("expected MaxComplexity violation error, got %v", err)
	}

	// 2. Exceed MaxAliases (alias-amplification DoS attack)
	aliasAttack := `{ a1: post(id:"1"){id} a2: post(id:"2"){id} a3: post(id:"3"){id} }`
	_, err = AnalyzeQuerySecurity(schema, aliasAttack, "", nil, QuerySecurityPolicy{
		MaxAliases:    2,
		MaxRootFields: 10,
	})
	if err == nil || !strings.Contains(err.Error(), "MaxAliases") {
		t.Fatalf("expected MaxAliases violation, got %v", err)
	}

	// 3. Exceed MaxRootFields & MaxDirectives & MaxDepth
	multiViolation := `{
		post(id: "1") @include(if: true) @skip(if: false) {
			author @include(if: true) { id }
		}
		posts(limit: 2) { id }
	}`
	repMulti, err := AnalyzeQuerySecurity(schema, multiViolation, "", nil, QuerySecurityPolicy{
		MaxDepth:      2,
		MaxDirectives: 2,
		MaxRootFields: 1,
	})
	if err == nil || len(repMulti.Violations) != 3 {
		t.Fatalf("expected all 3 violations (depth, directives, rootFields), got rep=%+v err=%v", repMulti, err)
	}

	// 4. Fragment cycle detection (both query string and direct cyclic AST)
	cycleQuery := `
		query { post(id: "1") { ...F1 } }
		fragment F1 on Post { id ...F2 }
		fragment F2 on Post { title ...F1 }
	`
	if _, err := AnalyzeQuerySecurity(schema, cycleQuery, "", nil, policy); err == nil || !strings.Contains(err.Error(), "within itself") {
		t.Fatalf("expected fragment cycle error from query string, got %v", err)
	}

	cyclicAST := &Document{
		Operations: []*OperationDefinition{{
			Operation:    OperationQuery,
			SelectionSet: []Selection{&FragmentSpread{Name: "LoopA"}},
		}},
		Fragments: map[string]*FragmentDefinition{
			"LoopA": {Name: "LoopA", TypeCondition: "Query", SelectionSet: []Selection{&FragmentSpread{Name: "LoopB"}}},
			"LoopB": {Name: "LoopB", TypeCondition: "Query", SelectionSet: []Selection{&FragmentSpread{Name: "LoopA"}}},
		},
	}
	if _, err := AnalyzeDocumentSecurity(schema, cyclicAST, "", nil, policy); err == nil || !strings.Contains(err.Error(), "within itself") {
		t.Fatalf("expected fragment cycle error on raw Document AST, got %v", err)
	}
}

func TestAutomaticPersistedQueriesAPQv1Protocol(t *testing.T) {
	ctx := context.Background()
	schema := buildV02TestSchema(t, nil)
	store := NewAPQStore(2)

	q1 := `query GetOne($id: ID!) { post(id: $id) { id title } }`
	h1 := ComputeQuerySHA256(q1)

	// 1. Hash-only cache miss -> PersistedQueryNotFound
	missResp := ExecuteWithAPQ(ctx, schema, store, Request{
		Variables:  map[string]any{"id": "p-10"},
		Extensions: WithAPQExtension(h1),
	})
	if !missResp.HasErrors() || missResp.Errors[0].Message != "PersistedQueryNotFound" ||
		missResp.Errors[0].Extensions["code"] != ErrCodePersistedQueryNotFound {
		t.Fatalf("expected PersistedQueryNotFound, got %+v", missResp)
	}

	// 2. Hash mismatch -> strict PersistedQueryHashMismatch rejection (and not cached!)
	badHash := strings.Repeat("a", 64)
	mismatchResp := ExecuteWithAPQ(ctx, schema, store, Request{
		Query:      q1,
		Variables:  map[string]any{"id": "p-10"},
		Extensions: WithAPQExtension(badHash),
	})
	if !mismatchResp.HasErrors() || mismatchResp.Errors[0].Extensions["code"] != ErrCodePersistedQueryHashMismatch {
		t.Fatalf("expected PersistedQueryHashMismatch, got %+v", mismatchResp)
	}
	if store.Len() != 0 {
		t.Fatalf("expected store to remain empty after hash mismatch, got %d", store.Len())
	}

	// 3. Valid {query, sha256Hash} -> registers & caches parsed AST and returns data
	regResp := ExecuteWithAPQ(ctx, schema, store, Request{
		Query:      q1,
		Variables:  map[string]any{"id": "p-10"},
		Extensions: WithAPQExtension(h1),
	})
	if regResp.HasErrors() {
		t.Fatalf("APQ registration failed: %+v", regResp.Errors)
	}
	postMap := regResp.Data.(map[string]any)["post"].(map[string]any)
	if postMap["id"] != "p-10" {
		t.Fatalf("unexpected APQ response data: %+v", regResp.Data)
	}

	// 4. Subsequent hash-only request -> cache hit served from cached *Document AST!
	hitResp := schema.ExecuteWithAPQ(ctx, store, Request{
		Variables:  map[string]any{"id": "p-99"},
		Extensions: WithAPQExtension(strings.ToUpper(h1)), // case-insensitive hex handling
	})
	if hitResp.HasErrors() {
		t.Fatalf("APQ hash-only hit failed: %+v", hitResp.Errors)
	}
	if hitResp.Data.(map[string]any)["post"].(map[string]any)["id"] != "p-99" {
		t.Fatalf("unexpected APQ hit data: %+v", hitResp.Data)
	}

	// 5. Verify LRU eviction when inserting q2 and q3 into capacity-2 store (while touching h1 first)
	q2 := `{ post(id: "2") { id } }`
	q3 := `{ post(id: "3") { id } }`
	_ = ExecuteWithAPQ(ctx, schema, store, Request{Query: q2, Extensions: WithAPQExtension(ComputeQuerySHA256(q2))})
	_, _, _ = store.Get(h1) // touch h1 so q2 becomes LRU victim
	_ = ExecuteWithAPQ(ctx, schema, store, Request{Query: q3, Extensions: WithAPQExtension(ComputeQuerySHA256(q3))})

	st := store.Stats()
	if st.Hits < 1 || st.Misses != 1 || st.Registrations != 3 || st.HashMismatches != 1 || st.Evictions != 1 || st.Entries != 2 {
		t.Fatalf("unexpected APQStats: %+v", st)
	}
	if _, _, ok := store.Get(ComputeQuerySHA256(q2)); ok {
		t.Fatalf("expected LRU victim q2 to be evicted")
	}
}

func TestIncrementalDeliveryDeferStreamExecution(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	slowGate := make(chan struct{})
	schema := buildV02TestSchema(t, slowGate)

	deferQuery := `
		query StreamPost($deferBio: Boolean = true, $deferSkipTest: Boolean = false) {
			post(id: "p-7") {
				id
				title
				... on Post @defer(if: $deferSkipTest, label: "inlineNotDeferred") {
					author {
						id
						name
						... @defer(if: $deferBio, label: "authorBioPatch") {
							bio
						}
					}
				}
				...PostAnalyticsFrag @defer(label: "postAnalyticsPatch")
			}
		}

		fragment PostAnalyticsFrag on Post {
			analytics {
				impressions
				ctr
			}
		}
	`

	// ExecuteIncrementalDefer MUST return initial payload immediately BEFORE slowGate is closed!
	initial, patchesCh, err := ExecuteIncrementalDefer(ctx, schema, Request{
		Query:         deferQuery,
		OperationName: "StreamPost",
	})
	if err != nil {
		t.Fatalf("ExecuteIncrementalDefer returned error: %v", err)
	}
	if len(initial.Errors) > 0 {
		t.Fatalf("unexpected initial errors: %+v", initial.Errors)
	}
	if !initial.HasNext {
		t.Fatalf("expected initial.HasNext == true when @defer fragments are pending")
	}

	initPost := initial.Data.(map[string]any)["post"].(map[string]any)
	if initPost["id"] != "p-7" || initPost["title"] != "Zero-Dependency GraphQL v0.2" {
		t.Fatalf("unexpected initial post payload: %+v", initPost)
	}
	// Because @defer(if: false) on inlineNotDeferred was NOT deferred, author.name IS in initial,
	// while bio and analytics are NOT in initial yet!
	initAuthor := initPost["author"].(map[string]any)
	if initAuthor["name"] != "Ada Lovelace" {
		t.Fatalf("expected synchronous @defer(if:false) author.name in initial payload, got %+v", initAuthor)
	}
	if _, hasBio := initAuthor["bio"]; hasBio {
		t.Fatalf("did not expect deferred field bio in initial payload")
	}
	if _, hasAnalytics := initPost["analytics"]; hasAnalytics {
		t.Fatalf("did not expect deferred field analytics in initial payload")
	}

	// Now unblock slowGate so deferred resolvers complete and yield IncrementalPatch chunks!
	close(slowGate)

	var patches []IncrementalPatch
	for p := range patchesCh {
		patches = append(patches, p)
	}
	if len(patches) != 2 {
		t.Fatalf("expected 2 IncrementalPatch chunks, got %d: %+v", len(patches), patches)
	}
	if !patches[0].HasNext || patches[1].HasNext {
		t.Fatalf("expected HasNext=[true, false], got [%v, %v]", patches[0].HasNext, patches[1].HasNext)
	}

	byLabel := map[string]IncrementalPatch{}
	for _, p := range patches {
		if len(p.Errors) > 0 {
			t.Fatalf("patch %q had unexpected errors: %+v", p.Label, p.Errors)
		}
		byLabel[p.Label] = p
	}

	bioPatch, ok := byLabel["authorBioPatch"]
	if !ok || len(bioPatch.Path) != 2 || bioPatch.Path[0] != "post" || bioPatch.Path[1] != "author" {
		t.Fatalf("unexpected authorBioPatch: %+v", bioPatch)
	}
	if !strings.Contains(fmt.Sprint(bioPatch.Data["bio"]), "Ada Lovelace") {
		t.Fatalf("unexpected bioPatch data: %+v", bioPatch.Data)
	}

	anaPatch, ok := byLabel["postAnalyticsPatch"]
	if !ok || len(anaPatch.Path) != 1 || anaPatch.Path[0] != "post" {
		t.Fatalf("unexpected postAnalyticsPatch: %+v", anaPatch)
	}
	anaObj := anaPatch.Data["analytics"].(map[string]any)
	if anaObj["impressions"] != 12500 {
		t.Fatalf("unexpected analytics patch data: %+v", anaObj)
	}
}

func BenchmarkAnalyzeQuerySecurity(b *testing.B) {
	schema := buildV02TestSchema(b, nil)
	q := `query($n: Int = 10) { posts(first: $n) { id title author { id name } analytics { impressions ctr } } }`
	policy := QuerySecurityPolicy{
		MaxDepth:      6,
		MaxAliases:    5,
		MaxDirectives: 5,
		MaxRootFields: 3,
		MaxComplexity: 500,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = AnalyzeQuerySecurity(schema, q, "", nil, policy)
	}
}

func BenchmarkExecuteWithAPQCacheHit(b *testing.B) {
	schema := buildV02TestSchema(b, nil)
	store := NewAPQStore(128)
	ctx := context.Background()
	q := `query GetPost($id: ID!) { post(id: $id) { id title author { id name } } }`
	h := ComputeQuerySHA256(q)
	_ = ExecuteWithAPQ(ctx, schema, store, Request{
		Query:      q,
		Variables:  map[string]any{"id": "p-1"},
		Extensions: WithAPQExtension(h),
	})
	req := Request{
		Variables:  map[string]any{"id": "p-1"},
		Extensions: WithAPQExtension(h),
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ExecuteWithAPQ(ctx, schema, store, req)
	}
}
