package config_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
)

func FuzzJSONAndInterpolation(f *testing.F) {
	f.Add(`{"app":{"name":"demo","port":8080},"dsn":"postgres://u:${db_password:-fallback}@localhost/db","db_password":"s3cr3t"}`)
	f.Add(`{"a":"${b}","b":"${a}"}`)
	f.Add(`{"arr":["x,y","z"],"null_val":null,"big":9007199254740993}`)
	f.Add(`invalid-json`)

	f.Fuzz(func(t *testing.T, rawJSON string) {
		cfg, err := config.LoadSources(context.Background(), config.LoadOptions{
			Interpolation: config.InterpolationOptions{
				Enabled:  true,
				MaxDepth: 8,
			},
		}, config.JSONReader(strings.NewReader(rawJSON), config.WithMaxFileBytes(64<<10)))
		if err != nil {
			return
		}
		snap := cfg.Snapshot()
		_ = snap.RedactedSnapshot()
		for _, k := range snap.Keys() {
			_, _ = snap.Lookup(k)
			_, _ = snap.Int(k, 0)
			_, _ = snap.Bool(k, false)
			_, _ = snap.Float64(k, 0)
			_, _ = snap.Duration(k, 0)
		}
	})
}

func FuzzStructDecodeAndValidation(f *testing.F) {
	f.Add("8080", "true", "250ms", "secret-token-value")
	f.Add("999999", "notbool", "baddur", "")
	f.Add("-1", "0", "1h", "hunter2")

	type Target struct {
		Port    int                `config:"port,default=8080"`
		Enabled bool               `config:"enabled"`
		Timeout time.Duration      `config:"timeout"`
		Token   config.SecretValue `config:"api_token,sensitive"`
	}

	f.Fuzz(func(t *testing.T, port, enabled, timeout, token string) {
		secretVal := "SECRET_CANARY_" + token
		cfg, err := config.Load(config.WithMap(map[string]string{
			"PORT":      port,
			"ENABLED":   enabled,
			"TIMEOUT":   timeout,
			"API_TOKEN": secretVal,
		}))
		if err != nil {
			return
		}
		var out Target
		decErr := cfg.Unmarshal(&out)
		if decErr != nil && !strings.Contains(port, secretVal) && !strings.Contains(enabled, secretVal) && !strings.Contains(timeout, secretVal) {
			if strings.Contains(decErr.Error(), secretVal) {
				t.Fatalf("DecodeError leaked secret token: %v", decErr)
			}
		}
		valErr := cfg.Validate(
			config.Rule{Key: "PORT", Type: config.TypePort},
			config.Rule{Key: "ENABLED", Type: config.TypeBool},
			config.Rule{Key: "TIMEOUT", Type: config.TypeDuration},
			config.Rule{Key: "API_TOKEN", Type: config.TypeInt, Sensitive: true},
		)
		if valErr != nil && !strings.Contains(port, secretVal) && !strings.Contains(enabled, secretVal) && !strings.Contains(timeout, secretVal) {
			if strings.Contains(valErr.Error(), secretVal) {
				t.Fatalf("ValidationError leaked secret token: %v", valErr)
			}
		}
	})
}
