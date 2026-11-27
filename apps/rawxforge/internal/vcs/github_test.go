package vcs_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/vcs"
)

func TestValidateRepositoryURLEdgeCases(t *testing.T) {
	home, _ := os.UserHomeDir()
	denied := []struct {
		name string
		url  string
		pol  vcs.URLPolicy
	}{
		{"empty", "", vcs.URLPolicy{AllowLocalFixtures: true}},
		{"whitespace", "   ", vcs.URLPolicy{AllowLocalFixtures: true}},
		{"git-option-injection", "--upload-pack=touch /tmp/pwn", vcs.URLPolicy{AllowLocalFixtures: true}},
		{"short-flag-injection", "-oProxyCommand=sh", vcs.URLPolicy{AllowLocalFixtures: true}},
		{"newline-injection", "https://github.com/acme/repo\nevil", vcs.URLPolicy{AllowLocalFixtures: true}},
		{"ext-helper-protocol", "ext::sh -c %s", vcs.URLPolicy{AllowLocalFixtures: true}},
		{"ssh-scheme-blocked", "ssh://git@github.com/acme/repo.git", vcs.URLPolicy{AllowLocalFixtures: true}},
		{"http-disallowed-when-no-fixture", "http://example.com/repo.git", vcs.URLPolicy{AllowLocalFixtures: false}},
		{"aws-ipv4-metadata", "https://169.254.169.254/latest/meta-data/", vcs.URLPolicy{AllowLocalFixtures: true}},
		{"ipv4-mapped-ipv6-metadata", "https://[::ffff:169.254.169.254]/repo.git", vcs.URLPolicy{AllowLocalFixtures: true}},
		{"aws-ipv6-metadata", "https://[fd00:ec2::254]/latest", vcs.URLPolicy{AllowLocalFixtures: true}},
		{"alibaba-metadata", "https://100.100.100.200/latest", vcs.URLPolicy{AllowLocalFixtures: true}},
		{"gcp-metadata-host", "https://metadata.google.internal/computeMetadata/v1/", vcs.URLPolicy{AllowLocalFixtures: true}},
		{"loopback-blocked-prod", "https://127.0.0.1:8443/repo.git", vcs.URLPolicy{AllowLocalFixtures: false}},
		{"private-rfc1918-blocked-prod", "https://10.0.0.5/repo.git", vcs.URLPolicy{AllowLocalFixtures: false}},
		{"local-dir-blocked-prod", "/tmp/some-repo", vcs.URLPolicy{AllowLocalFixtures: false}},
		{"etc-passwd-fixture", "file:///etc/passwd", vcs.URLPolicy{AllowLocalFixtures: true}},
		{"private-etc-fixture", "/private/etc/hosts", vcs.URLPolicy{AllowLocalFixtures: true}},
		{"outside-allowed-root", "/var/tmp/repo", vcs.URLPolicy{AllowLocalFixtures: true, AllowedLocalPathRoots: []string{"/nonexistent/allowed-root"}}},
	}
	if home != "" {
		denied = append(denied, struct {
			name string
			url  string
			pol  vcs.URLPolicy
		}{"user-ssh-dir", filepath.Join(home, ".ssh"), vcs.URLPolicy{AllowLocalFixtures: true}})
	}

	for _, tc := range denied {
		if err := vcs.ValidateRepositoryURL(tc.url, tc.pol); !errors.Is(err, vcs.ErrSSRFDenied) {
			t.Fatalf("%s (%q): expected ErrSSRFDenied, got %v", tc.name, tc.url, err)
		}
	}

	tmpRepo := t.TempDir()
	if err := vcs.ValidateRepositoryURL(tmpRepo, vcs.URLPolicy{
		AllowLocalFixtures:    true,
		AllowedLocalPathRoots: []string{tmpRepo},
	}); err != nil {
		t.Fatalf("expected temp fixture dir within AllowedLocalPathRoots to succeed, got %v", err)
	}
}

