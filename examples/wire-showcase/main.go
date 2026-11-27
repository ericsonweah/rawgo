package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/wire"
)

func runDemo() (uint64, string, error) {
	raw := wire.EncodeRecord(1, []wire.FieldValue{
		{Tag: 1, Type: wire.TypeUint64, Uint64: 2026},
		{Tag: 2, Type: wire.TypeString, String: "zero-copy-rpc-frame"},
	})
	view, err := wire.OpenZeroCopyView(raw)
	if err != nil {
		return 0, "", err
	}
	id, err := view.GetUint64(1)
	if err != nil {
		return 0, "", err
	}
	msg, err := view.GetString(2)
	if err != nil {
		return 0, "", err
	}
	return id, msg, nil
}

func main() {
	id, msg, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("wire-showcase id=%d msg=%s\n", id, msg)
}
