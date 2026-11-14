package view

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type isomorphicCorpusV1 struct {
	ContractVersion string                `json:"contract_version"`
	SharedTemplates map[string]string     `json:"shared_templates"`
	RenderCases     []isomorphicRenderCase `json:"render_cases"`
	DiagnosticCases []isomorphicDiagCase   `json:"diagnostic_cases"`
}

type isomorphicRenderCase struct {
	ID                 string          `json:"id"`
	Template           string          `json:"template"`
	State              json.RawMessage `json:"state"`
	ExpectedNormalized string          `json:"expected_normalized"`
}

type isomorphicDiagCase struct {
	ID           string `json:"id"`
	View         string `json:"view"`
	Target       string `json:"target"`
	Template     string `json:"template"`
	ExpectedCode string `json:"expected_code"`
}

func TestIsomorphicCorpusV1GoConformance(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "isomorphic_corpus_v1.json"))
	if err != nil {
		t.Fatalf("read isomorphic_corpus_v1.json: %v", err)
	}
	var corpus isomorphicCorpusV1
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatalf("unmarshal isomorphic_corpus_v1.json: %v", err)
	}
	if corpus.ContractVersion != ViewContractVersion {
		t.Fatalf("contract version = %q, want %q", corpus.ContractVersion, ViewContractVersion)
	}
	if len(corpus.RenderCases)+len(corpus.DiagnosticCases) < 20 {
		t.Fatalf("expected >= 20 corpus cases, got %d", len(corpus.RenderCases)+len(corpus.DiagnosticCases))
	}

	eng := NewEngine(nil, nil)
	for name, src := range corpus.SharedTemplates {
		switch {
		case strings.HasPrefix(name, "layouts/"):
			eng.RegisterLayout(name, src)
		case strings.HasPrefix(name, "components/"):
			eng.RegisterComponent(name, src)
		default:
			eng.RegisterPartial(name, src)
		}
	}

	for _, tc := range corpus.RenderCases {
		tc := tc
		t.Run(tc.ID, func(t *testing.T) {
			state, err := DecodePortableState(tc.State)
			if err != nil {
				t.Fatalf("DecodePortableState: %v", err)
			}
			rendered, err := eng.RenderBladeStringStrict(tc.ID, tc.Template, state, "browser")
			if err != nil {
				t.Fatalf("RenderBladeStringStrict(%s): %v", tc.ID, err)
			}
			gotNorm := NormalizeViewHTML(rendered)
			if gotNorm != tc.ExpectedNormalized {
				t.Fatalf("normalized mismatch for %s:\ngot:  %s\nwant: %s\nraw:  %s", tc.ID, gotNorm, tc.ExpectedNormalized, rendered)
			}
		})
	}

	for _, dc := range corpus.DiagnosticCases {
		dc := dc
		t.Run(dc.ID, func(t *testing.T) {
			var err error
			if verr := ValidateLogicalViewName(dc.View); verr != nil {
				err = verr
			} else {
				err = ValidateBladeTemplate(dc.View, dc.Template, dc.Target)
			}
			if err == nil {
				t.Fatalf("expected diagnostic %s for %s, got nil", dc.ExpectedCode, dc.ID)
			}
			var diag *ViewDiagnosticError
			if !errors.As(err, &diag) {
				t.Fatalf("expected *ViewDiagnosticError, got %T (%v)", err, err)
			}
			if diag.Code != dc.ExpectedCode {
				t.Fatalf("diagnostic code = %q, want %q (%v)", diag.Code, dc.ExpectedCode, err)
			}
		})
	}
}
