package admin

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	"github.com/ericsonweah/rawgo/primitives/graphql"
)

// AdminGraphQLBridgeOptions configures the dynamic schema-driven GraphQL bridge over primitives/admin.
type AdminGraphQLBridgeOptions struct {
	Panel          *rawadmin.Panel
	Authenticator  func(r *http.Request) (*rawadmin.Principal, error)
	CSRFVerifier   func(r *http.Request, pr *rawadmin.Principal) bool
	SecurityPolicy graphql.QuerySecurityPolicy
	MaxBodyBytes   int64
}

// AdminGraphQLLoaderStats reports cumulative DataLoader batch telemetry across GraphQL requests.
type AdminGraphQLLoaderStats struct {
	ContentBatchCalls int64 `json:"content_batch_calls"`
	ContentKeysLoaded int64 `json:"content_keys_loaded"`
	TermBatchCalls    int64 `json:"term_batch_calls"`
	MediaBatchCalls   int64 `json:"media_batch_calls"`
	UserBatchCalls    int64 `json:"user_batch_calls"`
}

// AdminGraphQLBridge dynamically compiles registered CPTs, Taxonomies, Field Groups, Flexible Content Unions,
// Universal Object Meta, and Options Pages into a live *graphql.Schema with DataLoader N+1 batching.
type AdminGraphQLBridge struct {
	panel          *rawadmin.Panel
	authenticator  func(r *http.Request) (*rawadmin.Principal, error)
	csrfVerifier   func(r *http.Request, pr *rawadmin.Principal) bool
	securityPolicy graphql.QuerySecurityPolicy
	maxBodyBytes   int64

	mu            sync.RWMutex
	cachedSchemas map[string]*compiledGraphQLBundle // tenantID -> bundle

	contentBatchCalls atomic.Int64
	contentKeysLoaded atomic.Int64
	termBatchCalls    atomic.Int64
	mediaBatchCalls   atomic.Int64
	userBatchCalls    atomic.Int64
}

type compiledGraphQLBundle struct {
	fingerprint string
	schema      *graphql.Schema
	sdl         string
}

type gqlPrincipalContextKey struct{}
type gqlTenantContextKey struct{}

// NewAdminGraphQLBridge constructs a dynamic schema-driven GraphQL compiler & HTTP handler for panel.
func NewAdminGraphQLBridge(opts AdminGraphQLBridgeOptions) *AdminGraphQLBridge {
	pol := opts.SecurityPolicy
	if pol.MaxDepth <= 0 {
		pol.MaxDepth = 10
	}
	if pol.MaxAliases <= 0 {
		pol.MaxAliases = 25
	}
	if pol.MaxDirectives <= 0 {
		pol.MaxDirectives = 25
	}
	if pol.MaxRootFields <= 0 {
		pol.MaxRootFields = 15
	}
	if pol.MaxComplexity <= 0 {
		pol.MaxComplexity = 5000
	}
	if pol.DefaultFieldWeight <= 0 {
		pol.DefaultFieldWeight = 1
	}
	if pol.DefaultListMultiplier <= 0 {
		pol.DefaultListMultiplier = 4
	}
	maxBytes := opts.MaxBodyBytes
	if maxBytes <= 0 {
		maxBytes = 2 << 20
	}
	return &AdminGraphQLBridge{
		panel:          opts.Panel,
		authenticator:  opts.Authenticator,
		csrfVerifier:   opts.CSRFVerifier,
		securityPolicy: pol,
		maxBodyBytes:   maxBytes,
		cachedSchemas:  make(map[string]*compiledGraphQLBundle),
	}
}

// LoaderStats returns cumulative DataLoader batching telemetry.
func (b *AdminGraphQLBridge) LoaderStats() AdminGraphQLLoaderStats {
	if b == nil {
		return AdminGraphQLLoaderStats{}
	}
	return AdminGraphQLLoaderStats{
		ContentBatchCalls: b.contentBatchCalls.Load(),
		ContentKeysLoaded: b.contentKeysLoaded.Load(),
		TermBatchCalls:    b.termBatchCalls.Load(),
		MediaBatchCalls:   b.mediaBatchCalls.Load(),
		UserBatchCalls:    b.userBatchCalls.Load(),
	}
}

// ResetLoaderStats zeroes cumulative DataLoader telemetry counters (useful in deterministic tests).
func (b *AdminGraphQLBridge) ResetLoaderStats() {
	if b == nil {
		return
	}
	b.contentBatchCalls.Store(0)
	b.contentKeysLoaded.Store(0)
	b.termBatchCalls.Store(0)
	b.mediaBatchCalls.Store(0)
	b.userBatchCalls.Store(0)
}

func gqlPrincipalFromCtx(ctx context.Context) *rawadmin.Principal {
	if ctx == nil {
		return nil
	}
	if pr, ok := ctx.Value(gqlPrincipalContextKey{}).(*rawadmin.Principal); ok && pr != nil {
		return pr
	}
	if pr, ok := rawadmin.PrincipalFromContext(ctx); ok {
		return pr
	}
	return nil
}

func gqlTenantFromCtx(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if tid, ok := ctx.Value(gqlTenantContextKey{}).(string); ok && tid != "" {
		return tid
	}
	if pr := gqlPrincipalFromCtx(ctx); pr != nil {
		return pr.TenantID
	}
	return ""
}

func gqlBoolPtrOrTrue(p *bool) bool {
	return p == nil || *p
}

func gqlPascalCase(s string) string {
	var out strings.Builder
	capNext := true
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			if out.Len() == 0 && r >= '0' && r <= '9' {
				out.WriteByte('T')
			}
			if capNext {
				out.WriteRune(unicode.ToUpper(r))
				capNext = false
			} else {
				out.WriteRune(r)
			}
		} else {
			capNext = true
		}
	}
	res := out.String()
	if res == "" {
		return "Item"
	}
	return res
}

func gqlCamelCase(s string) string {
	p := gqlPascalCase(s)
	runes := []rune(p)
	runes[0] = unicode.ToLower(runes[0])
	return string(runes)
}

func gqlSafeFieldName(s string) string {
	clean := strings.TrimSpace(s)
	var out strings.Builder
	for i, r := range clean {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || (i > 0 && r >= '0' && r <= '9') {
			out.WriteRune(r)
		} else if r == '-' || r == ' ' {
			out.WriteByte('_')
		}
	}
	res := out.String()
	if res == "" {
		return "field"
	}
	return res
}

func (b *AdminGraphQLBridge) computeFingerprint(tenantID string) string {
	if b == nil || b.panel == nil {
		return "empty"
	}
	h := sha256.New()
	for _, ct := range b.panel.ContentTypes() {
		fmt.Fprintf(h, "cpt:%s:%s:%v|", ct.Slug, ct.Title, gqlBoolPtrOrTrue(ct.ShowInGraphQL))
	}
	for _, tx := range b.panel.Taxonomies() {
		fmt.Fprintf(h, "tax:%s:%v|", tx.Slug, gqlBoolPtrOrTrue(tx.ShowInGraphQL))
	}
	for _, fg := range b.panel.FieldGroups(tenantID) {
		fmt.Fprintf(h, "fg:%s:%d:%s:%v:%v|", fg.Slug, fg.Version, fg.Checksum, fg.Active, gqlBoolPtrOrTrue(fg.ShowInGraphQL))
	}
	for _, op := range b.panel.OptionsPages(tenantID) {
		fmt.Fprintf(h, "opt:%s:%s|", op.Slug, op.PageTitle)
	}
	return hex.EncodeToString(h.Sum(nil))[:24]
}

// Schema returns the up-to-date compiled *graphql.Schema for tenantID, recompiling automatically on schema drift.
func (b *AdminGraphQLBridge) Schema(tenantID string) (*graphql.Schema, error) {
	bundle, err := b.bundle(tenantID)
	if err != nil {
		return nil, err
	}
	return bundle.schema, nil
}

// SDL returns the GraphQL Schema Definition Language representation of the compiled schema for tenantID.
func (b *AdminGraphQLBridge) SDL(tenantID string) string {
	bundle, err := b.bundle(tenantID)
	if err != nil {
		return ""
	}
	return bundle.sdl
}

func (b *AdminGraphQLBridge) bundle(tenantID string) (*compiledGraphQLBundle, error) {
	if b == nil || b.panel == nil {
		return nil, errors.New("admin/graphql: Panel is nil")
	}
	fp := b.computeFingerprint(tenantID)
	b.mu.RLock()
	cached := b.cachedSchemas[tenantID]
	b.mu.RUnlock()
	if cached != nil && cached.fingerprint == fp {
		return cached, nil
	}
	compiled, err := b.compileBundle(tenantID, fp)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	b.cachedSchemas[tenantID] = compiled
	b.mu.Unlock()
	return compiled, nil
}

