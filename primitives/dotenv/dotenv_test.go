package dotenv_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/dotenv"
)

func TestValidParsingQuotesEscapesCommentsAndMultiline(t *testing.T) {
	src := "\xEF\xBB\xBF" + // UTF-8 BOM at byte 0
		"# Full-line comment at top\n" +
		"SIMPLE=value\n" +
		"  SPACED_ASSIGN  =   trimmed value   # inline comment after spaces\n" +
		"EMPTY_PLAIN=\n" +
		"EMPTY_INLINE=   # inline comment leaving empty value\n" +
		"EMPTY_DQ=\"\"\n" +
		"EMPTY_SQ=''\n" +
		"HEX_COLOR=#ff00aa\n" +
		"URL_WITH_HASH=https://rawgo.dev/guide#routing # trailing comment\n" +
		"WITH_EQUALS=postgres://u:p@localhost:5432/db?sslmode=disable&connect_timeout=5\n" +
		"UNQUOTED_QUOTES=-Dapp.name=\"rawgo\" -Dvendor='core'\n" +
		"WIN_PATH=C:\\Users\\alice\\new_folder\n" +
		"UNC_PATH=\\\\fileserver\\share\\configs\n" +
		"UNQUOTED_ESCAPES=hello\\ \\#world\\ \\$99\\ \n" +
		"export EXPORTED_PORT = 8080\n" +
		"export_not_keyword=yes\n" +
		"SINGLE_MULTI='-----BEGIN CERT-----\r\nline2 $LITERAL ${NO_EXPAND}\n-----END CERT-----' # comment after sq\n" +
		"DOUBLE_MULTI=\"line1\\nline2\\t\\\"quoted\\\"\\\\slash\\$literal\\u2713\\U0001F680\\\r\njoined\"\r\n"

	env, err := dotenv.ParseWithOptions(strings.NewReader(src), dotenv.Options{
		IgnoreProcessEnv: true,
	})
	if err != nil {
		t.Fatalf("ParseWithOptions failed: %v", err)
	}

	checks := map[string]string{
		"SIMPLE":             "value",
		"SPACED_ASSIGN":      "trimmed value",
		"EMPTY_PLAIN":        "",
		"EMPTY_INLINE":       "",
		"EMPTY_DQ":           "",
		"EMPTY_SQ":           "",
		"HEX_COLOR":          "#ff00aa",
		"URL_WITH_HASH":      "https://rawgo.dev/guide#routing",
		"WITH_EQUALS":        "postgres://u:p@localhost:5432/db?sslmode=disable&connect_timeout=5",
		"UNQUOTED_QUOTES":    `-Dapp.name="rawgo" -Dvendor='core'`,
		"WIN_PATH":           `C:\Users\alice\new_folder`,
		"UNC_PATH":           `\\fileserver\share\configs`,
		"UNQUOTED_ESCAPES":   "hello #world $99 ",
		"EXPORTED_PORT":      "8080",
		"export_not_keyword": "yes",
		"SINGLE_MULTI":       "-----BEGIN CERT-----\nline2 $LITERAL ${NO_EXPAND}\n-----END CERT-----",
		"DOUBLE_MULTI":       "line1\nline2\t\"quoted\"\\slash$literal✓🚀joined",
	}

	for k, want := range checks {
		got, ok := env.Get(k)
		if !ok {
			t.Errorf("missing expected key %q", k)
			continue
		}
		if got != want {
			t.Errorf("key %q = %q, want %q", k, got, want)
		}
	}

	// Verify export metadata distinction
	expVar, _ := env.Lookup("EXPORTED_PORT")
	if !expVar.Exported {
		t.Errorf("EXPORTED_PORT should have Exported=true")
	}
	nonExpVar, _ := env.Lookup("export_not_keyword")
	if nonExpVar.Exported {
		t.Errorf("export_not_keyword should have Exported=false")
	}

	// Verify UTF-8 BOM did not distort column 1 on line 2
	simpleVar, _ := env.Lookup("SIMPLE")
	if simpleVar.Line != 2 || simpleVar.Column != 1 {
		t.Errorf("SIMPLE pos = %d:%d, want 2:1", simpleVar.Line, simpleVar.Column)
	}

	// Verify extended key syntax & backtick literal options
	extEnv, err := dotenv.ParseWithOptions(strings.NewReader("app.service-name=api\n1ST_QUEUE=`raw \"both\" 'quotes'`\n"), dotenv.Options{
		IgnoreProcessEnv:         true,
		AllowDotsInKeys:          true,
		AllowHyphensInKeys:       true,
		AllowLeadingDigitsInKeys: true,
		AllowBacktickQuotes:      true,
	})
	if err != nil {
		t.Fatalf("extended options parse failed: %v", err)
	}
	if extEnv.Value("app.service-name") != "api" || extEnv.Value("1ST_QUEUE") != `raw "both" 'quotes'` {
		t.Fatalf("unexpected extended values: %#v", extEnv.Map())
	}
}

