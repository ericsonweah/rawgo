package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// --- Granular Field-Level Diffs & V10 3-Way Staging Flattening ---

// formatGranularRecordDiff compares two custom-field Records recursively (including nested groups,
// repeater rows, flexible content layouts, and typed value objects) and returns the count of changed
// top-level keys plus human-readable unified diff lines.
func formatGranularRecordDiff(a, b Record, prefix string) (int, []string) {
	flatA := flattenRecordMap(a, prefix)
	flatB := flattenRecordMap(b, prefix)

	allPaths := make(map[string]bool, len(flatA)+len(flatB))
	topChanged := make(map[string]bool)
	for k := range flatA {
		allPaths[k] = true
	}
	for k := range flatB {
		allPaths[k] = true
	}
	sortedPaths := make([]string, 0, len(allPaths))
	for k := range allPaths {
		sortedPaths = append(sortedPaths, k)
	}
	slices.Sort(sortedPaths)

	var lines []string
	for _, p := range sortedPaths {
		va, okA := flatA[p]
		vb, okB := flatB[p]
		if okA && okB && va == vb {
			continue
		}
		topKey := topSegmentOfPath(strings.TrimPrefix(p, prefix))
		if topKey != "" {
			topChanged[topKey] = true
		}
		switch {
		case !okA && okB:
			lines = append(lines, fmt.Sprintf("+ field.%s: %s", p, vb))
		case okA && !okB:
			lines = append(lines, fmt.Sprintf("- field.%s: %s", p, va))
		default:
			lines = append(lines,
				fmt.Sprintf("- field.%s: %s", p, va),
				fmt.Sprintf("+ field.%s: %s", p, vb),
			)
		}
	}
	return len(topChanged), lines
}

// formatFlattenedRecordLines renders a deterministic sorted list of `field.<path>: <json>` lines
// for V10 3-way LCS staging diffs so concurrent edits to different custom fields merge cleanly.
func formatFlattenedRecordLines(rec Record, prefix string) []string {
	flat := flattenRecordMap(rec, prefix)
	keys := make([]string, 0, len(flat))
	for k := range flat {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, fmt.Sprintf("%s: %s", k, flat[k]))
	}
	return out
}

func topSegmentOfPath(p string) string {
	p = strings.TrimPrefix(p, ".")
	for i, r := range p {
		if r == '.' || r == '[' {
			return p[:i]
		}
	}
	return p
}

func flattenRecordMap(rec Record, prefix string) map[string]string {
	out := make(map[string]string)
	if len(rec) == 0 {
		return out
	}
	keys := make([]string, 0, len(rec))
	for k := range rec {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		flattenAnyInto(out, path, rec[k])
	}
	return out
}

func flattenAnyInto(dst map[string]string, path string, val any) {
	if val == nil {
		return
	}
	switch v := val.(type) {
	case Record:
		if len(v) == 0 {
			dst[path] = "{}"
			return
		}
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			flattenAnyInto(dst, path+"."+k, v[k])
		}
	case map[string]any:
		flattenAnyInto(dst, path, Record(v))
	case []any:
		if len(v) == 0 {
			dst[path] = "[]"
			return
		}
		// Check if slice contains structured rows/layouts vs scalar list.
		hasMaps := false
		for _, elem := range v {
			switch elem.(type) {
			case map[string]any, Record:
				hasMaps = true
			}
		}
		if !hasMaps {
			raw, _ := json.Marshal(v)
			dst[path] = string(raw)
			return
		}
		for idx, elem := range v {
			rowPrefix := fmt.Sprintf("%s[%d]", path, idx)
			switch m := elem.(type) {
			case map[string]any:
				if lay := strOrEmpty(m["acf_fc_layout"]); lay != "" {
					rowPrefix = fmt.Sprintf("%s[%d](%s)", path, idx, lay)
				}
				flattenAnyInto(dst, rowPrefix, Record(m))
			case Record:
				if lay := strOrEmpty(m["acf_fc_layout"]); lay != "" {
					rowPrefix = fmt.Sprintf("%s[%d](%s)", path, idx, lay)
				}
				flattenAnyInto(dst, rowPrefix, m)
			default:
				flattenAnyInto(dst, rowPrefix, elem)
			}
		}
	case []Record:
		for idx, r := range v {
			rowPrefix := fmt.Sprintf("%s[%d]", path, idx)
			if lay := strOrEmpty(r["acf_fc_layout"]); lay != "" {
				rowPrefix = fmt.Sprintf("%s[%d](%s)", path, idx, lay)
			}
			flattenAnyInto(dst, rowPrefix, r)
		}
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			dst[path] = fmt.Sprint(v)
		} else {
			dst[path] = string(raw)
		}
	}
}

// --- WXR 1.2 Custom PostMeta & TermMeta Serialization ---

func writeWXRTermMetaXML(b *strings.Builder, indent string, meta Record) {
	writeWXRMetaTagXML(b, indent, "wp:termmeta", meta)
}

func writeWXRPostMetaXML(b *strings.Builder, indent string, fields Record) {
	writeWXRMetaTagXML(b, indent, "wp:postmeta", fields)
}

func writeWXRMetaTagXML(b *strings.Builder, indent, tagName string, rec Record) {
	if len(rec) == 0 {
		return
	}
	keys := make([]string, 0, len(rec))
	for k := range rec {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		val := rec[k]
		if val == nil {
			continue
		}
		var strVal string
		switch v := val.(type) {
		case string:
			strVal = v
		case bool, int, int64, float64, json.Number:
			strVal = fmt.Sprint(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				continue
			}
			strVal = string(raw)
		}
		fmt.Fprintf(b, "%s<%s>\n", indent, tagName)
		fmt.Fprintf(b, "%s  <wp:meta_key>%s</wp:meta_key>\n", indent, wrapXMLCDATA(k))
		fmt.Fprintf(b, "%s  <wp:meta_value>%s</wp:meta_value>\n", indent, wrapXMLCDATA(strVal))
		fmt.Fprintf(b, "%s</%s>\n", indent, tagName)
	}
}

