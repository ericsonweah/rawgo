package dotenv_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ericsonweah/rawgo/primitives/dotenv"
)

// FuzzParseAndResolverSafety feeds arbitrary byte sequences into both strict
// and permissive parsers/resolvers, verifying panic-freedom, resource-limit
// enforcement, and lossless FormatMap -> ParseString round-trip invariants.
func FuzzParseAndResolverSafety(f *testing.F) {
	seeds := []string{
		"APP_NAME=rawgo\nPORT=8080\n",
		"EMPTY=\nDQ=\"hello\\nworld\\$literal\"\nSQ='raw\nmultiline'\n",
		"A=${B:-fallback}\nB=${C:+alt}\nC=value\n",
		"A=${B}\nB=${A}\n",
		"BAD=$(whoami)\n",
		"\xEF\xBB\xBFKEY=bom_value # comment\r\n",
		"NESTED=${OUTER:-${INNER:-default\\}brace}}\n",
		"ESC=\"\\u2713\\U0001F680\\\"\\\\\"\n",
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		// 1. Strict mode must never panic and must cap output sizes.
		env, err := dotenv.ParseWithOptions(strings.NewReader(string(data)), dotenv.Options{
			Mode:             dotenv.ModeStrict,
			MaxFileBytes:     64 * 1024,
			MaxValueBytes:    32 * 1024,
			MaxExpandDepth:   12,
			IgnoreProcessEnv: true,
		})
		if err == nil && env != nil {
			// Every valid UTF-8, NUL-free Environment must round-trip losslessly through Format!
			canRoundTrip := true
			for k, v := range env.Map() {
				if !utf8.ValidString(k) || !utf8.ValidString(v) || strings.IndexByte(k, 0) >= 0 || strings.IndexByte(v, 0) >= 0 {
					canRoundTrip = false
					break
				}
			}
			if canRoundTrip {
				formatted := env.Format(dotenv.FormatOptions{})
				rt, rtErr := dotenv.ParseString(formatted)
				if rtErr != nil {
					t.Fatalf("Format output failed ParseString: %v\nFormatted:\n%s", rtErr, formatted)
				}
				if !reflect.DeepEqual(rt, env.Map()) {
					t.Fatalf("Round-trip mismatch:\ngot:  %#v\nwant: %#v\nformatted:\n%s", rt, env.Map(), formatted)
				}
			}
		}

		// 2. Permissive mode must never panic either.
		_, _ = dotenv.ParseWithOptions(strings.NewReader(string(data)), dotenv.Options{
			Mode:             dotenv.ModePermissive,
			UnresolvedPolicy: dotenv.UnresolvedEmpty,
			MaxFileBytes:     64 * 1024,
			MaxValueBytes:    32 * 1024,
			MaxExpandDepth:   12,
			IgnoreProcessEnv: true,
		})
	})
}

// FuzzFormatMapRoundTrip verifies that arbitrary valid UTF-8 string values
// (containing quotes, backslashes, $, newlines, #, spaces, control bytes)
// round-trip losslessly through FormatMap -> ParseString.
func FuzzFormatMapRoundTrip(f *testing.F) {
	f.Add("APP_SECRET", "p@ss\"word\\with$dollar\nand\r\n#hash   ")
	f.Add("EMPTY_VAL", "")
	f.Add("CONTROL_CHARS", "bell\x07esc\x1bdel\x7f✓")

	f.Fuzz(func(t *testing.T, rawSuffix string, rawVal string) {
		if !utf8.ValidString(rawVal) || strings.IndexByte(rawVal, 0) >= 0 {
			return
		}
		var keyBuilder strings.Builder
		keyBuilder.WriteString("KEY_")
		for i := 0; i < len(rawSuffix) && keyBuilder.Len() < 32; i++ {
			c := rawSuffix[i]
			if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' {
				keyBuilder.WriteByte(c)
			}
		}
		key := keyBuilder.String()
		orig := map[string]string{key: rawVal}

		encoded := dotenv.FormatMap(orig, dotenv.FormatOptions{})
		decoded, err := dotenv.ParseString(encoded)
		if err != nil {
			t.Fatalf("ParseString failed on FormatMap output: %v\nencoded: %q", err, encoded)
		}
		if !reflect.DeepEqual(decoded, orig) {
			t.Fatalf("mismatch:\ngot:  %#v\nwant: %#v\nencoded:\n%s", decoded, orig, encoded)
		}
	})
}

