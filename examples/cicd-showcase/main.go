package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/ericsonweah/rawgo/primitives/cicd"
)

// NewShowcaseServer constructs a standalone net/http CI/CD automation server
// using rawgo-cicd without RawGo MVC or any third-party dependency.
func NewShowcaseServer(webhookSecret []byte, provenanceSecret []byte) (http.Handler, *cicd.Engine) {
	eng := cicd.NewEngine(cicd.EngineOptions{
		MaxConcurrency: 4,
	})

	eng.RegisterAction("lint", func(ctx context.Context, tc *cicd.TaskExecutionContext) error {
		tc.Logf("Running static checks on branch=%s", tc.Params["branch"])
		return nil
	})
	eng.RegisterAction("unit_test", func(ctx context.Context, tc *cicd.TaskExecutionContext) error {
		tc.Logf("Running unit tests for arch=%s", tc.Env["MATRIX_ARCH"])
		return nil
	})
	eng.RegisterAction("build_artifact", func(ctx context.Context, tc *cicd.TaskExecutionContext) error {
		tc.Logf("Building release binary with secret=%s", tc.Env["REGISTRY_TOKEN"])
		_, err := tc.Artifacts.Put(tc.RunID, "service-linux-amd64", []byte("elf-binary-image-v1"), 24*time.Hour)
		return err
	})

	defaultSpec := cicd.PipelineSpec{
		ID:   "go-service-ci",
		Name: "Go Service CI & Provenance",
		Tasks: []cicd.TaskSpec{
			{ID: "lint", Action: "lint", CacheKey: "go-lint-v1"},
			{
				ID:     "test",
				Needs:  []string{"lint"},
				Matrix: map[string][]string{"arch": {"amd64", "arm64"}},
				Action: "unit_test",
			},
			{
				ID:     "build",
				Needs:  []string{"test"},
				Action: "build_artifact",
			},
		},
	}
	_, _ = eng.RegisterPipeline(defaultSpec)

	mux := http.NewServeMux()
	mux.Handle("GET /_cicd", eng.DashboardHandler())

	mux.HandleFunc("POST /api/webhooks/push", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(webhookSecret) > 0 {
			sig := r.Header.Get("X-Hub-Signature-256")
			if err := cicd.VerifyWebhookSignature(body, sig, webhookSecret); err != nil {
				http.Error(w, err.Error(), http.StatusUnauthorized)
				return
			}
		}

		var payload struct {
			Branch    string `json:"branch"`
			CommitSHA string `json:"commit_sha"`
		}
		_ = json.Unmarshal(body, &payload)
		if payload.Branch == "" {
			payload.Branch = "main"
		}

		run, err := eng.ExecutePipeline(r.Context(), defaultSpec, cicd.RunOptions{
			CommitSHA:   payload.CommitSHA,
			Branch:      payload.Branch,
			TriggeredBy: "webhook",
			Params:      map[string]string{"branch": payload.Branch},
			Secrets:     map[string]string{"REGISTRY_TOKEN": "ghp_secret_registry_token_123"},
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		_, artMeta, _ := eng.Artifacts.Get(run.RunID, "service-linux-amd64")
		provEnv, _ := cicd.SignProvenanceHMAC(cicd.ProvenanceStatement{
			PredicateType: "https://slsa.dev/provenance/v1",
			RunID:         run.RunID,
			PipelineID:    run.PipelineID,
			CommitSHA:     payload.CommitSHA,
			BuilderID:     "rawgo-cicd/showcase",
			Subjects: []cicd.ProvenanceSubject{
				{Name: artMeta.Name, Digest: artMeta.Digest},
			},
			GeneratedAt: time.Now().UTC(),
		}, provenanceSecret)

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"run":        run,
			"artifact":   artMeta,
			"provenance": provEnv,
		})
	})

	return mux, eng
}

func main() {
	addr := ":8098"
	if envPort := os.Getenv("PORT"); envPort != "" {
		addr = ":" + envPort
	}
	handler, _ := NewShowcaseServer([]byte("dev-webhook-secret"), []byte("dev-provenance-secret"))
	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}
	fmt.Printf("rawgo-cicd standalone showcase listening on %s\n", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}