func decodeWXRMetaPairs(pairs []wxrMetaPair) Record {
	if len(pairs) == 0 {
		return nil
	}
	out := make(Record)
	for _, p := range pairs {
		k := strings.TrimSpace(p.Key)
		// Skip internal WordPress edit locks while keeping meaningful ACF/custom meta keys.
		if k == "" || k == "_edit_lock" || k == "_edit_last" {
			continue
		}
		val := strings.TrimSpace(p.Value)
		if (strings.HasPrefix(val, "{") && strings.HasSuffix(val, "}")) ||
			(strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]")) {
			var parsed any
			if json.Unmarshal([]byte(val), &parsed) == nil {
				out[k] = parsed
				continue
			}
		}
		out[k] = p.Value
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// --- Interactive Visual Schema Graph Snapshot ---

// SchemaGraphAction describes a 1-click contextual studio action on a graph node.
type SchemaGraphAction struct {
	Label  string `json:"label"`
	Href   string `json:"href"`
	Action string `json:"action,omitempty"`
}

// SchemaGraphNode represents an entity type, taxonomy, field group, options page, form, or meta target in the ER graph.
type SchemaGraphNode struct {
	ID           string              `json:"id"`
	Kind         string              `json:"kind"` // post_type | taxonomy | field_group | options_page | public_form | meta_target | resource
	Slug         string              `json:"slug"`
	Title        string              `json:"title"`
	Subtitle     string              `json:"subtitle,omitempty"`
	Icon         string              `json:"icon,omitempty"`
	EntryCount   int                 `json:"entry_count"`
	FieldCount   int                 `json:"field_count"`
	Badges       []string            `json:"badges,omitempty"`
	EditURL      string              `json:"edit_url,omitempty"`
	Fields       []string            `json:"fields,omitempty"`
	QuickActions []SchemaGraphAction `json:"quick_actions,omitempty"`
}

// SchemaGraphEdge represents a relationship, taxonomy attachment, field-group assignment, or form target edge.
type SchemaGraphEdge struct {
	ID            string `json:"id"`
	From          string `json:"from"`
	To            string `json:"to"`
	Kind          string `json:"kind"` // field_group_location | taxonomy_attachment | relationship | bidirectional | public_form_target
	Label         string `json:"label,omitempty"`
	Cardinality   string `json:"cardinality,omitempty"` // 1:1 | 1:N | M:N
	Bidirectional bool   `json:"bidirectional,omitempty"`
	HasPivot      bool   `json:"has_pivot,omitempty"`
}

// SchemaGraphSnapshot provides the complete entity-relationship topology for the Visual Modeling Studio SVG Graph.
type SchemaGraphSnapshot struct {
	Nodes       []SchemaGraphNode `json:"nodes"`
	Edges       []SchemaGraphEdge `json:"edges"`
	GeneratedAt time.Time         `json:"generated_at"`
}

// BuildSchemaGraph assembles the live Entity-Relationship & Schema Graph across all Post Types, Taxonomies,
// Field Groups, Options Pages, Front-End Forms, Back-Office Resources, Object Meta targets, and Relationships.
func (p *Panel) BuildSchemaGraph(tenantID string) SchemaGraphSnapshot {
	tid := strings.TrimSpace(tenantID)
	cptCounts := make(map[string]int)
	taxCounts := make(map[string]int)
	userCount := 0
	commentCount := 0

	if p.cms != nil {
		p.cms.mu.RLock()
		for _, it := range p.cms.Content {
			if (tid == "" || it.TenantID == "" || it.TenantID == tid) && it.Status != StatusTrash {
				cptCounts[it.Type]++
			}
		}
		for _, tm := range p.cms.Terms {
			if tid == "" || tm.TenantID == "" || tm.TenantID == tid {
				taxCounts[tm.Taxonomy]++
			}
		}
		for _, u := range p.cms.Users {
			if tid == "" || u.TenantID == "" || u.TenantID == tid {
				userCount++
			}
		}
		for _, cm := range p.cms.Comments {
			if tid == "" || cm.TenantID == "" || cm.TenantID == tid {
				commentCount++
			}
		}
		p.cms.mu.RUnlock()
	}

	var nodes []SchemaGraphNode
	var edges []SchemaGraphEdge
	nodeExists := make(map[string]bool)

	addNode := func(n SchemaGraphNode) {
		if nodeExists[n.ID] {
			return
		}
		nodeExists[n.ID] = true
		nodes = append(nodes, n)
	}

	// 1. Post Types
	for _, ct := range p.ContentTypes() {
		id := "cpt:" + ct.Slug
		var badges []string
		if ct.Dynamic {
			badges = append(badges, "Dynamic CPT")
		} else {
			badges = append(badges, "Built-in")
		}
		if ct.Hierarchical {
			badges = append(badges, "Hierarchical")
		}
		if ct.DedicatedTable {
			badges = append(badges, "Dedicated SQL Table")
		}
		if boolPtrOrTrue(ct.ShowInGraphQL) || boolPtrOrTrue(ct.Public) {
			badges = append(badges, "REST + GraphQL")
		}
		addNode(SchemaGraphNode{
			ID:         id,
			Kind:       "post_type",
			Slug:       ct.Slug,
			Title:      ct.Title,
			Subtitle:   "/" + strings.TrimPrefix(ct.Slug, "/"),
			Icon:       firstNonEmpty(ct.MenuIcon, "file-text"),
			EntryCount: cptCounts[ct.Slug],
			FieldCount: len(ct.Fields),
			Badges:     badges,
			EditURL:    fmt.Sprintf("%s/acf/post-types?edit=%s", p.prefix, ct.Slug),
			QuickActions: []SchemaGraphAction{
				{Label: "+ Add Field Group", Href: fmt.Sprintf("%s/acf/field-groups?for_post_type=%s", p.prefix, ct.Slug)},
				{Label: "+ Attach Taxonomy", Href: fmt.Sprintf("%s/acf/taxonomies?attach_cpt=%s", p.prefix, ct.Slug)},
				{Label: "Inspect Go/GraphQL Types", Href: fmt.Sprintf("%s/acf/tools?focus=%s", p.prefix, ct.Slug)},
			},
		})
	}

	// 2. Taxonomies
	for _, tx := range p.Taxonomies() {
		id := "tax:" + tx.Slug
		var badges []string
		if tx.Hierarchical {
			badges = append(badges, "Tree")
		} else {
			badges = append(badges, "Flat")
		}
		if tx.Exclusive {
			badges = append(badges, "Single-Select")
		}
		addNode(SchemaGraphNode{
			ID:         id,
			Kind:       "taxonomy",
			Slug:       tx.Slug,
			Title:      tx.Title,
			Subtitle:   "Taxonomy",
			Icon:       "tag",
			EntryCount: taxCounts[tx.Slug],
			Badges:     badges,
			EditURL:    fmt.Sprintf("%s/taxonomies?taxonomy=%s", p.prefix, tx.Slug),
			QuickActions: []SchemaGraphAction{
				{Label: "+ Add Term Meta", Href: fmt.Sprintf("%s/acf/field-groups?for_taxonomy=%s", p.prefix, tx.Slug)},
			},
		})
		for _, obj := range tx.ObjectTypes {
			targetNode := "cpt:" + Slugify(obj)
			if obj == "user" || obj == "media" {
				targetNode = "meta:" + obj
			} else if strings.HasPrefix(obj, "resource:") {
				targetNode = "res:" + strings.TrimPrefix(obj, "resource:")
			}
			card := "M:N"
			if tx.Exclusive {
				card = "1:N"
			}
			edges = append(edges, SchemaGraphEdge{
				ID:          fmt.Sprintf("edge_tax_%s_%s", tx.Slug, obj),
				From:        id,
				To:          targetNode,
				Kind:        "taxonomy_attachment",
				Label:       "classifies",
				Cardinality: card,
			})
		}
	}

	// 3. Options Pages
	for _, op := range p.OptionsPages(tid) {
		addNode(SchemaGraphNode{
			ID:         "opt:" + op.Slug,
			Kind:       "options_page",
			Slug:       op.Slug,
			Title:      op.PageTitle,
			Subtitle:   "Singleton Options",
			Icon:       firstNonEmpty(op.Icon, "sliders"),
			EntryCount: 1,
			Badges:     []string{"Singleton"},
			EditURL:    fmt.Sprintf("%s/options/%s", p.prefix, op.Slug),
			QuickActions: []SchemaGraphAction{
				{Label: "+ Add Field Group", Href: fmt.Sprintf("%s/acf/field-groups?for_options=%s", p.prefix, op.Slug)},
			},
		})
	}

	// 4. Universal Object Meta Targets (Users, Media, Comments, Nav Menus) & Registered Resources
	addNode(SchemaGraphNode{
		ID:         "meta:user",
		Kind:       "meta_target",
		Slug:       "user",
		Title:      "Users & Profiles",
		Subtitle:   "Object Meta Target",
		Icon:       "users",
		EntryCount: userCount,
		EditURL:    p.prefix + "/users",
	})
	addNode(SchemaGraphNode{
		ID:       "meta:media",
		Kind:     "meta_target",
		Slug:     "media",
		Title:    "Media Attachments",
		Subtitle: "Object Meta Target",
		Icon:     "image",
		EditURL:  p.prefix + "/media",
	})
	addNode(SchemaGraphNode{
		ID:         "meta:comment",
		Kind:       "meta_target",
		Slug:       "comment",
		Title:      "Comments & Reviews",
		Subtitle:   "Object Meta Target",
		Icon:       "message-square",
		EntryCount: commentCount,
		EditURL:    p.prefix + "/comments",
	})
	addNode(SchemaGraphNode{
		ID:       "meta:nav_menu_item",
		Kind:     "meta_target",
		Slug:     "nav_menu_item",
		Title:    "Nav Menu Items",
		Subtitle: "Object Meta Target",
		Icon:     "menu",
		EditURL:  p.prefix + "/menus",
	})
	for _, sp := range p.Resources() {
		addNode(SchemaGraphNode{
			ID:         "res:" + sp.Slug,
			Kind:       "resource",
			Slug:       sp.Slug,
			Title:      sp.Title,
			Subtitle:   "Back-Office Resource",
			Icon:       "database",
			FieldCount: len(sp.Fields),
			EditURL:    fmt.Sprintf("%s/resources/%s", p.prefix, sp.Slug),
		})
	}

	// 5. Field Groups & Relational Field Edges
	for _, fg := range p.FieldGroups(tid) {
		fgNodeID := "fg:" + fg.Slug
		fieldSummaries := make([]string, 0, len(fg.Fields))
		for _, f := range fg.Fields {
			fieldSummaries = append(fieldSummaries, fmt.Sprintf("%s (%s)", f.Name, f.Type))
		}
		var badges []string
		badges = append(badges, fmt.Sprintf("v%d", max(1, fg.Version)))
		if fg.Position != "" {
			badges = append(badges, fg.Position)
		}
		if !fg.Active {
			badges = append(badges, "Inactive")
		}
		addNode(SchemaGraphNode{
			ID:         fgNodeID,
			Kind:       "field_group",
			Slug:       fg.Slug,
			Title:      fg.Title,
			Subtitle:   fmt.Sprintf("%d fields", len(fg.Fields)),
			Icon:       "layers",
			FieldCount: len(fg.Fields),
			Fields:     fieldSummaries,
			Badges:     badges,
			EditURL:    fmt.Sprintf("%s/acf/field-groups/%s", p.prefix, fg.Slug),
			QuickActions: []SchemaGraphAction{
				{Label: "Edit Schema", Href: fmt.Sprintf("%s/acf/field-groups/%s", p.prefix, fg.Slug)},
				{Label: "Inspect Go Structs", Href: fmt.Sprintf("%s/acf/tools?group=%s", p.prefix, fg.Slug)},
			},
		})

		attachedTargets := resolveFieldGroupTargetNodeIDs(fg, p.ContentTypes(), p.Taxonomies())
		for _, tgtID := range attachedTargets {
			edges = append(edges, SchemaGraphEdge{
				ID:          fmt.Sprintf("edge_fg_%s_%s", fg.Slug, tgtID),
				From:        fgNodeID,
				To:          tgtID,
				Kind:        "field_group_location",
				Label:       fg.Position,
				Cardinality: "1:1",
			})
		}

		// Emit relationship / post_object / taxonomy / user / image edges from source entities to target entities!
		for _, f := range fg.Fields {
			if f.Type != ACFRelationship && f.Type != ACFPostObject && f.Type != ACFUser && f.Type != ACFTaxonomy {
				continue
			}
			card := "1:N"
			if f.Type == ACFRelationship || f.Multiple {
				card = "M:N"
			} else if f.MaxItems == 1 && !f.Multiple {
				card = "1:1"
			}
			var relTargets []string
			switch f.Type {
			case ACFUser:
				relTargets = append(relTargets, "meta:user")
			case ACFTaxonomy:
				if f.TargetTaxonomy != "" {
					relTargets = append(relTargets, "tax:"+Slugify(f.TargetTaxonomy))
				}
			default:
				for _, pt := range f.TargetPostTypes {
					relTargets = append(relTargets, "cpt:"+Slugify(pt))
				}
				for _, ot := range f.TargetObjectTypes {
					switch {
					case ot == "user" || ot == "media":
						relTargets = append(relTargets, "meta:"+ot)
					case strings.HasPrefix(ot, "term:"):
						relTargets = append(relTargets, "tax:"+strings.TrimPrefix(ot, "term:"))
					case strings.HasPrefix(ot, "resource:"):
						relTargets = append(relTargets, "res:"+strings.TrimPrefix(ot, "resource:"))
					default:
						relTargets = append(relTargets, "cpt:"+Slugify(ot))
					}
				}
				if len(relTargets) == 0 {
					relTargets = append(relTargets, "cpt:post")
				}
			}
			srcNodes := attachedTargets
			if len(srcNodes) == 0 {
				srcNodes = []string{fgNodeID}
			}
			for _, srcID := range srcNodes {
				for _, dstID := range relTargets {
					kind := "relationship"
					if f.BidirectionalTargetField != "" {
						kind = "bidirectional"
					}
					edges = append(edges, SchemaGraphEdge{
						ID:            fmt.Sprintf("edge_rel_%s_%s_%s_%s", fg.Slug, f.Name, srcID, dstID),
						From:          srcID,
						To:            dstID,
						Kind:          kind,
						Label:         f.Name,
						Cardinality:   card,
						Bidirectional: f.BidirectionalTargetField != "",
						HasPivot:      len(f.PivotSubFields) > 0,
					})
				}
			}
		}
	}

	// 6. Front-End Submission Forms
	for _, pf := range p.PublicSubmissionForms(tid) {
		pfNodeID := "form:" + pf.Slug
		addNode(SchemaGraphNode{
			ID:         pfNodeID,
			Kind:       "public_form",
			Slug:       pf.Slug,
			Title:      pf.Title,
			Subtitle:   "Front-End Form",
			Icon:       "inbox",
			FieldCount: len(pf.FieldGroupSlugs),
			Badges:     []string{string(pf.DefaultStatus)},
			EditURL:    fmt.Sprintf("%s/acf/forms?edit=%s", p.prefix, pf.Slug),
		})
		if pf.PostType != "" {
			edges = append(edges, SchemaGraphEdge{
				ID:          fmt.Sprintf("edge_form_%s_%s", pf.Slug, pf.PostType),
				From:        pfNodeID,
				To:          "cpt:" + Slugify(pf.PostType),
				Kind:        "public_form_target",
				Label:       "submits " + string(pf.DefaultStatus),
				Cardinality: "N:1",
			})
		}
	}

	return SchemaGraphSnapshot{
		Nodes:       nodes,
		Edges:       edges,
		GeneratedAt: time.Now().UTC(),
	}
}

func resolveFieldGroupTargetNodeIDs(fg FieldGroupSpec, cpts []ContentTypeSpec, taxes []TaxonomySpec) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, grp := range fg.LocationGroups {
		for _, r := range grp {
			op := r.Operator
			if op != "" && op != "==" {
				continue
			}
			val := strings.TrimSpace(r.Value)
			switch r.Param {
			case "post_type":
				if val == "all" || val == "*" {
					for _, ct := range cpts {
						add("cpt:" + ct.Slug)
					}
				} else if val != "" {
					add("cpt:" + Slugify(val))
				}
			case "options_page":
				if val != "" {
					add("opt:" + Slugify(val))
				}
			case "taxonomy_term":
				if val == "all" || val == "*" {
					for _, tx := range taxes {
						add("tax:" + tx.Slug)
					}
				} else if val != "" {
					add("tax:" + Slugify(val))
				}
			case "user_form", "user_profile":
				add("meta:user")
			case "attachment", "media":
				add("meta:media")
			case "comment":
				add("meta:comment")
			case "nav_menu_item":
				add("meta:nav_menu_item")
			case "resource":
				if val != "" {
					add("res:" + Slugify(val))
				}
			case "object_meta":
				switch val {
				case "user", "media", "comment", "nav_menu_item":
					add("meta:" + val)
				}
			}
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// --- Schema Impact Analyzer & Safe Field Migration Engine ---

// SchemaImpactReport details every stored record, template binding, formula, clone, condition, and form
// referencing a field before rename, type conversion, or deletion.
type SchemaImpactReport struct {
	GroupSlug            string   `json:"group_slug"`
	FieldName            string   `json:"field_name"`
	FieldType            string   `json:"field_type,omitempty"`
	ContentRecordsCount  int      `json:"content_records_count"`
	TermMetaCount        int      `json:"term_meta_count"`
	UserMetaCount        int      `json:"user_meta_count"`
	CommentMetaCount     int      `json:"comment_meta_count"`
	OptionsPagesHit      []string `json:"options_pages_hit,omitempty"`
	TemplateReferences   []string `json:"template_references,omitempty"`
	FormulaReferences    []string `json:"formula_references,omitempty"`
	ConditionReferences  []string `json:"condition_references,omitempty"`
	CloneReferences      []string `json:"clone_references,omitempty"`
	PublicFormReferences []string `json:"public_form_references,omitempty"`
	SafeToDelete         bool     `json:"safe_to_delete"`
}

// AnalyzeSchemaImpact inspects CMS content, object meta, options, FSE templates, formulas, conditions,
// clones, and front-end forms for dependencies on (groupSlug, fieldName).
func (p *Panel) AnalyzeSchemaImpact(tenantID, groupSlug, fieldName string) SchemaImpactReport {
	tid := strings.TrimSpace(tenantID)
	gSlug := Slugify(groupSlug)
	fName := normalizeFieldName(fieldName)
	rep := SchemaImpactReport{
		GroupSlug: gSlug,
		FieldName: fName,
	}
	var fieldKey string
	if fg, ok := p.GetFieldGroup(tid, gSlug); ok {
		for _, f := range fg.Fields {
			if f.Name == fName {
				rep.FieldType = string(f.Type)
				fieldKey = f.Key
				break
			}
		}
	}

	if p.cms != nil && fName != "" {
		p.cms.mu.RLock()
		for _, it := range p.cms.Content {
			if (tid == "" || it.TenantID == "" || it.TenantID == tid) && it.Fields != nil {
				if _, exists := it.Fields[fName]; exists {
					rep.ContentRecordsCount++
				}
			}
		}
		for _, tm := range p.cms.Terms {
			if (tid == "" || tm.TenantID == "" || tm.TenantID == tid) && tm.Meta != nil {
				if _, exists := tm.Meta[fName]; exists {
					rep.TermMetaCount++
				}
			}
		}
		for _, u := range p.cms.Users {
			if (tid == "" || u.TenantID == "" || u.TenantID == tid) && u.Meta != nil {
				if _, exists := u.Meta[fName]; exists {
					rep.UserMetaCount++
				}
			}
		}
		for _, cm := range p.cms.Comments {
			if (tid == "" || cm.TenantID == "" || cm.TenantID == tid) && cm.Meta != nil {
				if _, exists := cm.Meta[fName]; exists {
					rep.CommentMetaCount++
				}
			}
		}
		for optKey, ov := range p.cms.OptionsValues {
			if ov != nil {
				if _, exists := ov[fName]; exists {
					rep.OptionsPagesHit = append(rep.OptionsPagesHit, optKey)
				}
			}
		}
		p.cms.mu.RUnlock()
	}

	// Inspect Site Editor block patterns and content blocks for dynamic binding tokens (`field.<fName>` or `meta.<fName>`)
	if fName != "" {
		needle1 := "field." + fName
		needle2 := "meta." + fName
		for _, pat := range p.BlockPatterns("") {
			raw, _ := json.Marshal(pat.Blocks)
			s := string(raw)
			if strings.Contains(s, needle1) || strings.Contains(s, needle2) {
				rep.TemplateReferences = append(rep.TemplateReferences, "pattern:"+pat.Slug)
			}
		}
		if p.cms != nil {
			p.cms.mu.RLock()
			for _, it := range p.cms.Content {
				if tid != "" && it.TenantID != "" && it.TenantID != tid {
					continue
				}
				raw, _ := json.Marshal(it.Blocks)
				s := string(raw)
				if strings.Contains(s, needle1) || strings.Contains(s, needle2) {
					rep.TemplateReferences = append(rep.TemplateReferences, "blocks:"+it.Type+":"+it.Slug)
				}
			}
			p.cms.mu.RUnlock()
		}
	}

	// Inspect all Field Groups for formula, conditional logic, and clone references
	for _, fg := range p.FieldGroups(tid) {
		for _, f := range fg.Fields {
			if fName != "" && strings.Contains(f.Formula, "{"+fName+"}") {
				rep.FormulaReferences = append(rep.FormulaReferences, fg.Slug+"."+f.Name)
			}
			for _, cg := range f.ConditionalGroups {
				for _, rule := range cg {
					if rule.Field == fName || (fieldKey != "" && rule.Field == fieldKey) {
						rep.ConditionReferences = append(rep.ConditionReferences, fg.Slug+"."+f.Name)
					}
				}
			}
			if f.Type == ACFClone {
				for _, ct := range f.CloneTargets {
					if ct == gSlug || ct == gSlug+"."+fName || (fieldKey != "" && ct == fieldKey) {
						rep.CloneReferences = append(rep.CloneReferences, fg.Slug+"."+f.Name)
					}
				}
			}
		}
	}

	for _, pf := range p.PublicSubmissionForms(tid) {
		if slices.Contains(pf.FieldGroupSlugs, gSlug) {
			rep.PublicFormReferences = append(rep.PublicFormReferences, pf.Slug)
		}
	}

	slices.Sort(rep.OptionsPagesHit)
	slices.Sort(rep.TemplateReferences)
	rep.SafeToDelete = rep.ContentRecordsCount == 0 &&
		rep.TermMetaCount == 0 &&
		rep.UserMetaCount == 0 &&
		rep.CommentMetaCount == 0 &&
		len(rep.OptionsPagesHit) == 0 &&
		len(rep.TemplateReferences) == 0 &&
		len(rep.FormulaReferences) == 0 &&
		len(rep.ConditionReferences) == 0 &&
		len(rep.CloneReferences) == 0
	return rep
}

// FieldMigrationRequest specifies an audited field rename and/or type conversion across stored CMS data.
type FieldMigrationRequest struct {
	GroupSlug string       `json:"group_slug"`
	OldName   string       `json:"old_name"`
	NewName   string       `json:"new_name,omitempty"`
	NewType   ACFFieldType `json:"new_type,omitempty"`
	DryRun    bool         `json:"dry_run,omitempty"`
}

// FieldMigrationReport summarizes records migrated, automatic V10 backup ID, and any coercion warnings.
type FieldMigrationReport struct {
	DryRun            bool     `json:"dry_run"`
	GroupSlug         string   `json:"group_slug"`
	OldName           string   `json:"old_name"`
	NewName           string   `json:"new_name"`
	OldType           string   `json:"old_type,omitempty"`
	NewType           string   `json:"new_type,omitempty"`
	SafetyBackupID    string   `json:"safety_backup_id,omitempty"`
	ContentMigrated   int      `json:"content_migrated"`
	RevisionsMigrated int      `json:"revisions_migrated"`
	ObjectMetaUpdated int      `json:"object_meta_updated"`
	EdgesMigrated     int      `json:"edges_migrated"`
	Warnings          []string `json:"warnings,omitempty"`
}

// MigrateFieldSchema performs a DryRun preview or atomic field rename / type conversion across CMS content,
// revisions, object meta, options values, and relationship edges, taking a V10 safety checkpoint automatically.
func (p *Panel) MigrateFieldSchema(ctx context.Context, pr *Principal, req FieldMigrationRequest) (FieldMigrationReport, error) {
	if err := p.checkCapability(ctx, pr, "acf.field.migrate", "acf:field_groups", "manage_options"); err != nil {
		return FieldMigrationReport{}, err
	}
	tid := effectiveTenantID(pr, true)
	gSlug := Slugify(req.GroupSlug)
	oldName := normalizeFieldName(req.OldName)
	newName := normalizeFieldName(req.NewName)
	if newName == "" {
		newName = oldName
	}
	if gSlug == "" || oldName == "" {
		return FieldMigrationReport{}, errors.New("admin: group_slug and old_name are required")
	}
	fg, ok := p.GetFieldGroup(tid, gSlug)
	if !ok {
		return FieldMigrationReport{}, ErrNotFound
	}
	fieldIdx := -1
	for i, f := range fg.Fields {
		if f.Name == oldName {
			fieldIdx = i
			break
		}
	}
	if fieldIdx < 0 {
		return FieldMigrationReport{}, fmt.Errorf("%w: field %q not found in group %q", ErrNotFound, oldName, gSlug)
	}
	targetField := fg.Fields[fieldIdx]
	oldType := targetField.Type
	newType := req.NewType
	if newType == "" {
		newType = oldType
	}
	if newName != oldName {
		for i, f := range fg.Fields {
			if i != fieldIdx && f.Name == newName {
				return FieldMigrationReport{}, fmt.Errorf("%w: field %q already exists in group %q", ErrConflict, newName, gSlug)
			}
		}
	}

	rep := FieldMigrationReport{
		DryRun:    req.DryRun,
		GroupSlug: gSlug,
		OldName:   oldName,
		NewName:   newName,
		OldType:   string(oldType),
		NewType:   string(newType),
	}

	transformRecord := func(rec Record, entityRef string, commit bool) bool {
		if rec == nil {
			return false
		}
		rawVal, exists := rec[oldName]
		if !exists {
			return false
		}
		converted, warn := coerceFieldValueForMigration(rawVal, oldType, newType, targetField)
		if warn != "" {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("%s: %s", entityRef, warn))
		}
		if commit {
			if newName != oldName {
				delete(rec, oldName)
			}
			rec[newName] = converted
		}
		return true
	}

	if req.DryRun {
		p.cms.mu.RLock()
		for id, it := range p.cms.Content {
			if tid == "" || it.TenantID == "" || it.TenantID == tid {
				if transformRecord(it.Fields, "content:"+id, false) {
					rep.ContentMigrated++
				}
			}
		}
		for cid, revs := range p.cms.Revisions {
			for _, rv := range revs {
				if transformRecord(rv.Fields, fmt.Sprintf("rev:%s@%d", cid, rv.Revision), false) {
					rep.RevisionsMigrated++
				}
			}
		}
		for id, tm := range p.cms.Terms {
			if transformRecord(tm.Meta, "term:"+id, false) {
				rep.ObjectMetaUpdated++
			}
		}
		for id, u := range p.cms.Users {
			if transformRecord(u.Meta, "user:"+id, false) {
				rep.ObjectMetaUpdated++
			}
		}
		for id, cm := range p.cms.Comments {
			if transformRecord(cm.Meta, "comment:"+id, false) {
				rep.ObjectMetaUpdated++
			}
		}
		for k, ov := range p.cms.OptionsValues {
			if transformRecord(ov, "options:"+k, false) {
				rep.ObjectMetaUpdated++
			}
		}
		for _, edge := range p.cms.RelationshipEdges {
			if edge.FieldName == oldName && newName != oldName {
				rep.EdgesMigrated++
			}
		}
		p.cms.mu.RUnlock()
		return rep, nil
	}

	// Take automatic pre-migration continuity backup before mutating records!
	if bkp, err := p.CreateBackupSnapshot(ctx, pr, BackupCreateRequest{
		Kind:  BackupKindPreMergeSafety,
		Label: fmt.Sprintf("Pre-field-migration %s.%s -> %s (%s)", gSlug, oldName, newName, newType),
	}); err == nil {
		rep.SafetyBackupID = bkp.ID
	}

	p.cms.mu.Lock()
	p.cms.ensureV11MapsLocked()
	for id, it := range p.cms.Content {
		if tid == "" || it.TenantID == "" || it.TenantID == tid {
			if transformRecord(it.Fields, "content:"+id, true) {
				p.cms.Content[id] = it
				rep.ContentMigrated++
			}
		}
	}
	for cid, revs := range p.cms.Revisions {
		changed := false
		for ri := range revs {
			if transformRecord(revs[ri].Fields, fmt.Sprintf("rev:%s@%d", cid, revs[ri].Revision), true) {
				changed = true
				rep.RevisionsMigrated++
			}
		}
		if changed {
			p.cms.Revisions[cid] = revs
		}
	}
	for id, tm := range p.cms.Terms {
		if transformRecord(tm.Meta, "term:"+id, true) {
			p.cms.Terms[id] = tm
			rep.ObjectMetaUpdated++
		}
	}
	for id, u := range p.cms.Users {
		if transformRecord(u.Meta, "user:"+id, true) {
			p.cms.Users[id] = u
			rep.ObjectMetaUpdated++
		}
	}
	for id, cm := range p.cms.Comments {
		if transformRecord(cm.Meta, "comment:"+id, true) {
			p.cms.Comments[id] = cm
			rep.ObjectMetaUpdated++
		}
	}
	for k, ov := range p.cms.OptionsValues {
		if transformRecord(ov, "options:"+k, true) {
			p.cms.OptionsValues[k] = ov
			rep.ObjectMetaUpdated++
		}
	}
	for k, om := range p.cms.ObjectMeta {
		if transformRecord(om, "object_meta:"+k, true) {
			p.cms.ObjectMeta[k] = om
			rep.ObjectMetaUpdated++
		}
	}
	if newName != oldName {
		for k, edge := range p.cms.RelationshipEdges {
			if edge.FieldName == oldName {
				delete(p.cms.RelationshipEdges, k)
				edge.FieldName = newName
				edge.Key = relationshipEdgeKey(edge.TenantID, edge.SourceType, edge.SourceID, edge.FieldName, edge.TargetType, edge.TargetID)
				p.cms.RelationshipEdges[edge.Key] = edge
				rep.EdgesMigrated++
			}
		}
	}
	if err := p.cms.persistLocked(); err != nil {
		p.cms.mu.Unlock()
		return rep, err
	}
	p.cms.mu.Unlock()

	// Update FieldGroupSpec (including sibling formulas & conditional logic rules) and save new schema version.
	fg.Fields[fieldIdx].Name = newName
	fg.Fields[fieldIdx].Type = newType
	if newName != oldName {
		for i := range fg.Fields {
			if strings.Contains(fg.Fields[i].Formula, "{"+oldName+"}") {
				fg.Fields[i].Formula = strings.ReplaceAll(fg.Fields[i].Formula, "{"+oldName+"}", "{"+newName+"}")
			}
			for cgi := range fg.Fields[i].ConditionalGroups {
				for ri := range fg.Fields[i].ConditionalGroups[cgi] {
					if fg.Fields[i].ConditionalGroups[cgi][ri].Field == oldName {
						fg.Fields[i].ConditionalGroups[cgi][ri].Field = newName
					}
				}
			}
		}
	}
	if _, err := p.SaveFieldGroup(ctx, pr, fg, fmt.Sprintf("Migrated field %s -> %s (%s -> %s)", oldName, newName, oldType, newType)); err != nil {
		return rep, err
	}
	_ = p.recordAudit(ctx, pr, "acf.field.migrated", "acf:field_groups", gSlug,
		fmt.Sprintf("Migrated field %s.%s -> %s (%s -> %s, %d content records)", gSlug, oldName, newName, oldType, newType, rep.ContentMigrated), nil)
	return rep, nil
}

func coerceFieldValueForMigration(raw any, oldType, newType ACFFieldType, spec ACFFieldSpec) (any, string) {
	if oldType == newType || raw == nil {
		return cloneAnyValue(raw), ""
	}
	switch newType {
	case ACFMultiSelect, ACFCheckbox, ACFGallery, ACFRelationship:
		switch v := raw.(type) {
		case []string:
			return slices.Clone(v), ""
		case []any:
			return cloneAnyValue(v), ""
		case string:
			s := strings.TrimSpace(v)
			if s == "" {
				return []string{}, ""
			}
			return []string{s}, ""
		default:
			return []string{fmt.Sprint(v)}, ""
		}
	case ACFSelect, ACFRadio, ACFButtonGroup, ACFPostObject, ACFImage, ACFFile, ACFText:
		switch v := raw.(type) {
		case []string:
			if len(v) == 0 {
				return "", ""
			}
			if len(v) > 1 {
				return v[0], fmt.Sprintf("collapsed %d multi-values into first element %q", len(v), v[0])
			}
			return v[0], ""
		case []any:
			if len(v) == 0 {
				return "", ""
			}
			if len(v) > 1 {
				return fmt.Sprint(v[0]), fmt.Sprintf("collapsed %d multi-values into first element", len(v))
			}
			return fmt.Sprint(v[0]), ""
		default:
			return fmt.Sprint(raw), ""
		}
	case ACFNumber, ACFRange, ACFRating:
		if f, ok := toFloat64Any(raw); ok {
			return f, ""
		}
		return 0.0, fmt.Sprintf("non-numeric value %q coerced to 0", fmt.Sprint(raw))
	case ACFMoney:
		mv, err := ParseMoneyMinorUnits(raw, firstNonEmpty(spec.CurrencyDefault, "USD"), spec.AllowedCurrencies)
		if err != nil {
			return ACFMoneyValue{Currency: firstNonEmpty(spec.CurrencyDefault, "USD"), AmountMinor: 0}, fmt.Sprintf("unparseable money value %q coerced to 0", fmt.Sprint(raw))
		}
		return mv, ""
	case ACFColorToken:
		s := strings.TrimSpace(strOrEmpty(raw))
		if _, _, _, okHex := parseHexRGB(s); okHex {
			if !strings.HasPrefix(s, "#") {
				s = "#" + s
			}
			ratio, _ := ComputeWCAGContrastRatio(s, "#ffffff")
			return ACFColorTokenValue{Token: "custom", Hex: strings.ToLower(s), ContrastRatio: ratio, WCAGLevel: WCAGContrastLevel(ratio)}, ""
		}
		return ACFColorTokenValue{Token: "custom", Hex: "#000000", ContrastRatio: 21.0, WCAGLevel: "AAA"}, fmt.Sprintf("invalid color %q coerced to #000000", fmt.Sprint(raw))
	case ACFDateRange:
		s := strings.TrimSpace(fmt.Sprint(raw))
		return ACFDateRangeValue{Start: s, End: s, Timezone: "UTC"}, ""
	case ACFDuration:
		dv, err := ParseDurationValue(raw)
		if err != nil {
			return ACFDurationValue{Seconds: 0, ISO8601: "PT0S", Human: "0s"}, fmt.Sprintf("invalid duration %q coerced to PT0S", fmt.Sprint(raw))
		}
		return dv, ""
	case ACFRepeater:
		return []Record{{"value": cloneAnyValue(raw)}}, ""
	default:
		return cloneAnyValue(raw), ""
	}
}

// --- Clean-Room WordPress ACF Pro JSON & CPT UI JSON Schema Importer ---

// PluginSchemaImportReport summarizes imported Post Types, Taxonomies, and Field Groups from ACF Pro / CPT UI JSON.
type PluginSchemaImportReport struct {
	DryRun               bool              `json:"dry_run"`
	DetectedFormat       string            `json:"detected_format"` // acf_pro | cpt_ui | rawgo_bundle
	ContentTypesImported []string          `json:"content_types_imported,omitempty"`
	TaxonomiesImported   []string          `json:"taxonomies_imported,omitempty"`
	FieldGroupsImported  []string          `json:"field_groups_imported,omitempty"`
	PreviewContentTypes  []ContentTypeSpec `json:"preview_content_types,omitempty"`
	PreviewTaxonomies    []TaxonomySpec    `json:"preview_taxonomies,omitempty"`
	PreviewFieldGroups   []FieldGroupSpec  `json:"preview_field_groups,omitempty"`
	Warnings             []string          `json:"warnings,omitempty"`
}

// ImportWordPressPluginSchemas parses and imports ACF Pro JSON (field groups, CPTs, taxonomies) or
// CPT UI JSON (post types & taxonomies) into clean-room RawGo schemas, supporting DryRun inspection.
func (p *Panel) ImportWordPressPluginSchemas(ctx context.Context, pr *Principal, rawJSON []byte, dryRun bool) (PluginSchemaImportReport, error) {
	if err := p.checkCapability(ctx, pr, "acf.import_wp", "acf:tools", "manage_options"); err != nil {
		return PluginSchemaImportReport{}, err
	}
	trimmed := bytes.TrimSpace(rawJSON)
	if len(trimmed) == 0 {
		return PluginSchemaImportReport{}, errors.New("admin: empty schema JSON payload")
	}

	rep := PluginSchemaImportReport{DryRun: dryRun}

	if trimmed[0] == '[' {
		var items []map[string]any
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return rep, fmt.Errorf("admin: invalid JSON array: %w", err)
		}
		rep.DetectedFormat = "acf_pro"
		for _, obj := range items {
			parseACFOrCPTUIMap(obj, &rep)
		}
	} else {
		var obj map[string]any
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return rep, fmt.Errorf("admin: invalid JSON object: %w", err)
		}
		if _, isRawGo := obj["schema_version"]; isRawGo {
			rep.DetectedFormat = "rawgo_bundle"
			var bundle ACFSchemaBundle
			if err := json.Unmarshal(trimmed, &bundle); err != nil {
				return rep, fmt.Errorf("admin: invalid RawGo schema bundle JSON: %w", err)
			}
			rep.PreviewContentTypes = bundle.ContentTypes
			rep.PreviewTaxonomies = bundle.Taxonomies
			rep.PreviewFieldGroups = bundle.FieldGroups
			for _, ct := range bundle.ContentTypes {
				rep.ContentTypesImported = append(rep.ContentTypesImported, ct.Slug)
			}
			for _, tx := range bundle.Taxonomies {
				rep.TaxonomiesImported = append(rep.TaxonomiesImported, tx.Slug)
			}
			for _, fg := range bundle.FieldGroups {
				rep.FieldGroupsImported = append(rep.FieldGroupsImported, fg.Slug)
			}
			if dryRun {
				return rep, nil
			}
			if _, err := p.ImportACFSchemaBundle(ctx, pr, trimmed); err != nil {
				return rep, err
			}
			return rep, nil
		}
		parseACFOrCPTUIMap(obj, &rep)
	}

	if rep.DetectedFormat == "" {
		rep.DetectedFormat = "acf_pro"
	}

	for _, ct := range rep.PreviewContentTypes {
		rep.ContentTypesImported = append(rep.ContentTypesImported, ct.Slug)
	}
	for _, tx := range rep.PreviewTaxonomies {
		rep.TaxonomiesImported = append(rep.TaxonomiesImported, tx.Slug)
	}
	for _, fg := range rep.PreviewFieldGroups {
		rep.FieldGroupsImported = append(rep.FieldGroupsImported, fg.Slug)
	}

	if dryRun {
		return rep, nil
	}

	for _, ct := range rep.PreviewContentTypes {
		if ct.Slug == "post" || ct.Slug == "page" {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("skipped built-in post type %q", ct.Slug))
			continue
		}
		if _, err := p.SaveDynamicContentType(ctx, pr, ct); err != nil {
			return rep, err
		}
	}
	for _, tx := range rep.PreviewTaxonomies {
		if tx.Slug == "category" || tx.Slug == "tag" {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("skipped built-in taxonomy %q", tx.Slug))
			continue
		}
		if _, err := p.SaveDynamicTaxonomy(ctx, pr, tx); err != nil {
			return rep, err
		}
	}
	for _, fg := range rep.PreviewFieldGroups {
		if _, err := p.SaveFieldGroup(ctx, pr, fg, "Imported from "+rep.DetectedFormat); err != nil {
			return rep, err
		}
	}
	_ = p.recordAudit(ctx, pr, "acf.wp_schemas_imported", "acf:tools", rep.DetectedFormat,
		fmt.Sprintf("Imported %d CPTs, %d taxonomies, %d field groups (%s)",
			len(rep.ContentTypesImported), len(rep.TaxonomiesImported), len(rep.FieldGroupsImported), rep.DetectedFormat), nil)
	return rep, nil
}

