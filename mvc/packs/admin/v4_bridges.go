package admin

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"

	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	rawai "github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/i18n"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/vector"
)

const editorialVectorDim = 32

// DeterministicTextEmbed32 computes an L2-normalized 32-dimensional feature-hashed vector
// from title/body tokens and character trigrams for zero-dependency HNSW semantic similarity.
func DeterministicTextEmbed32(text string) []float32 {
	vec := make([]float32, editorialVectorDim)
	clean := strings.ToLower(strings.TrimSpace(text))
	if clean == "" {
		vec[0] = 1.0
		return vec
	}
	tokens := strings.Fields(clean)
	for _, tok := range tokens {
		tok = strings.Trim(tok, ".,;:!?()[]{}\"'`—-")
		if len(tok) < 2 {
			continue
		}
		addHashedFeature(vec, "w:"+tok, 1.5)
		runes := []rune(tok)
		for i := 0; i+3 <= len(runes); i++ {
			addHashedFeature(vec, "g:"+string(runes[i:i+3]), 0.6)
		}
	}
	var normSq float64
	for _, v := range vec {
		normSq += float64(v * v)
	}
	if normSq == 0 {
		vec[0] = 1.0
		return vec
	}
	invNorm := float32(1.0 / math.Sqrt(normSq))
	for i := range vec {
		vec[i] *= invNorm
	}
	return vec
}

func addHashedFeature(vec []float32, feat string, weight float32) {
	sum := sha256.Sum256([]byte(feat))
	bucket := int(binary.BigEndian.Uint32(sum[:4]) % uint32(len(vec)))
	sign := float32(1.0)
	if sum[4]&1 == 1 {
		sign = -1.0
	}
	vec[bucket] += sign * weight
}

// AIVectorEditorialAssistant bridges primitives/ai + primitives/vector into primitives/admin's EditorialAssistant contract.
type AIVectorEditorialAssistant struct {
	Client   *rawai.Client
	Vectors  *vector.Index
	Fallback rawadmin.EditorialAssistant
}

// NewAIVectorEditorialAssistant constructs an EditorialAssistant backed by primitives/ai and optional HNSW vector index.
func NewAIVectorEditorialAssistant(client *rawai.Client, vectors ...*vector.Index) *AIVectorEditorialAssistant {
	if client == nil {
		cli, err := rawai.NewClient(rawai.ClientConfig{
			Providers:       []rawai.Provider{rawai.NewDeterministicProvider("editorial-ai")},
			DefaultProvider: "editorial-ai",
		})
		if err == nil {
			client = cli
		}
	}
	var vIdx *vector.Index
	if len(vectors) > 0 && vectors[0] != nil {
		vIdx = vectors[0]
	} else {
		vIdx = vector.NewMemory(vector.Options{
			Dimension:      editorialVectorDim,
			Metric:         vector.MetricCosine,
			M:              12,
			EfConstruction: 48,
			EfSearch:       24,
		})
	}
	return &AIVectorEditorialAssistant{
		Client:   client,
		Vectors:  vIdx,
		Fallback: rawadmin.NewHeuristicEditorialAssistant(),
	}
}

// IndexContentItem upserts a CMS ContentItem into the assistant's HNSW vector index for semantic related-content suggestions.
func (a *AIVectorEditorialAssistant) IndexContentItem(item rawadmin.ContentItem) error {
	if a == nil || a.Vectors == nil {
		return nil
	}
	var sb strings.Builder
	sb.WriteString(item.Title)
	sb.WriteByte(' ')
	sb.WriteString(item.Excerpt)
	for _, b := range item.Blocks {
		if b.Text != "" {
			sb.WriteByte(' ')
			sb.WriteString(b.Text)
		}
	}
	return a.Vectors.Upsert(vector.Record{
		ID:     item.Type + ":" + item.ID,
		Vector: DeterministicTextEmbed32(sb.String()),
		Metadata: map[string]string{
			"id":        item.ID,
			"type":      item.Type,
			"slug":      item.Slug,
			"title":     item.Title,
			"tenant_id": item.TenantID,
		},
	})
}

