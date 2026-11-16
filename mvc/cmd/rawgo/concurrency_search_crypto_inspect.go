package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/concurrency"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/crypto"
	"github.com/ericsonweah/rawgo/primitives/graphql"
	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/jwt"
	"github.com/ericsonweah/rawgo/primitives/logger"
	"github.com/ericsonweah/rawgo/primitives/redis"
	"github.com/ericsonweah/rawgo/primitives/search"
)

func cmdConcurrencySearchCryptoInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("concurrency-search-crypto-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run Increment 16 9-primitive self-test (concurrency, journal, logger, redis, graphql, search, crypto, jwt, config v0.2.0)")
	asJSON := fs.Bool("json", false, "Emit JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "usage: rawgo concurrency-search-crypto-inspect --self-test [--json]")
		return 2
	}

	ctx := context.Background()
	tmpDir, err := os.MkdirTemp("", "rawgo-inc16-inspect-*")
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED TempDir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	// 1. Concurrency v0.2.0: WorkStealingPool + RunNursery
	pool, err := concurrency.NewWorkStealingPool(concurrency.WorkStealingConfig{
		Workers:        4,
		LocalDequeSize: 64,
	})
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED NewWorkStealingPool: %v\n", err)
		return 1
	}
	if err := pool.Start(); err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED pool.Start: %v\n", err)
		return 1
	}
	defer func() { _ = pool.Shutdown(ctx) }()

	wsVal, err := concurrency.SubmitWorkStealingValue(ctx, pool, func(c context.Context) (int, error) {
		v, err := concurrency.SubmitWorkStealingValue(c, pool, func(_ context.Context) (int, error) {
			return 21, nil
		})
		return v * 2, err
	})
	if err != nil || wsVal != 42 {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED SubmitWorkStealingValue: val=%d err=%v\n", wsVal, err)
		return 1
	}
	if err := concurrency.RunNursery(ctx, concurrency.NurseryConfig{}, func(n *concurrency.Nursery) error {
		n.Go(func(_ context.Context) error { return nil })
		return nil
	}); err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED RunNursery: %v\n", err)
		return 1
	}

	// 2. Journal v0.2.0: pread IndexedSegmentReader + RFC 9162 Merkle Proof
	jDir := filepath.Join(tmpDir, "wal")
	jnl, err := journal.Open(jDir, journal.Options{})
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED journal.Open: %v\n", err)
		return 1
	}
	for i := 1; i <= 8; i++ {
		if _, err := jnl.Append(ctx, journal.Entry{
			Kind:    "ledger.tx",
			Key:     []byte(fmt.Sprintf("k-%d", i)),
			Payload: []byte(fmt.Sprintf(`{"seq":%d}`, i)),
		}); err != nil {
			fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED journal.Append: %v\n", err)
			return 1
		}
	}
	_, _ = jnl.Sync(ctx)
	_ = jnl.Close()

	segEntries, err := os.ReadDir(filepath.Join(jDir, "segments"))
	if err != nil || len(segEntries) == 0 {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED journal segments dir: %v\n", err)
		return 1
	}
	var segPath string
	for _, e := range segEntries {
		if strings.HasSuffix(e.Name(), ".jnl") {
			segPath = filepath.Join(jDir, "segments", e.Name())
			break
		}
	}
	if segPath == "" {
		fmt.Fprintln(stderr, "concurrency-search-crypto-inspect FAILED no .jnl segment found")
		return 1
	}
	segReader, err := journal.OpenIndexedSegmentReader(segPath, 2)
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED OpenIndexedSegmentReader: %v\n", err)
		return 1
	}
	defer func() { _ = segReader.Close() }()
	rec4, err := segReader.ReadRecordAtSeq(4)
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED ReadRecordAtSeq: %v\n", err)
		return 1
	}
	allRecs, err := segReader.ReadRange(1, 8)
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED ReadRange: %v\n", err)
		return 1
	}
	seal := journal.SealSegmentMerkle(1, allRecs, [32]byte{})
	proof4, err := seal.InclusionProof(3)
	if err != nil || journal.VerifyRecordInclusionProof(rec4, proof4, seal.MerkleRoot) != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED VerifyRecordInclusionProof: %v\n", err)
		return 1
	}

	// 3. Logger v0.2.0: TailSamplingHandler + StructuralPIIRedactor + TamperEvidentAuditLog
	var auditBuf bytes.Buffer
	auditKey := []byte("0123456789abcdef0123456789abcdef")
	auditLog, err := logger.NewTamperEvidentAuditLog(&auditBuf, auditKey)
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED NewTamperEvidentAuditLog: %v\n", err)
		return 1
	}
	baseHandler, err := logger.NewHandler(logger.Config{Writer: auditLog, Format: logger.FormatJSON})
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED logger.NewHandler: %v\n", err)
		return 1
	}
	ts := logger.NewTailSamplingHandler(baseHandler, logger.TailSamplerConfig{BaseSampleBps: 0, SlowThreshold: 50 * time.Millisecond})
	sl := slog.New(ts)
	sl.InfoContext(ctx, "span-1", slog.String("trace_id", "t-err"))
	sl.ErrorContext(ctx, "span-2-err", slog.String("trace_id", "t-err"))
	_ = ts.CompleteTrace(ctx, "t-err")
	auditVerified, err := logger.VerifyAuditLogChain(bytes.NewReader(auditBuf.Bytes()), auditKey)
	if err != nil || auditVerified != 2 {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED VerifyAuditLogChain: count=%d err=%v\n", auditVerified, err)
		return 1
	}
	redacted := logger.NewStructuralPIIRedactor(logger.PIIRedactorConfig{PreserveCardLast4: true}).RedactString("card 4532-0151-1283-0366")
	if strings.Contains(redacted, "4532") {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED PIIRedactor: %q\n", redacted)
		return 1
	}

	// 4. Redis v0.2.0: XAUTOCLAIM JUSTID + CompareAndSwapTx + ClientTrackingCache
	miniSrv, err := redis.NewMiniServer()
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED NewMiniServer: %v\n", err)
		return 1
	}
	defer miniSrv.Close()
	rcl := redis.NewClient(redis.Options{Addr: miniSrv.Addr(), Protocol: 3})
	defer func() { _ = rcl.Close() }()
	_, _ = rcl.Do(ctx, "SET", "k:fence", "v1")
	casOK, err := rcl.CompareAndSwapTx(ctx, "k:fence", "v1", "v2", time.Minute)
	if err != nil || !casOK {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED CompareAndSwapTx: ok=%v err=%v\n", casOK, err)
		return 1
	}
	tCache := redis.NewClientTrackingCache(rcl, 128, time.Minute)
	vCached, err := tCache.Get(ctx, "k:fence")
	if err != nil || vCached != "v2" {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED ClientTrackingCache: v=%q err=%v\n", vCached, err)
		return 1
	}

	// 5. GraphQL v0.2.0: Apollo Federation v2 Gateway + ASTCostBudget + TrustedDocumentStore
	userObj := graphql.NewObject(graphql.ObjectConfig{
		Name: "User",
		Fields: graphql.FieldMap{
			"id":   {Type: graphql.NewNonNull(graphql.GraphQLID)},
			"name": {Type: graphql.GraphQLString},
		},
	})
	usersSchema, err := graphql.NewSchema(graphql.SchemaConfig{
		Query: graphql.NewObject(graphql.ObjectConfig{
			Name: "Query",
			Fields: graphql.FieldMap{
				"me": {
					Type: userObj,
					Resolve: func(_ context.Context, _ graphql.ResolveParams) (any, error) {
						return map[string]any{"id": "u-1", "name": "Ada"}, nil
					},
				},
			},
		}),
	})
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED graphql.NewSchema: %v\n", err)
		return 1
	}
	sub, err := graphql.NewFederatedSubgraph(graphql.SubgraphConfig{
		Name:       "users",
		SDL:        `type User @key(fields: "id") { id: ID! name: String }`,
		Schema:     usersSchema,
		EntityKeys: map[string]string{"User": "id"},
	})
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED NewFederatedSubgraph: %v\n", err)
		return 1
	}
	gw, err := graphql.NewFederationGateway(sub)
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED NewFederationGateway: %v\n", err)
		return 1
	}
	gqlResp := gw.Execute(ctx, graphql.Request{Query: `{ me { id name } }`})
	if gqlResp.HasErrors() {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED FederationGateway: %+v\n", gqlResp.Errors)
		return 1
	}

	// 6. Search v0.2.0: Block-Max WAND + BM25F + AutocompleteSuggester
	docs := []search.Document{
		{ID: "d1", Fields: map[string]string{"title": "distributed raft consensus", "body": "log replication"}},
		{ID: "d2", Fields: map[string]string{"title": "zero dependency search", "body": "block max wand bm25f"}},
	}
	bmw := search.BuildBlockMaxWANDIndex(docs, 1.2, 0.75)
	hits, _ := bmw.SearchTopK("wand bm25f", 5)
	if len(hits) == 0 || hits[0].ID != "d2" {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED BlockMaxWANDIndex: %+v\n", hits)
		return 1
	}
	sug := search.NewAutocompleteSuggester(8)
	sug.Upsert("consensus", 10.0)
	if len(sug.SuggestFuzzy("consenssu", 3)) == 0 {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED AutocompleteSuggester typo tolerance\n")
		return 1
	}

	// 7. Crypto v0.2.0: Chunked StreamAEAD + HKDF KeyHierarchy
	kh, err := crypto.NewKeyHierarchy([]byte("master-secret-key-material-32byt"), []byte("salt-v1"))
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED NewKeyHierarchy: %v\n", err)
		return 1
	}
	sKey, _ := kh.DerivePurposeKey("t1", "archive", 1, crypto.KeySize)
	var encBuf, decBuf bytes.Buffer
	plain := bytes.Repeat([]byte("stream-aead-chunk-payload;"), 120)
	if _, err := crypto.EncryptStreamAEAD(&encBuf, bytes.NewReader(plain), sKey, []byte("aad-1"), crypto.StreamAEADConfig{ChunkSize: 512}); err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED EncryptStreamAEAD: %v\n", err)
		return 1
	}
	if _, err := crypto.DecryptStreamAEAD(&decBuf, bytes.NewReader(encBuf.Bytes()), sKey, []byte("aad-1")); err != nil || !bytes.Equal(decBuf.Bytes(), plain) {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED DecryptStreamAEAD: %v\n", err)
		return 1
	}

	// 8. JWT v0.2.0: RFC 7638 Thumbprint + 4-State RotatingKeySet + PoP cnf Binding
	activeKey, _ := jwt.GenerateKey("active-ed-1", jwt.Ed25519)
	rks, err := jwt.NewRotatingKeySet(activeKey)
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED NewRotatingKeySet: %v\n", err)
		return 1
	}
	holderKey, _ := jwt.GenerateKey("holder-ec-1", jwt.ES256)
	holderJWK, _ := holderKey.PublicJWK()
	clientCert := &x509.Certificate{Raw: []byte("mtls-client-cert-der-self-test")}
	now := time.Now().UTC()
	popTok, err := jwt.IssuePoPBoundToken(rks, jwt.Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "https://issuer.rawgo.local",
			Subject:   "svc-1",
			ExpiresAt: jwt.NewNumericDate(now.Add(5 * time.Minute)),
			IssuedAt:  jwt.NewNumericDate(now),
		},
	}, &holderJWK, clientCert, jwt.SignOptions{Typ: "at+jwt"})
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED IssuePoPBoundToken: %v\n", err)
		return 1
	}
	proofJWT, _ := jwt.CreatePoPProof(holderKey, "POST", "https://api.rawgo.local/op", popTok, now)
	if _, err := jwt.VerifyPoPBoundToken(ctx, rks, jwt.ValidationPolicy{
		Issuer:      "https://issuer.rawgo.local",
		ExpectedTyp: "at+jwt",
	}, jwt.PoPVerificationRequest{
		AccessToken: popTok,
		ProofJWT:    proofJWT,
		HTTPMethod:  "POST",
		HTTPURI:     "https://api.rawgo.local/op",
		ClientCert:  clientCert,
		ReplayGuard: jwt.NewPoPReplayGuard(64),
	}); err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED VerifyPoPBoundToken: %v\n", err)
		return 1
	}

	// 9. Config v0.2.0: DiffSnapshots + GuardedReloader + Rollback + 0-alloc LiveStruct
	cfgInst, err := config.LoadSources(ctx, config.LoadOptions{}, config.MapSource(map[string]any{
		"pool": map[string]any{"size": 16},
	}))
	if err != nil {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED config.LoadSources: %v\n", err)
		return 1
	}
	type poolView struct {
		Size int `config:"size"`
	}
	lv, _ := config.NewLiveStruct[poolView](cfgInst, "pool")
	gr := config.NewGuardedReloader(cfgInst, 4)
	gr.RegisterAdmissionHook(func(_ context.Context, _, cand *config.Snapshot, _ config.SnapshotDiff) error {
		sz, _ := cand.Int("pool.size", 0)
		if sz > 100 {
			return errors.New("pool.size exceeds cap")
		}
		return nil
	})
	_, _ = gr.ReloadOrReplace(ctx, config.MapSource(map[string]any{"pool": map[string]any{"size": 32}}))
	if _, err := gr.ReloadOrReplace(ctx, config.MapSource(map[string]any{"pool": map[string]any{"size": 999}})); err == nil {
		fmt.Fprintln(stderr, "concurrency-search-crypto-inspect FAILED expected GuardedReloader rejection")
		return 1
	}
	_, _ = gr.Rollback(ctx)
	if lv.Load().Size != 16 {
		fmt.Fprintf(stderr, "concurrency-search-crypto-inspect FAILED LiveStruct rollback got %d\n", lv.Load().Size)
		return 1
	}

	report := map[string]any{
		"status":              "ok",
		"concurrency_version": concurrency.Version,
		"journal_version":     journal.Version,
		"logger_version":      logger.Version,
		"redis_version":       redis.Version,
		"graphql_version":     graphql.FederationCapabilitiesVersion,
		"search_version":      search.Version,
		"crypto_version":      crypto.StreamingAEADVersion,
		"jwt_version":         jwt.JWKSRotationVersion,
		"config_version":      config.Version,
		"workstealing_result": wsVal,
		"merkle_verified":     true,
		"audit_chain_records": auditVerified,
		"redis_cas_ok":        casOK,
		"bmw_top_hit":         hits[0].ID,
		"pop_verified":        true,
		"config_rollback_ok":  true,
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		return 0
	}
	fmt.Fprintf(stdout, "CONCURRENCY_SEARCH_CRYPTO_INSPECT_OK concurrency=%s journal=%s logger=%s redis=%s graphql=%s search=%s crypto=%s jwt=%s config=%s\n",
		concurrency.Version, journal.Version, logger.Version, redis.Version,
		graphql.FederationCapabilitiesVersion, search.Version,
		crypto.StreamingAEADVersion, jwt.JWKSRotationVersion, config.Version)
	return 0
}
