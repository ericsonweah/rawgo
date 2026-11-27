// Package main implements the Sovereign Zero-Trust Threat & Network Anomaly SOC,
// 256-Ary Aho-Corasick Multi-Pattern DPI, Kolmogorov LZ76/NCD Polymorphic Malware Clustering,
// PELT/BOCPD/CUSUM Traffic Changepoint & Berge Hypergraph Kill-Chain Hitting-Set Engine (Flagship #57).
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/aho"
	"github.com/ericsonweah/rawgo/primitives/changepoint"
	"github.com/ericsonweah/rawgo/primitives/hypergraph"
	"github.com/ericsonweah/rawgo/primitives/kolmogorov"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// ThreatAlertRow represents a row in the Stratosphere v0.7 LiveDataGrid for SOC alerts.
type ThreatAlertRow struct {
	AlertID    string  `json:"alert_id"`
	Detector   string  `json:"detector"`
	Confidence float64 `json:"confidence"`
	Action     string  `json:"action"`
}

// CyberChangepointReport summarizes the Aho-Corasick DPI scan, Kolmogorov NCD clustering, PELT traffic radar, and Berge hypergraph kill-chain cut.
type CyberChangepointReport struct {
	Platform              string                            `json:"platform"`
	PrimitivesCount       int                               `json:"primitives_count"`
	AhoCorasickDPI        aho.ScanSummary                   `json:"aho_corasick_dpi"`
	SecuritySignatureScan security.AhoSignatureScanReport   `json:"security_signature_scan"`
	PolymorphicLZ76       kolmogorov.LZComplexityReport     `json:"polymorphic_lz76"`
	MalwareFamilyNCD      kolmogorov.NCDReport              `json:"malware_family_ncd"`
	ExfiltrationPELT      changepoint.Analysis              `json:"exfiltration_pelt"`
	KillChainHypergraph   hypergraph.Analysis               `json:"kill_chain_hypergraph"`
	CommandPaletteMatches int                               `json:"command_palette_matches"`
	DataGridView          live.DataGridView[ThreatAlertRow] `json:"data_grid_view"`
	SparklineSVG          string                            `json:"sparkline_svg"`
	A11yAudit             live.A11yReport                   `json:"a11y_audit"`
	CSPImportMapHash      string                            `json:"csp_import_map_hash"`
	Status                string                            `json:"status"`
}