func parseACFOrCPTUIMap(obj map[string]any, rep *PluginSchemaImportReport) {
	key := strOrEmpty(obj["key"])
	// 1. ACF Pro Field Group (`key: "group_..."` or `fields` + `location`)
	if strings.HasPrefix(key, "group_") || (obj["fields"] != nil && obj["location"] != nil) {
		rep.DetectedFormat = "acf_pro"
		fg := convertACFProFieldGroup(obj, &rep.Warnings)
		if fg.Slug != "" {
			rep.PreviewFieldGroups = append(rep.PreviewFieldGroups, fg)
		}
		return
	}
	// 2. ACF 6.1+ Post Type (`key: "post_type_..."` or `post_type` string)
	if strings.HasPrefix(key, "post_type_") || strOrEmpty(obj["post_type"]) != "" {
		rep.DetectedFormat = "acf_pro"
		ct := convertACFOrCPTUIPostType(strOrEmpty(obj["post_type"]), obj)
		if ct.Slug != "" {
			rep.PreviewContentTypes = append(rep.PreviewContentTypes, ct)
		}
		return
	}
	// 3. ACF 6.1+ Taxonomy (`key: "taxonomy_..."` or `taxonomy` string)
	if strings.HasPrefix(key, "taxonomy_") || strOrEmpty(obj["taxonomy"]) != "" {
		rep.DetectedFormat = "acf_pro"
		tx := convertACFOrCPTUITaxonomy(strOrEmpty(obj["taxonomy"]), obj)
		if tx.Slug != "" {
			rep.PreviewTaxonomies = append(rep.PreviewTaxonomies, tx)
		}
		return
	}
	// 4. CPT UI Export Map (`{"movie": {"name": "movie", "label": "Movies", "singular_label": "Movie", ...}}`)
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, slugKey := range keys {
		sub, ok := obj[slugKey].(map[string]any)
		if !ok {
			continue
		}
		rep.DetectedFormat = "cpt_ui"
		if sub["object_types"] != nil {
			tx := convertACFOrCPTUITaxonomy(slugKey, sub)
			if tx.Slug != "" {
				rep.PreviewTaxonomies = append(rep.PreviewTaxonomies, tx)
			}
		} else if sub["label"] != nil || sub["singular_label"] != nil || sub["name"] != nil {
			ct := convertACFOrCPTUIPostType(slugKey, sub)
			if ct.Slug != "" {
				rep.PreviewContentTypes = append(rep.PreviewContentTypes, ct)
			}
		}
	}
}