func TestInvalidSyntaxEncodingAndSecretSafeErrors(t *testing.T) {
	const leakedSecret = "sk_live_SUPER_SECRET_CREDENTIAL_DO_NOT_LEAK_998877"

	cases := []struct {
		name     string
		input    string
		wantCode error
		wantLine int
	}{
		{
			name:     "bare line with pasted secret missing equals",
			input:    "GOOD=1\n" + leakedSecret + "\n",
			wantCode: dotenv.ErrSyntax,
			wantLine: 2,
		},
		{
			name:     "invalid hyphen in strict key with secret value",
			input:    "BAD-KEY=" + leakedSecret + "\n",
			wantCode: dotenv.ErrInvalidKey,
			wantLine: 1,
		},
		{
			name:     "empty key with secret value",
			input:    "=" + leakedSecret + "\n",
			wantCode: dotenv.ErrInvalidKey,
			wantLine: 1,
		},
		{
			name:     "leading digit in key",
			input:    "9KEY=" + leakedSecret + "\n",
			wantCode: dotenv.ErrInvalidKey,
			wantLine: 1,
		},
		{
			name:     "unclosed single quote",
			input:    "API_SECRET='" + leakedSecret + "\nline2",
			wantCode: dotenv.ErrSyntax,
			wantLine: 1,
		},
		{
			name:     "unclosed double quote",
			input:    "API_SECRET=\"" + leakedSecret + "\n",
			wantCode: dotenv.ErrSyntax,
			wantLine: 1,
		},
		{
			name:     "trailing characters after closing quote",
			input:    "API_SECRET=\"" + leakedSecret + "\"trailing\n",
			wantCode: dotenv.ErrSyntax,
			wantLine: 1,
		},
		{
			name:     "unknown escape in double quotes",
			input:    "API_SECRET=\"" + leakedSecret + "\\q\"\n",
			wantCode: dotenv.ErrSyntax,
			wantLine: 1,
		},
		{
			name:     "invalid unicode escape",
			input:    "API_SECRET=\"\\u12Z4" + leakedSecret + "\"\n",
			wantCode: dotenv.ErrSyntax,
			wantLine: 1,
		},
		{
			name:     "forbidden command substitution in double quotes",
			input:    "API_SECRET=\"$(cat /etc/passwd)" + leakedSecret + "\"\n",
			wantCode: dotenv.ErrCommandSubstitution,
			wantLine: 1,
		},
		{
			name:     "forbidden command substitution unquoted",
			input:    "API_SECRET=$(whoami)" + leakedSecret + "\n",
			wantCode: dotenv.ErrCommandSubstitution,
			wantLine: 1,
		},
		{
			name:     "forbidden backticks in strict mode",
			input:    "API_SECRET=`" + leakedSecret + "`\n",
			wantCode: dotenv.ErrCommandSubstitution,
			wantLine: 1,
		},
		{
			name:     "UTF-16BE BOM rejected",
			input:    "\xFE\xFFAPI_SECRET=" + leakedSecret,
			wantCode: dotenv.ErrInvalidEncoding,
			wantLine: 1,
		},
		{
			name:     "NUL byte rejected",
			input:    "OK=1\nAPI_SECRET=" + leakedSecret + "\x00bad\n",
			wantCode: dotenv.ErrInvalidEncoding,
			wantLine: 2,
		},
		{
			name:     "invalid UTF-8 byte sequence rejected in strict mode",
			input:    "OK=1\nAPI_SECRET=\xff" + leakedSecret + "\n",
			wantCode: dotenv.ErrInvalidEncoding,
			wantLine: 2,
		},
	}

	// Execute all cases via ParseString and verify sentinel error, line number, and ZERO secret leakage!
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := dotenv.ParseString(tc.input)
			if err == nil {
				t.Fatalf("expected error %v, got nil", tc.wantCode)
			}
			if !errors.Is(err, tc.wantCode) {
				t.Fatalf("err = %v, want errors.Is(_, %v)", err, tc.wantCode)
			}
			if strings.Contains(err.Error(), leakedSecret) {
				t.Fatalf("SECURITY VIOLATION: error leaked raw secret value: %s", err.Error())
			}
			var pErr *dotenv.ParseError
			if !errors.As(err, &pErr) {
				t.Fatalf("expected *dotenv.ParseError, got %T (%v)", err, err)
			}
			if pErr.Line != tc.wantLine || pErr.Column < 1 {
				t.Errorf("ParseError pos = %d:%d, want line %d col >= 1", pErr.Line, pErr.Column, tc.wantLine)
			}
		})
	}

	// Verify Permissive Mode recovers cleanly while recording diagnostics and NEVER executing commands
	permSrc := "VALID_BEFORE=ok\n" +
		"bare_line_without_equals\n" +
		"BAD-KEY=skipped\n" +
		"INVALID_UTF8=hello\xffworld\n" +
		"PERMISSIVE_ESC=\"tab\\tunknown\\q\"\n" +
		"BACKTICK_RAW=`$(echo never_executed)`\n" +
		"VALID_AFTER=done\n"
	permEnv, err := dotenv.ParseWithOptions(strings.NewReader(permSrc), dotenv.Options{
		Mode:             dotenv.ModePermissive,
		UnresolvedPolicy: dotenv.UnresolvedKeepLiteral,
		IgnoreProcessEnv: true,
	})
	if err != nil {
		t.Fatalf("ModePermissive failed unexpectedly: %v", err)
	}
	if permEnv.Value("VALID_BEFORE") != "ok" || permEnv.Value("VALID_AFTER") != "done" {
		t.Fatalf("ModePermissive lost valid entries: %#v", permEnv.Map())
	}
	if permEnv.Value("BACKTICK_RAW") != "$(echo never_executed)" {
		t.Fatalf("BACKTICK_RAW = %q, expected literal unexecuted text", permEnv.Value("BACKTICK_RAW"))
	}
	if permEnv.Value("PERMISSIVE_ESC") != "tab\tunknownq" {
		t.Fatalf("PERMISSIVE_ESC = %q", permEnv.Value("PERMISSIVE_ESC"))
	}
	if !strings.Contains(permEnv.Value("INVALID_UTF8"), "\uFFFD") {
		t.Fatalf("expected U+FFFD replacement in INVALID_UTF8, got %q", permEnv.Value("INVALID_UTF8"))
	}
	if len(permEnv.Diagnostics()) < 4 {
		t.Fatalf("expected >= 4 permissive diagnostics, got %d: %v", len(permEnv.Diagnostics()), permEnv.Diagnostics())
	}
}

