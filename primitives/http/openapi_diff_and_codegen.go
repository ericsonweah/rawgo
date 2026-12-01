package rawhttp

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// --- Semantic Breaking-Change OpenAPI 3.1 Diff Engine ---

// OpenAPIChangeKind classifies a structural or behavioral API contract delta.
type OpenAPIChangeKind string

const (
	ChangeRemovedOperation            OpenAPIChangeKind = "removed_operation"
	ChangeAddedOperation              OpenAPIChangeKind = "added_operation"
	ChangeDeprecatedOperation         OpenAPIChangeKind = "deprecated_operation"
	ChangeAddedRequiredParam          OpenAPIChangeKind = "added_required_param"
	ChangeAddedOptionalParam          OpenAPIChangeKind = "added_optional_param"
	ChangeRemovedParam                OpenAPIChangeKind = "removed_param"
	ChangeChangedParamType            OpenAPIChangeKind = "changed_param_type"
	ChangeAddedRequiredRequestBody    OpenAPIChangeKind = "added_required_request_body"
	ChangeAddedRequiredRequestProp    OpenAPIChangeKind = "added_required_request_property"
	ChangeAddedOptionalRequestProp    OpenAPIChangeKind = "added_optional_request_property"
	ChangeRequestTypeNarrowed         OpenAPIChangeKind = "request_type_narrowed"
	ChangeEnumValueRemoved            OpenAPIChangeKind = "enum_value_removed"
	ChangeEnumValueAdded              OpenAPIChangeKind = "enum_value_added"
	ChangeRelaxedRequestConstraint    OpenAPIChangeKind = "relaxed_request_constraint"
	ChangeRemovedSuccessStatus        OpenAPIChangeKind = "removed_success_status"
	ChangeRemovedResponseProp         OpenAPIChangeKind = "removed_response_property"
	ChangeAddedResponseProp           OpenAPIChangeKind = "added_response_property"
	ChangeChangedResponsePropType     OpenAPIChangeKind = "changed_response_property_type"
	ChangeDocumentationUpdated        OpenAPIChangeKind = "doc_updated"
)

// OpenAPIChange describes a single detected difference between two OpenAPI documents.
type OpenAPIChange struct {
	Kind     OpenAPIChangeKind `json:"kind"`
	Breaking bool              `json:"breaking"`
	Method   string            `json:"method,omitempty"`
	Path     string            `json:"path,omitempty"`
	Location string            `json:"location,omitempty"`
	Detail   string            `json:"detail"`
}

// OpenAPIDiffReport summarizes all breaking and non-breaking contract changes and recommends a SemVer bump.
type OpenAPIDiffReport struct {
	OldVersion         string          `json:"old_version"`
	NewVersion         string          `json:"new_version"`
	HasBreakingChanges bool            `json:"has_breaking_changes"`
	BreakingCount      int             `json:"breaking_count"`
	NonBreakingCount   int             `json:"non_breaking_count"`
	RecommendedBump    string          `json:"recommended_bump"` // "major", "minor", "patch", "none"
	Changes            []OpenAPIChange `json:"changes"`
}

// ParseOpenAPIDocument unmarshals and validates minimal structure of an OpenAPI 3.x JSON document.
func ParseOpenAPIDocument(data []byte) (*OpenAPIDocument, error) {
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, fmt.Errorf("rawhttp: empty OpenAPI JSON document")
	}
	var doc OpenAPIDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("rawhttp: invalid OpenAPI JSON: %w", err)
	}
	if doc.OpenAPI == "" {
		return nil, fmt.Errorf("rawhttp: missing required top-level \"openapi\" version field")
	}
	if doc.Paths == nil {
		doc.Paths = make(map[string]map[string]*OpenAPIOperation)
	}
	return &doc, nil
}

// DiffOpenAPISpecs compares oldJSON and newJSON OpenAPI 3.1 documents and classifies every
// breaking vs. additive/documentation change with a deterministic SemVer recommendation.
func DiffOpenAPISpecs(oldJSON, newJSON []byte) (*OpenAPIDiffReport, error) {
	oldDoc, err := ParseOpenAPIDocument(oldJSON)
	if err != nil {
		return nil, fmt.Errorf("old spec: %w", err)
	}
	newDoc, err := ParseOpenAPIDocument(newJSON)
	if err != nil {
		return nil, fmt.Errorf("new spec: %w", err)
	}
	return DiffOpenAPIDocuments(oldDoc, newDoc), nil
}

type canonicalPathEntry struct {
	rawPath string
	methods map[string]*OpenAPIOperation
}

func canonicalizePathShape(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			parts[i] = "{}"
		} else if strings.HasPrefix(seg, ":") && len(seg) > 1 {
			parts[i] = "{}"
		}
	}
	return strings.Join(parts, "/")
}

func indexCanonicalPaths(doc *OpenAPIDocument) map[string]canonicalPathEntry {
	out := make(map[string]canonicalPathEntry, len(doc.Paths))
	for rawPath, methods := range doc.Paths {
		canon := canonicalizePathShape(rawPath)
		entry, exists := out[canon]
		if !exists {
			entry = canonicalPathEntry{
				rawPath: rawPath,
				methods: make(map[string]*OpenAPIOperation, len(methods)),
			}
		}
		for m, op := range methods {
			if op != nil {
				entry.methods[strings.ToUpper(strings.TrimSpace(m))] = op
			}
		}
		out[canon] = entry
	}
	return out
}

