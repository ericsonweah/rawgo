package main

import (
	"context"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/wasm"
)

func runWasmShowcase() (uint64, int, error) {
	rt := wasm.NewRuntime()
	b := wasm.NewModuleBuilder().WithMemory(1, 2)
	b.AddFunction("transform", []wasm.ValType{wasm.ValI32, wasm.ValI32}, []wasm.ValType{wasm.ValI32}, nil, []byte{
		wasm.OpLocalGet, 0,
		wasm.OpLocalGet, 1,
		wasm.OpI32Add,
		wasm.OpEnd,
	})
	info, err := rt.Deploy(wasm.PluginSpec{
		Name:       "adder_edge_fn",
		Kind:       wasm.PluginEdgeFunction,
		Entrypoint: "transform",
		WasmBytes:  b.Build(),
	})
	if err != nil {
		return 0, 0, err
	}
	res, err := rt.Invoke(context.Background(), "adder_edge_fn", "transform", 40, 2)
	if err != nil {
		return 0, 0, err
	}
	return res.Results[0], info.Revision, nil
}

func main() {
	val, rev, err := runWasmShowcase()
	if err != nil {
		panic(err)
	}
	fmt.Printf("wasm edge function result=%d rev=%d\n", val, rev)
}