func TestDuplicateKeyPolicies(t *testing.T) {
	src := "PORT=3000\nHOST=localhost\nPORT=8080\n"

	// 1. Default DuplicateLastWins
	lastEnv, err := dotenv.ParseWithOptions(strings.NewReader(src), dotenv.Options{
		DuplicatePolicy:  dotenv.DuplicateLastWins,
		IgnoreProcessEnv: true,
	})
	if err != nil {
		t.Fatalf("DuplicateLastWins failed: %v", err)
	}
	if lastEnv.Value("PORT") != "8080" || len(lastEnv.Diagnostics()) != 1 {
		t.Fatalf("DuplicateLastWins PORT=%q diags=%v", lastEnv.Value("PORT"), lastEnv.Diagnostics())
	}

	// 2. DuplicateFirstWins
	firstEnv, err := dotenv.ParseWithOptions(strings.NewReader(src), dotenv.Options{
		DuplicatePolicy:  dotenv.DuplicateFirstWins,
		IgnoreProcessEnv: true,
	})
	if err != nil {
		t.Fatalf("DuplicateFirstWins failed: %v", err)
	}
	if firstEnv.Value("PORT") != "3000" || len(firstEnv.Diagnostics()) != 1 {
		t.Fatalf("DuplicateFirstWins PORT=%q diags=%v", firstEnv.Value("PORT"), firstEnv.Diagnostics())
	}

	// 3. DuplicateError
	_, err = dotenv.ParseWithOptions(strings.NewReader(src), dotenv.Options{
		DuplicatePolicy:  dotenv.DuplicateError,
		IgnoreProcessEnv: true,
	})
	if !errors.Is(err, dotenv.ErrDuplicateKey) {
		t.Fatalf("expected ErrDuplicateKey, got %v", err)
	}
}