// DiffOpenAPIDocuments compares two parsed OpenAPIDocument structures.
func DiffOpenAPIDocuments(oldDoc, newDoc *OpenAPIDocument) *OpenAPIDiffReport {
	report := &OpenAPIDiffReport{
		OldVersion: oldDoc.Info.Version,
		NewVersion: newDoc.Info.Version,
	}

	var changes []OpenAPIChange
	hasMinor := false
	hasPatch := false

	if oldDoc.Info.Description != newDoc.Info.Description || oldDoc.Info.Title != newDoc.Info.Title {
		changes = append(changes, OpenAPIChange{
			Kind:     ChangeDocumentationUpdated,
			Breaking: false,
			Location: "info",
			Detail:   "API top-level info metadata updated",
		})
		hasPatch = true
	}

	oldPaths := indexCanonicalPaths(oldDoc)
	newPaths := indexCanonicalPaths(newDoc)

	allCanonPaths := make([]string, 0, len(oldPaths)+len(newPaths))
	seenCanon := make(map[string]bool)
	for k := range oldPaths {
		seenCanon[k] = true
		allCanonPaths = append(allCanonPaths, k)
	}
	for k := range newPaths {
		if !seenCanon[k] {
			seenCanon[k] = true
			allCanonPaths = append(allCanonPaths, k)
		}
	}
	sort.Strings(allCanonPaths)

	for _, canon := range allCanonPaths {
		oldEntry, inOld := oldPaths[canon]
		newEntry, inNew := newPaths[canon]

		if inOld && !inNew {
			methods := slices.Sorted(maps.Keys(oldEntry.methods))
			for _, m := range methods {
				changes = append(changes, OpenAPIChange{
					Kind:     ChangeRemovedOperation,
					Breaking: true,
					Method:   m,
					Path:     oldEntry.rawPath,
					Detail:   fmt.Sprintf("endpoint %s %s was removed", m, oldEntry.rawPath),
				})
			}
			continue
		}
		if !inOld && inNew {
			methods := slices.Sorted(maps.Keys(newEntry.methods))
			for _, m := range methods {
				changes = append(changes, OpenAPIChange{
					Kind:     ChangeAddedOperation,
					Breaking: false,
					Method:   m,
					Path:     newEntry.rawPath,
					Detail:   fmt.Sprintf("new endpoint %s %s added", m, newEntry.rawPath),
				})
				hasMinor = true
			}
			continue
		}

		allMethods := make(map[string]bool)
		for m := range oldEntry.methods {
			allMethods[m] = true
		}
		for m := range newEntry.methods {
			allMethods[m] = true
		}
		sortedMethods := slices.Sorted(maps.Keys(allMethods))
		for _, m := range sortedMethods {
			oldOp := oldEntry.methods[m]
			newOp := newEntry.methods[m]
			if oldOp != nil && newOp == nil {
				changes = append(changes, OpenAPIChange{
					Kind:     ChangeRemovedOperation,
					Breaking: true,
					Method:   m,
					Path:     oldEntry.rawPath,
					Detail:   fmt.Sprintf("operation %s %s was removed", m, oldEntry.rawPath),
				})
				continue
			}
			if oldOp == nil && newOp != nil {
				changes = append(changes, OpenAPIChange{
					Kind:     ChangeAddedOperation,
					Breaking: false,
					Method:   m,
					Path:     newEntry.rawPath,
					Detail:   fmt.Sprintf("new operation %s %s added", m, newEntry.rawPath),
				})
				hasMinor = true
				continue
			}
			opChanges, opMinor, opPatch := diffOperation(m, newEntry.rawPath, oldOp, newOp, oldDoc, newDoc)
			changes = append(changes, opChanges...)
			if opMinor {
				hasMinor = true
			}
			if opPatch {
				hasPatch = true
			}
		}
	}

	for _, ch := range changes {
		if ch.Breaking {
			report.BreakingCount++
		} else {
			report.NonBreakingCount++
		}
	}
	report.HasBreakingChanges = report.BreakingCount > 0
	report.Changes = changes

	switch {
	case report.HasBreakingChanges:
		report.RecommendedBump = "major"
	case hasMinor:
		report.RecommendedBump = "minor"
	case hasPatch || len(changes) > 0:
		report.RecommendedBump = "patch"
	default:
		report.RecommendedBump = "none"
	}
	return report
}

