package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestShowcaseEndpoints(t *testing.T) {
	srv := httptest.NewServer(NewShowcaseHandler())
	defer srv.Close()

	// 1. GET / full HTML5 document
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	body := string(bodyBytes)

	for _, expected := range []string{
		"<!DOCTYPE html>",
		`<title>RawGo HTML Showcase — Deployments &amp; Incident Form</title>`,
		`data-status="healthy"`,
		`<script id="__RAWGO_STATE__" type="application/json">`,
		`rel="noopener noreferrer"`,
		`Rendered via <code>html/template</code> + <strong>rawgo-html v0.1.0</strong>`,
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("GET / missing expected snippet %q in:\n%s", expected, body)
		}
	}
	if strings.Contains(body, `alert("xss")`) {
		t.Fatalf("GET / failed to strip <script> from sanitized release notes")
	}

	// 2. POST /deployments with invalid email returns 422 with accessible ARIA error linkage
	form := url.Values{
		"service":     {""},
		"owner_email": {"not-an-email"},
		"environment": {"production"},
	}
	postResp, err := http.PostForm(srv.URL+"/deployments", form)
	if err != nil {
		t.Fatalf("POST /deployments failed: %v", err)
	}
	defer postResp.Body.Close()
	if postResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 Unprocessable Entity, got %d", postResp.StatusCode)
	}
	postBodyBytes, _ := io.ReadAll(postResp.Body)
	postBody := string(postBodyBytes)
	for _, expected := range []string{
		`class="error-summary"`,
		`href="#field-service"`,
		`href="#field-owner_email"`,
		`aria-invalid="true"`,
		`aria-describedby="field-owner_email-help field-owner_email-error"`,
	} {
		if !strings.Contains(postBody, expected) {
			t.Fatalf("POST /deployments validation view missing %q in:\n%s", expected, postBody)
		}
	}

	// 3. GET /fragments/row returns validated <tr> fragment
	fragResp, err := http.Get(srv.URL + "/fragments/row")
	if err != nil {
		t.Fatalf("GET /fragments/row failed: %v", err)
	}
	defer fragResp.Body.Close()
	fragBytes, _ := io.ReadAll(fragResp.Body)
	frag := string(fragBytes)
	if !strings.HasPrefix(frag, `<tr id="dep-partial-3">`) {
		t.Fatalf("unexpected fragment output: %s", frag)
	}
}
