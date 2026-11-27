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
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type redisBinaryInfo struct {
	path    string
	version string
	major   int
}

func discoverRedisBinaries(t *testing.T) []redisBinaryInfo {
	t.Helper()
	var candidates []string
	if p, err := exec.LookPath("redis-server"); err == nil && p != "" {
		candidates = append(candidates, p)
	}
	candidates = append(candidates,
		"/usr/local/bin/redis-server",
		"/opt/homebrew/bin/redis-server",
		"/usr/local/opt/redis@6.2/bin/redis-server",
	)

	seenVer := make(map[string]bool)
	var out []redisBinaryInfo
	for _, c := range candidates {
		st, err := os.Stat(c)
		if err != nil || st.IsDir() {
			continue
		}
		realPath := c
		if resolved, err := filepath.EvalSymlinks(c); err == nil {
			realPath = resolved
		}
		verOut, err := exec.Command(realPath, "--version").CombinedOutput()
		if err != nil {
			continue
		}
		ver := "unknown"
		major := 6
		for _, field := range strings.Fields(string(verOut)) {
			if strings.HasPrefix(field, "v=") {
				ver = strings.TrimPrefix(field, "v=")
				parts := strings.Split(ver, ".")
				if len(parts) > 0 {
					if m, err := strconv.Atoi(parts[0]); err == nil {
						major = m
					}
				}
				break
			}
		}
		if seenVer[ver] {
			continue
		}
		seenVer[ver] = true
		out = append(out, redisBinaryInfo{path: realPath, version: ver, major: major})
	}
	if len(out) == 0 {
		t.Skip("redis-server binary not installed; skipping live operational Redis integration test")
	}
	// Sort highest major version first (e.g. 8.10.2, then 6.2.18)
	slices.SortFunc(out, func(a, b redisBinaryInfo) int {
		if a.major != b.major {
			return b.major - a.major
		}
		return strings.Compare(b.version, a.version)
	})
	return out
}

func reserveEphemeralPort(t *testing.T) int {
	t.Helper()
	for attempt := 0; attempt < 30; attempt++ {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("reserveEphemeralPort: %v", err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		// Never collide with default host ports 6379 or 16429
		if port != 6379 && port != 16429 && port != 16379 {
			return port
		}
	}
	t.Fatalf("unable to reserve safe ephemeral loopback port")
	return 0
}

// reserveClusterDataPort finds a loopback port in 20000..45000 where BOTH port AND port+10000
// (the standard Redis Cluster bus port across Redis 6.x, 7.x, and 8.x) are free.
func reserveClusterDataPort(t *testing.T, used map[int]bool) int {
	t.Helper()
	for port := 24100; port < 44000; port += 17 {
		if used[port] || used[port+10000] || port == 6379 || port == 16429 {
			continue
		}
		ln1, err1 := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err1 != nil {
			continue
		}
		ln2, err2 := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port+10000))
		if err2 != nil {
			_ = ln1.Close()
			continue
		}
		_ = ln2.Close()
		_ = ln1.Close()
		used[port] = true
		used[port+10000] = true
		return port
	}
	t.Fatalf("unable to reserve free Redis Cluster data+bus port pair")
	return 0
}

type liveRedisProc struct {
	addr   string
	port   int
	cmd    *exec.Cmd
	output *syncBuffer
}

func startLiveRedisServerWithPort(t *testing.T, bin string, port int, extraArgs ...string) *liveRedisProc {
	t.Helper()
	dir := t.TempDir()
	addr := fmt.Sprintf("127.0.0.1:%d", port)

	baseArgs := []string{
		"--bind", "127.0.0.1",
		"--protected-mode", "yes",
		"--port", strconv.Itoa(port),
		"--dir", dir,
		"--save", "",
		"--appendonly", "no",
		"--loglevel", "warning",
	}
	baseArgs = append(baseArgs, extraArgs...)

	out := &syncBuffer{}
	cmd := exec.Command(bin, baseArgs...)
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start redis-server (%v): %v", baseArgs, err)
	}

	proc := &liveRedisProc{addr: addr, port: port, cmd: cmd, output: out}
	t.Cleanup(func() {
		if proc.cmd.Process != nil {
			_ = proc.cmd.Process.Kill()
			_, _ = proc.cmd.Process.Wait()
		}
	})

	deadline := time.Now().Add(5 * time.Second)
	probe := NewClient(Options{Addr: addr, Protocol: 2, DialTimeout: 250 * time.Millisecond, MaxRetries: -1})
	defer probe.Close()
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		err := probe.Ping(ctx)
		cancel()
		if err == nil {
			return proc
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("redis-server on %s did not become ready within 5s; logs:\n%s", addr, out.String())
	return nil
}

