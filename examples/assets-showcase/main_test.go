package main

import (
	"strings"
	"testing"
)

func TestAssetsShowcaseEndToEnd(t *testing.T) {
	report, err := RunShowcase(t.TempDir())
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if report.ReleaseV1ID == "" || report.ReleaseV2ID == "" || report.ReleaseV1ID == report.ReleaseV2ID {
		t.Fatalf("expected distinct ReleaseV1ID (%q) and ReleaseV2ID (%q)", report.ReleaseV1ID, report.ReleaseV2ID)
	}
	if report.RolledBackID != report.ReleaseV1ID {
		t.Fatalf("expected RolledBackID %q, got %q", report.ReleaseV1ID, report.RolledBackID)
	}
	if !strings.HasPrefix(report.AppJSIntegrity, "sha256-") {
		t.Fatalf("expected sha256 SRI digest, got %q", report.AppJSIntegrity)
	}
	if !report.DecodedGzipMatches || !report.Status304Verified || !report.Status206Verified || !report.OldHTMLStillWorks {
		t.Fatalf("showcase verification flags failed: %+v", report)
	}
	if !strings.Contains(report.RenderedHTML, report.AppJSV1URL) || !strings.Contains(report.RenderedHTML, report.AppJSIntegrity) {
		t.Fatalf("rendered HTML missing fingerprinted URL or SRI:\n%s", report.RenderedHTML)
	}
}
