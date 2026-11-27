package mvc_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/acme"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/storage"
)

func TestMVCACMEHTTP01RouteAndS3VerifiedBackupOperations(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	cfg, _ := config.Load(config.WithMap(map[string]string{
		"APP_NAME":   "Wave3ACMEAndS3MVC",
		"APP_SECRET": "wave3-mvc-secret-0123456789abcdef0123456789",
		"DATA_DIR":   t.TempDir(),
	}))
	app, err := mvc.New(mvc.Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	defer app.DB.Close()

	httpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer httpLn.Close()

	ca, err := acme.StartLocalTestCA(acme.LocalTestCAConfig{
		HTTP01TargetAddr: httpLn.Addr().String(),
	})
	if err != nil {
		t.Fatalf("StartLocalTestCA: %v", err)
	}
	defer ca.Close()

	mgr, err := acme.NewManager(acme.ManagerConfig{
		DirectoryURL:       ca.DirectoryURL(),
		HostPolicy:         acme.AllowDomains("mvc-acme.rawgo.test"),
		PreferredChallenge: acme.ChallengeHTTP01,
	})
	if err != nil {
		t.Fatalf("acme.NewManager: %v", err)
	}
	defer mgr.Shutdown(ctx)

	app.MountACMEHTTP01ChallengeRoute(mgr)
	httpSrv := &http.Server{Handler: app.Router}
	go func() { _ = httpSrv.Serve(httpLn) }()
	defer httpSrv.Close()

	cert, err := mgr.GetOrIssue(ctx, "mvc-acme.rawgo.test")
	if err != nil {
		t.Fatalf("mgr.GetOrIssue via MVC router HTTP-01: %v", err)
	}
	if cert.Leaf == nil || cert.Leaf.Subject.CommonName != "mvc-acme.rawgo.test" {
		t.Fatalf("unexpected cert leaf: %+v", cert.Leaf)
	}

	// Verify S3 backup operations composed on mvc.App
	s3Srv := storage.NewTestS3Server("AKIA_MVC", "SECRET_MVC_SIGV4_2026", "us-east-1")
	defer s3Srv.Close()

	s3Disk, err := storage.NewS3Disk(storage.S3Config{
		Endpoint:              s3Srv.Server.URL,
		Region:                "us-east-1",
		Bucket:                "mvc-backups",
		AccessKeyID:           "AKIA_MVC",
		SecretAccessKey:       "SECRET_MVC_SIGV4_2026",
		UseVirtualHostedStyle: true,
	})
	if err != nil {
		t.Fatalf("storage.NewS3Disk: %v", err)
	}
	app.RegisterS3VerifiedBackupOperations("s3_dr", s3Disk)

	if _, err := app.ExecuteOperation(ctx, "s3_dr.verify", map[string]any{"probe_prefix": "mvc-probes"}); err != nil {
		t.Fatalf("ExecuteOperation(s3_dr.verify): %v", err)
	}
	blob := []byte("mvc-verified-archive-bytes")
	sum := sha256.Sum256(blob)
	sumHex := hex.EncodeToString(sum[:])

	if _, err := app.ExecuteOperation(ctx, "s3_dr.replicate", map[string]any{
		"path":   "snapshots/snap-01.rfdr",
		"data":   blob,
		"sha256": sumHex,
	}); err != nil {
		t.Fatalf("ExecuteOperation(s3_dr.replicate): %v", err)
	}

	fetched, err := app.ExecuteOperation(ctx, "s3_dr.fetch_verified", map[string]any{
		"path":   "snapshots/snap-01.rfdr",
		"sha256": sumHex,
	})
	if err != nil {
		t.Fatalf("ExecuteOperation(s3_dr.fetch_verified): %v", err)
	}
	outMap, _ := fetched.(map[string]any)
	gotBytes, _ := outMap["bytes"].([]byte)
	if string(gotBytes) != string(blob) {
		t.Fatalf("unexpected fetched bytes: %q", string(gotBytes))
	}
}