func convertACFOrCPTUIPostType(fallbackSlug string, m map[string]any) ContentTypeSpec {
	slug := Slugify(firstNonEmpty(strOrEmpty(m["name"]), fallbackSlug))
	labelsMap, _ := m["labels"].(map[string]any)
	plural := firstNonEmpty(strOrEmpty(m["label"]), strOrEmpty(m["title"]), mapStr(labelsMap, "name"), slug)
	singular := firstNonEmpty(strOrEmpty(m["singular_label"]), mapStr(labelsMap, "singular_name"))

	overrides := make(map[string]string)
	for k, v := range labelsMap {
		if s := strings.TrimSpace(fmt.Sprint(v)); s != "" {
			overrides[k] = s
		}
	}
	pubVal := boolFromAny(m["public"], true)
	restVal := boolFromAny(m["show_in_rest"], true)
	gqlVal := boolFromAny(m["show_in_graphql"], true)
	supports := stringSliceFromAny(m["supports"])
	ct := ContentTypeSpec{
		Slug:             slug,
		Title:            plural,
		SingularTitle:    singular,
		Description:      strOrEmpty(m["description"]),
		MenuIcon:         mapDashiconToRawGoIcon(firstNonEmpty(strOrEmpty(m["menu_icon"]), "file-text")),
		Public:           &pubVal,
		Hierarchical:     boolFromAny(m["hierarchical"], false),
		HasArchive:       boolFromAny(m["has_archive"], true),
		RewriteSlug:      Slugify(firstNonEmpty(strOrEmpty(m["rewrite_slug"]), slug)),
		ShowInREST:       &restVal,
		ShowInGraphQL:    &gqlVal,
		SupportsBlocks:   len(supports) == 0 || slices.Contains(supports, "editor") || slices.Contains(supports, "blocks"),
		SupportsExcerpt:  slices.Contains(supports, "excerpt"),
		SupportsMedia:    slices.Contains(supports, "thumbnail") || slices.Contains(supports, "featured_image"),
		SupportsComments: slices.Contains(supports, "comments"),
		Taxonomies:       stringSliceFromAny(m["taxonomies"]),
		Labels:           BuildContentTypeLabels(singular, plural, overrides),
		Dynamic:          true,
	}
	return normalizeContentTypeSpec(ct)
}

