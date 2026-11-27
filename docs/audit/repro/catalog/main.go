package main

import (
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/mvc/core"
	"os"
)

func main() {
	e := json.NewEncoder(os.Stdout)
	e.SetIndent("", "  ")
	if err := e.Encode(map[string]any{"Note": "Versions declared by MVC APIs, not proof of published tags or actual local source version.", "MVC": mvc.IntegratedPrimitives(), "Core": core.CorePrimitives()}); err != nil {
		panic(err)
	}
}