func diffOperation(
	method, path string,
	oldOp, newOp *OpenAPIOperation,
	oldDoc, newDoc *OpenAPIDocument,
) (changes []OpenAPIChange, hasMinor, hasPatch bool) {
	if !oldOp.Deprecated && newOp.Deprecated {
		changes = append(changes, OpenAPIChange{
			Kind:     ChangeDeprecatedOperation,
			Breaking: false,
			Method:   method,
			Path:     path,
			Detail:   "operation marked deprecated",
		})
		hasMinor = true
	}
	if oldOp.Summary != newOp.Summary || oldOp.Description != newOp.Description {
		changes = append(changes, OpenAPIChange{
			Kind:     ChangeDocumentationUpdated,
			Breaking: false,
			Method:   method,
			Path:     path,
			Detail:   "operation summary or description updated",
		})
		hasPatch = true
	}

	// 1. Parameters (excluding path-param renames at identical positional index, compare query/header/cookie + path types)
	oldParams := make(map[string]OpenAPIParameter, len(oldOp.Parameters))
	for _, p := range oldOp.Parameters {
		key := p.In + ":" + p.Name
		if p.In == "path" {
			key = "path:*"
		}
		oldParams[key] = p
	}
	newParams := make(map[string]OpenAPIParameter, len(newOp.Parameters))
	for _, p := range newOp.Parameters {
		key := p.In + ":" + p.Name
		if p.In == "path" {
			key = "path:*"
		}
		newParams[key] = p
	}

	for key, np := range newParams {
		loc := np.In + "." + np.Name
		op, existed := oldParams[key]
		if !existed {
			if np.Required || np.In == "path" {
				changes = append(changes, OpenAPIChange{
					Kind:     ChangeAddedRequiredParam,
					Breaking: true,
					Method:   method,
					Path:     path,
					Location: loc,
					Detail:   fmt.Sprintf("new required %s parameter %q added", np.In, np.Name),
				})
			} else {
				changes = append(changes, OpenAPIChange{
					Kind:     ChangeAddedOptionalParam,
					Breaking: false,
					Method:   method,
					Path:     path,
					Location: loc,
					Detail:   fmt.Sprintf("new optional %s parameter %q added", np.In, np.Name),
				})
				hasMinor = true
			}
			continue
		}
		if !op.Required && np.Required {
			changes = append(changes, OpenAPIChange{
				Kind:     ChangeAddedRequiredParam,
				Breaking: true,
				Method:   method,
				Path:     path,
				Location: loc,
				Detail:   fmt.Sprintf("%s parameter %q changed from optional to required", np.In, np.Name),
			})
		} else if op.Required && !np.Required {
			changes = append(changes, OpenAPIChange{
				Kind:     ChangeRelaxedRequestConstraint,
				Breaking: false,
				Method:   method,
				Path:     path,
				Location: loc,
				Detail:   fmt.Sprintf("%s parameter %q relaxed from required to optional", np.In, np.Name),
			})
			hasMinor = true
		}

		oldS := resolveSchemaRef(op.Schema, oldDoc, 0)
		newS := resolveSchemaRef(np.Schema, newDoc, 0)
		if oldS != nil && newS != nil && primarySchemaType(oldS) != primarySchemaType(newS) {
			changes = append(changes, OpenAPIChange{
				Kind:     ChangeChangedParamType,
				Breaking: true,
				Method:   method,
				Path:     path,
				Location: loc,
				Detail:   fmt.Sprintf("parameter %q type changed from %s to %s", np.Name, primarySchemaType(oldS), primarySchemaType(newS)),
			})
		}
		enumChanges, enumMinor := diffEnums(method, path, loc, oldS, newS, true)
		changes = append(changes, enumChanges...)
		if enumMinor {
			hasMinor = true
		}
	}

	for key, op := range oldParams {
		if _, still := newParams[key]; !still {
			changes = append(changes, OpenAPIChange{
				Kind:     ChangeRemovedParam,
				Breaking: op.In == "path",
				Method:   method,
				Path:     path,
				Location: op.In + "." + op.Name,
				Detail:   fmt.Sprintf("%s parameter %q removed", op.In, op.Name),
			})
			hasMinor = true
		}
	}

	// 2. Request Body
	if oldOp.RequestBody == nil && newOp.RequestBody != nil {
		if newOp.RequestBody.Required {
			changes = append(changes, OpenAPIChange{
				Kind:     ChangeAddedRequiredRequestBody,
				Breaking: true,
				Method:   method,
				Path:     path,
				Location: "requestBody",
				Detail:   "required request body added to operation that previously took no body",
			})
		} else {
			hasMinor = true
		}
	} else if oldOp.RequestBody != nil && newOp.RequestBody != nil {
		if !oldOp.RequestBody.Required && newOp.RequestBody.Required {
			changes = append(changes, OpenAPIChange{
				Kind:     ChangeAddedRequiredRequestBody,
				Breaking: true,
				Method:   method,
				Path:     path,
				Location: "requestBody",
				Detail:   "request body changed from optional to required",
			})
		}
		oldJSONMedia, okOld := oldOp.RequestBody.Content["application/json"]
		newJSONMedia, okNew := newOp.RequestBody.Content["application/json"]
		if okOld && okNew {
			reqChanges, reqMinor := diffRequestSchema(
				method, path, "requestBody",
				oldJSONMedia.Schema, newJSONMedia.Schema,
				oldDoc, newDoc, make(map[string]bool),
			)
			changes = append(changes, reqChanges...)
			if reqMinor {
				hasMinor = true
			}
		}
	}

	// 3. 2xx Success Responses
	for status, oldResp := range oldOp.Responses {
		if !strings.HasPrefix(status, "2") {
			continue
		}
		newResp, exists := newOp.Responses[status]
		if !exists {
			changes = append(changes, OpenAPIChange{
				Kind:     ChangeRemovedSuccessStatus,
				Breaking: true,
				Method:   method,
				Path:     path,
				Location: "responses." + status,
				Detail:   fmt.Sprintf("documented success status %s removed", status),
			})
			continue
		}
		oldMedia, okOld := oldResp.Content["application/json"]
		newMedia, okNew := newResp.Content["application/json"]
		if okOld && !okNew {
			changes = append(changes, OpenAPIChange{
				Kind:     ChangeRemovedResponseProp,
				Breaking: true,
				Method:   method,
				Path:     path,
				Location: "responses." + status,
				Detail:   "application/json response payload removed",
			})
			continue
		}
		if okOld && okNew {
			respChanges, respMinor := diffResponseSchema(
				method, path, "response",
				oldMedia.Schema, newMedia.Schema,
				oldDoc, newDoc, make(map[string]bool),
			)
			changes = append(changes, respChanges...)
			if respMinor {
				hasMinor = true
			}
		}
	}

	return changes, hasMinor, hasPatch
}

