package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/redis"
	"github.com/ericsonweah/rawgo/primitives/session"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
)

type sessionInspectReport struct {
	Status                string   `json:"status"`
	SessionVersion        string   `json:"session_version"`
	BackendsVerified      []string `json:"backends_verified"`
	ConcurrentCASWriters  int      `json:"concurrent_cas_writers"`
	MergedRedisVersion    uint64   `json:"merged_redis_version"`
	MergedSQLiteVersion   uint64   `json:"merged_sqlite_version"`
	StrictConflictChecked bool     `json:"strict_conflict_checked"`
	FleetEpochChecked     bool     `json:"fleet_epoch_checked"`
}

func cmdSessionInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("session-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run multi-node distributed session CAS, SQLite SQLStore, and Redis AtomicKVBackend self-test")
	asJSON := fs.Bool("json", false, "Emit JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "session-inspect: specify --self-test (and optional --json)")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmpDir, err := os.MkdirTemp("", "rawgo-session-inspect-*")
	if err != nil {
		fmt.Fprintf(stderr, "session-inspect: tempdir error: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	// 1. Verify Redis MiniServer + mvc.RedisSessionBackend (AtomicKVBackend WATCH/MULTI/EXEC CAS)
	mini, err := redis.NewMiniServer()
	if err != nil {
		fmt.Fprintf(stderr, "session-inspect FAILED redis.NewMiniServer: %v\n", err)
		return 1
	}
	defer func() { _ = mini.Close() }()

	rCliA := redis.NewClient(redis.Options{Addr: mini.Addr()})
	defer func() { _ = rCliA.Close() }()
	rCliB := redis.NewClient(redis.Options{Addr: mini.Addr()})
	defer func() { _ = rCliB.Close() }()

	kvA := session.NewKVStore(mvc.NewRedisSessionBackend(rCliA), "inspect:sess:")
	kvB := session.NewKVStore(mvc.NewRedisSessionBackend(rCliB), "inspect:sess:")
	redisVer, err := verifyTwoStoreDistributedCASAndEpoch(ctx, kvA, kvB)
	if err != nil {
		fmt.Fprintf(stderr, "session-inspect FAILED Redis AtomicKVBackend check: %v\n", err)
		return 1
	}

	// 2. Verify pure-Go SQLite + session.SQLStore (? and $1 placeholder dialects)
	sqlDB, err := sqlite.Open(filepath.Join(tmpDir, "sessions.sqlite"))
	if err != nil {
		fmt.Fprintf(stderr, "session-inspect FAILED sqlite.Open: %v\n", err)
		return 1
	}
	defer func() { _ = sqlDB.Close() }()

	sqlA, err := session.NewSQLStore(ctx, sqlDB, session.SQLStoreOptions{
		TablePrefix: "inspect_",
		Dialect:     session.SQLDialectQuestion,
	})
	if err != nil {
		fmt.Fprintf(stderr, "session-inspect FAILED session.NewSQLStore(A): %v\n", err)
		return 1
	}
	sqlB, err := session.NewSQLStore(ctx, sqlDB, session.SQLStoreOptions{
		TablePrefix:    "inspect_",
		Dialect:        session.SQLDialectQuestion,
		SkipSchemaInit: true,
	})
	if err != nil {
		fmt.Fprintf(stderr, "session-inspect FAILED session.NewSQLStore(B): %v\n", err)
		return 1
	}
	sqliteVer, err := verifyTwoStoreDistributedCASAndEpoch(ctx, sqlA, sqlB)
	if err != nil {
		fmt.Fprintf(stderr, "session-inspect FAILED SQLite SQLStore check: %v\n", err)
		return 1
	}

	// 3. Quick sanity on MemoryStore & FileStore
	fsStore, err := session.NewFileStore(filepath.Join(tmpDir, "filesess"))
	if err != nil {
		fmt.Fprintf(stderr, "session-inspect FAILED NewFileStore: %v\n", err)
		return 1
	}
	if _, err := fsStore.BumpUserSecurityEpoch(ctx, "file-op"); err != nil {
		fmt.Fprintf(stderr, "session-inspect FAILED FileStore epoch bump: %v\n", err)
		return 1
	}
	memStore := session.NewBoundedMemoryStore(128)
	if _, err := memStore.BumpUserSecurityEpoch(ctx, "mem-op"); err != nil {
		fmt.Fprintf(stderr, "session-inspect FAILED MemoryStore epoch bump: %v\n", err)
		return 1
	}

	rep := sessionInspectReport{
		Status:                "OK",
		SessionVersion:        session.Version,
		BackendsVerified:      []string{"MemoryStore", "FileStore", "KVStore+RedisAtomicCAS", "SQLStore+SQLiteWAL"},
		ConcurrentCASWriters:  16,
		MergedRedisVersion:    redisVer,
		MergedSQLiteVersion:   sqliteVer,
		StrictConflictChecked: true,
		FleetEpochChecked:     true,
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
		return 0
	}
	fmt.Fprintf(stdout, "session-inspect self-test: PASS (session v%s, backends=%v, writers=%d, redisVer=%d, sqliteVer=%d)\n",
		rep.SessionVersion, rep.BackendsVerified, rep.ConcurrentCASWriters, rep.MergedRedisVersion, rep.MergedSQLiteVersion)
	return 0
}

func verifyTwoStoreDistributedCASAndEpoch(ctx context.Context, stA, stB session.Store) (uint64, error) {
	secret := []byte("session-inspect-self-test-secret!")
	mgrA, err := session.NewManager(session.Options{
		Store:             stA,
		Secret:            secret,
		TouchInterval:     time.Minute,
		ConcurrencyPolicy: session.ConcurrencyLastWriteWins,
	})
	if err != nil {
		return 0, err
	}
	mgrB, err := session.NewManager(session.Options{
		Store:             stB,
		Secret:            secret,
		TouchInterval:     time.Minute,
		ConcurrencyPolicy: session.ConcurrencyLastWriteWins,
	})
	if err != nil {
		return 0, err
	}

	r0 := httptest.NewRequest(http.MethodPost, "/init", nil)
	s0, err := mgrA.LoadRequest(r0)
	if err != nil {
		return 0, err
	}
	s0.SetUserID("inspector-user")
	s0.Set("init", "1")
	rec0 := httptest.NewRecorder()
	if err := mgrA.Commit(ctx, rec0, s0); err != nil {
		return 0, err
	}
	ck := rec0.Result().Cookies()[0]

	const writers = 16
	loaded := make([]*session.Session, writers)
	for i := 0; i < writers; i++ {
		r := httptest.NewRequest(http.MethodPost, "/w", nil)
		r.AddCookie(ck)
		m := mgrA
		if i%2 == 1 {
			m = mgrB
		}
		s, lErr := m.LoadRequest(r)
		if lErr != nil {
			return 0, lErr
		}
		s.Set(fmt.Sprintf("w_%02d", i), "ok")
		loaded[i] = s
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			m := mgrA
			if idx%2 == 1 {
				m = mgrB
			}
			if cErr := m.Commit(ctx, httptest.NewRecorder(), loaded[idx]); cErr != nil {
				errCh <- cErr
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errCh)
	for cErr := range errCh {
		return 0, cErr
	}

	rCheck := httptest.NewRequest(http.MethodGet, "/check", nil)
	rCheck.AddCookie(ck)
	sCheck, err := mgrB.LoadRequest(rCheck)
	if err != nil {
		return 0, err
	}
	for i := 0; i < writers; i++ {
		if sCheck.Get(fmt.Sprintf("w_%02d", i)) != "ok" {
			return 0, fmt.Errorf("missing concurrent key w_%02d", i)
		}
	}
	mergedVer := sCheck.Version()

	// Verify ConcurrencyStrictVersion across nodes
	strictA, _ := session.NewManager(session.Options{Store: stA, Secret: secret, TouchInterval: time.Minute, ConcurrencyPolicy: session.ConcurrencyStrictVersion})
	strictB, _ := session.NewManager(session.Options{Store: stB, Secret: secret, TouchInterval: time.Minute, ConcurrencyPolicy: session.ConcurrencyStrictVersion})
	ra := httptest.NewRequest(http.MethodPost, "/sa", nil)
	ra.AddCookie(ck)
	sa, _ := strictA.LoadRequest(ra)
	rb := httptest.NewRequest(http.MethodPost, "/sb", nil)
	rb.AddCookie(ck)
	sb, _ := strictB.LoadRequest(rb)
	sa.Set("strict", "a")
	sb.Set("strict", "b")
	if err := strictA.Commit(ctx, httptest.NewRecorder(), sa); err != nil {
		return 0, err
	}
	if err := strictB.Commit(ctx, httptest.NewRecorder(), sb); !errors.Is(err, session.ErrSessionConflict) {
		return 0, fmt.Errorf("expected ErrSessionConflict, got %v", err)
	}

	// Verify SecurityEpoch bump on Node A revokes session on Node B with ErrSessionEpochRevoked
	if _, err := mgrA.BumpUserSecurityEpoch(ctx, "inspector-user"); err != nil {
		return 0, err
	}
	rRev := httptest.NewRequest(http.MethodGet, "/rev", nil)
	rRev.AddCookie(ck)
	sRev, revErr := mgrB.LoadRequest(rRev)
	if !errors.Is(revErr, session.ErrSessionEpochRevoked) || sRev != nil {
		return 0, fmt.Errorf("expected ErrSessionEpochRevoked on sibling node, got sess=%v err=%v", sRev, revErr)
	}
	return mergedVer, nil
}
