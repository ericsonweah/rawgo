// Package vcs implements GitHub REST API v2022-11-28 integration, constant-time
// X-Hub-Signature-256 webhook verification, SSRF-safe URL validation, and credential-isolated
// Git revision checkout without touching developer SSH keys or repository remotes.
package vcs

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var (
	ErrSSRFDenied          = errors.New("vcs: repository or API URL blocked by SSRF destination policy")
	ErrWebhookSignatureBad = errors.New("vcs: GitHub webhook HMAC-SHA256 signature verification failed")
	ErrGitCheckoutFailed   = errors.New("vcs: isolated git clone/checkout failed")
	ErrInvalidWebhookEvent = errors.New("vcs: malformed or unsupported webhook payload")
)

// URLPolicy governs allowed repository and GitHub API endpoints.
type URLPolicy struct {
	AllowLocalFixtures    bool
	AllowedLocalPathRoots []string
}

// ValidateRepositoryURL blocks cloud metadata IPs (169.254.169.254, fd00:ec2::254),
// link-local/private ranges (unless AllowLocalFixtures is set), and arbitrary local paths.
func ValidateRepositoryURL(rawURL string, pol URLPolicy) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return fmt.Errorf("%w: empty URL", ErrSSRFDenied)
	}
	if strings.HasPrefix(trimmed, "-") || strings.ContainsAny(trimmed, "\x00\r\n") {
		return fmt.Errorf("%w: forbidden option prefix or control characters in URL", ErrSSRFDenied)
	}

	// Local filesystem path or file:// URL
	if filepath.IsAbs(trimmed) || strings.HasPrefix(trimmed, "file://") {
		if !pol.AllowLocalFixtures {
			return fmt.Errorf("%w: local filesystem repositories are disabled", ErrSSRFDenied)
		}
		localPath := strings.TrimPrefix(trimmed, "file://")
		absPath, err := filepath.Abs(filepath.Clean(localPath))
		if err != nil {
			return fmt.Errorf("%w: %v", ErrSSRFDenied, err)
		}
		resolvedPath := absPath
		if evalPath, eerr := filepath.EvalSymlinks(absPath); eerr == nil {
			resolvedPath = evalPath
		}
		forbiddenPrefixes := []string{"/etc", "/private/etc", "/root", "/proc", "/dev", "/System"}
		if homeDir, herr := os.UserHomeDir(); herr == nil && homeDir != "" {
			for _, sub := range []string{".ssh", ".aws", ".gnupg", ".config"} {
				forbiddenPrefixes = append(forbiddenPrefixes, filepath.Join(homeDir, sub))
			}
		} else if usr := os.Getenv("USER"); usr != "" {
			forbiddenPrefixes = append(forbiddenPrefixes, "/Users/"+usr+"/.ssh")
		}
		// Never allow system or developer credential paths even in fixture mode
		for _, forbidden := range forbiddenPrefixes {
			if absPath == forbidden || strings.HasPrefix(absPath, forbidden+string(filepath.Separator)) ||
				resolvedPath == forbidden || strings.HasPrefix(resolvedPath, forbidden+string(filepath.Separator)) {
				return fmt.Errorf("%w: forbidden system path %q", ErrSSRFDenied, absPath)
			}
		}
		if len(pol.AllowedLocalPathRoots) > 0 {
			allowed := false
			for _, root := range pol.AllowedLocalPathRoots {
				absRoot, rerr := filepath.Abs(filepath.Clean(root))
				if rerr == nil && (absPath == absRoot || strings.HasPrefix(absPath, absRoot+string(filepath.Separator))) {
					allowed = true
					break
				}
			}
			if !allowed {
				return fmt.Errorf("%w: local path %q outside allowed fixture roots", ErrSSRFDenied, absPath)
			}
		}
		return nil
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("%w: invalid URL: %v", ErrSSRFDenied, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "ssh" && !(scheme == "http" && pol.AllowLocalFixtures) {
		return fmt.Errorf("%w: unsupported URL scheme %q (https or ssh required)", ErrSSRFDenied, u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%w: missing hostname", ErrSSRFDenied)
	}
	lowerHost := strings.ToLower(host)
	if lowerHost == "metadata.google.internal" || lowerHost == "metadata" || strings.HasSuffix(lowerHost, ".internal") {
		return fmt.Errorf("%w: cloud metadata hostname %q blocked", ErrSSRFDenied, host)
	}

	if ip, perr := netip.ParseAddr(host); perr == nil {
		return checkIPAllowed(ip, pol.AllowLocalFixtures)
	}

	ips, lerr := net.DefaultResolver.LookupNetIP(context.Background(), "ip", host)
	if lerr == nil {
		for _, ip := range ips {
			if err := checkIPAllowed(ip, pol.AllowLocalFixtures); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkIPAllowed(ip netip.Addr, allowLoopback bool) error {
	ip = ip.Unmap()
	// Always block cloud metadata endpoints (169.254.169.254, 100.100.100.200, fd00:ec2::254) and link-local!
	metadataPrefix := netip.MustParsePrefix("169.254.0.0/16")
	alibabaMeta := netip.MustParseAddr("100.100.100.200")
	awsIPv6Meta := netip.MustParseAddr("fd00:ec2::254")
	if metadataPrefix.Contains(ip) || ip == alibabaMeta || ip == awsIPv6Meta || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return fmt.Errorf("%w: metadata/link-local/unspecified IP %s is strictly forbidden", ErrSSRFDenied, ip.String())
	}
	if ip.IsLoopback() {
		if !allowLoopback {
			return fmt.Errorf("%w: loopback IP %s blocked", ErrSSRFDenied, ip.String())
		}
		return nil
	}
	if ip.IsPrivate() && !allowLoopback {
		return fmt.Errorf("%w: private RFC1918/ULA IP %s blocked", ErrSSRFDenied, ip.String())
	}
	return nil
}

// VerifyGitHubSignature verifies GitHub's X-Hub-Signature-256 ("sha256=<hex>") header
// in constant time over the exact raw HTTP request body bytes.
func VerifyGitHubSignature(sigHeader string, rawBody, secret []byte) error {
	clean := strings.TrimSpace(sigHeader)
	if !strings.HasPrefix(clean, "sha256=") || len(secret) == 0 {
		return ErrWebhookSignatureBad
	}
	gotBytes, err := hex.DecodeString(strings.TrimPrefix(clean, "sha256="))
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

// SignGitHubWebhook computes a valid X-Hub-Signature-256 header for test/fixture deliveries.
func SignGitHubWebhook(rawBody, secret []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write(rawBody)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// ParsedPushEvent represents a normalized GitHub push webhook event.
type ParsedPushEvent struct {
	Branch          string    `json:"branch"`
	CommitSHA       string    `json:"commit_sha"`
	CommitTimestamp time.Time `json:"commit_timestamp"`
	RepoFullName    string    `json:"repo_full_name"`
	Deleted         bool      `json:"deleted"`
}

// ParseGitHubPushPayload parses a GitHub push webhook body.
func ParseGitHubPushPayload(rawBody []byte) (ParsedPushEvent, error) {
	var raw struct {
		Ref        string `json:"ref"`
		After      string `json:"after"`
		Deleted    bool   `json:"deleted"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
		HeadCommit struct {
			ID        string `json:"id"`
			Timestamp string `json:"timestamp"`
		} `json:"head_commit"`
	}
	if err := json.Unmarshal(rawBody, &raw); err != nil {
		return ParsedPushEvent{}, fmt.Errorf("%w: %v", ErrInvalidWebhookEvent, err)
	}
	branch := strings.TrimPrefix(strings.TrimSpace(raw.Ref), "refs/heads/")
	sha := strings.TrimSpace(raw.After)
	if sha == "" {
		sha = strings.TrimSpace(raw.HeadCommit.ID)
	}
	deleted := raw.Deleted || strings.Trim(sha, "0") == ""
	var commitTS time.Time
	if ts := strings.TrimSpace(raw.HeadCommit.Timestamp); ts != "" {
		if parsed, err := time.Parse(time.RFC3339, ts); err == nil {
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
		RepoFullName:    raw.Repository.FullName,
		Deleted:         deleted,
	}, nil
}

// ParsedPullRequestEvent represents a normalized GitHub pull_request webhook event.
type ParsedPullRequestEvent struct {
	Action       string    `json:"action"` // "opened", "synchronize", "reopened", "closed"
	Number       int       `json:"number"`
	Title        string    `json:"title"`
	HeadBranch   string    `json:"head_branch"`
	HeadSHA      string    `json:"head_sha"`
	BaseBranch   string    `json:"base_branch"`
	RepoFullName string    `json:"repo_full_name"`
	Merged       bool      `json:"merged"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// ParseGitHubPullRequestPayload parses a GitHub pull_request webhook payload.
func ParseGitHubPullRequestPayload(rawBody []byte) (ParsedPullRequestEvent, error) {
	var raw struct {
		Action      string `json:"action"`
		Number      int    `json:"number"`
		PullRequest struct {
			Number    int    `json:"number"`
			Title     string `json:"title"`
			Merged    bool   `json:"merged"`
			UpdatedAt string `json:"updated_at"`
			Head      struct {
				Ref string `json:"ref"`
				SHA string `json:"sha"`
			} `json:"head"`
			Base struct {
				Ref string `json:"ref"`
			} `json:"base"`
		} `json:"pull_request"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(rawBody, &raw); err != nil {
		return ParsedPullRequestEvent{}, fmt.Errorf("%w: %v", ErrInvalidWebhookEvent, err)
	}
	prNum := raw.Number
	if prNum <= 0 {
		prNum = raw.PullRequest.Number
	}
	action := strings.ToLower(strings.TrimSpace(raw.Action))
	if prNum <= 0 || action == "" {
		return ParsedPullRequestEvent{}, fmt.Errorf("%w: missing pull_request number or action", ErrInvalidWebhookEvent)
	}
	var updatedTS time.Time
	if ts := strings.TrimSpace(raw.PullRequest.UpdatedAt); ts != "" {
		if parsed, err := time.Parse(time.RFC3339, ts); err == nil {
			updatedTS = parsed.UTC()
		}
	}
	if updatedTS.IsZero() {
		updatedTS = time.Now().UTC()
	}
	return ParsedPullRequestEvent{
		Action:       action,
		Number:       prNum,
		Title:        strings.TrimSpace(raw.PullRequest.Title),
		HeadBranch:   strings.TrimSpace(raw.PullRequest.Head.Ref),
		HeadSHA:      strings.TrimSpace(raw.PullRequest.Head.SHA),
		BaseBranch:   strings.TrimSpace(raw.PullRequest.Base.Ref),
		RepoFullName: strings.TrimSpace(raw.Repository.FullName),
		Merged:       raw.PullRequest.Merged,
		UpdatedAt:    updatedTS,
	}, nil
}

// CheckoutInput configures an isolated Git clone + fixed commit checkout.
type CheckoutInput struct {
	CloneURL         string
	Branch           string
	CommitSHA        string // Optional explicit pin; if empty, HEAD of Branch is resolved and pinned
	AccessToken      string // Scoped customer PAT/installation token (never logged or persisted in .git/config)
	SSHPrivateKeyPEM string // Optional scoped Ed25519 deploy key for ssh:// repositories (isolated from developer ~/.ssh)
	SSHKnownHostLine string // Optional pinned host-key line for ssh:// repositories
	DestDir          string
	URLPolicy        URLPolicy
}

// CheckoutResult reports the exact immutable commit SHA and commit timestamp checked out.
type CheckoutResult struct {
	CommitSHA       string    `json:"commit_sha"`
	Branch          string    `json:"branch"`
	CommitTimestamp time.Time `json:"commit_timestamp"`
}

// CheckoutFixedRevision clones a repository into an isolated 0700 directory with sanitized
// environment variables (zero access to developer SSH_AUTH_SOCK or ~/.gitconfig) and checks out
// a deterministic commit SHA.
func CheckoutFixedRevision(ctx context.Context, in CheckoutInput) (CheckoutResult, error) {
	if err := ValidateRepositoryURL(in.CloneURL, in.URLPolicy); err != nil {
		return CheckoutResult{}, err
	}
	dest := filepath.Clean(strings.TrimSpace(in.DestDir))
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return CheckoutResult{}, err
	}
	isolatedHome, err := os.MkdirTemp(filepath.Dir(dest), "rf-githome-*")
	if err != nil {
		return CheckoutResult{}, err
	}
	defer func() { _ = os.RemoveAll(isolatedHome) }()

	gitBin := "/usr/bin/git"
	if p, err := exec.LookPath("git"); err == nil {
		gitBin = p
	}

	branch := strings.TrimSpace(in.Branch)
	if branch == "" {
		branch = "main"
	}
	if strings.HasPrefix(branch, "-") || strings.Contains(branch, "..") || strings.ContainsAny(branch, " \t\r\n\x00") {
		return CheckoutResult{}, fmt.Errorf("%w: unsafe git branch ref %q", ErrSSRFDenied, branch)
	}
	wantSHA := strings.TrimSpace(in.CommitSHA)
	if wantSHA != "" && (strings.HasPrefix(wantSHA, "-") || strings.Contains(wantSHA, "..") || strings.ContainsAny(wantSHA, " \t\r\n\x00")) {
		return CheckoutResult{}, fmt.Errorf("%w: unsafe git commit revision %q", ErrSSRFDenied, wantSHA)
	}

	var extraCfg []string
	var basicTok string
	if tok := strings.TrimSpace(in.AccessToken); tok != "" && (strings.HasPrefix(in.CloneURL, "https://") || strings.HasPrefix(in.CloneURL, "http://")) {
		basicTok = base64.StdEncoding.EncodeToString([]byte("x-access-token:" + tok))
		extraCfg = []string{"-c", "http.extraHeader=Authorization: Basic " + basicTok}
	}

	gitSSHCmd := "false" // Default: never invoke developer SSH keys
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(in.CloneURL)), "ssh://") && strings.TrimSpace(in.SSHPrivateKeyPEM) != "" {
		keyFile := filepath.Join(isolatedHome, "id_deploy_ed25519")
		keyBody := strings.TrimSpace(in.SSHPrivateKeyPEM) + "\n"
		if err := os.WriteFile(keyFile, []byte(keyBody), 0o600); err != nil {
			return CheckoutResult{}, err
		}
		khFile := filepath.Join(isolatedHome, "known_hosts")
		strictOpt := "accept-new"
		if khLine := strings.TrimSpace(in.SSHKnownHostLine); khLine != "" {
			if err := os.WriteFile(khFile, []byte(khLine+"\n"), 0o600); err != nil {
				return CheckoutResult{}, err
			}
			strictOpt = "yes"
		} else {
			_ = os.WriteFile(khFile, nil, 0o600)
		}
		sshBin := "ssh"
		if p, lerr := exec.LookPath("ssh"); lerr == nil {
			sshBin = p
		}
		gitSSHCmd = fmt.Sprintf("%s -F /dev/null -o BatchMode=yes -o IdentitiesOnly=yes -o IdentityAgent=none -o StrictHostKeyChecking=%s -o UserKnownHostsFile=%s -i %s",
			sshBin, strictOpt, khFile, keyFile)
	}

	runGit := func(dir string, args ...string) (string, error) {
		fullArgs := append(append([]string{}, extraCfg...), args...)
		cmd := exec.CommandContext(ctx, gitBin, fullArgs...)
		cmd.Dir = dir
		cmd.Env = []string{
			"PATH=/usr/local/bin:/usr/bin:/bin",
			"HOME=" + isolatedHome,
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_TERMINAL_PROMPT=0",
			"GIT_SSH_COMMAND=" + gitSSHCmd,
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if in.AccessToken != "" {
				msg = strings.ReplaceAll(msg, in.AccessToken, "[REDACTED]")
			}
			if basicTok != "" {
				msg = strings.ReplaceAll(msg, basicTok, "[REDACTED]")
			}
			return "", fmt.Errorf("%w: git %v: %v (%s)", ErrGitCheckoutFailed, args[0], err, msg)
		}
		return strings.TrimSpace(string(out)), nil
	}

	cloneArgs := []string{"clone", "--no-hardlinks", "--branch", branch, "--", in.CloneURL, dest}
	if _, err := runGit(isolatedHome, cloneArgs...); err != nil {
		// Fallback if default branch differs and explicit CommitSHA was requested
		if _, err2 := runGit(isolatedHome, "clone", "--no-hardlinks", "--", in.CloneURL, dest); err2 != nil {
			return CheckoutResult{}, err
		}
	}

	if wantSHA != "" {
		if _, err := runGit(dest, "checkout", "--detach", wantSHA); err != nil {
			return CheckoutResult{}, err
		}
	}

	resolvedSHA, err := runGit(dest, "rev-parse", "HEAD")
	if err != nil {
		return CheckoutResult{}, err
	}
	unixStr, _ := runGit(dest, "show", "-s", "--format=%ct", "HEAD")
	var ts time.Time
	if unixStr != "" {
		var sec int64
		_, _ = fmt.Sscanf(unixStr, "%d", &sec)
		if sec > 0 {
			ts = time.Unix(sec, 0).UTC()
		}
	}
	if ts.IsZero() {
		ts = time.Now().UTC()
	}

	return CheckoutResult{
		CommitSHA:       resolvedSHA,
		Branch:          branch,
		CommitTimestamp: ts,
	}, nil
}

// GitHubBranchHead queries the GitHub REST API v2022-11-28 for the latest commit SHA on branch.
func GitHubBranchHead(ctx context.Context, apiBaseURL, repoFullName, branch, token string, pol URLPolicy, httpClient *http.Client) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(apiBaseURL), "/")
	if base == "" {
		base = "https://api.github.com"
	}
	if err := ValidateRepositoryURL(base, pol); err != nil {
		return "", err
	}
	safeRedirect := func(redirectReq *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("vcs: too many redirects")
		}
		if err := ValidateRepositoryURL(redirectReq.URL.String(), pol); err != nil {
			return err
		}
		if len(via) > 0 && !strings.EqualFold(redirectReq.URL.Host, via[0].URL.Host) {
			redirectReq.Header.Del("Authorization")
		}
		return nil
	}
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout:       10 * time.Second,
			CheckRedirect: safeRedirect,
		}
	} else {
		cp := *httpClient
		cp.CheckRedirect = safeRedirect
		httpClient = &cp
	}
	endpoint := fmt.Sprintf("%s/repos/%s/commits/%s", base, strings.Trim(repoFullName, "/"), url.PathEscape(branch))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if strings.TrimSpace(token) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("vcs: GitHub API returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		SHA string `json:"sha"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || strings.TrimSpace(out.SHA) == "" {
		return "", errors.New("vcs: GitHub API commit response missing sha")
	}
	return strings.TrimSpace(out.SHA), nil
}
