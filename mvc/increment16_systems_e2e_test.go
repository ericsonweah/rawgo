package mvc

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/primitives/concurrency"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/crypto"
	"github.com/ericsonweah/rawgo/primitives/graphql"
	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/jwt"
	rawlogger "github.com/ericsonweah/rawgo/primitives/logger"
	"github.com/ericsonweah/rawgo/primitives/redis"
	"github.com/ericsonweah/rawgo/primitives/search"
)

func newIncrement16Config() *config.Config {
	cfg := config.New()
	cfg.Set("APP_NAME", "Increment16SystemsE2E")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "increment16-systems-secret-key-0123456789abcdef")
	return cfg
}

func TestIncrement16ManifestAndCoreVersions(t *testing.T) {
	all := IntegratedPrimitives()
	if len(all) != 616 {
		t.Fatalf("len(IntegratedPrimitives()) = %d, want 616", len(all))
	}
	wantV020 := map[string]string{
		"concurrency": "v0.2.0",
		"journal":     "v0.2.1",
		"logger":      "v0.2.0",
		"redis":       "v0.2.1",
		"graphql":     "v0.3.0",
		"search":      "v0.2.0",
		"crypto":      "v0.3.1",
		"jwt":         "v0.3.1",
		"config":      "v0.2.0",
	}
	got := make(map[string]string, len(all))
	pastV010 := 0
	for _, p := range all {
		got[p.Name] = p.Version
		if p.Version != "v0.1.0" {
			pastV010++
		}
	}
	for name, want := range wantV020 {
		if got[name] != want {
			t.Fatalf("IntegratedPrimitives()[%q] = %q, want %q", name, got[name], want)
		}
	}
	if pastV010 != 184 {
		t.Fatalf("pastV010 = %d, want 184", pastV010)
	}

	corePrims := core.CorePrimitives()
	coreMap := make(map[string]string, len(corePrims))
	for _, cp := range corePrims {
		coreMap[cp.Name] = cp.Version
	}
	if coreMap["config"] != "v0.2.0" || coreMap["jwt"] != "v0.3.1" {
		t.Fatalf("expected core config=v0.2.0 and jwt=v0.3.0, got config=%q jwt=%q", coreMap["config"], coreMap["jwt"])
	}
}