func convertACFOrCPTUITaxonomy(fallbackSlug string, m map[string]any) TaxonomySpec {
	slug := Slugify(firstNonEmpty(strOrEmpty(m["name"]), fallbackSlug))
	labelsMap, _ := m["labels"].(map[string]any)
	plural := firstNonEmpty(strOrEmpty(m["label"]), strOrEmpty(m["title"]), mapStr(labelsMap, "name"), slug)
	singular := firstNonEmpty(strOrEmpty(m["singular_label"]), mapStr(labelsMap, "singular_name"))
	overrides := make(map[string]string)
	for k, v := range labelsMap {
		if s := strings.TrimSpace(fmt.Sprint(v)); s != "" {
			overrides[k] = s
		}
	}
	objs := stringSliceFromAny(m["object_types"])
	if len(objs) == 0 {
		objs = stringSliceFromAny(m["object_type"])
	}
	restVal := boolFromAny(m["show_in_rest"], true)
	gqlVal := boolFromAny(m["show_in_graphql"], true)
	tx := TaxonomySpec{
		Slug:          slug,
		Title:         plural,
		SingularTitle: singular,
		Description:   strOrEmpty(m["description"]),
		Hierarchical:  boolFromAny(m["hierarchical"], false),
		ObjectTypes:   objs,
		ShowInREST:    &restVal,
		ShowInGraphQL: &gqlVal,
		Labels:        BuildTaxonomyLabels(singular, plural, overrides),
		Dynamic:       true,
	}
	return normalizeTaxonomySpec(tx)
}

