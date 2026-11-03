package rawmongo

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWireOpMsgAndCompressionRoundTrip(t *testing.T) {
	bodyBytes, err := Marshal(D{
		{Key: "insert", Value: "orders"},
		{Key: "ordered", Value: true},
		{Key: "$db", Value: "shop"},
	})
	if err != nil {
		t.Fatal(err)
	}
	doc1, _ := Marshal(D{{Key: "sku", Value: "A-100"}, {Key: "qty", Value: int32(2)}})
	doc2, _ := Marshal(D{{Key: "sku", Value: "B-200"}, {Key: "qty", Value: int32(5)}})

	pkt := &OpMsgPacket{
		Body: Raw(bodyBytes),
		Sequences: []DocumentSequence{
			{
				Identifier: "documents",
				Documents:  []Raw{Raw(doc1), Raw(doc2)},
			},
		},
		HasChecksum: true,
	}

	frame, err := pkt.Encode(42, 0)
	if err != nil {
		t.Fatalf("OpMsgPacket.Encode: %v", err)
	}

	hdr, decoded, err := DecodeWireFrame(frame, DefaultMaxMessageSizeBytes)
	if err != nil {
		t.Fatalf("DecodeWireFrame: %v", err)
	}
	if hdr.RequestID != 42 || hdr.OpCode != OpMsg {
		t.Fatalf("unexpected header: %+v", hdr)
	}
	if !decoded.HasChecksum || decoded.Checksum != pkt.Checksum {
		t.Fatalf("checksum mismatch: got %x want %x", decoded.Checksum, pkt.Checksum)
	}
	if len(decoded.Sequences) != 1 || len(decoded.Sequences[0].Documents) != 2 {
		t.Fatalf("expected 1 sequence with 2 docs, got %+v", decoded.Sequences)
	}

	merged, err := decoded.AllSectionDocuments()
	if err != nil {
		t.Fatalf("AllSectionDocuments: %v", err)
	}
	docsRV, err := merged.Lookup("documents")
	if err != nil || docsRV.Type != TypeArray {
		t.Fatalf("expected merged documents array, err=%v", err)
	}

	// Tamper with a byte and verify CRC-32C checksum rejection
	tampered := make([]byte, len(frame))
	copy(tampered, frame)
	tampered[25] ^= 0xFF
	if _, _, err := DecodeWireFrame(tampered, DefaultMaxMessageSizeBytes); !errors.Is(err, ErrWireChecksumMismatch) {
		t.Fatalf("expected ErrWireChecksumMismatch on tampered frame, got %v", err)
	}

	// OP_COMPRESSED with Zlib
	zlibFrame, err := pkt.EncodeCompressed(99, 42, CompressorZlib, 6)
	if err != nil {
		t.Fatalf("EncodeCompressed zlib: %v", err)
	}
	cHdr, cPkt, err := DecodeWireFrame(zlibFrame, DefaultMaxMessageSizeBytes)
	if err != nil {
		t.Fatalf("DecodeWireFrame zlib: %v", err)
	}
	if cHdr.RequestID != 99 || cHdr.ResponseTo != 42 {
		t.Fatalf("unexpected compressed header: %+v", cHdr)
	}
	if len(cPkt.Sequences) != 1 || len(cPkt.Sequences[0].Documents) != 2 {
		t.Fatalf("compressed sequences lost: %+v", cPkt.Sequences)
	}

	// OP_COMPRESSED with Noop
	noopFrame, err := pkt.EncodeCompressed(100, 99, CompressorNoop, 0)
	if err != nil {
		t.Fatalf("EncodeCompressed noop: %v", err)
	}
	if _, _, err := DecodeWireFrame(noopFrame, DefaultMaxMessageSizeBytes); err != nil {
		t.Fatalf("DecodeWireFrame noop: %v", err)
	}
}

type mockSRVResolver struct {
	srvRecords []*net.SRV
	txtRecords []string
	srvErr     error
	txtErr     error
}

func (m *mockSRVResolver) LookupSRV(_ context.Context, _, _, _ string) (string, []*net.SRV, error) {
	return "", m.srvRecords, m.srvErr
}