func TestVariableInterpolationOperatorsCyclesAndSecondOrderImmunity(t *testing.T) {
	src := `
EMPTY_VAR=
SET_VAR=configured
HOST=${DB_HOST:-127.0.0.1}
PORT_COLON_MINUS=${EMPTY_VAR:-5432}
PORT_PLAIN_MINUS=${EMPTY_VAR-5432}
UNSET_PLAIN_MINUS=${TOTALLY_UNSET-9000}
ALT_COLON_PLUS=${SET_VAR:+--tls-enabled}
ALT_COLON_PLUS_EMPTY=${EMPTY_VAR:+--should-not-appear}
ALT_PLAIN_PLUS_EMPTY=${EMPTY_VAR+--present-even-empty}
NESTED=${OVERRIDE_DSN:-postgres://${DB_USER:-rawgo}:${DB_PASS:-localdev}@${HOST}:${PORT_COLON_MINUS}/app}
ESCAPED_MIX="literal \$SET_VAR and \${HOST} vs expanded $SET_VAR and \\${HOST}"
FROM_OS=user:${OS_ONLY_USER}
SAFE_DSN="postgres://admin:${OS_INJECTION_PAYLOAD}@${HOST}/prod"
`
	fakeOS := map[string]string{
		"OS_ONLY_USER":         "deploy-bot",
		"OS_INJECTION_PAYLOAD": "p@ss${LEAK_ATTEMPT}$ANOTHER_VAR",
		"LEAK_ATTEMPT":         "COMPROMISED",
	}

	env, err := dotenv.ParseWithOptions(strings.NewReader(src), dotenv.Options{
		LookupEnv: func(k string) (string, bool) {
			v, ok := fakeOS[k]
			return v, ok
		},
	})
	if err != nil {
		t.Fatalf("interpolation parse failed: %v", err)
	}

	if env.Value("PORT_COLON_MINUS") != "5432" {
		t.Errorf("PORT_COLON_MINUS = %q, want 5432", env.Value("PORT_COLON_MINUS"))
	}
	if env.Value("PORT_PLAIN_MINUS") != "" {
		t.Errorf("PORT_PLAIN_MINUS = %q, want empty string (EMPTY_VAR is set but empty)", env.Value("PORT_PLAIN_MINUS"))
	}
	if env.Value("UNSET_PLAIN_MINUS") != "9000" {
		t.Errorf("UNSET_PLAIN_MINUS = %q, want 9000", env.Value("UNSET_PLAIN_MINUS"))
	}
	if env.Value("ALT_COLON_PLUS") != "--tls-enabled" || env.Value("ALT_COLON_PLUS_EMPTY") != "" || env.Value("ALT_PLAIN_PLUS_EMPTY") != "--present-even-empty" {
		t.Errorf("unexpected +/:+ results: %#v", env.Map())
	}
	if got, want := env.Value("NESTED"), "postgres://rawgo:localdev@127.0.0.1:5432/app"; got != want {
		t.Errorf("NESTED = %q, want %q", got, want)
	}
	if got, want := env.Value("ESCAPED_MIX"), `literal $SET_VAR and ${HOST} vs expanded configured and \127.0.0.1`; got != want {
		t.Errorf("ESCAPED_MIX = %q, want %q", got, want)
	}
	if env.Value("FROM_OS") != "user:deploy-bot" {
		t.Errorf("FROM_OS = %q", env.Value("FROM_OS"))
	}
	// Verify second-order template injection is completely prevented!
	if got, want := env.Value("SAFE_DSN"), "postgres://admin:p@ss${LEAK_ATTEMPT}$ANOTHER_VAR@127.0.0.1/prod"; got != want {
		t.Errorf("second-order injection check failed: got %q, want %q", got, want)
	}

	// Verify :? and ? error operators
	_, err = dotenv.ParseString("EMPTY=\nFAIL=${EMPTY:?database password cannot be blank}\n")
	if !errors.Is(err, dotenv.ErrRequiredVariableEmpty) || !strings.Contains(err.Error(), "database password cannot be blank") {
		t.Fatalf("expected ErrRequiredVariableEmpty with custom message, got %v", err)
	}
	okEmpty, err := dotenv.ParseString("EMPTY=\nOK=${EMPTY?must be defined}\n")
	if err != nil || okEmpty["OK"] != "" {
		t.Fatalf("expected ${EMPTY?...} to pass on defined-empty var, got %v / %#v", err, okEmpty)
	}

	// Verify strict unresolved variable error by default (never silently concealing missing vars!)
	_, err = dotenv.ParseString("URL=https://${MISSING_DOMAIN}/v1\n")
	if !errors.Is(err, dotenv.ErrUnresolvedVariable) {
		t.Fatalf("expected ErrUnresolvedVariable by default, got %v", err)
	}

	// Verify indirect circular reference detection with exact cycle chain
	_, err = dotenv.ParseString("A=${B}\nB=${C}\nC=${A}\n")
	if !errors.Is(err, dotenv.ErrCircularReference) {
		t.Fatalf("expected ErrCircularReference, got %v", err)
	}
	var resErr *dotenv.ResolutionError
	if !errors.As(err, &resErr) || !reflect.DeepEqual(resErr.Chain, []string{"A", "B", "C", "A"}) {
		t.Fatalf("unexpected cycle chain: %#v (%v)", resErr, err)
	}

	// Verify ungrounded direct self-reference fails while layered PATH=${PATH}:./bin succeeds!
	_, err = dotenv.ParseString("SELF=${SELF}\n")
	if !errors.Is(err, dotenv.ErrCircularReference) {
		t.Fatalf("expected ErrCircularReference on ungrounded SELF=${SELF}, got %v", err)
	}

	pathEnv, err := dotenv.ParseWithOptions(strings.NewReader("PATH=${PATH}:/opt/rawgo/bin\n"), dotenv.Options{
		LookupEnv: func(k string) (string, bool) {
			if k == "PATH" {
				return "/usr/local/bin:/usr/bin", true
			}
			return "", false
		},
	})
	if err != nil || pathEnv.Value("PATH") != "/usr/local/bin:/usr/bin:/opt/rawgo/bin" {
		t.Fatalf("self-extending PATH failed: err=%v PATH=%q", err, pathEnv.Value("PATH"))
	}
}

