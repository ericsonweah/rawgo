package main

import (
	"bytes"
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/reedsolomon"
)

func runShowcase() error {
	codec, err := reedsolomon.NewReedSolomonCodec(10)
	if err != nil {
		return err
	}
	msg := []byte("RawGo-Zero-Dep-Reed-Solomon-GF256-Payload!")
	cw, err := codec.EncodeSystematic(msg)
	if err != nil {
		return err
	}
	corrupted := append([]byte(nil), cw...)
	corrupted[2] ^= 0xA5
	corrupted[17] ^= 0xFF
	corrupted[44] ^= 0x19

	_, recovered, pos, err := codec.DecodeAndCorrect(corrupted)
	if err != nil {
		return err
	}
	if !bytes.Equal(recovered, msg) {
		return fmt.Errorf("recovered payload mismatch")
	}
	fmt.Printf("ReedSolomon parity=%d correctedPositions=%v message=%s\n",
		codec.ParitySymbols, pos, string(recovered))
	return nil
}

func main() {
	if err := runShowcase(); err != nil {
		panic(err)
	}
}