func convertACFProFieldGroup(m map[string]any, warnings *[]string) FieldGroupSpec {
	title := firstNonEmpty(strOrEmpty(m["title"]), "Imported Field Group")
	key := strOrEmpty(m["key"])
	slug := Slugify(title)
	if slug == "" {
		slug = Slugify(strings.TrimPrefix(key, "group_"))
	}
	pos := strOrEmpty(m["position"])
	if pos == "acf_after_title" {
		pos = "after_title"
	}
	gqlVal := boolFromAny(m["show_in_graphql"], true)
	fg := FieldGroupSpec{
		Slug:           slug,
		Key:            firstNonEmpty(key, "group_"+strings.ReplaceAll(slug, "-", "_")),
		Title:          title,
		Description:    strOrEmpty(m["description"]),
		Active:         boolFromAny(m["active"], true),
		Position:       firstNonEmpty(pos, "normal"),
		Style:          firstNonEmpty(strOrEmpty(m["style"]), "postbox"),
		LabelPlacement: firstNonEmpty(strOrEmpty(m["label_placement"]), "top"),
		Order:          intFromAny(m["menu_order"], 0),
		HideOnScreen:   stringSliceFromAny(m["hide_on_screen"]),
		ShowInREST:     boolFromAny(m["show_in_rest"], true),
		ShowInGraphQL:  &gqlVal,
	}

	// Parse ACF location matrix (`[[{param, operator, value}]]`)
	if locOuter, ok := m["location"].([]any); ok {
		for _, grpRaw := range locOuter {
			grpSlice, okG := grpRaw.([]any)
			if !okG {
				continue
			}
			var andRules []ACFLocationRule
			for _, rRaw := range grpSlice {
				rm, okR := rRaw.(map[string]any)
				if !okR {
					continue
				}
				param := mapACFLocationParam(strOrEmpty(rm["param"]))
				andRules = append(andRules, ACFLocationRule{
					Param:    param,
					Operator: firstNonEmpty(strOrEmpty(rm["operator"]), "=="),
					Value:    strOrEmpty(rm["value"]),
				})
			}
			if len(andRules) > 0 {
				fg.LocationGroups = append(fg.LocationGroups, andRules)
			}
		}
	}

	if rawFields, ok := m["fields"].([]any); ok {
		for idx, rf := range rawFields {
			if fm, okM := rf.(map[string]any); okM {
				fg.Fields = append(fg.Fields, convertACFProField(fm, slug, idx, warnings))
			}
		}
	}
	return normalizeFieldGroupSpec(fg)
}

