package vcs

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// NormalizedGitWebhook represents a verified push or pull/merge-request webhook event
// across GitHub, GitLab, and Gitea / Forgejo.
type NormalizedGitWebhook struct {
	Provider    string                  `json:"provider"` // "github", "gitlab", "gitea"
	DeliveryID  string                  `json:"delivery_id"`
	EventName   string                  `json:"event_name"` // "push", "pull_request"
	Push        *ParsedPushEvent        `json:"push,omitempty"`
	PullRequest *ParsedPullRequestEvent `json:"pull_request,omitempty"`
}

// VerifyGitLabToken compares X-Gitlab-Token against secret in constant time using SHA-256 digests
// so secret length is never leaked via timing side channels.
func VerifyGitLabToken(headerToken string, secret []byte) error {
	clean := strings.TrimSpace(headerToken)
	if clean == "" || len(secret) == 0 {
		return ErrWebhookSignatureBad
	}
	gotSum := sha256.Sum256([]byte(clean))
	wantSum := sha256.Sum256(secret)
	if subtle.ConstantTimeCompare(gotSum[:], wantSum[:]) != 1 {
		return ErrWebhookSignatureBad
	}
	return nil
}

// VerifyGiteaSignature verifies Gitea / Forgejo webhook HMAC-SHA256 signatures
// ("X-Gitea-Signature: <hex>", "X-Forgejo-Signature: <hex>", or "X-Hub-Signature-256: sha256=<hex>").
func VerifyGiteaSignature(sigHeader string, rawBody, secret []byte) error {
	clean := strings.TrimPrefix(strings.TrimSpace(sigHeader), "sha256=")
	if clean == "" || len(secret) == 0 {
		return ErrWebhookSignatureBad
	}
	gotBytes, err := hex.DecodeString(clean)
	if err != nil || len(gotBytes) != sha256.Size {
		return ErrWebhookSignatureBad
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(rawBody)
	expected := mac.Sum(nil)
	if subtle.ConstantTimeCompare(gotBytes, expected) != 1 {
		return ErrWebhookSignatureBad
	}
	return nil
}

// SignGiteaWebhook computes the hex HMAC-SHA256 signature used in X-Gitea-Signature.
func SignGiteaWebhook(rawBody, secret []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write(rawBody)
	return hex.EncodeToString(mac.Sum(nil))
}

// ParseGitLabPushPayload normalizes a GitLab "Push Hook" JSON payload.
func ParseGitLabPushPayload(rawBody []byte) (ParsedPushEvent, error) {
	var raw struct {
		Ref         string `json:"ref"`
		After       string `json:"after"`
		CheckoutSHA string `json:"checkout_sha"`
		Project     struct {
			PathWithNamespace string `json:"path_with_namespace"`
		} `json:"project"`
		Commits []struct {
			ID        string `json:"id"`
			Timestamp string `json:"timestamp"`
		} `json:"commits"`
	}
	if err := json.Unmarshal(rawBody, &raw); err != nil {
		return ParsedPushEvent{}, fmt.Errorf("%w: %v", ErrInvalidWebhookEvent, err)
	}
	branch := strings.TrimPrefix(strings.TrimSpace(raw.Ref), "refs/heads/")
	sha := strings.TrimSpace(raw.After)
	if sha == "" {
		sha = strings.TrimSpace(raw.CheckoutSHA)
	}
	deleted := sha == "" || strings.Trim(sha, "0") == ""
	var commitTS time.Time
	if len(raw.Commits) > 0 {
		if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(raw.Commits[len(raw.Commits)-1].Timestamp)); err == nil {
			commitTS = parsed.UTC()
		}
	}
	if commitTS.IsZero() {
		commitTS = time.Now().UTC()
	}
	return ParsedPushEvent{
		Branch:          branch,
		CommitSHA:       sha,
		CommitTimestamp: commitTS,
		RepoFullName:    strings.TrimSpace(raw.Project.PathWithNamespace),
		Deleted:         deleted,
	}, nil
}

