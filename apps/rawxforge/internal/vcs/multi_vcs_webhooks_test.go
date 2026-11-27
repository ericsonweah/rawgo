package vcs

import (
	"errors"
	"net/http"
	"testing"
)

func TestGitLabAndGiteaWebhooksVerificationAndNormalization(t *testing.T) {
	secret := []byte("vcs-webhook-secret-2026")

	// 1. GitLab Merge Request Hook ("open" -> "opened", "merge" -> "closed" + Merged=true)
	glOpen := []byte(`{
		"project": {"path_with_namespace": "mesh/core-api"},
		"object_attributes": {
			"iid": 17,
			"title": "Add zero-lock-in S3 replication",
			"action": "open",
			"source_branch": "feat/s3-dr",
			"target_branch": "main",
			"last_commit": {"id": "11223344556677889900aabbccddeeff00112233"}
		}
	}`)
	hdrGL := http.Header{}
	hdrGL.Set("X-Gitlab-Event", "Merge Request Hook")
	hdrGL.Set("X-Gitlab-Event-UUID", "gl-uuid-17")
	hdrGL.Set("X-Gitlab-Token", "wrong-token")

	if _, err := VerifyAndParseGitWebhook("gitlab", hdrGL, glOpen, secret); !errors.Is(err, ErrWebhookSignatureBad) {
		t.Fatalf("expected ErrWebhookSignatureBad for wrong GitLab token, got %v", err)
	}

	hdrGL.Set("X-Gitlab-Token", string(secret))
	normGL, err := VerifyAndParseGitWebhook("", hdrGL, glOpen, secret)
	if err != nil {
		t.Fatalf("VerifyAndParseGitWebhook(gitlab): %v", err)
	}
	if normGL.Provider != "gitlab" || normGL.PullRequest == nil || normGL.PullRequest.Action != "opened" || normGL.PullRequest.Number != 17 {
		t.Fatalf("unexpected GitLab MR normalization: %+v", normGL)
	}

	// 2. Gitea Pull Request ("synchronized" -> "synchronize")
	gtSync := []byte(`{
		"action": "synchronized",
		"number": 29,
		"repository": {"full_name": "mesh/core-api"},
		"pull_request": {
			"number": 29,
			"title": "Hetzner arm64 support",
			"head": {"ref": "feat/hetzner", "sha": "aabbccddeeff0011223344556677889900aabbcc"},
			"base": {"ref": "main"}
		}
	}`)
	hdrGT := http.Header{}
	hdrGT.Set("X-Gitea-Event", "pull_request")
	hdrGT.Set("X-Gitea-Delivery", "gt-del-29")
	hdrGT.Set("X-Gitea-Signature", SignGiteaWebhook(gtSync, secret))

	normGT, err := VerifyAndParseGitWebhook("gitea", hdrGT, gtSync, secret)
	if err != nil {
		t.Fatalf("VerifyAndParseGitWebhook(gitea): %v", err)
	}
	if normGT.Provider != "gitea" || normGT.PullRequest == nil || normGT.PullRequest.Action != "synchronize" || normGT.PullRequest.Number != 29 {
		t.Fatalf("unexpected Gitea PR normalization: %+v", normGT)
	}
}
