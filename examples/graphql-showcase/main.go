package main

import (
	"context"
	"fmt"
	"net/http"
	"os"

	"github.com/ericsonweah/rawgo/primitives/graphql"
)

type showcaseService struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Host string `json:"host"`
}

func NewShowcaseHandler() http.Handler {
	services := map[string]showcaseService{
		"svc-1": {ID: "svc-1", Name: "Multiprotocol Gateway", Host: "10.0.0.10:8080"},
		"svc-2": {ID: "svc-2", Name: "Eloquent LiveQuery Hub", Host: "10.0.0.11:8080"},
	}

	svcType := graphql.StructToObjectType[showcaseService]("Service", nil)
	queryType := graphql.NewObject(graphql.ObjectConfig{
		Name: "Query",
		Fields: graphql.FieldMap{
			"service": {
				Type: svcType,
				Args: graphql.ArgumentConfigMap{
					"id": {Type: graphql.NewNonNull(graphql.GraphQLID)},
				},
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					id := fmt.Sprint(p.Args["id"])
					if loader, ok := graphql.GetLoader[string, showcaseService](ctx, "serviceByID"); ok {
						return loader.Load(ctx, id)
					}
					return services[id], nil
				},
			},
			"services": {
				Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(svcType))),
				Resolve: func(_ context.Context, _ graphql.ResolveParams) (any, error) {
					return []showcaseService{services["svc-1"], services["svc-2"]}, nil
				},
			},
		},
	})

	schema, _ := graphql.NewSchema(graphql.SchemaConfig{
		Query: queryType,
		LoaderFactory: func(_ context.Context) *graphql.LoaderRegistry {
			reg := graphql.NewLoaderRegistry()
			reg.Register("serviceByID", graphql.NewDataLoader(func(_ context.Context, keys []string) (map[string]showcaseService, error) {
				out := make(map[string]showcaseService, len(keys))
				for _, k := range keys {
					if s, ok := services[k]; ok {
						out[k] = s
					}
				}
				return out, nil
			}))
			return reg
		},
	})

	mux := http.NewServeMux()
	mux.Handle("/graphql", graphql.NewHandler(graphql.HandlerConfig{
		Schema:           schema,
		EnablePlayground: true,
	}))
	return mux
}

func main() {
	addr := "127.0.0.1:8102"
	if v := os.Getenv("ADDR"); v != "" {
		addr = v
	}
	fmt.Printf("graphql-showcase listening on http://%s/graphql\n", addr)
	_ = http.ListenAndServe(addr, NewShowcaseHandler())
}
