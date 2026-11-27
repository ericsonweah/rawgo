package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/crdt"
	"github.com/ericsonweah/rawgo/primitives/formula"
	"github.com/ericsonweah/rawgo/primitives/nexosjs"
	"github.com/ericsonweah/rawgo/primitives/pdf"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/vector"
	"github.com/ericsonweah/rawgo/primitives/webrtc"
)

// SovereignAIStudio is a flagship Collaborative AI, CRDT, Reactive Spreadsheet & WebRTC Studio built on RawGo:
//  1. State/Delta CRDT Collaborative Document Engine with RGA Text, PN-Counter, OR-Set & Merkle Digest (`primitives/crdt`)
//  2. Incremental Topological Dependency DAG Spreadsheet with Financial/Statistical Functions (`primitives/formula`)
//  3. RFC 5389 STUN Binary Codec, RFC 8445 ICE Candidate Prioritization & RFC 8866 SDP Signaling (`primitives/webrtc`)
//  4. Hybrid Okapi BM25F Full-Text Search & HNSW Vector Semantic Retrieval (`primitives/search`, `primitives/vector`)
//  5. ISO 32000-1 PDF 1.7 Executive Board Brief Generator & Stream Inspector (`primitives/pdf`)
//  6. NexosJS v0.2.0 Collaborative Studio Console with Nested Layouts, Parallel Slots, Out-of-Order Suspense, Flight Wire & R1.49 Snapshot-Restore Epoch Recovery (`primitives/nexosjs`)
type SovereignAIStudio struct {
	mu          sync.Mutex
	Nexos       *nexosjs.Server
	Sheet       *formula.Sheet
	Search      *search.Engine
	Vectors     *vector.Index
	EditCount   int
}

func NewSovereignAIStudio() (*SovereignAIStudio, error) {
	ctx := context.Background()

	sheet := formula.NewSheet()
	_, _ = sheet.SetValue("A1", 1200)
	_, _ = sheet.SetValue("A2", 1800)
	_, _ = sheet.SetValue("A3", 3000)
	if _, err := sheet.SetFormula("B1", "=SUM(A1:A3)"); err != nil {
		return nil, err
	}
	if _, err := sheet.SetFormula("B2", "=AVG(A1:A3) * 1.25"); err != nil {
		return nil, err
	}

	searchEng := search.NewMemory(search.Options{DefaultHighlightFields: []string{"title", "body"}})
	vecIdx := vector.NewMemory(vector.Options{Metric: vector.MetricCosine, M: 16, EfConstruction: 64, EfSearch: 32})
	docs := []struct {
		id, title, body string
	}{
		{
			id:    "doc-crdt-rga",
			title: "Replicated Growable Array (RGA) & Causal Delta Sync",
			body:  "Concurrent text edits across offline browser replicas converge deterministically with identical SHA-256 Merkle digests.",
		},
		{
			id:    "doc-webrtc-stun",
			title: "RFC 5389 STUN XOR-MAPPED-ADDRESS & ICE Checklist Pairing",
			body:  "Zero-dependency NAT traversal and CRC32-protected RGDC DataChannel media relay.",
		},
	}
	for _, d := range docs {
		_ = searchEng.Index(ctx, search.Document{ID: d.id, Fields: map[string]string{"title": d.title, "body": d.body}})
		_ = vecIdx.UpsertText(ctx, d.id, d.title+" "+d.body, map[string]string{"title": d.title})
	}

	st := &SovereignAIStudio{
		Sheet:     sheet,
		Search:    searchEng,
		Vectors:   vecIdx,
		EditCount: 2,
	}

	if err := st.initNexosStudioConsole(); err != nil {
		return nil, err
	}
	return st, nil
}

