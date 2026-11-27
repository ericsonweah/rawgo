package boundary_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/boundary"
)

func TestBoundaryVerifierRealWorkspaceAndNegativeViolations(t *testing.T) {
	rep, err := boundary.VerifyAll("../../../..", "../..")
	if err != nil || !rep.OK {
		t.Fatalf("expected real workspace boundary audit to pass: rep=%+v err=%v", rep, err)
	}
	if rep.VuexyVendorFilesVerified != 21 || rep.RawGoPrimitivesChecked < 300 {
		t.Fatalf("unexpected boundary counts: %+v", rep)
	}

	// Synthetic negative check: external Go module, npm package.json, external CDN import, and uninventoried vendor asset must all flag violations
	fakeRawGo := t.TempDir()
	fakeApp := t.TempDir()
	_ = os.MkdirAll(filepath.Join(fakeRawGo, "primitives", "badprim"), 0o750)
	_ = os.WriteFile(filepath.Join(fakeRawGo, "primitives", "badprim", "go.mod"), []byte("module x\ngo 1.25\nrequire example.com/ext v1.0.0\n"), 0o640)
	_ = os.WriteFile(filepath.Join(fakeApp, "go.mod"), []byte("module y\ngo 1.25\nrequire github.com/external/pkg v1.0.0\nreplace github.com/ericsonweah/rawgo/mvc => github.com/evil/fork v1.0.0\n"), 0o640)
	_ = os.WriteFile(filepath.Join(fakeApp, "package.json"), []byte("{}"), 0o640)
	_ = os.MkdirAll(filepath.Join(fakeApp, "web", "forge"), 0o750)
	_ = os.WriteFile(filepath.Join(fakeApp, "web", "forge", "bad.css"), []byte("@import url('https://cdn.example.com/x.css');"), 0o640)
	_ = os.MkdirAll(filepath.Join(fakeApp, "web", "views"), 0o750)
	_ = os.WriteFile(filepath.Join(fakeApp, "web", "views", "bad.html"), []byte(`<script src="https://cdn.jsdelivr.net/npm/evil.js"></script>`), 0o640)
	_ = os.MkdirAll(filepath.Join(fakeApp, "web", "vendor", "vuexy"), 0o750)
	_ = os.WriteFile(filepath.Join(fakeApp, "web", "vendor", "vuexy", "NOTICE.md"), []byte("notice"), 0o640)
	_ = os.WriteFile(filepath.Join(fakeApp, "web", "vendor", "vuexy", "VENDOR_INVENTORY.json"), []byte(`{"files":[]}`), 0o640)
	_ = os.WriteFile(filepath.Join(fakeApp, "web", "vendor", "vuexy", "uninventoried-root.js"), []byte("alert(1)"), 0o640)

	badRep, err := boundary.VerifyAll(fakeRawGo, fakeApp)
	if err != nil {
		t.Fatalf("VerifyAll(synthetic): %v", err)
	}
	if badRep.OK || len(badRep.Violations) < 7 {
		t.Fatalf("expected >= 7 synthetic boundary violations to be detected, got %+v", badRep)
	}
}
