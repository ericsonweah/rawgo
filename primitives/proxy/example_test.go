package proxy_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"

	"github.com/ericsonweah/rawgo/primitives/proxy"
)

func ExampleSingleTargetConfig() {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "upstream path=%s", r.URL.Path)
	}))
	defer upstream.Close()

	cfg, err := proxy.SingleTargetConfig(upstream.URL)
	if err != nil {
		panic(err)
	}
	px, err := proxy.New(cfg)
	if err != nil {
		panic(err)
	}
	defer func() { _ = px.Close() }()

	rec := httptest.NewRecorder()
	px.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/orders/42", nil))
	body, _ := io.ReadAll(rec.Result().Body)
	fmt.Println(rec.Code, string(body))
	// Output:
	// 200 upstream path=/orders/42
}

func ExampleProxy_routingAndWeightedPool() {
	b1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "b1:%s", r.URL.Path)
	}))
	defer b1.Close()

	b2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "b2:%s", r.URL.Path)
	}))
	defer b2.Close()

	cfg := proxy.DefaultConfig()
	cfg.Pools = []proxy.PoolConfig{
		{
			Name:     "catalog-pool",
			Balancer: proxy.BalancerWeighted,
			Backends: []proxy.BackendConfig{
				{ID: "b1", URL: b1.URL, Weight: 2},
				{ID: "b2", URL: b2.URL, Weight: 1},
			},
		},
	}
	cfg.Routes = []proxy.RouteConfig{
		{
			ID:         "catalog-api",
			Hosts:      []string{"api.example.com"},
			PathPrefix: "/v1/catalog",
			Pool:       "catalog-pool",
			Rewrite: proxy.RewriteConfig{
				StripPrefix: "/v1",
			},
		},
	}

	px, err := proxy.New(cfg)
	if err != nil {
		panic(err)
	}
	defer func() { _ = px.Shutdown(context.Background()) }()

	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://api.example.com/v1/catalog/books", nil)
		px.ServeHTTP(rec, req)
		fmt.Println(rec.Body.String())
	}
	// Output:
	// b1:/catalog/books
	// b2:/catalog/books
	// b1:/catalog/books
}
