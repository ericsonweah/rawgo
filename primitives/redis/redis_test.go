package redis

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ----------------------------------------------------------------------------
// 1. Protocol (RESP2 & RESP3), Limits, Redaction & URL Tests
// ----------------------------------------------------------------------------

func TestRESP2AndRESP3WireRoundTripAndPushHandling(t *testing.T) {
	var buf bytes.Buffer
	wr := NewWriter(&buf)

	// 1. Out-of-band RESP3 push frame preceding an attributed RESP3 Map reply!
	pushFrame := PushValue(BulkStringValue("invalidate"), ArrayValue(BulkStringValue("user:42")))
	if err := wr.WriteValue(pushFrame, 3); err != nil {
		t.Fatalf("WriteValue push: %v", err)
	}

	reply := MapValue(
		MapEntry{Key: SimpleStringValue("str"), Value: BulkBytesValue([]byte("bin\x00\xffval"))},
		MapEntry{Key: SimpleStringValue("int"), Value: IntValue(-9876543210)},
		MapEntry{Key: SimpleStringValue("bool"), Value: BoolValue(true)},
		MapEntry{Key: SimpleStringValue("double"), Value: DoubleValue(3.14159265)},
		MapEntry{Key: SimpleStringValue("inf"), Value: DoubleValue(math.Inf(1))},
		MapEntry{Key: SimpleStringValue("bignum"), Value: BigNumberValue("1234567890123456789012345678901234567890")},
		MapEntry{Key: SimpleStringValue("verbatim"), Value: VerbatimValue("mkd", []byte("# Heading"))},
		MapEntry{Key: SimpleStringValue("set"), Value: SetValue(BulkStringValue("a"), BulkStringValue("b"))},
		MapEntry{Key: SimpleStringValue("null"), Value: NullRESP3Value()},
	)
	reply.Attrs = []MapEntry{
		{Key: SimpleStringValue("ttl"), Value: IntValue(120)},
	}
	if err := wr.WriteValue(reply, 3); err != nil {
		t.Fatalf("WriteValue reply: %v", err)
	}
	if err := wr.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	var pushed []Value
	rd := NewReader(&buf)
	rd.OnPush = func(v Value) {
		pushed = append(pushed, v)
	}

	got, err := rd.ReadReply()
	if err != nil {
		t.Fatalf("ReadReply: %v", err)
	}
	if len(pushed) != 1 || pushed[0].Array[0].String() != "invalidate" {
		t.Fatalf("expected 1 push frame before reply, got %+v", pushed)
	}
	if len(got.Attrs) != 1 || got.Attrs[0].Key.String() != "ttl" {
		t.Fatalf("expected RESP3 attribute metadata, got %+v", got.Attrs)
	}
	if got.Type != TypeMap || len(got.Map) != 9 {
		t.Fatalf("expected 9-entry TypeMap, got %s (%d)", got.Type, len(got.Map))
	}

	b, err := got.Map[0].Value.AsBytes()
	if err != nil || !bytes.Equal(b, []byte("bin\x00\xffval")) {
		t.Fatalf("binary bulk mismatch: %v %x", err, b)
	}
	bi, err := got.Map[5].Value.AsBigInt()
	if err != nil || bi.String() != "1234567890123456789012345678901234567890" {
		t.Fatalf("big int mismatch: %v %v", err, bi)
	}
	if got.Map[6].Value.VerbatimFormat != "mkd" || got.Map[6].Value.String() != "# Heading" {
		t.Fatalf("verbatim mismatch: %+v", got.Map[6].Value)
	}
	if !got.Map[8].Value.IsNull() {
		t.Fatalf("expected null entry")
	}

	// Verify RESP2 downgrade encoding of RESP3 Map/Set/Bool/Double/Null
	buf.Reset()
	if err := wr.WriteValue(reply, 2); err != nil {
		t.Fatalf("WriteValue RESP2 downgrade: %v", err)
	}
	_ = wr.Flush()
	gotV2, err := rd.ReadReply()
	if err != nil || gotV2.Type != TypeArray {
		t.Fatalf("expected downgraded RESP2 TypeArray, got %v (err=%v)", gotV2.Type, err)
	}
}

func TestProtocolLimitsAndHostileFramingProtection(t *testing.T) {
	limits := ProtoLimits{
		MaxBulkBytes:     1024,
		MaxCollectionLen: 16,
		MaxLineBytes:     128,
		MaxNestingDepth:  4,
	}

	cases := []struct {
		name    string
		wire    string
		wantErr error
	}{
		{
			name:    "oversize_bulk_header_no_oom",
			wire:    "$999999999999\r\nabc",
			wantErr: ErrProtocolLimit,
		},
		{
			name:    "oversize_array_header_no_oom",
			wire:    "*999999999\r\n",
			wantErr: ErrProtocolLimit,
		},
		{
			name:    "oversize_single_line",
			wire:    "+" + strings.Repeat("A", 300) + "\r\n",
			wantErr: ErrProtocolLimit,
		},
		{
			name:    "excessive_nesting_depth",
			wire:    "*1\r\n*1\r\n*1\r\n*1\r\n*1\r\n*1\r\n+OK\r\n",
			wantErr: ErrProtocolLimit,
		},
		{
			name:    "truncated_bulk_payload",
			wire:    "$10\r\nshort",
			wantErr: io.ErrUnexpectedEOF,
		},
		{
			name:    "missing_bulk_crlf",
			wire:    "$5\r\nhelloXX",
			wantErr: ErrProtocol,
		},
		{
			name:    "unknown_prefix",
			wire:    "^123\r\n",
			wantErr: ErrProtocol,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rd := NewReaderWithLimits(strings.NewReader(tc.wire), 4096, limits)
			_, err := rd.ReadReply()
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err=%v, want errors.Is(%v)", err, tc.wantErr)
			}
		})
	}
}