func TestIncrement16WorkflowA_WorkStealingNurseryMerkleJournalAndTailSamplingAudit(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	app, err := New(Options{Config: newIncrement16Config(), DataDir: dataDir})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	// 1. WorkStealingPool + RunNursery via mvc.App
	pool, err := app.NewWorkStealingPool(concurrency.WorkStealingConfig{Workers: 4, LocalDequeSize: 64})
	if err != nil {
		t.Fatalf("NewWorkStealingPool: %v", err)
	}
	if err := pool.Start(); err != nil {
		t.Fatalf("pool.Start: %v", err)
	}
	defer func() { _ = pool.Shutdown(ctx) }()

	if err := app.RunNursery(ctx, concurrency.NurseryConfig{}, func(n *concurrency.Nursery) error {
		for i := 1; i <= 10; i++ {
			val := i
			n.Go(func(c context.Context) error {
				sq, err := concurrency.SubmitWorkStealingValue(c, pool, func(_ context.Context) (int, error) {
					return val * val, nil
				})
				if err != nil {
					return err
				}
				_, err = app.Journal.Append(c, journal.Entry{
					Kind:    "nursery.square",
					Key:     []byte(fmt.Sprintf("k-%d", val)),
					Payload: []byte(fmt.Sprintf("%d", sq)),
				})
				return err
			})
		}
		return nil
	}); err != nil {
		t.Fatalf("RunNursery: %v", err)
	}
	_, _ = app.Journal.Sync(ctx)

	// 2. Seal journal segment with RFC 9162 Merkle tree + concurrent pread ReadRecordAtSeq
	segDir := filepath.Join(dataDir, "journal", "segments")
	entries, err := os.ReadDir(segDir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("expected journal segment in %s: %v", segDir, err)
	}
	var segPath string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".jnl") {
			segPath = filepath.Join(segDir, e.Name())
			break
		}
	}
	if segPath == "" {
		t.Fatalf("no .jnl segment found in %s", segDir)
	}
	reader, err := app.OpenJournalIndexedSegmentReader(segPath, 2)
	if err != nil {
		t.Fatalf("OpenJournalIndexedSegmentReader: %v", err)
	}
	defer func() { _ = reader.Close() }()

	rec5, err := reader.ReadRecordAtSeq(5)
	if err != nil {
		t.Fatalf("ReadRecordAtSeq(5): %v", err)
	}
	allRecs, err := reader.ReadRange(1, 10)
	if err != nil {
		t.Fatalf("ReadRange: %v", err)
	}
	seal := app.SealJournalSegmentMerkle(1, allRecs, [32]byte{})
	proof5, err := seal.InclusionProof(4)
	if err != nil || journal.VerifyRecordInclusionProof(rec5, proof5, seal.MerkleRoot) != nil {
		t.Fatalf("VerifyRecordInclusionProof failed: err=%v", err)
	}

	// 3. TailSamplingHandler + StructuralPIIRedactor + TamperEvidentAuditLog
	var auditBuf bytes.Buffer
	auditSecret := []byte("mvc-audit-hmac-key-0123456789abc")
	auditSink, err := app.NewTamperEvidentAuditLog(&auditBuf, auditSecret)
	if err != nil {
		t.Fatalf("NewTamperEvidentAuditLog: %v", err)
	}
	redactor := app.NewStructuralPIIRedactor(rawlogger.PIIRedactorConfig{
		PreserveCardLast4:   true,
		PreserveEmailDomain: true,
	})
	h, err := rawlogger.NewHandler(rawlogger.Config{Writer: auditSink, Format: rawlogger.FormatJSON})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	ts := app.NewTailSamplingHandler(h, rawlogger.TailSamplerConfig{BaseSampleBps: 0, SlowThreshold: 50 * time.Millisecond})
	sl := slog.New(ts)

	sl.InfoContext(ctx, redactor.RedactString("checkout started for jane@acme.io"), slog.String("trace_id", "tr-ok"))
	_ = ts.CompleteTrace(ctx, "tr-ok")

	sl.InfoContext(ctx, redactor.RedactString("card 4532-0151-1283-0366 authorized"), slog.String("trace_id", "tr-fail"))
	sl.ErrorContext(ctx, "settlement upstream timeout", slog.String("trace_id", "tr-fail"))
	_ = ts.CompleteTrace(ctx, "tr-fail")

	verifiedLines, err := rawlogger.VerifyAuditLogChain(bytes.NewReader(auditBuf.Bytes()), auditSecret)
	if err != nil || verifiedLines != 2 {
		t.Fatalf("VerifyAuditLogChain: lines=%d err=%v", verifiedLines, err)
	}
	if strings.Contains(auditBuf.String(), "4532-0151") || strings.Contains(auditBuf.String(), "jane@") {
		t.Fatalf("expected PII scrubbed before audit sink, got: %s", auditBuf.String())
	}
}

