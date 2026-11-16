package auth

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func doSCIMReq(t *testing.T, h http.Handler, method, path string, headers map[string]string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		switch b := body.(type) {
		case string:
			buf.WriteString(b)
		case []byte:
			buf.Write(b)
		default:
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatalf("encode request body: %v", err)
			}
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", SCIMMediaType)
	}
	req.Header.Set("Accept", SCIMMediaType)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSCIMServerDiscoveryUsersGroupsETagAndPatch(t *testing.T) {
	if Version != "v0.15.0" {
		t.Fatalf("Version = %q, want v0.15.0", Version)
	}

	scimSrv := NewSCIMServer(SCIMServerConfig{
		BasePath:    "/scim/v2",
		BaseURL:     "https://idp.rawgo.dev/scim/v2",
		BearerToken: "scim_secret_token_v12",
	})
	authHdr := map[string]string{"Authorization": "Bearer scim_secret_token_v12"}

	// Unauthorized check
	unauth := doSCIMReq(t, scimSrv, http.MethodGet, "/scim/v2/ServiceProviderConfig", nil, nil)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token, got %d", unauth.Code)
	}

	// Discovery endpoints
	for _, ep := range []string{
		"/scim/v2/ServiceProviderConfig",
		"/scim/v2/Schemas",
		"/scim/v2/Schemas/" + url.PathEscape(SCIMSchemaUser),
		"/scim/v2/ResourceTypes",
		"/scim/v2/ResourceTypes/User",
	} {
		rec := doSCIMReq(t, scimSrv, http.MethodGet, ep, authHdr, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200 (body=%s)", ep, rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, SCIMMediaType) {
			t.Fatalf("GET %s Content-Type = %q, want %s", ep, ct, SCIMMediaType)
		}
	}

	// Create User (201 Created + weak ETag + password never echoed)
	createRec := doSCIMReq(t, scimSrv, http.MethodPost, "/scim/v2/Users", authHdr, map[string]any{
		"schemas":    []string{SCIMSchemaUser, SCIMSchemaEnterpriseUser},
		"userName":   "alice.chen",
		"externalId": "ext-alice-01",
		"password":   "SuperSecretDoNotEcho!123",
		"name": map[string]any{
			"givenName":  "Alice",
			"familyName": "Chen",
		},
		"emails": []map[string]any{
			{"value": "alice@rawgo.dev", "type": "work", "primary": true},
			{"value": "alice.personal@example.org", "type": "home"},
		},
		SCIMSchemaEnterpriseUser: map[string]any{
			"department":     "Cryptography",
			"employeeNumber": "EMP-001",
		},
	})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /Users status = %d, want 201: %s", createRec.Code, createRec.Body.String())
	}
	if strings.Contains(createRec.Body.String(), "SuperSecretDoNotEcho") {
		t.Fatalf("SCIM User response leaked password field: %s", createRec.Body.String())
	}
	etag1 := createRec.Header().Get("ETag")
	if !strings.HasPrefix(etag1, `W/"`) {
		t.Fatalf("expected weak SHA-256 ETag W/\"...\", got %q", etag1)
	}
	var alice SCIMUser
	if err := json.Unmarshal(createRec.Body.Bytes(), &alice); err != nil {
		t.Fatalf("decode created SCIMUser: %v", err)
	}
	if !alice.Active || alice.Meta.Version != etag1 {
		t.Fatalf("expected Active=true and meta.version=%s, got active=%v version=%s", etag1, alice.Active, alice.Meta.Version)
	}

	// Duplicate userName (case-insensitive) -> 409 Conflict uniqueness
	dupRec := doSCIMReq(t, scimSrv, http.MethodPost, "/scim/v2/Users", authHdr, map[string]any{
		"schemas":  []string{SCIMSchemaUser},
		"userName": "ALICE.CHEN",
	})
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("duplicate userName status = %d, want 409", dupRec.Code)
	}

	// Atomic PatchOp rollback check: valid replace followed by illegal readOnly id mutation -> 400 mutability & zero state change!
	badPatch := doSCIMReq(t, scimSrv, http.MethodPatch, "/scim/v2/Users/"+alice.ID, authHdr, map[string]any{
		"schemas": []string{SCIMSchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "replace", "path": "title", "value": "ShouldBeRolledBack"},
			{"op": "replace", "path": "id", "value": "hacked_id"},
		},
	})
	if badPatch.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 mutability on id patch, got %d", badPatch.Code)
	}
	getAfterBadPatch := doSCIMReq(t, scimSrv, http.MethodGet, "/scim/v2/Users/"+alice.ID, authHdr, nil)
	var unchanged SCIMUser
	_ = json.Unmarshal(getAfterBadPatch.Body.Bytes(), &unchanged)
	if unchanged.Title != "" || unchanged.Meta.Version != etag1 {
		t.Fatalf("atomic PatchOp rollback failed: title=%q etag=%q", unchanged.Title, unchanged.Meta.Version)
	}

	// Valid multi-op PatchOp with If-Match optimistic concurrency (`replace` work email via valuePath, `remove` home email, `add` title)
	patchHdr := map[string]string{
		"Authorization": "Bearer scim_secret_token_v12",
		"If-Match":      etag1,
	}
	patchRec := doSCIMReq(t, scimSrv, http.MethodPatch, "/scim/v2/Users/"+alice.ID, patchHdr, map[string]any{
		"schemas": []string{SCIMSchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "Replace", "path": `emails[type eq "work"].value`, "value": "alice.chen@rawgo.dev"},
			{"op": "remove", "path": `emails[type eq "home"]`},
			{"op": "add", "value": map[string]any{"title": "Principal Security Engineer"}},
		},
	})
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH /Users/%s status = %d, want 200: %s", alice.ID, patchRec.Code, patchRec.Body.String())
	}
	etag2 := patchRec.Header().Get("ETag")
	if etag2 == "" || etag2 == etag1 {
		t.Fatalf("expected rotated ETag after PATCH, got %q (prev %q)", etag2, etag1)
	}
	var patchedAlice SCIMUser
	_ = json.Unmarshal(patchRec.Body.Bytes(), &patchedAlice)
	if len(patchedAlice.Emails) != 1 || patchedAlice.Emails[0].Value != "alice.chen@rawgo.dev" || patchedAlice.Title != "Principal Security Engineer" {
		t.Fatalf("unexpected patched user state: %+v", patchedAlice)
	}

	// Stale If-Match ETag -> 412 Precondition Failed!
	staleHdr := map[string]string{
		"Authorization": "Bearer scim_secret_token_v12",
		"If-Match":      etag1,
	}
	staleRec := doSCIMReq(t, scimSrv, http.MethodPatch, "/scim/v2/Users/"+alice.ID, staleHdr, map[string]any{
		"schemas":    []string{SCIMSchemaPatchOp},
		"Operations": []map[string]any{{"op": "replace", "path": "title", "value": "StaleWrite"}},
	})
	if staleRec.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale If-Match status = %d, want 412 Precondition Failed: %s", staleRec.Code, staleRec.Body.String())
	}

	// Group creation & User.Groups readOnly projection
	grpRec := doSCIMReq(t, scimSrv, http.MethodPost, "/scim/v2/Groups", authHdr, map[string]any{
		"schemas":     []string{SCIMSchemaGroup},
		"displayName": "Staff-Cryptographers",
		"members": []map[string]any{
			{"value": alice.ID, "display": "Alice Chen"},
		},
	})
	if grpRec.Code != http.StatusCreated {
		t.Fatalf("POST /Groups status = %d, want 201: %s", grpRec.Code, grpRec.Body.String())
	}
	var grp SCIMGroup
	_ = json.Unmarshal(grpRec.Body.Bytes(), &grp)

	userWithGroup := doSCIMReq(t, scimSrv, http.MethodGet, "/scim/v2/Users/"+alice.ID, authHdr, nil)
	var projAlice SCIMUser
	_ = json.Unmarshal(userWithGroup.Body.Bytes(), &projAlice)
	if len(projAlice.Groups) != 1 || projAlice.Groups[0].Value != grp.ID {
		t.Fatalf("expected Alice to project group %s, got %+v", grp.ID, projAlice.Groups)
	}

	// DELETE User -> 204 No Content and removes member from Group
	delRec := doSCIMReq(t, scimSrv, http.MethodDelete, "/scim/v2/Users/"+alice.ID, map[string]string{
		"Authorization": "Bearer scim_secret_token_v12",
		"If-Match":      etag2,
	}, nil)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /Users/%s status = %d, want 204", alice.ID, delRec.Code)
	}
	grpAfterDel := doSCIMReq(t, scimSrv, http.MethodGet, "/scim/v2/Groups/"+grp.ID, authHdr, nil)
	var grpClean SCIMGroup
	_ = json.Unmarshal(grpAfterDel.Body.Bytes(), &grpClean)
	if len(grpClean.Members) != 0 {
		t.Fatalf("expected deleted user to be pruned from group members, got %+v", grpClean.Members)
	}
}