// ParseGitLabMergeRequestPayload normalizes a GitLab "Merge Request Hook" JSON payload
// onto ParsedPullRequestEvent ("opened", "synchronize", "reopened", "closed").
func ParseGitLabMergeRequestPayload(rawBody []byte) (ParsedPullRequestEvent, error) {
	var raw struct {
		Project struct {
			PathWithNamespace string `json:"path_with_namespace"`
		} `json:"project"`
		ObjectAttributes struct {
			IID          int    `json:"iid"`
			Title        string `json:"title"`
			Action       string `json:"action"` // "open", "update", "reopen", "close", "merge"
			State        string `json:"state"`
			SourceBranch string `json:"source_branch"`
			TargetBranch string `json:"target_branch"`
			UpdatedAt    string `json:"updated_at"`
			LastCommit   struct {
				ID string `json:"id"`
			} `json:"last_commit"`
		} `json:"object_attributes"`
	}
	if err := json.Unmarshal(rawBody, &raw); err != nil {
		return ParsedPullRequestEvent{}, fmt.Errorf("%w: %v", ErrInvalidWebhookEvent, err)
	}
	oa := raw.ObjectAttributes
	if oa.IID <= 0 {
		return ParsedPullRequestEvent{}, fmt.Errorf("%w: missing GitLab merge request iid", ErrInvalidWebhookEvent)
	}
	normAction := strings.ToLower(strings.TrimSpace(oa.Action))
	merged := false
	switch normAction {
	case "open":
		normAction = "opened"
	case "update":
		normAction = "synchronize"
	case "reopen":
		normAction = "reopened"
	case "merge":
		normAction = "closed"
		merged = true
	case "close":
		normAction = "closed"
	case "":
		if strings.EqualFold(oa.State, "closed") || strings.EqualFold(oa.State, "merged") {
			normAction = "closed"
			merged = strings.EqualFold(oa.State, "merged")
		} else {
			normAction = "opened"
		}
	}
	return ParsedPullRequestEvent{
		Action:       normAction,
		Number:       oa.IID,
		Title:        strings.TrimSpace(oa.Title),
		HeadBranch:   strings.TrimSpace(oa.SourceBranch),
		HeadSHA:      strings.TrimSpace(oa.LastCommit.ID),
		BaseBranch:   strings.TrimSpace(oa.TargetBranch),
		RepoFullName: strings.TrimSpace(raw.Project.PathWithNamespace),
		Merged:       merged,
		UpdatedAt:    time.Now().UTC(),
	}, nil
}

// ParseGiteaPullRequestPayload normalizes a Gitea / Forgejo pull_request webhook payload.
func ParseGiteaPullRequestPayload(rawBody []byte) (ParsedPullRequestEvent, error) {
	ev, err := ParseGitHubPullRequestPayload(rawBody)
	if err != nil {
		return ParsedPullRequestEvent{}, err
	}
	if ev.Action == "synchronized" {
		ev.Action = "synchronize"
	}
	return ev, nil
}

