package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildLDPCSatcomReport(t *testing.T) {
	rep, err := BuildLDPCSatcomReport()
	if err != nil {
		t.Fatalf("BuildLDPCSatcomReport failed: %v", err)
	}
	if rep.Platform != "sovereign-ldpc-satcom" || rep.FlagshipNumber != 126 || rep.PrimitivesCount != 8 {
		t.Fatalf("unexpected flagship metadata: %+v", rep)
	}
	if !rep.GallagerLDPCDecode.Cycle4FreeVerified || !rep.GallagerLDPCDecode.GeneratorOrthogonalityVerified ||
		!rep.GallagerLDPCDecode.ZeroSyndromeVerified || !rep.GallagerLDPCDecode.MLCosetAgreementVerified {
		t.Fatalf("Gallager LDPC decode failed: %+v", rep.GallagerLDPCDecode)
	}
	if !rep.FountainLDPCCompanionMatch {
		t.Fatalf("expected fountain.DecodeLDPCGallagerSumProduct match")
	}
	if !rep.ArithmeticEntropyCodec.LosslessRoundtripVerified || !rep.ArithmeticEntropyCodec.SubBitPerSymbolVerified {
		t.Fatalf("arithcode verification failed: %+v", rep.ArithmeticEntropyCodec)
	}
	if !rep.VoronoiCVTApertureMesh.LloydMonotonicEnergyDescentVerified || !rep.VoronoiCVTApertureMesh.PartitionAreaConservationVerified ||
		rep.VoronoiCVTApertureMesh.Sibson == nil || !rep.VoronoiCVTApertureMesh.Sibson.SibsonLinearReproductionOK {
		t.Fatalf("voronoi CVT/Sibson verification failed: %+v", rep.VoronoiCVTApertureMesh)
	}
	if !rep.GearBDFStiffKinetics.MassOrAnalyticalInvariantVerified || !rep.GearBDFStiffKinetics.NonlinearNewtonConvergedVerified {
		t.Fatalf("Gear BDF stiff kinetics failed: %+v", rep.GearBDFStiffKinetics)
	}
	if !strings.Contains(rep.VectorFieldSVG, `data-live-chart="vector-field"`) || !strings.Contains(rep.TreeInspectorHTML, `role="tree"`) {
		t.Fatalf("expected Exobase v1.0 vector field and tree inspector")
	}
	if !rep.A11yAudit.Passed || rep.A11yAudit.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit, got %+v", rep.A11yAudit)
	}
}

func TestLDPCSatcomHTTPServer(t *testing.T) {
	srv := NewServer()

	recH := httptest.NewRecorder()
	srv.ServeHTTP(recH, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recH.Code != http.StatusOK || !strings.Contains(recH.Body.String(), `"flagship":126`) {
		t.Fatalf("healthz failed: %d %s", recH.Code, recH.Body.String())
	}

	recD := httptest.NewRecorder()
	srv.ServeHTTP(recD, httptest.NewRequest(http.MethodGet, "/", nil))
	if recD.Code != http.StatusOK || !strings.Contains(recD.Body.String(), `<!DOCTYPE html>`) {
		t.Fatalf("dashboard failed: %d", recD.Code)
	}

	recA := httptest.NewRecorder()
	srv.ServeHTTP(recA, httptest.NewRequest(http.MethodGet, "/api/ldpc/audit", nil))
	if recA.Code != http.StatusOK {
		t.Fatalf("audit failed: %d", recA.Code)
	}
	var payload LDPCSatcomReport
	if err := json.Unmarshal(recA.Body.Bytes(), &payload); err != nil {
		t.Fatalf("json unmarshal: %v", err)
	}
	if payload.Status != "LDPC_FOUNTAIN_ARITHCODE_VORONOI_BDF_EXOBASE_V10_VERIFIED" {
		t.Fatalf("unexpected status: %s", payload.Status)
	}
}