func TestGitHubWebhookVerificationAndParsingEdgeCases(t *testing.T) {
	body := []byte(`{"ref":"refs/heads/release/v2","after":"0000000000000000000000000000000000000000","deleted":false,"repository":{"full_name":"acme/web"}}`)
	secret := []byte("whsec_unit_test")

	if err := vcs.VerifyGitHubSignature("", body, secret); !errors.Is(err, vcs.ErrWebhookSignatureBad) {
		t.Fatalf("expected empty signature to fail, got %v", err)
	}
	if err := vcs.VerifyGitHubSignature("sha256=not-hex", body, secret); !errors.Is(err, vcs.ErrWebhookSignatureBad) {
		t.Fatalf("expected invalid hex signature to fail, got %v", err)
	}
	sig := vcs.SignGitHubWebhook(body, secret)
	if err := vcs.VerifyGitHubSignature(sig, body, nil); !errors.Is(err, vcs.ErrWebhookSignatureBad) {
		t.Fatalf("expected empty secret to fail, got %v", err)
	}
	if err := vcs.VerifyGitHubSignature(sig, body, secret); err != nil {
		t.Fatalf("expected valid signature to succeed, got %v", err)
	}

	ev, err := vcs.ParseGitHubPushPayload(body)
	if err != nil {
		t.Fatalf("ParseGitHubPushPayload: %v", err)
	}
	if !ev.Deleted || ev.Branch != "release/v2" {
		t.Fatalf("expected all-zero after SHA to mark Deleted=true on release/v2, got %+v", ev)
	}

	if _, err := vcs.ParseGitHubPushPayload([]byte("{malformed")); !errors.Is(err, vcs.ErrInvalidWebhookEvent) {
		t.Fatalf("expected ErrInvalidWebhookEvent on malformed JSON, got %v", err)
	}

	// Verify CheckoutFixedRevision rejects git option injection in Branch and CommitSHA
	tmp := t.TempDir()
	if _, err := vcs.CheckoutFixedRevision(context.Background(), vcs.CheckoutInput{
		CloneURL:  tmp,
		Branch:    "--upload-pack=evil",
		DestDir:   filepath.Join(tmp, "out1"),
		URLPolicy: vcs.URLPolicy{AllowLocalFixtures: true},
	}); !errors.Is(err, vcs.ErrSSRFDenied) {
		t.Fatalf("expected ErrSSRFDenied on branch option injection, got %v", err)
	}
	if _, err := vcs.CheckoutFixedRevision(context.Background(), vcs.CheckoutInput{
		CloneURL:  tmp,
		Branch:    "main",
		CommitSHA: "--orphan=evil",
		DestDir:   filepath.Join(tmp, "out2"),
		URLPolicy: vcs.URLPolicy{AllowLocalFixtures: true},
	}); !errors.Is(err, vcs.ErrSSRFDenied) {
		t.Fatalf("expected ErrSSRFDenied on commit SHA option injection, got %v", err)
	}

	// Verify GitHubBranchHead blocks HTTP 302 redirect SSRF to cloud metadata IP
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer redirSrv.Close()
	if _, err := vcs.GitHubBranchHead(context.Background(), redirSrv.URL, "acme/web", "main", "ghp_secret", vcs.URLPolicy{AllowLocalFixtures: true}, nil); !errors.Is(err, vcs.ErrSSRFDenied) {
		t.Fatalf("expected HTTP 302 redirect to metadata IP to fail with ErrSSRFDenied, got %v", err)
	}

	prEv, err := vcs.ParseGitHubPullRequestPayload([]byte(`{
		"action": "opened",
		"number": 19,
		"pull_request": {
			"number": 19,
			"title": "Preview branch",
			"head": { "ref": "feat/preview", "sha": "abcdef1234567890" },
			"base": { "ref": "main" }
		},
		"repository": { "full_name": "acme/web" }
	}`))
	if err != nil || prEv.Number != 19 || prEv.Action != "opened" || prEv.HeadBranch != "feat/preview" {
		t.Fatalf("unexpected ParseGitHubPullRequestPayload result: %+v err=%v", prEv, err)
	}
	if _, err := vcs.ParseGitHubPullRequestPayload([]byte(`{"action":""}`)); !errors.Is(err, vcs.ErrInvalidWebhookEvent) {
		t.Fatalf("expected ErrInvalidWebhookEvent on missing PR number/action, got %v", err)
	}
	_ = strings.TrimSpace
	_ = time.UTC
}
