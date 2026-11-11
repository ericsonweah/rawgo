module rawgo.local/examples/sovereign-pqc-cryptanalysis

go 1.27

require (
	rawgo.local/primitives/dkg v0.0.0
	rawgo.local/primitives/lattice v0.0.0
	rawgo.local/primitives/pqc v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/vault v0.0.0
	rawgo.local/primitives/view v0.0.0
	rawgo.local/primitives/zkp v0.0.0
)

replace (
	rawgo.local/primitives/dkg => ../../primitives/dkg
	rawgo.local/primitives/lattice => ../../primitives/lattice
	rawgo.local/primitives/pqc => ../../primitives/pqc
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/vault => ../../primitives/vault
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/zkp => ../../primitives/zkp
)