func (m *mockSRVResolver) LookupTXT(_ context.Context, _ string) ([]string, error) {
	return m.txtRecords, m.txtErr
}

func TestURIAndSRVSeedlistDiscovery(t *testing.T) {
	uri := "mongodb://alice:s3cr3t%21pass@node1.example.com:27017,node2.example.com:27018/analytics?replicaSet=rsProd&readPreference=secondaryPreferred&readPreferenceTags=dc:eu,rack:1&readConcernLevel=majority&w=majority&journal=true&wtimeoutMS=2500&maxPoolSize=50&compressors=zlib,noop&authMechanism=SCRAM-SHA-256&appName=billing-svc"
	opts, err := ParseURI(uri)
	if err != nil {
		t.Fatalf("ParseURI: %v", err)
	}
	if len(opts.Hosts) != 2 || opts.DefaultDatabase != "analytics" || opts.ReplicaSet != "rsProd" {
		t.Fatalf("unexpected parsed hosts/db/rs: %+v", opts)
	}
	if opts.Credential == nil || opts.Credential.Username != "alice" || opts.Credential.Password != "s3cr3t!pass" {
		t.Fatalf("unexpected credential: %+v", opts.Credential)
	}
	if opts.ReadPreference.Mode != ReadPrefSecondaryPreferred || len(opts.ReadPreference.TagSets) != 1 {
		t.Fatalf("unexpected readPreference: %+v", opts.ReadPreference)
	}
	if opts.ReadConcern.Level != ReadConcernMajority || !opts.WriteConcern.WMajority {
		t.Fatalf("unexpected read/write concern: rc=%+v wc=%+v", opts.ReadConcern, opts.WriteConcern)
	}
	redacted := opts.RedactedURI()
	if strings.Contains(redacted, "s3cr3t") || !strings.Contains(redacted, "alice:[REDACTED]@") {
		t.Fatalf("RedactedURI leaked password: %s", redacted)
	}

	// Test mongodb+srv:// with valid parent domain and TXT options
	srvOpts, err := ParseURI("mongodb+srv://admin:pw@cluster0.mongodb.example.com/prod")
	if err != nil {
		t.Fatalf("ParseURI SRV: %v", err)
	}
	if !srvOpts.TLSEnabled {
		t.Fatal("expected mongodb+srv:// to enable TLS by default")
	}
	srvOpts.SRVResolver = &mockSRVResolver{
		srvRecords: []*net.SRV{
			{Target: "shard-00-00.mongodb.example.com.", Port: 27017},
			{Target: "shard-00-01.mongodb.example.com.", Port: 27017},
		},
		txtRecords: []string{"replicaSet=atlas-rs0&authSource=admin"},
	}
	if err := srvOpts.ResolveSRV(context.Background()); err != nil {
		t.Fatalf("ResolveSRV valid: %v", err)
	}
	if len(srvOpts.Hosts) != 2 || srvOpts.ReplicaSet != "atlas-rs0" || srvOpts.Credential.AuthSource != "admin" {
		t.Fatalf("unexpected SRV resolution state: hosts=%v rs=%s authSource=%s",
			srvOpts.Hosts, srvOpts.ReplicaSet, srvOpts.Credential.AuthSource)
	}

	// Test SRV parent-domain suffix security validation (must reject rogue cross-domain target)
	rogueOpts, _ := ParseURI("mongodb+srv://cluster0.mongodb.example.com/prod")
	rogueOpts.SRVResolver = &mockSRVResolver{
		srvRecords: []*net.SRV{
			{Target: "evil.attacker.org.", Port: 27017},
		},
	}
	if err := rogueOpts.ResolveSRV(context.Background()); !errors.Is(err, ErrSRVValidationFailed) {
		t.Fatalf("expected ErrSRVValidationFailed for cross-domain SRV target, got %v", err)
	}

	// Test SRV TXT disallowed option rejection
	badTXTOpts, _ := ParseURI("mongodb+srv://cluster0.mongodb.example.com/prod")
	badTXTOpts.SRVResolver = &mockSRVResolver{
		srvRecords: []*net.SRV{
			{Target: "node1.mongodb.example.com.", Port: 27017},
		},
		txtRecords: []string{"tlsAllowInvalidCertificates=true"},
	}
	if err := badTXTOpts.ResolveSRV(context.Background()); !errors.Is(err, ErrSRVValidationFailed) {
		t.Fatalf("expected ErrSRVValidationFailed for disallowed TXT option, got %v", err)
	}
}

