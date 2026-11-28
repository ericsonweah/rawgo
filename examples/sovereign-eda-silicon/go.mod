module github.com/ericsonweah/rawgo/examples/sovereign-eda-silicon

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/absinterp v0.2.1
	github.com/ericsonweah/rawgo/primitives/bdd v0.2.0
	github.com/ericsonweah/rawgo/primitives/egraph v0.3.1
	github.com/ericsonweah/rawgo/primitives/opt v0.1.0
	github.com/ericsonweah/rawgo/primitives/petri v0.2.1
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/spatial v0.1.0
	github.com/ericsonweah/rawgo/primitives/spectral v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/absinterp => ../../primitives/absinterp
	github.com/ericsonweah/rawgo/primitives/bdd => ../../primitives/bdd
	github.com/ericsonweah/rawgo/primitives/egraph => ../../primitives/egraph
	github.com/ericsonweah/rawgo/primitives/opt => ../../primitives/opt
	github.com/ericsonweah/rawgo/primitives/petri => ../../primitives/petri
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/spatial => ../../primitives/spatial
	github.com/ericsonweah/rawgo/primitives/spectral => ../../primitives/spectral
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