func TestResourceExhaustionPermissionsAndRedactionSecurity(t *testing.T) {
	// 1. MaxFileBytes stream cap
	huge := "KEY=" + strings.Repeat("a", 2048) + "\n"
	_, err := dotenv.ParseWithOptions(strings.NewReader(huge), dotenv.Options{
		MaxFileBytes:     512,
		IgnoreProcessEnv: true,
	})
	if !errors.Is(err, dotenv.ErrInputTooLarge) {
		t.Fatalf("expected ErrInputTooLarge for oversized input, got %v", err)
	}

	// 2. Billion Laughs exponential interpolation bomb stopped at MaxValueBytes!
	var bomb strings.Builder
	bomb.WriteString("L0=aaaaaaaaaaaaaaaa\n")
	for i := 1; i <= 9; i++ {
		prev := fmt.Sprintf("${L%d}", i-1)
		fmt.Fprintf(&bomb, "L%d=%s\n", i, strings.Repeat(prev, 8))
	}
	_, err = dotenv.ParseWithOptions(strings.NewReader(bomb.String()), dotenv.Options{
		MaxValueBytes:    64 * 1024, // 64 KiB cap stops a 2 GiB logical expansion immediately
		IgnoreProcessEnv: true,
	})
	if !errors.Is(err, dotenv.ErrInputTooLarge) {
		t.Fatalf("expected Billion Laughs expansion bomb to fail with ErrInputTooLarge, got %v", err)
	}

	// 3. MaxExpandDepth cap
	var deep strings.Builder
	deep.WriteString("K0=root\n")
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&deep, "K%d=${K%d}\n", i, i-1)
	}
	_, err = dotenv.ParseWithOptions(strings.NewReader(deep.String()), dotenv.Options{
		MaxExpandDepth:   8,
		IgnoreProcessEnv: true,
	})
	if !errors.Is(err, dotenv.ErrMaxDepthExceeded) {
		t.Fatalf("expected ErrMaxDepthExceeded, got %v", err)
	}

	// 4. POSIX file permissions, irregular directory rejection, and symlink policy
	tmp := t.TempDir()
	insecureFile := filepath.Join(tmp, ".env.insecure")
	if err := os.WriteFile(insecureFile, []byte("APP_SECRET=top-secret-value\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(insecureFile, 0o644); err != nil {
		t.Fatal(err)
	}

	if runtime.GOOS != "windows" {
		// Warn policy records diagnostic
		warnEnv, err := dotenv.LoadFiles([]dotenv.FileSpec{{Path: insecureFile, Required: true}}, dotenv.Options{
			PermissionPolicy: dotenv.PermissionWarn,
			IgnoreProcessEnv: true,
		})
		if err != nil {
			t.Fatalf("PermissionWarn should succeed with diagnostic: %v", err)
		}
		if len(warnEnv.Diagnostics()) == 0 || warnEnv.Diagnostics()[0].Code != dotenv.DiagInsecurePermissions {
			t.Fatalf("expected DiagInsecurePermissions, got %v", warnEnv.Diagnostics())
		}

		// Strict policy rejects group/world-readable .env
		_, err = dotenv.LoadFiles([]dotenv.FileSpec{{Path: insecureFile, Required: true}}, dotenv.Options{
			PermissionPolicy: dotenv.PermissionStrict,
			IgnoreProcessEnv: true,
		})
		if !errors.Is(err, dotenv.ErrInsecurePermissions) {
			t.Fatalf("expected ErrInsecurePermissions under PermissionStrict, got %v", err)
		}

		// Secure 0600 passes PermissionStrict cleanly
		secureFile := filepath.Join(tmp, ".env.secure")
		if err := os.WriteFile(secureFile, []byte("APP_SECRET=locked-down\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := dotenv.LoadFiles([]dotenv.FileSpec{{Path: secureFile, Required: true}}, dotenv.Options{
			PermissionPolicy: dotenv.PermissionStrict,
			IgnoreProcessEnv: true,
		}); err != nil {
			t.Fatalf("0600 file failed PermissionStrict: %v", err)
		}

		// Symlink rejection when RejectSymlinks is enabled
		symPath := filepath.Join(tmp, ".env.link")
		if err := os.Symlink(secureFile, symPath); err == nil {
			_, err = dotenv.LoadFiles([]dotenv.FileSpec{{Path: symPath, Required: true}}, dotenv.Options{
				RejectSymlinks:   true,
				IgnoreProcessEnv: true,
			})
			if !errors.Is(err, dotenv.ErrIrregularFile) {
				t.Fatalf("expected ErrIrregularFile for rejected symlink, got %v", err)
			}
		}
	}

	// Directory passed as .env path must fail cleanly with ErrIrregularFile
	_, err = dotenv.LoadFiles([]dotenv.FileSpec{{Path: tmp, Required: true}}, dotenv.Options{IgnoreProcessEnv: true})
	if !errors.Is(err, dotenv.ErrIrregularFile) {
		t.Fatalf("expected ErrIrregularFile for directory, got %v", err)
	}

	// 5. Secret redaction across fmt, GoString, JSON, slog, RedactedMap, and Format
	const rawSecret = "super_sensitive_live_token_991122"
	secEnv, err := dotenv.ParseWithOptions(strings.NewReader(
		"APP_NAME=rawgo\nPWD=/srv/app\nAPI_TOKEN="+rawSecret+"\nDB_PWD="+rawSecret+"\n",
	), dotenv.Options{IgnoreProcessEnv: true})
	if err != nil {
		t.Fatal(err)
	}

	if secEnv.Redacted("PWD").Sensitive() {
		t.Errorf("POSIX PWD working directory should not be flagged sensitive")
	}
	rv := secEnv.Redacted("API_TOKEN")
	if !rv.Sensitive() || rv.Expose() != rawSecret {
		t.Fatalf("RedactedValue metadata/Expose mismatch")
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	logger.Info("env loaded", "token", rv, "app", secEnv.Redacted("APP_NAME"))
	jsonBytes, err := json.Marshal(map[string]any{"token": rv, "pwd": secEnv.Redacted("DB_PWD")})
	if err != nil {
		t.Fatal(err)
	}

	surfaces := []string{
		fmt.Sprint(rv),
		fmt.Sprintf("%#v", rv),
		logBuf.String(),
		string(jsonBytes),
		fmt.Sprint(secEnv.RedactedMap()),
		secEnv.Format(dotenv.FormatOptions{RedactSensitive: true}),
	}
	for i, s := range surfaces {
		if strings.Contains(s, rawSecret) {
			t.Fatalf("SECURITY VIOLATION on surface #%d: leaked raw secret in %s", i, s)
		}
	}
}

func TestLayeredCascadeProvenanceAndExampleValidation(t *testing.T) {
	dir := t.TempDir()
	writeEnv := func(name, body string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	writeEnv(".env", "APP_NAME=rawgo\nDB_HOST=base-db\nEMPTY_KEY=\nLOG_LEVEL=info\nDSN=postgres://${DB_HOST}:5432/app\nOS_PROTECTED=from_file\n")
	writeEnv(".env.development", "DB_HOST=dev-db\nLOG_LEVEL=debug\n")
	writeEnv(".env.local", "DB_HOST=local-machine-db\nLOCAL_ONLY=true\n")
	writeEnv(".env.development.local", "LOG_LEVEL=trace\n")
	writeEnv(".env.testing", "DB_HOST=test-db\n")

	// 1. Development cascade with local overrides + simulated OS process precedence
	devEnv, err := dotenv.LoadLayered(dotenv.LayerOptions{
		Dir:                  dir,
		Environment:          "development",
		RequireBaseFile:      true,
		EnableLocalOverrides: true,
		Options: dotenv.Options{
			LookupEnv: func(k string) (string, bool) {
				if k == "OS_PROTECTED" {
					return "from_os_env", true
				}
				return "", false
			},
		},
	})
	if err != nil {
		t.Fatalf("LoadLayered(development) failed: %v", err)
	}

	// Cross-layer interpolation: DSN declared in .env sees DB_HOST overridden in .env.local!
	if got, want := devEnv.Value("DSN"), "postgres://local-machine-db:5432/app"; got != want {
		t.Errorf("DSN = %q, want %q", got, want)
	}
	if devEnv.Value("LOG_LEVEL") != "trace" {
		t.Errorf("LOG_LEVEL = %q, want trace (from .env.development.local)", devEnv.Value("LOG_LEVEL"))
	}

	// Verify explicit Absent vs Empty vs Overridden vs ProtectedByEnv states!
	if devEnv.State("TOTALLY_ABSENT") != dotenv.StateAbsent {
		t.Errorf("expected StateAbsent for TOTALLY_ABSENT")
	}
	if devEnv.State("EMPTY_KEY") != dotenv.StateEmpty {
		t.Errorf("expected StateEmpty for EMPTY_KEY, got %s", devEnv.State("EMPTY_KEY"))
	}
	if devEnv.State("APP_NAME") != dotenv.StateSet {
		t.Errorf("expected StateSet for APP_NAME")
	}
	osProt, ok := devEnv.Lookup("OS_PROTECTED")
	if !ok || osProt.Value != "from_os_env" || !osProt.Overridden || !osProt.ProtectedByEnv || osProt.Source != dotenv.SourceProcessEnv {
		t.Fatalf("OS_PROTECTED provenance mismatch: %+v", osProt)
	}

	// 2. Testing cascade skips .env.local automatically for deterministic test runs!
	testEnv, err := dotenv.LoadLayered(dotenv.LayerOptions{
		Dir:                  dir,
		Environment:          "testing",
		EnableLocalOverrides: true,
		Options:              dotenv.Options{IgnoreProcessEnv: true},
	})
	if err != nil {
		t.Fatalf("LoadLayered(testing) failed: %v", err)
	}
	if testEnv.Value("DB_HOST") != "test-db" || testEnv.Has("LOCAL_ONLY") {
		t.Fatalf("testing cascade must skip .env.local by default: DB_HOST=%q LOCAL_ONLY=%t", testEnv.Value("DB_HOST"), testEnv.Has("LOCAL_ONLY"))
	}

	// 3. Path traversal in Environment profile rejected
	_, err = dotenv.LoadLayered(dotenv.LayerOptions{Dir: dir, Environment: "../secret"})
	if !errors.Is(err, dotenv.ErrInvalidKey) {
		t.Fatalf("expected ErrInvalidKey for path traversal profile, got %v", err)
	}

	// 4. .env.example validation + live-secret hygiene detection
	exampleContent := "# @required\nAPP_NAME=example-app\n# @required\nEMPTY_KEY=must-be-populated\nMISSING_FROM_ENV=1\nSTRIPE_SECRET=sk_live_99887766554433221100abcdef\n"
	report, err := dotenv.ValidateExample(devEnv, strings.NewReader(exampleContent), dotenv.ExampleCheckOptions{
		DisallowEmptyForRequired: true,
		DisallowUndocumentedKeys: true,
	})
	if err != nil {
		t.Fatalf("ValidateExample failed: %v", err)
	}
	if report.Valid() || !errors.Is(report.Err(), dotenv.ErrExampleDrift) {
		t.Fatalf("expected invalid report with ErrExampleDrift, got valid=%t err=%v", report.Valid(), report.Err())
	}
	if !reflect.DeepEqual(report.MissingKeys, []string{"MISSING_FROM_ENV", "STRIPE_SECRET"}) {
		t.Errorf("MissingKeys = %v", report.MissingKeys)
	}
	if !reflect.DeepEqual(report.EmptyRequiredKeys, []string{"EMPTY_KEY"}) {
		t.Errorf("EmptyRequiredKeys = %v", report.EmptyRequiredKeys)
	}
	if len(report.UndocumentedKeys) == 0 {
		t.Errorf("expected undocumented keys reported")
	}
	if !reflect.DeepEqual(report.SuspectedSecretsInExample, []string{"STRIPE_SECRET"}) {
		t.Errorf("expected STRIPE_SECRET flagged as suspected live credential in example, got %v", report.SuspectedSecretsInExample)
	}
	if strings.Contains(report.Err().Error(), "sk_live_") {
		t.Fatalf("SECURITY VIOLATION: ExampleReport error leaked suspected live secret: %s", report.Err().Error())
	}
}

func TestExplicitApplyRestoreRollbackAndConcurrentIsolation(t *testing.T) {
	const testExistingKey = "RAWGO_DOTENV_TEST_EXISTING"
	const testNewKey = "RAWGO_DOTENV_TEST_NEW"

	t.Setenv(testExistingKey, "initial_os_value")
	_ = os.Unsetenv(testNewKey)

	env, err := dotenv.ParseWithOptions(strings.NewReader(
		testExistingKey+"=new_file_value\n"+testNewKey+"=created_value\n",
	), dotenv.Options{IgnoreProcessEnv: true})
	if err != nil {
		t.Fatal(err)
	}

	// Verify parsing did NOT mutate os.Environ()!
	if os.Getenv(testExistingKey) != "initial_os_value" || os.Getenv(testNewKey) != "" {
		t.Fatalf("ParseWithOptions unexpectedly mutated process environment")
	}

	// Non-overriding Apply preserves existing OS variable and sets new one
	changes1, err := dotenv.Apply(env, dotenv.ApplyOptions{OverrideExisting: false})
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv(testExistingKey) != "initial_os_value" || os.Getenv(testNewKey) != "created_value" {
		t.Fatalf("unexpected non-override Apply state")
	}
	if err := changes1.Restore(); err != nil {
		t.Fatal(err)
	}
	if _, exists := os.LookupEnv(testNewKey); exists {
		t.Fatalf("Restore() failed to unset newly introduced variable")
	}

	// Overriding Apply replaces existing OS variable and Restore() brings back initial_os_value!
	changes2, err := dotenv.Apply(env, dotenv.ApplyOptions{OverrideExisting: true})
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv(testExistingKey) != "new_file_value" || os.Getenv(testNewKey) != "created_value" {
		t.Fatalf("unexpected override Apply state")
	}
	if err := changes2.Restore(); err != nil {
		t.Fatal(err)
	}
	if os.Getenv(testExistingKey) != "initial_os_value" {
		t.Fatalf("Restore() failed to restore prior value, got %q", os.Getenv(testExistingKey))
	}

	// Partial failure rollback verification
	simStore := map[string]string{"K1": "orig1"}
	failEnv, _ := dotenv.ParseWithOptions(strings.NewReader("K1=updated1\nK2=updated2\n"), dotenv.Options{IgnoreProcessEnv: true})
	_, err = dotenv.Apply(failEnv, dotenv.ApplyOptions{
		OverrideExisting: true,
		LookupEnv:        func(k string) (string, bool) { v, ok := simStore[k]; return v, ok },
		SetEnv: func(k, v string) error {
			if k == "K2" {
				return errors.New("simulated setenv failure")
			}
			simStore[k] = v
			return nil
		},
		UnsetEnv: func(k string) error { delete(simStore, k); return nil },
	})
	if err == nil || simStore["K1"] != "orig1" {
		t.Fatalf("expected mid-Apply failure to roll back K1 to orig1, err=%v store=%v", err, simStore)
	}

	// Concurrent isolated parsing & formatting across 32 goroutines under -race
	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			payload := fmt.Sprintf("WORKER_ID=%d\nBASE=http://127.0.0.1:80%02d\nENDPOINT=${BASE}/health\nSECRET_KEY=\"tok_%d_\\$literal\"\n", id, id, id)
			e, err := dotenv.ParseWithOptions(strings.NewReader(payload), dotenv.Options{IgnoreProcessEnv: true})
			if err != nil {
				t.Errorf("worker %d parse error: %v", id, err)
				return
			}
			formatted := e.Format(dotenv.FormatOptions{SortKeys: true})
			roundTrip, err := dotenv.ParseString(formatted)
			if err != nil {
				t.Errorf("worker %d round-trip error: %v", id, err)
				return
			}
			if !reflect.DeepEqual(roundTrip, e.Map()) {
				t.Errorf("worker %d round-trip mismatch: got %v want %v", id, roundTrip, e.Map())
			}
		}(g)
	}
	wg.Wait()
}