// Execute runs a GraphQL query or mutation with per-request DataLoaders and static security analysis.
func (b *AdminGraphQLBridge) Execute(ctx context.Context, pr *rawadmin.Principal, req graphql.Request) graphql.Response {
	tid := ""
	if pr != nil {
		tid = pr.TenantID
	}
	schema, err := b.Schema(tid)
	if err != nil {
		return graphql.Response{Errors: []graphql.GraphQLError{{Message: err.Error()}}}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = context.WithValue(ctx, gqlPrincipalContextKey{}, pr)
	ctx = context.WithValue(ctx, gqlTenantContextKey{}, tid)
	if pr != nil {
		ctx = rawadmin.WithPrincipal(ctx, pr)
	}
	ctx = graphql.WithLoaders(ctx, b.newLoaderRegistry(tid, pr))
	return schema.ExecuteWithSecurity(ctx, req, b.securityPolicy)
}

// ServeHTTP implements http.Handler for GraphQL over HTTP (GET queries, POST queries/mutations, CSRF & RBAC enforced).
func (b *AdminGraphQLBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if b == nil || b.panel == nil {
		writeGQLJSON(w, http.StatusInternalServerError, graphql.Response{
			Errors: []graphql.GraphQLError{{Message: "graphql bridge is not initialized"}},
		})
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")

	var pr *rawadmin.Principal
	if b.authenticator != nil {
		pr, _ = b.authenticator(r)
	} else if ctxPr, ok := rawadmin.PrincipalFromContext(r.Context()); ok {
		pr = ctxPr
	}

	var req graphql.Request
	switch r.Method {
	case http.MethodGet:
		if r.URL.Query().Get("sdl") == "1" {
			tid := ""
			if pr != nil {
				tid = pr.TenantID
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, b.SDL(tid))
			return
		}
		q := strings.TrimSpace(r.URL.Query().Get("query"))
		if q == "" {
			writeGQLJSON(w, http.StatusBadRequest, graphql.Response{
				Errors: []graphql.GraphQLError{{Message: "missing query parameter"}},
			})
			return
		}
		req.Query = q
		req.OperationName = strings.TrimSpace(r.URL.Query().Get("operationName"))
		if rawVars := strings.TrimSpace(r.URL.Query().Get("variables")); rawVars != "" {
			if err := json.Unmarshal([]byte(rawVars), &req.Variables); err != nil {
				writeGQLJSON(w, http.StatusBadRequest, graphql.Response{
					Errors: []graphql.GraphQLError{{Message: "invalid variables JSON"}},
				})
				return
			}
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(req.Query)), "mutation") {
			writeGQLJSON(w, http.StatusMethodNotAllowed, graphql.Response{
				Errors: []graphql.GraphQLError{{Message: "mutations are not permitted over HTTP GET"}},
			})
			return
		}
	case http.MethodPost:
		body, err := io.ReadAll(io.LimitReader(r.Body, b.maxBodyBytes))
		if err != nil {
			writeGQLJSON(w, http.StatusBadRequest, graphql.Response{
				Errors: []graphql.GraphQLError{{Message: "failed to read GraphQL body"}},
			})
			return
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type"))), "application/graphql") {
			req.Query = string(body)
		} else if err := json.Unmarshal(body, &req); err != nil {
			writeGQLJSON(w, http.StatusBadRequest, graphql.Response{
				Errors: []graphql.GraphQLError{{Message: "invalid GraphQL JSON payload"}},
			})
			return
		}
		// Enforce CSRF verification on state-changing GraphQL mutations when configured.
		if strings.Contains(strings.ToLower(req.Query), "mutation") && b.csrfVerifier != nil {
			if !b.csrfVerifier(r, pr) {
				writeGQLJSON(w, http.StatusForbidden, graphql.Response{
					Errors: []graphql.GraphQLError{{Message: "CSRF token verification failed for GraphQL mutation"}},
				})
				return
			}
		}
	default:
		w.Header().Set("Allow", "GET, POST")
		writeGQLJSON(w, http.StatusMethodNotAllowed, graphql.Response{
			Errors: []graphql.GraphQLError{{Message: "method not allowed"}},
		})
		return
	}

	resp := b.Execute(r.Context(), pr, req)
	writeGQLJSON(w, http.StatusOK, resp)
}

func writeGQLJSON(w http.ResponseWriter, status int, resp graphql.Response) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

func (b *AdminGraphQLBridge) newLoaderRegistry(tenantID string, pr *rawadmin.Principal) *graphql.LoaderRegistry {
	reg := graphql.NewLoaderRegistry()
	opts := graphql.DataLoaderOptions{
		BatchWindow:  5 * time.Millisecond,
		MaxBatchSize: 256,
	}

	contentLoader := graphql.NewDataLoader[string, *rawadmin.ContentItem](func(ctx context.Context, ids []string) (map[string]*rawadmin.ContentItem, error) {
		b.contentBatchCalls.Add(1)
		b.contentKeysLoaded.Add(int64(len(ids)))
		res, err := b.panel.ExecuteContentQuery(ctx, pr, rawadmin.ContentQuery{
			TenantID:   tenantID,
			IDs:        ids,
			PerPage:    max(len(ids), 1),
			PublicOnly: pr == nil,
		})
		out := make(map[string]*rawadmin.ContentItem, len(ids))
		if err == nil {
			for _, h := range res.Items {
				cp := h.Item
				out[cp.ID] = &cp
			}
		}
		return out, nil
	}, opts)

	termLoader := graphql.NewDataLoader[string, *rawadmin.Term](func(_ context.Context, ids []string) (map[string]*rawadmin.Term, error) {
		b.termBatchCalls.Add(1)
		all := b.panel.ListTerms(tenantID, "")
		byID := make(map[string]rawadmin.Term, len(all))
		for _, tm := range all {
			byID[tm.ID] = tm
		}
		out := make(map[string]*rawadmin.Term, len(ids))
		for _, id := range ids {
			if tm, ok := byID[id]; ok {
				cp := tm
				out[id] = &cp
			}
		}
		return out, nil
	}, opts)

	mediaLoader := graphql.NewDataLoader[string, *rawadmin.MediaItem](func(ctx context.Context, ids []string) (map[string]*rawadmin.MediaItem, error) {
		b.mediaBatchCalls.Add(1)
		out := make(map[string]*rawadmin.MediaItem, len(ids))
		for _, id := range ids {
			if m, err := b.panel.GetMediaItem(ctx, tenantID, id); err == nil && m.ID != "" {
				if pr == nil && m.Visibility != "" && m.Visibility != "public" {
					continue
				}
				cp := m
				out[id] = &cp
			}
		}
		return out, nil
	}, opts)

	userLoader := graphql.NewDataLoader[string, *rawadmin.UserAccount](func(ctx context.Context, ids []string) (map[string]*rawadmin.UserAccount, error) {
		b.userBatchCalls.Add(1)
		sysPr := &rawadmin.Principal{ID: "graphql-user-loader", TenantID: tenantID, IsSuperAdmin: true}
		out := make(map[string]*rawadmin.UserAccount, len(ids))
		for _, id := range ids {
			if u, err := b.panel.GetUser(ctx, sysPr, id); err == nil && u.ID != "" {
				cp := u.PublicView()
				out[id] = &cp
			}
		}
		return out, nil
	}, opts)

	reg.Register("content", contentLoader)
	reg.Register("term", termLoader)
	reg.Register("media", mediaLoader)
	reg.Register("user", userLoader)
	return reg
}

func principalCanViewField(panel *rawadmin.Panel, pr *rawadmin.Principal, f rawadmin.ACFFieldSpec) bool {
	if len(f.ViewRoles) == 0 {
		return true
	}
	if pr == nil {
		return false
	}
	if pr.IsSuperAdmin {
		return true
	}
	for _, allowed := range f.ViewRoles {
		a := strings.ToLower(strings.TrimSpace(allowed))
		for _, r := range pr.Roles {
			if strings.ToLower(strings.TrimSpace(r)) == a {
				return true
			}
		}
		if panel.PrincipalHasCapability(pr, a) {
			return true
		}
	}
	return false
}

func (b *AdminGraphQLBridge) compileBundle(tenantID, fp string) (*compiledGraphQLBundle, error) {
	var extraTypes []graphql.Type

	// 1. Shared Value & Utility Object Types
	pageInfoType := graphql.NewObject(graphql.ObjectConfig{
		Name: "PageInfo",
		Fields: graphql.FieldMap{
			"hasNextPage":   {Type: graphql.NewNonNull(graphql.GraphQLBoolean)},
			"endCursor":     {Type: graphql.GraphQLString},
			"total":         {Type: graphql.NewNonNull(graphql.GraphQLInt)},
			"page":          {Type: graphql.NewNonNull(graphql.GraphQLInt)},
			"totalPages":    {Type: graphql.NewNonNull(graphql.GraphQLInt)},
			"queryStrategy": {Type: graphql.GraphQLString},
		},
	})
	facetBucketType := graphql.NewObject(graphql.ObjectConfig{
		Name: "FacetBucket",
		Fields: graphql.FieldMap{
			"value": {Type: graphql.NewNonNull(graphql.GraphQLString)},
			"label": {Type: graphql.NewNonNull(graphql.GraphQLString)},
			"count": {Type: graphql.NewNonNull(graphql.GraphQLInt)},
		},
	})
	facetGroupType := graphql.NewObject(graphql.ObjectConfig{
		Name: "FacetGroup",
		Fields: graphql.FieldMap{
			"field":   {Type: graphql.NewNonNull(graphql.GraphQLString)},
			"buckets": {Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(facetBucketType)))},
		},
	})
	moneyType := graphql.NewObject(graphql.ObjectConfig{
		Name: "MoneyValue",
		Fields: graphql.FieldMap{
			"amountMinor": {Type: graphql.NewNonNull(graphql.GraphQLInt)},
			"currency":    {Type: graphql.NewNonNull(graphql.GraphQLString)},
			"formatted":   {Type: graphql.NewNonNull(graphql.GraphQLString)},
		},
	})
	colorTokenType := graphql.NewObject(graphql.ObjectConfig{
		Name: "ColorTokenValue",
		Fields: graphql.FieldMap{
			"token":         {Type: graphql.GraphQLString},
			"hex":           {Type: graphql.GraphQLString},
			"cssVar":        {Type: graphql.GraphQLString},
			"contrastRatio": {Type: graphql.GraphQLFloat},
			"wcagLevel":     {Type: graphql.GraphQLString},
		},
	})
	geoPointType := graphql.NewObject(graphql.ObjectConfig{
		Name: "GeoPointValue",
		Fields: graphql.FieldMap{
			"lat":     {Type: graphql.NewNonNull(graphql.GraphQLFloat)},
			"lng":     {Type: graphql.NewNonNull(graphql.GraphQLFloat)},
			"zoom":    {Type: graphql.GraphQLInt},
			"label":   {Type: graphql.GraphQLString},
			"geojson": {Type: graphql.GraphQLJSON},
		},
	})
	dateRangeType := graphql.NewObject(graphql.ObjectConfig{
		Name: "DateRangeValue",
		Fields: graphql.FieldMap{
			"start":    {Type: graphql.GraphQLString},
			"end":      {Type: graphql.GraphQLString},
			"timezone": {Type: graphql.GraphQLString},
		},
	})

	mediaType := graphql.NewObject(graphql.ObjectConfig{
		Name: "MediaAsset",
		Fields: graphql.FieldMap{
			"id": {Type: graphql.NewNonNull(graphql.GraphQLID), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.MediaItem).ID, nil
			}},
			"filename": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.MediaItem).Filename, nil
			}},
			"title": {Type: graphql.GraphQLString, Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.MediaItem).Title, nil
			}},
			"url": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.MediaItem).URL, nil
			}},
			"thumbUrl": {Type: graphql.GraphQLString, Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.MediaItem).ThumbURL, nil
			}},
			"mimeType": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.MediaItem).MIMEType, nil
			}},
			"altText": {Type: graphql.GraphQLString, Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.MediaItem).AltText, nil
			}},
			"sizeBytes": {Type: graphql.GraphQLInt, Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return int(p.Source.(*rawadmin.MediaItem).SizeBytes), nil
			}},
			"variants": {Type: graphql.GraphQLJSON, Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.MediaItem).Variants, nil
			}},
			"meta": {
				Type: graphql.GraphQLJSON,
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					m := p.Source.(*rawadmin.MediaItem)
					return b.redactedObjectMeta(ctx, rawadmin.ObjectMetaTarget{Kind: "media", Subtype: m.MIMEType, ObjectID: m.ID}), nil
				},
			},
		},
	})

	termType := graphql.NewObject(graphql.ObjectConfig{
		Name: "TaxonomyTerm",
		Fields: graphql.FieldMap{
			"id": {Type: graphql.NewNonNull(graphql.GraphQLID), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.Term).ID, nil
			}},
			"taxonomy": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.Term).Taxonomy, nil
			}},
			"name": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.Term).Name, nil
			}},
			"slug": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.Term).Slug, nil
			}},
			"description": {Type: graphql.GraphQLString, Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.Term).Description, nil
			}},
			"parentId": {Type: graphql.GraphQLID, Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.Term).ParentID, nil
			}},
			"order": {Type: graphql.GraphQLInt, Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.Term).Order, nil
			}},
			"meta": {
				Type: graphql.GraphQLJSON,
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					tm := p.Source.(*rawadmin.Term)
					return b.redactedObjectMeta(ctx, rawadmin.ObjectMetaTarget{Kind: "taxonomy_term", Subtype: tm.Taxonomy, ObjectID: tm.ID}), nil
				},
			},
		},
	})

	authorType := graphql.NewObject(graphql.ObjectConfig{
		Name: "ContentAuthor",
		Fields: graphql.FieldMap{
			"id": {Type: graphql.NewNonNull(graphql.GraphQLID), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.UserAccount).ID, nil
			}},
			"username": {Type: graphql.GraphQLString, Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.UserAccount).Username, nil
			}},
			"displayName": {Type: graphql.GraphQLString, Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.UserAccount).DisplayName, nil
			}},
			"roles": {Type: graphql.NewList(graphql.NewNonNull(graphql.GraphQLString)), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.UserAccount).Roles, nil
			}},
			"meta": {
				Type: graphql.GraphQLJSON,
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					u := p.Source.(*rawadmin.UserAccount)
					roleSub := ""
					if len(u.Roles) > 0 {
						roleSub = u.Roles[0]
					}
					return b.redactedObjectMeta(ctx, rawadmin.ObjectMetaTarget{Kind: "user", Subtype: roleSub, ObjectID: u.ID}), nil
				},
			},
		},
	})

	genericContentType := graphql.NewObject(graphql.ObjectConfig{
		Name: "GenericContentItem",
		Fields: graphql.FieldMap{
			"id": {Type: graphql.NewNonNull(graphql.GraphQLID), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.ContentItem).ID, nil
			}},
			"type": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.ContentItem).Type, nil
			}},
			"title": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.ContentItem).Title, nil
			}},
			"slug": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.ContentItem).Slug, nil
			}},
			"status": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return string(p.Source.(*rawadmin.ContentItem).Status), nil
			}},
			"fields": {Type: graphql.GraphQLJSON, Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.ContentItem).Fields, nil
			}},
		},
	})

	// 2. Filter InputObjectTypes
	metaFilterInput := graphql.NewInputObject(graphql.InputObjectConfig{
		Name: "MetaFilterInput",
		Fields: graphql.InputFieldMap{
			"field":    {Type: graphql.NewNonNull(graphql.GraphQLString)},
			"operator": {Type: graphql.GraphQLString},
			"value":    {Type: graphql.GraphQLString},
			"type":     {Type: graphql.GraphQLString},
		},
	})
	taxFilterInput := graphql.NewInputObject(graphql.InputObjectConfig{
		Name: "TaxFilterInput",
		Fields: graphql.InputFieldMap{
			"taxonomy": {Type: graphql.NewNonNull(graphql.GraphQLString)},
			"field":    {Type: graphql.GraphQLString},
			"terms":    {Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(graphql.GraphQLString)))},
			"operator": {Type: graphql.GraphQLString},
		},
	})
	relFilterInput := graphql.NewInputObject(graphql.InputObjectConfig{
		Name: "RelFilterInput",
		Fields: graphql.InputFieldMap{
			"field":     {Type: graphql.GraphQLString},
			"direction": {Type: graphql.GraphQLString},
			"targetIds": {Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(graphql.GraphQLString)))},
		},
	})
	sortInput := graphql.NewInputObject(graphql.InputObjectConfig{
		Name: "SortInput",
		Fields: graphql.InputFieldMap{
			"field":   {Type: graphql.NewNonNull(graphql.GraphQLString)},
			"desc":    {Type: graphql.GraphQLBoolean},
			"numeric": {Type: graphql.GraphQLBoolean},
		},
	})

	extraTypes = append(extraTypes,
		pageInfoType, facetBucketType, facetGroupType,
		moneyType, colorTokenType, geoPointType, dateRangeType,
		mediaType, termType, authorType, genericContentType,
		metaFilterInput, taxFilterInput, relFilterInput, sortInput,
	)

	// 3. Pre-create CPT ObjectTypes so cyclic/bidirectional relationships can reference target ObjectTypes via FieldsThunk!
	cptTypes := make(map[string]*graphql.ObjectType)
	contentTypes := b.panel.ContentTypes()
	for _, ct := range contentTypes {
		if !gqlBoolPtrOrTrue(ct.ShowInGraphQL) {
			continue
		}
		typeName := gqlPascalCase(ct.SingularTitle)
		if ct.SingularTitle == "" {
			typeName = gqlPascalCase(ct.Slug)
		}
		if _, collision := cptTypes[typeName]; collision {
			typeName = gqlPascalCase(ct.Slug) + "Content"
		}
		cptTypes[ct.Slug] = graphql.NewObject(graphql.ObjectConfig{
			Name:        typeName,
			Description: ct.Description,
		})
	}

	// Polymorphic Union across all GraphQL-enabled CPTs for multi-target relationships
	var allCPTObjects []*graphql.ObjectType
	cptSlugToTypeName := make(map[string]string)
	for _, ct := range contentTypes {
		if obj, ok := cptTypes[ct.Slug]; ok {
			allCPTObjects = append(allCPTObjects, obj)
			cptSlugToTypeName[ct.Slug] = obj.Name()
		}
	}
	var anyContentUnion *graphql.UnionType
	if len(allCPTObjects) > 0 {
		anyContentUnion = graphql.NewUnion(graphql.UnionConfig{
			Name:  "ContentNodeUnion",
			Types: allCPTObjects,
			ResolveType: func(value any) string {
				if it, ok := value.(*rawadmin.ContentItem); ok && it != nil {
					return cptSlugToTypeName[it.Type]
				}
				return ""
			},
		})
		extraTypes = append(extraTypes, anyContentUnion)
	}

	// Recursive helper to compile an ACFFieldSpec into a GraphQL FieldDefinition
	var buildACFFieldDef func(prefix string, f rawadmin.ACFFieldSpec, isContentSource bool) *graphql.FieldDefinition
	buildACFFieldDef = func(prefix string, f rawadmin.ACFFieldSpec, isContentSource bool) *graphql.FieldDefinition {
		if !gqlBoolPtrOrTrue(f.ShowInGraphQL) || rawadmin.IsLayoutOnlyFieldType(f.Type) {
			return nil
		}
		fieldKey := f.Name
		typePrefix := prefix + gqlPascalCase(fieldKey)

		extractRaw := func(ctx context.Context, source any) (any, *rawadmin.ContentItem, bool) {
			pr := gqlPrincipalFromCtx(ctx)
			if !principalCanViewField(b.panel, pr, f) {
				return nil, nil, false
			}
			switch src := source.(type) {
			case *rawadmin.ContentItem:
				if src == nil {
					return nil, nil, false
				}
				if f.Type == rawadmin.ACFComputed && f.Formula != "" {
					val, err := rawadmin.EvaluateComputedFormula(f.Formula, src.Fields)
					if err != nil {
						return nil, src, true
					}
					return val, src, true
				}
				if src.Fields == nil {
					return nil, src, true
				}
				return src.Fields[fieldKey], src, true
			case rawadmin.Record:
				if f.Type == rawadmin.ACFComputed && f.Formula != "" {
					val, _ := rawadmin.EvaluateComputedFormula(f.Formula, src)
					return val, nil, true
				}
				return src[fieldKey], nil, true
			case map[string]any:
				if f.Type == rawadmin.ACFComputed && f.Formula != "" {
					val, _ := rawadmin.EvaluateComputedFormula(f.Formula, src)
					return val, nil, true
				}
				return src[fieldKey], nil, true
			default:
				return nil, nil, false
			}
		}

		switch f.Type {
		case rawadmin.ACFNumber, rawadmin.ACFRange, rawadmin.ACFRating:
			return &graphql.FieldDefinition{
				Description: f.Instructions,
				Type:        graphql.GraphQLFloat,
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					v, _, ok := extractRaw(ctx, p.Source)
					if !ok || v == nil || v == "" {
						return nil, nil
					}
					return v, nil
				},
			}
		case rawadmin.ACFTrueFalse:
			return &graphql.FieldDefinition{
				Description: f.Instructions,
				Type:        graphql.GraphQLBoolean,
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					v, _, ok := extractRaw(ctx, p.Source)
					if !ok || v == nil {
						return nil, nil
					}
					return v, nil
				},
			}
		case rawadmin.ACFCheckbox, rawadmin.ACFMultiSelect:
			return &graphql.FieldDefinition{
				Description: f.Instructions,
				Type:        graphql.NewList(graphql.NewNonNull(graphql.GraphQLString)),
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					v, _, ok := extractRaw(ctx, p.Source)
					if !ok || v == nil {
						return []string{}, nil
					}
					return toStringSliceAny(v), nil
				},
			}
		case rawadmin.ACFMoney:
			return &graphql.FieldDefinition{
				Description: f.Instructions,
				Type:        moneyType,
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					v, _, ok := extractRaw(ctx, p.Source)
					if !ok || v == nil || v == "" {
						return nil, nil
					}
					mv, err := rawadmin.ParseMoneyMinorUnits(v, f.CurrencyDefault, f.AllowedCurrencies)
					if err != nil {
						return nil, nil
					}
					return map[string]any{
						"amountMinor": int(mv.AmountMinor),
						"currency":    mv.Currency,
						"formatted":   mv.Formatted,
					}, nil
				},
			}
		case rawadmin.ACFColorToken:
			return &graphql.FieldDefinition{
				Description: f.Instructions,
				Type:        colorTokenType,
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					v, _, ok := extractRaw(ctx, p.Source)
					if !ok || v == nil || v == "" {
						return nil, nil
					}
					if m, isM := v.(map[string]any); isM {
						return map[string]any{
							"token":         m["token"],
							"hex":           m["hex"],
							"cssVar":        m["css_var"],
							"contrastRatio": m["contrast_ratio"],
							"wcagLevel":     m["wcag_level"],
						}, nil
					}
					return map[string]any{"hex": fmt.Sprint(v)}, nil
				},
			}
		case rawadmin.ACFGeoPoint:
			return &graphql.FieldDefinition{
				Description: f.Instructions,
				Type:        geoPointType,
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					v, _, ok := extractRaw(ctx, p.Source)
					if !ok || v == nil {
						return nil, nil
					}
					if m, isM := v.(map[string]any); isM {
						return m, nil
					}
					return nil, nil
				},
			}
		case rawadmin.ACFDateRange:
			return &graphql.FieldDefinition{
				Description: f.Instructions,
				Type:        dateRangeType,
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					v, _, ok := extractRaw(ctx, p.Source)
					if !ok || v == nil {
						return nil, nil
					}
					if m, isM := v.(map[string]any); isM {
						return m, nil
					}
					return nil, nil
				},
			}
		case rawadmin.ACFKeyValue, rawadmin.ACFMatrixTable, rawadmin.ACFRichBlocks, rawadmin.ACFLink:
			return &graphql.FieldDefinition{
				Description: f.Instructions,
				Type:        graphql.GraphQLJSON,
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					v, _, ok := extractRaw(ctx, p.Source)
					if !ok {
						return nil, nil
					}
					return v, nil
				},
			}
		case rawadmin.ACFImage, rawadmin.ACFFile:
			return &graphql.FieldDefinition{
				Description: f.Instructions,
				Type:        mediaType,
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					v, _, ok := extractRaw(ctx, p.Source)
					if !ok || v == nil {
						return nil, nil
					}
					mid := strings.TrimSpace(fmt.Sprint(v))
					if mid == "" {
						return nil, nil
					}
					if dl, hasDL := graphql.GetLoader[string, *rawadmin.MediaItem](ctx, "media"); hasDL {
						return dl.Load(ctx, mid)
					}
					return nil, nil
				},
			}
		case rawadmin.ACFGallery:
			return &graphql.FieldDefinition{
				Description: f.Instructions,
				Type:        graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(mediaType))),
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					v, _, ok := extractRaw(ctx, p.Source)
					if !ok || v == nil {
						return []*rawadmin.MediaItem{}, nil
					}
					ids := toStringSliceAny(v)
					dl, hasDL := graphql.GetLoader[string, *rawadmin.MediaItem](ctx, "media")
					if !hasDL || len(ids) == 0 {
						return []*rawadmin.MediaItem{}, nil
					}
					loaded, err := dl.LoadMany(ctx, ids)
					if err != nil {
						return nil, err
					}
					var clean []*rawadmin.MediaItem
					for _, m := range loaded {
						if m != nil {
							clean = append(clean, m)
						}
					}
					return clean, nil
				},
			}
		case rawadmin.ACFGroup:
			subFields := make(graphql.FieldMap)
			for _, sf := range f.SubFields {
				if fd := buildACFFieldDef(typePrefix, sf, false); fd != nil {
					subFields[gqlSafeFieldName(sf.Name)] = fd
				}
			}
			if len(subFields) == 0 {
				subFields["_raw"] = &graphql.FieldDefinition{Type: graphql.GraphQLJSON}
			}
			grpObj := graphql.NewObject(graphql.ObjectConfig{
				Name:   typePrefix + "Group",
				Fields: subFields,
			})
			extraTypes = append(extraTypes, grpObj)
			return &graphql.FieldDefinition{
				Description: f.Instructions,
				Type:        grpObj,
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					v, _, ok := extractRaw(ctx, p.Source)
					if !ok || v == nil {
						return nil, nil
					}
					if m, isM := v.(map[string]any); isM {
						return m, nil
					}
					return nil, nil
				},
			}
		case rawadmin.ACFRepeater:
			subFields := make(graphql.FieldMap)
			for _, sf := range f.SubFields {
				if fd := buildACFFieldDef(typePrefix, sf, false); fd != nil {
					subFields[gqlSafeFieldName(sf.Name)] = fd
				}
			}
			if len(subFields) == 0 {
				subFields["_raw"] = &graphql.FieldDefinition{Type: graphql.GraphQLJSON}
			}
			rowObj := graphql.NewObject(graphql.ObjectConfig{
				Name:   typePrefix + "Row",
				Fields: subFields,
			})
			extraTypes = append(extraTypes, rowObj)
			return &graphql.FieldDefinition{
				Description: f.Instructions,
				Type:        graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(rowObj))),
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					v, _, ok := extractRaw(ctx, p.Source)
					if !ok || v == nil {
						return []map[string]any{}, nil
					}
					return toMapSliceAny(v), nil
				},
			}
		case rawadmin.ACFFlexibleContent:
			var layoutTypes []*graphql.ObjectType
			layoutMap := make(map[string]string)
			for _, lay := range f.Layouts {
				layFields := graphql.FieldMap{
					"acf_fc_layout": {
						Type: graphql.NewNonNull(graphql.GraphQLString),
						Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
							if m, ok := p.Source.(map[string]any); ok {
								return m["acf_fc_layout"], nil
							}
							return "", nil
						},
					},
				}
				layPrefix := typePrefix + gqlPascalCase(lay.Name)
				for _, sf := range lay.SubFields {
					if fd := buildACFFieldDef(layPrefix, sf, false); fd != nil {
						layFields[gqlSafeFieldName(sf.Name)] = fd
					}
				}
				layObj := graphql.NewObject(graphql.ObjectConfig{
					Name:   layPrefix + "Layout",
					Fields: layFields,
				})
				layoutTypes = append(layoutTypes, layObj)
				layoutMap[lay.Name] = layObj.Name()
				extraTypes = append(extraTypes, layObj)
			}
			if len(layoutTypes) == 0 {
				return &graphql.FieldDefinition{Type: graphql.GraphQLJSON}
			}
			unionObj := graphql.NewUnion(graphql.UnionConfig{
				Name:  typePrefix + "Union",
				Types: layoutTypes,
				ResolveType: func(value any) string {
					if m, ok := value.(map[string]any); ok {
						if ln, ok := m["acf_fc_layout"].(string); ok {
							return layoutMap[ln]
						}
					}
					return ""
				},
			})
			extraTypes = append(extraTypes, unionObj)
			return &graphql.FieldDefinition{
				Description: f.Instructions,
				Type:        graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(unionObj))),
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					v, _, ok := extractRaw(ctx, p.Source)
					if !ok || v == nil {
						return []map[string]any{}, nil
					}
					return toMapSliceAny(v), nil
				},
			}
		case rawadmin.ACFRelationship, rawadmin.ACFPostObject:
			var elemType graphql.Type = genericContentType
			if len(f.TargetPostTypes) == 1 {
				if targetObj, ok := cptTypes[f.TargetPostTypes[0]]; ok {
					elemType = targetObj
				}
			} else if anyContentUnion != nil {
				elemType = anyContentUnion
			}
			if f.Type == rawadmin.ACFPostObject {
				return &graphql.FieldDefinition{
					Description: f.Instructions,
					Type:        elemType,
					Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
						v, _, ok := extractRaw(ctx, p.Source)
						if !ok || v == nil {
							return nil, nil
						}
						ids := toStringSliceAny(v)
						if len(ids) == 0 {
							return nil, nil
						}
						dl, hasDL := graphql.GetLoader[string, *rawadmin.ContentItem](ctx, "content")
						if !hasDL {
							return nil, nil
						}
						return dl.Load(ctx, ids[0])
					},
				}
			}
			return &graphql.FieldDefinition{
				Description: f.Instructions,
				Type:        graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(elemType))),
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					v, _, ok := extractRaw(ctx, p.Source)
					if !ok || v == nil {
						return []*rawadmin.ContentItem{}, nil
					}
					ids := toStringSliceAny(v)
					if len(ids) == 0 {
						return []*rawadmin.ContentItem{}, nil
					}
					dl, hasDL := graphql.GetLoader[string, *rawadmin.ContentItem](ctx, "content")
					if !hasDL {
						return []*rawadmin.ContentItem{}, nil
					}
					loaded, err := dl.LoadMany(ctx, ids)
					if err != nil {
						return nil, err
					}
					out := make([]*rawadmin.ContentItem, 0, len(loaded))
					for _, item := range loaded {
						if item != nil {
							out = append(out, item)
						}
					}
					return out, nil
				},
			}
		default:
			return &graphql.FieldDefinition{
				Description: f.Instructions,
				Type:        graphql.GraphQLString,
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					v, _, ok := extractRaw(ctx, p.Source)
					if !ok || v == nil {
						return nil, nil
					}
					return fmt.Sprint(v), nil
				},
			}
		}
	}

	// 4. Populate CPT ObjectTypes + Relay Connection ObjectTypes + Root Query Fields
	bookingServiceType := graphql.NewObject(graphql.ObjectConfig{
		Name: "BookingServiceItem",
		Fields: graphql.FieldMap{
			"id": {Type: graphql.NewNonNull(graphql.GraphQLID), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(rawadmin.BookingService).ID, nil
			}},
			"slug": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(rawadmin.BookingService).Slug, nil
			}},
			"title": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(rawadmin.BookingService).Title, nil
			}},
			"durationMins": {Type: graphql.NewNonNull(graphql.GraphQLInt), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(rawadmin.BookingService).DurationMins, nil
			}},
			"priceMinor": {Type: graphql.NewNonNull(graphql.GraphQLInt), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return int(p.Source.(rawadmin.BookingService).PriceMinor), nil
			}},
			"currency": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(rawadmin.BookingService).Currency, nil
			}},
		},
	})
	bookingEventType := graphql.NewObject(graphql.ObjectConfig{
		Name: "BookingEventSeriesItem",
		Fields: graphql.FieldMap{
			"id": {Type: graphql.NewNonNull(graphql.GraphQLID), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(rawadmin.BookingEventSeries).ID, nil
			}},
			"slug": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(rawadmin.BookingEventSeries).Slug, nil
			}},
			"title": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(rawadmin.BookingEventSeries).Title, nil
			}},
			"format": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(rawadmin.BookingEventSeries).Format, nil
			}},
			"timezone": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(rawadmin.BookingEventSeries).Recurrence.TimeZone, nil
			}},
			"rrule": {Type: graphql.GraphQLString, Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(rawadmin.BookingEventSeries).Recurrence.RRULE, nil
			}},
			"rruleSummary": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				ev := p.Source.(rawadmin.BookingEventSeries)
				return rawadmin.DescribeBookingRRULE(ev.Recurrence.RRULE, ev.Recurrence.ExDates), nil
			}},
		},
	})

	queryFields := graphql.FieldMap{
		"bookingServices": {
			Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(bookingServiceType))),
			Resolve: func(ctx context.Context, _ graphql.ResolveParams) (any, error) {
				return b.panel.ListBookingServices(gqlTenantFromCtx(ctx)), nil
			},
		},
		"bookingEvents": {
			Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(bookingEventType))),
			Resolve: func(ctx context.Context, _ graphql.ResolveParams) (any, error) {
				return b.panel.ListBookingEvents(gqlTenantFromCtx(ctx)), nil
			},
		},
		"terms": {
			Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(termType))),
			Args: graphql.ArgumentConfigMap{
				"taxonomy": {Type: graphql.GraphQLString},
			},
			Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
				tid := gqlTenantFromCtx(ctx)
				tax, _ := p.Args["taxonomy"].(string)
				rawTerms := b.panel.ListTerms(tid, tax)
				out := make([]*rawadmin.Term, len(rawTerms))
				for i := range rawTerms {
					cp := rawTerms[i]
					out[i] = &cp
				}
				return out, nil
			},
		},
	}

	for _, ctSpec := range contentTypes {
		ct := ctSpec
		cptObj, ok := cptTypes[ct.Slug]
		if !ok {
			continue
		}
		typePrefix := cptObj.Name()

		fields := graphql.FieldMap{
			"id": {Type: graphql.NewNonNull(graphql.GraphQLID), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.ContentItem).ID, nil
			}},
			"type": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.ContentItem).Type, nil
			}},
			"title": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.ContentItem).Title, nil
			}},
			"slug": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.ContentItem).Slug, nil
			}},
			"status": {Type: graphql.NewNonNull(graphql.GraphQLString), Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return string(p.Source.(*rawadmin.ContentItem).Status), nil
			}},
			"excerpt": {Type: graphql.GraphQLString, Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.ContentItem).Excerpt, nil
			}},
			"renderedHtml": {Type: graphql.GraphQLString, Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.ContentItem).RenderedHTML, nil
			}},
			"permalink": {
				Type: graphql.GraphQLString,
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					it := p.Source.(*rawadmin.ContentItem)
					return b.panel.FormatContentTypePermalink("", gqlTenantFromCtx(ctx), ct, *it), nil
				},
			},
			"updatedAt": {Type: graphql.GraphQLString, Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
				return p.Source.(*rawadmin.ContentItem).UpdatedAt.UTC().Format(time.RFC3339), nil
			}},
			"author": {
				Type: authorType,
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					aid := p.Source.(*rawadmin.ContentItem).AuthorID
					if aid == "" {
						return nil, nil
					}
					if dl, hasDL := graphql.GetLoader[string, *rawadmin.UserAccount](ctx, "user"); hasDL {
						return dl.Load(ctx, aid)
					}
					return nil, nil
				},
			},
			"featuredMedia": {
				Type: mediaType,
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					mid := p.Source.(*rawadmin.ContentItem).FeaturedMediaID
					if mid == "" {
						return nil, nil
					}
					if dl, hasDL := graphql.GetLoader[string, *rawadmin.MediaItem](ctx, "media"); hasDL {
						return dl.Load(ctx, mid)
					}
					return nil, nil
				},
			},
			"terms": {
				Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(termType))),
				Args: graphql.ArgumentConfigMap{
					"taxonomy": {Type: graphql.GraphQLString},
				},
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					it := p.Source.(*rawadmin.ContentItem)
					if len(it.TermIDs) == 0 {
						return []*rawadmin.Term{}, nil
					}
					dl, hasDL := graphql.GetLoader[string, *rawadmin.Term](ctx, "term")
					if !hasDL {
						return []*rawadmin.Term{}, nil
					}
					loaded, err := dl.LoadMany(ctx, it.TermIDs)
					if err != nil {
						return nil, err
					}
					taxFilter, _ := p.Args["taxonomy"].(string)
					var out []*rawadmin.Term
					for _, tm := range loaded {
						if tm != nil && (taxFilter == "" || tm.Taxonomy == taxFilter) {
							out = append(out, tm)
						}
					}
					return out, nil
				},
			},
		}

		// Attach custom fields from matching FieldGroupSpecs
		groups := b.panel.MatchFieldGroups(rawadmin.FieldGroupMatchContext{
			TenantID: tenantID,
			PostType: ct.Slug,
		})
		for _, fg := range groups {
			if !gqlBoolPtrOrTrue(fg.ShowInGraphQL) {
				continue
			}
			for _, f := range fg.Fields {
				fCopy := f
				gqlName := gqlSafeFieldName(fCopy.Name)
				if _, reserved := fields[gqlName]; reserved {
					gqlName = "acf_" + gqlName
				}
				if fd := buildACFFieldDef(typePrefix, fCopy, true); fd != nil {
					fields[gqlName] = fd
				}
				// Expose Pivot Relationship Edges when PivotSubFields are configured!
				if fCopy.Type == rawadmin.ACFRelationship && len(fCopy.PivotSubFields) > 0 {
					pivotFields := graphql.FieldMap{}
					pivPrefix := typePrefix + gqlPascalCase(fCopy.Name) + "Pivot"
					for _, pf := range fCopy.PivotSubFields {
						if pfd := buildACFFieldDef(pivPrefix, pf, false); pfd != nil {
							pivotFields[gqlSafeFieldName(pf.Name)] = pfd
						}
					}
					pivotObj := graphql.NewObject(graphql.ObjectConfig{
						Name:   pivPrefix,
						Fields: pivotFields,
					})
					var nodeType graphql.Type = genericContentType
					if len(fCopy.TargetPostTypes) == 1 {
						if tObj, ok := cptTypes[fCopy.TargetPostTypes[0]]; ok {
							nodeType = tObj
						}
					} else if anyContentUnion != nil {
						nodeType = anyContentUnion
					}
					relEdgeObj := graphql.NewObject(graphql.ObjectConfig{
						Name: typePrefix + gqlPascalCase(fCopy.Name) + "RelationshipEdge",
						Fields: graphql.FieldMap{
							"order":    {Type: graphql.NewNonNull(graphql.GraphQLInt)},
							"targetId": {Type: graphql.NewNonNull(graphql.GraphQLID)},
							"pivot":    {Type: pivotObj},
							"node": {
								Type: nodeType,
								Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
									m := p.Source.(map[string]any)
									tidRef, _ := m["targetId"].(string)
									if dl, hasDL := graphql.GetLoader[string, *rawadmin.ContentItem](ctx, "content"); hasDL && tidRef != "" {
										return dl.Load(ctx, tidRef)
									}
									return nil, nil
								},
							},
						},
					})
					extraTypes = append(extraTypes, pivotObj, relEdgeObj)
					fields[gqlName+"Edges"] = &graphql.FieldDefinition{
						Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(relEdgeObj))),
						Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
							if !principalCanViewField(b.panel, gqlPrincipalFromCtx(ctx), fCopy) {
								return []map[string]any{}, nil
							}
							it := p.Source.(*rawadmin.ContentItem)
							edges := b.panel.GetRelationshipEdges(gqlTenantFromCtx(ctx), it.Type, it.ID, fCopy.Name)
							out := make([]map[string]any, 0, len(edges))
							for _, e := range edges {
								out = append(out, map[string]any{
									"order":    e.Order,
									"targetId": e.TargetID,
									"pivot":    map[string]any(e.PivotFields),
								})
							}
							return out, nil
						},
					}
				}
			}
		}

		for fk, fd := range fields {
			cptObj.AddField(fk, fd)
		}
		extraTypes = append(extraTypes, cptObj)

		// Relay Edge & Connection Types for this CPT
		edgeObj := graphql.NewObject(graphql.ObjectConfig{
			Name: typePrefix + "Edge",
			Fields: graphql.FieldMap{
				"cursor": {Type: graphql.NewNonNull(graphql.GraphQLString)},
				"node":   {Type: graphql.NewNonNull(cptObj)},
			},
		})
		connObj := graphql.NewObject(graphql.ObjectConfig{
			Name: typePrefix + "Connection",
			Fields: graphql.FieldMap{
				"edges":    {Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(edgeObj)))},
				"nodes":    {Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(cptObj)))},
				"facets":   {Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(facetGroupType)))},
				"pageInfo": {Type: graphql.NewNonNull(pageInfoType)},
			},
		})
		extraTypes = append(extraTypes, edgeObj, connObj)

		// Singular Query Field (e.g. `caseStudy(id, slug)`)
		singName := gqlCamelCase(typePrefix)
		queryFields[singName] = &graphql.FieldDefinition{
			Type: cptObj,
			Args: graphql.ArgumentConfigMap{
				"id":   {Type: graphql.GraphQLID},
				"slug": {Type: graphql.GraphQLString},
			},
			Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
				tid := gqlTenantFromCtx(ctx)
				pr := gqlPrincipalFromCtx(ctx)
				idArg, _ := p.Args["id"].(string)
				slugArg, _ := p.Args["slug"].(string)
				cq := rawadmin.ContentQuery{
					TenantID:     tid,
					ContentTypes: []string{ct.Slug},
					PerPage:      1,
					PublicOnly:   pr == nil,
				}
				if pr == nil {
					cq.Statuses = []rawadmin.ContentStatus{rawadmin.StatusPublished}
				}
				if idArg != "" {
					cq.IDs = []string{idArg}
				}
				res, err := b.panel.ExecuteContentQuery(ctx, pr, cq)
				if err != nil {
					return nil, err
				}
				for _, h := range res.Items {
					if slugArg != "" && !strings.EqualFold(h.Item.Slug, slugArg) {
						continue
					}
					cp := h.Item
					return &cp, nil
				}
				if slugArg != "" && idArg == "" {
					allRes, err := b.panel.ExecuteContentQuery(ctx, pr, rawadmin.ContentQuery{
						TenantID:     tid,
						ContentTypes: []string{ct.Slug},
						PerPage:      200,
						PublicOnly:   pr == nil,
						Statuses:     cq.Statuses,
					})
					if err == nil {
						for _, h := range allRes.Items {
							if strings.EqualFold(h.Item.Slug, slugArg) {
								cp := h.Item
								return &cp, nil
							}
						}
					}
				}
				return nil, nil
			},
		}

		// Plural Relay Connection Query Field (e.g. `caseStudies(...)`)
		pluralName := gqlCamelCase(ct.Title)
		if pluralName == "" || pluralName == singName {
			pluralName = singName + "Connection"
		}
		queryFields[pluralName] = &graphql.FieldDefinition{
			Type: graphql.NewNonNull(connObj),
			Args: graphql.ArgumentConfigMap{
				"first":       {Type: graphql.GraphQLInt, DefaultValue: 10},
				"after":       {Type: graphql.GraphQLString},
				"page":        {Type: graphql.GraphQLInt},
				"search":      {Type: graphql.GraphQLString},
				"status":      {Type: graphql.GraphQLString},
				"metaQuery":   {Type: graphql.NewList(graphql.NewNonNull(metaFilterInput))},
				"taxQuery":    {Type: graphql.NewList(graphql.NewNonNull(taxFilterInput))},
				"relQuery":    {Type: graphql.NewList(graphql.NewNonNull(relFilterInput))},
				"sort":        {Type: graphql.NewList(graphql.NewNonNull(sortInput))},
				"facetFields": {Type: graphql.NewList(graphql.NewNonNull(graphql.GraphQLString))},
			},
			Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
				tid := gqlTenantFromCtx(ctx)
				pr := gqlPrincipalFromCtx(ctx)
				first := 10
				if fArg, ok := p.Args["first"].(int); ok && fArg > 0 && fArg <= 100 {
					first = fArg
				}
				after, _ := p.Args["after"].(string)
				pageArg, _ := p.Args["page"].(int)
				searchArg, _ := p.Args["search"].(string)
				statusArg, _ := p.Args["status"].(string)

				cq := rawadmin.ContentQuery{
					TenantID:     tid,
					ContentTypes: []string{ct.Slug},
					Search:       searchArg,
					Page:         max(pageArg, 1),
					PerPage:      first,
					Cursor:       after,
					FacetFields:  toStringSliceAny(p.Args["facetFields"]),
					PublicOnly:   pr == nil,
				}
				if pr == nil {
					cq.Statuses = []rawadmin.ContentStatus{rawadmin.StatusPublished}
				} else if statusArg != "" {
					cq.Statuses = []rawadmin.ContentStatus{rawadmin.ContentStatus(statusArg)}
				}
				if mq := parseGQLMetaQuery(p.Args["metaQuery"]); mq != nil {
					cq.MetaQuery = mq
				}
				if tq := parseGQLTaxQuery(p.Args["taxQuery"]); tq != nil {
					cq.TaxQuery = tq
				}
				if rq := parseGQLRelQuery(p.Args["relQuery"]); len(rq) > 0 {
					cq.RelQuery = rq
				}
				if sq := parseGQLSort(p.Args["sort"]); len(sq) > 0 {
					cq.Sort = sq
				}

				res, err := b.panel.ExecuteContentQuery(ctx, pr, cq)
				if err != nil {
					return nil, err
				}
				nodes := make([]*rawadmin.ContentItem, 0, len(res.Items))
				edges := make([]map[string]any, 0, len(res.Items))
				dl, _ := graphql.GetLoader[string, *rawadmin.ContentItem](ctx, "content")
				for i, h := range res.Items {
					cp := h.Item
					if dl != nil {
						dl.Prime(cp.ID, &cp)
					}
					nodes = append(nodes, &cp)
					cur := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%s:%d", cp.ID, i)))
					edges = append(edges, map[string]any{
						"cursor": cur,
						"node":   &cp,
					})
				}
				facetGroups := make([]map[string]any, 0, len(res.Facets))
				facetKeys := make([]string, 0, len(res.Facets))
				for fk := range res.Facets {
					facetKeys = append(facetKeys, fk)
				}
				sort.Strings(facetKeys)
				for _, fk := range facetKeys {
					bks := make([]map[string]any, 0, len(res.Facets[fk]))
					for _, bk := range res.Facets[fk] {
						bks = append(bks, map[string]any{"value": bk.Value, "label": bk.Label, "count": bk.Count})
					}
					facetGroups = append(facetGroups, map[string]any{"field": fk, "buckets": bks})
				}
				endCursor := res.NextCursor
				if endCursor == "" && len(edges) > 0 {
					endCursor, _ = edges[len(edges)-1]["cursor"].(string)
				}
				return map[string]any{
					"edges":  edges,
					"nodes":  nodes,
					"facets": facetGroups,
					"pageInfo": map[string]any{
						"hasNextPage":   res.HasMore,
						"endCursor":     endCursor,
						"total":         res.Total,
						"page":          res.Page,
						"totalPages":    res.TotalPages,
						"queryStrategy": res.QueryStrategy,
					},
				}, nil
			},
		}
	}

	// 5. Options Pages on Root Query
	for _, opSpec := range b.panel.OptionsPages(tenantID) {
		op := opSpec
		optTypeName := gqlPascalCase(op.Slug) + "Options"
		optFields := graphql.FieldMap{
			"slug": {
				Type:    graphql.NewNonNull(graphql.GraphQLString),
				Resolve: func(_ context.Context, _ graphql.ResolveParams) (any, error) { return op.Slug, nil },
			},
		}
		for _, fg := range b.panel.MatchFieldGroups(rawadmin.FieldGroupMatchContext{TenantID: tenantID, OptionsPage: op.Slug}) {
			if !gqlBoolPtrOrTrue(fg.ShowInGraphQL) {
				continue
			}
			for _, f := range fg.Fields {
				if fd := buildACFFieldDef(optTypeName, f, false); fd != nil {
					optFields[gqlSafeFieldName(f.Name)] = fd
				}
			}
		}
		optObj := graphql.NewObject(graphql.ObjectConfig{
			Name:   optTypeName,
			Fields: optFields,
		})
		extraTypes = append(extraTypes, optObj)
		queryFields[gqlCamelCase(op.Slug)+"Options"] = &graphql.FieldDefinition{
			Type: optObj,
			Resolve: func(ctx context.Context, _ graphql.ResolveParams) (any, error) {
				tid := gqlTenantFromCtx(ctx)
				pr := gqlPrincipalFromCtx(ctx)
				if !op.ShowInREST && pr == nil {
					return nil, errors.New("authentication required for private options page")
				}
				return b.panel.GetOptionsValues(tid, op.Slug), nil
			},
		}
	}

	// 6. Capability- & Field-RBAC-Gated Root Mutations
	mutationType := graphql.NewObject(graphql.ObjectConfig{
		Name: "Mutation",
		Fields: graphql.FieldMap{
			"saveContent": {
				Type: graphql.NewNonNull(genericContentType),
				Args: graphql.ArgumentConfigMap{
					"type":    {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"id":      {Type: graphql.GraphQLID},
					"title":   {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"slug":    {Type: graphql.GraphQLString},
					"status":  {Type: graphql.GraphQLString},
					"excerpt": {Type: graphql.GraphQLString},
					"termIds": {Type: graphql.NewList(graphql.NewNonNull(graphql.GraphQLID))},
					"fields":  {Type: graphql.GraphQLJSON},
				},
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					pr := gqlPrincipalFromCtx(ctx)
					if pr == nil {
						return nil, rawadmin.ErrUnauthenticated
					}
					cType, _ := p.Args["type"].(string)
					idArg, _ := p.Args["id"].(string)
					titleArg, _ := p.Args["title"].(string)
					slugArg, _ := p.Args["slug"].(string)
					statusArg, _ := p.Args["status"].(string)
					excerptArg, _ := p.Args["excerpt"].(string)
					fieldsMap, _ := p.Args["fields"].(map[string]any)
					saved, err := b.panel.SaveContent(ctx, pr, cType, idArg, rawadmin.ContentInput{
						Title:   titleArg,
						Slug:    slugArg,
						Status:  rawadmin.ContentStatus(statusArg),
						Excerpt: excerptArg,
						TermIDs: toStringSliceAny(p.Args["termIds"]),
						Fields:  fieldsMap,
					})
					if err != nil {
						return nil, err
					}
					return &saved, nil
				},
			},
			"deleteContent": {
				Type: graphql.NewNonNull(graphql.GraphQLBoolean),
				Args: graphql.ArgumentConfigMap{
					"type": {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"id":   {Type: graphql.NewNonNull(graphql.GraphQLID)},
				},
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					pr := gqlPrincipalFromCtx(ctx)
					if pr == nil {
						return false, rawadmin.ErrUnauthenticated
					}
					cType, _ := p.Args["type"].(string)
					idArg, _ := p.Args["id"].(string)
					if err := b.panel.DeleteContent(ctx, pr, cType, idArg, true); err != nil {
						return false, err
					}
					return true, nil
				},
			},
			"saveOptions": {
				Type: graphql.NewNonNull(graphql.GraphQLJSON),
				Args: graphql.ArgumentConfigMap{
					"page":   {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"values": {Type: graphql.NewNonNull(graphql.GraphQLJSON)},
				},
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					pr := gqlPrincipalFromCtx(ctx)
					if pr == nil {
						return nil, rawadmin.ErrUnauthenticated
					}
					pageSlug, _ := p.Args["page"].(string)
					vals, _ := p.Args["values"].(map[string]any)
					saved, err := b.panel.SaveOptionsValues(ctx, pr, pageSlug, vals)
					if err != nil {
						return nil, err
					}
					return map[string]any(saved), nil
				},
			},
			"saveObjectMeta": {
				Type: graphql.NewNonNull(graphql.GraphQLJSON),
				Args: graphql.ArgumentConfigMap{
					"kind":     {Type: graphql.NewNonNull(graphql.GraphQLString)},
					"subtype":  {Type: graphql.GraphQLString},
					"objectId": {Type: graphql.NewNonNull(graphql.GraphQLID)},
					"values":   {Type: graphql.NewNonNull(graphql.GraphQLJSON)},
				},
				Resolve: func(ctx context.Context, p graphql.ResolveParams) (any, error) {
					pr := gqlPrincipalFromCtx(ctx)
					if pr == nil {
						return nil, rawadmin.ErrUnauthenticated
					}
					kindArg, _ := p.Args["kind"].(string)
					subArg, _ := p.Args["subtype"].(string)
					objID, _ := p.Args["objectId"].(string)
					vals, _ := p.Args["values"].(map[string]any)
					saved, err := b.panel.SaveObjectMeta(ctx, pr, rawadmin.ObjectMetaTarget{
						Kind:     kindArg,
						Subtype:  subArg,
						ObjectID: objID,
						TenantID: pr.TenantID,
					}, vals)
					if err != nil {
						return nil, err
					}
					return map[string]any(saved), nil
				},
			},
		},
	})

	queryType := graphql.NewObject(graphql.ObjectConfig{
		Name:   "Query",
		Fields: queryFields,
	})

	schema, err := graphql.NewSchema(graphql.SchemaConfig{
		Query:    queryType,
		Mutation: mutationType,
		Types:    extraTypes,
		MaxDepth: b.securityPolicy.MaxDepth,
	})
	if err != nil {
		return nil, err
	}
	return &compiledGraphQLBundle{
		fingerprint: fp,
		schema:      schema,
		sdl:         renderGraphQLSchemaSDL(schema),
	}, nil
}