func TestParseURLAndSecretRedaction(t *testing.T) {
	u := "rediss://acl_admin:super-secret-pw-999@cache.internal.example:6380/3?protocol=3&max_conns=64&dial_timeout=1500ms&client_name=billing"
	opts, err := ParseURL(u)
	if err != nil {
		t.Fatalf("ParseURL: %v", err)
	}
	if opts.TLSConfig == nil || opts.TLSConfig.MinVersion != tls.VersionTLS12 || opts.TLSConfig.ServerName != "cache.internal.example" {
		t.Fatalf("unexpected TLSConfig: %+v", opts.TLSConfig)
	}
	if opts.Username != "acl_admin" || opts.Password != "super-secret-pw-999" || opts.DB != 3 || opts.Protocol != 3 || opts.MaxConns != 64 {
		t.Fatalf("unexpected parsed options: %s", opts.String())
	}

	// Ensure String(), GoString(), RedactedURL(), and RedactCommandArgs NEVER leak secrets
	for _, repr := range []string{opts.String(), fmt.Sprintf("%#v", opts), opts.RedactedURL()} {
		if strings.Contains(repr, "super-secret-pw-999") {
			t.Fatalf("SECRET LEAKED in representation: %s", repr)
		}
		if !strings.Contains(repr, "[REDACTED]") {
			t.Fatalf("expected [REDACTED] marker in %s", repr)
		}
	}

	redHello := strings.Join(RedactCommandArgs([]any{"HELLO", 3, "AUTH", "acl_admin", "super-secret-pw-999"}), " ")
	if strings.Contains(redHello, "super-secret-pw-999") {
		t.Fatalf("SECRET LEAKED in HELLO redaction: %s", redHello)
	}
	redAuth := strings.Join(RedactCommandArgs([]any{"AUTH", "super-secret-pw-999"}), " ")
	if strings.Contains(redAuth, "super-secret-pw-999") {
		t.Fatalf("SECRET LEAKED in AUTH redaction: %s", redAuth)
	}
	redCfg := strings.Join(RedactCommandArgs([]any{"CONFIG", "SET", "requirepass", "super-secret-pw-999"}), " ")
	if strings.Contains(redCfg, "super-secret-pw-999") {
		t.Fatalf("SECRET LEAKED in CONFIG SET redaction: %s", redCfg)
	}
}

// ----------------------------------------------------------------------------
// 2. Complete Data Capabilities Across RESP2 and RESP3
// ----------------------------------------------------------------------------

