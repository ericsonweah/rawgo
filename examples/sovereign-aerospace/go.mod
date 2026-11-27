module github.com/ericsonweah/rawgo/examples/sovereign-aerospace

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/bft v0.2.0
	github.com/ericsonweah/rawgo/primitives/dsp v0.1.0
	github.com/ericsonweah/rawgo/primitives/nexosjs v0.2.0
	github.com/ericsonweah/rawgo/primitives/petri v0.2.0
	github.com/ericsonweah/rawgo/primitives/pqc v0.2.0
	github.com/ericsonweah/rawgo/primitives/quic v0.3.0
	github.com/ericsonweah/rawgo/primitives/solver v0.1.0
	github.com/ericsonweah/rawgo/primitives/spatial v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/bft => ../../primitives/bft
	github.com/ericsonweah/rawgo/primitives/dsp => ../../primitives/dsp
	github.com/ericsonweah/rawgo/primitives/nexosjs => ../../primitives/nexosjs
	github.com/ericsonweah/rawgo/primitives/petri => ../../primitives/petri
	github.com/ericsonweah/rawgo/primitives/pqc => ../../primitives/pqc
	github.com/ericsonweah/rawgo/primitives/quic => ../../primitives/quic
	github.com/ericsonweah/rawgo/primitives/solver => ../../primitives/solver
	github.com/ericsonweah/rawgo/primitives/spatial => ../../primitives/spatial
)