func startLiveRedisServer(t *testing.T, bin string, extraArgs ...string) *liveRedisProc {
	return startLiveRedisServerWithPort(t, bin, reserveEphemeralPort(t), extraArgs...)
}

func TestRealRedisStandaloneRESP3ACLFunctionsStreamsAndCoordination(t *testing.T) {
	binaries := discoverRedisBinaries(t)

	for _, binfo := range binaries {
		binfo := binfo
		t.Run("redis-"+binfo.version, func(t *testing.T) {
			proc := startLiveRedisServer(t, binfo.path)

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			admin := NewClient(Options{Addr: proc.addr, Protocol: 3})
			defer admin.Close()

			info, err := admin.Info(ctx, "server")
			if err != nil {
				t.Fatalf("INFO server: %v", err)
			}
			var serverVer string
			for _, line := range strings.Split(info, "\n") {
				if strings.HasPrefix(line, "redis_version:") {
					serverVer = strings.TrimSpace(strings.TrimPrefix(line, "redis_version:"))
				}
			}
			t.Logf("Connected to live operational Redis server version %s (%s) on %s", serverVer, binfo.path, proc.addr)

			// 1. Configure real Redis 6+ ACL user (compatible across Redis 6.x, 7.x, and 8.x)
			aclArgs := []any{"ACL", "SETUSER", "rawgo_svc", "on", ">s3cr3t-acl-99", "~*", "+@all"}
			if binfo.major >= 7 {
				aclArgs = []any{"ACL", "SETUSER", "rawgo_svc", "on", ">s3cr3t-acl-99", "~*", "&*", "+@all"}
			}
			if _, err := admin.Do(ctx, aclArgs...); err != nil {
				t.Fatalf("ACL SETUSER: %v", err)
			}

			badClient := NewClient(Options{
				Addr:       proc.addr,
				Username:   "rawgo_svc",
				Password:   "wrong-password",
				Protocol:   3,
				MaxRetries: -1,
			})
			defer badClient.Close()
			if err := badClient.Ping(ctx); !IsAuthError(err) {
				t.Fatalf("expected IsAuthError for bad ACL password on real Redis, got %v", err)
			}

			c := NewClient(Options{
				Addr:         proc.addr,
				Username:     "rawgo_svc",
				Password:     "s3cr3t-acl-99",
				Protocol:     3,
				ClientName:   "rawgo-integration",
				MaxConns:     16,
				MinIdleConns: 4,
			})
			defer c.Close()

			if err := c.Connect(ctx); err != nil {
				t.Fatalf("ACL RESP3 Connect: %v", err)
			}

			// 2. Binary values, io.Reader/io.Writer streaming, hashes, lists/BLPOP cancellation, sets, ZSets, Geo, Bitmaps, HLL
			binBlob := []byte{0x00, 0x01, 0xff, '\r', '\n', 'R', 'a', 'w', 'G', 'o'}
			if err := c.SetBytes(ctx, "bin:key:🚀", binBlob, 10*time.Second); err != nil {
				t.Fatalf("SetBytes: %v", err)
			}
			gotBlob, err := c.GetBytes(ctx, "bin:key:🚀")
			if err != nil || !bytes.Equal(gotBlob, binBlob) {
				t.Fatalf("GetBytes mismatch: %v", err)
			}

			largeStream := bytes.Repeat([]byte("real-redis-stream-chunk-\x00\xfe\r\n"), 2048)
			if err := c.SetReader(ctx, "stream:large", bytes.NewReader(largeStream), int64(len(largeStream)), 10*time.Second); err != nil {
				t.Fatalf("SetReader: %v", err)
			}
			var recvBuf bytes.Buffer
			if n, err := c.GetWriter(ctx, "stream:large", &recvBuf); err != nil || n != int64(len(largeStream)) || !bytes.Equal(recvBuf.Bytes(), largeStream) {
				t.Fatalf("GetWriter mismatch: n=%d err=%v", n, err)
			}

			if _, err := c.HSet(ctx, "user:100", "name", "Ada", "role", "architect"); err != nil {
				t.Fatalf("HSet: %v", err)
			}
			hm, err := c.HGetAll(ctx, "user:100")
			if err != nil || hm["name"] != "Ada" || hm["role"] != "architect" {
				t.Fatalf("HGetAll over RESP3 Map failed: %v (%v)", hm, err)
			}

			// Blocking BLPOP cancellation must abort socket cleanly and leave pool healthy
			cancelCtx, cancelBL := context.WithTimeout(ctx, 60*time.Millisecond)
			_, _, blErr := c.BLPop(cancelCtx, 5*time.Second, "empty:blocking:list")
			cancelBL()
			if !errors.Is(blErr, context.DeadlineExceeded) {
				t.Fatalf("expected DeadlineExceeded on cancelled BLPOP, got %v", blErr)
			}
			if err := c.Ping(ctx); err != nil {
				t.Fatalf("pool unhealthy after cancelled BLPOP: %v", err)
			}

			// Sorted Set WITHSCORES over RESP3 nested [[member, double], ...]
			if _, err := c.ZAdd(ctx, "z:scores", ZMember{Member: "go", Score: 99.5}, ZMember{Member: "rust", Score: 95.25}); err != nil {
				t.Fatalf("ZAdd: %v", err)
			}
			zm, err := c.ZRangeWithScores(ctx, "z:scores", 0, -1)
			if err != nil || len(zm) != 2 || zm[1].Member != "go" || zm[1].Score != 99.5 {
				t.Fatalf("ZRangeWithScores over real Redis RESP3 got %+v (%v)", zm, err)
			}

			// Geospatial GEOADD + GEOSEARCH (Redis 6.2+)
			_, err = c.GeoAdd(ctx, "geo:cities",
				GeoLocation{Name: "sf", Longitude: -122.4194, Latitude: 37.7749},
				GeoLocation{Name: "oakland", Longitude: -122.2712, Latitude: 37.8044},
				GeoLocation{Name: "nyc", Longitude: -74.0060, Latitude: 40.7128},
			)
			if err != nil {
				t.Fatalf("GeoAdd: %v", err)
			}
			near, err := c.GeoSearch(ctx, "geo:cities", GeoSearchQuery{
				Longitude: -122.40,
				Latitude:  37.78,
				Radius:    30,
				Unit:      "km",
				Sort:      "ASC",
				WithDist:  true,
				WithCoord: true,
			})
			if err != nil || len(near) != 2 || near[0].Name != "sf" {
				t.Fatalf("GeoSearch got %+v (%v)", near, err)
			}

			// Bitmap & HyperLogLog
			_, _ = c.SetBit(ctx, "bits:real", 7, 1)
			_, _ = c.SetBit(ctx, "bits:real", 42, 1)
			if bc, err := c.BitCount(ctx, "bits:real"); err != nil || bc != 2 {
				t.Fatalf("BitCount got %d (%v)", bc, err)
			}
			_, _ = c.PFAdd(ctx, "hll:real", "u1", "u2", "u3", "u2")
			if hll, err := c.PFCount(ctx, "hll:real"); err != nil || hll != 3 {
				t.Fatalf("PFCount got %d (%v)", hll, err)
			}

			// 3. Optimistic WATCH/MULTI/EXEC transaction with real conflict retry
			_ = c.Set(ctx, "acct:real", 100, 0)
			injectedConflict := false
			_, err = c.RunTxWithRetry(ctx, 5, []string{"acct:real"}, func(conn *PinnedConn, pipe *Pipeline) error {
				cur, gErr := conn.GetInt64(ctx, "acct:real")
				if gErr != nil {
					return gErr
				}
				if !injectedConflict {
					injectedConflict = true
					_ = admin.Set(ctx, "acct:real", 250, 0)
				}
				pipe.Set("acct:real", cur+50, 0)
				return nil
			})
			if err != nil {
				t.Fatalf("RunTxWithRetry: %v", err)
			}
			if finalBal, _ := c.GetInt64(ctx, "acct:real"); finalBal != 300 {
				t.Fatalf("expected final balance 300 after WATCH retry, got %d", finalBal)
			}

			// 4. SHA-1 Lua Script + SCRIPT FLUSH -> NOSCRIPT automatic fallback
			multScript := NewScript("return tonumber(redis.call('GET', KEYS[1])) * tonumber(ARGV[1])")
			vScript, err := multScript.Run(ctx, c, []string{"acct:real"}, 2)
			if err != nil {
				t.Fatalf("Script.Run initial: %v", err)
			}
			if n, _ := vScript.AsInt64(); n != 600 {
				t.Fatalf("Script.Run got %d", n)
			}
			_, _ = c.Do(ctx, "SCRIPT", "FLUSH")
			vScript2, err := multScript.Run(ctx, c, []string{"acct:real"}, 3)
			if err != nil {
				t.Fatalf("Script.Run after SCRIPT FLUSH: %v", err)
			}
			if n, _ := vScript2.AsInt64(); n != 900 {
				t.Fatalf("Script.Run after NOSCRIPT fallback got %d", n)
			}

			// Redis 7.0+ Functions (FUNCTION LOAD + FCALL)
			if binfo.major >= 7 {
				libCode := "#!lua name=rawgolib\nredis.register_function('add_pair', function(keys, args) return tonumber(args[1]) + tonumber(args[2]) end)"
				if _, err := c.FunctionLoad(ctx, libCode, true); err != nil {
					t.Fatalf("FunctionLoad: %v", err)
				}
				fnVal, err := c.FCall(ctx, "add_pair", nil, 19, 23)
				if err != nil {
					t.Fatalf("FCall: %v", err)
				}
				if n, _ := fnVal.AsInt64(); n != 42 {
					t.Fatalf("FCall expected 42, got %d", n)
				}
			}

			// 5. Real Wire Pub/Sub (Standard, Pattern, and Redis 7+ Sharded Pub/Sub)
			ps, err := c.NewPubSub(ctx, PubSubOptions{})
			if err != nil {
				t.Fatalf("NewPubSub: %v", err)
			}
			defer ps.Close()
			if err := ps.Subscribe(ctx, "real:ch"); err != nil {
				t.Fatalf("Subscribe: %v", err)
			}
			if err := ps.PSubscribe(ctx, "real:pat:*"); err != nil {
				t.Fatalf("PSubscribe: %v", err)
			}
			expectedMsgs := 2
			if binfo.major >= 7 {
				if err := ps.SSubscribe(ctx, "real:shard:{7}"); err != nil {
					t.Fatalf("SSubscribe: %v", err)
				}
				expectedMsgs = 3
			}
			_, _ = c.Publish(ctx, "real:ch", "m1")
			_, _ = c.Publish(ctx, "real:pat:news", "m2")
			if binfo.major >= 7 {
				_, _ = c.SPublish(ctx, "real:shard:{7}", "m3")
			}
			for i := 0; i < expectedMsgs; i++ {
				select {
				case msg := <-ps.Channel():
					if msg.Payload == "" {
						t.Fatalf("empty pubsub message on real Redis")
					}
				case <-ctx.Done():
					t.Fatalf("timed out waiting for real Redis pubsub message %d", i)
				}
			}

			// 6. Real Redis Streams, Consumer Groups, PEL XAUTOCLAIM, and StreamWorker
			if err := c.XGroupCreateMkStream(ctx, "real:orders", "cg1", "0"); err != nil {
				t.Fatalf("XGroupCreateMkStream: %v", err)
			}
			id1, err := c.XAdd(ctx, XAddArgs{Stream: "real:orders", Values: []any{"sku", "kb-1", "qty", 2}})
			if err != nil {
				t.Fatalf("XAdd 1: %v", err)
			}
			_, _ = c.XAdd(ctx, XAddArgs{Stream: "real:orders", Values: []any{"sku", "kb-2", "qty", 1}})

			batches, err := c.XReadGroup(ctx, XReadGroupArgs{
				Group:    "cg1",
				Consumer: "dead_worker",
				Streams:  []string{"real:orders", ">"},
				Count:    1,
			})
			if err != nil || len(batches) != 1 || len(batches[0].Messages) != 1 || batches[0].Messages[0].ID != id1 {
				t.Fatalf("XReadGroup dead_worker got %+v (%v)", batches, err)
			}
			time.Sleep(40 * time.Millisecond)

			var processed sync.Map
			worker := NewStreamWorker(c, StreamWorkerOptions{
				Stream:        "real:orders",
				Group:         "cg1",
				Consumer:      "live_worker",
				BatchSize:     10,
				BlockDuration: 50 * time.Millisecond,
				ClaimMinIdle:  20 * time.Millisecond,
				ClaimInterval: 25 * time.Millisecond,
			}, func(_ context.Context, entry StreamMessage) error {
				processed.Store(entry.Values["sku"], true)
				return nil
			})
			wCtx, wCancel := context.WithCancel(ctx)
			wDone := make(chan error, 1)
			go func() { wDone <- worker.Run(wCtx) }()

			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				_, ok1 := processed.Load("kb-1")
				_, ok2 := processed.Load("kb-2")
				if ok1 && ok2 {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			wCancel()
			<-wDone

			if _, ok := processed.Load("kb-1"); !ok {
				t.Fatalf("StreamWorker did not reclaim PEL message kb-1 on real Redis")
			}
			if _, ok := processed.Load("kb-2"); !ok {
				t.Fatalf("StreamWorker did not process new message kb-2 on real Redis")
			}

			// 7. Distributed Locks & Server-TIME Lua Rate Limiters on real Redis VM
			lock, ok, err := c.TryLock(ctx, "real:lock:job", 5*time.Second)
			if err != nil || !ok {
				t.Fatalf("TryLock failed: %v %v", ok, err)
			}
			if _, ok2, _ := c.TryLock(ctx, "real:lock:job", 5*time.Second); ok2 {
				t.Fatalf("second TryLock should fail while lock held")
			}
			if err := lock.Extend(ctx, 5*time.Second); err != nil {
				t.Fatalf("lock.Extend: %v", err)
			}
			if err := lock.Unlock(ctx); err != nil {
				t.Fatalf("lock.Unlock: %v", err)
			}

			sw1, err := c.AllowSlidingWindow(ctx, "real:rl:sw", 2, time.Second)
			if err != nil || !sw1.Allowed {
				t.Fatalf("AllowSlidingWindow 1: %+v (%v)", sw1, err)
			}
			_, _ = c.AllowSlidingWindow(ctx, "real:rl:sw", 2, time.Second)
			sw3, err := c.AllowSlidingWindow(ctx, "real:rl:sw", 2, time.Second)
			if err != nil || sw3.Allowed {
				t.Fatalf("AllowSlidingWindow 3 expected denied: %+v (%v)", sw3, err)
			}

			tb1, err := c.AllowTokenBucket(ctx, "real:rl:tb", 1.0, 2, 2)
			if err != nil || !tb1.Allowed {
				t.Fatalf("AllowTokenBucket 1: %+v (%v)", tb1, err)
			}
			tb2, err := c.AllowTokenBucket(ctx, "real:rl:tb", 1.0, 2, 1)
			if err != nil || tb2.Allowed {
				t.Fatalf("AllowTokenBucket 2 expected empty bucket denial: %+v (%v)", tb2, err)
			}

			// 8. Measure live Redis p50/p95/p99 latency over 1,000 concurrent operations
			const liveOps = 1000
			latencies := make([]time.Duration, liveOps)
			var opIdx atomic.Int64
			var wg sync.WaitGroup
			for w := 0; w < 16; w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for {
						i := int(opIdx.Add(1) - 1)
						if i >= liveOps {
							return
						}
						t0 := time.Now()
						_, _ = c.Get(ctx, "acct:real")
						latencies[i] = time.Since(t0)
					}
				}()
			}
			wg.Wait()
			slices.Sort(latencies)
			t.Logf("Live Redis %s 16-goroutine GET (%d ops): p50=%v p95=%v p99=%v",
				serverVer, liveOps,
				latencies[liveOps*50/100],
				latencies[liveOps*95/100],
				latencies[liveOps*99/100],
			)
		})
	}
}