var (
	smallEnvFixture = "APP_ENV=production\nHTTP_ADDR=127.0.0.1:8080\nLOG_LEVEL=info\nDB_POOL_MAX=25\nFEATURE_SSR=true\n"

	typicalAppEnvFixture = func() string {
		var b strings.Builder
		b.WriteString("# Application core\nAPP_NAME=rawgo-platform\nAPP_ENV=production\nHTTP_HOST=0.0.0.0\nHTTP_PORT=8080\n")
		b.WriteString("DB_HOST=db.internal.local\nDB_PORT=5432\nDB_USER=rawgo_app\nDB_NAME=rawgo_prod\n")
		b.WriteString("DATABASE_URL=\"postgres://${DB_USER}:secret_pass_123@${DB_HOST}:${DB_PORT}/${DB_NAME}?sslmode=verify-full\"\n")
		b.WriteString("REDIS_HOST=redis.internal.local\nREDIS_PORT=6379\nREDIS_URL=\"redis://${REDIS_HOST}:${REDIS_PORT}/0\"\n")
		for i := 0; i < 24; i++ {
			fmt.Fprintf(&b, "SERVICE_FLAG_%02d=enabled_tier_%d # inline note\n", i, i%4)
		}
		return b.String()
	}()

	largeEnvFixture = func() string {
		var b strings.Builder
		for i := 0; i < 1000; i++ {
			if i%10 == 0 {
				fmt.Fprintf(&b, "# Section %d configuration block\n", i/10)
			}
			if i%5 == 0 {
				fmt.Fprintf(&b, "QUOTED_KEY_%04d=\"value with spaces and \\\"escaped\\\" item %d\"\n", i, i)
			} else {
				fmt.Fprintf(&b, "PLAIN_KEY_%04d=service_endpoint_value_%04d.internal.rawgo.local\n", i, i)
			}
		}
		return b.String()
	}()

	heavyInterpolationFixture = func() string {
		var b strings.Builder
		b.WriteString("REGION=us-east-1\nDOMAIN=rawgo.internal\nPROTO=https\nPORT=8443\n")
		b.WriteString("BASE_HOST=${REGION}.${DOMAIN}\nBASE_ORIGIN=${PROTO}://${BASE_HOST}:${PORT}\n")
		for i := 0; i < 100; i++ {
			fmt.Fprintf(&b, "SVC_%03d_URL=\"${BASE_ORIGIN}/api/v%d/${SVC_%03d_SLUG:-service-%03d}/health\"\n", i, (i%3)+1, i, i)
		}
		return b.String()
	}()
)

func BenchmarkParseSmall(b *testing.B) {
	b.ReportAllocs()
	b.SetBytes(int64(len(smallEnvFixture)))
	for i := 0; i < b.N; i++ {
		m, err := dotenv.ParseString(smallEnvFixture)
		if err != nil || len(m) != 5 {
			b.Fatal(err)
		}
	}
}

func BenchmarkParseTypicalApp(b *testing.B) {
	b.ReportAllocs()
	b.SetBytes(int64(len(typicalAppEnvFixture)))
	for i := 0; i < b.N; i++ {
		m, err := dotenv.ParseString(typicalAppEnvFixture)
		if err != nil || len(m) != 36 {
			b.Fatal(err)
		}
	}
}

func BenchmarkParseLarge1000Keys(b *testing.B) {
	b.ReportAllocs()
	b.SetBytes(int64(len(largeEnvFixture)))
	for i := 0; i < b.N; i++ {
		m, err := dotenv.ParseString(largeEnvFixture)
		if err != nil || len(m) != 1000 {
			b.Fatal(err)
		}
	}
}

func BenchmarkHeavyInterpolation100Keys(b *testing.B) {
	b.ReportAllocs()
	b.SetBytes(int64(len(heavyInterpolationFixture)))
	for i := 0; i < b.N; i++ {
		m, err := dotenv.ParseString(heavyInterpolationFixture)
		if err != nil || len(m) != 106 {
			b.Fatal(err)
		}
	}
}

func BenchmarkMultiFileLayeredCascade(b *testing.B) {
	dir := b.TempDir()
	mustWrite := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			b.Fatal(err)
		}
	}
	mustWrite(".env", typicalAppEnvFixture)
	mustWrite(".env.production", "LOG_LEVEL=warn\nDB_HOST=prod-rds.internal\n")
	mustWrite(".env.local", "FEATURE_FLAG_01=local_override\n")
	mustWrite(".env.production.local", "HTTP_PORT=9090\n")

	layerOpts := dotenv.LayerOptions{
		Dir:                  dir,
		Environment:          "production",
		EnableLocalOverrides: true,
		Options: dotenv.Options{
			LookupEnv: func(k string) (string, bool) {
				if k == "HTTP_HOST" {
					return "10.0.0.12", true
				}
				return "", false
			},
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		env, err := dotenv.LoadLayered(layerOpts)
		if err != nil || env.Len() == 0 {
			b.Fatal(err)
		}
	}
}

func BenchmarkAdversarialMalformedAndBombDefense(b *testing.B) {
	var bomb strings.Builder
	bomb.WriteString("L0=aaaaaaaaaaaaaaaa\n")
	for i := 1; i <= 8; i++ {
		prev := fmt.Sprintf("${L%d}", i-1)
		fmt.Fprintf(&bomb, "L%d=%s\n", i, strings.Repeat(prev, 8))
	}
	payload := bomb.String()
	opts := dotenv.Options{
		MaxValueBytes:    32 * 1024,
		IgnoreProcessEnv: true,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := dotenv.ParseWithOptions(strings.NewReader(payload), opts)
		if err == nil {
			b.Fatal("expected expansion cap error")
		}
	}
}

func BenchmarkConcurrentIsolatedParse(b *testing.B) {
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			m, err := dotenv.ParseString(typicalAppEnvFixture)
			if err != nil || len(m) != 36 {
				b.Fatal(err)
			}
		}
	})
}