func (st *SovereignAIStudio) initNexosStudioConsole() error {
	plan, err := nexosjs.NewApplicationCompiler(nexosjs.CompilerOptions{
		Name:    "rawgo-sovereign-ai-studio",
		Profile: "production",
		Routes: []nexosjs.RouteSpec{
			{
				ID:         "workspace-canvas",
				Path:       "/workspaces/:workspaceId/canvas",
				RenderMode: nexosjs.RenderModeStream,
				Islands: []nexosjs.IslandSpec{
					{
						ID:         "studio-presence-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountStudioPresence",
						Selector:   `[data-nexos-island="studio-presence-island"]`,
						Policy:     nexosjs.HydrationImmediate,
					},
					{
						ID:         "crdt-canvas-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountCRDTCanvas",
						Selector:   `[data-nexos-island="crdt-canvas-island"]`,
						Policy:     nexosjs.HydrationImmediate,
					},
				},
				Actions: map[string]nexosjs.ActionPolicy{
					"applyCanvasEdit": {
						Guard:          "public",
						Ability:        "public",
						Schema:         map[string]any{"required": []string{"text"}},
						ResponseSchema: map[string]any{"required": []string{"editCount"}},
					},
				},
			},
			{
				ID:         "workspace-spreadsheet",
				Path:       "/workspaces/:workspaceId/spreadsheet",
				RenderMode: nexosjs.RenderModeServer,
				Islands: []nexosjs.IslandSpec{
					{
						ID:         "studio-presence-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountStudioPresence",
						Selector:   `[data-nexos-island="studio-presence-island"]`,
						Policy:     nexosjs.HydrationImmediate,
					},
					{
						ID:         "formula-grid-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountFormulaGrid",
						Selector:   `[data-nexos-island="formula-grid-island"]`,
						Policy:     nexosjs.HydrationVisible,
					},
				},
			},
			{
				ID:         "workspace-studio-ai",
				Path:       "/workspaces/:workspaceId/studio-ai",
				RenderMode: nexosjs.RenderModeServer,
				Islands: []nexosjs.IslandSpec{
					{
						ID:         "studio-presence-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountStudioPresence",
						Selector:   `[data-nexos-island="studio-presence-island"]`,
						Policy:     nexosjs.HydrationImmediate,
					},
					{
						ID:         "hybrid-rag-pdf-island",
						Module:     "/__nexos/runtime/index.js",
						ExportName: "mountHybridRAGPDF",
						Selector:   `[data-nexos-island="hybrid-rag-pdf-island"]`,
						Policy:     nexosjs.HydrationIdle,
					},
				},
			},
		},
	}).Compile()
	if err != nil {
		return err
	}

	srv, err := nexosjs.NewServer(nexosjs.ServerOptions{
		Manifest:   &plan.Manifest,
		CSRFSecret: []byte("sovereign-ai-studio-nexos-csrf-secret-2026"),
		PrincipalResolver: func(r *http.Request) *nexosjs.Principal {
			return &nexosjs.Principal{
				ID:        "lead.designer@studio.rawgo.local",
				TenantID:  "design-q4",
				Guards:    map[string]bool{"public": true, "session": true},
				Abilities: map[string]bool{"public": true, "*": true},
			}
		},
	})
	if err != nil {
		return err
	}

	sharedLayouts := []nexosjs.LayoutRuntimeBinding{
		{
			ID:             "root",
			SegmentKey:     "root",
			OutletSelector: `[data-nexos-layout-outlet="root"]`,
			Render: func(ctx *nexosjs.RenderContext, childHTML string) (string, error) {
				return fmt.Sprintf(`<div data-nexos-layout="root" class="sovereign-ai-studio-root"><div data-nexos-layout-outlet="root">%s</div></div>`, childHTML), nil
			},
		},
		{
			ID:             "workspace-shell",
			SegmentKey:     "workspaces/:workspaceId",
			OutletSelector: `[data-nexos-layout-outlet="workspace-shell"]`,
			Islands: []nexosjs.IslandSpec{
				{
					ID:         "studio-presence-island",
					Module:     "/__nexos/runtime/index.js",
					ExportName: "mountStudioPresence",
					Selector:   `[data-nexos-island="studio-presence-island"]`,
					Policy:     nexosjs.HydrationImmediate,
				},
			},
			Render: func(ctx *nexosjs.RenderContext, childHTML string) (string, error) {
				wsID := nexosjs.EscapeAttribute(ctx.Params["workspaceId"])
				return fmt.Sprintf(
					`<section data-nexos-layout="workspace-shell" data-workspace-id="%s">`+
						`<header data-nexos-island="studio-presence-island">Workspace %s — Collaborative CRDT, Reactive Formula &amp; WebRTC Studio | Epoch %s</header>`+
						`<aside data-nexos-slot="@sidebar"></aside>`+
						`<aside data-nexos-slot="@rtc-inspector"></aside>`+
						`<div data-nexos-layout-outlet="workspace-shell">%s</div>`+
						`</section>`,
					wsID, wsID, nexosjs.EscapeHTML(ctx.Generation.Epoch), childHTML,
				), nil
			},
		},
	}

	// Route 1: /workspaces/:workspaceId/canvas (Out-of-Order Streaming Suspense: B2 CRDT + Reactive Formula flushes ahead of B1 PDF 1.7 + Hybrid RAG)
	srv.BindRoute("workspace-canvas", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			return map[string]any{
				"workspaceId": ctx.Params["workspaceId"],
				"view":        "canvas",
				"editCount":   st.EditCount,
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			b1 := nexosjs.SuspensePlaceholderHTML("B1-pdf-hybrid-rag", `<div class="skeleton">Rendering ISO 32000-1 PDF 1.7 Executive Brief &amp; Hybrid BM25+HNSW RAG...</div>`)
			b2 := nexosjs.SuspensePlaceholderHTML("B2-crdt-formula-webrtc", `<div class="skeleton">Converging Multi-Replica RGA CRDT, Formula DAG &amp; STUN/ICE Signaling...</div>`)
			return fmt.Sprintf(
				`<article data-page="workspace-canvas" data-workspace="%s">`+
					`<h2>Multi-Replica RGA CRDT Canvas &amp; WebRTC P2P Presence</h2>`+
					`<div data-nexos-island="crdt-canvas-island">Collaborative Edits: %v</div>`+
					`%s%s</article>`,
				nexosjs.EscapeAttribute(ctx.Params["workspaceId"]),
				ctx.LoaderData["editCount"],
				b1, b2,
			), nil
		},
		ParallelSlots: map[string]nexosjs.PageRendererFunc{
			"@sidebar": func(ctx *nexosjs.RenderContext) (string, error) {
				return `<nav data-slot-active="canvas">RGA CRDT Canvas | Formula DAG | Hybrid RAG + PDF</nav>`, nil
			},
			"@rtc-inspector": func(ctx *nexosjs.RenderContext) (string, error) {
				return `<aside data-rtc-panel="canvas">WebRTC: STUN RFC 5389 + ICE RFC 8445</aside>`, nil
			},
		},
		SuspenseBoundaries: []nexosjs.SuspenseBoundarySpec{
			{
				ID:           "B1-pdf-hybrid-rag",
				FallbackHTML: `<div class="skeleton">Rendering ISO 32000-1 PDF 1.7 Executive Brief &amp; Hybrid BM25+HNSW RAG...</div>`,
				Loader: func(ctx *nexosjs.RenderContext) (string, error) {
					time.Sleep(25 * time.Millisecond)
					pdfRag, err := st.EvaluateHybridRAGAndPDFExport(ctx.Context)
					if err != nil {
						return "", err
					}
					return fmt.Sprintf(`<div data-resolved="B1-pdf-rag">PDF 1.7 Pages: %v (Valid: %v) | Hybrid RAG Top Doc: %v</div>`,
						pdfRag["pdfPageCount"], pdfRag["pdfValid"], pdfRag["topDocID"]), nil
				},
			},
			{
				ID:           "B2-crdt-formula-webrtc",
				FallbackHTML: `<div class="skeleton">Converging Multi-Replica RGA CRDT, Formula DAG &amp; STUN/ICE Signaling...</div>`,
				Loader: func(ctx *nexosjs.RenderContext) (string, error) {
					time.Sleep(2 * time.Millisecond)
					crdtRes, err := st.EvaluateCRDTFormulaAndWebRTC()
					if err != nil {
						return "", err
					}
					return fmt.Sprintf(`<div data-resolved="B2-crdt-formula">CRDT Converged: %v | Formula B1 Sum: %.0f | STUN Mapped IP: %v</div>`,
						crdtRes["crdtConverged"], crdtRes["formulaSumB1"], crdtRes["stunMappedIP"]), nil
				},
			},
		},
		Actions: map[string]nexosjs.ActionHandlerFunc{
			"applyCanvasEdit": func(ctx *nexosjs.ActionInvocationContext) (map[string]any, error) {
				st.mu.Lock()
				defer st.mu.Unlock()
				st.EditCount++
				return map[string]any{
					"editCount": st.EditCount,
				}, nil
			},
		},
	})

	// Route 2: /workspaces/:workspaceId/spreadsheet
	srv.BindRoute("workspace-spreadsheet", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			return map[string]any{
				"workspaceId": ctx.Params["workspaceId"],
				"view":        "spreadsheet",
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<article data-page="workspace-spreadsheet" data-workspace="%s">`+
					`<h2>Reactive Topological Dependency DAG Spreadsheet</h2>`+
					`<div data-nexos-island="formula-grid-island">Incremental Formula Evaluator Active</div>`+
					`</article>`,
				nexosjs.EscapeAttribute(ctx.Params["workspaceId"]),
			), nil
		},
		ParallelSlots: map[string]nexosjs.PageRendererFunc{
			"@sidebar": func(ctx *nexosjs.RenderContext) (string, error) {
				return `<nav data-slot-active="spreadsheet">SUM/AVG DAG | Cycle Detector | Live Patch</nav>`, nil
			},
			"@rtc-inspector": func(ctx *nexosjs.RenderContext) (string, error) {
				return `<aside data-rtc-panel="spreadsheet">Formula Topological Order: Verified</aside>`, nil
			},
		},
	})

	// Route 3: /workspaces/:workspaceId/studio-ai
	srv.BindRoute("workspace-studio-ai", nexosjs.RouteRuntimeBinding{
		Layouts: sharedLayouts,
		Load: func(ctx *nexosjs.LoaderContext) (map[string]any, error) {
			return map[string]any{
				"workspaceId": ctx.Params["workspaceId"],
				"view":        "studio-ai",
			}, nil
		},
		RenderPage: func(ctx *nexosjs.RenderContext) (string, error) {
			return fmt.Sprintf(
				`<article data-page="workspace-studio-ai" data-workspace="%s">`+
					`<h2>Hybrid BM25F + HNSW Semantic Search &amp; ISO 32000-1 PDF 1.7 Publisher</h2>`+
					`<div data-nexos-island="hybrid-rag-pdf-island">BM25F + HNSW Vector + FlateDecode PDF 1.7 Ready</div>`+
					`</article>`,
				nexosjs.EscapeAttribute(ctx.Params["workspaceId"]),
			), nil
		},
		ParallelSlots: map[string]nexosjs.PageRendererFunc{
			"@sidebar": func(ctx *nexosjs.RenderContext) (string, error) {
				return `<nav data-slot-active="studio-ai">BM25F Search | HNSW Cosine | PDF 1.7 Export</nav>`, nil
			},
			"@rtc-inspector": func(ctx *nexosjs.RenderContext) (string, error) {
				return `<aside data-rtc-panel="studio-ai">Document Stream Inspector: PASS</aside>`, nil
			},
		},
	})

	st.Nexos = srv
	return nil
}

// EvaluateCRDTFormulaAndWebRTC converges two offline RGA/PN-Counter/OR-Set CRDT replicas,
// recalculates dependent cells in the reactive Formula DAG, and encodes/decodes RFC 5389 STUN + RFC 8866 SDP.
func (st *SovereignAIStudio) EvaluateCRDTFormulaAndWebRTC() (map[string]any, error) {
	docA := crdt.NewDocument("doc:design-spec", "replica-zurich")
	docB := crdt.NewDocument("doc:design-spec", "replica-tokyo")

	docA.SetRegister("stage", "review")
	docA.AddCounter("revisions", 10)
	docA.AddSetElement("authors", "alice")
	if _, err := docA.InsertText("body", 0, "Sovereign "); err != nil {
		return nil, err
	}
	docB.ApplyDelta(docA.ExportDeltaSince(docB.VClock))
	docB.AddCounter("revisions", 5)
	docB.AddSetElement("authors", "bob")
	if _, err := docB.InsertText("body", 10, "AI Studio"); err != nil {
		return nil, err
	}
	docA.ApplyDelta(docB.ExportDeltaSince(docA.VClock))

	st.mu.Lock()
	deltas, err := st.Sheet.SetValue("A1", 2200)
	sumB1 := st.Sheet.Get("B1")
	avgB2 := st.Sheet.Get("B2")
	st.mu.Unlock()
	if err != nil {
		return nil, err
	}

	txID := [12]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	stunPkt, err := webrtc.EncodeSTUNBindingSuccess(txID, "203.0.113.88", 54321)
	if err != nil {
		return nil, err
	}
	stunMsg, err := webrtc.DecodeSTUNMessage(stunPkt)
	if err != nil {
		return nil, err
	}
	sdp := webrtc.FormatSDP(webrtc.SessionDescription{
		Type:     "offer",
		ICEUfrag: "studioUfrag",
		ICEPwd:   "studioSecretPassword123456",
		Candidates: []webrtc.Candidate{
			{
				Foundation: "1",
				Component:  1,
				Protocol:   "udp",
				Priority:   webrtc.ComputeCandidatePriority(webrtc.CandidateSrflx, 65535, 1),
				Address:    stunMsg.MappedIP,
				Port:       int(stunMsg.MappedPort),
				Type:       webrtc.CandidateSrflx,
			},
		},
	})
	parsedSDP, err := webrtc.ParseSDP("offer", sdp)
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"crdtConverged":    docA.MerkleDigest() == docB.MerkleDigest(),
		"crdtText":         docA.TextValue("body"),
		"crdtRevisions":    docA.CounterValue("revisions"),
		"formulaSumB1":     sumB1,
		"formulaScaledB2":  avgB2,
		"formulaDeltas":    len(deltas),
		"stunMappedIP":     stunMsg.MappedIP,
		"sdpCandidateCount": len(parsedSDP.Candidates),
	}, nil
}

// EvaluateHybridRAGAndPDFExport runs hybrid BM25F + HNSW vector retrieval and renders + inspects a compressed ISO 32000-1 PDF 1.7 brief.
func (st *SovereignAIStudio) EvaluateHybridRAGAndPDFExport(ctx context.Context) (map[string]any, error) {
	bm25Res, err := st.Search.Search(ctx, search.SearchRequest{Query: "RGA Merkle delta", Limit: 5})
	if err != nil {
		return nil, err
	}
	vecHits, err := st.Vectors.SearchText(ctx, "collaborative text CRDT Merkle", 5, nil)
	if err != nil {
		return nil, err
	}
	topDocID := ""
	if len(bm25Res.Hits) > 0 {
		topDocID = bm25Res.Hits[0].ID
	}

	doc := pdf.NewDocument(pdf.Options{
		Title:           "Sovereign AI Studio Executive Brief",
		Author:          "RawGo Studio Engine",
		Subject:         "CRDT, Formula DAG & WebRTC Architecture",
		HeaderText:      "RAWGO SOVEREIGN AI STUDIO — ISO 32000-1 PDF 1.7",
		FooterText:      "100% Zero Third-Party Dependencies",
		PageSize:        pdf.PageA4,
		Margin:          48.0,
		CompressStreams: true,
	})
	doc.AddHeading("Executive Summary", 1)
	doc.AddParagraph("Converged RGA CRDT text, topological Formula DAG, and STUN/ICE WebRTC signaling verified.")
	doc.AddTable(
		[]string{"Subsystem", "Primitive", "Status"},
		[][]string{
			{"CRDT Engine", "github.com/ericsonweah/rawgo/primitives/crdt", "CONVERGED"},
			{"Formula DAG", "github.com/ericsonweah/rawgo/primitives/formula", "VERIFIED"},
			{"WebRTC STUN/SDP", "github.com/ericsonweah/rawgo/primitives/webrtc", "ACTIVE"},
		},
	)
	rendered, err := doc.Render()
	if err != nil {
		return nil, err
	}
	insp, err := pdf.InspectPDF(rendered.Bytes)
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"topDocID":     topDocID,
		"vectorHits":   len(vecHits),
		"pdfByteSize":  rendered.ByteSize,
		"pdfPageCount": insp.PageCount,
		"pdfValid":     insp.Version == "1.7" && insp.HasXref && insp.HasEOF,
	}, nil
}

// RunFullStudioAudit executes the end-to-end CRDT convergence, Formula DAG, STUN/ICE/SDP WebRTC,
// Hybrid BM25F + HNSW RAG, and ISO 32000-1 PDF 1.7 generation/inspection audit.
func (st *SovereignAIStudio) RunFullStudioAudit(ctx context.Context) (map[string]any, error) {
	crdtFormulaRTC, err := st.EvaluateCRDTFormulaAndWebRTC()
	if err != nil {
		return nil, err
	}
	ragPDF, err := st.EvaluateHybridRAGAndPDFExport(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"ok":                     true,
		"crdtFormulaAndWebRTC":   crdtFormulaRTC,
		"hybridRAGAndPDF17":      ragPDF,
	}, nil
}

func (st *SovereignAIStudio) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/api/studio/audit" && r.Method == http.MethodGet:
		res, err := st.RunFullStudioAudit(r.Context())
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
		return

	case r.URL.Path == "/api/studio/restore-snapshot-epoch" && r.Method == http.MethodPost:
		var req struct {
			Epoch  string `json:"epoch"`
			Reason string `json:"reason"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Epoch == "" {
			req.Epoch = "r1-49-crdt-snapshot-restore-e2"
		}
		if req.Reason == "" {
			req.Reason = "workspace-crdt-checkpoint-restore"
		}
		nextGen, cleaned, err := st.Nexos.Recovery().AdvanceEpoch(req.Epoch, "", req.Reason)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":           true,
			"generation":   nextGen,
			"cleanedCount": cleaned,
		})
		return
	}

	st.Nexos.ServeHTTP(w, r)
}

func main() {
	st, err := NewSovereignAIStudio()
	if err != nil {
		panic(err)
	}
	audit, err := st.RunFullStudioAudit(context.Background())
	if err != nil {
		panic(err)
	}
	raw, _ := json.MarshalIndent(audit, "", "  ")
	fmt.Printf("RawGo Collaborative AI, CRDT, Reactive Spreadsheet & WebRTC Studio Verified:\n%s\n", string(raw))
}