func (b *AdminGraphQLBridge) redactedObjectMeta(ctx context.Context, target rawadmin.ObjectMetaTarget) map[string]any {
	tid := gqlTenantFromCtx(ctx)
	pr := gqlPrincipalFromCtx(ctx)
	target.TenantID = tid
	raw := b.panel.GetObjectMeta(tid, target)
	if len(raw) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(raw))
	for k, v := range raw {
		out[k] = v
	}
	for _, fg := range b.panel.MatchObjectMetaFieldGroups(target, nil) {
		for _, f := range fg.Fields {
			if !principalCanViewField(b.panel, pr, f) {
				delete(out, f.Name)
			}
		}
	}
	return out
}

func toStringSliceAny(v any) []string {
	switch tv := v.(type) {
	case nil:
		return nil
	case []string:
		return slices.Clone(tv)
	case []any:
		out := make([]string, 0, len(tv))
		for _, elem := range tv {
			if s := strings.TrimSpace(fmt.Sprint(elem)); s != "" && elem != nil {
				out = append(out, s)
			}
		}
		return out
	case string:
		if strings.TrimSpace(tv) == "" {
			return nil
		}
		return []string{strings.TrimSpace(tv)}
	default:
		return nil
	}
}

func toMapSliceAny(v any) []map[string]any {
	switch tv := v.(type) {
	case []map[string]any:
		return tv
	case []any:
		out := make([]map[string]any, 0, len(tv))
		for _, elem := range tv {
			if m, ok := elem.(map[string]any); ok {
				out = append(out, m)
			} else if r, ok := elem.(rawadmin.Record); ok {
				out = append(out, map[string]any(r))
			}
		}
		return out
	default:
		return []map[string]any{}
	}
}