func TestSCIMFilterASTValuePathSortAndPagination(t *testing.T) {
	scimSrv := NewSCIMServer(SCIMServerConfig{})

	seedUsers := []map[string]any{
		{
			"schemas":  []string{SCIMSchemaUser, SCIMSchemaEnterpriseUser},
			"userName": "anna.zimmer",
			"active":   true,
			"title":    "Staff Engineer",
			"userType": "Employee",
			"name":     map[string]any{"givenName": "Anna", "familyName": "Zimmer"},
			"emails":   []map[string]any{{"type": "work", "value": "anna@rawgo.dev", "primary": true}},
			SCIMSchemaEnterpriseUser: map[string]any{"department": "Platform", "employeeNumber": "1001"},
		},
		{
			"schemas":  []string{SCIMSchemaUser, SCIMSchemaEnterpriseUser},
			"userName": "ben.baker",
			"active":   true,
			"title":    "Principal Architect",
			"userType": "Employee",
			"name":     map[string]any{"givenName": "Ben", "familyName": "Baker"},
			"emails": []map[string]any{
				{"type": "home", "value": "ben@rawgo.dev"},
				{"type": "work", "value": "ben.baker@subsidiary.example"},
			},
			SCIMSchemaEnterpriseUser: map[string]any{"department": "Security", "employeeNumber": "1002"},
		},
		{
			"schemas":  []string{SCIMSchemaUser, SCIMSchemaEnterpriseUser},
			"userName": "claire.adams",
			"active":   true,
			"title":    "Security Lead",
			"userType": "Employee",
			"name":     map[string]any{"givenName": "Claire", "familyName": "Adams"},
			"emails":   []map[string]any{{"type": "work", "value": "claire@rawgo.dev", "primary": true}},
			SCIMSchemaEnterpriseUser: map[string]any{"department": "Security", "employeeNumber": "1003"},
		},
		{
			"schemas":  []string{SCIMSchemaUser},
			"userName": "dan.contractor",
			"active":   false,
			"userType": "Contractor",
			"name":     map[string]any{"givenName": "Dan", "familyName": "Contractor"},
			"emails":   []map[string]any{{"type": "work", "value": "dan@rawgo.dev"}},
		},
	}
	for _, u := range seedUsers {
		rec := doSCIMReq(t, scimSrv, http.MethodPost, "/scim/v2/Users", nil, u)
		if rec.Code != http.StatusCreated {
			t.Fatalf("seed user failed: %s", rec.Body.String())
		}
	}

	// 1. Complex multi-valued valuePath filter + case-insensitive path + boolean `and`/`not`!
	//    Notice Ben has type="home" @rawgo.dev and type="work" @subsidiary.example — ONLY a true element-scoped
	//    valuePath evaluator (`emails[type eq "work" and value ew "@rawgo.dev"]`) excludes Ben while matching Anna & Claire!
	filter1 := `ACTIVE eq true and emails[type eq "work" and value ew "@rawgo.dev"] and not (userType eq "Contractor")`
	q1 := url.Values{
		"filter":    []string{filter1},
		"sortBy":    []string{"name.familyName"},
		"sortOrder": []string{"ascending"},
	}
	rec1 := doSCIMReq(t, scimSrv, http.MethodGet, "/scim/v2/Users?"+q1.Encode(), nil, nil)
	if rec1.Code != http.StatusOK {
		t.Fatalf("filter1 GET status = %d: %s", rec1.Code, rec1.Body.String())
	}
	var list1 SCIMListResponse
	_ = json.Unmarshal(rec1.Body.Bytes(), &list1)
	if list1.TotalResults != 2 || len(list1.Resources) != 2 {
		t.Fatalf("filter1 TotalResults = %d, want 2 (Claire Adams, Anna Zimmer); got %+v", list1.TotalResults, list1.Resources)
	}
	firstMap := list1.Resources[0].(map[string]any)
	secondMap := list1.Resources[1].(map[string]any)
	if firstMap["userName"] != "claire.adams" || secondMap["userName"] != "anna.zimmer" {
		t.Fatalf("unexpected sort order: got [%v, %v], want [claire.adams, anna.zimmer]", firstMap["userName"], secondMap["userName"])
	}

	// 2. Operators `sw`, `co`, `pr`, `gt`, `ge`, `lt`, `le`, `ne`, `or` + Enterprise schema URN + pagination (`startIndex=2&count=1`)
	filter2 := `(USERNAME sw "anna" or urn:ietf:params:scim:schemas:extension:enterprise:2.0:User:department eq "Security") and title pr and name.familyName ge "Adams" and name.familyName le "Zimmer" and userType ne "Guest"`
	q2 := url.Values{
		"filter":     []string{filter2},
		"sortBy":     []string{"name.familyName"},
		"sortOrder":  []string{"ascending"},
		"startIndex": []string{"2"},
		"count":      []string{"1"},
	}
	rec2 := doSCIMReq(t, scimSrv, http.MethodGet, "/scim/v2/Users?"+q2.Encode(), nil, nil)
	if rec2.Code != http.StatusOK {
		t.Fatalf("filter2 GET status = %d: %s", rec2.Code, rec2.Body.String())
	}
	var list2 SCIMListResponse
	_ = json.Unmarshal(rec2.Body.Bytes(), &list2)
	// Matched sorted ascending by familyName: [Adams, Baker, Zimmer] -> startIndex=2, count=1 => [Baker]
	if list2.TotalResults != 3 || list2.StartIndex != 2 || list2.ItemsPerPage != 1 {
		t.Fatalf("unexpected pagination metadata: %+v", list2)
	}
	if list2.Resources[0].(map[string]any)["userName"] != "ben.baker" {
		t.Fatalf("expected paginated item #2 to be ben.baker, got %v", list2.Resources[0])
	}

	// 3. Invalid filter syntax -> 400 invalidFilter
	badFilterRec := doSCIMReq(t, scimSrv, http.MethodGet, "/scim/v2/Users?filter="+url.QueryEscape(`emails[type eq "work"`), nil, nil)
	if badFilterRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalidFilter for unclosed bracket, got %d", badFilterRec.Code)
	}
}