func convertACFProField(fm map[string]any, parentPrefix string, idx int, warnings *[]string) ACFFieldSpec {
	rawType := strings.ToLower(strings.TrimSpace(strOrEmpty(fm["type"])))
	mappedType := mapACFProFieldType(rawType, warnings)
	name := normalizeFieldName(firstNonEmpty(strOrEmpty(fm["name"]), strOrEmpty(fm["label"])))
	f := ACFFieldSpec{
		Key:            strOrEmpty(fm["key"]),
		Name:           name,
		Label:          firstNonEmpty(strOrEmpty(fm["label"]), name),
		Type:           mappedType,
		Instructions:   strOrEmpty(fm["instructions"]),
		Placeholder:    strOrEmpty(fm["placeholder"]),
		Prepend:        strOrEmpty(fm["prepend"]),
		Append:         strOrEmpty(fm["append"]),
		DefaultValue:   fm["default_value"],
		Required:       boolFromAny(fm["required"], false),
		Multiple:       boolFromAny(fm["multiple"], false),
		AllowNull:      boolFromAny(fm["allow_null"], false),
		MaxLength:      intFromAny(fm["maxlength"], 0),
		MinItems:       intFromAny(fm["min"], 0),
		MaxItems:       intFromAny(fm["max"], 0),
		ButtonLabel:    strOrEmpty(fm["button_label"]),
		LayoutMode:     strOrEmpty(fm["layout"]),
		CollapsedField: strOrEmpty(fm["collapsed"]),
	}
	if wrap, ok := fm["wrapper"].(map[string]any); ok {
		f.WrapperWidth = intFromAny(wrap["width"], 100)
	}
	if mappedType == ACFRepeater {
		f.MinRows = intFromAny(fm["min"], 0)
		f.MaxRows = intFromAny(fm["max"], 0)
	}
	if minNum, ok := toFloat64Any(fm["min"]); ok && (mappedType == ACFNumber || mappedType == ACFRange) {
		f.Min = &minNum
	}
	if maxNum, ok := toFloat64Any(fm["max"]); ok && (mappedType == ACFNumber || mappedType == ACFRange) {
		f.Max = &maxNum
	}
	if stepNum, ok := toFloat64Any(fm["step"]); ok && stepNum > 0 {
		f.Step = &stepNum
	}

	// Choices (`{"draft": "Draft", "live": "Live"}` or array)
	if chMap, ok := fm["choices"].(map[string]any); ok {
		chKeys := make([]string, 0, len(chMap))
		for k := range chMap {
			chKeys = append(chKeys, k)
		}
		slices.Sort(chKeys)
		for _, ck := range chKeys {
			f.Choices = append(f.Choices, FieldOption{Value: ck, Label: fmt.Sprint(chMap[ck])})
		}
	}

	// Related post types / taxonomy / clone targets
	if pts := stringSliceFromAny(fm["post_type"]); len(pts) > 0 {
		f.TargetPostTypes = pts
	}
	if tax := strOrEmpty(fm["taxonomy"]); tax != "" && mappedType == ACFTaxonomy {
		f.TargetTaxonomy = Slugify(tax)
	}
	if clones := stringSliceFromAny(fm["clone"]); len(clones) > 0 {
		f.CloneTargets = clones
	}

	// Conditional logic (`[[{field, operator, value}]]`)
	if condOuter, ok := fm["conditional_logic"].([]any); ok {
		for _, cgRaw := range condOuter {
			cgSlice, okC := cgRaw.([]any)
			if !okC {
				continue
			}
			var rules []ACFConditionRule
			for _, rr := range cgSlice {
				if rm, okR := rr.(map[string]any); okR {
					rules = append(rules, ACFConditionRule{
						Field:    strOrEmpty(rm["field"]),
						Operator: mapACFConditionOperator(strOrEmpty(rm["operator"])),
						Value:    strOrEmpty(rm["value"]),
					})
				}
			}
			if len(rules) > 0 {
				f.ConditionalGroups = append(f.ConditionalGroups, rules)
			}
		}
	}

	// Recursive sub_fields
	if subs, ok := fm["sub_fields"].([]any); ok {
		for si, sfRaw := range subs {
			if sfm, okS := sfRaw.(map[string]any); okS {
				f.SubFields = append(f.SubFields, convertACFProField(sfm, parentPrefix+"_"+name, si, warnings))
			}
		}
	}

	// Flexible content layouts (ACF Pro stores `layouts` either as map keyed by layout key OR slice!)
	switch lays := fm["layouts"].(type) {
	case []any:
		for li, lRaw := range lays {
			if lm, okL := lRaw.(map[string]any); okL {
				f.Layouts = append(f.Layouts, convertACFProLayout(lm, parentPrefix+"_"+name, li, warnings))
			}
		}
	case map[string]any:
		lKeys := make([]string, 0, len(lays))
		for k := range lays {
			lKeys = append(lKeys, k)
		}
		slices.Sort(lKeys)
		for li, lk := range lKeys {
			if lm, okL := lays[lk].(map[string]any); okL {
				f.Layouts = append(f.Layouts, convertACFProLayout(lm, parentPrefix+"_"+name, li, warnings))
			}
		}
	}
	return normalizeACFFieldSpec(f, parentPrefix, idx)
}

