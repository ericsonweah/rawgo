package graphql

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

func TestFederationGatewayTwoSubgraphEntityJoinAndTrustedDocumentStore(t *testing.T) {
	ctx := context.Background()

	// Subgraph 1: Accounts owns User { id username }
	userObj := NewObject(ObjectConfig{
		Name: "User",
		Fields: FieldMap{
			"id":       {Type: NewNonNull(GraphQLID)},
			"username": {Type: GraphQLString},
		},
	})
	accountsSchema, err := NewSchema(SchemaConfig{
		Query: NewObject(ObjectConfig{
			Name: "Query",
			Fields: FieldMap{
				"topUsers": {
					Type: NewList(userObj),
					Resolve: func(_ context.Context, _ ResolveParams) (any, error) {
						return []map[string]any{
							{"id": "u-1", "username": "alice"},
							{"id": "u-2", "username": "bob"},
						}, nil
					},
				},
			},
		}),
	})
	if err != nil {
		t.Fatalf("accountsSchema: %v", err)
	}
	accountsSG, err := NewFederatedSubgraph(SubgraphConfig{
		Name:       "accounts",
		SDL:        "type User @key(fields: \"id\") { id: ID! username: String }",
		Schema:     accountsSchema,
		EntityKeys: map[string]string{"User": "id"},
	})
	if err != nil {
		t.Fatalf("accountsSG: %v", err)
	}

	// Subgraph 2: Billing extends User with creditTier & balanceCents in ONE batched _entities call!
	var entityBatches atomic.Int32
	billingUserExt := NewObject(ObjectConfig{
		Name: "User",
		Fields: FieldMap{
			"id":           {Type: NewNonNull(GraphQLID)},
			"creditTier":   {Type: GraphQLString},
			"balanceCents": {Type: GraphQLInt},
		},
	})
	billingSchema, err := NewSchema(SchemaConfig{
		Query: NewObject(ObjectConfig{
			Name: "Query",
			Fields: FieldMap{
				"billingHealth": {
					Type:    GraphQLString,
					Resolve: func(_ context.Context, _ ResolveParams) (any, error) { return "ok", nil },
				},
			},
		}),
		Types: []Type{billingUserExt},
	})
	if err != nil {
		t.Fatalf("billingSchema: %v", err)
	}
	billingSG, err := NewFederatedSubgraph(SubgraphConfig{
		Name:       "billing",
		SDL:        "extend type User @key(fields: \"id\") { id: ID! @external creditTier: String balanceCents: Int }",
		Schema:     billingSchema,
		EntityKeys: map[string]string{"User": "id"},
		EntityResolvers: map[string]EntityBatchResolverFunc{
			"User": func(_ context.Context, reps []EntityRepresentation) ([]map[string]any, error) {
				entityBatches.Add(1)
				out := make([]map[string]any, len(reps))
				for i, r := range reps {
					id, _ := r["id"].(string)
					if id == "u-1" {
						out[i] = map[string]any{"id": "u-1", "creditTier": "PLATINUM", "balanceCents": 95000}
					} else {
						out[i] = map[string]any{"id": id, "creditTier": "STANDARD", "balanceCents": 12000}
					}
				}
				return out, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("billingSG: %v", err)
	}

	gw, err := NewFederationGateway(accountsSG, billingSG)
	if err != nil {
		t.Fatalf("NewFederationGateway: %v", err)
	}

	resp := gw.Execute(ctx, Request{
		Query: `query { topUsers { username creditTier balanceCents } }`,
	})
	if resp.HasErrors() {
		t.Fatalf("FederationGateway.Execute errors: %+v", resp.Errors)
	}
	if entityBatches.Load() != 1 {
		t.Fatalf("expected N+1 elimination via 1 entity batch call, got %d", entityBatches.Load())
	}
	dataMap := resp.Data.(map[string]any)
	users := dataMap["topUsers"].([]any)
	u0 := users[0].(map[string]any)
	if u0["username"] != "alice" || u0["creditTier"] != "PLATINUM" || u0["balanceCents"] != 95000 {
		t.Fatalf("unexpected federated user[0]: %+v", u0)
	}

	// TrustedDocumentStore strict allowlist + ASTCostBudget enforcement
	store := NewTrustedDocumentStore(false, ASTCostBudget{
		MaxDepth:   3,
		MaxAliases: 2,
		MaxCost:    20,
	})
	docHash, err := store.Register(`query { topUsers { id username } }`)
	if err != nil {
		t.Fatalf("store.Register valid: %v", err)
	}

	// Ad-hoc query must be rejected when allowAdHocQueries == false
	untrustedResp := store.ExecuteTrusted(ctx, accountsSchema, "", `query { topUsers { id } }`, nil)
	if !untrustedResp.HasErrors() {
		t.Fatal("expected ad-hoc query rejection in strict TrustedDocumentStore")
	}

	// Registered SHA-256 document executes cleanly
	trustedResp := store.ExecuteTrusted(ctx, accountsSchema, docHash, "", nil)
	if trustedResp.HasErrors() {
		t.Fatalf("ExecuteTrusted valid failed: %+v", trustedResp.Errors)
	}

	// Excessive alias fan-out must fail static AST cost check
	_, costErr := store.Register(`query { a1: topUsers { id } a2: topUsers { id } a3: topUsers { id } }`)
	if !errors.Is(costErr, ErrASTCostExceeded) {
		t.Fatalf("expected ErrASTCostExceeded, got %v", costErr)
	}
}

func BenchmarkFederationGatewayExecute(b *testing.B) {
	ctx := context.Background()
	userObj := NewObject(ObjectConfig{
		Name:   "User",
		Fields: FieldMap{"id": {Type: GraphQLID}, "username": {Type: GraphQLString}},
	})
	s1, _ := NewSchema(SchemaConfig{
		Query: NewObject(ObjectConfig{
			Name: "Query",
			Fields: FieldMap{
				"topUsers": {
					Type: NewList(userObj),
					Resolve: func(_ context.Context, _ ResolveParams) (any, error) {
						return []map[string]any{{"id": "1", "username": "alice"}, {"id": "2", "username": "bob"}}, nil
					},
				},
			},
		}),
	})
	sg1, _ := NewFederatedSubgraph(SubgraphConfig{Name: "accounts", Schema: s1, EntityKeys: map[string]string{"User": "id"}})

	uExt := NewObject(ObjectConfig{
		Name:   "User",
		Fields: FieldMap{"id": {Type: GraphQLID}, "tier": {Type: GraphQLString}},
	})
	s2, _ := NewSchema(SchemaConfig{
		Query: NewObject(ObjectConfig{Name: "Query", Fields: FieldMap{"ok": {Type: GraphQLString}}}),
		Types: []Type{uExt},
	})
	sg2, _ := NewFederatedSubgraph(SubgraphConfig{
		Name:       "billing",
		Schema:     s2,
		EntityKeys: map[string]string{"User": "id"},
		EntityResolvers: map[string]EntityBatchResolverFunc{
			"User": func(_ context.Context, reps []EntityRepresentation) ([]map[string]any, error) {
				out := make([]map[string]any, len(reps))
				for i, r := range reps {
					out[i] = map[string]any{"id": r["id"], "tier": "PRO"}
				}
				return out, nil
			},
		},
	})
	gw, _ := NewFederationGateway(sg1, sg2)
	req := Request{Query: `query { topUsers { username tier } }`}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = gw.Execute(ctx, req)
	}
}