func TestSCIMBulkCrossReferencesAndFailOnErrors(t *testing.T) {
	scimSrv := NewSCIMServer(SCIMServerConfig{})

	// BulkRequest creating 2 Users + 1 Group referencing bulkId:u1 & bulkId:u2 + PATCH /Groups/bulkId:g1
	bulkRec := doSCIMReq(t, scimSrv, http.MethodPost, "/scim/v2/Bulk", nil, map[string]any{
		"schemas":      []string{SCIMSchemaBulkRequest},
		"failOnErrors": 2,
		"Operations": []map[string]any{
			{
				"method": "POST",
				"path":   "/Users",
				"bulkId": "u1",
				"data": map[string]any{
					"schemas":  []string{SCIMSchemaUser},
					"userName": "bulk.one",
				},
			},
			{
				"method": "POST",
				"path":   "/Users",
				"bulkId": "u2",
				"data": map[string]any{
					"schemas":  []string{SCIMSchemaUser},
					"userName": "bulk.two",
				},
			},
			{
				"method": "POST",
				"path":   "/Groups",
				"bulkId": "g1",
				"data": map[string]any{
					"schemas":     []string{SCIMSchemaGroup},
					"displayName": "Bulk-Team",
					"members": []map[string]any{
						{"value": "bulkId:u1"},
					},
				},
			},
			{
				"method": "PATCH",
				"path":   "/Groups/bulkId:g1",
				"data": map[string]any{
					"schemas": []string{SCIMSchemaPatchOp},
					"Operations": []map[string]any{
						{
							"op":    "add",
							"path":  "members",
							"value": []map[string]any{{"value": "bulkId:u2"}},
						},
					},
				},
			},
		},
	})
	if bulkRec.Code != http.StatusOK {
		t.Fatalf("POST /Bulk status = %d: %s", bulkRec.Code, bulkRec.Body.String())
	}
	var bulkResp SCIMBulkResponse
	_ = json.Unmarshal(bulkRec.Body.Bytes(), &bulkResp)
	if len(bulkResp.Operations) != 4 {
		t.Fatalf("len(bulkResp.Operations) = %d, want 4", len(bulkResp.Operations))
	}
	for i, op := range bulkResp.Operations {
		if op.Status != "201" && op.Status != "200" {
			t.Fatalf("bulk op[%d] failed unexpectedly: %+v", i, op)
		}
	}

	// Verify the Group actually holds both resolved server User IDs!
	grpLoc := bulkResp.Operations[2].Location
	grpID := grpLoc[strings.LastIndex(grpLoc, "/")+1:]
	grpGet := doSCIMReq(t, scimSrv, http.MethodGet, "/scim/v2/Groups/"+grpID, nil, nil)
	var resolvedGrp SCIMGroup
	_ = json.Unmarshal(grpGet.Body.Bytes(), &resolvedGrp)
	if len(resolvedGrp.Members) != 2 || strings.HasPrefix(resolvedGrp.Members[0].Value, "bulkId:") || strings.HasPrefix(resolvedGrp.Members[1].Value, "bulkId:") {
		t.Fatalf("bulkId cross-references were not resolved into real user IDs: %+v", resolvedGrp.Members)
	}

	// Verify failOnErrors threshold halts execution once threshold is reached!
	failBulk := doSCIMReq(t, scimSrv, http.MethodPost, "/scim/v2/Bulk", nil, map[string]any{
		"schemas":      []string{SCIMSchemaBulkRequest},
		"failOnErrors": 2,
		"Operations": []map[string]any{
			// Error #1: duplicate userName "bulk.one" (409)
			{"method": "POST", "path": "/Users", "bulkId": "dup1", "data": map[string]any{"schemas": []string{SCIMSchemaUser}, "userName": "bulk.one"}},
			// Error #2: duplicate userName "bulk.two" (409) -> hits failOnErrors=2!
			{"method": "POST", "path": "/Users", "bulkId": "dup2", "data": map[string]any{"schemas": []string{SCIMSchemaUser}, "userName": "bulk.two"}},
			// Operation #3 MUST NOT be executed!
			{"method": "POST", "path": "/Users", "bulkId": "should_not_run", "data": map[string]any{"schemas": []string{SCIMSchemaUser}, "userName": "never.created"}},
		},
	})
	var failResp SCIMBulkResponse
	_ = json.Unmarshal(failBulk.Body.Bytes(), &failResp)
	if len(failResp.Operations) != 2 {
		t.Fatalf("expected failOnErrors=2 to stop after 2 operations, got %d", len(failResp.Operations))
	}
}