// VerifyAndParseGitWebhook detects or honors providerHint ("github", "gitlab", "gitea"),
// cryptographically verifies the webhook signature/token when secret is non-empty,
// and normalizes push and pull/merge-request events.
func VerifyAndParseGitWebhook(providerHint string, headers http.Header, rawBody, secret []byte) (NormalizedGitWebhook, error) {
	prov := strings.ToLower(strings.TrimSpace(providerHint))
	if prov == "forgejo" {
		prov = "gitea"
	}
	if prov == "" || prov == "local_git" {
		switch {
		case headers.Get("X-Gitlab-Event") != "" || headers.Get("X-Gitlab-Token") != "":
			prov = "gitlab"
		case headers.Get("X-Gitea-Event") != "" || headers.Get("X-Forgejo-Event") != "":
			prov = "gitea"
		default:
			prov = "github"
		}
	}

	sum := sha256.Sum256(rawBody)
	fallbackDelID := "del_" + hex.EncodeToString(sum[:8])

	switch prov {
	case "gitlab":
		if len(secret) > 0 {
			if err := VerifyGitLabToken(headers.Get("X-Gitlab-Token"), secret); err != nil {
				return NormalizedGitWebhook{}, err
			}
		}
		delID := strings.TrimSpace(headers.Get("X-Gitlab-Event-UUID"))
		if delID == "" {
			delID = fallbackDelID
		}
		glEv := strings.ToLower(strings.TrimSpace(headers.Get("X-Gitlab-Event")))
		if strings.Contains(glEv, "merge request") {
			pr, err := ParseGitLabMergeRequestPayload(rawBody)
			if err != nil {
				return NormalizedGitWebhook{}, err
			}
			return NormalizedGitWebhook{
				Provider:    "gitlab",
				DeliveryID:  delID,
				EventName:   "pull_request",
				PullRequest: &pr,
			}, nil
		}
		push, err := ParseGitLabPushPayload(rawBody)
		if err != nil {
			return NormalizedGitWebhook{}, err
		}
		return NormalizedGitWebhook{
			Provider:   "gitlab",
			DeliveryID: delID,
			EventName:  "push",
			Push:       &push,
		}, nil

	case "gitea":
		if len(secret) > 0 {
			sig := headers.Get("X-Gitea-Signature")
			if sig == "" {
				sig = headers.Get("X-Forgejo-Signature")
			}
			if sig == "" {
				sig = headers.Get("X-Hub-Signature-256")
			}
			if err := VerifyGiteaSignature(sig, rawBody, secret); err != nil {
				return NormalizedGitWebhook{}, err
			}
		}
		delID := strings.TrimSpace(headers.Get("X-Gitea-Delivery"))
		if delID == "" {
			delID = strings.TrimSpace(headers.Get("X-Forgejo-Delivery"))
		}
		if delID == "" {
			delID = fallbackDelID
		}
		gtEv := strings.ToLower(strings.TrimSpace(headers.Get("X-Gitea-Event")))
		if gtEv == "" {
			gtEv = strings.ToLower(strings.TrimSpace(headers.Get("X-Forgejo-Event")))
		}
		if gtEv == "pull_request" {
			pr, err := ParseGiteaPullRequestPayload(rawBody)
			if err != nil {
				return NormalizedGitWebhook{}, err
			}
			return NormalizedGitWebhook{
				Provider:    "gitea",
				DeliveryID:  delID,
				EventName:   "pull_request",
				PullRequest: &pr,
			}, nil
		}
		push, err := ParseGitHubPushPayload(rawBody)
		if err != nil {
			return NormalizedGitWebhook{}, err
		}
		return NormalizedGitWebhook{
			Provider:   "gitea",
			DeliveryID: delID,
			EventName:  "push",
			Push:       &push,
		}, nil

	default:
		if len(secret) > 0 {
			if err := VerifyGitHubSignature(headers.Get("X-Hub-Signature-256"), rawBody, secret); err != nil {
				return NormalizedGitWebhook{}, err
			}
		}
		delID := strings.TrimSpace(headers.Get("X-GitHub-Delivery"))
		if delID == "" {
			delID = fallbackDelID
		}
		ghEv := strings.ToLower(strings.TrimSpace(headers.Get("X-GitHub-Event")))
		if ghEv == "pull_request" {
			pr, err := ParseGitHubPullRequestPayload(rawBody)
			if err != nil {
				return NormalizedGitWebhook{}, err
			}
			return NormalizedGitWebhook{
				Provider:    "github",
				DeliveryID:  delID,
				EventName:   "pull_request",
				PullRequest: &pr,
			}, nil
		}
		push, err := ParseGitHubPushPayload(rawBody)
		if err != nil {
			return NormalizedGitWebhook{}, err
		}
		return NormalizedGitWebhook{
			Provider:   "github",
			DeliveryID: delID,
			EventName:  defaultNonEmptyEvent(ghEv, "push"),
			Push:       &push,
		}, nil
	}
}

func defaultNonEmptyEvent(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
