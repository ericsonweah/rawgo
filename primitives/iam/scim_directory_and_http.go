package iam

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SCIMListResponse represents an RFC 7644 section 3.4.2 ListResponse payload.
type SCIMListResponse struct {
	Schemas      []string `json:"schemas"`
	TotalResults int      `json:"totalResults"`
	StartIndex   int      `json:"startIndex"`
	ItemsPerPage int      `json:"itemsPerPage"`
	Resources    []any    `json:"Resources"`
}

// SCIMErrorResponse represents an RFC 7644 section 3.12 error payload.
type SCIMErrorResponse struct {
	Schemas  []string `json:"schemas"`
	ScimType string   `json:"scimType,omitempty"`
	Detail   string   `json:"detail"`
	Status   string   `json:"status"`
}

// SCIMBulkOperation represents a single operation in an RFC 7644 section 3.7 BulkRequest.
type SCIMBulkOperation struct {
	Method  string          `json:"method"`
	BulkID  string          `json:"bulkId,omitempty"`
	Version string          `json:"version,omitempty"`
	Path    string          `json:"path"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// SCIMBulkRequest represents an RFC 7644 section 3.7 BulkRequest.
type SCIMBulkRequest struct {
	Schemas      []string            `json:"schemas"`
	FailOnErrors int                 `json:"failOnErrors,omitempty"`
	Operations   []SCIMBulkOperation `json:"Operations"`
}

// SCIMBulkResult represents an individual operation result in a SCIMBulkResponse.
type SCIMBulkResult struct {
	Method   string `json:"method"`
	BulkID   string `json:"bulkId,omitempty"`
	Version  string `json:"version,omitempty"`
	Location string `json:"location,omitempty"`
	Status   string `json:"status"`
	Response any    `json:"response,omitempty"`
}

// SCIMBulkResponse represents an RFC 7644 section 3.7 BulkResponse.
type SCIMBulkResponse struct {
	Schemas    []string         `json:"schemas"`
	Operations []SCIMBulkResult `json:"Operations"`
}

// SCIMLifecycleHook is invoked when users or groups are provisioned, modified, or deactivated.
type SCIMLifecycleHook func(event string, user *SCIMUser, group *SCIMGroup)

// SCIMDirectory manages RFC 7643/7644 Users and Groups with ETag optimistic concurrency and JIT role mapping.
type SCIMDirectory struct {
	mu          sync.RWMutex
	baseURL     string
	users       map[string]SCIMUser
	userByName  map[string]string
	groups      map[string]SCIMGroup
	groupByName map[string]string
	roleRules   []RoleMappingRule
	hooks       []SCIMLifecycleHook
}

// NewSCIMDirectory creates a new SCIM 2.0 directory.
func NewSCIMDirectory(baseURL string) *SCIMDirectory {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "/scim/v2"
	}
	return &SCIMDirectory{
		baseURL:     base,
		users:       make(map[string]SCIMUser),
		userByName:  make(map[string]string),
		groups:      make(map[string]SCIMGroup),
		groupByName: make(map[string]string),
	}
}

// OnLifecycleEvent registers a callback invoked on SCIM user/group changes.
func (d *SCIMDirectory) OnLifecycleEvent(hook SCIMLifecycleHook) {
	if hook == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.hooks = append(d.hooks, hook)
}

// AddRoleMappingRule registers a JIT role mapping rule evaluated during user/group provisioning.
func (d *SCIMDirectory) AddRoleMappingRule(rule RoleMappingRule) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.roleRules = append(d.roleRules, rule)
}

func randomID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func formatETag(version int) string {
	return fmt.Sprintf(`W/"v%d"`, version)
}

func checkETagMatch(ifMatch string, currentETag string) bool {
	trimmed := strings.TrimSpace(ifMatch)
	if trimmed == "" || trimmed == "*" {
		return true
	}
	return trimmed == currentETag
}

// CreateUser provisions a new SCIM 2.0 User.
func (d *SCIMDirectory) CreateUser(input SCIMUser) (SCIMUser, error) {
	d.mu.Lock()
	u, err := d.createUserLocked(input)
	hooks := slices.Clone(d.hooks)
	d.mu.Unlock()
	if err == nil {
		for _, h := range hooks {
			h("user.created", &u, nil)
		}
	}
	return u, err
}

func (d *SCIMDirectory) createUserLocked(input SCIMUser) (SCIMUser, error) {
	uname := strings.ToLower(strings.TrimSpace(input.UserName))
	if uname == "" {
		return SCIMUser{}, fmt.Errorf("%w: userName is required", ErrSCIMInvalidPatch)
	}
	if _, exists := d.userByName[uname]; exists {
		return SCIMUser{}, fmt.Errorf("%w: userName %q already exists", ErrSCIMConflict, input.UserName)
	}
	now := time.Now().UTC()
	if strings.TrimSpace(input.ID) == "" {
		input.ID = randomID("usr")
	}
	if len(input.Schemas) == 0 {
		input.Schemas = []string{SchemaSCIMUser}
		if input.Enterprise != nil {
			input.Schemas = append(input.Schemas, SchemaSCIMEnterprise)
		}
	}
	input.VersionCount = 1
	input.Meta = SCIMMeta{
		ResourceType: "User",
		Created:      now,
		LastModified: now,
		Location:     d.baseURL + "/Users/" + input.ID,
		Version:      formatETag(1),
	}
	d.applyJITRolesLocked(&input)
	d.users[input.ID] = input
	d.userByName[uname] = input.ID
	return input, nil
}

func (d *SCIMDirectory) applyJITRolesLocked(u *SCIMUser) {
	dept := ""
	if u.Enterprise != nil {
		dept = u.Enterprise.Department
	}
	mapped := EvaluateJITRoles(d.roleRules, u.Groups, map[string]string{
		"department": dept,
		"title":      u.Title,
		"email":      u.PrimaryEmail(),
	})
	for _, r := range mapped {
		if !slices.Contains(u.Roles, r) {
			u.Roles = append(u.Roles, r)
		}
	}
}

// GetUser retrieves a SCIMUser by ID.
func (d *SCIMDirectory) GetUser(id string) (SCIMUser, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	u, ok := d.users[strings.TrimSpace(id)]
	if !ok {
		return SCIMUser{}, ErrSCIMNotFound
	}
	return u, nil
}

// PatchUser applies an RFC 7644 PatchOp to a SCIMUser with optional If-Match ETag enforcement.
func (d *SCIMDirectory) PatchUser(id string, req SCIMPatchRequest, ifMatch string) (SCIMUser, error) {
	d.mu.Lock()
	u, ok := d.users[strings.TrimSpace(id)]
	if !ok {
		d.mu.Unlock()
		return SCIMUser{}, ErrSCIMNotFound
	}
	if !checkETagMatch(ifMatch, u.Meta.Version) {
		d.mu.Unlock()
		return SCIMUser{}, ErrSCIMPrecondition
	}
	oldUname := strings.ToLower(strings.TrimSpace(u.UserName))
	wasActive := u.Active
	if err := ApplyUserPatch(&u, req); err != nil {
		d.mu.Unlock()
		return SCIMUser{}, err
	}
	newUname := strings.ToLower(strings.TrimSpace(u.UserName))
	if newUname != oldUname {
		if existingID, taken := d.userByName[newUname]; taken && existingID != u.ID {
			d.mu.Unlock()
			return SCIMUser{}, ErrSCIMConflict
		}
		delete(d.userByName, oldUname)
		d.userByName[newUname] = u.ID
	}
	u.VersionCount++
	u.Meta.LastModified = time.Now().UTC()
	u.Meta.Version = formatETag(u.VersionCount)
	d.applyJITRolesLocked(&u)
	d.users[u.ID] = u
	hooks := slices.Clone(d.hooks)
	d.mu.Unlock()

	evt := "user.updated"
	if wasActive && !u.Active {
		evt = "user.deactivated"
	}
	for _, h := range hooks {
		h(evt, &u, nil)
	}
	return u, nil
}

// DeleteUser removes a SCIMUser by ID.
func (d *SCIMDirectory) DeleteUser(id string, ifMatch string) error {
	d.mu.Lock()
	u, ok := d.users[strings.TrimSpace(id)]
	if !ok {
		d.mu.Unlock()
		return ErrSCIMNotFound
	}
	if !checkETagMatch(ifMatch, u.Meta.Version) {
		d.mu.Unlock()
		return ErrSCIMPrecondition
	}
	delete(d.users, u.ID)
	delete(d.userByName, strings.ToLower(strings.TrimSpace(u.UserName)))
	hooks := slices.Clone(d.hooks)
	d.mu.Unlock()

	for _, h := range hooks {
		h("user.deleted", &u, nil)
	}
	return nil
}

// QueryUsers evaluates an optional SCIM 2.0 filter and 1-based pagination (startIndex, count).
func (d *SCIMDirectory) QueryUsers(filter string, startIndex, count int) (SCIMListResponse, error) {
	var expr FilterExpr
	var err error
	if strings.TrimSpace(filter) != "" {
		expr, err = ParseSCIMFilter(filter)
		if err != nil {
			return SCIMListResponse{}, err
		}
	}
	d.mu.RLock()
	var matched []SCIMUser
	for _, u := range d.users {
		if MatchSCIMUser(expr, u) {
			matched = append(matched, u)
		}
	}
	d.mu.RUnlock()

	slices.SortFunc(matched, func(a, b SCIMUser) int {
		return strings.Compare(a.ID, b.ID)
	})
	total := len(matched)
	if startIndex < 1 {
		startIndex = 1
	}
	if count <= 0 {
		count = 100
	}
	startOffset := startIndex - 1
	if startOffset > total {
		startOffset = total
	}
	endOffset := startOffset + count
	if endOffset > total {
		endOffset = total
	}
	page := matched[startOffset:endOffset]
	resources := make([]any, len(page))
	for i := range page {
		resources[i] = page[i]
	}
	return SCIMListResponse{
		Schemas:      []string{SchemaSCIMListResponse},
		TotalResults: total,
		StartIndex:   startIndex,
		ItemsPerPage: len(resources),
		Resources:    resources,
	}, nil
}

// CreateGroup provisions a new SCIM 2.0 Group and synchronizes group memberships onto member SCIMUsers.
func (d *SCIMDirectory) CreateGroup(input SCIMGroup) (SCIMGroup, error) {
	d.mu.Lock()
	g, err := d.createGroupLocked(input)
	hooks := slices.Clone(d.hooks)
	d.mu.Unlock()
	if err == nil {
		for _, h := range hooks {
			h("group.created", nil, &g)
		}
	}
	return g, err
}

func (d *SCIMDirectory) createGroupLocked(input SCIMGroup) (SCIMGroup, error) {
	gname := strings.ToLower(strings.TrimSpace(input.DisplayName))
	if gname == "" {
		return SCIMGroup{}, fmt.Errorf("%w: displayName is required", ErrSCIMInvalidPatch)
	}
	if _, exists := d.groupByName[gname]; exists {
		return SCIMGroup{}, fmt.Errorf("%w: group %q already exists", ErrSCIMConflict, input.DisplayName)
	}
	now := time.Now().UTC()
	if strings.TrimSpace(input.ID) == "" {
		input.ID = randomID("grp")
	}
	if len(input.Schemas) == 0 {
		input.Schemas = []string{SchemaSCIMGroup}
	}
	input.VersionCount = 1
	input.Meta = SCIMMeta{
		ResourceType: "Group",
		Created:      now,
		LastModified: now,
		Location:     d.baseURL + "/Groups/" + input.ID,
		Version:      formatETag(1),
	}
	d.groups[input.ID] = input
	d.groupByName[gname] = input.ID
	d.syncGroupMembershipsLocked()
	return input, nil
}

// PatchGroup applies an RFC 7644 PatchOp to a SCIMGroup and re-evaluates JIT roles on affected users.
func (d *SCIMDirectory) PatchGroup(id string, req SCIMPatchRequest, ifMatch string) (SCIMGroup, error) {
	d.mu.Lock()
	g, ok := d.groups[strings.TrimSpace(id)]
	if !ok {
		d.mu.Unlock()
		return SCIMGroup{}, ErrSCIMNotFound
	}
	if !checkETagMatch(ifMatch, g.Meta.Version) {
		d.mu.Unlock()
		return SCIMGroup{}, ErrSCIMPrecondition
	}
	if err := ApplyGroupPatch(&g, req); err != nil {
		d.mu.Unlock()
		return SCIMGroup{}, err
	}
	g.VersionCount++
	g.Meta.LastModified = time.Now().UTC()
	g.Meta.Version = formatETag(g.VersionCount)
	d.groups[g.ID] = g
	d.syncGroupMembershipsLocked()
	hooks := slices.Clone(d.hooks)
	d.mu.Unlock()

	for _, h := range hooks {
		h("group.updated", nil, &g)
	}
	return g, nil
}

func (d *SCIMDirectory) syncGroupMembershipsLocked() {
	groupsByUser := make(map[string][]string)
	for _, g := range d.groups {
		for _, m := range g.Members {
			groupsByUser[m.Value] = append(groupsByUser[m.Value], g.DisplayName)
		}
	}
	for uid, u := range d.users {
		u.Groups = groupsByUser[uid]
		d.applyJITRolesLocked(&u)
		d.users[uid] = u
	}
}

// GetGroup retrieves a SCIMGroup by ID.
func (d *SCIMDirectory) GetGroup(id string) (SCIMGroup, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	g, ok := d.groups[strings.TrimSpace(id)]
	if !ok {
		return SCIMGroup{}, ErrSCIMNotFound
	}
	return g, nil
}

// QueryGroups evaluates an optional SCIM 2.0 filter and 1-based pagination.
func (d *SCIMDirectory) QueryGroups(filter string, startIndex, count int) (SCIMListResponse, error) {
	var expr FilterExpr
	var err error
	if strings.TrimSpace(filter) != "" {
		expr, err = ParseSCIMFilter(filter)
		if err != nil {
			return SCIMListResponse{}, err
		}
	}
	d.mu.RLock()
	var matched []SCIMGroup
	for _, g := range d.groups {
		if MatchSCIMGroup(expr, g) {
			matched = append(matched, g)
		}
	}
	d.mu.RUnlock()

	slices.SortFunc(matched, func(a, b SCIMGroup) int {
		return strings.Compare(a.ID, b.ID)
	})
	total := len(matched)
	if startIndex < 1 {
		startIndex = 1
	}
	if count <= 0 {
		count = 100
	}
	startOffset := startIndex - 1
	if startOffset > total {
		startOffset = total
	}
	endOffset := startOffset + count
	if endOffset > total {
		endOffset = total
	}
	page := matched[startOffset:endOffset]
	resources := make([]any, len(page))
	for i := range page {
		resources[i] = page[i]
	}
	return SCIMListResponse{
		Schemas:      []string{SchemaSCIMListResponse},
		TotalResults: total,
		StartIndex:   startIndex,
		ItemsPerPage: len(resources),
		Resources:    resources,
	}, nil
}

// ProcessBulk executes an RFC 7644 section 3.7 BulkRequest with `bulkId:` cross-reference substitution.
func (d *SCIMDirectory) ProcessBulk(req SCIMBulkRequest) SCIMBulkResponse {
	bulkIDMap := make(map[string]string)
	results := make([]SCIMBulkResult, 0, len(req.Operations))
	errorCount := 0

	for _, op := range req.Operations {
		if req.FailOnErrors > 0 && errorCount >= req.FailOnErrors {
			break
		}
		method := strings.ToUpper(strings.TrimSpace(op.Method))
		resolvedPath := resolveBulkRefs(op.Path, bulkIDMap)
		resolvedData := []byte(resolveBulkRefs(string(op.Data), bulkIDMap))

		res := SCIMBulkResult{
			Method: method,
			BulkID: op.BulkID,
		}
		switch {
		case method == http.MethodPost && strings.HasPrefix(resolvedPath, "/Users"):
			var u SCIMUser
			if err := json.Unmarshal(resolvedData, &u); err != nil {
				res.Status = "400"
				res.Response = scimErrorObj(http.StatusBadRequest, "invalidSyntax", err.Error())
				errorCount++
			} else if created, err := d.CreateUser(u); err != nil {
				status := scimErrorStatus(err)
				res.Status = strconv.Itoa(status)
				res.Response = scimErrorObj(status, "uniqueness", err.Error())
				errorCount++
			} else {
				if op.BulkID != "" {
					bulkIDMap[op.BulkID] = created.ID
				}
				res.Status = "201"
				res.Location = created.Meta.Location
				res.Version = created.Meta.Version
			}
		case method == http.MethodPost && strings.HasPrefix(resolvedPath, "/Groups"):
			var g SCIMGroup
			if err := json.Unmarshal(resolvedData, &g); err != nil {
				res.Status = "400"
				res.Response = scimErrorObj(http.StatusBadRequest, "invalidSyntax", err.Error())
				errorCount++
			} else if created, err := d.CreateGroup(g); err != nil {
				status := scimErrorStatus(err)
				res.Status = strconv.Itoa(status)
				res.Response = scimErrorObj(status, "uniqueness", err.Error())
				errorCount++
			} else {
				if op.BulkID != "" {
					bulkIDMap[op.BulkID] = created.ID
				}
				res.Status = "201"
				res.Location = created.Meta.Location
				res.Version = created.Meta.Version
			}
		case method == http.MethodPatch && strings.HasPrefix(resolvedPath, "/Users/"):
			uid := strings.TrimPrefix(resolvedPath, "/Users/")
			var patch SCIMPatchRequest
			if err := json.Unmarshal(resolvedData, &patch); err != nil {
				res.Status = "400"
				errorCount++
			} else if updated, err := d.PatchUser(uid, patch, op.Version); err != nil {
				status := scimErrorStatus(err)
				res.Status = strconv.Itoa(status)
				errorCount++
			} else {
				res.Status = "200"
				res.Location = updated.Meta.Location
				res.Version = updated.Meta.Version
			}
		default:
			res.Status = "400"
			errorCount++
		}
		results = append(results, res)
	}
	return SCIMBulkResponse{
		Schemas:    []string{SchemaSCIMBulkResponse},
		Operations: results,
	}
}

func resolveBulkRefs(s string, bulkIDMap map[string]string) string {
	out := s
	for k, v := range bulkIDMap {
		out = strings.ReplaceAll(out, "bulkId:"+k, v)
	}
	return out
}

func scimErrorStatus(err error) int {
	switch {
	case errors.Is(err, ErrSCIMNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrSCIMConflict):
		return http.StatusConflict
	case errors.Is(err, ErrSCIMPrecondition):
		return http.StatusPreconditionFailed
	case errors.Is(err, ErrSCIMInvalidFilter), errors.Is(err, ErrSCIMInvalidPatch):
		return http.StatusBadRequest
	default:
		return http.StatusBadRequest
	}
}

func scimErrorObj(status int, scimType, detail string) SCIMErrorResponse {
	return SCIMErrorResponse{
		Schemas:  []string{SchemaSCIMError},
		ScimType: scimType,
		Detail:   detail,
		Status:   strconv.Itoa(status),
	}
}

func writeSCIMJSON(w http.ResponseWriter, status int, etag string, payload any) {
	w.Header().Set("Content-Type", "application/scim+json; charset=utf-8")
	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// Handler returns an RFC 7644 compliant http.Handler serving /Users, /Groups, /Bulk, and /ServiceProviderConfig.
func (d *SCIMDirectory) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		relPath := strings.TrimPrefix(r.URL.Path, d.baseURL)
		if relPath == "" {
			relPath = "/"
		}
		switch {
		case relPath == "/ServiceProviderConfig" && r.Method == http.MethodGet:
			writeSCIMJSON(w, http.StatusOK, `W/"spc-1"`, map[string]any{
				"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"},
				"patch":   map[string]any{"supported": true},
				"bulk":    map[string]any{"supported": true, "maxOperations": 1000, "maxPayloadSize": 1048576},
				"filter":  map[string]any{"supported": true, "maxResults": 200},
				"etag":    map[string]any{"supported": true},
			})
		case relPath == "/Users" && r.Method == http.MethodGet:
			startIdx, _ := strconv.Atoi(r.URL.Query().Get("startIndex"))
			count, _ := strconv.Atoi(r.URL.Query().Get("count"))
			res, err := d.QueryUsers(r.URL.Query().Get("filter"), startIdx, count)
			if err != nil {
				st := scimErrorStatus(err)
				writeSCIMJSON(w, st, "", scimErrorObj(st, "invalidFilter", err.Error()))
				return
			}
			writeSCIMJSON(w, http.StatusOK, "", res)
		case relPath == "/Users" && r.Method == http.MethodPost:
			var u SCIMUser
			body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err := json.Unmarshal(body, &u); err != nil {
				writeSCIMJSON(w, http.StatusBadRequest, "", scimErrorObj(http.StatusBadRequest, "invalidSyntax", err.Error()))
				return
			}
			created, err := d.CreateUser(u)
			if err != nil {
				st := scimErrorStatus(err)
				writeSCIMJSON(w, st, "", scimErrorObj(st, "uniqueness", err.Error()))
				return
			}
			writeSCIMJSON(w, http.StatusCreated, created.Meta.Version, created)
		case strings.HasPrefix(relPath, "/Users/"):
			uid := strings.TrimPrefix(relPath, "/Users/")
			switch r.Method {
			case http.MethodGet:
				u, err := d.GetUser(uid)
				if err != nil {
					writeSCIMJSON(w, http.StatusNotFound, "", scimErrorObj(http.StatusNotFound, "", err.Error()))
					return
				}
				writeSCIMJSON(w, http.StatusOK, u.Meta.Version, u)
			case http.MethodPatch:
				var patch SCIMPatchRequest
				body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
				if err := json.Unmarshal(body, &patch); err != nil {
					writeSCIMJSON(w, http.StatusBadRequest, "", scimErrorObj(http.StatusBadRequest, "invalidSyntax", err.Error()))
					return
				}
				updated, err := d.PatchUser(uid, patch, r.Header.Get("If-Match"))
				if err != nil {
					st := scimErrorStatus(err)
					writeSCIMJSON(w, st, "", scimErrorObj(st, "invalidValue", err.Error()))
					return
				}
				writeSCIMJSON(w, http.StatusOK, updated.Meta.Version, updated)
			case http.MethodDelete:
				if err := d.DeleteUser(uid, r.Header.Get("If-Match")); err != nil {
					st := scimErrorStatus(err)
					writeSCIMJSON(w, st, "", scimErrorObj(st, "", err.Error()))
					return
				}
				w.WriteHeader(http.StatusNoContent)
			default:
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
		case relPath == "/Groups" && r.Method == http.MethodGet:
			startIdx, _ := strconv.Atoi(r.URL.Query().Get("startIndex"))
			count, _ := strconv.Atoi(r.URL.Query().Get("count"))
			res, err := d.QueryGroups(r.URL.Query().Get("filter"), startIdx, count)
			if err != nil {
				st := scimErrorStatus(err)
				writeSCIMJSON(w, st, "", scimErrorObj(st, "invalidFilter", err.Error()))
				return
			}
			writeSCIMJSON(w, http.StatusOK, "", res)
		case relPath == "/Groups" && r.Method == http.MethodPost:
			var g SCIMGroup
			body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err := json.Unmarshal(body, &g); err != nil {
				writeSCIMJSON(w, http.StatusBadRequest, "", scimErrorObj(http.StatusBadRequest, "invalidSyntax", err.Error()))
				return
			}
			created, err := d.CreateGroup(g)
			if err != nil {
				st := scimErrorStatus(err)
				writeSCIMJSON(w, st, "", scimErrorObj(st, "uniqueness", err.Error()))
				return
			}
			writeSCIMJSON(w, http.StatusCreated, created.Meta.Version, created)
		case strings.HasPrefix(relPath, "/Groups/"):
			gid := strings.TrimPrefix(relPath, "/Groups/")
			switch r.Method {
			case http.MethodGet:
				g, err := d.GetGroup(gid)
				if err != nil {
					writeSCIMJSON(w, http.StatusNotFound, "", scimErrorObj(http.StatusNotFound, "", err.Error()))
					return
				}
				writeSCIMJSON(w, http.StatusOK, g.Meta.Version, g)
			case http.MethodPatch:
				var patch SCIMPatchRequest
				body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
				if err := json.Unmarshal(body, &patch); err != nil {
					writeSCIMJSON(w, http.StatusBadRequest, "", scimErrorObj(http.StatusBadRequest, "invalidSyntax", err.Error()))
					return
				}
				updated, err := d.PatchGroup(gid, patch, r.Header.Get("If-Match"))
				if err != nil {
					st := scimErrorStatus(err)
					writeSCIMJSON(w, st, "", scimErrorObj(st, "invalidValue", err.Error()))
					return
				}
				writeSCIMJSON(w, http.StatusOK, updated.Meta.Version, updated)
			default:
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
		case relPath == "/Bulk" && r.Method == http.MethodPost:
			var bulk SCIMBulkRequest
			body, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
			if err := json.Unmarshal(body, &bulk); err != nil {
				writeSCIMJSON(w, http.StatusBadRequest, "", scimErrorObj(http.StatusBadRequest, "invalidSyntax", err.Error()))
				return
			}
			resp := d.ProcessBulk(bulk)
			writeSCIMJSON(w, http.StatusOK, "", resp)
		default:
			writeSCIMJSON(w, http.StatusNotFound, "", scimErrorObj(http.StatusNotFound, "", "endpoint not found"))
		}
	})
}