// Assist executes heuristic + primitives/ai generation + HNSW semantic link discovery.
func (a *AIVectorEditorialAssistant) Assist(ctx context.Context, pr *rawadmin.Principal, req rawadmin.AssistRequest) (rawadmin.AssistResponse, error) {
	base := a.Fallback
	if base == nil {
		base = rawadmin.NewHeuristicEditorialAssistant()
	}
	res, err := base.Assist(ctx, pr, req)
	if err != nil {
		return rawadmin.AssistResponse{}, err
	}

	providerLabel := res.Provider
	if a.Client != nil {
		prompt := fmt.Sprintf("Editorial task=%s lang=%s title=%q excerpt=%q instruction=%q",
			req.Task, req.TargetLang, req.Title, req.Excerpt, req.Instruction)
		aiResp, aiErr := a.Client.Generate(ctx, &rawai.Request{
			SystemInstruction: "Provide concise editorial guidance for structured publishing.",
			Prompt:            prompt,
			MaxOutputTokens:   256,
		})
		if aiErr == nil && aiResp != nil {
			providerLabel = "rawgo-ai(" + aiResp.Provider + ")+vector"
			if txt := strings.TrimSpace(aiResp.Text); txt != "" {
				if len(txt) > 180 {
					txt = txt[:177] + "..."
				}
				res.Notes = append(res.Notes, "AI synthesis: "+txt)
			}
		}
	}

	if a.Vectors != nil && a.Vectors.Stats().Count > 0 {
		var corpus strings.Builder
		corpus.WriteString(req.Title)
		corpus.WriteByte(' ')
		corpus.WriteString(req.Excerpt)
		for _, b := range req.Blocks {
			if b.Text != "" {
				corpus.WriteByte(' ')
				corpus.WriteString(b.Text)
			}
		}
		var filter map[string]string
		if pr != nil && pr.TenantID != "" {
			filter = map[string]string{"tenant_id": pr.TenantID}
		}
		hits, sErr := a.Vectors.Search(vector.SearchRequest{
			Vector:   DeterministicTextEmbed32(corpus.String()),
			TopK:     3,
			Filter:   filter,
			MinScore: 0.15,
		})
		if sErr == nil {
			reqSlug := rawadmin.Slugify(req.Title)
			for _, h := range hits {
				if h.Metadata["slug"] == reqSlug {
					continue
				}
				res.Notes = append(res.Notes, fmt.Sprintf("Related content match: %q (/%s, similarity %.2f)",
					h.Metadata["title"], h.Metadata["slug"], h.Score))
			}
		}
	}

	res.Provider = providerLabel
	return res, nil
}

// NormalizeLocaleSpecs enriches LocaleSpec directionality ("ltr" vs "rtl") using BCP-47 parsing from primitives/i18n.
func NormalizeLocaleSpecs(specs []rawadmin.LocaleSpec) []rawadmin.LocaleSpec {
	if len(specs) == 0 {
		specs = []rawadmin.LocaleSpec{
			{Code: "en", Label: "English", Direction: "ltr", IsDefault: true},
			{Code: "es", Label: "Español", Direction: "ltr"},
		}
	}
	out := make([]rawadmin.LocaleSpec, 0, len(specs))
	for _, sp := range specs {
		if tag, err := i18n.ParseTag(sp.Code); err == nil {
			sp.Code = tag.Canonical
			if sp.Direction == "" {
				sp.Direction = string(tag.Direction())
			}
		}
		out = append(out, sp)
	}
	return out
}

// NegotiateRequestLocale resolves ?lang= / ?locale= query parameters or RFC 9110 Accept-Language headers
// against the Panel's registered locales via primitives/i18n.
func NegotiateRequestLocale(r *http.Request, panel *rawadmin.Panel) string {
	if panel == nil {
		return "en"
	}
	fallback := panel.DefaultLocaleCode()
	locs := panel.Locales()
	supported := make([]string, 0, len(locs))
	for _, l := range locs {
		supported = append(supported, l.Code)
	}
	if r != nil {
		q := strings.TrimSpace(r.URL.Query().Get("lang"))
		if q == "" {
			q = strings.TrimSpace(r.URL.Query().Get("locale"))
		}
		if q != "" {
			return i18n.NegotiateAcceptLanguage(q, supported, fallback)
		}
		if hdr := strings.TrimSpace(r.Header.Get("Accept-Language")); hdr != "" {
			return i18n.NegotiateAcceptLanguage(hdr, supported, fallback)
		}
	}
	return fallback
}

