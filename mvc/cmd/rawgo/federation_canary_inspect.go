package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/iam"
	"github.com/ericsonweah/rawgo/primitives/queue"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	rawpg "github.com/ericsonweah/rawgo/primitives/sql/postgres"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	"github.com/ericsonweah/rawgo/primitives/unified"
)

func cmdFederationCanaryInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("federation-canary-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run SQL v0.4.0 + IAM v0.2.0 + Access v0.3.0 + Deploy v0.7.0 + Unified v0.12.0 + Queue v0.3.0 self-test")
	asJSON := fs.Bool("json", false, "Emit JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "usage: rawgo federation-canary-inspect --self-test [--json]")
		return 2
	}

	ctx := context.Background()
	now := time.Date(2026, 11, 15, 22, 0, 0, 0, time.UTC)

	// 1. SQL v0.4.0: pgoutput v1/v2 stream codec + causal Read-Your-Writes Primary/Replica Router
	relRaw, err := rawpg.EncodePGOutputRelation(rawpg.PGOutputRelation{
		RelationID:      42,
		Namespace:       "public",
		Name:            "accounts",
		ReplicaIdentity: 'd',
		Columns: []rawpg.PGOutputColumn{
			{Flags: 1, Name: "id", DataTypeOID: rawpg.OIDInt8, TypeModifier: -1},
			{Flags: 0, Name: "code", DataTypeOID: rawpg.OIDText, TypeModifier: -1},
		},
	})
	if err != nil {
		fmt.Fprintf(stderr, "federation-canary-inspect FAILED EncodePGOutputRelation: %v\n", err)
		return 1
	}
	insRaw, err := rawpg.EncodePGOutputInsert(rawpg.PGOutputInsert{
		RelationID: 42,
		NewTuple: rawpg.TupleData{
			Columns: []rawpg.TupleColumn{
				{Kind: 't', Data: []byte("101")},
				{Kind: 't', Data: []byte("TREASURY-01")},
			},
		},
	})
	if err != nil {
		fmt.Fprintf(stderr, "federation-canary-inspect FAILED EncodePGOutputInsert: %v\n", err)
		return 1
	}
	dec := rawpg.NewPGOutputStreamDecoder(rawpg.PGOutputDecoderConfig{})
	if _, err := dec.DecodePayload(relRaw); err != nil {
		fmt.Fprintf(stderr, "federation-canary-inspect FAILED DecodePayload(Relation): %v\n", err)
		return 1
	}
	ev, err := dec.DecodePayload(insRaw)
	if err != nil || ev.Values["code"] != "TREASURY-01" {
		fmt.Fprintf(stderr, "federation-canary-inspect FAILED DecodePayload(Insert): err=%v ev=%+v\n", err, ev)
		return 1
	}

	primStd, err := sqlite.Open(":memory:")
	if err != nil {
		fmt.Fprintf(stderr, "federation-canary-inspect FAILED sqlite primary open: %v\n", err)
		return 1
	}
	defer primStd.Close()
	repStd, err := sqlite.Open(":memory:")
	if err != nil {
		fmt.Fprintf(stderr, "federation-canary-inspect FAILED sqlite replica open: %v\n", err)
		return 1
	}
	defer repStd.Close()
	for _, h := range []*rawsql.DB{} {
		_ = h
	}
	primDB, _ := rawsql.OpenDB(primStd, rawsql.SQLite)
	repDB, _ := rawsql.OpenDB(repStd, rawsql.SQLite)
	_, _ = primDB.Exec(ctx, "CREATE TABLE items (id INTEGER PRIMARY KEY, label TEXT)")
	_, _ = repDB.Exec(ctx, "CREATE TABLE items (id INTEGER PRIMARY KEY, label TEXT)")
	_, _ = primDB.Exec(ctx, "INSERT INTO items (id, label) VALUES (1, 'fresh-on-primary')")
	_, _ = repDB.Exec(ctx, "INSERT INTO items (id, label) VALUES (1, 'stale-on-replica')")

	rr, err := rawsql.NewReplicaRouter(rawsql.ReplicaRouterConfig{
		Primary:  primDB,
		Replicas: []rawsql.ReplicaEndpoint{{Name: "r1", DB: repDB, Weight: 1, AppliedLSN: 5}},
	})
	if err != nil {
		fmt.Fprintf(stderr, "federation-canary-inspect FAILED NewReplicaRouter: %v\n", err)
		return 1
	}
	tok := rr.AdvancePrimaryToken()
	rows, err := rr.Query(rawsql.WithCausalToken(ctx, tok), "SELECT label FROM items WHERE id = 1")
	if err != nil {
		fmt.Fprintf(stderr, "federation-canary-inspect FAILED ReplicaRouter.Query: %v\n", err)
		return 1
	}
	var label string
	if rows.Next() {
		_ = rows.Scan(&label)
	}
	_ = rows.Close()
	if label != "fresh-on-primary" {
		fmt.Fprintf(stderr, "federation-canary-inspect FAILED causal read-your-writes: got %q\n", label)
		return 1
	}

	// 2. IAM v0.2.0: OpenID Federation 1.0 Trust Chain + OAuth 2.0 Client Attestation
	taPub, taPriv, _ := ed25519.GenerateKey(rand.Reader)
	leafPub, leafPriv, _ := ed25519.GenerateKey(rand.Reader)
	taJWK, _ := iam.NewFederationJWKFromEd25519("ta-1", taPub)
	leafJWK, _ := iam.NewFederationJWKFromEd25519("leaf-1", leafPub)
	taCfg, _ := iam.SignEntityStatement(iam.EntityStatementClaims{
		Iss:  "https://ta.example.org",
		Sub:  "https://ta.example.org",
		Iat:  now.Unix(),
		Exp:  now.Add(time.Hour).Unix(),
		JWKS: iam.FederationJWKS{Keys: []iam.FederationJWK{taJWK}},
	}, "ta-1", taPriv)
	subStmt, _ := iam.SignEntityStatement(iam.EntityStatementClaims{
		Iss:  "https://ta.example.org",
		Sub:  "https://rp.example.org",
		Iat:  now.Unix(),
		Exp:  now.Add(time.Hour).Unix(),
		JWKS: iam.FederationJWKS{Keys: []iam.FederationJWK{leafJWK}},
		MetadataPolicy: iam.MetadataPolicy{
			"openid_relying_party": {
				"grant_types": {SubsetOf: []any{"authorization_code", "refresh_token"}, Essential: iam.BoolPtr(true)},
			},
		},
	}, "ta-1", taPriv)
	leafCfg, _ := iam.SignEntityStatement(iam.EntityStatementClaims{
		Iss:            "https://rp.example.org",
		Sub:            "https://rp.example.org",
		Iat:            now.Unix(),
		Exp:            now.Add(time.Hour).Unix(),
		JWKS:           iam.FederationJWKS{Keys: []iam.FederationJWK{leafJWK}},
		AuthorityHints: []string{"https://ta.example.org"},
		Metadata: map[string]map[string]any{
			"openid_relying_party": {
				"grant_types": []any{"authorization_code"},
			},
		},
	}, "leaf-1", leafPriv)
	verifiedChain, err := iam.VerifyTrustChain([]string{leafCfg, subStmt, taCfg}, "https://ta.example.org", iam.FederationJWKS{Keys: []iam.FederationJWK{taJWK}}, now)
	if err != nil {
		fmt.Fprintf(stderr, "federation-canary-inspect FAILED VerifyTrustChain: %v\n", err)
		return 1
	}

	// 3. Access v0.3.0: Caveated Zanzibar + LeopardGroupIndex + LookupResources
	acc := access.DefaultEngine()
	if err := acc.RegisterCaveat(access.CaveatDefinition{
		Name: "ip_guard",
		ParamTypes: map[string]access.CaveatParamType{
			"client_ip":    access.CaveatParamString,
			"allowed_cidr": access.CaveatParamIPCIDR,
		},
		Expression: "client_ip ip_in_cidr allowed_cidr",
	}); err != nil {
		fmt.Fprintf(stderr, "federation-canary-inspect FAILED RegisterCaveat: %v\n", err)
		return 1
	}
	_ = acc.Transact(ctx, func(tx *access.MutationTx) error {
		return tx.WriteTuple(access.RelationshipTuple{
			TenantID:      "acme",
			ResourceType:  "doc",
			ResourceID:    "spec-1",
			Relation:      "viewer",
			SubjectType:   "user",
			SubjectID:     "alice",
			CaveatName:    "ip_guard",
			CaveatContext: map[string]any{"allowed_cidr": "10.20.0.0/16"},
		})
	})
	page, err := acc.LookupResources(ctx, access.LookupResourcesRequest{
		TenantID:     "acme",
		Subject:      access.Subject{ID: "alice", TenantID: "acme"},
		Action:       "viewer",
		ResourceType: "doc",
		Context:      map[string]any{"client_ip": "10.20.1.9"},
	})
	if err != nil || len(page.ResourceIDs) != 1 || page.ResourceIDs[0] != "spec-1" {
		fmt.Fprintf(stderr, "federation-canary-inspect FAILED LookupResources: err=%v page=%+v\n", err, page)
		return 1
	}

	// 4. Deploy v0.7.0 + Unified v0.12.0 + Queue v0.3.0
	canaryCtrl, err := deploy.NewTrafficSplitCanaryController(deploy.DefaultMultiWindowBurnRatePolicy(), func() time.Time { return now })
	if err != nil {
		fmt.Fprintf(stderr, "federation-canary-inspect FAILED NewTrafficSplitCanaryController: %v\n", err)
		return 1
	}
	for i := 0; i < 60; i++ {
		canaryCtrl.RecordOutcome(deploy.CohortBaseline, false, 4*time.Millisecond)
		canaryCtrl.RecordOutcome(deploy.CohortCanary, i%2 == 0, 12*time.Millisecond)
	}
	burnDec, err := canaryCtrl.Evaluate()
	if err != nil || canaryCtrl.State() != deploy.CanarySplitStateRolledBackFastBurn || canaryCtrl.CanaryWeightBps() != 0 {
		fmt.Fprintf(stderr, "federation-canary-inspect FAILED Canary FastBurn rollback: err=%v state=%s dec=%+v\n", err, canaryCtrl.State(), burnDec)
		return 1
	}

	codel := unified.NewCoDelLifoAdmissionController(unified.DefaultCoDelLifoConfig())
	relFn, err := codel.Acquire(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "federation-canary-inspect FAILED CoDel Acquire: %v\n", err)
		return 1
	}
	relFn()

	q, err := queue.New(queue.Options{})
	if err != nil {
		fmt.Fprintf(stderr, "federation-canary-inspect FAILED queue.New: %v\n", err)
		return 1
	}
	defer func() { _ = q.Shutdown(ctx) }()
	dagJobs, err := q.EnqueueDAG(ctx, []queue.DAGNodeSpec{
		{NodeKey: "extract", Job: queue.Job{Type: "etl.extract", Queue: "etl"}},
		{NodeKey: "load", Job: queue.Job{Type: "etl.load", Queue: "etl"}, DependsOn: []string{"extract"}},
	})
	if err != nil || len(dagJobs) != 2 || !dagJobs[1].BlockedByDependencies {
		fmt.Fprintf(stderr, "federation-canary-inspect FAILED EnqueueDAG: err=%v jobs=%+v\n", err, dagJobs)
		return 1
	}

	report := map[string]any{
		"status":                    "ok",
		"sql_version":               "v0.4.0",
		"sql_causal_token":          tok,
		"iam_version":               "v0.2.0",
		"federation_subject":        verifiedChain.Subject,
		"access_version":            "v0.3.0",
		"caveated_lookup_resources": page.ResourceIDs,
		"deploy_version":            "v" + deploy.Version,
		"canary_rollback_state":     string(canaryCtrl.State()),
		"unified_version":           "v" + unified.Version,
		"codel_admitted":            codel.Snapshot().AdmittedTotal,
		"queue_version":             "v" + queue.Version,
		"dag_nodes":                 len(dagJobs),
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
		return 0
	}
	fmt.Fprintf(stdout, "[OK] federation-canary-inspect self-test PASSED: sql=v0.4.0 iam=v0.2.0 access=v0.3.0 deploy=v%s unified=v%s queue=v%s\n",
		deploy.Version, unified.Version, queue.Version)
	return 0
}