// BuildCyberChangepointReport runs the SOC multi-pattern DPI, Kolmogorov NCD, PELT exfiltration, and hypergraph hitting-set pipeline.
func BuildCyberChangepointReport() (*CyberChangepointReport, error) {
	// 1. 256-Ary Aho-Corasick Multi-Pattern Deep Packet Inspection & Longest-Leftmost Redaction
	dpiReport, err := aho.ScanMultiPattern(aho.ScanRequest{
		Patterns:          []string{"JNDI_LOOKUP", "SHELL_EXEC", "AWS_SECRET_KEY", "BEARER_JWT_EXFIL"},
		Text:              "POST /rpc payload=JNDI_LOOKUP&&SHELL_EXEC header=AWS_SECRET_KEY&&BEARER_JWT_EXFIL",
		RedactReplacement: "[QUARANTINED]",
	})
	if err != nil {
		return nil, fmt.Errorf("aho ScanMultiPattern: %w", err)
	}

	// 2. Security Signature Blocker Bridge via primitives/security
	secScan, err := security.ScanPayloadAhoCorasickSignatures(
		[]string{"../../etc/passwd", "UNION%20SELECT", "<script>"},
		"GET /admin?cmd=../../etc/passwd&sql=UNION%20SELECT%20* HTTP/1.1",
	)
	if err != nil {
		return nil, fmt.Errorf("security ScanPayloadAhoCorasickSignatures: %w", err)
	}

	// 3. Kolmogorov LZ76 Complexity & Cilibrasi-Vitányi NCD Polymorphic Malware Clustering
	sampleA := []byte("XOR_DECRYPT_STUB_v1::MOV_EAX_0x9090::SYSCALL_SOCKET_CONNECT_C2_BEACON_PAYLOAD_ALPHA")
	sampleB := []byte("XOR_DECRYPT_STUB_v2::MOV_EAX_0x9090::SYSCALL_SOCKET_CONNECT_C2_BEACON_PAYLOAD_BRAVO")
	lzRep, err := kolmogorov.ComputeLZ76Complexity(sampleA)
	if err != nil {
		return nil, fmt.Errorf("kolmogorov ComputeLZ76Complexity: %w", err)
	}
	ncdRep, err := kolmogorov.ComputeNormalizedCompressionDistance(sampleA, sampleB)
	if err != nil {
		return nil, fmt.Errorf("kolmogorov ComputeNormalizedCompressionDistance: %w", err)
	}

	// 4. PELT + Adams-MacKay BOCPD + Page's CUSUM on 24-epoch outbound DNS/HTTPS exfiltration throughput (Mbps)
	exfilSeries := []float64{
		12.0, 12.2, 11.8, 12.1, 11.9, 12.0, 12.1, 11.9,
		95.0, 95.5, 94.5, 95.2, 94.8, 95.0, 95.3, 94.7,
		15.0, 15.2, 14.8, 15.1, 14.9, 15.0, 15.1, 14.9,
	}
	exfilPELT, err := changepoint.DetectChangepoints(changepoint.Config{
		Signal:         exfilSeries,
		PenaltyBeta:    20.0,
		MinSegLen:      3,
		HazardLambda:   10.0,
		PriorScale:     1.0,
		CUSUMAllowance: 5.0,
		CUSUMThreshold: 25.0,
	})
	if err != nil {
		return nil, fmt.Errorf("changepoint DetectChangepoints: %w", err)
	}

	// 5. Berge Minimal Hypergraph Transversal over 4 Multi-Stage Kill-Chain Attack Paths (Chokepoint Nodes 0..5)
	//   Attack Path 0: {0 (Ingress-WAF), 1 (API-Pod), 2 (IAM-Role)}
	//   Attack Path 1: {1 (API-Pod), 3 (KMS-Proxy), 4 (S3-Vault)}
	//   Attack Path 2: {0 (Ingress-WAF), 3 (KMS-Proxy), 5 (DB-Primary)}
	//   Attack Path 3: {2 (IAM-Role), 4 (S3-Vault), 5 (DB-Primary)}
	killChainHyp, err := hypergraph.AnalyzeHypergraph(hypergraph.Config{
		NumVertices: 6,
		Hyperedges: [][]int{
			{0, 1, 2},
			{1, 3, 4},
			{0, 3, 5},
			{2, 4, 5},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("hypergraph AnalyzeHypergraph: %w", err)
	}

	// 6. Horizon v0.6 Cmd+K Command Palette, Stratosphere v0.7 Sparkline + LiveDataGrid & Zenith v0.4 A11y Audit
	palette := live.NewLiveCommandPalette(
		live.CommandSpec{ID: "cmd-isolate-hitting-set", Title: "Isolate Berge Minimal Hitting-Set Chokepoints", Category: "SOC Containment", Shortcut: "Mod+Shift+I", RequiredRole: "soc_admin"},
		live.CommandSpec{ID: "cmd-block-aho-dpi", Title: "Deploy Aho-Corasick DPI Redaction Rules", Category: "WAF Policy", Shortcut: "Mod+Shift+D", RequiredRole: "soc_admin"},
		live.CommandSpec{ID: "cmd-throttle-pelt", Title: "Quarantine PELT Exfiltration Regime Spike", Category: "Egress Control", Shortcut: "Mod+Shift+Q", RequiredRole: "soc_admin"},
	)
	cmdHits := palette.Search("Isolate", live.Principal{UserID: "soc-lead-01", Roles: []string{"soc_admin"}})

	pts := make([]live.ChartPoint, len(exfilSeries))
	for i, v := range exfilSeries {
		pts[i] = live.ChartPoint{Label: fmt.Sprintf("t%d", i), Value: v}
	}
	sparkSVG := string(live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "soc-exfil-sparkline",
		Title:       "Outbound Egress Exfiltration Telemetry (Mbps)",
		Description: "24-epoch egress stream with PELT changepoints at t=8 (95 Mbps burst) and t=16 (containment)",
		Width:       380,
		Height:      84,
		StrokeColor: "#ef4444",
		FillColor:   "rgba(239,68,68,0.18)",
		Points:      pts,
	}))

	rows := []ThreatAlertRow{
		{AlertID: "ALERT-AHO-DPI-01", Detector: "256-Ary Aho-Corasick Automaton", Confidence: 1.00, Action: fmt.Sprintf("REDACTED_%d_MATCHES", dpiReport.TotalMatches)},
		{AlertID: "ALERT-NCD-CLUSTER-02", Detector: "Cilibrasi-Vitanyi NCD Similarity", Confidence: 1.0 - ncdRep.NCD, Action: "CLUSTERED_SAME_FAMILY"},
		{AlertID: "ALERT-PELT-EXFIL-03", Detector: "Killick PELT + BOCPD + CUSUM", Confidence: 0.99, Action: "EGRESS_SHAPED_AT_T8"},
		{AlertID: "ALERT-BERGE-CUT-04", Detector: "Berge Minimal Hitting-Set Cut", Confidence: 1.00, Action: fmt.Sprintf("MIN_CUT_SIZE_%d", killChainHyp.MinHittingSetSize)},
	}
	grid := live.NewLiveDataGrid[ThreatAlertRow](
		"soc-alert-grid",
		"Sovereign Zero-Trust Threat & Changepoint Containment Ledger",
		rows,
		[]live.DataGridColumn[ThreatAlertRow]{
			{Key: "id", Label: "Alert ID", Render: func(r ThreatAlertRow) live.HTML { return live.HTML(r.AlertID) }, Less: func(a, b ThreatAlertRow) bool { return a.AlertID < b.AlertID }},
			{Key: "detector", Label: "Mathematical Engine", Render: func(r ThreatAlertRow) live.HTML { return live.HTML(r.Detector) }, Less: func(a, b ThreatAlertRow) bool { return a.Detector < b.Detector }},
			{Key: "conf", Label: "Confidence", Render: func(r ThreatAlertRow) live.HTML { return live.HTML(fmt.Sprintf("%.4f", r.Confidence)) }, Less: func(a, b ThreatAlertRow) bool { return a.Confidence < b.Confidence }},
			{Key: "action", Label: "Automated Action", Render: func(r ThreatAlertRow) live.HTML { return live.HTML(r.Action) }},
		},
		func(r ThreatAlertRow) string { return r.AlertID },
	)
	grid.ToggleSort("conf")
	grid.ToggleSort("conf") // descending

	gridHTML := string(grid.RenderTableHTML("sort_alert"))
	panelHTML := fmt.Sprintf(`<section aria-label="SOC Changepoint Console"><h1>Zero-Trust SOC &amp; Changepoint Radar</h1>%s%s</section>`, sparkSVG, gridHTML)
	a11yRep := live.AuditComponentHTML("soc-changepoint-console", "SOCChangepointConsole", panelHTML)

	cspHash := view.FrontendImportMapCSPHash("/_frontend")

	return &CyberChangepointReport{
		Platform:              "sovereign-cyber-changepoint",
		PrimitivesCount:       8,
		AhoCorasickDPI:        dpiReport,
		SecuritySignatureScan: secScan,
		PolymorphicLZ76:       lzRep,
		MalwareFamilyNCD:      ncdRep,
		ExfiltrationPELT:      exfilPELT,
		KillChainHypergraph:   killChainHyp,
		CommandPaletteMatches: len(cmdHits),
		DataGridView:          grid.ComputeView(),
		SparklineSVG:          sparkSVG,
		A11yAudit:             a11yRep,
		CSPImportMapHash:      cspHash,
		Status:                "SOC_AHO_NCD_PELT_HYPERGRAPH_VERIFIED",
	}, nil
}

