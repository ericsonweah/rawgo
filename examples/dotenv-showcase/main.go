// Command dotenv-showcase demonstrates standalone usage of rawgo-dotenv in an
// ordinary Go net/http service without RawGo MVC, rawgo-config, or any other
// RawGo primitive.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/dotenv"
)

// Service holds an isolated *dotenv.Environment and structured logger without
// mutating process-global os.Environ().
type Service struct {
	Env           *dotenv.Environment
	ExampleReport *dotenv.ExampleReport
	Logger        *slog.Logger
}

// Bootstrap loads a layered .env cascade from dir, validates required keys and
// optional .env.example consistency, and logs redacted configuration metadata.
func Bootstrap(dir, profile string, logOut io.Writer, lookupEnv func(string) (string, bool)) (*Service, error) {
	if logOut == nil {
		logOut = io.Discard
	}
	logger := slog.New(slog.NewJSONHandler(logOut, nil))

	opts := dotenv.Options{
		PermissionPolicy: dotenv.PermissionWarn,
	}
	if lookupEnv != nil {
		opts.LookupEnv = lookupEnv
	}

	env, err := dotenv.LoadLayered(dotenv.LayerOptions{
		Dir:                  dir,
		Environment:          profile,
		DetectEnvironmentKey: "APP_ENV",
		RequireBaseFile:      true,
		EnableLocalOverrides: true,
		Options:              opts,
	})
	if err != nil {
		return nil, err
	}

	if err := env.RequireNonEmpty("SERVICE_NAME", "HTTP_ADDR", "DATABASE_URL", "API_SECRET_TOKEN"); err != nil {
		return nil, err
	}

	var report *dotenv.ExampleReport
	examplePath := filepath.Join(dir, ".env.example")
	if _, statErr := os.Stat(examplePath); statErr == nil {
		report, err = dotenv.ValidateExampleFile(env, examplePath, dotenv.ExampleCheckOptions{
			DisallowEmptyForRequired: true,
		})
		if err != nil {
			return nil, err
		}
		if err := report.Err(); err != nil {
			return nil, err
		}
	}

	logger.Info("service environment initialized",
		"service", env.Value("SERVICE_NAME"),
		"http_addr", env.Value("HTTP_ADDR"),
		"database_url", env.Redacted("DATABASE_URL"),
		"api_secret_token", env.Redacted("API_SECRET_TOKEN"),
		"loaded_files", env.LoadedFiles(),
	)

	return &Service{
		Env:           env,
		ExampleReport: report,
		Logger:        logger,
	}, nil
}

// Handler returns a standard net/http handler exposing health and redacted
// provenance inspection endpoints.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"service": s.Env.Value("SERVICE_NAME"),
		})
	})

	mux.HandleFunc("GET /env/summary", func(w http.ResponseWriter, r *http.Request) {
		type entrySummary struct {
			Key            string            `json:"key"`
			Value          string            `json:"value"`
			State          string            `json:"state"`
			Source         dotenv.SourceKind `json:"source"`
			Overridden     bool              `json:"overridden"`
			ProtectedByEnv bool              `json:"protected_by_env"`
			Sensitive      bool              `json:"sensitive"`
		}
		entries := make([]entrySummary, 0, s.Env.Len())
		for _, v := range s.Env.Entries() {
			entries = append(entries, entrySummary{
				Key:            v.Key,
				Value:          v.Redacted().SafeString(),
				State:          v.State().String(),
				Source:         v.Source,
				Overridden:     v.Overridden,
				ProtectedByEnv: v.ProtectedByEnv,
				Sensitive:      v.Sensitive,
			})
		}

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"loaded_files": s.Env.LoadedFiles(),
			"variables":    entries,
		})
	})

	return mux
}

func main() {
	svc, err := Bootstrap(".", "", os.Stdout, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "startup failed: %v\n", err)
		os.Exit(1)
	}
	addr := svc.Env.ValueOrDefault("HTTP_ADDR", "127.0.0.1:8080")
	_ = http.ListenAndServe(addr, svc.Handler())
}
