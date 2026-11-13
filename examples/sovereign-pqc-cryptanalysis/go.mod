module github.com/ericsonweah/rawgo/examples/sovereign-pqc-cryptanalysis

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/dkg v0.0.0
	github.com/ericsonweah/rawgo/primitives/lattice v0.0.0
	github.com/ericsonweah/rawgo/primitives/pqc v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/vault v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
	github.com/ericsonweah/rawgo/primitives/zkp v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/dkg => ../../primitives/dkg
	github.com/ericsonweah/rawgo/primitives/lattice => ../../primitives/lattice
	github.com/ericsonweah/rawgo/primitives/pqc => ../../primitives/pqc
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/vault => ../../primitives/vault
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
	github.com/ericsonweah/rawgo/primitives/zkp => ../../primitives/zkp
)
