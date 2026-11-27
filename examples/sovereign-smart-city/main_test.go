package main

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSmartCityAuditAndHTTP(t *testing.T) {
	eng := NewSmartCityEngine()
	rep, err := eng.RunAudit()
	if err != nil {
		t.Fatalf("RunAudit: %v", err)
	}
	if rep.IntersectionGrainVehicles != 60 || rep.SupervisorRestarts < 1 {
		t.Fatalf("unexpected actor grain or supervision metrics: %+v", rep)
	}
	if rep.STMConservedDistrictMW != 800 || rep.STMBatteryFallbackMW != 200 {
		t.Fatalf("unexpected STM microgrid metrics: %+v", rep)
	}
	if rep.CorridorVincentyMeters < 2500 || rep.AmbulanceRTreeRadiusHits != 2 || len(rep.EmergencyGeofenceTransitions) != 2 {
		t.Fatalf("unexpected geo R-Tree or geofence metrics: %+v", rep)
	}
	if math.Abs(rep.AlphaMinerDispatchFitness-1.0) > 1e-6 || rep.PrimaryDispatchBottleneck == "" {
		t.Fatalf("unexpected process mining metrics: %+v", rep)
	}
	if rep.HLLUniqueCommuterVehicles < 500 || math.Abs(rep.TSDBInductiveLoopRatePerSec-18.0) > 1e-6 {
		t.Fatalf("unexpected sketch or TSDB metrics: %+v", rep)
	}

	h := eng.NewHTTPHandler()

	reqDash := httptest.NewRequest(http.MethodGet, "/", nil)
	recDash := httptest.NewRecorder()
	h.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK || !strings.Contains(recDash.Body.String(), "Smart-City Digital Twin") {
		t.Fatalf("unexpected dashboard response: %d", recDash.Code)
	}

	reqAudit := httptest.NewRequest(http.MethodGet, "/api/smartcity/audit", nil)
	recAudit := httptest.NewRecorder()
	h.ServeHTTP(recAudit, reqAudit)
	if recAudit.Code != http.StatusOK {
		t.Fatalf("audit status: %d", recAudit.Code)
	}
	var decoded SmartCityAuditReport
	if err := json.Unmarshal(recAudit.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode audit: %v", err)
	}
	if decoded.CityTwinID != eng.CityTwinID {
		t.Fatalf("city twin id mismatch: %s", decoded.CityTwinID)
	}

	reqDisp := httptest.NewRequest(http.MethodPost, "/api/smartcity/dispatch", bytes.NewBufferString(`{"unit_id":"ambulance-medic-01","lat":37.7560,"lon":-122.4055}`))
	recDisp := httptest.NewRecorder()
	h.ServeHTTP(recDisp, reqDisp)
	if recDisp.Code != http.StatusOK || !strings.Contains(recDisp.Body.String(), `"green_wave_preempted":true`) {
		t.Fatalf("unexpected dispatch response: %d %s", recDisp.Code, recDisp.Body.String())
	}
}