func TestAllDataStructuresBinaryUnicodeAndProtocols(t *testing.T) {
	srv, err := NewMiniServer()
	if err != nil {
		t.Fatalf("NewMiniServer: %v", err)
	}
	defer srv.Close()

	for _, proto := range []int{2, 3} {
		t.Run(fmt.Sprintf("RESP%d", proto), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			c := NewClient(Options{
				Addr:       srv.Addr(),
				Protocol:   proto,
				ClientName: "unit-suite",
			})
			defer c.Close()

			if err := c.Connect(ctx); err != nil {
				t.Fatalf("Connect: %v", err)
			}
			if err := c.FlushDB(ctx, false); err != nil {
				t.Fatalf("FlushDB: %v", err)
			}

			// 1. Binary & Unicode Strings + Counters + Conditional SetArgs
			rawBin := []byte{0x00, 0xff, 0x10, '\r', '\n', 0xfe}
			unicodeKey := "键:🚀:αβγ"
			if err := c.SetBytes(ctx, unicodeKey, rawBin, 5*time.Second); err != nil {
				t.Fatalf("SetBytes: %v", err)
			}
			gotBin, err := c.GetBytes(ctx, unicodeKey)
			if err != nil || !bytes.Equal(gotBin, rawBin) {
				t.Fatalf("GetBytes mismatch: %v %x", err, gotBin)
			}
			ttl, err := c.TTL(ctx, unicodeKey)
			if err != nil || ttl <= 0 {
				t.Fatalf("expected positive TTL, got %v (err=%v)", ttl, err)
			}

			// Native io.Reader / io.Writer streaming over RESP wire without giant heap copies
			streamPayload := bytes.Repeat([]byte("stream-chunk-\x00\xff\r\n"), 512)
			if err := c.SetReader(ctx, "stream:blob", bytes.NewReader(streamPayload), int64(len(streamPayload)), 5*time.Second); err != nil {
				t.Fatalf("SetReader: %v", err)
			}
			var streamedOut bytes.Buffer
			nStreamed, err := c.GetWriter(ctx, "stream:blob", &streamedOut)
			if err != nil || nStreamed != int64(len(streamPayload)) || !bytes.Equal(streamedOut.Bytes(), streamPayload) {
				t.Fatalf("GetWriter mismatch: n=%d err=%v", nStreamed, err)
			}
			if _, err := c.GetWriter(ctx, "stream:missing", &streamedOut); !IsNil(err) {
				t.Fatalf("GetWriter missing expected ErrNil, got %v", err)
			}

			okNX, err := c.SetNX(ctx, "cond:key", "v1", 0)
			if err != nil || !okNX {
				t.Fatalf("SetNX first should succeed: %v %v", okNX, err)
			}
			okNX2, err := c.SetNX(ctx, "cond:key", "v2", 0)
			if err != nil || okNX2 {
				t.Fatalf("SetNX duplicate should return false: %v %v", okNX2, err)
			}
			prev, okSetGet, err := c.SetArgs(ctx, "cond:key", "v3", SetOptions{XX: true, Get: true})
			if err != nil || !okSetGet || prev != "v1" {
				t.Fatalf("SetArgs XX GET got (%q, %v, %v)", prev, okSetGet, err)
			}
			delVal, err := c.GetDel(ctx, "cond:key")
			if err != nil || delVal != "v3" {
				t.Fatalf("GetDel got %q (%v)", delVal, err)
			}
			if _, err := c.Get(ctx, "cond:key"); !IsNil(err) {
				t.Fatalf("expected ErrNil after GetDel, got %v", err)
			}

			if n, _ := c.IncrBy(ctx, "ctr", 10); n != 10 {
				t.Fatalf("IncrBy got %d", n)
			}
			if f, _ := c.IncrByFloat(ctx, "fctr", 1.5); math.Abs(f-1.5) > 1e-6 {
				t.Fatalf("IncrByFloat got %f", f)
			}

			// 2. Hashes
			if _, err := c.HSetMap(ctx, "user:1", map[string]string{"name": "Ada", "role": "architect"}); err != nil {
				t.Fatalf("HSetMap: %v", err)
			}
			if _, err := c.HIncrBy(ctx, "user:1", "logins", 3); err != nil {
				t.Fatalf("HIncrBy: %v", err)
			}
			hmap, err := c.HGetAll(ctx, "user:1")
			if err != nil || hmap["name"] != "Ada" || hmap["logins"] != "3" {
				t.Fatalf("HGetAll mismatch: %+v (%v)", hmap, err)
			}
			// WRONGTYPE classification check
			_, wtErr := c.LPush(ctx, "user:1", "bad")
			if !IsWrongType(wtErr) {
				t.Fatalf("expected WRONGTYPE error, got %v", wtErr)
			}

			// 3. Lists & Blocking Pop + Context Cancellation
			_, _ = c.RPush(ctx, "jobs", "j1", "j2", "j3")
			moved, err := c.LMove(ctx, "jobs", "processing", "LEFT", "RIGHT")
			if err != nil || moved != "j1" {
				t.Fatalf("LMove: %q (%v)", moved, err)
			}
			go func() {
				time.Sleep(25 * time.Millisecond)
				_, _ = c.LPush(ctx, "wakeup:list", "ready-now")
			}()
			bKey, bVal, err := c.BLPop(ctx, time.Second, "wakeup:list")
			if err != nil || bKey != "wakeup:list" || bVal != "ready-now" {
				t.Fatalf("BLPop wakeup got (%q, %q, %v)", bKey, bVal, err)
			}

			// Verify context cancellation immediately interrupts blocking BLPOP!
			cancelCtx, cancelNow := context.WithTimeout(ctx, 40*time.Millisecond)
			startCancel := time.Now()
			_, _, cancelErr := c.BLPop(cancelCtx, 5*time.Second, "empty:forever")
			cancelNow()
			if cancelErr == nil || time.Since(startCancel) > 500*time.Millisecond {
				t.Fatalf("BLPop cancellation took %v, err=%v", time.Since(startCancel), cancelErr)
			}

			// 4. Sets
			_, _ = c.SAdd(ctx, "s1", "go", "rust", "zig")
			_, _ = c.SAdd(ctx, "s2", "go", "c")
			inter, err := c.SInter(ctx, "s1", "s2")
			if err != nil || len(inter) != 1 || inter[0] != "go" {
				t.Fatalf("SInter: %+v (%v)", inter, err)
			}
			smis, err := c.SMIsMember(ctx, "s1", "go", "python")
			if err != nil || len(smis) != 2 || !smis[0] || smis[1] {
				t.Fatalf("SMIsMember: %+v (%v)", smis, err)
			}

			// 5. Sorted Sets (ZSET)
			_, _ = c.ZAdd(ctx, "lb",
				ZMember{Member: "alice", Score: 100},
				ZMember{Member: "bob", Score: 250},
				ZMember{Member: "carol", Score: 175},
			)
			top, err := c.ZRevRangeWithScores(ctx, "lb", 0, 1)
			if err != nil || len(top) != 2 || top[0].Member != "bob" || top[0].Score != 250 {
				t.Fatalf("ZRevRangeWithScores: %+v (%v)", top, err)
			}
			scores, found, err := c.ZMScore(ctx, "lb", "alice", "nobody")
			if err != nil || !found[0] || scores[0] != 100 || found[1] {
				t.Fatalf("ZMScore: %+v %+v (%v)", scores, found, err)
			}

			// 6. Bitmaps, HyperLogLog & Geospatial
			_, _ = c.SetBit(ctx, "bmp", 3, 1)
			_, _ = c.SetBit(ctx, "bmp", 19, 1)
			if bc, _ := c.BitCount(ctx, "bmp"); bc != 2 {
				t.Fatalf("BitCount got %d, want 2", bc)
			}
			_, _ = c.PFAdd(ctx, "hll", "u1", "u2", "u3", "u2")
			if pfc, _ := c.PFCount(ctx, "hll"); pfc != 3 {
				t.Fatalf("PFCount got %d, want 3", pfc)
			}
			_, _ = c.GeoAdd(ctx, "cities",
				GeoLocation{Name: "sf", Longitude: -122.4194, Latitude: 37.7749},
				GeoLocation{Name: "oakland", Longitude: -122.2712, Latitude: 37.8044},
				GeoLocation{Name: "nyc", Longitude: -74.0060, Latitude: 40.7128},
			)
			nearby, err := c.GeoSearch(ctx, "cities", GeoSearchQuery{
				Member:   "sf",
				Radius:   25,
				Unit:     "km",
				Sort:     "ASC",
				WithDist: true,
			})
			if err != nil || len(nearby) != 2 || nearby[0].Name != "sf" || nearby[1].Name != "oakland" {
				t.Fatalf("GeoSearch nearby: %+v (%v)", nearby, err)
			}

			// 7. Safe ScanIterator
			for i := 0; i < 45; i++ {
				_ = c.Set(ctx, fmt.Sprintf("scan:item:%02d", i), i, 0)
			}
			it := c.NewScanIterator("scan:item:*", 10)
			seen := 0
			for it.Next(ctx) {
				seen++
			}
			if it.Err() != nil || seen != 45 {
				t.Fatalf("ScanIterator seen=%d err=%v", seen, it.Err())
			}
		})
	}
}

