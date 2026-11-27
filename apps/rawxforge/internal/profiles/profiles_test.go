package profiles_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	"github.com/ericsonweah/rawgo/primitives/deploy"
)

func TestCatalogCompletenessCommandValidationAndArchiveSafety(t *testing.T) {
	cat := profiles.Catalog()
	if len(cat) != 8 {
		t.Fatalf("expected 8 First Principle Lab framework profiles, got %d", len(cat))
	}
	for _, fw := range domain.AllFrameworks() {
		c, err := profiles.ResolveByFramework(fw)
		if err != nil {
			t.Fatalf("ResolveByFramework(%s): %v", fw, err)
		}
		if err := c.BaseProfile.Validate(); err != nil {
			t.Fatalf("BaseProfile.Validate(%s): %v", fw, err)
		}
	}

	if _, err := profiles.ResolveByFramework("django"); !errors.Is(err, profiles.ErrUnsupportedFramework) {
		t.Fatalf("expected ErrUnsupportedFramework for django, got %v", err)
	}

	for _, badCmd := range [][]string{
		{""},
		{"../bin/evil"},
		{"node", "app.js;id"},
		{"node", "$(whoami)"},
		{"node", "a|b"},
		{"node", "a>b"},
	} {
		if err := profiles.ValidateCommandTokens(badCmd); !errors.Is(err, profiles.ErrUnsafeCommandFragment) {
			t.Fatalf("expected ErrUnsafeCommandFragment for %v, got %v", badCmd, err)
		}
	}

	// Untrusted hostile tier fails closed when HostCapabilities lack verified Linux OCI/KVM isolation
	if _, err := profiles.ValidateServiceProfile(domain.Service{
		Framework: domain.FrameworkNexosJS,
		TrustTier: domain.TrustTierUntrustedHostile,
	}, deploy.HostCapabilities{}); !errors.Is(err, profiles.ErrUntrustedIsolationRequired) {
		t.Fatalf("expected ErrUntrustedIsolationRequired on darwin host capabilities, got %v", err)
	}

	// Deterministic tar.gz round-trip + SHA-256 mismatch + hardlink/FIFO rejection
	files := map[string][]byte{
		"bin/run.sh":   []byte("#!/bin/sh\necho ok\n"),
		"app/index.js": []byte("export default 1;\n"),
	}
	tar1, sha1, err := profiles.CreateDeterministicTarGz(files)
	if err != nil {
		t.Fatalf("CreateDeterministicTarGz 1: %v", err)
	}
	tar2, sha2, err := profiles.CreateDeterministicTarGz(files)
	if err != nil || sha1 != sha2 || !bytes.Equal(tar1, tar2) {
		t.Fatalf("expected byte-identical deterministic archive digests (%s vs %s)", sha1, sha2)
	}

	if _, err := profiles.ExtractVerifiedTarGz(tar1, "0000", filepath.Join(t.TempDir(), "tampered")); !errors.Is(err, deploy.ErrDigestMismatch) {
		t.Fatalf("expected SHA-256 mismatch to fail with deploy.ErrDigestMismatch, got %v", err)
	}

	for _, hdr := range []*tar.Header{
		{Name: "/abs/escape", Typeflag: tar.TypeReg, Size: 2, Mode: 0o644},
		{Name: "hardlink", Typeflag: tar.TypeLink, Linkname: "/etc/hosts", Mode: 0o644},
		{Name: "fifo", Typeflag: tar.TypeFifo, Mode: 0o644},
	} {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		_ = tw.WriteHeader(hdr)
		if hdr.Typeflag == tar.TypeReg {
			_, _ = tw.Write([]byte("hi"))
		}
		_ = tw.Close()
		_ = gz.Close()
		if _, err := profiles.ExtractVerifiedTarGz(buf.Bytes(), "", filepath.Join(t.TempDir(), "bad")); !errors.Is(err, profiles.ErrArchiveUnsafe) {
			t.Fatalf("expected ErrArchiveUnsafe for header %+v, got %v", hdr, err)
		}
	}

	// Verify ExecuteIsolatedBuild keeps runtime_binary portable and scrubs ExtraEnv secrets from build logs
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src")
	_ = os.MkdirAll(srcDir, 0o700)
	_ = os.WriteFile(filepath.Join(srcDir, "server.mjs"), []byte("console.log('ok');\n"), 0o640)
	_ = os.WriteFile(filepath.Join(srcDir, "build.sh"), []byte("#!/bin/sh\necho \"token=$BUILD_SECRET_TOKEN\"\n"), 0o750)
	ls, err := deploy.NewLayerStore(filepath.Join(tmp, "layers"))
	if err != nil {
		t.Fatalf("NewLayerStore: %v", err)
	}
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	hostRep := profiles.DiscoverHostEnvironment(context.Background(), "../../../..")
	res, err := profiles.ExecuteIsolatedBuild(context.Background(), profiles.BuildInput{
		OrgID:     "org_1",
		ProjectID: "prj_1",
		Service: domain.Service{
			ServiceID:            "svc_1",
			Framework:            domain.FrameworkRawNode,
			CompositionMode:      "standalone",
			BuildCommandOverride: []string{"sh", "build.sh"},
		},
		SourceDir:  srcDir,
		TargetOS:   "linux",
		TargetArch: "amd64",
		ExtraEnv:   map[string]string{"BUILD_SECRET_TOKEN": "super_secret_build_token_999"},
		LayerStore: ls,
		SigningKey: priv,
		HostReport: hostRep,
	})
	if err != nil {
		t.Fatalf("ExecuteIsolatedBuild: %v", err)
	}
	if got := res.Artifact.ProfileSnapshot.Metadata["runtime_binary"]; got != "node" {
		t.Fatalf("expected portable runtime_binary='node', got %q", got)
	}
	joinedLogs := strings.Join(res.BuildLogs, "\n")
	if strings.Contains(joinedLogs, "super_secret_build_token_999") || !strings.Contains(joinedLogs, "[REDACTED]") {
		t.Fatalf("expected build secret to be scrubbed from BuildLogs, got: %s", joinedLogs)
	}
}
