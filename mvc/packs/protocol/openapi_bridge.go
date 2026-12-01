package protocol

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/ericsonweah/rawgo/mvc/core"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
)

// RegisterTyped registers a strongly typed [In, Out] HTTP endpoint on both the Protocol pack's
// OpenAPI 3.1 ContractRegistry and the attached core.App Router.
func RegisterTyped[In, Out any](
	p *Pack,
	spec rawhttp.OperationSpec,
	fn rawhttp.TypedHandlerFunc[In, Out],
) http.Handler {
	var reg *rawhttp.ContractRegistry
	if p != nil {
		reg = p.Contracts
	}
	h := rawhttp.MountTypedHandler[In, Out](reg, spec, fn)
	if p != nil && p.app != nil && p.app.Router != nil {
		method := spec.Method
		if method == "" {
			method = http.MethodGet
		}
		p.app.Router.Handle(method, spec.Pattern, h)
	}
	return h
}

type openAPIDiffRequest struct {
	Body struct {
		OldSpec json.RawMessage `json:"old_spec" required:"true" doc:"Baseline OpenAPI 3.1 JSON document"`
		NewSpec json.RawMessage `json:"new_spec,omitempty" doc:"Candidate OpenAPI 3.1 JSON document (defaults to live registry spec)"`
	}
}

func (p *Pack) attachOpenAPIContracts(app *core.App) {
	cfg := rawhttp.ContractConfig{
		Title:       "RawGo Protocol API",
		Version:     "1.0.0",
		Description: "AOT-compiled OpenAPI 3.1.0 + JSON Schema 2020-12 contract registry",
	}
	if p.opts.ContractConfig != nil {
		cfg = *p.opts.ContractConfig
	}
	p.Contracts = rawhttp.NewContractRegistry(cfg)

	specHandler := p.Contracts.SpecHandler()
	app.Router.Handle(http.MethodGet, "/_packs/protocol/openapi.json", specHandler)
	app.Router.Handle(http.MethodHead, "/_packs/protocol/openapi.json", specHandler)

	explorer := rawhttp.ExplorerHandler(rawhttp.ExplorerOptions{
		Prefix:   "/_packs/protocol/docs",
		SpecURL:  "/_packs/protocol/openapi.json",
		Registry: p.Contracts,
	})
	app.Router.Mount("/_packs/protocol/docs", explorer)

	// Built-in typed semantic diff endpoint registered into p.Contracts itself
	RegisterTyped(p, rawhttp.OperationSpec{
		OperationID: "diffOpenAPISpecs",
		Method:      http.MethodPost,
		Pattern:     "/_packs/protocol/openapi/diff",
		Summary:     "Compare two OpenAPI 3.1 documents for breaking vs. additive changes",
		Tags:        []string{"protocol", "openapi"},
	}, func(_ context.Context, in openAPIDiffRequest) (*rawhttp.OpenAPIDiffReport, error) {
		newBytes := []byte(in.Body.NewSpec)
		if len(newBytes) == 0 || string(newBytes) == "null" {
			liveBytes, _, err := p.Contracts.SpecJSON()
			if err != nil {
				return nil, err
			}
			newBytes = liveBytes
		}
		rep, err := rawhttp.DiffOpenAPISpecs(in.Body.OldSpec, newBytes)
		if err != nil {
			return nil, rawhttp.ProblemDetails{
				Status: http.StatusUnprocessableEntity,
				Title:  "Invalid OpenAPI Document",
				Code:   "invalid_openapi_spec",
				Detail: err.Error(),
			}
		}
		return rep, nil
	})

	// Transport-agnostic core.App operations
	app.RegisterOperation("protocol.openapi.spec", func(_ context.Context, _ *core.App, _ map[string]any) (any, error) {
		doc, err := p.Contracts.Spec()
		if err != nil {
			return nil, err
		}
		_, etag, err := p.Contracts.SpecJSON()
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"openapi":    doc,
			"etag":       etag,
			"operations": p.Contracts.Operations(),
		}, nil
	})

	app.RegisterOperation("protocol.openapi.diff", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		oldStr, _ := input["old_json"].(string)
		if oldStr == "" {
			return nil, fmt.Errorf("protocol.openapi.diff: old_json string is required")
		}
		newStr, _ := input["new_json"].(string)
		var newBytes []byte
		if newStr != "" {
			newBytes = []byte(newStr)
		} else {
			var err error
			newBytes, _, err = p.Contracts.SpecJSON()
			if err != nil {
				return nil, err
			}
		}
		return rawhttp.DiffOpenAPISpecs([]byte(oldStr), newBytes)
	})

	app.RegisterOperation("protocol.openapi.client_esm", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		className, _ := input["class_name"].(string)
		baseURL, _ := input["base_url"].(string)
		specBytes, etag, err := p.Contracts.SpecJSON()
		if err != nil {
			return nil, err
		}
		code, err := rawhttp.GenerateVanillaESMClient(specBytes, rawhttp.ESMClientOptions{
			ClientClassName: className,
			DefaultBaseURL:  baseURL,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"etag": etag,
			"code": code,
		}, nil
	})

	app.RegisterOperation("protocol.openapi.mcp_tools", func(_ context.Context, _ *core.App, _ map[string]any) (any, error) {
		return p.Contracts.ExportMCPTools(), nil
	})
}