// ----------------------------------------------------------------------------
// 3. TLS, ACLs, Live Credential Rotation, Pool Exhaustion & Retry Safety
// ----------------------------------------------------------------------------

func generateLoopbackTLSConfigs(t *testing.T) (*tls.Config, *tls.Config) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa: %v", err)
	}
	tmpl := x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:              []string{"localhost"},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, _ := x509.MarshalECPrivateKey(priv)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("X509KeyPair: %v", err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(certPEM)

	serverTLS := &tls.Config{
		Certificates: []tls.Certificate{pair},
		MinVersion:   tls.VersionTLS12,
	}
	clientTLS := &tls.Config{
		RootCAs:    roots,
		ServerName: "127.0.0.1",
		MinVersion: tls.VersionTLS12,
	}
	return serverTLS, clientTLS
}

func TestTLSACLCredentialRotationAndUntrustedCertRejection(t *testing.T) {
	serverTLS, clientTLS := generateLoopbackTLSConfigs(t)
	srv, err := NewMiniServer(MiniServerOptions{
		TLSConfig: serverTLS,
		Username:  "svc_orders",
		Password:  "secret-v1",
	})
	if err != nil {
		t.Fatalf("NewMiniServer TLS: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Untrusted TLS certificate must be rejected by default verification
	untrustedClient := NewClient(Options{
		Addr:        srv.Addr(),
		TLSConfig:   &tls.Config{ServerName: "127.0.0.1"},
		Username:    "svc_orders",
		Password:    "secret-v1",
		MaxRetries:  -1,
		DialTimeout: time.Second,
	})
	defer untrustedClient.Close()
	if err := untrustedClient.Connect(ctx); err == nil {
		t.Fatalf("expected TLS verification error with empty RootCAs")
	}

	// 2. Dynamic CredentialsProvider rotation across secret rotation + reconnect
	var currentPass atomic.Value
	currentPass.Store("secret-v1")

	rotClient := NewClient(Options{
		Addr:      srv.Addr(),
		TLSConfig: clientTLS,
		Protocol:  3,
		CredentialsProvider: func(context.Context) (string, string, error) {
			return "svc_orders", currentPass.Load().(string), nil
		},
	})
	defer rotClient.Close()

	if err := rotClient.Set(ctx, "tls:key", "encrypted-v1", 0); err != nil {
		t.Fatalf("TLS Set v1: %v", err)
	}

	// Rotate password on both server and client provider, then drop existing sockets
	srv.SetPassword("svc_orders", "secret-v2-rotated")
	currentPass.Store("secret-v2-rotated")
	srv.CloseClientConns()

	// Next new connection uses rotated secret seamlessly
	if err := rotClient.Set(ctx, "tls:key", "encrypted-v2", 0); err != nil {
		t.Fatalf("TLS Set after credential rotation: %v", err)
	}
	got, err := rotClient.Get(ctx, "tls:key")
	if err != nil || got != "encrypted-v2" {
		t.Fatalf("TLS Get got %q (%v)", got, err)
	}
}

func TestPoolExhaustionReaperIdempotencyRetryAndTransactions(t *testing.T) {
	aofPath := filepath.Join(t.TempDir(), "mini.aof")
	srv, err := NewMiniServer(MiniServerOptions{AOFPath: aofPath})
	if err != nil {
		t.Fatalf("NewMiniServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	var hookEvents atomic.Int32
	client := NewClient(Options{
		Addr:                  srv.Addr(),
		MaxConns:              2,
		MinIdleConns:          2,
		MaxConnIdleTime:       120 * time.Millisecond,
		PoolTimeout:           80 * time.Millisecond,
		ReadTimeout:           400 * time.Millisecond,
		RetryReadOnlyCommands: true,
		Hooks:                 []Hook{testCountingHook{count: &hookEvents}},
	})
	defer client.Close()

	if err := client.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	// 1. Pool exhaustion under slow server response
	srv.SetResponseDelay(200 * time.Millisecond)
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := client.DoTimeout(ctx, 500*time.Millisecond, "PING")
			errs <- e
		}()
	}
	wg.Wait()
	close(errs)
	srv.SetResponseDelay(0)

	sawPoolExhausted := false
	for e := range errs {
		if errors.Is(e, ErrPoolExhausted) {
			sawPoolExhausted = true
		}
	}
	if !sawPoolExhausted {
		t.Fatalf("expected ErrPoolExhausted when 4 concurrent callers contend for MaxConns=2")
	}

	// 2. Idle reaper evicts expired connections cleanly
	time.Sleep(260 * time.Millisecond)
	snap := client.MetricsSnapshot()
	if snap.StaleConnsEvicted == 0 {
		t.Fatalf("expected idle reaper to evict stale connections, got %+v", snap)
	}

	// 3. Non-idempotent INCR must NEVER retry after write when connection drops mid-command!
	_ = client.Set(ctx, "idem:key", "safe-val", 0)
	srv.InjectDropNextCommands(1)
	_, incrErr := client.Incr(ctx, "non-idem:counter")
	if !IsAmbiguousOutcome(incrErr) {
		t.Fatalf("expected AmbiguousOutcomeError for dropped non-idempotent INCR, got %v", incrErr)
	}

	// Read-only GET WITH RetryReadOnlyCommands=true DOES safely recover from 1 transient drop!
	srv.InjectDropNextCommands(1)
	val, getErr := client.Get(ctx, "idem:key")
	if getErr != nil || val != "safe-val" {
		t.Fatalf("expected idempotent GET to recover on retry, got %q (%v)", val, getErr)
	}

	// 4. Pipeline with mixed valid + application error preserves stream sync
	pipe := client.Pipeline()
	fSet := pipe.Set("pipe:str", "hello", 0)
	fBad := pipe.Do("LPUSH", "pipe:str", "wrongtype")
	fGet := pipe.Get("pipe:str")
	_, pipeErr := pipe.Exec(ctx)
	if !IsWrongType(pipeErr) || !IsWrongType(fBad.Err) {
		t.Fatalf("expected WRONGTYPE in pipeline, got %v / %v", pipeErr, fBad.Err)
	}
	if s, err := fSet.String(); err != nil || s != "OK" {
		t.Fatalf("pipeline fSet failed: %q %v", s, err)
	}
	if s, err := fGet.String(); err != nil || s != "hello" {
		t.Fatalf("pipeline fGet failed: %q %v", s, err)
	}

	// 5. Optimistic WATCH / MULTI / EXEC conflict + RunTxWithRetry convergence
	_ = client.Set(ctx, "acct:bal", 100, 0)
	interfered := false
	_, txErr := client.Tx(ctx, []string{"acct:bal"}, func(conn *PinnedConn, p *Pipeline) error {
		curStr, err := conn.Get(ctx, "acct:bal")
		if err != nil {
			return err
		}
		if !interfered {
			interfered = true
			// Concurrent modification from another pooled connection before EXEC!
			_ = client.Set(ctx, "acct:bal", 250, 0)
		}
		p.Set("acct:bal", curStr+"-updated", 0)
		return nil
	})
	if !IsWatchConflict(txErr) {
		t.Fatalf("expected ErrWatchConflict, got %v", txErr)
	}

	// RunTxWithRetry succeeds cleanly
	_, retryTxErr := client.RunTxWithRetry(ctx, 3, []string{"acct:bal"}, func(conn *PinnedConn, p *Pipeline) error {
		cur, err := conn.Get(ctx, "acct:bal")
		if err != nil {
			return err
		}
		p.Set("acct:bal", cur+":committed", 0)
		return nil
	})
	if retryTxErr != nil {
		t.Fatalf("RunTxWithRetry: %v", retryTxErr)
	}

	// 6. Lua Script NOSCRIPT -> EVAL caching & Registered Function FCALL
	srv.RegisterFunction("double_arg", func(_ []string, args []string) (Value, error) {
		n := len(args)
		if n == 0 {
			return IntValue(0), nil
		}
		return BulkStringValue(args[0] + args[0]), nil
	})
	echoKeyScript := NewScript("return KEYS[1]")
	sv, err := echoKeyScript.Run(ctx, client, []string{"script:key:1"})
	if err != nil || sv.String() != "script:key:1" {
		t.Fatalf("Script.Run got %v (%v)", sv, err)
	}
	fv, err := client.FCall(ctx, "double_arg", nil, "go")
	if err != nil || fv.String() != "gogo" {
		t.Fatalf("FCall got %v (%v)", fv, err)
	}

	if hookEvents.Load() == 0 {
		t.Fatalf("expected Hook callbacks to execute")
	}

	// Verify AOF persistence across server restart
	_ = srv.Close()
	srv2, err := NewMiniServer(MiniServerOptions{AOFPath: aofPath})
	if err != nil {
		t.Fatalf("Reload NewMiniServer: %v", err)
	}
	defer srv2.Close()
	c2 := NewClient(Options{Addr: srv2.Addr()})
	defer c2.Close()
	reloaded, err := c2.Get(ctx, "idem:key")
	if err != nil || reloaded != "safe-val" {
		t.Fatalf("AOF reload got %q (%v)", reloaded, err)
	}
}

type testCountingHook struct {
	BaseHook
	count *atomic.Int32
}

func (h testCountingHook) AfterCommand(_ context.Context, ev CommandEvent) {
	for _, arg := range ev.RedactedArgs {
		if strings.Contains(arg, "secret-") {
			panic("unredacted secret passed to Hook")
		}
	}
	h.count.Add(1)
}

// ----------------------------------------------------------------------------
// 4. Pub/Sub, Streams + Consumer Groups & Distributed Coordination
// ----------------------------------------------------------------------------

func TestWirePubSubReconnectShardedAndBackpressure(t *testing.T) {
	srv, err := NewMiniServer()
	if err != nil {
		t.Fatalf("NewMiniServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	pub := NewClient(Options{Addr: srv.Addr(), Protocol: 3})
	defer pub.Close()

	reconnected := make(chan struct{}, 2)
	ps, err := pub.NewPubSub(ctx, PubSubOptions{
		ChannelBufferSize:   16,
		MinReconnectBackoff: 15 * time.Millisecond,
		MaxReconnectBackoff: 60 * time.Millisecond,
		OnReconnect: func(_ int, err error) {
			if err == nil {
				select {
				case reconnected <- struct{}{}:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("NewPubSub: %v", err)
	}
	defer ps.Close()

	if err := ps.Subscribe(ctx, "orders"); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	if err := ps.PSubscribe(ctx, "alerts:*"); err != nil {
		t.Fatalf("PSubscribe: %v", err)
	}
	if err := ps.SSubscribe(ctx, "shard:{42}"); err != nil {
		t.Fatalf("SSubscribe: %v", err)
	}

	_, _ = pub.Publish(ctx, "orders", "ord-1")
	_, _ = pub.Publish(ctx, "alerts:cpu", "95%")
	_, _ = pub.SPublish(ctx, "shard:{42}", "sharded-msg")

	for i := 0; i < 3; i++ {
		select {
		case m := <-ps.Channel():
			if m.Payload == "" {
				t.Fatalf("empty pubsub payload: %+v", m)
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for initial pubsub message %d", i)
		}
	}

	// Simulate abrupt connection drop and verify automatic resubscription!
	srv.CloseClientConns()
	select {
	case <-reconnected:
	case <-ctx.Done():
		t.Fatalf("timed out waiting for PubSub auto-reconnect")
	}
	// Give server 20ms to process resubscribe frames
	time.Sleep(25 * time.Millisecond)

	if _, err := pub.Publish(ctx, "orders", "after-reconnect"); err != nil {
		t.Fatalf("Publish after reconnect: %v", err)
	}
	select {
	case m := <-ps.Channel():
		if m.Payload != "after-reconnect" {
			t.Fatalf("unexpected payload %q", m.Payload)
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for message after reconnect")
	}

	// Test BackpressureDisconnect slow-consumer protection
	slowPS, err := pub.NewPubSub(ctx, PubSubOptions{
		ChannelBufferSize: 2,
		Backpressure:      BackpressureDisconnect,
	})
	if err != nil {
		t.Fatalf("NewPubSub slow: %v", err)
	}
	defer slowPS.Close()
	_ = slowPS.Subscribe(ctx, "firehose")
	for i := 0; i < 6; i++ {
		_, _ = pub.Publish(ctx, "firehose", fmt.Sprintf("m-%d", i))
	}
	// Drain channel until closed
	for range slowPS.Channel() {
	}
	if !errors.Is(slowPS.Err(), ErrSlowConsumer) {
		t.Fatalf("expected ErrSlowConsumer on overflow, got %v", slowPS.Err())
	}
}

func TestStreamsConsumerGroupsXAutoClaimAndWorker(t *testing.T) {
	srv, err := NewMiniServer()
	if err != nil {
		t.Fatalf("NewMiniServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	c := NewClient(Options{Addr: srv.Addr(), Protocol: 3})
	defer c.Close()

	if err := c.XGroupCreateMkStream(ctx, "events:billing", "cg-1", "0"); err != nil {
		t.Fatalf("XGroupCreateMkStream: %v", err)
	}
	for i := 1; i <= 5; i++ {
		if _, err := c.XAdd(ctx, XAddArgs{
			Stream: "events:billing",
			MaxLen: 100,
			Approx: true,
			Values: []any{"seq", i, "kind", "invoice"},
		}); err != nil {
			t.Fatalf("XAdd %d: %v", i, err)
		}
	}

	// Simulate crashed worker-dead reading 2 messages and NEVER acknowledging them!
	batches, err := c.XReadGroup(ctx, XReadGroupArgs{
		Group:    "cg-1",
		Consumer: "worker-dead",
		Streams:  []string{"events:billing", ">"},
		Count:    2,
	})
	if err != nil || len(batches) != 1 || len(batches[0].Messages) != 2 {
		t.Fatalf("XReadGroup worker-dead: %+v (%v)", batches, err)
	}

	pend, err := c.XPending(ctx, "events:billing", "cg-1")
	if err != nil || pend.Count != 2 {
		t.Fatalf("expected 2 pending entries, got %+v (%v)", pend, err)
	}

	time.Sleep(35 * time.Millisecond)

	// Start StreamWorker ("worker-live") that BOTH consumes remaining 3 new entries AND XAUTOCLAIMs the 2 stalled entries!
	var processedIDs sync.Map
	var totalDone atomic.Int32
	workerCtx, stopWorker := context.WithCancel(ctx)
	worker := NewStreamWorker(c, StreamWorkerOptions{
		Stream:        "events:billing",
		Group:         "cg-1",
		Consumer:      "worker-live",
		EnsureGroup:   true,
		BatchSize:     4,
		BlockDuration: 40 * time.Millisecond,
		ClaimInterval: 20 * time.Millisecond,
		ClaimMinIdle:  20 * time.Millisecond,
	}, func(_ context.Context, msg StreamMessage) error {
		processedIDs.Store(msg.ID, msg.Values["seq"])
		if totalDone.Add(1) >= 5 {
			stopWorker()
		}
		return nil
	})

	if err := worker.Run(workerCtx); err != nil {
		t.Fatalf("StreamWorker.Run: %v", err)
	}
	st := worker.Stats()
	if st.Processed < 5 || st.Acked < 5 || st.Claimed < 2 {
		t.Fatalf("expected Processed>=5 Acked>=5 Claimed>=2, got %+v", st)
	}
	pendAfter, err := c.XPending(ctx, "events:billing", "cg-1")
	if err != nil || pendAfter.Count != 0 {
		t.Fatalf("expected 0 pending after worker recovery, got %+v (%v)", pendAfter, err)
	}
}

func TestDistributedCoordinationLocksRateLimitersAndNamespace(t *testing.T) {
	srv, err := NewMiniServer()
	if err != nil {
		t.Fatalf("NewMiniServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c := NewClient(Options{Addr: srv.Addr()})
	defer c.Close()

	// 1. Distributed Lock mutual exclusion, Extend, wrong-token protection, Unlock
	lock1, ok, err := c.TryLock(ctx, "lock:job:1", 2*time.Second)
	if err != nil || !ok {
		t.Fatalf("TryLock 1 failed: %v %v", ok, err)
	}
	if _, ok2, _ := c.TryLock(ctx, "lock:job:1", 2*time.Second); ok2 {
		t.Fatalf("concurrent TryLock must fail while lock1 is held")
	}
	forged := &Lock{exec: c, key: "lock:job:1", token: "forged-token", ttl: time.Second}
	if !errors.Is(forged.Unlock(ctx), ErrLockNotHeld) {
		t.Fatalf("expected ErrLockNotHeld for forged token unlock")
	}
	if err := lock1.Extend(ctx, 3*time.Second); err != nil {
		t.Fatalf("lock1.Extend: %v", err)
	}
	if err := lock1.Unlock(ctx); err != nil {
		t.Fatalf("lock1.Unlock: %v", err)
	}

	// 2. Sliding-Window & Token-Bucket Rate Limiters
	for i := 0; i < 3; i++ {
		dec, err := c.AllowSlidingWindow(ctx, "rl:sw:ip1", 3, time.Second)
		if err != nil || !dec.Allowed {
			t.Fatalf("AllowSlidingWindow %d should pass: %+v %v", i, dec, err)
		}
	}
	blockedSW, err := c.AllowSlidingWindow(ctx, "rl:sw:ip1", 3, time.Second)
	if err != nil || blockedSW.Allowed || blockedSW.RetryAfter <= 0 {
		t.Fatalf("AllowSlidingWindow 4th should block: %+v (%v)", blockedSW, err)
	}

	tb1, err := c.AllowTokenBucket(ctx, "rl:tb:api", 10, 2, 2)
	if err != nil || !tb1.Allowed {
		t.Fatalf("AllowTokenBucket burst=2 cost=2 should pass: %+v %v", tb1, err)
	}
	tb2, err := c.AllowTokenBucket(ctx, "rl:tb:api", 10, 2, 1)
	if err != nil || tb2.Allowed {
		t.Fatalf("AllowTokenBucket depleted should block: %+v %v", tb2, err)
	}

	// 3. Namespace isolation & ClearNamespace
	nsA := c.Namespace("tenant:alpha")
	nsB := c.Namespace("tenant:beta")
	_ = nsA.Set(ctx, "cfg", "A", 0)
	_ = nsB.Set(ctx, "cfg", "B", 0)
	deleted, err := nsA.ClearNamespace(ctx, 10)
	if err != nil || deleted != 1 {
		t.Fatalf("ClearNamespace got %d (%v)", deleted, err)
	}
	if _, err := nsA.Get(ctx, "cfg"); !IsNil(err) {
		t.Fatalf("expected nsA key deleted, got %v", err)
	}
	if v, err := nsB.Get(ctx, "cfg"); err != nil || v != "B" {
		t.Fatalf("nsB key must remain untouched, got %q (%v)", v, err)
	}
}

// ----------------------------------------------------------------------------
// 5. Sentinel Failover & Cluster (CRC16, MOVED, ASK, Cross-Slot, Pipeline)
// ----------------------------------------------------------------------------

func TestSentinelDiscoverySplitBrainProtectionAndFailover(t *testing.T) {
	nodeA, _ := NewMiniServer()
	defer nodeA.Close()
	nodeB, _ := NewMiniServer()
	defer nodeB.Close()
	sentinelSrv, _ := NewMiniServer()
	defer sentinelSrv.Close()

	// Initially nodeA is primary and nodeB is replica
	nodeA.SetRole("master", "", 0)
	nodeB.SetRole("slave", "127.0.0.1", 6379)
	sentinelSrv.ConfigureSentinel("mymaster", nodeA.Addr(), []string{nodeB.Addr()})

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	var failovers atomic.Int32
	sc := NewSentinelClient(SentinelOptions{
		MasterName:    "mymaster",
		SentinelAddrs: []string{sentinelSrv.Addr()},
		ReplicaReads:  true,
		OnFailover: func(_, _ string) {
			failovers.Add(1)
		},
	})
	defer sc.Close()

	if err := sc.Connect(ctx); err != nil {
		t.Fatalf("SentinelClient.Connect: %v", err)
	}
	if err := sc.Set(ctx, "ha:key", "before-failover", 0); err != nil {
		t.Fatalf("Sentinel Set on nodeA: %v", err)
	}

	// Simulate failover: demote nodeA -> slave (rejects writes with READONLY!), promote nodeB -> master, publish +switch-master
	nodeA.SetRole("slave", "127.0.0.1", 0)
	nodeB.SetRole("master", "", 0)
	sentinelSrv.SwitchSentinelMaster("mymaster", nodeB.Addr(), []string{nodeA.Addr()})

	if err := sc.Set(ctx, "ha:key", "after-failover", 0); err != nil {
		t.Fatalf("Sentinel Set after failover to nodeB: %v", err)
	}
	got, err := sc.PrimaryClient(ctx)
	if err != nil || got.Addr() != nodeB.Addr() {
		t.Fatalf("expected PrimaryClient=%s, got %v (%v)", nodeB.Addr(), got, err)
	}
	if failovers.Load() == 0 {
		t.Fatalf("expected OnFailover callback to fire")
	}
}

func TestClusterCRC16MovedAskCrossSlotAndClusterPipeline(t *testing.T) {
	// Official Redis Cluster specification CRC16 vector: "123456789" -> 0x31C3 (12739)
	if got := crc16String("123456789"); got != 0x31C3 {
		t.Fatalf("CRC16('123456789') = 0x%04x, want 0x31C3", got)
	}
	if ClusterSlot("{acct:99}:profile") != ClusterSlot("{acct:99}:ledger") {
		t.Fatalf("expected matching {hashtag} slots")
	}
	if ClusterSlot("empty{}a") == ClusterSlot("empty{}b") {
		t.Fatalf("empty {} must hash full key per Redis Cluster spec")
	}

	n1, _ := NewMiniServer()
	defer n1.Close()
	n2, _ := NewMiniServer()
	defer n2.Close()
	n3, _ := NewMiniServer()
	defer n3.Close()

	ranges := []ClusterSlotRange{
		{StartSlot: 0, EndSlot: 5460, PrimaryAddr: n1.Addr()},
		{StartSlot: 5461, EndSlot: 10922, PrimaryAddr: n2.Addr()},
		{StartSlot: 10923, EndSlot: 16383, PrimaryAddr: n3.Addr()},
	}
	for _, n := range []*MiniServer{n1, n2, n3} {
		n.ConfigureCluster(ranges, nil, nil)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	cc := NewClusterClient(ClusterOptions{
		SeedAddrs: []string{n1.Addr()},
	})
	defer cc.Close()

	if err := cc.Connect(ctx); err != nil {
		t.Fatalf("ClusterClient.Connect: %v", err)
	}

	// 1. Multi-slot routing across all 3 shards + ClusterPipeline
	cp := cc.Pipeline()
	for i := 0; i < 60; i++ {
		cp.Set(fmt.Sprintf("item:%d", i), fmt.Sprintf("val:%d", i), 0)
	}
	if _, err := cp.Exec(ctx); err != nil {
		t.Fatalf("ClusterPipeline Set: %v", err)
	}
	shardedVals, err := cc.MGetSharded(ctx, "item:0", "item:1", "item:2", "item:3")
	if err != nil || len(shardedVals) != 4 || shardedVals[2].String() != "val:2" {
		t.Fatalf("MGetSharded: %+v (%v)", shardedVals, err)
	}

	// 2. Cross-slot atomic MGET must fail with ErrCrossSlot, while {hashtag} MGET & Tx succeed!
	if _, err := cc.MGet(ctx, "alpha", "beta-different-slot"); !errors.Is(err, ErrCrossSlot) {
		t.Fatalf("expected ErrCrossSlot on mixed-slot MGet, got %v", err)
	}
	_, err = cc.Tx(ctx, []string{"{order:7}:hdr", "{order:7}:items"}, func(_ *PinnedConn, p *Pipeline) error {
		p.Set("{order:7}:hdr", "paid", 0)
		p.Set("{order:7}:items", "3", 0)
		return nil
	})
	if err != nil {
		t.Fatalf("same-slot {hashtag} ClusterClient.Tx failed: %v", err)
	}

	// 3. Simulate live ASK slot migration followed by permanent MOVED ownership transfer!
	migKey := "migrating:key:999"
	migSlot := int(ClusterSlot(migKey))
	// Find which node currently owns migSlot and pick a different target node
	var srcSrv, dstSrv *MiniServer
	switch {
	case migSlot <= 5460:
		srcSrv, dstSrv = n1, n2
	case migSlot <= 10922:
		srcSrv, dstSrv = n2, n3
	default:
		srcSrv, dstSrv = n3, n1
	}

	srcSrv.ConfigureCluster(ranges, map[int]string{migSlot: dstSrv.Addr()}, nil)
	dstSrv.ConfigureCluster(ranges, nil, map[int]bool{migSlot: true})

	// Writing migKey hits srcSrv -> missing locally -> returns -ASK -> ClusterClient sends ASKING + SET to dstSrv!
	if err := cc.Set(ctx, migKey, "migrated-via-ask", 0); err != nil {
		t.Fatalf("Cluster Set during ASK migration: %v", err)
	}
	diag := cc.Diagnostics()
	if diag.RedirectsAsk == 0 {
		t.Fatalf("expected RedirectsAsk > 0, got %+v", diag)
	}

	// Finalize slot ownership on dstSrv so srcSrv returns -MOVED
	updatedRanges := append([]ClusterSlotRange(nil), ranges...)
	updatedRanges = append(updatedRanges, ClusterSlotRange{StartSlot: migSlot, EndSlot: migSlot, PrimaryAddr: dstSrv.Addr()})
	for _, n := range []*MiniServer{n1, n2, n3} {
		n.ConfigureCluster(updatedRanges, nil, nil)
	}
	gotMig, err := cc.Get(ctx, migKey)
	if err != nil || gotMig != "migrated-via-ask" {
		t.Fatalf("Cluster Get after MOVED: %q (%v)", gotMig, err)
	}
	if cc.Diagnostics().RedirectsMoved == 0 {
		t.Fatalf("expected RedirectsMoved > 0")
	}
}

func TestNoGoroutineLeakAfterFullLifecycle(t *testing.T) {
	runtime.GC()
	time.Sleep(30 * time.Millisecond)
	before := runtime.NumGoroutine()

	srv, err := NewMiniServer()
	if err != nil {
		t.Fatalf("NewMiniServer: %v", err)
	}
	ctx := context.Background()
	c := NewClient(Options{
		Addr:            srv.Addr(),
		MinIdleConns:    4,
		MaxConns:        8,
		MaxConnIdleTime: 100 * time.Millisecond,
	})
	_ = c.Connect(ctx)
	ps, _ := c.Subscribe(ctx, "leak:check")
	_, _ = c.Publish(ctx, "leak:check", "hi")
	_ = ps.Close()
	_ = c.Close()
	_ = srv.Close()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		if runtime.NumGoroutine() <= before+2 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("goroutine leak detected: before=%d after=%d", before, runtime.NumGoroutine())
}

func TestReaderReadCommandPreservesExactWireCase(t *testing.T) {
	raw := "" +
		"*2\r\n$3\r\nget\r\n$5\r\nmykey\r\n" +
		"*2\r\n$3\r\nGET\r\n$5\r\nmykey\r\n" +
		"*3\r\n$5\r\nlpush\r\n$4\r\nlist\r\n$1\r\na\r\n" +
		"*2\r\n$3\r\nGeT\r\n$1\r\nx\r\n"
	rd := NewReader(strings.NewReader(raw))

	c1, err := rd.ReadCommand()
	if err != nil || len(c1) != 2 || c1[0] != "get" || c1[1] != "mykey" {
		t.Fatalf("ReadCommand 1 got %v (%v), want [get mykey]", c1, err)
	}
	c2, err := rd.ReadCommand()
	if err != nil || len(c2) != 2 || c2[0] != "GET" || c2[1] != "mykey" {
		t.Fatalf("ReadCommand 2 got %v (%v), want [GET mykey]", c2, err)
	}
	c3, err := rd.ReadCommand()
	if err != nil || len(c3) != 3 || c3[0] != "lpush" || c3[1] != "list" || c3[2] != "a" {
		t.Fatalf("ReadCommand 3 got %v (%v), want [lpush list a]", c3, err)
	}
	c4, err := rd.ReadCommand()
	if err != nil || len(c4) != 2 || c4[0] != "GeT" || c4[1] != "x" {
		t.Fatalf("ReadCommand 4 got %v (%v), want [GeT x]", c4, err)
	}
}