func diffRequestSchema(
	method, path, loc string,
	oldRaw, newRaw *JSONSchema,
	oldDoc, newDoc *OpenAPIDocument,
	visited map[string]bool,
) (changes []OpenAPIChange, hasMinor bool) {
	oldS := resolveSchemaRef(oldRaw, oldDoc, 0)
	newS := resolveSchemaRef(newRaw, newDoc, 0)
	if oldS == nil || newS == nil {
		return nil, false
	}
	visitKey := fmt.Sprintf("%p:%p", oldS, newS)
	if visited[visitKey] {
		return nil, false
	}
	visited[visitKey] = true

	oldT := primarySchemaType(oldS)
	newT := primarySchemaType(newS)
	if oldT != "" && newT != "" && oldT != newT {
		changes = append(changes, OpenAPIChange{
			Kind:     ChangeRequestTypeNarrowed,
			Breaking: true,
			Method:   method,
			Path:     path,
			Location: loc,
			Detail:   fmt.Sprintf("input field %s type changed from %s to %s", loc, oldT, newT),
		})
		return changes, false
	}

	enumChanges, enumMinor := diffEnums(method, path, loc, oldS, newS, true)
	changes = append(changes, enumChanges...)
	if enumMinor {
		hasMinor = true
	}

	// Numeric / string bound tightening on request inputs
	if oldS.MaxLength != nil && newS.MaxLength != nil && *newS.MaxLength < *oldS.MaxLength {
		changes = append(changes, OpenAPIChange{
			Kind:     ChangeRequestTypeNarrowed,
			Breaking: true,
			Method:   method,
			Path:     path,
			Location: loc,
			Detail:   fmt.Sprintf("maxLength tightened from %d to %d", *oldS.MaxLength, *newS.MaxLength),
		})
	}
	if oldS.MinLength != nil && newS.MinLength != nil && *newS.MinLength > *oldS.MinLength {
		changes = append(changes, OpenAPIChange{
			Kind:     ChangeRequestTypeNarrowed,
			Breaking: true,
			Method:   method,
			Path:     path,
			Location: loc,
			Detail:   fmt.Sprintf("minLength increased from %d to %d", *oldS.MinLength, *newS.MinLength),
		})
	}
	if oldS.Maximum != nil && newS.Maximum != nil && *newS.Maximum < *oldS.Maximum {
		changes = append(changes, OpenAPIChange{
			Kind:     ChangeRequestTypeNarrowed,
			Breaking: true,
			Method:   method,
			Path:     path,
			Location: loc,
			Detail:   fmt.Sprintf("maximum decreased from %v to %v", *oldS.Maximum, *newS.Maximum),
		})
	}
	if oldS.Minimum != nil && newS.Minimum != nil && *newS.Minimum > *oldS.Minimum {
		changes = append(changes, OpenAPIChange{
			Kind:     ChangeRequestTypeNarrowed,
			Breaking: true,
			Method:   method,
			Path:     path,
			Location: loc,
			Detail:   fmt.Sprintf("minimum increased from %v to %v", *oldS.Minimum, *newS.Minimum),
		})
	}

	oldReq := make(map[string]bool, len(oldS.Required))
	for _, r := range oldS.Required {
		oldReq[r] = true
	}
	newReq := make(map[string]bool, len(newS.Required))
	for _, r := range newS.Required {
		newReq[r] = true
	}

	propNames := slices.Sorted(maps.Keys(newS.Properties))
	for _, prop := range propNames {
		newProp := newS.Properties[prop]
		propLoc := loc + "." + prop
		oldProp, existed := oldS.Properties[prop]
		if !existed {
			if newReq[prop] {
				changes = append(changes, OpenAPIChange{
					Kind:     ChangeAddedRequiredRequestProp,
					Breaking: true,
					Method:   method,
					Path:     path,
					Location: propLoc,
					Detail:   fmt.Sprintf("new required request property %q added", prop),
				})
			} else {
				changes = append(changes, OpenAPIChange{
					Kind:     ChangeAddedOptionalRequestProp,
					Breaking: false,
					Method:   method,
					Path:     path,
					Location: propLoc,
					Detail:   fmt.Sprintf("new optional request property %q added", prop),
				})
				hasMinor = true
			}
			continue
		}
		if !oldReq[prop] && newReq[prop] {
			changes = append(changes, OpenAPIChange{
				Kind:     ChangeAddedRequiredRequestProp,
				Breaking: true,
				Method:   method,
				Path:     path,
				Location: propLoc,
				Detail:   fmt.Sprintf("request property %q changed from optional to required", prop),
			})
		} else if oldReq[prop] && !newReq[prop] {
			changes = append(changes, OpenAPIChange{
				Kind:     ChangeRelaxedRequestConstraint,
				Breaking: false,
				Method:   method,
				Path:     path,
				Location: propLoc,
				Detail:   fmt.Sprintf("request property %q relaxed from required to optional", prop),
			})
			hasMinor = true
		}
		subChanges, subMinor := diffRequestSchema(method, path, propLoc, oldProp, newProp, oldDoc, newDoc, visited)
		changes = append(changes, subChanges...)
		if subMinor {
			hasMinor = true
		}
	}

	if oldS.Items != nil && newS.Items != nil {
		subChanges, subMinor := diffRequestSchema(method, path, loc+"[]", oldS.Items, newS.Items, oldDoc, newDoc, visited)
		changes = append(changes, subChanges...)
		if subMinor {
			hasMinor = true
		}
	}
	return changes, hasMinor
}

