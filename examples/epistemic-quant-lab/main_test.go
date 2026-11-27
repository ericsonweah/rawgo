package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/examples/epistemic-quant-lab/standalone"
	"github.com/ericsonweah/rawgo/mvc/testkit"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/workflow"
)

func TestStandaloneZeroMVCImportsAST(t *testing.T) {
	entries, err := os.ReadDir("standalone")
	if err != nil {
		t.Fatalf("ReadDir standalone: %v", err)
	}
	fset := token.NewFileSet()
	parsedFiles := 0
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") {
			continue
		}
		parsedFiles++
		f, err := parser.ParseFile(fset, filepath.Join("standalone", ent.Name()), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("ParseFile %s: %v", ent.Name(), err)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if strings.HasPrefix(p, "github.com/ericsonweah/rawgo/mvc") {
				t.Fatalf("standalone/%s must not import mvc package %q", ent.Name(), p)
			}
			if strings.Contains(p, ".") && !strings.HasPrefix(p, "github.com/ericsonweah/rawgo/primitives/") {
				t.Fatalf("standalone/%s imported external third-party package %q", ent.Name(), p)
			}
		}
	}
	if parsedFiles == 0 {
		t.Fatal("expected at least one .go file in standalone/")
	}
}

func postJSON(t *testing.T, baseURL, path string, payload any) (*http.Response, []byte) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "RawGo-Epistemic-Quant-Lab")
	// Bootstrap the server's real CSRF cookie. The standalone server does not
	// issue one; MVC does, and requires the matching token on this mutation.
	bootstrap, err := http.Get(baseURL + "/")
	if err != nil {
		t.Fatal(err)
	}
	for _, cookie := range bootstrap.Cookies() {
		if cookie.Name == "rawgo_csrf" {
			req.AddCookie(cookie)
			req.Header.Set("X-CSRF-Token", cookie.Value)
		}
	}
	bootstrap.Body.Close()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	return resp, body
}

