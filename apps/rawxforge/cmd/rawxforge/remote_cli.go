package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
)

func resolveServerAndToken(serverFlag, tokenFlag string) (string, string) {
	srv := strings.TrimRight(strings.TrimSpace(serverFlag), "/")
	if srv == "" {
		srv = strings.TrimRight(strings.TrimSpace(os.Getenv("RAWXFORGE_URL")), "/")
	}
	if srv == "" {
		srv = "http://127.0.0.1:8090"
	}
	tok := strings.TrimSpace(tokenFlag)
	if tok == "" {
		tok = strings.TrimSpace(os.Getenv("RAWXFORGE_TOKEN"))
	}
	return srv, tok
}

func doAPIJSON(ctx context.Context, method, fullURL, token string, reqBody any, out any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := (&http.Client{Timeout: 45 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	if out != nil && len(respBytes) > 0 {
		return json.Unmarshal(respBytes, out)
	}
	return nil
}

func waitRemoteOperation(ctx context.Context, srvURL, token, orgID, opID string) (domain.Operation, error) {
	lastSeq := 0
	for {
		var logsWrap struct {
			Logs []domain.OperationLogEntry `json:"logs"`
		}
		_ = doAPIJSON(ctx, http.MethodGet, fmt.Sprintf("%s/api/v1/operations/%s/logs?org_id=%s&after_seq=%d",
			srvURL, url.PathEscape(opID), url.QueryEscape(orgID), lastSeq), token, nil, &logsWrap)
		for _, l := range logsWrap.Logs {
			fmt.Fprintf(os.Stderr, "[%s] [%s] %s\n", l.Timestamp.Format("15:04:05"), l.Step, l.Message)
			if l.Seq > lastSeq {
				lastSeq = l.Seq
			}
		}

		var op domain.Operation
		if err := doAPIJSON(ctx, http.MethodGet, fmt.Sprintf("%s/api/v1/operations/%s?org_id=%s",
			srvURL, url.PathEscape(opID), url.QueryEscape(orgID)), token, nil, &op); err != nil {
			return domain.Operation{}, err
		}
		switch op.State {
		case domain.OpSucceeded:
			return op, nil
		case domain.OpFailed, domain.OpCancelled, domain.OpUncertain:
			return op, fmt.Errorf("operation %s ended in state %s: %s", op.OperationID, op.State, op.ErrorMessage)
		}
		select {
		case <-ctx.Done():
			return op, ctx.Err()
		case <-time.After(350 * time.Millisecond):
		}
	}
}

func runTokenMint(args []string) {
	fs := flag.NewFlagSet("token-mint", flag.ExitOnError)
	serverURL := fs.String("server", "", "Remote RawXForge server URL (optional; uses --data-dir when omitted)")
	dataDir := fs.String("data-dir", "./var/rawxforge", "Durable control-plane state directory (offline mode)")
	appRoot := fs.String("app-root", ".", "Path to apps/rawxforge")
	orgID := fs.String("org-id", "", "Organization ID")
	email := fs.String("email", "", "Operator email")
	password := fs.String("password", "", "Operator password")
	mfaCode := fs.String("code", "", "Optional 6-digit TOTP or recovery code when 2FA is enabled")
	name := fs.String("name", "cli-operator", "Token display name")
	role := fs.String("role", "", "Scoped role (owner|admin|operator|billing|viewer)")
	ttlDays := fs.Int("ttl-days", 30, "Token TTL in days (1..365)")
	_ = fs.Parse(args)

	ctx := context.Background()
	if strings.TrimSpace(*serverURL) != "" {
		srv := strings.TrimRight(strings.TrimSpace(*serverURL), "/")
		var loginOut struct {
			AccessToken string `json:"access_token"`
		}
		if err := doAPIJSON(ctx, http.MethodPost, srv+"/api/v1/auth/login", "", map[string]string{
			"email":    strings.TrimSpace(*email),
			"password": *password,
			"code":     strings.TrimSpace(*mfaCode),
		}, &loginOut); err != nil {
			fmt.Fprintf(os.Stderr, "token-mint login error: %v\n", err)
			os.Exit(1)
		}
		var out map[string]any
		if err := doAPIJSON(ctx, http.MethodPost, srv+"/api/v1/tokens", loginOut.AccessToken, map[string]any{
			"org_id":      strings.TrimSpace(*orgID),
			"name":        strings.TrimSpace(*name),
			"scoped_role": strings.TrimSpace(*role),
			"ttl_days":    *ttlDays,
		}, &out); err != nil {
			fmt.Fprintf(os.Stderr, "token-mint error: %v\n", err)
			os.Exit(1)
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
		return
	}

	svc, err := control.New(control.Options{AppRoot: *appRoot, DataDir: *dataDir})
	if err != nil {
		fmt.Fprintf(os.Stderr, "init error: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = svc.Shutdown(ctx) }()

	u, _, err := svc.AuthenticateWithMFA(ctx, strings.TrimSpace(*email), *password, strings.TrimSpace(*mfaCode))
	if err != nil {
		fmt.Fprintf(os.Stderr, "authentication failed: %v\n", err)
		os.Exit(1)
	}
	rec, rawTok, err := svc.MintAPIToken(ctx, u, strings.TrimSpace(*orgID), strings.TrimSpace(*name), strings.TrimSpace(*role), *ttlDays)
	if err != nil {
		fmt.Fprintf(os.Stderr, "token-mint failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(map[string]any{"ok": true, "token": rec, "raw_token": rawTok}, "", "  ")
	fmt.Println(string(b))
}

func runRemoteDeploy(args []string) {
	fs := flag.NewFlagSet("deploy", flag.ExitOnError)
	serverFlag := fs.String("server", "", "RawXForge base URL (or RAWXFORGE_URL)")
	tokenFlag := fs.String("token", "", "Scoped API token rft_... (or RAWXFORGE_TOKEN)")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Target Environment ID")
	branch := fs.String("branch", "", "Optional Git branch override")
	commit := fs.String("commit", "", "Optional exact Git commit SHA")
	canaryPct := fs.Int("canary", 0, "Optional weighted canary traffic percentage (1..99)")
	breakGlass := fs.Bool("break-glass", false, "Emergency break-glass override for change-freeze guardrails")
	breakGlassReason := fs.String("break-glass-reason", "", "Incident justification for --break-glass")
	wait := fs.Bool("wait", false, "Stream logs and wait until operation completes")
	_ = fs.Parse(args)

	srvURL, tok := resolveServerAndToken(*serverFlag, *tokenFlag)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	var op domain.Operation
	if err := doAPIJSON(ctx, http.MethodPost, srvURL+"/api/v1/deployments", tok, control.TriggerDeployInput{
		OrgID:            strings.TrimSpace(*orgID),
		EnvID:            strings.TrimSpace(*envID),
		Branch:           strings.TrimSpace(*branch),
		CommitSHA:        strings.TrimSpace(*commit),
		CanaryWeightPct:  *canaryPct,
		BreakGlass:       *breakGlass,
		BreakGlassReason: strings.TrimSpace(*breakGlassReason),
	}, &op); err != nil {
		fmt.Fprintf(os.Stderr, "deploy failed: %v\n", err)
		os.Exit(1)
	}
	if *wait {
		finalOp, err := waitRemoteOperation(ctx, srvURL, tok, strings.TrimSpace(*orgID), op.OperationID)
		if err != nil {
			fmt.Fprintf(os.Stderr, "deploy wait error: %v\n", err)
			os.Exit(1)
		}
		op = finalOp
	}
	b, _ := json.MarshalIndent(op, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRollback(args []string) {
	fs := flag.NewFlagSet("rollback", flag.ExitOnError)
	serverFlag := fs.String("server", "", "RawXForge base URL (or RAWXFORGE_URL)")
	tokenFlag := fs.String("token", "", "Scoped API token rft_... (or RAWXFORGE_TOKEN)")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Target Environment ID")
	targetRel := fs.String("target-release-id", "", "Optional target Release ID (defaults to previous healthy release)")
	wait := fs.Bool("wait", false, "Wait until rollback completes")
	_ = fs.Parse(args)

	srvURL, tok := resolveServerAndToken(*serverFlag, *tokenFlag)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	var op domain.Operation
	if err := doAPIJSON(ctx, http.MethodPost, srvURL+"/api/v1/rollbacks", tok, map[string]string{
		"org_id":            strings.TrimSpace(*orgID),
		"env_id":            strings.TrimSpace(*envID),
		"target_release_id": strings.TrimSpace(*targetRel),
	}, &op); err != nil {
		fmt.Fprintf(os.Stderr, "rollback failed: %v\n", err)
		os.Exit(1)
	}
	if *wait {
		finalOp, err := waitRemoteOperation(ctx, srvURL, tok, strings.TrimSpace(*orgID), op.OperationID)
		if err != nil {
			fmt.Fprintf(os.Stderr, "rollback wait error: %v\n", err)
			os.Exit(1)
		}
		op = finalOp
	}
	b, _ := json.MarshalIndent(op, "", "  ")
	fmt.Println(string(b))
}

func runRemoteLogs(args []string) {
	fs := flag.NewFlagSet("logs", flag.ExitOnError)
	serverFlag := fs.String("server", "", "RawXForge base URL (or RAWXFORGE_URL)")
	tokenFlag := fs.String("token", "", "Scoped API token rft_... (or RAWXFORGE_TOKEN)")
	orgID := fs.String("org-id", "", "Organization ID")
	opID := fs.String("op-id", "", "Operation ID")
	follow := fs.Bool("follow", false, "Stream live SSE operation logs until completion")
	_ = fs.Parse(args)

	srvURL, tok := resolveServerAndToken(*serverFlag, *tokenFlag)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	cleanOrg := strings.TrimSpace(*orgID)
	cleanOp := strings.TrimSpace(*opID)

	lastSeq := 0
	var logsWrap struct {
		Logs []domain.OperationLogEntry `json:"logs"`
	}
	if err := doAPIJSON(ctx, http.MethodGet, fmt.Sprintf("%s/api/v1/operations/%s/logs?org_id=%s",
		srvURL, url.PathEscape(cleanOp), url.QueryEscape(cleanOrg)), tok, nil, &logsWrap); err != nil {
		fmt.Fprintf(os.Stderr, "logs error: %v\n", err)
		os.Exit(1)
	}
	for _, l := range logsWrap.Logs {
		fmt.Printf("[%d] [%s] %s\n", l.Seq, l.Step, l.Message)
		if l.Seq > lastSeq {
			lastSeq = l.Seq
		}
	}
	if !*follow {
		return
	}

	// Check if operation already finished before opening SSE stream
	var curOp domain.Operation
	if err := doAPIJSON(ctx, http.MethodGet, fmt.Sprintf("%s/api/v1/operations/%s?org_id=%s",
		srvURL, url.PathEscape(cleanOp), url.QueryEscape(cleanOrg)), tok, nil, &curOp); err == nil {
		if curOp.State == domain.OpSucceeded || curOp.State == domain.OpFailed || curOp.State == domain.OpCancelled || curOp.State == domain.OpUncertain {
			return
		}
	}

	sseReq, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/v1/events?org_id=%s", srvURL, url.QueryEscape(cleanOrg)), nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "logs sse error: %v\n", err)
		os.Exit(1)
	}
	if tok != "" {
		sseReq.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{}).Do(sseReq)
	if err != nil {
		fmt.Fprintf(os.Stderr, "logs sse connect error: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		fmt.Fprintf(os.Stderr, "logs sse HTTP %d: %s\n", resp.StatusCode, strings.TrimSpace(string(body)))
		os.Exit(1)
	}

	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev control.SSEEvent
		if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev) != nil || ev.OperationID != cleanOp {
			continue
		}
		switch ev.Type {
		case "operation.log":
			seq, _ := strconv.Atoi(fmt.Sprint(ev.Payload["seq"]))
			if seq > lastSeq {
				lastSeq = seq
				fmt.Printf("[%d] [%v] %v\n", seq, ev.Payload["step"], ev.Payload["message"])
			}
		case "operation.progress":
			st := fmt.Sprint(ev.Payload["state"])
			if st == string(domain.OpSucceeded) || st == string(domain.OpFailed) || st == string(domain.OpCancelled) || st == string(domain.OpUncertain) {
				return
			}
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(os.Stderr, "logs stream error: %v\n", err)
		os.Exit(1)
	}
}

func runRemoteBackup(args []string) {
	fs := flag.NewFlagSet("backup", flag.ExitOnError)
	serverFlag := fs.String("server", "", "RawXForge base URL (or RAWXFORGE_URL)")
	tokenFlag := fs.String("token", "", "Scoped API token rft_... (or RAWXFORGE_TOKEN)")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	_ = fs.Parse(args)

	srvURL, tok := resolveServerAndToken(*serverFlag, *tokenFlag)
	var bk domain.BackupRecord
	if err := doAPIJSON(context.Background(), http.MethodPost, srvURL+"/api/v1/backups", tok, map[string]string{
		"org_id": strings.TrimSpace(*orgID),
		"env_id": strings.TrimSpace(*envID),
	}, &bk); err != nil {
		fmt.Fprintf(os.Stderr, "backup failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(bk, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRestore(args []string) {
	fs := flag.NewFlagSet("restore", flag.ExitOnError)
	serverFlag := fs.String("server", "", "RawXForge base URL (or RAWXFORGE_URL)")
	tokenFlag := fs.String("token", "", "Scoped API token rft_... (or RAWXFORGE_TOKEN)")
	orgID := fs.String("org-id", "", "Organization ID")
	backupID := fs.String("backup-id", "", "Backup ID to restore")
	envID := fs.String("env-id", "", "Target Environment ID")
	_ = fs.Parse(args)

	srvURL, tok := resolveServerAndToken(*serverFlag, *tokenFlag)
	var res map[string]any
	if err := doAPIJSON(context.Background(), http.MethodPost, fmt.Sprintf("%s/api/v1/backups/%s/restore", srvURL, url.PathEscape(strings.TrimSpace(*backupID))), tok, map[string]string{
		"org_id":        strings.TrimSpace(*orgID),
		"target_env_id": strings.TrimSpace(*envID),
	}, &res); err != nil {
		fmt.Fprintf(os.Stderr, "restore failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(b))
}

func runRemoteEnvSet(args []string) {
	fs := flag.NewFlagSet("env-set", flag.ExitOnError)
	serverFlag := fs.String("server", "", "RawXForge base URL (or RAWXFORGE_URL)")
	tokenFlag := fs.String("token", "", "Scoped API token rft_... (or RAWXFORGE_TOKEN)")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Target Environment ID")
	key := fs.String("key", "", "Environment variable key")
	val := fs.String("value", "", "Environment variable value")
	restart := fs.Bool("restart", false, "Trigger zero-rebuild graceful restart immediately")
	_ = fs.Parse(args)

	srvURL, tok := resolveServerAndToken(*serverFlag, *tokenFlag)
	var out map[string]any
	if err := doAPIJSON(context.Background(), http.MethodPost,
		fmt.Sprintf("%s/api/v1/environments/%s/vars", srvURL, url.PathEscape(strings.TrimSpace(*envID))), tok,
		map[string]any{
			"org_id":      strings.TrimSpace(*orgID),
			"key":         strings.TrimSpace(*key),
			"value":       *val,
			"restart_now": *restart,
		}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "env-set failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRestart(args []string) {
	fs := flag.NewFlagSet("restart", flag.ExitOnError)
	serverFlag := fs.String("server", "", "RawXForge base URL (or RAWXFORGE_URL)")
	tokenFlag := fs.String("token", "", "Scoped API token rft_... (or RAWXFORGE_TOKEN)")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Target Environment ID")
	_ = fs.Parse(args)

	srvURL, tok := resolveServerAndToken(*serverFlag, *tokenFlag)
	var out map[string]any
	if err := doAPIJSON(context.Background(), http.MethodPost,
		fmt.Sprintf("%s/api/v1/environments/%s/restart", srvURL, url.PathEscape(strings.TrimSpace(*envID))), tok,
		map[string]string{"org_id": strings.TrimSpace(*orgID)}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "restart failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteAppLogs(args []string) {
	fs := flag.NewFlagSet("app-logs", flag.ExitOnError)
	serverFlag := fs.String("server", "", "RawXForge base URL (or RAWXFORGE_URL)")
	tokenFlag := fs.String("token", "", "Scoped API token rft_... (or RAWXFORGE_TOKEN)")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Target Environment ID")
	lines := fs.Int("lines", 80, "Maximum log lines to fetch (1..200)")
	_ = fs.Parse(args)

	srvURL, tok := resolveServerAndToken(*serverFlag, *tokenFlag)
	var out struct {
		RecentLogs []string `json:"recent_logs"`
	}
	if err := doAPIJSON(context.Background(), http.MethodGet,
		fmt.Sprintf("%s/api/v1/environments/%s/logs?org_id=%s&lines=%d",
			srvURL, url.PathEscape(strings.TrimSpace(*envID)), url.QueryEscape(strings.TrimSpace(*orgID)), *lines),
		tok, nil, &out); err != nil {
		fmt.Fprintf(os.Stderr, "app-logs failed: %v\n", err)
		os.Exit(1)
	}
	for _, line := range out.RecentLogs {
		fmt.Println(line)
	}
}

func runRemoteCanary(args []string) {
	fs := flag.NewFlagSet("canary", flag.ExitOnError)
	serverFlag := fs.String("server", "", "RawXForge base URL (or RAWXFORGE_URL)")
	tokenFlag := fs.String("token", "", "Scoped API token rft_... (or RAWXFORGE_TOKEN)")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Target Environment ID")
	weight := fs.Int("weight", -1, "Set canary traffic weight percentage (0..100)")
	promote := fs.Bool("promote", false, "Promote active canary release to 100% live traffic")
	abort := fs.Bool("abort", false, "Abort active canary release and restore 100% stable traffic")
	_ = fs.Parse(args)

	action := "weight"
	if *promote {
		action = "promote"
	} else if *abort {
		action = "abort"
	} else if *weight < 0 {
		fmt.Fprintln(os.Stderr, "canary requires --weight <0..100>, --promote, or --abort")
		os.Exit(2)
	}

	srvURL, tok := resolveServerAndToken(*serverFlag, *tokenFlag)
	var out map[string]any
	if err := doAPIJSON(context.Background(), http.MethodPost,
		fmt.Sprintf("%s/api/v1/environments/%s/canary", srvURL, url.PathEscape(strings.TrimSpace(*envID))), tok,
		map[string]any{
			"org_id":     strings.TrimSpace(*orgID),
			"action":     action,
			"weight_pct": *weight,
		}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "canary failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runControlPlaneSnapshot(args []string) {
	fs := flag.NewFlagSet("snapshot", flag.ExitOnError)
	dataDir := fs.String("data-dir", "./var/rawxforge", "Durable control-plane state directory")
	appRoot := fs.String("app-root", ".", "Path to apps/rawxforge")
	passphrase := fs.String("passphrase", "", "Encryption passphrase (min 12 chars, or RAWXFORGE_SNAPSHOT_PASSPHRASE)")
	outPath := fs.String("out", "rawxforge-control-plane.rfdr", "Output encrypted snapshot path")
	_ = fs.Parse(args)

	pass := strings.TrimSpace(*passphrase)
	if pass == "" {
		pass = strings.TrimSpace(os.Getenv("RAWXFORGE_SNAPSHOT_PASSPHRASE"))
	}
	svc, err := control.New(control.Options{AppRoot: *appRoot, DataDir: *dataDir})
	if err != nil {
		fmt.Fprintf(os.Stderr, "snapshot init error: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	snapBytes, shaHex, err := svc.ExportControlPlaneSnapshot(context.Background(), nil, pass)
	if err != nil {
		fmt.Fprintf(os.Stderr, "snapshot failed: %v\n", err)
		os.Exit(1)
	}
	if err := os.MkdirAll(filepath.Dir(*outPath), 0o700); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir error: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*outPath, snapBytes, 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "write error: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(map[string]any{
		"ok":         true,
		"path":       *outPath,
		"size_bytes": len(snapBytes),
		"sha256":     shaHex,
	}, "", "  ")
	fmt.Println(string(b))
}

func runControlPlaneSnapshotRestore(args []string) {
	fs := flag.NewFlagSet("snapshot-restore", flag.ExitOnError)
	inPath := fs.String("in", "", "Input encrypted snapshot path (.rfdr)")
	targetDir := fs.String("target-data-dir", "./var/rawxforge", "Target control-plane state directory")
	passphrase := fs.String("passphrase", "", "Decryption passphrase (or RAWXFORGE_SNAPSHOT_PASSPHRASE)")
	_ = fs.Parse(args)

	pass := strings.TrimSpace(*passphrase)
	if pass == "" {
		pass = strings.TrimSpace(os.Getenv("RAWXFORGE_SNAPSHOT_PASSPHRASE"))
	}
	raw, err := os.ReadFile(strings.TrimSpace(*inPath))
	if err != nil {
		fmt.Fprintf(os.Stderr, "snapshot-restore read error: %v\n", err)
		os.Exit(1)
	}
	rep, err := control.RestoreControlPlaneSnapshot(context.Background(), *targetDir, raw, pass)
	if err != nil {
		fmt.Fprintf(os.Stderr, "snapshot-restore failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(map[string]any{"ok": true, "restore": rep}, "", "  ")
	fmt.Println(string(b))
}

func runSelfHostKit(args []string) {
	fs := flag.NewFlagSet("self-host-kit", flag.ExitOnError)
	domainName := fs.String("domain", "forge.example.com", "Public domain for RawXForge Control Plane")
	listenAddr := fs.String("listen-addr", "127.0.0.1:8090", "Local HTTP listen address behind Caddy")
	dataDir := fs.String("data-dir", "/var/lib/rawxforge", "Durable Linux data directory")
	outPath := fs.String("out", "rawxforge-self-host-kit.tar.gz", "Output .tar.gz path")
	_ = fs.Parse(args)

	tarBytes, shaHex, err := control.GenerateSelfHostKit(control.SelfHostKitOptions{
		Domain:     *domainName,
		ListenAddr: *listenAddr,
		DataDir:    *dataDir,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "self-host-kit error: %v\n", err)
		os.Exit(1)
	}
	if err := os.MkdirAll(filepath.Dir(*outPath), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir error: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*outPath, tarBytes, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write error: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(map[string]any{
		"ok":         true,
		"path":       *outPath,
		"size_bytes": len(tarBytes),
		"sha256":     shaHex,
	}, "", "  ")
	fmt.Println(string(b))
}

type remoteCLIClient struct {
	base  string
	token string
}

func newRemoteClient(serverFlag, tokenFlag string) remoteCLIClient {
	b, t := resolveServerAndToken(serverFlag, tokenFlag)
	return remoteCLIClient{base: b, token: t}
}

func (c remoteCLIClient) doJSON(ctx context.Context, method, path string, reqBody any, out any) error {
	return doAPIJSON(ctx, method, c.base+path, c.token, reqBody, out)
}

func runRemoteBackingCreate(args []string) {
	fs := flag.NewFlagSet("backing-create", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Target enrolled server ID")
	envID := fs.String("env-id", "", "Optional linked environment ID for automatic Vault injection")
	name := fs.String("name", "", "Backing service name")
	engine := fs.String("engine", "redis", "Backing engine (redis or sqlite)")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/backing-services", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"linked_env_id": strings.TrimSpace(*envID),
		"name":          strings.TrimSpace(*name),
		"engine":        strings.TrimSpace(*engine),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "backing-create failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBackingSnapshot(args []string) {
	fs := flag.NewFlagSet("backing-snapshot", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	backingID := fs.String("backing-id", "", "Backing service ID")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost,
		"/api/v1/backing-services/"+url.PathEscape(strings.TrimSpace(*backingID))+"/snapshot",
		map[string]any{"org_id": strings.TrimSpace(*orgID)}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "backing-snapshot failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBackingRotate(args []string) {
	fs := flag.NewFlagSet("backing-rotate", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	backingID := fs.String("backing-id", "", "Backing service ID")
	restartNow := fs.Bool("restart", false, "Gracefully restart linked environment after rotating credentials")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost,
		"/api/v1/backing-services/"+url.PathEscape(strings.TrimSpace(*backingID))+"/rotate",
		map[string]any{
			"org_id":             strings.TrimSpace(*orgID),
			"restart_linked_env": *restartNow,
		}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "backing-rotate failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteClusterPool(args []string) {
	fs := flag.NewFlagSet("cluster-pool", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	serversCSV := fs.String("servers", "", "Comma-separated additional server IDs")
	batchSize := fs.Int("batch-size", 1, "Rolling batch size")
	_ = fs.Parse(args)

	var srvIDs []string
	for _, part := range strings.Split(*serversCSV, ",") {
		if clean := strings.TrimSpace(part); clean != "" {
			srvIDs = append(srvIDs, clean)
		}
	}

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost,
		"/api/v1/environments/"+url.PathEscape(strings.TrimSpace(*envID))+"/cluster",
		map[string]any{
			"org_id":             strings.TrimSpace(*orgID),
			"cluster_server_ids": srvIDs,
			"rolling_batch_size": *batchSize,
		}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "cluster-pool failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteClusterProbe(args []string) {
	fs := flag.NewFlagSet("cluster-probe", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost,
		"/api/v1/environments/"+url.PathEscape(strings.TrimSpace(*envID))+"/cluster-probe",
		map[string]any{"org_id": strings.TrimSpace(*orgID)}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "cluster-probe failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSMTPConfig(args []string) {
	fs := flag.NewFlagSet("smtp-config", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	enabled := fs.Bool("enabled", true, "Enable outbound transactional mail")
	mode := fs.String("mode", "smtp", "Delivery mode (smtp or capture)")
	host := fs.String("host", "", "SMTP server hostname")
	port := fs.Int("port", 587, "SMTP server port")
	tlsPolicy := fs.String("tls", "starttls_required", "TLS policy (starttls_required, implicit_tls, local_plain)")
	username := fs.String("username", "", "SMTP username")
	password := fs.String("password", "", "SMTP password")
	fromAddr := fs.String("from", "noreply@rawxforge.local", "Sender From email address")
	fromName := fs.String("from-name", "RawXForge Control Plane", "Sender display name")
	insecureTestTLS := fs.Bool("insecure-test-tls", false, "Allow self-signed TLS cert on local loopback test fixture")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/smtp", map[string]any{
		"org_id":                  strings.TrimSpace(*orgID),
		"enabled":                 *enabled,
		"mode":                    strings.TrimSpace(*mode),
		"host":                    strings.TrimSpace(*host),
		"port":                    *port,
		"tls_policy":              strings.TrimSpace(*tlsPolicy),
		"username":                strings.TrimSpace(*username),
		"password":                strings.TrimSpace(*password),
		"from_address":            strings.TrimSpace(*fromAddr),
		"from_name":               strings.TrimSpace(*fromName),
		"allow_insecure_test_tls": *insecureTestTLS,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "smtp-config failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSMTPTest(args []string) {
	fs := flag.NewFlagSet("smtp-test", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	toEmail := fs.String("to", "", "Recipient email address")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/smtp/test", map[string]any{
		"org_id":   strings.TrimSpace(*orgID),
		"to_email": strings.TrimSpace(*toEmail),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "smtp-test failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBillingGateway(args []string) {
	fs := flag.NewFlagSet("billing-gateway", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	provider := fs.String("provider", "stripe", "Webhook provider (stripe, lemonsqueezy, deterministic)")
	mode := fs.String("mode", "sandbox", "Gateway mode gate (sandbox or live)")
	secret := fs.String("secret", "", "Webhook signing secret")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/billing/gateway", map[string]any{
		"org_id":         strings.TrimSpace(*orgID),
		"provider":       strings.TrimSpace(*provider),
		"mode":           strings.TrimSpace(*mode),
		"webhook_secret": strings.TrimSpace(*secret),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "billing-gateway failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}


func runRemoteACMEIssue(args []string) {
	fs := flag.NewFlagSet("acme-issue", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	domainName := fs.String("domain", "", "Domain name")
	issuer := fs.String("issuer", "acme_local_ca", "Issuer mode (acme_local_ca or acme_directory)")
	dirURL := fs.String("directory-url", "", "ACME v2 directory URL")
	challenge := fs.String("challenge", "http-01", "ACME challenge (http-01, tls-alpn-01, dns-01)")
	email := fs.String("email", "", "Contact email")
	forceRenew := fs.Bool("force-renew", false, "Force immediate certificate renewal")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/tls", map[string]any{
		"org_id":         strings.TrimSpace(*orgID),
		"env_id":         strings.TrimSpace(*envID),
		"domain":         strings.TrimSpace(*domainName),
		"issuer_mode":    strings.TrimSpace(*issuer),
		"directory_url":  strings.TrimSpace(*dirURL),
		"challenge_type": strings.TrimSpace(*challenge),
		"contact_email":  strings.TrimSpace(*email),
		"force_renew":    *forceRenew,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "acme-issue failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteACMERenewDue(args []string) {
	fs := flag.NewFlagSet("acme-renew-due", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	withinHours := fs.Int("within-hours", 720, "Renew certificates expiring within N hours")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/tls/renew-due", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"within_hours": *withinHours,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "acme-renew-due failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteS3Config(args []string) {
	fs := flag.NewFlagSet("s3-config", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	enabled := fs.Bool("enabled", true, "Enable S3 backup target")
	provider := fs.String("provider", "s3", "S3 provider (s3, r2, minio, b2, spaces)")
	endpoint := fs.String("endpoint", "", "S3 HTTP/HTTPS endpoint")
	region := fs.String("region", "us-east-1", "AWS/S3 region")
	bucket := fs.String("bucket", "", "Target bucket name")
	prefix := fs.String("prefix", "", "Object key prefix")
	accessKey := fs.String("access-key", "", "AWS SigV4 AccessKeyID")
	secretKey := fs.String("secret-key", "", "AWS SigV4 SecretAccessKey")
	vhost := fs.Bool("vhost", false, "Use virtual-hosted-style bucket addressing")
	autoRep := fs.Bool("auto-replicate", true, "Automatically replicate verified backups to S3")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/s3-target", map[string]any{
		"org_id":                   strings.TrimSpace(*orgID),
		"enabled":                  *enabled,
		"provider":                 strings.TrimSpace(*provider),
		"endpoint":                 strings.TrimSpace(*endpoint),
		"region":                   strings.TrimSpace(*region),
		"bucket":                   strings.TrimSpace(*bucket),
		"prefix":                   strings.TrimSpace(*prefix),
		"access_key_id":            strings.TrimSpace(*accessKey),
		"secret_access_key":        strings.TrimSpace(*secretKey),
		"use_virtual_hosted_style": *vhost,
		"auto_replicate":           *autoRep,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "s3-config failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteS3Replicate(args []string) {
	fs := flag.NewFlagSet("s3-replicate", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	backupID := fs.String("backup-id", "", "Backup ID to replicate")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/backups/"+strings.TrimSpace(*backupID)+"/replicate", map[string]any{
		"org_id": strings.TrimSpace(*orgID),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "s3-replicate failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePreviewPolicy(args []string) {
	fs := flag.NewFlagSet("preview-policy", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serviceID := fs.String("service-id", "", "Service ID")
	enabled := fs.Bool("enabled", true, "Enable automatic PR/MR preview environments")
	domTmpl := fs.String("domain-template", "", "Preview domain template (e.g. pr-{number}.{base_domain})")
	autoTLS := fs.Bool("auto-tls", false, "Automatically issue RFC 8555 ACME TLS certificates for previews")
	copyVars := fs.Bool("copy-vars", true, "Copy non-secret EnvVars from base service environment")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/services/"+strings.TrimSpace(*serviceID)+"/preview-policy", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"enabled":         *enabled,
		"domain_template": strings.TrimSpace(*domTmpl),
		"auto_tls":        *autoTLS,
		"copy_env_vars":   *copyVars,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "preview-policy failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteProviderConnect(args []string) {
	fs := flag.NewFlagSet("provider-connect", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	pType := fs.String("type", "hetzner", "Cloud provider type (digitalocean, hetzner, vultr)")
	name := fs.String("name", "", "Display name")
	apiURL := fs.String("api-url", "", "Optional API base URL override")
	apiTok := fs.String("api-token", "", "Provider API bearer token")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/providers", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"provider_type": strings.TrimSpace(*pType),
		"display_name":  strings.TrimSpace(*name),
		"api_base_url":  strings.TrimSpace(*apiURL),
		"api_token":     strings.TrimSpace(*apiTok),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "provider-connect failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteServerProvision(args []string) {
	fs := flag.NewFlagSet("server-provision", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	connID := fs.String("provider-conn-id", "", "Connected cloud provider ID")
	name := fs.String("name", "", "Server hostname")
	region := fs.String("region", "", "Cloud region/location slug")
	size := fs.String("size", "", "Instance size/type slug (e.g. cx22, cax11, vc2-2c-4gb)")
	image := fs.String("image", "ubuntu-24-04-x64", "OS image slug")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/servers/provision", map[string]any{
		"org_id":           strings.TrimSpace(*orgID),
		"provider_conn_id": strings.TrimSpace(*connID),
		"name":             strings.TrimSpace(*name),
		"region":           strings.TrimSpace(*region),
		"size_slug":        strings.TrimSpace(*size),
		"image_slug":       strings.TrimSpace(*image),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "server-provision failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteEdgeShield(args []string) {
	fs := flag.NewFlagSet("edge-shield", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	enabled := fs.Bool("enabled", true, "Enable Edge Shield policy")
	rps := fs.Float64("rps", 50, "Per-IP token-bucket requests per second")
	burst := fs.Int("burst", 100, "Per-IP token-bucket burst")
	allowCIDRs := fs.String("allow-cidrs", "", "Comma-separated allowed CIDRs")
	denyCIDRs := fs.String("deny-cidrs", "", "Comma-separated denied CIDRs")
	maxBodyMB := fs.Int64("max-body-mb", 0, "Maximum HTTP request body size in MiB")
	waf := fs.Bool("waf", true, "Enable lexical SQLi/XSS/traversal request blocking")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/edge-shield", map[string]any{
		"org_id":           strings.TrimSpace(*orgID),
		"env_id":           strings.TrimSpace(*envID),
		"enabled":          *enabled,
		"requests_per_sec": *rps,
		"burst":            *burst,
		"allowed_cidrs":    []string{*allowCIDRs},
		"denied_cidrs":     []string{*denyCIDRs},
		"max_body_bytes":   *maxBodyMB * 1024 * 1024,
		"block_sqli_xss":   *waf,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "edge-shield failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteL4RouteAdd(args []string) {
	fs := flag.NewFlagSet("l4-route-add", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	srvID := fs.String("server-id", "", "Optional server ID override")
	name := fs.String("name", "", "Stream route label")
	proto := fs.String("proto", "tcp", "Protocol: tcp or udp")
	listen := fs.String("listen", "127.0.0.1:0", "Host listen address")
	target := fs.String("target", "", "Optional upstream target host:port")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/l4-routes", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"env_id":      strings.TrimSpace(*envID),
		"server_id":   strings.TrimSpace(*srvID),
		"name":        strings.TrimSpace(*name),
		"protocol":    strings.TrimSpace(*proto),
		"listen_addr": strings.TrimSpace(*listen),
		"target_addr": strings.TrimSpace(*target),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "l4-route-add failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRunTask(args []string) {
	fs := flag.NewFlagSet("run-task", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	cmdBin := fs.String("cmd", "", "Executable binary name or relative release path")
	cmdArgs := fs.String("args", "", "Space-separated arguments")
	timeout := fs.Int("timeout", 30, "Timeout in seconds (1..60)")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost,
		"/api/v1/environments/"+url.PathEscape(strings.TrimSpace(*envID))+"/tasks",
		map[string]any{
			"org_id":      strings.TrimSpace(*orgID),
			"command":     strings.TrimSpace(*cmdBin),
			"args":        control.ParseTaskArgsLine(*cmdArgs),
			"timeout_sec": *timeout,
		}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "run-task failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteProbeAdd(args []string) {
	fs := flag.NewFlagSet("probe-add", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Optional Environment ID")
	name := fs.String("name", "", "Probe label")
	kind := fs.String("kind", "", "Probe kind: http, https, or tcp")
	target := fs.String("target", "", "URL or host:port")
	sni := fs.String("sni", "", "Optional TLS SNI override")
	expect := fs.String("expect", "", "Optional response body substring")
	warnDays := fs.Int("warn-days", 14, "TLS certificate expiry warning threshold in days")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/probes", map[string]any{
		"org_id":           strings.TrimSpace(*orgID),
		"env_id":           strings.TrimSpace(*envID),
		"name":             strings.TrimSpace(*name),
		"kind":             strings.TrimSpace(*kind),
		"target":           strings.TrimSpace(*target),
		"server_name":      strings.TrimSpace(*sni),
		"expect_substring": strings.TrimSpace(*expect),
		"tls_warn_days":    *warnDays,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "probe-add failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteProbeRun(args []string) {
	fs := flag.NewFlagSet("probe-run", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/probes/run", map[string]any{
		"org_id": strings.TrimSpace(*orgID),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "probe-run failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMetricsTokenMint(args []string) {
	fs := flag.NewFlagSet("metrics-token-mint", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "Prometheus Scraper", "Token label")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/metrics-tokens", map[string]any{
		"org_id": strings.TrimSpace(*orgID),
		"name":   strings.TrimSpace(*name),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "metrics-token-mint failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSSOConfig(args []string) {
	fs := flag.NewFlagSet("sso-config", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	slug := fs.String("slug", "oidc", "Provider slug (e.g. okta, entra, google)")
	name := fs.String("name", "", "Display name")
	issuer := fs.String("issuer", "", "OIDC Issuer URL")
	clientID := fs.String("client-id", "", "OIDC Client ID")
	clientSecret := fs.String("client-secret", "", "OIDC Client Secret")
	domains := fs.String("domains", "", "Comma-separated allowed email domains")
	groups := fs.String("groups", "", "Group=role mappings (e.g. sre=admin,devs=operator)")
	defRole := fs.String("default-role", "viewer", "Default JIT role")
	autoLink := fs.Bool("auto-link", true, "Auto-link verified emails")
	enabled := fs.Bool("enabled", true, "Enable SSO provider")
	_ = fs.Parse(args)

	groupMap := make(map[string]string)
	for _, pair := range strings.Split(*groups, ",") {
		if k, v, ok := strings.Cut(strings.TrimSpace(pair), "="); ok && strings.TrimSpace(k) != "" {
			groupMap[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/sso", map[string]any{
		"org_id":                 strings.TrimSpace(*orgID),
		"slug":                   strings.TrimSpace(*slug),
		"display_name":           strings.TrimSpace(*name),
		"issuer_url":             strings.TrimSpace(*issuer),
		"client_id":              strings.TrimSpace(*clientID),
		"client_secret":          strings.TrimSpace(*clientSecret),
		"allowed_email_domains":  []string{*domains},
		"group_role_map":         groupMap,
		"default_role":           strings.TrimSpace(*defRole),
		"allow_email_auto_link":  *autoLink,
		"enabled":                *enabled,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "sso-config failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSBOMExport(args []string) {
	fs := flag.NewFlagSet("sbom-export", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	releaseID := fs.String("release-id", "", "Release ID")
	format := fs.String("format", "summary", "Export format: cyclonedx, spdx, dsse, or summary")
	_ = fs.Parse(args)

	srv, tok := resolveServerAndToken(*serverURL, *token)
	path := fmt.Sprintf("/api/v1/releases/%s/attestation?org_id=%s&format=%s",
		url.PathEscape(strings.TrimSpace(*releaseID)),
		url.QueryEscape(strings.TrimSpace(*orgID)),
		url.QueryEscape(strings.TrimSpace(*format)),
	)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv+path, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sbom-export request error: %v\n", err)
		os.Exit(1)
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sbom-export failed: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		fmt.Fprintf(os.Stderr, "sbom-export HTTP %d: %s\n", resp.StatusCode, string(raw))
		os.Exit(1)
	}
	fmt.Println(string(raw))
}

func runRemoteMaintenance(args []string) {
	fs := flag.NewFlagSet("maintenance", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	enabled := fs.Bool("enabled", true, "Enable HTTP 503 maintenance curtain")
	title := fs.String("title", "", "Maintenance heading")
	message := fs.String("message", "", "Public maintenance message")
	retryAfter := fs.Int("retry-after", 60, "Retry-After header seconds")
	bypass := fs.String("bypass-cidrs", "", "Comma-separated operator bypass CIDRs")
	statusURL := fs.String("status-url", "", "Optional status page URL")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/maintenance", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"env_id":          strings.TrimSpace(*envID),
		"enabled":         *enabled,
		"title":           strings.TrimSpace(*title),
		"message":         strings.TrimSpace(*message),
		"retry_after_sec": *retryAfter,
		"bypass_cidrs":    []string{*bypass},
		"status_url":      strings.TrimSpace(*statusURL),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "maintenance failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteStatusPage(args []string) {
	fs := flag.NewFlagSet("status-page", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	enabled := fs.Bool("enabled", true, "Publish /status/:org_slug")
	title := fs.String("title", "", "Status page title")
	subtitle := fs.String("subtitle", "", "Status page subtitle")
	supportURL := fs.String("support-url", "", "Support URL")
	showLat := fs.Bool("show-latency", true, "Display synthetic probe latency")
	announcement := fs.String("announcement", "", "Optional public banner message")
	state := fs.String("state", "", "Optional incident override (operational, maintenance, degraded, outage)")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/status-page", map[string]any{
		"org_id":              strings.TrimSpace(*orgID),
		"enabled":             *enabled,
		"title":               strings.TrimSpace(*title),
		"subtitle":            strings.TrimSpace(*subtitle),
		"support_url":         strings.TrimSpace(*supportURL),
		"show_probe_latency":  *showLat,
		"custom_announcement": strings.TrimSpace(*announcement),
		"incident_state":      strings.TrimSpace(*state),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "status-page failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRetentionConfig(args []string) {
	fs := flag.NewFlagSet("retention-config", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	enabled := fs.Bool("enabled", true, "Enable scheduled retention & maintenance sweeps")
	keepLast := fs.Int("keep-last", 7, "Keep newest N backups per environment")
	maxAgeDays := fs.Int("max-age-days", 30, "Maximum backup age in days")
	minHealthy := fs.Int("min-healthy", 1, "Minimum healthy backups always retained per environment")
	pruneS3 := fs.Bool("prune-s3", true, "Prune corresponding S3 replica objects")
	autoBackupHours := fs.Int("auto-backup-hours", 24, "Automatic snapshot interval in hours (0 to disable)")
	autoRenewTLS := fs.Bool("auto-renew-tls", true, "Sweep due ACME TLS renewals")
	autoProbes := fs.Bool("auto-probes", true, "Sweep synthetic uptime probes")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/retention", map[string]any{
		"org_id":                     strings.TrimSpace(*orgID),
		"enabled":                    *enabled,
		"keep_last_n":                *keepLast,
		"max_age_days":               *maxAgeDays,
		"min_healthy_keep":           *minHealthy,
		"prune_s3_replicas":          *pruneS3,
		"auto_backup_interval_hours": *autoBackupHours,
		"auto_renew_tls":             *autoRenewTLS,
		"auto_probe_sweep":           *autoProbes,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "retention-config failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRetentionRun(args []string) {
	fs := flag.NewFlagSet("retention-run", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	forceBackup := fs.Bool("force-backup", false, "Capture fresh environment backups before pruning")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/retention/run", map[string]any{
		"org_id":            strings.TrimSpace(*orgID),
		"force_auto_backup": *forceBackup,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "retention-run failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}


func runRemoteCanaryPolicy(args []string) {
	fs := flag.NewFlagSet("canary-policy", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	enabled := fs.Bool("enabled", true, "Enable automated progressive canary gates")
	steps := fs.String("steps", "10,50,100", "Comma-separated traffic rollout percentages")
	minSamples := fs.Int("min-samples", 5, "Minimum observed samples per step")
	maxErrRate := fs.Float64("max-error-rate", 0.05, "Maximum HTTP 5xx error rate (0..1)")
	maxP95MS := fs.Float64("max-p95-ms", 500, "Maximum p95 latency budget in ms")
	autoRollback := fs.Bool("auto-rollback", true, "Trigger immediate fenced rollback on SLO breach")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/canary-policies", map[string]any{
		"org_id":             strings.TrimSpace(*orgID),
		"env_id":             strings.TrimSpace(*envID),
		"enabled":            *enabled,
		"steps_csv":          strings.TrimSpace(*steps),
		"min_sample_count":   *minSamples,
		"max_error_rate":     *maxErrRate,
		"max_p95_latency_ms": *maxP95MS,
		"auto_rollback":      *autoRollback,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "canary-policy failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCanaryEvaluate(args []string) {
	fs := flag.NewFlagSet("canary-evaluate", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	samples := fs.Int("samples", 0, "Live edge HTTP samples to probe (0 uses policy default)")
	probePath := fs.String("probe-path", "", "Optional HTTP probe path override")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	path := fmt.Sprintf("/api/v1/environments/%s/canary/evaluate", url.PathEscape(strings.TrimSpace(*envID)))
	if err := cli.doJSON(context.Background(), http.MethodPost, path, map[string]any{
		"org_id":              strings.TrimSpace(*orgID),
		"env_id":              strings.TrimSpace(*envID),
		"sample_probes_count": *samples,
		"probe_path":          strings.TrimSpace(*probePath),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "canary-evaluate failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSecretRotate(args []string) {
	fs := flag.NewFlagSet("secret-rotate", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	key := fs.String("key", "", "Secret key name")
	graceMin := fs.Int("grace-minutes", 60, "Dual-version <KEY>_PREVIOUS overlap window in minutes")
	prefix := fs.String("prefix", "", "Optional generated secret prefix")
	lenBytes := fs.Int("length-bytes", 24, "Generated entropy bytes")
	restart := fs.Bool("restart", true, "Perform zero-downtime RestartEnvironment after rotation")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/secrets/rotate", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"env_id":        strings.TrimSpace(*envID),
		"key":           strings.TrimSpace(*key),
		"grace_minutes": *graceMin,
		"prefix":        strings.TrimSpace(*prefix),
		"length_bytes":  *lenBytes,
		"restart_env":   *restart,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "secret-rotate failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteEdgeCache(args []string) {
	fs := flag.NewFlagSet("edge-cache", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	enabled := fs.Bool("enabled", true, "Enable EdgeMicrocache on customer hosts")
	ttlSec := fs.Int("ttl", 30, "Fresh cache TTL in seconds")
	swrSec := fs.Int("swr", 60, "Stale-while-revalidate window in seconds")
	sieSec := fs.Int("stale-if-error", 300, "Stale-if-error origin shield window in seconds")
	paths := fs.String("paths", "", "Optional comma-separated path prefixes")
	purgeCutover := fs.Bool("purge-on-cutover", true, "Automatically purge cache on release cutover")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/edge-cache", map[string]any{
		"org_id":                     strings.TrimSpace(*orgID),
		"env_id":                     strings.TrimSpace(*envID),
		"enabled":                    *enabled,
		"fresh_ttl_sec":              *ttlSec,
		"stale_while_revalidate_sec": *swrSec,
		"stale_if_error_sec":         *sieSec,
		"path_prefixes":              []string{strings.TrimSpace(*paths)},
		"purge_on_cutover":           *purgeCutover,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "edge-cache failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCachePurge(args []string) {
	fs := flag.NewFlagSet("cache-purge", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	prefix := fs.String("prefix", "", "Optional URL path prefix to purge (empty purges all)")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/edge-cache/purge", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"env_id":      strings.TrimSpace(*envID),
		"path_prefix": strings.TrimSpace(*prefix),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "cache-purge failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteComplianceExport(args []string) {
	fs := flag.NewFlagSet("compliance-export", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	outPath := fs.String("out", "", "Optional output file path for signed JSON compliance pack")
	_ = fs.Parse(args)

	srv, tok := resolveServerAndToken(*serverURL, *token)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
		srv+"/api/v1/compliance/export?org_id="+url.QueryEscape(strings.TrimSpace(*orgID)), nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "compliance-export request error: %v\n", err)
		os.Exit(1)
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "compliance-export failed: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		fmt.Fprintf(os.Stderr, "compliance-export HTTP %d: %s\n", resp.StatusCode, string(raw))
		os.Exit(1)
	}

	var pack control.ComplianceEvidencePack
	if err := json.Unmarshal(raw, &pack); err != nil {
		fmt.Fprintf(os.Stderr, "compliance-export decode failed: %v\n", err)
		os.Exit(1)
	}
	if err := control.VerifySignedComplianceEvidencePack(pack); err != nil {
		fmt.Fprintf(os.Stderr, "compliance-export Ed25519 signature check failed: %v\n", err)
		os.Exit(1)
	}

	formatted, _ := json.MarshalIndent(pack, "", "  ")
	if strings.TrimSpace(*outPath) != "" {
		if err := os.WriteFile(*outPath, formatted, 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "compliance-export write failed: %v\n", err)
			os.Exit(1)
		}
		summary, _ := json.MarshalIndent(map[string]any{
			"ok":                  true,
			"pack_id":             pack.PackID,
			"out":                 *outPath,
			"audit_entry_count":   pack.AuditEntryCount,
			"merkle_root_hex":     pack.AuditCheckpoint.MerkleRootHex,
			"ed25519_verified":    true,
			"pack_payload_sha256": pack.PackPayloadSHA256,
		}, "", "  ")
		fmt.Println(string(summary))
		return
	}
	fmt.Println(string(formatted))
}


func runRemoteFlagSet(args []string) {
	fs := flag.NewFlagSet("flag-set", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	key := fs.String("key", "", "Feature flag key")
	desc := fs.String("desc", "", "Optional flag description")
	enabled := fs.Bool("enabled", true, "Enable flag")
	killSwitch := fs.Bool("kill-switch", false, "Instant zero-redeploy kill-switch")
	rollout := fs.Int("rollout", 100, "Rollout percentage (0..100)")
	attr := fs.String("attr", "", "Optional targeting attribute name")
	vals := fs.String("values", "", "Comma-separated targeting attribute values")
	variant := fs.String("variant", "", "Targeted variant name")
	defVariant := fs.String("default-variant", "control", "Default variant name")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/feature-flags", map[string]any{
		"org_id":              strings.TrimSpace(*orgID),
		"env_id":              strings.TrimSpace(*envID),
		"key":                 strings.TrimSpace(*key),
		"description":         strings.TrimSpace(*desc),
		"enabled":             *enabled,
		"kill_switch":         *killSwitch,
		"rollout_pct":         *rollout,
		"targeting_attribute": strings.TrimSpace(*attr),
		"targeting_values":    []string{strings.TrimSpace(*vals)},
		"serve_variant":       strings.TrimSpace(*variant),
		"default_variant":     strings.TrimSpace(*defVariant),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "flag-set failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFlagEval(args []string) {
	fs := flag.NewFlagSet("flag-eval", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	subject := fs.String("subject", "anonymous", "Evaluation subject key")
	attrsCSV := fs.String("attrs", "", "Comma-separated k=v attributes")
	keysCSV := fs.String("keys", "", "Optional comma-separated flag keys")
	_ = fs.Parse(args)

	attrs := make(map[string]string)
	for _, pair := range strings.Split(*attrsCSV, ",") {
		if eq := strings.IndexByte(pair, '='); eq > 0 {
			attrs[strings.TrimSpace(pair[:eq])] = strings.TrimSpace(pair[eq+1:])
		}
	}
	var keys []string
	if strings.TrimSpace(*keysCSV) != "" {
		for _, k := range strings.Split(*keysCSV, ",") {
			if ck := strings.TrimSpace(k); ck != "" {
				keys = append(keys, ck)
			}
		}
	}

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/feature-flags/evaluate", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"env_id":      strings.TrimSpace(*envID),
		"subject_key": strings.TrimSpace(*subject),
		"attributes":  attrs,
		"keys":        keys,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "flag-eval failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGuardrailPolicy(args []string) {
	fs := flag.NewFlagSet("guardrail-policy", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	enabled := fs.Bool("enabled", true, "Enable environment guardrail policy")
	freeze := fs.Bool("freeze", false, "Activate immediate change freeze")
	freezeReason := fs.String("freeze-reason", "", "Change freeze reason")
	freezeDays := fs.String("freeze-days", "", "Comma-separated weekday names (e.g. Friday,Saturday)")
	allowBG := fs.Bool("allow-break-glass", true, "Allow emergency break-glass override with justification")
	reqApproval := fs.Bool("require-approval", true, "Require two-person (4-eyes) peer approval")
	approvals := fs.Int("approvals", 1, "Required distinct non-initiator peer approvals")
	ttlMin := fs.Int("ttl-minutes", 120, "Approval request TTL in minutes")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/guardrail-policies", map[string]any{
		"org_id":                strings.TrimSpace(*orgID),
		"env_id":                strings.TrimSpace(*envID),
		"enabled":               *enabled,
		"freeze_active":         *freeze,
		"freeze_reason":         strings.TrimSpace(*freezeReason),
		"freeze_days":           []string{strings.TrimSpace(*freezeDays)},
		"allow_break_glass":     *allowBG,
		"require_peer_approval": *reqApproval,
		"required_approvals":    *approvals,
		"approval_ttl_minutes":  *ttlMin,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "guardrail-policy failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteApprovalDecide(args []string) {
	fs := flag.NewFlagSet("approval-decide", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	approvalID := fs.String("approval-id", "", "Approval Request ID")
	decision := fs.String("decision", "approve", "Decision: approve or reject")
	reason := fs.String("reason", "", "Optional review note")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	path := fmt.Sprintf("/api/v1/approvals/%s/decide", url.PathEscape(strings.TrimSpace(*approvalID)))
	if err := cli.doJSON(context.Background(), http.MethodPost, path, map[string]any{
		"org_id":   strings.TrimSpace(*orgID),
		"decision": strings.TrimSpace(*decision),
		"reason":   strings.TrimSpace(*reason),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "approval-decide failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteServerDrain(args []string) {
	fs := flag.NewFlagSet("server-drain", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Server ID")
	reason := fs.String("reason", "planned host maintenance", "Drain reason")
	waitMS := fs.Int("wait-ms", 1500, "Max milliseconds to wait for active HTTP requests to drain")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	path := fmt.Sprintf("/api/v1/servers/%s/drain", url.PathEscape(strings.TrimSpace(*serverID)))
	if err := cli.doJSON(context.Background(), http.MethodPost, path, map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"cordoned":      true,
		"reason":        strings.TrimSpace(*reason),
		"wait_drain_ms": *waitMS,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "server-drain failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteServerUncordon(args []string) {
	fs := flag.NewFlagSet("server-uncordon", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Server ID")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	path := fmt.Sprintf("/api/v1/servers/%s/drain", url.PathEscape(strings.TrimSpace(*serverID)))
	if err := cli.doJSON(context.Background(), http.MethodPost, path, map[string]any{
		"org_id":   strings.TrimSpace(*orgID),
		"cordoned": false,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "server-uncordon failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteAnomalyScan(args []string) {
	fs := flag.NewFlagSet("anomaly-scan", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	zWarn := fs.Float64("z-warn", 3.0, "Warning EWMA/MAD z-score threshold")
	zCrit := fs.Float64("z-crit", 4.5, "Critical EWMA/MAD z-score threshold")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/telemetry/anomalies/scan", map[string]any{
		"org_id": strings.TrimSpace(*orgID),
		"z_warn": *zWarn,
		"z_crit": *zCrit,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "anomaly-scan failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}


func runRemoteShadowMirror(args []string) {
	fs := flag.NewFlagSet("shadow-mirror", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	enabled := fs.Bool("enabled", true, "Enable dark/shadow traffic mirroring")
	shadowRel := fs.String("shadow-release", "", "Optional staged/historical Release ID to launch in dark mode")
	targetURL := fs.String("target-url", "", "Optional explicit dark HTTP upstream URL")
	samplePct := fs.Int("sample-pct", 25, "Mirrored traffic percentage (1..100)")
	safeOnly := fs.Bool("safe-methods-only", true, "Mirror safe HTTP methods (GET/HEAD/OPTIONS) only")
	redact := fs.Bool("redact-credentials", true, "Redact Cookie/Authorization headers on shadow requests")
	warnMS := fs.Float64("warn-ms", 150.0, "Latency delta warning threshold in ms")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/shadow-mirrors", map[string]any{
		"org_id":                strings.TrimSpace(*orgID),
		"env_id":                strings.TrimSpace(*envID),
		"enabled":               *enabled,
		"shadow_release_id":     strings.TrimSpace(*shadowRel),
		"target_url":            strings.TrimSpace(*targetURL),
		"sample_pct":            *samplePct,
		"safe_methods_only":     *safeOnly,
		"redact_credentials":    *redact,
		"latency_delta_warn_ms": *warnMS,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "shadow-mirror failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCronAdd(args []string) {
	fs := flag.NewFlagSet("cron-add", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	name := fs.String("name", "", "Cron job label")
	expr := fs.String("expr", "@hourly", "5-field cron expression or @hourly/@daily/@weekly")
	tz := fs.String("tz", "UTC", "IANA timezone")
	cmdBin := fs.String("cmd", "", "Executable binary")
	cmdArgs := fs.String("args", "", "Optional space-separated arguments")
	timeout := fs.Int("timeout", 30, "Timeout in seconds (1..60)")
	enabled := fs.Bool("enabled", true, "Enable scheduled execution")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/cron-jobs", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"env_id":      strings.TrimSpace(*envID),
		"name":        strings.TrimSpace(*name),
		"expression":  strings.TrimSpace(*expr),
		"time_zone":   strings.TrimSpace(*tz),
		"command":     strings.TrimSpace(*cmdBin),
		"args":        control.ParseTaskArgsLine(*cmdArgs),
		"timeout_sec": *timeout,
		"enabled":     *enabled,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "cron-add failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCronRun(args []string) {
	fs := flag.NewFlagSet("cron-run", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	cronID := fs.String("cron-id", "", "Cron Job ID")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	path := fmt.Sprintf("/api/v1/cron-jobs/%s/run", url.PathEscape(strings.TrimSpace(*cronID)))
	if err := cli.doJSON(context.Background(), http.MethodPost, path, map[string]any{
		"org_id": strings.TrimSpace(*orgID),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "cron-run failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMeshCertIssue(args []string) {
	fs := flag.NewFlagSet("mesh-cert-issue", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	ttlHours := fs.Int("ttl-hours", 24, "Short-lived SPIFFE SVID TTL in hours")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/mesh-identities", map[string]any{
		"org_id":    strings.TrimSpace(*orgID),
		"env_id":    strings.TrimSpace(*envID),
		"ttl_hours": *ttlHours,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "mesh-cert-issue failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFinOpsBudget(args []string) {
	fs := flag.NewFlagSet("finops-budget", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	budgetMinor := fs.Int64("budget-minor", 5000, "Monthly showback budget in minor currency units (cents)")
	alertPct := fs.Int("alert-pct", 80, "Alert threshold percentage (50..100)")
	bonusCompute := fs.Float64("bonus-compute-hours", 0, "Optional metered compute hours adjustment")
	bonusEgress := fs.Float64("bonus-egress-gib", 0, "Optional metered egress GiB adjustment")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/finops/budget", map[string]any{
		"org_id":              strings.TrimSpace(*orgID),
		"currency":            "USD",
		"monthly_budget_minor": *budgetMinor,
		"alert_threshold_pct": *alertPct,
		"bonus_compute_hours": *bonusCompute,
		"bonus_egress_gib":    *bonusEgress,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "finops-budget failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFinOpsReport(args []string) {
	fs := flag.NewFlagSet("finops-report", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	_ = fs.Parse(args)

	srv, tok := resolveServerAndToken(*serverURL, *token)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
		srv+"/api/v1/finops/report?org_id="+url.QueryEscape(strings.TrimSpace(*orgID)), nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "finops-report request error: %v\n", err)
		os.Exit(1)
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "finops-report failed: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		fmt.Fprintf(os.Stderr, "finops-report HTTP %d: %s\n", resp.StatusCode, string(raw))
		os.Exit(1)
	}
	fmt.Println(string(raw))
}

func runRemoteWAFPolicy(args []string) {
	fs := flag.NewFlagSet("waf-policy", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	enabled := fs.Bool("enabled", true, "Enable OWASP-core WAF inspection")
	mode := fs.String("mode", "enforce", "WAF action mode (enforce or monitor)")
	threshold := fs.Int("threshold", 40, "Paranoia anomaly score threshold")
	blockSSRF := fs.Bool("block-ssrf", true, "Block cloud-metadata SSRF payloads")
	exclude := fs.String("exclude", "", "Comma-separated excluded rule categories (SQLI,XSS,SSRF,PATH_TRAVERSAL)")
	allowIPs := fs.String("allow-ips", "", "Comma-separated allowlist IPs/CIDRs")
	bypassPaths := fs.String("bypass-paths", "", "Comma-separated bypass path prefixes")
	_ = fs.Parse(args)

	splitCSV := func(s string) []string {
		var out []string
		for _, p := range strings.Split(s, ",") {
			if t := strings.TrimSpace(p); t != "" {
				out = append(out, t)
			}
		}
		return out
	}

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/waf-policies", map[string]any{
		"org_id":                   strings.TrimSpace(*orgID),
		"env_id":                   strings.TrimSpace(*envID),
		"enabled":                  *enabled,
		"mode":                     strings.TrimSpace(*mode),
		"paranoia_score_threshold": *threshold,
		"block_cloud_metadata_ssrf": *blockSSRF,
		"excluded_categories":      splitCSV(*exclude),
		"allowlist_ips":            splitCSV(*allowIPs),
		"bypass_path_prefixes":     splitCSV(*bypassPaths),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "waf-policy failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteWAFEvents(args []string) {
	fs := flag.NewFlagSet("waf-events", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	_ = fs.Parse(args)

	srv, tok := resolveServerAndToken(*serverURL, *token)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
		srv+"/api/v1/waf-policies?org_id="+url.QueryEscape(strings.TrimSpace(*orgID)), nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "waf-events request error: %v\n", err)
		os.Exit(1)
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "waf-events failed: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		fmt.Fprintf(os.Stderr, "waf-events HTTP %d: %s\n", resp.StatusCode, string(raw))
		os.Exit(1)
	}
	fmt.Println(string(raw))
}

func runRemoteResiliencePolicy(args []string) {
	fs := flag.NewFlagSet("resilience-policy", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	enabled := fs.Bool("enabled", true, "Enable edge bulkhead & circuit breaker")
	maxInFlight := fs.Int("max-in-flight", 64, "Max concurrent in-flight requests")
	maxWaiters := fs.Int("max-waiters", 0, "Max FIFO queued waiters")
	consecFail := fs.Int("consecutive-failures", 5, "Consecutive 5xx responses to trip circuit breaker")
	cooldownMS := fs.Int("cooldown-ms", 10000, "Open cooldown before HalfOpen probe (ms)")
	outlier5xx := fs.Int("outlier-5xx", 3, "Consecutive 5xx before passive outlier ejection")
	retryAfter := fs.Int("retry-after", 5, "Retry-After header seconds on HTTP 503 shed")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/resilience-policies", map[string]any{
		"org_id":                  strings.TrimSpace(*orgID),
		"env_id":                  strings.TrimSpace(*envID),
		"enabled":                 *enabled,
		"max_in_flight":           *maxInFlight,
		"max_waiters":             *maxWaiters,
		"consecutive_failures":    *consecFail,
		"open_cooldown_ms":        *cooldownMS,
		"outlier_consecutive_5xx": *outlier5xx,
		"retry_after_seconds":     *retryAfter,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "resilience-policy failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteDBMigrate(args []string) {
	fs := flag.NewFlagSet("db-migrate", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	version := fs.String("version", "", "Monotonic migration version")
	name := fs.String("name", "", "Migration slug")
	upSQL := fs.String("up-sql", "", "Forward SQL DDL/DML")
	downSQL := fs.String("down-sql", "", "Optional rollback SQL")
	cmd := fs.String("cmd", "", "Optional migration runner binary on host")
	cmdArgs := fs.String("args", "", "Optional runner arguments")
	allowDestructive := fs.Bool("allow-destructive", false, "Override zero-downtime destructive DDL hazard block")
	execNow := fs.Bool("execute-now", false, "Immediately execute migration on a fenced online host")
	_ = fs.Parse(args)

	var argList []string
	if strings.TrimSpace(*cmdArgs) != "" {
		argList = strings.Fields(*cmdArgs)
	}
	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/schema-migrations", map[string]any{
		"org_id":            strings.TrimSpace(*orgID),
		"env_id":            strings.TrimSpace(*envID),
		"version":           strings.TrimSpace(*version),
		"name":              strings.TrimSpace(*name),
		"up_sql":            *upSQL,
		"down_sql":          *downSQL,
		"command":           strings.TrimSpace(*cmd),
		"args":              argList,
		"allow_destructive": *allowDestructive,
		"execute_now":       *execNow,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "db-migrate failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteDBMigrations(args []string) {
	fs := flag.NewFlagSet("db-migrations", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	_ = fs.Parse(args)

	srv, tok := resolveServerAndToken(*serverURL, *token)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
		srv+"/api/v1/schema-migrations?org_id="+url.QueryEscape(strings.TrimSpace(*orgID)), nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "db-migrations request error: %v\n", err)
		os.Exit(1)
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "db-migrations failed: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		fmt.Fprintf(os.Stderr, "db-migrations HTTP %d: %s\n", resp.StatusCode, string(raw))
		os.Exit(1)
	}
	fmt.Println(string(raw))
}

func runRemoteJITRequest(args []string) {
	fs := flag.NewFlagSet("jit-request", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "*", "Environment ID or *")
	role := fs.String("role", "admin", "Elevated role (operator or admin)")
	ticket := fs.String("ticket", "OPS-1", "Incident/change ticket reference")
	reason := fs.String("reason", "", "Justification (>= 12 chars)")
	ttlMin := fs.Int("ttl-min", 30, "Lease duration in minutes (5..240)")
	breakGlass := fs.Bool("break-glass", false, "Emergency self-issued break-glass lease")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/jit-grants", map[string]any{
		"org_id":         strings.TrimSpace(*orgID),
		"environment_id": strings.TrimSpace(*envID),
		"elevated_role":  strings.TrimSpace(*role),
		"ticket_ref":     strings.TrimSpace(*ticket),
		"justification":  strings.TrimSpace(*reason),
		"ttl_minutes":    *ttlMin,
		"break_glass":    *breakGlass,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "jit-request failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteJITApprove(args []string) {
	fs := flag.NewFlagSet("jit-approve", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	grantID := fs.String("grant-id", "", "JIT grant ID")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/jit-grants/"+url.PathEscape(strings.TrimSpace(*grantID))+"/approve", map[string]any{
		"org_id": strings.TrimSpace(*orgID),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "jit-approve failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteJITRevoke(args []string) {
	fs := flag.NewFlagSet("jit-revoke", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	grantID := fs.String("grant-id", "", "JIT grant ID")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/jit-grants/"+url.PathEscape(strings.TrimSpace(*grantID))+"/revoke", map[string]any{
		"org_id": strings.TrimSpace(*orgID),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "jit-revoke failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTracePolicy(args []string) {
	fs := flag.NewFlagSet("trace-policy", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	enabled := fs.Bool("enabled", true, "Enable W3C distributed trace capture")
	samplePct := fs.Int("sample-pct", 25, "Head sampling percentage (1..100)")
	slowMS := fs.Float64("slow-ms", 120, "Slow tail-sampling latency threshold in ms")
	alwaysErrors := fs.Bool("always-errors", true, "Always tail-sample HTTP 5xx responses")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/trace-policies", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"env_id":               strings.TrimSpace(*envID),
		"enabled":              *enabled,
		"sample_rate_pct":      *samplePct,
		"slow_threshold_ms":    *slowMS,
		"always_sample_errors": *alwaysErrors,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "trace-policy failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTraceList(args []string) {
	fs := flag.NewFlagSet("trace-list", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	_ = fs.Parse(args)

	srv, tok := resolveServerAndToken(*serverURL, *token)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
		srv+"/api/v1/trace-policies?org_id="+url.QueryEscape(strings.TrimSpace(*orgID)), nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "trace-list request error: %v\n", err)
		os.Exit(1)
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "trace-list failed: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		fmt.Fprintf(os.Stderr, "trace-list HTTP %d: %s\n", resp.StatusCode, string(raw))
		os.Exit(1)
	}
	fmt.Println(string(raw))
}

func runRemoteWasmPlugin(args []string) {
	fs := flag.NewFlagSet("wasm-plugin", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	enabled := fs.Bool("enabled", true, "Enable Wasm edge plugin")
	name := fs.String("name", "edge-wasm-hook", "Plugin identifier")
	preset := fs.String("preset", "header_stamp", "Preset Wasm bytecode module")
	wasmB64 := fs.String("wasm-base64", "", "Optional raw base64 .wasm binary")
	maxFuel := fs.Uint64("max-fuel", 50000, "Deterministic instruction fuel budget")
	failOpen := fs.Bool("fail-open", false, "Pass request through if Wasm plugin traps")
	gateHdr := fs.String("gate-header", "", "Required HTTP header name for require_gate_header")
	gateVal := fs.String("gate-value", "", "Required HTTP header value")
	respHdr := fs.String("resp-header", "", "Response header key=value stamp")
	redirLoc := fs.String("redirect", "", "Redirect location for canary_redirect")
	_ = fs.Parse(args)

	hdrs := map[string]string{}
	if k, v, ok := strings.Cut(strings.TrimSpace(*respHdr), "="); ok && strings.TrimSpace(k) != "" {
		hdrs[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/wasm-plugins", map[string]any{
		"org_id":            strings.TrimSpace(*orgID),
		"env_id":            strings.TrimSpace(*envID),
		"enabled":           *enabled,
		"plugin_name":       strings.TrimSpace(*name),
		"preset":            strings.TrimSpace(*preset),
		"wasm_base64":       strings.TrimSpace(*wasmB64),
		"max_fuel":          *maxFuel,
		"fail_open":         *failOpen,
		"gate_header_name":  strings.TrimSpace(*gateHdr),
		"gate_header_value": strings.TrimSpace(*gateVal),
		"response_headers":  hdrs,
		"redirect_location": strings.TrimSpace(*redirLoc),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "wasm-plugin failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteDriftScan(args []string) {
	runRemoteDriftCommon("drift-scan", false, args)
}

func runRemoteDriftHeal(args []string) {
	runRemoteDriftCommon("drift-heal", true, args)
}

func runRemoteDriftCommon(cmdName string, selfHeal bool, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/drift-runs", map[string]any{
		"org_id":    strings.TrimSpace(*orgID),
		"self_heal": selfHeal,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePQCAttest(args []string) {
	fs := flag.NewFlagSet("pqc-attest", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	relID := fs.String("release-id", "", "Release ID to dual-sign with Ed25519 + ML-DSA-65")
	rotateKey := fs.Bool("rotate-key", false, "Rotate organization hybrid PQC keypair before signing")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/pqc-attestations", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"release_id": strings.TrimSpace(*relID),
		"rotate_key": *rotateKey,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "pqc-attest failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePQCList(args []string) {
	fs := flag.NewFlagSet("pqc-list", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	_ = fs.Parse(args)

	srv, tok := resolveServerAndToken(*serverURL, *token)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
		srv+"/api/v1/pqc-attestations?org_id="+url.QueryEscape(strings.TrimSpace(*orgID)), nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pqc-list request error: %v\n", err)
		os.Exit(1)
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pqc-list failed: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		fmt.Fprintf(os.Stderr, "pqc-list HTTP %d: %s\n", resp.StatusCode, string(raw))
		os.Exit(1)
	}
	fmt.Println(string(raw))
}

func runRemoteRaftInit(args []string) {
	fs := flag.NewFlagSet("raft-init", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "", "Raft HA quorum cluster name")
	voters := fs.String("voters", "cp-iad-1=us-east,cp-ewr-2=us-northeast,cp-sfo-3=us-west", "Comma-separated voter_id=region specs")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/raft-clusters", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"name":            strings.TrimSpace(*name),
		"voter_specs_csv": strings.TrimSpace(*voters),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "raft-init failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRaftAction(args []string) {
	fs := flag.NewFlagSet("raft-action", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	action := fs.String("action", "elect_leader", "Raft action: elect_leader, isolate_peer, reconnect_peer, propose_fenced_op, compact_snapshot")
	target := fs.String("target", "", "Optional target voter node ID")
	resource := fs.String("resource", "control_plane:cutover", "Fenced operation resource")
	summary := fs.String("summary", "CLI fenced state proposal", "Fenced operation summary")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/raft-clusters/action", map[string]any{
		"org_id":         strings.TrimSpace(*orgID),
		"action":         strings.TrimSpace(*action),
		"target_node_id": strings.TrimSpace(*target),
		"resource":       strings.TrimSpace(*resource),
		"summary":        strings.TrimSpace(*summary),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "raft-action failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRaftStatus(args []string) {
	runRemoteSimpleOrgGet("raft-status", "/api/v1/raft-clusters", args)
}

func runRemoteChaosStart(args []string) {
	fs := flag.NewFlagSet("chaos-start", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	name := fs.String("name", "", "Chaos GameDay label")
	fault := fs.String("fault", "latency", "Fault type: latency, http_status, or packet_loss")
	route := fs.String("route", "", "Optional route substring filter")
	seed := fs.Uint64("seed", 42, "Deterministic SplitMix64 seed")
	prob := fs.Float64("prob", 1.0, "Fault probability (0.0..1.0)")
	latMS := fs.Int64("latency-ms", 85, "Injected latency in milliseconds")
	jitterMS := fs.Int64("jitter-ms", 15, "Injected jitter in milliseconds")
	httpStatus := fs.Int("http-status", 503, "HTTP error status when fault=http_status")
	durSec := fs.Int("duration-sec", 300, "Auto-expiry TTL in seconds")
	maxFaults := fs.Int64("max-faults", 25, "Safety auto-abort fault cap")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/chaos-gamedays", map[string]any{
		"org_id":              strings.TrimSpace(*orgID),
		"env_id":              strings.TrimSpace(*envID),
		"name":                strings.TrimSpace(*name),
		"fault_type":          strings.TrimSpace(*fault),
		"route_pattern":       strings.TrimSpace(*route),
		"seed":                *seed,
		"probability":         *prob,
		"latency_ms":          *latMS,
		"jitter_ms":           *jitterMS,
		"http_status":         *httpStatus,
		"duration_seconds":    *durSec,
		"max_injected_faults": *maxFaults,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "chaos-start failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteChaosAbort(args []string) {
	fs := flag.NewFlagSet("chaos-abort", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	gdID := fs.String("gameday-id", "", "Chaos GameDay ID")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost,
		"/api/v1/chaos-gamedays/"+url.PathEscape(strings.TrimSpace(*gdID))+"/abort",
		map[string]any{"org_id": strings.TrimSpace(*orgID)}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "chaos-abort failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteChaosList(args []string) {
	runRemoteSimpleOrgGet("chaos-list", "/api/v1/chaos-gamedays", args)
}

func runRemoteEgressPolicy(args []string) {
	fs := flag.NewFlagSet("egress-policy", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	enabled := fs.Bool("enabled", true, "Enable Zero-Trust outbound egress firewall")
	mode := fs.String("mode", "enforce", "Mode: enforce or audit_only")
	domains := fs.String("domains", "api.stripe.com,*.github.com", "Comma-separated allowlisted outbound DNS patterns")
	ports := fs.String("ports", "80,443", "Comma-separated allowlisted TCP ports")
	allowCIDRs := fs.String("allow-cidrs", "", "Comma-separated allowlisted CIDRs")
	denyCIDRs := fs.String("deny-cidrs", "", "Comma-separated denied CIDRs")
	blockMeta := fs.Bool("block-metadata", true, "Block RFC1918/loopback/cloud-metadata SSRF targets")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/egress-policies", map[string]any{
		"org_id":                 strings.TrimSpace(*orgID),
		"env_id":                 strings.TrimSpace(*envID),
		"enabled":                *enabled,
		"mode":                   strings.TrimSpace(*mode),
		"allowed_domains":        []string{*domains},
		"allowed_ports_csv":      strings.TrimSpace(*ports),
		"allowed_cidrs":          []string{*allowCIDRs},
		"denied_cidrs":           []string{*denyCIDRs},
		"block_private_metadata": *blockMeta,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "egress-policy failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteEgressVerify(args []string) {
	fs := flag.NewFlagSet("egress-verify", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	target := fs.String("target", "", "Outbound URL to verify (e.g. https://api.stripe.com/v1/charges)")
	resolveDNS := fs.Bool("resolve-dns", false, "Perform live DNS resolution for IP/CIDR inspection")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/egress-policies/verify", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"env_id":      strings.TrimSpace(*envID),
		"target_url":  strings.TrimSpace(*target),
		"resolve_dns": *resolveDNS,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "egress-verify failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteProfileCapture(args []string) {
	fs := flag.NewFlagSet("profile-capture", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled server ID")
	focus := fs.String("focus", "goroutine", "Profile focus: goroutine, heap, or cpu")
	cpuMS := fs.Int("cpu-ms", 80, "Bounded CPU sample window in milliseconds when focus=cpu")
	maxDepth := fs.Int("max-depth", 12, "Max folded flamegraph depth")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/runtime-profiles", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"focus":         strings.TrimSpace(*focus),
		"cpu_sample_ms": *cpuMS,
		"max_depth":     *maxDepth,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "profile-capture failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteProfileList(args []string) {
	runRemoteSimpleOrgGet("profile-list", "/api/v1/runtime-profiles", args)
}

func runRemoteSimpleOrgGet(cmdName, apiPath string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	_ = fs.Parse(args)

	srv, tok := resolveServerAndToken(*serverURL, *token)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
		srv+apiPath+"?org_id="+url.QueryEscape(strings.TrimSpace(*orgID)), nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s request error: %v\n", cmdName, err)
		os.Exit(1)
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		fmt.Fprintf(os.Stderr, "%s HTTP %d: %s\n", cmdName, resp.StatusCode, string(raw))
		os.Exit(1)
	}
	fmt.Println(string(raw))
}

func runRemoteGeoDNSPolicy(args []string) {
	fs := flag.NewFlagSet("geodns-policy", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	enabled := fs.Bool("enabled", true, "Enable Multi-Region Geo-DNS Anycast routing")
	bias := fs.Int("latency-bias", 85, "Latency bias percentage (0..100)")
	autoEvac := fs.Int("auto-evacuate-errors", 3, "Consecutive errors before auto-evacuation")
	ttl := fs.Int("ttl-sec", 30, "Failover DNS TTL in seconds")
	endpoints := fs.String("endpoints", "us-east=iad.anycast.local=100=11,eu-central=fra.anycast.local=100=14,ap-northeast=nrt.anycast.local=100=18", "Regional endpoint specs")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/geodns-policies", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"env_id":               strings.TrimSpace(*envID),
		"enabled":              *enabled,
		"latency_bias_pct":     *bias,
		"auto_evacuate_errors": *autoEvac,
		"failover_ttl_seconds": *ttl,
		"endpoints_csv":        strings.TrimSpace(*endpoints),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "geodns-policy failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGeoDNSSimulate(args []string) {
	fs := flag.NewFlagSet("geodns-simulate", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	clientReg := fs.String("client-region", "eu-central", "Simulated client region")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/geodns-policies/simulate", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"env_id":        strings.TrimSpace(*envID),
		"client_region": strings.TrimSpace(*clientReg),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "geodns-simulate failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGeoDNSEvacuate(args []string) {
	fs := flag.NewFlagSet("geodns-evacuate", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	region := fs.String("region", "", "Region to evacuate or restore")
	evacuated := fs.Bool("evacuated", true, "Set regional evacuation state")
	reason := fs.String("reason", "regional fiber maintenance", "Evacuation reason")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/geodns-policies/evacuate", map[string]any{
		"org_id":    strings.TrimSpace(*orgID),
		"env_id":    strings.TrimSpace(*envID),
		"region":    strings.TrimSpace(*region),
		"evacuated": *evacuated,
		"reason":    strings.TrimSpace(*reason),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "geodns-evacuate failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteEnclaveAttest(args []string) {
	fs := flag.NewFlagSet("enclave-attest", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Target enrolled server ID")
	profile := fs.String("profile", "tpm2-quote", "Enclave profile: tpm2-quote, sev-snp, tdx, software-measured-boot")
	pin := fs.Bool("pin-baseline", false, "Pin live PCR0/PCR4/PCR7 measurements as the new golden baseline")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/enclave-attestations", map[string]any{
		"org_id":           strings.TrimSpace(*orgID),
		"server_id":        strings.TrimSpace(*serverID),
		"enclave_profile":  strings.TrimSpace(*profile),
		"pin_new_baseline": *pin,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "enclave-attest failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteEnclaveList(args []string) {
	runRemoteSimpleOrgGet("enclave-list", "/api/v1/enclave-attestations", args)
}

func runRemoteCDCConfig(args []string) {
	fs := flag.NewFlagSet("cdc-config", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	enabled := fs.Bool("enabled", true, "Enable immutable CDC stream capture")
	fanOut := fs.Bool("webhook-fanout", true, "Enable signed cdc.mutation_emitted webhook fan-out")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/cdc-stream", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"enabled":         *enabled,
		"webhook_fan_out": *fanOut,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "cdc-config failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCDCEmit(args []string) {
	fs := flag.NewFlagSet("cdc-emit", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	entityType := fs.String("entity-type", "deployment_slot", "Entity type")
	entityID := fs.String("entity-id", "", "Entity ID")
	op := fs.String("op", "INSERT", "Operation: INSERT, UPDATE, or DELETE")
	summary := fs.String("summary", "", "Optional mutation summary")
	_ = fs.Parse(args)

	payload := map[string]any{"entity_id": strings.TrimSpace(*entityID)}
	if strings.TrimSpace(*summary) != "" {
		payload["_summary"] = strings.TrimSpace(*summary)
	}
	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/cdc-stream/emit", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"entity_type": strings.TrimSpace(*entityType),
		"entity_id":   strings.TrimSpace(*entityID),
		"operation":   strings.TrimSpace(*op),
		"payload":     payload,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "cdc-emit failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCDCCheckpoint(args []string) {
	fs := flag.NewFlagSet("cdc-checkpoint", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	consumer := fs.String("consumer", "warehouse-sink", "Subscriber consumer ID")
	ackSeq := fs.Uint64("ack-seq", 0, "Acknowledged CDC sequence cursor")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/cdc-stream/checkpoint", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"consumer_id": strings.TrimSpace(*consumer),
		"ack_seq":     *ackSeq,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "cdc-checkpoint failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCDCReplay(args []string) {
	fs := flag.NewFlagSet("cdc-replay", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	entityType := fs.String("entity-type", "", "Optional entity type filter")
	upToSeq := fs.Uint64("up-to-seq", 0, "Target point-in-time sequence (0 = head)")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/cdc-stream/replay", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"entity_type": strings.TrimSpace(*entityType),
		"up_to_seq":   *upToSeq,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "cdc-replay failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCDCStatus(args []string) {
	runRemoteSimpleOrgGet("cdc-status", "/api/v1/cdc-stream", args)
}

func runRemoteAutoscalerPolicy(args []string) {
	fs := flag.NewFlagSet("autoscaler-policy", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	enabled := fs.Bool("enabled", true, "Enable PID horizontal replica autopilot")
	minRep := fs.Int("min", 2, "Minimum replicas")
	maxRep := fs.Int("max", 8, "Maximum replicas")
	targetP95 := fs.Float64("target-p95", 100.0, "Target p95 latency in ms")
	targetInf := fs.Float64("target-inflight", 12.0, "Target in-flight concurrency per replica")
	targetLag := fs.Float64("target-lag", 20.0, "Target queue lag per replica")
	upCD := fs.Int("up-cooldown", 10, "Scale-up cooldown in seconds")
	downCD := fs.Int("down-cooldown", 60, "Scale-down cooldown in seconds")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/autoscalers", map[string]any{
		"org_id":                       strings.TrimSpace(*orgID),
		"env_id":                       strings.TrimSpace(*envID),
		"enabled":                      *enabled,
		"min_replicas":                 *minRep,
		"max_replicas":                 *maxRep,
		"target_p95_latency_ms":        *targetP95,
		"target_in_flight_per_replica": *targetInf,
		"target_queue_lag":             *targetLag,
		"scale_up_cooldown_sec":        *upCD,
		"scale_down_cooldown_sec":      *downCD,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "autoscaler-policy failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteAutoscalerEval(args []string) {
	fs := flag.NewFlagSet("autoscaler-eval", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	p95 := fs.Float64("p95-ms", 120.0, "Observed p95 latency in ms")
	inFlight := fs.Int64("inflight", 10, "Observed active in-flight concurrency")
	lag := fs.Int64("queue-lag", 0, "Observed queue backlog depth")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/autoscalers/evaluate", map[string]any{
		"org_id":             strings.TrimSpace(*orgID),
		"env_id":             strings.TrimSpace(*envID),
		"observed_p95_ms":    *p95,
		"observed_in_flight": *inFlight,
		"observed_queue_lag": *lag,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "autoscaler-eval failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteAutoscalerList(args []string) {
	runRemoteSimpleOrgGet("autoscaler-list", "/api/v1/autoscalers", args)
}

func runRemotePrivacyPolicy(args []string) {
	fs := flag.NewFlagSet("privacy-policy", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	enabled := fs.Bool("enabled", true, "Enable Zero-Knowledge PII & DP pipeline")
	mode := fs.String("mode", "tokenize_hmac", "Redaction mode (tokenize_hmac or mask)")
	keys := fs.String("keys", "", "Comma-separated sensitive key names")
	kCohort := fs.Int("k", 5, "k-anonymity minimum cohort size")
	maxEps := fs.Float64("max-eps", 4.0, "Maximum epsilon DP budget")
	perEps := fs.Float64("per-eps", 0.25, "Per-release epsilon consumption")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/privacy-pipeline", map[string]any{
		"org_id":                 strings.TrimSpace(*orgID),
		"enabled":                *enabled,
		"mode":                   strings.TrimSpace(*mode),
		"sensitive_keys_csv":     strings.TrimSpace(*keys),
		"scrub_emails":           true,
		"scrub_bearer_tokens":    true,
		"scrub_credit_cards":     true,
		"scrub_ssns":             true,
		"scrub_ipv4":             true,
		"k_anonymity_min_cohort": *kCohort,
		"max_epsilon":            *maxEps,
		"per_release_epsilon":    *perEps,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "privacy-policy failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePrivacyScrub(args []string) {
	fs := flag.NewFlagSet("privacy-scrub", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional Server ID")
	payload := fs.String("payload", "", "Raw log or trace payload to scrub")
	rawMetric := fs.Float64("raw-metric", 100.0, "Raw telemetry metric value")
	cohort := fs.Int("cohort", 10, "Cohort cardinality for k-anonymity check")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/privacy-pipeline/scrub", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"payload":      *payload,
		"raw_metric":   *rawMetric,
		"cohort_count": *cohort,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "privacy-scrub failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePrivacyStatus(args []string) {
	runRemoteSimpleOrgGet("privacy-status", "/api/v1/privacy-pipeline", args)
}

func runRemotePolicyBundle(args []string) {
	fs := flag.NewFlagSet("policy-bundle", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	bundleID := fs.String("bundle-id", "", "Bundle identifier")
	version := fs.String("version", "v1.0.0", "Bundle version")
	enabled := fs.Bool("enabled", true, "Enable Admission Gatekeeper")
	enforce := fs.Bool("enforce-on-deploy", true, "Enforce on deployment admission")
	source := fs.String("source", "", "Datalog / Rego policy source (empty uses hardened default)")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/admission-policy", map[string]any{
		"org_id":            strings.TrimSpace(*orgID),
		"bundle_id":         strings.TrimSpace(*bundleID),
		"version":           strings.TrimSpace(*version),
		"enabled":           *enabled,
		"enforce_on_deploy": *enforce,
		"source":            *source,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "policy-bundle failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePolicyEval(args []string) {
	fs := flag.NewFlagSet("policy-eval", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Optional Environment ID")
	subject := fs.String("subject", "", "Actor subject")
	role := fs.String("role", "developer", "Actor role")
	action := fs.String("action", "deploy", "Action")
	resource := fs.String("resource", "env:production/api", "Target resource")
	envKind := fs.String("env-kind", "production", "Environment kind")
	pqc := fs.Bool("pqc", false, "Has hybrid PQC signature")
	enclave := fs.Bool("enclave", false, "Has verified TPM/Enclave PCR quote")
	egress := fs.Bool("egress", false, "Has active Zero-Trust egress guard")
	publicCIDR := fs.Bool("public-cidr", false, "Exposes public 0.0.0.0/0 route")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/admission-policy/evaluate", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"env_id":               strings.TrimSpace(*envID),
		"subject":              strings.TrimSpace(*subject),
		"actor_role":           strings.TrimSpace(*role),
		"action":               strings.TrimSpace(*action),
		"resource":             strings.TrimSpace(*resource),
		"environment_kind":     strings.TrimSpace(*envKind),
		"has_pqc_signature":    *pqc,
		"enclave_pcr_verified": *enclave,
		"egress_restricted":    *egress,
		"public_cidr_exposed":  *publicCIDR,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "policy-eval failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePolicyStatus(args []string) {
	runRemoteSimpleOrgGet("policy-status", "/api/v1/admission-policy", args)
}

func runRemoteCRDTMutate(args []string) {
	fs := flag.NewFlagSet("crdt-mutate", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	replica := fs.String("replica", "control-plane-hub", "Target edge replica ID")
	region := fs.String("region", "", "Optional replica region")
	kind := fs.String("kind", "set_register", "Mutation kind (set_register, add_set, remove_set, inc_counter, toggle_partition)")
	key := fs.String("key", "", "Register/ORSet/Counter key")
	value := fs.String("value", "", "Register value or ORSet element")
	delta := fs.Int64("delta", 1, "Counter delta")
	part := fs.Bool("partitioned", false, "Partition isolation state when kind=toggle_partition")
	_ = fs.Parse(args)

	payload := map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"env_id":     strings.TrimSpace(*envID),
		"replica_id": strings.TrimSpace(*replica),
		"region":     strings.TrimSpace(*region),
		"kind":       strings.TrimSpace(*kind),
		"key":        strings.TrimSpace(*key),
		"value":      *value,
		"delta":      *delta,
	}
	if *kind == "toggle_partition" {
		payload["partitioned"] = *part
	}
	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/crdt-meshes/mutate", payload, &out); err != nil {
		fmt.Fprintf(os.Stderr, "crdt-mutate failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCRDTSync(args []string) {
	fs := flag.NewFlagSet("crdt-sync", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Environment ID")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/crdt-meshes/sync", map[string]any{
		"org_id": strings.TrimSpace(*orgID),
		"env_id": strings.TrimSpace(*envID),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "crdt-sync failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCRDTList(args []string) {
	runRemoteSimpleOrgGet("crdt-list", "/api/v1/crdt-meshes", args)
}

func runRemoteSandboxProfile(args []string) {
	fs := flag.NewFlagSet("sandbox-profile", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Target Server ID")
	enabled := fs.Bool("enabled", true, "Enable behavioral sandbox profile")
	mode := fs.String("mode", "enforce", "Enforcement mode (enforce or audit_only)")
	execPaths := fs.String("exec-paths", "", "Comma-separated allowed exec paths")
	writePrefixes := fs.String("write-prefixes", "", "Comma-separated allowed write directory prefixes")
	ports := fs.String("ports", "", "Comma-separated allowed TCP ports")
	deniedSyscalls := fs.String("denied-syscalls", "", "Comma-separated denied syscalls")
	autoQ := fs.Bool("auto-quarantine", true, "Automatically quarantine workload on critical syscall/exec violation")
	releaseQ := fs.Bool("release-quarantine", false, "Clear active quarantine lock")
	workload := fs.String("workload", "", "Optional workload ID when releasing quarantine")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/sandbox-profiles", map[string]any{
		"org_id":                      strings.TrimSpace(*orgID),
		"server_id":                   strings.TrimSpace(*serverID),
		"enabled":                     *enabled,
		"mode":                        strings.TrimSpace(*mode),
		"allowed_exec_paths_csv":      strings.TrimSpace(*execPaths),
		"allowed_write_prefixes_csv":  strings.TrimSpace(*writePrefixes),
		"allowed_net_ports_csv":       strings.TrimSpace(*ports),
		"denied_syscalls_csv":         strings.TrimSpace(*deniedSyscalls),
		"auto_quarantine_on_critical": *autoQ,
		"release_quarantine":          *releaseQ,
		"workload_id":                 strings.TrimSpace(*workload),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "sandbox-profile failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSandboxAudit(args []string) {
	fs := flag.NewFlagSet("sandbox-audit", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Target Server ID")
	workload := fs.String("workload", "app-worker", "Workload identifier")
	category := fs.String("category", "syscall", "Event category (syscall, exec, file_write, net_connect)")
	syscall := fs.String("syscall", "", "Syscall name when category=syscall")
	targetPath := fs.String("path", "", "Filesystem or binary path when category=exec|file_write")
	port := fs.Int("port", 443, "Destination port when category=net_connect")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/sandbox-profiles/audit", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"server_id":   strings.TrimSpace(*serverID),
		"workload_id": strings.TrimSpace(*workload),
		"category":    strings.TrimSpace(*category),
		"syscall":     strings.TrimSpace(*syscall),
		"target_path": strings.TrimSpace(*targetPath),
		"target_port": *port,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "sandbox-audit failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSandboxList(args []string) {
	runRemoteSimpleOrgGet("sandbox-list", "/api/v1/sandbox-profiles", args)
}

// ============================================================================
// Wave 14 Remote CLI Subcommands (ZKP Solvency, BFT Ceremony, Temporal Saga, Columnar OLAP)
// ============================================================================

func runRemoteZKPAudit(args []string) {
	fs := flag.NewFlagSet("zkp-audit", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	minBuf := fs.Int64("min-buffer", 25000, "Minimum treasury solvency buffer in minor units")
	rangeBits := fs.Int("range-bits", 22, "Bit-range width for non-negative Pedersen commitments")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/zkp-audits", map[string]any{
		"org_id":           strings.TrimSpace(*orgID),
		"min_buffer_minor": *minBuf,
		"range_bits":       *rangeBits,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "zkp-audit failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteZKPVerify(args []string) {
	fs := flag.NewFlagSet("zkp-verify", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	auditID := fs.String("audit-id", "", "ZKP Solvency Audit ID")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/zkp-audits/verify", map[string]any{
		"org_id":   strings.TrimSpace(*orgID),
		"audit_id": strings.TrimSpace(*auditID),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "zkp-verify failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteZKPList(args []string) {
	runRemoteSimpleOrgGet("zkp-list", "/api/v1/zkp-audits", args)
}

func runRemoteCeremonyStart(args []string) {
	fs := flag.NewFlagSet("ceremony-start", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "Vault Master Root Key Ceremony", "Ceremony name")
	threshold := fs.Int("threshold", 3, "Quorum threshold t")
	total := fs.Int("total", 4, "Total custodians n")
	challengeTag := fs.String("challenge-tag", "", "Optional challenge tag")
	custodians := fs.String("custodians", "", "Optional comma-separated custodian IDs")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/threshold-ceremonies/start", map[string]any{
		"org_id":           strings.TrimSpace(*orgID),
		"name":             strings.TrimSpace(*name),
		"threshold":        *threshold,
		"total_custodians": *total,
		"challenge_tag":     strings.TrimSpace(*challengeTag),
		"custodians_csv":   strings.TrimSpace(*custodians),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "ceremony-start failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCeremonyContribute(args []string) {
	fs := flag.NewFlagSet("ceremony-contribute", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	ceremonyID := fs.String("ceremony-id", "", "Threshold ceremony ID")
	custodian := fs.String("custodian", "quorum_auto", "Custodian ID or quorum_auto")
	equivocator := fs.String("simulate-equivocator", "", "Optional equivocating BFT validator ID to slash")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/threshold-ceremonies/contribute", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"ceremony_id":          strings.TrimSpace(*ceremonyID),
		"custodian_id":         strings.TrimSpace(*custodian),
		"simulate_equivocator": strings.TrimSpace(*equivocator),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "ceremony-contribute failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCeremonyList(args []string) {
	runRemoteSimpleOrgGet("ceremony-list", "/api/v1/threshold-ceremonies", args)
}

func runRemoteSagaExecute(args []string) {
	fs := flag.NewFlagSet("saga-execute", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Target Environment ID")
	name := fs.String("name", "Zero-Downtime Release & Edge Cutover Saga", "Saga workflow name")
	failStep := fs.String("fail-step", "", "Optional step ID to trigger reverse compensation")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/workflow-sagas/execute", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"env_id":       strings.TrimSpace(*envID),
		"saga_name":    strings.TrimSpace(*name),
		"fail_step_id": strings.TrimSpace(*failStep),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "saga-execute failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSagaReplay(args []string) {
	fs := flag.NewFlagSet("saga-replay", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	sagaID := fs.String("saga-id", "", "Workflow Saga ID to deterministically replay")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/workflow-sagas/replay", map[string]any{
		"org_id":  strings.TrimSpace(*orgID),
		"saga_id": strings.TrimSpace(*sagaID),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "saga-replay failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSagaList(args []string) {
	runRemoteSimpleOrgGet("saga-list", "/api/v1/workflow-sagas", args)
}

func runRemoteOLAPIngest(args []string) {
	fs := flag.NewFlagSet("olap-ingest", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target Server ID")
	count := fs.Int("count", 480, "Number of synthetic telemetry spans to ingest")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/olap-lakehouse/ingest", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"server_id":       strings.TrimSpace(*serverID),
		"synthetic_count": *count,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "olap-ingest failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteOLAPQuery(args []string) {
	fs := flag.NewFlagSet("olap-query", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	groupBy := fs.String("group-by", "service", "Group-by dimension (service, region, route, status_code)")
	service := fs.String("service", "", "Optional service equality filter")
	region := fs.String("region", "", "Optional region equality filter")
	minLat := fs.Float64("min-latency-ms", 0, "Minimum latency threshold for zone-map pruning")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/olap-lakehouse/query", map[string]any{
		"org_id":             strings.TrimSpace(*orgID),
		"group_by_dimension": strings.TrimSpace(*groupBy),
		"filter_service":     strings.TrimSpace(*service),
		"filter_region":      strings.TrimSpace(*region),
		"min_latency_ms":     *minLat,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "olap-query failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteOLAPStatus(args []string) {
	runRemoteSimpleOrgGet("olap-status", "/api/v1/olap-lakehouse", args)
}

// ============================================================================
// Wave 15 Remote CLI Subcommands (FHE Blind Metering, WIT Wasm Components, Causal RCA, FIDO2 Sudo Quorum)
// ============================================================================

func runRemoteFHEMeter(args []string) {
	fs := flag.NewFlagSet("fhe-meter", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target Server ID")
	epochID := fs.String("epoch", "", "Metering epoch ID")
	compMin := fs.Int64("compute-min", 180, "Compute minutes counter")
	egGB := fs.Int64("egress-gb", 14, "Outbound egress GB counter")
	reqs10k := fs.Int64("reqs-10k", 65, "Requests in 10k-unit blocks")
	baseFee := fs.Int64("base-fee", 0, "Optional base platform fee in minor units")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/fhe-metering/ingest", map[string]any{
		"org_id":                  strings.TrimSpace(*orgID),
		"server_id":               strings.TrimSpace(*serverID),
		"epoch_id":                strings.TrimSpace(*epochID),
		"compute_minutes":         *compMin,
		"egress_gb":               *egGB,
		"ten_thousand_reqs":       *reqs10k,
		"base_platform_fee_minor": *baseFee,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "fhe-meter failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFHEUnseal(args []string) {
	fs := flag.NewFlagSet("fhe-unseal", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/fhe-metering/unseal", map[string]any{
		"org_id": strings.TrimSpace(*orgID),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "fhe-unseal failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFHEStatus(args []string) {
	runRemoteSimpleOrgGet("fhe-status", "/api/v1/fhe-metering", args)
}

func runRemoteWasmComponentDeploy(args []string) {
	fs := flag.NewFlagSet("wasm-component-deploy", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Target Environment ID")
	name := fs.String("name", "WIT Capability Edge Filter", "Component sandbox name")
	preset := fs.String("preset", "wit_header_guard", "Component preset (wit_header_guard, wit_kv_rate_gate, wit_unauthorized_net, infinite_loop)")
	caps := fs.String("caps", "", "Comma-separated WIT capability allowlist")
	guestRoot := fs.String("guest-root", "/sandbox/tenant", "WASI preopen FD 3 virtual guest root")
	maxFuel := fs.Uint64("max-fuel", 25000, "Instruction fuel budget")
	detRestore := fs.Bool("deterministic-restore", true, "Restore golden SHA-256 memory snapshot after every invocation")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/wasm-components/deploy", map[string]any{
		"org_id":                strings.TrimSpace(*orgID),
		"env_id":                strings.TrimSpace(*envID),
		"name":                  strings.TrimSpace(*name),
		"preset":                strings.TrimSpace(*preset),
		"capabilities_csv":      strings.TrimSpace(*caps),
		"guest_root":            strings.TrimSpace(*guestRoot),
		"max_fuel":              *maxFuel,
		"deterministic_restore": *detRestore,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "wasm-component-deploy failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteWasmComponentInvoke(args []string) {
	fs := flag.NewFlagSet("wasm-component-invoke", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Target Environment ID")
	reqPath := fs.String("path", "/api/v1/orders", "Simulated HTTP request path")
	hdrTok := fs.String("header-token", "allow-verified", "Simulated gate header token")
	probeFS := fs.String("probe-fs", "", "Optional WASI FD 3 relative path probe")
	probeWrite := fs.Bool("probe-write", false, "Whether WASI path probe requests write permission")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/wasm-components/invoke", map[string]any{
		"org_id":         strings.TrimSpace(*orgID),
		"env_id":         strings.TrimSpace(*envID),
		"request_path":   strings.TrimSpace(*reqPath),
		"header_token":   strings.TrimSpace(*hdrTok),
		"probe_fs_path":  strings.TrimSpace(*probeFS),
		"probe_fs_write": *probeWrite,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "wasm-component-invoke failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteWasmComponentList(args []string) {
	runRemoteSimpleOrgGet("wasm-component-list", "/api/v1/wasm-components", args)
}

func runRemoteCausalCorrelate(args []string) {
	fs := flag.NewFlagSet("causal-correlate", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	svcName := fs.String("service", "", "Optional service name")
	scenario := fs.String("scenario", "db_migration_lock", "Scenario preset (db_migration_lock, bad_canary_release, waf_false_positive)")
	slo := fs.Float64("slo", 99.9, "Target availability SLO percentage")
	fastErrs := fs.Int64("fast-errors", 230, "Fast-window 5xx error count out of 10k requests")
	p95 := fs.Float64("p95-ms", 345, "Observed p95 latency in milliseconds")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/causal-incidents/correlate", map[string]any{
		"org_id":              strings.TrimSpace(*orgID),
		"service_name":        strings.TrimSpace(*svcName),
		"scenario_preset":     strings.TrimSpace(*scenario),
		"target_availability": *slo,
		"fast_error_requests": *fastErrs,
		"observed_p95_ms":     *p95,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "causal-correlate failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCausalList(args []string) {
	runRemoteSimpleOrgGet("causal-list", "/api/v1/causal-incidents", args)
}

func runRemoteSudoKeyEnroll(args []string) {
	fs := flag.NewFlagSet("sudo-key-enroll", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	label := fs.String("label", "YubiKey 5 FIPS Hardware Token", "Security key label")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/sudo-keys/enroll", map[string]any{
		"org_id": strings.TrimSpace(*orgID),
		"label":  strings.TrimSpace(*label),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "sudo-key-enroll failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSudoQuorumRequest(args []string) {
	fs := flag.NewFlagSet("sudo-quorum-request", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	action := fs.String("action", "vault.master.rotate", "Protected production action")
	target := fs.String("target", "env:production", "Target resource")
	reason := fs.String("reason", "Scheduled cryptographic key rollover", "Justification")
	required := fs.Int("required", 2, "Required distinct FIDO2 hardware approvals")
	hwSign := fs.Bool("hardware-sign", true, "Immediately sign slot #1 with enrolled FIDO2 hardware key")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/dual-control-quorums/request", map[string]any{
		"org_id":                strings.TrimSpace(*orgID),
		"action":                strings.TrimSpace(*action),
		"target_resource":       strings.TrimSpace(*target),
		"reason":                strings.TrimSpace(*reason),
		"required_approvals":    *required,
		"perform_hardware_sign": *hwSign,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "sudo-quorum-request failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSudoQuorumApprove(args []string) {
	fs := flag.NewFlagSet("sudo-quorum-approve", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	reqID := fs.String("request-id", "", "Dual-control quorum RequestID")
	hwSign := fs.Bool("hardware-sign", true, "Sign approval slot with enrolled FIDO2 hardware key")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/dual-control-quorums/approve", map[string]any{
		"org_id":                strings.TrimSpace(*orgID),
		"request_id":            strings.TrimSpace(*reqID),
		"perform_hardware_sign": *hwSign,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "sudo-quorum-approve failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSudoQuorumList(args []string) {
	runRemoteSimpleOrgGet("sudo-quorum-list", "/api/v1/dual-control-quorums", args)
}

func runRemoteErasureEncode(args []string) {
	fs := flag.NewFlagSet("erasure-encode", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Optional Environment ID")
	label := fs.String("label", "geo-wal-vault-4k2m", "Archive label")
	k := fs.Int("k", 4, "Reed-Solomon data shards")
	m := fs.Int("m", 2, "Reed-Solomon parity shards")
	payload := fs.String("payload", "", "Optional snapshot payload text")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/erasure-vaults/encode", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"env_id":        strings.TrimSpace(*envID),
		"archive_label": strings.TrimSpace(*label),
		"data_shards":   *k,
		"parity_shards": *m,
		"snapshot_text": *payload,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "erasure-encode failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteErasureFault(args []string) {
	fs := flag.NewFlagSet("erasure-fault", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	vaultID := fs.String("vault-id", "", "Erasure Vault ID")
	shardsCSV := fs.String("shards", "0,4", "Comma-separated shard indices to fault")
	mode := fs.String("mode", "bitrot", "Fault mode: bitrot or outage")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/erasure-vaults/fault", map[string]any{
		"org_id":            strings.TrimSpace(*orgID),
		"vault_id":          strings.TrimSpace(*vaultID),
		"shard_indices_csv": strings.TrimSpace(*shardsCSV),
		"fault_mode":        strings.TrimSpace(*mode),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "erasure-fault failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteErasureHeal(args []string) {
	fs := flag.NewFlagSet("erasure-heal", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	vaultID := fs.String("vault-id", "", "Erasure Vault ID")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/erasure-vaults/heal", map[string]any{
		"org_id":   strings.TrimSpace(*orgID),
		"vault_id": strings.TrimSpace(*vaultID),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "erasure-heal failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteErasureList(args []string) {
	runRemoteSimpleOrgGet("erasure-list", "/api/v1/erasure-vaults", args)
}

func runRemoteLTLCheck(args []string) {
	fs := flag.NewFlagSet("ltl-check", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Optional Environment ID")
	relName := fs.String("release", "release-v20-canary", "Release cutover identifier")
	preset := fs.String("preset", "safe_fenced_canary", "Cutover preset (safe_fenced_canary, unauthenticated_public_route, unfenced_dual_leader, unbounded_retry_starvation)")
	authGate := fs.Bool("auth-gate", true, "Require authenticated public ingress gate")
	fencing := fs.Bool("epoch-fencing", true, "Require monotonic epoch leader fencing")
	boundedRetry := fs.Bool("bounded-retry", true, "Enforce bounded canary retries before rollback")
	maxRetries := fs.Int("max-retries", 2, "Maximum canary probe retries")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/buchi-safety-checks/run", map[string]any{
		"org_id":                 strings.TrimSpace(*orgID),
		"env_id":                 strings.TrimSpace(*envID),
		"release_name":           strings.TrimSpace(*relName),
		"preset":                 strings.TrimSpace(*preset),
		"require_auth_gate":      *authGate,
		"require_epoch_fencing":  *fencing,
		"bounded_retry_rollback": *boundedRetry,
		"max_canary_retries":     *maxRetries,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "ltl-check failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteLTLList(args []string) {
	runRemoteSimpleOrgGet("ltl-list", "/api/v1/buchi-safety-checks", args)
}

func runRemotePIRScreen(args []string) {
	fs := flag.NewFlagSet("pir-screen", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	secretID := fs.String("secret-id", "", "Optional Vault Secret ID")
	label := fs.String("label", "cli-secret-audit", "Audit receipt label")
	kind := fs.String("kind", "vault_secret", "Subject kind (vault_secret or operator_credential)")
	mode := fs.String("mode", "xor_2server_it_pir", "PIR mode (xor_2server_it_pir or paillier_1server_he_pir)")
	candidate := fs.String("candidate", "", "Candidate credential/secret to screen obliviously")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/pir-screenings/screen", map[string]any{
		"org_id":           strings.TrimSpace(*orgID),
		"secret_id":        strings.TrimSpace(*secretID),
		"screened_label":   strings.TrimSpace(*label),
		"subject_kind":     strings.TrimSpace(*kind),
		"protocol_mode":    strings.TrimSpace(*mode),
		"candidate_secret": *candidate,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "pir-screen failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePIRAddBreach(args []string) {
	fs := flag.NewFlagSet("pir-add-breach", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	digestHex := fs.String("digest-hex", "", "64-hex-char SHA-256 compromised digest")
	sample := fs.String("sample", "", "Sample compromised credential to hash into corpus")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/pir-screenings/corpus", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"digest_hex":   strings.TrimSpace(*digestHex),
		"plain_sample": *sample,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "pir-add-breach failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePIRList(args []string) {
	runRemoteSimpleOrgGet("pir-list", "/api/v1/pir-screenings", args)
}

func runRemoteSpotAuctionRun(args []string) {
	fs := flag.NewFlagSet("spot-auction-run", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	label := fs.String("label", "spot-vcg-epoch", "Spot auction round label")
	tenant := fs.String("tenant", "", "Optional custom bidder tenant ID")
	workload := fs.String("workload", "", "Optional custom workload name")
	slots := fs.Int("slots", 2, "Required host slots for custom workload")
	minCPU := fs.Int("min-cpu", 8, "Minimum vCPU per slot")
	minMem := fs.Int("min-mem", 32, "Minimum RAM GB per slot")
	antiAff := fs.Bool("anti-affinity", true, "Require distinct fault-domain zones across slots")
	valUSD := fs.Float64("valuation", 0, "Reported hourly valuation in USD for custom workload")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/spot-auctions/run", map[string]any{
		"org_id":                  strings.TrimSpace(*orgID),
		"round_label":             strings.TrimSpace(*label),
		"custom_tenant_id":        strings.TrimSpace(*tenant),
		"custom_workload_name":    strings.TrimSpace(*workload),
		"custom_required_slots":   *slots,
		"custom_min_cpu":          *minCPU,
		"custom_min_memory_gb":    *minMem,
		"custom_anti_affinity":    *antiAff,
		"custom_valuation_hourly": *valUSD,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "spot-auction-run failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSpotAuctionVerify(args []string) {
	// Executes a full VCG + DSIC unilateral deviation verification sweep and asserts IncentiveCompatible && IndividuallyRational.
	fs := flag.NewFlagSet("spot-auction-verify", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	label := fs.String("label", "spot-vcg-dsic-audit", "Verification round label")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/spot-auctions/run", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"round_label": strings.TrimSpace(*label),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "spot-auction-verify failed: %v\n", err)
		os.Exit(1)
	}
	ic, _ := out["incentive_compatible"].(bool)
	ir, _ := out["individually_rational"].(bool)
	if !ic || !ir {
		fmt.Fprintf(os.Stderr, "spot-auction-verify failed DSIC/IR properties: ic=%v ir=%v\n", ic, ir)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSpotAuctionList(args []string) {
	runRemoteSimpleOrgGet("spot-auction-list", "/api/v1/spot-auctions", args)
}

func runRemoteTLogAppend(args []string) {
	fs := flag.NewFlagSet("tlog-append", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	domainTag := fs.String("domain", "release.attestation", "Domain tag for Merkle leaf")
	subjectID := fs.String("subject", "", "Subject identifier")
	payload := fs.String("payload", "", "Payload text")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/transparency-gossip/append", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"domain_tag": strings.TrimSpace(*domainTag),
		"subject_id": strings.TrimSpace(*subjectID),
		"payload":    strings.TrimSpace(*payload),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "tlog-append failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTLogProve(args []string) {
	fs := flag.NewFlagSet("tlog-prove", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	firstSz := fs.Int("first-size", 0, "Prefix tree size (0 = auto n-1)")
	secondSz := fs.Int("second-size", 0, "Current tree size (0 = latest)")
	_ = fs.Parse(args)

	srv, tok := resolveServerAndToken(*serverURL, *token)
	q := url.Values{}
	q.Set("org_id", strings.TrimSpace(*orgID))
	if *firstSz > 0 {
		q.Set("first_size", strconv.Itoa(*firstSz))
	}
	if *secondSz > 0 {
		q.Set("second_size", strconv.Itoa(*secondSz))
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv+"/api/v1/transparency-gossip/prove?"+q.Encode(), nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tlog-prove request error: %v\n", err)
		os.Exit(1)
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tlog-prove failed: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		fmt.Fprintf(os.Stderr, "tlog-prove HTTP %d: %s\n", resp.StatusCode, string(raw))
		os.Exit(1)
	}
	fmt.Println(string(raw))
}

func runRemoteTLogGossipAudit(args []string) {
	fs := flag.NewFlagSet("tlog-gossip-audit", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	quorum := fs.Int("quorum", 2, "Minimum required verified witnesses")
	injectSplit := fs.Bool("inject-split-view", false, "Simulate Byzantine split-view equivocation checkpoint")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/transparency-gossip/audit", map[string]any{
		"org_id":             strings.TrimSpace(*orgID),
		"min_witness_quorum": *quorum,
		"inject_split_view":  *injectSplit,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "tlog-gossip-audit failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTLogList(args []string) {
	runRemoteSimpleOrgGet("tlog-list", "/api/v1/transparency-gossip", args)
}

func runRemotePSIAnalyze(args []string) {
	fs := flag.NewFlagSet("psi-analyze", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	tLabel := fs.String("tenant-label", "", "Tenant cohort label")
	pLabel := fs.String("partner-label", "", "Partner cohort label")
	preset := fs.String("preset", "marketplace_attribution_join", "Cohort preset")
	minK := fs.Int("min-k", 3, "Minimum k-anonymity intersection threshold")
	tCSV := fs.String("tenant-csv", "", "Optional id:minor:converted CSV")
	pCSV := fs.String("partner-csv", "", "Optional id:minor:converted CSV")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/psi-cohorts/analyze", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"tenant_cohort_label":  strings.TrimSpace(*tLabel),
		"partner_cohort_label": strings.TrimSpace(*pLabel),
		"preset":               strings.TrimSpace(*preset),
		"min_k_anonymity":      *minK,
		"tenant_cohort_csv":    strings.TrimSpace(*tCSV),
		"partner_cohort_csv":   strings.TrimSpace(*pCSV),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "psi-analyze failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePSIList(args []string) {
	runRemoteSimpleOrgGet("psi-list", "/api/v1/psi-cohorts", args)
}

func runRemoteTwinSimulate(args []string) {
	fs := flag.NewFlagSet("twin-simulate", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Optional environment ID")
	label := fs.String("label", "canary-cutover-twin", "Scenario label")
	rps := fs.Float64("rps", 220, "Target arrival RPS")
	latMS := fs.Float64("latency-ms", 18, "Base service latency ms")
	replicas := fs.Int("replicas", 4, "Worker replicas")
	conc := fs.Int("concurrency", 4, "Per-replica worker concurrency")
	qDepth := fs.Int("queue-depth", 64, "Bounded queue capacity")
	timeoutMS := fs.Float64("timeout-ms", 180, "Client timeout ms")
	retries := fs.Int("retries", 2, "Max client retries")
	partition := fs.Bool("partition", false, "Inject transient network partition")
	partDur := fs.Float64("partition-ms", 2500, "Partition duration ms")
	partDrop := fs.Float64("partition-drop-pct", 65, "Partition packet drop %")
	seed := fs.Uint64("seed", 424242, "Deterministic SplitMix64 seed")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/digital-twins/simulate", map[string]any{
		"org_id":                   strings.TrimSpace(*orgID),
		"env_id":                   strings.TrimSpace(*envID),
		"scenario_label":           strings.TrimSpace(*label),
		"target_rps":               *rps,
		"base_service_latency_ms":  *latMS,
		"worker_replicas":          *replicas,
		"per_replica_concurrency":  *conc,
		"max_queue_depth":          *qDepth,
		"client_timeout_ms":        *timeoutMS,
		"max_retries":              *retries,
		"inject_network_partition": *partition,
		"partition_duration_ms":    *partDur,
		"partition_drop_pct":       *partDrop,
		"seed":                     *seed,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "twin-simulate failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTwinCompare(args []string) {
	fs := flag.NewFlagSet("twin-compare", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	rps := fs.Float64("rps", 220, "Target arrival RPS")
	seed := fs.Uint64("seed", 424242, "Deterministic SplitMix64 seed")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/digital-twins/compare", map[string]any{
		"org_id": strings.TrimSpace(*orgID),
		"baseline": map[string]any{
			"scenario_label":          "steady-baseline",
			"target_rps":              *rps,
			"worker_replicas":         4,
			"per_replica_concurrency": 4,
			"seed":                    *seed,
		},
		"candidate": map[string]any{
			"scenario_label":           "partition-fault-canary",
			"target_rps":               *rps,
			"worker_replicas":          2,
			"per_replica_concurrency":  2,
			"max_queue_depth":          16,
			"client_timeout_ms":        95,
			"max_retries":              4,
			"inject_network_partition": true,
			"partition_duration_ms":    3000,
			"partition_drop_pct":       75,
			"seed":                     *seed,
		},
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "twin-compare failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTwinList(args []string) {
	runRemoteSimpleOrgGet("twin-list", "/api/v1/digital-twins", args)
}

func runRemoteReproVerify(args []string) {
	fs := flag.NewFlagSet("repro-verify", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target server ID")
	envID := fs.String("env-id", "", "Optional environment ID")
	label := fs.String("label", "release-repro-gate", "Artifact verification label")
	srcPath := fs.String("source-path", "", "Optional explicit source path")
	reqStripped := fs.Bool("require-stripped", false, "Require stripped symbol tables on ELF/Mach-O binaries")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/repro-receipts/verify", map[string]any{
		"org_id":                   strings.TrimSpace(*orgID),
		"server_id":                strings.TrimSpace(*srvID),
		"env_id":                   strings.TrimSpace(*envID),
		"artifact_label":           strings.TrimSpace(*label),
		"source_path":              strings.TrimSpace(*srcPath),
		"require_stripped_symbols": *reqStripped,
		"inject_timestamp_drift":   false,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "repro-verify failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteReproDriftTest(args []string) {
	fs := flag.NewFlagSet("repro-drift-test", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target server ID")
	label := fs.String("label", "repro-drift-drill", "Drift drill label")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/repro-receipts/verify", map[string]any{
		"org_id":                 strings.TrimSpace(*orgID),
		"server_id":              strings.TrimSpace(*srvID),
		"artifact_label":         strings.TrimSpace(*label),
		"inject_timestamp_drift": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "repro-drift-test failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteReproList(args []string) {
	runRemoteSimpleOrgGet("repro-list", "/api/v1/repro-receipts", args)
}

func runRemoteSMTProve(args []string) {
	fs := flag.NewFlagSet("smt-prove", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Optional environment ID")
	name := fs.String("name", "", "Policy bundle name")
	preset := fs.String("preset", "zero_trust_hardened", "SMT policy preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/smt-proofs/prove", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"env_id":      strings.TrimSpace(*envID),
		"policy_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "smt-prove failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSMTList(args []string) {
	runRemoteSimpleOrgGet("smt-list", "/api/v1/smt-proofs", args)
}

func runRemoteORAMPut(args []string) {
	fs := flag.NewFlagSet("oram-put", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	secID := fs.String("secret-id", "", "Optional Vault SecretID")
	label := fs.String("label", "ORAM_MASTER_SIGNING_SEED", "Oblivious secret label")
	val := fs.String("value", "", "Optional secret value")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/oram-receipts/put", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"secret_id":    strings.TrimSpace(*secID),
		"secret_label": strings.TrimSpace(*label),
		"secret_value": strings.TrimSpace(*val),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "oram-put failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteORAMRead(args []string) {
	fs := flag.NewFlagSet("oram-read", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	label := fs.String("label", "ORAM_MASTER_SIGNING_SEED", "Oblivious secret label")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/oram-receipts/read", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"secret_label": strings.TrimSpace(*label),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "oram-read failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteORAMBenchmark(args []string) {
	fs := flag.NewFlagSet("oram-benchmark", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	slots := fs.Int("slots", 32, "Path-ORAM logical slots")
	trials := fs.Int("trials", 640, "Hot-key vs sequential trials")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/oram-receipts/benchmark", map[string]any{
		"org_id":    strings.TrimSpace(*orgID),
		"num_slots": *slots,
		"trials":    *trials,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "oram-benchmark failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteORAMList(args []string) {
	runRemoteSimpleOrgGet("oram-list", "/api/v1/oram-receipts", args)
}

func runRemoteWassersteinGate(args []string) {
	fs := flag.NewFlagSet("wasserstein-gate", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Optional environment ID")
	release := fs.String("release", "rel-v22-canary", "Release label")
	preset := fs.String("preset", "healthy_canary_shift", "Latency drift preset")
	budgetMS := fs.Float64("budget-ms", 35.0, "Max Wasserstein-1 budget (ms)")
	tailPct := fs.Float64("tail-pct", 5.0, "Max high-latency tail mass transport (%)")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/wasserstein-gates/evaluate", map[string]any{
		"org_id":             strings.TrimSpace(*orgID),
		"env_id":             strings.TrimSpace(*envID),
		"release_label":      strings.TrimSpace(*release),
		"preset":             strings.TrimSpace(*preset),
		"max_wasserstein_ms": *budgetMS,
		"max_tail_shift_pct": *tailPct,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "wasserstein-gate failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteWassersteinList(args []string) {
	runRemoteSimpleOrgGet("wasserstein-list", "/api/v1/wasserstein-gates", args)
}

func runRemotePetriCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	projID := fs.String("project-id", "", "Optional project ID")
	srvID := fs.String("server-id", "", "Optional server ID")
	name := fs.String("name", "", "Runbook topology name")
	preset := fs.String("preset", defaultPreset, "Petri-Net topology preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/petri-runbooks/verify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"project_id":   strings.TrimSpace(*projID),
		"server_id":    strings.TrimSpace(*srvID),
		"runbook_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePetriVerify(args []string) {
	runRemotePetriCommon("petri-verify", "ordered_db_cache_app_cutover", args)
}

func runRemotePetriDeadlockDrill(args []string) {
	runRemotePetriCommon("petri-deadlock-drill", "circular_service_dependency_deadlock", args)
}

func runRemotePetriLeakDrill(args []string) {
	runRemotePetriCommon("petri-leak-drill", "unbounded_retry_token_leak", args)
}

func runRemotePetriList(args []string) {
	runRemoteSimpleOrgGet("petri-list", "/api/v1/petri-runbooks", args)
}

func runRemoteAbsInterpVerify(args []string) {
	fs := flag.NewFlagSet("absinterp-verify", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Optional environment ID")
	name := fs.String("name", "autoscaler-guardrail-v23", "Guardrail policy name")
	preset := fs.String("preset", "clamped_hysteresis_autoscaler", "Abstract interpretation preset")
	minRep := fs.Int64("min-replicas", 2, "Minimum replicas")
	maxRep := fs.Int64("max-replicas", 16, "Maximum replicas")
	maxStep := fs.Int64("max-step", 2, "Max slew-rate step delta")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/absinterp-proofs/verify", map[string]any{
		"org_id":         strings.TrimSpace(*orgID),
		"env_id":         strings.TrimSpace(*envID),
		"policy_name":    strings.TrimSpace(*name),
		"preset":         strings.TrimSpace(*preset),
		"min_replicas":   *minRep,
		"max_replicas":   *maxRep,
		"max_step_delta": *maxStep,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "absinterp-verify failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteAbsInterpList(args []string) {
	runRemoteSimpleOrgGet("absinterp-list", "/api/v1/absinterp-proofs", args)
}

func runRemoteGarbledCommon(cmdName, defaultPreset string, tamper bool, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional server ID")
	label := fs.String("label", "sla-reserve-spot-v23", "Auction round label")
	preset := fs.String("preset", defaultPreset, "Garbled auction preset")
	capCents := fs.Uint64("reserve-cap-cents", 0, "Optional confidential SLA reserve cap (cents/hr)")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/garbled-auctions/evaluate", map[string]any{
		"org_id":                      strings.TrimSpace(*orgID),
		"server_id":                   strings.TrimSpace(*srvID),
		"auction_label":               strings.TrimSpace(*label),
		"preset":                      strings.TrimSpace(*preset),
		"tenant_reserve_cap_cents_hr": *capCents,
		"inject_wire_tamper":          tamper,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGarbledAuction(args []string) {
	runRemoteGarbledCommon("garbled-auction", "competitive_baremetal_reserve_clear", false, args)
}

func runRemoteGarbledTamperDrill(args []string) {
	runRemoteGarbledCommon("garbled-tamper-drill", "tampered_wire_label_audit", true, args)
}

func runRemoteGarbledList(args []string) {
	runRemoteSimpleOrgGet("garbled-list", "/api/v1/garbled-auctions", args)
}

func runRemoteSketchCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Optional environment ID")
	label := fs.String("label", "edge-ddos-window-v23", "Telemetry window label")
	preset := fs.String("preset", defaultPreset, "Sketch DDoS preset")
	phiPct := fs.Float64("phi-pct", 18.0, "Heavy-hitter share threshold (%)")
	cardCap := fs.Uint64("cardinality-cap", 1200, "Max expected HLL distinct source IPs")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/sketch-telemetry/scan", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"env_id":               strings.TrimSpace(*envID),
		"window_label":         strings.TrimSpace(*label),
		"preset":              strings.TrimSpace(*preset),
		"heavy_hitter_phi_pct": *phiPct,
		"cardinality_cap_ips":  *cardCap,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSketchDDoSScan(args []string) {
	runRemoteSketchCommon("sketch-ddos-scan", "organic_multi_tenant_traffic", args)
}

func runRemoteSketchFloodDrill(args []string) {
	runRemoteSketchCommon("sketch-flood-drill", "volumetric_syn_amplification_flood", args)
}

func runRemoteSketchCarpetDrill(args []string) {
	runRemoteSketchCommon("sketch-carpet-drill", "cardinality_carpet_bomb_scan", args)
}

func runRemoteSketchList(args []string) {
	runRemoteSimpleOrgGet("sketch-list", "/api/v1/sketch-telemetry", args)
}

func runRemoteDatalogCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	label := fs.String("label", "tenant-zero-trust-rbac-v23", "Datalog policy bundle label")
	preset := fs.String("preset", defaultPreset, "Deductive authorization preset")
	principal := fs.String("principal", "", "Optional principal override")
	action := fs.String("action", "deploy_cutover", "Target action")
	resource := fs.String("resource", "env:prod-payments", "Target resource")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/datalog-proofs/prove", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"policy_label": strings.TrimSpace(*label),
		"preset":       strings.TrimSpace(*preset),
		"principal":    strings.TrimSpace(*principal),
		"action":       strings.TrimSpace(*action),
		"resource":     strings.TrimSpace(*resource),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteDatalogProve(args []string) {
	runRemoteDatalogCommon("datalog-prove", "transitive_jit_delegation_allow", args)
}

func runRemoteDatalogDenyDrill(args []string) {
	runRemoteDatalogCommon("datalog-deny-drill", "sod_toxic_combination_block", args)
}

func runRemoteDatalogList(args []string) {
	runRemoteSimpleOrgGet("datalog-list", "/api/v1/datalog-proofs", args)
}

func runRemoteEGraphOptimize(args []string) {
	fs := flag.NewFlagSet("egraph-optimize", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Optional environment ID")
	name := fs.String("name", "edge-waf-routing-plan-v24", "Routing & WAF plan name")
	preset := fs.String("preset", "redundant_waf_regex_and_route_chain", "E-Graph preset")
	expr := fs.String("expr", "", "Optional custom S-expression")
	maxIters := fs.Int("max-iters", 24, "Maximum equality saturation iterations")
	nodeLimit := fs.Int("node-limit", 2500, "Maximum e-nodes cap")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/egraph-plans/optimize", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"env_id":     strings.TrimSpace(*envID),
		"plan_name":  strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
		"input_expr": strings.TrimSpace(*expr),
		"max_iters":  *maxIters,
		"node_limit": *nodeLimit,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "egraph-optimize failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteEGraphList(args []string) {
	runRemoteSimpleOrgGet("egraph-list", "/api/v1/egraph-plans", args)
}

func runRemoteTimedAutoCommon(cmdName, defaultPreset string, skewDrill bool, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	projID := fs.String("project-id", "", "Optional project ID")
	name := fs.String("name", "lease-fencing-handoff-v24", "Timed lease protocol name")
	preset := fs.String("preset", defaultPreset, "Timed automaton preset")
	hbMS := fs.Int("heartbeat-ms", 3000, "Heartbeat interval (ms)")
	ttlMS := fs.Int("lease-ttl-ms", 10000, "Leader lease TTL (ms)")
	guardMS := fs.Int("promote-guard-ms", 0, "Optional standby promote guard (ms)")
	skewMS := fs.Int("max-skew-ms", 0, "Optional max clock skew (ms)")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/timedauto-certs/verify", map[string]any{
		"org_id":                   strings.TrimSpace(*orgID),
		"project_id":               strings.TrimSpace(*projID),
		"protocol_name":            strings.TrimSpace(*name),
		"preset":                   strings.TrimSpace(*preset),
		"heartbeat_interval_ms":    *hbMS,
		"leader_lease_ttl_ms":      *ttlMS,
		"standby_promote_guard_ms": *guardMS,
		"max_clock_skew_ms":        *skewMS,
		"inject_clock_skew_drill":  skewDrill,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTimedAutoVerify(args []string) {
	runRemoteTimedAutoCommon("timedauto-verify", "fenced_grace_disjoint_lease", false, args)
}

func runRemoteTimedAutoSkewDrill(args []string) {
	runRemoteTimedAutoCommon("timedauto-skew-drill", "premature_failover_clock_skew_overlap", true, args)
}

func runRemoteTimedAutoList(args []string) {
	runRemoteSimpleOrgGet("timedauto-list", "/api/v1/timedauto-certs", args)
}

func runRemoteTDACommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	label := fs.String("label", "joint-latency-queue-retry-3d", "Telemetry 3D point-cloud window label")
	preset := fs.String("preset", defaultPreset, "Vietoris-Rips TDA preset")
	maxRad := fs.Float64("max-radius", 1.25, "Maximum Vietoris-Rips filtration radius")
	h1Thresh := fs.Float64("h1-threshold", 0.14, "H1 loop persistence anomaly threshold")
	bnThresh := fs.Float64("bottleneck-threshold", 0.08, "Bottleneck distance dB(H1) threshold")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/tda-anomalies/detect", map[string]any{
		"org_id":                strings.TrimSpace(*orgID),
		"window_label":          strings.TrimSpace(*label),
		"preset":                strings.TrimSpace(*preset),
		"max_filtration_radius": *maxRad,
		"h1_lifetime_threshold": *h1Thresh,
		"bottleneck_threshold":  *bnThresh,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTDADetect(args []string) {
	runRemoteTDACommon("tda-detect", "steady_contractible_cloud", args)
}

func runRemoteTDALoopDrill(args []string) {
	runRemoteTDACommon("tda-loop-drill", "phase_coupled_limit_cycle_oscillation", args)
}

func runRemoteTDAList(args []string) {
	runRemoteSimpleOrgGet("tda-list", "/api/v1/tda-anomalies", args)
}

func runRemoteSessionTypeCommon(cmdName, defaultPreset string, desync bool, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Optional environment ID")
	name := fs.String("name", "cutover-3party-session-v24", "Cutover protocol name")
	preset := fs.String("preset", defaultPreset, "Multiparty session type preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/sessiontype-checks/verify", map[string]any{
		"org_id":                     strings.TrimSpace(*orgID),
		"env_id":                     strings.TrimSpace(*envID),
		"protocol_name":              strings.TrimSpace(*name),
		"preset":                     strings.TrimSpace(*preset),
		"inject_branch_desync_drill": desync,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSessionTypeVerify(args []string) {
	runRemoteSessionTypeCommon("sessiontype-verify", "well_typed_three_party_cutover", false, args)
}

func runRemoteSessionTypeDesyncDrill(args []string) {
	runRemoteSessionTypeCommon("sessiontype-desync-drill", "unhandled_rollback_branch_desync", true, args)
}

func runRemoteSessionTypeProjectionDrill(args []string) {
	runRemoteSessionTypeCommon("sessiontype-projection-drill", "unmergeable_observer_projection", false, args)
}

func runRemoteSessionTypeList(args []string) {
	runRemoteSimpleOrgGet("sessiontype-list", "/api/v1/sessiontype-checks", args)
}

func runRemoteKATCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Optional environment ID")
	name := fs.String("name", "zero-trust-mesh-netkat-v25", "NetKAT pipeline name")
	preset := fs.String("preset", defaultPreset, "NetKAT verification preset")
	maxHops := fs.Int("max-hops", 5, "Maximum Kleene star topology hops")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/kat-proofs/verify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"env_id":        strings.TrimSpace(*envID),
		"pipeline_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
		"max_hops":      *maxHops,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKATVerify(args []string) {
	runRemoteKATCommon("kat-verify", "equivalent_zero_trust_vlan_refactoring", args)
}

func runRemoteKATBypassDrill(args []string) {
	runRemoteKATCommon("kat-bypass-drill", "shadowed_egress_bypass_inequivalence", args)
}

func runRemoteKATLoopDrill(args []string) {
	runRemoteKATCommon("kat-loop-drill", "cyclic_vlan_hairpin_routing_loop", args)
}

func runRemoteKATList(args []string) {
	runRemoteSimpleOrgGet("kat-list", "/api/v1/kat-proofs", args)
}

func runRemoteDDLCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional server ID")
	name := fs.String("name", "baremetal-dvfs-thermal-v25", "Hybrid plant/controller name")
	preset := fs.String("preset", defaultPreset, "dL hybrid safety preset")
	setpointC := fs.Float64("setpoint-c", 0, "Optional DVFS throttle setpoint (°C)")
	pollSec := fs.Float64("polling-sec", 0, "Optional discrete control polling period (s)")
	critC := fs.Float64("critical-c", 95.0, "Critical die temperature ceiling (°C)")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/ddl-proofs/verify", map[string]any{
		"org_id":              strings.TrimSpace(*orgID),
		"server_id":           strings.TrimSpace(*srvID),
		"system_name":         strings.TrimSpace(*name),
		"preset":              strings.TrimSpace(*preset),
		"throttle_setpoint_c": *setpointC,
		"polling_period_sec":  *pollSec,
		"critical_temp_c":     *critC,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteDDLVerify(args []string) {
	runRemoteDDLCommon("ddl-verify", "certified_dvfs_thermal_envelope", args)
}

func runRemoteDDLOvershootDrill(args []string) {
	runRemoteDDLCommon("ddl-overshoot-drill", "delayed_polling_thermal_overshoot", args)
}

func runRemoteDDLList(args []string) {
	runRemoteSimpleOrgGet("ddl-list", "/api/v1/ddl-proofs", args)
}

func runRemoteMatrixProfileCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	label := fs.String("label", "edge-p95-waveform-stomp-v25", "Latency waveform stream label")
	preset := fs.String("preset", defaultPreset, "STOMP Matrix Profile preset")
	winM := fs.Int("window-m", 20, "Subsequence window length m")
	thresh := fs.Float64("threshold", 2.65, "Z-normalized Euclidean discord threshold")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/matrixprofile-discords/detect", map[string]any{
		"org_id":            strings.TrimSpace(*orgID),
		"stream_label":      strings.TrimSpace(*label),
		"preset":            strings.TrimSpace(*preset),
		"window_length_m":   *winM,
		"discord_threshold": *thresh,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMatrixProfileDetect(args []string) {
	runRemoteMatrixProfileCommon("matrixprofile-detect", "nominal_diurnal_heartbeat_wave", args)
}

func runRemoteMatrixProfileDiscordDrill(args []string) {
	runRemoteMatrixProfileCommon("matrixprofile-discord-drill", "amplitude_masked_gc_stall_discord", args)
}

func runRemoteMatrixProfileList(args []string) {
	runRemoteSimpleOrgGet("matrixprofile-list", "/api/v1/matrixprofile-discords", args)
}

func runRemoteSepLogicCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Optional environment ID")
	name := fs.String("name", "co-located-host-frame-v25", "Workload bundle name")
	preset := fs.String("preset", defaultPreset, "Separation Logic preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/seplogic-proofs/verify", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"env_id":      strings.TrimSpace(*envID),
		"bundle_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSepLogicVerify(args []string) {
	runRemoteSepLogicCommon("seplogic-verify", "disjoint_co_located_tenant_frames", args)
}

func runRemoteSepLogicAliasDrill(args []string) {
	runRemoteSepLogicCommon("seplogic-alias-drill", "aliased_shm_and_socket_double_claim", args)
}

func runRemoteSepLogicList(args []string) {
	runRemoteSimpleOrgGet("seplogic-list", "/api/v1/seplogic-proofs", args)
}

func runRemoteCICCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	label := fs.String("label", "pcc-dual-quorum-cutover-v26", "CIC proof certificate label")
	preset := fs.String("preset", defaultPreset, "CIC dependent kernel preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/cic-proofs/verify", map[string]any{
		"org_id":            strings.TrimSpace(*orgID),
		"certificate_label": strings.TrimSpace(*label),
		"preset":            strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCICVerify(args []string) {
	runRemoteCICCommon("cic-verify", "certified_dependent_quorum_witness", args)
}

func runRemoteCICForgeryDrill(args []string) {
	runRemoteCICCommon("cic-forgery-drill", "ill_typed_self_approval_forgery", args)
}

func runRemoteCICParadoxDrill(args []string) {
	runRemoteCICCommon("cic-paradox-drill", "non_positive_impredicative_paradox", args)
}

func runRemoteCICList(args []string) {
	runRemoteSimpleOrgGet("cic-list", "/api/v1/cic-proofs", args)
}

func runRemoteCBFCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional server ID")
	name := fs.String("name", "host-oom-cpu-cbf-qp-v26", "CBF-CLF-QP filter name")
	preset := fs.String("preset", defaultPreset, "CBF safety filter preset")
	alpha := fs.Float64("alpha", 0.85, "Class-K barrier gain alpha")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/cbf-filters/evaluate", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*srvID),
		"filter_name":   strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
		"class_k_alpha": *alpha,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCBFFilter(args []string) {
	runRemoteCBFCommon("cbf-filter", "boundary_oom_minimally_invasive_clamp", args)
}

func runRemoteCBFInfeasibleDrill(args []string) {
	runRemoteCBFCommon("cbf-infeasible-drill", "infeasible_conflicting_actuation_bounds", args)
}

func runRemoteCBFList(args []string) {
	runRemoteSimpleOrgGet("cbf-list", "/api/v1/cbf-filters", args)
}

func runRemoteKoopmanCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	label := fs.String("label", "nonlinear-queue-edmd-v26", "Koopman observable window")
	preset := fs.String("preset", defaultPreset, "EDMD Koopman preset")
	steps := fs.Int("steps", 14, "Forecast horizon steps")
	satQ := fs.Float64("saturation-ms", 85.0, "Queue latency saturation threshold (ms)")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/koopman-forecasts/forecast", map[string]any{
		"org_id":              strings.TrimSpace(*orgID),
		"observable_window":   strings.TrimSpace(*label),
		"preset":              strings.TrimSpace(*preset),
		"forecast_steps":      *steps,
		"saturation_queue_ms": *satQ,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKoopmanForecast(args []string) {
	runRemoteKoopmanCommon("koopman-forecast", "supercritical_hopf_queue_runaway", args)
}

func runRemoteKoopmanFlutterDrill(args []string) {
	runRemoteKoopmanCommon("koopman-flutter-drill", "undamped_oscillatory_flutter_mode", args)
}

func runRemoteKoopmanList(args []string) {
	runRemoteSimpleOrgGet("koopman-list", "/api/v1/koopman-forecasts", args)
}

func runRemoteRGCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Optional environment ID")
	name := fs.String("name", "rolling-expand-contract-rg-v26", "Concurrent choreography name")
	preset := fs.String("preset", defaultPreset, "Rely-Guarantee preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/relyguarantee-proofs/verify", map[string]any{
		"org_id":            strings.TrimSpace(*orgID),
		"env_id":            strings.TrimSpace(*envID),
		"choreography_name": strings.TrimSpace(*name),
		"preset":            strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRGVerify(args []string) {
	runRemoteRGCommon("rg-verify", "expand_contract_fenced_non_interference", args)
}

func runRemoteRGInterferenceDrill(args []string) {
	runRemoteRGCommon("rg-interference-drill", "destructive_column_drop_mid_cutover", args)
}

func runRemoteRGList(args []string) {
	runRemoteSimpleOrgGet("rg-list", "/api/v1/relyguarantee-proofs", args)
}

func runRemoteHoTTCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "multi-region-pushout-v27", "HoTT pushout merge name")
	preset := fs.String("preset", defaultPreset, "HoTT cubical pushout preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/hott-proofs/verify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"merge_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteHoTTVerify(args []string) {
	runRemoteHoTTCommon("hott-verify", "commuting_cubical_pushout_diamond", args)
}

func runRemoteHoTTObstructionDrill(args []string) {
	runRemoteHoTTCommon("hott-obstruction-drill", "non_commuting_port_protocol_obstruction", args)
}

func runRemoteHoTTHolonomyDrill(args []string) {
	runRemoteHoTTCommon("hott-holonomy-drill", "cyclic_three_region_holonomy_vortex", args)
}

func runRemoteHoTTList(args []string) {
	runRemoteSimpleOrgGet("hott-list", "/api/v1/hott-proofs", args)
}

func runRemoteMPCCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional server ID")
	name := fs.String("name", "edge-dvfs-nvme-mpc-v27", "Receding-horizon MPC controller name")
	preset := fs.String("preset", defaultPreset, "Receding-horizon MPC preset")
	steps := fs.Int("steps", 8, "Receding horizon steps N")
	slew := fs.Float64("max-slew", 0.45, "Max DVFS slew rate (GHz/step)")
	qCeil := fs.Float64("queue-ceiling", 45.0, "Queue SLA ceiling (ms)")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/rhmpc-plans/optimize", map[string]any{
		"org_id":            strings.TrimSpace(*orgID),
		"server_id":         strings.TrimSpace(*srvID),
		"controller_name":   strings.TrimSpace(*name),
		"preset":            strings.TrimSpace(*preset),
		"horizon_steps":     *steps,
		"max_dvfs_slew_ghz": *slew,
		"queue_ceiling_ms":  *qCeil,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMPCOptimize(args []string) {
	runRemoteMPCCommon("mpc-optimize", "anticipation_spike_smooth_prewarm", args)
}

func runRemoteMPCBreachDrill(args []string) {
	runRemoteMPCCommon("mpc-breach-drill", "uncontrollable_shock_corridor_breach", args)
}

func runRemoteMPCList(args []string) {
	runRemoteSimpleOrgGet("mpc-list", "/api/v1/rhmpc-plans", args)
}

func runRemoteWaveletRGCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	label := fs.String("label", "ingress-d4-waveletrg-v27", "Telemetry stream label")
	preset := fs.String("preset", defaultPreset, "Wavelet-RG cascade preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/waveletrg-scans/scan", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"stream_name": strings.TrimSpace(*label),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteWaveletRGScan(args []string) {
	runRemoteWaveletRGCommon("waveletrg-scan", "ergodic_poisson_short_range_flow", args)
}

func runRemoteWaveletRGCascadeDrill(args []string) {
	runRemoteWaveletRGCommon("waveletrg-cascade-drill", "multifractal_binomial_microburst_cascade", args)
}

func runRemoteWaveletRGList(args []string) {
	runRemoteSimpleOrgGet("waveletrg-list", "/api/v1/waveletrg-scans", args)
}

func runRemoteMPSTCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Optional environment ID")
	name := fs.String("name", "mpst-3party-canary-v27", "Multiparty choreography name")
	preset := fs.String("preset", defaultPreset, "MPST choreography preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/choreography-proofs/compile", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"env_id":        strings.TrimSpace(*envID),
		"protocol_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMPSTCompile(args []string) {
	runRemoteMPSTCommon("mpst-compile", "realizable_three_party_canary_cutover", args)
}

func runRemoteMPSTBlindDrill(args []string) {
	runRemoteMPSTCommon("mpst-blind-drill", "blind_choice_uninformed_participant", args)
}

func runRemoteMPSTOrphanDrill(args []string) {
	runRemoteMPSTCommon("mpst-orphan-drill", "causal_race_orphan_message_leak", args)
}

func runRemoteMPSTList(args []string) {
	runRemoteSimpleOrgGet("mpst-list", "/api/v1/choreography-proofs", args)
}

func runRemoteLinearLogicCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "one-time-vault-rotation-v28", "Linear Logic proof-net policy name")
	preset := fs.String("preset", defaultPreset, "Linear Logic preset")
	strict := fs.Bool("strict-1x", true, "Enforce strict linear 1x consumption")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/linearlogic-proofs/verify", map[string]any{
		"org_id":           strings.TrimSpace(*orgID),
		"policy_name":      strings.TrimSpace(*name),
		"preset":           strings.TrimSpace(*preset),
		"strict_linear_1x": *strict,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteLinearLogicVerify(args []string) {
	runRemoteLinearLogicCommon("linearlogic-verify", "certified_linear_rotation_handoff", args)
}

func runRemoteLinearLogicDoubleDrill(args []string) {
	runRemoteLinearLogicCommon("linearlogic-double-drill", "illegal_contraction_double_spend_token", args)
}

func runRemoteLinearLogicLeakDrill(args []string) {
	runRemoteLinearLogicCommon("linearlogic-leak-drill", "unconsumed_ephemeral_key_weakening_leak", args)
}

func runRemoteLinearLogicList(args []string) {
	runRemoteSimpleOrgGet("linearlogic-list", "/api/v1/linearlogic-proofs", args)
}

func runRemoteHInfCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional server ID")
	name := fs.String("name", "edge-l2-burst-hinf-v28", "H-infinity synthesizer name")
	preset := fs.String("preset", defaultPreset, "H-infinity preset")
	budget := fs.Float64("gamma-budget", 1.35, "Target L2 disturbance attenuation bound gamma")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/hinfinity-syntheses/synthesize", map[string]any{
		"org_id":           strings.TrimSpace(*orgID),
		"server_id":        strings.TrimSpace(*srvID),
		"synthesizer_name": strings.TrimSpace(*name),
		"preset":           strings.TrimSpace(*preset),
		"gamma_budget":     *budget,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteHInfSynthesize(args []string) {
	runRemoteHInfCommon("hinf-synthesize", "sub_gamma_minimax_burst_shield", args)
}

func runRemoteHInfBreachDrill(args []string) {
	runRemoteHInfCommon("hinf-breach-drill", "destabilizing_adversarial_resonance_breach", args)
}

func runRemoteHInfList(args []string) {
	runRemoteSimpleOrgGet("hinf-list", "/api/v1/hinfinity-syntheses", args)
}

func runRemoteSheafCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "anycast-bgp-mtu-sheaf-v28", "Cellular sheaf mesh name")
	preset := fs.String("preset", defaultPreset, "Sheaf cohomology preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/sheaf-proofs/verify", map[string]any{
		"org_id":    strings.TrimSpace(*orgID),
		"mesh_name": strings.TrimSpace(*name),
		"preset":    strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSheafVerify(args []string) {
	runRemoteSheafCommon("sheaf-verify", "global_section_harmonic_consensus", args)
}

func runRemoteSheafMTUDrill(args []string) {
	runRemoteSheafCommon("sheaf-mtu-drill", "mtu_blackhole_edge_stalk_disagreement", args)
}

func runRemoteSheafH1Drill(args []string) {
	runRemoteSheafCommon("sheaf-h1-drill", "mobius_bgp_policy_h1_holonomy_frustration", args)
}

func runRemoteSheafList(args []string) {
	runRemoteSimpleOrgGet("sheaf-list", "/api/v1/sheaf-proofs", args)
}

func runRemoteHyperPropCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "tenant-token-lookup-v28", "Target handler name")
	preset := fs.String("preset", defaultPreset, "HyperLTL non-interference preset")
	ct := fs.Bool("const-time", true, "Enforce constant-time microarchitectural non-interference")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/hyperprop-proofs/verify", map[string]any{
		"org_id":              strings.TrimSpace(*orgID),
		"target_handler_name": strings.TrimSpace(*name),
		"preset":              strings.TrimSpace(*preset),
		"enforce_const_time":  *ct,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteHyperPropVerify(args []string) {
	runRemoteHyperPropCommon("hyperprop-verify", "constant_time_blinded_tenant_isolation", args)
}

func runRemoteHyperPropTimingDrill(args []string) {
	runRemoteHyperPropCommon("hyperprop-timing-drill", "early_exit_hmac_timing_side_channel", args)
}

func runRemoteHyperPropOracleDrill(args []string) {
	runRemoteHyperPropCommon("hyperprop-oracle-drill", "cross_tenant_existence_error_oracle", args)
}

func runRemoteHyperPropList(args []string) {
	runRemoteSimpleOrgGet("hyperprop-list", "/api/v1/hyperprop-proofs", args)
}

func runRemoteRelAlgCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "orders-ledger-mv-cutover-v29", "Relational algebra rewrite policy name")
	preset := fs.String("preset", defaultPreset, "RelAlg preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/relalg-proofs/verify", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"policy_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRelAlgVerify(args []string) {
	runRemoteRelAlgCommon("relalg-verify", "certified_zero_downtime_view_rewrite", args)
}

func runRemoteRelAlgProjectionDrill(args []string) {
	runRemoteRelAlgCommon("relalg-projection-drill", "projection_loss_unsound_rewrite", args)
}

func runRemoteRelAlgCartesianDrill(args []string) {
	runRemoteRelAlgCommon("relalg-cartesian-drill", "join_cartesian_drift_rewrite", args)
}

func runRemoteRelAlgList(args []string) {
	runRemoteSimpleOrgGet("relalg-list", "/api/v1/relalg-proofs", args)
}

func runRemoteHJIReachCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	envID := fs.String("env-id", "", "Optional environment ID")
	srvID := fs.String("server-id", "", "Optional server ID")
	name := fs.String("name", "canary-hji-tube-v29", "HJI reachability policy name")
	preset := fs.String("preset", defaultPreset, "HJI reachability preset")
	disturbD := fs.Float64("disturb-d", 0, "Optional adversary disturbance bound d_max")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/hjireach-proofs/verify", map[string]any{
		"org_id":              strings.TrimSpace(*orgID),
		"env_id":              strings.TrimSpace(*envID),
		"server_id":           strings.TrimSpace(*srvID),
		"policy_name":         strings.TrimSpace(*name),
		"preset":              strings.TrimSpace(*preset),
		"adversary_disturb_d": *disturbD,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteHJIReachVerify(args []string) {
	runRemoteHJIReachCommon("hjireach-verify", "certified_backward_safe_canary", args)
}

func runRemoteHJIReachSaddleDrill(args []string) {
	runRemoteHJIReachCommon("hjireach-saddle-drill", "boundary_saddle_marginal_canary", args)
}

func runRemoteHJIReachBreachDrill(args []string) {
	runRemoteHJIReachCommon("hjireach-breach-drill", "unavoidable_adversarial_reach_breach", args)
}

func runRemoteHJIReachList(args []string) {
	runRemoteSimpleOrgGet("hjireach-list", "/api/v1/hjireach-proofs", args)
}

func runRemoteRoughPathCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	label := fs.String("label", "edge-telemetry-roughpath-v29", "Telemetry stream label")
	preset := fs.String("preset", defaultPreset, "Rough-path preset")
	regCap := fs.Float64("regime-cap", 0, "Optional log-signature regime-break threshold")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/roughpath-scans/scan", map[string]any{
		"org_id":           strings.TrimSpace(*orgID),
		"stream_label":     strings.TrimSpace(*label),
		"preset":           strings.TrimSpace(*preset),
		"regime_break_cap": *regCap,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRoughPathScan(args []string) {
	runRemoteRoughPathCommon("roughpath-scan", "stationary_reparameterized_baseline", args)
}

func runRemoteRoughPathLevyDrill(args []string) {
	runRemoteRoughPathCommon("roughpath-levy-drill", "lead_lag_levy_area_inversion", args)
}

func runRemoteRoughPathBreakDrill(args []string) {
	runRemoteRoughPathCommon("roughpath-break-drill", "cascading_tensor_regime_break", args)
}

func runRemoteRoughPathList(args []string) {
	runRemoteSimpleOrgGet("roughpath-list", "/api/v1/roughpath-scans", args)
}

func runRemoteVCGMechCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "gpu-burst-vcg-clearing-v29", "VCG capacity clearing name")
	preset := fs.String("preset", defaultPreset, "VCG mechanism preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/vcgmech-clearings/clear", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"clearing_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteVCGMechClear(args []string) {
	runRemoteVCGMechCommon("vcgmech-clear", "certified_clarke_pivot_burst_clearing", args)
}

func runRemoteVCGMechShadeDrill(args []string) {
	runRemoteVCGMechCommon("vcgmech-shade-drill", "first_price_strategic_shade_exploit", args)
}

func runRemoteVCGMechDeficitDrill(args []string) {
	runRemoteVCGMechCommon("vcgmech-deficit-drill", "subsidized_deficit_unfeasible_clearing", args)
}

func runRemoteVCGMechList(args []string) {
	runRemoteSimpleOrgGet("vcgmech-list", "/api/v1/vcgmech-clearings", args)
}

func runRemoteByzQuorumCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional server ID")
	name := fs.String("name", "global-b3-quorum-fleet-v30", "Byzantine quorum cluster name")
	preset := fs.String("preset", defaultPreset, "ByzQuorum preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/byzquorum-proofs/verify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*srvID),
		"cluster_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteByzQuorumVerify(args []string) {
	runRemoteByzQuorumCommon("byzquorum-verify", "certified_multi_region_b3_quorum", args)
}

func runRemoteByzQuorumFragileDrill(args []string) {
	runRemoteByzQuorumCommon("byzquorum-fragile-drill", "fragile_single_honest_bridge", args)
}

func runRemoteByzQuorumSplitDrill(args []string) {
	runRemoteByzQuorumCommon("byzquorum-split-drill", "split_brain_disjoint_trust_cliques", args)
}

func runRemoteByzQuorumList(args []string) {
	runRemoteSimpleOrgGet("byzquorum-list", "/api/v1/byzquorum-proofs", args)
}

func runRemoteDPORCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "edge-cache-webhook-dpor-v30", "Concurrency protocol name")
	preset := fs.String("preset", defaultPreset, "DPOR preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/dpor-proofs/verify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"protocol_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteDPORVerify(args []string) {
	runRemoteDPORCommon("dpor-verify", "fenced_linearizable_cache_protocol", args)
}

func runRemoteDPORRaceDrill(args []string) {
	runRemoteDPORCommon("dpor-race-drill", "unfenced_webhook_order_race", args)
}

func runRemoteDPORStaleDrill(args []string) {
	runRemoteDPORCommon("dpor-stale-drill", "read_populate_stale_cache_anomaly", args)
}

func runRemoteDPORList(args []string) {
	runRemoteSimpleOrgGet("dpor-list", "/api/v1/dpor-proofs", args)
}

func runRemoteConformalCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	label := fs.String("label", "p99-sla-conformal-v30", "Conformal SLA stream label")
	preset := fs.String("preset", defaultPreset, "Conformal preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/conformal-scans/scan", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"stream_name": strings.TrimSpace(*label),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteConformalScan(args []string) {
	runRemoteConformalCommon("conformal-scan", "exchangeable_stationary_sla_stream", args)
}

func runRemoteConformalDriftDrill(args []string) {
	runRemoteConformalCommon("conformal-drift-drill", "gradual_covariate_drift_aci_adapting", args)
}

func runRemoteConformalCollapseDrill(args []string) {
	runRemoteConformalCommon("conformal-collapse-drill", "abrupt_adversarial_regime_collapse", args)
}

func runRemoteConformalList(args []string) {
	runRemoteSimpleOrgGet("conformal-list", "/api/v1/conformal-scans", args)
}

func runRemoteFarkasCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "multi-region-quota-farkas-v30", "Farkas LP quota policy name")
	preset := fs.String("preset", defaultPreset, "Farkas LP preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/farkas-proofs/certify", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"policy_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFarkasCertify(args []string) {
	runRemoteFarkasCommon("farkas-certify", "certified_balanced_quota_envelope", args)
}

func runRemoteFarkasInfeasibleDrill(args []string) {
	runRemoteFarkasCommon("farkas-infeasible-drill", "contradictory_sla_farkas_infeasible", args)
}

func runRemoteFarkasUnboundedDrill(args []string) {
	runRemoteFarkasCommon("farkas-unbounded-drill", "uncapped_tenant_unbounded_drift", args)
}

func runRemoteFarkasList(args []string) {
	runRemoteSimpleOrgGet("farkas-list", "/api/v1/farkas-proofs", args)
}

func runRemoteRamadgeCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "canary-rollout-supervisor-v31", "Discrete-event rollout workflow name")
	preset := fs.String("preset", defaultPreset, "Ramadge-Wonham preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/ramadge-proofs/synthesize", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"workflow_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRamadgeSynthesize(args []string) {
	runRemoteRamadgeCommon("ramadge-synthesize", "certified_controllable_canary_supervisor", args)
}

func runRemoteRamadgeTrimDrill(args []string) {
	runRemoteRamadgeCommon("ramadge-trim-drill", "nonblocking_trim_restricted_supervisor", args)
}

func runRemoteRamadgeUnctrlDrill(args []string) {
	runRemoteRamadgeCommon("ramadge-unctrl-drill", "uncontrollable_cascade_unpreventable", args)
}

func runRemoteRamadgeList(args []string) {
	runRemoteSimpleOrgGet("ramadge-list", "/api/v1/ramadge-proofs", args)
}

func runRemoteSOSCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "baremetal-thermal-cpu-sos-v31", "Host polynomial barrier profile name")
	preset := fs.String("preset", defaultPreset, "SOS Positivstellensatz preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/sos-proofs/certify", map[string]any{
		"org_id":            strings.TrimSpace(*orgID),
		"host_profile_name": strings.TrimSpace(*name),
		"preset":            strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSOSCertify(args []string) {
	runRemoteSOSCommon("sos-certify", "certified_sos_gram_psd_barrier", args)
}

func runRemoteSOSSingularDrill(args []string) {
	runRemoteSOSCommon("sos-singular-drill", "near_singular_boundary_gram_margin", args)
}

func runRemoteSOSCounterexampleDrill(args []string) {
	runRemoteSOSCommon("sos-counterexample-drill", "indefinite_thermal_runaway_counterexample", args)
}

func runRemoteSOSList(args []string) {
	runRemoteSimpleOrgGet("sos-list", "/api/v1/sos-proofs", args)
}

func runRemoteEProcessCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	label := fs.String("label", "canary-p99-ville-eprocess-v31", "Canary telemetry stream name")
	preset := fs.String("preset", defaultPreset, "Ville martingale e-process preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/eprocess-gates/evaluate", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"canary_name": strings.TrimSpace(*label),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteEProcessGate(args []string) {
	runRemoteEProcessCommon("eprocess-gate", "null_safe_optional_stopping_canary", args)
}

func runRemoteEProcessDriftDrill(args []string) {
	runRemoteEProcessCommon("eprocess-drift-drill", "accumulating_subthreshold_wealth_drift", args)
}

func runRemoteEProcessRejectDrill(args []string) {
	runRemoteEProcessCommon("eprocess-reject-drill", "ville_threshold_crossed_canary_regression", args)
}

func runRemoteEProcessList(args []string) {
	runRemoteSimpleOrgGet("eprocess-list", "/api/v1/eprocess-gates", args)
}

func runRemoteCoalitionCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "nvme-gpu-shared-pool-v31", "Shared infrastructure pool name")
	preset := fs.String("preset", defaultPreset, "Bondareva-Shapley Core/Nucleolus preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/coalition-allocations/solve", map[string]any{
		"org_id":    strings.TrimSpace(*orgID),
		"pool_name": strings.TrimSpace(*name),
		"preset":    strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCoalitionSolve(args []string) {
	runRemoteCoalitionCommon("coalition-solve", "certified_submodular_core_nucleolus", args)
}

func runRemoteCoalitionLeastCoreDrill(args []string) {
	runRemoteCoalitionCommon("coalition-leastcore-drill", "empty_core_positive_least_core_epsilon", args)
}

func runRemoteCoalitionDefectDrill(args []string) {
	runRemoteCoalitionCommon("coalition-defect-drill", "blocking_subcoalition_defection_subsidy", args)
}

func runRemoteCoalitionList(args []string) {
	runRemoteSimpleOrgGet("coalition-list", "/api/v1/coalition-allocations", args)
}

func runRemotePRISMMDPCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "canary-failover-pctl-mdp-v32", "PCTL MDP policy name")
	preset := fs.String("preset", defaultPreset, "PRISM MDP preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/prismmdp-proofs/verify", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"server_id":   strings.TrimSpace(*serverID),
		"policy_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePRISMMDPVerify(args []string) {
	runRemotePRISMMDPCommon("prismmdp-verify", "certified_multi_az_quorum_failover_mdp", args)
}

func runRemotePRISMMDPAdversaryDrill(args []string) {
	runRemotePRISMMDPCommon("prismmdp-adversary-drill", "boundary_adversarial_scheduler_margin", args)
}

func runRemotePRISMMDPViolateDrill(args []string) {
	runRemotePRISMMDPCommon("prismmdp-violate-drill", "violated_unhedged_cascading_timeout_mdp", args)
}

func runRemotePRISMMDPList(args []string) {
	runRemoteSimpleOrgGet("prismmdp-list", "/api/v1/prismmdp-proofs", args)
}

func runRemoteSTLCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	label := fs.String("label", "edge-sla-stl-robustness-v32", "STL telemetry stream label")
	preset := fs.String("preset", defaultPreset, "Quantitative STL preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/stlrobust-scans/scan", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"stream_name": strings.TrimSpace(*label),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSTLVerify(args []string) {
	runRemoteSTLCommon("stl-verify", "certified_wide_robustness_sla_trace", args)
}

func runRemoteSTLGrazeDrill(args []string) {
	runRemoteSTLCommon("stl-graze-drill", "razor_thin_near_zero_sla_graze", args)
}

func runRemoteSTLViolateDrill(args []string) {
	runRemoteSTLCommon("stl-violate-drill", "violated_unrecovered_latency_burst_until", args)
}

func runRemoteSTLList(args []string) {
	runRemoteSimpleOrgGet("stl-list", "/api/v1/stlrobust-scans", args)
}

func runRemoteHawkesCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "ingress-rpc-retry-hawkes-v32", "Hawkes cascade mesh name")
	preset := fs.String("preset", defaultPreset, "Multivariate Hawkes preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/hawkes-scans/analyze", map[string]any{
		"org_id":    strings.TrimSpace(*orgID),
		"server_id": strings.TrimSpace(*serverID),
		"mesh_name": strings.TrimSpace(*name),
		"preset":    strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteHawkesAnalyze(args []string) {
	runRemoteHawkesCommon("hawkes-analyze", "subcritical_damped_backoff_mesh", args)
}

func runRemoteHawkesNearDrill(args []string) {
	runRemoteHawkesCommon("hawkes-near-drill", "near_critical_webhook_fanout_amplification", args)
}

func runRemoteHawkesStormDrill(args []string) {
	runRemoteHawkesCommon("hawkes-storm-drill", "supercritical_retry_storm_explosion", args)
}

func runRemoteHawkesList(args []string) {
	runRemoteSimpleOrgGet("hawkes-list", "/api/v1/hawkes-scans", args)
}

func runRemoteGaleShapleyCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "baremetal-workload-da-market-v32", "Cluster matching market name")
	preset := fs.String("preset", defaultPreset, "Deferred-Acceptance preset")
	hostProp := fs.Bool("host-proposing", false, "Use host-pool-proposing deferred acceptance")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/galeshapley-matches/match", map[string]any{
		"org_id":              strings.TrimSpace(*orgID),
		"cluster_market_name": strings.TrimSpace(*name),
		"preset":              strings.TrimSpace(*preset),
		"host_proposing":      *hostProp,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGaleShapleyMatch(args []string) {
	runRemoteGaleShapleyCommon("galeshapley-match", "certified_workload_optimal_stable_placement", args)
}

func runRemoteGaleShapleyShortfallDrill(args []string) {
	runRemoteGaleShapleyCommon("galeshapley-shortfall-drill", "over_subscribed_capacity_stable_truncation", args)
}

func runRemoteGaleShapleyBlockingDrill(args []string) {
	runRemoteGaleShapleyCommon("galeshapley-blocking-drill", "greedy_fifo_blocking_pair_instability", args)
}

func runRemoteGaleShapleyList(args []string) {
	runRemoteSimpleOrgGet("galeshapley-list", "/api/v1/galeshapley-matches", args)
}

// ============================================================================
// Wave 29 Remote CLI Subcommands (Mean-Field Game, SNC MGF, Loopy BP, Coherent CVaR)
// ============================================================================

func runRemoteMeanFieldCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "edge-worker-mfg-autoscaler-v33", "Mean-Field Game fleet name")
	preset := fs.String("preset", defaultPreset, "Mean-Field Game preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/meanfield-proofs/solve", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"fleet_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMeanFieldSolve(args []string) {
	runRemoteMeanFieldCommon("meanfield-solve", "certified_monotone_lasry_lions_damped", args)
}

func runRemoteMeanFieldCongestDrill(args []string) {
	runRemoteMeanFieldCommon("meanfield-congest-drill", "high_congestion_slow_fixed_point_margin", args)
}

func runRemoteMeanFieldHerdDrill(args []string) {
	runRemoteMeanFieldCommon("meanfield-herd-drill", "unjittered_herd_synchronization_instability", args)
}

func runRemoteMeanFieldList(args []string) {
	runRemoteSimpleOrgGet("meanfield-list", "/api/v1/meanfield-proofs", args)
}

func runRemoteSNCCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "edge-ingress-snc-mgf-link-v33", "SNC MGF ingress link name")
	preset := fs.String("preset", defaultPreset, "Stochastic Network Calculus preset")
	delayMS := fs.Float64("delay-ms", 5.0, "Target delay budget in milliseconds")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/sncbounds-proofs/certify", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"server_id":       strings.TrimSpace(*serverID),
		"link_name":       strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
		"delay_budget_ms": *delayMS,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSNCCertify(args []string) {
	runRemoteSNCCommon("snc-certify", "certified_subgaussian_mgf_sla_envelope", args)
}

func runRemoteSNCTightDrill(args []string) {
	runRemoteSNCCommon("snc-tight-drill", "tight_theta_microburst_cone_warning", args)
}

func runRemoteSNCOverflowDrill(args []string) {
	runRemoteSNCCommon("snc-overflow-drill", "super_service_burst_cone_collapse", args)
}

func runRemoteSNCList(args []string) {
	runRemoteSimpleOrgGet("snc-list", "/api/v1/sncbounds-proofs", args)
}

func runRemoteBeliefPropCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "mesh-loopy-bp-bethe-v33", "Factor-graph topology name")
	preset := fs.String("preset", defaultPreset, "Loopy Belief Propagation preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/beliefprop-scans/localize", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBeliefPropLocalize(args []string) {
	runRemoteBeliefPropCommon("beliefprop-localize", "single_root_cause_isolated_bethe", args)
}

func runRemoteBeliefPropCycleDrill(args []string) {
	runRemoteBeliefPropCommon("beliefprop-cycle-drill", "loopy_frustrated_cycle_ambiguous_marginals", args)
}

func runRemoteBeliefPropCascadeDrill(args []string) {
	runRemoteBeliefPropCommon("beliefprop-cascade-drill", "correlated_multi_node_cascade_outage", args)
}

func runRemoteBeliefPropList(args []string) {
	runRemoteSimpleOrgGet("beliefprop-list", "/api/v1/beliefprop-scans", args)
}

func runRemoteCVaRCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "reserved-vs-spot-cvar95-v33", "FinOps CVaR portfolio name")
	preset := fs.String("preset", defaultPreset, "Rockafellar-Uryasev CVaR preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/cvares-plans/optimize", map[string]any{
		"org_id":         strings.TrimSpace(*orgID),
		"portfolio_name": strings.TrimSpace(*name),
		"preset":         strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCVaROptimize(args []string) {
	runRemoteCVaRCommon("cvar-optimize", "certified_coherent_cvar_hedged_commitment", args)
}

func runRemoteCVaRNearCapDrill(args []string) {
	runRemoteCVaRCommon("cvar-nearcap-drill", "near_cap_heavy_tail_spillover_warning", args)
}

func runRemoteCVaRBreachDrill(args []string) {
	runRemoteCVaRCommon("cvar-breach-drill", "unhedged_spot_spike_shortfall_breach", args)
}

func runRemoteCVaRList(args []string) {
	runRemoteSimpleOrgGet("cvar-list", "/api/v1/cvares-plans", args)
}

// ============================================================================
// Wave 30 Remote CLI Subcommands (Zonotope, POMDP PBVI, Wasserstein DRO, Submodular)
// ============================================================================

func runRemoteZonotopeCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "baremetal-cpu-dram-thermal-zono-v34", "Host zonotope profile name")
	preset := fs.String("preset", defaultPreset, "Zonotope reachability preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/zonotope-proofs/verify", map[string]any{
		"org_id":            strings.TrimSpace(*orgID),
		"server_id":         strings.TrimSpace(*serverID),
		"host_profile_name": strings.TrimSpace(*name),
		"preset":            strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteZonotopeVerify(args []string) {
	runRemoteZonotopeCommon("zonotope-verify", "certified_damped_host_zonotope_tube", args)
}

func runRemoteZonotopeGrazeDrill(args []string) {
	runRemoteZonotopeCommon("zonotope-graze-drill", "girard_order_reduction_boundary_graze", args)
}

func runRemoteZonotopeBreachDrill(args []string) {
	runRemoteZonotopeCommon("zonotope-breach-drill", "unclamped_burst_hyperplane_breach", args)
}

func runRemoteZonotopeList(args []string) {
	runRemoteSimpleOrgGet("zonotope-list", "/api/v1/zonotope-proofs", args)
}

func runRemotePOMDPCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "canary-pbvi-pomdp-controller-v34", "POMDP canary rollout name")
	preset := fs.String("preset", defaultPreset, "POMDP PBVI preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/pomdp-plans/plan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"rollout_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePOMDPPlan(args []string) {
	runRemotePOMDPCommon("pomdp-plan", "certified_high_confidence_canary_promote", args)
}

func runRemotePOMDPProbeDrill(args []string) {
	runRemotePOMDPCommon("pomdp-probe-drill", "ambiguous_jitter_epistemic_hold_probe", args)
}

func runRemotePOMDPRollbackDrill(args []string) {
	runRemotePOMDPCommon("pomdp-rollback-drill", "posterior_fault_evidence_rollback_gate", args)
}

func runRemotePOMDPList(args []string) {
	runRemoteSimpleOrgGet("pomdp-list", "/api/v1/pomdp-plans", args)
}

func runRemoteDROCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "kantorovich-dro-capacity-v34", "Wasserstein DRO portfolio name")
	preset := fs.String("preset", defaultPreset, "Wasserstein DRO preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/wassersteindro-plans/optimize", map[string]any{
		"org_id":         strings.TrimSpace(*orgID),
		"portfolio_name": strings.TrimSpace(*name),
		"preset":         strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteDROOptimize(args []string) {
	runRemoteDROCommon("dro-optimize", "certified_kantorovich_ball_hedged", args)
}

func runRemoteDRORadiusDrill(args []string) {
	runRemoteDROCommon("dro-radius-drill", "wide_wasserstein_radius_ambiguity_premium", args)
}

func runRemoteDROBreachDrill(args []string) {
	runRemoteDROCommon("dro-breach-drill", "adversarial_shift_dro_budget_breach", args)
}

func runRemoteDROList(args []string) {
	runRemoteSimpleOrgGet("dro-list", "/api/v1/wassersteindro-plans", args)
}

func runRemoteSubmodularCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "ebpf-otel-submodular-mesh-v34", "Submodular observability mesh name")
	preset := fs.String("preset", defaultPreset, "Monotone submodular preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/submodular-placements/place", map[string]any{
		"org_id":             strings.TrimSpace(*orgID),
		"mesh_topology_name": strings.TrimSpace(*name),
		"preset":             strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSubmodularPlace(args []string) {
	runRemoteSubmodularCommon("submodular-place", "certified_lazy_greedy_high_coverage", args)
}

func runRemoteSubmodularTightDrill(args []string) {
	runRemoteSubmodularCommon("submodular-tight-drill", "tight_probe_budget_diminishing_returns", args)
}

func runRemoteSubmodularBlindDrill(args []string) {
	runRemoteSubmodularCommon("submodular-blind-drill", "starved_budget_critical_blind_spots", args)
}

func runRemoteSubmodularList(args []string) {
	runRemoteSimpleOrgGet("submodular-list", "/api/v1/submodular-placements", args)
}

// ============================================================================
// Wave 31 Remote CLI Subcommands (MaxPlus TEG, Altman CMDP, CEGAR, MirrorProx)
// ============================================================================

func runRemoteMaxPlusCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "release-dag-tropical-teg-v35", "Tropical Timed Event-Graph pipeline name")
	preset := fs.String("preset", defaultPreset, "Max-Plus TEG preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/maxplus-proofs/analyze", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"pipeline_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMaxPlusAnalyze(args []string) {
	runRemoteMaxPlusCommon("maxplus-analyze", "certified_sub_sla_tropical_pipeline", args)
}

func runRemoteMaxPlusGrazeDrill(args []string) {
	runRemoteMaxPlusCommon("maxplus-graze-drill", "tight_critical_circuit_bottleneck_warn", args)
}

func runRemoteMaxPlusBreachDrill(args []string) {
	runRemoteMaxPlusCommon("maxplus-breach-drill", "violated_positive_feedback_cycle_breach", args)
}

func runRemoteMaxPlusList(args []string) {
	runRemoteSimpleOrgGet("maxplus-list", "/api/v1/maxplus-proofs", args)
}

func runRemoteCMDPCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "host-autoscaler-altman-cmdp-v35", "Altman CMDP policy name")
	preset := fs.String("preset", defaultPreset, "CMDP occupation-measure preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/cmdp-plans/solve", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"server_id":   strings.TrimSpace(*serverID),
		"policy_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCMDPSolve(args []string) {
	runRemoteCMDPCommon("cmdp-solve", "certified_slater_interior_cmdp_policy", args)
}

func runRemoteCMDPMixingDrill(args []string) {
	runRemoteCMDPCommon("cmdp-mixing-drill", "tight_dual_shadow_randomized_boundary", args)
}

func runRemoteCMDPInfeasibleDrill(args []string) {
	runRemoteCMDPCommon("cmdp-infeasible-drill", "infeasible_slater_violation_cmdp_reject", args)
}

func runRemoteCMDPList(args []string) {
	runRemoteSimpleOrgGet("cmdp-list", "/api/v1/cmdp-plans", args)
}

func runRemoteCEGARCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "rbac-epoch-delegation-cegar-v35", "CEGAR transition model name")
	preset := fs.String("preset", defaultPreset, "CEGAR Craig interpolation preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/cegar-proofs/verify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"model_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCEGARVerify(args []string) {
	runRemoteCEGARCommon("cegar-verify", "certified_fenced_epoch_cegar_inductive", args)
}

func runRemoteCEGARDeepDrill(args []string) {
	runRemoteCEGARCommon("cegar-deep-drill", "deep_refinement_slow_convergence_warn", args)
}

func runRemoteCEGARAttackDrill(args []string) {
	runRemoteCEGARCommon("cegar-attack-drill", "real_privilege_escalation_counterexample", args)
}

func runRemoteCEGARList(args []string) {
	runRemoteSimpleOrgGet("cegar-list", "/api/v1/cegar-proofs", args)
}

func runRemoteMirrorProxCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "anycast-multipath-kl-mirrorprox-v35", "Mirror-Prox routing mesh name")
	preset := fs.String("preset", defaultPreset, "Mirror-Prox KL-simplex preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/mirrorprox-plans/optimize", map[string]any{
		"org_id":    strings.TrimSpace(*orgID),
		"mesh_name": strings.TrimSpace(*name),
		"preset":    strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMirrorProxOptimize(args []string) {
	runRemoteMirrorProxCommon("mirrorprox-optimize", "certified_kl_simplex_minimax_equilibrium", args)
}

func runRemoteMirrorProxGrazeDrill(args []string) {
	runRemoteMirrorProxCommon("mirrorprox-graze-drill", "high_skew_slow_duality_gap_graze", args)
}

func runRemoteMirrorProxBreachDrill(args []string) {
	runRemoteMirrorProxCommon("mirrorprox-breach-drill", "jammed_cutset_minimax_sla_breach", args)
}

func runRemoteMirrorProxList(args []string) {
	runRemoteSimpleOrgGet("mirrorprox-list", "/api/v1/mirrorprox-plans", args)
}

// ============================================================================
// Wave 32 Remote CLI Commands (DriftPenalty, ParityGame, CFRRegret, SDFDataflow)
// ============================================================================

func runRemoteDriftPenaltyCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "lyapunov-drift-penalty-host-v36", "Drift-Plus-Penalty controller name")
	preset := fs.String("preset", defaultPreset, "Drift-Plus-Penalty preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/driftpenalty-plans/evaluate", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"server_id":       strings.TrimSpace(*serverID),
		"controller_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteDriftEvaluate(args []string) {
	runRemoteDriftPenaltyCommon("drift-evaluate", "certified_slater_lyapunov_v_balanced", args)
}

func runRemoteDriftHighVDrill(args []string) {
	runRemoteDriftPenaltyCommon("drift-highv-drill", "high_v_aggressive_cost_backlog_graze", args)
}

func runRemoteDriftUnstableDrill(args []string) {
	runRemoteDriftPenaltyCommon("drift-unstable-drill", "super_capacity_arrival_burst_unstable", args)
}

func runRemoteDriftList(args []string) {
	runRemoteSimpleOrgGet("drift-list", "/api/v1/driftpenalty-plans", args)
}

func runRemoteParityCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "zielonka-rollout-parity-v36", "Parity game controller name")
	preset := fs.String("preset", defaultPreset, "Zielonka parity game preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/paritygame-proofs/synthesize", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"server_id":       strings.TrimSpace(*serverID),
		"controller_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteParitySynthesize(args []string) {
	runRemoteParityCommon("parity-synthesize", "certified_omega_liveness_winning_controller", args)
}

func runRemoteParityDeepDrill(args []string) {
	runRemoteParityCommon("parity-deep-drill", "deep_alternation_recovery_loop_warn", args)
}

func runRemoteParityTrapDrill(args []string) {
	runRemoteParityCommon("parity-trap-drill", "unrealizable_liveness_starvation_env_wins", args)
}

func runRemoteParityList(args []string) {
	runRemoteSimpleOrgGet("parity-list", "/api/v1/paritygame-proofs", args)
}

func runRemoteCFRCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "honeytoken-deception-efg-v36", "CFR+ imperfect-information game name")
	preset := fs.String("preset", defaultPreset, "CFR+ imperfect-information preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/cfrregret-proofs/solve", map[string]any{
		"org_id":    strings.TrimSpace(*orgID),
		"game_name": strings.TrimSpace(*name),
		"preset":    strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCFRSolve(args []string) {
	runRemoteCFRCommon("cfr-solve", "certified_honeytoken_cfr_nash_shield", args)
}

func runRemoteCFRAliasDrill(args []string) {
	runRemoteCFRCommon("cfr-alias-drill", "coarse_signal_aliasing_mixed_bluff_warn", args)
}

func runRemoteCFRBreachDrill(args []string) {
	runRemoteCFRCommon("cfr-breach-drill", "unobservable_blind_pivot_exfiltration_breach", args)
}

func runRemoteCFRList(args []string) {
	runRemoteSimpleOrgGet("cfr-list", "/api/v1/cfrregret-proofs", args)
}

func runRemoteSDFCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "otel-ebpf-sdf-pipeline-v36", "Synchronous Dataflow pipeline name")
	preset := fs.String("preset", defaultPreset, "SDF dataflow preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/sdfdataflow-plans/analyze", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"pipeline_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSDFAnalyze(args []string) {
	runRemoteSDFCommon("sdf-analyze", "certified_consistent_pass_bounded_buffers", args)
}

func runRemoteSDFSwellDrill(args []string) {
	runRemoteSDFCommon("sdf-swell-drill", "high_decimation_ratio_buffer_swell_warn", args)
}

func runRemoteSDFDeadlockDrill(args []string) {
	runRemoteSDFCommon("sdf-deadlock-drill", "inconsistent_or_under_delayed_deadlock_reject", args)
}

func runRemoteSDFList(args []string) {
	runRemoteSimpleOrgGet("sdf-list", "/api/v1/sdfdataflow-plans", args)
}

// ============================================================================
// Wave 33 Remote CLI Commands (MeanPayoff, IntervalODE, Blackwell, ConvexHull)
// ============================================================================

func runRemoteMeanPayoffCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "zwick-paterson-mpg-rollout-v37", "Mean-Payoff Game controller name")
	preset := fs.String("preset", defaultPreset, "Zwick-Paterson mean-payoff preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/meanpayoff-proofs/synthesize", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"server_id":       strings.TrimSpace(*serverID),
		"controller_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMeanPayoffSynthesize(args []string) {
	runRemoteMeanPayoffCommon("meanpayoff-synthesize", "certified_zwick_paterson_throughput_floor", args)
}

func runRemoteMeanPayoffTightDrill(args []string) {
	runRemoteMeanPayoffCommon("meanpayoff-tight-drill", "tight_adversarial_jitter_margin_warn", args)
}

func runRemoteMeanPayoffStarveDrill(args []string) {
	runRemoteMeanPayoffCommon("meanpayoff-starve-drill", "violated_brownout_cycle_sla_starvation", args)
}

func runRemoteMeanPayoffList(args []string) {
	runRemoteSimpleOrgGet("meanpayoff-list", "/api/v1/meanpayoff-proofs", args)
}

func runRemoteIntervalODECommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "lohner-electro-thermal-ode-v37", "Interval ODE model name")
	preset := fs.String("preset", defaultPreset, "Lohner QR Interval ODE preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/intervalode-proofs/verify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"model_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteIntervalODEVerify(args []string) {
	runRemoteIntervalODECommon("intervalode-verify", "certified_lohner_qr_thermal_safe_tube", args)
}

func runRemoteIntervalODEGrazeDrill(args []string) {
	runRemoteIntervalODECommon("intervalode-graze-drill", "high_burst_thermal_enclosure_graze_warn", args)
}

func runRemoteIntervalODEBreachDrill(args []string) {
	runRemoteIntervalODECommon("intervalode-breach-drill", "leakage_runaway_flowpipe_guard_breach", args)
}

func runRemoteIntervalODEList(args []string) {
	runRemoteSimpleOrgGet("intervalode-list", "/api/v1/intervalode-proofs", args)
}

func runRemoteBlackwellCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "blackwell-finops-vector-v37", "Blackwell vector policy name")
	preset := fs.String("preset", defaultPreset, "Blackwell approachability preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/blackwell-plans/steer", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"policy_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBlackwellSteer(args []string) {
	runRemoteBlackwellCommon("blackwell-steer", "certified_blackwell_polytope_interior", args)
}

func runRemoteBlackwellGrazeDrill(args []string) {
	runRemoteBlackwellCommon("blackwell-graze-drill", "tight_polytope_boundary_graze_warn", args)
}

func runRemoteBlackwellInfeasibleDrill(args []string) {
	runRemoteBlackwellCommon("blackwell-infeasible-drill", "unapproachable_halfspace_conflict_reject", args)
}

func runRemoteBlackwellList(args []string) {
	runRemoteSimpleOrgGet("blackwell-list", "/api/v1/blackwell-plans", args)
}

func runRemoteConvexHullCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "quickhull-telemetry-polytope-v37", "3D Quickhull envelope name")
	preset := fs.String("preset", defaultPreset, "Quickhull envelope preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/convexhull-scans/scan", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"envelope_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteConvexHullScan(args []string) {
	runRemoteConvexHullCommon("convexhull-scan", "certified_interior_pareto_hull_envelope", args)
}

func runRemoteConvexHullSkinDrill(args []string) {
	runRemoteConvexHullCommon("convexhull-skin-drill", "facet_skin_boundary_graze_warning", args)
}

func runRemoteConvexHullExcursionDrill(args []string) {
	runRemoteConvexHullCommon("convexhull-excursion-drill", "correlated_excursion_outside_facet_breach", args)
}

func runRemoteConvexHullList(args []string) {
	runRemoteSimpleOrgGet("convexhull-list", "/api/v1/convexhull-scans", args)
}

func runRemoteDantzigCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "dantzig-wolfe-kvm-pack-v38", "Dantzig-Wolfe cluster name")
	preset := fs.String("preset", defaultPreset, "Dantzig-Wolfe column-generation preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/dantzigwolfe-plans/optimize", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"cluster_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteDantzigPack(args []string) {
	runRemoteDantzigCommon("dantzig-pack", "certified_column_gen_irup_optimal", args)
}

func runRemoteDantzigTightDrill(args []string) {
	runRemoteDantzigCommon("dantzig-tight-drill", "tight_fragmentation_near_cap_warn", args)
}

func runRemoteDantzigOverflowDrill(args []string) {
	runRemoteDantzigCommon("dantzig-overflow-drill", "exceeded_fleet_capacity_lower_bound_breach", args)
}

func runRemoteDantzigList(args []string) {
	runRemoteSimpleOrgGet("dantzig-list", "/api/v1/dantzigwolfe-plans", args)
}

func runRemoteAumannCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "aumann-cep-crossconnect-v38", "Aumann CEP fabric name")
	preset := fs.String("preset", defaultPreset, "Aumann correlated equilibrium preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/aumanncep-proofs/coordinate", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"server_id":   strings.TrimSpace(*serverID),
		"fabric_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteAumannCoordinate(args []string) {
	runRemoteAumannCommon("aumann-coordinate", "certified_welfare_optimal_correlated_eq", args)
}

func runRemoteAumannTightDrill(args []string) {
	runRemoteAumannCommon("aumann-tight-drill", "tight_selfish_temptation_boundary_warn", args)
}

func runRemoteAumannBreachDrill(args []string) {
	runRemoteAumannCommon("aumann-breach-drill", "braess_overload_unmediated_sla_breach", args)
}

func runRemoteAumannList(args []string) {
	runRemoteSimpleOrgGet("aumann-list", "/api/v1/aumanncep-proofs", args)
}

func runRemoteKellyCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "kelly-doob-spot-portfolio-v38", "Kelly spot portfolio name")
	preset := fs.String("preset", defaultPreset, "Fractional Kelly Doob supermartingale preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/kellycriterion-plans/allocate", map[string]any{
		"org_id":         strings.TrimSpace(*orgID),
		"portfolio_name": strings.TrimSpace(*name),
		"preset":         strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKellyAllocate(args []string) {
	runRemoteKellyCommon("kelly-allocate", "certified_doob_supermartingale_fractional_kelly", args)
}

func runRemoteKellyDampenDrill(args []string) {
	runRemoteKellyCommon("kelly-dampen-drill", "high_volatility_fractional_dampening_warn", args)
}

func runRemoteKellyRuinDrill(args []string) {
	runRemoteKellyCommon("kelly-ruin-drill", "negative_edge_or_ruin_cap_infeasible", args)
}

func runRemoteKellyList(args []string) {
	runRemoteSimpleOrgGet("kelly-list", "/api/v1/kellycriterion-plans", args)
}

func runRemoteBarycenterCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "sinkhorn-barycenter-p95-v38", "Sinkhorn barycenter metric name")
	preset := fs.String("preset", defaultPreset, "Cuturi Sinkhorn barycenter preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/sinkhornbary-scans/aggregate", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"metric_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBarycenterAggregate(args []string) {
	runRemoteBarycenterCommon("barycenter-aggregate", "certified_coherent_multiregion_barycenter", args)
}

func runRemoteBarycenterSkewDrill(args []string) {
	runRemoteBarycenterCommon("barycenter-skew-drill", "bimodal_regional_skew_dispersion_warn", args)
}

func runRemoteBarycenterBreachDrill(args []string) {
	runRemoteBarycenterCommon("barycenter-breach-drill", "tail_shifted_barycenter_p95_sla_breach", args)
}

func runRemoteBarycenterList(args []string) {
	runRemoteSimpleOrgGet("barycenter-list", "/api/v1/sinkhornbary-scans", args)
}

func runRemoteBranchBoundCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "branchbound-numa-milp-v39", "Branch-and-Bound MILP cluster name")
	preset := fs.String("preset", defaultPreset, "Land-Doig Branch-and-Bound preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/branchbound-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"cluster_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBranchBoundSolve(args []string) {
	runRemoteBranchBoundCommon("branchbound-solve", "certified_zero_gap_anti_affinity_milp", args)
}

func runRemoteBranchBoundSymmetryDrill(args []string) {
	runRemoteBranchBoundCommon("branchbound-symmetry-drill", "fractional_symmetry_deep_tree_warn", args)
}

func runRemoteBranchBoundInfeasibleDrill(args []string) {
	runRemoteBranchBoundCommon("branchbound-infeasible-drill", "infeasible_anti_affinity_pigeonhole_breach", args)
}

func runRemoteBranchBoundList(args []string) {
	runRemoteSimpleOrgGet("branchbound-list", "/api/v1/branchbound-plans", args)
}

func runRemotePontryaginCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "pontryagin-tpbvp-autoscaler-v39", "Pontryagin TPBVP controller name")
	preset := fs.String("preset", defaultPreset, "Pontryagin Maximum Principle preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/pontryagin-proofs/synthesize", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"server_id":       strings.TrimSpace(*serverID),
		"controller_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePontryaginSynthesize(args []string) {
	runRemotePontryaginCommon("pontryagin-synthesize", "certified_pontryagin_prewarm_tpbvp", args)
}

func runRemotePontryaginClampDrill(args []string) {
	runRemotePontryaginCommon("pontryagin-clamp-drill", "saturated_control_clamp_graze_warn", args)
}

func runRemotePontryaginBreachDrill(args []string) {
	runRemotePontryaginCommon("pontryagin-breach-drill", "uncontrollable_surge_queue_sla_breach", args)
}

func runRemotePontryaginList(args []string) {
	runRemoteSimpleOrgGet("pontryagin-list", "/api/v1/pontryagin-proofs", args)
}

func runRemoteSVGDCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "svgd-rkhs-finops-posterior-v39", "SVGD FinOps posterior name")
	preset := fs.String("preset", defaultPreset, "Stein Variational Gradient Descent preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/steinvariational-plans/infer", map[string]any{
		"org_id":         strings.TrimSpace(*orgID),
		"posterior_name": strings.TrimSpace(*name),
		"preset":         strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSVGDInfer(args []string) {
	runRemoteSVGDCommon("svgd-infer", "certified_bimodal_svgd_posterior_safe", args)
}

func runRemoteSVGDBimodalDrill(args []string) {
	runRemoteSVGDCommon("svgd-bimodal-drill", "heavy_secondary_spike_mode_graze_warn", args)
}

func runRemoteSVGDBreachDrill(args []string) {
	runRemoteSVGDCommon("svgd-breach-drill", "contagion_mode_budget_breach", args)
}

func runRemoteSVGDList(args []string) {
	runRemoteSimpleOrgGet("svgd-list", "/api/v1/steinvariational-plans", args)
}

func runRemoteViterbiCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "viterbi-latent-regime-hmm-v39", "Viterbi HMM telemetry stream name")
	preset := fs.String("preset", defaultPreset, "Viterbi HMM latent regime preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/viterbihmm-scans/decode", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"stream_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteViterbiDecode(args []string) {
	runRemoteViterbiCommon("viterbi-decode", "certified_nominal_transient_jitter_filtered", args)
}

func runRemoteViterbiDriftDrill(args []string) {
	runRemoteViterbiCommon("viterbi-drift-drill", "incipient_gc_io_precursor_drift_warn", args)
}

func runRemoteViterbiBrownoutDrill(args []string) {
	runRemoteViterbiCommon("viterbi-brownout-drill", "hidden_cascading_brownout_regime_breach", args)
}

func runRemoteViterbiList(args []string) {
	runRemoteSimpleOrgGet("viterbi-list", "/api/v1/viterbihmm-scans", args)
}

// ============================================================================
// Wave 36 Remote CLI Subcommands (Gittins/Whittle Bandit, Birkhoff-von Neumann, Wald SPRT, Kalman UKF)
// ============================================================================

func runRemoteGittinsCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "gittins-whittle-canary-scheduler-v40", "Gittins/Whittle bandit scheduler name")
	preset := fs.String("preset", defaultPreset, "Gittins/Whittle restless bandit preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/gittinsindex-schedules/schedule", map[string]any{
		"org_id":         strings.TrimSpace(*orgID),
		"server_id":      strings.TrimSpace(*serverID),
		"scheduler_name": strings.TrimSpace(*name),
		"preset":         strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGittinsSchedule(args []string) {
	runRemoteGittinsCommon("gittins-schedule", "certified_gittins_whittle_canary_optimal", args)
}

func runRemoteGittinsContentionDrill(args []string) {
	runRemoteGittinsCommon("gittins-contention-drill", "tight_runner_contention_subsidy_warn", args)
}

func runRemoteGittinsStarvationDrill(args []string) {
	runRemoteGittinsCommon("gittins-starvation-drill", "severe_restless_drift_starvation_breach", args)
}

func runRemoteGittinsList(args []string) {
	runRemoteSimpleOrgGet("gittins-list", "/api/v1/gittinsindex-schedules", args)
}

func runRemoteBirkhoffCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "birkhoff-clos-crossbar-v40", "Birkhoff-von Neumann crossbar switch name")
	preset := fs.String("preset", defaultPreset, "Birkhoff-von Neumann switch preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/birkhoffvon-proofs/decompose", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"server_id":   strings.TrimSpace(*serverID),
		"switch_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBirkhoffDecompose(args []string) {
	runRemoteBirkhoffCommon("birkhoff-decompose", "certified_birkhoff_clos_schedule_exact", args)
}

func runRemoteBirkhoffGuardDrill(args []string) {
	runRemoteBirkhoffCommon("birkhoff-guard-drill", "dense_fragmented_reconfig_guard_warn", args)
}

func runRemoteBirkhoffIncastDrill(args []string) {
	runRemoteBirkhoffCommon("birkhoff-incast-drill", "oversubscribed_incast_port_breach", args)
}

func runRemoteBirkhoffList(args []string) {
	runRemoteSimpleOrgGet("birkhoff-list", "/api/v1/birkhoffvon-proofs", args)
}

func runRemoteWaldCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "wald-sprt-canary-gate-v40", "Wald SPRT canary gate name")
	preset := fs.String("preset", defaultPreset, "Wald Sequential Probability Ratio Test preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/waldsequential-gates/evaluate", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"canary_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteWaldEvaluate(args []string) {
	runRemoteWaldCommon("wald-evaluate", "certified_clean_canary_early_accept", args)
}

func runRemoteWaldDriftDrill(args []string) {
	runRemoteWaldCommon("wald-drift-drill", "borderline_drift_continuation_band_warn", args)
}

func runRemoteWaldHaltDrill(args []string) {
	runRemoteWaldCommon("wald-halt-drill", "degraded_canary_sprt_immediate_halt", args)
}

func runRemoteWaldList(args []string) {
	runRemoteSimpleOrgGet("wald-list", "/api/v1/waldsequential-gates", args)
}

func runRemoteUKFCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "ukf-sigma-finops-estimator-v40", "Unscented Kalman Filter estimator name")
	preset := fs.String("preset", defaultPreset, "Unscented Kalman Filter preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/kalmanukf-plans/estimate", map[string]any{
		"org_id":         strings.TrimSpace(*orgID),
		"estimator_name": strings.TrimSpace(*name),
		"preset":         strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteUKFEstimate(args []string) {
	runRemoteUKFCommon("ukf-estimate", "certified_ukf_nonlinear_sigma_solvent", args)
}

func runRemoteUKFKneeDrill(args []string) {
	runRemoteUKFCommon("ukf-knee-drill", "convex_surge_knee_near_ceiling_warn", args)
}

func runRemoteUKFBreachDrill(args []string) {
	runRemoteUKFCommon("ukf-breach-drill", "runaway_exponential_egress_ceiling_breach", args)
}

func runRemoteUKFList(args []string) {
	runRemoteSimpleOrgGet("ukf-list", "/api/v1/kalmanukf-plans", args)
}

// ============================================================================
// Wave 37 Remote CLI Subcommands (Hungarian Assignment, Lagrangian Dual, Isotonic PAVA, Thompson Sampling)
// ============================================================================

func runRemoteHungarianCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "hungarian-nvlink-assign-v41", "Kuhn-Munkres cluster name")
	preset := fs.String("preset", defaultPreset, "Kuhn-Munkres Hungarian preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/hungarian-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"cluster_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteHungarianSolve(args []string) {
	runRemoteHungarianCommon("hungarian-solve", "certified_hungarian_nvlink_zero_gap", args)
}

func runRemoteHungarianTightDrill(args []string) {
	runRemoteHungarianCommon("hungarian-tight-drill", "tight_failover_sensitivity_near_cap_warn", args)
}

func runRemoteHungarianBreachDrill(args []string) {
	runRemoteHungarianCommon("hungarian-breach-drill", "degraded_socket_cost_budget_breach", args)
}

func runRemoteHungarianList(args []string) {
	runRemoteSimpleOrgGet("hungarian-list", "/api/v1/hungarian-plans", args)
}

func runRemoteLagrangianCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "lagrangian-dual-backbone-v41", "Lagrangian coupled topology name")
	preset := fs.String("preset", defaultPreset, "Lagrangian Dual coupling preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/lagrangiandual-proofs/optimize", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteLagrangianOptimize(args []string) {
	runRemoteLagrangianCommon("lagrangian-optimize", "certified_lagrangian_zero_gap_coupled", args)
}

func runRemoteLagrangianShadowDrill(args []string) {
	runRemoteLagrangianCommon("lagrangian-shadow-drill", "binding_shadow_price_trunk_saturation_warn", args)
}

func runRemoteLagrangianBreachDrill(args []string) {
	runRemoteLagrangianCommon("lagrangian-breach-drill", "infeasible_coupled_trunk_quota_breach", args)
}

func runRemoteLagrangianList(args []string) {
	runRemoteSimpleOrgGet("lagrangian-list", "/api/v1/lagrangiandual-proofs", args)
}

func runRemoteIsotonicCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "isotonic-pava-calibrator-v41", "Isotonic PAVA calibrator name")
	preset := fs.String("preset", defaultPreset, "Pool-Adjacent-Violators isotonic preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/isotonicreg-scans/calibrate", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"calibrator_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteIsotonicCalibrate(args []string) {
	runRemoteIsotonicCommon("isotonic-calibrate", "certified_pava_monotone_calibrated_safe", args)
}

func runRemoteIsotonicTailDrill(args []string) {
	runRemoteIsotonicCommon("isotonic-tail-drill", "steep_tail_bin_escalation_near_cap_warn", args)
}

func runRemoteIsotonicBreachDrill(args []string) {
	runRemoteIsotonicCommon("isotonic-breach-drill", "severe_high_load_incident_regime_breach", args)
}

func runRemoteIsotonicList(args []string) {
	runRemoteSimpleOrgGet("isotonic-list", "/api/v1/isotonicreg-scans", args)
}

func runRemoteThompsonCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "thompson-spot-bandit-v41", "Thompson Sampling spot allocator name")
	preset := fs.String("preset", defaultPreset, "Thompson Sampling spot bandit preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/thompsonsamp-plans/allocate", map[string]any{
		"org_id":         strings.TrimSpace(*orgID),
		"allocator_name": strings.TrimSpace(*name),
		"preset":         strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteThompsonAllocate(args []string) {
	runRemoteThompsonCommon("thompson-allocate", "certified_thompson_conjugate_spot_optimal", args)
}

func runRemoteThompsonVolatileDrill(args []string) {
	runRemoteThompsonCommon("thompson-volatile-drill", "volatile_spot_exploration_near_cap_warn", args)
}

func runRemoteThompsonBreachDrill(args []string) {
	runRemoteThompsonCommon("thompson-breach-drill", "mass_spot_revocation_budget_breach", args)
}

func runRemoteThompsonList(args []string) {
	runRemoteSimpleOrgGet("thompson-list", "/api/v1/thompsonsamp-plans", args)
}

func runRemoteADMMCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "admm-gpu-power-consensus-v42", "ADMM consensus cluster name")
	preset := fs.String("preset", defaultPreset, "ADMM consensus sharing preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/admmconvex-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"cluster_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteADMMSolve(args []string) {
	runRemoteADMMCommon("admm-solve", "certified_admm_consensus_power_optimal", args)
}

func runRemoteADMMThermalDrill(args []string) {
	runRemoteADMMCommon("admm-thermal-drill", "tight_thermal_cap_adaptive_rho_warn", args)
}

func runRemoteADMMBreachDrill(args []string) {
	runRemoteADMMCommon("admm-breach-drill", "infeasible_sla_floor_power_breach", args)
}

func runRemoteADMMList(args []string) {
	runRemoteSimpleOrgGet("admm-list", "/api/v1/admmconvex-plans", args)
}

func runRemoteEdmondsKarpCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "edmondskarp-interaz-mincut-v42", "Edmonds-Karp fabric name")
	preset := fs.String("preset", defaultPreset, "Edmonds-Karp max-flow/min-cut preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/edmondskarp-proofs/certify", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"server_id":   strings.TrimSpace(*serverID),
		"fabric_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteEdmondsKarpCertify(args []string) {
	runRemoteEdmondsKarpCommon("edmondskarp-certify", "certified_maxflow_mincut_fabric_optimal", args)
}

func runRemoteEdmondsKarpBottleneckDrill(args []string) {
	runRemoteEdmondsKarpCommon("edmondskarp-bottleneck-drill", "tight_mincut_n1_bottleneck_warn", args)
}

func runRemoteEdmondsKarpDeficitDrill(args []string) {
	runRemoteEdmondsKarpCommon("edmondskarp-deficit-drill", "severed_backbone_mincut_deficit_breach", args)
}

func runRemoteEdmondsKarpList(args []string) {
	runRemoteSimpleOrgGet("edmondskarp-list", "/api/v1/edmondskarp-proofs", args)
}

func runRemoteBendersCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "benders-stochastic-failover-v42", "Stochastic Benders planner name")
	preset := fs.String("preset", defaultPreset, "Two-stage stochastic Benders preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/bendersdecomp-plans/plan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBendersPlan(args []string) {
	runRemoteBendersCommon("benders-plan", "certified_benders_stochastic_failover_optimal", args)
}

func runRemoteBendersSurgeDrill(args []string) {
	runRemoteBendersCommon("benders-surge-drill", "tight_recourse_surge_near_budget_warn", args)
}

func runRemoteBendersFarkasDrill(args []string) {
	runRemoteBendersCommon("benders-farkas-drill", "farkas_unrecoverable_double_az_outage_breach", args)
}

func runRemoteBendersList(args []string) {
	runRemoteSimpleOrgGet("benders-list", "/api/v1/bendersdecomp-plans", args)
}

func runRemoteDualAvgCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "dualaveraging-egress-commit-v42", "Dual Averaging controller name")
	preset := fs.String("preset", defaultPreset, "Xiao-Nesterov Dual Averaging preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/dualaveraging-plans/optimize", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"controller_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteDualAvgOptimize(args []string) {
	runRemoteDualAvgCommon("dualavg-optimize", "certified_dual_averaging_ergodic_optimal", args)
}

func runRemoteDualAvgHingeDrill(args []string) {
	runRemoteDualAvgCommon("dualavg-hinge-drill", "tight_egress_hinge_kink_near_cap_warn", args)
}

func runRemoteDualAvgBreachDrill(args []string) {
	runRemoteDualAvgCommon("dualavg-breach-drill", "severe_egress_tariff_shock_budget_breach", args)
}

func runRemoteDualAvgList(args []string) {
	runRemoteSimpleOrgGet("dualavg-list", "/api/v1/dualaveraging-plans", args)
}

func runRemoteBellmanFordCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "bellmanford-bgp-clock-mesh-v43", "Bellman-Ford mesh name")
	preset := fs.String("preset", defaultPreset, "Bellman-Ford negative-cycle preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/bellmanford-proofs/detect", map[string]any{
		"org_id":    strings.TrimSpace(*orgID),
		"server_id": strings.TrimSpace(*serverID),
		"mesh_name": strings.TrimSpace(*name),
		"preset":    strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBellmanFordDetect(args []string) {
	runRemoteBellmanFordCommon("bellmanford-detect", "certified_bellmanford_potential_consistent", args)
}

func runRemoteBellmanFordSlackDrill(args []string) {
	runRemoteBellmanFordCommon("bellmanford-slack-drill", "near_zero_cycle_arbitrage_drift_warn", args)
}

func runRemoteBellmanFordCycleDrill(args []string) {
	runRemoteBellmanFordCommon("bellmanford-cycle-drill", "negative_bgp_oscillation_cycle_breach", args)
}

func runRemoteBellmanFordList(args []string) {
	runRemoteSimpleOrgGet("bellmanford-list", "/api/v1/bellmanford-proofs", args)
}

func runRemoteTarjanSCCCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "tarjanscc-rollout-2sat-v43", "Tarjan SCC rollout graph name")
	preset := fs.String("preset", defaultPreset, "Tarjan SCC & 2-SAT preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/tarjanscc-proofs/condense", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"graph_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTarjanSCCCondense(args []string) {
	runRemoteTarjanSCCCommon("tarjanscc-condense", "certified_tarjan_dag_2sat_condensation", args)
}

func runRemoteTarjanSCCLockstepDrill(args []string) {
	runRemoteTarjanSCCCommon("tarjanscc-lockstep-drill", "coupled_tight_entangled_scc_wave_warn", args)
}

func runRemoteTarjanSCCUnsatDrill(args []string) {
	runRemoteTarjanSCCCommon("tarjanscc-unsat-drill", "circular_dependency_2sat_contradiction_breach", args)
}

func runRemoteTarjanSCCList(args []string) {
	runRemoteSimpleOrgGet("tarjanscc-list", "/api/v1/tarjanscc-proofs", args)
}

func runRemoteEllipsoidCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "ellipsoid-host-polytope-v43", "Ellipsoid host envelope name")
	preset := fs.String("preset", defaultPreset, "Khachiyan-Shor ellipsoid preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/ellipsoid-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"envelope_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteEllipsoidCertify(args []string) {
	runRemoteEllipsoidCommon("ellipsoid-certify", "certified_ellipsoid_deep_cut_feasible", args)
}

func runRemoteEllipsoidThinDrill(args []string) {
	runRemoteEllipsoidCommon("ellipsoid-thin-drill", "thin_polytope_razor_margin_warn", args)
}

func runRemoteEllipsoidEmptyDrill(args []string) {
	runRemoteEllipsoidCommon("ellipsoid-empty-drill", "empty_polytope_deep_cut_infeasible_breach", args)
}

func runRemoteEllipsoidList(args []string) {
	runRemoteSimpleOrgGet("ellipsoid-list", "/api/v1/ellipsoid-proofs", args)
}

func runRemoteKaczmarzCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "kaczmarz-hop-tomography-v43", "Kaczmarz tomographer name")
	preset := fs.String("preset", defaultPreset, "Extended Motzkin-Kaczmarz preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/kaczmarz-scans/reconstruct", map[string]any{
		"org_id":           strings.TrimSpace(*orgID),
		"tomographer_name": strings.TrimSpace(*name),
		"preset":           strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKaczmarzReconstruct(args []string) {
	runRemoteKaczmarzCommon("kaczmarz-reconstruct", "certified_kaczmarz_tomography_healthy", args)
}

func runRemoteKaczmarzBottleneckDrill(args []string) {
	runRemoteKaczmarzCommon("kaczmarz-bottleneck-drill", "elevated_hidden_hop_bottleneck_warn", args)
}

func runRemoteKaczmarzGrayDrill(args []string) {
	runRemoteKaczmarzCommon("kaczmarz-gray-drill", "severe_silent_gray_failure_hop_breach", args)
}

func runRemoteKaczmarzList(args []string) {
	runRemoteSimpleOrgGet("kaczmarz-list", "/api/v1/kaczmarz-scans", args)
}

func runRemoteFloydWarshallCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "floydwarshall-tropical-mesh-v44", "Floyd-Warshall closure name")
	preset := fs.String("preset", defaultPreset, "Floyd-Warshall tropical closure preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/floydwarshall-proofs/compute", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"closure_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFloydWarshallCompute(args []string) {
	runRemoteFloydWarshallCommon("floydwarshall-compute", "certified_floyd_warshall_all_pairs_metric", args)
}

func runRemoteFloydWarshallGrazeDrill(args []string) {
	runRemoteFloydWarshallCommon("floydwarshall-graze-drill", "elevated_transitive_diameter_graze_warn", args)
}

func runRemoteFloydWarshallTraceDrill(args []string) {
	runRemoteFloydWarshallCommon("floydwarshall-trace-drill", "tropical_diagonal_negative_trace_breach", args)
}

func runRemoteFloydWarshallList(args []string) {
	runRemoteSimpleOrgGet("floydwarshall-list", "/api/v1/floydwarshall-proofs", args)
}

func runRemoteBoruvkaCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "boruvka-rdma-broadcast-v44", "Boruvka broadcast forest name")
	preset := fs.String("preset", defaultPreset, "Boruvka parallel MST preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/boruvka-proofs/synthesize", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"server_id":   strings.TrimSpace(*serverID),
		"forest_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBoruvkaSynthesize(args []string) {
	runRemoteBoruvkaCommon("boruvka-synthesize", "certified_boruvka_mst_cut_optimal", args)
}

func runRemoteBoruvkaBridgeDrill(args []string) {
	runRemoteBoruvkaCommon("boruvka-bridge-drill", "tight_bridge_reconnection_slack_warn", args)
}

func runRemoteBoruvkaPartitionDrill(args []string) {
	runRemoteBoruvkaCommon("boruvka-partition-drill", "disconnected_partition_spanning_breach", args)
}

func runRemoteBoruvkaList(args []string) {
	runRemoteSimpleOrgGet("boruvka-list", "/api/v1/boruvka-proofs", args)
}

func runRemoteSinkhornKnoppCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "sinkhorn-entropic-traffic-v44", "Sinkhorn-Knopp balancer name")
	preset := fs.String("preset", defaultPreset, "Sinkhorn-Knopp optimal transport preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/sinkhornknopp-plans/balance", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"balancer_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSinkhornKnoppBalance(args []string) {
	runRemoteSinkhornKnoppCommon("sinkhornknopp-balance", "certified_sinkhorn_marginals_balanced", args)
}

func runRemoteSinkhornKnoppSpillDrill(args []string) {
	runRemoteSinkhornKnoppCommon("sinkhornknopp-spill-drill", "cross_region_failover_cost_near_cap_warn", args)
}

func runRemoteSinkhornKnoppHallDrill(args []string) {
	runRemoteSinkhornKnoppCommon("sinkhornknopp-hall-drill", "hall_support_zero_block_infeasible_breach", args)
}

func runRemoteSinkhornKnoppList(args []string) {
	runRemoteSimpleOrgGet("sinkhornknopp-list", "/api/v1/sinkhornknopp-plans", args)
}

func runRemoteGomoryCutCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "gomory-integer-sku-quota-v44", "Gomory cutting-plane solver name")
	preset := fs.String("preset", defaultPreset, "Gomory-Chvatal cutting-plane preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/gomorycut-plans/solve", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"solver_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGomoryCutSolve(args []string) {
	runRemoteGomoryCutCommon("gomorycut-solve", "certified_gomory_integral_optimum", args)
}

func runRemoteGomoryCutGapDrill(args []string) {
	runRemoteGomoryCutCommon("gomorycut-gap-drill", "lumpy_sku_integrality_gap_warn", args)
}

func runRemoteGomoryCutEmptyDrill(args []string) {
	runRemoteGomoryCutCommon("gomorycut-empty-drill", "empty_integer_hull_parity_breach", args)
}

func runRemoteGomoryCutList(args []string) {
	runRemoteSimpleOrgGet("gomorycut-list", "/api/v1/gomorycut-plans", args)
}

func runRemoteAStarCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "astar-geodesic-failover-v45", "A* failover planner name")
	preset := fs.String("preset", defaultPreset, "A* heuristic failover preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/astar-proofs/plan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteAStarPlan(args []string) {
	runRemoteAStarCommon("astar-plan", "certified_astar_admissible_consistent", args)
}

func runRemoteAStarGrazeDrill(args []string) {
	runRemoteAStarCommon("astar-graze-drill", "degraded_shortcut_frontier_graze_warn", args)
}

func runRemoteAStarInconsistentDrill(args []string) {
	runRemoteAStarCommon("astar-inconsistent-drill", "inconsistent_overestimated_heuristic_breach", args)
}

func runRemoteAStarList(args []string) {
	runRemoteSimpleOrgGet("astar-list", "/api/v1/astar-proofs", args)
}

func runRemoteKruskalCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "kruskal-quorum-matroid-v45", "Kruskal matroid name")
	preset := fs.String("preset", defaultPreset, "Kruskal graphic-matroid preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/kruskal-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"matroid_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKruskalCertify(args []string) {
	runRemoteKruskalCommon("kruskal-certify", "certified_kruskal_matroid_basis_optimal", args)
}

func runRemoteKruskalSparseDrill(args []string) {
	runRemoteKruskalCommon("kruskal-sparse-drill", "sparse_cycle_space_redundancy_warn", args)
}

func runRemoteKruskalSplitDrill(args []string) {
	runRemoteKruskalCommon("kruskal-split-drill", "rank_deficient_quorum_split_breach", args)
}

func runRemoteKruskalList(args []string) {
	runRemoteSimpleOrgGet("kruskal-list", "/api/v1/kruskal-proofs", args)
}

func runRemotePCGCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "pcg-krylov-backpressure-v45", "Krylov PCG solver name")
	preset := fs.String("preset", defaultPreset, "Krylov PCG backpressure preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/conjugategrad-scans/solve", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"solver_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePCGSolve(args []string) {
	runRemotePCGCommon("pcg-solve", "certified_pcg_krylov_well_conditioned", args)
}

func runRemotePCGStiffDrill(args []string) {
	runRemotePCGCommon("pcg-stiff-drill", "ill_conditioned_stiff_coupling_warn", args)
}

func runRemotePCGIndefiniteDrill(args []string) {
	runRemotePCGCommon("pcg-indefinite-drill", "indefinite_negative_feedback_curvature_breach", args)
}

func runRemotePCGList(args []string) {
	runRemoteSimpleOrgGet("pcg-list", "/api/v1/conjugategrad-scans", args)
}

func runRemoteKarmarkarCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "karmarkar-central-path-v45", "Karmarkar barrier allocator name")
	preset := fs.String("preset", defaultPreset, "Karmarkar central-path preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/karmarkar-plans/allocate", map[string]any{
		"org_id":         strings.TrimSpace(*orgID),
		"allocator_name": strings.TrimSpace(*name),
		"preset":         strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKarmarkarAllocate(args []string) {
	runRemoteKarmarkarCommon("karmarkar-allocate", "certified_karmarkar_central_path_optimal", args)
}

func runRemoteKarmarkarGrazeDrill(args []string) {
	runRemoteKarmarkarCommon("karmarkar-graze-drill", "tight_barrier_boundary_graze_warn", args)
}

func runRemoteKarmarkarInfeasibleDrill(args []string) {
	runRemoteKarmarkarCommon("karmarkar-infeasible-drill", "infeasible_quota_central_path_breach", args)
}

func runRemoteKarmarkarList(args []string) {
	runRemoteSimpleOrgGet("karmarkar-list", "/api/v1/karmarkar-plans", args)
}

func runRemoteDijkstraCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "dijkstra-arborescence-v46", "Dijkstra arborescence tree name")
	preset := fs.String("preset", defaultPreset, "Dijkstra shortest-path arborescence preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/dijkstra-proofs/certify", map[string]any{
		"org_id":    strings.TrimSpace(*orgID),
		"server_id": strings.TrimSpace(*serverID),
		"tree_name": strings.TrimSpace(*name),
		"preset":    strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteDijkstraCertify(args []string) {
	runRemoteDijkstraCommon("dijkstra-certify", "certified_dijkstra_arborescence_optimal", args)
}

func runRemoteDijkstraGrazeDrill(args []string) {
	runRemoteDijkstraCommon("dijkstra-graze-drill", "transpacific_eccentricity_graze_warn", args)
}

func runRemoteDijkstraNegativeDrill(args []string) {
	runRemoteDijkstraCommon("dijkstra-negative-drill", "negative_credit_or_partition_breach", args)
}

func runRemoteDijkstraList(args []string) {
	runRemoteSimpleOrgGet("dijkstra-list", "/api/v1/dijkstra-proofs", args)
}

func runRemotePrimCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "prim-broadcast-tree-v46", "Prim broadcast MST name")
	preset := fs.String("preset", defaultPreset, "Prim-Jarnik broadcast MST preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/prim-proofs/synthesize", map[string]any{
		"org_id":    strings.TrimSpace(*orgID),
		"server_id": strings.TrimSpace(*serverID),
		"tree_name": strings.TrimSpace(*name),
		"preset":    strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePrimSynthesize(args []string) {
	runRemotePrimCommon("prim-synthesize", "certified_prim_cut_bottleneck_optimal", args)
}

func runRemotePrimCeilingDrill(args []string) {
	runRemotePrimCommon("prim-ceiling-drill", "wan_bottleneck_ceiling_graze_warn", args)
}

func runRemotePrimPartitionDrill(args []string) {
	runRemotePrimCommon("prim-partition-drill", "disconnected_rack_or_bottleneck_breach", args)
}

func runRemotePrimList(args []string) {
	runRemoteSimpleOrgGet("prim-list", "/api/v1/prim-proofs", args)
}

func runRemoteGMRESCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "gmres-arnoldi-drift-v46", "Restarted GMRES(m) solver name")
	preset := fs.String("preset", defaultPreset, "Restarted GMRES(m) Arnoldi preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/gmres-scans/solve", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"solver_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGMRESSolve(args []string) {
	runRemoteGMRESCommon("gmres-solve", "certified_gmres_arnoldi_non_symmetric", args)
}

func runRemoteGMRESRestartDrill(args []string) {
	runRemoteGMRESCommon("gmres-restart-drill", "convective_skew_multi_restart_warn", args)
}

func runRemoteGMRESStagnateDrill(args []string) {
	runRemoteGMRESCommon("gmres-stagnate-drill", "stagnated_indefinite_arnoldi_breach", args)
}

func runRemoteGMRESList(args []string) {
	runRemoteSimpleOrgGet("gmres-list", "/api/v1/gmres-scans", args)
}

func runRemoteFISTACommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "fista-sparse-sku-pruner-v46", "MFISTA sparse SKU optimizer name")
	preset := fs.String("preset", defaultPreset, "MFISTA l1-sparse SKU pruning preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/proximalgrad-plans/prune", map[string]any{
		"org_id":         strings.TrimSpace(*orgID),
		"optimizer_name": strings.TrimSpace(*name),
		"preset":         strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFISTAPrune(args []string) {
	runRemoteFISTACommon("fista-prune", "certified_fista_sparse_pruning_optimal", args)
}

func runRemoteFISTADenseDrill(args []string) {
	runRemoteFISTACommon("fista-dense-drill", "weak_l1_penalty_dense_tail_warn", args)
}

func runRemoteFISTABreachDrill(args []string) {
	runRemoteFISTACommon("fista-breach-drill", "capped_box_shortfall_spend_breach", args)
}

func runRemoteFISTAList(args []string) {
	runRemoteSimpleOrgGet("fista-list", "/api/v1/proximalgrad-plans", args)
}

func runRemoteSimplexCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "simplex-host-placement-v47", "Simplex placement LP name")
	preset := fs.String("preset", defaultPreset, "Two-Phase Revised Simplex preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/simplex-proofs/certify", map[string]any{
		"org_id":         strings.TrimSpace(*orgID),
		"server_id":      strings.TrimSpace(*serverID),
		"placement_name": strings.TrimSpace(*name),
		"preset":         strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSimplexCertify(args []string) {
	runRemoteSimplexCommon("simplex-certify", "certified_simplex_vertex_optimal", args)
}

func runRemoteSimplexDegenerateDrill(args []string) {
	runRemoteSimplexCommon("simplex-degenerate-drill", "bland_degenerate_vertex_stall_warn", args)
}

func runRemoteSimplexFarkasDrill(args []string) {
	runRemoteSimplexCommon("simplex-farkas-drill", "farkas_contradictory_quota_breach", args)
}

func runRemoteSimplexList(args []string) {
	runRemoteSimpleOrgGet("simplex-list", "/api/v1/simplex-proofs", args)
}

func runRemotePageRankCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "pagerank-mesh-centrality-v47", "PageRank service mesh name")
	preset := fs.String("preset", defaultPreset, "PageRank spectral damping preset")
	alpha := fs.Float64("alpha", 0.0, "Optional teleportation damping alpha override in [0.50, 0.98]")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/pagerank-proofs/audit", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"mesh_name":     strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
		"damping_alpha": *alpha,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePageRankAudit(args []string) {
	runRemotePageRankCommon("pagerank-audit", "certified_pagerank_spectral_balanced", args)
}

func runRemotePageRankHubDrill(args []string) {
	runRemotePageRankCommon("pagerank-hub-drill", "concentrated_hub_damping_graze_warn", args)
}

func runRemotePageRankChokepointDrill(args []string) {
	runRemotePageRankCommon("pagerank-chokepoint-drill", "single_point_chokepoint_breach", args)
}

func runRemotePageRankList(args []string) {
	runRemoteSimpleOrgGet("pagerank-list", "/api/v1/pagerank-proofs", args)
}

func runRemoteQRHouseholderCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "rrqr-sensor-pruner-v47", "Householder RRQR analyzer name")
	preset := fs.String("preset", defaultPreset, "Rank-Revealing Householder QR preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/qrhouseholder-scans/factorize", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"analyzer_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteQRHouseholderFactorize(args []string) {
	runRemoteQRHouseholderCommon("qrhouseholder-factorize", "certified_rrqr_full_rank_orthogonal", args)
}

func runRemoteQRHouseholderCollinearDrill(args []string) {
	runRemoteQRHouseholderCommon("qrhouseholder-collinear-drill", "collinear_duplicate_sensors_pruned_warn", args)
}

func runRemoteQRHouseholderCorruptDrill(args []string) {
	runRemoteQRHouseholderCommon("qrhouseholder-corrupt-drill", "ill_conditioned_corrupted_telemetry_breach", args)
}

func runRemoteQRHouseholderList(args []string) {
	runRemoteSimpleOrgGet("qrhouseholder-list", "/api/v1/qrhouseholder-scans", args)
}

func runRemoteNelderMeadCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "nelder-mead-autoscaler-v47", "Nelder-Mead spend tuner name")
	preset := fs.String("preset", defaultPreset, "Nelder-Mead polytope tuner preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/neldermead-plans/tune", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"tuner_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteNelderMeadTune(args []string) {
	runRemoteNelderMeadCommon("neldermead-tune", "certified_nelder_mead_simplex_optimal", args)
}

func runRemoteNelderMeadValleyDrill(args []string) {
	runRemoteNelderMeadCommon("neldermead-valley-drill", "narrow_valley_shrink_or_budget_warn", args)
}

func runRemoteNelderMeadCliffDrill(args []string) {
	runRemoteNelderMeadCommon("neldermead-cliff-drill", "sla_cliff_stagnation_or_budget_breach", args)
}

func runRemoteNelderMeadList(args []string) {
	runRemoteSimpleOrgGet("neldermead-list", "/api/v1/neldermead-plans", args)
}

func runRemoteCholeskyCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "cholesky-numa-stiffness-v48", "Cholesky Gramian matrix name")
	preset := fs.String("preset", defaultPreset, "Banachiewicz-Cholesky & Sylvester inertia preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/cholesky-proofs/certify", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"server_id":   strings.TrimSpace(*serverID),
		"matrix_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCholeskyCertify(args []string) {
	runRemoteCholeskyCommon("cholesky-certify", "certified_cholesky_spd_inertia_positive", args)
}

func runRemoteCholeskyKappaDrill(args []string) {
	runRemoteCholeskyCommon("cholesky-kappa-drill", "near_semidefinite_high_kappa_warn", args)
}

func runRemoteCholeskyIndefiniteDrill(args []string) {
	runRemoteCholeskyCommon("cholesky-indefinite-drill", "indefinite_saddle_inertia_breach", args)
}

func runRemoteCholeskyList(args []string) {
	runRemoteSimpleOrgGet("cholesky-list", "/api/v1/cholesky-proofs", args)
}

func runRemoteFordFulkersonCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "gabow-scaling-wan-v48", "Gabow scaling backbone network name")
	preset := fs.String("preset", defaultPreset, "Gabow Delta-scaling max-flow preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/fordfulkerson-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"network_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFordFulkersonCertify(args []string) {
	runRemoteFordFulkersonCommon("fordfulkerson-certify", "certified_scaling_maxflow_surplus", args)
}

func runRemoteFordFulkersonHeadroomDrill(args []string) {
	runRemoteFordFulkersonCommon("fordfulkerson-headroom-drill", "tight_mincut_headroom_warn", args)
}

func runRemoteFordFulkersonDeficitDrill(args []string) {
	runRemoteFordFulkersonCommon("fordfulkerson-deficit-drill", "severed_cutset_deficit_breach", args)
}

func runRemoteFordFulkersonList(args []string) {
	runRemoteSimpleOrgGet("fordfulkerson-list", "/api/v1/fordfulkerson-proofs", args)
}

func runRemoteLevinsonCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "levinson-toeplitz-ar-v48", "Levinson-Durbin scanner name")
	preset := fs.String("preset", defaultPreset, "Levinson-Durbin Toeplitz AR(p) preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/levinson-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteLevinsonScan(args []string) {
	runRemoteLevinsonCommon("levinson-scan", "certified_levinson_schur_minimum_phase", args)
}

func runRemoteLevinsonRingDrill(args []string) {
	runRemoteLevinsonCommon("levinson-ring-drill", "near_unit_circle_persistent_ring_warn", args)
}

func runRemoteLevinsonUnstableDrill(args []string) {
	runRemoteLevinsonCommon("levinson-unstable-drill", "non_pd_toeplitz_schur_unstable_breach", args)
}

func runRemoteLevinsonList(args []string) {
	runRemoteSimpleOrgGet("levinson-list", "/api/v1/levinson-scans", args)
}

func runRemoteSubgradientCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "polyak-subgradient-spend-v48", "Polyak subgradient optimizer name")
	preset := fs.String("preset", defaultPreset, "Polyak subgradient nonsmooth spend preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/subgradient-plans/optimize", map[string]any{
		"org_id":         strings.TrimSpace(*orgID),
		"optimizer_name": strings.TrimSpace(*name),
		"preset":         strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSubgradientOptimize(args []string) {
	runRemoteSubgradientCommon("subgradient-optimize", "certified_polyak_subgradient_optimal", args)
}

func runRemoteSubgradientKinkDrill(args []string) {
	runRemoteSubgradientCommon("subgradient-kink-drill", "kink_zigzag_tight_cap_warn", args)
}

func runRemoteSubgradientBreachDrill(args []string) {
	runRemoteSubgradientCommon("subgradient-breach-drill", "surge_surcharge_cap_breach", args)
}

func runRemoteSubgradientList(args []string) {
	runRemoteSimpleOrgGet("subgradient-list", "/api/v1/subgradient-plans", args)
}

func runRemoteEdmondsBlossomCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "edmonds-blossom-rdma-v49", "Edmonds blossom cluster name")
	preset := fs.String("preset", defaultPreset, "Edmonds shrinking-blossom & Tutte-Berge preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/edmondsblossom-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"cluster_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteEdmondsBlossomCertify(args []string) {
	runRemoteEdmondsBlossomCommon("edmondsblossom-certify", "certified_blossom_perfect_failover_paired", args)
}

func runRemoteEdmondsBlossomExposedDrill(args []string) {
	runRemoteEdmondsBlossomCommon("edmondsblossom-exposed-drill", "odd_blossom_single_exposed_warn", args)
}

func runRemoteEdmondsBlossomDeficiencyDrill(args []string) {
	runRemoteEdmondsBlossomCommon("edmondsblossom-deficiency-drill", "tutte_deficiency_quorum_breach", args)
}

func runRemoteEdmondsBlossomList(args []string) {
	runRemoteSimpleOrgGet("edmondsblossom-list", "/api/v1/edmondsblossom-proofs", args)
}

func runRemoteJohnsonsAPSPCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "johnson-apsp-peering-v49", "Johnson APSP topology name")
	preset := fs.String("preset", defaultPreset, "Johnson potential-reweighted APSP preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/johnsonsapsp-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteJohnsonsAPSPCertify(args []string) {
	runRemoteJohnsonsAPSPCommon("johnsonsapsp-certify", "certified_johnson_apsp_potential_balanced", args)
}

func runRemoteJohnsonsAPSPDetourDrill(args []string) {
	runRemoteJohnsonsAPSPCommon("johnsonsapsp-detour-drill", "rebate_detour_diameter_graze_warn", args)
}

func runRemoteJohnsonsAPSPCycleDrill(args []string) {
	runRemoteJohnsonsAPSPCommon("johnsonsapsp-cycle-drill", "negative_rebate_cycle_or_partition_breach", args)
}

func runRemoteJohnsonsAPSPList(args []string) {
	runRemoteSimpleOrgGet("johnsonsapsp-list", "/api/v1/johnsonsapsp-proofs", args)
}

func runRemoteMINRESCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "minres-kkt-saddle-v49", "Paige-Saunders MINRES scanner name")
	preset := fs.String("preset", defaultPreset, "Paige-Saunders MINRES symmetric indefinite preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/minres-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMINRESScan(args []string) {
	runRemoteMINRESCommon("minres-scan", "certified_minres_indefinite_saddle_converged", args)
}

func runRemoteMINRESKappaDrill(args []string) {
	runRemoteMINRESCommon("minres-kappa-drill", "ill_conditioned_saddle_slow_lanczos_warn", args)
}

func runRemoteMINRESSingularDrill(args []string) {
	runRemoteMINRESCommon("minres-singular-drill", "rank_deficient_nullspace_inconsistent_breach", args)
}

func runRemoteMINRESList(args []string) {
	runRemoteSimpleOrgGet("minres-list", "/api/v1/minres-scans", args)
}

func runRemoteBrentCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "brent-parabolic-equilibrium-v49", "Brent equilibrium solver name")
	preset := fs.String("preset", defaultPreset, "Brent parabolic-golden & Dekker-Brent preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/brent-plans/solve", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"solver_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBrentSolve(args []string) {
	runRemoteBrentCommon("brent-solve", "certified_brent_parabolic_equilibrium_optimal", args)
}

func runRemoteBrentCuspDrill(args []string) {
	runRemoteBrentCommon("brent-cusp-drill", "cusp_golden_fallback_tight_budget_warn", args)
}

func runRemoteBrentSurgeDrill(args []string) {
	runRemoteBrentCommon("brent-surge-drill", "surge_tariff_unbracketed_or_cap_breach", args)
}

func runRemoteBrentList(args []string) {
	runRemoteSimpleOrgGet("brent-list", "/api/v1/brent-plans", args)
}

func runRemoteKuhnMunkresCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "kuhn-munkres-numa-bijection-v50", "Kuhn-Munkres assignment name")
	preset := fs.String("preset", defaultPreset, "Kuhn-Munkres primal-dual assignment preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/kuhnmunkres-proofs/certify", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"server_id":       strings.TrimSpace(*serverID),
		"assignment_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKuhnMunkresCertify(args []string) {
	runRemoteKuhnMunkresCommon("kuhnmunkres-certify", "certified_kuhn_munkres_numa_bijection_optimal", args)
}

func runRemoteKuhnMunkresDegenerateDrill(args []string) {
	runRemoteKuhnMunkresCommon("kuhnmunkres-degenerate-drill", "near_degenerate_tight_ceiling_assignment_warn", args)
}

func runRemoteKuhnMunkresForbiddenDrill(args []string) {
	runRemoteKuhnMunkresCommon("kuhnmunkres-forbidden-drill", "forbidden_affinity_or_ceiling_breach", args)
}

func runRemoteKuhnMunkresList(args []string) {
	runRemoteSimpleOrgGet("kuhnmunkres-list", "/api/v1/kuhnmunkres-proofs", args)
}

func runRemoteGrahamScanCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "graham-pareto-peering-v50", "Graham Scan envelope name")
	preset := fs.String("preset", defaultPreset, "Graham Scan convex hull & Pareto preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/grahamscan-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"envelope_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGrahamScanCertify(args []string) {
	runRemoteGrahamScanCommon("grahamscan-certify", "certified_graham_hull_pareto_envelope_safe", args)
}

func runRemoteGrahamScanCollinearDrill(args []string) {
	runRemoteGrahamScanCommon("grahamscan-collinear-drill", "collinear_boundary_tight_pareto_warn", args)
}

func runRemoteGrahamScanDegenerateDrill(args []string) {
	runRemoteGrahamScanCommon("grahamscan-degenerate-drill", "degenerate_collinear_or_sla_envelope_breach", args)
}

func runRemoteGrahamScanList(args []string) {
	runRemoteSimpleOrgGet("grahamscan-list", "/api/v1/grahamscan-proofs", args)
}

func runRemoteConjugateResidualCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "conjugate-residual-indefinite-v50", "Conjugate Residual scanner name")
	preset := fs.String("preset", defaultPreset, "Stiefel-Hestenes Conjugate Residual preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/conjugateresidual-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteConjugateResidualScan(args []string) {
	runRemoteConjugateResidualCommon("conjugateresidual-scan", "certified_cr_indefinite_conservation_converged", args)
}

func runRemoteConjugateResidualKappaDrill(args []string) {
	runRemoteConjugateResidualCommon("conjugateresidual-kappa-drill", "ill_conditioned_indefinite_high_kappa_warn", args)
}

func runRemoteConjugateResidualSingularDrill(args []string) {
	runRemoteConjugateResidualCommon("conjugateresidual-singular-drill", "singular_nullspace_or_isotropic_breakdown_breach", args)
}

func runRemoteConjugateResidualList(args []string) {
	runRemoteSimpleOrgGet("conjugateresidual-list", "/api/v1/conjugateresidual-scans", args)
}

func runRemoteFrankWolfeLPCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "frank-wolfe-portfolio-v50", "Frank-Wolfe portfolio solver name")
	preset := fs.String("preset", defaultPreset, "Away-Step Frank-Wolfe conditional gradient preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/frankwolfelp-plans/solve", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"solver_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFrankWolfeLPSolve(args []string) {
	runRemoteFrankWolfeLPCommon("frankwolfelp-solve", "certified_frank_wolfe_polytope_optimal", args)
}

func runRemoteFrankWolfeLPFacetDrill(args []string) {
	runRemoteFrankWolfeLPCommon("frankwolfelp-facet-drill", "tight_facet_away_steps_budget_warn", args)
}

func runRemoteFrankWolfeLPSurgeDrill(args []string) {
	runRemoteFrankWolfeLPCommon("frankwolfelp-surge-drill", "surge_tariff_or_infeasible_polytope_breach", args)
}

func runRemoteFrankWolfeLPList(args []string) {
	runRemoteSimpleOrgGet("frankwolfelp-list", "/api/v1/frankwolfelp-plans", args)
}

func runRemoteTarjanBridgeCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "tarjan-biconnected-rdma-v51", "Tarjan bridge fabric name")
	preset := fs.String("preset", defaultPreset, "Tarjan lowlink SPOF & bridge preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/tarjanbridge-proofs/certify", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"server_id":   strings.TrimSpace(*serverID),
		"fabric_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTarjanBridgeCertify(args []string) {
	runRemoteTarjanBridgeCommon("tarjanbridge-certify", "certified_biconnected_zero_spof_fabric", args)
}

func runRemoteTarjanBridgeLeafDrill(args []string) {
	runRemoteTarjanBridgeCommon("tarjanbridge-leaf-drill", "leaf_tether_single_articulation_warn", args)
}

func runRemoteTarjanBridgeIsthmusDrill(args []string) {
	runRemoteTarjanBridgeCommon("tarjanbridge-isthmus-drill", "spine_isthmus_split_or_partition_breach", args)
}

func runRemoteTarjanBridgeList(args []string) {
	runRemoteSimpleOrgGet("tarjanbridge-list", "/api/v1/tarjanbridge-proofs", args)
}

func runRemoteKargerMinCutCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "stoer-karger-backbone-v51", "Global min-cut peering mesh name")
	preset := fs.String("preset", defaultPreset, "Stoer-Wagner + Karger-Stein global min-cut preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/kargermincut-proofs/certify", map[string]any{
		"org_id":    strings.TrimSpace(*orgID),
		"server_id": strings.TrimSpace(*serverID),
		"mesh_name": strings.TrimSpace(*name),
		"preset":    strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKargerMinCutCertify(args []string) {
	runRemoteKargerMinCutCommon("kargermincut-certify", "certified_stoer_wagner_backbone_mincut_safe", args)
}

func runRemoteKargerMinCutBottleneckDrill(args []string) {
	runRemoteKargerMinCutCommon("kargermincut-bottleneck-drill", "narrow_bisection_bottleneck_near_floor_warn", args)
}

func runRemoteKargerMinCutBreachDrill(args []string) {
	runRemoteKargerMinCutCommon("kargermincut-breach-drill", "thin_transatlantic_cut_floor_breach", args)
}

func runRemoteKargerMinCutList(args []string) {
	runRemoteSimpleOrgGet("kargermincut-list", "/api/v1/kargermincut-proofs", args)
}

func runRemoteSYMMLQCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "symmlq-lanczos-lq-v51", "Paige-Saunders SYMMLQ scanner name")
	preset := fs.String("preset", defaultPreset, "Paige-Saunders SYMMLQ symmetric indefinite preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/symmlq-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSYMMLQScan(args []string) {
	runRemoteSYMMLQCommon("symmlq-scan", "certified_symmlq_indefinite_lanczos_converged", args)
}

func runRemoteSYMMLQPivotDrill(args []string) {
	runRemoteSYMMLQCommon("symmlq-pivot-drill", "near_zero_lanczos_pivot_high_kappa_warn", args)
}

func runRemoteSYMMLQSingularDrill(args []string) {
	runRemoteSYMMLQCommon("symmlq-singular-drill", "singular_indefinite_kernel_inconsistent_breach", args)
}

func runRemoteSYMMLQList(args []string) {
	runRemoteSimpleOrgGet("symmlq-list", "/api/v1/symmlq-scans", args)
}

func runRemoteGoldenSectionCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "golden-fibonacci-tariff-v51", "Golden-Section & Fibonacci solver name")
	preset := fs.String("preset", defaultPreset, "phi-Golden-Section & Kiefer-Fibonacci preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/goldensection-plans/solve", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"solver_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGoldenSectionSolve(args []string) {
	runRemoteGoldenSectionCommon("goldensection-solve", "certified_golden_fibonacci_unimodal_optimal", args)
}

func runRemoteGoldenSectionKinkDrill(args []string) {
	runRemoteGoldenSectionCommon("goldensection-kink-drill", "sharp_kink_tight_budget_ceiling_warn", args)
}

func runRemoteGoldenSectionSurgeDrill(args []string) {
	runRemoteGoldenSectionCommon("goldensection-surge-drill", "surge_floor_tariff_cap_breach", args)
}

func runRemoteGoldenSectionList(args []string) {
	runRemoteSimpleOrgGet("goldensection-list", "/api/v1/goldensection-plans", args)
}

func runRemoteKosarajuSCCCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "kosaraju-boot-dag-v52", "Kosaraju-Sharir service dependency graph name")
	preset := fs.String("preset", defaultPreset, "Kosaraju-Sharir two-pass SCC & condensation DAG preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/kosarajuscc-proofs/certify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"graph_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKosarajuSCCCertify(args []string) {
	runRemoteKosarajuSCCCommon("kosarajuscc-certify", "certified_kosaraju_acyclic_boot_dag", args)
}

func runRemoteKosarajuSCCTwinDrill(args []string) {
	runRemoteKosarajuSCCCommon("kosarajuscc-twin-drill", "coupled_twin_scc_deep_chain_warn", args)
}

func runRemoteKosarajuSCCDeadlockDrill(args []string) {
	runRemoteKosarajuSCCCommon("kosarajuscc-deadlock-drill", "deadlock_multi_service_cycle_breach", args)
}

func runRemoteKosarajuSCCList(args []string) {
	runRemoteSimpleOrgGet("kosarajuscc-list", "/api/v1/kosarajuscc-proofs", args)
}

func runRemoteJarvisMarchCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "jarvis-giftwrap-peering-v52", "Jarvis March peering telemetry cloud name")
	preset := fs.String("preset", defaultPreset, "Jarvis March O(nh) gift-wrapping preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/jarvismarch-proofs/certify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"cloud_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteJarvisMarchCertify(args []string) {
	runRemoteJarvisMarchCommon("jarvismarch-certify", "certified_jarvis_giftwrap_compact_cloud", args)
}

func runRemoteJarvisMarchFlareDrill(args []string) {
	runRemoteJarvisMarchCommon("jarvismarch-flare-drill", "outlier_flare_near_sla_boundary_warn", args)
}

func runRemoteJarvisMarchSpikeDrill(args []string) {
	runRemoteJarvisMarchCommon("jarvismarch-spike-drill", "extreme_jitter_spike_or_degenerate_breach", args)
}

func runRemoteJarvisMarchList(args []string) {
	runRemoteSimpleOrgGet("jarvismarch-list", "/api/v1/jarvismarch-proofs", args)
}

func runRemoteTFQMRCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "tfqmr-advection-drift-v52", "Freund TFQMR scanner name")
	preset := fs.String("preset", defaultPreset, "Freund TFQMR non-symmetric drift preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/tfqmr-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTFQMRScan(args []string) {
	runRemoteTFQMRCommon("tfqmr-scan", "certified_tfqmr_nonsymmetric_advection_converged", args)
}

func runRemoteTFQMRPecletDrill(args []string) {
	runRemoteTFQMRCommon("tfqmr-peclet-drill", "strong_peclet_skew_drift_high_steps_warn", args)
}

func runRemoteTFQMRSingularDrill(args []string) {
	runRemoteTFQMRCommon("tfqmr-singular-drill", "singular_drift_or_shadow_breakdown_breach", args)
}

func runRemoteTFQMRList(args []string) {
	runRemoteSimpleOrgGet("tfqmr-list", "/api/v1/tfqmr-scans", args)
}

func runRemoteShubertPiyavskiiCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "shubert-piyavskii-global-v52", "Shubert-Piyavskii global Lipschitz solver name")
	preset := fs.String("preset", defaultPreset, "Shubert-Piyavskii sawtooth minorant preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/shubertpiyavskii-plans/solve", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"solver_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteShubertPiyavskiiSolve(args []string) {
	runRemoteShubertPiyavskiiCommon("shubertpiyavskii-solve", "certified_shubert_global_multimodal_optimal", args)
}

func runRemoteShubertPiyavskiiOscillationDrill(args []string) {
	runRemoteShubertPiyavskiiCommon("shubertpiyavskii-oscillation-drill", "high_lipschitz_oscillation_tight_cap_warn", args)
}

func runRemoteShubertPiyavskiiSurgeDrill(args []string) {
	runRemoteShubertPiyavskiiCommon("shubertpiyavskii-surge-drill", "nonconvex_floor_budget_breach", args)
}

func runRemoteShubertPiyavskiiList(args []string) {
	runRemoteSimpleOrgGet("shubertpiyavskii-list", "/api/v1/shubertpiyavskii-plans", args)
}

func runRemoteEdmondsBranchingCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "edmonds-arborescence-v53", "Chu-Liu / Edmonds arborescence mesh name")
	preset := fs.String("preset", defaultPreset, "Chu-Liu / Edmonds directed arborescence preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/edmondsbranching-proofs/certify", map[string]any{
		"org_id":    strings.TrimSpace(*orgID),
		"server_id": strings.TrimSpace(*serverID),
		"mesh_name": strings.TrimSpace(*name),
		"preset":    strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteEdmondsBranchingCertify(args []string) {
	runRemoteEdmondsBranchingCommon("edmondsbranching-certify", "certified_edmonds_arborescence_cycle_contracted", args)
}

func runRemoteEdmondsBranchingCycleDrill(args []string) {
	runRemoteEdmondsBranchingCommon("edmondsbranching-cycle-drill", "nested_cycle_contraction_near_cap_warn", args)
}

func runRemoteEdmondsBranchingBreachDrill(args []string) {
	runRemoteEdmondsBranchingCommon("edmondsbranching-breach-drill", "disconnected_quorum_or_cost_breach", args)
}

func runRemoteEdmondsBranchingList(args []string) {
	runRemoteSimpleOrgGet("edmondsbranching-list", "/api/v1/edmondsbranching-proofs", args)
}

func runRemoteMonotoneChainCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "monotone-chain-peering-v53", "Andrew Monotone Chain peering cloud name")
	preset := fs.String("preset", defaultPreset, "Andrew O(n log n) Monotone Chain preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/monotonechain-proofs/certify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"cloud_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMonotoneChainCertify(args []string) {
	runRemoteMonotoneChainCommon("monotonechain-certify", "certified_monotone_chain_bichain_safe", args)
}

func runRemoteMonotoneChainRidgeDrill(args []string) {
	runRemoteMonotoneChainCommon("monotonechain-ridge-drill", "upper_pareto_ridge_near_sla_cap_warn", args)
}

func runRemoteMonotoneChainBreachDrill(args []string) {
	runRemoteMonotoneChainCommon("monotonechain-breach-drill", "monotone_support_cone_sla_breach", args)
}

func runRemoteMonotoneChainList(args []string) {
	runRemoteSimpleOrgGet("monotonechain-list", "/api/v1/monotonechain-proofs", args)
}

func runRemoteCGSCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "cgs-poly-squared-v53", "Sonneveld CGS scanner name")
	preset := fs.String("preset", defaultPreset, "Sonneveld CGS polynomial-squaring preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/cgs-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCGSScan(args []string) {
	runRemoteCGSCommon("cgs-scan", "certified_cgs_polynomial_squared_converged", args)
}

func runRemoteCGSSpikeDrill(args []string) {
	runRemoteCGSCommon("cgs-spike-drill", "nonnormal_transient_spike_overshoot_warn", args)
}

func runRemoteCGSSingularDrill(args []string) {
	runRemoteCGSCommon("cgs-singular-drill", "orthogonal_shadow_breakdown_or_singular_breach", args)
}

func runRemoteCGSList(args []string) {
	runRemoteSimpleOrgGet("cgs-list", "/api/v1/cgs-scans", args)
}

func runRemoteMullerRootCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "muller-parabolic-tariff-v53", "Muller quadratic parabolic solver name")
	preset := fs.String("preset", defaultPreset, "Muller three-point parabolic interpolation preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/mullerroot-plans/solve", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"solver_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMullerRootSolve(args []string) {
	runRemoteMullerRootCommon("mullerroot-solve", "certified_muller_parabolic_superlinear_optimal", args)
}

func runRemoteMullerRootSteepDrill(args []string) {
	runRemoteMullerRootCommon("mullerroot-steep-drill", "steep_hyperbolic_curvature_near_cap_warn", args)
}

func runRemoteMullerRootSurgeDrill(args []string) {
	runRemoteMullerRootCommon("mullerroot-surge-drill", "unbracketed_drift_or_budget_cap_breach", args)
}

func runRemoteMullerRootList(args []string) {
	runRemoteSimpleOrgGet("mullerroot-list", "/api/v1/mullerroot-plans", args)
}

func runRemoteGabowSCCCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "gabow-twostack-scc-v54", "Gabow path-based supervision graph name")
	preset := fs.String("preset", defaultPreset, "Gabow two-stack SCC & condensation preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/gabowscc-proofs/certify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"graph_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGabowSCCCertify(args []string) {
	runRemoteGabowSCCCommon("gabowscc-certify", "certified_gabow_twostack_acyclic_dag", args)
}

func runRemoteGabowSCCSpineDrill(args []string) {
	runRemoteGabowSCCCommon("gabowscc-spine-drill", "merged_boundary_spine_coupled_scc_warn", args)
}

func runRemoteGabowSCCLivelockDrill(args []string) {
	runRemoteGabowSCCCommon("gabowscc-livelock-drill", "multi_daemon_livelock_ring_breach", args)
}

func runRemoteGabowSCCList(args []string) {
	runRemoteSimpleOrgGet("gabowscc-list", "/api/v1/gabowscc-proofs", args)
}

func runRemoteChanHullCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "chan-subhull-peering-v54", "Chan O(n log h) peering cloud name")
	preset := fs.String("preset", defaultPreset, "Timothy Chan O(n log h) shattered-subhull preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/chanhull-proofs/certify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"cloud_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteChanHullCertify(args []string) {
	runRemoteChanHullCommon("chanhull-certify", "certified_chan_shattered_subhull_safe", args)
}

func runRemoteChanHullFlareDrill(args []string) {
	runRemoteChanHullCommon("chanhull-flare-drill", "subhull_tangent_flare_near_sla_warn", args)
}

func runRemoteChanHullBurstDrill(args []string) {
	runRemoteChanHullCommon("chanhull-burst-drill", "chan_outlier_burst_sla_breach", args)
}

func runRemoteChanHullList(args []string) {
	runRemoteSimpleOrgGet("chanhull-list", "/api/v1/chanhull-proofs", args)
}

func runRemoteQMRCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "qmr-bilanczos-v54", "Freund-Nachtigal QMR scanner name")
	preset := fs.String("preset", defaultPreset, "Freund-Nachtigal two-sided Bi-Lanczos QMR preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/qmr-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteQMRScan(args []string) {
	runRemoteQMRCommon("qmr-scan", "certified_qmr_bilanczos_quasiminimal_converged", args)
}

func runRemoteQMRSkewDrill(args []string) {
	runRemoteQMRCommon("qmr-skew-drill", "near_serious_breakdown_skew_bilanczos_warn", args)
}

func runRemoteQMRBreakdownDrill(args []string) {
	runRemoteQMRCommon("qmr-breakdown-drill", "lanczos_shadow_orthogonality_breakdown_breach", args)
}

func runRemoteQMRList(args []string) {
	runRemoteSimpleOrgGet("qmr-list", "/api/v1/qmr-scans", args)
}

func runRemoteHalleyRootCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "halley-cubic-tariff-v54", "Halley cubic-order solver name")
	preset := fs.String("preset", defaultPreset, "Halley cubic-order rational tariff preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/halleyroot-plans/solve", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"solver_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteHalleyRootSolve(args []string) {
	runRemoteHalleyRootCommon("halleyroot-solve", "certified_halley_cubic_rational_optimal", args)
}

func runRemoteHalleyRootJerkDrill(args []string) {
	runRemoteHalleyRootCommon("halleyroot-jerk-drill", "high_jerk_third_deriv_ceiling_warn", args)
}

func runRemoteHalleyRootSurgeDrill(args []string) {
	runRemoteHalleyRootCommon("halleyroot-surge-drill", "surge_cliff_or_denominator_stall_breach", args)
}

func runRemoteHalleyRootList(args []string) {
	runRemoteSimpleOrgGet("halleyroot-list", "/api/v1/halleyroot-plans", args)
}

// ============================================================================
// Wave 51 Remote CLI Subcommands (TarjanLCA, KirkpatrickSeidel, IDRS, RidderRoot)
// ============================================================================

func runRemoteTarjanLCACommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "tarjan-offline-lca-v55", "Tarjan offline LCA supervision tree name")
	preset := fs.String("preset", defaultPreset, "Tarjan offline Union-Find LCA preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/tarjanlca-proofs/certify", map[string]any{
		"org_id":    strings.TrimSpace(*orgID),
		"server_id": strings.TrimSpace(*serverID),
		"tree_name": strings.TrimSpace(*name),
		"preset":    strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTarjanLCACertify(args []string) {
	runRemoteTarjanLCACommon("tarjanlca-certify", "certified_tarjan_offline_lca_blast_contained", args)
}

func runRemoteTarjanLCAHubDrill(args []string) {
	runRemoteTarjanLCACommon("tarjanlca-hub-drill", "shallow_hub_blast_near_cap_warn", args)
}

func runRemoteTarjanLCARootDrill(args []string) {
	runRemoteTarjanLCACommon("tarjanlca-root-drill", "root_supervisor_blast_escalation_breach", args)
}

func runRemoteTarjanLCAList(args []string) {
	runRemoteSimpleOrgGet("tarjanlca-list", "/api/v1/tarjanlca-proofs", args)
}

func runRemoteKirkpatrickSeidelCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "ks-marriage-bridge-v55", "Kirkpatrick-Seidel peering cloud name")
	preset := fs.String("preset", defaultPreset, "Kirkpatrick-Seidel O(n log h) bridge hull preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/kirkpatrickseidel-proofs/certify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"cloud_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKirkpatrickSeidelCertify(args []string) {
	runRemoteKirkpatrickSeidelCommon("kirkpatrickseidel-certify", "certified_kirkpatrick_seidel_bridge_safe", args)
}

func runRemoteKirkpatrickSeidelFlareDrill(args []string) {
	runRemoteKirkpatrickSeidelCommon("kirkpatrickseidel-flare-drill", "steep_bridge_slope_flare_near_sla_warn", args)
}

func runRemoteKirkpatrickSeidelBurstDrill(args []string) {
	runRemoteKirkpatrickSeidelCommon("kirkpatrickseidel-burst-drill", "kirkpatrick_bridge_outlier_sla_breach", args)
}

func runRemoteKirkpatrickSeidelList(args []string) {
	runRemoteSimpleOrgGet("kirkpatrickseidel-list", "/api/v1/kirkpatrickseidel-proofs", args)
}

func runRemoteIDRSCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "idrs-sonneveld-v55", "Sonneveld-van Gijzen IDR(s) scanner name")
	preset := fs.String("preset", defaultPreset, "Sonneveld-van Gijzen IDR(s) preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/idrs-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteIDRSScan(args []string) {
	runRemoteIDRSCommon("idrs-scan", "certified_idrs_sonneveld_subspace_converged", args)
}

func runRemoteIDRSSkewDrill(args []string) {
	runRemoteIDRSCommon("idrs-skew-drill", "high_advection_skew_sonneveld_warn", args)
}

func runRemoteIDRSStagnationDrill(args []string) {
	runRemoteIDRSCommon("idrs-stagnation-drill", "rank_deficient_shadow_stagnation_breach", args)
}

func runRemoteIDRSList(args []string) {
	runRemoteSimpleOrgGet("idrs-list", "/api/v1/idrs-scans", args)
}

func runRemoteRidderRootCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "ridders-exp-tariff-v55", "Ridders exponential-factor solver name")
	preset := fs.String("preset", defaultPreset, "Ridders exponential-factor false-position preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/ridderroot-plans/solve", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"solver_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRidderRootSolve(args []string) {
	runRemoteRidderRootCommon("ridderroot-solve", "certified_ridders_exponential_bracket_optimal", args)
}

func runRemoteRidderRootSteepDrill(args []string) {
	runRemoteRidderRootCommon("ridderroot-steep-drill", "asymmetric_curvature_near_budget_cap_warn", args)
}

func runRemoteRidderRootSurgeDrill(args []string) {
	runRemoteRidderRootCommon("ridderroot-surge-drill", "unbracketed_or_surge_budget_cap_breach", args)
}

func runRemoteRidderRootList(args []string) {
	runRemoteSimpleOrgGet("ridderroot-list", "/api/v1/ridderroot-plans", args)
}

// ============================================================================
// Wave 52 Remote CLI Subcommands (Biconnected, Quickhull, BiCG, DekkerRoot)
// ============================================================================

func runRemoteBiconnectedCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "hopcroft-tarjan-bcc-v56", "Hopcroft-Tarjan supervision mesh name")
	preset := fs.String("preset", defaultPreset, "Hopcroft-Tarjan biconnected & cut-vertex preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/biconnected-proofs/certify", map[string]any{
		"org_id":    strings.TrimSpace(*orgID),
		"server_id": strings.TrimSpace(*serverID),
		"mesh_name": strings.TrimSpace(*name),
		"preset":    strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBiconnectedCertify(args []string) {
	runRemoteBiconnectedCommon("biconnected-certify", "certified_hopcroft_tarjan_2vertex_mesh", args)
}

func runRemoteBiconnectedLeafDrill(args []string) {
	runRemoteBiconnectedCommon("biconnected-leaf-drill", "peripheral_leaf_cut_vertex_near_cap_warn", args)
}

func runRemoteBiconnectedSPOFDrill(args []string) {
	runRemoteBiconnectedCommon("biconnected-spof-drill", "central_articulation_spof_split_breach", args)
}

func runRemoteBiconnectedList(args []string) {
	runRemoteSimpleOrgGet("biconnected-list", "/api/v1/biconnected-proofs", args)
}

func runRemoteQuickhullCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "quickhull-apex-peering-v56", "Quickhull peering cloud name")
	preset := fs.String("preset", defaultPreset, "Barber-Dobkin-Huhdanpaa Quickhull preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/quickhull-proofs/certify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"cloud_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteQuickhullCertify(args []string) {
	runRemoteQuickhullCommon("quickhull-certify", "certified_quickhull_farthest_apex_safe", args)
}

func runRemoteQuickhullFlareDrill(args []string) {
	runRemoteQuickhullCommon("quickhull-flare-drill", "farthest_apex_flare_near_sla_warn", args)
}

func runRemoteQuickhullBurstDrill(args []string) {
	runRemoteQuickhullCommon("quickhull-burst-drill", "quickhull_outlier_apex_sla_breach", args)
}

func runRemoteQuickhullList(args []string) {
	runRemoteSimpleOrgGet("quickhull-list", "/api/v1/quickhull-proofs", args)
}

func runRemoteBiCGCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "bicg-fletcher-dual-v56", "Fletcher dual BiCG scanner name")
	preset := fs.String("preset", defaultPreset, "Fletcher dual Biconjugate Gradient preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/bicg-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBiCGScan(args []string) {
	runRemoteBiCGCommon("bicg-scan", "certified_bicg_fletcher_dual_converged", args)
}

func runRemoteBiCGSkewDrill(args []string) {
	runRemoteBiCGCommon("bicg-skew-drill", "high_skew_biconjugate_near_cap_warn", args)
}

func runRemoteBiCGBreakdownDrill(args []string) {
	runRemoteBiCGCommon("bicg-breakdown-drill", "lanczos_orthogonal_shadow_breakdown_breach", args)
}

func runRemoteBiCGList(args []string) {
	runRemoteSimpleOrgGet("bicg-list", "/api/v1/bicg-scans", args)
}

func runRemoteDekkerRootCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "dekker-contrapoint-tariff-v56", "Dekker contrapoint solver name")
	preset := fs.String("preset", defaultPreset, "Dekker contrapoint secant-bisection preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/dekkerroot-plans/solve", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"solver_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteDekkerRootSolve(args []string) {
	runRemoteDekkerRootCommon("dekkerroot-solve", "certified_dekker_contrapoint_secant_optimal", args)
}

func runRemoteDekkerRootStallDrill(args []string) {
	runRemoteDekkerRootCommon("dekkerroot-stall-drill", "contrapoint_stall_fallback_near_cap_warn", args)
}

func runRemoteDekkerRootSurgeDrill(args []string) {
	runRemoteDekkerRootCommon("dekkerroot-surge-drill", "dekker_unbracketed_or_surge_cap_breach", args)
}

func runRemoteDekkerRootList(args []string) {
	runRemoteSimpleOrgGet("dekkerroot-list", "/api/v1/dekkerroot-plans", args)
}

// ============================================================================
// Wave 53 Remote CLI Subcommands (Eulerian, SPFA, LSQR, Steffensen)
// ============================================================================

func runRemoteEulerianCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "hierholzer-eulerian-ring-v57", "Hierholzer supervision ring name")
	preset := fs.String("preset", defaultPreset, "Hierholzer Eulerian circuit/trail preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/eulerian-proofs/certify", map[string]any{
		"org_id":    strings.TrimSpace(*orgID),
		"server_id": strings.TrimSpace(*serverID),
		"ring_name": strings.TrimSpace(*name),
		"preset":    strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteEulerianCertify(args []string) {
	runRemoteEulerianCommon("eulerian-certify", "certified_hierholzer_closed_eulerian_ring", args)
}

func runRemoteEulerianTrailDrill(args []string) {
	runRemoteEulerianCommon("eulerian-trail-drill", "semi_eulerian_open_trail_near_cap_warn", args)
}

func runRemoteEulerianImbalanceDrill(args []string) {
	runRemoteEulerianCommon("eulerian-imbalance-drill", "degree_imbalance_non_eulerian_breach", args)
}

func runRemoteEulerianList(args []string) {
	runRemoteSimpleOrgGet("eulerian-list", "/api/v1/eulerian-proofs", args)
}

func runRemoteSPFACommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "spfa-slf-lll-peering-v57", "SPFA SLF/LLL peering fabric name")
	preset := fs.String("preset", defaultPreset, "SPFA SLF/LLL peering preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/spfa-proofs/certify", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"server_id":   strings.TrimSpace(*serverID),
		"fabric_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSPFACertify(args []string) {
	runRemoteSPFACommon("spfa-certify", "certified_spfa_slf_lll_peering_optimal", args)
}

func runRemoteSPFAChurnDrill(args []string) {
	runRemoteSPFACommon("spfa-churn-drill", "spfa_requeue_churn_near_sla_cap_warn", args)
}

func runRemoteSPFANegCycleDrill(args []string) {
	runRemoteSPFACommon("spfa-negcycle-drill", "spfa_negative_credit_routing_loop_breach", args)
}

func runRemoteSPFAList(args []string) {
	runRemoteSimpleOrgGet("spfa-list", "/api/v1/spfa-proofs", args)
}

func runRemoteLSQRCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "lsqr-golub-kahan-v57", "Paige-Saunders LSQR scanner name")
	preset := fs.String("preset", defaultPreset, "Paige-Saunders Golub-Kahan LSQR preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/lsqr-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteLSQRScan(args []string) {
	runRemoteLSQRCommon("lsqr-scan", "certified_lsqr_golub_kahan_damped_optimal", args)
}

func runRemoteLSQRCollinearDrill(args []string) {
	runRemoteLSQRCommon("lsqr-collinear-drill", "ill_conditioned_collinear_tomography_warn", args)
}

func runRemoteLSQRRankDefDrill(args []string) {
	runRemoteLSQRCommon("lsqr-rankdef-drill", "rank_deficient_underbudget_stagnation_breach", args)
}

func runRemoteLSQRList(args []string) {
	runRemoteSimpleOrgGet("lsqr-list", "/api/v1/lsqr-scans", args)
}

func runRemoteSteffensenCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "steffensen-aitken-tariff-v57", "Steffensen Aitken solver name")
	preset := fs.String("preset", defaultPreset, "Steffensen Aitken-Delta^2 preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/steffensen-plans/solve", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"solver_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSteffensenSolve(args []string) {
	runRemoteSteffensenCommon("steffensen-solve", "certified_steffensen_aitken_quadratic_optimal", args)
}

func runRemoteSteffensenSafeguardDrill(args []string) {
	runRemoteSteffensenCommon("steffensen-safeguard-drill", "steep_overshoot_safeguard_near_cap_warn", args)
}

func runRemoteSteffensenSurgeDrill(args []string) {
	runRemoteSteffensenCommon("steffensen-surge-drill", "unbracketed_or_surge_tariff_cap_breach", args)
}

func runRemoteSteffensenList(args []string) {
	runRemoteSimpleOrgGet("steffensen-list", "/api/v1/steffensen-plans", args)
}

// ============================================================================
// Wave 54 Remote CLI Subcommands (FloydCycle, DialShortest, LSMR, IllinoisRoot)
// ============================================================================

func runRemoteFloydCycleCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "brent-floyd-supervision-v58", "Brent-Floyd state machine name")
	preset := fs.String("preset", defaultPreset, "Brent-Floyd O(1)-space cycle preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/floydcycle-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"machine_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFloydCycleCertify(args []string) {
	runRemoteFloydCycleCommon("floydcycle-certify", "certified_brent_floyd_steady_heartbeat_orbit", args)
}

func runRemoteFloydCycleWarmupDrill(args []string) {
	runRemoteFloydCycleCommon("floydcycle-warmup-drill", "long_transient_warmup_orbit_near_cap_warn", args)
}

func runRemoteFloydCycleLivelockDrill(args []string) {
	runRemoteFloydCycleCommon("floydcycle-livelock-drill", "unauthorized_flap_livelock_cycle_breach", args)
}

func runRemoteFloydCycleList(args []string) {
	runRemoteSimpleOrgGet("floydcycle-list", "/api/v1/floydcycle-proofs", args)
}

func runRemoteDialShortestCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional BYOS server ID")
	name := fs.String("name", "dial-modulo-bucket-v58", "Dial modulo-bucket fabric name")
	preset := fs.String("preset", defaultPreset, "Dial O(V + E + C) modulo-bucket preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/dialshortest-proofs/certify", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"server_id":   strings.TrimSpace(*serverID),
		"fabric_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteDialShortestCertify(args []string) {
	runRemoteDialShortestCommon("dialshortest-certify", "certified_dial_modulo_bucket_linear_optimal", args)
}

func runRemoteDialShortestHorizonDrill(args []string) {
	runRemoteDialShortestCommon("dialshortest-horizon-drill", "high_span_bucket_sweep_near_sla_warn", args)
}

func runRemoteDialShortestBreachDrill(args []string) {
	runRemoteDialShortestCommon("dialshortest-breach-drill", "dial_congestion_horizon_or_unreachable_breach", args)
}

func runRemoteDialShortestList(args []string) {
	runRemoteSimpleOrgGet("dialshortest-list", "/api/v1/dialshortest-proofs", args)
}

func runRemoteLSMRCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "lsmr-fong-saunders-v58", "Fong-Saunders LSMR scanner name")
	preset := fs.String("preset", defaultPreset, "Fong-Saunders Golub-Kahan LSMR preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/lsmr-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteLSMRScan(args []string) {
	runRemoteLSMRCommon("lsmr-scan", "certified_lsmr_fong_saunders_monotone_optimal", args)
}

func runRemoteLSMRCollinearDrill(args []string) {
	runRemoteLSMRCommon("lsmr-collinear-drill", "collinear_damped_early_stop_near_cap_warn", args)
}

func runRemoteLSMRRankDefDrill(args []string) {
	runRemoteLSMRCommon("lsmr-rankdef-drill", "rank_deficient_1step_budget_breach", args)
}

func runRemoteLSMRList(args []string) {
	runRemoteSimpleOrgGet("lsmr-list", "/api/v1/lsmr-scans", args)
}

func runRemoteIllinoisRootCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "illinois-antistall-tariff-v58", "Dowell-Jarratt Illinois solver name")
	preset := fs.String("preset", defaultPreset, "Dowell-Jarratt Illinois 1/2-retention preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/illinoisroot-plans/solve", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"solver_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteIllinoisRootSolve(args []string) {
	runRemoteIllinoisRootCommon("illinoisroot-solve", "certified_illinois_half_retention_optimal", args)
}

func runRemoteIllinoisRootConvexDrill(args []string) {
	runRemoteIllinoisRootCommon("illinoisroot-convex-drill", "high_convexity_repeated_halving_near_cap_warn", args)
}

func runRemoteIllinoisRootSurgeDrill(args []string) {
	runRemoteIllinoisRootCommon("illinoisroot-surge-drill", "illinois_unbracketed_or_surge_cap_breach", args)
}

func runRemoteIllinoisRootList(args []string) {
	runRemoteSimpleOrgGet("illinoisroot-list", "/api/v1/illinoisroot-plans", args)
}

func runRemoteAhoCorasickCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target Server ID")
	name := fs.String("name", "aho-corasick-audit-v59", "Aho-Corasick failure-automaton scanner name")
	preset := fs.String("preset", defaultPreset, "Aho-Corasick signature stream preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/ahocorasick-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteAhoCorasickCertify(args []string) {
	runRemoteAhoCorasickCommon("ahocorasick-certify", "certified_aho_corasick_clean_audit_stream", args)
}

func runRemoteAhoCorasickProbeDrill(args []string) {
	runRemoteAhoCorasickCommon("ahocorasick-probe-drill", "elevated_suspicious_probe_near_cap_warn", args)
}

func runRemoteAhoCorasickIOCDrill(args []string) {
	runRemoteAhoCorasickCommon("ahocorasick-ioc-drill", "critical_ioc_multi_pattern_intrusion_breach", args)
}

func runRemoteAhoCorasickList(args []string) {
	runRemoteSimpleOrgGet("ahocorasick-list", "/api/v1/ahocorasick-proofs", args)
}

func runRemoteSplayTreeCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target Server ID")
	name := fs.String("name", "sleator-tarjan-splay-v59", "Sleator-Tarjan SplayTree cache name")
	preset := fs.String("preset", defaultPreset, "Sleator-Tarjan SplayTree working-set preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/splaytree-proofs/certify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"cache_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSplayTreeCertify(args []string) {
	runRemoteSplayTreeCommon("splaytree-certify", "certified_splay_working_set_zipf_optimal", args)
}

func runRemoteSplayTreeChurnDrill(args []string) {
	runRemoteSplayTreeCommon("splaytree-churn-drill", "uniform_churn_working_set_near_cap_warn", args)
}

func runRemoteSplayTreeCombDrill(args []string) {
	runRemoteSplayTreeCommon("splaytree-comb-drill", "adversarial_deep_comb_latency_cap_breach", args)
}

func runRemoteSplayTreeList(args []string) {
	runRemoteSimpleOrgGet("splaytree-list", "/api/v1/splaytree-proofs", args)
}

func runRemoteGCRCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "gcr-eisenstat-ortho-v59", "Eisenstat-Elman-Schultz GCR(m) scanner name")
	preset := fs.String("preset", defaultPreset, "Eisenstat-Elman-Schultz GCR(m) preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/gcr-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGCRScan(args []string) {
	runRemoteGCRCommon("gcr-scan", "certified_gcr_eisenstat_ata_ortho_optimal", args)
}

func runRemoteGCRSkewDrill(args []string) {
	runRemoteGCRCommon("gcr-skew-drill", "high_skew_truncated_gcrm_near_cap_warn", args)
}

func runRemoteGCRStagnationDrill(args []string) {
	runRemoteGCRCommon("gcr-stagnation-drill", "indefinite_zero_ap_breakdown_or_stagnation_breach", args)
}

func runRemoteGCRList(args []string) {
	runRemoteSimpleOrgGet("gcr-list", "/api/v1/gcr-scans", args)
}

func runRemoteAitkenCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "aitken-wynn-epsilon-v59", "Aitken-Wynn epsilon-table solver name")
	preset := fs.String("preset", defaultPreset, "Aitken Delta^2 & Wynn epsilon-table preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/aitken-plans/solve", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"solver_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteAitkenSolve(args []string) {
	runRemoteAitkenCommon("aitken-solve", "certified_aitken_wynn_epsilon_optimal", args)
}

func runRemoteAitkenSlowDrill(args []string) {
	runRemoteAitkenCommon("aitken-slow-drill", "slow_contraction_near_spectral_radius_one_warn", args)
}

func runRemoteAitkenSurgeDrill(args []string) {
	runRemoteAitkenCommon("aitken-surge-drill", "divergent_or_surge_fixed_point_cap_breach", args)
}

func runRemoteAitkenList(args []string) {
	runRemoteSimpleOrgGet("aitken-list", "/api/v1/aitken-plans", args)
}

func runRemoteKMPCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target Server ID")
	name := fs.String("name", "kmp-prefix-border-v60", "KMP prefix-border scanner name")
	preset := fs.String("preset", defaultPreset, "KMP prefix-border stream preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/kmp-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKMPCertify(args []string) {
	runRemoteKMPCommon("kmp-certify", "certified_kmp_border_frame_sync_clean", args)
}

func runRemoteKMPFallbackDrill(args []string) {
	runRemoteKMPCommon("kmp-fallback-drill", "periodic_self_overlap_fallback_near_cap_warn", args)
}

func runRemoteKMPDesyncDrill(args []string) {
	runRemoteKMPCommon("kmp-desync-drill", "critical_frame_desync_or_ioc_breach", args)
}

func runRemoteKMPList(args []string) {
	runRemoteSimpleOrgGet("kmp-list", "/api/v1/kmp-proofs", args)
}

func runRemoteTreapCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target Server ID")
	name := fs.String("name", "seidel-aragon-treap-v60", "Seidel-Aragon Treap flow table name")
	preset := fs.String("preset", defaultPreset, "Seidel-Aragon Treap preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/treap-proofs/certify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"table_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTreapCertify(args []string) {
	runRemoteTreapCommon("treap-certify", "certified_treap_splitmix_logarithmic_optimal", args)
}

func runRemoteTreapSkewDrill(args []string) {
	runRemoteTreapCommon("treap-skew-drill", "skewed_burst_priority_depth_near_cap_warn", args)
}

func runRemoteTreapSpineDrill(args []string) {
	runRemoteTreapCommon("treap-spine-drill", "degenerate_monotone_priority_spine_breach", args)
}

func runRemoteTreapList(args []string) {
	runRemoteSimpleOrgGet("treap-list", "/api/v1/treap-proofs", args)
}

func runRemoteBoyerMooreCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "boyer-moore-sublinear-v60", "Boyer-Moore sublinear scanner name")
	preset := fs.String("preset", defaultPreset, "Boyer-Moore sublinear preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/boyermoore-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBoyerMooreScan(args []string) {
	runRemoteBoyerMooreCommon("boyermoore-scan", "certified_boyer_moore_sublinear_telemetry_clean", args)
}

func runRemoteBoyerMoorePeriodicDrill(args []string) {
	runRemoteBoyerMooreCommon("boyermoore-periodic-drill", "periodic_burst_retransmit_near_cap_warn", args)
}

func runRemoteBoyerMooreBreachDrill(args []string) {
	runRemoteBoyerMooreCommon("boyermoore-breach-drill", "critical_oom_corruption_signature_breach", args)
}

func runRemoteBoyerMooreList(args []string) {
	runRemoteSimpleOrgGet("boyermoore-list", "/api/v1/boyermoore-scans", args)
}

func runRemoteRombergCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "romberg-richardson-sla-v60", "Romberg Richardson-tableau integrator name")
	preset := fs.String("preset", defaultPreset, "Romberg Neville-Richardson preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/romberg-plans/solve", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"integrator_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRombergSolve(args []string) {
	runRemoteRombergCommon("romberg-solve", "certified_romberg_richardson_tableau_optimal", args)
}

func runRemoteRombergOscillatoryDrill(args []string) {
	runRemoteRombergCommon("romberg-oscillatory-drill", "oscillatory_burst_higher_romberg_order_warn", args)
}

func runRemoteRombergSurgeDrill(args []string) {
	runRemoteRombergCommon("romberg-surge-drill", "sustained_demand_surge_budget_cap_breach", args)
}

func runRemoteRombergList(args []string) {
	runRemoteSimpleOrgGet("romberg-list", "/api/v1/romberg-plans", args)
}

func runRemoteRabinKarpCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target Server ID")
	name := fs.String("name", "rabin-karp-mersenne61-v61", "Karp-Rabin rolling-hash scanner name")
	preset := fs.String("preset", defaultPreset, "Karp-Rabin rolling-hash stream preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/rabinkarp-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRabinKarpCertify(args []string) {
	runRemoteRabinKarpCommon("rabinkarp-certify", "certified_rabin_karp_rolling_stream_clean", args)
}

func runRemoteRabinKarpCollisionDrill(args []string) {
	runRemoteRabinKarpCommon("rabinkarp-collision-drill", "collision_dense_advisory_stream_near_cap_warn", args)
}

func runRemoteRabinKarpTamperDrill(args []string) {
	runRemoteRabinKarpCommon("rabinkarp-tamper-drill", "critical_tampered_chunk_signature_breach", args)
}

func runRemoteRabinKarpList(args []string) {
	runRemoteSimpleOrgGet("rabinkarp-list", "/api/v1/rabinkarp-proofs", args)
}

func runRemoteSkipListCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target Server ID")
	name := fs.String("name", "pugh-skiplist-express-v61", "Pugh SkipList routing table name")
	preset := fs.String("preset", defaultPreset, "Pugh SkipList preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/skiplist-proofs/certify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"table_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSkipListCertify(args []string) {
	runRemoteSkipListCommon("skiplist-certify", "certified_skiplist_pugh_express_lanes_optimal", args)
}

func runRemoteSkipListSkewDrill(args []string) {
	runRemoteSkipListCommon("skiplist-skew-drill", "sparse_upper_tower_skew_near_cap_warn", args)
}

func runRemoteSkipListChainDrill(args []string) {
	runRemoteSkipListCommon("skiplist-chain-drill", "collapsed_level1_degenerate_chain_breach", args)
}

func runRemoteSkipListList(args []string) {
	runRemoteSimpleOrgGet("skiplist-list", "/api/v1/skiplist-proofs", args)
}

func runRemoteZAlgorithmCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "gusfield-zbox-motif-v61", "Gusfield Z-Box motif scanner name")
	preset := fs.String("preset", defaultPreset, "Gusfield Z-Box motif preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/zalgorithm-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteZAlgorithmScan(args []string) {
	runRemoteZAlgorithmCommon("zalgorithm-scan", "certified_gusfield_zbox_motif_clean", args)
}

func runRemoteZAlgorithmTandemDrill(args []string) {
	runRemoteZAlgorithmCommon("zalgorithm-tandem-drill", "periodic_tandem_repeat_motif_near_cap_warn", args)
}

func runRemoteZAlgorithmCascadeDrill(args []string) {
	runRemoteZAlgorithmCommon("zalgorithm-cascade-drill", "critical_zbox_cascade_burst_breach", args)
}

func runRemoteZAlgorithmList(args []string) {
	runRemoteSimpleOrgGet("zalgorithm-list", "/api/v1/zalgorithm-scans", args)
}

func runRemoteSimpsonQuadCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "lyness-adaptive-simpson-v61", "Lyness Adaptive Simpson integrator name")
	preset := fs.String("preset", defaultPreset, "Lyness Adaptive Simpson preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/simpsonquad-plans/solve", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"integrator_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSimpsonQuadSolve(args []string) {
	runRemoteSimpsonQuadCommon("simpsonquad-solve", "certified_lyness_adaptive_simpson_optimal", args)
}

func runRemoteSimpsonQuadSpikeDrill(args []string) {
	runRemoteSimpsonQuadCommon("simpsonquad-spike-drill", "sharp_localized_burst_spike_near_cap_warn", args)
}

func runRemoteSimpsonQuadSurgeDrill(args []string) {
	runRemoteSimpsonQuadCommon("simpsonquad-surge-drill", "extreme_spike_surge_budget_cap_breach", args)
}

func runRemoteSimpsonQuadList(args []string) {
	runRemoteSimpleOrgGet("simpsonquad-list", "/api/v1/simpsonquad-plans", args)
}

func runRemoteHorspoolCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target Server ID")
	name := fs.String("name", "horspool-lastbyte-v62", "Boyer-Moore-Horspool scanner name")
	preset := fs.String("preset", defaultPreset, "Boyer-Moore-Horspool stream preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/horspool-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteHorspoolCertify(args []string) {
	runRemoteHorspoolCommon("horspool-certify", "certified_horspool_sublinear_stream_clean", args)
}

func runRemoteHorspoolShiftDrill(args []string) {
	runRemoteHorspoolCommon("horspool-shift-drill", "short_shift_repetitive_tail_near_cap_warn", args)
}

func runRemoteHorspoolTamperDrill(args []string) {
	runRemoteHorspoolCommon("horspool-tamper-drill", "critical_frame_tamper_signature_breach", args)
}

func runRemoteHorspoolList(args []string) {
	runRemoteSimpleOrgGet("horspool-list", "/api/v1/horspool-proofs", args)
}

func runRemoteAVLTreeCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target Server ID")
	name := fs.String("name", "avl-strict-balance-v62", "AVL routing table name")
	preset := fs.String("preset", defaultPreset, "AVL routing preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/avltree-proofs/certify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"table_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteAVLTreeCertify(args []string) {
	runRemoteAVLTreeCommon("avltree-certify", "certified_avl_balanced_interpop_optimal", args)
}

func runRemoteAVLTreeChurnDrill(args []string) {
	runRemoteAVLTreeCommon("avltree-churn-drill", "fibonacci_skew_rotation_storm_near_cap_warn", args)
}

func runRemoteAVLTreeBreachDrill(args []string) {
	runRemoteAVLTreeCommon("avltree-breach-drill", "excessive_rebalance_churn_cap_breach", args)
}

func runRemoteAVLTreeList(args []string) {
	runRemoteSimpleOrgGet("avltree-list", "/api/v1/avltree-proofs", args)
}

func runRemoteSuffixAutomatonCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "blumer-dawg-sam-v62", "Suffix Automaton index name")
	preset := fs.String("preset", defaultPreset, "Suffix Automaton preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/suffixautomaton-scans/scan", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"index_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSuffixAutomatonScan(args []string) {
	runRemoteSuffixAutomatonCommon("suffixautomaton-scan", "certified_suffix_automaton_dawg_clean", args)
}

func runRemoteSuffixAutomatonRepeatDrill(args []string) {
	runRemoteSuffixAutomatonCommon("suffixautomaton-repeat-drill", "repetitive_factor_churn_near_cap_warn", args)
}

func runRemoteSuffixAutomatonCascadeDrill(args []string) {
	runRemoteSuffixAutomatonCommon("suffixautomaton-cascade-drill", "critical_cascade_factor_burst_breach", args)
}

func runRemoteSuffixAutomatonList(args []string) {
	runRemoteSimpleOrgGet("suffixautomaton-list", "/api/v1/suffixautomaton-scans", args)
}

func runRemoteGaussKronrodCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "gauss-kronrod-g7k15-v62", "G7-K15 Gauss-Kronrod integrator name")
	preset := fs.String("preset", defaultPreset, "G7-K15 Gauss-Kronrod preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/gausskronrod-plans/solve", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"integrator_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGaussKronrodSolve(args []string) {
	runRemoteGaussKronrodCommon("gausskronrod-solve", "certified_gauss_kronrod_g7k15_optimal", args)
}

func runRemoteGaussKronrodGradientDrill(args []string) {
	runRemoteGaussKronrodCommon("gausskronrod-gradient-drill", "sharp_gradient_burst_near_cap_warn", args)
}

func runRemoteGaussKronrodBreachDrill(args []string) {
	runRemoteGaussKronrodCommon("gausskronrod-breach-drill", "sustained_spike_budget_cap_breach", args)
}

func runRemoteGaussKronrodList(args []string) {
	runRemoteSimpleOrgGet("gausskronrod-list", "/api/v1/gausskronrod-plans", args)
}

func runRemoteSundaySearchCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target Server ID")
	name := fs.String("name", "sunday-nextbyte-v63", "Sunday Quick-Search scanner name")
	preset := fs.String("preset", defaultPreset, "Sunday Quick-Search stream preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/sundaysearch-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSundaySearchCertify(args []string) {
	runRemoteSundaySearchCommon("sundaysearch-certify", "certified_sunday_quicksearch_stream_clean", args)
}

func runRemoteSundaySearchShiftDrill(args []string) {
	runRemoteSundaySearchCommon("sundaysearch-shift-drill", "dense_window_short_shift_near_cap_warn", args)
}

func runRemoteSundaySearchTamperDrill(args []string) {
	runRemoteSundaySearchCommon("sundaysearch-tamper-drill", "critical_payload_tamper_signature_breach", args)
}

func runRemoteSundaySearchList(args []string) {
	runRemoteSimpleOrgGet("sundaysearch-list", "/api/v1/sundaysearch-proofs", args)
}

func runRemoteRedBlackCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target Server ID")
	name := fs.String("name", "redblack-clrs-v63", "Red-Black routing table name")
	preset := fs.String("preset", defaultPreset, "Red-Black routing preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/redblack-proofs/certify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"table_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRedBlackCertify(args []string) {
	runRemoteRedBlackCommon("redblack-certify", "certified_redblack_interpop_balanced", args)
}

func runRemoteRedBlackChurnDrill(args []string) {
	runRemoteRedBlackCommon("redblack-churn-drill", "monotonic_route_burst_recolor_near_cap_warn", args)
}

func runRemoteRedBlackBreachDrill(args []string) {
	runRemoteRedBlackCommon("redblack-breach-drill", "excessive_fixup_rotation_cap_breach", args)
}

func runRemoteRedBlackList(args []string) {
	runRemoteSimpleOrgGet("redblack-list", "/api/v1/redblack-proofs", args)
}

func runRemoteTwoWayCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "crochemore-perrin-twoway-v63", "Two-Way scanner name")
	preset := fs.String("preset", defaultPreset, "Two-Way telemetry preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/twoway-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTwoWayScan(args []string) {
	runRemoteTwoWayCommon("twoway-scan", "certified_twoway_critical_factorization_clean", args)
}

func runRemoteTwoWayPeriodicDrill(args []string) {
	runRemoteTwoWayCommon("twoway-periodic-drill", "periodic_telemetry_burst_near_cap_warn", args)
}

func runRemoteTwoWayCascadeDrill(args []string) {
	runRemoteTwoWayCommon("twoway-cascade-drill", "critical_reflection_cascade_breach", args)
}

func runRemoteTwoWayList(args []string) {
	runRemoteSimpleOrgGet("twoway-list", "/api/v1/twoway-scans", args)
}

func runRemoteClenshawCurtisCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "clenshaw-curtis-chebyshev-v63", "Clenshaw-Curtis integrator name")
	preset := fs.String("preset", defaultPreset, "Clenshaw-Curtis spectral preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/clenshawcurtis-plans/solve", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"integrator_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteClenshawCurtisSolve(args []string) {
	runRemoteClenshawCurtisCommon("clenshawcurtis-solve", "certified_clenshaw_curtis_spectral_optimal", args)
}

func runRemoteClenshawCurtisHarmonicDrill(args []string) {
	runRemoteClenshawCurtisCommon("clenshawcurtis-harmonic-drill", "oscillatory_tariff_harmonic_near_cap_warn", args)
}

func runRemoteClenshawCurtisBreachDrill(args []string) {
	runRemoteClenshawCurtisCommon("clenshawcurtis-breach-drill", "sustained_burn_budget_cap_breach", args)
}

func runRemoteClenshawCurtisList(args []string) {
	runRemoteSimpleOrgGet("clenshawcurtis-list", "/api/v1/clenshawcurtis-plans", args)
}

func runRemoteShiftOrCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target Server ID")
	name := fs.String("name", "shiftor-bitmask-v64", "Shift-Or bit-parallel scanner name")
	preset := fs.String("preset", defaultPreset, "Shift-Or stream preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/shiftor-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteShiftOrCertify(args []string) {
	runRemoteShiftOrCommon("shiftor-certify", "certified_shiftor_bitparallel_stream_clean", args)
}

func runRemoteShiftOrDriftDrill(args []string) {
	runRemoteShiftOrCommon("shiftor-drift-drill", "dense_mask_drift_signature_near_cap_warn", args)
}

func runRemoteShiftOrTamperDrill(args []string) {
	runRemoteShiftOrCommon("shiftor-tamper-drill", "critical_frame_tamper_bitmask_breach", args)
}

func runRemoteShiftOrList(args []string) {
	runRemoteSimpleOrgGet("shiftor-list", "/api/v1/shiftor-proofs", args)
}

func runRemotePatriciaTrieCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target Server ID")
	name := fs.String("name", "patricia-critbit-v64", "PATRICIA routing table name")
	preset := fs.String("preset", defaultPreset, "PATRICIA routing preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/patriciatrie-proofs/certify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"table_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePatriciaTrieCertify(args []string) {
	runRemotePatriciaTrieCommon("patriciatrie-certify", "certified_patricia_critbit_lpm_optimal", args)
}

func runRemotePatriciaTrieDepthDrill(args []string) {
	runRemotePatriciaTrieCommon("patriciatrie-depth-drill", "deep_nested_cidr_split_near_cap_warn", args)
}

func runRemotePatriciaTrieBreachDrill(args []string) {
	runRemotePatriciaTrieCommon("patriciatrie-breach-drill", "excessive_prefix_split_budget_breach", args)
}

func runRemotePatriciaTrieList(args []string) {
	runRemoteSimpleOrgGet("patriciatrie-list", "/api/v1/patriciatrie-proofs", args)
}

func runRemoteBPlusTreeCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "bplustree-linked-v64", "B+ Tree index name")
	preset := fs.String("preset", defaultPreset, "B+ Tree telemetry preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/bplustree-scans/scan", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"index_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBPlusTreeScan(args []string) {
	runRemoteBPlusTreeCommon("bplustree-scan", "certified_bplustree_linked_leaf_clean", args)
}

func runRemoteBPlusTreeSplitDrill(args []string) {
	runRemoteBPlusTreeCommon("bplustree-split-drill", "burst_leaf_split_anomaly_near_cap_warn", args)
}

func runRemoteBPlusTreeBreachDrill(args []string) {
	runRemoteBPlusTreeCommon("bplustree-breach-drill", "critical_window_anomaly_density_breach", args)
}

func runRemoteBPlusTreeList(args []string) {
	runRemoteSimpleOrgGet("bplustree-list", "/api/v1/bplustree-scans", args)
}

func runRemoteTanhSinhCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "tanhsinh-double-exp-v64", "Takahasi-Mori Tanh-Sinh integrator name")
	preset := fs.String("preset", defaultPreset, "Takahasi-Mori Tanh-Sinh preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/tanhsinh-plans/solve", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"integrator_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTanhSinhSolve(args []string) {
	runRemoteTanhSinhCommon("tanhsinh-solve", "certified_tanhsinh_double_exp_optimal", args)
}

func runRemoteTanhSinhSingularityDrill(args []string) {
	runRemoteTanhSinhCommon("tanhsinh-singularity-drill", "steep_coldstart_singularity_near_cap_warn", args)
}

func runRemoteTanhSinhBreachDrill(args []string) {
	runRemoteTanhSinhCommon("tanhsinh-breach-drill", "sustained_endpoint_surge_budget_breach", args)
}

func runRemoteTanhSinhList(args []string) {
	runRemoteSimpleOrgGet("tanhsinh-list", "/api/v1/tanhsinh-plans", args)
}

func runRemoteServerDetachPreview(args []string) {
	fs := flag.NewFlagSet("server-detach-preview", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Server ID to preview detach impact")
	_ = fs.Parse(args)

	srvURL, tok := resolveServerAndToken(*serverURL, *token)
	var out domain.ServerDetachPreview
	if err := doAPIJSON(context.Background(), http.MethodGet,
		fmt.Sprintf("%s/api/v1/servers/%s/detach-preview?org_id=%s",
			srvURL, url.PathEscape(strings.TrimSpace(*serverID)), url.QueryEscape(strings.TrimSpace(*orgID))),
		tok, nil, &out); err != nil {
		fmt.Fprintf(os.Stderr, "server-detach-preview failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteServerDetach(args []string) {
	fs := flag.NewFlagSet("server-detach", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Server ID to detach")
	reason := fs.String("reason", "customer-initiated CLI detach", "Audit reason for detaching host")
	_ = fs.Parse(args)

	srvURL, tok := resolveServerAndToken(*serverURL, *token)
	var out domain.ServerDetachResult
	if err := doAPIJSON(context.Background(), http.MethodPost,
		fmt.Sprintf("%s/api/v1/servers/%s/detach", srvURL, url.PathEscape(strings.TrimSpace(*serverID))),
		tok, map[string]string{
			"org_id": strings.TrimSpace(*orgID),
			"reason": strings.TrimSpace(*reason),
		}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "server-detach failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBNDMCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "bndm-dawg-v65", "BNDM scanner name")
	preset := fs.String("preset", defaultPreset, "BNDM stream preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/bndm-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBNDMCertify(args []string) {
	runRemoteBNDMCommon("bndm-certify", "certified_bndm_backward_dawg_clean", args)
}

func runRemoteBNDMLeapDrill(args []string) {
	runRemoteBNDMCommon("bndm-leap-drill", "short_prefix_leap_churn_near_cap_warn", args)
}

func runRemoteBNDMTamperDrill(args []string) {
	runRemoteBNDMCommon("bndm-tamper-drill", "critical_frame_tamper_bndm_breach", args)
}

func runRemoteBNDMList(args []string) {
	runRemoteSimpleOrgGet("bndm-list", "/api/v1/bndm-proofs", args)
}

func runRemoteAATreeCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "aatree-andersson-v65", "AA Tree routing table name")
	preset := fs.String("preset", defaultPreset, "AA Tree routing preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/aatree-proofs/certify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"table_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteAATreeCertify(args []string) {
	runRemoteAATreeCommon("aatree-certify", "certified_aatree_skew_split_optimal", args)
}

func runRemoteAATreeSplitDrill(args []string) {
	runRemoteAATreeCommon("aatree-split-drill", "ascending_route_burst_split_near_cap_warn", args)
}

func runRemoteAATreeBreachDrill(args []string) {
	runRemoteAATreeCommon("aatree-breach-drill", "excessive_skew_split_churn_cap_breach", args)
}

func runRemoteAATreeList(args []string) {
	runRemoteSimpleOrgGet("aatree-list", "/api/v1/aatree-proofs", args)
}

func runRemoteKasaiCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "kasai-lcp-scanner-v65", "Kasai LCP scanner name")
	preset := fs.String("preset", defaultPreset, "Kasai LCP telemetry preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/kasai-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKasaiScan(args []string) {
	runRemoteKasaiCommon("kasai-scan", "certified_kasai_lcp_telemetry_clean", args)
}

func runRemoteKasaiRepeatDrill(args []string) {
	runRemoteKasaiCommon("kasai-repeat-drill", "repeated_retry_burst_lcp_near_cap_warn", args)
}

func runRemoteKasaiCascadeDrill(args []string) {
	runRemoteKasaiCommon("kasai-cascade-drill", "critical_cascade_repeat_storm_breach", args)
}

func runRemoteKasaiList(args []string) {
	runRemoteSimpleOrgGet("kasai-list", "/api/v1/kasai-scans", args)
}

func runRemoteGaussLobattoCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "gausslobatto-k7l4-v65", "Gauss-Lobatto integrator name")
	preset := fs.String("preset", defaultPreset, "Gauss-Lobatto SLA preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/gausslobatto-plans/solve", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"integrator_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGaussLobattoSolve(args []string) {
	runRemoteGaussLobattoCommon("gausslobatto-solve", "certified_gauss_lobatto_endpoint_optimal", args)
}

func runRemoteGaussLobattoRampDrill(args []string) {
	runRemoteGaussLobattoCommon("gausslobatto-ramp-drill", "boundary_ramp_surge_near_cap_warn", args)
}

func runRemoteGaussLobattoBreachDrill(args []string) {
	runRemoteGaussLobattoCommon("gausslobatto-breach-drill", "sustained_boundary_budget_cap_breach", args)
}

func runRemoteGaussLobattoList(args []string) {
	runRemoteSimpleOrgGet("gausslobatto-list", "/api/v1/gausslobatto-plans", args)
}

func runRemoteGalilSeiferasCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "galilseiferas-o1-v66", "Galil-Seiferas scanner name")
	preset := fs.String("preset", defaultPreset, "Galil-Seiferas stream preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/galilseiferas-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGalilSeiferasCertify(args []string) {
	runRemoteGalilSeiferasCommon("galilseiferas-certify", "certified_galil_seiferas_constant_space_clean", args)
}

func runRemoteGalilSeiferasPeriodicDrill(args []string) {
	runRemoteGalilSeiferasCommon("galilseiferas-periodic-drill", "periodic_prefix_churn_near_cap_warn", args)
}

func runRemoteGalilSeiferasTamperDrill(args []string) {
	runRemoteGalilSeiferasCommon("galilseiferas-tamper-drill", "critical_tamper_galil_seiferas_breach", args)
}

func runRemoteGalilSeiferasList(args []string) {
	runRemoteSimpleOrgGet("galilseiferas-list", "/api/v1/galilseiferas-proofs", args)
}

func runRemoteScapegoatTreeCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "scapegoat-galperin-v66", "Scapegoat routing table name")
	preset := fs.String("preset", defaultPreset, "Scapegoat routing preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/scapegoattree-proofs/certify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"table_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteScapegoatTreeCertify(args []string) {
	runRemoteScapegoatTreeCommon("scapegoattree-certify", "certified_scapegoat_alpha_balanced_optimal", args)
}

func runRemoteScapegoatTreeRebuildDrill(args []string) {
	runRemoteScapegoatTreeCommon("scapegoattree-rebuild-drill", "sequential_burst_scapegoat_rebuild_warn", args)
}

func runRemoteScapegoatTreeBreachDrill(args []string) {
	runRemoteScapegoatTreeCommon("scapegoattree-breach-drill", "adversarial_skew_rebuild_cap_breach", args)
}

func runRemoteScapegoatTreeList(args []string) {
	runRemoteSimpleOrgGet("scapegoattree-list", "/api/v1/scapegoattree-proofs", args)
}

func runRemoteUkkonenLCPCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "ukkonenlcp-phi-v66", "Ukkonen Phi-PLCP scanner name")
	preset := fs.String("preset", defaultPreset, "Ukkonen Phi-PLCP telemetry preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/ukkonenlcp-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteUkkonenLCPScan(args []string) {
	runRemoteUkkonenLCPCommon("ukkonenlcp-scan", "certified_ukkonenlcp_phi_conservation_clean", args)
}

func runRemoteUkkonenLCPRepeatDrill(args []string) {
	runRemoteUkkonenLCPCommon("ukkonenlcp-repeat-drill", "branching_repeat_burst_near_cap_warn", args)
}

func runRemoteUkkonenLCPCascadeDrill(args []string) {
	runRemoteUkkonenLCPCommon("ukkonenlcp-cascade-drill", "supermaximal_cascade_storm_breach", args)
}

func runRemoteUkkonenLCPList(args []string) {
	runRemoteSimpleOrgGet("ukkonenlcp-list", "/api/v1/ukkonenlcp-scans", args)
}

func runRemoteGaussRadauCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "gaussradau-r5r3-v66", "Gauss-Radau integrator name")
	preset := fs.String("preset", defaultPreset, "Gauss-Radau SLA preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/gaussradau-plans/solve", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"integrator_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGaussRadauSolve(args []string) {
	runRemoteGaussRadauCommon("gaussradau-solve", "certified_gauss_radau_left_pinned_optimal", args)
}

func runRemoteGaussRadauSurgeDrill(args []string) {
	runRemoteGaussRadauCommon("gaussradau-surge-drill", "coldstart_left_pin_surge_near_cap_warn", args)
}

func runRemoteGaussRadauBreachDrill(args []string) {
	runRemoteGaussRadauCommon("gaussradau-breach-drill", "sustained_radau_budget_cap_breach", args)
}

func runRemoteGaussRadauList(args []string) {
	runRemoteSimpleOrgGet("gaussradau-list", "/api/v1/gaussradau-plans", args)
}

// ============================================================================
// Wave 63 Remote CLI Commands (Apostolico 3N/2, WBTree, DC3/Skew, Filon 475th)
// ============================================================================

func runRemoteApostolicoCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "apostolico-3n2-v67", "Apostolico-Crochemore scanner name")
	preset := fs.String("preset", defaultPreset, "Apostolico-Crochemore 3N/2 stream preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/apostolico-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteApostolicoCertify(args []string) {
	runRemoteApostolicoCommon("apostolico-certify", "certified_apostolico_three_halves_clean", args)
}

func runRemoteApostolicoBorderDrill(args []string) {
	runRemoteApostolicoCommon("apostolico-border-drill", "unary_border_retry_near_cap_warn", args)
}

func runRemoteApostolicoTamperDrill(args []string) {
	runRemoteApostolicoCommon("apostolico-tamper-drill", "critical_tamper_apostolico_breach", args)
}

func runRemoteApostolicoList(args []string) {
	runRemoteSimpleOrgGet("apostolico-list", "/api/v1/apostolico-proofs", args)
}

func runRemoteWBTreeCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "wbtree-adams-v67", "Weight-Balanced routing table name")
	preset := fs.String("preset", defaultPreset, "Weight-Balanced routing preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/wbtree-proofs/certify", map[string]any{
		"org_id":     strings.TrimSpace(*orgID),
		"server_id":  strings.TrimSpace(*serverID),
		"table_name": strings.TrimSpace(*name),
		"preset":     strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteWBTreeCertify(args []string) {
	runRemoteWBTreeCommon("wbtree-certify", "certified_wbtree_delta3_gamma2_optimal", args)
}

func runRemoteWBTreeRotationDrill(args []string) {
	runRemoteWBTreeCommon("wbtree-rotation-drill", "monotone_burst_rotation_near_cap_warn", args)
}

func runRemoteWBTreeBreachDrill(args []string) {
	runRemoteWBTreeCommon("wbtree-breach-drill", "excessive_weight_rotation_cap_breach", args)
}

func runRemoteWBTreeList(args []string) {
	runRemoteSimpleOrgGet("wbtree-list", "/api/v1/wbtree-proofs", args)
}

func runRemoteDC3SkewCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "dc3skew-mod3-v67", "DC3/Skew Modulo-3 scanner name")
	preset := fs.String("preset", defaultPreset, "DC3/Skew Modulo-3 telemetry preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/dc3skew-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteDC3SkewScan(args []string) {
	runRemoteDC3SkewCommon("dc3skew-scan", "certified_dc3_skew_mod3_linear_clean", args)
}

func runRemoteDC3SkewMod3Drill(args []string) {
	runRemoteDC3SkewCommon("dc3skew-mod3-drill", "skew_mod3_retry_cluster_near_cap_warn", args)
}

func runRemoteDC3SkewCascadeDrill(args []string) {
	runRemoteDC3SkewCommon("dc3skew-cascade-drill", "critical_dc3_cascade_storm_breach", args)
}

func runRemoteDC3SkewList(args []string) {
	runRemoteSimpleOrgGet("dc3skew-list", "/api/v1/dc3skew-scans", args)
}

func runRemoteFilonQuadCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "filon-trig-475-v67", "Filon oscillatory integrator name")
	preset := fs.String("preset", defaultPreset, "Filon oscillatory SLA preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/filonquad-plans/solve", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"integrator_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFilonQuadSolve(args []string) {
	runRemoteFilonQuadCommon("filonquad-solve", "certified_filon_oscillatory_optimal", args)
}

func runRemoteFilonQuadHarmonicDrill(args []string) {
	runRemoteFilonQuadCommon("filonquad-harmonic-drill", "high_freq_harmonic_burst_near_cap_warn", args)
}

func runRemoteFilonQuadBreachDrill(args []string) {
	runRemoteFilonQuadCommon("filonquad-breach-drill", "sustained_oscillatory_budget_cap_breach", args)
}

func runRemoteFilonQuadList(args []string) {
	runRemoteSimpleOrgGet("filonquad-list", "/api/v1/filonquad-plans", args)
}

// ============================================================================
// Wave 64 Remote CLI Commands (Colussi, LinkCutTree, LarssonSadakane, GaussLaguerre)
// ============================================================================

func runRemoteColussiCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "colussi-partition-v68", "Colussi scanner name")
	preset := fs.String("preset", defaultPreset, "Colussi partitioned stream preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/colussi-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteColussiCertify(args []string) {
	runRemoteColussiCommon("colussi-certify", "certified_colussi_partition_bound_clean", args)
}

func runRemoteColussiHoleDrill(args []string) {
	runRemoteColussiCommon("colussi-hole-drill", "hole_shift_retry_near_cap_warn", args)
}

func runRemoteColussiTamperDrill(args []string) {
	runRemoteColussiCommon("colussi-tamper-drill", "critical_tamper_colussi_breach", args)
}

func runRemoteColussiList(args []string) {
	runRemoteSimpleOrgGet("colussi-list", "/api/v1/colussi-proofs", args)
}

func runRemoteLinkCutTreeCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "linkcut-sleator-v68", "Sleator-Tarjan Link-Cut forest name")
	preset := fs.String("preset", defaultPreset, "Sleator-Tarjan Link-Cut preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/linkcuttree-proofs/certify", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"server_id":   strings.TrimSpace(*serverID),
		"forest_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteLinkCutTreeCertify(args []string) {
	runRemoteLinkCutTreeCommon("linkcuttree-certify", "certified_linkcut_sleator_tarjan_optimal", args)
}

func runRemoteLinkCutTreeRotationDrill(args []string) {
	runRemoteLinkCutTreeCommon("linkcuttree-rotation-drill", "access_reroute_rotation_near_cap_warn", args)
}

func runRemoteLinkCutTreeBreachDrill(args []string) {
	runRemoteLinkCutTreeCommon("linkcuttree-breach-drill", "adversarial_flip_splay_cap_breach", args)
}

func runRemoteLinkCutTreeList(args []string) {
	runRemoteSimpleOrgGet("linkcuttree-list", "/api/v1/linkcuttree-proofs", args)
}

func runRemoteLarssonSadakaneCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "larsson-sadakane-v68", "Larsson-Sadakane scanner name")
	preset := fs.String("preset", defaultPreset, "Larsson-Sadakane telemetry preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/larssonsadakane-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteLarssonSadakaneScan(args []string) {
	runRemoteLarssonSadakaneCommon("larssonsadakane-scan", "certified_larsson_sadakane_doubling_clean", args)
}

func runRemoteLarssonSadakaneTiesDrill(args []string) {
	runRemoteLarssonSadakaneCommon("larssonsadakane-ties-drill", "long_tie_group_doubling_near_cap_warn", args)
}

func runRemoteLarssonSadakaneCascadeDrill(args []string) {
	runRemoteLarssonSadakaneCommon("larssonsadakane-cascade-drill", "critical_larsson_cascade_storm_breach", args)
}

func runRemoteLarssonSadakaneList(args []string) {
	runRemoteSimpleOrgGet("larssonsadakane-list", "/api/v1/larssonsadakane-scans", args)
}

func runRemoteGaussLaguerreCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "gauss-laguerre-v68", "Gauss-Laguerre integrator name")
	preset := fs.String("preset", defaultPreset, "Gauss-Laguerre SLA preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/gausslaguerre-plans/solve", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"integrator_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGaussLaguerreSolve(args []string) {
	runRemoteGaussLaguerreCommon("gausslaguerre-solve", "certified_gauss_laguerre_tail_optimal", args)
}

func runRemoteGaussLaguerreTailDrill(args []string) {
	runRemoteGaussLaguerreCommon("gausslaguerre-tail-drill", "long_tail_drain_surge_near_cap_warn", args)
}

func runRemoteGaussLaguerreBreachDrill(args []string) {
	runRemoteGaussLaguerreCommon("gausslaguerre-breach-drill", "sustained_exponential_tail_cap_breach", args)
}

func runRemoteGaussLaguerreList(args []string) {
	runRemoteSimpleOrgGet("gausslaguerre-list", "/api/v1/gausslaguerre-plans", args)
}

// ============================================================================
// Wave 65 Remote CLI Commands (CrochemorePerrin [480th], EulerTourTree, ManberMyers, GaussHermite [483rd])
// ============================================================================

func runRemoteCrochemorePerrinCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "crochemore-perrin-v69", "Crochemore-Perrin scanner name")
	preset := fs.String("preset", defaultPreset, "Crochemore-Perrin Two-Way preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/crochemoreperrin-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCrochemorePerrinCertify(args []string) {
	runRemoteCrochemorePerrinCommon("crochemoreperrin-certify", "certified_crochemore_perrin_twoway_clean", args)
}

func runRemoteCrochemorePerrinShiftDrill(args []string) {
	runRemoteCrochemorePerrinCommon("crochemoreperrin-shift-drill", "critical_factor_shift_near_cap_warn", args)
}

func runRemoteCrochemorePerrinTamperDrill(args []string) {
	runRemoteCrochemorePerrinCommon("crochemoreperrin-tamper-drill", "critical_tamper_twoway_breach", args)
}

func runRemoteCrochemorePerrinList(args []string) {
	runRemoteSimpleOrgGet("crochemoreperrin-list", "/api/v1/crochemoreperrin-proofs", args)
}

func runRemoteEulerTourTreeCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "euler-tour-v69", "Euler-Tour forest name")
	preset := fs.String("preset", defaultPreset, "Euler-Tour dynamic forest preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/eulertourtree-proofs/certify", map[string]any{
		"org_id":      strings.TrimSpace(*orgID),
		"server_id":   strings.TrimSpace(*serverID),
		"forest_name": strings.TrimSpace(*name),
		"preset":      strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteEulerTourTreeCertify(args []string) {
	runRemoteEulerTourTreeCommon("eulertourtree-certify", "certified_euler_tour_henzinger_king_optimal", args)
}

func runRemoteEulerTourTreeRejoinDrill(args []string) {
	runRemoteEulerTourTreeCommon("eulertourtree-rejoin-drill", "subtree_cut_rejoin_near_cap_warn", args)
}

func runRemoteEulerTourTreeBreachDrill(args []string) {
	runRemoteEulerTourTreeCommon("eulertourtree-breach-drill", "adversarial_tour_churn_cap_breach", args)
}

func runRemoteEulerTourTreeList(args []string) {
	runRemoteSimpleOrgGet("eulertourtree-list", "/api/v1/eulertourtree-proofs", args)
}

func runRemoteManberMyersCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "manber-myers-v69", "Manber-Myers scanner name")
	preset := fs.String("preset", defaultPreset, "Manber-Myers telemetry preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/manbermyers-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteManberMyersScan(args []string) {
	runRemoteManberMyersCommon("manbermyers-scan", "certified_manber_myers_bucket_lcp_clean", args)
}

func runRemoteManberMyersPromotionDrill(args []string) {
	runRemoteManberMyersCommon("manbermyers-promotion-drill", "deep_lcp_bucket_promotion_near_cap_warn", args)
}

func runRemoteManberMyersStormDrill(args []string) {
	runRemoteManberMyersCommon("manbermyers-storm-drill", "critical_manber_myers_storm_breach", args)
}

func runRemoteManberMyersList(args []string) {
	runRemoteSimpleOrgGet("manbermyers-list", "/api/v1/manbermyers-scans", args)
}

func runRemoteGaussHermiteCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "gauss-hermite-v69", "Gauss-Hermite integrator name")
	preset := fs.String("preset", defaultPreset, "Gauss-Hermite SLA preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/gausshermite-plans/solve", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"integrator_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGaussHermiteSolve(args []string) {
	runRemoteGaussHermiteCommon("gausshermite-solve", "certified_gauss_hermite_shock_optimal", args)
}

func runRemoteGaussHermiteVolatilityDrill(args []string) {
	runRemoteGaussHermiteCommon("gausshermite-volatility-drill", "two_sided_volatility_near_cap_warn", args)
}

func runRemoteGaussHermiteBreachDrill(args []string) {
	runRemoteGaussHermiteCommon("gausshermite-breach-drill", "extreme_gaussian_shock_cap_breach", args)
}

func runRemoteGaussHermiteList(args []string) {
	runRemoteSimpleOrgGet("gausshermite-list", "/api/v1/gausshermite-plans", args)
}

// ============================================================================
// Wave 66 Remote CLI Commands (SimonStrings [484th], HeavyEdgePath [485th], KarkkainenSanders [486th], GaussJacobi [487th])
// ============================================================================

func runRemoteSimonStringsCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "simon-sparse-v70", "Simon sparse-automaton scanner name")
	preset := fs.String("preset", defaultPreset, "Simon sparse-automaton preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/simonstrings-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSimonStringsCertify(args []string) {
	runRemoteSimonStringsCommon("simonstrings-certify", "certified_simon_sparse_automaton_clean", args)
}

func runRemoteSimonStringsBackEdgeDrill(args []string) {
	runRemoteSimonStringsCommon("simonstrings-backedge-drill", "back_edge_reentry_near_cap_warn", args)
}

func runRemoteSimonStringsTamperDrill(args []string) {
	runRemoteSimonStringsCommon("simonstrings-tamper-drill", "critical_tamper_simon_breach", args)
}

func runRemoteSimonStringsList(args []string) {
	runRemoteSimpleOrgGet("simonstrings-list", "/api/v1/simonstrings-proofs", args)
}

func runRemoteHeavyEdgePathCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "hld-backbone-v70", "Heavy-Light topology name")
	preset := fs.String("preset", defaultPreset, "Heavy-Light Path Decomposition preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/heavyedgepath-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteHeavyEdgePathCertify(args []string) {
	runRemoteHeavyEdgePathCommon("heavyedgepath-certify", "certified_heavy_light_sleator_tarjan_optimal", args)
}

func runRemoteHeavyEdgePathChainDrill(args []string) {
	runRemoteHeavyEdgePathCommon("heavyedgepath-chain-drill", "cross_chain_reroute_near_cap_warn", args)
}

func runRemoteHeavyEdgePathBreachDrill(args []string) {
	runRemoteHeavyEdgePathCommon("heavyedgepath-breach-drill", "adversarial_light_hop_cap_breach", args)
}

func runRemoteHeavyEdgePathList(args []string) {
	runRemoteSimpleOrgGet("heavyedgepath-list", "/api/v1/heavyedgepath-proofs", args)
}

func runRemoteKarkkainenSandersCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "dc7-karkkainen-v70", "DC7 scanner name")
	preset := fs.String("preset", defaultPreset, "DC7 Difference-Cover preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/karkkainensanders-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKarkkainenSandersScan(args []string) {
	runRemoteKarkkainenSandersCommon("karkkainensanders-scan", "certified_dc7_karkkainen_sanders_clean", args)
}

func runRemoteKarkkainenSandersTieDrill(args []string) {
	runRemoteKarkkainenSandersCommon("karkkainensanders-tie-drill", "dc7_recursive_tie_near_cap_warn", args)
}

func runRemoteKarkkainenSandersStormDrill(args []string) {
	runRemoteKarkkainenSandersCommon("karkkainensanders-storm-drill", "critical_dc7_cascade_storm_breach", args)
}

func runRemoteKarkkainenSandersList(args []string) {
	runRemoteSimpleOrgGet("karkkainensanders-list", "/api/v1/karkkainensanders-scans", args)
}

func runRemoteGaussJacobiCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "gauss-jacobi-v70", "Gauss-Jacobi integrator name")
	preset := fs.String("preset", defaultPreset, "Gauss-Jacobi SLA preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/gaussjacobi-plans/solve", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"integrator_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGaussJacobiSolve(args []string) {
	runRemoteGaussJacobiCommon("gaussjacobi-solve", "certified_gauss_jacobi_beta_optimal", args)
}

func runRemoteGaussJacobiSingularityDrill(args []string) {
	runRemoteGaussJacobiCommon("gaussjacobi-singularity-drill", "endpoint_singularity_skew_near_cap_warn", args)
}

func runRemoteGaussJacobiBreachDrill(args []string) {
	runRemoteGaussJacobiCommon("gaussjacobi-breach-drill", "critical_beta_singularity_cap_breach", args)
}

func runRemoteGaussJacobiList(args []string) {
	runRemoteSimpleOrgGet("gaussjacobi-list", "/api/v1/gaussjacobi-plans", args)
}

// ============================================================================
// Wave 67 Remote CLI Commands (GalilGiancarlo [488th], TarjanVishkin [489th], InducedSA [490th], GaussChebyshev [491st])
// ============================================================================

func runRemoteGalilGiancarloCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "galil-giancarlo-v71", "Galil-Giancarlo scanner name")
	preset := fs.String("preset", defaultPreset, "Galil-Giancarlo preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/galilgiancarlo-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGalilGiancarloCertify(args []string) {
	runRemoteGalilGiancarloCommon("galilgiancarlo-certify", "certified_galil_giancarlo_4n3_clean", args)
}

func runRemoteGalilGiancarloLeadRunDrill(args []string) {
	runRemoteGalilGiancarloCommon("galilgiancarlo-leadrun-drill", "lead_run_reentry_near_cap_warn", args)
}

func runRemoteGalilGiancarloTamperDrill(args []string) {
	runRemoteGalilGiancarloCommon("galilgiancarlo-tamper-drill", "critical_tamper_galil_giancarlo_breach", args)
}

func runRemoteGalilGiancarloList(args []string) {
	runRemoteSimpleOrgGet("galilgiancarlo-list", "/api/v1/galilgiancarlo-proofs", args)
}

func runRemoteTarjanVishkinCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "tarjan-vishkin-v71", "Tarjan-Vishkin topology name")
	preset := fs.String("preset", defaultPreset, "Tarjan-Vishkin preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/tarjanvishkin-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTarjanVishkinCertify(args []string) {
	runRemoteTarjanVishkinCommon("tarjanvishkin-certify", "certified_tarjan_vishkin_open_ear_optimal", args)
}

func runRemoteTarjanVishkinStretchDrill(args []string) {
	runRemoteTarjanVishkinCommon("tarjanvishkin-stretch-drill", "ear_stretch_latency_near_cap_warn", args)
}

func runRemoteTarjanVishkinBreachDrill(args []string) {
	runRemoteTarjanVishkinCommon("tarjanvishkin-breach-drill", "articulation_cut_vertex_breach", args)
}

func runRemoteTarjanVishkinList(args []string) {
	runRemoteSimpleOrgGet("tarjanvishkin-list", "/api/v1/tarjanvishkin-proofs", args)
}

func runRemoteInducedSACommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "induced-sa-490-v71", "SA-IS scanner name")
	preset := fs.String("preset", defaultPreset, "SA-IS telemetry preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/inducedsa-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteInducedSAScan(args []string) {
	runRemoteInducedSACommon("inducedsa-scan", "certified_induced_sa_lms_490_clean", args)
}

func runRemoteInducedSALMSTieDrill(args []string) {
	runRemoteInducedSACommon("inducedsa-lmstie-drill", "lms_bucket_recursion_near_cap_warn", args)
}

func runRemoteInducedSAStormDrill(args []string) {
	runRemoteInducedSACommon("inducedsa-storm-drill", "critical_induced_sa_storm_breach", args)
}

func runRemoteInducedSAList(args []string) {
	runRemoteSimpleOrgGet("inducedsa-list", "/api/v1/inducedsa-scans", args)
}

func runRemoteGaussChebyshevCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "gauss-chebyshev-v71", "Gauss-Chebyshev integrator name")
	preset := fs.String("preset", defaultPreset, "Gauss-Chebyshev SLA preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/gausschebyshev-plans/solve", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"integrator_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGaussChebyshevSolve(args []string) {
	runRemoteGaussChebyshevCommon("gausschebyshev-solve", "certified_gauss_chebyshev_arcsine_optimal", args)
}

func runRemoteGaussChebyshevSurgeDrill(args []string) {
	runRemoteGaussChebyshevCommon("gausschebyshev-surge-drill", "arcsine_endpoint_surge_near_cap_warn", args)
}

func runRemoteGaussChebyshevBreachDrill(args []string) {
	runRemoteGaussChebyshevCommon("gausschebyshev-breach-drill", "critical_chebyshev_arcsine_cap_breach", args)
}

func runRemoteGaussChebyshevList(args []string) {
	runRemoteSimpleOrgGet("gausschebyshev-list", "/api/v1/gausschebyshev-plans", args)
}

func runRemoteTurboBMCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "turbo-bm-v72", "Turbo-BM scanner name")
	preset := fs.String("preset", defaultPreset, "Turbo-BM preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/turbobm-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTurboBMCertify(args []string) {
	runRemoteTurboBMCommon("turbobm-certify", "certified_turbo_bm_2n_clean", args)
}

func runRemoteTurboBMShiftDrill(args []string) {
	runRemoteTurboBMCommon("turbobm-shift-drill", "turbo_shift_overlap_near_cap_warn", args)
}

func runRemoteTurboBMTamperDrill(args []string) {
	runRemoteTurboBMCommon("turbobm-tamper-drill", "critical_tamper_turbo_bm_breach", args)
}

func runRemoteTurboBMList(args []string) {
	runRemoteSimpleOrgGet("turbobm-list", "/api/v1/turbobm-proofs", args)
}

func runRemoteNagamochiCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "nagamochi-ibaraki-v72", "Nagamochi-Ibaraki topology name")
	preset := fs.String("preset", defaultPreset, "Nagamochi-Ibaraki preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/nagamochi-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteNagamochiCertify(args []string) {
	runRemoteNagamochiCommon("nagamochi-certify", "certified_nagamochi_k_forest_optimal", args)
}

func runRemoteNagamochiDiameterDrill(args []string) {
	runRemoteNagamochiCommon("nagamochi-diameter-drill", "sparsifier_diameter_near_cap_warn", args)
}

func runRemoteNagamochiBreachDrill(args []string) {
	runRemoteNagamochiCommon("nagamochi-breach-drill", "bridge_cut_deficit_nagamochi_breach", args)
}

func runRemoteNagamochiList(args []string) {
	runRemoteSimpleOrgGet("nagamochi-list", "/api/v1/nagamochi-proofs", args)
}

func runRemoteDuvalCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "duval-cfl-v72", "Duval CFL scanner name")
	preset := fs.String("preset", defaultPreset, "Duval CFL telemetry preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/duval-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteDuvalScan(args []string) {
	runRemoteDuvalCommon("duval-scan", "certified_duval_cfl_lyndon_clean", args)
}

func runRemoteDuvalTieDrill(args []string) {
	runRemoteDuvalCommon("duval-tie-drill", "lyndon_necklace_tie_near_cap_warn", args)
}

func runRemoteDuvalStormDrill(args []string) {
	runRemoteDuvalCommon("duval-storm-drill", "critical_duval_cfl_storm_breach", args)
}

func runRemoteDuvalList(args []string) {
	runRemoteSimpleOrgGet("duval-list", "/api/v1/duval-scans", args)
}

func runRemoteFejerCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "fejer-quadrature-v72", "Fejer integrator name")
	preset := fs.String("preset", defaultPreset, "Fejer SLA preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/fejer-plans/solve", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"integrator_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFejerSolve(args []string) {
	runRemoteFejerCommon("fejer-solve", "certified_fejer_positive_open_optimal", args)
}

func runRemoteFejerSurgeDrill(args []string) {
	runRemoteFejerCommon("fejer-surge-drill", "fejer_open_endpoint_surge_near_cap_warn", args)
}

func runRemoteFejerBreachDrill(args []string) {
	runRemoteFejerCommon("fejer-breach-drill", "critical_fejer_budget_cap_breach", args)
}

func runRemoteFejerList(args []string) {
	runRemoteSimpleOrgGet("fejer-list", "/api/v1/fejer-plans", args)
}

// ============================================================================
// Wave 69 CLI Subcommands (496..500 — 500th Primitive Milestone + SSH Agent Upgrade)
// ============================================================================

func runRemoteSSHUpgradeAgent(args []string) {
	fs := flag.NewFlagSet("ssh-upgrade-agent", flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Enrolled target server ID")
	sshTarget := fs.String("ssh", "", "SSH user@host target")
	sshPort := fs.Int("ssh-port", 22, "SSH port")
	idFile := fs.String("identity-file", "", "Optional SSH private key path")
	targetVer := fs.String("target-version", "rawxforge-agent/1.1.0", "Target agent version string")
	candBin := fs.String("candidate-bin", "", "Optional prebuilt candidate rawxforge-agent binary")
	installPath := fs.String("agent-install-path", "/usr/local/bin/rawxforge-agent", "Remote agent binary install path")
	rpcPort := fs.Int("rpc-port", 9443, "On-host agent RPC port")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/servers/"+url.PathEscape(strings.TrimSpace(*serverID))+"/ssh-upgrade-agent", map[string]any{
		"org_id": strings.TrimSpace(*orgID),
		"spec": map[string]any{
			"ssh_target":            strings.TrimSpace(*sshTarget),
			"ssh_port":              *sshPort,
			"identity_file":         strings.TrimSpace(*idFile),
			"target_version":        strings.TrimSpace(*targetVer),
			"candidate_binary_path": strings.TrimSpace(*candBin),
			"agent_install_path":    strings.TrimSpace(*installPath),
			"rpc_port":              *rpcPort,
		},
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "ssh-upgrade-agent failed: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRaitaCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "raita-lfm-v73", "Raita L-F-M scanner name")
	preset := fs.String("preset", defaultPreset, "Raita L-F-M preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/raita-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRaitaCertify(args []string) {
	runRemoteRaitaCommon("raita-certify", "certified_raita_lfm_clean", args)
}

func runRemoteRaitaGuardDrill(args []string) {
	runRemoteRaitaCommon("raita-guard-drill", "elevated_raita_guard_warn", args)
}

func runRemoteRaitaBreachDrill(args []string) {
	runRemoteRaitaCommon("raita-breach-drill", "critical_raita_breach", args)
}

func runRemoteRaitaList(args []string) {
	runRemoteSimpleOrgGet("raita-list", "/api/v1/raita-proofs", args)
}

func runRemoteHaoOrlinCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "haoorlin-dirmesh-v73", "Hao-Orlin topology name")
	preset := fs.String("preset", defaultPreset, "Hao-Orlin preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/haoorlin-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteHaoOrlinCertify(args []string) {
	runRemoteHaoOrlinCommon("haoorlin-certify", "certified_haoorlin_dircut_resilient", args)
}

func runRemoteHaoOrlinAsymmetricDrill(args []string) {
	runRemoteHaoOrlinCommon("haoorlin-asymmetric-drill", "elevated_haoorlin_asymmetric_warn", args)
}

func runRemoteHaoOrlinBottleneckDrill(args []string) {
	runRemoteHaoOrlinCommon("haoorlin-bottleneck-drill", "degraded_haoorlin_bottleneck", args)
}

func runRemoteHaoOrlinList(args []string) {
	runRemoteSimpleOrgGet("haoorlin-list", "/api/v1/haoorlin-proofs", args)
}

func runRemoteMainLorentzCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "mainlorentz-tandem-v73", "Main-Lorentz scanner name")
	preset := fs.String("preset", defaultPreset, "Main-Lorentz preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/mainlorentz-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMainLorentzScan(args []string) {
	runRemoteMainLorentzCommon("mainlorentz-scan", "certified_mainlorentz_trace_clean", args)
}

func runRemoteMainLorentzTandemDrill(args []string) {
	runRemoteMainLorentzCommon("mainlorentz-tandem-drill", "elevated_mainlorentz_tandem_warn", args)
}

func runRemoteMainLorentzStormDrill(args []string) {
	runRemoteMainLorentzCommon("mainlorentz-storm-drill", "critical_mainlorentz_square_storm", args)
}

func runRemoteMainLorentzList(args []string) {
	runRemoteSimpleOrgGet("mainlorentz-list", "/api/v1/mainlorentz-scans", args)
}

func runRemoteNewtonCotesCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "newtoncotes-boole-v73", "Newton-Cotes integrator name")
	preset := fs.String("preset", defaultPreset, "Newton-Cotes SLA preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/newtoncotes-plans/solve", map[string]any{
		"org_id":          strings.TrimSpace(*orgID),
		"integrator_name": strings.TrimSpace(*name),
		"preset":          strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteNewtonCotesSolve(args []string) {
	runRemoteNewtonCotesCommon("newtoncotes-solve", "optimal_newtoncotes_boole_sla", args)
}

func runRemoteNewtonCotesMarginDrill(args []string) {
	runRemoteNewtonCotesCommon("newtoncotes-margin-drill", "elevated_newtoncotes_budget_warn", args)
}

func runRemoteNewtonCotesOvercapDrill(args []string) {
	runRemoteNewtonCotesCommon("newtoncotes-overcap-drill", "degraded_newtoncotes_over_cap", args)
}

func runRemoteNewtonCotesList(args []string) {
	runRemoteSimpleOrgGet("newtoncotes-list", "/api/v1/newtoncotes-plans", args)
}

func runRemoteBarycentricCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "barycentric-500th-v73", "Barycentric Chebyshev planner name")
	preset := fs.String("preset", defaultPreset, "Barycentric Chebyshev preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/barycentric-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBarycentricSolve(args []string) {
	runRemoteBarycentricCommon("barycentric-solve", "milestone500_barycentric_spectral_optimal", args)
}

func runRemoteBarycentricElasticityDrill(args []string) {
	runRemoteBarycentricCommon("barycentric-elasticity-drill", "elevated_barycentric_elasticity_warn", args)
}

func runRemoteBarycentricRungeDrill(args []string) {
	runRemoteBarycentricCommon("barycentric-runge-drill", "critical_barycentric_runge_cap", args)
}

func runRemoteBarycentricList(args []string) {
	runRemoteSimpleOrgGet("barycentric-list", "/api/v1/barycentric-plans", args)
}

func runRemoteSmithSearchCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "smith-dualstride-v74", "Smith dual-stride scanner name")
	preset := fs.String("preset", defaultPreset, "Smith dual-stride preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/smithsearch-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSmithSearchCertify(args []string) {
	runRemoteSmithSearchCommon("smithsearch-certify", "certified_smith_dualstride_clean", args)
}

func runRemoteSmithSearchStrideDrill(args []string) {
	runRemoteSmithSearchCommon("smithsearch-stride-drill", "elevated_smith_stride_warn", args)
}

func runRemoteSmithSearchBreachDrill(args []string) {
	runRemoteSmithSearchCommon("smithsearch-breach-drill", "critical_smith_signature_breach", args)
}

func runRemoteSmithSearchList(args []string) {
	runRemoteSimpleOrgGet("smithsearch-list", "/api/v1/smithsearch-proofs", args)
}

func runRemoteKargerSteinCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "kargerstein-fastcut-v74", "Karger-Stein topology name")
	preset := fs.String("preset", defaultPreset, "Karger-Stein preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/kargerstein-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKargerSteinCertify(args []string) {
	runRemoteKargerSteinCommon("kargerstein-certify", "certified_kargerstein_fastcut_resilient", args)
}

func runRemoteKargerSteinMarginDrill(args []string) {
	runRemoteKargerSteinCommon("kargerstein-margin-drill", "elevated_kargerstein_margin_warn", args)
}

func runRemoteKargerSteinChokeDrill(args []string) {
	runRemoteKargerSteinCommon("kargerstein-choke-drill", "degraded_kargerstein_bridge_choke", args)
}

func runRemoteKargerSteinList(args []string) {
	runRemoteSimpleOrgGet("kargerstein-list", "/api/v1/kargerstein-proofs", args)
}

func runRemoteCrochemoreCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "crochemore-equiv-v74", "Crochemore scanner name")
	preset := fs.String("preset", defaultPreset, "Crochemore preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/crochemore-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCrochemoreScan(args []string) {
	runRemoteCrochemoreCommon("crochemore-scan", "certified_crochemore_partition_clean", args)
}

func runRemoteCrochemoreRepeatDrill(args []string) {
	runRemoteCrochemoreCommon("crochemore-repeat-drill", "elevated_crochemore_repeat_warn", args)
}

func runRemoteCrochemoreStormDrill(args []string) {
	runRemoteCrochemoreCommon("crochemore-storm-drill", "critical_crochemore_burst_storm", args)
}

func runRemoteCrochemoreList(args []string) {
	runRemoteSimpleOrgGet("crochemore-list", "/api/v1/crochemore-scans", args)
}

func runRemoteRemezCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "remez-minimax-v74", "Remez minimax planner name")
	preset := fs.String("preset", defaultPreset, "Remez minimax preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/remez-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRemezSolve(args []string) {
	runRemoteRemezCommon("remez-solve", "certified_remez_minimax_optimal", args)
}

func runRemoteRemezMarginDrill(args []string) {
	runRemoteRemezCommon("remez-margin-drill", "elevated_remez_tariff_warn", args)
}

func runRemoteRemezOvercapDrill(args []string) {
	runRemoteRemezCommon("remez-overcap-drill", "critical_remez_overcap", args)
}

func runRemoteRemezList(args []string) {
	runRemoteSimpleOrgGet("remez-list", "/api/v1/remez-plans", args)
}

func runRemoteBerryRavindranCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "berryravindran-2char-v75", "Berry-Ravindran scanner name")
	preset := fs.String("preset", defaultPreset, "Berry-Ravindran preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/berryravindran-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBerryRavindranCertify(args []string) {
	runRemoteBerryRavindranCommon("berryravindran-certify", "certified_berryravindran_clean", args)
}

func runRemoteBerryRavindranWarnDrill(args []string) {
	runRemoteBerryRavindranCommon("berryravindran-warn-drill", "elevated_berryravindran_warn", args)
}

func runRemoteBerryRavindranBreachDrill(args []string) {
	runRemoteBerryRavindranCommon("berryravindran-breach-drill", "critical_berryravindran_breach", args)
}

func runRemoteBerryRavindranList(args []string) {
	runRemoteSimpleOrgGet("berryravindran-list", "/api/v1/berryravindran-proofs", args)
}

func runRemoteGusfieldCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "gusfield-cuttree-v75", "Gusfield topology name")
	preset := fs.String("preset", defaultPreset, "Gusfield preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/gusfield-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGusfieldCertify(args []string) {
	runRemoteGusfieldCommon("gusfield-certify", "certified_gusfield_allpairs_resilient", args)
}

func runRemoteGusfieldMarginDrill(args []string) {
	runRemoteGusfieldCommon("gusfield-margin-drill", "elevated_gusfield_pair_warn", args)
}

func runRemoteGusfieldChokeDrill(args []string) {
	runRemoteGusfieldCommon("gusfield-choke-drill", "degraded_gusfield_pair_choke", args)
}

func runRemoteGusfieldList(args []string) {
	runRemoteSimpleOrgGet("gusfield-list", "/api/v1/gusfield-proofs", args)
}

func runRemoteKolpakovCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "kolpakov-runs-v75", "Kolpakov-Kucherov scanner name")
	preset := fs.String("preset", defaultPreset, "Kolpakov-Kucherov preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/kolpakov-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKolpakovScan(args []string) {
	runRemoteKolpakovCommon("kolpakov-scan", "certified_kolpakov_runs_clean", args)
}

func runRemoteKolpakovFractionalDrill(args []string) {
	runRemoteKolpakovCommon("kolpakov-fractional-drill", "elevated_kolpakov_fractional_warn", args)
}

func runRemoteKolpakovStormDrill(args []string) {
	runRemoteKolpakovCommon("kolpakov-storm-drill", "critical_kolpakov_run_storm", args)
}

func runRemoteKolpakovList(args []string) {
	runRemoteSimpleOrgGet("kolpakov-list", "/api/v1/kolpakov-scans", args)
}

func runRemoteFloaterHormannCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "floaterhormann-polefree-v75", "Floater-Hormann planner name")
	preset := fs.String("preset", defaultPreset, "Floater-Hormann preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/floaterhormann-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFloaterHormannSolve(args []string) {
	runRemoteFloaterHormannCommon("floaterhormann-solve", "certified_floaterhormann_polefree_optimal", args)
}

func runRemoteFloaterHormannMarginDrill(args []string) {
	runRemoteFloaterHormannCommon("floaterhormann-margin-drill", "elevated_floaterhormann_margin_warn", args)
}

func runRemoteFloaterHormannOvercapDrill(args []string) {
	runRemoteFloaterHormannCommon("floaterhormann-overcap-drill", "critical_floaterhormann_overcap", args)
}

func runRemoteFloaterHormannList(args []string) {
	runRemoteSimpleOrgGet("floaterhormann-list", "/api/v1/floaterhormann-plans", args)
}

func runRemoteZhuTakaokaCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "zhutakaoka-2charbm-v76", "Zhu-Takaoka scanner name")
	preset := fs.String("preset", defaultPreset, "Zhu-Takaoka preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/zhutakaoka-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteZhuTakaokaCertify(args []string) {
	runRemoteZhuTakaokaCommon("zhutakaoka-certify", "certified_zhutakaoka_clean", args)
}

func runRemoteZhuTakaokaWarnDrill(args []string) {
	runRemoteZhuTakaokaCommon("zhutakaoka-warn-drill", "elevated_zhutakaoka_warn", args)
}

func runRemoteZhuTakaokaBreachDrill(args []string) {
	runRemoteZhuTakaokaCommon("zhutakaoka-breach-drill", "critical_zhutakaoka_breach", args)
}

func runRemoteZhuTakaokaList(args []string) {
	runRemoteSimpleOrgGet("zhutakaoka-list", "/api/v1/zhutakaoka-proofs", args)
}

func runRemoteGoldbergTarjanCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "goldbergtarjan-hlpp-v76", "Goldberg-Tarjan topology name")
	preset := fs.String("preset", defaultPreset, "Goldberg-Tarjan preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/goldbergtarjan-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGoldbergTarjanCertify(args []string) {
	runRemoteGoldbergTarjanCommon("goldbergtarjan-certify", "certified_goldbergtarjan_hlpp_resilient", args)
}

func runRemoteGoldbergTarjanMarginDrill(args []string) {
	runRemoteGoldbergTarjanCommon("goldbergtarjan-margin-drill", "elevated_goldbergtarjan_margin_warn", args)
}

func runRemoteGoldbergTarjanChokeDrill(args []string) {
	runRemoteGoldbergTarjanCommon("goldbergtarjan-choke-drill", "degraded_goldbergtarjan_cut_choke", args)
}

func runRemoteGoldbergTarjanList(args []string) {
	runRemoteSimpleOrgGet("goldbergtarjan-list", "/api/v1/goldbergtarjan-proofs", args)
}

func runRemoteBannaiCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "bannai-lyndonruns-v76", "Bannai scanner name")
	preset := fs.String("preset", defaultPreset, "Bannai preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/bannai-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBannaiScan(args []string) {
	runRemoteBannaiCommon("bannai-scan", "certified_bannai_lyndon_clean", args)
}

func runRemoteBannaiBurstDrill(args []string) {
	runRemoteBannaiCommon("bannai-burst-drill", "elevated_bannai_lyndon_warn", args)
}

func runRemoteBannaiStormDrill(args []string) {
	runRemoteBannaiCommon("bannai-storm-drill", "critical_bannai_lyndon_storm", args)
}

func runRemoteBannaiList(args []string) {
	runRemoteSimpleOrgGet("bannai-list", "/api/v1/bannai-scans", args)
}

func runRemoteAAACommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "aaa-loewnersvd-v76", "AAA planner name")
	preset := fs.String("preset", defaultPreset, "AAA preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/aaa-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteAAASolve(args []string) {
	runRemoteAAACommon("aaa-solve", "certified_aaa_rational_optimal", args)
}

func runRemoteAAAMarginDrill(args []string) {
	runRemoteAAACommon("aaa-margin-drill", "elevated_aaa_margin_warn", args)
}

func runRemoteAAAOvercapDrill(args []string) {
	runRemoteAAACommon("aaa-overcap-drill", "critical_aaa_overcap", args)
}

func runRemoteAAAList(args []string) {
	runRemoteSimpleOrgGet("aaa-list", "/api/v1/aaa-plans", args)
}

func runRemoteFJSCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "fjs-hybrid-v77", "FJS scanner name")
	preset := fs.String("preset", defaultPreset, "FJS preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/fjs-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFJSCertify(args []string) {
	runRemoteFJSCommon("fjs-certify", "certified_fjs_clean", args)
}

func runRemoteFJSWarnDrill(args []string) {
	runRemoteFJSCommon("fjs-warn-drill", "elevated_fjs_drift_warn", args)
}

func runRemoteFJSBreachDrill(args []string) {
	runRemoteFJSCommon("fjs-breach-drill", "critical_fjs_breach", args)
}

func runRemoteFJSList(args []string) {
	runRemoteSimpleOrgGet("fjs-list", "/api/v1/fjs-proofs", args)
}

func runRemoteNagamochiIbarakiCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "nagamochi-ibaraki-v77", "Nagamochi-Ibaraki topology name")
	preset := fs.String("preset", defaultPreset, "Nagamochi-Ibaraki preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/nagamochiibaraki-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteNagamochiIbarakiCertify(args []string) {
	runRemoteNagamochiIbarakiCommon("nagamochiibaraki-certify", "certified_nagamochi_resilient", args)
}

func runRemoteNagamochiIbarakiMarginDrill(args []string) {
	runRemoteNagamochiIbarakiCommon("nagamochiibaraki-margin-drill", "elevated_nagamochi_margin_warn", args)
}

func runRemoteNagamochiIbarakiChokeDrill(args []string) {
	runRemoteNagamochiIbarakiCommon("nagamochiibaraki-choke-drill", "degraded_nagamochi_partition_risk", args)
}

func runRemoteNagamochiIbarakiList(args []string) {
	runRemoteSimpleOrgGet("nagamochiibaraki-list", "/api/v1/nagamochiibaraki-proofs", args)
}

func runRemoteBoothCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "booth-necklace-v77", "Booth scanner name")
	preset := fs.String("preset", defaultPreset, "Booth preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/booth-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBoothScan(args []string) {
	runRemoteBoothCommon("booth-scan", "certified_booth_clean", args)
}

func runRemoteBoothDriftDrill(args []string) {
	runRemoteBoothCommon("booth-drift-drill", "elevated_booth_cyclic_warn", args)
}

func runRemoteBoothStormDrill(args []string) {
	runRemoteBoothCommon("booth-storm-drill", "critical_booth_phase_storm", args)
}

func runRemoteBoothList(args []string) {
	runRemoteSimpleOrgGet("booth-list", "/api/v1/booth-scans", args)
}

func runRemoteThieleCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "thiele-contfac-v77", "Thiele planner name")
	preset := fs.String("preset", defaultPreset, "Thiele preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/thiele-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteThieleSolve(args []string) {
	runRemoteThieleCommon("thiele-solve", "certified_thiele_optimal", args)
}

func runRemoteThieleMarginDrill(args []string) {
	runRemoteThieleCommon("thiele-margin-drill", "elevated_thiele_margin_warn", args)
}

func runRemoteThieleOvercapDrill(args []string) {
	runRemoteThieleCommon("thiele-overcap-drill", "critical_thiele_overcap", args)
}

func runRemoteThieleList(args []string) {
	runRemoteSimpleOrgGet("thiele-list", "/api/v1/thiele-plans", args)
}

func runRemoteReverseColussiCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "reversecolussi-v78", "Reverse Colussi scanner name")
	preset := fs.String("preset", defaultPreset, "Reverse Colussi preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/reversecolussi-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteReverseColussiCertify(args []string) {
	runRemoteReverseColussiCommon("reversecolussi-certify", "certified_reversecolussi_clean", args)
}

func runRemoteReverseColussiWarnDrill(args []string) {
	runRemoteReverseColussiCommon("reversecolussi-warn-drill", "elevated_reversecolussi_drift_warn", args)
}

func runRemoteReverseColussiBreachDrill(args []string) {
	runRemoteReverseColussiCommon("reversecolussi-breach-drill", "critical_reversecolussi_breach", args)
}

func runRemoteReverseColussiList(args []string) {
	runRemoteSimpleOrgGet("reversecolussi-list", "/api/v1/reversecolussi-proofs", args)
}

func runRemoteMatulaCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "matula-mesh-v78", "Matula topology name")
	preset := fs.String("preset", defaultPreset, "Matula preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/matula-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMatulaCertify(args []string) {
	runRemoteMatulaCommon("matula-certify", "certified_matula_resilient", args)
}

func runRemoteMatulaMarginDrill(args []string) {
	runRemoteMatulaCommon("matula-margin-drill", "elevated_matula_margin_warn", args)
}

func runRemoteMatulaChokeDrill(args []string) {
	runRemoteMatulaCommon("matula-choke-drill", "degraded_matula_partition_risk", args)
}

func runRemoteMatulaList(args []string) {
	runRemoteSimpleOrgGet("matula-list", "/api/v1/matula-proofs", args)
}

func runRemoteShiloachVishkinCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "shiloachvishkin-v78", "Shiloach-Vishkin scanner name")
	preset := fs.String("preset", defaultPreset, "Shiloach-Vishkin preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/shiloachvishkin-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteShiloachVishkinScan(args []string) {
	runRemoteShiloachVishkinCommon("shiloachvishkin-scan", "certified_shiloach_clean", args)
}

func runRemoteShiloachVishkinDriftDrill(args []string) {
	runRemoteShiloachVishkinCommon("shiloachvishkin-drift-drill", "elevated_shiloach_cyclic_warn", args)
}

func runRemoteShiloachVishkinStormDrill(args []string) {
	runRemoteShiloachVishkinCommon("shiloachvishkin-storm-drill", "critical_shiloach_phase_storm", args)
}

func runRemoteShiloachVishkinList(args []string) {
	runRemoteSimpleOrgGet("shiloachvishkin-list", "/api/v1/shiloachvishkin-scans", args)
}

func runRemoteBulirschStoerCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "bulirschstoer-v78", "Bulirsch-Stoer planner name")
	preset := fs.String("preset", defaultPreset, "Bulirsch-Stoer preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/bulirschstoer-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBulirschStoerSolve(args []string) {
	runRemoteBulirschStoerCommon("bulirschstoer-solve", "certified_bulirsch_optimal", args)
}

func runRemoteBulirschStoerMarginDrill(args []string) {
	runRemoteBulirschStoerCommon("bulirschstoer-margin-drill", "elevated_bulirsch_margin_warn", args)
}

func runRemoteBulirschStoerOvercapDrill(args []string) {
	runRemoteBulirschStoerCommon("bulirschstoer-overcap-drill", "critical_bulirsch_overcap", args)
}

func runRemoteBulirschStoerList(args []string) {
	runRemoteSimpleOrgGet("bulirschstoer-list", "/api/v1/bulirschstoer-plans", args)
}

func runRemoteTunedBMCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "tunedbm-v79", "TunedBM scanner name")
	preset := fs.String("preset", defaultPreset, "TunedBM preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/tunedbm-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTunedBMCertify(args []string) {
	runRemoteTunedBMCommon("tunedbm-certify", "clean_elf_fleet", args)
}

func runRemoteTunedBMWarnDrill(args []string) {
	runRemoteTunedBMCommon("tunedbm-warn-drill", "warn_legacy_rpath_drift", args)
}

func runRemoteTunedBMBreachDrill(args []string) {
	runRemoteTunedBMCommon("tunedbm-breach-drill", "breach_compromised_ld_preload", args)
}

func runRemoteTunedBMList(args []string) {
	runRemoteSimpleOrgGet("tunedbm-list", "/api/v1/tunedbm-proofs", args)
}

func runRemoteGabowMinCutCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "gabowmincut-v79", "GabowMinCut topology name")
	preset := fs.String("preset", defaultPreset, "GabowMinCut preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/gabowmincut-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGabowMinCutCertify(args []string) {
	runRemoteGabowMinCutCommon("gabowmincut-certify", "hypercube_redundant_backbone", args)
}

func runRemoteGabowMinCutMarginDrill(args []string) {
	runRemoteGabowMinCutCommon("gabowmincut-margin-drill", "warn_tight_arborescence_margin", args)
}

func runRemoteGabowMinCutChokeDrill(args []string) {
	runRemoteGabowMinCutCommon("gabowmincut-choke-drill", "choke_bridge_cut_breach", args)
}

func runRemoteGabowMinCutList(args []string) {
	runRemoteSimpleOrgGet("gabowmincut-list", "/api/v1/gabowmincut-proofs", args)
}

func runRemoteJeuringCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "jeuring-v79", "Jeuring scanner name")
	preset := fs.String("preset", defaultPreset, "Jeuring preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/jeuring-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteJeuringScan(args []string) {
	runRemoteJeuringCommon("jeuring-scan", "acyclic_trace_pipeline", args)
}

func runRemoteJeuringDriftDrill(args []string) {
	runRemoteJeuringCommon("jeuring-drift-drill", "warn_retry_mirror_bounce", args)
}

func runRemoteJeuringStormDrill(args []string) {
	runRemoteJeuringCommon("jeuring-storm-drill", "storm_palindromic_rollback_loop", args)
}

func runRemoteJeuringList(args []string) {
	runRemoteSimpleOrgGet("jeuring-list", "/api/v1/jeuring-scans", args)
}

func runRemoteWynnEpsilonCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "wynnepsilon-v79", "WynnEpsilon planner name")
	preset := fs.String("preset", defaultPreset, "WynnEpsilon preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/wynnepsilon-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteWynnEpsilonSolve(args []string) {
	runRemoteWynnEpsilonCommon("wynnepsilon-solve", "convergent_sla_tail_forecast", args)
}

func runRemoteWynnEpsilonMarginDrill(args []string) {
	runRemoteWynnEpsilonCommon("wynnepsilon-margin-drill", "warn_slow_logarithmic_margin", args)
}

func runRemoteWynnEpsilonOvercapDrill(args []string) {
	runRemoteWynnEpsilonCommon("wynnepsilon-overcap-drill", "overcap_asymptotic_surge", args)
}

func runRemoteWynnEpsilonList(args []string) {
	runRemoteSimpleOrgGet("wynnepsilon-list", "/api/v1/wynnepsilon-plans", args)
}

func runRemoteApostolicoGiancarloCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "apostolicogiancarlo-v80", "ApostolicoGiancarlo scanner name")
	preset := fs.String("preset", defaultPreset, "ApostolicoGiancarlo preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/apostolicogiancarlo-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteApostolicoGiancarloCertify(args []string) {
	runRemoteApostolicoGiancarloCommon("apostolicogiancarlo-certify", "clean_host_kmod_table", args)
}

func runRemoteApostolicoGiancarloWarnDrill(args []string) {
	runRemoteApostolicoGiancarloCommon("apostolicogiancarlo-warn-drill", "warn_unsigned_dkms_drift", args)
}

func runRemoteApostolicoGiancarloBreachDrill(args []string) {
	runRemoteApostolicoGiancarloCommon("apostolicogiancarlo-breach-drill", "breach_hidden_lkm_hook", args)
}

func runRemoteApostolicoGiancarloList(args []string) {
	runRemoteSimpleOrgGet("apostolicogiancarlo-list", "/api/v1/apostolicogiancarlo-proofs", args)
}

func runRemotePadbergRaoCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "padbergrao-v80", "PadbergRao topology name")
	preset := fs.String("preset", defaultPreset, "PadbergRao preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/padbergrao-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePadbergRaoCertify(args []string) {
	runRemotePadbergRaoCommon("padbergrao-certify", "resilient_quorum_odd_cut", args)
}

func runRemotePadbergRaoMarginDrill(args []string) {
	runRemotePadbergRaoCommon("padbergrao-margin-drill", "warn_quorum_odd_margin", args)
}

func runRemotePadbergRaoChokeDrill(args []string) {
	runRemotePadbergRaoCommon("padbergrao-choke-drill", "choke_odd_voter_isolation", args)
}

func runRemotePadbergRaoList(args []string) {
	runRemoteSimpleOrgGet("padbergrao-list", "/api/v1/padbergrao-proofs", args)
}

func runRemoteKMRCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "kmr-v80", "KMR scanner name")
	preset := fs.String("preset", defaultPreset, "KMR preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/karpmillerrosenberg-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKMRScan(args []string) {
	runRemoteKMRCommon("karpmillerrosenberg-scan", "unique_span_correlation", args)
}

func runRemoteKMRDriftDrill(args []string) {
	runRemoteKMRCommon("karpmillerrosenberg-drift-drill", "warn_repeated_poll_motif", args)
}

func runRemoteKMRStormDrill(args []string) {
	runRemoteKMRCommon("karpmillerrosenberg-storm-drill", "storm_livelock_trace_cycle", args)
}

func runRemoteKMRList(args []string) {
	runRemoteSimpleOrgGet("karpmillerrosenberg-list", "/api/v1/karpmillerrosenberg-scans", args)
}

func runRemoteLevinUCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "levinu-v80", "LevinU planner name")
	preset := fs.String("preset", defaultPreset, "LevinU preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/levinu-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteLevinUSolve(args []string) {
	runRemoteLevinUCommon("levinu-solve", "convergent_logarithmic_sla_tail", args)
}

func runRemoteLevinUMarginDrill(args []string) {
	runRemoteLevinUCommon("levinu-margin-drill", "warn_harmonic_amortization_margin", args)
}

func runRemoteLevinUOvercapDrill(args []string) {
	runRemoteLevinUCommon("levinu-overcap-drill", "overcap_logarithmic_tail_breach", args)
}

func runRemoteLevinUList(args []string) {
	runRemoteSimpleOrgGet("levinu-list", "/api/v1/levinu-plans", args)
}

func runRemoteBCMCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "bcm-v81", "BCM scanner name")
	preset := fs.String("preset", defaultPreset, "BCM preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/breslauercolussimignosi-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBCMCertify(args []string) {
	runRemoteBCMCommon("breslauercolussimignosi-certify", "clean_constant_space_elf", args)
}

func runRemoteBCMWarnDrill(args []string) {
	runRemoteBCMCommon("breslauercolussimignosi-warn-drill", "warn_rwx_segment_drift", args)
}

func runRemoteBCMBreachDrill(args []string) {
	runRemoteBCMCommon("breslauercolussimignosi-breach-drill", "breach_got_plt_hijack", args)
}

func runRemoteBCMList(args []string) {
	runRemoteSimpleOrgGet("breslauercolussimignosi-list", "/api/v1/breslauercolussimignosi-proofs", args)
}

func runRemoteGoldbergRaoCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "goldbergrao-v81", "GoldbergRao topology name")
	preset := fs.String("preset", defaultPreset, "GoldbergRao preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/goldbergrao-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGoldbergRaoCertify(args []string) {
	runRemoteGoldbergRaoCommon("goldbergrao-certify", "resilient_binary_blocking_trunk", args)
}

func runRemoteGoldbergRaoMarginDrill(args []string) {
	runRemoteGoldbergRaoCommon("goldbergrao-margin-drill", "warn_binary_trunk_margin", args)
}

func runRemoteGoldbergRaoChokeDrill(args []string) {
	runRemoteGoldbergRaoCommon("goldbergrao-choke-drill", "choke_trunk_cut_breach", args)
}

func runRemoteGoldbergRaoList(args []string) {
	runRemoteSimpleOrgGet("goldbergrao-list", "/api/v1/goldbergrao-proofs", args)
}

func runRemoteGusfieldTandemCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "gusfieldtandem-v81", "GusfieldTandem scanner name")
	preset := fs.String("preset", defaultPreset, "GusfieldTandem preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/gusfieldtandem-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGusfieldTandemScan(args []string) {
	runRemoteGusfieldTandemCommon("gusfieldtandem-scan", "squarefree_span_pipeline", args)
}

func runRemoteGusfieldTandemDriftDrill(args []string) {
	runRemoteGusfieldTandemCommon("gusfieldtandem-drift-drill", "warn_tandem_backoff_echo", args)
}

func runRemoteGusfieldTandemStormDrill(args []string) {
	runRemoteGusfieldTandemCommon("gusfieldtandem-storm-drill", "storm_tandem_cascade_loop", args)
}

func runRemoteGusfieldTandemList(args []string) {
	runRemoteSimpleOrgGet("gusfieldtandem-list", "/api/v1/gusfieldtandem-scans", args)
}

func runRemoteWenigerCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "weniger-v81", "Weniger planner name")
	preset := fs.String("preset", defaultPreset, "Weniger preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/weniger-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteWenigerSolve(args []string) {
	runRemoteWenigerCommon("weniger-solve", "resummed_euler_burst_sla", args)
}

func runRemoteWenigerMarginDrill(args []string) {
	runRemoteWenigerCommon("weniger-margin-drill", "warn_pochhammer_burst_margin", args)
}

func runRemoteWenigerOvercapDrill(args []string) {
	runRemoteWenigerCommon("weniger-overcap-drill", "overcap_divergent_burst_breach", args)
}

func runRemoteWenigerList(args []string) {
	runRemoteSimpleOrgGet("weniger-list", "/api/v1/weniger-plans", args)
}

func runRemoteColussiGalilCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "colussigalil-v82", "ColussiGalil scanner name")
	preset := fs.String("preset", defaultPreset, "ColussiGalil preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/colussigalil-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteColussiGalilCertify(args []string) {
	runRemoteColussiGalilCommon("colussigalil-certify", "clean_seccomp_bpf_audit", args)
}

func runRemoteColussiGalilWarnDrill(args []string) {
	runRemoteColussiGalilCommon("colussigalil-warn-drill", "warn_ptrace_drift_audit", args)
}

func runRemoteColussiGalilBreachDrill(args []string) {
	runRemoteColussiGalilCommon("colussigalil-breach-drill", "breach_compromised_syscall_audit", args)
}

func runRemoteColussiGalilList(args []string) {
	runRemoteSimpleOrgGet("colussigalil-list", "/api/v1/colussigalil-proofs", args)
}

func runRemoteCherkasskyGoldbergCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "cherkasskygoldberg-v82", "CherkasskyGoldberg topology name")
	preset := fs.String("preset", defaultPreset, "CherkasskyGoldberg preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/cherkasskygoldberg-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCherkasskyGoldbergCertify(args []string) {
	runRemoteCherkasskyGoldbergCommon("cherkasskygoldberg-certify", "resilient_anycast_mesh", args)
}

func runRemoteCherkasskyGoldbergMarginDrill(args []string) {
	runRemoteCherkasskyGoldbergCommon("cherkasskygoldberg-margin-drill", "warn_trunk_margin_squeeze", args)
}

func runRemoteCherkasskyGoldbergChokeDrill(args []string) {
	runRemoteCherkasskyGoldbergCommon("cherkasskygoldberg-choke-drill", "choke_severed_backbone_cut", args)
}

func runRemoteCherkasskyGoldbergList(args []string) {
	runRemoteSimpleOrgGet("cherkasskygoldberg-list", "/api/v1/cherkasskygoldberg-proofs", args)
}

func runRemoteSmythRunCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "smythrun-v82", "SmythRun scanner name")
	preset := fs.String("preset", defaultPreset, "SmythRun preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/smythrun-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSmythRunScan(args []string) {
	runRemoteSmythRunCommon("smythrun-scan", "clean_aperiodic_span_trace", args)
}

func runRemoteSmythRunDriftDrill(args []string) {
	runRemoteSmythRunCommon("smythrun-drift-drill", "warn_retry_run_echo", args)
}

func runRemoteSmythRunStormDrill(args []string) {
	runRemoteSmythRunCommon("smythrun-storm-drill", "storm_runaway_lyndon_cascade", args)
}

func runRemoteSmythRunList(args []string) {
	runRemoteSimpleOrgGet("smythrun-list", "/api/v1/smythrun-scans", args)
}

func runRemoteBorweinCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "borwein-v82", "Borwein planner name")
	preset := fs.String("preset", defaultPreset, "Borwein preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/borwein-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBorweinSolve(args []string) {
	runRemoteBorweinCommon("borwein-solve", "chebyshev_rebate_equilibrium", args)
}

func runRemoteBorweinMarginDrill(args []string) {
	runRemoteBorweinCommon("borwein-margin-drill", "warn_chebyshev_cap_margin", args)
}

func runRemoteBorweinOvercapDrill(args []string) {
	runRemoteBorweinCommon("borwein-overcap-drill", "overcap_chebyshev_burn_breach", args)
}

func runRemoteBorweinList(args []string) {
	runRemoteSimpleOrgGet("borwein-list", "/api/v1/borwein-plans", args)
}

func runRemoteCrochemoreRipostaCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "crochemoreriposta-v83", "CrochemoreRiposta scanner name")
	preset := fs.String("preset", defaultPreset, "CrochemoreRiposta preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/crochemoreriposta-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCrochemoreRipostaCertify(args []string) {
	runRemoteCrochemoreRipostaCommon("crochemoreriposta-certify", "clean_apparmor_lsm_stream", args)
}

func runRemoteCrochemoreRipostaWarnDrill(args []string) {
	runRemoteCrochemoreRipostaCommon("crochemoreriposta-warn-drill", "warn_cap_sys_admin_probe", args)
}

func runRemoteCrochemoreRipostaBreachDrill(args []string) {
	runRemoteCrochemoreRipostaCommon("crochemoreriposta-breach-drill", "breach_kernel_module_load", args)
}

func runRemoteCrochemoreRipostaList(args []string) {
	runRemoteSimpleOrgGet("crochemoreriposta-list", "/api/v1/crochemoreriposta-proofs", args)
}

func runRemoteOrlinMaxFlowCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "orlinmaxflow-v83", "OrlinMaxFlow topology name")
	preset := fs.String("preset", defaultPreset, "OrlinMaxFlow preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/orlinmaxflow-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteOrlinMaxFlowCertify(args []string) {
	runRemoteOrlinMaxFlowCommon("orlinmaxflow-certify", "compact_abundant_fabric", args)
}

func runRemoteOrlinMaxFlowMarginDrill(args []string) {
	runRemoteOrlinMaxFlowCommon("orlinmaxflow-margin-drill", "warn_compact_edge_margin", args)
}

func runRemoteOrlinMaxFlowChokeDrill(args []string) {
	runRemoteOrlinMaxFlowCommon("orlinmaxflow-choke-drill", "choke_compact_fabric_cut", args)
}

func runRemoteOrlinMaxFlowList(args []string) {
	runRemoteSimpleOrgGet("orlinmaxflow-list", "/api/v1/orlinmaxflow-proofs", args)
}

func runRemoteFranekSmythCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "franeksmyth-v83", "FranekSmyth scanner name")
	preset := fs.String("preset", defaultPreset, "FranekSmyth preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/franeksmyth-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFranekSmythScan(args []string) {
	runRemoteFranekSmythCommon("franeksmyth-scan", "clean_subcubic_spans", args)
}

func runRemoteFranekSmythDriftDrill(args []string) {
	runRemoteFranekSmythCommon("franeksmyth-drift-drill", "warn_cubic_backoff_burst", args)
}

func runRemoteFranekSmythStormDrill(args []string) {
	runRemoteFranekSmythCommon("franeksmyth-storm-drill", "storm_cubic_square_saturation", args)
}

func runRemoteFranekSmythList(args []string) {
	runRemoteSimpleOrgGet("franeksmyth-list", "/api/v1/franeksmyth-scans", args)
}

func runRemoteHomeierCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "homeier-540th-v83", "Homeier planner name")
	preset := fs.String("preset", defaultPreset, "Homeier preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/homeier-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteHomeierSolve(args []string) {
	runRemoteHomeierCommon("homeier-solve", "homeier_j_horizon_equilibrium", args)
}

func runRemoteHomeierMarginDrill(args []string) {
	runRemoteHomeierCommon("homeier-margin-drill", "warn_homeier_j_cap_margin", args)
}

func runRemoteHomeierOvercapDrill(args []string) {
	runRemoteHomeierCommon("homeier-overcap-drill", "overcap_homeier_j_breach", args)
}

func runRemoteHomeierList(args []string) {
	runRemoteSimpleOrgGet("homeier-list", "/api/v1/homeier-plans", args)
}

func runRemoteTwoAlphabetCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "twoalphabet-v84", "TwoAlphabet scanner name")
	preset := fs.String("preset", defaultPreset, "TwoAlphabet preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/twoalphabet-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTwoAlphabetCertify(args []string) {
	runRemoteTwoAlphabetCommon("twoalphabet-certify", "clean_ordered_seccomp_stream", args)
}

func runRemoteTwoAlphabetWarnDrill(args []string) {
	runRemoteTwoAlphabetCommon("twoalphabet-warn-drill", "warn_ptrace_attach_probe", args)
}

func runRemoteTwoAlphabetBreachDrill(args []string) {
	runRemoteTwoAlphabetCommon("twoalphabet-breach-drill", "breach_bpf_prog_load_escape", args)
}

func runRemoteTwoAlphabetList(args []string) {
	runRemoteSimpleOrgGet("twoalphabet-list", "/api/v1/twoalphabet-proofs", args)
}

func runRemoteKingRaoCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "kingrao-v84", "KingRao topology name")
	preset := fs.String("preset", defaultPreset, "KingRao preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/kingrao-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKingRaoCertify(args []string) {
	runRemoteKingRaoCommon("kingrao-certify", "designated_game_fabric_optimal", args)
}

func runRemoteKingRaoMarginDrill(args []string) {
	runRemoteKingRaoCommon("kingrao-margin-drill", "warn_designated_edge_margin", args)
}

func runRemoteKingRaoChokeDrill(args []string) {
	runRemoteKingRaoCommon("kingrao-choke-drill", "choke_designated_fabric_cut", args)
}

func runRemoteKingRaoList(args []string) {
	runRemoteSimpleOrgGet("kingrao-list", "/api/v1/kingrao-proofs", args)
}

func runRemoteDeolindaLyndonCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "deolindalyndon-v84", "DeolindaLyndon scanner name")
	preset := fs.String("preset", defaultPreset, "DeolindaLyndon preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/deolindalyndon-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteDeolindaLyndonScan(args []string) {
	runRemoteDeolindaLyndonCommon("deolindalyndon-scan", "clean_lyndon_tree_traces", args)
}

func runRemoteDeolindaLyndonDriftDrill(args []string) {
	runRemoteDeolindaLyndonCommon("deolindalyndon-drift-drill", "warn_lyndon_right_split_echo", args)
}

func runRemoteDeolindaLyndonStormDrill(args []string) {
	runRemoteDeolindaLyndonCommon("deolindalyndon-storm-drill", "storm_lyndon_tree_cascade", args)
}

func runRemoteDeolindaLyndonList(args []string) {
	runRemoteSimpleOrgGet("deolindalyndon-list", "/api/v1/deolindalyndon-scans", args)
}

func runRemoteSidiWCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "sidiw-v84", "SidiW planner name")
	preset := fs.String("preset", defaultPreset, "SidiW preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/sidiw-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSidiWSolve(args []string) {
	runRemoteSidiWCommon("sidiw-solve", "sidi_w_asymptotic_equilibrium", args)
}

func runRemoteSidiWMarginDrill(args []string) {
	runRemoteSidiWCommon("sidiw-margin-drill", "warn_sidi_w_cap_margin", args)
}

func runRemoteSidiWOvercapDrill(args []string) {
	runRemoteSidiWCommon("sidiw-overcap-drill", "overcap_sidi_w_breach", args)
}

func runRemoteSidiWList(args []string) {
	runRemoteSimpleOrgGet("sidiw-list", "/api/v1/sidiw-plans", args)
}

func runRemoteCrochemoreRytterCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "crochemorerytter-v85", "CrochemoreRytter scanner name")
	preset := fs.String("preset", defaultPreset, "CrochemoreRytter preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/crochemorerytter-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCrochemoreRytterCertify(args []string) {
	runRemoteCrochemoreRytterCommon("crochemorerytter-certify", "clean_prefix_cube_lsm", args)
}

func runRemoteCrochemoreRytterWarnDrill(args []string) {
	runRemoteCrochemoreRytterCommon("crochemorerytter-warn-drill", "warn_userns_clone_cube_drift", args)
}

func runRemoteCrochemoreRytterBreachDrill(args []string) {
	runRemoteCrochemoreRytterCommon("crochemorerytter-breach-drill", "breach_kexec_file_load_escape", args)
}

func runRemoteCrochemoreRytterList(args []string) {
	runRemoteSimpleOrgGet("crochemorerytter-list", "/api/v1/crochemorerytter-proofs", args)
}

func runRemotePreflowPushCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "preflowpush-v85", "PreflowPush topology name")
	preset := fs.String("preset", defaultPreset, "PreflowPush preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/preflowpush-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemotePreflowPushCertify(args []string) {
	runRemotePreflowPushCommon("preflowpush-certify", "excess_scaling_fabric_optimal", args)
}

func runRemotePreflowPushMarginDrill(args []string) {
	runRemotePreflowPushCommon("preflowpush-margin-drill", "warn_excess_scaling_margin", args)
}

func runRemotePreflowPushChokeDrill(args []string) {
	runRemotePreflowPushCommon("preflowpush-choke-drill", "choke_excess_scaling_cut", args)
}

func runRemotePreflowPushList(args []string) {
	runRemoteSimpleOrgGet("preflowpush-list", "/api/v1/preflowpush-proofs", args)
}

func runRemoteBannaiStirlingCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "bannaistirling-v85", "BannaiStirling scanner name")
	preset := fs.String("preset", defaultPreset, "BannaiStirling preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/bannaistirling-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBannaiStirlingScan(args []string) {
	runRemoteBannaiStirlingCommon("bannaistirling-scan", "clean_high_entropy_attractor", args)
}

func runRemoteBannaiStirlingDriftDrill(args []string) {
	runRemoteBannaiStirlingCommon("bannaistirling-drift-drill", "warn_repetitive_attractor_collapse", args)
}

func runRemoteBannaiStirlingStormDrill(args []string) {
	runRemoteBannaiStirlingCommon("bannaistirling-storm-drill", "storm_degenerate_lz_attractor", args)
}

func runRemoteBannaiStirlingList(args []string) {
	runRemoteSimpleOrgGet("bannaistirling-list", "/api/v1/bannaistirling-scans", args)
}

func runRemoteLevinUTransformCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "levinutransform-v85", "LevinUTransform planner name")
	preset := fs.String("preset", defaultPreset, "LevinUTransform preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/levinutransform-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteLevinUTransformSolve(args []string) {
	runRemoteLevinUTransformCommon("levinutransform-solve", "levin_dm_horizon_equilibrium", args)
}

func runRemoteLevinUTransformMarginDrill(args []string) {
	runRemoteLevinUTransformCommon("levinutransform-margin-drill", "warn_levin_dm_cap_margin", args)
}

func runRemoteLevinUTransformOvercapDrill(args []string) {
	runRemoteLevinUTransformCommon("levinutransform-overcap-drill", "overcap_levin_dm_breach", args)
}

func runRemoteLevinUTransformList(args []string) {
	runRemoteSimpleOrgGet("levinutransform-list", "/api/v1/levinutransform-plans", args)
}

func runRemoteGalilAmirCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "galilamir-v86", "GalilAmir scanner name")
	preset := fs.String("preset", defaultPreset, "GalilAmir preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/galilamir-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGalilAmirCertify(args []string) {
	runRemoteGalilAmirCommon("galilamir-certify", "clean_witness_duel_lsm", args)
}

func runRemoteGalilAmirWarnDrill(args []string) {
	runRemoteGalilAmirCommon("galilamir-warn-drill", "warn_seccomp_notif_duel_drift", args)
}

func runRemoteGalilAmirBreachDrill(args []string) {
	runRemoteGalilAmirCommon("galilamir-breach-drill", "breach_finit_module_escape", args)
}

func runRemoteGalilAmirList(args []string) {
	runRemoteSimpleOrgGet("galilamir-list", "/api/v1/galilamir-proofs", args)
}

func runRemoteMKMFlowCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "mkmflow-550th-v86", "MKMFlow topology name")
	preset := fs.String("preset", defaultPreset, "MKMFlow preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/mkmflow-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMKMFlowCertify(args []string) {
	runRemoteMKMFlowCommon("mkmflow-certify", "mkm_potential_fabric_optimal", args)
}

func runRemoteMKMFlowMarginDrill(args []string) {
	runRemoteMKMFlowCommon("mkmflow-margin-drill", "warn_mkm_potential_margin", args)
}

func runRemoteMKMFlowChokeDrill(args []string) {
	runRemoteMKMFlowCommon("mkmflow-choke-drill", "choke_mkm_potential_cut", args)
}

func runRemoteMKMFlowList(args []string) {
	runRemoteSimpleOrgGet("mkmflow-list", "/api/v1/mkmflow-proofs", args)
}

func runRemoteKolpakovRunsCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "kolpakovruns-v86", "KolpakovRuns scanner name")
	preset := fs.String("preset", defaultPreset, "KolpakovRuns preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/kolpakovruns-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKolpakovRunsScan(args []string) {
	runRemoteKolpakovRunsCommon("kolpakovruns-scan", "clean_aperiodic_gapped_traces", args)
}

func runRemoteKolpakovRunsDriftDrill(args []string) {
	runRemoteKolpakovRunsCommon("kolpakovruns-drift-drill", "warn_gapped_retry_echo", args)
}

func runRemoteKolpakovRunsStormDrill(args []string) {
	runRemoteKolpakovRunsCommon("kolpakovruns-storm-drill", "storm_periodic_gapped_cascade", args)
}

func runRemoteKolpakovRunsList(args []string) {
	runRemoteSimpleOrgGet("kolpakovruns-list", "/api/v1/kolpakovruns-scans", args)
}

func runRemoteBrezinShanksCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "brezinshanks-v86", "BrezinShanks planner name")
	preset := fs.String("preset", defaultPreset, "BrezinShanks preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/brezinshanks-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBrezinShanksSolve(args []string) {
	runRemoteBrezinShanksCommon("brezinshanks-solve", "theta_lozenge_equilibrium", args)
}

func runRemoteBrezinShanksMarginDrill(args []string) {
	runRemoteBrezinShanksCommon("brezinshanks-margin-drill", "warn_theta_cap_margin", args)
}

func runRemoteBrezinShanksOvercapDrill(args []string) {
	runRemoteBrezinShanksCommon("brezinshanks-overcap-drill", "overcap_theta_breach", args)
}

func runRemoteBrezinShanksList(args []string) {
	runRemoteSimpleOrgGet("brezinshanks-list", "/api/v1/brezinshanks-plans", args)
}

func runRemoteVishkinWitnessCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "vishkinwitness-v87", "VishkinWitness scanner name")
	preset := fs.String("preset", defaultPreset, "VishkinWitness preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/vishkinwitness-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteVishkinWitnessCertify(args []string) {
	runRemoteVishkinWitnessCommon("vishkinwitness-certify", "clean_deterministic_sample_lsm", args)
}

func runRemoteVishkinWitnessWarnDrill(args []string) {
	runRemoteVishkinWitnessCommon("vishkinwitness-warn-drill", "warn_bpf_probe_write_sample", args)
}

func runRemoteVishkinWitnessBreachDrill(args []string) {
	runRemoteVishkinWitnessCommon("vishkinwitness-breach-drill", "breach_ptrace_pid1_escape", args)
}

func runRemoteVishkinWitnessList(args []string) {
	runRemoteSimpleOrgGet("vishkinwitness-list", "/api/v1/vishkinwitness-proofs", args)
}

func runRemoteKarzanovFlowCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "karzanovflow-v87", "KarzanovFlow topology name")
	preset := fs.String("preset", defaultPreset, "KarzanovFlow preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/karzanovflow-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKarzanovFlowCertify(args []string) {
	runRemoteKarzanovFlowCommon("karzanovflow-certify", "karzanov_wave_fabric_optimal", args)
}

func runRemoteKarzanovFlowMarginDrill(args []string) {
	runRemoteKarzanovFlowCommon("karzanovflow-margin-drill", "warn_karzanov_wave_margin", args)
}

func runRemoteKarzanovFlowChokeDrill(args []string) {
	runRemoteKarzanovFlowCommon("karzanovflow-choke-drill", "choke_karzanov_wave_cut", args)
}

func runRemoteKarzanovFlowList(args []string) {
	runRemoteSimpleOrgGet("karzanovflow-list", "/api/v1/karzanovflow-proofs", args)
}

func runRemoteMainLorentzRunsCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "mainlorentzruns-v87", "MainLorentzRuns scanner name")
	preset := fs.String("preset", defaultPreset, "MainLorentzRuns preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/mainlorentzruns-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMainLorentzRunsScan(args []string) {
	runRemoteMainLorentzRunsCommon("mainlorentzruns-scan", "clean_squarefree_thuemorse", args)
}

func runRemoteMainLorentzRunsDriftDrill(args []string) {
	runRemoteMainLorentzRunsCommon("mainlorentzruns-drift-drill", "warn_tandem_retry_square", args)
}

func runRemoteMainLorentzRunsStormDrill(args []string) {
	runRemoteMainLorentzRunsCommon("mainlorentzruns-storm-drill", "storm_cascading_square_burst", args)
}

func runRemoteMainLorentzRunsList(args []string) {
	runRemoteSimpleOrgGet("mainlorentzruns-list", "/api/v1/mainlorentzruns-scans", args)
}

func runRemoteLubkinWCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "lubkinw-v87", "LubkinW planner name")
	preset := fs.String("preset", defaultPreset, "LubkinW preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/lubkinw-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteLubkinWSolve(args []string) {
	runRemoteLubkinWCommon("lubkinw-solve", "lubkin_w_horizon_equilibrium", args)
}

func runRemoteLubkinWMarginDrill(args []string) {
	runRemoteLubkinWCommon("lubkinw-margin-drill", "warn_lubkin_w_cap_margin", args)
}

func runRemoteLubkinWOvercapDrill(args []string) {
	runRemoteLubkinWCommon("lubkinw-overcap-drill", "overcap_lubkin_w_breach", args)
}

func runRemoteLubkinWList(args []string) {
	runRemoteSimpleOrgGet("lubkinw-list", "/api/v1/lubkinw-plans", args)
}

func runRemoteColeDuelCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "coleduel-v88", "ColeDuel scanner name")
	preset := fs.String("preset", defaultPreset, "ColeDuel preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/coleduel-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteColeDuelCertify(args []string) {
	runRemoteColeDuelCommon("coleduel-certify", "clean_cole_harmonic_lsm", args)
}

func runRemoteColeDuelWarnDrill(args []string) {
	runRemoteColeDuelCommon("coleduel-warn-drill", "warn_io_uring_sqpoll_drift", args)
}

func runRemoteColeDuelBreachDrill(args []string) {
	runRemoteColeDuelCommon("coleduel-breach-drill", "breach_kprobe_cred_escape", args)
}

func runRemoteColeDuelList(args []string) {
	runRemoteSimpleOrgGet("coleduel-list", "/api/v1/coleduel-proofs", args)
}

func runRemoteCheriyanFlowCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "cheriyanflow-v88", "CheriyanFlow topology name")
	preset := fs.String("preset", defaultPreset, "CheriyanFlow preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/cheriyanflow-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCheriyanFlowCertify(args []string) {
	runRemoteCheriyanFlowCommon("cheriyanflow-certify", "cheriyan_highest_label_optimal", args)
}

func runRemoteCheriyanFlowMarginDrill(args []string) {
	runRemoteCheriyanFlowCommon("cheriyanflow-margin-drill", "warn_cheriyan_gap_margin", args)
}

func runRemoteCheriyanFlowChokeDrill(args []string) {
	runRemoteCheriyanFlowCommon("cheriyanflow-choke-drill", "choke_cheriyan_mincut_breach", args)
}

func runRemoteCheriyanFlowList(args []string) {
	runRemoteSimpleOrgGet("cheriyanflow-list", "/api/v1/cheriyanflow-proofs", args)
}

func runRemoteCrochemoreIliopoulosCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "crochemoreiliopoulos-v88", "CrochemoreIliopoulos scanner name")
	preset := fs.String("preset", defaultPreset, "CrochemoreIliopoulos preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/crochemoreiliopoulos-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCrochemoreIliopoulosScan(args []string) {
	runRemoteCrochemoreIliopoulosCommon("crochemoreiliopoulos-scan", "clean_lyndon_cubic_free_traces", args)
}

func runRemoteCrochemoreIliopoulosDriftDrill(args []string) {
	runRemoteCrochemoreIliopoulosCommon("crochemoreiliopoulos-drift-drill", "warn_cubic_retry_oscillation", args)
}

func runRemoteCrochemoreIliopoulosStormDrill(args []string) {
	runRemoteCrochemoreIliopoulosCommon("crochemoreiliopoulos-storm-drill", "storm_cubic_run_cascade", args)
}

func runRemoteCrochemoreIliopoulosList(args []string) {
	runRemoteSimpleOrgGet("crochemoreiliopoulos-list", "/api/v1/crochemoreiliopoulos-scans", args)
}

func runRemoteWynnRhoCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "wynnrho-milestone-560-v88", "WynnRho planner name")
	preset := fs.String("preset", defaultPreset, "WynnRho preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/wynnrho-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteWynnRhoSolve(args []string) {
	runRemoteWynnRhoCommon("wynnrho-solve", "wynn_rho_milestone_560_equilibrium", args)
}

func runRemoteWynnRhoMarginDrill(args []string) {
	runRemoteWynnRhoCommon("wynnrho-margin-drill", "warn_wynn_rho_cap_margin", args)
}

func runRemoteWynnRhoOvercapDrill(args []string) {
	runRemoteWynnRhoCommon("wynnrho-overcap-drill", "overcap_wynn_rho_breach", args)
}

func runRemoteWynnRhoList(args []string) {
	runRemoteSimpleOrgGet("wynnrho-list", "/api/v1/wynnrho-plans", args)
}

func runRemoteBreslauerDuelCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "breslauerduel-v89", "BreslauerDuel scanner name")
	preset := fs.String("preset", defaultPreset, "BreslauerDuel preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/breslauerduel-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBreslauerDuelCertify(args []string) {
	runRemoteBreslauerDuelCommon("breslauerduel-certify", "clean_breslauer_colussi_lsm", args)
}

func runRemoteBreslauerDuelWarnDrill(args []string) {
	runRemoteBreslauerDuelCommon("breslauerduel-warn-drill", "warn_breslauer_sqpoll_drift", args)
}

func runRemoteBreslauerDuelBreachDrill(args []string) {
	runRemoteBreslauerDuelCommon("breslauerduel-breach-drill", "breach_breslauer_cred_escape", args)
}

func runRemoteBreslauerDuelList(args []string) {
	runRemoteSimpleOrgGet("breslauerduel-list", "/api/v1/breslauerduel-proofs", args)
}

func runRemoteAhujaOrlinFlowCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "ahujaorlinflow-v89", "AhujaOrlinFlow topology name")
	preset := fs.String("preset", defaultPreset, "AhujaOrlinFlow preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/ahujaorlinflow-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteAhujaOrlinFlowCertify(args []string) {
	runRemoteAhujaOrlinFlowCommon("ahujaorlinflow-certify", "ahuja_orlin_excess_scaling_optimal", args)
}

func runRemoteAhujaOrlinFlowMarginDrill(args []string) {
	runRemoteAhujaOrlinFlowCommon("ahujaorlinflow-margin-drill", "warn_ahuja_orlin_scaling_margin", args)
}

func runRemoteAhujaOrlinFlowChokeDrill(args []string) {
	runRemoteAhujaOrlinFlowCommon("ahujaorlinflow-choke-drill", "choke_ahuja_orlin_mincut_breach", args)
}

func runRemoteAhujaOrlinFlowList(args []string) {
	runRemoteSimpleOrgGet("ahujaorlinflow-list", "/api/v1/ahujaorlinflow-proofs", args)
}

func runRemoteBannaiKubicaCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "bannaikubica-v89", "BannaiKubica scanner name")
	preset := fs.String("preset", defaultPreset, "BannaiKubica preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/bannaikubica-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBannaiKubicaScan(args []string) {
	runRemoteBannaiKubicaCommon("bannaikubica-scan", "clean_lyndon_tree_runs_traces", args)
}

func runRemoteBannaiKubicaDriftDrill(args []string) {
	runRemoteBannaiKubicaCommon("bannaikubica-drift-drill", "warn_lyndon_tree_retry_oscillation", args)
}

func runRemoteBannaiKubicaStormDrill(args []string) {
	runRemoteBannaiKubicaCommon("bannaikubica-storm-drill", "storm_lyndon_tree_run_cascade", args)
}

func runRemoteBannaiKubicaList(args []string) {
	runRemoteSimpleOrgGet("bannaikubica-list", "/api/v1/bannaikubica-scans", args)
}

func runRemoteLevinUTransCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "levinutrans-v89", "LevinUTrans planner name")
	preset := fs.String("preset", defaultPreset, "LevinUTrans preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/levinutrans-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteLevinUTransSolve(args []string) {
	runRemoteLevinUTransCommon("levinutrans-solve", "levin_tuv_horizon_equilibrium", args)
}

func runRemoteLevinUTransMarginDrill(args []string) {
	runRemoteLevinUTransCommon("levinutrans-margin-drill", "warn_levin_tuv_cap_margin", args)
}

func runRemoteLevinUTransOvercapDrill(args []string) {
	runRemoteLevinUTransCommon("levinutrans-overcap-drill", "overcap_levin_tuv_breach", args)
}

func runRemoteLevinUTransList(args []string) {
	runRemoteSimpleOrgGet("levinutrans-list", "/api/v1/levinutrans-plans", args)
}

// ============================================================================
// Wave 86 Remote CLI Commands (565..568: GalilPark, GabowScaling, BadkobehRuns, SidiDTrans)
// ============================================================================

func runRemoteGalilParkCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "galilpark-v90", "GalilPark scanner name")
	preset := fs.String("preset", defaultPreset, "GalilPark preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/galilpark-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*serverID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGalilParkCertify(args []string) {
	runRemoteGalilParkCommon("galilpark-certify", "clean_galilpark_witnessfree_bpf", args)
}

func runRemoteGalilParkWarnDrill(args []string) {
	runRemoteGalilParkCommon("galilpark-warn-drill", "warn_galilpark_ptrace_drift", args)
}

func runRemoteGalilParkBreachDrill(args []string) {
	runRemoteGalilParkCommon("galilpark-breach-drill", "breach_galilpark_userfaultfd_escape", args)
}

func runRemoteGalilParkList(args []string) {
	runRemoteSimpleOrgGet("galilpark-list", "/api/v1/galilpark-proofs", args)
}

func runRemoteGabowScalingCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	serverID := fs.String("server-id", "", "Optional target enrolled Server ID")
	name := fs.String("name", "gabowscaling-v90", "GabowScaling topology name")
	preset := fs.String("preset", defaultPreset, "GabowScaling preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/gabowscaling-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*serverID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGabowScalingCertify(args []string) {
	runRemoteGabowScalingCommon("gabowscaling-certify", "gabow_bit_scaling_optimal", args)
}

func runRemoteGabowScalingMarginDrill(args []string) {
	runRemoteGabowScalingCommon("gabowscaling-margin-drill", "warn_gabow_bit_scaling_margin", args)
}

func runRemoteGabowScalingChokeDrill(args []string) {
	runRemoteGabowScalingCommon("gabowscaling-choke-drill", "choke_gabow_bit_scaling_cut", args)
}

func runRemoteGabowScalingList(args []string) {
	runRemoteSimpleOrgGet("gabowscaling-list", "/api/v1/gabowscaling-proofs", args)
}

func runRemoteBadkobehRunsCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "badkobehruns-v90", "BadkobehRuns scanner name")
	preset := fs.String("preset", defaultPreset, "BadkobehRuns preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/badkobehruns-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBadkobehRunsScan(args []string) {
	runRemoteBadkobehRunsCommon("badkobehruns-scan", "clean_badkobeh_minsquare_traces", args)
}

func runRemoteBadkobehRunsDriftDrill(args []string) {
	runRemoteBadkobehRunsCommon("badkobehruns-drift-drill", "warn_badkobeh_square_oscillation", args)
}

func runRemoteBadkobehRunsStormDrill(args []string) {
	runRemoteBadkobehRunsCommon("badkobehruns-storm-drill", "storm_badkobeh_minsquare_cascade", args)
}

func runRemoteBadkobehRunsList(args []string) {
	runRemoteSimpleOrgGet("badkobehruns-list", "/api/v1/badkobehruns-scans", args)
}

func runRemoteSidiDTransCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "sididtrans-v90", "SidiDTrans planner name")
	preset := fs.String("preset", defaultPreset, "SidiDTrans preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/sididtrans-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSidiDTransSolve(args []string) {
	runRemoteSidiDTransCommon("sididtrans-solve", "sidi_dm_oscillatory_equilibrium", args)
}

func runRemoteSidiDTransMarginDrill(args []string) {
	runRemoteSidiDTransCommon("sididtrans-margin-drill", "warn_sidi_dm_budget_margin", args)
}

func runRemoteSidiDTransOvercapDrill(args []string) {
	runRemoteSidiDTransCommon("sididtrans-overcap-drill", "overcap_sidi_dm_breach", args)
}

func runRemoteSidiDTransList(args []string) {
	runRemoteSimpleOrgGet("sididtrans-list", "/api/v1/sididtrans-plans", args)
}

// ============================================================================
// Wave 87 Remote CLI Subcommands (569..572 — Crossing the 570-Primitive Milestone!)
// ============================================================================

func runRemoteCrochemoreGalilCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target enrolled server ID")
	name := fs.String("name", "crochemoregalil-v91", "CrochemoreGalil scanner name")
	preset := fs.String("preset", defaultPreset, "CrochemoreGalil preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/crochemoregalil-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*srvID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCrochemoreGalilCertify(args []string) {
	runRemoteCrochemoreGalilCommon("crochemoregalil-certify", "clean_crochemoregalil_sixrussian_lsm", args)
}

func runRemoteCrochemoreGalilWarnDrill(args []string) {
	runRemoteCrochemoreGalilCommon("crochemoregalil-warn-drill", "warn_crochemoregalil_kprobe_drift", args)
}

func runRemoteCrochemoreGalilBreachDrill(args []string) {
	runRemoteCrochemoreGalilCommon("crochemoregalil-breach-drill", "breach_crochemoregalil_io_uring_escape", args)
}

func runRemoteCrochemoreGalilList(args []string) {
	runRemoteSimpleOrgGet("crochemoregalil-list", "/api/v1/crochemoregalil-proofs", args)
}

func runRemoteSleatorTarjanFlowCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target enrolled server ID")
	name := fs.String("name", "sleatortarjanflow-570th-v91", "SleatorTarjanFlow topology name")
	preset := fs.String("preset", defaultPreset, "SleatorTarjanFlow preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/sleatortarjanflow-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*srvID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSleatorTarjanFlowCertify(args []string) {
	runRemoteSleatorTarjanFlowCommon("sleatortarjanflow-certify", "sleator_tarjan_dynamic_tree_optimal", args)
}

func runRemoteSleatorTarjanFlowMarginDrill(args []string) {
	runRemoteSleatorTarjanFlowCommon("sleatortarjanflow-margin-drill", "warn_sleator_tarjan_tree_margin", args)
}

func runRemoteSleatorTarjanFlowChokeDrill(args []string) {
	runRemoteSleatorTarjanFlowCommon("sleatortarjanflow-choke-drill", "choke_sleator_tarjan_cut_breach", args)
}

func runRemoteSleatorTarjanFlowList(args []string) {
	runRemoteSimpleOrgGet("sleatortarjanflow-list", "/api/v1/sleatortarjanflow-proofs", args)
}

func runRemoteIliopoulosRunsCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "iliopoulosruns-v91", "IliopoulosRuns scanner name")
	preset := fs.String("preset", defaultPreset, "IliopoulosRuns preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/iliopoulosruns-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteIliopoulosRunsScan(args []string) {
	runRemoteIliopoulosRunsCommon("iliopoulosruns-scan", "clean_iliopoulos_threesquares_traces", args)
}

func runRemoteIliopoulosRunsDriftDrill(args []string) {
	runRemoteIliopoulosRunsCommon("iliopoulosruns-drift-drill", "warn_iliopoulos_threesquares_drift", args)
}

func runRemoteIliopoulosRunsStormDrill(args []string) {
	runRemoteIliopoulosRunsCommon("iliopoulosruns-storm-drill", "storm_iliopoulos_threesquares_cascade", args)
}

func runRemoteIliopoulosRunsList(args []string) {
	runRemoteSimpleOrgGet("iliopoulosruns-list", "/api/v1/iliopoulosruns-scans", args)
}

func runRemoteBrezinskiThieleCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "brezinskithiele-v91", "BrezinskiThiele planner name")
	preset := fs.String("preset", defaultPreset, "BrezinskiThiele preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/brezinskithiele-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBrezinskiThieleSolve(args []string) {
	runRemoteBrezinskiThieleCommon("brezinskithiele-solve", "brezinski_thiele_rational_equilibrium", args)
}

func runRemoteBrezinskiThieleMarginDrill(args []string) {
	runRemoteBrezinskiThieleCommon("brezinskithiele-margin-drill", "warn_brezinski_thiele_margin", args)
}

func runRemoteBrezinskiThieleOvercapDrill(args []string) {
	runRemoteBrezinskiThieleCommon("brezinskithiele-overcap-drill", "overcap_brezinski_thiele_breach", args)
}

func runRemoteBrezinskiThieleList(args []string) {
	runRemoteSimpleOrgGet("brezinskithiele-list", "/api/v1/brezinskithiele-plans", args)
}

// ============================================================================
// Wave 88 Remote CLI Subcommands (573..576)
// ============================================================================

func runRemoteGasieniecGalilCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target enrolled server ID")
	name := fs.String("name", "gasieniecgalil-v92", "GasieniecGalil scanner name")
	preset := fs.String("preset", defaultPreset, "GasieniecGalil preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/gasieniecgalil-proofs/certify", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"server_id":            strings.TrimSpace(*srvID),
		"scanner_name":         strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGasieniecGalilCertify(args []string) {
	runRemoteGasieniecGalilCommon("gasieniecgalil-certify", "clean_gasieniecgalil_kperiod_lsm", args)
}

func runRemoteGasieniecGalilWarnDrill(args []string) {
	runRemoteGasieniecGalilCommon("gasieniecgalil-warn-drill", "warn_gasieniecgalil_ptrace_drift", args)
}

func runRemoteGasieniecGalilBreachDrill(args []string) {
	runRemoteGasieniecGalilCommon("gasieniecgalil-breach-drill", "breach_gasieniecgalil_userns_escape", args)
}

func runRemoteGasieniecGalilList(args []string) {
	runRemoteSimpleOrgGet("gasieniecgalil-list", "/api/v1/gasieniecgalil-proofs", args)
}

func runRemoteGoldbergBlockingCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target enrolled server ID")
	name := fs.String("name", "goldbergblocking-v92", "GoldbergBlocking topology name")
	preset := fs.String("preset", defaultPreset, "GoldbergBlocking preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/goldbergblocking-proofs/certify", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"server_id":            strings.TrimSpace(*srvID),
		"topology_name":        strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGoldbergBlockingCertify(args []string) {
	runRemoteGoldbergBlockingCommon("goldbergblocking-certify", "goldberg_rao_binary_blocking_optimal", args)
}

func runRemoteGoldbergBlockingMarginDrill(args []string) {
	runRemoteGoldbergBlockingCommon("goldbergblocking-margin-drill", "warn_goldberg_blocking_margin", args)
}

func runRemoteGoldbergBlockingChokeDrill(args []string) {
	runRemoteGoldbergBlockingCommon("goldbergblocking-choke-drill", "choke_goldberg_blocking_cut_breach", args)
}

func runRemoteGoldbergBlockingList(args []string) {
	runRemoteSimpleOrgGet("goldbergblocking-list", "/api/v1/goldbergblocking-proofs", args)
}

func runRemoteRadoszewskiRunsCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "radoszewskiruns-v92", "RadoszewskiRuns scanner name")
	preset := fs.String("preset", defaultPreset, "RadoszewskiRuns preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/radoszewskiruns-scans/scan", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"scanner_name":         strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteRadoszewskiRunsScan(args []string) {
	runRemoteRadoszewskiRunsCommon("radoszewskiruns-scan", "clean_radoszewski_cubic_free_traces", args)
}

func runRemoteRadoszewskiRunsDriftDrill(args []string) {
	runRemoteRadoszewskiRunsCommon("radoszewskiruns-drift-drill", "warn_radoszewski_internal_period_drift", args)
}

func runRemoteRadoszewskiRunsStormDrill(args []string) {
	runRemoteRadoszewskiRunsCommon("radoszewskiruns-storm-drill", "storm_radoszewski_cubic_cascade", args)
}

func runRemoteRadoszewskiRunsList(args []string) {
	runRemoteSimpleOrgGet("radoszewskiruns-list", "/api/v1/radoszewskiruns-scans", args)
}

func runRemoteBrezinskiEpsilonCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "brezinskiepsilon-v92", "BrezinskiEpsilon planner name")
	preset := fs.String("preset", defaultPreset, "BrezinskiEpsilon preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/brezinskiepsilon-plans/solve", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"planner_name":         strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBrezinskiEpsilonSolve(args []string) {
	runRemoteBrezinskiEpsilonCommon("brezinskiepsilon-solve", "brezinski_vector_epsilon_equilibrium", args)
}

func runRemoteBrezinskiEpsilonMarginDrill(args []string) {
	runRemoteBrezinskiEpsilonCommon("brezinskiepsilon-margin-drill", "warn_brezinski_epsilon_margin", args)
}

func runRemoteBrezinskiEpsilonOvercapDrill(args []string) {
	runRemoteBrezinskiEpsilonCommon("brezinskiepsilon-overcap-drill", "overcap_brezinski_epsilon_breach", args)
}

func runRemoteBrezinskiEpsilonList(args []string) {
	runRemoteSimpleOrgGet("brezinskiepsilon-list", "/api/v1/brezinskiepsilon-plans", args)
}


// ============================================================================
// Wave 89 (577..580 — 580th Milestone!) Remote CLI Subcommands
// ============================================================================

func runRemoteKarpPrattCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target enrolled server ID")
	name := fs.String("name", "karppratt-v93", "KarpPratt scanner name")
	preset := fs.String("preset", defaultPreset, "KarpPratt preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/karppratt-proofs/certify", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"server_id":            strings.TrimSpace(*srvID),
		"scanner_name":         strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKarpPrattCertify(args []string) {
	runRemoteKarpPrattCommon("karppratt-certify", "clean_karp_pratt_realtime_lsm", args)
}

func runRemoteKarpPrattWarnDrill(args []string) {
	runRemoteKarpPrattCommon("karppratt-warn-drill", "degraded_karp_pratt_sqpoll_drift", args)
}

func runRemoteKarpPrattBreachDrill(args []string) {
	runRemoteKarpPrattCommon("karppratt-breach-drill", "adversarial_karp_pratt_escape_breach", args)
}

func runRemoteKarpPrattList(args []string) {
	runRemoteSimpleOrgGet("karppratt-list", "/api/v1/karppratt-proofs", args)
}

func runRemoteCherkasskyBlockingCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target enrolled server ID")
	name := fs.String("name", "cherkasskyblocking-v93", "CherkasskyBlocking topology name")
	preset := fs.String("preset", defaultPreset, "CherkasskyBlocking preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/cherkasskyblocking-proofs/certify", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"server_id":            strings.TrimSpace(*srvID),
		"topology_name":        strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCherkasskyBlockingCertify(args []string) {
	runRemoteCherkasskyBlockingCommon("cherkasskyblocking-certify", "cherkassky_goldberg_push_relabel_optimal", args)
}

func runRemoteCherkasskyBlockingMarginDrill(args []string) {
	runRemoteCherkasskyBlockingCommon("cherkasskyblocking-margin-drill", "cherkassky_goldberg_marginal_headroom_drift", args)
}

func runRemoteCherkasskyBlockingChokeDrill(args []string) {
	runRemoteCherkasskyBlockingCommon("cherkasskyblocking-choke-drill", "cherkassky_goldberg_cut_saturation_breach", args)
}

func runRemoteCherkasskyBlockingList(args []string) {
	runRemoteSimpleOrgGet("cherkasskyblocking-list", "/api/v1/cherkasskyblocking-proofs", args)
}

func runRemoteKubicaRunsCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "kubicaruns-v93", "KubicaRuns scanner name")
	preset := fs.String("preset", defaultPreset, "KubicaRuns preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/kubicaruns-scans/scan", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"scanner_name":         strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKubicaRunsScan(args []string) {
	runRemoteKubicaRunsCommon("kubicaruns-scan", "clean_kubica_lyndon_squares_traces", args)
}

func runRemoteKubicaRunsDriftDrill(args []string) {
	runRemoteKubicaRunsCommon("kubicaruns-drift-drill", "degraded_kubica_lyndon_mild_squares", args)
}

func runRemoteKubicaRunsStormDrill(args []string) {
	runRemoteKubicaRunsCommon("kubicaruns-storm-drill", "adversarial_kubica_lyndon_square_storm", args)
}

func runRemoteKubicaRunsList(args []string) {
	runRemoteSimpleOrgGet("kubicaruns-list", "/api/v1/kubicaruns-scans", args)
}

func runRemoteGraggBulirschCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "graggbulirsch-580th-v93", "GraggBulirsch planner name")
	preset := fs.String("preset", defaultPreset, "GraggBulirsch preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/graggbulirsch-plans/solve", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"planner_name":         strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGraggBulirschSolve(args []string) {
	runRemoteGraggBulirschCommon("graggbulirsch-solve", "gragg_bulirsch_stoer_580th_equilibrium", args)
}

func runRemoteGraggBulirschMarginDrill(args []string) {
	runRemoteGraggBulirschCommon("graggbulirsch-margin-drill", "gragg_bulirsch_elevated_utilization_warn", args)
}

func runRemoteGraggBulirschOvercapDrill(args []string) {
	runRemoteGraggBulirschCommon("graggbulirsch-overcap-drill", "gragg_bulirsch_horizon_cap_breach", args)
}

func runRemoteGraggBulirschList(args []string) {
	runRemoteSimpleOrgGet("graggbulirsch-list", "/api/v1/graggbulirsch-plans", args)
}

// ============================================================================
// Wave 90 Remote CLI Commands (581..584: SimonAutomaton, OrlinScaling, FraenkelSquares, StoerNeville)
// ============================================================================

func runRemoteSimonAutomatonCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target enrolled server ID")
	name := fs.String("name", "simonautomaton-v94", "SimonAutomaton scanner name")
	preset := fs.String("preset", defaultPreset, "SimonAutomaton preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/simonautomaton-proofs/certify", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"server_id":            strings.TrimSpace(*srvID),
		"scanner_name":         strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteSimonAutomatonCertify(args []string) {
	runRemoteSimonAutomatonCommon("simonautomaton-certify", "clean_simon_hancart_sparse_lsm", args)
}

func runRemoteSimonAutomatonWarnDrill(args []string) {
	runRemoteSimonAutomatonCommon("simonautomaton-warn-drill", "degraded_simon_overlayfs_mount_drift", args)
}

func runRemoteSimonAutomatonBreachDrill(args []string) {
	runRemoteSimonAutomatonCommon("simonautomaton-breach-drill", "adversarial_simon_kexec_escape_breach", args)
}

func runRemoteSimonAutomatonList(args []string) {
	runRemoteSimpleOrgGet("simonautomaton-list", "/api/v1/simonautomaton-proofs", args)
}

func runRemoteOrlinScalingCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target enrolled server ID")
	name := fs.String("name", "orlinscaling-v94", "OrlinScaling topology name")
	preset := fs.String("preset", defaultPreset, "OrlinScaling preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/orlinscaling-proofs/certify", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"server_id":            strings.TrimSpace(*srvID),
		"topology_name":        strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteOrlinScalingCertify(args []string) {
	runRemoteOrlinScalingCommon("orlinscaling-certify", "orlin_abundant_arc_scaling_optimal", args)
}

func runRemoteOrlinScalingMarginDrill(args []string) {
	runRemoteOrlinScalingCommon("orlinscaling-margin-drill", "orlin_abundant_arc_marginal_headroom", args)
}

func runRemoteOrlinScalingChokeDrill(args []string) {
	runRemoteOrlinScalingCommon("orlinscaling-choke-drill", "orlin_abundant_arc_cut_choke_breach", args)
}

func runRemoteOrlinScalingList(args []string) {
	runRemoteSimpleOrgGet("orlinscaling-list", "/api/v1/orlinscaling-proofs", args)
}

func runRemoteFraenkelSquaresCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "fraenkelsquares-v94", "FraenkelSquares scanner name")
	preset := fs.String("preset", defaultPreset, "FraenkelSquares preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/fraenkelsquares-scans/scan", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"scanner_name":         strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFraenkelSquaresScan(args []string) {
	runRemoteFraenkelSquaresCommon("fraenkelsquares-scan", "clean_fraenkel_square_free_traces", args)
}

func runRemoteFraenkelSquaresDriftDrill(args []string) {
	runRemoteFraenkelSquaresCommon("fraenkelsquares-drift-drill", "degraded_fraenkel_mild_tandem_drift", args)
}

func runRemoteFraenkelSquaresStormDrill(args []string) {
	runRemoteFraenkelSquaresCommon("fraenkelsquares-storm-drill", "adversarial_fraenkel_double_rightmost_storm", args)
}

func runRemoteFraenkelSquaresList(args []string) {
	runRemoteSimpleOrgGet("fraenkelsquares-list", "/api/v1/fraenkelsquares-scans", args)
}

func runRemoteStoerNevilleCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "stoerneville-v94", "StoerNeville planner name")
	preset := fs.String("preset", defaultPreset, "StoerNeville preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/stoerneville-plans/solve", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"planner_name":         strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteStoerNevilleSolve(args []string) {
	runRemoteStoerNevilleCommon("stoerneville-solve", "stoer_neville_quadrature_equilibrium", args)
}

func runRemoteStoerNevilleMarginDrill(args []string) {
	runRemoteStoerNevilleCommon("stoerneville-margin-drill", "stoer_neville_quadrature_elevated_warn", args)
}

func runRemoteStoerNevilleOvercapDrill(args []string) {
	runRemoteStoerNevilleCommon("stoerneville-overcap-drill", "stoer_neville_quadrature_overcap_breach", args)
}

func runRemoteStoerNevilleList(args []string) {
	runRemoteSimpleOrgGet("stoerneville-list", "/api/v1/stoerneville-plans", args)
}

func runRemoteCrochemoreLecroqCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target enrolled server ID")
	name := fs.String("name", "crochemorelecroq-v95", "CrochemoreLecroq scanner name")
	preset := fs.String("preset", defaultPreset, "CrochemoreLecroq preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/crochemorelecroq-proofs/certify", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"server_id":            strings.TrimSpace(*srvID),
		"scanner_name":         strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCrochemoreLecroqCertify(args []string) {
	runRemoteCrochemoreLecroqCommon("crochemorelecroq-certify", "clean_crochemore_lecroq_critical_lsm", args)
}

func runRemoteCrochemoreLecroqWarnDrill(args []string) {
	runRemoteCrochemoreLecroqCommon("crochemorelecroq-warn-drill", "degraded_crochemore_lecroq_mount_drift", args)
}

func runRemoteCrochemoreLecroqBreachDrill(args []string) {
	runRemoteCrochemoreLecroqCommon("crochemorelecroq-breach-drill", "adversarial_crochemore_lecroq_ptrace_breach", args)
}

func runRemoteCrochemoreLecroqList(args []string) {
	runRemoteSimpleOrgGet("crochemorelecroq-list", "/api/v1/crochemorelecroq-proofs", args)
}

func runRemoteAhujaOrlinRadixCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target enrolled server ID")
	name := fs.String("name", "ahujaorlinradix-v95", "AhujaOrlinRadix topology name")
	preset := fs.String("preset", defaultPreset, "AhujaOrlinRadix preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/ahujaorlinradix-proofs/certify", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"server_id":            strings.TrimSpace(*srvID),
		"topology_name":        strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteAhujaOrlinRadixCertify(args []string) {
	runRemoteAhujaOrlinRadixCommon("ahujaorlinradix-certify", "ahuja_orlin_radix_excess_optimal", args)
}

func runRemoteAhujaOrlinRadixMarginDrill(args []string) {
	runRemoteAhujaOrlinRadixCommon("ahujaorlinradix-margin-drill", "ahuja_orlin_radix_marginal_headroom", args)
}

func runRemoteAhujaOrlinRadixChokeDrill(args []string) {
	runRemoteAhujaOrlinRadixCommon("ahujaorlinradix-choke-drill", "ahuja_orlin_radix_choke_breach", args)
}

func runRemoteAhujaOrlinRadixList(args []string) {
	runRemoteSimpleOrgGet("ahujaorlinradix-list", "/api/v1/ahujaorlinradix-proofs", args)
}

func runRemoteBannaiTandemCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "bannaitandem-v95", "BannaiTandem scanner name")
	preset := fs.String("preset", defaultPreset, "BannaiTandem preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/bannaitandem-scans/scan", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"scanner_name":         strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBannaiTandemScan(args []string) {
	runRemoteBannaiTandemCommon("bannaitandem-scan", "clean_bannai_tandem_mus_traces", args)
}

func runRemoteBannaiTandemDriftDrill(args []string) {
	runRemoteBannaiTandemCommon("bannaitandem-drift-drill", "degraded_bannai_tandem_mild_drift", args)
}

func runRemoteBannaiTandemStormDrill(args []string) {
	runRemoteBannaiTandemCommon("bannaitandem-storm-drill", "adversarial_bannai_tandem_run_storm", args)
}

func runRemoteBannaiTandemList(args []string) {
	runRemoteSimpleOrgGet("bannaitandem-list", "/api/v1/bannaitandem-scans", args)
}

func runRemoteLevinWenigerCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "levinweniger-v95", "LevinWeniger planner name")
	preset := fs.String("preset", defaultPreset, "LevinWeniger preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/levinweniger-plans/solve", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"planner_name":         strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteLevinWenigerSolve(args []string) {
	runRemoteLevinWenigerCommon("levinweniger-solve", "levin_weniger_delta_equilibrium", args)
}

func runRemoteLevinWenigerMarginDrill(args []string) {
	runRemoteLevinWenigerCommon("levinweniger-margin-drill", "levin_weniger_delta_elevated_warn", args)
}

func runRemoteLevinWenigerOvercapDrill(args []string) {
	runRemoteLevinWenigerCommon("levinweniger-overcap-drill", "levin_weniger_delta_overcap_breach", args)
}

func runRemoteLevinWenigerList(args []string) {
	runRemoteSimpleOrgGet("levinweniger-list", "/api/v1/levinweniger-plans", args)
}

// ============================================================================
// Wave 92 Remote CLI Subcommands (589th ColussiHancart, 590th GoldbergTarjanRadix —
// 590th Milestone!, 591st MainLorentzSquares, 592nd BrezinskiLevin)
// ============================================================================

func runRemoteColussiHancartCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target enrolled server ID")
	name := fs.String("name", "colussihancart-v96", "ColussiHancart scanner name")
	preset := fs.String("preset", defaultPreset, "ColussiHancart preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/colussihancart-proofs/certify", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"server_id":            strings.TrimSpace(*srvID),
		"scanner_name":         strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteColussiHancartCertify(args []string) {
	runRemoteColussiHancartCommon("colussihancart-certify", "clean_colussi_hancart_partition_lsm", args)
}

func runRemoteColussiHancartWarnDrill(args []string) {
	runRemoteColussiHancartCommon("colussihancart-warn-drill", "drift_colussi_hancart_sysctl_warn", args)
}

func runRemoteColussiHancartBreachDrill(args []string) {
	runRemoteColussiHancartCommon("colussihancart-breach-drill", "breach_colussi_hancart_rootkit_critical", args)
}

func runRemoteColussiHancartList(args []string) {
	runRemoteSimpleOrgGet("colussihancart-list", "/api/v1/colussihancart-proofs", args)
}

func runRemoteGoldbergTarjanRadixCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target enrolled server ID")
	name := fs.String("name", "goldbergtarjanradix-590th-v96", "GoldbergTarjanRadix topology name")
	preset := fs.String("preset", defaultPreset, "GoldbergTarjanRadix preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/goldbergtarjanradix-proofs/certify", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"server_id":            strings.TrimSpace(*srvID),
		"topology_name":        strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteGoldbergTarjanRadixCertify(args []string) {
	runRemoteGoldbergTarjanRadixCommon("goldbergtarjanradix-certify", "goldberg_tarjan_radix_590th_optimal", args)
}

func runRemoteGoldbergTarjanRadixMarginDrill(args []string) {
	runRemoteGoldbergTarjanRadixCommon("goldbergtarjanradix-margin-drill", "goldberg_tarjan_cost_drift_warn", args)
}

func runRemoteGoldbergTarjanRadixChokeDrill(args []string) {
	runRemoteGoldbergTarjanRadixCommon("goldbergtarjanradix-choke-drill", "goldberg_tarjan_congestion_breach", args)
}

func runRemoteGoldbergTarjanRadixList(args []string) {
	runRemoteSimpleOrgGet("goldbergtarjanradix-list", "/api/v1/goldbergtarjanradix-proofs", args)
}

func runRemoteMainLorentzSquaresCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "mainlorentzsquares-v96", "MainLorentzSquares scanner name")
	preset := fs.String("preset", defaultPreset, "MainLorentzSquares preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/mainlorentzsquares-scans/scan", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"scanner_name":         strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMainLorentzSquaresScan(args []string) {
	runRemoteMainLorentzSquaresCommon("mainlorentzsquares-scan", "clean_main_lorentz_square_free_traces", args)
}

func runRemoteMainLorentzSquaresDriftDrill(args []string) {
	runRemoteMainLorentzSquaresCommon("mainlorentzsquares-drift-drill", "drift_main_lorentz_tandem_warn", args)
}

func runRemoteMainLorentzSquaresStormDrill(args []string) {
	runRemoteMainLorentzSquaresCommon("mainlorentzsquares-storm-drill", "storm_main_lorentz_square_critical", args)
}

func runRemoteMainLorentzSquaresList(args []string) {
	runRemoteSimpleOrgGet("mainlorentzsquares-list", "/api/v1/mainlorentzsquares-scans", args)
}

func runRemoteBrezinskiLevinCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "brezinskilevin-v96", "BrezinskiLevin planner name")
	preset := fs.String("preset", defaultPreset, "BrezinskiLevin preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/brezinskilevin-plans/solve", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"planner_name":         strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBrezinskiLevinSolve(args []string) {
	runRemoteBrezinskiLevinCommon("brezinskilevin-solve", "brezinski_e_algorithm_equilibrium", args)
}

func runRemoteBrezinskiLevinMarginDrill(args []string) {
	runRemoteBrezinskiLevinCommon("brezinskilevin-margin-drill", "brezinski_e_algorithm_drift_warn", args)
}

func runRemoteBrezinskiLevinOvercapDrill(args []string) {
	runRemoteBrezinskiLevinCommon("brezinskilevin-overcap-drill", "brezinski_e_algorithm_budget_breach", args)
}

func runRemoteBrezinskiLevinList(args []string) {
	runRemoteSimpleOrgGet("brezinskilevin-list", "/api/v1/brezinskilevin-plans", args)
}

// ============================================================================
// Wave 93 Remote CLI Subcommands (593rd ReverseFactor, 594th OrlinLinMinCost,
// 595th ApostolicoPreparata, 596th FordSidi)
// ============================================================================

func runRemoteReverseFactorCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target enrolled server ID")
	name := fs.String("name", "reversefactor-v97", "ReverseFactor scanner name")
	preset := fs.String("preset", defaultPreset, "ReverseFactor preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/reversefactor-proofs/certify", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"server_id":            strings.TrimSpace(*srvID),
		"scanner_name":         strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteReverseFactorCertify(args []string) {
	runRemoteReverseFactorCommon("reversefactor-certify", "clean_reverse_factor_dawg_lsm", args)
}

func runRemoteReverseFactorWarnDrill(args []string) {
	runRemoteReverseFactorCommon("reversefactor-warn-drill", "drift_reverse_factor_sysctl_warn", args)
}

func runRemoteReverseFactorBreachDrill(args []string) {
	runRemoteReverseFactorCommon("reversefactor-breach-drill", "breach_reverse_factor_rootkit_critical", args)
}

func runRemoteReverseFactorList(args []string) {
	runRemoteSimpleOrgGet("reversefactor-list", "/api/v1/reversefactor-proofs", args)
}

func runRemoteOrlinLinMinCostCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target enrolled server ID")
	name := fs.String("name", "orlinlinmincost-v97", "OrlinLinMinCost topology name")
	preset := fs.String("preset", defaultPreset, "OrlinLinMinCost preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/orlinlinmincost-proofs/certify", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"server_id":            strings.TrimSpace(*srvID),
		"topology_name":        strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteOrlinLinMinCostCertify(args []string) {
	runRemoteOrlinLinMinCostCommon("orlinlinmincost-certify", "orlin_strongly_poly_optimal", args)
}

func runRemoteOrlinLinMinCostMarginDrill(args []string) {
	runRemoteOrlinLinMinCostCommon("orlinlinmincost-margin-drill", "orlin_backbone_tariff_warn", args)
}

func runRemoteOrlinLinMinCostChokeDrill(args []string) {
	runRemoteOrlinLinMinCostCommon("orlinlinmincost-choke-drill", "orlin_trunk_congestion_breach", args)
}

func runRemoteOrlinLinMinCostList(args []string) {
	runRemoteSimpleOrgGet("orlinlinmincost-list", "/api/v1/orlinlinmincost-proofs", args)
}

func runRemoteApostolicoPreparataCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "apostolicopreparata-v97", "ApostolicoPreparata scanner name")
	preset := fs.String("preset", defaultPreset, "ApostolicoPreparata preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/apostolicopreparata-scans/scan", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"scanner_name":         strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteApostolicoPreparataScan(args []string) {
	runRemoteApostolicoPreparataCommon("apostolicopreparata-scan", "clean_apostolico_preparata_square_free", args)
}

func runRemoteApostolicoPreparataDriftDrill(args []string) {
	runRemoteApostolicoPreparataCommon("apostolicopreparata-drift-drill", "drift_apostolico_preparata_tandem_warn", args)
}

func runRemoteApostolicoPreparataStormDrill(args []string) {
	runRemoteApostolicoPreparataCommon("apostolicopreparata-storm-drill", "storm_apostolico_preparata_retry_critical", args)
}

func runRemoteApostolicoPreparataList(args []string) {
	runRemoteSimpleOrgGet("apostolicopreparata-list", "/api/v1/apostolicopreparata-scans", args)
}

func runRemoteFordSidiCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "fordsidi-v97", "FordSidi planner name")
	preset := fs.String("preset", defaultPreset, "FordSidi preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/fordsidi-plans/solve", map[string]any{
		"org_id":               strings.TrimSpace(*orgID),
		"planner_name":         strings.TrimSpace(*name),
		"preset":               strings.TrimSpace(*preset),
		"strict_oracle_switch": true,
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFordSidiSolve(args []string) {
	runRemoteFordSidiCommon("fordsidi-solve", "ford_sidi_psi_equilibrium", args)
}

func runRemoteFordSidiMarginDrill(args []string) {
	runRemoteFordSidiCommon("fordsidi-margin-drill", "ford_sidi_psi_drift_warn", args)
}

func runRemoteFordSidiOvercapDrill(args []string) {
	runRemoteFordSidiCommon("fordsidi-overcap-drill", "ford_sidi_psi_budget_breach", args)
}

func runRemoteFordSidiList(args []string) {
	runRemoteSimpleOrgGet("fordsidi-list", "/api/v1/fordsidi-plans", args)
}

// ============================================================================
// Wave 94 Remote CLI Subcommands (597th AllauzenRaffinot, 598th TardosMinCost,
// 599th StoyeGusfield, 600th BrezinskiTheta — Historic 600-Primitive Milestone!!)
// ============================================================================

func runRemoteAllauzenRaffinotCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target enrolled server ID")
	name := fs.String("name", "allauzenraffinot-v98", "AllauzenRaffinot BOM scanner name")
	preset := fs.String("preset", defaultPreset, "AllauzenRaffinot preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/allauzenraffinot-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*srvID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteAllauzenRaffinotCertify(args []string) {
	runRemoteAllauzenRaffinotCommon("allauzenraffinot-certify", "clean_bom_factor_oracle", args)
}

func runRemoteAllauzenRaffinotWarnDrill(args []string) {
	runRemoteAllauzenRaffinotCommon("allauzenraffinot-warn-drill", "drift_bom_sysctl_warn", args)
}

func runRemoteAllauzenRaffinotBreachDrill(args []string) {
	runRemoteAllauzenRaffinotCommon("allauzenraffinot-breach-drill", "breach_bom_rootkit_critical", args)
}

func runRemoteAllauzenRaffinotList(args []string) {
	runRemoteSimpleOrgGet("allauzenraffinot-list", "/api/v1/allauzenraffinot-proofs", args)
}

func runRemoteTardosMinCostCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target enrolled server ID")
	name := fs.String("name", "tardosmincost-v98", "TardosMinCost topology name")
	preset := fs.String("preset", defaultPreset, "TardosMinCost preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/tardosmincost-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*srvID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteTardosMinCostCertify(args []string) {
	runRemoteTardosMinCostCommon("tardosmincost-certify", "tardos_strongly_poly_optimal", args)
}

func runRemoteTardosMinCostMarginDrill(args []string) {
	runRemoteTardosMinCostCommon("tardosmincost-margin-drill", "tardos_tariff_drift_warn", args)
}

func runRemoteTardosMinCostChokeDrill(args []string) {
	runRemoteTardosMinCostCommon("tardosmincost-choke-drill", "tardos_congestion_breach", args)
}

func runRemoteTardosMinCostList(args []string) {
	runRemoteSimpleOrgGet("tardosmincost-list", "/api/v1/tardosmincost-proofs", args)
}

func runRemoteStoyeGusfieldCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "stoyegusfield-v98", "StoyeGusfield scanner name")
	preset := fs.String("preset", defaultPreset, "StoyeGusfield preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/stoyegusfield-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteStoyeGusfieldScan(args []string) {
	runRemoteStoyeGusfieldCommon("stoyegusfield-scan", "clean_stoye_gusfield_square_free", args)
}

func runRemoteStoyeGusfieldDriftDrill(args []string) {
	runRemoteStoyeGusfieldCommon("stoyegusfield-drift-drill", "drift_stoye_gusfield_tandem_warn", args)
}

func runRemoteStoyeGusfieldStormDrill(args []string) {
	runRemoteStoyeGusfieldCommon("stoyegusfield-storm-drill", "storm_stoye_gusfield_retry_critical", args)
}

func runRemoteStoyeGusfieldList(args []string) {
	runRemoteSimpleOrgGet("stoyegusfield-list", "/api/v1/stoyegusfield-scans", args)
}

func runRemoteBrezinskiThetaCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "brezinskitheta-v98-600th", "BrezinskiTheta planner name")
	preset := fs.String("preset", defaultPreset, "BrezinskiTheta preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/brezinskitheta-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBrezinskiThetaSolve(args []string) {
	runRemoteBrezinskiThetaCommon("brezinskitheta-solve", "brezinski_theta_600th_equilibrium", args)
}

func runRemoteBrezinskiThetaMarginDrill(args []string) {
	runRemoteBrezinskiThetaCommon("brezinskitheta-margin-drill", "brezinski_theta_drift_warn", args)
}

func runRemoteBrezinskiThetaOvercapDrill(args []string) {
	runRemoteBrezinskiThetaCommon("brezinskitheta-overcap-drill", "brezinski_theta_budget_breach", args)
}

func runRemoteBrezinskiThetaList(args []string) {
	runRemoteSimpleOrgGet("brezinskitheta-list", "/api/v1/brezinskitheta-plans", args)
}

func runControlPlaneSnapshotRewrap(args []string) {
	fs := flag.NewFlagSet("snapshot-rewrap", flag.ExitOnError)
	inPath := fs.String("in", "", "Input .rfdr snapshot file path")
	outPath := fs.String("out", "", "Output re-wrapped .rfdr snapshot file path")
	oldPass := fs.String("old-passphrase", "", "Existing snapshot passphrase (>=12 chars)")
	newPass := fs.String("new-passphrase", "", "New snapshot passphrase (>=12 chars)")
	_ = fs.Parse(args)

	raw, err := os.ReadFile(strings.TrimSpace(*inPath))
	if err != nil {
		fmt.Fprintf(os.Stderr, "snapshot-rewrap read error: %v\n", err)
		os.Exit(1)
	}
	rewrapped, rep, err := control.RewrapControlPlaneSnapshotPassphrase(raw, *oldPass, *newPass)
	if err != nil {
		fmt.Fprintf(os.Stderr, "snapshot-rewrap failed: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(strings.TrimSpace(*outPath), rewrapped, 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "snapshot-rewrap write error: %v\n", err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(b))
}

// ============================================================================
// Wave 95 Remote CLI Subcommands (601st WuManber, 602nd OutOfKilter,
// 603rd ApostolicoBreslauer, 604th OverholtProcess)
// ============================================================================

func runRemoteWuManberCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target enrolled server ID")
	name := fs.String("name", "wumanber-v99", "WuManber scanner name")
	preset := fs.String("preset", defaultPreset, "WuManber preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/wumanber-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*srvID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteWuManberCertify(args []string) {
	runRemoteWuManberCommon("wumanber-certify", "clean_wumanber_block_hash", args)
}

func runRemoteWuManberWarnDrill(args []string) {
	runRemoteWuManberCommon("wumanber-warn-drill", "drift_wumanber_sysctl_warn", args)
}

func runRemoteWuManberBreachDrill(args []string) {
	runRemoteWuManberCommon("wumanber-breach-drill", "breach_wumanber_rootkit_critical", args)
}

func runRemoteWuManberList(args []string) {
	runRemoteSimpleOrgGet("wumanber-list", "/api/v1/wumanber-proofs", args)
}

func runRemoteOutOfKilterCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target enrolled server ID")
	name := fs.String("name", "outofkilter-v99", "OutOfKilter topology name")
	preset := fs.String("preset", defaultPreset, "OutOfKilter preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/outofkilter-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*srvID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteOutOfKilterCertify(args []string) {
	runRemoteOutOfKilterCommon("outofkilter-certify", "out_of_kilter_primal_dual_optimal", args)
}

func runRemoteOutOfKilterMarginDrill(args []string) {
	runRemoteOutOfKilterCommon("outofkilter-margin-drill", "out_of_kilter_tariff_warn", args)
}

func runRemoteOutOfKilterChokeDrill(args []string) {
	runRemoteOutOfKilterCommon("outofkilter-choke-drill", "out_of_kilter_cost_breach", args)
}

func runRemoteOutOfKilterList(args []string) {
	runRemoteSimpleOrgGet("outofkilter-list", "/api/v1/outofkilter-proofs", args)
}

func runRemoteApostolicoBreslauerCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "apostolicobreslauer-v99", "ApostolicoBreslauer scanner name")
	preset := fs.String("preset", defaultPreset, "ApostolicoBreslauer preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/apostolicobreslauer-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteApostolicoBreslauerScan(args []string) {
	runRemoteApostolicoBreslauerCommon("apostolicobreslauer-scan", "clean_apostolico_breslauer_square_free", args)
}

func runRemoteApostolicoBreslauerDriftDrill(args []string) {
	runRemoteApostolicoBreslauerCommon("apostolicobreslauer-drift-drill", "drift_apostolico_breslauer_warn", args)
}

func runRemoteApostolicoBreslauerStormDrill(args []string) {
	runRemoteApostolicoBreslauerCommon("apostolicobreslauer-storm-drill", "storm_apostolico_breslauer_breach", args)
}

func runRemoteApostolicoBreslauerList(args []string) {
	runRemoteSimpleOrgGet("apostolicobreslauer-list", "/api/v1/apostolicobreslauer-scans", args)
}

func runRemoteOverholtProcessCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "overholtprocess-v99", "OverholtProcess planner name")
	preset := fs.String("preset", defaultPreset, "OverholtProcess preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/overholtprocess-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteOverholtProcessSolve(args []string) {
	runRemoteOverholtProcessCommon("overholtprocess-solve", "overholt_v_equilibrium", args)
}

func runRemoteOverholtProcessMarginDrill(args []string) {
	runRemoteOverholtProcessCommon("overholtprocess-margin-drill", "overholt_v_drift_warn", args)
}

func runRemoteOverholtProcessOvercapDrill(args []string) {
	runRemoteOverholtProcessCommon("overholtprocess-overcap-drill", "overholt_v_budget_breach", args)
}

func runRemoteOverholtProcessList(args []string) {
	runRemoteSimpleOrgGet("overholtprocess-list", "/api/v1/overholtprocess-plans", args)
}


func runRemoteCommentzWalterCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "commentzwalter-v100", "CommentzWalter scanner name")
	preset := fs.String("preset", defaultPreset, "CommentzWalter preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/commentzwalter-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*srvID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCommentzWalterCertify(args []string) {
	runRemoteCommentzWalterCommon("commentzwalter-certify", "clean_commentzwalter_reversed_trie", args)
}

func runRemoteCommentzWalterWarnDrill(args []string) {
	runRemoteCommentzWalterCommon("commentzwalter-warn-drill", "drift_commentzwalter_sysctl_warn", args)
}

func runRemoteCommentzWalterBreachDrill(args []string) {
	runRemoteCommentzWalterCommon("commentzwalter-breach-drill", "breach_commentzwalter_preload_critical", args)
}

func runRemoteCommentzWalterList(args []string) {
	runRemoteSimpleOrgGet("commentzwalter-list", "/api/v1/commentzwalter-proofs", args)
}

func runRemoteKleinCycleCancelingCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "klein-v100", "KleinCycleCanceling topology name")
	preset := fs.String("preset", defaultPreset, "KleinCycleCanceling preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/kleincyclecanceling-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*srvID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteKleinCycleCancelingCertify(args []string) {
	runRemoteKleinCycleCancelingCommon("kleincyclecanceling-certify", "clean_klein_primal_optimal", args)
}

func runRemoteKleinCycleCancelingMarginDrill(args []string) {
	runRemoteKleinCycleCancelingCommon("kleincyclecanceling-margin-drill", "margin_klein_tariff_warn", args)
}

func runRemoteKleinCycleCancelingChokeDrill(args []string) {
	runRemoteKleinCycleCancelingCommon("kleincyclecanceling-choke-drill", "choke_klein_cost_breach", args)
}

func runRemoteKleinCycleCancelingList(args []string) {
	runRemoteSimpleOrgGet("kleincyclecanceling-list", "/api/v1/kleincyclecanceling-proofs", args)
}

func runRemoteCrochemoreRoutineCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "crochemoreroutine-v100", "CrochemoreRoutine scanner name")
	preset := fs.String("preset", defaultPreset, "CrochemoreRoutine preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/crochemoreroutine-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteCrochemoreRoutineScan(args []string) {
	runRemoteCrochemoreRoutineCommon("crochemoreroutine-scan", "clean_crochemore_square_free", args)
}

func runRemoteCrochemoreRoutineDriftDrill(args []string) {
	runRemoteCrochemoreRoutineCommon("crochemoreroutine-drift-drill", "drift_crochemore_tandem_warn", args)
}

func runRemoteCrochemoreRoutineStormDrill(args []string) {
	runRemoteCrochemoreRoutineCommon("crochemoreroutine-storm-drill", "storm_crochemore_retry_breach", args)
}

func runRemoteCrochemoreRoutineList(args []string) {
	runRemoteSimpleOrgGet("crochemoreroutine-list", "/api/v1/crochemoreroutine-scans", args)
}

func runRemoteLevinVTransCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "levinvtrans-v100", "LevinVTrans planner name")
	preset := fs.String("preset", defaultPreset, "LevinVTrans preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/levinvtrans-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteLevinVTransSolve(args []string) {
	runRemoteLevinVTransCommon("levinvtrans-solve", "levin_v_equilibrium", args)
}

func runRemoteLevinVTransMarginDrill(args []string) {
	runRemoteLevinVTransCommon("levinvtrans-margin-drill", "margin_levinv_drift_warn", args)
}

func runRemoteLevinVTransOvercapDrill(args []string) {
	runRemoteLevinVTransCommon("levinvtrans-overcap-drill", "overcap_levinv_budget_breach", args)
}

func runRemoteLevinVTransList(args []string) {
	runRemoteSimpleOrgGet("levinvtrans-list", "/api/v1/levinvtrans-plans", args)
}

func runRemoteBaezaYatesGonnetCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "baezayatesgonnet-v101", "BaezaYatesGonnet scanner name")
	preset := fs.String("preset", defaultPreset, "BaezaYatesGonnet preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/baezayatesgonnet-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*srvID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBaezaYatesGonnetCertify(args []string) {
	runRemoteBaezaYatesGonnetCommon("baezayatesgonnet-certify", "clean_baezayates_shiftor_bitap", args)
}

func runRemoteBaezaYatesGonnetWarnDrill(args []string) {
	runRemoteBaezaYatesGonnetCommon("baezayatesgonnet-warn-drill", "drift_baezayates_kmismatch_warn", args)
}

func runRemoteBaezaYatesGonnetBreachDrill(args []string) {
	runRemoteBaezaYatesGonnetCommon("baezayatesgonnet-breach-drill", "breach_baezayates_preload_critical", args)
}

func runRemoteBaezaYatesGonnetList(args []string) {
	runRemoteSimpleOrgGet("baezayatesgonnet-list", "/api/v1/baezayatesgonnet-proofs", args)
}

func runRemoteBarahonaTardosCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "barahonatardos-v101", "BarahonaTardos topology name")
	preset := fs.String("preset", defaultPreset, "BarahonaTardos preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/barahonatardos-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*srvID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteBarahonaTardosCertify(args []string) {
	runRemoteBarahonaTardosCommon("barahonatardos-certify", "clean_barahonatardos_optimal", args)
}

func runRemoteBarahonaTardosMarginDrill(args []string) {
	runRemoteBarahonaTardosCommon("barahonatardos-margin-drill", "margin_barahonatardos_tariff_warn", args)
}

func runRemoteBarahonaTardosChokeDrill(args []string) {
	runRemoteBarahonaTardosCommon("barahonatardos-choke-drill", "choke_barahonatardos_cost_breach", args)
}

func runRemoteBarahonaTardosList(args []string) {
	runRemoteSimpleOrgGet("barahonatardos-list", "/api/v1/barahonatardos-proofs", args)
}

func runRemoteMainLorentzMaxCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "mainlorentzmax-v101", "MainLorentzMax scanner name")
	preset := fs.String("preset", defaultPreset, "MainLorentzMax preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/mainlorentzmax-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMainLorentzMaxScan(args []string) {
	runRemoteMainLorentzMaxCommon("mainlorentzmax-scan", "clean_mainlorentz_run_free", args)
}

func runRemoteMainLorentzMaxDriftDrill(args []string) {
	runRemoteMainLorentzMaxCommon("mainlorentzmax-drift-drill", "drift_mainlorentz_tandem_warn", args)
}

func runRemoteMainLorentzMaxStormDrill(args []string) {
	runRemoteMainLorentzMaxCommon("mainlorentzmax-storm-drill", "storm_mainlorentz_fibonacci_breach", args)
}

func runRemoteMainLorentzMaxList(args []string) {
	runRemoteSimpleOrgGet("mainlorentzmax-list", "/api/v1/mainlorentzmax-scans", args)
}

func runRemoteDrummondLevinCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "drummondlevin-v101", "DrummondLevin planner name")
	preset := fs.String("preset", defaultPreset, "DrummondLevin preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/drummondlevin-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteDrummondLevinSolve(args []string) {
	runRemoteDrummondLevinCommon("drummondlevin-solve", "drummond_levin_equilibrium", args)
}

func runRemoteDrummondLevinMarginDrill(args []string) {
	runRemoteDrummondLevinCommon("drummondlevin-margin-drill", "margin_drummond_drift_warn", args)
}

func runRemoteDrummondLevinOvercapDrill(args []string) {
	runRemoteDrummondLevinCommon("drummondlevin-overcap-drill", "overcap_drummond_budget_breach", args)
}

func runRemoteDrummondLevinList(args []string) {
	runRemoteSimpleOrgGet("drummondlevin-list", "/api/v1/drummondlevin-plans", args)
}

func runRemoteMyersBitVectorCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "myersbitvector-v102", "MyersBitVector scanner name")
	preset := fs.String("preset", defaultPreset, "MyersBitVector preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/myersbitvector-proofs/certify", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"server_id":    strings.TrimSpace(*srvID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteMyersBitVectorCertify(args []string) {
	runRemoteMyersBitVectorCommon("myersbitvector-certify", "clean_myers_levenshtein_bitvector", args)
}

func runRemoteMyersBitVectorWarnDrill(args []string) {
	runRemoteMyersBitVectorCommon("myersbitvector-warn-drill", "drift_myers_indel_warn", args)
}

func runRemoteMyersBitVectorBreachDrill(args []string) {
	runRemoteMyersBitVectorCommon("myersbitvector-breach-drill", "breach_myers_ldaudit_critical", args)
}

func runRemoteMyersBitVectorList(args []string) {
	runRemoteSimpleOrgGet("myersbitvector-list", "/api/v1/myersbitvector-proofs", args)
}

func runRemoteWeintraubCycleCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	srvID := fs.String("server-id", "", "Optional target server ID")
	name := fs.String("name", "weintraub-v102", "WeintraubCycle topology name")
	preset := fs.String("preset", defaultPreset, "WeintraubCycle preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/weintraubcyclecanceling-proofs/certify", map[string]any{
		"org_id":        strings.TrimSpace(*orgID),
		"server_id":     strings.TrimSpace(*srvID),
		"topology_name": strings.TrimSpace(*name),
		"preset":        strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteWeintraubCycleCertify(args []string) {
	runRemoteWeintraubCycleCommon("weintraubcyclecanceling-certify", "clean_weintraub_assignment_optimal", args)
}

func runRemoteWeintraubCycleMarginDrill(args []string) {
	runRemoteWeintraubCycleCommon("weintraubcyclecanceling-margin-drill", "margin_weintraub_tariff_warn", args)
}

func runRemoteWeintraubCycleChokeDrill(args []string) {
	runRemoteWeintraubCycleCommon("weintraubcyclecanceling-choke-drill", "choke_weintraub_cost_breach", args)
}

func runRemoteWeintraubCycleList(args []string) {
	runRemoteSimpleOrgGet("weintraubcyclecanceling-list", "/api/v1/weintraubcyclecanceling-proofs", args)
}

func runRemoteFraenkelSimpsonCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "fraenkelsimpson-v102", "FraenkelSimpson scanner name")
	preset := fs.String("preset", defaultPreset, "FraenkelSimpson preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/fraenkelsimpson-scans/scan", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"scanner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteFraenkelSimpsonScan(args []string) {
	runRemoteFraenkelSimpsonCommon("fraenkelsimpson-scan", "clean_fraenkelsimpson_square_free", args)
}

func runRemoteFraenkelSimpsonDriftDrill(args []string) {
	runRemoteFraenkelSimpsonCommon("fraenkelsimpson-drift-drill", "drift_fraenkelsimpson_warn", args)
}

func runRemoteFraenkelSimpsonStormDrill(args []string) {
	runRemoteFraenkelSimpsonCommon("fraenkelsimpson-storm-drill", "storm_fraenkelsimpson_fibonacci_breach", args)
}

func runRemoteFraenkelSimpsonList(args []string) {
	runRemoteSimpleOrgGet("fraenkelsimpson-list", "/api/v1/fraenkelsimpson-scans", args)
}

func runRemoteHomeierJTransCommon(cmdName, defaultPreset string, args []string) {
	fs := flag.NewFlagSet(cmdName, flag.ExitOnError)
	serverURL := fs.String("server", "", "RawXForge base URL")
	token := fs.String("token", "", "Scoped API token")
	orgID := fs.String("org-id", "", "Organization ID")
	name := fs.String("name", "homeierjtrans-v102", "HomeierJTrans planner name")
	preset := fs.String("preset", defaultPreset, "HomeierJTrans preset")
	_ = fs.Parse(args)

	cli := newRemoteClient(*serverURL, *token)
	var out map[string]any
	if err := cli.doJSON(context.Background(), http.MethodPost, "/api/v1/homeierjtrans-plans/solve", map[string]any{
		"org_id":       strings.TrimSpace(*orgID),
		"planner_name": strings.TrimSpace(*name),
		"preset":       strings.TrimSpace(*preset),
	}, &out); err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", cmdName, err)
		os.Exit(1)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func runRemoteHomeierJTransSolve(args []string) {
	runRemoteHomeierJTransCommon("homeierjtrans-solve", "homeier_j_schema_v102_equilibrium", args)
}

func runRemoteHomeierJTransMarginDrill(args []string) {
	runRemoteHomeierJTransCommon("homeierjtrans-margin-drill", "margin_homeier_j_drift_warn", args)
}

func runRemoteHomeierJTransOvercapDrill(args []string) {
	runRemoteHomeierJTransCommon("homeierjtrans-overcap-drill", "overcap_homeier_j_budget_breach", args)
}

func runRemoteHomeierJTransList(args []string) {
	runRemoteSimpleOrgGet("homeierjtrans-list", "/api/v1/homeierjtrans-plans", args)
}
