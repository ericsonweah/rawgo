module rawgo.local/examples/sovereign-eda-silicon

go 1.27

require (
	rawgo.local/primitives/absinterp v0.1.0
	rawgo.local/primitives/bdd v0.1.0
	rawgo.local/primitives/egraph v0.1.0
	rawgo.local/primitives/opt v0.1.0
	rawgo.local/primitives/petri v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/spatial v0.1.0
	rawgo.local/primitives/spectral v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/absinterp => ../../primitives/absinterp
	rawgo.local/primitives/bdd => ../../primitives/bdd
	rawgo.local/primitives/egraph => ../../primitives/egraph
	rawgo.local/primitives/opt => ../../primitives/opt
	rawgo.local/primitives/petri => ../../primitives/petri
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/spatial => ../../primitives/spatial
	rawgo.local/primitives/spectral => ../../primitives/spectral
	rawgo.local/primitives/view => ../../primitives/view
)