func assertUnifiedTCPAndUDP(t *testing.T, addr, expectedMode string) {
	t.Helper()
	// 1. Raw TCP ("EQLB PING\n") on the exact same unified port as HTTP
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatalf("TCP dial %s: %v", addr, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.WriteString(conn, "EQLB PING\n"); err != nil {
		t.Fatalf("TCP write: %v", err)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("TCP read: %v", err)
	}
	var tcpResp map[string]any
	if err := json.Unmarshal([]byte(line), &tcpResp); err != nil {
		t.Fatalf("TCP JSON unmarshal (%q): %v", line, err)
	}
	if tcpResp["ok"] != true || tcpResp["mode"] != expectedMode {
		t.Fatalf("unexpected TCP response for %s: %+v", expectedMode, tcpResp)
	}

	// 2. Raw UDP ("EQUDP:PING") on the exact same unified port as HTTP & TCP
	uConn, err := net.DialTimeout("udp", addr, 3*time.Second)
	if err != nil {
		t.Fatalf("UDP dial %s: %v", addr, err)
	}
	defer uConn.Close()
	_ = uConn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := uConn.Write([]byte("EQUDP:PING")); err != nil {
		t.Fatalf("UDP write: %v", err)
	}
	buf := make([]byte, 512)
	n, err := uConn.Read(buf)
	if err != nil {
		t.Fatalf("UDP read: %v", err)
	}
	reply := string(buf[:n])
	wantSub := fmt.Sprintf("EQUDP:OK mode=%s desk=%s cmd=PING", expectedMode, standalone.LabDeskCode)
	if !strings.Contains(reply, wantSub) {
		t.Fatalf("unexpected UDP reply %q, want substring %q", reply, wantSub)
	}
}

func TestStandaloneAndMVCFullParityOverUnifiedPort(t *testing.T) {
	ctx := context.Background()

	standSrv, err := standalone.NewLabServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewLabServer: %v", err)
	}
	if err := standSrv.Start(ctx); err != nil {
		t.Fatalf("standSrv.Start: %v", err)
	}
	defer func() { _ = standSrv.Shutdown(ctx) }()

	mvcSrv, err := NewMVCLabServer("127.0.0.1:0", t.TempDir())
	if err != nil {
		t.Fatalf("NewMVCLabServer: %v", err)
	}
	if err := mvcSrv.Start(ctx); err != nil {
		t.Fatalf("mvcSrv.Start: %v", err)
	}
	defer func() { _ = mvcSrv.Shutdown(ctx) }()

	standURL := "http://" + standSrv.Addr()
	mvcURL := "http://" + mvcSrv.Addr()

	// 1. Verify raw TCP + UDP + SSR HTML BigInt dashboard on the single unified port for BOTH modes
	assertUnifiedTCPAndUDP(t, standSrv.Addr(), "standalone")
	assertUnifiedTCPAndUDP(t, mvcSrv.Addr(), "mvc")

	for _, tc := range []struct {
		mode string
		url  string
	}{
		{"standalone", standURL},
		{"mvc", mvcURL},
	} {
		resp, err := http.Get(tc.url + "/")
		if err != nil {
			t.Fatalf("%s GET /: %v", tc.mode, err)
		}
		htmlBytes, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		htmlStr := string(htmlBytes)
		if resp.StatusCode != http.StatusOK || !strings.Contains(htmlStr, "BigInt(") || !strings.Contains(htmlStr, "1000003") {
			t.Fatalf("%s SSR HTML missing BigInt conservation check: status=%d", tc.mode, resp.StatusCode)
		}

		// CEGAR Proof-Gate fail-closed on violating allocation + missing dual_officer approval
		badResp, badBody := postJSON(t, tc.url, "/api/lab/cegar-check", standalone.CEGARCheckRequest{
			AllocationMinor: 850_000,
			ApprovalRole:    "none",
		})
		if badResp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("%s expected 422 on violating CEGAR proposal, got %d (%s)", tc.mode, badResp.StatusCode, string(badBody))
		}
		var badCEGAR standalone.CEGARCheckResponse
		if err := json.Unmarshal(badBody, &badCEGAR); err != nil {
			t.Fatalf("unmarshal badCEGAR: %v", err)
		}
		if badCEGAR.Allowed || badCEGAR.FarkasCertificate == nil || !badCEGAR.FarkasCertificate.Verified || badCEGAR.DeonticConflict == nil {
			t.Fatalf("%s expected verified Farkas + Deontic conflict certificates, got %+v", tc.mode, badCEGAR)
		}

		// CEGAR Proof-Gate clearance on formally repaired allocation + dual_officer approval
		goodResp, goodBody := postJSON(t, tc.url, "/api/lab/cegar-check", standalone.CEGARCheckRequest{
			AllocationMinor: 600_000,
			ApprovalRole:    "dual_officer",
		})
		if goodResp.StatusCode != http.StatusOK {
			t.Fatalf("%s expected 200 on repaired CEGAR proposal, got %d (%s)", tc.mode, goodResp.StatusCode, string(goodBody))
		}

		// Uncertain network fault -> StatusQuarantined -> camt.053 reconciliation -> StatusCompleted
		qResp, qBody := postJSON(t, tc.url, "/api/lab/reconcile-quarantine", standalone.ReconcileQuarantineRequest{
			RunID:      "q-http-" + tc.mode,
			Resolution: workflow.ResolutionConfirmedNotExecuted,
		})
		if qResp.StatusCode != http.StatusOK {
			t.Fatalf("%s reconcile-quarantine failed: %d (%s)", tc.mode, qResp.StatusCode, string(qBody))
		}
		var qParsed standalone.ReconcileQuarantineResponse
		if err := json.Unmarshal(qBody, &qParsed); err != nil {
			t.Fatalf("unmarshal quarantine: %v", err)
		}
		if qParsed.InitialStatus != workflow.StatusQuarantined || qParsed.ReconciledStatus != workflow.StatusCompleted {
			t.Fatalf("%s unexpected quarantine lifecycle: %+v", tc.mode, qParsed)
		}
	}

	// 2. Execute full 4-pillar cycle on BOTH standalone and MVC and assert bit-exact mathematical & int64 ledger parity!
	cyclePayload := standalone.DeskCycleRequest{
		CycleID:            "parity-cycle-777",
		Currency:           "USD",
		PortfolioMinor:     5_000_000,
		ParentOrderMinor:   1_000_003,
		WassersteinEps:     0.01,
		ConfidenceAlpha:    0.90,
		SimulateQuarantine: true,
	}
	sResp, sBody := postJSON(t, standURL, "/api/lab/execute-cycle", cyclePayload)
	mResp, mBody := postJSON(t, mvcURL, "/api/lab/execute-cycle", cyclePayload)
	if sResp.StatusCode != http.StatusOK || mResp.StatusCode != http.StatusOK {
		t.Fatalf("execute-cycle HTTP failed: standalone=%d (%s) mvc=%d (%s)",
			sResp.StatusCode, string(sBody), mResp.StatusCode, string(mBody))
	}

	var sRep, mRep standalone.DeskCycleReport
	if err := json.Unmarshal(sBody, &sRep); err != nil {
		t.Fatalf("unmarshal standalone cycle: %v", err)
	}
	if err := json.Unmarshal(mBody, &mRep); err != nil {
		t.Fatalf("unmarshal mvc cycle: %v", err)
	}

	if !sRep.AGM8PostulatesVerified || sRep.Rung3CounterfactualLossBps != 300 || !sRep.ChisholmCTDSerialVerified {
		t.Fatalf("Pillar 1 formal checks failed: %+v", sRep)
	}
	if !sRep.HyperDualHessianSymmetric || sRep.PontryaginCheckpoints != 8 || sRep.NUTSSplitRHatMax > 1.10 || !sRep.LiouvilleZeroSumVerified {
		t.Fatalf("Pillar 4 SciComp checks failed: %+v", sRep)
	}
	if !sRep.AlmgrenChrissConservationOK || sRep.AlmgrenChrissSliceSumMinor != 1_000_003 || !sRep.LedgerTrialBalanceConserved {
		t.Fatalf("Pillar 2 exact int64 ledger conservation failed: %+v", sRep)
	}
	if !sRep.GirardILLProvable || !sRep.WeakeningLeakRejected || !sRep.ContractionDoubleSpendReject || !sRep.MultipartyDeadlockFree || !sRep.QuarantineTestedAndResolved || sRep.MTLMinRobustness < 0 {
		t.Fatalf("Pillar 3 Girard linear MPST saga / MTL failed: %+v", sRep)
	}

	// Assert bit-exact standalone <-> MVC parity across deterministic mathematical & ledger outputs!
	if sRep.RequiredMarginMinor != mRep.RequiredMarginMinor ||
		sRep.ExactMarginRational != mRep.ExactMarginRational ||
		!reflect.DeepEqual(sRep.AlmgrenChrissSlicesMinor, mRep.AlmgrenChrissSlicesMinor) ||
		sRep.CashAccountBalanceMinor != mRep.CashAccountBalanceMinor ||
		sRep.MarginHoldBalanceMinor != mRep.MarginHoldBalanceMinor ||
		sRep.Rung3CounterfactualLossBps != mRep.Rung3CounterfactualLossBps ||
		sRep.PontryaginAdjointGrad0 != mRep.PontryaginAdjointGrad0 ||
		sRep.HenonHeilesMaxLyapunov != mRep.HenonHeilesMaxLyapunov ||
		sRep.MTLMinRobustness != mRep.MTLMinRobustness {
		t.Fatalf("standalone <-> MVC parity mismatch:\nstandalone=%+v\nmvc=%+v", sRep, mRep)
	}

	// 3. Execute v1.0.0 Frontier Suite (MLTT/Heyting/Galois + Wasserstein Barycenter/InfoGeo + BFT/PDR)
	//    on BOTH standalone and MVC and assert bit-exact parity!
	v100Payload := standalone.FrontierV100Request{
		RunID:                  "v100-parity-999",
		Currency:               "USD",
		BudgetCapUnits:         24,
		ProposedSpendUnits:     17,
		PortfolioNotionalMinor: 4_000_000,
	}
	svResp, svBody := postJSON(t, standURL, "/api/lab/frontier-v100", v100Payload)
	mvResp, mvBody := postJSON(t, mvcURL, "/api/lab/frontier-v100", v100Payload)
	if svResp.StatusCode != http.StatusOK || mvResp.StatusCode != http.StatusOK {
		t.Fatalf("frontier-v100 HTTP failed: standalone=%d (%s) mvc=%d (%s)",
			svResp.StatusCode, string(svBody), mvResp.StatusCode, string(mvBody))
	}
	var svRep, mvRep standalone.FrontierV100Report
	if err := json.Unmarshal(svBody, &svRep); err != nil {
		t.Fatalf("unmarshal standalone v100: %v", err)
	}
	if err := json.Unmarshal(mvBody, &mvRep); err != nil {
		t.Fatalf("unmarshal mvc v100: %v", err)
	}
	if !svRep.MLTTGirardParadoxBlocked || !svRep.MLTTConstructiveChoiceVerified || svRep.MLTTSigmaSlackWitness != 7 ||
		!svRep.HeytingIntuitionisticNonLEM || !svRep.HeytingGlivenkoVerified || !svRep.GaloisFixedPointSoundVerified ||
		!svRep.KantorovichSimplexZeroGapOK || !svRep.UnbalancedSinkhornZeroGapOK || !svRep.DebiasedSinkhornSelfZeroOK ||
		!svRep.LogBarycenterUnderflowFreeOK || !svRep.BarycenterLedgerConservedOK ||
		!svRep.SPDMidpointGeodesicVerified || !svRep.AmariPythagoreanVerified || !svRep.NaturalGradientInvarianceOK ||
		!svRep.QuorumHonestOverlapGuaranteed || !svRep.HotStuffCrossViewAgreementOK || !svRep.PDRMinimalCoreIrreducibleOK ||
		!svRep.KInductionQuorumSafeOK || len(svRep.AccountableForkCulprits) != 2 {
		t.Fatalf("v1.0.0 frontier check failed: %+v", svRep)
	}
	svRep.Mode = ""
	mvRep.Mode = ""
	if !reflect.DeepEqual(svRep, mvRep) {
		t.Fatalf("standalone <-> MVC v1.0.0 frontier parity mismatch:\nstandalone=%+v\nmvc=%+v", svRep, mvRep)
	}

	// 4. Execute v1.1.0 Frontier Wave II Suite (CCHM Cubical + SMC/Frobenius + TDA H2/Bottleneck + Viscosity HJB/Isaacs/H_inf)
	//    on BOTH standalone and MVC and assert bit-exact parity!
	v110Payload := standalone.FrontierV110Request{
		RunID:                  "v110-parity-888",
		Currency:               "USD",
		FunExtTestNat:          11,
		PortfolioNotionalMinor: 3_500_000,
	}
	s110Resp, s110Body := postJSON(t, standURL, "/api/lab/frontier-v110", v110Payload)
	m110Resp, m110Body := postJSON(t, mvcURL, "/api/lab/frontier-v110", v110Payload)
	if s110Resp.StatusCode != http.StatusOK || m110Resp.StatusCode != http.StatusOK {
		t.Fatalf("frontier-v110 HTTP failed: standalone=%d (%s) mvc=%d (%s)",
			s110Resp.StatusCode, string(s110Body), m110Resp.StatusCode, string(m110Body))
	}
	var s110Rep, m110Rep standalone.FrontierV110Report
	if err := json.Unmarshal(s110Body, &s110Rep); err != nil {
		t.Fatalf("unmarshal standalone v110: %v", err)
	}
	if err := json.Unmarshal(m110Body, &m110Rep); err != nil {
		t.Fatalf("unmarshal mvc v110: %v", err)
	}
	if !s110Rep.CubicalDeMorganNonBooleanOK || !s110Rep.CubicalFunExtCanonicOK || s110Rep.CubicalFunExtEvalNat != 11 ||
		!s110Rep.CubicalStrictSymInvolutiveOK || !s110Rep.CubicalSingletonContractibleOK || !s110Rep.CubicalKanCompPathBoundariesOK ||
		!s110Rep.CategoricalProofVerifiedOK || !s110Rep.CategoricalBoundaryPreservedOK || s110Rep.CategoricalProofSteps == 0 ||
		s110Rep.TDAOctahedronH2Betti2 != 1 || !s110Rep.TDAEulerPoincareVerifiedOK || !s110Rep.TDAStabilityBoundVerifiedOK ||
		!s110Rep.TDALedgerConservedOK || s110Rep.TDATopologicalHoldMinor <= 0 ||
		!s110Rep.ViscosityHJBRolloutReachedOK || !s110Rep.IsaacsSaddleConditionVerifiedOK || !s110Rep.IsaacsRobustDominatesNominalOK ||
		!s110Rep.HInfinityGAREResidualVerifiedOK || !s110Rep.HInfinitySaddleInequalityOK || !(s110Rep.HInfinityBoundedRealGammaStar > 0.4) {
		t.Fatalf("v1.1.0 frontier check failed: %+v", s110Rep)
	}
	s110Rep.Mode = ""
	m110Rep.Mode = ""
	if !reflect.DeepEqual(s110Rep, m110Rep) {
		t.Fatalf("standalone <-> MVC v1.1.0 frontier parity mismatch:\nstandalone=%+v\nmvc=%+v", s110Rep, m110Rep)
	}

	// 5. Execute v1.3.0 Frontier Wave III Suite (Univalence/S1 + Artemov LP/Gettier + DEC Hodge + MFG/Rough-Paths + SDP/SOS)
	//    on BOTH standalone and MVC and assert bit-exact parity!
	v130Payload := standalone.FrontierV130Request{
		RunID:                  "v130-parity-777",
		Currency:               "USD",
		PortfolioNotionalMinor: 4_000_000,
	}
	s130Resp, s130Body := postJSON(t, standURL, "/api/lab/frontier-v130", v130Payload)
	m130Resp, m130Body := postJSON(t, mvcURL, "/api/lab/frontier-v130", v130Payload)
	if s130Resp.StatusCode != http.StatusOK || m130Resp.StatusCode != http.StatusOK {
		t.Fatalf("frontier-v130 HTTP failed: standalone=%d (%s) mvc=%d (%s)",
			s130Resp.StatusCode, string(s130Body), m130Resp.StatusCode, string(m130Body))
	}
	var s130Rep, m130Rep standalone.FrontierV130Report
	if err := json.Unmarshal(s130Body, &s130Rep); err != nil {
		t.Fatalf("unmarshal standalone v130: %v", err)
	}
	if err := json.Unmarshal(m130Body, &m130Rep); err != nil {
		t.Fatalf("unmarshal mvc v130: %v", err)
	}
	if !s130Rep.AllTracksCertifiedOK ||
		!s130Rep.UnivalenceAllChecksPassed || s130Rep.UnivalenceTransportBoolNotTrue ||
		!s130Rep.LPBlocksPrematureOmniscienceOK || !s130Rep.GettierStoppedClockLocalJTBHolds || !s130Rep.GettierStoppedClockFactiveKnowsFails ||
		!s130Rep.DECCochainD1D0ExactZeroOK || s130Rep.FXBetti1 != 1 || !s130Rep.DECHodgeOrthogonalCertified ||
		!s130Rep.MFGConvergedOK || !s130Rep.MFGNashDeviationSuboptimalOK || !s130Rep.RoughPathChenAndShuffleVerifiedOK ||
		!s130Rep.SOSQuarticCertificateVerifiedOK || !s130Rep.SOSNonlinearLyapunovStableOK || !s130Rep.MotzkinNonSOSRefutedOK ||
		!s130Rep.LedgerConservationVerifiedOK || s130Rep.RequiredMarginMinor <= 0 {
		t.Fatalf("v1.3.0 frontier check failed: %+v", s130Rep)
	}
	s130Rep.Mode = ""
	m130Rep.Mode = ""
	if !reflect.DeepEqual(s130Rep, m130Rep) {
		t.Fatalf("standalone <-> MVC v1.3.0 frontier parity mismatch:\nstandalone=%+v\nmvc=%+v", s130Rep, m130Rep)
	}

	// 5b. Execute v1.4.0 Frontier Wave IV Suite (Cohesive Modal HoTT + DEL/BMS + Cellular Sheaf + JKO + Koopman + Lasserre)
	//     on BOTH standalone and MVC and assert bit-exact parity!
	v140Payload := standalone.FrontierV140Request{
		RunID:                  "v140-parity-666",
		Currency:               "USD",
		PortfolioNotionalMinor: 4_500_000,
		MuddyAgents:            4,
		MuddyCount:             3,
	}
	s140Resp, s140Body := postJSON(t, standURL, "/api/lab/frontier-v140", v140Payload)
	m140Resp, m140Body := postJSON(t, mvcURL, "/api/lab/frontier-v140", v140Payload)
	if s140Resp.StatusCode != http.StatusOK || m140Resp.StatusCode != http.StatusOK {
		t.Fatalf("frontier-v140 HTTP failed: standalone=%d (%s) mvc=%d (%s)",
			s140Resp.StatusCode, string(s140Body), m140Resp.StatusCode, string(m140Body))
	}
	var s140Rep, m140Rep standalone.FrontierV140Report
	if err := json.Unmarshal(s140Body, &s140Rep); err != nil {
		t.Fatalf("unmarshal standalone v140: %v", err)
	}
	if err := json.Unmarshal(m140Body, &m140Rep); err != nil {
		t.Fatalf("unmarshal mvc v140: %v", err)
	}
	if !s140Rep.AllTracksCertifiedOK ||
		!s140Rep.CohesiveAllChecksPassed || !s140Rep.DELAllChecksPassed ||
		s140Rep.SheafTwistedMobiusDimH1 != 1 || !(s140Rep.SheafOracleDisagreement > 0) ||
		!s140Rep.JKOFreeEnergyMonotoneOK || !s140Rep.KoopmanLQRStabilizedOK ||
		!s140Rep.LasserreFlatExtensionCertifiedOK || s140Rep.LasserreMomentRank != 2 ||
		len(s140Rep.LasserreExtractedMinimizers) != 2 || !s140Rep.LedgerConservationVerifiedOK {
		t.Fatalf("v1.4.0 frontier check failed: %+v", s140Rep)
	}
	s140Rep.Mode = ""
	m140Rep.Mode = ""
	if !reflect.DeepEqual(s140Rep, m140Rep) {
		t.Fatalf("standalone <-> MVC v1.4.0 frontier parity mismatch:\nstandalone=%+v\nmvc=%+v", s140Rep, m140Rep)
	}

	// 5c. Execute v1.5.0 Frontier Wave V & Grand Unification Suite (Real-Cohesive HoTT + PDEL + Nelson-Oppen SMT +
	//     3D Tetrahedral DEC + Log-ODE RDE / Rough Bergomi + Basel III FRTB-SBM + GKR & P-256 Solvency ZKP)
	//     on BOTH standalone and MVC and assert bit-exact parity!
	v150Payload := standalone.FrontierV150Request{
		RunID:                  "v150-parity-777",
		Currency:               "USD",
		PortfolioNotionalMinor: 5_000_000,
		HurstExponent:          0.15,
	}
	s150Resp, s150Body := postJSON(t, standURL, "/api/lab/frontier-v150", v150Payload)
	m150Resp, m150Body := postJSON(t, mvcURL, "/api/lab/frontier-v150", v150Payload)
	if s150Resp.StatusCode != http.StatusOK || m150Resp.StatusCode != http.StatusOK {
		t.Fatalf("frontier-v150 HTTP failed: standalone=%d (%s) mvc=%d (%s)",
			s150Resp.StatusCode, string(s150Body), m150Resp.StatusCode, string(m150Body))
	}
	var s150Rep, m150Rep standalone.FrontierV150Report
	if err := json.Unmarshal(s150Body, &s150Rep); err != nil {
		t.Fatalf("unmarshal standalone v150: %v", err)
	}
	if err := json.Unmarshal(m150Body, &m150Rep); err != nil {
		t.Fatalf("unmarshal mvc v150: %v", err)
	}
	if !s150Rep.AllTracksCertifiedOK ||
		!s150Rep.RealCohesiveAllChecksPassed || !s150Rep.RealCohesiveNoRetractionSepOK ||
		!s150Rep.PDELAllChecksPassed || !s150Rep.NelsonOppenUFLRACertifiedOK || !s150Rep.McCarthyArrayUFLRACertifiedOK ||
		!s150Rep.DEC3DCavityMaxwellCertifiedOK || s150Rep.DEC3DCavityBetti2 != 1 || !s150Rep.DEC3DCubeCertifiedOK ||
		!s150Rep.RDEPureLevyAreaCertifiedOK || !s150Rep.RoughBergomiDownwardSkewedOK ||
		s150Rep.FRTBTotalCapitalMinor <= 0 || !s150Rep.GKRCircuitVerifiedOK ||
		!s150Rep.SolvencyProofVerifiedOK || !s150Rep.SolvencyCustomerInclusionOK || !s150Rep.LedgerConservationVerifiedOK {
		t.Fatalf("v1.5.0 frontier check failed: %+v", s150Rep)
	}
	s150Rep.Mode = ""
	m150Rep.Mode = ""
	if !reflect.DeepEqual(s150Rep, m150Rep) {
		t.Fatalf("standalone <-> MVC v1.5.0 frontier parity mismatch:\nstandalone=%+v\nmvc=%+v", s150Rep, m150Rep)
	}

	// 5d. Execute v1.6.0 Frontier Wave VI & Grand Unification II Suite (Directed HoTT + Octagon/Buchi +
	//     Nodal DG Shock Wave + Parareal/MGRIT + FROST/SPDZ/BFV/Halo + Basel III FRTB Pillar-1):
	//     first assert MVC CSRF 403 without a CSRF token, then assert 200 + bit-exact standalone <-> MVC parity!
	csrfReq, err := http.NewRequest(http.MethodPost, mvcURL+"/api/lab/frontier-v160", strings.NewReader(`{"run_id":"csrf-v160","currency":"USD","portfolio_notional_minor":5000000}`))
	if err != nil {
		t.Fatalf("NewRequest csrf v160: %v", err)
	}
	csrfReq.Header.Set("Content-Type", "application/json")
	csrfResp, err := http.DefaultClient.Do(csrfReq)
	if err != nil {
		t.Fatalf("MVC CSRF POST /api/lab/frontier-v160: %v", err)
	}
	csrfResp.Body.Close()
	if csrfResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on MVC POST /api/lab/frontier-v160 without a CSRF token, got %d", csrfResp.StatusCode)
	}

	v160Payload := standalone.FrontierV160Request{
		RunID:                  "v160-parity-888",
		Currency:               "USD",
		PortfolioNotionalMinor: 5_000_000,
		DGOrderP:               3,
	}
	s160Resp, s160Body := postJSON(t, standURL, "/api/lab/frontier-v160", v160Payload)
	m160Resp, m160Body := postJSON(t, mvcURL, "/api/lab/frontier-v160", v160Payload)
	if s160Resp.StatusCode != http.StatusOK || m160Resp.StatusCode != http.StatusOK {
		t.Fatalf("frontier-v160 HTTP failed: standalone=%d (%s) mvc=%d (%s)",
			s160Resp.StatusCode, string(s160Body), m160Resp.StatusCode, string(m160Body))
	}
	var s160Rep, m160Rep standalone.FrontierV160Report
	if err := json.Unmarshal(s160Body, &s160Rep); err != nil {
		t.Fatalf("unmarshal standalone v160: %v", err)
	}
	if err := json.Unmarshal(m160Body, &m160Rep); err != nil {
		t.Fatalf("unmarshal mvc v160: %v", err)
	}
	if !s160Rep.AllTracksCertifiedOK ||
		!s160Rep.DirectedHoTTAllChecksPassed || !s160Rep.DirectedYonedaBijectionOK ||
		!s160Rep.OctagonConservationCertifiedOK || !s160Rep.IntervalLosesConservationOK ||
		!s160Rep.BuchiAllChecksPassed || len(s160Rep.BuchiStarvationLassoCycle) == 0 ||
		!s160Rep.DGSpectralOrderVerifiedOK || !s160Rep.DGPositivityVerifiedOK || !s160Rep.DGMassConservationOK ||
		!s160Rep.PinTFCFFasterThanParareal || !s160Rep.PinTAllMatchSerialFineOK ||
		!s160Rep.FROSTInitialSignVerifiedOK || !s160Rep.FROSTRefreshPreservedPubKeyOK || !s160Rep.FROSTRefreshedSignVerifiedOK ||
		!s160Rep.SPDZMACCheckVerifiedOK || s160Rep.SPDZHHIConcentrationBps <= 0 ||
		!s160Rep.BFVAllSIMDSlotsExactOK || s160Rep.BFVDecryptedInnerProductModT != s160Rep.BFVExpectedInnerProductModT ||
		!s160Rep.HaloAccumulatedVerifiedOK ||
		s160Rep.SBMCapitalChargeMinor <= 0 || s160Rep.DRCCapitalChargeMinor <= 0 || s160Rep.RRAOCapitalChargeMinor <= 0 ||
		s160Rep.TotalPillar1CapitalMinor != s160Rep.SBMCapitalChargeMinor+s160Rep.DRCCapitalChargeMinor+s160Rep.RRAOCapitalChargeMinor ||
		s160Rep.SeedCashMinor != 17_500_000 ||
		s160Rep.PostHoldCashMinor+s160Rep.RequiredMarginMinor != s160Rep.SeedCashMinor ||
		!s160Rep.LedgerConservationVerifiedOK {
		t.Fatalf("v1.6.0 frontier check failed: %+v", s160Rep)
	}
	s160Rep.Mode = ""
	m160Rep.Mode = ""
	if !reflect.DeepEqual(s160Rep, m160Rep) {
		t.Fatalf("standalone <-> MVC v1.6.0 frontier parity mismatch:\nstandalone=%+v\nmvc=%+v", s160Rep, m160Rep)
	}

	// 5e. Execute v1.7.0 Frontier Wave VII & Grand Unification III Suite (Homotopy Pushouts/Torus T^2/Mayer-Vietoris +
	//     Timed Automata ExtraLUPlus/301ms Witness + Conditional E-Graph DAG + Provenance/Magic Datalog +
	//     3D Yukawa FMM + Merton Jump PIDE + 6D 16^6 TT-ALS + ML-DSA-65/SLH-DSA-128f PQC + Basel III IRRBB/LCR/NSFR):
	//     first assert MVC CSRF 403 without a CSRF token, then assert 200 + bit-exact standalone <-> MVC parity!
	csrf170Req, err := http.NewRequest(http.MethodPost, mvcURL+"/api/lab/frontier-v170", strings.NewReader(`{"run_id":"csrf-v170","currency":"USD","portfolio_notional_minor":5000000}`))
	if err != nil {
		t.Fatalf("NewRequest csrf v170: %v", err)
	}
	csrf170Req.Header.Set("Content-Type", "application/json")
	csrf170Resp, err := http.DefaultClient.Do(csrf170Req)
	if err != nil {
		t.Fatalf("MVC CSRF POST /api/lab/frontier-v170: %v", err)
	}
	csrf170Resp.Body.Close()
	if csrf170Resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on MVC POST /api/lab/frontier-v170 without a CSRF token, got %d", csrf170Resp.StatusCode)
	}

	v170Payload := standalone.FrontierV170Request{
		RunID:                  "v170-parity-999",
		Currency:               "USD",
		PortfolioNotionalMinor: 5_000_000,
		YukawaKappa:            0.65,
	}
	s170Resp, s170Body := postJSON(t, standURL, "/api/lab/frontier-v170", v170Payload)
	m170Resp, m170Body := postJSON(t, mvcURL, "/api/lab/frontier-v170", v170Payload)
	if s170Resp.StatusCode != http.StatusOK || m170Resp.StatusCode != http.StatusOK {
		t.Fatalf("frontier-v170 HTTP failed: standalone=%d (%s) mvc=%d (%s)",
			s170Resp.StatusCode, string(s170Body), m170Resp.StatusCode, string(m170Body))
	}
	var s170Rep, m170Rep standalone.FrontierV170Report
	if err := json.Unmarshal(s170Body, &s170Rep); err != nil {
		t.Fatalf("unmarshal standalone v170: %v", err)
	}
	if err := json.Unmarshal(m170Body, &m170Rep); err != nil {
		t.Fatalf("unmarshal mvc v170: %v", err)
	}
	if !s170Rep.AllTracksCertifiedOK ||
		!s170Rep.HomotopyPushoutTorusSuiteOK ||
		!reflect.DeepEqual(s170Rep.MayerVietorisTorusBetti, []int{1, 2, 1}) ||
		!reflect.DeepEqual(s170Rep.MayerVietorisRP2H1Torsion, []int{2}) ||
		!(s170Rep.TimedExtraLUPlusZones < s170Rep.TimedNormalizeKZones) ||
		!s170Rep.TimedWitness301MsReplayOK ||
		!s170Rep.EGraphDAGBeatsTreeOK ||
		!s170Rep.DatalogMagicSetsExactParityOK ||
		!(s170Rep.FMM3DPotentialRelL2Err < 1e-6) ||
		!(s170Rep.MertonMaxAbsErr < 1e-4) ||
		s170Rep.TT6DDenseNodes != 16_777_216 ||
		!(s170Rep.TT6DCompressionRatio > 10_000.0) ||
		!(s170Rep.TT6DRelativeResidual < 1e-8) ||
		!s170Rep.MLDSA65VerifiedOK ||
		!s170Rep.SLHDSA128fVerifiedOK ||
		s170Rep.IRRBBNumBuckets != 19 ||
		len(s170Rep.IRRBBScenarioDeltaEVEMinor) != 6 ||
		!s170Rep.IRRBBOutlierCompliantOK ||
		!s170Rep.LCRCompliantOK ||
		!s170Rep.NSFRCompliantOK ||
		s170Rep.SeedCashMinor-s170Rep.RequiredMarginMinor != s170Rep.PostHoldCashMinor ||
		!s170Rep.LedgerConservationVerifiedOK {
		t.Fatalf("v1.7.0 frontier check failed: %+v", s170Rep)
	}
	s170Rep.Mode = ""
	m170Rep.Mode = ""
	if !reflect.DeepEqual(s170Rep, m170Rep) {
		t.Fatalf("standalone <-> MVC v1.7.0 frontier parity mismatch:\nstandalone=%+v\nmvc=%+v", s170Rep, m170Rep)
	}

	// 5f. Execute v1.8.0 Frontier Wave VIII & Grand Unification IV Suite (Synthetic Hopf Fibration / Serre Spectral Sequence +
	//     Karp-Miller / Farkas / Commoner Siphon-Trap PvP + Ruge-Stuben AMGCG / FMG2D + WENO5-Z + HLLC Sod Shock Tube +
	//     Faugere F4 Grobner Basis + Cedar ROBDD / ZDD / 2WL CDCL+DRAT + Basel III MAR50 SA-CVA / OPE25 SMA / camt.053.001.10):
	//     verify GET snapshot, CSRF-protected POST with a valid CSRF token on mvc.App, and bit-exact standalone <-> MVC parity!
	for _, tc := range []struct {
		mode string
		url  string
	}{
		{"standalone", standURL},
		{"mvc", mvcURL},
	} {
		gResp, err := http.Get(tc.url + "/api/lab/frontier-v180")
		if err != nil {
			t.Fatalf("%s GET /api/lab/frontier-v180: %v", tc.mode, err)
		}
		gBody, _ := io.ReadAll(gResp.Body)
		gResp.Body.Close()
		if gResp.StatusCode != http.StatusOK {
			t.Fatalf("%s GET /api/lab/frontier-v180 status=%d: %s", tc.mode, gResp.StatusCode, string(gBody))
		}
	}

	// Verify a valid CSRF exchange on mvc.App for POST /api/lab/frontier-v180 (with a valid CSRF token)
	exempt180Req, err := http.NewRequest(http.MethodPost, mvcURL+"/api/lab/frontier-v180", strings.NewReader(`{"run_id":"v180-csrf-exempt","currency":"USD","portfolio_notional_minor":5000000}`))
	if err != nil {
		t.Fatalf("NewRequest exempt v180: %v", err)
	}
	exempt180Req.Header.Set("Content-Type", "application/json")
	testkit.AddCSRF(t, mvcSrv.App.CSRF, exempt180Req)
	exempt180Resp, err := http.DefaultClient.Do(exempt180Req)
	if err != nil {
		t.Fatalf("MVC CSRF-protected POST /api/lab/frontier-v180: %v", err)
	}
	exempt180Body, _ := io.ReadAll(exempt180Resp.Body)
	exempt180Resp.Body.Close()
	if exempt180Resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on CSRF-protected MVC POST /api/lab/frontier-v180, got %d (%s)", exempt180Resp.StatusCode, string(exempt180Body))
	}

	v180Payload := standalone.FrontierV180Request{
		RunID:                  "v180-parity-1001",
		Currency:               "USD",
		PortfolioNotionalMinor: 5_000_000,
		ConductivityContrast:   1e4,
		SodNumCells:            160,
		SodCFL:                 0.45,
	}
	s180Resp, s180Body := postJSON(t, standURL, "/api/lab/frontier-v180", v180Payload)
	m180Resp, m180Body := postJSON(t, mvcURL, "/api/lab/frontier-v180", v180Payload)
	if s180Resp.StatusCode != http.StatusOK || m180Resp.StatusCode != http.StatusOK {
		t.Fatalf("frontier-v180 HTTP failed: standalone=%d (%s) mvc=%d (%s)",
			s180Resp.StatusCode, string(s180Body), m180Resp.StatusCode, string(m180Body))
	}
	var s180Rep, m180Rep standalone.FrontierV180Report
	if err := json.Unmarshal(s180Body, &s180Rep); err != nil {
		t.Fatalf("unmarshal standalone v180: %v", err)
	}
	if err := json.Unmarshal(m180Body, &m180Rep); err != nil {
		t.Fatalf("unmarshal mvc v180: %v", err)
	}
	if !s180Rep.AllTracksCertifiedOK ||
		s180Rep.HopfInvariant != 1 ||
		!reflect.DeepEqual(s180Rep.HopfSerreTotalBetti, []int{1, 0, 0, 1}) ||
		!reflect.DeepEqual(s180Rep.TrivialSerreTotalBetti, []int{1, 1, 1, 1}) ||
		!s180Rep.JamesStage3SplittingOK ||
		!s180Rep.PvPSettlementLive ||
		!s180Rep.SplitLockDeadlockCaughtOK ||
		s180Rep.AMGIterations <= 0 || s180Rep.AMGIterations > 8 ||
		!(s180Rep.AMGRelativeResidual < 1e-10) ||
		!(s180Rep.SodL1Rho < 0.01) ||
		!(s180Rep.SodMaxConservationDefect < 1e-11) ||
		!s180Rep.GrobnerNoArbitrageOK ||
		!s180Rep.CedarRefactorEquivalentOK ||
		!s180Rep.CedarEscalationDetectedOK ||
		s180Rep.ZDDMinimalCutSetCount == 0 ||
		!s180Rep.DRATVerified ||
		!s180Rep.Camt053Reconciled ||
		s180Rep.TotalV180CapitalHoldMinor <= 0 ||
		s180Rep.SeedCashMinor-s180Rep.TotalV180CapitalHoldMinor != s180Rep.PostHoldCashMinor ||
		!s180Rep.LedgerConservationVerifiedOK {
		t.Fatalf("v1.8.0 frontier check failed: %+v", s180Rep)
	}
	s180Rep.Mode = ""
	m180Rep.Mode = ""
	if !reflect.DeepEqual(s180Rep, m180Rep) {
		t.Fatalf("standalone <-> MVC v1.8.0 frontier parity mismatch:\nstandalone=%+v\nmvc=%+v", s180Rep, m180Rep)
	}

	// 5g. Execute v1.12.0 Frontier Wave IX & Grand Unification V Suite (Freudenthal Suspension & Cup-Product Ring +
	//     Knuth-Bendix Group/Abelian Completion + Inductive Miner & A* Alignment + Primal-Dual SDP/Corr/SOS +
	//     Knight-Ruiz-Ucar rPDHG >1000x Speedup + 2D MUSCL-HLLC Euler & Audusse SWE + Stochastic Benders + Basel III IRB/DvP):
	//     verify GET snapshot, CSRF-protected POST with a valid CSRF token on mvc.App, and bit-exact standalone <-> MVC parity!
	for _, tc := range []struct {
		mode string
		url  string
	}{
		{"standalone", standURL},
		{"mvc", mvcURL},
	} {
		gResp, err := http.Get(tc.url + "/api/lab/frontier-v1120")
		if err != nil {
			t.Fatalf("%s GET /api/lab/frontier-v1120: %v", tc.mode, err)
		}
		gBody, _ := io.ReadAll(gResp.Body)
		gResp.Body.Close()
		if gResp.StatusCode != http.StatusOK {
			t.Fatalf("%s GET /api/lab/frontier-v1120 status=%d: %s", tc.mode, gResp.StatusCode, string(gBody))
		}
	}

	exempt1120Req, err := http.NewRequest(http.MethodPost, mvcURL+"/api/lab/frontier-v1120", strings.NewReader(`{"run_id":"v1120-csrf-exempt","currency":"USD","portfolio_notional_minor":5000000,"fvm_grid_n":24,"sdp_direction":"NT"}`))
	if err != nil {
		t.Fatalf("NewRequest exempt v1120: %v", err)
	}
	exempt1120Req.Header.Set("Content-Type", "application/json")
	testkit.AddCSRF(t, mvcSrv.App.CSRF, exempt1120Req)
	exempt1120Resp, err := http.DefaultClient.Do(exempt1120Req)
	if err != nil {
		t.Fatalf("MVC CSRF-protected POST /api/lab/frontier-v1120: %v", err)
	}
	exempt1120Body, _ := io.ReadAll(exempt1120Resp.Body)
	exempt1120Resp.Body.Close()
	if exempt1120Resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on CSRF-protected MVC POST /api/lab/frontier-v1120, got %d (%s)", exempt1120Resp.StatusCode, string(exempt1120Body))
	}

	v1120Payload := standalone.FrontierV1120Request{
		RunID:                  "v1120-parity-1200",
		Currency:               "USD",
		PortfolioNotionalMinor: 5_000_000,
		FVMGridN:               32,
		SDPDirection:           "NT",
	}
	s1120Resp, s1120Body := postJSON(t, standURL, "/api/lab/frontier-v1120", v1120Payload)
	m1120Resp, m1120Body := postJSON(t, mvcURL, "/api/lab/frontier-v1120", v1120Payload)
	if s1120Resp.StatusCode != http.StatusOK || m1120Resp.StatusCode != http.StatusOK {
		t.Fatalf("frontier-v1120 HTTP failed: standalone=%d (%s) mvc=%d (%s)",
			s1120Resp.StatusCode, string(s1120Body), m1120Resp.StatusCode, string(m1120Body))
	}
	var s1120Rep, m1120Rep standalone.FrontierV1120Report
	if err := json.Unmarshal(s1120Body, &s1120Rep); err != nil {
		t.Fatalf("unmarshal standalone v1120: %v", err)
	}
	if err := json.Unmarshal(m1120Body, &m1120Rep); err != nil {
		t.Fatalf("unmarshal mvc v1120: %v", err)
	}
	if !s1120Rep.AllTracksCertifiedOK ||
		!s1120Rep.FreudenthalCupRingSuiteOK ||
		!s1120Rep.CP2VsWedgeS2S4SeparatedOK ||
		s1120Rep.CP2CupSquareCoeff != 1 ||
		s1120Rep.WedgeS2S4CupSquareCoeff != 0 ||
		!s1120Rep.KnuthBendixCertifiedOK ||
		s1120Rep.KBGroupRuleCount != 10 ||
		!s1120Rep.ProcessMiningCertifiedOK ||
		s1120Rep.PrimarySLABottleneck != "LiquidityLock" ||
		!s1120Rep.SDPCertifiedOK ||
		!s1120Rep.RPDHGCertifiedOK ||
		!(s1120Rep.RPDHGLPKKTSpeedup > 1000.0) ||
		!s1120Rep.FVM2DCertifiedOK ||
		!(s1120Rep.Euler2DMassDefect < 1e-12) ||
		!(s1120Rep.Euler2DD4SymmetryDefect < 1e-12) ||
		!(s1120Rep.SWELakeAtRestResidual < 1e-14) ||
		!s1120Rep.BendersExtensiveVerifiedOK ||
		!s1120Rep.DvPAtomicPrincipalSafeOK ||
		s1120Rep.TotalV1120CapitalHoldMinor <= 0 ||
		s1120Rep.SeedCashMinor-s1120Rep.TotalV1120CapitalHoldMinor != s1120Rep.PostHoldCashMinor ||
		!s1120Rep.LedgerConservationVerifiedOK {
		t.Fatalf("v1.12.0 frontier check failed: %+v", s1120Rep)
	}
	s1120Rep.Mode = ""
	m1120Rep.Mode = ""
	if !reflect.DeepEqual(s1120Rep, m1120Rep) {
		t.Fatalf("standalone <-> MVC v1.12.0 frontier parity mismatch:\nstandalone=%+v\nmvc=%+v", s1120Rep, m1120Rep)
	}

	// 5h. Execute v1.15.0 Frontier Wave X & Grand Unification VI Suite (Poincare Duality & Postnikov k-Invariants +
	//     Whitehead Cone Z/2Z Obstruction + Kearns-Vazirani Discrimination-Tree L* & VASS Coverability +
	//     Safeguarded AA-ADMM + Powell-Damped Filter-SQP & SOC + D2Q9 MRT Lid-Driven Cavity & Poiseuille +
	//     Basel III CRE40 SEC-IRBA + RBC25 72.5% Output Floor + Cunningham NetworkSimplex Collateral Flow):
	//     verify GET snapshot, CSRF-protected POST with a valid CSRF token on mvc.App, and bit-exact standalone <-> MVC parity!
	for _, tc := range []struct {
		mode string
		url  string
	}{
		{"standalone", standURL},
		{"mvc", mvcURL},
	} {
		gResp, err := http.Get(tc.url + "/api/lab/frontier-wave10")
		if err != nil {
			t.Fatalf("%s GET /api/lab/frontier-wave10: %v", tc.mode, err)
		}
		gBody, _ := io.ReadAll(gResp.Body)
		gResp.Body.Close()
		if gResp.StatusCode != http.StatusOK || !strings.Contains(string(gBody), `"all_certified":true`) {
			t.Fatalf("%s GET /api/lab/frontier-wave10 status=%d: %s", tc.mode, gResp.StatusCode, string(gBody))
		}
	}

	exemptWave10Req, err := http.NewRequest(http.MethodPost, mvcURL+"/api/lab/frontier-wave10", strings.NewReader(`{"run_id":"wave10-csrf-exempt","currency":"USD","portfolio_notional_minor":5000000,"cavity_lattice_size":33,"output_floor_rate":0.725}`))
	if err != nil {
		t.Fatalf("NewRequest exempt wave10: %v", err)
	}
	exemptWave10Req.Header.Set("Content-Type", "application/json")
	testkit.AddCSRF(t, mvcSrv.App.CSRF, exemptWave10Req)
	exemptWave10Resp, err := http.DefaultClient.Do(exemptWave10Req)
	if err != nil {
		t.Fatalf("MVC CSRF-protected POST /api/lab/frontier-wave10: %v", err)
	}
	exemptWave10Body, _ := io.ReadAll(exemptWave10Resp.Body)
	exemptWave10Resp.Body.Close()
	if exemptWave10Resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on CSRF-protected MVC POST /api/lab/frontier-wave10, got %d (%s)", exemptWave10Resp.StatusCode, string(exemptWave10Body))
	}

	v1150Payload := standalone.FrontierV1150Request{
		RunID:                  "v1150-parity-1500",
		Currency:               "USD",
		PortfolioNotionalMinor: 5_000_000,
		CavityLatticeSize:      33,
		OutputFloorRate:        0.725,
	}
	s1150Resp, s1150Body := postJSON(t, standURL, "/api/lab/frontier-wave10", v1150Payload)
	m1150Resp, m1150Body := postJSON(t, mvcURL, "/api/lab/frontier-wave10", v1150Payload)
	if s1150Resp.StatusCode != http.StatusOK || m1150Resp.StatusCode != http.StatusOK {
		t.Fatalf("frontier-wave10 HTTP failed: standalone=%d (%s) mvc=%d (%s)",
			s1150Resp.StatusCode, string(s1150Body), m1150Resp.StatusCode, string(m1150Body))
	}
	var s1150Rep, m1150Rep standalone.FrontierV1150Report
	if err := json.Unmarshal(s1150Body, &s1150Rep); err != nil {
		t.Fatalf("unmarshal standalone v1150: %v", err)
	}
	if err := json.Unmarshal(m1150Body, &m1150Rep); err != nil {
		t.Fatalf("unmarshal mvc v1150: %v", err)
	}
	if !s1150Rep.AllCertified || !s1150Rep.AllTracksCertifiedOK ||
		!s1150Rep.GentzenV110CertifiedOK ||
		!s1150Rep.TorusT2IntegralPoincareOK ||
		s1150Rep.KleinIntegralPoincareHolds ||
		!s1150Rep.KleinMod2PoincareHolds ||
		!s1150Rep.PostnikovNonSplitSeparatedOK ||
		!s1150Rep.WhiteheadDeg1EquivOK ||
		!s1150Rep.WhiteheadDeg2RationalOnlyOK ||
		!s1150Rep.AngluinCertifiedOK ||
		!s1150Rep.VASSCertifiedOK ||
		!s1150Rep.AAADMMCertifiedOK ||
		!(s1150Rep.AAADMMSpeedup > 2.0) ||
		!s1150Rep.SQPCertifiedOK ||
		!s1150Rep.LBMCertifiedOK ||
		!(s1150Rep.LBMCavityMassError < 1e-12) ||
		!s1150Rep.NetworkSimplexSlacknessOK ||
		!s1150Rep.SecSubordinationMonotoneOK ||
		!s1150Rep.OutputFloorBinding ||
		s1150Rep.TotalV1150CapitalHoldMinor <= 0 ||
		s1150Rep.SeedCashMinor-s1150Rep.TotalV1150CapitalHoldMinor != s1150Rep.PostHoldCashMinor ||
		!s1150Rep.LedgerConservationVerifiedOK {
		t.Fatalf("v1.15.0 frontier wave10 check failed: %+v", s1150Rep)
	}
	s1150Rep.Mode = ""
	m1150Rep.Mode = ""
	if !reflect.DeepEqual(s1150Rep, m1150Rep) {
		t.Fatalf("standalone <-> MVC v1.15.0 frontier wave10 parity mismatch:\nstandalone=%+v\nmvc=%+v", s1150Rep, m1150Rep)
	}

	// 6. Verify Interactive Visual Observatory (/lab/observatory & /api/lab/observatory-snapshot)
	//    on BOTH standalone and MVC (all 11 panels + 10 workbench tabs) plus 100/100 WCAG 2.2 AA live.AuditComponentHTML score!
	for _, tc := range []struct {
		mode string
		url  string
	}{
		{"standalone", standURL},
		{"mvc", mvcURL},
	} {
		snapResp, err := http.Get(tc.url + "/api/lab/observatory-snapshot")
		if err != nil {
			t.Fatalf("%s GET /api/lab/observatory-snapshot: %v", tc.mode, err)
		}
		snapBody, _ := io.ReadAll(snapResp.Body)
		snapResp.Body.Close()
		if snapResp.StatusCode != http.StatusOK {
			t.Fatalf("%s observatory-snapshot status=%d: %s", tc.mode, snapResp.StatusCode, string(snapBody))
		}
		var snap standalone.ObservatorySnapshot
		if err := json.Unmarshal(snapBody, &snap); err != nil {
			t.Fatalf("%s unmarshal ObservatorySnapshot: %v", tc.mode, err)
		}
		if !snap.FrontierV130.AllTracksCertifiedOK || !snap.FrontierV140.AllTracksCertifiedOK ||
			!snap.FrontierV150.AllTracksCertifiedOK || !snap.FrontierV160.AllTracksCertifiedOK ||
			!snap.FrontierV170.AllTracksCertifiedOK || !snap.FrontierV180.AllTracksCertifiedOK ||
			!snap.FrontierV1120.AllTracksCertifiedOK || !snap.FrontierV1150.AllCertified ||
			len(snap.FXEdges) != 6 || len(snap.IsaacsGrid) == 0 || len(snap.MFGXGrid) == 0 {
			t.Fatalf("%s incomplete ObservatorySnapshot: v1120=%+v v1150=%+v",
				tc.mode, snap.FrontierV1120, snap.FrontierV1150)
		}

		obsResp, err := http.Get(tc.url + "/lab/observatory")
		if err != nil {
			t.Fatalf("%s GET /lab/observatory: %v", tc.mode, err)
		}
		obsHTMLBytes, _ := io.ReadAll(obsResp.Body)
		obsResp.Body.Close()
		obsHTML := string(obsHTMLBytes)
		if obsResp.StatusCode != http.StatusOK {
			t.Fatalf("%s /lab/observatory status=%d", tc.mode, obsResp.StatusCode)
		}
		if cardCount := strings.Count(obsHTML, `class="card"`); cardCount != 11 {
			t.Fatalf("%s expected 11 observatory panel cards on /lab/observatory, got %d", tc.mode, cardCount)
		}
		for _, marker := range []string{
			"RawGo v1.15.0 — Philosophical, Topological &amp; Quantitative Visual Observatory",
			"obs-isaacs-contour-svg",
			"obs-hodge-sankey",
			"obs-proof-popover",
			"wave6-directed-dg-pint-fhe",
			"wave7-torus-timed-tt-pqc-irrbb",
			"wave8-hopf-petri-amg-wenoz-sacva",
			"wave9-freudenthal-cupring-sdp-rpdhg-fvm2d",
			"wave10-poincare-postnikov-vass-aaadmm-sqp-lbm",
			"svg-string-univalence",
			"svg-tda-hodge",
			`id="canvas-mfg-sos"`,
			"svg-sheaf-del",
			`id="canvas-jko-koopman-lasserre"`,
			"obs-v140-bigint-conservation",
			"svg-pdel-dec3d",
			`id="canvas-rde-bergomi-frtb"`,
			"obs-v150-bigint-conservation",
			"panel-wave6-heading",
			"svg-directed-buchi-octagon",
			`id="canvas-dg-mgrit-pillar1"`,
			"select-wave6-mode",
			"btn-v160-resolve",
			"obs-v160-bigint-conservation",
			"panel-wave7-heading",
			"svg-torus-timedauto",
			`id="canvas-tt6d-merton-irrbb"`,
			"select-wave7-mode",
			"btn-v170-resolve",
			"obs-v170-bigint-conservation",
			"panel-wave8-heading",
			"svg-hopf-spectral-petri",
			`id="canvas-amg-wenoz-sod"`,
			"select-wave8-contrast",
			"select-wave8-cfl",
			"select-wave8-notional",
			"select-wave8-mode",
			"btn-v180-resolve",
			"obs-v180-bigint-conservation",
			"BigInt(data.total_v180_capital_hold_minor_str)",
			"/api/lab/frontier-v180",
			`id="panel-wave9-freudenthal-cupring-sdp-fvm2d"`,
			"panel-wave9-heading",
			"svg-freudenthal-cupring-kb",
			`id="canvas-sdp-rpdhg-fvm2d"`,
			"select-wave9-grid",
			"select-wave9-sdp-dir",
			"select-wave9-notional",
			"select-wave9-mode",
			"btn-v1120-resolve",
			"obs-v1120-bigint-conservation",
			"BigInt(data.total_v1120_capital_hold_minor_str)",
			"/api/lab/frontier-v1120",
			`id="panel-wave10-poincare-vass-aaadmm-sqp-lbm"`,
			"panel-wave10-heading",
			`id="svg-poincare-postnikov-vass"`,
			`id="svg-aaadmm-sqp-convergence"`,
			`id="svg-lbm-d2q9-cavity"`,
			"select-wave10-cavity",
			"select-wave10-floor",
			"select-wave10-notional",
			"btn-wave10-resolve",
			"v1150-live-status",
			"obs-v1150-bigint-conservation",
			"BigInt(data.total_v1150_capital_hold_minor_str)",
			"/api/lab/frontier-wave10",
			"BigInt(rep.seed_cash_minor_str) - BigInt(rep.required_margin_minor_str) === BigInt(rep.post_hold_cash_minor_str)",
			"BigInt(consEl.dataset.seed)",
		} {
			if !strings.Contains(obsHTML, marker) {
				t.Fatalf("%s /lab/observatory HTML missing expected marker %q", tc.mode, marker)
			}
		}

		pageA11y := live.AuditComponentHTML("obs-page-audit-"+tc.mode, "observatory-11-panel-page", obsHTML)
		if !pageA11y.Passed || pageA11y.Score != 100 {
			t.Fatalf("%s full /lab/observatory page failed WCAG 2.2 AA audit: %+v", tc.mode, pageA11y)
		}

		comp := &standalone.ObservatoryLiveComponent{Mode: tc.mode, Snapshot: snap}
		if err := comp.Mount(ctx, nil); err != nil {
			t.Fatalf("%s ObservatoryLiveComponent.Mount: %v", tc.mode, err)
		}
		if err := comp.SelectTab(ctx, live.Params{"tab": "wave10-poincare-postnikov-vass-aaadmm-sqp-lbm"}); err != nil {
			t.Fatalf("%s ObservatoryLiveComponent.SelectTab wave10: %v", tc.mode, err)
		}
		if err := comp.StepDiagram(ctx); err != nil {
			t.Fatalf("%s ObservatoryLiveComponent.StepDiagram: %v", tc.mode, err)
		}
		liveFrag, err := comp.Render(ctx)
		if err != nil {
			t.Fatalf("%s ObservatoryLiveComponent.Render: %v", tc.mode, err)
		}
		a11yRep := live.AuditComponentHTML("obs-audit-"+tc.mode, comp.Name(), string(liveFrag))
		if !a11yRep.Passed || a11yRep.Score != 100 {
			t.Fatalf("%s ObservatoryLiveComponent failed WCAG 2.2 AA audit: %+v", tc.mode, a11yRep)
		}
	}
}

func TestModularCorePlusPartVIPacksComposition(t *testing.T) {
	app, err := NewModularCorePacksLab(t.TempDir())
	if err != nil {
		t.Fatalf("NewModularCorePacksLab: %v", err)
	}
	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	for _, path := range []string{"/_packs/scicomp/status", "/_packs/ops/status"} {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s returned %d: %s", path, rec.Code, rec.Body.String())
		}
	}
}
