package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/stm"
)

func runDemo() (int, int, error) {
	src := stm.NewTVar(500)
	dst := stm.NewTVar(100)
	_, err := stm.Atomically(func(tx *stm.Tx) error {
		s := src.Read(tx)
		d := dst.Read(tx)
		src.Write(tx, s-150)
		dst.Write(tx, d+150)
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	var sOut, dOut int
	_, _ = stm.Atomically(func(tx *stm.Tx) error {
		sOut = src.Read(tx)
		dOut = dst.Read(tx)
		return nil
	})
	return sOut, dOut, nil
}

func main() {
	s, d, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("stm-showcase src=%d dst=%d\n", s, d)
}