func diffResponseSchema(
	method, path, loc string,
	oldRaw, newRaw *JSONSchema,
	oldDoc, newDoc *OpenAPIDocument,
	visited map[string]bool,
) (changes []OpenAPIChange, hasMinor bool) {
	oldS := resolveSchemaRef(oldRaw, oldDoc, 0)
	newS := resolveSchemaRef(newRaw, newDoc, 0)
	if oldS == nil || newS == nil {
		return nil, false
	}
	visitKey := fmt.Sprintf("%p:%p", oldS, newS)
	if visited[visitKey] {
		return nil, false
	}
	visited[visitKey] = true

	oldT := primarySchemaType(oldS)
	newT := primarySchemaType(newS)
	if oldT != "" && newT != "" && oldT != newT {
		changes = append(changes, OpenAPIChange{
			Kind:     ChangeChangedResponsePropType,
			Breaking: true,
			Method:   method,
			Path:     path,
			Location: loc,
			Detail:   fmt.Sprintf("response field %s type changed from %s to %s", loc, oldT, newT),
		})
		return changes, false
	}

	oldProps := slices.Sorted(maps.Keys(oldS.Properties))
	for _, prop := range oldProps {
		oldProp := oldS.Properties[prop]
		propLoc := loc + "." + prop
		newProp, stillExists := newS.Properties[prop]
		if !stillExists {
			changes = append(changes, OpenAPIChange{
				Kind:     ChangeRemovedResponseProp,
				Breaking: true,
				Method:   method,
				Path:     path,
				Location: propLoc,
				Detail:   fmt.Sprintf("response property %q removed", prop),
			})
			continue
		}
		subChanges, subMinor := diffResponseSchema(method, path, propLoc, oldProp, newProp, oldDoc, newDoc, visited)
		changes = append(changes, subChanges...)
		if subMinor {
			hasMinor = true
		}
	}

	newProps := slices.Sorted(maps.Keys(newS.Properties))
	for _, prop := range newProps {
		if _, existed := oldS.Properties[prop]; !existed {
			changes = append(changes, OpenAPIChange{
				Kind:     ChangeAddedResponseProp,
				Breaking: false,
				Method:   method,
				Path:     path,
				Location: loc + "." + prop,
				Detail:   fmt.Sprintf("response property %q added", prop),
			})
			hasMinor = true
		}
	}

	if oldS.Items != nil && newS.Items != nil {
		subChanges, subMinor := diffResponseSchema(method, path, loc+"[]", oldS.Items, newS.Items, oldDoc, newDoc, visited)
		changes = append(changes, subChanges...)
		if subMinor {
			hasMinor = true
		}
	}
	return changes, hasMinor
}

func diffEnums(method, path, loc string, oldS, newS *JSONSchema, isInput bool) (changes []OpenAPIChange, hasMinor bool) {
	if oldS == nil || newS == nil || (len(oldS.Enum) == 0 && len(newS.Enum) == 0) {
		return nil, false
	}
	oldSet := make(map[string]bool, len(oldS.Enum))
	for _, v := range oldS.Enum {
		oldSet[fmt.Sprint(v)] = true
	}
	newSet := make(map[string]bool, len(newS.Enum))
	for _, v := range newS.Enum {
		newSet[fmt.Sprint(v)] = true
	}
	if len(oldSet) > 0 && len(newSet) > 0 {
		for k := range oldSet {
			if !newSet[k] {
				changes = append(changes, OpenAPIChange{
					Kind:     ChangeEnumValueRemoved,
					Breaking: isInput,
					Method:   method,
					Path:     path,
					Location: loc,
					Detail:   fmt.Sprintf("enum value %q removed from %s", k, loc),
				})
				if !isInput {
					hasMinor = true
				}
			}
		}
		for k := range newSet {
			if !oldSet[k] {
				changes = append(changes, OpenAPIChange{
					Kind:     ChangeEnumValueAdded,
					Breaking: !isInput,
					Method:   method,
					Path:     path,
					Location: loc,
					Detail:   fmt.Sprintf("enum value %q added to %s", k, loc),
				})
				if isInput {
					hasMinor = true
				}
			}
		}
	}
	return changes, hasMinor
}

func resolveSchemaRef(s *JSONSchema, doc *OpenAPIDocument, depth int) *JSONSchema {
	if s == nil || depth > 16 {
		return s
	}
	if len(s.OneOf) > 0 {
		for _, sub := range s.OneOf {
			if primarySchemaType(sub) != "null" {
				return resolveSchemaRef(sub, doc, depth+1)
			}
		}
	}
	if s.Ref == "" || doc == nil {
		return s
	}
	const prefix = "#/components/schemas/"
	if strings.HasPrefix(s.Ref, prefix) {
		name := strings.TrimPrefix(s.Ref, prefix)
		if target, ok := doc.Components.Schemas[name]; ok {
			return resolveSchemaRef(target, doc, depth+1)
		}
	}
	return s
}

func primarySchemaType(s *JSONSchema) string {
	if s == nil || s.Type == nil {
		return ""
	}
	switch v := s.Type.(type) {
	case string:
		return v
	case []string:
		for _, item := range v {
			if item != "null" {
				return item
			}
		}
	case []any:
		for _, item := range v {
			if str, ok := item.(string); ok && str != "null" {
				return str
			}
		}
	}
	return ""
}

// --- Model Context Protocol (MCP 2025-03-26) Tool Projection ---

// MCPToolAnnotations provides standard MCP behavioral hints derived from HTTP semantics.
type MCPToolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    bool   `json:"readOnlyHint"`
	DestructiveHint bool   `json:"destructiveHint"`
	IdempotentHint  bool   `json:"idempotentHint"`
}

// MCPToolDefinition projects a typed HTTP contract into a standalone MCP JSON-RPC tool definition.
type MCPToolDefinition struct {
	Name         string              `json:"name"`
	Description  string              `json:"description,omitempty"`
	InputSchema  *JSONSchema         `json:"inputSchema"`
	OutputSchema *JSONSchema         `json:"outputSchema,omitempty"`
	Annotations  *MCPToolAnnotations `json:"annotations,omitempty"`
}

// ExportMCPTools returns Model Context Protocol (2025-03-26) tool definitions for all registered HTTP operations.
func (r *ContractRegistry) ExportMCPTools() []MCPToolDefinition {
	if r == nil {
		return nil
	}
	snap, err := r.loadOrBuildSnapshot()
	if err != nil {
		return nil
	}
	out := make([]MCPToolDefinition, len(snap.mcpTools))
	copy(out, snap.mcpTools)
	return out
}