func TestSASLAuthenticationAndRedaction(t *testing.T) {
	srv, err := StartMiniMongo()
	if err != nil {
		t.Fatalf("StartMiniMongo: %v", err)
	}
	defer func() { _ = srv.Close() }()

	srv.AddUser("ericson", "CorrectHorseBatteryStaple!")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Test SCRAM-SHA-256 success + verify CommandMonitor redacts SASL commands
	var mu sync.Mutex
	var startedEvents []CommandEvent
	mon := &CommandMonitor{
		Started: func(_ context.Context, evt CommandEvent) {
			mu.Lock()
			startedEvents = append(startedEvents, evt)
			mu.Unlock()
		},
	}

	scram256URI := "mongodb://ericson:CorrectHorseBatteryStaple!@" + srv.Addr() + "/appdb?directConnection=true&authMechanism=SCRAM-SHA-256"
	opts256, err := ParseURI(scram256URI)
	if err != nil {
		t.Fatal(err)
	}
	opts256.CommandMonitor = mon
	client256, err := Connect(ctx, opts256)
	if err != nil {
		t.Fatalf("Connect SCRAM-SHA-256: %v", err)
	}
	defer func() { _ = client256.Close(ctx) }()

	if _, err := client256.Database("appdb").Collection("items").InsertOne(ctx, D{{Key: "name", Value: "verified"}}); err != nil {
		t.Fatalf("InsertOne after SCRAM-SHA-256: %v", err)
	}

	mu.Lock()
	for _, ev := range startedEvents {
		if ev.CommandName == "saslStart" || ev.CommandName == "saslContinue" {
			if !ev.Redacted || strings.Contains(string(ev.Command), "CorrectHorseBatteryStaple") {
				t.Fatalf("expected sensitive command %s to be redacted in monitor, got Redacted=%v", ev.CommandName, ev.Redacted)
			}
		}
	}
	mu.Unlock()

	// 2. Test SCRAM-SHA-1 success
	scram1URI := "mongodb://ericson:CorrectHorseBatteryStaple!@" + srv.Addr() + "/appdb?directConnection=true&authMechanism=SCRAM-SHA-1"
	client1, err := Connect(ctx, scram1URI)
	if err != nil {
		t.Fatalf("Connect SCRAM-SHA-1: %v", err)
	}
	defer func() { _ = client1.Close(ctx) }()
	if err := client1.Ping(ctx); err != nil {
		t.Fatalf("Ping SCRAM-SHA-1: %v", err)
	}

	// 3. Test PLAIN success
	plainURI := "mongodb://ericson:CorrectHorseBatteryStaple!@" + srv.Addr() + "/appdb?directConnection=true&authMechanism=PLAIN"
	clientPlain, err := Connect(ctx, plainURI)
	if err != nil {
		t.Fatalf("Connect PLAIN: %v", err)
	}
	defer func() { _ = clientPlain.Close(ctx) }()

	// 4. Test wrong password failure (must return ErrAuthenticationFailed and never leak password in error string)
	badURI := "mongodb://ericson:WrongSecretPassword999@" + srv.Addr() + "/appdb?directConnection=true&authMechanism=SCRAM-SHA-256"
	_, authErr := Connect(ctx, badURI)
	if !errors.Is(authErr, ErrAuthenticationFailed) {
		t.Fatalf("expected ErrAuthenticationFailed on wrong password, got %v", authErr)
	}
	if strings.Contains(authErr.Error(), "WrongSecretPassword999") {
		t.Fatalf("AuthError leaked plaintext password: %v", authErr)
	}
}
