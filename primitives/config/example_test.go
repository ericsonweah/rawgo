package config_test

import (
	"context"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
)

func ExampleLoadSources() {
	type ServerConfig struct {
		Host        string             `config:"host,default=127.0.0.1"`
		Port        int                `config:"port,required"`
		ReadTimeout time.Duration      `config:"read_timeout,default=5s"`
		SigningKey  config.SecretValue `config:"signing_key,required,sensitive"`
	}

	schema := config.Schema{
		Rules: []config.Rule{
			{Key: "http.port", Type: config.TypePort, Required: true},
			{Key: "http.signing_key", Type: config.TypeString, Required: true, Sensitive: true},
		},
	}

	cfg, err := config.LoadSources(
		context.Background(),
		config.LoadOptions{Schema: &schema},
		config.Defaults(map[string]any{
			"http": map[string]any{"port": 8080},
		}),
		config.JSONBytes([]byte(`{"http": {"port": 9090, "read_timeout": "8s"}}`)),
		config.Env("DEMO_", config.WithEnviron([]string{
			"DEMO_HTTP_SIGNING_KEY=production-hmac-key-2026",
		})),
	)
	if err != nil {
		panic(err)
	}
	defer cfg.Close()

	srv, err := config.Decode[ServerConfig](cfg, "http")
	if err != nil {
		panic(err)
	}

	fmt.Printf("addr=%s:%d timeout=%s key=%s\n", srv.Host, srv.Port, srv.ReadTimeout, srv.SigningKey)
	// Output:
	// addr=127.0.0.1:9090 timeout=8s key=[REDACTED]
}