func buildMCPToolsLocked(ops []registeredContractOp, schemas map[string]*JSONSchema) []MCPToolDefinition {
	tools := make([]MCPToolDefinition, 0, len(ops))
	dummyDoc := &OpenAPIDocument{
		Components: OpenAPIComponents{Schemas: schemas},
	}

	for _, entry := range ops {
		op := entry.op
		inSchema := &JSONSchema{
			Type:       "object",
			Properties: make(map[string]*JSONSchema),
		}
		for _, p := range op.Parameters {
			inSchema.Properties[p.Name] = inlineSchemaForTool(p.Schema, dummyDoc, 0)
			if p.Required {
				inSchema.Required = append(inSchema.Required, p.Name)
			}
		}
		if op.RequestBody != nil {
			if media, ok := op.RequestBody.Content["application/json"]; ok && media.Schema != nil {
				bodyInlined := inlineSchemaForTool(media.Schema, dummyDoc, 0)
				if len(op.Parameters) == 0 && bodyInlined != nil && primarySchemaType(bodyInlined) == "object" {
					inSchema = bodyInlined
				} else {
					inSchema.Properties["body"] = bodyInlined
					if op.RequestBody.Required {
						inSchema.Required = append(inSchema.Required, "body")
					}
				}
			}
		}

		var outSchema *JSONSchema
		statusKey := strconv.Itoa(entry.spec.SuccessStatus)
		if resp, ok := op.Responses[statusKey]; ok {
			if media, ok := resp.Content["application/json"]; ok && media.Schema != nil {
				outSchema = inlineSchemaForTool(media.Schema, dummyDoc, 0)
			}
		}

		desc := op.Description
		if desc == "" {
			desc = op.Summary
		}
		if desc == "" {
			desc = fmt.Sprintf("%s %s", entry.spec.Method, entry.openAPIPath)
		}

		method := entry.spec.Method
		ann := &MCPToolAnnotations{
			Title:           op.Summary,
			ReadOnlyHint:    method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions,
			DestructiveHint: method == http.MethodDelete,
			IdempotentHint:  method == http.MethodGet || method == http.MethodHead || method == http.MethodPut || method == http.MethodDelete,
		}

		tools = append(tools, MCPToolDefinition{
			Name:         op.OperationID,
			Description:  desc,
			InputSchema:  inSchema,
			OutputSchema: outSchema,
			Annotations:  ann,
		})
	}
	return tools
}

func inlineSchemaForTool(s *JSONSchema, doc *OpenAPIDocument, depth int) *JSONSchema {
	if s == nil || depth > 8 {
		return &JSONSchema{Type: "object"}
	}
	resolved := resolveSchemaRef(s, doc, 0)
	if resolved == nil {
		return &JSONSchema{Type: "object"}
	}
	cp := *resolved
	cp.Ref = ""
	if len(resolved.Properties) > 0 {
		cp.Properties = make(map[string]*JSONSchema, len(resolved.Properties))
		for k, v := range resolved.Properties {
			cp.Properties[k] = inlineSchemaForTool(v, doc, depth+1)
		}
	}
	if resolved.Items != nil {
		cp.Items = inlineSchemaForTool(resolved.Items, doc, depth+1)
	}
	return &cp
}

// --- Zero-Dependency Vanilla ES Module Client Generator ---

// ESMClientOptions configures Vanilla ES Module SDK generation from an OpenAPI 3.1 document.
type ESMClientOptions struct {
	ClientClassName string
	DefaultBaseURL  string
	CSRFHeaderName  string
}