func parseGQLMetaQuery(raw any) *rawadmin.MetaQueryGroup {
	items := toMapSliceAny(raw)
	if len(items) == 0 {
		return nil
	}
	clauses := make([]rawadmin.MetaClause, 0, len(items))
	for _, m := range items {
		fld, _ := m["field"].(string)
		if fld == "" {
			continue
		}
		op, _ := m["operator"].(string)
		if op == "" {
			op = "="
		}
		typ, _ := m["type"].(string)
		clauses = append(clauses, rawadmin.MetaClause{
			Field:    fld,
			Operator: op,
			Value:    m["value"],
			Type:     typ,
		})
	}
	if len(clauses) == 0 {
		return nil
	}
	return &rawadmin.MetaQueryGroup{Relation: "AND", Clauses: clauses}
}

func parseGQLTaxQuery(raw any) *rawadmin.TaxQueryGroup {
	items := toMapSliceAny(raw)
	if len(items) == 0 {
		return nil
	}
	clauses := make([]rawadmin.TaxClause, 0, len(items))
	for _, m := range items {
		tax, _ := m["taxonomy"].(string)
		if tax == "" {
			continue
		}
		fld, _ := m["field"].(string)
		if fld == "" {
			fld = "slug"
		}
		op, _ := m["operator"].(string)
		if op == "" {
			op = "IN"
		}
		clauses = append(clauses, rawadmin.TaxClause{
			Taxonomy: tax,
			Field:    fld,
			Terms:    toStringSliceAny(m["terms"]),
			Operator: op,
		})
	}
	if len(clauses) == 0 {
		return nil
	}
	return &rawadmin.TaxQueryGroup{Relation: "AND", Clauses: clauses}
}

