module rawgo.local/examples/sovereign-mehrotra-portfolio

go 1.27.3

require (
	rawgo.local/primitives/arnoldi v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/mehrotra v0.0.0
	rawgo.local/primitives/opt v0.0.0
	rawgo.local/primitives/riccati v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/arnoldi => ../../primitives/arnoldi
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/mehrotra => ../../primitives/mehrotra
	rawgo.local/primitives/opt => ../../primitives/opt
	rawgo.local/primitives/riccati => ../../primitives/riccati
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