// GenerateVanillaESMClient generates a zero-dependency Vanilla ES Module (.mjs) client
// with JSDoc typedefs, ProblemDetailsError handling, and per-operation async methods.
func GenerateVanillaESMClient(specJSON []byte, opts ESMClientOptions) (string, error) {
	doc, err := ParseOpenAPIDocument(specJSON)
	if err != nil {
		return "", err
	}
	className := sanitizeJSIdentifier(opts.ClientClassName)
	if className == "" {
		className = "RawGoAPIClient"
	}
	csrfHdr := opts.CSRFHeaderName
	if csrfHdr == "" {
		csrfHdr = "X-CSRF-Token"
	}

	var b strings.Builder
	b.WriteString("// Code generated by RawGo OpenAPI 3.1 Vanilla ESM Generator. Zero external dependencies.\n")
	fmt.Fprintf(&b, "// API: %s (%s)\n\n", doc.Info.Title, doc.Info.Version)

	// Emit JSDoc @typedefs for component schemas
	if len(doc.Components.Schemas) > 0 {
		names := slices.Sorted(maps.Keys(doc.Components.Schemas))
		for _, name := range names {
			s := doc.Components.Schemas[name]
			if s == nil {
				continue
			}
			fmt.Fprintf(&b, "/**\n * @typedef {Object} %s\n", sanitizeJSIdentifier(name))
			reqSet := make(map[string]bool, len(s.Required))
			for _, r := range s.Required {
				reqSet[r] = true
			}
			propNames := slices.Sorted(maps.Keys(s.Properties))
			for _, prop := range propNames {
				ps := s.Properties[prop]
				jsType := jsDocType(ps)
				if reqSet[prop] {
					fmt.Fprintf(&b, " * @property {%s} %s\n", jsType, prop)
				} else {
					fmt.Fprintf(&b, " * @property {%s} [%s]\n", jsType, prop)
				}
			}
			b.WriteString(" */\n\n")
		}
	}

	// Emit RFC 9457 ProblemDetailsError
	b.WriteString(`export class ProblemDetailsError extends Error {
  /**
   * @param {ProblemDetails & { status?: number }} problem
   */
  constructor(problem) {
    super(problem?.detail || problem?.title || ` + "`HTTP ${problem?.status ?? 500}`" + `);
    this.name = "ProblemDetailsError";
    this.status = problem?.status ?? 500;
    this.type = problem?.type ?? "about:blank";
    this.title = problem?.title ?? "Error";
    this.detail = problem?.detail ?? "";
    this.code = problem?.code ?? "";
    this.requestId = problem?.request_id ?? "";
    this.errors = problem?.errors ?? null;
  }
}

`)

	fmt.Fprintf(&b, "export class %s {\n", className)
	fmt.Fprintf(&b, `  /**
   * @param {{ baseUrl?: string, headers?: Record<string, string>, getCsrfToken?: () => string, fetch?: typeof globalThis.fetch }} [config]
   */
  constructor(config = {}) {
    this.baseUrl = (config.baseUrl ?? %q).replace(/\/+$/, "");
    this.headers = { ...(config.headers ?? {}) };
    this.getCsrfToken = config.getCsrfToken ?? null;
    this.fetchImpl = config.fetch ?? globalThis.fetch.bind(globalThis);
  }

  async _request(method, path, { query, headers, body, signal } = {}) {
    let url = this.baseUrl + path;
    if (query) {
      const qs = new URLSearchParams();
      for (const [k, v] of Object.entries(query)) {
        if (v === undefined || v === null) continue;
        if (Array.isArray(v)) {
          for (const item of v) qs.append(k, String(item));
        } else {
          qs.set(k, String(v));
        }
      }
      const encoded = qs.toString();
      if (encoded) url += (url.includes("?") ? "&" : "?") + encoded;
    }

    const reqHeaders = { Accept: "application/json, application/problem+json", ...this.headers, ...(headers ?? {}) };
    if (this.getCsrfToken && method !== "GET" && method !== "HEAD") {
      const token = this.getCsrfToken();
      if (token) reqHeaders[%q] = token;
    }

    let payload = undefined;
    if (body !== undefined) {
      reqHeaders["Content-Type"] = "application/json";
      payload = JSON.stringify(body);
    }

    const res = await this.fetchImpl(url, { method, headers: reqHeaders, body: payload, signal });
    if (res.status === 204) return undefined;

    const contentType = (res.headers.get("content-type") ?? "").toLowerCase();
    const isJSON = contentType.includes("json");
    const parsed = isJSON ? await res.json() : await res.text();

    if (!res.ok) {
      if (isJSON && parsed && typeof parsed === "object") {
        throw new ProblemDetailsError({ status: res.status, ...parsed });
      }
      throw new ProblemDetailsError({ status: res.status, title: res.statusText, detail: String(parsed ?? "") });
    }
    return parsed;
  }
`, opts.DefaultBaseURL, csrfHdr)

	// Emit deterministic sorted operations
	paths := slices.Sorted(maps.Keys(doc.Paths))
	usedMethodNames := make(map[string]int)
	for _, p := range paths {
		methodsMap := doc.Paths[p]
		methods := slices.Sorted(maps.Keys(methodsMap))
		for _, m := range methods {
			op := methodsMap[m]
			if op == nil {
				continue
			}
			rawID := op.OperationID
			if rawID == "" {
				rawID = deriveOperationID(m, p)
			}
			fnName := toCamelCaseIdentifier(rawID)
			if count := usedMethodNames[fnName]; count > 0 {
				fnName = fmt.Sprintf("%s%d", fnName, count+1)
			}
			usedMethodNames[fnName]++

			var pathParams, queryParams, headerParams []OpenAPIParameter
			for _, param := range op.Parameters {
				switch param.In {
				case "path":
					pathParams = append(pathParams, param)
				case "query":
					queryParams = append(queryParams, param)
				case "header":
					headerParams = append(headerParams, param)
				}
			}
			hasBody := op.RequestBody != nil

			b.WriteString("\n  /**\n")
			if op.Summary != "" {
				fmt.Fprintf(&b, "   * %s\n", op.Summary)
			}
			b.WriteString("   * @param {Object} [params]\n")
			b.WriteString("   * @param {{ signal?: AbortSignal, headers?: Record<string, string> }} [options]\n")
			b.WriteString("   */\n")
			fmt.Fprintf(&b, "  async %s(params = {}, options = {}) {\n", fnName)

			// Build templated path expression
			jsPathExpr := buildJSTemplatePath(p, pathParams)
			fmt.Fprintf(&b, "    const path = %s;\n", jsPathExpr)

			if len(queryParams) > 0 {
				b.WriteString("    const query = {};\n")
				for _, qp := range queryParams {
					fmt.Fprintf(&b, "    if (params[%q] !== undefined) query[%q] = params[%q];\n", qp.Name, qp.Name, qp.Name)
				}
			}
			if len(headerParams) > 0 {
				b.WriteString("    const headers = { ...(options.headers ?? {}) };\n")
				for _, hp := range headerParams {
					fmt.Fprintf(&b, "    if (params[%q] !== undefined) headers[%q] = String(params[%q]);\n", hp.Name, hp.Name, hp.Name)
				}
			}

			var reqFields []string
			if len(queryParams) > 0 {
				reqFields = append(reqFields, "query")
			}
			if len(headerParams) > 0 {
				reqFields = append(reqFields, "headers")
			} else {
				reqFields = append(reqFields, "headers: options.headers")
			}
			if hasBody {
				reqFields = append(reqFields, "body: params.body !== undefined ? params.body : params")
			}
			reqFields = append(reqFields, "signal: options.signal")

			fmt.Fprintf(&b, "    return this._request(%q, path, { %s });\n", strings.ToUpper(m), strings.Join(reqFields, ", "))
			b.WriteString("  }\n")
		}
	}

	b.WriteString("}\n")
	return b.String(), nil
}