func TestSSFStreamServerPushPollTokenConfusionAndSCIMBridge(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 15, 14, 0, 0, 0, time.UTC)

	// Transmitter & Receiver setup (with ECDSA P-256 keypair to test ES256 alongside Ed25519 default)
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}

	transmitter, err := NewSSFStreamServer(SSFStreamServerConfig{
		Issuer:           "https://idp.rawgo.dev",
		Signer:           ecKey,
		KID:              "ssf-es256-1",
		ExpectedAudience: "https://rp.rawgo.dev",
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewSSFStreamServer(transmitter): %v", err)
	}

	receiver, err := NewSSFStreamServer(SSFStreamServerConfig{
		Issuer:           "https://idp.rawgo.dev",
		VerificationKey:  transmitter.PublicJWK(),
		ExpectedAudience: "https://rp.rawgo.dev",
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewSSFStreamServer(receiver): %v", err)
	}
	pushTS := httptest.NewServer(receiver.Handler())
	defer pushTS.Close()

	// Register both a Push stream (pointing to pushTS/ssf/events) and a Poll stream on transmitter!
	if _, err := transmitter.CreateStream(CAEPStreamConfig{
		StreamID:       "stream_push_rp",
		Audience:       []string{"https://rp.rawgo.dev"},
		DeliveryMethod: SSFDeliveryMethodPush,
		EndpointURL:    pushTS.URL + "/ssf/events",
	}); err != nil {
		t.Fatalf("CreateStream(push): %v", err)
	}
	if _, err := transmitter.CreateStream(CAEPStreamConfig{
		StreamID:       "stream_poll_rp",
		Audience:       []string{"https://rp.rawgo.dev"},
		DeliveryMethod: SSFDeliveryMethodPoll,
	}); err != nil {
		t.Fatalf("CreateStream(poll): %v", err)
	}

	// 1. Verify all 4 required SET subject formats (`email`, `iss_sub`, `opaque`, `scim`) + all CAEP & RISC event URIs!
	subjectCases := []struct {
		sub   SETSubjectID
		event string
	}{
		{SETSubjectID{Format: "email", Email: "secops@rawgo.dev"}, CAEPEventTokenClaimsChange},
		{SETSubjectID{Format: "iss_sub", Iss: "https://idp.rawgo.dev", Sub: "usr_99"}, CAEPEventCredentialChange},
		{SETSubjectID{Format: "opaque", ID: "opaque_handle_77"}, RISCEventCredentialCompromise},
		{SETSubjectID{Format: "scim", URI: "/scim/v2/Users/u_scim_1", ID: "u_scim_1"}, CAEPEventSessionRevoked},
	}
	for _, sc := range subjectCases {
		pub, err := transmitter.PublishEvent(ctx, SSFIssueRequest{
			SubjectID: sc.sub,
			Events: map[string]map[string]any{
				sc.event: {"reason": "automated_test"},
			},
		})
		if err != nil {
			t.Fatalf("PublishEvent(%s, %s) failed: %v", sc.sub.Format, sc.event, err)
		}
		if len(pub.PushedStreams) != 1 || len(pub.QueuedStreams) != 1 {
			t.Fatalf("expected 1 pushed and 1 queued stream, got pushed=%v queued=%v", pub.PushedStreams, pub.QueuedStreams)
		}
	}
	if got := len(receiver.ReceivedEvents()); got != 4 {
		t.Fatalf("receiver Push events = %d, want 4", got)
	}

	// 2. Reject `exp` token confusion & replay on RFC 8935 Push endpoint (`POST /ssf/events` -> 400 SetDeliveryErr)!
	expTime := now.Add(15 * time.Minute)
	confusedSET, err := IssueSecurityEventToken(SETIssueOptions{
		Signer:    ecKey,
		KID:       "ssf-es256-1",
		Issuer:    "https://idp.rawgo.dev",
		Audience:  []string{"https://rp.rawgo.dev"},
		IssuedAt:  now,
		SubjectID: SETSubjectID{Format: "opaque", ID: "confused_sub"},
		Events:    map[string]map[string]any{CAEPEventSessionRevoked: {}},
		ExpiresAt: &expTime, // Forbidden exp claim!
	})
	if err != nil {
		t.Fatalf("IssueSecurityEventToken(confusedSET): %v", err)
	}
	confReq, _ := http.NewRequest(http.MethodPost, pushTS.URL+"/ssf/events", strings.NewReader(confusedSET))
	confReq.Header.Set("Content-Type", SecurityEventTokenMediaType)
	confResp, err := http.DefaultClient.Do(confReq)
	if err != nil {
		t.Fatalf("POST confused SET: %v", err)
	}
	defer confResp.Body.Close()
	if confResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 SetDeliveryErr when SET contains exp claim, got %d", confResp.StatusCode)
	}

	// 3. RFC 8936 Poll-Based Delivery (`POST /ssf/poll`) with `maxEvents`, `moreAvailable`, `ack`, and `setErrs`!
	pollRec1 := httptest.NewRecorder()
	transmitter.ServeHTTP(pollRec1, httptest.NewRequest(http.MethodPost, "/ssf/poll",
		strings.NewReader(`{"stream_id":"stream_poll_rp","maxEvents":2,"returnImmediately":true}`)))
	if pollRec1.Code != http.StatusOK {
		t.Fatalf("POST /ssf/poll #1 status = %d: %s", pollRec1.Code, pollRec1.Body.String())
	}
	var pResp1 SSFPollResponse
	_ = json.Unmarshal(pollRec1.Body.Bytes(), &pResp1)
	if len(pResp1.Sets) != 2 || !pResp1.MoreAvailable {
		t.Fatalf("expected 2 SETs and moreAvailable=true, got count=%d moreAvailable=%v", len(pResp1.Sets), pResp1.MoreAvailable)
	}
	ackIDs := make([]string, 0, 2)
	for jti := range pResp1.Sets {
		ackIDs = append(ackIDs, jti)
	}

	// Acknowledge first 2 JTIs with `maxEvents: 0` (ack-only request per RFC 8936 §2.2.1)!
	ackBody, _ := json.Marshal(map[string]any{
		"stream_id":         "stream_poll_rp",
		"ack":               ackIDs[:1],
		"setErrs":           map[string]any{ackIDs[1]: map[string]string{"err": "invalid_request", "description": "simulated client error"}},
		"maxEvents":         0,
		"returnImmediately": true,
	})
	pollRec2 := httptest.NewRecorder()
	transmitter.ServeHTTP(pollRec2, httptest.NewRequest(http.MethodPost, "/ssf/poll", bytes.NewReader(ackBody)))
	var pResp2 SSFPollResponse
	_ = json.Unmarshal(pollRec2.Body.Bytes(), &pResp2)
	if len(pResp2.Sets) != 0 || !pResp2.MoreAvailable {
		t.Fatalf("expected 0 SETs on maxEvents=0 with moreAvailable=true, got %+v", pResp2)
	}
	if len(transmitter.RecordedSetErrors()) != 1 {
		t.Fatalf("expected 1 recorded setErr, got %+v", transmitter.RecordedSetErrors())
	}

	// Drain remaining 2 events and acknowledge them
	pollRec3 := httptest.NewRecorder()
	transmitter.ServeHTTP(pollRec3, httptest.NewRequest(http.MethodPost, "/ssf/poll",
		strings.NewReader(`{"stream_id":"stream_poll_rp","maxEvents":10,"returnImmediately":true}`)))
	var pResp3 SSFPollResponse
	_ = json.Unmarshal(pollRec3.Body.Bytes(), &pResp3)
	if len(pResp3.Sets) != 2 || pResp3.MoreAvailable {
		t.Fatalf("expected remaining 2 SETs and moreAvailable=false, got %+v", pResp3)
	}
	remAcks := make([]string, 0, 2)
	for jti := range pResp3.Sets {
		remAcks = append(remAcks, jti)
	}
	drainBody, _ := json.Marshal(map[string]any{"stream_id": "stream_poll_rp", "ack": remAcks, "maxEvents": 0})
	transmitter.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/ssf/poll", bytes.NewReader(drainBody)))

	// 4. Automatic SCIM -> SSF Deprovisioning Bridge (`active: false` PATCH & `DELETE`)!
	scimSrv := NewSCIMServer(SCIMServerConfig{
		BasePath:  "/scim/v2",
		SSFServer: transmitter,
		Now:       func() time.Time { return now },
	})
	createdCarol := doSCIMReq(t, scimSrv, http.MethodPost, "/scim/v2/Users", nil, map[string]any{
		"schemas":  []string{SCIMSchemaUser},
		"userName": "carol.security",
		"emails":   []map[string]any{{"type": "work", "value": "carol@rawgo.dev", "primary": true}},
	})
	var carol SCIMUser
	_ = json.Unmarshal(createdCarol.Body.Bytes(), &carol)

	// Patch Carol `active: false` -> must automatically emit `account-disabled` + `session-revoked` SET!
	patchCarol := doSCIMReq(t, scimSrv, http.MethodPatch, "/scim/v2/Users/"+carol.ID, nil, map[string]any{
		"schemas":    []string{SCIMSchemaPatchOp},
		"Operations": []map[string]any{{"op": "replace", "path": "active", "value": false}},
	})
	if patchCarol.Code != http.StatusOK {
		t.Fatalf("PATCH Carol active=false failed: %d (%s)", patchCarol.Code, patchCarol.Body.String())
	}

	pollBridge := httptest.NewRecorder()
	transmitter.ServeHTTP(pollBridge, httptest.NewRequest(http.MethodPost, "/ssf/poll",
		strings.NewReader(`{"stream_id":"stream_poll_rp","maxEvents":10}`)))
	var bridgeResp SSFPollResponse
	_ = json.Unmarshal(pollBridge.Body.Bytes(), &bridgeResp)
	if len(bridgeResp.Sets) != 1 {
		t.Fatalf("expected 1 auto-emitted SET after SCIM active=false patch, got %d", len(bridgeResp.Sets))
	}
	for _, tok := range bridgeResp.Sets {
		verified, err := receiver.VerifySET(tok, false)
		if err != nil {
			t.Fatalf("VerifySET on SCIM auto-emitted SET failed: %v", err)
		}
		if verified.SubjectID.Format != "scim" || verified.SubjectID.ID != carol.ID {
			t.Fatalf("unexpected SCIM SET sub_id: %+v", verified.SubjectID)
		}
		if _, ok := verified.Events[RISCEventAccountDisabled]; !ok {
			t.Fatalf("missing RISCEventAccountDisabled in SCIM SET: %+v", verified.Events)
		}
		if _, ok := verified.Events[CAEPEventSessionRevoked]; !ok {
			t.Fatalf("missing CAEPEventSessionRevoked in SCIM SET: %+v", verified.Events)
		}
	}

	// Verify receiver's live CAEPStateCache immediately revokes Carol's unexpired access token!
	if err := receiver.StateCache().CheckAccessTokenClaims(&AccessTokenClaims{
		Issuer:   "https://idp.rawgo.dev",
		Subject:  carol.ID,
		IssuedAt: now.Add(-5 * time.Minute).Unix(),
	}); !errors.Is(err, ErrCAEPSessionRevoked) {
		t.Fatalf("expected ErrCAEPSessionRevoked for SCIM-disabled user Carol, got %v", err)
	}

	// Delete Carol -> must emit `account-purged` + `account-disabled` + `session-revoked`!
	if rec := doSCIMReq(t, scimSrv, http.MethodDelete, "/scim/v2/Users/"+carol.ID, nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE Carol status = %d, want 204", rec.Code)
	}
	events := receiver.ReceivedEvents()
	lastEvent := events[len(events)-1]
	if _, ok := lastEvent.Events[RISCEventAccountPurged]; !ok {
		t.Fatalf("expected RISCEventAccountPurged on SCIM DELETE, got %+v", lastEvent.Events)
	}

	// 5. Concurrent race-safety test across SCIM provisioning + SSF polling
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			uname := fmt.Sprintf("race.worker.%d", worker)
			cr := doSCIMReq(t, scimSrv, http.MethodPost, "/scim/v2/Users", nil, map[string]any{
				"schemas":  []string{SCIMSchemaUser},
				"userName": uname,
				"emails":   []map[string]any{{"type": "work", "value": uname + "@rawgo.dev"}},
			})
			var u SCIMUser
			_ = json.Unmarshal(cr.Body.Bytes(), &u)
			_ = doSCIMReq(t, scimSrv, http.MethodGet, "/scim/v2/Users?filter="+url.QueryEscape(`emails[type eq "work" and value ew "@rawgo.dev"]`), nil, nil)
			_ = doSCIMReq(t, scimSrv, http.MethodPatch, "/scim/v2/Users/"+u.ID, nil, map[string]any{
				"schemas":    []string{SCIMSchemaPatchOp},
				"Operations": []map[string]any{{"op": "replace", "path": "active", "value": false}},
			})
			pr := httptest.NewRecorder()
			transmitter.ServeHTTP(pr, httptest.NewRequest(http.MethodPost, "/ssf/poll", strings.NewReader(`{"maxEvents":5}`)))
		}(g)
	}
	wg.Wait()
}