func parseGQLRelQuery(raw any) []rawadmin.RelClause {
	items := toMapSliceAny(raw)
	if len(items) == 0 {
		return nil
	}
	var out []rawadmin.RelClause
	for _, m := range items {
		fld, _ := m["field"].(string)
		dir, _ := m["direction"].(string)
		tids := toStringSliceAny(m["targetIds"])
		if len(tids) == 0 {
			continue
		}
		out = append(out, rawadmin.RelClause{
			Field:     fld,
			Direction: dir,
			TargetIDs: tids,
		})
	}
	return out
}

func parseGQLSort(raw any) []rawadmin.ContentSortSpec {
	items := toMapSliceAny(raw)
	if len(items) == 0 {
		return nil
	}
	var out []rawadmin.ContentSortSpec
	for _, m := range items {
		fld, _ := m["field"].(string)
		if fld == "" {
			continue
		}
		desc, _ := m["desc"].(bool)
		num, _ := m["numeric"].(bool)
		out = append(out, rawadmin.ContentSortSpec{Field: fld, Desc: desc, Numeric: num})
	}
	return out
}

func formatGQLTypeRef(t graphql.Type) string {
	switch tv := t.(type) {
	case *graphql.NonNullType:
		return formatGQLTypeRef(tv.OfType) + "!"
	case *graphql.ListType:
		return "[" + formatGQLTypeRef(tv.OfType) + "]"
	default:
		if t == nil {
			return "JSON"
		}
		return t.Name()
	}
}