func buildJSTemplatePath(openAPIPath string, pathParams []OpenAPIParameter) string {
	if len(pathParams) == 0 && !strings.Contains(openAPIPath, "{") {
		return strconv.Quote(openAPIPath)
	}
	var b strings.Builder
	b.WriteByte('`')
	segs := strings.Split(openAPIPath, "/")
	for i, seg := range segs {
		if i > 0 {
			b.WriteByte('/')
		}
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			paramName := strings.TrimSuffix(strings.TrimPrefix(seg, "{"), "}")
			fmt.Fprintf(&b, "${encodeURIComponent(String(params[%q]))}", paramName)
		} else {
			b.WriteString(strings.ReplaceAll(seg, "`", "\\`"))
		}
	}
	b.WriteByte('`')
	return b.String()
}

func jsDocType(s *JSONSchema) string {
	if s == nil {
		return "any"
	}
	if s.Ref != "" {
		const prefix = "#/components/schemas/"
		if strings.HasPrefix(s.Ref, prefix) {
			return sanitizeJSIdentifier(strings.TrimPrefix(s.Ref, prefix))
		}
	}
	switch primarySchemaType(s) {
	case "string":
		return "string"
	case "integer", "number":
		return "number"
	case "boolean":
		return "boolean"
	case "array":
		return fmt.Sprintf("Array<%s>", jsDocType(s.Items))
	case "object":
		return "Record<string, any>"
	default:
		return "any"
	}
}

func sanitizeJSIdentifier(raw string) string {
	var b strings.Builder
	for i, r := range raw {
		if unicode.IsLetter(r) || r == '_' || r == '$' || (i > 0 && unicode.IsDigit(r)) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func toCamelCaseIdentifier(s string) string {
	var parts []string
	var cur strings.Builder
	var prev rune
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if cur.Len() > 0 && unicode.IsUpper(r) && (unicode.IsLower(prev) || unicode.IsDigit(prev)) {
				parts = append(parts, cur.String())
				cur.Reset()
			}
			cur.WriteRune(r)
			prev = r
		} else {
			if cur.Len() > 0 {
				parts = append(parts, cur.String())
				cur.Reset()
			}
			prev = 0
		}
	}
	if cur.Len() > 0 {
		parts = append(parts, cur.String())
	}
	if len(parts) == 0 {
		return "callOperation"
	}
	var out strings.Builder
	for i, p := range parts {
		if i == 0 {
			out.WriteString(strings.ToLower(p))
		} else {
			out.WriteString(strings.ToUpper(p[:1]) + strings.ToLower(p[1:]))
		}
	}
	id := out.String()
	if unicode.IsDigit(rune(id[0])) {
		return "op" + id
	}
	return id
}

// --- Strict-CSP Zero-CDN Interactive API Explorer ---

const explorerStrictCSP = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; font-src 'self'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

// ExplorerOptions configures the embedded zero-dependency Strict-CSP OpenAPI 3.1 Explorer UI.
type ExplorerOptions struct {
	Title          string
	SpecURL        string
	Prefix         string
	Registry       *ContractRegistry
	CSRFHeaderName string
	CSRFCookieName string
}

// ExplorerHandler serves a strict-CSP, zero-CDN interactive API explorer (HTML + external CSS + Vanilla ESM JS).
// It requires zero inline styles and zero inline scripts.
func ExplorerHandler(opts ExplorerOptions) http.Handler {
	title := strings.TrimSpace(opts.Title)
	if title == "" && opts.Registry != nil {
		title = opts.Registry.cfg.Title + " — API Explorer"
	}
	if title == "" {
		title = "RawGo OpenAPI 3.1 Explorer"
	}
	csrfHeader := strings.TrimSpace(opts.CSRFHeaderName)
	if csrfHeader == "" {
		csrfHeader = "X-CSRF-Token"
	}
	csrfCookie := strings.TrimSpace(opts.CSRFCookieName)
	if csrfCookie == "" {
		csrfCookie = "csrf_token"
	}
	prefix := strings.TrimRight(strings.TrimSpace(opts.Prefix), "/")

	cssBytes := []byte(explorerStylesheet)
	cssETag := ComputeETag(cssBytes, false)
	jsBytes := []byte(explorerScriptESM)
	jsETag := ComputeETag(jsBytes, false)

	var specHandler http.Handler
	if opts.Registry != nil {
		specHandler = opts.Registry.SpecHandler()
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			_ = WriteProblem(w, r, ProblemDetails{
				Status: http.StatusMethodNotAllowed,
				Title:  "Method Not Allowed",
				Code:   "method_not_allowed",
				Detail: "Explorer supports GET and HEAD requests only.",
			})
			return
		}

		reqPath := r.URL.Path
		switch {
		case strings.HasSuffix(reqPath, "/explorer.css") || reqPath == "explorer.css":
			w.Header().Set("Content-Security-Policy", explorerStrictCSP)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			SetCacheControl(w, "public", "max-age=300")
			if CheckConditional(w, r, cssETag, time.Time{}) {
				return
			}
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write(cssBytes)
			}
			return

		case strings.HasSuffix(reqPath, "/explorer.js") || reqPath == "explorer.js":
			w.Header().Set("Content-Security-Policy", explorerStrictCSP)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			SetCacheControl(w, "public", "max-age=300")
			if CheckConditional(w, r, jsETag, time.Time{}) {
				return
			}
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write(jsBytes)
			}
			return

		case specHandler != nil && (strings.HasSuffix(reqPath, "/openapi.json") || reqPath == "openapi.json"):
			specHandler.ServeHTTP(w, r)
			return
		}

		assetBase := prefix
		if assetBase == "" {
			assetBase = strings.TrimRight(reqPath, "/")
		}
		specURL := opts.SpecURL
		if specURL == "" {
			if specHandler != nil {
				specURL = assetBase + "/openapi.json"
			} else {
				specURL = "./openapi.json"
			}
		}

		pageHTML := renderExplorerHTML(title, assetBase, specURL, csrfHeader, csrfCookie)
		w.Header().Set("Content-Security-Policy", explorerStrictCSP)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		_ = HTML(w, http.StatusOK, pageHTML)
	})
}