func TestRealRedisTLSConnection(t *testing.T) {
	binfo := discoverRedisBinaries(t)[0]
	dir := t.TempDir()
	tlsPort := reserveEphemeralPort(t)

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey CA: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "RawGo Redis Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("CreateCertificate CA: %v", err)
	}
	caCert, _ := x509.ParseCertificate(caDER)

	srvKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey srv: %v", err)
	}
	srvTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("CreateCertificate srv: %v", err)
	}

	caPath := filepath.Join(dir, "ca.crt")
	certPath := filepath.Join(dir, "redis.crt")
	keyPath := filepath.Join(dir, "redis.key")
	_ = os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600)
	_ = os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srvDER}), 0o600)
	keyBytes, _ := x509.MarshalECPrivateKey(srvKey)
	_ = os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyBytes}), 0o600)

	out := &syncBuffer{}
	cmd := exec.Command(binfo.path,
		"--bind", "127.0.0.1",
		"--port", "0",
		"--tls-port", strconv.Itoa(tlsPort),
		"--tls-cert-file", certPath,
		"--tls-key-file", keyPath,
		"--tls-ca-cert-file", caPath,
		"--tls-auth-clients", "no",
		"--dir", dir,
		"--save", "",
		"--appendonly", "no",
	)
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		t.Fatalf("start redis-server TLS: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	})

	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	tlsCfg := &tls.Config{RootCAs: pool, ServerName: "127.0.0.1"}
	addr := fmt.Sprintf("127.0.0.1:%d", tlsPort)

	client := NewClient(Options{
		Addr:        addr,
		TLSConfig:   tlsCfg,
		Protocol:    3,
		DialTimeout: 500 * time.Millisecond,
	})
	defer client.Close()

	ready := false
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		err := client.Ping(ctx)
		cancel()
		if err == nil {
			ready = true
			break
		}
		if strings.Contains(out.String(), "TLS") && strings.Contains(out.String(), "not supported") {
			t.Skipf("installed redis-server binary compiled without OpenSSL TLS support: %s", out.String())
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !ready {
		if strings.Contains(strings.ToLower(out.String()), "tls") {
			t.Skipf("redis-server TLS listener unavailable (%s)", strings.TrimSpace(out.String()))
		}
		t.Fatalf("redis-server TLS failed to start on %s: %s", addr, out.String())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.Set(ctx, "real:tls:key", "verified-tls13", 10*time.Second); err != nil {
		t.Fatalf("TLS Set: %v", err)
	}
	got, err := client.Get(ctx, "real:tls:key")
	if err != nil || got != "verified-tls13" {
		t.Fatalf("TLS Get got %q (%v)", got, err)
	}

	untrusted := NewClient(Options{
		Addr:       addr,
		TLSConfig:  &tls.Config{ServerName: "127.0.0.1"},
		MaxRetries: -1,
	})
	defer untrusted.Close()
	if err := untrusted.Ping(ctx); err == nil {
		t.Fatalf("expected untrusted certificate rejection against real Redis TLS")
	}
	t.Logf("Verified rediss:// TLS 1.3 + untrusted-CA rejection against live Redis %s", binfo.version)
}

func TestRealRedisSentinelDiscoveryAndLiveFailover(t *testing.T) {
	binfo := discoverRedisBinaries(t)[0]

	primary := startLiveRedisServer(t, binfo.path)
	replica := startLiveRedisServer(t, binfo.path, "--replicaof", "127.0.0.1", strconv.Itoa(primary.port))

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	repAdmin := NewClient(Options{Addr: replica.addr})
	defer repAdmin.Close()
	syncDeadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(syncDeadline) {
		info, _ := repAdmin.Info(ctx, "replication")
		if strings.Contains(info, "master_link_status:up") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	sentDir := t.TempDir()
	sentPort := reserveEphemeralPort(t)
	sentAddr := fmt.Sprintf("127.0.0.1:%d", sentPort)
	sentConfPath := filepath.Join(sentDir, "sentinel.conf")
	sentConf := fmt.Sprintf(strings.Join([]string{
		"bind 127.0.0.1",
		"port %d",
		"dir %s",
		"sentinel monitor mymaster 127.0.0.1 %d 1",
		"sentinel down-after-milliseconds mymaster 2000",
		"sentinel failover-timeout mymaster 5000",
		"sentinel parallel-syncs mymaster 1",
		"",
	}, "\n"), sentPort, sentDir, primary.port)
	if err := os.WriteFile(sentConfPath, []byte(sentConf), 0o600); err != nil {
		t.Fatalf("write sentinel.conf: %v", err)
	}

	sentOut := &syncBuffer{}
	sentCmd := exec.Command(binfo.path, sentConfPath, "--sentinel")
	sentCmd.Stdout = sentOut
	sentCmd.Stderr = sentOut
	if err := sentCmd.Start(); err != nil {
		t.Fatalf("start sentinel: %v", err)
	}
	t.Cleanup(func() {
		if sentCmd.Process != nil {
			_ = sentCmd.Process.Kill()
			_, _ = sentCmd.Process.Wait()
		}
	})

	sentAdmin := NewClient(Options{Addr: sentAddr, Protocol: 2})
	defer sentAdmin.Close()

	// Wait for Sentinel TCP readiness
	sentReadyDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(sentReadyDeadline) {
		if sentAdmin.Ping(ctx) == nil {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	sc := NewSentinelClient(SentinelOptions{
		MasterName:    "mymaster",
		SentinelAddrs: []string{sentAddr},
		ReplicaReads:  true,
		NodeOptions:   Options{Protocol: 3, MaxConns: 8},
	})
	defer sc.Close()

	if err := sc.Connect(ctx); err != nil {
		t.Fatalf("SentinelClient.Connect: %v", err)
	}
	if sc.Topology().PrimaryAddr != primary.addr {
		t.Fatalf("expected initial primary %s, got %s", primary.addr, sc.Topology().PrimaryAddr)
	}
	if err := sc.Set(ctx, "sent:live:key", "before-failover", 0); err != nil {
		t.Fatalf("Sentinel Set before failover: %v", err)
	}

	// Sentinel needs ~1s INFO heartbeat to confirm replica's role:slave & master_link_status:up
	// before allowing SENTINEL FAILOVER (otherwise returning NOGOODSLAVE).
	var failoverErr error
	failoverReqDeadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(failoverReqDeadline) {
		_, failoverErr = sentAdmin.Do(ctx, "SENTINEL", "FAILOVER", "mymaster")
		if failoverErr == nil {
			break
		}
		if strings.Contains(failoverErr.Error(), "INPROG") {
			failoverErr = nil
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if failoverErr != nil {
		t.Fatalf("SENTINEL FAILOVER failed: %v (logs:\n%s)", failoverErr, sentOut.String())
	}

	promoted := false
	failDeadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(failDeadline) {
		_ = sc.RefreshTopology(ctx)
		if sc.Topology().PrimaryAddr == replica.addr {
			if err := sc.Set(ctx, "sent:live:key", "after-real-failover", 0); err == nil {
				promoted = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !promoted {
		t.Fatalf("SentinelClient did not promote replica %s (current=%s); sentinel logs:\n%s",
			replica.addr, sc.Topology().PrimaryAddr, sentOut.String())
	}

	primClient, err := sc.PrimaryClient(ctx)
	if err != nil {
		t.Fatalf("SentinelClient.PrimaryClient after failover: %v", err)
	}
	gotPrim, err := primClient.Get(ctx, "sent:live:key")
	if err != nil || gotPrim != "after-real-failover" {
		t.Fatalf("PrimaryClient Get after failover got %q (%v)", gotPrim, err)
	}

	// Verify SentinelClient.Get (with ReplicaReads=true) also returns the post-failover value:
	// while the demoted old primary's master-link-status != "ok", SentinelClient falls back to primary;
	// once replication establishes, the replica asynchronously syncs the new primary's dataset.
	var got string
	readSyncDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(readSyncDeadline) {
		_ = sc.RefreshTopology(ctx)
		got, err = sc.Get(ctx, "sent:live:key")
		if err == nil && got == "after-real-failover" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil || got != "after-real-failover" {
		t.Fatalf("Sentinel Get after failover got %q (%v)", got, err)
	}
	t.Logf("Verified live Redis %s Sentinel failover (%s -> %s)", binfo.version, primary.addr, replica.addr)
}

func TestRealRedisCluster3ShardsMovedAskAndPipeline(t *testing.T) {
	binfo := discoverRedisBinaries(t)[0]

	var nodes [3]*liveRedisProc
	var nodeClients [3]*Client
	var nodeIDs [3]string

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	usedPorts := make(map[int]bool)
	for i := 0; i < 3; i++ {
		dataPort := reserveClusterDataPort(t, usedPorts)
		nodes[i] = startLiveRedisServerWithPort(t, binfo.path, dataPort,
			"--cluster-enabled", "yes",
			"--cluster-config-file", "nodes.conf",
			"--cluster-node-timeout", "3000",
		)
		nodeClients[i] = NewClient(Options{Addr: nodes[i].addr, Protocol: 3})
		defer nodeClients[i].Close()

		idVal, err := nodeClients[i].Do(ctx, "CLUSTER", "MYID")
		if err != nil {
			t.Fatalf("CLUSTER MYID node %d: %v", i, err)
		}
		nodeIDs[i] = strings.TrimSpace(idVal.String())
	}

	// Assign 16384 slots across the 3 primaries using CLUSTER ADDSLOTS batches (compatible with Redis 6.2, 7.x, and 8.x)
	slotRanges := [3][2]int{{0, 5460}, {5461, 10922}, {10923, 16383}}
	for i, r := range slotRanges {
		for s := r[0]; s <= r[1]; s += 1024 {
			end := s + 1023
			if end > r[1] {
				end = r[1]
			}
			args := make([]any, 0, 2+(end-s+1))
			args = append(args, "CLUSTER", "ADDSLOTS")
			for slot := s; slot <= end; slot++ {
				args = append(args, slot)
			}
			if _, err := nodeClients[i].Do(ctx, args...); err != nil {
				t.Fatalf("CLUSTER ADDSLOTS node %d: %v", i, err)
			}
		}
	}

	for i := 1; i < 3; i++ {
		if _, err := nodeClients[0].Do(ctx, "CLUSTER", "MEET", "127.0.0.1", nodes[i].port); err != nil {
			t.Fatalf("CLUSTER MEET node %d: %v", i, err)
		}
	}

	clusterReady := false
	readyDeadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(readyDeadline) {
		allOK := true
		for i := 0; i < 3; i++ {
			cInfo, err := nodeClients[i].Do(ctx, "CLUSTER", "INFO")
			if err != nil || !strings.Contains(cInfo.String(), "cluster_state:ok") {
				allOK = false
				break
			}
		}
		if allOK {
			clusterReady = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !clusterReady {
		t.Fatalf("3-node Redis Cluster did not reach cluster_state:ok within 12s")
	}

	// Seed ClusterClient with ONLY node 0 to verify dynamic CLUSTER SLOTS topology discovery!
	cc := NewClusterClient(ClusterOptions{
		SeedAddrs:   []string{nodes[0].addr},
		NodeOptions: Options{Protocol: 3, MaxConns: 8},
	})
	defer cc.Close()

	if err := cc.Connect(ctx); err != nil {
		t.Fatalf("ClusterClient.Connect: %v", err)
	}

	diag := cc.Diagnostics()
	if diag.AssignedSlots != NumClusterSlots || diag.ActiveNodes < 3 {
		t.Fatalf("unexpected ClusterDiagnostics: %+v", diag)
	}

	// 1. Write & read 60 keys spanning all 3 hash-slot shards
	keys := make([]string, 60)
	for i := 0; i < 60; i++ {
		k := fmt.Sprintf("real:cluster:item:%d", i)
		keys[i] = k
		if err := cc.Set(ctx, k, fmt.Sprintf("val-%d", i), 0); err != nil {
			t.Fatalf("Cluster Set %s: %v", k, err)
		}
	}
	vals, err := cc.MGetSharded(ctx, keys...)
	if err != nil || len(vals) != 60 {
		t.Fatalf("MGetSharded failed: %v", err)
	}
	for i, v := range vals {
		if v.String() != fmt.Sprintf("val-%d", i) {
			t.Fatalf("MGetSharded[%d] = %q", i, v.String())
		}
	}

	// 2. Cross-shard ClusterPipeline
	cpipe := cc.Pipeline()
	futures := make([]*CmdResult, 30)
	for i := 0; i < 30; i++ {
		futures[i] = cpipe.Do("INCR", fmt.Sprintf("real:cluster:ctr:%d", i))
	}
	if _, err := cpipe.Exec(ctx); err != nil {
		t.Fatalf("ClusterPipeline.Exec: %v", err)
	}
	for i, f := range futures {
		if n, err := f.Int64(); err != nil || n != 1 {
			t.Fatalf("ClusterPipeline[%d] got %d (%v)", i, n, err)
		}
	}

	// 3. Same-slot {hashtag} atomic transaction on real Redis Cluster
	_, err = cc.Tx(ctx, []string{"acct:{tenant99}:a", "acct:{tenant99}:b"}, func(_ *PinnedConn, pipe *Pipeline) error {
		pipe.Set("acct:{tenant99}:a", 500, 0)
		pipe.Set("acct:{tenant99}:b", 250, 0)
		return nil
	})
	if err != nil {
		t.Fatalf("Cluster hashtag Tx: %v", err)
	}

	// 4. Live slot migration on real Redis Cluster: trigger genuine -ASK (ASKING) & -MOVED!
	migKey := "acct:{migslot}:newkey"
	migSlot := int(ClusterSlot(migKey))
	srcIdx := 0
	for i, r := range slotRanges {
		if migSlot >= r[0] && migSlot <= r[1] {
			srcIdx = i
			break
		}
	}
	dstIdx := (srcIdx + 1) % 3

	if _, err := nodeClients[dstIdx].Do(ctx, "CLUSTER", "SETSLOT", migSlot, "IMPORTING", nodeIDs[srcIdx]); err != nil {
		t.Fatalf("SETSLOT IMPORTING: %v", err)
	}
	if _, err := nodeClients[srcIdx].Do(ctx, "CLUSTER", "SETSLOT", migSlot, "MIGRATING", nodeIDs[dstIdx]); err != nil {
		t.Fatalf("SETSLOT MIGRATING: %v", err)
	}

	if err := cc.Set(ctx, migKey, "written-via-real-ask", 0); err != nil {
		t.Fatalf("Cluster Set during live MIGRATING/IMPORTING (-ASK): %v", err)
	}
	if got, err := cc.Get(ctx, migKey); err != nil || got != "written-via-real-ask" {
		t.Fatalf("Cluster Get during live -ASK got %q (%v)", got, err)
	}

	for i := 0; i < 3; i++ {
		_, _ = nodeClients[i].Do(ctx, "CLUSTER", "SETSLOT", migSlot, "NODE", nodeIDs[dstIdx])
	}
	if err := cc.Set(ctx, migKey, "written-after-real-moved", 0); err != nil {
		t.Fatalf("Cluster Set after slot handoff (-MOVED): %v", err)
	}

	finalDiag := cc.Diagnostics()
	if finalDiag.RedirectsAsk == 0 {
		t.Fatalf("expected RedirectsAsk > 0 on live Redis Cluster, got %+v", finalDiag)
	}
	if finalDiag.RedirectsMoved == 0 {
		t.Fatalf("expected RedirectsMoved > 0 on live Redis Cluster, got %+v", finalDiag)
	}
	t.Logf("Live Redis %s Cluster 3-shard verified: RedirectsAsk=%d RedirectsMoved=%d ActiveNodes=%d",
		binfo.version, finalDiag.RedirectsAsk, finalDiag.RedirectsMoved, finalDiag.ActiveNodes)
}