// NewAdminMCPServer builds a Model Context Protocol (primitives/mcp v0.2.0) server & HTTP handler
// exposing structured CMS discovery, editorial co-pilot, and privacy-first analytics tools.
func NewAdminMCPServer(panel *rawadmin.Panel, httpCfg mcp.HTTPConfig) (*mcp.Server, *mcp.HTTPHandler) {
	srv := mcp.NewServer(mcp.ServerConfig{
		Name:    "rawgo-admin-mcp",
		Version: rawadmin.Version,
	})

	_ = srv.RegisterTool(mcp.Tool{
		Name:        "admin.cms.list",
		Description: "List CMS content items with optional status, tenant, and locale localization.",
		InputSchema: &mcp.Schema{
			Type: "object",
			Properties: map[string]*mcp.Schema{
				"content_type": {Type: "string", Description: "Content type slug (e.g. post, page)"},
				"tenant_id":    {Type: "string", Description: "Optional tenant ID"},
				"status":       {Type: "string", Description: "Optional status filter (published, draft, review, scheduled)"},
				"locale":       {Type: "string", Description: "Optional locale code (e.g. en, es)"},
			},
		},
	}, func(_ context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		cType, _ := args["content_type"].(string)
		if cType == "" {
			cType = "post"
		}
		tenantID, _ := args["tenant_id"].(string)
		statusStr, _ := args["status"].(string)
		localeStr, _ := args["locale"].(string)

		items := panel.ListContent(tenantID, cType, statusStr, "")
		if localeStr != "" {
			for i := range items {
				items[i] = panel.ResolveContentLocalized(items[i], localeStr)
			}
		}
		raw, _ := json.Marshal(map[string]any{
			"count": len(items),
			"items": items,
		})
		return mcp.NewTextResult(string(raw)), nil
	})

	_ = srv.RegisterTool(mcp.Tool{
		Name:        "admin.cms.assist",
		Description: "Run the Admin Block Studio editorial co-pilot (summarize, seo_meta, outline, critique).",
		InputSchema: &mcp.Schema{
			Type: "object",
			Properties: map[string]*mcp.Schema{
				"task":        {Type: "string", Description: "summarize | seo_meta | outline | critique"},
				"title":       {Type: "string", Description: "Draft title"},
				"excerpt":     {Type: "string", Description: "Optional draft excerpt"},
				"body":        {Type: "string", Description: "Optional body paragraph text"},
				"target_lang": {Type: "string", Description: "Optional target language code"},
			},
			Required: []string{"title"},
		},
	}, func(ctx context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		task, _ := args["task"].(string)
		title, _ := args["title"].(string)
		excerpt, _ := args["excerpt"].(string)
		body, _ := args["body"].(string)
		targetLang, _ := args["target_lang"].(string)
		var blocks []rawadmin.ContentBlock
		if strings.TrimSpace(body) != "" {
			blocks = []rawadmin.ContentBlock{{ID: "mcp_b1", Type: "paragraph", Text: body}}
		}
		sysPr := &rawadmin.Principal{ID: "mcp-agent", IsSuperAdmin: true}
		res, err := panel.RunEditorialAssist(ctx, sysPr, rawadmin.AssistRequest{
			Task:       task,
			Title:      title,
			Excerpt:    excerpt,
			Blocks:     blocks,
			TargetLang: targetLang,
		})
		if err != nil {
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{mcp.TextContent{Text: err.Error()}},
			}, nil
		}
		raw, _ := json.Marshal(res)
		return mcp.NewTextResult(string(raw)), nil
	})

	_ = srv.RegisterTool(mcp.Tool{
		Name:        "admin.analytics.report",
		Description: "Return cookie-free, zero-PII content analytics metrics and top posts.",
		InputSchema: &mcp.Schema{
			Type: "object",
			Properties: map[string]*mcp.Schema{
				"tenant_id": {Type: "string", Description: "Optional tenant ID"},
			},
		},
	}, func(_ context.Context, _ *mcp.CallContext, args map[string]any) (*mcp.CallToolResult, error) {
		tenantID, _ := args["tenant_id"].(string)
		rep := panel.AnalyticsReport(tenantID)
		raw, _ := json.Marshal(rep)
		return mcp.NewTextResult(string(raw)), nil
	})

	RegisterV11SchemaMCPTools(srv, panel)
	RegisterV12BookingMCPTools(srv, panel)

	if !httpCfg.DisableDNSRebindingProtection && len(httpCfg.AllowedHosts) == 0 {
		httpCfg.DisableDNSRebindingProtection = true
	}
	return srv, mcp.NewHTTPHandler(srv, httpCfg)
}
