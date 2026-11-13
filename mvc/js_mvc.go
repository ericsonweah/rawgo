package mvc

import (
	"context"
	"html/template"
	"net/http"

	rawjs "github.com/ericsonweah/rawgo/primitives/js"
)

func registerJSTemplateFuncs(funcs template.FuncMap) {
	if funcs == nil {
		return
	}
	funcs["rawgoJSImportMap"] = func(nonce ...string) template.HTML {
		n := ""
		if len(nonce) > 0 {
			n = nonce[0]
		}
		tag, _, err := rawjs.ImportMapHTML("/_js", n)
		if err != nil {
			return ""
		}
		return tag
	}
	funcs["rawgoJSScriptTag"] = func(args ...string) template.HTML {
		entry := "rawgo-js.mjs"
		nonce := ""
		if len(args) > 0 && args[0] != "" {
			entry = args[0]
		}
		if len(args) > 1 {
			nonce = args[1]
		}
		tag, err := rawjs.ScriptTagHTML("/_js", entry, nonce)
		if err != nil {
			return ""
		}
		return tag
	}
	funcs["rawgoJSState"] = func(id string, v any) template.HTML {
		tag, err := rawjs.StateScriptHTML(id, v)
		if err != nil {
			return ""
		}
		return tag
	}
}

func rawgoJSImportMapCSPHash() string {
	_, hash, err := rawjs.ImportMapHTML("/_js", "")
	if err != nil {
		return ""
	}
	return hash
}

func (app *App) configureJSIntegration() error {
	if app.Assets != nil {
		for _, name := range rawjs.AssetNames() {
			data, err := rawjs.AssetBytes(name)
			if err != nil {
				return err
			}
			app.Assets.Register(name, "text/javascript; charset=utf-8", data)
		}
	}
	if app.Router != nil {
		app.Router.Mount("/_js", rawjs.NewAssetHandler("/_js"))
	}

	app.RegisterOperation("js.manifest", func(_ context.Context, _ *App, _ map[string]any) (any, error) {
		return rawjs.Manifest("/_js")
	})

	app.RegisterOperation("js.serialize_state", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		stateVal := input["state"]
		if stateVal == nil {
			stateVal = input
		}
		return rawjs.SerializeState(stateVal)
	})

	app.RegisterOperation("js.import_map", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		nonce, _ := input["nonce"].(string)
		htmlTag, cspHash, err := rawjs.ImportMapHTML("/_js", nonce)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"html":    string(htmlTag),
			"cspHash": cspHash,
		}, nil
	})

	return nil
}

// WriteJSValidationErrors delegates to github.com/ericsonweah/rawgo/primitives/js.WriteValidationErrors
// so MVC controllers can emit 422 field validation responses bound by rawgo-js.
func (app *App) WriteJSValidationErrors(w http.ResponseWriter, message string, fieldErrors map[string][]string) error {
	return rawjs.WriteValidationErrors(w, http.StatusUnprocessableEntity, message, fieldErrors)
}