func TestTopLevelConvenienceAPIsAndRequireChecks(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, ".env")
	override := filepath.Join(dir, ".env.override")

	if err := os.WriteFile(base, []byte("RAWGO_LOAD_A=base_a\nRAWGO_LOAD_B=base_b\nEMPTY_ONE=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(override, []byte("RAWGO_LOAD_B=override_b\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// ReadFile & ReadFiles
	m, err := dotenv.ReadFile(base)
	if err != nil || m["RAWGO_LOAD_A"] != "base_a" {
		t.Fatalf("ReadFile failed: %v / %v", err, m)
	}
	multi, err := dotenv.ReadFiles(base, override)
	if err != nil || multi.Value("RAWGO_LOAD_B") != "override_b" {
		t.Fatalf("ReadFiles failed: %v / %v", err, multi)
	}

	// RequireKeys vs RequireNonEmpty
	if err := multi.RequireKeys("RAWGO_LOAD_A", "EMPTY_ONE"); err != nil {
		t.Fatalf("RequireKeys should allow defined empty value: %v", err)
	}
	if err := multi.RequireKeys("MISSING_XYZ"); !errors.Is(err, dotenv.ErrMissingRequired) {
		t.Fatalf("expected ErrMissingRequired, got %v", err)
	}
	if err := multi.RequireNonEmpty("EMPTY_ONE"); !errors.Is(err, dotenv.ErrRequiredVariableEmpty) {
		t.Fatalf("expected ErrRequiredVariableEmpty, got %v", err)
	}

	// Load (preserves existing OS env) vs Overload (overwrites existing OS env)
	t.Setenv("RAWGO_LOAD_A", "preexisting_os_a")
	_ = os.Unsetenv("RAWGO_LOAD_B")
	defer os.Unsetenv("RAWGO_LOAD_B")

	if err := dotenv.Load(base, override); err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if os.Getenv("RAWGO_LOAD_A") != "preexisting_os_a" || os.Getenv("RAWGO_LOAD_B") != "override_b" {
		t.Fatalf("Load mismatch: A=%q B=%q", os.Getenv("RAWGO_LOAD_A"), os.Getenv("RAWGO_LOAD_B"))
	}

	if err := dotenv.Overload(base, override); err != nil {
		t.Fatalf("Overload failed: %v", err)
	}
	if os.Getenv("RAWGO_LOAD_A") != "base_a" || os.Getenv("RAWGO_LOAD_B") != "override_b" {
		t.Fatalf("Overload mismatch: A=%q B=%q", os.Getenv("RAWGO_LOAD_A"), os.Getenv("RAWGO_LOAD_B"))
	}

	// Missing required file error check
	if err := dotenv.Load(filepath.Join(dir, ".env.nonexistent")); !errors.Is(err, dotenv.ErrMissingRequired) {
		t.Fatalf("expected ErrMissingRequired for missing file, got %v", err)
	}
}