// NewServer constructs the HTTP router for the Sovereign Cyber Changepoint SOC platform.
func NewServer() http.Handler {
	r := router.New()

	r.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","platform":"sovereign-cyber-changepoint"}`))
	}))

	r.Get("/api/cyber-changepoint/audit", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildCyberChangepointReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	}))

	r.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rep, err := BuildCyberChangepointReport()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var sb strings.Builder
		sb.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Sovereign Zero-Trust Threat & Changepoint SOC</title></head><body>")
		sb.WriteString("<h1>Sovereign 256-Ary Aho-Corasick DPI, Kolmogorov NCD, PELT Exfiltration &amp; Berge Hypergraph Kill-Chain SOC</h1>")
		sb.WriteString(fmt.Sprintf("<p>Aho Matches: <code>%d</code> | NCD Distance: <code>%.4f</code> | PELT Changepoints: <code>%v</code> | Berge Min Cut: <code>%v</code> | CSP: <code>%s</code></p>",
			rep.AhoCorasickDPI.TotalMatches, rep.MalwareFamilyNCD.NCD, rep.ExfiltrationPELT.Changepoints, rep.KillChainHypergraph.MinHittingSet, rep.CSPImportMapHash))
		sb.WriteString(rep.SparklineSVG)
		sb.WriteString("</body></html>")
		_, _ = w.Write([]byte(sb.String()))
	}))

	return r
}

func main() {
	rep, err := BuildCyberChangepointReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
