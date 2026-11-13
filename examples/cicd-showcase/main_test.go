package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/cicd"
)

func TestStandaloneCICDShowcaseWebhookPipelineAndProvenance(t *testing.T) {
	whSecret := []byte("showcase-wh-secret")
	provSecret := []byte("showcase-prov-secret")
	handler, _ := NewShowcaseServer(whSecret, provSecret)

	body := []byte(`{"branch":"main","commit_sha":"a1b2c3d4"}`)
	mac := hmac.New(sha256.New, whSecret)
	mac.Write(body)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/push", bytes.NewReader(body))
	req.Header.Set("X-Hub-Signature-256", sig)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Run        cicd.PipelineRun              `json:"run"`
		Artifact   cicd.ArtifactMetadata         `json:"artifact"`
		Provenance *cicd.SignedProvenanceEnvelope `json:"provenance"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resp.Run.Status != cicd.StatusSucceeded || len(resp.Run.TaskResults) != 4 {
		t.Fatalf("unexpected pipeline run result: %+v", resp.Run)
	}
	if strings.Contains(resp.Run.TaskResults["build"].Output, "ghp_secret_registry_token_123") {
		t.Fatalf("secret leaked in build task output: %s", resp.Run.TaskResults["build"].Output)
	}
	if _, err := cicd.VerifyProvenanceHMAC(resp.Provenance, provSecret); err != nil {
		t.Fatalf("VerifyProvenanceHMAC failed: %v", err)
	}
}
