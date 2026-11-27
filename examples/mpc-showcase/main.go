package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/mpc"
)

func runDemo() (map[string]any, error) {
	xShares, err := mpc.ShareSecret(75, 3)
	if err != nil {
		return nil, err
	}
	yShares, err := mpc.ShareSecret(20, 3)
	if err != nil {
		return nil, err
	}
	triple, err := mpc.GenerateBeaverTriple(3)
	if err != nil {
		return nil, err
	}
	prodShares, err := mpc.MultiplyWithBeaverTriple(xShares, yShares, triple)
	if err != nil {
		return nil, err
	}
	product := mpc.ReconstructSecret(prodShares)

	gc := mpc.NewGarbledCircuit(3, []int{2})
	gc.AddGate(mpc.GateAND, 0, 1, 2)
	pkg, labels, err := gc.Garble()
	if err != nil {
		return nil, err
	}
	outs, err := mpc.EvaluateGarbled(pkg, map[int][16]byte{
		0: labels[0][1],
		1: labels[1][1],
	})
	if err != nil {
		return nil, err
	}

	return map[string]any{
		"beaver_product": product,
		"garbled_and":    outs[2],
		"verified":       product == 1500 && outs[2] == 1,
	}, nil
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mpc-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