func TestIncrement16WorkflowB_RedisTrackingFederationGatewayAndBlockMaxWAND(t *testing.T) {
	ctx := context.Background()
	app, err := New(Options{Config: newIncrement16Config(), DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	// 1. Redis v0.2.0 MiniServer + CompareAndSwapTx + ClientTrackingCache
	srv, err := redis.NewMiniServer()
	if err != nil {
		t.Fatalf("NewMiniServer: %v", err)
	}
	defer srv.Close()
	cl := redis.NewClient(redis.Options{Addr: srv.Addr(), Protocol: 3})
	defer func() { _ = cl.Close() }()

	_, _ = cl.Do(ctx, "SET", "product:sku-1:price", "1999")
	ok, err := cl.CompareAndSwapTx(ctx, "product:sku-1:price", "1999", "2499", time.Minute)
	if err != nil || !ok {
		t.Fatalf("CompareAndSwapTx: ok=%v err=%v", ok, err)
	}
	tc := app.NewRedisClientTrackingCache(cl, 256, time.Minute)
	priceStr, err := tc.Get(ctx, "product:sku-1:price")
	if err != nil || priceStr != "2499" {
		t.Fatalf("tc.Get: got %q err=%v", priceStr, err)
	}

	// 2. GraphQL v0.2.0 FederationGateway + TrustedDocumentStore + ASTCostBudget
	prodObj := graphql.NewObject(graphql.ObjectConfig{
		Name: "Product",
		Fields: graphql.FieldMap{
			"sku":   {Type: graphql.NewNonNull(graphql.GraphQLID)},
			"title": {Type: graphql.GraphQLString},
		},
	})
	catSchema, err := graphql.NewSchema(graphql.SchemaConfig{
		Query: graphql.NewObject(graphql.ObjectConfig{
			Name: "Query",
			Fields: graphql.FieldMap{
				"featured": {
					Type: prodObj,
					Resolve: func(_ context.Context, _ graphql.ResolveParams) (any, error) {
						return map[string]any{"sku": "sku-1", "title": "RawGo Distributed Engine"}, nil
					},
				},
			},
		}),
	})
	if err != nil {
		t.Fatalf("catSchema: %v", err)
	}
	catSub, err := graphql.NewFederatedSubgraph(graphql.SubgraphConfig{
		Name:       "catalog",
		SDL:        `type Product @key(fields: "sku") { sku: ID! title: String }`,
		Schema:     catSchema,
		EntityKeys: map[string]string{"Product": "sku"},
	})
	if err != nil {
		t.Fatalf("catalog subgraph: %v", err)
	}

	priceProdObj := graphql.NewObject(graphql.ObjectConfig{
		Name: "Product",
		Fields: graphql.FieldMap{
			"sku":        {Type: graphql.NewNonNull(graphql.GraphQLID)},
			"priceCents": {Type: graphql.GraphQLString},
		},
	})
	priceSchema, err := graphql.NewSchema(graphql.SchemaConfig{
		Query: graphql.NewObject(graphql.ObjectConfig{
			Name: "Query",
			Fields: graphql.FieldMap{
				"pricingHealth": {
					Type:    graphql.GraphQLString,
					Resolve: func(_ context.Context, _ graphql.ResolveParams) (any, error) { return "ok", nil },
				},
			},
		}),
		Types: []graphql.Type{priceProdObj},
	})
	if err != nil {
		t.Fatalf("priceSchema: %v", err)
	}
	priceSub, err := graphql.NewFederatedSubgraph(graphql.SubgraphConfig{
		Name:       "pricing",
		SDL:        `type Product @key(fields: "sku") { sku: ID! priceCents: String }`,
		Schema:     priceSchema,
		EntityKeys: map[string]string{"Product": "sku"},
		EntityResolvers: map[string]graphql.EntityBatchResolverFunc{
			"Product": func(c context.Context, reps []graphql.EntityRepresentation) ([]map[string]any, error) {
				out := make([]map[string]any, len(reps))
				for i, rep := range reps {
					v, _ := tc.Get(c, fmt.Sprintf("product:%v:price", rep["sku"]))
					out[i] = map[string]any{"sku": rep["sku"], "priceCents": v}
				}
				return out, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("pricing subgraph: %v", err)
	}

	gw, err := app.NewGraphQLFederationGateway(catSub, priceSub)
	if err != nil {
		t.Fatalf("NewGraphQLFederationGateway: %v", err)
	}
	tds := app.NewGraphQLTrustedDocumentStore(false, graphql.ASTCostBudget{MaxCost: 50, MaxAliases: 4})
	const localQuery = `query FeaturedLocal { featured { sku title } }`
	docID, err := tds.Register(localQuery)
	if err != nil {
		t.Fatalf("TrustedDocumentStore.Register: %v", err)
	}
	trustedResp := tds.ExecuteTrusted(ctx, catSchema, docID, "", nil)
	if trustedResp.HasErrors() {
		t.Fatalf("ExecuteTrusted errors: %+v", trustedResp.Errors)
	}

	fedResp := gw.Execute(ctx, graphql.Request{Query: `{ featured { sku title priceCents } }`})
	if fedResp.HasErrors() {
		t.Fatalf("FederationGateway.Execute errors: %+v", fedResp.Errors)
	}

	// 3. Search v0.2.0 Block-Max WAND + AutocompleteSuggester
	docs := []search.Document{
		{ID: "sku-1", Fields: map[string]string{"title": "RawGo Distributed Engine", "body": "block max wand graphql federation"}},
		{ID: "sku-2", Fields: map[string]string{"title": "Vanilla CSS Design System", "body": "progressive enhancement html"}},
	}
	bmw := app.BuildSearchBlockMaxWANDIndex(docs, 1.2, 0.75)
	hits, _ := bmw.SearchTopK("federation wand", 5)
	if len(hits) == 0 || hits[0].ID != "sku-1" {
		t.Fatalf("expected sku-1 top hit from BlockMaxWANDIndex, got %+v", hits)
	}
	sug := app.NewSearchAutocompleteSuggester(8)
	sug.Upsert("federation", 20.0)
	if got := sug.SuggestFuzzy("federatoin", 3); len(got) == 0 || got[0].Term != "federation" {
		t.Fatalf("expected Damerau-Levenshtein transposition suggestion 'federation', got %+v", got)
	}
}

func TestIncrement16WorkflowC_StreamAEADHierarchyRotatingKeySetPoPAndGuardedConfig(t *testing.T) {
	ctx := context.Background()
	app, err := New(Options{Config: newIncrement16Config(), DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	// 1. Crypto v0.2.0 KeyHierarchy + Chunked StreamAEAD
	kh, err := app.NewCryptoKeyHierarchy([]byte("0123456789abcdef0123456789abcdef"), []byte("mvc-inc16-salt"))
	if err != nil {
		t.Fatalf("NewCryptoKeyHierarchy: %v", err)
	}
	blobKey, err := kh.DerivePurposeKey("tenant-1", "snapshot-export", 1, crypto.KeySize)
	if err != nil {
		t.Fatalf("DerivePurposeKey: %v", err)
	}
	rawExport := bytes.Repeat([]byte("confidential-ledger-export-row\n"), 200)
	var cipherStream, plainStream bytes.Buffer
	if _, err := app.EncryptStreamAEAD(&cipherStream, bytes.NewReader(rawExport), blobKey, []byte("tenant=tenant-1"), crypto.StreamAEADConfig{
		Suite:     crypto.StreamChaCha20Poly1305,
		ChunkSize: 1024,
	}); err != nil {
		t.Fatalf("EncryptStreamAEAD: %v", err)
	}
	if _, err := app.DecryptStreamAEAD(&plainStream, bytes.NewReader(cipherStream.Bytes()), blobKey, []byte("tenant=tenant-1")); err != nil || !bytes.Equal(plainStream.Bytes(), rawExport) {
		t.Fatalf("DecryptStreamAEAD failed: %v", err)
	}

	// 2. JWT v0.2.0 4-State RotatingKeySet + PoP cnf Binding
	edPub, edPriv, err := kh.DeriveEd25519KeyPair("tenant-1", "jwt-issuer", 1)
	if err != nil {
		t.Fatalf("DeriveEd25519KeyPair: %v", err)
	}
	k1, err := jwt.NewEd25519Key("issuer-v1", edPriv, edPub)
	if err != nil {
		t.Fatalf("NewEd25519Key: %v", err)
	}
	rks, err := app.NewRotatingKeySet(k1)
	if err != nil {
		t.Fatalf("NewRotatingKeySet: %v", err)
	}
	edPub2, edPriv2, _ := kh.DeriveEd25519KeyPair("tenant-1", "jwt-issuer", 2)
	k2, _ := jwt.NewEd25519Key("issuer-v2", edPriv2, edPub2)
	stagedKID, err := rks.StageKey(k2)
	if err != nil {
		t.Fatalf("StageKey: %v", err)
	}
	if err := rks.PromoteStaged(stagedKID, 10*time.Minute, time.Now().UTC()); err != nil {
		t.Fatalf("PromoteStaged: %v", err)
	}

	holderKey, _ := jwt.GenerateKey("client-dpop", jwt.ES256)
	holderJWK, _ := holderKey.PublicJWK()
	tp, err := app.ComputeJWKThumbprint(holderJWK)
	if err != nil || tp == "" {
		t.Fatalf("ComputeJWKThumbprint: %v", err)
	}
	cert := &x509.Certificate{Raw: []byte("client-mtls-der-v1")}
	now := time.Now().UTC()
	at, err := jwt.IssuePoPBoundToken(rks, jwt.Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "https://mvc.rawgo.local",
			Subject:   "exporter-bot",
			ExpiresAt: jwt.NewNumericDate(now.Add(10 * time.Minute)),
			IssuedAt:  jwt.NewNumericDate(now),
		},
	}, &holderJWK, cert, jwt.SignOptions{Typ: "at+jwt"})
	if err != nil {
		t.Fatalf("IssuePoPBoundToken: %v", err)
	}
	proof, _ := jwt.CreatePoPProof(holderKey, "GET", "https://mvc.rawgo.local/exports/1", at, now)
	guard := jwt.NewPoPReplayGuard(256)
	if _, err := jwt.VerifyPoPBoundToken(ctx, rks, jwt.ValidationPolicy{
		Issuer:      "https://mvc.rawgo.local",
		ExpectedTyp: "at+jwt",
	}, jwt.PoPVerificationRequest{
		AccessToken: at,
		ProofJWT:    proof,
		HTTPMethod:  "GET",
		HTTPURI:     "https://mvc.rawgo.local/exports/1",
		ClientCert:  cert,
		ReplayGuard: guard,
	}); err != nil {
		t.Fatalf("VerifyPoPBoundToken: %v", err)
	}

	// 3. Config v0.2.0 GuardedReloader + Secret-Redacted Diff + Rollback
	gr := app.NewGuardedConfigReloader(8)
	gr.RegisterAdmissionHook(func(_ context.Context, _, cand *config.Snapshot, _ config.SnapshotDiff) error {
		rl, _ := cand.Int("HTTP_RATE_LIMIT_PER_MIN", 300)
		if rl < 10 {
			return errors.New("rate limit too low")
		}
		return nil
	})
	diff, err := gr.ReloadOrReplace(ctx, config.MapSource(map[string]any{
		"APP_NAME":                "Increment16SystemsE2E",
		"APP_ENV":                 "testing",
		"APP_SECRET":              "rotated-increment16-secret-key-0123456789abcdef",
		"HTTP_RATE_LIMIT_PER_MIN": 600,
	}))
	if err != nil {
		t.Fatalf("GuardedReloader.ReloadOrReplace: %v", err)
	}
	for _, ch := range diff.Changes {
		if strings.Contains(ch.NewRedacted, "rotated-increment16-secret") {
			t.Fatalf("secret leaked in DiffConfigSnapshots: %+v", ch)
		}
	}
	if _, err := gr.ReloadOrReplace(ctx, config.MapSource(map[string]any{
		"APP_NAME":                "Increment16SystemsE2E",
		"APP_ENV":                 "testing",
		"APP_SECRET":              "rotated-increment16-secret-key-0123456789abcdef",
		"HTTP_RATE_LIMIT_PER_MIN": 1, // rejected by AdmissionHook!
	})); err == nil {
		t.Fatalf("expected AdmissionHook rejection for HTTP_RATE_LIMIT_PER_MIN=1")
	}
	if _, err := gr.Rollback(ctx); err != nil {
		t.Fatalf("GuardedReloader.Rollback: %v", err)
	}
}