func convertACFProLayout(lm map[string]any, prefix string, idx int, warnings *[]string) ACFFlexibleLayout {
	lName := normalizeFieldName(firstNonEmpty(strOrEmpty(lm["name"]), strOrEmpty(lm["label"]), fmt.Sprintf("layout_%d", idx+1)))
	lay := ACFFlexibleLayout{
		Name:    lName,
		Label:   firstNonEmpty(strOrEmpty(lm["label"]), lName),
		Display: firstNonEmpty(strOrEmpty(lm["display"]), "block"),
		Min:     intFromAny(lm["min"], 0),
		Max:     intFromAny(lm["max"], 0),
	}
	if subs, ok := lm["sub_fields"].([]any); ok {
		for si, sfRaw := range subs {
			if sfm, okS := sfRaw.(map[string]any); okS {
				lay.SubFields = append(lay.SubFields, convertACFProField(sfm, prefix+"_"+lName, si, warnings))
			}
		}
	}
	return lay
}

func mapACFProFieldType(raw string, warnings *[]string) ACFFieldType {
	switch raw {
	case "text", "textarea", "number", "range", "email", "url", "password", "wysiwyg", "code",
		"select", "multiselect", "checkbox", "radio", "button_group", "true_false", "color",
		"date", "datetime", "time", "image", "file", "gallery", "oembed", "link",
		"post_object", "relationship", "taxonomy", "user",
		"group", "repeater", "flexible_content", "clone",
		"tab", "accordion", "message",
		"computed", "color_token", "icon", "money", "date_range", "duration", "geo_point", "key_value", "matrix_table", "rating", "rich_blocks":
		return ACFFieldType(raw)
	case "date_picker":
		return ACFDate
	case "date_time_picker":
		return ACFDateTime
	case "time_picker":
		return ACFTime
	case "color_picker":
		return ACFColorToken
	case "google_map":
		return ACFGeoPoint
	case "page_link":
		return ACFPostObject
	case "icon_picker", "dashicons":
		return ACFIcon
	default:
		if warnings != nil && raw != "" {
			*warnings = append(*warnings, fmt.Sprintf("mapped unknown ACF field type %q to text", raw))
		}
		return ACFText
	}
}

func mapACFLocationParam(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "taxonomy":
		return "taxonomy_term"
	case "current_user_role":
		return "user_role"
	default:
		return strings.ToLower(strings.TrimSpace(p))
	}
}

func mapACFConditionOperator(op string) string {
	switch strings.TrimSpace(op) {
	case "!=empty":
		return "not_empty"
	case "==empty":
		return "empty"
	case "==contains":
		return "contains"
	case "==pattern":
		return "matches_regex"
	default:
		return firstNonEmpty(strings.TrimSpace(op), "==")
	}
}

func mapDashiconToRawGoIcon(raw string) string {
	s := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "dashicons-")
	if IsValidIconSlug(s) {
		return s
	}
	switch {
	case strings.Contains(s, "book"), strings.Contains(s, "learn"):
		return "book-open"
	case strings.Contains(s, "cart"), strings.Contains(s, "products"), strings.Contains(s, "store"):
		return "shopping-bag"
	case strings.Contains(s, "calendar"), strings.Contains(s, "event"):
		return "calendar"
	case strings.Contains(s, "location"), strings.Contains(s, "site"):
		return "map-pin"
	case strings.Contains(s, "video"), strings.Contains(s, "media"):
		return "video"
	case strings.Contains(s, "portfolio"), strings.Contains(s, "businessman"):
		return "briefcase"
	case strings.Contains(s, "groups"), strings.Contains(s, "admin-users"):
		return "users"
	default:
		return "file-text"
	}
}

func mapStr(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	return strOrEmpty(m[key])
}

func stringSliceFromAny(raw any) []string {
	switch v := raw.(type) {
	case []string:
		out := make([]string, 0, len(v))
		for _, s := range v {
			if trim := strings.TrimSpace(s); trim != "" {
				out = append(out, trim)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(v))
		for _, elem := range v {
			if trim := strings.TrimSpace(fmt.Sprint(elem)); trim != "" {
				out = append(out, trim)
			}
		}
		return out
	case map[string]any:
		// CPT UI sometimes stores `supports: {"title": "title", "editor": "editor"}`
		var out []string
		for k, val := range v {
			if boolFromAny(val, false) || fmt.Sprint(val) == k {
				out = append(out, k)
			}
		}
		sort.Strings(out)
		return out
	default:
		return nil
	}
}

func intFromAny(raw any, fallback int) int {
	if raw == nil {
		return fallback
	}
	switch v := raw.(type) {
	case int:
		return v
	case float64:
		return int(v)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return fallback
}
