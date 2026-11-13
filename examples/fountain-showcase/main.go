package main

import (
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/fountain"
)

func main() {
	msg := []byte("RawGo Luby Transform Rateless Fountain Broadcast over Lossy Erasure Channels!")
	enc, err := fountain.NewLTEncoder(msg, 16, 0.1, 0.05)
	if err != nil {
		fmt.Fprintf(os.Stderr, "encoder error: %v\n", err)
		os.Exit(1)
	}
	dec, _ := fountain.NewLTDecoder(enc.K, enc.BlockSize, enc.OrigLen)
	used := 0
	for i := 1; i <= 100; i++ {
		d := enc.NextDroplet(uint64(i))
		if i%2 == 0 {
			continue // 50% packet loss
		}
		used++
		if dec.Absorb(d) {
			break
		}
	}
	out, err := dec.Reconstruct()
	if err != nil {
		fmt.Fprintf(os.Stderr, "decode error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Fountain recovered %d bytes from %d droplets (K=%d): %s\n", len(out), used, enc.K, string(out))
}