func BenchmarkSCIMFilterAndPatchOp(b *testing.B) {
	baseMap := map[string]any{
		"schemas":  []any{SCIMSchemaUser, SCIMSchemaEnterpriseUser},
		"id":       "scim_usr_bench_1",
		"userName": "alice.bench",
		"active":   true,
		"name":     map[string]any{"givenName": "Alice", "familyName": "Bench"},
		"emails": []any{
			map[string]any{"type": "work", "value": "alice@rawgo.dev", "primary": true},
			map[string]any{"type": "home", "value": "alice@home.example"},
		},
		SCIMSchemaEnterpriseUser: map[string]any{"department": "Engineering"},
	}
	patchReq := SCIMPatchRequest{
		Schemas: []string{SCIMSchemaPatchOp},
		Operations: []SCIMPatchOperation{
			{Op: "replace", Path: `emails[type eq "work"].value`, Value: "alice.updated@rawgo.dev"},
			{Op: "replace", Path: "name.familyName", Value: "BenchUpdated"},
		},
	}
	filterStr := `active eq true and emails[type eq "work" and value ew "@rawgo.dev"] and not (name.familyName eq "Nobody")`

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ast, err := ParseSCIMFilter(filterStr)
		if err != nil {
			b.Fatal(err)
		}
		if !EvaluateSCIMFilter(ast, baseMap) {
			b.Fatal("expected filter match")
		}
		if _, err := ApplySCIMPatchOp(baseMap, patchReq); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSSFSETSignVerifyAndPoll(b *testing.B) {
	ctx := context.Background()
	ssf, err := NewSSFStreamServer(SSFStreamServerConfig{
		Issuer:           "https://ssf.rawgo.dev",
		ExpectedAudience: "https://rp.rawgo.dev",
	})
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pub, err := ssf.PublishEvent(ctx, SSFIssueRequest{
			SubjectID: SETSubjectID{Format: "scim", URI: "/scim/v2/Users/u_bench", ID: "u_bench"},
			Events: map[string]map[string]any{
				RISCEventAccountDisabled: {"reason": "bench"},
				CAEPEventSessionRevoked:  {"initiating_entity": "admin"},
			},
		})
		if err != nil {
			b.Fatal(err)
		}
		if _, err := ssf.VerifySET(pub.Token, false); err != nil {
			b.Fatal(err)
		}
		if _, err := ssf.PollEvents(SSFPollRequest{Ack: []string{pub.JWTID}, MaxEvents: 10}, false); err != nil {
			b.Fatal(err)
		}
	}
}
