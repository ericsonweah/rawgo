module rawgo.local/examples/sovereign-aerospace

go 1.27

require (
	rawgo.local/primitives/bft v0.1.0
	rawgo.local/primitives/dsp v0.1.0
	rawgo.local/primitives/nexosjs v0.2.0
	rawgo.local/primitives/petri v0.1.0
	rawgo.local/primitives/pqc v0.1.0
	rawgo.local/primitives/quic v0.1.0
	rawgo.local/primitives/solver v0.1.0
	rawgo.local/primitives/spatial v0.1.0
)

replace (
	rawgo.local/primitives/bft => ../../primitives/bft
	rawgo.local/primitives/dsp => ../../primitives/dsp
	rawgo.local/primitives/nexosjs => ../../primitives/nexosjs
	rawgo.local/primitives/petri => ../../primitives/petri
	rawgo.local/primitives/pqc => ../../primitives/pqc
	rawgo.local/primitives/quic => ../../primitives/quic
	rawgo.local/primitives/solver => ../../primitives/solver
	rawgo.local/primitives/spatial => ../../primitives/spatial
)