func renderGraphQLSchemaSDL(s *graphql.Schema) string {
	if s == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("scalar JSON\n\n")
	for _, t := range s.Types() {
		name := t.Name()
		if strings.HasPrefix(name, "__") || slices.Contains([]string{"String", "Int", "Float", "Boolean", "ID", "JSON"}, name) {
			continue
		}
		switch tv := t.(type) {
		case *graphql.ObjectType:
			fmt.Fprintf(&b, "type %s {\n", name)
			fmap := tv.Fields()
			fnames := make([]string, 0, len(fmap))
			for fn := range fmap {
				fnames = append(fnames, fn)
			}
			sort.Strings(fnames)
			for _, fn := range fnames {
				fd := fmap[fn]
				if len(fd.Args) == 0 {
					fmt.Fprintf(&b, "  %s: %s\n", fn, formatGQLTypeRef(fd.Type))
				} else {
					anames := make([]string, 0, len(fd.Args))
					for an := range fd.Args {
						anames = append(anames, an)
					}
					sort.Strings(anames)
					var argParts []string
					for _, an := range anames {
						argParts = append(argParts, fmt.Sprintf("%s: %s", an, formatGQLTypeRef(fd.Args[an].Type)))
					}
					fmt.Fprintf(&b, "  %s(%s): %s\n", fn, strings.Join(argParts, ", "), formatGQLTypeRef(fd.Type))
				}
			}
			b.WriteString("}\n\n")
		case *graphql.UnionType:
			var members []string
			for _, m := range tv.Types() {
				members = append(members, m.Name())
			}
			fmt.Fprintf(&b, "union %s = %s\n\n", name, strings.Join(members, " | "))
		case *graphql.InputObjectType:
			fmt.Fprintf(&b, "input %s {\n", name)
			fmap := tv.Fields()
			fnames := make([]string, 0, len(fmap))
			for fn := range fmap {
				fnames = append(fnames, fn)
			}
			sort.Strings(fnames)
			for _, fn := range fnames {
				fmt.Fprintf(&b, "  %s: %s\n", fn, formatGQLTypeRef(fmap[fn].Type))
			}
			b.WriteString("}\n\n")
		}
	}
	_ = strconv.IntSize
	return b.String()
}
